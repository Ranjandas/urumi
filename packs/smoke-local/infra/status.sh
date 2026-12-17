#!/usr/bin/env sh
set -eu

SESSION_ID="${URUMI_SESSION_ID:-smoke-default}"
WORKDIR="${URUMI_SESSION_WORKSPACE:-/tmp/urumi-smoke-${SESSION_ID}}"
if [ -d "${WORKDIR}" ]; then
  echo "ready"
else
  echo "missing"
  exit 1
fi
