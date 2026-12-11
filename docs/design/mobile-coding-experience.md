# Native Android coding experience

## Scope

Android is a native remote control for the existing computer engine, not another model runtime or a phone-local IDE. Reuse the authenticated HTTPS/CSRF APIs, durable task/event identities, workspace isolation and one-write/no-replay contract. No new service, vibration/storage permission, database migration or Provider secret on the phone.

## Implemented in this pass

### Haptics

- `NativeHaptics`: light selection ticks for explicit buttons/chips/sheet choices, confirmation for acknowledged user actions, rejection for failed actions. Sending, stopping, denying an approval and cancelling an answer no longer pretend success/failure before the response.
- Stop is an ordinary deliberate action, not a rejection. A Steer confirmation means **queued**, not delivered or adopted by the model.
- Settings → Interaction → Haptic feedback persists on the phone; the system haptic setting remains authoritative. No ignore-setting flags or `Vibrator` API.
- Coalesce nested clicks and duplicate outcomes separately. Do not vibrate on streamed tokens, task completion, polling, navigation restoration or historical replay. Physical feel still needs device testing.

### Computer folder creation

- Sidebar `+` and a direct chat's Attach folder share `ComputerFolderPicker`. Browse Home, navigate up, filter folder names, show hidden folders or type an absolute path.
- **New folder** shows the exact existing parent on the computer and accepts a single portable name (≤255 UTF-8 bytes). Create one level only; no recursive parent creation, overwriting or adoption of an existing file/folder/symlink.
- `GET /api/local/directories` advertises `can_create`; `POST /api/local/directories/create` is a normal authenticated UI mutation, not a model tool or a project permission grant. Resolve the chosen parent and pin it with `os.OpenRoot` before `Mkdir`.
- After successful creation, browse the new directory and explicitly **Use this folder**. The existing `/api/projects` validation remains authoritative; attaching direct history keeps its existing migration confirmation.
- Conflict/permission errors retain the name. A lost response is ambiguous: no automatic retry; **View parent** allows checking first. Closing/backgrounding/navigation fences late callbacks; cancelling does not delete a folder already created.
- An old computer without `can_create` can still select existing folders and shows an update hint. A computer without browsing falls back to manual existing-path entry. **Creating folders requires updating the computer backend**; installing the APK alone cannot add that endpoint.
- Remote projects (APK 3.12): `RemoteProjectPicker` uses hosts saved on the computer — saved-credential connect, explicit host-key/helper/password decisions, remote browse, one-level `directories/create`, then `/api/projects/open-remote`. Adding SSH hosts (key paths, runtime directory) stays on the computer; existing SSH projects keep mobile reconnect.

### Steer

- While a non-Loop root is pending/running, the composer visibly enters **Steer**; Send posts exactly once to `/api/tasks/{root}/steer` with `message` and the observed `expected_run_id`, not `/api/tasks`. The same-conversation active root wins over a newer queued root; never steer a child, another chat, a Loop, or an unresolved-cleanup root.
- The server remains the only fanout authority: a waiting Leader can deliver separate copies to active descendants, preserving the Leader copy. No client-side member loop or queue.
- Use durable `steer_queued`, `steer_delivered`, `steer_failed`, and per-recipient events. Display **Queued / Delivered to Bot context / Delivery unconfirmed**, including individual member receipts. Deduplicate and version receipts independently so late SSE publication below the ordinary cursor cannot downgrade delivery.
- Insert the user's instruction at its actual timeline time, split subsequent speech at real receipt boundaries, and retain the same original Run for complete execution details. Replaying history does not send anything or vibrate.
- Clear only the exact submitted draft after a valid queue ACK in the same navigation scope. Lost/rejected responses retain it and are never resent; a failed receipt offers **Restore to draft** without overwriting another draft.
- Switching a running single-Bot chat to Team asks for handover, stops that conversation first, reads back state, and only starts a fresh Leader turn once it is actually idle. Context/workspace changes are kept; an incomplete stop retains the draft.
- Stop remains independent. `/compact` is still explicitly unavailable rather than sent as a normal task. No attachment steering.

### Desktop parity pass (APK 3.7-native)

Every item reuses the desktop server contract; nothing new runs on the phone and no backend change is needed.

- **Conversation model / reasoning**: the composer model chip opens a picker of enabled models (`GET /api/models`) and the model's supported levels (same rules as `web/settings.js`). Project chats write `POST /api/conversations/{id}/model` with `revision` CAS and read the result back; "Use Bot default" sends `selection: null`. Only directoryless direct chats change the Bot itself (provider/model/thinking only, compaction kept), as on desktop. Loop/archived chats are read-only.
- **Attachments**: `+` → *Add images or files* (system document picker, multi-select). Each file is one raw `application/octet-stream` upload scoped exactly like the task that will consume it (project+conversation+channel; direct chats add the Bot). Chips show upload state and remove with `DELETE`. Up to 4 files, 8 MiB each; attachment-only sends "Please review the attached files." Running turns refuse attachment Steer and keep text+files. Sent attachments appear under the user bubble: images preview, other files save via the system save panel. Drafts live in page memory only (like desktop).
- **Continue stopped work**: the latest root that the user stopped or that was interrupted shows *Continue* and *Adjust and continue…* (choose Bot + optional instructions). This is the revision-fenced `POST /api/tasks/{id}/retry`, never a disguised new message; the continuation brief displays only the user part. *Reconnect SSH · Continue* now continues the stopped root after reconnecting instead of asking for a resend.
- **Context and `/compact`**: a ring + percent chip in the composer row reads `GET /api/tasks/{root}/stats` and live `context_usage`, never sums turn usage; unknown stays "—", post-compaction values are marked "~". Tap for tokens/window and *Compact context*; `/compact [keep]` in the composer is a local command (`POST /api/tasks/{id}/compact`) and is refused while the chat is busy. Typing `/` suggests `/compact` and this Bot's active skills (`GET /api/skills`), like desktop slash completion; the server already resolves `/skill-name`.
- **Chat history search**: sidebar *Search chats* (or the "Search chat history for …" row when filtering the sidebar) calls `GET /api/history/search` with the cursor paging and 200-hit cap of desktop; optional current-project scope. Opening a hit re-reads task ownership, restores an archived conversation only after confirmation, and scrolls to the user message / reply on first paint.
- **Notifications** (superseded): this pass polled the legacy `GET /api/task-notifications` (task results only, phone-local read state, no system notifications). The unified inbox — `GET /api/notifications` with pending L1 items, cross-device read receipts, presence-based suppression and Android system notifications — is specified in [chat-attachments-notifications.md](chat-attachments-notifications.md#统一通知收件箱--待处理--系统通知); the Android client status and verification are tracked in [android/README.md](../../android/README.md).
- **Artifact downloads**: Markdown links to project files and `build/app.apk`-style code spans open a file sheet (view source/Diff, download original, copy path). Downloads preflight with `GET /api/files/download?check=1`, then stream into the system save panel; a short/failed stream deletes the destination instead of leaving a partial file. Workspace files: tapping an APK/ZIP/… downloads it, long-press offers all actions; the source viewer's download button saves the original file (Diff still exports text).

### Connection stability and folder downloads (APK 3.9-native)

- **Folder ZIP**: long-press a workspace file → *Download its folder (ZIP)*, or the download button in the Workspace files header for the whole project. Same contract as desktop: `GET /api/files/download?folder=1&check=1` preflight (zip name, file count, uncompressed size, server limits), then `folder=1` streamed into the system save panel; failures delete the destination. Works for local and SSH projects; no backend change.
- Connection behavior is described in [mobile-connection.md](mobile-connection.md#stability-apk-39).

## Remaining desktop-to-phone gaps

| Priority | Gap | Current phone behavior |
| --- | --- | --- |
| P2 | Small code edits | Source/Diff viewing and original-file download only. If needed, reuse `/api/file` base/version CAS and dirty-state guards. |
| P3 | Settings: providers, subscriptions, skills/MCP/plugins editing, new SSH hosts, team templates, Loop/workflow creation | Desktop-only configuration by design. |
| P3 | Push after the app exits | Notifications sync only while the app is open and can reach the computer; no push relay/FCM by design. In-app system notifications follow the unified notification design. |

## Verification entry points

- JVM: `DesktopParityTest` (reasoning levels, attachment scope/limits, retry contract and no replay, context unknown≠0, `/compact` parsing, project-relative link confinement); `MobileExperienceTest` (portable folder names, UTF-8 limits, Steer request/run fence and no replay), alongside existing Android unit tests.
- Native: `SmokeTestRunner.parityAcceptance` drives Continue, model override CAS (no global Bot write), context + slash suggestions + `/compact` (no task created), attachment upload/remove/bind, notification baseline/inbox/navigation, history search/open and preflighted download with byte comparison; it also covers Team/direct Steer, receipts/restoring/lost responses, directory creation/conflict/lost-response recovery/legacy gating; `MobileProjectionChecks` checks late receipt ordering, timeline separation, scope/Loop fences, complete final text and the haptics preference/coalescing contract using a View probe (not a physical vibration test).
- Go: `TestCreateLocalDirectory*` and `TestLocalDirectories*` under `go test -race ./internal/api`, plus API vet on macOS and Windows compilation lane.
- No production DB, real Provider requests, real SSH server or physical phone is required for these fixtures. Build and emulator results must be reported separately from those unverified environments.
