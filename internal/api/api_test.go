package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/subham-png/integration-aggregator-takehome/internal/baotest"
	"github.com/subham-png/integration-aggregator-takehome/internal/state"
	"github.com/subham-png/integration-aggregator-takehome/internal/tokenrequest"
)

const (
	clientSecret = "very-secret-client-secret"
	redirectURL  = "http://localhost:8080/callback"
	github       = `{"name":"github","client_id":"id","client_secret":"` + clientSecret + `"}`
)

type harness struct {
	t       *testing.T
	bao     *baotest.Server
	handler http.Handler
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	bao, client := baotest.New(t)
	queue := tokenrequest.NewQueue(client.ReadToken, 10, time.Minute)
	go queue.Run(t.Context(), 2)
	return &harness{t, bao, New(client, state.NewStore(time.Minute), queue, redirectURL).Handler()}
}

func (h *harness) do(method, target, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, httptest.NewRequest(method, target, strings.NewReader(body)))
	return recorder
}

func (h *harness) want(status int, r *httptest.ResponseRecorder) map[string]any {
	h.t.Helper()
	if r.Code != status {
		h.t.Fatalf("status = %d, want %d; body: %s", r.Code, status, r.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil {
		h.t.Fatal(err)
	}
	return body
}

// begin starts a connection and returns its state.
func (h *harness) begin(user string) string {
	h.t.Helper()
	body := h.want(http.StatusOK, h.do("POST", "/providers/github/users/"+user+"/connect", ""))
	value := body["state"].(string)
	if !strings.Contains(body["auth_url"].(string), value) {
		h.t.Fatal("auth_url does not carry the state")
	}
	return value
}

func (h *harness) callback(query url.Values) *httptest.ResponseRecorder {
	return h.do("GET", "/callback?"+query.Encode(), "")
}

// fetch requests a token and polls until the request is finished.
func (h *harness) fetch(user string) map[string]any {
	h.t.Helper()
	accepted := h.do("GET", "/github/"+user, "")
	body := h.want(http.StatusAccepted, accepted)
	location := accepted.Header().Get("Location")
	if location != "/requests/"+body["request_id"].(string) {
		h.t.Fatalf("Location = %q", location)
	}
	for range 500 {
		if body = h.want(http.StatusOK, h.do("GET", location, "")); body["status"] != "pending" {
			return body
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatal("the request never finished")
	return nil
}

func TestFullFlow(t *testing.T) {
	h := newHarness(t)
	h.want(http.StatusCreated, h.do("POST", "/providers", github))
	if h.bao.Config("github")["client_secret"] != clientSecret {
		t.Error("the client secret did not reach OpenBao")
	}
	connected := h.want(http.StatusOK, h.callback(url.Values{"state": {h.begin("alice")}, "code": {"good"}}))
	if connected["user"] != "alice" || connected["provider"] != "github" {
		t.Errorf("connected = %v", connected)
	}
	if h.bao.Credential("github_alice")["redirect_url"] != redirectURL {
		t.Error("the exchange used a different redirect URL")
	}
	result := h.fetch("alice")
	token, _ := result["token"].(map[string]any)
	if result["status"] != "done" || token["access_token"] != baotest.AccessToken {
		t.Errorf("status = %v, token present = %v", result["status"], token != nil)
	}
}

func TestRegisteringAgainRotatesTheSecret(t *testing.T) {
	h := newHarness(t)
	h.want(http.StatusCreated, h.do("POST", "/providers", github))
	h.want(http.StatusOK, h.do("POST", "/providers", strings.Replace(github, clientSecret, "rotated", 1)))
	if h.bao.Config("github")["client_secret"] != "rotated" {
		t.Error("the secret was not replaced")
	}
}

func TestInvalidRegistrationNeverEchoesTheSecret(t *testing.T) {
	h := newHarness(t)
	secret := `"client_id":"id","client_secret":"` + clientSecret + `"`
	for name, test := range map[string]struct {
		body   string
		status int
	}{
		"underscore in name":   {`{"name":"a_b","type":"github",` + secret + `}`, 422},
		"reserved name":        {`{"name":"requests","type":"github",` + secret + `}`, 422},
		"unknown type":         {`{"name":"unknown",` + secret + `}`, 422},
		"oidc without issuer":  {`{"name":"idp","type":"oidc",` + secret + `}`, 422},
		"issuer for github":    {`{"name":"github","issuer_url":"https://x.test",` + secret + `}`, 422},
		"no client ID":         {`{"name":"github","client_secret":"` + clientSecret + `"}`, 422},
		"unknown field":        {`{"name":"github","` + clientSecret + `":1}`, 400},
		"secret in wrong type": {`{"name":"github","client_id":{"x":"` + clientSecret + `"}}`, 400},
		"not JSON":             {clientSecret, 400},
	} {
		t.Run(name, func(t *testing.T) {
			response := h.do("POST", "/providers", test.body)
			if response.Code != test.status {
				t.Errorf("status = %d, want %d", response.Code, test.status)
			}
			if strings.Contains(response.Body.String(), clientSecret) {
				t.Error("the response contains the client secret")
			}
		})
	}
}

func TestGoogleAsksForOfflineAccess(t *testing.T) {
	h := newHarness(t)
	h.want(http.StatusCreated, h.do("POST", "/providers", strings.Replace(github, "github", "google", 1)))
	params := h.bao.Config("google")["auth_url_params"].(map[string]any)
	if params["access_type"] != "offline" {
		t.Errorf("auth_url_params = %v", params)
	}
}

func TestStateCannotBeReplayed(t *testing.T) {
	h := newHarness(t)
	h.do("POST", "/providers", github)
	query := url.Values{"state": {h.begin("alice")}, "code": {"good"}}
	h.want(http.StatusOK, h.callback(query))
	h.want(http.StatusBadRequest, h.callback(query))
}

func TestFailedConsentStoresNothingAndBurnsTheState(t *testing.T) {
	h := newHarness(t)
	h.do("POST", "/providers", github)
	for name, query := range map[string]url.Values{
		"denied":   {"error": {"access_denied"}},
		"bad code": {"code": {baotest.BadCode}},
		"no code":  {},
	} {
		t.Run(name, func(t *testing.T) {
			value := h.begin("alice")
			query.Set("state", value)
			h.want(http.StatusBadRequest, h.callback(query))
			h.want(http.StatusBadRequest, h.callback(url.Values{"state": {value}, "code": {"good"}}))
			if h.bao.Credential("github_alice") != nil {
				t.Error("a credential was stored")
			}
		})
	}
}

func TestUserWithoutAConnection(t *testing.T) {
	h := newHarness(t)
	h.do("POST", "/providers", github)
	result := h.fetch("nobody")
	if result["status"] != "failed" || result["error"] == nil || result["token"] != nil {
		t.Errorf("result = %v", result)
	}
}

func TestNotFoundAndInvalidPaths(t *testing.T) {
	h := newHarness(t)
	h.want(http.StatusNotFound, h.do("GET", "/github/alice", ""))
	h.want(http.StatusNotFound, h.do("POST", "/providers/github/users/alice/connect", ""))
	h.want(http.StatusNotFound, h.do("GET", "/requests/unknown", ""))
	h.do("POST", "/providers", github)
	h.want(http.StatusUnprocessableEntity, h.do("GET", "/github/%2e%2e%2fservers", ""))
}

func TestHealthReadinessAndCaching(t *testing.T) {
	h := newHarness(t)
	h.want(http.StatusOK, h.do("GET", "/readyz", ""))
	response := h.do("GET", "/healthz", "")
	h.want(http.StatusOK, response)
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Error("responses can be cached")
	}
}

func TestSecretsNeverReachTheLogs(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)

	h := newHarness(t)
	h.do("POST", "/providers", github)
	value := h.begin("alice")
	h.callback(url.Values{"state": {value}, "code": {"one-time-code"}})
	h.bao.FailNext(http.StatusBadRequest)
	h.fetch("alice")
	id := h.fetch("alice")["request_id"].(string)

	if !strings.Contains(logs.String(), `route="GET /requests/{id}" status=200`) {
		t.Fatal("requests are not logged as expected")
	}
	for _, secret := range []string{clientSecret, value, "one-time-code", id, baotest.AccessToken, baotest.ErrorDetail} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("the log contains %q", secret)
		}
	}
}
