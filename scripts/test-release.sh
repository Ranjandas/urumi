#!/usr/bin/env bash
# Tests the files of a release on this computer, before anyone can download them: the checksum, the version,
# a scenario from start to end, and the UI in a real browser. See scripts/test-install.sh for how to get files.
#
#   scripts/test-release.sh <folder with release files> [expected version]
#
# The browser tests need Chrome, and `pnpm install` for the one that takes a scenario. Set URUMI_BROWSER_REQUIRED=1
# to fail, rather than skip them, if either is missing.
set -euo pipefail
[ $# -ge 1 ] || {
  echo "usage: $0 <folder with release files> [expected version]" >&2
  exit 2
}
RELEASE=$(cd "$1" && pwd)
WANT=${2:-}
cd "$(dirname "$0")/.."
T=$(mktemp -d)
UI=
STOP=-TERM
cleanup() {
  [ -z "$UI" ] || kill "$STOP" "$UI" 2>/dev/null || true
  [ -z "$UI" ] || wait "$UI" 2>/dev/null || true
  rm -rf "$T" || true # Windows may still hold a file
}
trap cleanup EXIT
die() {
  echo "FAIL: $1" >&2
  [ ! -s "$T/out" ] || sed -E 's/(#(boot|token)=)[^ ]*/\1.../' "$T/out" >&2
  exit 1
}

EXE=''
EXT=tar.gz
case "$(uname -s)" in
  Linux) OS=linux ;;
  Darwin) OS=darwin ;;
  # Git Bash can't ask a Windows program to stop, only end it. Waiting after a request would hang.
  *) OS=windows EXE=.exe EXT=zip STOP=-KILL ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) ARCH=amd64 ;;
  *) ARCH=arm64 ;;
esac
FILE=$(cd "$RELEASE" && ls urumi_*_"${OS}_$ARCH.$EXT") || die "no files for $OS/$ARCH in $RELEASE"
echo "Testing $FILE"

want=$(awk -v f="$FILE" '$2 == f { print $1 }' "$RELEASE/checksums.txt")
got=$( (sha256sum "$RELEASE/$FILE" 2>/dev/null || shasum -a 256 "$RELEASE/$FILE") | cut -d ' ' -f 1)
[ -n "$want" ] && [ "$got" = "$want" ] || die "the checksum of $FILE is '$got', and checksums.txt says '$want'"
echo "ok: checksum"

mkdir "$T/app" "$T/home"
if [ "$EXT" = zip ]; then
  # Git Bash has no unzip, and its tar can't read a zip. The one that comes with Windows can.
  "$(cygpath -u "$SYSTEMROOT")/System32/tar.exe" -xf "$(cygpath -w "$RELEASE/$FILE")" -C "$(cygpath -w "$T/app")"
else
  tar -xzf "$RELEASE/$FILE" -C "$T/app"
fi
URUMI="$T/app/urumi$EXE"
[ -s "$T/app/THIRD_PARTY_NOTICES.txt" ] || die "THIRD_PARTY_NOTICES.txt is missing"
[ -n "$WANT" ] || WANT=$(echo "$FILE" | sed "s/^urumi_\(.*\)_${OS}_$ARCH\..*/\1/")
"$URUMI" version --json >"$T/out" || die "urumi doesn't run"
grep -Eq "\"version\": *\"$WANT\"" "$T/out" || die "this is not version $WANT"
echo "ok: version $WANT"

# GitHub's Windows Server can't run the sandbox, and the lab's scripts need sh.
if [ "$OS" != windows ]; then
  "$URUMI" pack test ./packs/smoke-local --trust --profile exec >"$T/out" 2>&1 || die "pack test"
  echo "ok: a scenario from start to end"
fi

: >"$T/out"
URUMI_NO_DEFAULT_CATALOG=1 "$URUMI" ui --no-open --db "$T/home/urumi.db" --pack-dir ./packs >"$T/out" 2>&1 &
UI=$!
for _ in $(seq 100); do
  LINK=$(sed -n 's/^Open browser: *//p' "$T/out" | tr -d '\r')
  [ -z "$LINK" ] || break
  sleep 0.2
done
[ -n "$LINK" ] || die "urumi ui didn't start"
BASE=${LINK%%/#*}
curl -fsS "$BASE/" >"$T/index.html" || die "the page doesn't load"
ASSETS=$(grep -oE '(src|href)="/[^"]+\.(js|css)"' "$T/index.html" | cut -d '"' -f 2) || true
for kind in js css; do
  echo "$ASSETS" | grep -q "\.$kind\$" || die "the page loads no .$kind file, so the UI was not built into this file"
done
for asset in $ASSETS; do
  type=$(curl -fsS -o "$T/asset" -w '%{content_type}' "$BASE$asset") || die "$asset doesn't load"
  case "$asset:$type" in
    *.js:*javascript* | *.css:text/css*) [ -s "$T/asset" ] || die "$asset is empty" ;;
    *) die "$asset has the type '$type'" ;;
  esac
done
echo "ok: the page and its files load"

CHROME=
for c in google-chrome chromium "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  "/c/Program Files/Google/Chrome/Application/chrome.exe"; do
  if command -v "$c" >/dev/null 2>&1; then CHROME=$c && break; fi
done
if [ -z "$CHROME" ]; then
  [ -z "${URUMI_BROWSER_REQUIRED:-}" ] || die "Chrome is not installed"
  echo "skipped: the page in a browser, because Chrome is not installed"
else
  profile="$T/chrome"
  [ "$OS" != windows ] || profile=$(cygpath -w "$profile")
  "$CHROME" --headless=new --disable-gpu --no-first-run --user-data-dir="$profile" --window-size=1280,900 \
    --enable-logging=stderr --virtual-time-budget=20000 --dump-dom "$LINK" >"$T/page.html" 2>"$T/chrome.log" ||
    die "Chrome failed: $(tail -5 "$T/chrome.log")"
  # The scenario's title comes from the API, so this also needs the sign-in and the script to work.
  grep -q "Urumi CI Smoke Trial" "$T/page.html" || die "the Library doesn't list the scenario. Chrome said: $(grep CONSOLE "$T/chrome.log" | head -5)"
  if grep -E 'ERROR:CONSOLE|Uncaught|Content Security Policy' "$T/chrome.log"; then die "the page has errors"; fi
  echo "ok: the Library works in a browser, without errors"

  if [ "$OS" = windows ]; then
    echo "skipped: a scenario in the browser, because GitHub's Windows Server can't run the lab"
  elif [ -d web/node_modules/playwright-core ]; then
    node web/e2e/scenario.mjs "$URUMI" || die "a scenario in the browser"
  else
    [ -z "${URUMI_BROWSER_REQUIRED:-}" ] || die "run pnpm install first"
    echo "skipped: a scenario in the browser, because pnpm install was not run"
  fi
fi

if [ "$OS" != windows ]; then
  kill -INT "$UI"
  wait "$UI" || die "urumi ui didn't stop cleanly"
  UI=
fi
echo "All release tests passed for $OS/$ARCH."
