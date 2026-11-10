#!/usr/bin/env bash
# One-time: create a local, self-signed code-signing identity for BotsTeam in
# the login keychain. Signing every build with the SAME identity gives the app a
# stable designated requirement, so macOS remembers "Always Allow" for the
# BotsTeam Safe Storage keychain item and keeps Screen Recording/Accessibility
# grants across rebuilds (ad-hoc builds change identity every time).
#
# This is not an Apple Developer ID: it is not notarized and macOS does not
# treat it as a trusted root (none is needed: codesign signs with it and the
# designated requirement pins this exact certificate). The private key never
# leaves the login keychain; no system trust setting or password is changed.
set -euo pipefail
NAME="${BOTSTEAM_SIGN_IDENTITY:-BotsTeam Local Signing}"
KEYCHAIN="$HOME/Library/Keychains/login.keychain-db"

if security find-identity -p codesigning "$KEYCHAIN" | grep -qF "\"$NAME\""; then
  echo "Signing identity already present: $NAME"
  exit 0
fi
if security find-certificate -c "$NAME" "$KEYCHAIN" >/dev/null 2>&1; then
  echo "A certificate named \"$NAME\" exists without its private key." >&2
  echo "Remove it in Keychain Access, then rerun this script." >&2
  exit 1
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
umask 077
cat >"$TMP/req.cnf" <<EOF
[req]
distinguished_name = dn
x509_extensions = ext
prompt = no
[dn]
CN = $NAME
[ext]
basicConstraints = critical,CA:false
keyUsage = critical,digitalSignature
extendedKeyUsage = critical,codeSigning
subjectKeyIdentifier = hash
EOF
OPENSSL=/opt/homebrew/bin/openssl
[ -x "$OPENSSL" ] || OPENSSL=openssl
"$OPENSSL" req -x509 -newkey rsa:3072 -nodes -days 3650 -config "$TMP/req.cnf" \
  -keyout "$TMP/key.pem" -out "$TMP/cert.pem" 2>/dev/null
PASS="$("$OPENSSL" rand -hex 24)"
# macOS `security import` reads only legacy PKCS#12 encryption.
LEGACY=()
"$OPENSSL" version | grep -q '^OpenSSL [3-9]' && LEGACY=(-legacy)
"$OPENSSL" pkcs12 -export "${LEGACY[@]}" -inkey "$TMP/key.pem" -in "$TMP/cert.pem" \
  -name "$NAME" -out "$TMP/id.p12" -passout "pass:$PASS"
security import "$TMP/id.p12" -k "$KEYCHAIN" -P "$PASS" -T /usr/bin/codesign >/dev/null
echo "Imported \"$NAME\" into the login keychain."
security find-identity -p codesigning "$KEYCHAIN" | grep -F "\"$NAME\"" | head -1
echo "Done. ./scripts/build-app.sh now signs with \"$NAME\"."
