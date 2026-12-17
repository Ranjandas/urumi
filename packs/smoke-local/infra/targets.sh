#!/usr/bin/env sh
set -eu

SESSION_ID="${URUMI_SESSION_ID:-smoke-default}"
WORKDIR="${URUMI_SESSION_WORKSPACE:-/tmp/urumi-smoke-${SESSION_ID}}"
cat <<EOF
{
  "targets": {
    "workstation": {
      "label": "Local Smoke Workstation",
      "host": "127.0.0.1",
      "ports": {},
      "urls": {},
      "metadata": { "workdir": "${WORKDIR}" }
    }
  },
  "outputs": {
    "workdir": "${WORKDIR}",
    "expected_marker": "urumi-smoke-verified"
  }
}
EOF
