.DEFAULT_GOAL := help
.PHONY: help up down port-forward demo smoke perf check-idempotent test lint

help: ## Show this list
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F ':.*## ' '{printf "  %-18s %s\n", $$1, $$2}'

up: ## Start minikube, OpenBao with the plugin, and the service (safe to re-run)
	@scripts/up.sh

down: ## Delete the minikube profile and everything in it
	@scripts/down.sh

port-forward: ## Serve the API on http://localhost:8080 until interrupted
	@scripts/port-forward.sh

demo: ## Real-provider walkthrough: make demo PROVIDER=github (needs .env and port-forward)
	@go run ./cmd/demo $(or $(PROVIDER),github)

smoke: ## End-to-end test in the cluster against a local OIDC provider
	@scripts/smoke.sh

perf: ## Load test in the cluster; writes perf/results/report.md
	@scripts/perf.sh

check-idempotent: ## Prove that another `make up` changes nothing
	@scripts/check-idempotent.sh

test: ## Unit tests, with the race detector
	@go test -race ./...

lint: ## Check formatting and run go vet
	@test -z "$$(gofmt -l .)" || { gofmt -d .; exit 1; }
	@go vet ./...
