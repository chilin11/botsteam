# Lightweight remote connection

## Separate the two connections

- **Remote SSH:** the desktop Go authority connects to a Unix host over SSH/SFTP. The remote helper and standalone Pi run coding tasks there. Pi is not a phone server.
- **Android remote access:** the native phone client connects to the existing desktop HTTP API through trusted HTTPS. Pi stays on the computer/SSH host. No second backend or model runtime is installed on the phone.

## SSH defaults and preparation

- A new host derives its suggested private runtime path from the login user: `chi` on Linux → `/home/chi/.botsteam-remote`; `root` → `/root/.botsteam-remote`; macOS uses `/Users/<user>` or `/var/root`.
- Explicit saved/custom paths are retained. System, architecture and native/SFTP mapping remain in collapsed advanced settings.
- The workspace picker starts at the remote account's **actual HOME**, not the local computer's HOME or `/`. Nonstandard homes are therefore supported by browsing; a nonstandard runtime installation path can still be edited explicitly.
- A missing final runtime directory can be created **only after installation consent**, under an existing canonical, non-shared-writable parent. No recursive parent creation, symlink traversal, adoption of a newly appeared directory, or chmod-repair of an existing directory.
- Download approval, host-key trust, installation approval and per-connection Provider disclosure remain distinct decisions. The fixed official Pi archive is size/SHA-256 verified; the local cache and a matching verified remote release are reused. Download URLs and artifact checksums are secondary disclosure details, not the primary explanation.

## One-copy phone setup

The computer's local Remote access settings can save an HTTPS **origin**, for example `https://bots.example.com`. This is metadata, not tunnel provisioning. A reverse proxy/VPN route and a trusted TLS certificate must already exist; the application must not guess a public domain or silently expose a tunnel.

An explicit copy action produces exactly:

```text
BOTSTEAM-CONNECT-1
https://bots.example.com
bt_<64 lowercase hex characters>
```

This is **connection material containing a long-lived Token**, not an expiring pairing code or a per-device credential. Treat it like the Token: transfer only through a trusted channel, do not publish it, and reset the Token if disclosed. It is deliberately not a URL/deep link, so credentials are not placed in URL query/history/referrer fields. Android supports explicit paste/manual import or the system text share sheet, shows the normalized server for confirmation, and does not connect merely because another app sends text.

- Browser renderer: no Token in localStorage/sessionStorage. An explicit temporary manual-copy fallback is cleared when hidden or after one minute.
- Electron: narrow validated copy IPC for the trusted App main frame only; no arbitrary clipboard writer or reader.
- Backend: local-only, revision-fenced address configuration. Address changes do not rotate the Token or revoke current cookies. Authentication revocation has a separate persisted session revision, falling back to the previous settings revision for old configurations/cookies. Disable/enable and Token rotation still revoke previous sessions/streams.
- Android: successful login stores origin/Token with the existing Keystore encryption; Cookie/CSRF remain in memory. Stored connections can restore on a foreground launch. Import does not overwrite saved credentials until login succeeds. Explicit clear still invalidates pending work and preserves server data.
- One foreground SSE owner, actual `stream_ready` gate, cursor replay, generation fencing, bounded reconnect backoff and lower-frequency authoritative snapshots while live. Backgrounding stops streaming/polling; it never stops a server task. Writes are never automatically replayed.

## Hermes findings and design borrowing

Read-only audit of official [NousResearch/hermes-agent](https://github.com/NousResearch/hermes-agent/tree/bf0203a794a07aac3ff764972ab9087baa4e4f4e) v0.22.5:

- No native Android APK source in that version. Official Android documentation describes running the complete agent in Termux, not a lightweight remote app.
- Telegram pairing authorizes messaging-platform user IDs. It is not Android device pairing.
- The API server exposes REST/SSE with Bearer credentials, bounded replay and explicit stop. Dashboard is a separate high-privilege interface with session authentication and one-use WebSocket tickets; these authentications must not be mixed.

A separate, **unofficial GPL-3.0** [adebnar/hermes-android](https://github.com/adebnar/hermes-android/tree/9f08f39ed2b9fc7cb29a551b1d9b695a409fdb7a) implements Kotlin/Compose → Dashboard password login → Cookie → WS ticket → `gateway.ready` → session resume/create. Its QR payload transports URL/long-term credentials client-side; it is not a server device-authorization protocol. Its optional foreground service/notifications and WebSocket stack are not needed here. No community source code was copied.

Borrowed semantics: one connection owner, explicit readiness, generation fencing, bounded backoff, foreground-aware work, disconnect ≠ stop, and authoritative recovery rather than prompt replay. Keep BotsTeam's current native Java/platform UI + HTTPS/SSE implementation; do not add Compose/Flutter, a second gateway, Termux, wake locks or an always-on foreground service just to imitate Hermes.

## Verification boundary

Unit/source checks, isolated Chromium fake-API checks and Android HTTPS fixtures are not evidence of real VPS compatibility, a live Cloudflare/TLS deployment, physical-device networking/Doze, or measured end-to-end latency/battery improvements. No paid inference is required for connection verification.
