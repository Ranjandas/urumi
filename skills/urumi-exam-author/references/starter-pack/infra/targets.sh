#!/usr/bin/env sh
set -eu

WORKDIR="${URUMI_SESSION_WORKSPACE:?URUMI_SESSION_WORKSPACE is required}"
cat <<EOF
{
  "targets": {
    "workstation": {
      "label": "Local Lab Shell",
      "host": "127.0.0.1",
      "metadata": { "workdir": "${WORKDIR}" }
    }
  },
  "outputs": {
    "workdir": "${WORKDIR}"
  }
}
EOF
