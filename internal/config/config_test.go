package config

import (
	"strings"
	"testing"
	"time"
)

func TestFromEnv(t *testing.T) {
	t.Setenv("PUBLIC_URL", "http://example.test/")
	t.Setenv("RESULT_TTL_SECONDS", "5")
	cfg, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.RedirectURL(); got != "http://example.test/callback" {
		t.Errorf("RedirectURL() = %q", got)
	}
	if cfg.ResultTTL != 5*time.Second || cfg.WorkerCount != 8 {
		t.Errorf("ResultTTL = %v, WorkerCount = %d", cfg.ResultTTL, cfg.WorkerCount)
	}
}

func TestFromEnvReportsEveryInvalidValue(t *testing.T) {
	t.Setenv("WORKER_COUNT", "0")
	t.Setenv("QUEUE_SIZE", "many")
	_, err := FromEnv()
	if err == nil || !strings.Contains(err.Error(), "WORKER_COUNT") || !strings.Contains(err.Error(), "QUEUE_SIZE") {
		t.Errorf("err = %v, want both variables named", err)
	}
}
