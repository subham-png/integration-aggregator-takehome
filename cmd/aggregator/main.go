// Command aggregator is the Integration Aggregator service.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/subham-png/integration-aggregator-takehome/internal/api"
	"github.com/subham-png/integration-aggregator-takehome/internal/config"
	"github.com/subham-png/integration-aggregator-takehome/internal/openbao"
	"github.com/subham-png/integration-aggregator-takehome/internal/state"
	"github.com/subham-png/integration-aggregator-takehome/internal/tokenrequest"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	bao := openbao.New(cfg.BaoAddr, cfg.BaoMount, cfg.BaoRole, cfg.BaoJWTPath)
	requests := tokenrequest.NewQueue(bao.ReadToken, cfg.QueueSize, cfg.ResultTTL)
	go requests.Run(ctx, cfg.WorkerCount)

	server := &http.Server{
		Addr:              ":8080",
		Handler:           api.New(bao, state.NewStore(cfg.StateTTL), requests, cfg.RedirectURL()).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	slog.Info("listening", "addr", server.Addr)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	// Let callbacks in progress finish: an authorization code cannot be used again.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}
