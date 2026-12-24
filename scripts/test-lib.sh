# shellcheck shell=bash
# Shared by smoke.sh and perf.sh. Source it; do not run it.
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

app() { k -n "$APP_NS" "$@"; }

start_mock_oidc() {
  app apply -f "$ROOT/deploy/test/mock-oidc.yaml" >/dev/null
  app rollout status deployment/mock-oidc --timeout=3m
}

# Start a Job from stdin, stream its output, and fail if it failed.
run_job() { # name
  app delete job "$1" --ignore-not-found --wait >/dev/null
  app apply -f - >/dev/null
  # Wait for either outcome: `kubectl wait` alone would sit out its timeout on failure.
  local succeeded="" failed=""
  while [[ -z "$succeeded$failed" ]]; do
    sleep 2
    succeeded="$(app get job "$1" -o jsonpath='{.status.conditions[?(@.type=="Complete")].status}')"
    failed="$(app get job "$1" -o jsonpath='{.status.conditions[?(@.type=="Failed")].status}')"
  done
  app logs "job/$1" --tail=-1
  if [[ -z "$succeeded" ]]; then
    app describe pod -l "job-name=$1" >&2 # covers failures to start, which log nothing
    return 1
  fi
}
