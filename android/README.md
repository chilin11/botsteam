# BotsTeam for Android

A small native Java shell around **the existing server webpage**. No separate chat implementation, JavaScript bridge, runtime libraries, Compose, background service, or notification permission.

- App/package: **BotsTeam** / `com.chi.botsteam.android`
- Android 8.0+ (min SDK 26), compile/target SDK **36** (installed stable Android 16 SDK; not the installed 37 preview)
- Gradle **8.14.3**, Android Gradle Plugin **8.13.2**, Java **17**, Build Tools **36.0.0**
- Only application permission: `android.permission.INTERNET`

## Build

From the repository root on this Mac:

```sh
export JAVA_HOME=/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home
export ANDROID_HOME="$HOME/Library/Android/sdk"
cd android
./gradlew --offline --no-daemon assembleDebug assembleDebugAndroidTest testDebugUnitTest lintDebug
```

The wrapper was generated from the already-cached Gradle distribution, not copied from another application. The above command uses cached artifacts only; on another machine, install JDK 17, SDK/platform 36 and Build Tools 36.0.0, then omit `--offline` once to populate its Gradle cache. No machine-specific `local.properties` is committed.

Installable **debug-signed APK**:

```text
android/app/build/outputs/apk/debug/app-debug.apk
/Users/chi/Documents/botsteam/android/app/build/outputs/apk/debug/app-debug.apk
```

This is a development APK, not a production-signed release. Debug builds intentionally enable WebView inspection; do not use a debug APK on an untrusted/debug-accessible device. Release builds disable it through `BuildConfig.DEBUG`; configure your own release signing outside source control before distribution.

## Connection and authentication

1. Enter an HTTPS **origin**, e.g. `https://bots.example.com` or `https://bots.example.com:8443/`, and a remote access token created locally on the server.
2. Native networking posts JSON `{"token":"..."}` to `/api/remote-access/login` off the UI thread. It rejects redirects, TLS/hostname errors, non-JSON or non-remote responses, and unsafe/missing session cookies.
3. The native client validates `{csrf,remote:true}`, copies only the contract's `botsteam_remote_session` cookie into Android `CookieManager`, waits for acceptance, flushes it, and opens the origin's `/`. CSRF is not injected into JavaScript; the shared webpage obtains it normally via `/api/session`.
4. Webpage, fetch and SSE requests use WebView's same-origin cookie handling. No bearer header is added to WebView requests, and the remote token is never placed in URLs, webpage storage, logs, or a JS bridge.

The native form rejects HTTP (including localhost), userinfo, non-root paths, queries, fragments, malformed authorities and invalid ports. A trailing `/` and the default HTTPS port are normalized. Internationalized hosts should be entered in ASCII/punycode form. There is **no insecure development exception**, certificate bypass, custom trust manager, or user-installed-CA override; use a valid system-trusted HTTPS certificate.

A successful connection saves **both URL and token together** in a versioned AES-256-GCM ciphertext in app-private preferences. The key is generated in Android Keystore, with a fresh 96-bit IV per save and authenticated metadata. Inputs opt out of state saving and autofill. Backups and device transfer of app data are disabled/excluded; native credentials are not restored from a backup. WebView's session cookie uses the normal app-private WebView cookie database, not the native token preference. Device/root compromise is outside this protection.

The expected cookie is host-only, `Secure; HttpOnly; SameSite=Strict; Path=/`, with positive `Max-Age` no longer than 30 days. Incompatible cookies fail closed; unrelated response cookies are not imported. Native login has 10 s connect / 15 s read timeouts, a 30 s watchdog, a 64 KiB response limit, and at most 16 Set-Cookie headers. Requests and tasks are cancelled when the activity is destroyed.

A fresh launch shows the saved connection with a **Connect** button rather than silently sending the saved token. Browser recreation (e.g. rotation) reopens the server root with the existing cookie, not serialized WebView/form state. A same-origin 401, a session/root 403, or navigation to `/remote-login.html` returns to the native connection screen with an explanation. No token creation/rotation/reveal management is implemented in this app; the server must also hide and deny all **local token-management** UI/APIs for remote sessions.

Reconnecting replaces authentication cookies but **preserves origin-isolated webpage drafts and preferences**. Only the explicit Clear saved connection action erases website storage.

## Navigation, files and lifecycle

- **Back** navigates WebView history, then returns to the connection form. **Connection** changes/reconnects the server. Android 13+ uses the platform back dispatcher; older versions use the legacy activity callback.
- **Clear saved connection** removes the encrypted credentials and Keystore key, cookies and website storage/cache. It does not revoke server tokens or invalidate copies of a server session elsewhere; revoke those locally on the server.
- Same-origin navigation stays in-app. External HTTPS links open a separate browser, without sharing this app's WebView cookies. HTTP, `intent:`, `javascript:`, `file:`, `content:`, `data:` and other non-HTTPS navigations are blocked. Popups and browser permission prompts are not granted.
- JavaScript and DOM storage are enabled for the real webpage. File/content URL access and file-origin privileges are disabled, mixed content is blocked, Safe Browsing is enabled, and third-party cookies are disabled. TLS errors always cancel. Screen capture/recents previews are protected with `FLAG_SECURE`.
- Uploads use Android **Storage Access Framework** (`ACTION_OPEN_DOCUMENT`), accept only explicitly selected `content:` URIs (up to 32), and need no broad storage/camera permission. This does not enable general content/file URL access in WebView. Picker callbacks are cancelled on destruction/change of connection.
- Same-origin HTTPS downloads use the system **Save as** dialog (`ACTION_CREATE_DOCUMENT`) plus a native, bounded stream with the current cookie. Redirects are rejected, including same-origin ones; external/blob/data downloads are unsupported. Limit: **256 MiB / 5 minutes**, plus the same 10 s connect / 15 s read timeouts. Failed/cancelled partial documents are deleted when the document provider permits it. Do not close/change the connection while saving. No background download service or DownloadManager credential forwarding is used.
- Native form and webpage have loading, error and retry states. The layout scrolls/resizes for the keyboard and accounts for system bars/cutouts/IME insets. Cookies flush on pause. WebView is paused/resumed and destroyed with the activity; no always-on service is installed. SSE/background behavior follows Android WebView and the shared webpage, not a native background connection.

## Verification

Build, unit tests and lint:

```sh
./gradlew --offline --no-daemon assembleDebug assembleDebugAndroidTest testDebugUnitTest lintDebug
# Unit report: app/build/reports/tests/testDebugUnitTest/index.html
# Lint report: app/build/reports/lint-results-debug.html
```

Seven JVM tests cover origin normalization/rejection, navigation boundaries, secure session-cookie attributes and safe download names. The platform-only instrumentation suite additionally exercises Keystore roundtrip/random IVs/tamper rejection, the native form's HTTP rejection, hardened WebView settings, CookieManager host isolation/handoff, and native login/download request behavior, 3xx/401/403 rejection, bad schemas/cookies, size bounds and TLS failure propagation. Its HTTPS fixtures replace URL handlers **only inside the instrumentation process**; they are not a real server/TLS integration test.

For an **emulator only**, with an explicitly selected emulator serial (never run these install commands against a real device):

```sh
ADB="$ANDROID_HOME/platform-tools/adb"
SERIAL=emulator-5582
"$ADB" -s "$SERIAL" install -r app/build/outputs/apk/debug/app-debug.apk
"$ADB" -s "$SERIAL" install -r app/build/outputs/apk/androidTest/debug/app-debug-androidTest.apk
"$ADB" -s "$SERIAL" shell am instrument -w \
  com.chi.botsteam.android.test/com.chi.botsteam.android.SmokeTestRunner
```

APK inspection (JDK environment above required for `apksigner`):

```sh
"$ANDROID_HOME/build-tools/36.0.0/aapt2" dump badging app/build/outputs/apk/debug/app-debug.apk
"$ANDROID_HOME/build-tools/36.0.0/aapt2" dump xmltree app/build/outputs/apk/debug/app-debug.apk --file AndroidManifest.xml
"$ANDROID_HOME/build-tools/36.0.0/apksigner" verify --verbose --print-certs app/build/outputs/apk/debug/app-debug.apk
```

Verified here: offline debug + test APK builds; **7/7 JVM tests**; instrumentation suite on the existing API 30 ARM64 `SpeedPlay_Pixel4` emulator in read-only/no-snapshot mode; merged manifest with only INTERNET, min 26/target 36, backups and cleartext disabled; valid APK v2 Android Debug signature. Lint passes with 0 errors / 8 advisory warnings (English-only UI strings, platform Safe Browsing versus AndroidX, target 36 versus preview 37). The existing API 36 `Medium_Phone` emulator booted, but its PackageInstaller rejected installation for insufficient internal space; no AVD data was wiped or changed and both temporary emulator sessions were stopped.

**Not verified:** live server login/chat/SSE against the parent's in-progress HTTPS backend, real file upload/save provider flows, certificate-chain interoperability, API 26 or API 36 runtime behavior, or a real device. These require a reachable HTTPS deployment and/or suitable emulator space. The client intentionally does not weaken TLS/HTTP rules to make local tests pass.
