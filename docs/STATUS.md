# BotsTeam 审查与验证记录

## 2026-12-02：编码效率（Shell 头尾日志、命令回执、Go 批量查询、逐轮差异）

参考 DSH `deepseek-ai/deepseek-harness@841f76d3`，在现有执行路径内实现，不增加提示注入、常驻 LSP 或第二套执行框架。

- **SSH 长命令输出**：`remotessh/shell_output.go` 同时保留开头和结尾，总预算 128 KiB，返回 `omitted_bytes`。截断点保持 UTF-8 完整，截断处两侧仍做脱敏。旧版远端 helper 照旧只返回前缀加 `truncated:true`，不伪造结尾。
- **命令回执**：
  - `task_result.command_evidence` 从持久工具事件中投影最近的 bash/powershell 执行，含 Run、传输方式（local/ssh）、退出码、耗时，以及与之后写入的先后关系。
  - 命令只原样显示字面检查命令（如 `go test ./...`、`npm run lint`），其余一律省略参数。回执永远标为 `recheck_required`，退出码 0 不等于测试通过。
  - 交接说明只指向回执，不把回执改写成结论。
- **Go 批量查询**：
  - `code_query` 新增 `go_batch`，一次接受 2–4 个只读 Go 查询（search / references / package_api），在单个短命 gopls 进程内完成，结果与逐条查询一致。
  - 实测中位数：本机 246 → 78 ms，回环 SSH 309 → 103 ms。
  - 不做跨请求常驻：实测常驻 gopls 在写入后约 0.5 s 内会返回旧结果。
- **逐轮差异**：
  - 本地和 SSH（Pi 或 ACP 的 `ssh_*`）的 write/edit 发布成功后，由同一个 `observeWrite` 记录改动行。只保存改动行，保存在私有、7 天过期、最多 512 条的回执库里。
  - SSH 只在被替换的版本正是读到的版本时记录，排除读与写之间的并发修改。
  - 「本轮改动」中的文件以只读面板逐次显示。没有回执时明确提示不可用，不拿当前文件或 Git 状态顶替。
  - 疑似敏感内容和超限内容只标注原因，不保留内容。Shell、外部编辑和本机 ACP 原生写入不在记录范围内，也不提供回滚按钮。
- **ACP 修复（核对 ACP 路径时发现）**：
  - 桥接层原先把 `session/update` 的 `content` 一律按对象解析，而 `tool_call_update` 中它是数组，因此带输出或 diff 的工具完成回执全部被丢弃。工具在回合结束时被标为结果未确认，ACP 的编辑也就不计入改动文件。
  - 现在先只解析外层，再按更新类型分别解析 `content`。
  - AGY 1.5.18 本机命令仍能拿到退出码：保留 agy 报告的结果，等核对到本机步骤记录后再结束。
  - 本机 ACP 端到端测试在修复前复现为 `unconfirmed`，修复后通过。
- **验证**：
  - ACP-over-SSH 派工的 `ssh_edit` 同样留下改动行回执，被拒的那次不留回执。ACP 本机命令回执为 `transport:local`，不编造退出码。
  - 真实捆绑 Pi + 回环 SSH 端到端：远端 edit 留下改动行回执，远端构建命令回执为 `transport:ssh`、`exit_code:0`，且不含输出和 token。
  - 隔离 Chromium（临时 profile）跑通逐轮差异面板。
  - 真实 gopls 批量查询验收。
  - 全树 `go test -race ./...`、`npm run check` 和前端回归通过。
  - 未构建或替换 App，未连接真实远端主机。

## 2026-11-27：Antigravity（agy）ACP 本机执行与跨端发起

- **原因**：用户经 CPA 转发 Antigravity OAuth 后被封号。现通过 ACP 运行 Google 官方、未修改的 `agy`（≥1.5.1），BotsTeam 不碰 token，不调用 Google 内部接口，也不显示额度。论坛回复只点名 T3，未认可 BotsTeam。详见[设计与边界](design/antigravity-acp.md)。
- **当时范围**：Mac App、已登录手机和局域网/HTTPS 网页可发起本机直聊和交互式派工。后续已加入 SSH 和交互式团队自动审查；当前准入以 [ACP 设计与边界](design/antigravity-acp.md) 为准。
- **运行限制**：同一时间最多运行一个 ACP 任务。出现 `403 TOS_VIOLATION` 时立即停用、不重试，封禁标记持久保存，申诉恢复后由用户手动解除。账号与本机 Antigravity IDE/CLI 共用钥匙串登录。
- **取代旧结论**：下方「不增加 ACP」的记录不适用于此例外。其余编码仍只走 Pi 引擎，不引入第二套代理框架。
- **委派验证**：通过配对手机 HTTPS 和局域网登录接口提交，真实调度器 + 模拟 agy 均完成直聊、Leader 派工和继承交付的续改。未登录、缺 CSRF、仅远程 Bearer、直接伪造派工及远程管理入口均被拒。单次审批不会升级到持久授权。
- **原单聊版本的验证**：
  - 全树 `go test -count=1 -race ./...` 和 `go vet ./...` 通过，`scripts/checks.cjs` 通过。
  - fake agent 跑通 engine、store、api、broker 端到端。
  - 真实 agy 1.5.18 在临时 HOME 下通过未登录路径冒烟测试。
  - 隔离后端在浏览器里核对过安装、未登录状态和服务商卡片。
- **未验证**：真实登录后的完整对话（未向 Google 发送任何 prompt）。未构建或替换 App，未提交。

## 2026-11-05：预览、SSH 断线重连、免密登录与稳定本地签名

- **预览**：远端图片/PDF 等二进制（≤8 MiB）可预览；工具行与文件列表有显式“打开预览 / 打开 localhost:PORT”；Markdown 编辑器有“预览”模式；工作台“预览服务”可启动/停止每项目一个开发服务（本地与 SSH），远端监听端口可列出。
- **SSH 断线**：失败摘要改为 `SSH not connected: <原因>`；任务卡/文件面板「重新连接 SSH · 继续」；任务执行时自动重连（不批准任何新指纹或安装）。
- **免密登录**：密码主机可设置 App 专用 ed25519 密钥，验证密钥登录后才切换 profile 并删除保存的密码。
- **签名**：`scripts/make-signing-identity.sh` 生成本机自签名身份，`build-app.sh` 用它签名，designated requirement 绑定证书叶，重建后钥匙串/TCC 授权不再失效（首次切换需再授权一次）。
- **验证**：`go test -race ./...` 全部通过，含回环 SSH 端到端（密码重连 → 缺密码 409 → 设置免密 → 仅密钥重连 → UI 读取不自动重连、任务自动重连 → 指纹只确认一次）；Node 379/379；`desktop:test`；隔离后端 + Electron 截图核对任务卡与文件面板的重连入口。**未在真实 VPS 上验证免密与自动重连**；未替换已安装 App。

## 2026-11-05：移除 GPT Fast / service_tier 功能

- **原因（已核实）**：用户唯一的 GPT 链路（CPA 代理 → Codex team 账号）无论发送 `fast`/`priority`/`default`，响应的 `service_tier` 都是 `default`（`response.created` 甚至回显 `auto`）；历史 30 次 Fast Run 全部回退。用户决定删除该功能。
- **现状**：BotsTeam 不再向任何供应商请求注入 `service_tier` 字段（本机与 SSH `control.ts` 均删除注入与档位观测），不再显示闪电按钮、Bot/模型设置中的 Fast 选项或 Run 档位标签；`/api/models/service-tier` 与运行时 `service-tier` 回报端点已删除；Fast Run 的“禁用原生自动重试”特例随之移除，所有 Run 统一使用原生有界重试。
- **兼容**：不做破坏性迁移。`employees.service_tier` 列保留但不再读写；旧客户端提交的 `service_tier` 字段被忽略；历史 `service_tier_*` 事件保留在库中但不渲染。`models.json` 里旧的 `botsteam.serviceTier` 声明不再被读取。
- 下文历史记录中的 Fast 内容仅作存档；`docs/design/gpt-fast.md` 已删除。

## 最新工作区验收：Fast 闪电入口 + Linux VPS SSH

- **交付状态**：已按用户授权构建 App/DMG、备份替换并启动本地 App；本轮源码提交推送后由 GitHub Actions 单独验证。安装脚本未修改正式数据库、Provider 或用户 SSH 配置，实际启动前后全表/配置校验通过。
- **Fast 修复**：取消“必须先在模型编辑器声明能力”的前置条件；`gpt-*` 与任意 Provider 路径前缀后的 GPT leaf，在已配置 Responses/Chat 协议下默认可请求 Fast。保留 standard-only/priority 覆盖，修改配置不伪造 user-tested。支持手动 ID 继承已配置协议，明确 standard 与 Auto 的区别；不支持模型可 Auto 清旧设置，保存失败可重试，不串 Bot/不改变当前 Run。
- **闪电入口**：按用户要求底栏仅一个 SVG 闪电（30×28 按钮、16px 图标），开启实心高亮，标准/Auto 中性描边；保留 tooltip、aria 状态与三档弹层，不再显示 Fast 文字。真实 Chromium 检查深/浅色、开/关、无溢出。未声明能力的 `gpt-custom` 与 `cpa/gpt-custom` 各从 UI 保存并经官方 Pi 实发三档，六次请求均为 `fast/default/缺省`；刷新与切 Bot 各自保留。
- **SSH 不再 Mac 专属**：共享 Go SSH/SFTP 支持三种客户端 amd64/arm64，默认按远端能力开放 Linux amd64/arm64 POSIX，并保留原 macOS arm64 远端。客户端 OS 不再因缺少某一精确矩阵条目而被挡；Windows 远端执行仍不支持。支持、实测覆盖与整个桌面包可用性分别说明，见 [remote-ssh.md](design/remote-ssh.md) 第0节。
- **真实 Linux 证据**：macOS→Linux arm64 55 项、独立 Linux arm64 客户端→Linux arm64 56 项有效断言全部通过，原生 Debian12/glibc2.36 容器，无 Node/npm、客户端空 PATH，真实 SQLite/SSH/SFTP/官方 Pi。macOS→Linux amd64 模拟执行另有57项通过，且未使用验收放行变量；不把模拟称作原生 x86 或公网 VPS 实测。覆盖安装/信任/Provider 投放/文件-CAS-Git/工具-Shell/Fast 三档/历史/停止/真实 SSH 丢失→unknown 隔离→重连回执→恢复。
- **具体修复**：Linux 官方 Pi 单文件107260048字节超过原100MiB上限，调为128MiB并保持300MiB总量与其它归档防护；Unix nofollow/nonblock 拆到 safefile，规则和 diff 读取保持前后身份/类型校验；Windows 本机 trust 创建 protected DACL，验证 owner/ACE/reparse，使用 write-through 原子替换。Unix-only MCP 进程组夹具按 build tag 隔离，不阻碍 Windows 测试编译。
- **源码检查**：全树 `go test -count=1 -race ./...`、`go vet ./...`、前端188项、`npm run desktop:test`、六平台源码构建、Windows安全/Fast测试二进制交叉编译、gofmt/JS语法/`git diff --check` 通过；一次限定只读审查未发现具体问题。Ubuntu/Windows 原生 trust/ACL/safefile/Fast CI job 已补，运行结果与本机证据分开核对。交叉编译 CGO=0 不证明 SQLite 后端可在该平台运行；Linux 实测客户端单独使用 CGO=1。
- **发布包检查**：App/Pi/backend strict 签名、DMG checksum、图标字节及六个 helper 的 manifest SHA 校验通过。使用包内 backend、包内资产且不设资产/验收覆盖变量，重跑真实 Linux arm64 SSH 全链路57项有效断言，零失败，包含停止和断线回执恢复。
- **本地替换**：正式实例未运行、无未结束任务/Run/未清远端执行后备份到本会话 scratch `botsteam-fast-linux-20261029-180053/`。17张表3858行所有旧列逐行哈希、5份配置/信任文件、原数据库 inode 不变，`user_version=2`；310项包清单、全部实际网页资源与源码一致，SSH可用，active_runs=0/max_concurrency=4。正式只读能力API确认 CPA 的3个GPT型号均可请求Fast；未修改 Bot 档位、不调用模型。
- **边界与清理**：零真实/付费模型调用，未访问公网 VPS。Windows 整个原生 App、原生 x86、Windows/Linux 桌面包、真实供应商 Fast 速度/费用仍未验；CI 本机安全单测不等于完整跨系统连接验收。所有隔离 backend、SSH 测试容器/网络均关闭，临时 Docker 仅用于发布包验收。原先端口转发/远端二进制预览/会话回收的未完项不在本轮完成范围。

## 先前开发验收：Remote SSH 首个单元 + 逐 Bot GPT Fast（110f8c5）

- 范围：设计见 [remote-ssh.md](design/remote-ssh.md)（第 0 节为实际状态）与 gpt-fast.md（已删除）。只开放 `darwin/arm64->darwin/arm64:posix`；Linux/Windows 远端与非 macOS 客户端 fail closed。
- 本轮收尾修复：后端二次启动因 `known_hosts` 已存在而整体退出（`OpenTrustStore` 把 `IsExist` 当错误返回）——已修并加重启测试，且 SSH 初始化失败改为仅禁用 SSH（API 503），不再拖垮本地项目；首次连接需下载官方 Pi 时口令在下载确认前被清空导致“口令错误”——已修并加前端回归（含反向验证能抓住原缺陷）；创建 Bot 时空 `service_tier` 被拒（REST 测试失败）——创建时空串视为 auto，更新仍严格；远端写入授权资源改为“规范根/相对路径”；连接列表补 `user@host:port`；远端项目授权卡提示“远端 SSH 账号”。
- UI 交互（内置 Chromium ~1024 宽，深/浅、中/英，真实 sshd + 远端官方 Pi + LAN 假 Provider）：添加入口 → 表单 → 官方 Pi 下载同意 → 指纹核对 → 安装计划 → Provider 投放同意/撤销 → 目录浏览（私有目录祖先被拒）→ 打开项目 → 侧栏地球图标/输入栏 `SSH · 目录` → 远端 Run 两次授权、文件与 diff → Fast 切换（wire `fast`、Run 卡 confirmed）→ 团队模式 Leader Run → 断开 sshd 会话 → 隔离阻止新任务（草稿保留）→ 后端重启后隔离保留 → 重连后就绪页直接“读取清理回执”→ interrupted 并解除。顺带修：对话框滚动/按钮对齐/行内代码块底色断裂、忙碌态、断开后无返回、已存连接不像可点、离线项目只弹错误、重连后文件不刷新、设置角色列表一字一行。
- 检查：`ssh_e2e.py` 修复后重跑 53 项 failed=[]；Go `-race` store/remotessh/process/piruntime/permissions/core/engine/api 通过，`go vet ./...`、Windows/Linux 交叉 vet、gofmt 干净；前端 `scripts/*.test.cjs` 全绿（新增 `remote-regression`）。凭据扫描：App SQLite/WAL、后端日志、远端 home 与会话历史均无测试密钥/口令。
- 未做：高风险边界独立复审（审查代理额度冷却，改为主线程自查回执/回调/凭据/授权路径，未发现新缺陷）；端口转发；远端 BrowserPreview 二进制；远端会话清理；Linux/Windows 原生验收；真实 Provider Fast 计费与速度。
- 交付：App/DMG 构建、Pi/backend/外层 strict 验签与 DMG checksum 通过；包内 6 个 helper 与 manifest SHA 一致，用**打包后的 backend**（不设资产/验收环境变量）重跑真实 SSH E2E 53 项 failed=[]。全树 `go test -race ./...`、vet、`desktop:test` 通过后推送 `110f8c5`，CI 40961837359 两 job 成功。正式 App 未运行、无未结束任务时备份到本会话 scratch `botsteam-ssh-fast-20261029-145427/` 并替换启动：原 14 表 3856 行旧列哈希、4 配置、库 inode、310 项包清单与全部 web 资源一致，新增 `remote_executions/ssh_profiles/task_workspaces` 表，`user_version` 仍为 2（首个远端项目保存后才升 3，此前可回滚旧版），SSH 服务可用，active_runs=0。

## 先前修复验收：审查发现的交互与会话边界

- 完整最终回复：正常结算的 `FinalResult` 与 task/run/handoff 同一终态事件事务保存为 `reply`，交接摘要继续保持 8192 字节上限；主区和复制优先使用该 Run 的完整最终原文，重放、刷新、迟到任务快照均不再用摘要覆盖。人工停止和执行失败不发布完整成功回复，终态幂等与事务回滚保持；旧事件仍兼容摘要，不把历史 WIP 冒充真实最终回答。
- 连续执行流：脱敏不再隐式裁掉前 4000 字符，取消文本 8000 字符及 Run/条目的静默窗口；长流首部和最新尾部均可见，仍不展示文件正文或隐藏推理。Workbench 只使用共享活动投影或单独 fallback，删除重复工具状态 Map，交接/终态/重放共用同一来源。
- Browser 隔离：App 的文件刷新定时器仅更新文件元数据，不再 reload/重新导航当前 Browser；后台其他对话的 write/edit/bash、终态及历史回放均不能清空用户正在填写的网页。显式刷新、用户网址/文件导航和真实作用域 Browser 工具保持。
- 会话保留期：启动清理取目录、JSONL、marker 文件和 checkpoint `updated_at` 的最新活动时间，旧目录里的近期历史保留，仅真正闲置超过 7 天才删除；解析/读取异常保守保留。marker 使用 0600 临时文件原子替换，写入失败持久化不含私密错误内容的 Run 警告并在执行流可见。任务快照读取失败保留旧数据并提示，不自动重发写操作。
- 项目规则：续聊区分未变化的省略与删除全部规则后的显式 `[]`，并说明新快照替换旧规则；覆盖 Leader 与成员，不把删除后的旧规则重新注入，不更改固定 system/tools 或当前 Run 授权。
- 检查：engine/store 定向 race（含完整回复、停止竞态、事务回滚、缓存隔离、保留期、规则清空、marker 错误）及 vet 通过；受影响三份前端回归 97 项中 96 项首次通过，唯一新增用例修正真实 Run 建立前的占位卡片身份预期后定向通过，未重复全套。真实打包 Electron 隔离数据在 1024×680 验证完整回复/长流、SQLite→SSE 后台事件与重放不刷新表单、Browser 遮挡及深浅色边界；原生截图已查看，首张启动帧仅补抓执行流，零模型调用、零脚本错误。
- 交付：App/Pi/backend strict 签名、DMG checksum 通过；正式进程/8099 已退出且未结束任务/未结算 Run 为 0 后，备份到本会话 scratch `botsteam-ui-polish-20261029-111120/`，替换并启动正式 App。14 表 3856 行、4 配置、原库 inode、301 项包清单及实际 web 资源一致，active_runs=0、max_concurrency=4、无生产调试。未声称 Apple 公证、Windows、真实 Provider 长期缓存或此前已丢失内容恢复。

## 先前开发验收：分级派工、成员缓存续用与按 Bot 停止

- 分级：Leader 在新派工工具中提供 `routine/standard/complex` 与具体选人理由，常规优先匹配 Junior、模块内判断优先 Mid、方案/安全/数据/并发等复杂风险优先 Senior/Principal。目录补充实际可用工具组；保留自定义专长与显式选人，不按价格推断能力、不改模型/思考强度/并发数。分级是 Leader 判断而非引擎独立能力证明，保存在现有 `team_plan` 事件、Pipeline tooltip 与右侧详情，不进入动态 system。
- 一次能力升级：`ESCALATION_REQUIRED:` 使工作 failed、正常模型 Run settled，原下游不能将其当成功结果；待原 worker 完全结算后，Go 校验本轮来源、Junior/Mid → 不同 Senior/Principal、未被人工中断且仅一次，复制实际持久交接。单项和多项派工共用预算，重复同单项幂等，换 plan ID/同计划重复/再次升级均拒绝。普通执行环境错误不自动触发升级，不新增队列或数据库 schema。
- 缓存实际缺口已修：原 Leader/直接单聊已持久续用，但成员子任务全新。成员现在按项目+对话+Bot+Provider/模型续用私有 Pi 历史；同 Bot 并发时使用独立任务会话防互写，独占直到进程退出/事件排空/终态写入后释放。后续只追加当前任务身份/分级/依赖/交接，明确清空缺省旧输入，旧范围和权限不继承；审查门仍全新。真实捆绑 Pi 三轮 localhost Provider 夹具确认第三轮再次叫同成员时请求前缀逐字延续、缓存键/affinity/工具稳定且用量只计本轮。未改 CPA，不把夹具缓存读数当服务商实际命中率。
- 最新停止交互（替代前版步骤停止）：Pipeline 步骤只查看；固定成员栏每轮按 Bot 聚合，多步骤/追加计划同 Bot 只列一次，头像/名字/“停止”在宽窗和紧凑栏均常驻。一次冻结该 Bot 所有未结束任务和 observed Run，并行调用现有 Go 停止接口，单批刷新、部分失败可见；不带上别的 Bot/轮次或终态任务。右侧详情也停止 Bot，独立查看按钮不误触。紧凑栏 88px、停止高 30px，与查看入口至少间隔 10px；未给 native Browser 祖先添加 transform。
- 检查：引擎 race、相关 API/Pi 本地集成与 engine/store/api vet 通过。前端 169 项中原布局宽度预期因栏宽变化失败，按 88px 实际预留修正后定向布局 4/4 通过，其余 168 项已通过，不重复全量运行。App/DMG 构建、严格验签与 DMG checksum 通过。打包 App 隔离副本的真实 1024×680 / 1600×900 深浅色通过并已查看原生截图；同前端 Bot 的运行和排队两步骤一次点击均 cancelled、后端持续输出，查看对象不变，按钮常驻/间隔/无溢出/脚本错误及 reduced-motion 通过。零付费模型调用；夹具不证明真实模型能力、速度或长期缓存比例。
- 安装：正式实例活动 Run/未终结任务/未结算 Run 均为 0 后优雅退出，SQLite backup 与旧 App 备份到本会话 scratch `botsteam-ui-polish-20261029-101255/`，替换并启动 `/Applications/BotsTeam.app`。14 表 3856 行、4 份私密配置、原库 inode 及 301 项包清单保持，实际服务的全部 web 资源与仓库逐字节一致，生产无调试端口，active_runs=0。

## 先前开发验收：Pipeline 主区、展开执行流与轻量验证

- 真实等待审计（只读正式事件）：最近一轮前后端在同一毫秒进入 running，不存在按角色串行；前端约 7 分 24 秒，其间三次全套 `node --test`，审查阶段又重跑。依赖、工作区互斥、执行位、授权及父任务等子任务是必要等待；本轮没有为提速删除这些等待或暗改并发数/模型/推理强度。
- 验证策略：实现 Bot 默认先完成实现，再运行一项最小已有定向检查；仅修复具体失败后重跑，不默认扩展测试矩阵/搭新框架/反复全量测试。Leader 明确一个集成检查负责人，复用成员证据；review 按具体安全/数据/并发/接口契约风险或用户要求触发，普通 UI/CRUD 不自动追加。审查只读并复用检查证据，仅具体疑似缺陷允许一项定向复现。`assemble.go`、review brief 与扩展工具说明同步；这是默认模型行为策略，不是 Shell 命令硬拦截，用户明确的检查仍可执行，仅新 Run 生效。
- 主区：每轮用户消息后优先展示 Pipeline；节点上方独立 30px 停止按钮，与查看节点至少间隔 10px。点节点或消息中的 Bot 打开右侧详情，停止只针对该 task/observed run。Pipeline 下面保留 Bot 完整原文发言，移除主区过程、上下文/交付详情及重复停止控制，不再折叠成员组或截断长回复。顶部未结束任务数不再冒充实际运行数。
- 右侧：复用持久事件 Projection，按 Run 顺序连续展开 Bot 发言及脱敏工具记录（不展示文件正文、隐藏推理或原始协议），不生成 details/summary、不用局部输出高度折叠；空阶段不占位，任务验收不重复。行节点复用并保留滚动位置；50ms 防抖改为节流，持续事件也能刷新；任务快照更新后同步当前详情终态。
- 验证：前端 168 项、引擎 race、API/Pi 测试、vet、desktop:test 均通过；本地 RPC 进程夹具走真实 Go 调度/取消与 Electron UI，1440×900/1024×680 深浅色 PASS，兄弟启动差 <0.1ms，单停后端时前端持续输出，右侧连续刷新无饥饿、无折叠/溢出/脚本错误，reduced-motion 为 0 动画；实际窗口截图已查看。夹具并不证明真实模型输出速度或节约比例；零付费模型调用。
- App/DMG 构建、签名及 checksum、打包版 1024 深浅色 Browser/草稿/用量/设置冒烟 PASS。正式实例空闲后备份替换安装（本会话 scratch `botsteam-ui-polish-20261029-090745/`），14 表 3856 行、4 份私密配置、301 项包清单及实际服务前端核对一致，生产无调试端口。

## 先前开发验收：以 Bot 为中心的身份色与欢迎阵容

- 身份色：沿用每个 Bot 头像自带的角色色，延伸为头像底座、发言者名字颜色与消息左侧引导线（运行中加深），覆盖侧栏团队、会话卡、成员栏、顶栏、设置中的角色卡与成员检查器；侧栏当前 Bot 的选中背景与指示条使用其身份色，运行中 Bot 的头像底座有呼吸光圈。状态色仍保持语义（绿/琥珀/红），身份色不替代状态；深浅色使用不同深度的同一色相。纯 CSS `:has(.role-*)` 实现，不依赖渲染时序。
- 欢迎阵容：空对话展示“团队协作 + 全体 Bot”阵容，点击即设定下一条消息的处理者（与输入框目标同一路径，不离开当前项目对话），选中项带身份色高亮；Bot 单聊的欢迎区改为该 Bot 的大头像与“和某某聊点什么？”及其模型。名册加载后同步刷新欢迎区。
- 验证：Go 测试/vet、前端 165 项（新增阵容选择测试）、desktop:test 通过；隔离数据副本在无头 Chrome 1440 深浅色与 1024×680 下截图并查看，阵容单行无溢出、无脚本错误；打包 App 在真实 Electron 窗口 1280/1024 深浅色验收 PASS，原生 Browser 对齐。App 验签、DMG checksum 通过；空闲时备份替换安装（`botsteam-ui-polish-20261029-012730/`），14 表 3003 行哈希、两份配置、301 项包清单及实际服务前端一致。

## 先前开发验收：界面质感与动效、角色保存逻辑修复

- 逻辑：新建/改名角色保存后，标题、徽标与删除按钮按已保存角色刷新（原先仍显示“未保存草稿”）；保存期间重建的模型选项/能力复选框在结束后恢复可用；角色卡按 ID 而非显示名定位选中；`/api/employees` 返回错误时保留上一份有效名册，不再把错误对象当成员列表。新增回归测试，已确认旧代码失败、新代码通过。
- 样式修复：补齐此前引用却未声明的变量（`--bg-panel`、`--text-secondary`、`--border`、`--shadow-soft` 等）；Diff 视图、状态标签、网页链接与内置 Skill 徽标改用主题色，浅色主题下不再出现深底深字或低对比亮蓝。`new-messages` 按钮按下时不再因 transform 覆盖而横跳。
- 动效（`web/motion.js` + 样式层）：新消息/卡片一次性入场（仅新建节点，刷新与流式更新不重放）；弹窗磨砂背景与弹性入场、设置分页淡入、弹出菜单、折叠区展开、审批/Todo Dock 入场；按钮悬停抬升与按压缩放；侧栏/对话/设置选中指示条（静态，避免列表重建闪动）；仅在真实运行时的状态点涟漪与进度条流光；Todo Dock 顶部完成度进度线；欢迎页柔光与分层入场；主题切换颜色渐变。入场动画使用 `backwards` 填充，结束即释放合成层。
- 约束：原生 Browser 槽位的祖先（工作台抽屉/分页）只做透明度动画，不做 transform，保证 `getBoundingClientRect` 定位准确；`prefers-reduced-motion` 下实测运行中动画数为 0，磨砂模糊同时关闭。
- 验证：全量 Go race/vet、前端 164 项、desktop:test、图标通过；隔离数据副本在无头 Chrome 1440×900 深浅色与 1024×680 截图并查看，无横向溢出、无脚本错误；打包 App 在真实 Electron 窗口 1280/1024 深浅色验收 PASS（原生 Browser 对齐、弹层隐藏原生面、会话隔离、用量与草稿恢复），零模型调用。
- App 严格验签、DMG checksum 通过；确认无活动任务后优雅退出并备份替换 `/Applications/BotsTeam.app`，旧包与数据库在本会话 scratch 的 `botsteam-ui-polish-20261029-003816/`。14 表 3003 行哈希、两份私密配置与 301 项包清单一致，实际服务前端（含 `motion.js`）与仓库一致，生产无远程调试端口。

## 先前开发验收：紧凑角色/服务商设置与可配置工具能力

- 删除不再使用的 `scripts/app_launcher.swift` 及其 WK 宿主测试，改为验证 Electron 同源主 frame IPC；保留旧数据目录和 WK 界面状态的只读迁移，避免丢失用户数据。
- Role 与 Provider 的保存/反馈移到固定可见的设置顶部；Role 切换、关闭时保护未保存修改，保存期间防跨角色误写。Role 模型按当前 Provider 搜索/选择，也保留手动输入。不同 Provider 的协议与认证在切换时刷新真实选择状态；后端仍按 Provider ID 独立保存，修改协议或端点仍须重新输入密钥。
- Role 工具能力改为实际复选项并持久化：文件、Shell、Browser、Computer Use、审查、统筹。旧角色默认维持原能力；显式空列表表示关闭全部。变更只影响后续 Run：Pi 工具注册与 Go runtime/Broker 均按运行开始时冻结的设置限制，项目授权独立；统筹仅真实团队 Leader 可用，审查控制自动审查资格。Shell/插件/MCP 以宿主权限执行，并非 OS 沙箱。
- 本轮用量仍默认折叠，展开为每 Bot 一行的紧凑表格，含输入、输出、缓存读写、合计、实际模型和 Run；未知/partial 仍明确标注，不改变统计口径。去除写着 BotsTeam 的独立顶部栏，保留原有侧栏切换/状态及 macOS 红黄绿按钮和窗口拖动区。
- 验证：全量 Go race/vet、前端 163 项、真 Electron/CDP、图标 5 项通过；真实捆绑 Pi 本地模型夹具验证默认、全禁、单文件、单浏览器四种工具列表，关闭的工具在 Go 拒绝且不产生审批；数据库迁移/重启、空列表与部分更新、双 Provider 协议隔离通过。零付费推理。
- 真实打包 App 的 1280×820/1024×680、深浅色窗口检查通过：Provider 协议来回切换、Role 搜索选模型和修改能力后回读、滚动后保存按钮仍可见、单 Bot 用量无重复合计、原生 Browser 会话隔离/隐藏恢复、无页面溢出；实际截图已查看。
- App/DMG、Pi 和 backend 严格验签及 DMG checksum 通过；确认无活动任务后备份并替换 `/Applications/BotsTeam.app`，旧包和数据库保存在本会话 scratch 的 `botsteam-role-update-20261028-231117/`。原库 inode、14 表 3003 行的原列、两份私密模型/权限配置不变；旧 Role 新字段为 `null` 保留原行为；301 项包文件/链接与实际服务前端一致，生产无远程调试端口。

## 先前开发验收：直接 Electron/Chromium、任务作用域 Browser 与完成态用量

- **直接替换宿主，不是双重套壳**：发布入口改为 `desktop/main.cjs`，Electron/Chromium 直接显示现有 `web/` 界面，并用独立 WebContentsView 承载 Browser；旧 Cocoa/WKWebView 不再参与发布启动。Go/SQLite 继续作为身份、调度、权限和事件的唯一权威，官方独立 Pi RPC 仍是唯一编码引擎；不重写 React、不增加第二套代理队列。用户无需另装 Node/npm、Chrome 或 Pi。
- **真实 Browser 与 BrowserPreview**：按需内置 `browser-use` 技能，支持 AX snapshot/UID、click/fill、JPEG、console/evaluate 与受限 CDP。Go 从真实 run 推导项目/对话/Bot scope，观察与控制分别授权；无目录先添加目录。BrowserPreview 经授权后直接导航所属 guest，已有 Dev URL 优先。跨会话独立页面，后台不抢焦点，收起不销毁，最多 8 页 LRU；Browser 登录分区与 App Cookie/IPC 隔离。原生模式不再由完成摘要、预览事件或文件刷新自动导航当前会话。
- **宿主与页面边界**：guest 无 Node/preload、启用隔离沙箱，默认拒绝权限/下载/弹窗；阻止访问 App API，只有服务端校验生成的静态 `/preview/` 能力 URL 例外。宿主 Bearer 仅 main/Go 持有，Go 消费后清除环境变量，普通 UI/run 令牌不能冒充宿主；生产不开放调试端口。工具页面数据、输入、表达式、console 和图片不写入 SQLite 活动事件，但 Pi 私有会话历史仍可能保留工具返回/图片，不宣称完全不落盘。
- **完成态 Token**：根 completed、真实后代终态、全部 Run 结束且 engine job 清理完才显示默认折叠的“本轮用量”，展开各 Bot 的输入/输出/缓存读写及实际模型。每 Run 仅取最后一份显式 run 快照，续聊扣基线，不累加过程累计值；旧记录、基线缺失与非最终快照标 unknown/partial，不冒充准确零或费用账单。
- **旧数据与 UI 迁移**：原 dataHome/数据库/私密配置/Workspace 原地保留；只读快照 WK 数据库及 WAL，限定旧 App 来源与 `botsteam_` 字符串键，一次性迁移草稿/视图/布局。先加载无聊天脚本的同源导入页，再加载正式 UI，避免首次 pagehide 覆盖刚导入的草稿；完成标记防止旧状态反复覆盖新状态。退出等待 owned Go 完成真实清理后结束。
- **许可与可复现打包**：独立复用 PI-Desktop `79fb39b` 的未修改 BrowserCdp TS，适用 LGPLv3（非 MIT）；保留源/机械 CJS/完整许可/NOTICE/转译脚本与锁定清单，`asar:false` 允许替换。Electron 43.4.1、真实 Chromium 150.0.7871.224；backend 位于 `Contents/Resources/BotsTeam-backend`，Pi 位于 `Contents/Resources/pi-engine/pi`。详细合同见 `docs/BROWSER.md`。
- **一次定向审查已收敛**：修复后台 B 事件导航 A、用量 stamp 切换后轮询停住、空 fill 的 text 被 omitempty 删除、最终 JSON 的 UTF-8/转义大小超限、首次 console 未 attach 五项确认问题并补回归；完整窗口夹具另确认并修复空 Chromium target 初始化和导入 pagehide 竞态。
- **集中验收通过**：
  - `BOTSTEAM_PI_PATH="$PWD/resources/pi-engine/pi" go test -count=1 -race ./...`、`go vet ./...`、Node 160/160、`npm run desktop:test`、图标 5/5、JS 语法与 `git diff --check`。
  - 真捆绑 Pi → Go Broker/API → Electron/CDP → AX/fill/click/JPEG → Pi image 全链路；本地模型夹具 10 次请求，SQLite 不保存页面秘密，零付费模型调用。续聊用量夹具验证首轮三 Run 合计 440，后续追问仅 110，不带前轮。
  - 真 Chromium 回归覆盖 stale UID、清空输入、最终 UTF-8 字节上限、首次 console、后台 A/B 焦点、detach、App origin/重定向拒绝、sandbox/IPC、Bearer 去重、LRU、WK/WAL 只读迁移和真实子进程优雅退出。预期失败/拒绝场景的 stderr 不属于测试失败。
  - 开发版与真正打包 App 均在 1280×820、1024×680 和深浅色通过完整窗口检查：中文/emoji 草稿迁移、刷新、折叠用量（仅取末次快照得到 237）、原生 slot 非 iframe、表单跨会话保留、后台状态不串页、弹层隐藏/恢复、无溢出；实际窗口截图已查看。
  - CI 首轮暴露夹具临时路径差异：系统 `/var` 可为符号链接，而 WK 迁移严格拒绝符号链接来源。隔离 symlink 根已复现相同 `unavailable` 失败；仅将测试启动器新建目录 realpath 化，正式迁移安全策略不变。普通根/symlink 根的真 Electron 回归及 Node 160/160 重跑通过，无需重装 App。
- **已构建、备份替换并启动本机新版**：App/Pi/backend 的 strict 签名、DMG 签名与 `hdiutil verify` 通过。替换前无活动任务/未结束 Run，旧包及有效数据库/UI 状态保存在本会话 scratch 的 `botsteam-local-update-20261028-222132/`。安装后原数据库 inode、14 表 3003 行及 2 份私密配置不变，301 项包 manifest 与 26 份实际服务前端逐字节一致；正式迁移 9 个界面键，旧 WK DB/WAL/SHM 哈希及 mtime 不变。生产 active_runs=0、max_concurrency=4，无生产远程调试端口；隔离测试进程和端口已清理。
- **交付边界**：当前只构建/验收 macOS。Windows 可复用现有 UI、Electron 与 CDP，但还需 Windows Pi/Go、路径差异、Unix PGID 的进程树清理替代、JXA Computer Use 替代、安装签名和真实回归，不能说只换打包平台就已支持。新 Electron 宿主真实 Computer Use TCC、Apple 公证仍未验；长期整体缓存 90%+ 尚未确认，本轮不改 CPA，也不保证 Electron 比 WKWebView 更快或更省内存。

## 先前开发验收：完整交互式浏览器、Pipeline默认展开与单一Bot直接呈现（旧 WK/iframe 阶段）


- **右侧工作台升级为完整浏览器（类 PI-Desktop / Codex 桌面体验）**：
  - 标签页明确为「浏览器」（`Browser`），提供现代原生浏览器工具栏：后退（`‹`）、前进（`›`）、刷新（`↻`）、主页（`⌂`）、以及一键前往源码按钮。
  - 新增可编辑 URL 地址栏（`browser-url-input`）与前往（`➔`）表单：支持输入本地端口服务（如 `http://localhost:3000`、`127.0.0.1:8080`）、外部网页地址，或相对文件路径；本地服务开发与实时网页调试一体化。
  - Iframe 沙箱升级为 `sandbox="allow-scripts allow-forms allow-same-origin allow-popups"`，全面支持现代前端开发服务器（Vite / Next / Astro 等）的路由跳转、子请求与表单交互。
- **Pipeline 与 Leader 进程默认展开**：
  - `web/pipeline.js`：流水线步骤卡默认展开（`root._expanded = true`），不再隐藏在折叠状态下，各阶段步骤、节点徽标与进度条即刻呈现。
  - `web/app.js`：Leader（主 Bot）执行与单 Bot 任务在运行中默认展示工作进程与详细工具活动。
- **单一 Bot 运行直接呈现（不收拢进折叠栈）**：
  - `web/messages.js`：当本轮只有单一成员（`group.children.length <= 1`）时，不套用折叠栈，直接在主时间线上完整呈现该 Bot 的消息卡片与成果。
  - 多 Bot 并行时在执行中保持折叠栈打开状态（`call.el.open = isLive`），用户手动折叠后记忆偏好。
- **流程依赖自然排序与右侧成员详情下钻保持**：
  - 步骤按因果严格拓扑排序，审查门后置最后；点击节点在右侧工作台「成员详情」抽屉下钻。
- **验证**：
  - 全量 Go `-count=1 -race ./...`、`go vet ./...`、118 项前端回归测试全部通过。
  - 新增 `scripts/workbench-regression.test.cjs` 完整浏览器地址栏导航、端口解析与快捷按钮测试；新增 `scripts/messages-regression.test.cjs` 单一 Bot 直接呈现测试；新增 `scripts/pipeline-regression.test.cjs` 默认展开断言。
  - Playwright Headless Chrome 端到端实测通过：真实验证 Pipeline 默认展开、单一 Bot 直接展示、浏览器地址栏跳转 `http://127.0.0.1:8299/api/health` 并在 iframe 成功渲染、Pipeline 节点切换成员详情检查器。
  - 覆盖安装 `/Applications/BotsTeam.app`，备份至 `botsteam-local-update-20261028-144026`，原库 13 表 2557 行及配置不变。
## 先前开发验收：多对话环境下的记忆存取优化与效用追踪

- **多对话知识存取设计（遵循 Mem0/MemGPT 业界实践，逻辑与信任边界保持不变）**：
  - **对话归属追踪（Conversation Provenance）**：`memories` 表平滑新增 `conversation_id TEXT NOT NULL DEFAULT ''`，存储时自动从任务关联继承所在对话；启动时 `syncDerived` 幂等回填历史条目。多对话间依然安全共享项目级事实，并在召回数据与管理界面透传对话出处。
  - **访问效用与热度追踪（Utility Tracking）**：新增 `access_count INTEGER NOT NULL DEFAULT 0` 与 `last_accessed_at DATETIME`。记忆通过 `memory_search` 真正进入 5 条/6144B 硬预算返回给任务时，异步原子累加采纳计数与最后访问时间。
  - **多维复合排序（Hybrid Relevance & Utility Ranking）**：在保持现有字符/分词匹配（SQL 候选粗筛不变，`TestMemoryPrefilterMatchesFullScan` 100% 通过）的前提下，内存精排引入短语连续匹配加分（+12/+4）、Token 覆盖度加分（+4）、当前对话局部性偏置（同对话 +sameConv 优先），以及相同相关性下的访问热度（access_count）优先，防止高频验证的核心事实被边缘临时条目挤出预算。
  - **管理面板多对话呈现**：`web/knowledge.js` 在条目元数据中增加来源对话与采纳次数展示，方便用户追溯。
- **验证**：Go `-count=1 -race ./...`、vet、113 项前端回归通过；专门新增 `TestMultiConversationMemoryProvenanceAndAccessTracking` 与 `TestMemoryKnowledgeBudgetIncludesConversationProvenance`（验证跨对话召回、短语加分、热度递增、同分效用优先与重启回填）。

## 先前开发验收：事件可靠性、文件归属释放、续接与本轮改动

- 只读排查调度/交接/Token 并逐条核对源码，修复 6 项确认缺陷：
  - **工具事件丢失**：Pi 事件订阅满 256 条即静默丢弃，大文件写入时的流式更新可挤掉 `tool_execution_start/end`，导致 changed_files 缺失、审查被误跳过。运行泵改为可靠订阅（阻塞投递，取消订阅前一直排空），探测类订阅保持丢弃语义；泵不再解码不含 `text_delta` 的整条部分消息。
  - **失败编辑长期占用文件**：write/edit 授权时建立的新归属在工具失败后仍保留到 Run 结束，队友写同一文件被拒。扩展释放时上报 `failed`，失败调用只撤销它新建的归属，已由成功写入获得的归属保留。
  - **失败的 Shell 不计活动**：如 `gofmt -w && go test` 测试失败时 Shell 未被记录，审查可能被跳过。失败 Shell 记为“已尝试”，与成功 Shell 共用“文件影响未追踪”标记，审查与界面一致识别。
  - **Leader 续接退化为单 Bot**：续接固定 Direct 模式且无团队上下文，已完成成员交付不可见；重启中断的任务也没有续接入口。同一 Leader 续接保留 Leader 模式并附带沿 `retry_of` 链收集的历史成员交付（有界，超出列为可查询 ID）；状态为 interrupted 也显示续接。
  - **续接说明逐轮膨胀**：每次续接复制此前全部续接块，约 15 轮后超出 256 KiB 上限。现在只保留一份原始目标、最新 WIP、前一次修改要求（≤2000B）与本次要求。
  - **8+1 计划恢复缺一份交付、依赖无总预算**：Leader 恢复交付上限由 8 改为 9；依赖结果增加 16 KiB 总预算，先压缩最大摘要，再压文件列表/路径，保留任务 ID 与截断标记。
- 参考 PI-Desktop `TurnChangesCard` 的按回合归属改动设计，新增 `GET /api/tasks/{id}/changes` 与回合末尾“本轮改动”卡：汇总持久交付中的文件、成员、多人修改、未完成与旧版自报/Shell 提示；不读当前 Git 状态，最新回合自动展开、历史按需读取，状态未变（含回放重排）不重复请求，跨项目/迟到响应不回填。
- **验证**：完整 Go `-count=1 -race ./...`（真实捆绑 Pi）、vet、113 项前端回归、5 项图标、JS 语法与 diff 检查通过。真实 Pi 并行测试新增“失败编辑后队友可写同一文件”；**撤销扩展修复后该测试失败（文件仍为 base），撤销可靠投递后事件乱序/丢失测试失败**，恢复后通过。只读复核另发现链式续接丢失更早交付、长路径超预算两项，已修复并补回归。独立 Chrome：本轮改动卡位置/展开/请求次数（连续 4 次稳定 1 次）、文件打开预览、interrupted Leader 续接入口、1440/1100/860 无溢出、此前布局/交付/重连与 14 组缩放回归均通过，零页面异常、零付费推理。

## 先前开发验收：参考源码后的布局、交付与恢复

- 核对 DSH `deepseek-ai/deepseek-harness@f3803c96974ad4a94195fb97e5c637e9c2a3afe3`（MIT）的 AppFrame 分栏约束，以及 PI-Desktop `vastsa/PI-Desktop@79fb39b4524fed3542d325d7b6e0e62756feb76b`（LGPL v3）的 WorkPanel、SubagentTranscriptTab、TurnChangesCard 和持久事件恢复。仅借鉴设计机制，在现有 Go / vanilla JS 中独立实现；不复制宿主代码、不增加 ACP 或第二套代理执行框架。Grok 官方 `x.ai/bot` 本轮返回 403，搜索结果中的第三方重建不作为其内部机制证据。
- 工作台保存打开状态、标签、首选宽度；窄窗口仅临时 clamp。指针捕获、rAF、左右/Home/End、双击默认、Escape 取消均可用；拖动主动获取焦点，取消不继续冒泡关闭工作台。成员栏和工作台仍并存。
- 点击当前轮成员定位并展开任务，最新终态详情按需请求原单任务接口，按项目/任务/状态/更新时间缓存（最多 64 项）；语言切换复用请求、失败可重试、迟到/跨项目响应不回填。显示版本交付、实际 write/edit 文件按钮、接口约定及未解决事项，成员自报检查与 Shell 未逐路径追踪均明确标注。
- SSE 复用持久事件和现有游标协议，在连接时固定历史上界，以 `stream_ready` 划分恢复与实时动作；跨分页和同页新增事件均不会推迟或越过分界。历史预览不会重新打开工作台。读取失去会话时单飞续接，关闭的 SSE 由状态轮询恢复；认证失败的写入只刷新本页凭据并返回原失败，不自动重发，覆盖多标签共享 Cookie / 独立 CSRF 的重启边界。
- 修复存储层仍限制 8 项、导致“8 实现 + 1 可选审查”失败的问题；只允许第 9 项为引擎审查门，普通第 9 个实现任务继续拒绝，事务无部分提交。
- **完整 Go `-count=1 -race ./...`（指定真实捆绑 Pi）、vet、110 项前端回归、5 项图标、JS 语法与 diff 检查通过**。新增分页 205 事件/游标续接、空历史及分页期间新增 205 事件、满额审查和普通第 9 项拒绝、布局取消/宽度偏好、交付缓存/失败/迟到、SSE 与认证恢复回归。真实 Pi 并行和文件归属回归仍通过，无付费模型调用。
- **独立 Chrome 浏览器验收通过**：拖宽/刷新/标签记忆、窄屏恢复首选宽度、输入框焦点下 Escape 取消、键盘与默认宽度、成员→交付→实际文件、重复展开只请求一次、关闭偏好与历史回放、后端真实重启自动续会话及 SSE；双标签实测旧 CSRF 首次保存失败且不重发，手动重试成功。14 组窗口宽度/工作台开关 × 7 个历史成员详情无页面溢出，max 中英文和停止图标保持正确，零页面脚本异常。测试仅 scratch 数据/目录，未调用真实外部模型。
- **App/DMG 重建、内外 strict 签名与 DMG verify 通过，已按持续授权备份并替换 `/Applications/BotsTeam.app` 后启动**。实际服务的 19 份前端资源与源码逐字节一致；原库 inode、12 张表 1695 行的原字段哈希与模型/权限配置均不变，备份数据库 quick_check 通过。旧包与有效数据库备份保存在本会话 scratch 的 `botsteam-local-update-20261028-123754/`。原生 TCC/公证与真实外部模型规划质量不属于本轮验证结果。

## 先前开发验收：自动模型资料、原生 MCP 与自然团队对话

- 核对 PI-Desktop 公开实现与当前模型资料 ADR：采用 models.dev 内置离线快照、显式刷新、目录/手动逐字段区分，不从单个例子硬编码容量、不使用跨 provider 的 Pi 内置表共识作为官方上限。快照 233 个 provider，原文 SHA-256 与 MIT 许可/来源随包保存；刷新固定公开 URL、无 provider 认证、限制体积/时间且不跟随重定向，失败保留上次有效目录，本次进程内有效。
- 精确 ID + 服务商/端点身份优先；未知中转可用官方明确记录，歧义字段留空。实际 `gpt-6.1-sol` 自动值为 1,050,000 / 128,000；手动覆盖保留，“跟随自动值”只移除该字段。设置、模型列表和后续 Run 私有配置共用目录，不改写原用户配置、不自动启用模型。未知值标为 Pi 通用兜底 128,000 / 16,384。
- 未声明 Reasoning 默认开启，显式 false/off/null 等级排除保留；底栏模型旁独立推理选择，保留角色/压缩设置。上下文快选 128K/256K/500K/1M、输出 32K/64K/128K，十进制 K/M。新角色不写死 Sonnet 4；未配置角色继承 Leader 或显式启用模型，没有模型时明确要求配置。
- Leader 恢复初始任务携带真实持久化终态交付（最多 8 份、每份序列化 ≤2048 字节、总计 ≤12KiB），包括交接 revision 和有界证据/阻塞，超额/细节按需读取，不复制完整聊天；修复子任务列表未加载交接版本的实际缺口。真实捆绑 Pi 单次委派 6 次、DAG 8 次 localhost 请求，均完成实际文件 read/write/preview 与版本交接，额外 `task_result` 调用为 0；不代表真实模型规划质量或显著延迟提升。
- Skills/Plugins/MCP 独立设置。MCP 为项目显式 stdio / Streamable HTTP 配置，私有 0600 原子文件、revision CAS、secret 遮蔽/留空保留/移除删除。默认停用，保存不连接，不导入项目 `.pi/mcp.json` 或其他应用私有配置，无安装/OAuth/动态变量求值。Go 冻结每 Run allowlist/config，连接和每次工具调用经过权限 Broker；Pi 原生扩展负责 MCP 协议，薄 stdio transport 保持在既有 Run PGID 中，不改变 150ms 清理及租约边界，宿主执行不是 OS 沙箱。
- 新聊天层按真实 parent_id 组织“用户本轮 → Leader 回复/分工 → 可折叠成员活动 → Leader 汇总”，不同请求即使由同一 Bot 执行也不混组；长成员交付可展开，独立打断、工具/文件入口保留。既有 task/Run/event 仍为唯一历史，原地更新保留焦点/展开和阅读位置，刷新可重建，Direct 通道不并入团队。
- 发送即时回执；首字前等待、真实 text_delta 输入动效、实际工具、等待成员/授权分别显示。停流退回等待，终态停动效，迟到任务快照不能恢复已终结状态；尊重 prefers-reduced-motion，不展示隐藏推理/假进度、不承诺供应商首字提速。
- **完整 Go `-count=1 -race ./...`、vet、90 项前端回归、JS 语法、5 项图标与 diff 检查通过**。实际捆绑 Pi 无 prompt 回读 1,050,000/128,000、手动容量、Reasoning false/medium 通过；stdio/HTTP 真握手与发现、顽固 stdio 后代同 PGID/清理和 runtime token 不泄漏通过。
- **Chrome 集中验收 6 项目录/MCP + 7 项自然聊天通过，并使用新 App 包内后端/重签 Pi 重跑全部 13 项通过**：实际 MCP 连接拒绝不握手/不启动模型，工具拒绝不执行、独立允许后返回真实内容（每轮 3 次 localhost 模型请求、1 次 MCP 工具执行）；聊天真实 Leader→成员→Leader、首字等待/typing、归类、授权错误重试、刷新重放和取消保焦点（每轮 9 次 localhost 请求）。零页面错误、零付费推理；1200×820 深色 EN / 860×580 浅色 ZH 截图已查看，三颗授权按钮与输入/发送可见，无文档溢出。
- **当前 App/DMG 已重建，内外 strict 签名、许可字节、源 Pi 原哈希及 DMG verify 通过**。本轮没有安装/重启现用 App，没有提交/推送，未操作用户项目/真实 provider 配置或原数据库；测试服务在 finally 中退出。真实外网推理、原生字段粘贴/目录确认、macOS TCC 与公证仍未验证。
- 随后按用户“替换，推送github”明确授权，将本次新版备份后替换到 `/Applications/BotsTeam.app` 并启动；替换前无 App/后端、8099 监听或活动任务。旧包保留在本会话 scratch 的 `botsteam-local-update-20261028-102914/BotsTeam.app`，暂存/安装 9 个文件清单与源包一致。安装后健康 200、实际服务的 15 份前端字节、models.dev 精确自动容量与原 Application Support 数据路径均通过；原库 inode、已有记录 ID、项目根及私密配置哈希保持，`quick_check` 正常，未复制/替换数据库，`active_runs=0`。

## 先前开发验收：响应开销、可读执行过程与发送栏授权

- 每 Run 通过启动参数选择原有模型/思考等级，把压缩开关写入私有 JSON 快照，保留原始/未知配置与 0600 权限；Pi 原生能力及状态回读是最终权威，不符时明确修正再回读。常见启动配置从 5 次 RPC 减至 2 次，不共享 Pi 会话、不暗改等级，不改变 150ms 进程组清理与实际清理后释放租约。
- 首段文本即时、后续约 32ms / 4KiB 合并，工具/结算前排空；每 Run 只有一个合并后的统计/自动压缩刷新任务，退出或最终统计前取消并等待。前端按帧合并绘制，任务元数据刷新从 150ms 拆为约 25ms，文件/预览只在实际变更/终态刷新，内容未变不重复解析 Markdown。
- 展开区和右侧工具共享按 task/Run/call 投影的真实活动：助手可见文字、读/写/改文件、命令与结果；不显示原始事件枚举/JSON、文件正文/差异或隐藏推理。重放去重，未完成的中止操作不冒充成功；依据真实 waiting_children 调度状态区分 Leader 已交接与子任务完成，避免进程让出时的桥接中断误标失败。
- 授权事件持久化并即时发布，保留 1.5s 兜底轮询。卡片移至发送栏正上方，按请求原地更新、逐条忙碌/错误状态、失败可重试、项目持续授权明确确认，成功后刷新实际策略但不丢弃设置草稿。小窗口压缩机器化说明，三颗按钮和输入/发送同时可见。
- **完整 Go `-count=1 -race ./...`、`go vet ./...`、83 项前端回归、JS 语法、5 项图标、Go/Swift 构建与 `git diff --check` 通过**；覆盖原配置不变、未知字段保留、原生支持/不支持等级与压缩开关回读、流式顺序及文件正文排除、授权仅记录/发布一次、交接与重放展示。未增加测试框架或付费推理。
- **实际捆绑 Pi 的 5 项集中 Chrome 验收通过**：Leader 派工，成员真实 read/write/edit/bash、一次授权/确认项目授权/拒绝/内联错误重试、Run 隔离重放无重复、卡片焦点稳定、待授权取消保留草稿。1200×820 深色英文与 860×580 浅色中文，无页面溢出，三颗授权按钮与输入/发送可见；截图已目检，零页面脚本错误。最终使用新 App 包内后端及重新签名的 Pi 重跑同一场景通过，每轮 9 次 localhost 请求。
- 固定三轮真实 Pi 本地 Leader→子 Bot→Leader 夹具，前后各 9 次 localhost 请求（不是外部模型网络/首字延迟）：

  | 中位数 | 改动前 | 改动后 |
  | --- | ---: | ---: |
  | 首个 Leader 请求 | 279.1ms | 281.3ms |
  | 委派发出→子 Bot 首个请求 | 438.2ms | 431.9ms |
  | 子 Bot 请求→Leader 恢复请求 | 432.4ms | 435.4ms |
  | 整轮结算 | 1312.0ms | 1312.0ms |

  交接差异很小，**没有证据表明端到端显著提速**；主要固定成本仍是独立 Pi 启动与必要清理。已降低的是冗余配置/统计、界面重绘、任务元数据与授权可见等待，不以牺牲隔离、授权或进程清理换取数字。真实外部服务延迟未实测。
- **新 App/DMG 已构建，内外严格签名、包内实际工具链与 `hdiutil verify` 通过**；源码未提交/推送，开发验收仅使用 scratch 数据库/目录，用户项目和配置未动，临时测试服务已退出。原生 GUI 驱动、字段粘贴/目录确认、TCC 与公证的既有边界未变。
- 随后经用户明确授权，已于 10-28 将本次新版替换到 `/Applications/BotsTeam.app` 并启动。替换前 App/后端未运行、8099 无监听、无 pending/running 任务；暂存严格签名与 7 个包文件逐一匹配后，同文件系统重命名保留旧包到本会话 scratch 的 `botsteam-local-update-20261028-082048/BotsTeam.app`，带失败回退。安装后内外签名、完整新旧包哈希、健康 HTTP 200、实际提供的 14 份前端文件与原数据路径均通过；`active_runs=0`。未复制/替换数据库，Application Support 与仓库两个原库 inode、已有记录 ID、项目根和配置哈希保留，`quick_check` 正常；实际使用原来的 2 项目、7 成员、6 任务、7 Runs、5 记忆、0 Skills。未提交/推送，用户项目文件未操作。

## 先前开发验收：输入底栏与紧凑模型设置

- 权限模式移到输入底栏模型旁，提供每次询问、允许项目编辑、信任项目及自定义入口；复用原有项目/真实目录/能力策略，提权仍需明确确认，只有服务端保存成功后才显示已授权。未加载状态不冒充默认授权。
- Bot 工作目录不再占聊天顶部，底栏显示真实目录、搜索已有工作区、`+` 添加本地文件夹；保留 Bot 身份、工作区记忆、草稿/通道隔离、未保存文件保护与迟到响应边界。项目群聊同样可以从底栏切换工作目录。
- 模型目录改为约 38px 的紧凑勾选行和单一参数编辑区；提供 token 快选、普通/推理参数模板、可见的默认与支持等级。小范围配置改用选项按钮，服务预设、底栏模型和目录用可搜索列表，减少原生下拉框。
- 通过捆绑 Pi 无 prompt 的本地 RPC 核对，自定义模型未声明参数时为 128,000 context / 16,384 output，支持推理时初始为 medium；只标为 Pi 默认，不从网关模型别名猜官方能力。未编辑的显示默认不静默写回，已有显式值/未知元数据保留；默认等级尊重支持列表，刷新不覆盖已有 Bot 设置。底栏换模型保留该 Bot 的指令、压缩开关和阈值，只影响后续任务。
- **79 项前端回归、JS 语法、Go/Swift 构建、严格 App 与内层 Pi 签名、DMG 校验及 `git diff --check` 通过**。本轮只改 Web/构建检查和文档，没有改调度/存储/权限后端，也未添加测试框架或重复无关压力测试。
- **7 项集中 Chrome 桌面验收通过**：底栏模式/同项目授权确认与取消、项目隔离、紧凑模型行/单编辑器、参数保存及实际 Pi 回读 256,000/32,768/high、底栏添加/搜索/切换目录及草稿、未保存文件保护、换模型保留角色与压缩配置、1200×820 深色英文 / 860×580 浅色中文、刷新持久化与无可见原生设置下拉框；零页面脚本错误、零推理请求。发现并修正窄窗口弹层越界，按输入框上方实际空间定位并随尺寸变化更新。截图已查看，临时测试服务已退出。
- **新 App/DMG 已构建，但本轮没有再次替换正在运行的 `/Applications/BotsTeam.app`**；保留上轮已安装版本与全部用户配置/项目，源码未提交/推送。原生字段粘贴、系统目录面板实际确认、真实外部服务、TCC 与公证仍未验证。

## 先前验收：独立单聊、群聊气泡与任务级打断

- 点击 Bot 进入独立 Direct 通道，可选已有实际目录或打开本地文件夹；每 Bot 记住所选工作区，历史/草稿按通道、Bot、工作区隔离。Leader 本人单聊也不自动派工；旧任务仍默认项目群聊，使用加法迁移保留原历史。
- 项目群聊为 Leader 左、成员右、用户中性请求条；按持久事件/Run 投影，初始计划与最终汇总分开、重放不重复、完成不重排。节点原地更新，保留输入焦点和阅读滚动，计划/任务/真实文件与工具活动可定位。
- 子任务精确打断携带可选 observed Run，拒绝迟到 attempt；先持久化人工控制与父任务派发暂停，再等待实际清理/终态。WIP/已写文件保留并标为未完成、未验证；独立兄弟任务继续，受影响下游不启动 Pi。模型的单个/批量派工均不能绕过暂停。
- 明确继续或调整/改派创建关联新请求，保留工作区与通道、原目标及有界 WIP，重新检查当前文件；不复活旧流，也不撤销宿主副作用。旧父任务的暂停保留，不影响无关联的新请求。顶部团队停止排除 Direct；单聊停止仅当前 Bot/工作区；不生成 Pivot。
- 完整 Go `-count=1 -race ./...`、`go vet ./...`、JS 语法、**76 项前端回归**、5 项图标与 `git diff --check` 通过。覆盖取消竞态、迟到 Run、重复操作、重启暂停与 API/预览/授权边界；未新增测试框架。
- Chrome **10 项单聊 + 9 项群聊**集中验收通过，零页面脚本错误：捆绑 Pi 真实 write/read、工作区/草稿/历史隔离、单聊停止不伤其他 Bot、Leader Direct、运行中子任务打断、独立兄弟继续/依赖无 Pi、真实暂停上下文与拒绝自动重派、改派新请求、团队停止不伤独立 Direct、工具/计划定位及重放。桌面 1200×820 / 860×580、深浅色/中英文；真实临时 HTML 脚本控件与 opaque 父 DOM 隔离正常。所有模型请求仅 localhost，零付费推理。
- 最后使用**新 App 包内后端和重新签名的 Pi**重跑同一 9 项群聊场景通过（每轮 14 次 localhost 请求）。视觉检查发现 Context 隐藏辅助标签撑大纵向页面，已用定位容器修复；两个桌面尺寸实测页面高度不超出窗口，保留辅助说明。
- 修复打包漏检：源 Pi 的链接器签名无效，外层 App 的 `--deep --strict` 并未发现 Resources 中无扩展名引擎的问题。现在仅对打包副本显式 ad-hoc 签名、严格校验并实际启动，再签名外层 App；不修改源引擎、不允许 PATH/npm 脚本回退。CI 增加包内 Pi 启动/签名及 DMG 校验（本轮只改配置，未推送运行 CI）。
- **最新 App/DMG 已重建**；App 与包内 Pi 的严格签名、实际工具执行、DMG `hdiutil verify` 均通过。源码未提交/推送。
- 后续经用户明确授权，已备份旧包并替换、启动 `/Applications/BotsTeam.app`；旧包保存在本会话 scratch 的 `botsteam-local-update-20261027-232750/BotsTeam.app`。安装后内外签名、启动器/后端/Pi/图标/Plist 字节匹配、健康 HTTP 200 与 9 份最新前端文件核验通过；实际仍使用原 Application Support 数据目录。未复制或替换数据库，原库 inode、已有项目/员工/任务/Run/记忆/Skills ID、项目根与配置哈希保留，SQLite `quick_check` 正常；用户测试项目文件未操作。
- 原生配置字段粘贴、目录面板实际确认、真实外部 Anthropic 服务、TCC 与公证仍未验证；浏览器/离线夹具不证明真实模型复杂规划质量。

## 先前开发验收：Leader 计划与项目工作台

- 实现实际成员目录、完整批量分工 `delegate_tasks`、依赖 DAG、验收合同、计划 ID 幂等、原子任务/事件落库及父任务取消传播；Go 仍是唯一调度器，同/嵌套目录独占串行，不引入 PI-Desktop 依赖或其他代理框架。
- 群聊显示真实请求、持久化计划和成员交付；右侧显示真实文件、源码、opaque sandbox 本地网页与实际工具事件。修复文件完成后不刷新、无效本地文件链接，以及大事件截断成无效 JSON。
- 权限默认询问，可明确持续授权项目/真实目录/能力并撤销；私有 0600 原子保存，运行时工具不能自我授权。持久授权不越过取消、路径、写租约、插件启用或 macOS 权限，Shell/插件不是 OS 沙箱。
- 停止仅调用 `/api/team/stop`，不新建 Pivot；旧记录保留但不展示停止噪声。Context 圆环有实际用量/未知态与可访问标签，迟到数据不能重新显示已取消任务的圆环。
- 实际捆绑 Pi 的 localhost 夹具：单成员 write/read/preview/结果读取，以及完整计划 → 前端写入实际文件 → 依赖审查成员读取交付和实际文件 → Leader `task_result` 查询与收敛。批量链为 10 次本地模型请求，无付费推理；只证明链路，不证明真实模型复杂规划质量。
- Chrome 14 项桌面验收：真实群聊/分工、文件自动刷新、本地 inline/相对脚本和 CSS、暂停按钮实际点击、预览隔离、源码保存/文件链接、真实工具活动、1200×820 与 860×580 深浅色/中英文、停止无新任务、后端重启恢复授权/计划、撤销；零页面脚本错误。测试仅临时目录，未修改用户项目。
- 完整 Go `-race ./...`、`go vet`、JS 语法、66 项前端回归、5 项图标与 `git diff --check` 通过；最新 App 构建/严格签名与 DMG 校验通过。开发源码与 App/DMG 尚未提交、推送或替换 `/Applications/BotsTeam.app`；已安装版本仍独立保留。原生字段粘贴、真实目录选择确认、外部 Anthropic 服务、TCC 与公证不属于上述浏览器/离线验证结果。

## 较早的基础审查记录

## 本轮范围

检查 Go/SQLite 数据层、记忆/Skills、引擎调度与结算、Pi RPC、API/CSRF/文件边界、权限/插件、Web 和原生启动器。当前策略以**按需自主记忆、任务独立上下文与固定指令快照**为准；先前的用户审核门槛已取消。完整约定见 [MEMORY.md](MEMORY.md)。

本轮不升级 Pi 发行包、不改用户 Provider、不迁移或清理真实数据库、不增加额外付费模型调用。

## 已复现并修复

| 问题 | 复现与修复 |
| --- | --- |
| Bot 实际无法保存经验 | 项目/岗位 memory_save 把来源写入 task_id，触发所有权拒绝；现在只写 source_task_id，仍保留严格所有权校验。 |
| 旧版记忆依赖用户审核 | 新 Bot 事实自动记为 recorded，无需用户回答、确认或审批即可按需召回；保留来源/依据，绝不冒充 validated。旧 candidate 不自动升级，用户管理为可选功能。 |
| 经验面板查询失败 | 前端传 project_id，后端仅识别 owner_id；修复并保留旧参数兼容，区分管理列表与运行时召回。 |
| 记忆预算可突破 | 定向回归在旧实现得到 18,200 字节；现在 memory_search 工具返回受 6144 字节/5 条硬预算，计入完整 JSON 序列化；不再生成启动知识附件。 |
| 覆盖与错误去重 | 旧更新没有 CAS，大小写折叠会合并不同代码事实；改为修订冲突保护、幂等提议、保留大小写及原始来源。 |
| 中文内容被错误截断 | 运行时用字符常量做字节裁剪；改成存储层 Unicode 字符校验，超限显式错误。 |
| 已知过时事实仍可能冲突 | 明确同所有者替换关系、原事实变更检测、同事务废止旧事实；旧修订保留。 |
| 岗位搜索可能泄漏其他项目内容 | 旧通用员工搜索没有项目为空的条件；明确区分通用岗位与项目私有岗位，补所有权矩阵。 |
| Skills 列表/读取不一致 | UI 未给 employee_id 导致列表失败；保存返回 ID、读取只按名称又导致读失败。提供用户专用项目元数据列表，运行时兼容 ID/名称且仍校验项目/角色/启用状态。 |
| 正常 Pi 任务被误判失败 | 客户端仅接受 accepted，引擎仅接受 started。真实自带 Pi 返回 started；现在只兼容这两种新回合状态并统一为 accepted，继续拒绝 queued/steered。 |
| 停止屏障可被委派绕过 | 两条委派路径都未在同一锁下检查停止/关闭；统一经过同一受屏障保护的入口。 |
| 排队取消缺终态事件 | FinalizeTask 原本与事件分离，启动前路径没有事件；现在 task/run/handoff/terminal event 同事务，重复结算不生成重复终态事件。 |
| 切项目后文件可能串写 | 编辑器未绑定项目、迟到请求能覆盖当前状态；绑定打开时的项目/版本，切项处理未保存内容并清空，拒绝迟到响应。 |
| 完成时完整输出丢失 | 终态刷新整批重建卡片；改为保留节点、按任务缓存/去重 SSE，事件先到也能恢复详情。 |
| 动画多数实际未生效 | 浏览器只解析 20 条 CSS 规则；定位为 hover 规则缺闭合括号，修复后解析 176 条，运行光环/声波/卡片动画实测生效。 |
| 原生 App 数据随启动 cwd 分叉 | 固定数据路径，兼容并记住 App 旁旧库，新安装使用 Application Support；不复制活动 SQLite 文件。增加 WKWebView 对话框代理。 |
| 测试结论过宽 | Provider 同步测试依赖真实 HOME 且失败只打印日志；换成固定临时 HOME 并断言结果。自动压缩测试准确命名为开关回读，不冒充实际压缩验收。 |
| 同一 Bot 多项目会话/配置串用风险 | 每个 Run 新 Pi 进程和 Session ID；显式配置目录仅作模板，拷贝选定 JSON 与控制扩展到私有目录，不按 Bot 身份锁住不同工作区。 |
| 动态记忆/技能污染缓存前缀 | 固定工作/角色合同进 system，项目/目标/交接/根部指令快照进初始任务；memory/skill/history 均按需工具返回。删除 SKILL.md 自动写入及启动目录注入，关闭隐式资源发现。 |
| 运行中控制文件可能被改写 | 直接 Edit/Write 拒绝指令文件；system/工具/角色和初始任务消息在 Run 内不重载。显式用户改动仅供后续 Run，旧 .pi/commands 自动迁移入口在进程启动前被拒绝。 |

## 验证内容

- 指定项目内自带 Pi 的 Go `-count=1 -race -json ./...` 全包：**60 个测试/子测试通过、零测试 SKIP**（两个无测试文件包不计测试），六个被测包通过；`go vet ./...` 通过。覆盖自主记录/召回、遗忘 CAS、受保护事实拒绝、替换/回滚/作用域/重启/密钥样式/预算/中文/Skills 契约。
- 真实自带 Pi + control.ts + 本地 SSE 模型：memory_save → 鉴权桥 → recorded 落库 → memory_search 直接召回 r1，模型收到 `bot_recorded_unverified`；不经过用户确认，无付费调用。
- 新增跨项目真实 Pi 回归：同一 bot_frontend 同时跑两个独立工作区，屏障确认两条请求同时在途、Session ID 不同。共 7 次本地模型请求，逐字比较实际 system/工具定义、每 Run 的首条任务消息；主动修改角色、AGENTS.md、扩展和设置模板后当前 Run 前缀不变，下一个全新任务才读取新版，且不继承旧会话或自动注入记忆/技能。
- 私有配置/扩展快照权限与清理、无隐式配置/扩展发现、指令文件直接写入拒绝、旧 .pi/commands 不自动迁移，以及同根/嵌套串行、独立根并发均有回归。
- 独立离线 Pi 协议子进程：正常 accepted 任务得到最终结果并 completed，未把流式预览当最终结果；停止屏障、排队取消和唯一终态事件回归。
- Node 无依赖前端回归 **9 项通过**：原 7 项编辑器/SSE/动画/DOM-CSS 回归，加中英文自主记忆与旧候选不自动提升/无审核动作回归。JS/Bash 语法与 Swift 类型检查通过。
- 上轮浏览器验收覆盖过修订/修正/文本安全、语言切换与运行/结算动画；该轮的候选确认流程已废弃，当前界面使用自主记录状态与可选用户管理。
- 本轮重新构建 `BotsTeam.app`，`codesign --verify --deep --strict` 通过，包内 Pi 与源码 SHA-256 一致。隔离原生 App 正常启动并提供最新前端，数据/工作区/配置位于 scratch；未打开原始项目或导入用户 Provider。上轮跨两个 cwd 的重启持久化验收仍属上轮记录，不冒充本轮新测试。
- 本轮新 App 的实际中英文经验面板：显示自主按需、无需用户确认/管理，`recorded` 明示未独立验证，无确认/拒绝待办按钮，可选编辑器默认折叠；浏览器控制台无错误。隔离 App/后端均已关闭，8099 无残留监听，原始数据库哈希与改动前一致。

## 尚不能由这些检查证明的事项

- 没有调用真实外部模型做复杂工程交付；本地模型夹具验证协议和工具链，不证明模型规划质量。
- Pi 原生实际上下文压缩、不同 Provider 的真实长期对话行为，仍须单独实测；开关回读不能替代。
- 实测的是本地 OpenAI-compatible 请求的固定前缀，不是供应商实际缓存命中率；缓存 TTL、路由、序列化方式、模型变化与压缩都会影响命中。
- ad-hoc 签名/Info.plist 声明不等于 TCC 实际授权、插件系统权限归属或公证通过。Shell/插件以宿主权限运行，不是 OS 沙箱。
- 检索是关键字/中文片段方式，不能自动识别全部语义矛盾或秘密；明确纠错使用替换/归档。归档不擦除旧修订，SQLite 默认未加密。
- Leader 不会自动读取跨项目私有历史；通用事实/岗位知识需明确共享，不把项目私有事实无条件广播。
- 早期基础审查时尚未初始化 Git；后续已建立私有仓库和 macOS CI。当前新增开发改动是否提交/部署以上方最新记录为准。
