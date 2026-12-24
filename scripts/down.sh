#!/usr/bin/env bash
# Delete the project's minikube profile and everything in it.
source "$(dirname "$0")/lib.sh"
require minikube
minikube -p "$PROFILE" delete
