#!/usr/bin/env bash
# Check this checkout on a real Mac: ./scripts/mac-check.sh [--full]
# Uses temporary data and a free port. It never opens, replaces or reads the
# installed BotsTeam.app or its database, and calls no model provider.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
[ "$(uname -s)" = Darwin ] || { echo "Run this on a Mac." >&2; exit 2; }
FULL=0; [ "${1:-}" = --full ] && FULL=1
GO_BIN="${GO:-$(command -v go 2>/dev/null || echo /opt/homebrew/bin/go)}"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/botsteam-check.XXXXXX")"
LOGS="$TMP/logs"; mkdir -p "$LOGS"
SERVER=""; failed=0
finish() {
    if [ -n "$SERVER" ]; then kill "$SERVER" 2>/dev/null; wait "$SERVER" 2>/dev/null; fi
    if [ "$failed" = 0 ]; then rm -rf "$TMP"; else echo; echo "Logs kept in $LOGS"; fi
}
trap finish EXIT

step() { # step <name> <command...>
    local name="$1" log="$LOGS/$(echo "$1" | tr -c 'A-Za-z0-9\n' '-').log" start=$SECONDS; shift
    if "$@" >"$log" 2>&1; then echo "PASS  $name ($((SECONDS - start))s)"; return 0; fi
    failed=1; echo "FAIL  $name ($((SECONDS - start))s)"; tail -n 15 "$log" | sed 's/^/      /'; return 1
}
# Run a signed copy, like the packaged app does, and leave the tracked file alone.
copy_engine() { cp -R resources/pi-engine "$TMP/pi-engine" && codesign --force --sign - "$TMP/pi-engine/pi"; }
engine_version() { [ "$("$TMP/pi-engine/pi" --version)" = "$(node -p 'require("./resources/pi-engine/darwin.json").version')" ]; }
start_app() {
    local port; port="$(node -e 'const s=require("net").createServer().listen(0,"127.0.0.1",()=>{console.log(s.address().port);s.close()})')"
    mkdir -p "$TMP/home/workspace"
    "$TMP/backend" -addr "127.0.0.1:$port" -db "$TMP/home/check.db" -data-dir "$TMP/home/data" \
        -workspace "$TMP/home/workspace" -pi "$TMP/pi-engine/pi" >"$LOGS/backend.log" 2>&1 &
    SERVER=$!
    for _ in $(seq 100); do
        curl -fsS --noproxy '*' "http://127.0.0.1:$port/api/health" 2>/dev/null && break
        kill -0 "$SERVER" 2>/dev/null || { cat "$LOGS/backend.log"; return 1; }
        sleep 0.1
    done
    curl -fsS --noproxy '*' --compressed -o "$TMP/index.html" "http://127.0.0.1:$port/" && grep -q '<script src="app.js"' "$TMP/index.html"
}
node_tests() { node --test scripts/*.test.cjs desktop/*.test.cjs; }

echo "macOS $(sw_vers -productVersion) $(uname -m), commit $(git rev-parse --short HEAD 2>/dev/null)"
step "Pi files match the official release" node scripts/pi-engine.cjs verify
step "Pi copy signs" copy_engine
step "Pi starts and reports its version" engine_version
step "Project checks" node scripts/checks.cjs
step "Backend builds" "$GO_BIN" build -o "$TMP/backend" .
step "App starts and serves the interface" start_app
export BOTSTEAM_PI_PATH="$TMP/pi-engine/pi"
step "Mac stays awake while working, then may sleep" "$GO_BIN" test -count=1 ./internal/keepawake
if [ "$FULL" = 1 ]; then
    step "go vet" "$GO_BIN" vet ./...
    step "All Go tests" "$GO_BIN" test -count=1 -timeout 30m ./...
else
    step "Real Pi runs" "$GO_BIN" test -count=1 -run 'BundledPi' -skip 'TransientRetry' ./internal/piruntime ./internal/engine ./internal/api .
fi
if [ -d node_modules/electron ] && [ -d node_modules/typescript ]; then
    step "Interface and desktop tests" node_tests
else
    failed=1; echo "SKIP  Interface and desktop tests: run \`npm ci\` first, then run this again"
fi
[ "$failed" = 0 ] && echo "All checks passed."
exit "$failed"
