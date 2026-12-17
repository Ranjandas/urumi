#!/bin/sh
# Remove the session folder.
set -eu
rm -rf "${TMPDIR:-/tmp}/shell-warmup-${URUMI_SESSION_ID}"
