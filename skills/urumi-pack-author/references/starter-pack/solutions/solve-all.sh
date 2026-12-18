#!/usr/bin/env sh
set -eu

WORKDIR="${URUMI_OUTPUT_WORKDIR:?URUMI_OUTPUT_WORKDIR is required}"
mkdir -p "${WORKDIR}"

cat > "${WORKDIR}/credentials.json" <<'JSON'
{"token":"starter-secret-token"}
JSON
chmod 600 "${WORKDIR}/credentials.json"

cat > "${WORKDIR}/config.json" <<'JSON'
{
  "service": "billing-api",
  "port": 8443,
  "tls": true
}
JSON
