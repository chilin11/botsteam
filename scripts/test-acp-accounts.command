#!/bin/bash
# Launch only the separate macOS account-pool test build, never the production DB.
set -eu
umask 077
root=$(cd "$(dirname "$0")/.." && pwd)
app="$root/build/acp-account-test/BotsTeam.app"
[[ -x "$app/Contents/MacOS/BotsTeam" ]] || { echo 'Build the ACP account test app first.' >&2; exit 1; }
profile="$HOME/Library/Application Support/BotsTeam ACP Account Test"
mkdir -p "$profile"
# Electron's single-instance lock is scoped to this isolated data directory.
exec env BOTSTEAM_DATA_HOME="$profile" BOTSTEAM_ADDR=127.0.0.1:18197 BOTSTEAM_REMOTE_DEBUG_PORT= "$app/Contents/MacOS/BotsTeam"
