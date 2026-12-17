#!/usr/bin/env sh
set -eu

WORKDIR="${URUMI_SESSION_WORKSPACE:?URUMI_SESSION_WORKSPACE is required}"
test -d "${WORKDIR}" && printf 'ready\n'
