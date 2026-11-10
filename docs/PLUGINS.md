# 插件与 MCP 兼容

## 推荐路线

**通用工具优先 MCP；应用专属能力保留原生插件。** 不要求第三方服务改成 BotsTeam 协议，也不模拟别家整套插件宿主。参考 PI-Desktop 的目录清单、显式启用与受监督进程设计，但不复制其运行时或声称原生清单兼容。

| 来源 / 能力 | 当前支持 | 限制 |
| --- | --- | --- |
| 标准 MCP stdio 服务 | 已有程序命令、参数、工作目录和私密 env；原生 Pi 握手、工具发现与调用 | 程序及其 Node/Python/uv 等依赖须已安装；保存/导入不自动安装或运行 |
| 标准 MCP Streamable HTTP | HTTP(S) URL 和私密 headers | 不含 OAuth、URL Token/查询参数、旧 HTTP+SSE 传输；第三方行为需逐项验收 |
| Claude Desktop / Claude Code / Cursor 风格 | 显式粘贴 `{"mcpServers":{...}}` JSON 导入与导出 | 兼容配置形状，不代表这些产品的所有插件均已实测 |
| VS Code 风格 | `{"servers":{...}}` 或 `{"mcp":{"servers":{...}}}` JSON；可导出 servers 形状 | 不求值 `${input:...}` / `${env:...}`；请在私密字段手动填写 |
| OpenCode 风格 | `{"mcp":{name:{type:"local",command:[...],environment:{...}}}}`；remote URL/headers | OAuth、特殊宿主字段拒绝导入；不是 OpenCode JS 插件兼容层 |
| BotsTeam 原生插件 | `plugin.json` + 包内原生程序，JSON stdin/stdout protocol 1 | 受信任宿主程序，不是 OS 沙箱；本地项目使用，SSH 不静默回退本机 |
| PI-Desktop / VS Code 等专有插件 | 可复用其独立 MCP 服务或适配工具逻辑 | 面板、扩展 API、hook、常驻服务及专有清单不能直接安装 |

MCP 资源、提示词、OAuth、插件商店、自动下载/更新不在本次新增范围；当前接入目标是 **tools 工具生态**。不提供“兼容全部 MCP 服务/所有客户端”的保证。

## 导入已有服务

设置 → MCP → **导入配置**：

1. 粘贴完整 JSON（最多 128 KiB）；当前不解析 JSONC 注释、尾逗号或 TOML。不要把含密钥 JSON 发进聊天或日志。
2. 点“预览导入”。显示可新增服务、规范化 ID、重名/不支持项及跳过原因；最多每项目 16 个服务。
3. 检查后点“保存导入项（全部禁用）”并确认。使用现有 revision/CAS 保存；不覆盖同名服务，不启动程序、不联网，也不导入来源的 autoApprove。
4. 打开服务，核对程序/地址/私密字段。可显式“测试已保存连接”，只做握手及工具发现，不调用模型或工具。
5. 确认可信后再启用，后续 Run 冻结配置；连接及工具调用继续经过项目 MCP 授权。

来源服务名按小写字母/数字/下划线规范化；冲突项跳过，不自动覆盖或偷偷改现有服务。动态 `!command` / `${变量}`、保留环境身份变量、未知关键字段和旧 SSE 声明均不会被猜测转换。

导出提供 `mcpServers` / `servers` 两种 JSON。**env/headers 的值全部清空，必须在目标客户端重新填写**；不带来源启用状态，目标客户端仍可能在加载配置时启动程序。命令、参数、URL 保留原值，分享前仍须检查其中是否有人手动放了秘密。导入导出不读取其他应用的私有文件，也不写 localStorage。

## 随包提供的两个样例

构建：

```sh
go run ./cmd/plugin-assets -out build/plugins
```

macOS/Windows 原有构建入口均调用该生成器，并由 Electron 明确带入 `Resources/plugins` / `resources/plugins`。macOS 显式签署样例 helper。启动时仅补装缺失的 `example-text` / `example-json` 到应用私有数据的 plugins 目录；**默认禁用，已有包和 enabled.json 不变**。不自动升级用户副本；需要重装时先主动移走/删除样例目录，再启动。

| 样例 | 原生工具及输入 | MCP 工具名 |
| --- | --- | --- |
| 文本统计 `example-text` | `stats`，`{"text":"你好 world\n"}` | `text_stats` |
| JSON 格式化 `example-json` | `format`，`{"text":"{\"n\":9007199254740993}","indent":2}` | `json_format` |

原生使用：设置 → Plugins 检查摘要与手动启用；Bot 按需 `plugin_list` 后 `plugin_call`。执行仍需 `plugin_execute` 授权，内置身份不绕过现有经理。

二者无网络/文件系统操作，不需要额外 Node/Python；文本最多 64 KiB，参数 JSON 最多 128 KiB、协议消息 256 KiB、格式化输出 512 KiB。字符按 Unicode code point（不按字形簇），词按空白分隔（不是中文分词）；行数不把末尾换行再计为空行。JSON 保留数字拼写和键顺序，不经浮点数转换。

### 给其他 MCP 客户端使用

任一 `sample-plugin` 副本加 `--mcp`，同时提供两个工具。示例：

```json
{
  "mcpServers": {
    "botsteam-examples": {
      "command": "/absolute/path/to/example-text/sample-plugin",
      "args": ["--mcp"]
    }
  }
}
```

Windows command 使用实际绝对路径到 `sample-plugin.exe`，JSON 反斜杠须转义。生成的 `mcp.example.json` 带构建输出路径；**包移动到安装目录后必须改为实际程序路径**，不能照抄构建机路径。不要为此开启 BotsTeam 的公网 API 或共享 App Token。

MCP helper 实现标准 stdio JSON-RPC initialize、notifications/initialized、ping、tools/list、tools/call；支持协商 2024-11-05、2025-03-26、2025-06-18、2025-11-25。旧版本返回文本内容，新版本同时返回 structuredContent；工具参数错误为 isError，不回显原始秘密输入。stdout 只含协议，诊断走 stderr。它不是完整应用插件 SDK。

## 验证与未覆盖

- 纯工具/协议测试、真实原生进程与现有 Manager 的授权调用、标准 MCP 子进程调用，以及项目自带 Pi 对两个真实工具的发现均通过。
- 配置转换与 UI 预览/确认保存/冲突/换项目/无私密值导出回归通过；完整 Electron 页面使用隔离后端/数据验收，导入保持禁用，显式连接测试发现 2 工具，0 任务/模型请求。
- 已接入 macOS/Windows 构建和打包资源清单，并验证实际生成物及打包校验。未在本轮重新发布或替换正式 App，未做 Windows 原生运行、外部 Claude/Cursor/VS Code/OpenCode 的逐产品 GUI 实机验收，未访问第三方付费/私密 MCP 服务。

参考：PI-Desktop 插件规范固定提交 `ef4baeb92f68ffef5db70b82fcdab2b059774075`，见 [已有审计](design/plugin-system-audit.md)；标准工具协议见 [MCP tools specification](https://modelcontextprotocol.io/specification/2025-06-18/server/tools)。
