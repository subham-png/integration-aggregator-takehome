#!/usr/bin/env bash
# Register and mount the plugin, and give the service a least-privilege login. Dev mode
# loses all of this when its pod restarts; re-running `make up` puts it back.
source "$(dirname "$0")/lib.sh"

# Runs `bao` in the server pod with the root token that is already in its environment, so
# the token never reaches this machine. (Single quotes: the pod's shell expands it.)
# shellcheck disable=SC2016
bao() {
  k -n "$BAO_NS" exec -i openbao-0 -- \
    sh -c 'BAO_TOKEN="$BAO_DEV_ROOT_TOKEN_ID" exec bao "$@"' bao "$@"
}

ensure_plugin() {
  local sha
  sha="$(k -n "$BAO_NS" exec openbao-0 -- sha256sum /openbao/plugins/oauthapp | cut -d' ' -f1)"
  if [[ "$(bao plugin info -field=sha256 secret oauthapp 2>/dev/null </dev/null)" != "$sha" ]]; then
    log "registering the oauthapp plugin"
    bao plugin register -sha256="$sha" secret oauthapp </dev/null
  fi
  if ! grep -q '^oauth2/' <<<"$(bao secrets list </dev/null)"; then
    log "enabling oauthapp at oauth2/"
    bao secrets enable -path=oauth2 oauthapp </dev/null
  fi
}

ensure_kubernetes_auth() {
  if ! grep -q '^kubernetes/' <<<"$(bao auth list </dev/null)"; then
    log "enabling Kubernetes auth"
    bao auth enable kubernetes </dev/null
  fi
  # The writes below overwrite with the same values, so repeating them changes nothing.
  bao write auth/kubernetes/config \
    kubernetes_host=https://kubernetes.default.svc </dev/null >/dev/null
  bao policy write "$APP" - <"$ROOT/deploy/openbao/policy.hcl" >/dev/null
  bao write "auth/kubernetes/role/$APP" \
    bound_service_account_names="$APP" \
    bound_service_account_namespaces="$APP_NS" \
    audience=openbao \
    token_policies="$APP" \
    token_no_default_policy=true \
    token_ttl=1h </dev/null >/dev/null
}

ensure_plugin
ensure_kubernetes_auth
log "OpenBao is configured"
