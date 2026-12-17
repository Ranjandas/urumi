#!/usr/bin/env sh
set -eu

if [ -n "${URUMI_OUTPUT_COMPOSE_PROJECT:-}" ]; then
  # The docker profile's workspace is inside the container.
  docker compose -p "${URUMI_OUTPUT_COMPOSE_PROJECT}" exec -T workstation \
    sh -c 'printf "%s\n" "$2" > "$1/artifact.txt"' sh \
    "${URUMI_OUTPUT_WORKDIR}" "${URUMI_OUTPUT_EXPECTED_MARKER}"
  exit 0
fi

SESSION_ID="${URUMI_SESSION_ID:-smoke-default}"
WORKDIR="${URUMI_OUTPUT_WORKDIR:-${URUMI_SESSION_WORKSPACE:-/tmp/urumi-smoke-${SESSION_ID}}}"
MARKER="${URUMI_OUTPUT_EXPECTED_MARKER:-urumi-smoke-verified}"
printf '%s\n' "${MARKER}" > "${WORKDIR}/artifact.txt"
