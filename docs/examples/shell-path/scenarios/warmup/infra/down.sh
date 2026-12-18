#!/bin/sh
# Remove the session folder.
set -eu
rm -rf "${TMPDIR:-/tmp}/shell-path-warmup-${URUMI_SESSION_ID}"
