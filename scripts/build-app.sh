#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$ROOT_DIR"
if [[ $# -gt 1 || ( $# -eq 1 && "${1:-}" != --install ) ]]; then
    echo 'Usage: scripts/build-app.sh [--install]' >&2
    exit 2
fi

# The old Swift/WK launcher remains in source, but is no longer a release entry.
echo "=== 1. Compile the existing Go backend ==="
mkdir -p build
GO_BIN="${GO:-$(command -v go 2>/dev/null || echo /opt/homebrew/bin/go)}"
# Shown in Settings and on the phone: package.json version + build time and commit
# ("+" marks a build from uncommitted changes), so same-version builds are distinguishable.
APP_VERSION="$(node -p 'require("./package.json").version')"
APP_BUILD="$(date '+%Y.%m.%d-%H%M')"
if COMMIT="$(git rev-parse --short HEAD 2>/dev/null)"; then
    git diff --quiet HEAD 2>/dev/null || COMMIT="$COMMIT+"
    APP_BUILD="$APP_BUILD · $COMMIT"
fi
echo "Version $APP_VERSION ($APP_BUILD)"
# The Pi extension ships as one generated CommonJS file; refuse a stale copy.
node scripts/build-control-extension.cjs --check
"$GO_BIN" build -ldflags="-s -w -X 'main.appVersion=$APP_VERSION' -X 'main.appBuild=$APP_BUILD'" -o build/BotsTeam-backend .
# Same native executable (and hence TCC identity) for status, consent, capture and input.
xcrun --sdk macosx clang -O2 -fobjc-arc -Wall -Wextra -Werror -mmacosx-version-min=12.0 \
    internal/computeruse/native/helper.m -framework AppKit -framework ApplicationServices \
    -framework ImageIO -weak_framework ScreenCaptureKit -o build/BotsTeam-computer-use
# Remote SSH helper assets from the same source tree (manifest SHA-pinned; uploaded
# only after explicit per-host approval). Packaged as Contents/Resources/remote.
rm -rf build/remote
GO="$GO_BIN" ./scripts/build-remote.sh build/remote
test -f build/remote/manifest.json
GO="$GO_BIN" "$GO_BIN" run ./cmd/plugin-assets -out build/plugins

# The engine is the complete official Pi release tree pinned by darwin.json:
# the executable resolves package.json and photon_rs_bg.wasm beside itself.
PI_SOURCE="resources/pi-engine/pi"
if [ ! -f "$PI_SOURCE" ] || ! node scripts/pi-engine.cjs verify; then
    echo "Standalone macOS Pi does not match resources/pi-engine/darwin.json; refusing a PATH/npm shim or a partial copy." >&2
    exit 1
fi
PI_VERSION="$(node -p 'require("./resources/pi-engine/darwin.json").version')"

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
COMPUTER_BUNDLED="$APP_NAME/Contents/Resources/BotsTeam-computer-use"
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
# Native Node add-ons shipped with the release are Mach-O code too.
while IFS= read -r -d '' NATIVE; do
    codesign --force --sign "$SIGN_ID" "$NATIVE"
    codesign --verify --strict "$NATIVE"
done < <(find "$APP_NAME/Contents/Resources/pi-engine/native" -name '*.node' -type f -print0)
BUNDLED_VERSION="$("$PI_BUNDLED" --version)"
if [ "$BUNDLED_VERSION" != "$PI_VERSION" ]; then
    echo "Bundled Pi reports '$BUNDLED_VERSION', expected pinned $PI_VERSION (package.json missing beside the executable?)" >&2
    exit 1
fi
echo "Bundled Pi $BUNDLED_VERSION"
codesign --force --sign "$SIGN_ID" --identifier com.chi.botsteam.backend "$APP_NAME/Contents/Resources/BotsTeam-backend"
codesign --verify --strict "$APP_NAME/Contents/Resources/BotsTeam-backend"
codesign --force --sign "$SIGN_ID" --identifier com.chi.botsteam.computer-use "$COMPUTER_BUNDLED"
codesign --verify --strict "$COMPUTER_BUNDLED"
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
codesign --verify --strict "$COMPUTER_BUNDLED"
codesign -dv --verbose=4 "$APP_NAME" 2>&1 | grep -E 'Identifier|Signature|Format|CodeDirectory|Authority'
codesign -d -r- "$APP_NAME" 2>&1 | grep designated
echo "Built $ROOT_DIR/$APP_NAME — Electron/Chromium; no external Chrome/Node; existing Go/Pi/data retained."
if [[ ${1:-} == --install ]]; then
    exec /usr/bin/python3 scripts/install-mac.py install
fi
echo "Not installed. To upgrade after quitting BotsTeam: /usr/bin/python3 scripts/install-mac.py install"
