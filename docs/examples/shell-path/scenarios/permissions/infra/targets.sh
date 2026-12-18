#!/bin/sh
# Tell Urumi where the lab folder is.
set -eu
WORKDIR="${TMPDIR:-/tmp}/shell-path-permissions-${URUMI_SESSION_ID}"
cat <<JSON
{
  "outputs": {
    "workdir": "$WORKDIR"
  }
}
JSON
