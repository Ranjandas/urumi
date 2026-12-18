#!/bin/sh
# Solve every lab question, so that `urumi pack test` can check the pack.
set -eu
cd "$URUMI_OUTPUT_WORKDIR"
chmod +x backup.sh
chmod 600 notes.txt
