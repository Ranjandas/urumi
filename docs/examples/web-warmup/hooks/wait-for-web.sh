#!/bin/sh
# Wait until the web server answers, so the lab is ready when the clock starts.
set -eu
for i in $(seq 1 20); do
  if curl -s -o /dev/null "http://127.0.0.1:${URUMI_OUTPUT_WEB_PORT}/"; then
    exit 0
  fi
  sleep 1
done
echo "web server did not start" >&2
exit 1
