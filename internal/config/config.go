// Package config reads the service's settings from environment variables, which the Helm
// chart sets.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	// PublicURL is the base URL a browser can reach. Providers redirect to
	// PublicURL/callback.
	PublicURL string

	BaoAddr    string
	BaoMount   string
	BaoRole    string
	BaoJWTPath string

	WorkerCount int
	QueueSize   int
	ResultTTL   time.Duration
	StateTTL    time.Duration
}

func (c Config) RedirectURL() string {
	return strings.TrimRight(c.PublicURL, "/") + "/callback"
}

// FromEnv returns the settings, with defaults for anything unset. It reports every invalid
// value at once.
func FromEnv() (Config, error) {
	var errs []error
	positive := func(key string, fallback int) int {
		text := os.Getenv(key)
		if text == "" {
			return fallback
		}
		value, err := strconv.Atoi(text)
		if err != nil || value < 1 {
			errs = append(errs, fmt.Errorf("%s must be a positive integer, not %q", key, text))
		}
		return value
	}
	cfg := Config{
		PublicURL:   env("PUBLIC_URL", "http://localhost:8080"),
		BaoAddr:     env("BAO_ADDR", "http://openbao.openbao.svc.cluster.local:8200"),
		BaoMount:    env("BAO_MOUNT", "oauth2"),
		BaoRole:     env("BAO_ROLE", "integration-aggregator"),
		BaoJWTPath:  env("BAO_JWT_PATH", "/var/run/secrets/openbao/token"),
		WorkerCount: positive("WORKER_COUNT", 8),
		QueueSize:   positive("QUEUE_SIZE", 1000),
		ResultTTL:   time.Duration(positive("RESULT_TTL_SECONDS", 60)) * time.Second,
		StateTTL:    time.Duration(positive("STATE_TTL_SECONDS", 600)) * time.Second,
	}
	return cfg, errors.Join(errs...)
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
