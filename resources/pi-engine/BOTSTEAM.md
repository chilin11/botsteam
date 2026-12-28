# Pi Engine Directory

**Pinned Pi version: v1.11.0** (official `earendil-works/pi` release, source commit `968e93846beaa5c881d32ed95dd8b7be072e323f`).
[`darwin.json`](darwin.json) and [`windows.json`](windows.json) must pin the same official release; `scripts/pi-engine.test.cjs` enforces this. SSH projects run the local Pi engine, not a separate remote Pi release.

Pi is the only coding engine. The app must not substitute a PATH/npm wrapper or require the user to install Node or Pi.

## macOS: the official release tree

This directory is the official `pi-darwin-arm64.tar.gz` release tree without `examples/extensions/doom-overlay/`, which contains GPL-2.0 binaries compiled from doomgeneric. The `excluded` lists in `darwin.json` and `windows.json` name that path: installation removes it and verification refuses it. Upstream docs still mention the example. Everything except `BOTSTEAM.md`, `darwin.json` and `windows.json` comes from upstream: the `pi` executable, `package.json`, `photon_rs_bg.wasm`, `native/`, themes, assets, docs and examples. The binary alone is not a working engine, because Pi resolves companion files beside its executable:

- `package.json` supplies `pi --version`. A bare binary reports `0.0.0`.
- `photon_rs_bg.wasm` decodes and resizes images. Without it, image reads fail with `[Image omitted: could not be resized…]`. Models also need `input:["text","image"]` or Pi drops image content, including Browser/Computer Use screenshots, even when the companion is present.

`darwin.json` pins the release asset (URL, byte count, SHA-256, `SHA256SUMS` hash) and a SHA-256 inventory of every file.

```sh
node scripts/pi-engine.cjs verify                  # never executes Pi; build/CI gate
node scripts/pi-engine.cjs install [--archive F]   # download (or use F), verify, replace tree, record inventory
```

`verify` rejects missing, modified, unlisted or linked files, a non-arm64 Mach-O, a missing executable bit, a `package.json` version that differs from the pin, and any file over **100 MiB**. The tree is tracked in git, and GitHub refuses larger files. The v1.11.0 executable is 103,888,610 bytes (about 99.1 MiB; 968,990 bytes below the limit; v1.10.0 was 115,584 bytes smaller). If a future release crosses the limit, the engine must move out of git (for example, downloaded at build time like Windows) before upgrading.

`scripts/build-app.sh` runs `verify` and copies the whole directory into `BotsTeam.app/Contents/Resources/pi-engine/`. It then explicitly signs and verifies the **bundled copy** of `pi` and of every `native/**/*.node`, and asserts that the bundled `pi --version` equals the pinned version before signing the outer app. The tracked source files are not modified. Signing changes the bundled bytes, so their hashes will not equal the inventory. This is not notarization or proof of macOS TCC permissions.

Do not execute the unsigned repository `pi` right before git operations. Read its version from `package.json` or from the signed app copy instead.

## BotsTeam integration decisions (v1.10.0 → v1.11.0)

- [Official release](https://github.com/earendil-works/pi/releases/tag/v1.11.0), 2026-12-21. The macOS arm64 (48,239,450 bytes), Windows x64 (62,102,743 bytes) and Windows arm64 (56,778,990 bytes) archives match the official `SHA256SUMS`. The Go suite was run against the Linux x64 build of the same release; the macOS executable has only been verified, not executed.
- **No requests of its own:** every Run sets `PI_OFFLINE=1`, so Pi does not contact `pi.dev` for a newer model catalog. The setting also stops Pi downloading `rg` and `fd`; BotsTeam registers its own `grep`/`find`, so neither is used. `TestBundledPiMakesNoRequestOfItsOwn` guards this.
- **File paths:** Pi no longer strips a leading `@` or rewrites Unicode spaces; when a path is missing, `read` tries other spellings of it. `exactNativeFilePath` still refuses those spellings before Pi sees them, so authorization and the file opened stay the same path. Go performs writes and edits.
- **Models:** adds Claude Opus 5.6, Claude Sonnet 5.6 and Gemini Helium. Saved Bot models do not change.

## BotsTeam integration decisions (v1.8.0 → v1.10.0)

- [Official release](https://github.com/earendil-works/pi/releases/tag/v1.10.0), 2026-12-11. Checked the macOS arm64 archive (48,220,918 bytes), Windows x64 archive (62,081,072 bytes) and source archive against `SHA256SUMS` and the release asset metadata. Keep the existing 100 MiB gate and the Windows build-time download. No native Windows execution is implied.
- **MCP and codemode:** Pi owns `registerPendingNamespace` for indirect tools. Forward only the Run's server name and alias and a readiness promise with a fixed failure message, not arbitrary namespace text or connection errors. Named `api()` lookups can wait for that server without delaying unrelated nested calls. Retain the direct-tool startup fence, tool filters, per-call authorization, and no replay after ambiguous dispatch. See `packages/coding-agent/src/extensions/mcp/index.ts` (`declarePending`, `waitForDirectServers`) and [codemode discovery](docs/codemode.md#find-tools).
- **Thinking:** keep native capability discovery and readback, not a model-name override. In `packages/ai/src/providers/data/{openai,openai-codex}.json`, GPT-6.3 Astra excludes `off` on both providers. OpenAI also excludes `minimal`; Codex maps it to wire `low`. BotsTeam selects the first available level for unsupported requests without changing saved preferences. The offline models.dev metadata refresh does not grant model access or specify thinking levels.

## BotsTeam integration decisions (v1.6.0 → v1.8.0)

- v1.7.0 removed installation/update reporting and the `enableInstallTelemetry` and `PI_TELEMETRY` controls. The Pi runtime no longer injects those controls; this change does not alter independent analytics or update-check settings.
- BotsTeam's `GenerateImages` calls the configured provider directly. Its distinct image protocols `openrouter-chat-images` → `POST <base>/chat/completions` and `openrouter-images` → `POST <base>/images` match Pi v1.8.0. Neither changes the chat model, retries on the other route, nor follows image URLs. Existing `openai-images` and `google-generative-ai` settings are unchanged. Pi itself migrates v1.7.0 image-model-store entries; hand-written Pi `models.json` image entries using the former chat API name must be renamed manually as upstream documents. BotsTeam does not rewrite those files.
- On Windows, Pi's native Bash launcher uses the exported `SHELL_COMMAND_ENV_VAR` (`PI_BASH_COMMAND`) when `getShellConfig()` returns `commandTransport: "env"`. Legacy WSL launchers use stdin; other shells may keep argv. BotsTeam does not call `getShellConfig()` or append a Bash command to its args. It selects Pi's native `powershell` tool on Windows; stdio MCP children use the configured executable/argument array, separately.

### MCP interface and recovery boundaries

The v1.8.0 coding-agent public entry point exports `createMcpExtension(options?: McpExtensionOptions): ExtensionFactory` and the `McpExtensionOptions` and `McpTransportFactory` types. Options are `loadConfig`, `createTransport`, `credentials`, `logPath`, `openUrl`, `updateConfig`, and `startupWaitMs` (default 10 s for direct tools). `McpTransportFactory(entry, cwd, authProvider)` synchronously returns a new `McpTransport` for each connection attempt. BotsTeam keeps its explicit Run snapshot, private credentials, own stdio factory, and tool filter. Native commands/config mutation are not exposed by the Run adapter.

- `McpServerConnection` lazily reconnects on the next use after a disconnect. Opening HTTP connections retries transient failures with 250 ms and 1 s delays; transient HTTP reads may retry once. A server-confirmed expired session (POST 404 **with** session ID) permits one fresh-session replay. Other ambiguous tool failures are not automatically replayed. `/mcp reconnect` and OAuth re-connect exist in the full Pi extension; BotsTeam owns its own sign-in flow instead of exposing the native menu.
- The Streamable HTTP transport resumes dropped SSE streams with event IDs via `Last-Event-ID` (bounded exponential retry; defaults 1 s, 30 s cap, five retries). That is **not** fallback to the legacy standalone SSE transport: Pi explicitly rejects legacy SSE configuration and the stock transport factory selects only stdio or Streamable HTTP.
- Pi also negotiates the stateless MCP `2026-07-28` revision via `server/discover` when `initialize` is rejected, with a one-time fresh stdio restart in the applicable non-timeout case. That is protocol negotiation, not transport fallback. For stateless tool changes, Pi reopens `subscriptions/listen`; BotsTeam still does not grant newly discovered direct tools after the Run starts.

Sources: v1.8.0 `packages/coding-agent/src/index.ts`, `extensions/mcp/{index,runtime}.ts` under the same `src`, and `packages/mcp/src/{config.ts,transports/streamable-http.ts}`. These are source-level capabilities, not a guarantee of app diagnostics, background health checks, transport fallback, or recovery on every server.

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

1. Pin the tag, source commit, `SHA256SUMS` hash and the official archive sizes and hashes in `darwin.json` and `windows.json`.
2. Run `node scripts/pi-engine.cjs install` to download, check size and hash, replace the macOS tree and rewrite its inventory.
3. Diff the RPC commands, extension events and provider wire format against the previous version. Run the focused manifest and Go checks, using an isolated copy of the complete Pi tree for runtime smoke tests.

## Windows x64: downloaded at build time

`windows.json` pins the official Pi **v1.11.0 full Windows archive**: its byte count and SHA-256, source commit, checksum-list provenance and required companion assets. ARM64 metadata is recorded for audit only; native BotsTeam ARM64 packaging is not enabled.

On native Windows x64, `scripts/build-windows.ps1` calls `scripts/fetch-pi-windows.cjs download`. This downloads only the pinned `pi-windows-x64.zip` into a unique scratch/OS-temp directory. It rejects a mismatched size or SHA-256 before PowerShell `Expand-Archive` extracts the **whole archive**. It then removes the `excluded` example, validates the Pi and native helper PE x64 headers, version, WASM, themes, assets, export templates, docs and examples, and records a complete file hash inventory in `botsteam-provenance.json`.

The verified directory is moved to `build/pi-engine-windows-x64` and packaged as `build/electron/BotsTeam-win32-x64/resources/pi-engine`. The packager revalidates the inventory before and after copying. **Do not copy only `pi.exe`, extract Windows files here, use a PATH/npm Pi shim, or mix architectures.**

The portable ZIP includes provenance and companion assets, plus the existing LGPL source/module and models.dev notices. It is not an installer, not a signed release and not a claim of Windows runtime validation; v1.11.0 has not yet been validated on native Windows. See [Windows support/build boundaries](../../docs/design/windows-support.md) for prerequisites, commands and the native test gate.
