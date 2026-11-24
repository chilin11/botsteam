# MCP 兼容设计

Pi 版本：v1.6.0（`resources/pi-engine`）。Pi 以 `--no-extensions --no-mcp` 运行，MCP 由 `resources/extensions/control.ts` 的 `attachMCP()` 调用原生 `createMcpExtension()` 接入。协议、发现、调用、资源和 OAuth 流程都由原生 Pi 完成。BotsTeam 负责：配置与密钥、Run 允许列表、逐次授权、stdio 进程组、私有令牌存储，以及有界且脱敏的错误信息。

## 配置与 API

私有文件：`<dataDir>/mcp.json`，权限 0600，原子写入，带 CAS revision。原格式是 `map[projectID]Config`；新增保留键 `"@global"`，是纯增量，旧文件无需迁移。

```jsonc
{
  "@global": {"revision": 2, "servers": [/* Server */]},
  "<projectID>": {"revision": 5, "servers": [/* Server */], "global_enabled": {"search": false}}
}
```

Server 新增字段：`query`（私密 URL 查询参数，脱敏规则与 headers 相同）、`timeout`（1–600 秒，0 表示 60）、`exposure`（`""`/`direct` 或 `deferred`）。

- 全局服务的 `enabled` 表示在所有项目中默认启用。`global_enabled[id]` 是项目级显式开关。项目中有同 ID 服务时，以项目服务为准。一个 Run 最多 32 个服务（全局 16 + 项目 16）。
- 目录缺失的项目和无目录聊天不使用任何 MCP，包括全局服务：`main.go` 跳过快照，engine 也会把快照置空。
- `GET /api/mcp?project_id=X` 仍返回 `revision/servers`，另加 `global_enabled`、`signed_in`、`global:{revision,servers,signed_in}`。
- `GET /api/mcp?scope=global` 可在未选择项目时使用。
- `POST /api/mcp {scope:"global"|"", project_id, revision, servers, global_enabled?}`：不传 `global_enabled` 时保留已存的开关，兼容旧客户端；传 `{}` 时清空。
- `POST /api/mcp/test {scope?, project_id?, server_id, revision, confirm:true, action?}`：`action` 取 `test`（默认）、`signin` 或 `signout`。全局测试时 `project_id` 可省略，它只用于提供 `${workspaceFolder}`。
- GET 返回值和导出内容中，env/headers/query 的值始终为空；保存时字段留空表示保留原值。

## 快照（Go，`internal/mcpconfig/snapshot.go`）

- 在 command、args、cwd 中展开前导 `~/`。
- 在 args、cwd、env 中把 `${workspaceFolder}` / `${workspaceRoot}` 替换为项目根目录。
- 相对 cwd 基于项目根目录解析。
- 其他 `${…}` 和 `!command` 在保存时即被拒绝，不做任何环境变量或命令展开。
- `query` 编码后拼入 URL。
- 不写 `"headers": null`，因为原生 Pi 校验会拒绝。
- 只要有 HTTP 服务未配置 `Authorization`，就加入 `botsteamOAuthStore`（私有令牌文件路径）。

## Run 内行为（control.ts）

- **错误透传**：工具和资源调用的 `isError` 文本或异常信息原样交给模型，最多 4 KiB。转交前清除控制字符，并替换所有配置过的 env/header/query 值（含 URL 编码形式和 Bearer 令牌词）。需要登录时提示用户在设置中操作。
- **资源工具**：放行 `list_mcp_resources`、`list_mcp_resource_templates`、`read_mcp_resource`。stdio 和 http 各有一个 Pi 实例，两者注册的同名工具合并为一个：带 `server` 参数时分派到对应实例，不带时合并两边的列表结果。`server` 必须在 Run 允许列表内，control.ts 与 Go 都会检查。Go 端按只读 `mcp_execute` 授权。
- **deferred**：存在 deferred 服务时注册原生 `createToolSearchExtension()`，它在 `--no-extensions` 下同样可用。实测 deferred 工具不会出现在首次请求的声明里；`tool_search` 之后才声明；每次 `tool_search` 和每次工具调用都要经过 `mcp_execute` 授权。冻结规则：Run 开始后不再新增 direct 声明，deferred/hidden 注册仍放行（工具全部受允许列表约束且需逐次授权）。
- **stdio**：子进程留在 Pi 的进程组内。stderr 只在内存中保留最后 4000 字符，脱敏后仅用于连接测试原因。POSIX 只传 `PATH/HOME/TMPDIR/LANG/LC_ALL/SHELL`。Windows 额外传 `PATHEXT/SystemRoot/ComSpec/TEMP/TMP/USERPROFILE/APPDATA/LOCALAPPDATA/ProgramFiles…`（不区分大小写）；命令按 cwd+PATH+PATHEXT 解析，`.cmd/.bat` 通过 `cmd.exe /d /s /c` 执行，引号转义与 cross-spawn 一致（`node_modules\.bin` shim 做双重转义）。
- **连接测试**：所有服务强制按 direct 等待；单个服务最多等 20 s，Go 端总时限 30 s。每个服务返回 `state`、`tools`，以及 `reason`/`needs_sign_in`。原因来自 Pi 的启动提示（`failed:` / `needs sign-in` / 仍在连接）和传输诊断（ENOENT、提前退出 + stderr 尾部），再由 Go `ProbeHint` 补充可操作建议：旧 SSE 改用 /mcp、401/403、404/405、找不到命令、超时、无法连接。测试从不调用工具。

## OAuth

- 原生 `createMcpExtension({credentials})` 接受任意凭据存储对象。control.ts 实现的存储与原生 `mcp-auth.json` 格式相同，键为 `mcp__<name>|<url>`，加锁方式兼容 proper-lockfile（`<file>.lock`、`mcp-auth-refresh-<hash>.lock`）。文件位于 `<dataDir>/mcp-oauth/mcp-auth.json`（0600，目录 0700），不写入 `~/.pi`。刷新后的令牌会写回该文件。
- **登录**：设置 → MCP → 登录（OAuth）→ `action:"signin"`。Go 在私有目录中临时写入只含该服务的 `mcp.json`，以 `PI_CODING_AGENT_DIR=<dataDir>/mcp-oauth` 运行原生 `pi mcp login <id> --timeout 300`（非 TTY 时只等待 loopback 回调），由 Pi 打开系统浏览器，完成后删除临时配置。完整流程包括发现（RFC 9728/8414）、DCR/CIMD、PKCE、`iss` 校验。同一时间只允许一个登录。
- **退出登录**：Go 在锁内删除该名称+URL 的键，比较时 URL 先规范化；兼容旧的纯 URL 键。
- **Run 不会打开浏览器**：`openUrl` 会直接抛错，`/mcp` 命令被丢弃；需要登录时，工具和测试只报告“需在设置中登录”。

## 验证（2026-11-16，本机 macOS arm64）

- `TestBundledPiMCPErrorsResourcesAndDeferred`（真实 Pi + bridge + 假模型）：从设置到快照到调用全链路。错误透传且令牌被替换为 `[redacted]`；list/read 资源成功；不在允许列表的 server 被 Go 拒绝；tool_search 加载 deferred 工具后调用成功；5 次授权全部为 `mcp_execute`。
- `TestMCPOAuthSignInPrivateStoreRefreshAndSignOut`：本地 OAuth 2.1 夹具（DCR + PKCE + refresh 轮换 + 401 challenge），用假的 `open` 模拟浏览器。登录前显示需要登录且未打开浏览器；登录后令牌存入私有文件（0600），`~/.pi` 无写入；Run 等效测试连接成功并把刷新后的令牌写回；退出登录后再次显示需要登录。
- `BOTSTEAM_MCP_INTEROP=1 TestMCPInteropEverything`（官方 server-everything 2.3.0）：stdio 与 Streamable HTTP 均连接并发现 17 个工具；在设置中保存为 `~/…` 的命令可启动；`/sse` 显示 SSE 提示；命令不存在、端口不通都给出原因，且不含密钥。
- 未验证：Windows 原生运行（只有纯函数单测），真实第三方 OAuth 提供方（如 Sentry/Figma）的登录页，以及 CIMD 路径（夹具不声明 CIMD，因此走 DCR）。
