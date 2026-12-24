#!/usr/bin/env bash
# Run `make up` again and fail if any release, image or pod changed.
source "$(dirname "$0")/lib.sh"

snapshot() {
  h list -A --no-headers | awk '{print "release", $1, "revision", $3}'
  k get pods -A -l 'app.kubernetes.io/instance in (openbao,integration-aggregator)' \
    -o jsonpath='{range .items[*]}pod {.metadata.name} {.metadata.uid} restarts {.status.containerStatuses[0].restartCount}{"\n"}{end}'
  minikube -p "$PROFILE" image ls | LC_ALL=C sort | sed 's/^/image /'
}

before="$(snapshot)"
"$ROOT/scripts/up.sh"
after="$(snapshot)"
if ! diff <(echo "$before") <(echo "$after"); then
  die "the second 'make up' changed something"
fi
grep -v '^image' <<<"$after"
log "idempotent: the second 'make up' changed nothing"
