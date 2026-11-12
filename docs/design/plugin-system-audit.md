# Native plugin audit

## Scope and references

Read-only comparison of the current BotsTeam native-plugin path against these pinned upstream revisions; no upstream code was copied:

- [PI Desktop plugin system](https://github.com/vastsa/PI-Desktop/blob/ef4baeb92f68ffef5db70b82fcdab2b059774075/docs/spec/07-plugins/01-plugin-system.md), [lifecycle](https://github.com/vastsa/PI-Desktop/blob/ef4baeb92f68ffef5db70b82fcdab2b059774075/docs/spec/07-plugins/05-plugin-lifecycle.md), [registry](https://github.com/vastsa/PI-Desktop/blob/ef4baeb92f68ffef5db70b82fcdab2b059774075/crates/host-core/src/plugins/registry.rs).
- [Pi coding-agent extensions](https://github.com/earendil-works/pi/blob/2a32a605a9f18a5f0191f65358a2e764b2f69fc7/packages/coding-agent/docs/extensions.md). The former `badlogic/pi-mono` repository redirects here.
- [OpenCode plugin SDK](https://github.com/anomalyco/opencode/blob/97178e54b8c0940719a64f1a8595c794cbf1e50b/packages/plugin/README.md), [supervisor](https://github.com/anomalyco/opencode/blob/97178e54b8c0940719a64f1a8595c794cbf1e50b/packages/core/src/plugin/supervisor.ts), [desktop enable-state reader](https://github.com/anomalyco/opencode/blob/97178e54b8c0940719a64f1a8595c794cbf1e50b/packages/desktop/src/main/plugin/enable-state.ts).

BotsTeam implementation: `internal/plugins/manager.go`, `internal/api/runtime.go`, `resources/extensions/control.ts`, and the plugin settings functions in `web/app.js`. MCP is a separate integration, not a native-plugin compatibility layer.

## Actual capability boundary

BotsTeam currently provides a **trusted, local, per-call native tool runner**, not an application-wide plugin SDK. It is not compatible with PI Desktop manifests, Pi extension modules, or OpenCode plugins. A separate process, restricted environment, and permission prompts are not an OS sandbox. The PI Desktop specification also explicitly distinguishes its current unrestricted native/Node plugin code from its planned capability sandbox; Pi extensions run with the Pi process's permissions.

| Area | BotsTeam now | Relevant upstream model |
| --- | --- | --- |
| Discovery | Explicit package directory and `plugin.json`; does not execute discovery results | PI Desktop has package installation and a registry; Pi has trusted extension discovery |
| Enable/disable | Explicit user action, manifest+entry-program digest consent | PI Desktop/OpenCode maintain durable enabled state |
| Tool discovery | On-demand full metadata or all-enabled index, optional per-plugin detail; generic plugin_call with optional host-enforced input_schema | PI Desktop and Pi support declared tool parameter schemas |
| Execution | One native process per call, protocol/call identity checked | Upstreams also support longer-lived modules, hooks, and service lifecycles |
| Authorization | Go checks `plugin_execute` plus declared capabilities, including after approval waits | Host API permission gateways; raw trusted code must not be presented as sandboxed |
| Cancellation | Bound to Run context, 45-second execution limit, process supervisor cleanup | PI Desktop supervises resident services; Pi documents shutdown cleanup; OpenCode scopes plugin resources |
| Output | Arguments <=128 KiB, bounded stdout/stderr <=1 MiB each, strict JSON response | Different structured event/result contracts; no wire compatibility |
| UI / commands / settings | List/reload/enable; visible version, bundled identity/different local copy, capabilities, tools and explicit bundled replacement | PI Desktop/OpenCode have broader UI and application contributions |
| Distribution | Manual third-party placement; indexed three official tools + two examples, missing-only install/disabled by default; explicit user replacement only, no network updater; see ../PLUGINS.md | PI Desktop has package/devkit/marketplace flows; other hosts have package loaders |
| SSH workspaces | Native plugins explicitly rejected rather than silently run on the client | A separate placement/remote-host contract would be required |

The current digest covers the manifest bytes and executable bytes only. It is not a whole-directory signature: dynamically loaded libraries, auxiliary scripts, and data files are not covered. Install only trusted packages. Do not describe this digest as full supply-chain verification.

## Reproduced defects and narrow fixes

### Failed state writes changed future in-memory consent

`Enable` mutated `m.enabled` before replacing `enabled.json`. If the replacement failed, the request returned an error, but a later `Reload` applied the uncommitted value. Both enable and disable directions reproduced with a deterministic directory-as-destination failure.

Fix: modify a cloned map; publish it to the manager only after successful file replacement. The existing explicit-consent and digest checks remain.

### A valid JSON `null` enable-state caused a panic

Unmarshalling `null` into a map succeeded but set it to nil. Enabling the next plugin panicked on assignment.

Fix: normalize null to an empty disabled map. No plugin becomes enabled until an explicit successful enable action is saved.

### Settings swallowed load and enable failures

The plugin page ignored non-2xx responses and swallowed load exceptions; manifest discovery errors were not shown. A user could see no explanation for a failed action.

Fix: validate responses, display failures, retain the existing toggle after a failed save, prevent duplicate clicks, and show/disable invalid packages. A successful write acknowledgment updates the button before attempting a list refresh.

Regression evidence is in `internal/plugins/manager_state_test.go` and the plugin-settings case in `scripts/web-regression.test.cjs`. Both backend state failures and the silent frontend failure were reproduced against the previous implementation before fixing them. The native-plugin race tests, targeted frontend case, and project checks pass on macOS. This does not establish Windows-native acceptance.

### Windows executable and environment compatibility

POSIX execute-bit checks reject ordinary Windows files, and `/usr/bin:/bin` is not a usable Windows search path. Windows discovery now accepts only package-relative `.exe` entries (case-insensitive), without requiring POSIX execute bits; `.cmd`, `.bat`, and `.ps1` are not silently passed through an interpreter. Unix execute-bit checks remain unchanged.

Plugin calls use a private temporary home on both platforms. Windows receives only the required OS variables and a System32/Wbem/WindowsPowerShell search path, not the caller's credentials or arbitrary PATH. The process supervisor creates a hidden, suspended Windows process, assigns it to a kill-on-close Job, and resumes it only after assignment. This still is not an OS sandbox.

`manager_test.go` uses a copied native Go test program rather than a Unix-only shell fixture. `platform_test.go` checks native executable rules and the restricted environment; `internal/process/process_windows_test.go` adds native child-tree, natural-leader-exit, and Job-handle-close checks. Windows test binaries cross-compile for x64/ARM64 on the Mac; their execution remains pending Windows CI. See `windows-support.md` for the build and acceptance boundary.

## Recommendation

Keep the current Go-owned authority and per-call supervision; do not transplant a second plugin runtime or team scheduler. Prioritize these independently when needed:

1. Run the new Windows-native CI/package checks before claiming the platform-correct discovery and packaging path is release-ready.
2. Implemented: optional input_schema (closed, bounded subset; unknown keywords rejected), host argument validation before consent, full/index/per-plugin model metadata; legacy schema-less protocol-v1 tools remain supported.
3. A documented install/check/package format and full package identity if third-party distribution is introduced.
4. Add resident services, event hooks, custom panels, and automatic updates only for a concrete plugin use case; they are not prerequisites for a working tool plugin.

General external integrations should use the existing explicit MCP path where possible. Native plugin capabilities remain trusted-code declarations, not a way to grant an untrusted binary only file or network access.

## Official plugin follow-up

The three tool packages, shared pluginkit, indexed build/sign/install flow and explicit replacement are described in [official-plugins.md](official-plugins.md) and [PLUGINS.md](../PLUGINS.md). This is an incremental tool-runner improvement, not a PI-Desktop UI/extension compatibility layer. No resident agent, event-hook SDK or marketplace was added. Enabling and replacing packages remain workbench-only actions; runtime tokens cannot invoke those endpoints.

Follow-up verification: plugin/pluginkit/official-tools/sample/API race tests and vet passed; real native helper requests and OSV public API requests passed; macOS arm64 and Windows x64 helpers built and passed package format checks; isolated Chromium settings passed bilingual/enable/1100px/700px checks. Full Node run had 602 passed, 2 failed, 1 skipped: the two failures concern existing sidebar mock events and single-chat CSS geometry, not the plugin scripts; focused plugin/settings run had 177 passed, 0 failed, 1 skipped. No full App replacement/publication, Windows native execution or real-provider agent task was done for this follow-up.
