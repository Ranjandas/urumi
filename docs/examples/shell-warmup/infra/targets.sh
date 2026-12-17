#!/bin/sh
# Tell Urumi where the lab folder is.
set -eu
WORKDIR="${TMPDIR:-/tmp}/shell-warmup-${URUMI_SESSION_ID}"
cat <<JSON
{
  "outputs": {
    "workdir": "$WORKDIR"
  }
}
JSON
