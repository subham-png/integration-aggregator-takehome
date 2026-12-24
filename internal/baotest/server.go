// Package baotest is an in-memory stand-in for OpenBao with the oauthapp plugin mounted at
// oauth2/, for unit tests.
package baotest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/subham-png/integration-aggregator-takehome/internal/openbao"
)

const (
	AccessToken = "very-secret-access-token"
	BadCode     = "bad-code"
	// ErrorDetail is in every error body the server sends. It must never leave the client.
	ErrorDetail = "very-secret-error-detail"
)

type Server struct {
	URL string

	mu       sync.Mutex
	token    string
	logins   int
	failNext []int
	servers  map[string]map[string]any
	creds    map[string]map[string]any
}

// New starts a server and returns it with a client that talks to it.
func New(t *testing.T) (*Server, *openbao.Client) {
	t.Helper()
	s := &Server{token: "bao-token", servers: map[string]map[string]any{}, creds: map[string]map[string]any{}}
	server := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(server.Close)
	s.URL = server.URL

	jwtPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(jwtPath, []byte("service-account-jwt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return s, openbao.New(server.URL, "oauth2", "role", jwtPath)
}

// Restart makes the server forget the tokens it issued, as a dev-mode restart does.
func (s *Server) Restart() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = "bao-token-" + strconv.Itoa(s.logins)
}

// FailNext makes the next plugin requests return these statuses.
func (s *Server) FailNext(statuses ...int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext = statuses
}

func (s *Server) Logins() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

// Config returns what was written to servers/<name>, or nil.
func (s *Server) Config(name string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.servers[name]
}

// Credential returns what was written to creds/<name>, or nil.
func (s *Server) Credential(name string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.creds[name]
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in) // GET requests have no body

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sys/health", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("POST /v1/auth/kubernetes/login", func(w http.ResponseWriter, _ *http.Request) {
		if in["jwt"] != "service-account-jwt" {
			fail(w, http.StatusForbidden)
			return
		}
		s.logins++
		reply(w, http.StatusOK, map[string]any{"auth": map[string]string{"client_token": s.token}})
	})
	mux.HandleFunc("/v1/oauth2/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Token") != s.token {
			fail(w, http.StatusForbidden)
			return
		}
		if len(s.failNext) > 0 {
			status := s.failNext[0]
			s.failNext = s.failNext[1:]
			fail(w, status)
			return
		}
		s.plugin(in).ServeHTTP(w, r)
	})
	mux.ServeHTTP(w, r)
}

func (s *Server) plugin(in map[string]any) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/oauth2/servers/{name}", func(w http.ResponseWriter, r *http.Request) {
		s.servers[r.PathValue("name")] = in
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /v1/oauth2/auth-code-url", func(w http.ResponseWriter, _ *http.Request) {
		url := "https://provider.test/authorize?client_id=id&state=" + in["state"].(string)
		reply(w, http.StatusOK, map[string]any{"data": map[string]string{"url": url}})
	})
	mux.HandleFunc("PUT /v1/oauth2/creds/{name}", func(w http.ResponseWriter, r *http.Request) {
		if in["code"] == BadCode {
			fail(w, http.StatusBadRequest)
			return
		}
		s.creds[r.PathValue("name")] = in
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /v1/oauth2/creds/{name}", func(w http.ResponseWriter, r *http.Request) {
		if s.creds[r.PathValue("name")] == nil {
			reply(w, http.StatusNotFound, map[string]any{"errors": []string{}})
			return
		}
		reply(w, http.StatusOK, map[string]any{"data": map[string]string{
			"access_token": AccessToken, "type": "Bearer", "expire_time": "2030-01-01T00:00:00Z",
		}})
	})
	return mux
}

func fail(w http.ResponseWriter, status int) {
	reply(w, status, map[string]any{"errors": []string{ErrorDetail}})
}

func reply(w http.ResponseWriter, status int, body any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
