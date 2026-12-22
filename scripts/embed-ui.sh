#!/bin/sh
# Builds the web UI and puts it where `go build` embeds it. A urumi built without this step shows a page that
# says the UI is missing.
set -eu
cd "$(dirname "$0")/.."
pnpm install --frozen-lockfile
pnpm --filter web build
rm -rf internal/webui/dist/*
cp -R web/dist/* internal/webui/dist/
