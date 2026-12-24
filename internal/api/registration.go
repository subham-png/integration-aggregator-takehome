package api

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/subham-png/integration-aggregator-takehome/internal/provider"
)

var (
	// No underscores: they separate provider and user in OpenBao credential names.
	providerPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	userPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,127}$`)
)

// GET /{provider}/{user} shares the URL root with these.
var reservedNames = []string{"providers", "requests", "callback", "healthz", "readyz"}

// registration is the body of POST /providers.
type registration struct {
	Name         string        `json:"name"`
	Type         provider.Type `json:"type"` // defaults to Name
	ClientID     string        `json:"client_id"`
	ClientSecret string        `json:"client_secret"`
	IssuerURL    string        `json:"issuer_url"`
	Scopes       []string      `json:"scopes"`
}

// normalize fills in defaults and validates. Its errors never include the values.
func (r *registration) normalize() (provider.Defaults, error) {
	if r.Type == "" {
		r.Type = provider.Type(r.Name)
	}
	defaults, known := provider.DefaultsFor(r.Type)
	if r.Scopes == nil {
		r.Scopes = defaults.Scopes
	}
	hasIssuer := strings.HasPrefix(r.IssuerURL, "https://") || strings.HasPrefix(r.IssuerURL, "http://")

	switch {
	case !providerPattern.MatchString(r.Name):
		return defaults, errors.New("name must match " + providerPattern.String())
	case slices.Contains(reservedNames, r.Name):
		return defaults, errors.New("this provider name is reserved")
	case !known:
		return defaults, errors.New("type must be github, gitlab, google or oidc")
	case r.ClientID == "" || r.ClientSecret == "":
		return defaults, errors.New("client_id and client_secret are required")
	case r.Type == provider.OIDC && !hasIssuer:
		return defaults, errors.New("type oidc needs an http(s) issuer_url")
	case r.Type != provider.OIDC && r.IssuerURL != "":
		return defaults, errors.New("issuer_url is only for type oidc")
	}
	return defaults, nil
}
