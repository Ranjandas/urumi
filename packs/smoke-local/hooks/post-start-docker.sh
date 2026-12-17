#!/usr/bin/env sh
# Seeds the container and reports the outputs that infra/targets.sh reports for the exec profile.
set -eu

docker compose -p "${URUMI_OUTPUT_COMPOSE_PROJECT}" exec -T workstation \
  sh -c 'mkdir -p "$1" && printf "Urumi smoke workspace ready.\n" > "$1/README.txt"' sh "${WORKSPACE}"
cat >> "${URUMI_OUTPUT_FILE}" <<EOF
workdir=${WORKSPACE}
expected_marker=urumi-smoke-verified
EOF
