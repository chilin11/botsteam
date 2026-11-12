# Bundled native plugins / 随包原生插件

Build: `go run ./cmd/plugin-assets -out build/plugins` (generated output, never an installed directory).
`bundled.json` is the source of membership; the generator compiles each helper once for the current Go GOOS/GOARCH, copies regular executables, adjusts Windows `.exe` commands and writes the target index. No external Node/Python/CLI dependency is needed at runtime.

| ID | Kind | Native tools |
| --- | --- | --- |
| devkit | official | calc, time, hash, encode, uuid, regex |
| doc-reader | official | info, read (.docx/.xlsx/.pptx text extraction) |
| deps-audit | official | inventory, scan, query (OSV advisories) |
| example-text | example | stats |
| example-json | example | format |

启动仅补装索引内缺失包，默认停用；不覆盖任何已有副本或 enabled.json。显式设置页操作才可启用或用当前 App 随包副本替换，替换会丢弃该插件目录的本地修改。摘要仅覆盖 manifest 与入口可执行文件，不是完整供应链签名。原生代码使用系统账号执行，**不是沙箱**；官方身份不绕过项目批准。

Official plugins speak BotsTeam protocol 1, one process per call; **they do not implement MCP**. Only either copy of `sample-plugin --mcp` exposes both `text_stats` and `json_format` as standard MCP tools. The generated `mcp.example.json` points to the build directory; update the absolute command path after moving the bundle. Do not expose the App API or share its token to use a helper.

`devkit` is local computation with embedded timezone data; JWT decoding does not verify signatures. `doc-reader` is read-only project-relative text extraction, not Office rendering or OCR. `deps-audit` sends only ecosystem/package/version to api.osv.dev (including private names if present), never installs dependencies, and reports missing details/partial coverage rather than claiming safety.

完整使用、能力授权、限制、可选 input_schema 子集及开发契约见 [docs/PLUGINS.md](../../docs/PLUGINS.md)；产品选型见 [official-plugins.md](../../docs/design/official-plugins.md)。
