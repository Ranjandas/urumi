#!/bin/sh
# Generates the Go code of the driver plugin protocol from proto/. Run it with: make proto
#
# The versions are exact, so that the same input always gives the same files, and CI checks that they are up to date.
# To move to newer ones, change them here, run make proto, and commit the result.
set -eu
cd "$(dirname "$0")/.."

PROTOC=31.1
PROTOC_GEN_GO=v1.36.12
PROTOC_GEN_GO_GRPC=v1.6.2

case "$(uname -s)-$(uname -m)" in
  Linux-x86_64) platform=linux-x86_64 sha=96553041f1a91ea0efee963cb16f462f5985b4d65365f3907414c360044d8065 ;;
  Linux-aarch64 | Linux-arm64) platform=linux-aarch_64 sha=6c554de11cea04c56ebf8e45b54434019b1cd85223d4bbd25c282425e306ecc2 ;;
  Darwin-x86_64) platform=osx-x86_64 sha=485e87088b18614c25a99b1c0627918b3ff5b9fde54922fb1c920159fab7ba29 ;;
  Darwin-arm64) platform=osx-aarch_64 sha=4aeea0a34b0992847b03a8489a8dbedf3746de01109b74cc2ce9b6888a901ed9 ;;
  *) echo "No protoc download for this computer. Use Linux or macOS." >&2; exit 1 ;;
esac

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -fsSLo "$tmp/protoc.zip" "https://github.com/protocolbuffers/protobuf/releases/download/v$PROTOC/protoc-$PROTOC-$platform.zip"
if command -v sha256sum >/dev/null; then sum=$(sha256sum "$tmp/protoc.zip"); else sum=$(shasum -a 256 "$tmp/protoc.zip"); fi
[ "${sum%% *}" = "$sha" ] || { echo "The protoc download doesn't match its checksum." >&2; exit 1; }
unzip -q "$tmp/protoc.zip" -d "$tmp/protoc"

GOBIN="$tmp/bin" go install "google.golang.org/protobuf/cmd/protoc-gen-go@$PROTOC_GEN_GO"
GOBIN="$tmp/bin" go install "google.golang.org/grpc/cmd/protoc-gen-go-grpc@$PROTOC_GEN_GO_GRPC"

PATH="$tmp/bin:$PATH" "$tmp/protoc/bin/protoc" -I proto \
  --go_out=. --go_opt=module=github.com/Ranjandas/urumi \
  --go-grpc_out=. --go-grpc_opt=module=github.com/Ranjandas/urumi \
  proto/driver/v1/driver.proto
