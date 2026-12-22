#!/usr/bin/env bash
# Installs Urumi with the Homebrew formula of a release that isn't public yet, from files in a folder. It
# replaces any urumi that Homebrew installed, so it's for CI, not for your own computer.
#
#   scripts/test-formula.sh <folder with release files and homebrew/Formula>
set -euo pipefail
RELEASE=$(cd "$1" && pwd)
export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_CLEANUP=1
brew tap-new --no-git urumi/release-test
TAP=$(brew --repository urumi/release-test)
for formula in "$RELEASE"/homebrew/Formula/*.rb; do
  sed "s#https://github.com/Ranjandas/urumi/releases/download/v[^/]*/#file://$RELEASE/#" "$formula" >"$TAP/Formula/$(basename "$formula")"
  ruby -c "$TAP/Formula/$(basename "$formula")" >/dev/null
done
brew install --formula urumi/release-test/urumi
brew test urumi/release-test/urumi
"$(brew --prefix)/bin/urumi" version
echo "The Homebrew formula works."
