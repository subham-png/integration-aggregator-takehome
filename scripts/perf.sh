#!/usr/bin/env bash
# Load-test the token path from inside the cluster and write a Markdown report.
source "$(dirname "$0")/test-lib.sh"
require kubectl

start_mock_oidc
app create configmap perf --from-file="$ROOT/perf/token-retrieval.js" \
  --dry-run=client -o yaml | app apply -f - >/dev/null

log "running k6; this takes about 75 seconds"
status=0
output="$(run_job perf <"$ROOT/deploy/test/perf-job.yaml")" || status=$?
[[ "$status" == 0 ]] || { echo "$output"; die "perf test failed"; }

mkdir -p "$ROOT/perf/results"
{
  echo "# Token retrieval: load test"
  echo
  echo "- Commit: $(git -C "$ROOT" describe --always --dirty 2>/dev/null || echo unknown)"
  echo "- Node: $(k get nodes -o jsonpath='{.items[0].status.capacity.cpu} CPUs, {.items[0].status.nodeInfo.osImage}, Kubernetes {.items[0].status.nodeInfo.kubeletVersion}')"
  echo
  grep -E '^\||^Failed requests' <<<"$output" | sed 's/^Failed/\n&/'
} >"$ROOT/perf/results/report.md"
cat "$ROOT/perf/results/report.md"
