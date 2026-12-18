#!/bin/sh
# Create a folder for this session.
set -eu
WORKDIR="${TMPDIR:-/tmp}/shell-path-warmup-${URUMI_SESSION_ID}"
mkdir -p "$WORKDIR"
