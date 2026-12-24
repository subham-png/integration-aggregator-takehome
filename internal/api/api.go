// Package api is the HTTP interface: each handler validates, calls one other package, and
// maps the outcome to a status code.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/subham-png/integration-aggregator-takehome/internal/openbao"
	"github.com/subham-png/integration-aggregator-takehome/internal/provider"
	"github.com/subham-png/integration-aggregator-takehome/internal/state"
	"github.com/subham-png/integration-aggregator-takehome/internal/tokenrequest"
)

type API struct {
	bao         *openbao.Client
	states      *state.Store
	requests    *tokenrequest.Queue
	redirectURL string
	providers   provider.Registry
}

func New(bao *openbao.Client, states *state.Store, requests *tokenrequest.Queue, redirectURL string) *API {
	return &API{bao: bao, states: states, requests: requests, redirectURL: redirectURL}
}

func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.healthz)
	mux.HandleFunc("GET /readyz", a.readyz)
	mux.HandleFunc("POST /providers", a.registerProvider)
	mux.HandleFunc("POST /providers/{provider}/users/{user}/connect", a.connect)
	mux.HandleFunc("GET /callback", a.callback)
	mux.HandleFunc("GET /requests/{id}", a.getRequest)
	// The mux picks the most specific pattern, so this one does not shadow the others.
	mux.HandleFunc("GET /{provider}/{user}", a.requestToken)
	return logAndForbidCaching(mux)
}

// healthz is the liveness check. It ignores OpenBao, because restarting this process would
// not fix an OpenBao outage.
func (a *API) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz is the readiness check. No route can do its job without OpenBao.
func (a *API) readyz(w http.ResponseWriter, r *http.Request) {
	if !a.bao.Ready(r.Context()) {
		writeError(w, http.StatusServiceUnavailable, "OpenBao is not ready")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

type providerResponse struct {
	Name   string        `json:"name"`
	Type   provider.Type `json:"type"`
	Scopes []string      `json:"scopes"`
}

// registerProvider adds a provider (201), or replaces one to rotate its secret (200).
func (a *API) registerProvider(w http.ResponseWriter, r *http.Request) {
	var in registration
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		// The decoder's own message could quote the body, which holds a client secret.
		writeError(w, http.StatusBadRequest, "the body must be a JSON object with only the documented fields")
		return
	}
	defaults, err := in.normalize()
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	err = a.bao.WriteServer(r.Context(), openbao.Server{
		Name:          in.Name,
		Type:          in.Type,
		ClientID:      in.ClientID,
		ClientSecret:  in.ClientSecret,
		AuthURLParams: defaults.AuthURLParams,
		IssuerURL:     in.IssuerURL,
	})
	if err != nil {
		writeBaoError(w, err)
		return
	}
	status := http.StatusOK
	if a.providers.Put(provider.Provider{Name: in.Name, Type: in.Type, Scopes: in.Scopes}) {
		status = http.StatusCreated
	}
	writeJSON(w, status, providerResponse{Name: in.Name, Type: in.Type, Scopes: in.Scopes})
}

func (a *API) connect(w http.ResponseWriter, r *http.Request) {
	p, user, ok := a.providerAndUser(w, r)
	if !ok {
		return
	}
	value := a.states.Create(state.Connection{Provider: p.Name, User: user})
	authURL, err := a.bao.AuthCodeURL(r.Context(), p.Name, value, p.Scopes, a.redirectURL)
	if err != nil {
		writeBaoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"auth_url": authURL, "state": value})
}

// callback is where the provider sends the user's browser after consent.
func (a *API) callback(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	// Consume first: whatever happens next, this state can never be used again.
	connection, ok := a.states.Consume(query.Get("state"))
	if !ok {
		writeError(w, http.StatusBadRequest, "unknown, expired or already used state")
		return
	}
	code := query.Get("code")
	if code == "" || query.Has("error") {
		writeError(w, http.StatusBadRequest, "the provider did not grant access")
		return
	}
	// A code works once, so finish the exchange even if the user closes the tab.
	ctx := context.WithoutCancel(r.Context())
	if err := a.bao.ExchangeCode(ctx, connection.Provider, connection.User, code, a.redirectURL); err != nil {
		writeBaoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "connected", "provider": connection.Provider, "user": connection.User,
	})
}

type requestResponse struct {
	RequestID string              `json:"request_id"`
	Status    tokenrequest.Status `json:"status"`
	Token     *tokenResponse      `json:"token,omitempty"`
	Error     string              `json:"error,omitempty"`
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresAt   string `json:"expires_at,omitempty"`
}

// requestToken never waits for OpenBao: it queues the work and says where to poll.
func (a *API) requestToken(w http.ResponseWriter, r *http.Request) {
	p, user, ok := a.providerAndUser(w, r)
	if !ok {
		return
	}
	id, err := a.requests.Submit(p.Name, user)
	if err != nil {
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	w.Header().Set("Location", "/requests/"+id)
	writeJSON(w, http.StatusAccepted, requestResponse{RequestID: id, Status: tokenrequest.Pending})
}

func (a *API) getRequest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	result, ok := a.requests.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "unknown or expired request")
		return
	}
	response := requestResponse{RequestID: id, Status: result.Status}
	switch result.Status {
	case tokenrequest.Done:
		response.Token = &tokenResponse{
			AccessToken: result.Token.AccessToken,
			TokenType:   result.Token.Type,
			ExpiresAt:   result.Token.ExpiresAt,
		}
	case tokenrequest.Failed:
		response.Error = result.Err.Error()
	}
	writeJSON(w, http.StatusOK, response)
}

// providerAndUser reads both from the path. If either is invalid it writes the error
// response and returns false.
func (a *API) providerAndUser(w http.ResponseWriter, r *http.Request) (provider.Provider, string, bool) {
	p, ok := a.providers.Get(r.PathValue("provider"))
	if !ok {
		writeError(w, http.StatusNotFound, "provider is not registered")
		return p, "", false
	}
	user := r.PathValue("user")
	if !userPattern.MatchString(user) {
		writeError(w, http.StatusUnprocessableEntity, "user must match "+userPattern.String())
		return p, "", false
	}
	return p, user, true
}

func writeBaoError(w http.ResponseWriter, err error) {
	status := http.StatusServiceUnavailable
	if errors.Is(err, openbao.ErrRejected) {
		status = http.StatusBadRequest
	}
	writeError(w, status, err.Error())
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false) // keeps "&" readable in auth_url
	if err := encoder.Encode(body); err != nil {
		slog.Warn("could not write a response", "error", err)
	}
}

// logAndForbidCaching logs the route pattern and never the URL: /callback's holds the code
// and state, and a request ID is enough to collect a token.
func logAndForbidCaching(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		w.Header().Set("Cache-Control", "no-store")
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)
		if r.Pattern != "GET /healthz" && r.Pattern != "GET /readyz" {
			slog.Info("request", "route", r.Pattern, "status", recorder.status, "duration", time.Since(start))
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}
