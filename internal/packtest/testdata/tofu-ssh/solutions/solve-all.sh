#!/bin/sh
set -eu
key=$(mktemp)
trap 'rm -f "$key"' EXIT
printf '%s\n' "$URUMI_OUTPUT_SSH_PRIVATE_KEY" > "$key"
chmod 600 "$key"
ssh -i "$key" -p "$URUMI_OUTPUT_SSH_PORT" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
  learner@127.0.0.1 'echo hello > hello.txt'
