#!/usr/bin/env bash
# Bring up minikube, OpenBao with the oauthapp plugin, and the service. Safe to re-run.
source "$(dirname "$0")/lib.sh"
source "$ROOT/deploy/openbao/versions.env"
require minikube kubectl helm curl tar openssl

start_cluster() {
  if minikube -p "$PROFILE" status >/dev/null 2>&1; then
    log "minikube profile $PROFILE is already running"
  else
    minikube -p "$PROFILE" start
  fi
}

# Download the plugin for the node's CPU and check it before it goes anywhere.
fetch_plugin() {
  local arch name dir expected_var expected actual
  arch="$(k get nodes -o jsonpath='{.items[0].status.nodeInfo.architecture}')"
  expected_var="PLUGIN_SHA256_$arch"
  expected="${!expected_var:-}"
  [[ -n "$expected" ]] || die "no pinned plugin checksum for architecture $arch"

  name="openbao-plugin-secrets-oauthapp-v$PLUGIN_VERSION-linux-$arch"
  dir="$ROOT/.cache/$name"
  if [[ ! -f "$dir/oauthapp" ]]; then
    log "downloading $name"
    mkdir -p "$dir"
    curl -fsSL --retry 3 -o "$dir/plugin.tar.xz" \
      "https://github.com/openbao/openbao-plugin-secrets-oauthapp/releases/download/v$PLUGIN_VERSION/$name.tar.xz"
    actual="$(sha256 <"$dir/plugin.tar.xz")"
    [[ "$actual" == "$expected" ]] || die "plugin checksum mismatch: got $actual"
    tar -xJf "$dir/plugin.tar.xz" -C "$dir"
    rm "$dir/plugin.tar.xz"
    chmod 0755 "$dir/$name"
    mv "$dir/$name" "$dir/oauthapp"
  fi
  cp "$ROOT/deploy/openbao/Dockerfile" "$dir/Dockerfile"
  PLUGIN_DIR="$dir"
}

ensure_root_token() {
  ensure_namespace "$BAO_NS"
  if ! k -n "$BAO_NS" get secret openbao-root-token >/dev/null 2>&1; then
    log "creating a random OpenBao root token"
    # Through stdin, so the token never shows up in a process list.
    openssl rand -hex 24 | tr -d '\n' |
      k -n "$BAO_NS" create secret generic openbao-root-token --from-file=token=/dev/stdin
  fi
}

deploy_openbao() {
  local tag
  tag="$( (digest_paths deploy/openbao/Dockerfile; echo "$PLUGIN_VERSION") | sha256 | cut -c1-12)"
  build_image "openbao-oauthapp:$tag" "$PLUGIN_DIR"
  deploy_chart openbao "$BAO_NS" "$(digest_paths deploy/openbao/values.yaml)" \
    "$OPENBAO_CHART" \
    -f "$ROOT/deploy/openbao/values.yaml" --set-string "server.image.tag=$tag"
}

# By default, build the image from this checkout and use the chart next to it. To run what
# CI published, set IMAGE_REPOSITORY, IMAGE_TAG, CHART (oci://...) and CHART_VERSION.
deploy_service() {
  local repository="${IMAGE_REPOSITORY:-}" tag="${IMAGE_TAG:-}"
  local chart="${CHART:-$ROOT/charts/$APP}" args=()
  if [[ -z "$repository" ]]; then
    repository=$APP
    # The tag is a digest of the source: same code, same tag, nothing to redeploy.
    tag="$(digest_paths Dockerfile requirements.txt src | cut -c1-12)"
    # Build from a folder holding only what the image needs. minikube reads .dockerignore
    # differently from Docker, so the build does not rely on it.
    local context="$ROOT/.cache/app-image"
    rm -rf "$context"
    mkdir -p "$context"
    cp -R "$ROOT/Dockerfile" "$ROOT/requirements.txt" "$ROOT/src" "$context/"
    build_image "$repository:$tag" "$context"
  fi
  [[ -z "${CHART_VERSION:-}" ]] || args+=(--version "$CHART_VERSION")
  ensure_namespace "$APP_NS"
  deploy_chart "$APP" "$APP_NS" "$(digest_paths "charts/$APP")" "$chart" \
    ${args[@]+"${args[@]}"} --set "image.repository=$repository" --set-string "image.tag=$tag"
}

start_cluster
fetch_plugin
ensure_root_token
deploy_openbao
"$ROOT/scripts/configure-openbao.sh"
deploy_service
log "ready. Run 'make port-forward', then open http://localhost:8080/readyz"
