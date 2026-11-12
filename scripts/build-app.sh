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
GO="$GO_BIN" "$GO_BIN" run ./cmd/plugin-assets -out build/plugins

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

# Stable local identity (scripts/make-signing-identity.sh) when available, so
# Keychain "Always Allow" and Screen Recording/Accessibility grants survive
# rebuilds. Without it (CI, other Macs) fall back to ad-hoc signing.
SIGN_NAME="${BOTSTEAM_SIGN_IDENTITY:-BotsTeam Local Signing}"
SIGN_ID="-"
if [ "${BOTSTEAM_ADHOC:-0}" != "1" ] && security find-identity -p codesigning 2>/dev/null | grep -qF "\"$SIGN_NAME\""; then
    SIGN_ID="$SIGN_NAME"
fi
echo "Signing identity: $([ "$SIGN_ID" = "-" ] && echo "ad-hoc (run ./scripts/make-signing-identity.sh once for a stable identity)" || echo "$SIGN_ID")"

# Resources executables are not reliably discovered by --deep. Sign explicitly.
# Only bundled copies are changed; never modify the tracked standalone release.
echo "=== 4. Explicitly sign/verify standalone Pi and backend ==="
codesign --force --sign "$SIGN_ID" --identifier com.chi.botsteam.pi "$PI_BUNDLED"
codesign --verify --strict "$PI_BUNDLED"
"$PI_BUNDLED" --version
codesign --force --sign "$SIGN_ID" --identifier com.chi.botsteam.backend "$APP_NAME/Contents/Resources/BotsTeam-backend"
codesign --verify --strict "$APP_NAME/Contents/Resources/BotsTeam-backend"
test -f "$APP_NAME/Contents/Resources/remote/manifest.json"
# The generated index drives signing as well as installation and validation.
while IFS= read -r relative; do
    HELPER="$APP_NAME/Contents/Resources/plugins/$relative"
    codesign --force --sign "$SIGN_ID" --identifier com.chi.botsteam.plugin-helper "$HELPER"
    codesign --verify --strict "$HELPER"
done < <(node -e 'const x=require("./build/plugins/bundled.json"); for(const p of x.packages) console.log(p.id+"/"+p.command)')

echo "=== 5. Outer signature (local identity or ad-hoc; not notarization or TCC authorization) ==="
codesign --force --deep --sign "$SIGN_ID" --identifier com.chi.botsteam "$APP_NAME"
codesign --verify --deep --strict "$APP_NAME"
codesign --verify --strict "$PI_BUNDLED"
codesign -dv --verbose=4 "$APP_NAME" 2>&1 | grep -E 'Identifier|Signature|Format|CodeDirectory|Authority'
codesign -d -r- "$APP_NAME" 2>&1 | grep designated
echo "Built $ROOT_DIR/$APP_NAME — Electron/Chromium; no external Chrome/Node; existing Go/Pi/data retained."
echo "Not installed. Run ./scripts/build-dmg.sh for the drag-to-Applications image."
