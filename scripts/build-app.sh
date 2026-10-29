#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$ROOT_DIR"

# The old Swift/WK launcher remains in source, but is no longer a release entry.
echo "=== 1. Compile the existing Go backend ==="
mkdir -p build
GO_BIN="${GO:-$(command -v go 2>/dev/null || echo /opt/homebrew/bin/go)}"
"$GO_BIN" build -ldflags="-s -w" -o build/BotsTeam-backend .
# Remote SSH helper assets from the same source tree (manifest SHA-pinned; uploaded
# only after explicit per-host approval). Packaged as Contents/Resources/remote.
rm -rf build/remote
GO="$GO_BIN" ./scripts/build-remote.sh build/remote
test -f build/remote/manifest.json

PI_SOURCE="resources/pi-engine/pi"
if [ ! -f "$PI_SOURCE" ] || ! file "$PI_SOURCE" | grep -q 'Mach-O'; then
    echo "Missing standalone macOS Pi: $PI_SOURCE; refusing a PATH/npm shim." >&2
    exit 1
fi

echo "=== 2. Install locked Electron packaging tools and transpile LGPL module ==="
npm ci --no-audit --no-fund
npm run desktop:vendor
if [ -f resources/packaging/AppIcon.icns ]; then
    cp resources/packaging/AppIcon.icns build/AppIcon.icns
else
    python3 scripts/make-icon.py
fi

echo "=== 3. Package Chromium/Electron with an explicit minimal staging allowlist ==="
npm run desktop:package
APP_NAME="BotsTeam.app"
PI_BUNDLED="$APP_NAME/Contents/Resources/pi-engine/pi"
plutil -lint "$APP_NAME/Contents/Info.plist"

# Resources executables are not reliably discovered by --deep. Sign explicitly.
# Only bundled copies are changed; never modify the tracked standalone release.
echo "=== 4. Explicitly sign/verify standalone Pi and backend ==="
codesign --force --sign - --identifier com.chi.botsteam.pi "$PI_BUNDLED"
codesign --verify --strict "$PI_BUNDLED"
"$PI_BUNDLED" --version
codesign --force --sign - --identifier com.chi.botsteam.backend "$APP_NAME/Contents/Resources/BotsTeam-backend"
codesign --verify --strict "$APP_NAME/Contents/Resources/BotsTeam-backend"
test -f "$APP_NAME/Contents/Resources/remote/manifest.json"

echo "=== 5. Local ad-hoc outer signature (not notarization or TCC authorization) ==="
codesign --force --deep --sign - --identifier com.chi.botsteam "$APP_NAME"
codesign --verify --deep --strict "$APP_NAME"
codesign --verify --strict "$PI_BUNDLED"
codesign -dv --verbose=4 "$APP_NAME" 2>&1 | grep -E 'Identifier|Signature|Format|CodeDirectory'
echo "Built $ROOT_DIR/$APP_NAME — Electron/Chromium; no external Chrome/Node; existing Go/Pi/data retained."
echo "Not installed. Run ./scripts/build-dmg.sh for the drag-to-Applications image."
