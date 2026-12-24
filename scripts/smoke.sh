#!/usr/bin/env bash
# End-to-end test of the deployed service, then a search of the logs for leaked secrets.
source "$(dirname "$0")/test-lib.sh"
require docker minikube kubectl openssl

start_mock_oidc

secret="smoke-$(openssl rand -hex 16)"
printf '%s' "$secret" | app create secret generic smoke --from-file=client-secret=/dev/stdin \
  --dry-run=client -o yaml | app apply -f - >/dev/null

image="$APP-smoke:$(source_tag)"
build_image "$image" "$ROOT" --target smoke
sed "s|IMAGE|$image|" "$ROOT/deploy/test/smoke-job.yaml" | run_job smoke || die "smoke test failed"

echo "--- Logs"
logs="$(app logs "deployment/$APP" --tail=-1; k -n "$BAO_NS" logs openbao-0 --tail=-1)"
grep -q 'route="GET /callback" status=200' <<<"$logs" || die "expected the service's log in the search"
# "eyJ" starts every JWT, and the local provider's tokens are JWTs.
for pattern in "$secret" eyJ 'code=' 'state='; do
  if grep -qF -- "$pattern" <<<"$logs"; then
    die "a secret (pattern ${pattern:0:6}) is in the service or OpenBao log"
  fi
done
echo "PASS  no client secret, token, code or state in the service and OpenBao logs"
