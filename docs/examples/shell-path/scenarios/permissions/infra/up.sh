#!/bin/sh
# Create a folder for this session, with a script that can't run and a file anyone can read.
set -eu
WORKDIR="${TMPDIR:-/tmp}/shell-path-permissions-${URUMI_SESSION_ID}"
mkdir -p "$WORKDIR"
printf '#!/bin/sh\necho "Backup done"\n' > "$WORKDIR/backup.sh"
chmod 644 "$WORKDIR/backup.sh"
printf 'token=not-a-real-secret\n' > "$WORKDIR/notes.txt"
chmod 644 "$WORKDIR/notes.txt"
