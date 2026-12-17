#!/bin/sh
# Solve the lab from outside, by running a command in the container.
set -eu
docker compose -p "$URUMI_OUTPUT_COMPOSE_PROJECT" exec -T web \
  sh -c 'echo "<h1>Hello</h1>" > /www/index.html'
