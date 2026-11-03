# BotsTeam for Android

A **native Android client** using Java/platform views and the existing BotsTeam HTTPS APIs. No embedded WebView, JavaScript bridge, Compose/runtime dependencies, background service, or model runtime on the phone.

- App/package: **BotsTeam** / `com.chi.botsteam.android`
- Version: **2.0-native**, versionCode **2**
- Android 8.0+ (min SDK 26), compile/target SDK **36**
- Gradle **8.14.3**, Android Gradle Plugin **8.13.2**, Java **17**, Build Tools **36.0.0**
- Only application permission: `android.permission.INTERNET`

## Native features and boundaries

- Bottom navigation for **Chats, Bots, Projects, Files and Settings**; light/dark themes and system/keyboard insets.
- Existing project conversations, new/rename/archive conversation, team or individual Bot target, and directoryless direct chat. Add existing **computer-side** folders; attach direct history to a project while retaining the selected Bot.
- Native chat timeline and Markdown subset, live SSE deltas, full terminal replies, copy, expandable tools/thinking, scoped stop, permission approvals and interactive questions.
- Project files with path filtering, source/Diff viewing, copy and **Save to phone** through the system document picker. No general file upload or remote file editor in this version.
- Models, providers, Bot configuration, skills, long-term policies and `/compact` remain on the computer. No embedded desktop Browser/CDP or Computer Use UI; those tasks still execute on the computer.

## Build

From the repository root on this Mac:

```sh
export JAVA_HOME=/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home
export ANDROID_HOME="$HOME/Library/Android/sdk"
cd android
./gradlew --offline --no-daemon assembleDebug assembleDebugAndroidTest testDebugUnitTest lintDebug
```

On another machine, install JDK 17, SDK/platform 36 and Build Tools 36.0.0, then omit `--offline` once to populate the Gradle cache. No machine-specific `local.properties` is committed.

Installable **debug-signed APK**:

```text
android/app/build/outputs/apk/debug/app-debug.apk
```

This is a development APK, **not a production-signed release**. It preserves the previous local debug signing identity so it can update that APK without uninstalling. A build signed with a different key cannot update it. Debug builds are debuggable; do not use them on an untrusted/debug-accessible device. No WebView inspection is involved.

## Connection and authentication

1. Enable remote access in the computer's local Settings. Copy its connection details, or copy the Token for manual URL/Token entry.
2. On the login page choose **Paste connection details** (one explicit clipboard read), **Enter connection details** (manual multiline paste; no cross-device clipboard required), or Android's **Share → BotsTeam** for `text/plain`. Review the normalized HTTPS server in the confirmation; confirming only fills URL/Token. Then press **Connect**. You can still enter an HTTPS **origin**, e.g. `https://bots.example.com` or `https://bots.example.com:8443/`, and a Token separately. Do not append `/api`.
3. Native networking posts JSON `{"token":"..."}` to `/api/remote-access/login` off the UI thread, validates the secure remote Cookie, then reads `/api/session` to confirm `{csrf,remote:true}`.
4. API and SSE requests use the session Cookie. Writes also send CSRF. Cookie and CSRF stay **in memory**; the raw Token is not sent again on ordinary API requests, used as Bearer, or placed in URLs/logs.

Connection details are **plain text, not a link/URI**; no credential deep link is registered:

```text
BOTSTEAM-CONNECT-1
https://bots.example.com
bt_<64 lowercase hexadecimal characters>
```

The placeholder above is not a usable Token. Exactly three fields are accepted (CRLF and surrounding whitespace allowed); malformed/extra fields, control characters, non-HTTPS origins and oversized text fail with a secret-free inline error. Import does no network I/O and does not save credentials. Cancelling leaves the current connection, form and drafts unchanged. Starting an import suppresses pending automatic restore of the old server. Shared credentials are removed from the Activity Intent rather than retained across recreation; inputs are not written to saved instance state. Editing/importing the form fences late asynchronous Keystore loads.

The form rejects HTTP (including localhost), userinfo, non-root paths, queries, fragments and invalid ports. A trailing `/` and default HTTPS port are normalized. Internationalized hosts should use ASCII/punycode. Redirects and invalid content types/schemas fail closed. TLS and hostname verification remain the platform defaults: **no certificate bypass, custom trust manager or user-installed-CA override**.

A successful login saves URL and Token together as AES-256-GCM ciphertext in app-private preferences. The key lives in Android Keystore with a fresh 96-bit IV per save and authenticated metadata. Inputs opt out of state saving and autofill. Backups/device transfer are disabled; screen capture/recents previews use `FLAG_SECURE`. Device/root compromise is outside this protection.

The expected login Cookie is host-only, `Secure; HttpOnly; SameSite=Strict; Path=/`, with positive `Max-Age` no longer than 30 days. Native login has 10 s connect / 15 s read timeouts, a 30 s watchdog, a 64 KiB response limit and at most 16 Set-Cookie headers. API JSON responses are bounded at 12 MiB, write bodies at 2 MiB, and SSE lines/events at 1 MiB. An oversized SSE event **pauses live sync with a warning**, rather than reconnecting forever or silently skipping history; task state/approvals continue polling. View affected history on the computer.

A fresh foreground launch **automatically restores an existing saved connection once**; there is no startup clipboard access. Activity recreation also restores the selected conversation/Bot/team target when already connected; it never stores a Cookie in saved state. Sharing connection text at launch suppresses login to the old server. Changing connection, a rejected login, first-load failure or a 401 returns to an editable form without automatic login retries. A 403 is reported without replaying a write or auto-reconnecting that failed SSE scope. Token creation/reveal/rotation remains local to the computer.

## Lifecycle and drafts

- **Back** returns from chat/file views to native navigation. Android 13+ uses the platform back dispatcher; older versions use the legacy callback.
- Settings can change the connection without stopping server tasks. Drafts are scoped by exact HTTPS origin/project/conversation (including Bot for direct chat), bounded to 50 entries / 128 Ki characters in app-private preferences. Drafts are **not encrypted**; oversized input remains in the live composer only. WebView-era webpage drafts/preferences are not imported or used by the native UI.
- Only **Clear saved connection**, after confirmation, removes native credentials, the Keystore key and native drafts. It invalidates pending login callbacks/saves and disables Connect while clearing. The explicit clear continues if the Activity is destroyed; late login cannot restore the cleared credentials. It does not reset the server Token, stop tasks, or revoke server sessions on other devices.
- SSE stops on pause; poll and pending reconnect callbacks are removed completely. Resume immediately reads the current scope and opens at most one stream from its in-memory projection cursor. Transient SSE disconnects back off **1/2/4/8/15/30 seconds**, capped at 30 seconds; `stream_ready` resets backoff. The chat header distinguishes **Live / Reconnecting / Failed**; a 401, 403 or event-size limit does not enter the retry loop. While foreground and live, fallback snapshots run every **15 seconds while running / 60 seconds while idle**; without live SSE they use **6 seconds**. User refreshes, writes and approval/question events can request an immediate snapshot. A fresh Activity replays events, rather than restoring a cursor without its text. There is no persistent background connection/service.
- Writes are **never automatically replayed**, including ambiguous lost responses. Failed sends preserve the exact draft; task state is read back. SSE and GET may retry. Full terminal `reply` replaces partial deltas; task and Run identities keep replayed history separate.
- File save exports the already-loaded text/Diff via `ACTION_CREATE_DOCUMENT`, without broad storage permission. Save-provider failures warn that the selected document may be incomplete. Real document-provider interoperability remains a separate acceptance check.

## Verification

The build command above runs **21 JVM tests** covering HTTPS origin/cookie/navigation boundaries, bounded UTF-8 SSE framing, strict connection-text parsing, capped backoff/reset and adaptive snapshot cadence. `node --test scripts/android-connection-regression.test.cjs` runs five Android-only source regressions (no server or emulator). The platform-only instrumentation suite covers Keystore roundtrip/random IVs/tamper rejection, native form and Markdown, Cookie/CSRF/redirect behavior, SSE cancellation/replay/terminal limits, task/Run projection, drafts, double-send prevention, approvals/questions, conversation-fenced stop, lost-write handling, keyboard geometry, files/Diff and Bot/project navigation. Focused connection/lifecycle cases cover cold restore, share/clipboard/manual confirmation and cancellation, no import login/save, stale form-load/edit/import races, invalidated encrypted-save commit, no failed-login retry, clear/login and clear/destruction races, first-load retry, pause/resume/backoff cancellation, single-stream protection, target restoration and late-attach navigation.

The HTTPS fixtures replace URL handlers **only inside the test APK/process**. They do not contact a real server, validate a real TLS chain, or consume paid model requests.

For an **emulator only**, select the serial explicitly (never run these install commands against a real device):

```sh
ADB="$ANDROID_HOME/platform-tools/adb"
SERIAL=emulator-5584
"$ADB" -s "$SERIAL" install -r app/build/outputs/apk/debug/app-debug.apk
"$ADB" -s "$SERIAL" install -r app/build/outputs/apk/androidTest/debug/app-debug-androidTest.apk
"$ADB" -s "$SERIAL" shell am instrument -w \
  com.chi.botsteam.android.test/com.chi.botsteam.android.SmokeTestRunner
```

Require **`OK: Native Android acceptance passed`**, not just the shell exit code. Use a dedicated read-only/no-snapshot emulator. Evidence is written under app-private `files/native-acceptance/`; export with `adb -s SERIAL exec-out run-as com.chi.botsteam.android tar -C files/native-acceptance -cf - .`.

For just the connection regressions, append `-e connectionOnly true` before the runner component in the instrumentation command. Require **`OK: Native Android connection acceptance passed`**. This connection-only suite passed on a dedicated API 36 read-only/no-snapshot emulator after integration; Android's share resolver also selected MainActivity for `ACTION_SEND text/plain`. The manual-entry test waits for the real AlertDialog onShow message before clicking, rather than bypassing validation. Building the test APK alone is not runtime acceptance.

APK inspection (JDK environment above required for `apksigner`):

```sh
"$ANDROID_HOME/build-tools/36.0.0/aapt2" dump badging app/build/outputs/apk/debug/app-debug.apk
"$ANDROID_HOME/build-tools/36.0.0/aapt2" dump xmltree app/build/outputs/apk/debug/app-debug.apk --file AndroidManifest.xml
"$ANDROID_HOME/build-tools/36.0.0/apksigner" verify --verbose --print-certs app/build/outputs/apk/debug/app-debug.apk
```

Native fixture acceptance has been exercised on API 30 and API 36 read-only emulators; the final lifecycle regressions are rerun on API 36. **Not verified:** live server/Cloudflare login, chat and streaming; real document-provider saves; API 26 runtime behavior; physical devices. The client does not weaken HTTPS rules to make fixture tests pass.
