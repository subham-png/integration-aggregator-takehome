#!/usr/bin/env bash
source "$(dirname "$0")/lib.sh"
exec kubectl --context "$PROFILE" -n "$APP_NS" port-forward "svc/$APP" 8080:8080
