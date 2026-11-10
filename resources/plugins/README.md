# Native examples / 原生示例

Build / 构建: `go run ./cmd/plugin-assets -out build/plugins`.
The current Go GOOS/GOARCH target is used. One executable is built and copied as regular files into both packages; no symlinks or committed binaries.
使用当前 Go GOOS/GOARCH，只编译一次并复制到两个包；不使用符号链接，不提交二进制。

- `example-text`: `sample-plugin text`, tool `stats`, arguments `{ "text": "hello" }`.
- `example-json`: `sample-plugin json`, tool `format`, arguments `{ "text": "{\"a\":1}", "indent": 2 }`; indent integer 0–8 (default 2); 0 compact, 1–8 pretty / 0 压缩，其余缩进。

Both are trusted local native code, not sandboxed. Inputs and outputs are bounded by the sample helper; native host requests are additionally limited to 1 MiB. No network, secrets, or external dependencies. Invalid JSON/arguments fail rather than executing code.
两个示例是受信任的本地原生代码，非沙箱；输入输出有界，原生宿主请求另限 1 MiB。无网络、密钥或外部依赖；非法 JSON/参数直接报错。
Limits / 限制: UTF-8 text <=64 KiB, argument JSON <=128 KiB, protocol message <=256 KiB, formatted output <=512 KiB / 文本、参数、协议消息和格式化输出分别限制如上。

Startup installs only missing allowlisted packages into private data/plugins. Existing packages and enabled.json are never upgraded or replaced. Default disabled: inspect and explicitly enable each package in BotsTeam. To reinstall, explicitly remove its directory first; consent is tied to manifest+executable digest.
启动仅安装缺失的白名单示例，绝不覆盖已有包或 enabled.json。默认禁用，须检查后手动启用；要重装请先主动删除对应目录，授权绑定清单和可执行文件摘要。

## Standard MCP / 标准 MCP

Either copy of `sample-plugin --mcp` serves both `text_stats` and `json_format` over stdio. `mcp.example.json` is an optional mcpServers config generated with the build output's absolute executable path. After moving/copying the bundle, update command to the actual absolute path. Import manually in any compatible MCP client; nothing is auto-enabled or auto-imported. No shell, token, or environment variables are needed.
任一副本加 `--mcp` 即通过 stdio 提供两个工具。可选配置 mcp.example.json 使用构建输出的绝对路径，移动后须修改 command；手动导入兼容 MCP 客户端，不自动导入或启用，无需 shell、令牌或环境变量。
