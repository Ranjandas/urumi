#!/bin/sh
# Tests docs/public/install.sh with the files of a release. To make some without publishing:
#
#   goreleaser release --snapshot --clean --skip=publish,sbom
#
# or use published ones:
#
#   gh release download --dir /tmp/release
#   scripts/test-install.sh /tmp/release [shell]
#
# Stand-ins for curl and wget serve the files from that folder, so the test needs no network
# access and works while the repository is private.
set -eu
[ $# -ge 1 ] || {
  echo "usage: $0 <folder with release files> [shell]" >&2
  exit 2
}
RELEASE=$(cd "$1" && pwd)
SH=$(command -v "${2:-sh}")
SCRIPT=$(cd "$(dirname "$0")/.." && pwd)/docs/public/install.sh
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
V=$(ls "$RELEASE" | sed -n 's/^urumi_\(.*\)_linux_amd64\.tar\.gz$/\1/p')
[ -n "$V" ] || {
  echo "no release files in $RELEASE" >&2
  exit 2
}
unset URUMI_INSTALL_DIR || true
export HOME="$T/home"
BIN="$T/bin"
mkdir -p "$HOME" "$BIN"

# Only these programs are available, which also shows that the script needs nothing else.
for tool in awk cat chmod cp cut dirname env find grep gzip head ln ls mkdir mktemp mv readlink rm \
  sed sha256sum shasum sort tail tar tr uname; do
  if p=$(command -v "$tool"); then ln -s "$p" "$BIN/$tool"; fi
done
PATH="$BIN"

fake() { # fake NAME: reads a script for a stand-in program
  rm -f "$BIN/$1"
  cat >"$BIN/$1"
  chmod +x "$BIN/$1"
}
feed() { # feed VERSION...: writes the releases feed, in the order given
  : >"$T/releases.atom"
  for v in "$@"; do
    printf '<link rel="alternate" type="text/html" href="https://github.com/Ranjandas/urumi/releases/tag/v%s"/>\n' "$v" >>"$T/releases.atom"
  done
}
fake_curl() { # fake_curl [LATEST_URL]
  latest=${1:-"https://github.com/Ranjandas/urumi/releases/tag/v$V"}
  fake curl <<X
#!/bin/sh
out= url=
while [ \$# -gt 0 ]; do
  case "\$1" in -o) out=\$2; shift ;; https://*) url=\$1 ;; esac
  shift
done
case "\$url" in
  https://api.github.com/*) exit 22 ;;
  */releases/latest) printf %s "$latest" ;;
  */releases.atom) [ -s "$T/releases.atom" ] && cp "$T/releases.atom" "\$out" ;;
  */download/v$V/*) cp "$RELEASE/\${url##*/}" "\$out" ;;
  *) exit 22 ;;
esac
X
}

die() {
  echo "FAIL: $1"
  cat "$T/out"
  exit 1
}
# Run it the way a person does: piped into a shell.
install() { "$SH" -s -- "$@" <"$SCRIPT" >"$T/out" 2>&1; }
refused() { # refused MESSAGE ARGS...: must fail, say MESSAGE and install nothing
  want=$1
  shift
  if install --prefix "$T/none" "$@"; then die "expected a failure: $want"; fi
  grep -q -- "$want" "$T/out" || die "expected message: $want"
  [ ! -e "$T/none/urumi" ] || die "installed despite: $want"
  echo "ok: refuses with '$want'"
}

fake_curl
install || die "default install"
"$HOME/.local/bin/urumi" version | grep -q "$V" || die "wrong version installed"
grep -q "not on your PATH" "$T/out" || die "expected a PATH warning"
[ -z "$(find "$HOME/.local/bin" -name 'urumi-driver-*')" ] || die "installed a plugin unasked"
echo "ok: default install"

PATH="$HOME/.local/bin:$PATH"
install --version "v$V" --with-kind --with-minikube || die "run again"
grep -q -- "Urumi $V -> $V" "$T/out" || die "expected old -> new versions"
if grep -q "Warning" "$T/out"; then die "unexpected warning"; fi
urumi version | grep "kind" | grep -q "minikube" || die "plugins not found"
[ -z "$(find "$HOME/.local/bin" -name '.*.new.*')" ] || die "left temporary files"
echo "ok: run again with both plugins"
PATH="$BIN"

URUMI_INSTALL_DIR="$T/a dir" install || die "folder with a space"
[ -x "$T/a dir/urumi" ] || die "ignored URUMI_INSTALL_DIR"
echo "ok: URUMI_INSTALL_DIR"

refused "Check that it exists" --version 0.0.0
refused "not a version" --version "../x"
refused "unknown option" --nope
# Before 1.0 there is no latest release, so the script installs the newest preview. The other
# versions are older than any real one, even the 0.0.0-SNAPSHOT-<commit> of a trial release.
fake_curl "https://github.com/Ranjandas/urumi/releases"
feed 0.0.0-0 "$V" 0.0.0-0.1
install --prefix "$T/preview" || die "install the newest preview"
"$T/preview/urumi" version | grep -q "$V" || die "did not install the newest preview"
echo "ok: no stable release installs the newest preview"
# A tag is in the feed before its files are up, and stays there if the release is withdrawn.
feed 999.0.0 "$V" 998.0.0
install --prefix "$T/unpublished" || die "skip a version without files"
"$T/unpublished/urumi" version | grep -q "$V" || die "did not skip the versions without files"
echo "ok: skips versions without files"
feed
refused "could not find the newest version"

# --preview skips the latest stable release when a preview is newer.
fake_curl "https://github.com/Ranjandas/urumi/releases/tag/v0.0.0-0"
feed "$V" 0.0.0-0
install --prefix "$T/preview2" --preview || die "install with --preview"
"$T/preview2/urumi" version | grep -q "$V" || die "--preview did not install the newest release"
echo "ok: --preview"
fake_curl

rm "$BIN/curl"
refused "curl or wget is needed"
fake wget <<X
#!/bin/sh
out= url=
while [ \$# -gt 0 ]; do
  case "\$1" in -O) out=\$2; shift ;; https://*) url=\$1 ;; esac
  shift
done
case "\$url" in
  */releases/latest) echo "  Location: https://github.com/Ranjandas/urumi/releases/tag/v$V" >&2 ;;
  */download/v$V/*) cp "$RELEASE/\${url##*/}" "\$out" ;;
  *) exit 8 ;;
esac
X
install --prefix "$T/wget" || die "install with wget"
[ -x "$T/wget/urumi" ] || die "wget did not install"
echo "ok: wget"
rm "$BIN/wget"

mkdir "$T/tampered"
cp "$RELEASE"/urumi_*.tar.gz "$T/tampered"
sed 's/^......../00000000/' "$RELEASE/checksums.txt" >"$T/tampered/checksums.txt"
GOOD=$RELEASE
RELEASE="$T/tampered"
fake_curl
refused "does not match"
RELEASE=$GOOD
fake_curl

mv "$BIN/uname" "$BIN/uname.real"
fake uname <<'X'
#!/bin/sh
if [ "$1" = -s ]; then echo Linux; else echo riscv64; fi
X
refused "no build for riscv64"
mv "$BIN/uname.real" "$BIN/uname"

mkdir -p "$T/Cellar/urumi/$V/bin"
echo '#!/bin/sh' >"$T/Cellar/urumi/$V/bin/urumi"
chmod +x "$T/Cellar/urumi/$V/bin/urumi"
ln -s "../Cellar/urumi/$V/bin/urumi" "$BIN/urumi"
refused "brew upgrade urumi"

echo "All install script tests passed."
