// Command demo walks through the three flows against a real provider, in a real browser.
//
// It needs `make up`, `make port-forward` in another terminal, and a .env (see
// .env.example). Its output is safe to commit: it shows a fingerprint, not the token.
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	baseURL = "http://localhost:8080"
	user    = "demo-user"
)

// Endpoints that only answer with a valid token, to prove that ours is one.
var whoami = map[string]struct{ url, field string }{
	"github": {"https://api.github.com/user", "login"},
	"gitlab": {"https://gitlab.com/api/v4/user", "username"},
	"google": {"https://openidconnect.googleapis.com/v1/userinfo", "sub"},
}

func main() {
	if len(os.Args) != 2 {
		exit("usage: demo github|gitlab|google")
	}
	if err := run(os.Args[1]); err != nil {
		exit("  failed: " + err.Error())
	}
}

func run(provider string) error {
	identity, ok := whoami[provider]
	if !ok {
		return fmt.Errorf("unknown provider %q", provider)
	}
	env := readEnv(".env")
	prefix := strings.ToUpper(provider)
	id, secret := env[prefix+"_CLIENT_ID"], env[prefix+"_CLIENT_SECRET"]
	if id == "" || secret == "" {
		return fmt.Errorf("set %s_CLIENT_ID and %s_CLIENT_SECRET in .env", prefix, prefix)
	}

	fmt.Println("1. Register", provider)
	registration := map[string]string{"name": provider, "client_id": id, "client_secret": secret}
	if _, err := call("POST", baseURL+"/providers", registration, ""); err != nil {
		return err
	}

	fmt.Println("2. Connect", user)
	started, err := call("POST", baseURL+"/providers/"+provider+"/users/"+user+"/connect", nil, "")
	if err != nil {
		return err
	}
	fmt.Printf("\n  Open this URL and approve:\n\n  %v\n\n", started["auth_url"])
	fmt.Print(`  Press Enter once the browser shows "connected"... `)
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')

	fmt.Println("3. Retrieve the token")
	result, err := call("GET", baseURL+"/"+provider+"/"+user, nil, "")
	for err == nil && result["status"] == "pending" {
		time.Sleep(200 * time.Millisecond)
		result, err = call("GET", fmt.Sprintf("%s/requests/%v", baseURL, result["request_id"]), nil, "")
	}
	if err != nil {
		return err
	}
	if result["status"] != "done" {
		return fmt.Errorf("%v", result["error"])
	}
	token := result["token"].(map[string]any)["access_token"].(string)
	fmt.Printf("  token sha256 %.12x...\n", sha256.Sum256([]byte(token)))

	fmt.Println("4. Use the token at", provider)
	me, err := call("GET", identity.url, nil, token)
	if err != nil {
		return err
	}
	fmt.Printf("  %s says this token belongs to: %v\n", provider, me[identity.field])
	return nil
}

func call(method, url string, body any, token string) (map[string]any, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequest(method, url, bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%w (is `make port-forward` running?)", err)
	}
	defer response.Body.Close()
	fmt.Printf("  %s %s -> %d\n", method, strings.TrimPrefix(url, baseURL), response.StatusCode)
	var out map[string]any
	if err := json.NewDecoder(response.Body).Decode(&out); err != nil {
		return nil, err
	}
	if response.StatusCode >= 300 {
		return nil, fmt.Errorf("%v", out["error"])
	}
	return out, nil
}

// readEnv returns the KEY=value lines of a file. A missing file reads as empty.
func readEnv(path string) map[string]string {
	values := make(map[string]string)
	content, _ := os.ReadFile(path)
	for line := range strings.Lines(string(content)) {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if found && !strings.HasPrefix(key, "#") {
			values[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	return values
}

func exit(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(1)
}
