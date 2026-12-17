#!/usr/bin/env sh
set -eu

SESSION_ID="${URUMI_SESSION_ID:-smoke-default}"
WORKDIR="${URUMI_SESSION_WORKSPACE:-/tmp/urumi-smoke-${SESSION_ID}}"
rm -rf "${WORKDIR}"
