// Package provider holds what the service knows about OAuth providers: defaults for each
// type, and which ones are registered. It never sees a client secret.
package provider

import "sync"

// Type is one of the oauthapp plugin's own provider names.
type Type string

const (
	GitHub Type = "github"
	GitLab Type = "gitlab"
	Google Type = "google"
	OIDC   Type = "oidc"
)

type Defaults struct {
	Scopes        []string
	AuthURLParams map[string]string
}

var defaults = map[Type]Defaults{
	GitHub: {Scopes: []string{"read:user"}},
	GitLab: {Scopes: []string{"read_user"}},
	// Google only issues a refresh token when asked for offline access, and only repeats it
	// on later consents when prompted. Without it the plugin has nothing to refresh with.
	Google: {
		Scopes:        []string{"openid", "email"},
		AuthURLParams: map[string]string{"access_type": "offline", "prompt": "consent"},
	},
	OIDC: {Scopes: []string{"openid"}},
}

// DefaultsFor reports false if t is not a supported type.
func DefaultsFor(t Type) (Defaults, bool) {
	d, ok := defaults[t]
	return d, ok
}

type Provider struct {
	Name   string
	Type   Type
	Scopes []string
}

// Registry is the in-memory set of registered providers. The zero value is ready to use.
type Registry struct {
	mu        sync.RWMutex
	providers map[string]Provider
}

// Put adds or replaces a provider and reports whether its name was new.
func (r *Registry) Put(p Provider) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.providers == nil {
		r.providers = make(map[string]Provider)
	}
	_, exists := r.providers[p.Name]
	r.providers[p.Name] = p
	return !exists
}

func (r *Registry) Get(name string) (Provider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[name]
	return p, ok
}
