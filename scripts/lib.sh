# shellcheck shell=bash disable=SC2034
# Shared by the other scripts. Source it; do not run it.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# A dedicated minikube profile, so `make down` never deletes a cluster you use for
# something else. Every command names its context, so it also never touches one.
PROFILE="${MINIKUBE_PROFILE:-integration-aggregator}"
APP=integration-aggregator
APP_NS=integration-aggregator
BAO_NS=openbao

k() { kubectl --context "$PROFILE" "$@"; }
h() { helm --kube-context "$PROFILE" "$@"; }

log() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

require() {
  local tool
  for tool in "$@"; do
    command -v "$tool" >/dev/null || die "$tool is not installed"
  done
}

sha256() { # of stdin; macOS has shasum, most Linux distributions have sha256sum
  if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi | cut -d' ' -f1
}

# Digest of the names and contents of some files and directories.
digest_paths() {
  (cd "$ROOT" && find "$@" -type f | LC_ALL=C sort | while read -r file; do
    printf '%s %s\n' "$file" "$(sha256 <"$file")"
  done) | sha256
}

# Same source, same tag, so there is nothing to rebuild or redeploy.
source_tag() { digest_paths Dockerfile go.mod cmd internal | cut -c1-12; }

ensure_namespace() {
  k get namespace "$1" >/dev/null 2>&1 || k create namespace "$1"
}

# Here-strings, not pipes, wherever `grep -q` reads a command's output: grep exits at the
# first match, and with pipefail the command it cuts off would count as a failure.
image_exists() { grep -q "/$1\$" <<<"$(minikube -p "$PROFILE" image ls)"; }

# Build with the local Docker, then load the finished image into the cluster.
build_image() { # name:tag, context directory, extra docker build args...
  local image=$1 context=$2
  shift 2
  if image_exists "$image"; then
    log "image $image is already built"
    return
  fi
  log "building image $image"
  local archive="$ROOT/.cache/image.tar"
  mkdir -p "$ROOT/.cache"
  BUILDX_NO_DEFAULT_ATTESTATIONS=1 docker build -t "$image" "$@" "$context"
  docker save -o "$archive" "$image"
  minikube -p "$PROFILE" image load "$archive"
  rm -f "$archive"
  # minikube can exit 0 after a failed load.
  image_exists "$image" || die "image $image did not load"
}

# `helm upgrade` always creates a new revision, even when nothing changed. To make a second
# `make up` a true no-op, store a digest of the inputs in the release description and skip
# the upgrade when it matches.
deploy_chart() { # release, namespace, digest of file inputs, chart, helm args...
  local release=$1 namespace=$2 digest status
  digest="inputs:$(printf '%s\n' "$@" | sha256)"
  shift 3
  status="$(h status "$release" -n "$namespace" 2>/dev/null || true)"
  if grep -q '^STATUS: deployed' <<<"$status" && grep -q "^DESCRIPTION: $digest" <<<"$status"; then
    log "release $release is unchanged"
    return
  fi
  log "deploying release $release"
  h upgrade --install "$release" "$@" -n "$namespace" --description "$digest" \
    --wait --timeout 5m >/dev/null
}
