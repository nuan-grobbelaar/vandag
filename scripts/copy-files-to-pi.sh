#!/usr/bin/env bash
# Copy vandag's PocketBase hooks (pb_hooks/*.pb.js only) to the Pi.
#
# usage: scripts/copy-files-to-pi.sh user@host [dest]
#   user@host  SSH target of the machine running PocketBase
#   dest       pb_hooks directory on that machine, relative to its home
#              (default: pocketbase/pb_hooks — must match the pb_hooks
#              volume mount in the PocketBase compose file)
#
# Only *.pb.js files are copied, so pb_hooks/README.md and the Go tests in
# pb_hooks/test/ never land on the server. Other apps' hooks in the remote
# directory are left untouched. Restart PocketBase afterwards.
set -euo pipefail

if [ $# -lt 1 ] || [ $# -gt 2 ]; then
  echo "usage: $0 user@host [dest]" >&2
  exit 2
fi

REMOTE="$1"
DEST="${2:-pocketbase/pb_hooks}"

# Resolve paths relative to THIS script, not the caller's CWD.
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SRC="$SCRIPT_DIR/../pb_hooks"

shopt -s nullglob
FILES=("$SRC"/*.pb.js)
if [ ${#FILES[@]} -eq 0 ]; then
  echo "no *.pb.js files in $SRC" >&2
  exit 1
fi

echo "Copying ${#FILES[@]} hook file(s) -> $REMOTE:~/$DEST/"
ssh "$REMOTE" "mkdir -p ~/$DEST"
scp "${FILES[@]}" "$REMOTE:~/$DEST/"

echo "Remote contents:"
ssh "$REMOTE" "ls ~/$DEST"
