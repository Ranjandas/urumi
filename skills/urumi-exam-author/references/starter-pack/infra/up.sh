#!/usr/bin/env sh
set -eu

WORKDIR="${URUMI_SESSION_WORKSPACE:?URUMI_SESSION_WORKSPACE is required}"
printf 'Starter workspace initialized.\n' > "${WORKDIR}/README.txt"
