#!/usr/bin/env bash
set -euo pipefail

# Resolve paths relative to THIS script, not the caller's CWD.
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SRC="$SCRIPT_DIR/../pb_hooks"

REMOTE="user@raspberrypi.local"
# Must match the pb_hooks volume mount in your PocketBase compose file.
DEST="pocketbase/pb_hooks"

echo "Copying $SRC/ -> $REMOTE:~/$DEST/"
ssh "$REMOTE" "mkdir -p ~/$DEST"
scp -r "$SRC/." "$REMOTE:~/$DEST/"

echo "Remote contents:"
ssh "$REMOTE" "ls -R ~/$DEST"
