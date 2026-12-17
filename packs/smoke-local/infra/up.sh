#!/usr/bin/env sh
set -eu

SESSION_ID="${URUMI_SESSION_ID:-smoke-default}"
WORKDIR="${URUMI_SESSION_WORKSPACE:-/tmp/urumi-smoke-${SESSION_ID}}"
mkdir -p "${WORKDIR}"
printf 'Urumi smoke workspace ready.\n' > "${WORKDIR}/README.txt"
