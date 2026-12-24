// Command smoke is the end-to-end test. It runs in the cluster as a Job; see
// scripts/smoke.sh.
//
// It plays the operator, the calling service and the user's browser, against the deployed
// service, a real OpenBao with the real plugin, and a local OIDC provider. It prints token
// fingerprints, never tokens.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

var (
	baseURL      = os.Getenv("BASE_URL")
	oidcURL      = os.Getenv("OIDC_URL")
	clientSecret = os.Getenv("CLIENT_SECRET")

	client = &http.Client{
		Timeout: 40 * time.Second,
		// Redirects are what we test, so do not follow them.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

func main() {
	fmt.Println("--- Full flow")
	register("smoke", "default")
	query := consent("smoke", "alice")
	check("callback completes the exchange", callback(query) == http.StatusOK)
	token := fetchToken("smoke", "alice")
	fmt.Println("      token fingerprint", fingerprint(token))
	check("provider accepts the token", userinfo(token) == http.StatusOK)

	fmt.Println("--- Failure cases")
	check("replayed state is refused", callback(query) == http.StatusBadRequest)
	check("unknown state is refused", callback(url.Values{"code": {"x"}, "state": {"x"}}) == http.StatusBadRequest)
	badCode := consent("smoke", "mallory")
	badCode.Set("code", "not-a-real-code")
	check("invalid code is refused", callback(badCode) == http.StatusBadRequest)
	check("user without a connection fails", fetch("smoke", "mallory").Status == "failed")

	fmt.Println("--- Refresh (20-second tokens; the plugin refreshes with under 10 seconds left)")
	register("shortlived", "shortlived")
	check("callback completes the exchange", callback(consent("shortlived", "alice")) == http.StatusOK)
	first := fetchToken("shortlived", "alice")
	time.Sleep(13 * time.Second)
	second := fetchToken("shortlived", "alice")
	fmt.Println("      before", fingerprint(first), "after", fingerprint(second))
	check("plugin returned a new token", first != second)

	fmt.Println("Smoke test passed")
}

func register(name, issuer string) {
	body, _ := json.Marshal(map[string]string{
		"name": name, "type": "oidc", "client_id": "smoke-client",
		"client_secret": clientSecret, "issuer_url": oidcURL + "/" + issuer,
	})
	response, text := do(http.MethodPost, baseURL+"/providers", body, "")
	// 200 means an earlier run in this cluster already registered it.
	created := response.StatusCode == http.StatusCreated || response.StatusCode == http.StatusOK
	check(fmt.Sprintf("register %s: %d", name, response.StatusCode), created)
	check("response does not contain the client secret", !strings.Contains(text, clientSecret))
}

// consent starts a connection, follows the user's browser to the provider, and returns the
// query it would bring back to /callback.
func consent(provider, user string) url.Values {
	response, text := do(http.MethodPost, baseURL+"/providers/"+provider+"/users/"+user+"/connect", nil, "")
	check(fmt.Sprintf("connect %s/%s", provider, user), response.StatusCode == http.StatusOK)
	var started struct {
		AuthURL string `json:"auth_url"`
		State   string `json:"state"`
	}
	decode(text, &started)
	check("authorization URL points at the provider", strings.HasPrefix(started.AuthURL, oidcURL))

	response, _ = do(http.MethodGet, started.AuthURL, nil, "")
	location, err := response.Location()
	check("provider redirects after consent", err == nil)
	check("redirect goes to /callback with our state",
		location.Path == "/callback" && location.Query().Get("state") == started.State)
	return location.Query()
}

// callback returns the status. The browser would go to localhost:8080, which this pod
// cannot reach, so only the query is reused.
func callback(query url.Values) int {
	response, _ := do(http.MethodGet, baseURL+"/callback?"+query.Encode(), nil, "")
	return response.StatusCode
}

type result struct {
	Status string `json:"status"`
	Token  struct {
		AccessToken string `json:"access_token"`
	} `json:"token"`
}

func fetch(provider, user string) result {
	accepted, _ := do(http.MethodGet, baseURL+"/"+provider+"/"+user, nil, "")
	check(fmt.Sprintf("GET /%s/%s returns 202", provider, user), accepted.StatusCode == http.StatusAccepted)
	for range 300 {
		_, text := do(http.MethodGet, baseURL+accepted.Header.Get("Location"), nil, "")
		var r result
		decode(text, &r)
		if r.Status != "pending" {
			return r
		}
		time.Sleep(100 * time.Millisecond)
	}
	check("the request finishes", false)
	return result{}
}

func fetchToken(provider, user string) string {
	r := fetch(provider, user)
	check("the token arrives", r.Status == "done" && r.Token.AccessToken != "")
	return r.Token.AccessToken
}

func userinfo(token string) int {
	response, _ := do(http.MethodGet, oidcURL+"/default/userinfo", nil, token)
	return response.StatusCode
}

func do(method, target string, body []byte, bearer string) (*http.Response, string) {
	request, err := http.NewRequest(method, target, bytes.NewReader(body))
	if err != nil {
		fatal(err)
	}
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	response, err := client.Do(request)
	if err != nil {
		fatal(err)
	}
	defer response.Body.Close()
	text, err := io.ReadAll(response.Body)
	if err != nil {
		fatal(err)
	}
	return response, string(text)
}

func decode(text string, out any) {
	if err := json.Unmarshal([]byte(text), out); err != nil {
		fatal(err)
	}
}

func fingerprint(token string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(token)))[:12]
}

func check(what string, passed bool) {
	if !passed {
		fmt.Println("FAIL ", what)
		os.Exit(1)
	}
	fmt.Println("PASS ", what)
}

func fatal(err error) {
	fmt.Println("FAIL ", err)
	os.Exit(1)
}
