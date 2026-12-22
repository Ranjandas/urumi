#!/bin/sh
# Install or upgrade Urumi on Linux or macOS.
#
#   curl -fsSL https://urumi.dev/install.sh | sh
#   curl -fsSL https://urumi.dev/install.sh | sh -s -- --with-kind
#   curl -fsSL https://urumi.dev/install.sh | sh -s -- --preview
#
# Everything is in functions, and main runs on the last line, so a download that is cut off
# does nothing.
set -eu

REPO="https://github.com/Ranjandas/urumi"
API="https://api.github.com/repos/Ranjandas/urumi/releases"

usage() {
  cat <<'USAGE'
Install or upgrade Urumi.

Options:
  --version <version>  Install this version instead of the latest, such as 1.0.0
  --preview            Install the newest release, even if it is a preview.
                       Until there is a stable release, the script does this anyway.
  --prefix <folder>    Put the program in this folder (default: ~/.local/bin).
                       You can also set URUMI_INSTALL_DIR.
  --with-kind          Also install the driver plugin for kind (Kubernetes) labs
  --with-minikube      Also install the driver plugin for minikube (virtual machine) labs
  -h, --help           Show this help
USAGE
}

say() { printf '%s\n' "$*"; }
warn() { printf 'Warning: %s\n' "$*" >&2; }
fail() {
  printf 'Error: %s\n' "$*" >&2
  exit 1
}
have() { command -v "$1" >/dev/null 2>&1; }

# download URL FILE
download() {
  if have curl; then
    curl -fsSL --proto '=https' --tlsv1.2 -o "$2" "$1"
  else
    wget -q -O "$2" "$1"
  fi
}

# Prints the latest release version. The redirect is not rate limited, so the API is only a fallback.
latest_version() {
  if have curl; then
    url=$(curl -fsSLI --proto '=https' --tlsv1.2 -o /dev/null -w '%{url_effective}' "$REPO/releases/latest" 2>/dev/null || true)
  else
    url=$(wget -S --spider "$REPO/releases/latest" 2>&1 | sed -n 's/.*[Ll]ocation: *\([^ ]*\).*/\1/p' | tail -n 1)
  fi
  case "$url" in
    */releases/tag/v*) printf '%s\n' "${url##*/tag/v}" | tr -d '\r' ;;
    *)
      download "$API/latest" "$TMP/latest.json" 2>/dev/null || return 1
      sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p' "$TMP/latest.json" | head -n 1
      ;;
  esac
}

# Prints the highest version that has files, previews included, and leaves its checksums in $TMP. The feed
# also lists tags without a release: one that is still being tested, or that was withdrawn.
newest_version() {
  for v in $(all_versions | head -n 10); do
    if download "$REPO/releases/download/v$v/checksums.txt" "$TMP/checksums.txt" 2>/dev/null; then
      printf '%s\n' "$v"
      return 0
    fi
  done
  return 1
}

# Prints every version, the highest first. GitHub's latest release skips previews, so this reads the
# releases feed, which is not rate limited, and then the API.
all_versions() {
  { download "$REPO/releases.atom" "$TMP/releases.atom" 2>/dev/null &&
    tags=$(sed -n 's/.*\/releases\/tag\/v\([^"<]*\).*/\1/p' "$TMP/releases.atom") &&
    [ -n "$tags" ]; } ||
    { download "$API?per_page=50" "$TMP/releases.json" 2>/dev/null &&
      tags=$(sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p' "$TMP/releases.json"); } ||
    return 1
  # Sort by major, minor and patch, and put 1.0.0-rc.1 before 1.0.0.
  printf '%s\n' "$tags" | awk -F. '/^[0-9]+\.[0-9]+\.[0-9]+/ {
    core = $0; sub(/[-+].*/, "", core); split(core, n, ".")
    pre = substr($0, length(core) + 1); sub(/\+.*/, "", pre)
    printf "%09d.%09d.%09d.%d%s %s\n", n[1], n[2], n[3], (pre == ""), pre, $0
  }' | sort -r | cut -d ' ' -f 2
}

sha256_of() {
  if have sha256sum; then
    sha256sum "$1" | cut -d ' ' -f 1
  else
    shasum -a 256 "$1" | cut -d ' ' -f 1
  fi
}

# Follows symlinks, such as Homebrew's /usr/local/bin/urumi. readlink -f is not on older macOS.
resolve_link() {
  file=$1
  hops=0
  while [ -L "$file" ] && [ "$hops" -lt 20 ]; do
    link=$(readlink "$file")
    case "$link" in
      /*) file=$link ;;
      *) file=$(dirname "$file")/$link ;;
    esac
    hops=$((hops + 1))
  done
  printf '%s\n' "$file"
}

# Prints the version of the urumi program at $1, or nothing.
version_of() {
  if [ -x "$1" ]; then
    "$1" version 2>/dev/null | sed -n 's/^Urumi: *v\{0,1\}\([^ ]*\).*/\1/p' | head -n 1
  fi
}

# fetch_program NAME: downloads, verifies and unpacks NAME into $TMP.
fetch_program() {
  archive="$1_${VERSION}_${OS}_${ARCH}.tar.gz"
  say "Downloading $archive"
  download "$REPO/releases/download/v$VERSION/$archive" "$TMP/$archive" ||
    fail "could not download $archive. Check that version $VERSION exists: $REPO/releases"
  want=$(awk -v f="$archive" '$2 == f || $2 == "*" f { print $1; exit }' "$TMP/checksums.txt")
  [ -n "$want" ] || fail "checksums.txt has no entry for $archive. Nothing was installed."
  got=$(sha256_of "$TMP/$archive")
  [ "$got" = "$want" ] || fail "the checksum of $archive does not match. Nothing was installed.
  expected $want
  got      $got"
  tar -xzf "$TMP/$archive" -C "$TMP" "$1" || fail "could not unpack $archive"
  chmod 755 "$TMP/$1"
}

# place NAME: moves NAME into $DIR in one step, so that a running copy is never half written.
place() {
  STAGED="$DIR/.$1.new.$$"
  cp "$TMP/$1" "$STAGED" && mv -f "$STAGED" "$DIR/$1" || fail "could not write $DIR/$1"
  STAGED=""
}

cleanup() {
  [ -z "${STAGED:-}" ] || rm -f "$STAGED"
  [ -z "${TMP:-}" ] || rm -rf "$TMP"
}

main() {
  VERSION=""
  DIR=${URUMI_INSTALL_DIR:-}
  PLUGINS=""
  PREVIEW=""
  TMP=""
  STAGED=""

  while [ $# -gt 0 ]; do
    case "$1" in
      --version | --prefix)
        [ $# -ge 2 ] && [ -n "$2" ] || fail "$1 needs a value"
        if [ "$1" = --version ]; then VERSION=$2; else DIR=$2; fi
        shift 2
        ;;
      --version=*) VERSION=${1#*=}; shift ;;
      --prefix=*) DIR=${1#*=}; shift ;;
      --preview) PREVIEW=1; shift ;;
      --with-kind | --with-minikube) PLUGINS="$PLUGINS ${1#--with-}"; shift ;;
      -h | --help) usage; exit 0 ;;
      *) usage >&2; fail "unknown option: $1" ;;
    esac
  done
  if [ -z "$DIR" ]; then
    [ -n "${HOME:-}" ] || fail "HOME is not set. Choose a folder with --prefix."
    DIR="$HOME/.local/bin"
  fi

  case "$(uname -s)" in
    Linux) OS=linux ;;
    Darwin) OS=darwin ;;
    *) fail "this script supports Linux and macOS, not $(uname -s). See $REPO/releases" ;;
  esac
  case "$(uname -m)" in
    x86_64 | amd64) ARCH=amd64 ;;
    aarch64 | arm64) ARCH=arm64 ;;
    *) fail "there is no build for $(uname -m). Urumi supports x86-64 and ARM64." ;;
  esac

  have curl || have wget || fail "curl or wget is needed"
  have tar || fail "tar is needed"
  have sha256sum || have shasum || fail "sha256sum or shasum is needed to verify the download"

  if current=$(command -v urumi 2>/dev/null); then
    case "$(resolve_link "$current")" in
      */Cellar/* | */homebrew/* | */.linuxbrew/*)
        fail "Urumi is already installed with Homebrew ($current).
To upgrade it, run: brew upgrade urumi"
        ;;
    esac
  fi

  trap cleanup EXIT
  trap 'exit 1' HUP INT TERM
  TMP=$(mktemp -d "${TMPDIR:-/tmp}/urumi-install.XXXXXX")

  if [ -z "$VERSION" ] && [ -z "$PREVIEW" ]; then
    VERSION=$(latest_version) || VERSION=""
    # Until 1.0 every release is a preview, so there is no latest release to find.
    [ -n "$VERSION" ] || PREVIEW=1
  fi
  if [ -z "$VERSION" ]; then
    VERSION=$(newest_version) || VERSION=""
    [ -n "$VERSION" ] || fail "could not find the newest version. Choose one with --version, from $REPO/releases"
  fi
  VERSION=${VERSION#v}
  case "$VERSION" in
    *[!0-9A-Za-z.+-]* | "") fail "not a version: $VERSION" ;;
  esac

  mkdir -p "$DIR" 2>/dev/null && [ -w "$DIR" ] ||
    fail "cannot write to $DIR. Choose another folder with --prefix, or run the script with sudo."
  DIR=$(cd "$DIR" && pwd)
  [ ! -d "$DIR/urumi" ] || fail "$DIR/urumi is a folder. Choose another folder with --prefix."

  old=$(version_of "$DIR/urumi")
  if [ -n "$old" ]; then
    say "Urumi $old -> $VERSION ($OS/$ARCH) in $DIR"
  else
    say "Installing Urumi $VERSION ($OS/$ARCH) in $DIR"
  fi
  case "$VERSION" in
    0.* | *-*) say "This is a preview: the scenario format may still change. Release notes: $REPO/releases/tag/v$VERSION" ;;
  esac

  download "$REPO/releases/download/v$VERSION/checksums.txt" "$TMP/checksums.txt" ||
    fail "could not download the checksums for version $VERSION. Check that it exists: $REPO/releases"
  # Verify everything before changing anything.
  fetch_program urumi
  for plugin in $PLUGINS; do fetch_program "urumi-driver-$plugin"; done
  place urumi
  for plugin in $PLUGINS; do place "urumi-driver-$plugin"; done

  say ""
  "$DIR/urumi" version || fail "installed $DIR/urumi, but it does not run on this computer"
  say ""

  for plugin in kind minikube; do
    case " $PLUGINS " in
      *" $plugin "*)
        [ ! -e "${HOME:-}/.urumi/plugins/urumi-driver-$plugin" ] ||
          warn "there is another $plugin plugin in ~/.urumi/plugins. Delete it so that only the new one is used."
        ;;
      *)
        [ ! -e "$DIR/urumi-driver-$plugin" ] ||
          warn "the $plugin plugin in $DIR was not changed. Add --with-$plugin to upgrade it too."
        ;;
    esac
  done
  case ":$PATH:" in
    *":$DIR:"*)
      found=$(command -v urumi 2>/dev/null || true)
      [ "$found" = "$DIR/urumi" ] || warn "typing urumi runs $found, not the copy in $DIR."
      ;;
    *)
      warn "$DIR is not on your PATH. Add this line to your shell's startup file, such as ~/.profile or ~/.zshrc:
  export PATH=\"$DIR:\$PATH\""
      ;;
  esac
  say "Done. Start Urumi with: urumi ui"
}

main "$@"
