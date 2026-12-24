package openbao_test

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/subham-png/integration-aggregator-takehome/internal/baotest"
	"github.com/subham-png/integration-aggregator-takehome/internal/openbao"
)

func store(t *testing.T, client *openbao.Client) {
	t.Helper()
	if err := client.ExchangeCode(t.Context(), "github", "alice", "code", "http://test/callback"); err != nil {
		t.Fatal(err)
	}
}

func TestLogsInAgainWhenOpenBaoForgetsTheToken(t *testing.T) {
	server, client := baotest.New(t)
	store(t, client)
	server.Restart()
	token, err := client.ReadToken(t.Context(), "github", "alice")
	if err != nil || token.AccessToken != baotest.AccessToken || token.ExpiresAt == "" {
		t.Errorf("ReadToken() error = %v, complete token = %v", err, token.ExpiresAt != "")
	}
	if server.Logins() != 2 {
		t.Errorf("logins = %d, want 2", server.Logins())
	}
}

func TestConcurrentCallsShareOneLogin(t *testing.T) {
	server, client := baotest.New(t)
	var group sync.WaitGroup
	for range 20 {
		group.Go(func() { _, _ = client.ReadToken(t.Context(), "github", "alice") })
	}
	group.Wait()
	if server.Logins() != 1 {
		t.Errorf("logins = %d, want 1", server.Logins())
	}
}

func TestErrorsAreMappedWithoutTheResponseBody(t *testing.T) {
	server, client := baotest.New(t)
	for status, want := range map[int]error{
		http.StatusBadRequest:          openbao.ErrRejected,
		http.StatusNotFound:            openbao.ErrUnavailable, // with an error message: no such mount
		http.StatusInternalServerError: openbao.ErrUnavailable,
	} {
		server.FailNext(status)
		_, err := client.ReadToken(t.Context(), "github", "alice")
		if !errors.Is(err, want) {
			t.Errorf("status %d: err = %v, want %v", status, err, want)
		}
		if err != nil && strings.Contains(err.Error(), baotest.ErrorDetail) {
			t.Errorf("status %d: the error quotes the response body", status)
		}
	}
	if _, err := client.ReadToken(t.Context(), "github", "nobody"); !errors.Is(err, openbao.ErrNotFound) {
		t.Errorf("missing credential: err = %v, want ErrNotFound", err)
	}
}

func TestUnreachableOpenBao(t *testing.T) {
	client := openbao.New("http://127.0.0.1:1", "oauth2", "role", "/does/not/exist")
	if client.Ready(t.Context()) {
		t.Error("Ready() = true")
	}
	if _, err := client.ReadToken(t.Context(), "github", "alice"); !errors.Is(err, openbao.ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}
