# 插件与 MCP 兼容

## 推荐路线

**通用工具优先 MCP；应用专属能力保留原生插件。** 不要求第三方服务改成 BotsTeam 协议，也不模拟别家整套插件宿主。参考 PI-Desktop 的目录清单、显式启用与受监督进程设计，但不复制其运行时或声称原生清单兼容。

| 来源 / 能力 | 当前支持 | 限制 |
| --- | --- | --- |
| 标准 MCP stdio 服务 | 已有程序命令、参数、工作目录和私密 env；`~/`、`${workspaceFolder}`、相对 cwd；原生 Pi 握手、工具发现、调用与资源 | 程序及其 Node/Python/uv 等依赖须已安装；保存/导入不自动安装或运行；Windows 仅单元测试 |
| 标准 MCP Streamable HTTP | HTTP(S) URL、私密 headers 与私密 URL 查询参数；无 Authorization 头时可在设置中 OAuth 登录 | 不支持旧 HTTP+SSE 传输（提示改用 /mcp）；第三方行为需逐项验收 |
| Claude Desktop / Claude Code / Cursor 风格 | 显式粘贴 `{"mcpServers":{...}}` JSON 导入与导出 | 兼容配置形状，不代表这些产品的所有插件均已实测 |
| VS Code 风格 | `{"servers":{...}}` 或 `{"mcp":{"servers":{...}}}` JSON；可导出 servers 形状 | 不求值 `${input:...}` / `${env:...}`：导入后该私密字段留空，需手动填写 |
| OpenCode 风格 | `{"mcp":{name:{type:"local",command:[...],environment:{...}}}}`；remote URL/headers | `{env:X}` 留空待填；OAuth 等宿主字段忽略并提示；不是 OpenCode JS 插件兼容层 |
| BotsTeam 原生插件 | `plugin.json` + 包内原生程序，JSON stdin/stdout protocol 1 | 受信任宿主程序，不是 OS 沙箱；本地项目使用，SSH 不静默回退本机 |
| PI-Desktop / VS Code 等专有插件 | 可复用其独立 MCP 服务或适配工具逻辑 | 面板、扩展 API、hook、常驻服务及专有清单不能直接安装 |

MCP 工具、资源（list/read）、全局服务、按需搜索（deferred + tool_search）与 OAuth 登录见 [MCP 兼容设计](design/mcp-compat.md)。提示词、插件商店、自动下载/更新不在范围内。不提供“兼容全部 MCP 服务/所有客户端”的保证。

## 默认代码查询（Pi，本地与 Remote SSH）

有目录、允许文件工具的 Pi Bot 默认拥有 `code_query`，不需要设置 MCP 预设、保存服务或给现有项目做迁移。只有实际查询才启动相应后端，普通聊天不启动索引。Antigravity 使用其原生工具链；无目录、目录缺失及文件组关闭的任务不提供此能力。

| 后端 | 查询操作 | 适用场景 |
| --- | --- | --- |
| [gopls](https://github.com/golang/tools/blob/1f9922d1dcc5836d5c5bcb552c8fed230f885372/gopls/doc/features/mcp.md) | `go_search`、`go_symbol_references`、`go_package_api` | 区分 Go 的同名方法和真实调用方；只看已保存的代码 |
| [Serena](https://github.com/oraios/serena/tree/5e4f5cd173c7ff3eed37ee3f1de6c266b937c5dc) | `find_symbol`、`find_referencing_symbols`、`get_symbols_overview` | 已支持语言的符号、大纲、引用；不开网页面板或 REPL |
| [ast-grep](https://github.com/ast-grep/ast-grep-mcp/tree/51d5a23f025c73c02032a98748dc06942548c5e1) | `find_code`、`find_code_by_rule` | 按语法结构查模式，不等同于语义引用；普通文字继续用 `grep` |

参数只含操作名及查询字段，路径相对于项目根。**本地在本机运行；Remote SSH 通过当前 Run 绑定的 helper 在远端运行，绝不把远端目录当本地路径。** 第一次使用需要可用工具或能准备依赖的网络、可写用户缓存和足够磁盘；离线且未准备、语言不受支持或 helper 过旧时会报错，不能据此判定“无匹配”。旧 helper 须更新后重新连接。

已知要查同一工程的多个 Go 问题时，用 `go_batch`，例如 `{"operation":"go_batch","args":{"queries":[{"operation":"go_search","args":{"query":"Handler"}},{"operation":"go_symbol_references","args":{"file":"handler.go","symbol":"Handler"}}]}}`。一批 2–4 项，仅限表中的三个 Go 操作；每项仍校验工作区范围，按请求顺序返回 `results`，共用 32 KiB 文本预算，截断按项标记。只在**这一批**共用语言服务，下一次请求重新读取已保存的工程；不要把依赖前一项结果的探索或写入夹进一批。单项、Serena、ast-grep 的用法不变。

缺少对应工具时，批准后的查询会在**项目所在主机**准备固定版本到 `~/.botsteam/code-tools`，不需要 sudo 或编辑预设。只安装所用后端，后续复用；本次 macOS arm64 三种后端完整缓存约 627 MiB，下载和编译期间还需要临时空间，各平台大小不同。Python 符号分析带固定 `ty`，不需要 Node；其他语言仍取决于对应 LSP 和项目工具链。已有第三方配置不参与内置查询。

沿用 `mcp_execute` 审批，拒绝则不启动查询。语言服务以执行端当前用户运行，可加载项目依赖、写缓存或索引；这是固定查询操作，不是 OS 沙箱。没有开放通用远端 MCP 配置或把主机模型凭据发送到远端。用户另行配置的 MCP 服务仍保持原启用状态、白名单和审批策略。

## 内置网页搜索（不需要装插件）

所有本地或 SSH 项目的 Pi Bot 默认都有 `web_search`，不依赖角色「浏览器」工具组。查询由 BotsTeam 主机发出，沿用当前项目 `network` 审批，不经过 SSH，不发送工作区文件或登录状态。只使用公开查询词；返回最多 8 条标题、链接和短摘要，视为外部资料。Antigravity 仍用 agy 自带搜索。

在 BotsTeam 主机打开 **设置 → 服务商 → 网页搜索服务**。默认 DuckDuckGo HTML 免密钥；遇到验证码、限流或格式变化明确报错，不自动重试或切换。可改用 Brave Search，使用自己的 API key，可能消耗服务商额度；密钥仅保存在主机私密配置，不返回给网页、不传给模型或 SSH 主机。切回 DuckDuckGo 会清除保存的 Brave 密钥。新设置从下一次搜索生效。

## 导入已有服务

设置 → MCP → **导入配置**：

1. 粘贴完整 JSON（最多 128 KiB）；当前不解析 JSONC 注释、尾逗号或 TOML。不要把含密钥 JSON 发进聊天或日志。
2. 点“预览导入”。显示可新增服务、规范化 ID、需手动填写的私密字段、忽略字段及跳过原因；项目与全局各最多 16 个服务。
3. 检查后点“保存导入项（全部禁用）”并确认。使用现有 revision/CAS 保存；不覆盖同名服务，不启动程序、不联网；来源 `timeout` 会导入，`alwaysAllow/autoApprove` 被忽略（BotsTeam 权限照常生效）。
4. 打开服务，核对程序/地址/私密字段。可显式“测试已保存连接”，只做握手及工具发现，不调用模型或工具。
5. 确认可信后再启用，后续 Run 冻结配置；连接及工具调用继续经过项目 MCP 授权。

来源服务名按小写字母/数字/下划线规范化；冲突项跳过，不自动覆盖或偷偷改现有服务。`${VAR}`/`${env:…}`/`${input:…}`/`{env:…}`/`Bearer ${TOKEN}` 从不导入字面量：对应私密字段留空并提示填写；命令/参数中的变量、`!command`、保留环境身份变量与 `type:"sse"` 跳过；URL 中的 `?apiKey=` 转为私密查询字段。

导出提供 `mcpServers` / `servers` 两种 JSON。**env/headers/查询参数的值全部清空，必须在目标客户端重新填写**；不带来源启用状态，目标客户端仍可能在加载配置时启动程序。命令、参数、URL 保留原值，分享前仍须检查其中是否有人手动放了秘密。导入导出不读取其他应用的私有文件，也不写 localStorage。

## 随包插件：三款官方工具 + 两个开发样例

构建：

```sh
go run ./cmd/plugin-assets -out build/plugins
```

macOS/Windows 原有构建入口均调用该生成器，由 Electron 带入 `Resources/plugins` / `resources/plugins`。`resources/plugins/bundled.json` 是构建、安装和打包校验的唯一成员清单；macOS 按生成后的索引逐个签署 helper。启动只补装缺失包到应用私有数据目录的 `plugins/`，**默认停用，不覆盖已有副本、不写启用状态**。

### 官方工具（无需安装 Node/Python 或额外 CLI）

| 插件 | 工具 | 适用场景与边界 |
| --- | --- | --- |
| 开发工具箱 `devkit` | `calc`、`time`、`hash`、`encode`、`uuid`、`regex` | 精确有理数运算、时区/时间戳、校验和、编码/JWT 解码、UUID、RE2 正则。纯本地计算、系统时钟与随机数，无网络/项目文件操作。JWT **不验签**。详细语法见 [Devkit](../internal/officialplugins/devkit/README.md)。 |
| 文档读取 `doc-reader` | `info`、`read` | 把项目内 `.docx/.xlsx/.pptx` 提取为模型可读文本，先看结构再按 Unicode offset 分页；Excel 可选工作表，公式只读缓存值。**近似文本提取，不是 Office 渲染器**；不支持旧格式、PDF、加密文档或 OCR。 |
| 依赖漏洞审计 `deps-audit` | `inventory`、`scan`、`query` | 离线盘点锁文件、项目漏洞匹配、添加依赖前查询版本。不安装或升级依赖；联网仅向 `api.osv.dev` 发送生态、包名和版本，**可能包括私有包名**。公告匹配不等于可利用性结论，未查到不代表安全。 |

文档与审计工具使用 `file_read`，审计另声明 `network`。当前授权粒度为插件级，因此离线 `inventory` 仍会经过该插件声明的全部授权，但实现不联网。所有调用还需 `plugin_execute`；官方身份不绕过批准。工作区读取经 `pluginkit` 限定相对路径，跳过链接和受保护数据；这属于官方实现的自约束，**不能约束任意第三方原生代码，不是 OS 沙箱**。SSH 项目仍拒绝本机原生插件，不静默落到客户端。

审计支持常见 npm/package-lock（含 shrinkwrap）、pnpm 5/6/9、Yarn、Go require/replace、requirements、Poetry/uv/Pipfile、Cargo、Composer、Gemfile、Gradle lockfile、Pub；YAML/TOML 是有限格式解析，不求值。范围依赖、未解析条目和缺少锁文件的清单会提示而非猜版本。发现深度最多 5 层、128 锁文件、5000 唯一包；单锁文件 32 MiB、读取预算 64 MiB（最后一个有界读取可能跨过预算），网络阶段 35 秒。`max_vulns` 默认 50，限制详情抓取而非匹配总数；缺失详情保留 `UNKNOWN`，结果最多 500 个包/公告对，截断明确提示。Go directive 是最低/请求工具链，不代表实际运行版本；严重度仅使用数据库明确值，CVSS 向量不自行换算评分。

### 启用与更新

设置 → Plugins 可看版本、随包来源、指纹、能力和工具名，再手动启用。Bot 先 `plugin_list`，再 `plugin_call`。目录较小时返回完整 schema；超过约 12 KiB 时切到全插件索引，再用 `plugin_list({"plugin_id":"doc-reader"})` 按插件读取详情；不再因排在后面而静默遗漏插件。不把所有 schema 常驻塞进每轮工具定义。

安装副本与当前 App 随包副本不同时，设置页提供**替换为随包版本 / 恢复随包版本**，并显示“本地副本不同”，不把同名包冒充已验证官方代码。这不做语义版本大小判断，可能是更新、降级或恢复本地修改；必须点击并确认。动作会替换该插件目录、丢弃其本地修改；启用状态保持并绑定新摘要，声明的能力仍逐次受现有项目批准检查。更新不是网络下载；失败返回可见错误。manifest+可执行文件摘要**不是整包签名**，额外动态库/脚本不在摘要覆盖范围。

### 保留的开发样例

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

## 原生插件开发契约

`plugin.json` 仍使用 protocol 1、包内相对原生程序与一次调用一个子进程。工具现在可选声明 `input_schema`；未声明的旧插件继续工作。声明后，宿主在申请授权及启动进程**之前**校验参数，错误只指出字段与规则，不回显输入值；插件仍须自行校验。

```json
{"name":"read","description":"Read a project document","input_schema":{"type":"object","properties":{"path":{"type":"string","minLength":1},"limit":{"type":"integer","minimum":1,"maximum":100,"default":20}},"required":["path"],"additionalProperties":false}}
```

当前支持的封闭子集：`type`（object/string/integer/number/boolean/array）、`description`、`properties`、`required`、`additionalProperties:false`、string/number/integer 的 `enum`、`minimum/maximum`、`minLength/maxLength`、`items`、`minItems/maxItems`、`default`。根必须是 object；每个 object 必须关闭额外属性。最多四层、每对象 64 属性、每 schema 8 KiB。integer 当前要求 JSON 整数字面量且可放入 int64。`default` 只作描述/校验，不自动改写参数。未知关键字（包括 `$ref`、`oneOf`、`pattern`）使清单无效，避免“声明了却未校验”的错觉；不是完整 JSON Schema 实现。

共享 `internal/pluginkit` 提供单次 stdin/stdout 协议、严格对象参数、有界响应和官方插件的只读文件辅助方法；stdout 只有 protocol/call_id/result/error，诊断走 stderr。宿主保留原有 Run 身份、项目权限、45 秒执行超时、进程树回收与输出限额，不引入第二套 Agent/队列/扩展运行时。**三款官方工具当前是 BotsTeam 原生协议；只有两个样例另带 `--mcp`，不要把官方工具当 MCP 服务启动。**

产品设计、选型理由及后续候选见 [官方插件方案](design/official-plugins.md)。

## 验证与未覆盖

- 纯工具/协议测试、真实原生进程与现有 Manager 的授权调用、标准 MCP 子进程调用，以及项目自带 Pi 对两个真实工具的发现均通过。
- 配置转换与 UI 预览/确认保存/冲突/换项目/无私密值导出回归通过；完整 Electron 页面使用隔离后端/数据验收，导入保持禁用，显式连接测试发现 2 工具，0 任务/模型请求。
- 已接入 macOS/Windows 构建和打包资源清单，并验证实际生成物及打包校验。未在本轮重新发布或替换正式 App，未做 Windows 原生运行、外部 Claude/Cursor/VS Code/OpenCode 的逐产品 GUI 实机验收，未访问第三方付费/私密 MCP 服务。

参考：PI-Desktop 插件规范固定提交 `ef4baeb92f68ffef5db70b82fcdab2b059774075`，见 [已有审计](design/plugin-system-audit.md)；标准工具协议见 [MCP tools specification](https://modelcontextprotocol.io/specification/2025-06-18/server/tools)。
