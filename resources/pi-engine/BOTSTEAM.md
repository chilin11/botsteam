# Pi Engine Directory

**Pinned Pi version: v1.6.0** (official `earendil-works/pi` release, source commit `faac585884ae2c013a6b1400f3e9e77f10b34bac`).
The single source of truth is the `version` field in [`darwin.json`](darwin.json). [`windows.json`](windows.json) and `internal/remotessh/manifest.go` must carry the same version. `scripts/pi-engine.test.cjs` enforces this.

Pi is the only coding engine. The app must not substitute a PATH/npm wrapper or require the user to install Node or Pi.

## macOS: the complete official release tree

This directory is the **whole** official `pi-darwin-arm64.tar.gz` release tree. Everything except `BOTSTEAM.md`, `darwin.json` and `windows.json` comes from upstream: the `pi` executable, `package.json`, `photon_rs_bg.wasm`, `native/`, themes, assets, docs and examples. The binary alone is not a working engine, because Pi resolves companion files beside its executable:

- `package.json` supplies `pi --version`. A bare binary reports `0.0.0`.
- `photon_rs_bg.wasm` decodes and resizes images. Without it, image reads fail with `[Image omitted: could not be resized…]`. Models also need `input:["text","image"]` or Pi drops image content, including Browser/Computer Use screenshots, even when the companion is present.

`darwin.json` pins the release asset (URL, byte count, SHA-256, `SHA256SUMS` hash) and a SHA-256 inventory of every file.

```sh
node scripts/pi-engine.cjs verify                  # never executes Pi; build/CI gate
node scripts/pi-engine.cjs install [--archive F]   # download (or use F), verify, replace tree, record inventory
```

`verify` rejects missing, modified, unlisted or linked files, a non-arm64 Mach-O, a missing executable bit, a `package.json` version that differs from the pin, and any file over **100 MiB**. The tree is tracked in git, and GitHub refuses larger files. The v1.6.0 executable is about 98.7 MiB. If a future release crosses the limit, the engine must move out of git (for example, downloaded at build time like Windows) before upgrading.

`scripts/build-app.sh` runs `verify` and copies the whole directory into `BotsTeam.app/Contents/Resources/pi-engine/`. It then explicitly signs and verifies the **bundled copy** of `pi` and of every `native/**/*.node`, and asserts that the bundled `pi --version` equals the pinned version before signing the outer app. The tracked source files are not modified. Signing changes the bundled bytes, so their hashes will not equal the inventory. This is not notarization or proof of macOS TCC permissions.

Do not execute the unsigned repository `pi` right before git operations. Read its version from `package.json` or from the signed app copy instead.

## BotsTeam integration decisions (v1.5.2 → v1.6.0)

- **Codemode is always on.** Pi's built-in codemode extension is loaded explicitly (`-e builtin:codemode`; BotsTeam otherwise runs `--no-extensions`) and activated by `control.ts` for every Run, local and SSH. Each nested call passes the same `tool_call`/`tool_result` hooks as a direct call, so Go authorization, approvals, file claims, durable change accounting and per-call events are unchanged; nested IDs are `<parent>/<n>`. Scripts cannot call ask_user, todo_write, delegation, workflow_run, Loop create/stop or context_compact, nor role-disabled tools. The codemode row stores no script or output (they can carry file bodies or private memory). The system policy asks Bots to create images only with GenerateImages, not codemode `models`.
- Tool events decode `result.details`/`structuredContent` leniently: native `read` returns its text as a string `structuredContent` (already true on v1.5.2), which previously turned every local read end event into `invalid_tool_event`.
- Removed the CPA `ECONNRESET` error-label hook: v1.6.0 retries socket resets natively. `TestBundledPiNativeTransientRetry` failed without the hook on v1.5.2 and passes without it on v1.6.0.
- Wire changes inherited as-is: OpenAI-compatible (non-OpenAI) providers now receive the system prompt with role `system` instead of `developer` (one prompt-cache miss after upgrading); Anthropic message threads turn on only for `api.anthropic.com` base URLs, so CPA/custom gateways are unchanged. Pi's `find` path-pattern change does not apply (BotsTeam's find is the Go implementation).
- No RPC command or extension event changes affect BotsTeam (`get_last_assistant_text` is unused). The resumed-session `ownTools` activation workaround is still kept.

## BotsTeam integration decisions (v1.3.0 → v1.5.2)

Before this upgrade, the tracked macOS binary matched official v1.3.0, but Windows and the legacy remote manifest pinned v1.4.0. All source pins now use v1.5.2. **This does not update an already installed BotsTeam app.**

### Adopted

- Ship the complete official macOS release tree and validate its inventory in local builds and CI; missing version/image companions must fail before packaging.
- Fill missing model image input from the existing offline models.dev catalog, using exact-ID, publisher/endpoint priority and agreement checks. Only `["text","image"]` is emitted; PDF/audio/video are not claimed. Explicit `input` (including text-only, empty or null) remains untouched; unknown models stay unknown. Defaults are resolved afresh in each Run's private snapshot, never written to the user's models.json, and never gate tool availability.
- Cache warming is configurable under Settings → Providers, defaulting to `off`. The three choices map to native Pi `off`, `streaming` (while running), and `idle` (running plus eligible idle time). Enabling can spend additional paid requests/quota and does not guarantee cache hits or savings. The app saves only `cacheWarming` in agent/settings.json, with atomic replacement and a whole-file revision check; all other settings stay intact. Each newly started Run freezes the selected mode; active Runs are unchanged. Local Pi covers both local and current SSH projects. The legacy remote-Pi path remains pinned off. Normal caching and stable cache keys stay enabled, and no app-owned heartbeat is added. Pi still exits at Run completion: this setting does not keep processes resident or guarantee cross-Run warming.
- Inherit upstream v1.5.1 fixes for streamed file reads, repeated image resize worker cleanup, RPC idle/EOF shutdown, dropped-stream retry detection, edit line-ending preservation and MCP large-response/disconnect handling. These are engine fixes, not promises of measured end-to-end speed or lower provider bills.

### Deliberately not enabled or removed

- Anthropic message threads: upstream enables them for the official Anthropic endpoint. Do not force `compat.supportsMessageThreads` on CPA/custom gateways without proof they forward the `thread` field correctly. Full-history fallback remains native Pi behavior.
- `compat.promptCacheKeyMode` / `sendSessionAffinityHeaders`: preserve BotsTeam's stable `BOTSTEAM_CACHE_KEY` and `x-session-affinity` hooks; do not replace them with a rotating per-process identifier. The native Responses header spelling changes from `session_id` to `session-id` in v1.5.1.
- Missing-cwd session fork is an interactive CLI feature; non-interactive RPC still refuses a missing original directory. BotsTeam must not silently rebind a project or move its history.
- Keep the resumed-session `ownTools` activation workaround in `resources/extensions/control.ts`. (The CPA `ECONNRESET` hook kept at v1.5.2 was removed at v1.6.0.) Pi remains the sole model retry owner.
- Keep BotsTeam's usage accounting, permissions, Go scheduling, saved model/reasoning selections and private session boundaries. Do not adopt another subagent runtime, provider-reported prices as bills, interactive terminal UI or shell login commands as an app credential workflow.

### Verification boundaries

The release/source comparison found no RPC command or extension-event name changes. Local fake-provider wire comparisons found no CPA request body change beyond version identity and the Responses affinity-header spelling. Regression tests use loopback fixtures, temporary config/session directories and no real provider credentials. The image regression decodes actual image bytes received after Pi's `read` tool; it is not a paid vision-quality evaluation. Windows native packaging and the legacy remote-Pi acceptance tests must be rerun separately for v1.5.2.

### Upgrading

1. Take the new tag, source commit, `SHA256SUMS` hash and darwin-arm64 asset size and SHA-256 from the official release. Write them into `darwin.json`.
2. Run `node scripts/pi-engine.cjs install` to download, check size and hash, replace the tree and rewrite the inventory.
3. Update `windows.json` (x64/arm64 asset hashes and sizes) and `internal/remotessh/manifest.go` (linux/darwin/windows asset hashes and sizes) to the same version.
4. Diff the RPC commands, extension events and provider wire format against the previous version. `resources/extensions/control.ts` hooks depend on them. Then run the Node, Go and Chromium suites with `BOTSTEAM_PI_PATH="$PWD/resources/pi-engine/pi"`.

## Windows x64: downloaded at build time

`windows.json` pins the official Pi **v1.6.0 full Windows archive**: its byte count and SHA-256, source commit, checksum-list provenance and required companion assets. ARM64 metadata is recorded for audit only; native BotsTeam ARM64 packaging is not enabled.

On native Windows x64, `scripts/build-windows.ps1` calls `scripts/fetch-pi-windows.cjs download`. This downloads only the pinned `pi-windows-x64.zip` into a unique scratch/OS-temp directory. It rejects a mismatched size or SHA-256 before PowerShell `Expand-Archive` extracts the **whole archive**. It then validates the Pi and native helper PE x64 headers, version, WASM, themes, assets, export templates, docs and examples, and records a complete file hash inventory in `botsteam-provenance.json`.

The verified directory is moved to `build/pi-engine-windows-x64` and packaged as `build/electron/BotsTeam-win32-x64/resources/pi-engine`. The packager revalidates the inventory before and after copying. **Do not copy only `pi.exe`, extract Windows files here, use a PATH/npm Pi shim, or mix architectures.**

The portable ZIP includes provenance and companion assets, plus the existing LGPL source/module and models.dev notices. It is not an installer, not a signed release and not a claim of Windows runtime validation; v1.6.0 has not yet been validated on native Windows. See [Windows support/build boundaries](../../docs/design/windows-support.md) for prerequisites, commands and the native test gate.
