# BotsTeam for Android

A **native Android client** using Java/platform views and the existing BotsTeam HTTPS APIs. No embedded WebView, JavaScript bridge, Compose/runtime dependencies, background service, or model runtime on the phone.

- App/package: **BotsTeam** / `com.chi.botsteam.android`
- Version: **3.19-native**, versionCode **22**
- Android 8.0+ (min SDK 26), compile/target SDK **36**
- Gradle **8.14.3**, Android Gradle Plugin **8.13.2**, Java **17**, Build Tools **36.0.0**
- Permissions: `android.permission.INTERNET` and `ACCESS_NETWORK_STATE` (foreground network-change callback only)

## Native features and boundaries

- **Sidebar drawer:** menu, edge swipe or Back opens **Recent / Projects / Bots**. Recent is the default; the phone remembers the last tab. `/api/conversations/recent` ranks chats by work, not views, and opens the original scope without creating a chat. Projects retains nested conversations and creation controls. Bots shows only members reported as running across all projects; search by name or model to open an idle member. Without host activity details, status is unknown. Avatars, models and Fast controls remain on member rows; Files and Settings stay below the list.
- **Settings → Models & roles:** choose each Bot's default model/reasoning, availability, Pi auto-compaction and fallback model. Global defaults do not replace conversation model overrides or change live runs. Fallback GPT Fast appears only when the computer reports support; a lost save is not replayed. Older computers omit controls they do not advertise. Disabled members remain visible in history.
- **Phone settings:** Appearance groups theme and separate chat/code text sizes with a live preview and reset. Chat & interaction puts long-reply folding, inline round usage and haptics on one screen. Background tasks always retains usage details. Android 13+ offers the system per-app language picker. Phone settings never change the connected computer.
- Chat with a floating header (menu circle, title pill = conversation · project/target, a thin running ring while this chat has live work, ⋯ menu) and a floating composer pill. The user request is a right-aligned grey bubble; Bot speech is plain full-width text, with a small avatar + name line in team chats. Consecutive tool calls of a Run fold into one grey row between paragraphs ("Ran 3 commands, edited 2 files") with +added/−removed chips only when the events carry real line counts; each stretch of thinking stays in event order between speech, tool groups and follow-ups. Tap a thinking row to expand just that segment; its time is the first recorded event time, shown in local time when available. Tool rows open the **execution details** sheet, where thinking and tool calls keep the same order (tool target, real exit code, expandable parameters/result). Native Markdown (code blocks, tables, lists, quotes, links that always confirm the full URL), copy, long member replies clamped with **Show full reply**.
- **Token usage:** settled rounds keep total tokens (decimal K/M/B) and cache rate = cache read ÷ (input + cache read + cache write). When measured, the collapsed report also shows output **tok/s**: matched output tokens divided by summed model response seconds, not total task time. Incomplete speed coverage is labeled partial; old or unsupported records do not get an invented speed. Tap the line to open the per-Bot breakdown. The source remains `GET /api/tasks/{root}/conversation-usage`, with a per-round `/usage` fallback on older hosts; the phone never sums historical rounds.
- **Background tasks** (running ring or ⋯; drag the handle down to dismiss) keeps conversation usage above the rounds. Inside each round, the vertical execution pipeline groups tasks by real `team_plan` dependencies. Expand a step to see task titles, Bots, statuses and elapsed time. Running tasks keep their run-fenced stop button. Stages never show or fetch token estimates. **Bot usage this round** follows the pipeline: the newest card opens its breakdown by default, ranked by reported Bot tokens, with model and cache rate. Share bars appear only for complete, nonzero round totals. Older rounds can be expanded individually; the chat usage link jumps directly to the selected breakdown.
- **Download to phone:** when a settled Bot reply names an APK, ZIP or other build output in the project, tap its download row below the reply (also visible when the text is folded). Pick a destination in Android’s system save dialog. Repeated references share one action. This saves the original file; it does not install an APK.
- **Recovery:** the latest failed, interrupted or explicitly cancelled main turn offers Continue / Adjust. Recovery is manual and revision-fenced. A live model retry, unconfirmed remote cleanup, Loop iteration or already-replaced task is not another opportunity to start the work.
- **Haptics:** light selection ticks, acknowledged-action confirmation and failed-action rejection, with a phone-local **Settings → Chat & interaction → Haptic feedback** switch. Always respects system haptics; no vibration permission. Stop/deny/cancel are not error vibrations, and send confirmation waits for the server ACK (Steer ACK means queued, not delivered). Streaming, polling and history replay stay silent.
- Composer island: target chip (Team/Bot with avatar; a project conversation opens with the same target as the desktop app: your explicit choice on the phone, else the newest round — a single-Bot round keeps that Bot, otherwise Team), model chip (read-only info), project permission chip and workspace chip (the row scrolls sideways on a narrow phone rather than truncating the permission chip), round send button, a running strip with a visible **Stop**, approvals/questions above the input, and a Codex-style workspace line (hidden while the keyboard is up). The app reopens the last conversation/Bot on the same server; the saved view holds IDs only and is removed with **Clear saved connection**.
- Existing project conversations, new/rename/archive conversation, team or individual Bot target, and directoryless direct chat. Browse/filter existing **computer-side** folders or **New folder → Use this folder**; attach direct history while retaining the Bot and migration confirmation. New folders are single-level, never overwrite existing entries and require the updated computer backend (`can_create` capability); old versions still support existing-folder selection/manual paths. A lost creation response is never retried: inspect the parent first.
- **Follow-ups while running:** on a steerable root, Send posts to the current root's `/steer`. This includes a coordinator waiting for members. During an active ACP run, Send queues a new turn for the same team or Bot instead; a mismatched target keeps the draft. Durable steer receipts distinguish queued, delivered and unconfirmed instructions. Switching a running direct chat to Team confirms a stop/readback/handover first. Loop conversations remain read-only; Stop stays separate.
- Workbench panel: project files with path filtering, source with line numbers / colored Diff, copy and **Save to phone** through the system document picker. No general file upload or remote file editor in this version.
- **Project permission mode** (as the desktop app): a shield chip between the model and workspace chips shows the saved mode — Ask / Edits / Trusted (amber) / Custom, `…` while reading, **Permissions unavailable** when the read failed (tap to retry); hidden for a directoryless direct chat. It opens **Project permissions**: the project root, the three desktop presets with the saved one checked, a read-only **Custom permissions** row listing the granted capabilities when the saved list matches no preset, and **Custom capabilities & revoke…** with the 11 desktop capabilities, **Save project permissions** and **Revoke all grants**. `POST /api/permission-policy` replaces the whole list; only a list that adds a capability asks for the desktop confirmation, downgrades save directly. The chip and the checked row change only after the computer answered; a save whose answer was lost is read back, never resent. The policy is read on entering a project chat, on return to foreground, on opening the sheet and after a **Project**-scoped approval. Loop and archived conversations can view but not change it.
- **SSH reconnect for existing remote projects:** the workspace chip of an SSH project carries a status dot (green connected / amber connecting / red not connected / grey unknown) and opens a **Workspace** sheet (host, state, **Reconnect SSH**, **Workspace files**). While not connected, one slim **SSH not connected · Reconnect** strip sits above the composer, and a round that failed with "SSH not connected" gets **Reconnect SSH · Continue** (the phone has no task-continue action: after reconnecting it asks you to send the message again). Reconnect is one explicit request per tap — never an automatic loop — and its outcome is handled on the phone: a missing/rejected credential opens a one-off secret sheet (SSH login password or private-key passphrase), a first-time host key shows target, algorithm and the full fingerprint with **Trust & continue / Reject**, a **changed** host key can only be rejected on the phone (verify it on the computer), a helper install shows its private directory with **Install & continue / Cancel**, and an unavailable computer-side credential vault offers a this-session-only credential or Retry. **Managed sudo prompts** of the current project appear as inbox cards with **Enter password / Cancel**. Secrets are typed into a password field with no suggestions, IME learning or autofill, are sent once to the computer, cleared from the field on submit and never written to drafts, preferences, saved state or logs. Connection state is refreshed with the existing scope refresh (no extra poller); only an in-progress reconnect polls its connection every ~700 ms for at most a minute and stops on pause or navigation.
- **Remote projects from the phone:** sidebar `+` → *Remote host (SSH)* lists the hosts saved on the computer, connects one with the computer's saved credentials (first host key, first helper install and a missing password are explicit choices on the phone; a changed host key can only be rejected), browses remote folders (hidden ones on request, typed path), creates a single new remote folder and opens it as a remote project (`/api/ssh/connections/{id}/directories[/create]`, `/api/projects/open-remote`). Each write is sent once; adding new hosts stays on the computer.
- **Wide content:** Markdown tables of up to a few columns fit the phone width (narrow columns keep their width, wide ones share the rest and wrap); wider tables and long code lines scroll sideways with a fading edge and scrollbar; code blocks have **Copy**. Long settled replies (main Bot included) fold with **Show full reply / Collapse**; streaming answers never fold.
- **GPT Fast:** a bolt beside GPT Bots in the sidebar writes `fast_mode` once per tap and lights up (filled amber) only after the computer confirms; non-Responses wires show it disabled, non-GPT Bots show none (same rule as `web/bot-fast.js`).
- Provider credentials, Antigravity accounts, skills, full role prompts, MCP installation and model execution remain on the computer, as do **creating SSH hosts, passwordless-login setup and accepting a changed host key**. No embedded desktop Browser/CDP or Computer Use UI; those tasks still execute on the computer. See [mobile coding experience audit](../docs/design/mobile-coding-experience.md) for remaining gaps and priorities.

## Android 3.19 / matching desktop backend

- Foreground and network recovery wait for a fresh task snapshot before enabling Send/Stop; approval decisions also require a fresh inbox. Completed task state and current draft selection are restored independently. Do not automatically replay ambiguous writes.
- A new task carries a random, private-to-this-connection submission ID stored before sending. After a lost HTTP response, the phone checks the resulting task ID with a read-only request, including after Activity recreation. It only removes the original matching draft upon a verified receipt. Older desktop builds accept the message normally but cannot recover a lost receipt by ID. A missing receipt is unconfirmed, not proof that work never started.
- The existing SSE endpoint accepts `mobile=1` on the matching backend. It retains event IDs, bounds large tool previews and marks other oversized events as gaps without losing later events. Get retained command stdout from execution details. An older desktop keeps its existing framing limit and may pause the stream on a very large event.
- In the composer, a system paste of at least 32 KiB UTF-8 becomes a removable local text chip (up to 2 MiB per paste). Sending uploads it as a normal attachment; no upload on paste. Use **Next turn** to explicitly queue instead of guiding the running turn. Pasted attachments are in memory until sent, like other native attachment drafts.
- ⋯ → **Export chat as Markdown** saves visible user/main Bot speech and marks unconfirmed completion. It does not silently export an incomplete/truncated or still-running chat and does not include thinking or tool logs. **Latest turn changes** shows retained write/delivery records and historical diffs, never substitutes live Git or current file contents.
- The phone pairing entry exposes scanner help and the code form; scanning uses the phone camera and existing expiring deep link, without adding a camera permission. The desktop says **Paired**, not **Connected**, until the phone confirms the workspace is available.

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

User steps (see [docs/ANDROID.md](../docs/ANDROID.md)): on the computer, Settings → Remote access → **Show pairing QR code** (one confirmation turns on remote access and same‑Wi‑Fi access when needed); scan with the phone camera → **Open in the BotsTeam App** → **Pair and connect**. The `botsteam://pair` link is confirmed before redeeming its one-time code for this phone's own Token.

1. **Manual entry** (can't scan): type the computer address and the 6-digit code. `SecurityRules.typedOrigin` accepts a bare private IPv4 (`192.168.1.5` → `http://192.168.1.5:8099`, default port 8099 when omitted) or a bare host name (`bots.example.com` → `https://…`); an explicit scheme is validated as typed, public IPs never become cleartext. A 6-digit code is redeemed through pairing first; a Token signs in directly (HTTPS only).
2. **Shared Token fallback**: **Other way: paste connection details** (one explicit clipboard read; opens manual multiline entry when nothing valid is copied) or Android's **Share → BotsTeam** for `text/plain`. Review the normalized HTTPS server in the confirmation; confirming only fills URL/Token. Then press **Connect**. Do not append `/api`.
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

The expected login Cookie is host-only, `Secure; HttpOnly; SameSite=Strict; Path=/`, with positive `Max-Age` no longer than 30 days. Native login has 10 s connect / 15 s read timeouts, a 30 s watchdog, a 64 KiB response limit and at most 16 Set-Cookie headers. API JSON responses are bounded at 12 MiB, write bodies at 2 MiB, and SSE lines/events at 1 MiB. The JSON body of a rejected (4xx/5xx, never 401/403) answer is kept only up to 64 KiB so a structured outcome such as an SSH reconnect decision can be read; `POST /api/ssh/reconnect` alone uses a 75 s read timeout because the computer may hold that attempt for up to a minute. An oversized SSE event **pauses live sync with a warning**, rather than reconnecting forever or silently skipping history; task state/approvals continue polling. View affected history on the computer.

A fresh foreground launch **automatically restores an existing saved connection once**; there is no startup clipboard access. Activity recreation also restores the selected conversation/Bot/team target when already connected; it never stores a Cookie in saved state. Sharing connection text at launch suppresses login to the old server. Changing connection, a rejected login, first-load failure or a 401 returns to an editable form without automatic login retries. A 403 is reported without replaying a write or auto-reconnecting that failed SSE scope. Token creation/reveal/rotation remains local to the computer.

## Lifecycle and drafts

- **Back** closes a workbench panel (file → files → chat); from chat it opens the sidebar, and Back again with that sidebar leaves the app. A sidebar opened from the menu button is closed by Back. Android 13+ uses the platform back dispatcher; older versions use the legacy callback.
- Settings can change the connection without stopping server tasks. Drafts are scoped by exact HTTPS origin/project/conversation (including Bot for direct chat), bounded to 50 entries / 128 Ki characters in app-private preferences. Drafts are **not encrypted**; oversized input remains in the live composer only. WebView-era webpage drafts/preferences are not imported or used by the native UI.
- Only **Clear saved connection**, after confirmation, removes native credentials, the Keystore key and native drafts. It invalidates pending login callbacks/saves and disables Connect while clearing. The explicit clear continues if the Activity is destroyed; late login cannot restore the cleared credentials. It does not reset the server Token, stop tasks, or revoke server sessions on other devices.
- SSE stops on pause; poll and pending reconnect callbacks are removed completely. Resume immediately reads the current scope and opens at most one stream from its in-memory projection cursor. Transient SSE disconnects back off **1/2/4/8/15/30 seconds**, capped at 30 seconds; `stream_ready` resets backoff. The chat header distinguishes **Live / Reconnecting / Failed**; a 401, 403 or event-size limit does not enter the retry loop. While foreground and live, fallback snapshots run every **15 seconds while running / 60 seconds while idle**; without live SSE they use **6 seconds**. User refreshes, writes and approval/question events can request an immediate snapshot. A fresh Activity replays events, rather than restoring a cursor without its text. There is no persistent background connection/service.
- Ordinary project chats request the selected conversation's tasks and events, including all members. The current project keeps up to three in-memory transcripts, each with its own replay cursor. Direct/Loop views keep their project-wide stream; older computers that ignore the filter still work. The sidebar reads project-wide running members separately when shown. Approvals and questions are independent project reads: a slow or failed read does not hold up messages, and unverified cards stay visible but cannot be submitted until checked again.
- Writes are **never automatically replayed**, including ambiguous lost responses. Failed sends preserve the exact draft; task state is read back. SSE and GET may retry. Full terminal `reply` replaces partial deltas; task and Run identities keep replayed history separate.
- File save exports the already-loaded text/Diff via `ACTION_CREATE_DOCUMENT`, without broad storage permission. Save-provider failures warn that the selected document may be incomplete. Real document-provider interoperability remains a separate acceptance check.

## Verification

Redesign screenshots (emulator only, offline): start a fixture HTTP server on the Mac bound to 127.0.0.1, then run the instrumentation with `-e shots day|night -e lang zh|en -e origin http://10.0.2.2:PORT` (set the app locale first with `adb shell cmd locale set-app-locales com.chi.botsteam.android --locales zh-CN`). It walks connect → drawer → team chat → background tasks → details → settings (theme switch in place) → files/source/Diff → inbox and writes PNGs to app-private `files/native-acceptance/shots/`. It never contacts a real backend.

The JVM suite covers portable folder-name and UTF-8 limits, Steer root/run fencing and no replay, the desktop-parity rules in `DesktopParityTest`, Loop/workflow presentation, token arithmetic, connection security, SSH state and the new reading preferences. `node --test scripts/android-connection-regression.test.cjs` runs five Android source regressions. The full native fixture suite adds connection/lifecycle/drafts, keyboard and scroll geometry, approvals/questions/stop, files/Diff, SSH decisions, folder creation, conversation model CAS, attachments, and chat actions. `MobileProjectionChecks` verifies replay ordering and haptic contracts with a View probe, not physical vibration.

The HTTPS fixtures replace URL handlers **only inside the test APK/process**. They do not contact a real server, validate a real TLS chain, or consume paid model requests.

For focused chat-read acceptance, run the instrumentation on a disposable English-language emulator with `-e chatRead scoped` and again with `-e chatRead legacy`. The fixtures exercise a stalled questions read, partial failure/recovery without a stale write, A → B → A replay cursors, and sidebar tasks outside the open chat.

For the phone settings and Bot defaults flow, use `-e settings true`. On a Chinese-language emulator also pass `-e localization zh`. Require `OK: Native Android settings acceptance passed`; it exercises independent preview sizes, local display toggles, retained drafts, Bot-scoped model/compaction writes and a lost fallback Fast receipt without replay.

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

Run the ordinary acceptance suite with English as the emulator app language. For localization coverage on API 33+, set the app language with `"$ADB" -s "$SERIAL" shell cmd locale set-app-locales com.chi.botsteam.android --locales zh`, then append `-e localization zh` before the runner component. Repeat with `en` for both arguments. Require `OK: Native Android localization passed: zh` and `…: en`; these fixture checks cover the roster, chat authors, workflow steps, search results and custom names.

For just the connection regressions, append `-e connectionOnly true` before the runner component in the instrumentation command. Require **`OK: Native Android connection acceptance passed`**. This connection-only suite passed on a dedicated API 36 read-only/no-snapshot emulator after integration; Android's share resolver also selected MainActivity for `ACTION_SEND text/plain`. The manual-entry test waits for the real AlertDialog onShow message before clicking, rather than bypassing validation. Building the test APK alone is not runtime acceptance.

APK inspection (JDK environment above required for `apksigner`):

```sh
"$ANDROID_HOME/build-tools/36.0.0/aapt2" dump badging app/build/outputs/apk/debug/app-debug.apk
"$ANDROID_HOME/build-tools/36.0.0/aapt2" dump xmltree app/build/outputs/apk/debug/app-debug.apk --file AndroidManifest.xml
"$ANDROID_HOME/build-tools/36.0.0/apksigner" verify --verbose --print-certs app/build/outputs/apk/debug/app-debug.apk
```

Native fixtures have been exercised on API 30 and API 36 read-only emulators. **Not verified on physical devices:** real haptic strength/feel, live server/Cloudflare login, real Provider chat/streaming, real document-provider saves or SSH servers; API 26 runtime remains unverified. Emulator fixture acceptance does not validate a real TLS chain, external service or physical vibrator. No HTTPS rules are weakened for tests.
