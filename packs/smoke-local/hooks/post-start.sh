#!/usr/bin/env sh
set -eu

SESSION_ID="${URUMI_SESSION_ID:-smoke-default}"
WORKDIR="${URUMI_SESSION_WORKSPACE:-/tmp/urumi-smoke-${SESSION_ID}}"
mkdir -p "${WORKDIR}"
printf 'super-secret-smoke-token\n' > "${WORKDIR}/.smoke-secret"
if [ -n "${URUMI_ENV_FILE:-}" ]; then
  printf 'SMOKE_SEEDED=1\n' >> "${URUMI_ENV_FILE}"
fi
