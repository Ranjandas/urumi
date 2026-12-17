#!/bin/sh
# Create a folder for this session.
set -eu
WORKDIR="${TMPDIR:-/tmp}/shell-warmup-${URUMI_SESSION_ID}"
mkdir -p "$WORKDIR"
