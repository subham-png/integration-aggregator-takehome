// Package openbao calls the few OpenBao endpoints this service is allowed to use.
//
// Its errors are fixed messages. OpenBao and provider response bodies are never copied into
// errors or logs, because they can echo parts of the request.
package openbao

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/subham-png/integration-aggregator-takehome/internal/provider"
)

// These are safe to show to API callers.
var (
	// ErrUnavailable covers network failures, 5xx and failed logins. Retrying may help.
	ErrUnavailable = errors.New("OpenBao is unavailable")
	// ErrRejected means OpenBao or the provider refused. Retrying will not help.
	ErrRejected = errors.New("OpenBao or the provider rejected the request")
	// ErrNotFound means no token is stored.
	ErrNotFound = errors.New("no token stored for this provider and user")
)

// Longer than the plugin's own 30s provider timeout, so the plugin gives up first.
const requestTimeout = 35 * time.Second

type Token struct {
	AccessToken string `json:"access_token"`
	Type        string `json:"type"`
	ExpiresAt   string `json:"expire_time"`
}

// Server is a provider's configuration in the plugin.
type Server struct {
	Name          string
	Type          provider.Type
	ClientID      string
	ClientSecret  string
	AuthURLParams map[string]string
	IssuerURL     string // only for provider.OIDC
}

type Client struct {
	baseURL string
	mount   string
	role    string
	jwtPath string
	http    *http.Client

	mu    sync.Mutex // guards token, and is held during login so that callers share one
	token string
}

func New(addr, mount, role, jwtPath string) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 32 // the default of 2 would reconnect constantly
	return &Client{
		baseURL: strings.TrimRight(addr, "/") + "/v1/",
		mount:   mount,
		role:    role,
		jwtPath: jwtPath,
		http:    &http.Client{Timeout: requestTimeout, Transport: transport},
	}
}

// Ready reports whether OpenBao is reachable, initialized and unsealed.
func (c *Client) Ready(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	status, err := c.send(ctx, http.MethodGet, "sys/health", "", nil, nil)
	return err == nil && status == http.StatusOK
}

func (c *Client) WriteServer(ctx context.Context, s Server) error {
	options := map[string]string{}
	if s.IssuerURL != "" {
		options["issuer_url"] = s.IssuerURL
	}
	return c.call(ctx, http.MethodPut, "servers", s.Name, map[string]any{
		"provider":         s.Type,
		"client_id":        s.ClientID,
		"client_secret":    s.ClientSecret,
		"auth_url_params":  s.AuthURLParams,
		"provider_options": options,
	}, nil)
}

func (c *Client) AuthCodeURL(ctx context.Context, server, state string, scopes []string, redirectURL string) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	err := c.call(ctx, http.MethodPut, "auth-code-url", "", map[string]any{
		"server":       server,
		"state":        state,
		"scopes":       scopes,
		"redirect_url": redirectURL,
	}, &out)
	return out.URL, err
}

// ExchangeCode has the plugin trade an authorization code for tokens and store them.
func (c *Client) ExchangeCode(ctx context.Context, server, user, code, redirectURL string) error {
	return c.call(ctx, http.MethodPut, "creds", credentialName(server, user), map[string]any{
		"server":       server,
		"code":         code,
		"redirect_url": redirectURL,
	}, nil)
}

// ReadToken returns the current access token. The plugin refreshes it first if it is
// expiring.
func (c *Client) ReadToken(ctx context.Context, server, user string) (Token, error) {
	var token Token
	err := c.call(ctx, http.MethodGet, "creds", credentialName(server, user), nil, &token)
	return token, err
}

// Provider names cannot contain "_", so the first one always marks the boundary and two
// different (provider, user) pairs can never share a credential.
func credentialName(server, user string) string {
	return server + "_" + user
}

// call sends an authenticated request to the plugin and decodes the response's data into
// out. Only operation, never name, is logged: name can hold a user ID.
func (c *Client) call(ctx context.Context, method, operation, name string, in, out any) error {
	path := c.mount + "/" + operation
	if name != "" {
		path += "/" + url.PathEscape(name)
	}
	response := struct {
		Data   any      `json:"data"`
		Errors []string `json:"errors"`
	}{Data: out}

	token, err := c.login(ctx, "")
	if err != nil {
		return err
	}
	status, err := c.send(ctx, method, path, token, in, &response)
	if err == nil && status == http.StatusForbidden {
		// Our token expired, or OpenBao restarted and forgot it. OpenBao checks the token
		// before doing any work, so repeating even a code exchange is safe.
		if token, err = c.login(ctx, token); err != nil {
			return err
		}
		response.Errors = nil
		status, err = c.send(ctx, method, path, token, in, &response)
	}

	log := slog.With("method", method, "operation", operation)
	if err != nil {
		log.Warn("openbao request failed")
		return ErrUnavailable
	}
	if status == http.StatusOK || status == http.StatusNoContent {
		return nil
	}
	log.Warn("openbao returned an error", "status", status)
	switch {
	case status == http.StatusBadRequest:
		return ErrRejected
	case status == http.StatusNotFound && len(response.Errors) == 0:
		// A missing mount is also a 404, but it comes with an error message.
		return ErrNotFound
	default:
		return ErrUnavailable
	}
}

// login returns an OpenBao token, exchanging our Kubernetes service account token for a new
// one if there is none or the current one is stale.
func (c *Client) login(ctx context.Context, stale string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && c.token != stale {
		return c.token, nil
	}
	// Read it each time: the kubelet rotates this file.
	jwt, err := os.ReadFile(c.jwtPath)
	if err != nil {
		slog.Error("cannot read the service account token", "path", c.jwtPath)
		return "", ErrUnavailable
	}
	var response struct {
		Auth struct {
			ClientToken string `json:"client_token"`
		} `json:"auth"`
	}
	in := map[string]string{"role": c.role, "jwt": strings.TrimSpace(string(jwt))}
	status, err := c.send(ctx, http.MethodPost, "auth/kubernetes/login", "", in, &response)
	if err != nil || status != http.StatusOK || response.Auth.ClientToken == "" {
		slog.Warn("openbao login failed", "status", status)
		return "", ErrUnavailable
	}
	slog.Info("logged in to openbao")
	c.token = response.Auth.ClientToken
	return c.token, nil
}

// send makes one HTTP request and decodes any JSON response into out.
func (c *Client) send(ctx context.Context, method, path, token string, in, out any) (int, error) {
	var body bytes.Buffer
	if in != nil {
		if err := json.NewEncoder(&body).Encode(in); err != nil {
			return 0, err
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, &body)
	if err != nil {
		return 0, err
	}
	if token != "" {
		request.Header.Set("X-Vault-Token", token)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if out != nil && response.StatusCode != http.StatusNoContent {
		err = json.NewDecoder(response.Body).Decode(out)
	}
	return response.StatusCode, err
}
