# Antigravity（agy）ACP：本机执行、跨端直聊与 Leader 委派

状态：v1 已实现（2026-11-27），源码未构建替换 App。

## 0. 为什么这样做

- [Google ACP 编辑器指南](https://antigravity.google/docs/ide/extensions/acp)明确支持编辑器启动官方 `agy acp`，由 CLI 复用本人的官方登录并在编辑器面板内交互。[MCP 指南](https://antigravity.google/docs/mcp)支持自定义工具。BotsTeam SSH MCP 是本应用提供的工具，并非 Google 认证服务。
- [附加条款](https://antigravity.google/terms)与 [FAQ](https://antigravity.google/docs/faq)明确允许第三方通过 ACP UI、MCP 等受支持接口使用未修改的 Antigravity；不允许提取订阅凭据、用它给外部代理循环做裸模型代理，或在多个用户间共享、汇集、转售个人权益。
- BotsTeam 服务于本人主动发起的交互轮次：由官方 agy 持有模型与工具循环，Go 只执行具名任务工具、调度成员。远端文件和命令结果可能进入 Google 模型上下文，仅用于获准传输的数据。

## 1. 边界规则（不可放宽）

- 只运行官方、未修改的 `agy` 二进制，版本 ≥ 1.5.1。
- 安装来源：官方 manifest `antigravity-cli-auto-updater-…run.app/manifests/<os_arch>.json`。下载 URL 必须以 `https://storage.googleapis.com/antigravity-public/antigravity-cli/` 开头，并校验 SHA-512 和大小上限。
- `initialize` 时用 `clientInfo: botsteam` 表明身份。不冒充 zed、T3 或 Antigravity，不伪造 UA。
- BotsTeam 不解析、不刷新、不转发 Google token；登录全部由 agy 完成（`antigravity acp --login`）。额度检查仅由同账号的官方 CLI 直接使用该账号的登录，BotsTeam 不读取、不复制登录文件。
- BotsTeam 不调用 `cloudcode-pa`、`retrieveUserQuotaSummary`、`fetchAvailableModels` 等 Google 接口。模型列表来自 agy 的 `session/new`，订阅额度默认来自官方 `agy usage --json`（≥ 1.5.22），失败后可手动通过独立 ACP 会话查询（≥ 1.5.31）。
- 子进程环境会去掉 `GOOGLE_*`、`GEMINI_*` 和 `BOTSTEAM_*`。同时设置 `AGY_CLI_DISABLE_AUTO_UPDATE`，并给它独立的 `TMPDIR`。
- macOS 独立账号的本机聊天只补缺失且已存在的工具路径：Go 编译与模块缓存、Android SDK、Rustup，以及 Electron、pip、uv 缓存和 Python 安装目录、pnpm store、Yarn、Homebrew、Playwright 浏览器。Gradle 只映射 `caches`、`wrapper`，npm 只映射 `_cacache`，Cargo 只映射 `registry`、`git`、`bin`。这些选择性链接位于 Run 临时目录，短路径指回加密卷，进程组停止后移除；共享缓存可写，不改变账号 HOME。仅从普通文件 `~/.gitconfig` 的 `[user]` 读取简单的 `name`、`email`，补空的 `GIT_AUTHOR_*`、`GIT_COMMITTER_*`；不跟随 include、不导入整份配置、凭据、Gradle 初始化脚本或宿主 HOME。SSH、登录、模型与额度探测、仅压缩不注入这些路径。
- 准入按 provider `antigravity-acp` 判断，与模型名是否叫 Gemini 无关。

## 2. 使用范围

- SSH 项目支持交互式直聊和本轮协调委派。协调的模型服务商不影响 ACP 子任务；子任务以所选 Bot 的 Antigravity 模型在 Mac 上执行，按角色工具组用同一套 Remote SSH MCP 和项目审批读写仓库。授权绑定到该用户发起的协调轮次和对应子任务，不改派其他 Bot。
- 远程入口只接受通过现有登录 Cookie、CSRF 与 HTTPS/局域网校验的交互提交；单独使用远程 API Bearer 不获得 ACP 资格。安装、登录和 runtime 管理端点仍不开放到远程。
- 在协调角色的主模型中选择 ACP，并启用「统筹与派发」，即可在交互式团队根任务中使用按 Run 绑定的 `botsteam-coordinator`。真实派工返回受理回执，引擎释放父 Run 的运行槽，成员交付后自动恢复同一根任务；本机和支持的 SSH 使用同一套调度器。直聊、成员、自动审查、定时任务均不授予协调 MCP；不能用会话覆盖或协调备用模型切换到 ACP。协调可调用已保存工作流，但 ACP 仍不能充当其自动执行步骤。
- 交互式团队的自动审查可用启用「代码审查」的 ACP 审查 Bot，支持默认和 `reviewer_id` 指定。它和其他成员一样能接普通派工；只读审查任务等待上游交付，不获得协调 MCP。SSH 审查须有「代码与文件」，只允许列目录、读取与搜索；本机的原生权限仍由 Antigravity 管理。
- SSH ACP 支持 macOS 和 Windows 宿主机，使用有效的受管理 agy 安装，不另设 SSH 版本白名单；启动时仍要求 ACP 声明 `systemPrompt.append` 能力。每个 Run 使用独立私有端点（macOS：Unix socket；Windows：本机回环 TLS 1.3 双向证书固定，私有 DACL 保护端点文件），`ssh_list/read/find/grep/write/edit/command` 复用现有 SSH helper、项目根身份、断线围栏与清理回执，不给 agy 通用工具令牌或 SSH 凭据。SSH 策略通过 `PreToolUse` 精确放行这七个 MCP 名称继续正常权限检查，拒绝本机原生工具、浏览器和其他 MCP。不加永久授权，不把模型确认当作项目审批；写入按版本匹配，命令与 sudo 沿用 SSH 审批。普通 Pi/CPA 继续使用原 SSH 扩展。这是工具边界，不是 OS 沙箱。
  - 交互式 SSH 协调 Run 另精确放行其 `botsteam-coordinator` 工具；不放行本机文件、命令、浏览器或任意第三方 MCP。SSH 成员与单聊另精确放行 `botsteam-tools`（交付、记忆、技能、历史），其余只使用该 Run 的 SSH 工作区工具。
  - **工具兼容**：SSH 在 `session/new` 和 `session/resume` 按本轮实际绑定的服务器发送 `_meta.antigravity.eagerMcpServers`。内置工作区、协调和成员工具在 `tools/list` 中同时声明 `_meta["antigravity/alwaysLoad"]`，避免依赖 agy 1.5.26 起默认的本地 schema 读取和通用 `call_mcp_tool`。不要求第三方 MCP 全量加载。工作区权限取自 `internal/sshmcp/tools.go` 的工具定义；协调和成员的角色由 `generate_coordinator.mjs` 统一声明，更新后运行 `go generate ./internal/sshmcp`。Hook 与权限请求按同一目录核对，不接纳未知工具。
  - **与本地同一登录**：SSH Run 与设置、本地 Run 使用同一 `--gemini-dir <账号>/profile --app-data-dir antigravity-acp`，agy 读同一份凭据，不复制、不链接令牌；设置里登录一次即可。SSH 专用设置每次启动写入该 Run 私有临时目录的 `ssh-settings.json` 并以 `--settings` 传入，另加 `--cli_dir_name botsteam-ssh`；不改本地默认设置，并发 Run 互不覆盖。
  - **闸门按 Run 和原生会话绑定**：不再写全局 `profile/config/hooks.json`。旧版 BotsTeam 写入的全局闸门在首次账号租约时迁移删除；若该文件含 BotsTeam 以外的 hooks，SSH 拒绝启动、也不改动它。私有工作目录 `<数据目录>/ssh-acp-cwd/<项目>/.agents/hooks.json`（Unix 目录须为 0700，Windows 要求私有 DACL）常驻同一份字节，并发 Run 内容相同、不重写。该 hook 调用 `botsteam ssh-run-mcp-guard`，它只信任启动环境 `BOTSTEAM_ACP_SSH_BINDING` 指向的 Run 私有 `ssh-session.json`（Unix：0700 目录、0600 文件；Windows：私有 DACL，拒绝重解析点）：仅当 hook 载荷的 `conversationId` 等于绑定的原生会话 ID，且工具名在 SSH 白名单（协调 Run 另加协调工具）内才放行，否则拒绝。绑定在 `session/new`/`session/resume` 后写入，在关闭进程前撤销。
  - agy 启动时会为上次未关闭的会话注入「服务重启，请继续」并在后台续跑一轮，使用该会话工作区的 hooks（实测）。因会话库共用，所有 ACP 会话结束时都 `session/close`（关闭后仍可 `session/resume`）；若崩溃导致 SSH 会话在本地进程续跑，私有工作目录的闸门因无绑定拒绝所有工具，且没有 SSH MCP；本地会话在 SSH 进程续跑时被该进程的 SSH `--settings` 拒绝本机文件、命令与网页工具。
  - 旧版独立的 `ssh-mcp-profile` 目录不再使用，也不自动删除（删除账号时随映像一并删除）；其中旧 SSH 会话无法续接，会改为新建会话（agy 对未知会话返回 `-32603`，不按未登录处理）。
  - 工具按 Bot 工具组列出与放行：`files` 对应列表/读/搜索/写/编辑，`shell` 对应 `ssh_command`。只读工具单次最长 2 分钟（含 SSH 重连）；写入、编辑和命令不设 MCP 侧截止，可一直等原生审批，只随 Run 或断开结束。
  - 失败只回传固定分类（版本冲突、需先读取、不存在、被拒、被并行成员占用、受保护路径、主机离线、工具会话已关），不透传主机原始错误文本。
  - 不支持附件和图片读取；`ssh_read` 只读文本。提交含附件的 SSH ACP 任务会被拒绝并保留草稿；带附件的 Pi 任务不能切到 SSH ACP 备用模型，不把附件文本或图片作为提示词发送。
  - 搜索要求支持逐级拒绝符号链接的新 helper；旧 helper 请重连并确认更新，不会退回旧搜索。客户端取消调用或关闭实时管道会撤销该连接仍在等待的工作，不会回滚已执行的操作。
- ACP 与 Pi 共用引擎的总运行槽（`-concurrency`，默认 8），不再有 ACP 专用的单槽。不同会话的本机与 SSH ACP Run 可同时运行，每个 Run 启动独立的 agy 进程、原生会话、启动设置、会话绑定和 MCP socket；同一账号只共享加密映像（按引用计数挂载，最后一个 Run 释放时卸载）和原生会话库。同一会话的根任务仍按顺序执行。登录、刷新、安装/卸载与删除账号需要账号独占，与运行冲突时返回 `ErrBusy`；切换账号（手动或自动）不必等运行结束，在跑的 Run 保持开启时的账号，之后新开的 Run 才用新账号，只在账号维护期间拒绝。首次运行准备无界面浏览器时按根 Manager 串行，等待者复查后直接复用。实测官方 agy 1.5.20（本地假上游）：同一 profile 的并发进程互不接管对方会话（外来会话 ID 返回 `-32602`），在途或异常退出的会话不会被另一进程续跑。
- 聊天启动时，`session/new` 与 `session/resume` 每次等待 8 秒。发送提示前，打开超时可在原账号下换进程重试一次，优先续接同一会话；原生历史仍无法恢复时，另开干净会话并由引擎补入回顾。仅压缩、取消、登录失效、封禁或旧进程未确认停止时不重建。这些限时不含挂载、初始化、模型确认与清理。
- 首次输出前及工具完成后，连续 300 秒（5 分钟）无模型进展则取消本轮并报告 `acp_no_progress`，不自动重发（因 ACP 在模型流式生成大体积 `tool_call` 参数期间不推送增量事件，需要为多文件写入预留足够静默生成窗口）。正文、思考、计划和工具活动会更新计时，插话排队与送达回执不会延长等待；正在执行的工具和等待用户回答的时间不计入。`Delivered to Bot context` 仅确认插话已被接收，不代表上游已生成下一段回复。
- 运行中插话（agy ≥ 1.5.0）：桥接收到 Steer 时在同一会话再发一个 `session/prompt`，agy 以 `end_turn` 结束前一个 prompt 并在新 prompt 下继续同一轮；收到该 `end_turn` 才在原位置记录用户消息（与 Pi Steer 一致），未被 agy 接收的插话由引擎重排为下一轮。单聊与团队成员都直接插话，`steer_after_turn` 恒为 false。
- 自动压缩复用 Bot 的 `auto_compact` 与 `compact_threshold`。只在新轮确实续接原生会话时，读当前会话的上下文百分比；达到阈值才发一次裸 `/compact`，之后才发完整任务输入并允许 Steer。首次开会话、用量未知、同一任务恢复（含协调继续收尾）、工具回调和运行中插话都不触发。压缩期间补充仍按正常流程排队；普通压缩失败不阻止任务，未确认结束的超时不与新任务重叠。成功压缩不计入新任务用量，不作为缓存窗口样本。手动 `/compact` 和 agy 自带的溢出压缩不变。
- 原生提问（仅本机 Run）：initialize 声明 `elicitation.form`，agy 的 ask_question（`qN` 单选 2–6 项 + `qN_other` 文本）逐题走引擎 ask_user 同一问答流（卡片、等待状态、取消）；`interaction_*` 的 `session/request_permission` 是提问而非授权，按用户所选 optionId 回答，绝不自动选 `allow_once`。多选、非单选或其他形状回 `decline`，由 agy 在聊天中提问；停止/中止回 `cancel`。SSH Run 不声明，回答不是权限授予。
- 失败信息：`Your AI credits balance is too low to continue` 归为 `quota`。`end_turn` 缺少步骤记录时，只把完整单行错误横幅当成失败，不把讨论额度的普通回复当成报错。只传白名单诊断和已解析的重置时间，不透传原始错误或凭据。配额/限流错误中的 “Resets in …”、`quotaResetDelay`、`retryDelay` 解析为 `reset_seconds`（1s–7d），消息附重置时间；Claude 思考签名失效（`Invalid signature in thinking block` 一类）按 404 处理，丢弃会话绑定，下一轮开新会话。
- BotsTeam 知识工具（12-05，与 Pi 对齐）：协调员沿用 `botsteam-coordinator`；其他每个 ACP Run（本机与 SSH 单聊、成员、审查）固定挂 `botsteam-tools` 私有 MCP，只开放 `task_result`（强制 `reply_only`）、`memory_search/save/forget`、`skill_list/read/save`、`task_history`。按 Run 身份、角色工具组与只读（只读不能写记忆/技能）校验，运行围栏为 `ACPMemberRunActive`；SSH 设置与 guard 精确放行这些 `mcp(botsteam-tools/…)`。技能目录与 Pi 一样渐进披露：新原生会话或目录变化时随本轮简报附上（会话标记 `SkillsSHA`），`/技能名` 显式调用时附技能正文。工具目录由 `generate_coordinator.mjs` 从 control.ts 生成（已修复共享 schema 被改写、所有字符串字段都带「Unique step key」说明的问题）。
- 项目 MCP（12-05，用户定「全给」）：本机非只读 Run 取与 Pi 相同的项目 MCP 快照（项目启用 + 对本项目开启的全局），原样交给 agy；不弹 BotsTeam 的连接确认，不套 `allowed_tools` 过滤，工具调用由 agy 自己的权限请求决定（仍只应答 `allow_once`）。agy 1.5.20 不声明 `mcpCapabilities`，只能传 stdio：未命中工具目录的 stdio 服务器经后端 `mcp-exec <cwd> <命令>` 切到配置的 cwd 再 exec，并补用户真实 `HOME` 与后端 `PATH`（未配置时）；HTTP 服务器经 `mcp-http-stdio` 中继到 Streamable HTTP（URL/headers 走环境变量不进 argv，转发 `Mcp-Session-Id`/协议版本，JSON 与 SSE 响应逐行回写，结束时 DELETE 会话；不做 OAuth，无 Authorization 头需登录的服务器不可用）。这些进程是 agy 的子进程，继承账号 Seatbelt（拒钥匙串与其他账号目录）。`botsteam*` 名称保留给 BotsTeam；SSH、无目录、缺目录与只读 Run 不带项目 MCP。
- 项目 stdio 懒启动：用户在设置页确认连接测试后，`internal/mcpconfig` 按项目和服务器私有保存完整、可验证的纯工具目录。命令、参数、环境、解析后的 cwd 或工具过滤改变即不匹配。`mcp-lazy-stdio` 在账号 Seatbelt 内用稳定排序的缓存响应握手和 `tools/list`；首次 `tools/call` 才启动同一沙箱内的真实命令，完成上游握手再发送调用。断连、EOF 或 Run 终止时，先向未答请求发 JSON-RPC 错误，再由 `internal/process` 停止并确认子进程组退出；不重放不确定的调用。无缓存、目录超限或含资源等额外能力时仍即时连接。没有跨 Run 服务池，不改变内置 MCP、HTTP 或审批策略。
- 用量与上下文：桥接的 `get_session_stats` 读本会话 agy 本地库 `gen_metadata`（只读、仅本会话文件），按响应 ID 去重累计未缓存输入、缓存读/写与输出，上下文取最新一次生成的 agy `ContextWindowUsage`（已用估计 / 最大上下文，当前 512000）。因此与 Pi 一样：Run 开始取基线、每个工具结束刷新、结束取终值，主会话圆环和本轮用量（含缓存率）照常显示。只有未发过 prompt 的新会话在无记录时为 0；续接或已发 prompt 后读不到记录一律为未知，不显示 0。agy 漏写或延后写的尾部行会在后续刷新中按最新值替换。

## 3. 封禁处理

- 每轮结束后只读打开 agy 本地 `conversations/<id>.db` 的 steps 表，与 T3 的 outcome 读法相同。错误步骤会被分类：
  - `403 TOS_VIOLATION` 归为 `account_suspended/tos_violation`；
  - `429 QUOTA_EXHAUSTED` 归为 `quota`。
- 初始化、创建/恢复会话、设置模型、刷新和发送提示时，若官方 RPC 返回明确的 TOS_VIOLATION，立即停止，不重试，也不转为新建会话。正常写入 `suspended.json` 后重启仍拒绝调用，直到用户手动解除；若写盘失败会报错，并至少在当前进程内保持停用。
- 封停会扇出：任一 Run 记录封停后，同进程内其他 Run 正在等待的 ACP 调用立即以 `account_suspended` 结束，并向各自 agy 发送 `session/cancel`。普通停止只影响本 Run。
- 面板提供申诉表单（forms.gle/hGzM9MEUv2azZsrb9）和撤销授权页（myaccount.google.com/permissions）的入口。

## 4. 账号与凭据

- **macOS 只用独立账号**（用户定）：正式版 `main.go` 调用 `RequireIsolatedAccounts()`，Antigravity 不再使用本机 IDE 的钥匙串登录；未添加账号时运行、登录与检查均报 `ErrNoAccount`，状态 `needs_account`，不显示 IDE 身份或其模型。旧 `local` 记录仅作为内部「未选择」占位保留，不迁移、不删除 IDE 登录。
- **独立账号（macOS）**：设置里点「+ 添加 Google 账号」即新建、选中并启动官方 `agy acp --login`（`POST /api/antigravity/accounts/new`），无需输入名称，列表以登录后 agy 报告的 Google 地址显示；无法启动登录则回滚。每行可切换、删除（`accounts/delete`：占用中拒绝；先删钥匙串磁盘密钥再删加密映像与会话目录，挂载中拒绝）。所有实例共用二进制；每个独立账号的 HOME、凭据文件及原生会话存放在单独的加密映像，解锁密钥存入专属钥匙串条目。独立 `agy` 不能读取系统钥匙串或其他账号的映像；它不是能防御管理员或其他同用户程序的系统级安全边界。独立 HOME 不继承日常 shell/git/ssh 用户配置。
- **加密卷关闭（macOS）**：Run 按进程组确认退出，但 `adb start-server` 等常驻服务会脱离进程组，并继续占用 Run 临时目录里的日志。最后一个租约释放时先普通卸载，0.5 秒后再试一次，仍被占用则核对卷身份后强制卸载，不结束该服务；卷已卸载但设备仍连接时，核对映像后按设备弹出；崩溃后的残留在下次打开时同样处理。仍未关闭时保留账号目录锁，阻止新会话与切换，后台按 2 秒起、最长 1 分钟的间隔重试，确认关闭后自动解除，无需重启。
- **对照 T3 Code（d2d4a56）**：T3 每个 Google 账号一个实例，只靠私有 `--gemini-dir`/`GEMINI_HOME`、`AGY_ACP_FORCE_FILE_STORAGE=1` 和伪造的 `SSH_CONNECTION` 让 agy 改用 `<profile>/antigravity-acp/acp_token.json` 明文文件，并把 `~/.gemini` 的技能/规则链接进实例。实测 agy 1.5.20 已不含 `AGY_ACP_FORCE_FILE_STORAGE`，且每次启动仍经 `/usr/bin/security` 读取/迁移那个所有 profile 共用的钥匙串条目（`peekKeyringStoredToken`、`migrateKeyringAndApplyFileMetadata`）；日常 IDE 已登录时，单靠环境提示可能让新实例沿用日常身份。BotsTeam 对独立账号同样设置这些提示与 `GEMINI_HOME`（须位于该账号映像内），但以 Seatbelt 拒绝钥匙串、加密映像存放凭据作为实际隔离边界；不链接 `~/.gemini` 用户配置。
- **SSH 与本地共用账号登录**：见第 2 节。设置显示已登录即可用于 SSH；ACP `-32000` 对 SSH 和本地都表示该账号需要重新登录。
- **额度停下后换号（用户定，自担风险）**：设置中的自动切换默认关闭（`rotation.json`），开启需确认官方 FAQ「消费方案不支持自动轮换账号」的风险。开启后仅在 `rate_limit`/`quota` 时按列表选下一个已登录的独立账号，不估算额度或冷却。同一任务不回到已离开的账号；没有其他可用账号时才尝试该 Bot 的一次性备用模型。关闭自动时，用户可在本机任务卡上点「换号并继续」。停止、鉴权失败及 TOS 封停不触发轮换。`acp_account_switch` 事件仍写入事件流，聊天不显示账号与原因。
- 选中项是整台主机的当前 ACP 账号，决定之后新开的 Run 用哪个号；在跑的 Run 不受切换影响，登录与检查期间拒绝切换。自动换号按停下的会话实际所用账号计算（开启时登记），若并发的另一任务已切到本任务未用过的已登录账号，则直接跟随，不再前进一格。不同账号不复用原生会话 ID。新账号先收到检查已有改动的续接说明，再收到任务本身。`acpTaskBrief` 直接使用任务字段和交付，不解析 Pi 提示文本；ACP 不召回、不登记 Pi 的启动记忆。切回原账号可继续原会话；条款封停仍会全局阻止 ACP。
- OAuth 链接及验证码只在本机设置页显示/提交；一次性码只交给同一账号、同一次官方登录的标准输入，不存入设置或日志。不要把授权码、密码或 token 粘贴到聊天。
- **真实双账号验收**：新建 A、B 两个独立项，分别选中并授权不同的 Google 账号。依次 A → B → A 点「检查登录与模型」核对官方身份（标签、模型数不是身份证据）；重启后再检查，最后删除或退出 B，确认 A 仍是原账号、日常 IDE 登录不受影响。无需耗尽订阅额度。

### Windows：独立账号与本机默认账号并存

- Windows 的独立账号使用私有 DACL profile 和 agy 的强制文件令牌选项；不使用 macOS 的加密镜像或进程沙箱。同一 Windows 用户下的其他程序仍可读取这些登录文件。
- 启动独立账号前，BotsTeam 离线核对受管 agy 的实际映像、PE 架构和内置 SHA-512 批准清单；未知构建不启动独立账号，也不会回退到本机默认账号。
- 本机默认登录仍需单独授权，不迁移也不参与自动换号。卸载运行时保留账号数据。详见 [Windows 多账号隔离与自动换号](antigravity-acp-windows-accounts.md)。

### 订阅额度（本机按需）

- [官方 1.5.31](https://github.com/google-antigravity/antigravity-cli/releases/tag/1.5.31) 增加不调用模型的 ACP `/usage`。参考 [T3 Code #58610 的探测流程](https://github.com/pingdotgg/t3code/blob/8502a76f762f40804c69924b7a6c9a8978005d98/apps/server/src/provider/acp/AntigravityQuota.ts)，仅当前独立账号最近一次 CLI 查询因网络、超时、探测或格式失败且 `acp_quota_retry=true` 时，显示「改用 ACP 查询」。点击显式提交 `{ "force": true, "via_acp": true }`，不自动降级，不保存偏好；同一失败只允许一次备用检查，结果的 `last_via_acp` 标记最后一次尝试的来源。普通刷新仍用 CLI。
- 备用检查复用同账号租约、并发合并、身份复核和缓存规则，独立进程、临时工作目录、空 MCP 列表，禁用默认定制和客户端工具，12 秒探测预算。不恢复聊天或创建聊天记录指针；仅握手版本满足门槛且同一原生会话最新命令列表有 `usage` 时才发一次裸 `/usage`。仅解析完整 `end_turn` 下 `### Quota` 的已知窗口，未知时区不推算重置时间，失败保留上次成功数据（登出除外）。

- 参考 [T3 Code `2674f6d` / PR #47750](https://github.com/pingdotgg/t3code/pull/47750) 的官方命令路径：`agy usage --json` 不消耗模型 Token，忽略 `--gemini-dir`、`--app-data-dir` 和 `GEMINI_HOME`。BotsTeam 不使用 T3 已移除的 Google 内部接口方案。
- macOS 旧布局账号（`profile/antigravity-acp`）的额度：`agy usage` 只认 `HOME` 下的原生目录，因此在一次性的 `tmp/usage-*/.gemini/antigravity-cli/` 里为三个登录文件名（`antigravity-oauth-token`、`-unified`、`-unified-session`）建符号链接，由官方 CLI 自己选择并读取当前登录；BotsTeam 不打开、不复制凭据，登录文件本身是链接时拒绝查询。Seatbelt 对账号目录只放行这三个文件的读取，禁止任何写入。只链接文件、不链接目录：新的 agy 进程会把设置迁出应用目录，刷新 token 时还会删除 `-unified-session` 标记。agy 刷新出的 token 会替换临时目录里的链接，随目录一起删除，账号原文件不变。T3 Code 用的是复制到临时 HOME 的做法。
- Windows 旧布局的隔离账号仍不能内嵌查询额度。Windows 的本机默认登录须明确同意，额度由官方 CLI 使用其自己的登录。Mac 验证了共同隔离 HOME 的官方原生登录可同时供 ACP 和额度命令使用；旧配置不迁移凭据。
- 不定时轮询或批量探测，额度不参与被动换号。每账号同一时刻只有一次检查；非强制请求复用 5 分钟内的结果，手动刷新通常有 20 秒防抖，上次网络失败或超时则缩短至 3 秒。一次探测共用 6 秒预算，只有网络失败且剩余时间超过 3 秒时允许重试一次；超时直接返回，保留上次成功数据和真实检查时间。进程清理、挂载和卸载不保证能在该预算内完成。监督器确认进程树退出后清理整个临时目录，若无法确认退出则保留隔离租约并阻断新的启动。登录、登出、删号及撤销同意取消同账号正在执行的检查；开始登录、成功登出、删除账号或撤销同意时移除缓存。不记录 stdout/stderr 原文。
- 额度是订阅窗口的剩余百分比，不代表订阅等级、AI Credits 或即时 429 限流。`disabled` 桶显示为 0 且不含重置时间；无效或 epoch ≤ 0 的时间省略。支持企业版 `All Models` 和无窗口的桶。
- `GET /api/antigravity` 在当前账号及各 `accounts[]` 项中返回可选 `quota`；只读各账号持久化的私有 `quota.json`，不为额度启动进程或挂载。撤销 Windows 本机默认账号同意后，响应不再包含该账号的额度。`POST /api/antigravity/refresh` 成功且版本满足门槛时尝试一次非强制额度检查；额度失败不改变模型检查的结果。
- `POST /api/antigravity/quota` 仅本机可用，沿用认证与 CSRF；必须携带 `X-BotsTeam-ACP-Account: <当前账号 ID>`。请求体为空或为 `{ "force": true }`（默认），可传 `false` 遵循 5 分钟节流。HTTP 200 返回 `{ "account_id": "…", "quota": { … } }`；无效请求 400，鉴权/CSRF 或远端访问不放行，账号已切换、缺少同意、隔离/运行时未就绪或账号操作冲突返回 409，未配置服务返回 503。
- 额度快照包含 `status`（`ok`、`unsupported`、`unavailable`、`error`）、`version`、`checked_at`、`last_attempt_at`，以及可选 `reason_code`、`message`、`groups`、`last_error`。探测结果通过 HTTP 200 返回，包括旧版本 `unsupported/runtime_too_old`（不启进程或挂载，也不覆写历史缓存）、`unavailable/not_signed_in`、`unavailable/no_metered_quota`（套餐没有计量额度）、`error/network`（连不上 Google）、`error/unexpected_output`（输出格式不认识）、`error/probe_failed` 与 `error/timeout`。查询期间切换到其他账号时，迟到的额度结果不再发布。确认退出登录或模型检查发现身份改变时清除旧额度。如果此账号已有成功缓存，临时失败只更新 `last_attempt_at` 和 `last_error: {status, reason_code, message}`，保留 `ok`、`checked_at`、`version` 和旧 `groups`。每组是 `{name, buckets}`；桶有 `id`、`remaining_percent`（0–100）及可选的 `name`、`window`、`window_mins`、`disabled`、`resets_at`、`description`。
- 额度最低版本与 SSH ACP 能力检查各自独立，不改变 Windows 的 SHA-512 批准表。尚未用生产 Google 账号验证新版本的 macOS SSH 工具策略和两平台凭据隔离；不要把版本识别或 ACP 能力握手当成实机隔离验证。

## 5. 架构

- `internal/acp/`
  - `manager.go`：安装状态、封禁标记（含在途调用扇出）、探测缓存；`account_use.go`：Run 共享租约、账号维护独占与映像引用计数。
  - `install.go`：下载、校验、解压、`active.json`。
  - `agent.go`：启动进程、握手、版本门槛、`Refresh`。
  - `quota.go`、`quota_probe.go`：订阅额度归一化、缓存、刷新调度与私有探测。
  - `login.go`：登录流程。
  - `outcome.go`：读取本地 steps 表并分类错误。
  - `bridge.go`、`bridge_permission.go`：把 Pi RPC 翻译成 ACP。
- 引擎侧：
  - 通过 `piruntime.Config.TransportFactory`（`Options.ACPTransport`）注入，引擎和 Pi 客户端都不用改。
  - bridge 生成 Pi 形状的事件，并写 header-only JSONL 加 `.acp.json` sidecar，供 `session/resume` 使用。
  - 主聊天仅在原生 `session/resume` 成功且 ID 与上一轮检查点一致时省略回顾。新建、切换或升级前的旧检查点从同一聊天最近四轮恢复请求和已完成回复，长文保留首尾；不带工具日志、失败诊断或旧审批。成员派工仍只接收自己的任务简报。
- 权限：
  - ACP 原生工具权限由 Antigravity 与 macOS 决定；BotsTeam 不限制项目路径、不套用 Bot 工具开关、不经过项目审批，也不持有文件锁或发放 BotsTeam 工具令牌。Pi、SSH 和 BotsTeam 自有工具保持原权限。
  - 不改 agy 会话模式。有效运行中收到 ACP `request_permission`，只回传 Antigravity 提供的 `allow_once`；没有该选项就取消，不写永久授权、不绕过上游拒绝。
  - 原生工作不会与 Pi 共享写入锁。团队派工仍应给并行成员划分不重叠的写入范围；缺失工具结束回执不再阻塞后续原生写入。
  - 工具结束回执：`tool_call_update` 的 `content` 是数组，消息片段的 `content` 是对象，两者按各自类型分别解析。2026-12 之前统一按对象解析，导致带输出或 diff 的完成回执全部被丢弃，工具在回合结束时被误标为结果未确认。
  - 「本轮改动」里的差异只保留本地 ACP 成功结束时明确回传的项目内 `diff`，标为 Antigravity 工具报告；按现有私有写入日志的时限和内容上限储存，聊天事件只记录路径。未回传、超限、敏感或过期的记录不从当前工作区补造。SSH 继续使用文件工具实际写入的回执。
  - AGY 1.5.18 本机 `run_command` 的退出码只读核对本轮本地步骤中的同一调用 ID：agy 已报完成时先保留其结果，等核对到退出码再结束；回合结束仍未核对到时，按 agy 报告的结果结束，不带退出码。agy 漏报结束时，若也没有可信步骤记录，就标为结果未确认，不猜成功或失败。SSH 工作区的 `ssh_command` 不读本机步骤，也不带退出码。
- 显示：ACP 成员与其他 Bot 走同一套事件和界面——正文、折叠的思考、工具步骤、完整回复（团队卡片「展开全文」、成员面板「完整回复」、协调用 `task_result` 分页读取）。agy 的 ACP `plan` 更新按 `todo_write` 的同样上限（50 条、每条 500 字）转成 `todo_update`，显示为「工作清单」；只接受 Antigravity 模型的 Run。
- 提示词：
  - agy 收到直聊请求或 Leader 的任务说明、验收条件；有附件、上游交接或依赖交付时一并传入，不传整份团队目录。项目规则由 agy 自己读取。
  - 依赖正文能放入提示词时传完整原回复；放不下只传任务引用，不附正文片段。成员用本 Run 的 `botsteam-tools` MCP 里的 `task_result`（强制 `reply_only`），从 `reply_offset=0` 按 `next_reply_offset` 读到 `reply_complete=true`。
  - 系统提示用 `_meta.antigravity.systemPrompt.append` 追加，不替换原有内容。
  - 只有拿到本 Run 协调 MCP 的 ACP 会话，在新建与恢复时都会收到简短的派工指引，工具目录也说明两个依赖字段的范围。分工明确就提交简报，只有受理后才说「已派发」。调用示例见[ACP 协调派工速查](../DELEGATION.md#acp-协调派工速查)。
  - 长任务在首次工具前给一句可见进度（派工时跟工具调用一起说，不另开一段方案预告）；中途只在计划实质改变、遇到阻塞或需要用户决策时再简报。短问题直接答，不按工具批次或例行检查播报。
- 延迟（2026-11 生产库只读统计，同为 gemini-4-neon-xhigh）：
  - 每个 Run 启动一个 agy：Run 就绪约 1.6 s（Pi 约 0.4 s），首个流事件约 4 s。agy 冷启动实测 0.7–1.2 s，第二个 `session/new` 约 10 ms。
  - 体感慢主要来自首条正文很晚（中位约 266 s，Pi 约 11 s）和单轮工具调用多，不是启动开销。部分长命令 agy 不发完成更新，在 Run 结束时才以 `outcomeUnconfirmed` 关闭，不能当作真实耗时。
  - 已用 `session/resume`（不回放历史）。参照 T3 Code [#63688](https://github.com/pingdotgg/t3code/pull/63688) 和 [#63741](https://github.com/pingdotgg/t3code/pull/63741)：新建和恢复会话的首个任务提示前显式写入所选模型，即使与 `currentModelId` 相同也不跳过。提供 `model` 选项时走 `session/set_config_option`，由 agy 判断旧目录未列出的模型，回读必须精确匹配模型 ID 或模型族与思考档组合。旧协议保留 `session/set_model`，接受原生会话或当前账号已探测到的模型。拒绝时不静默换模型。
  - 未做 t3code 式的长驻进程池：每轮约省 1 s，但会和按 Run 绑定的 SSH MCP socket、围栏、清理回执以及权限 Run 身份冲突。
- 提示缓存（2026-12-05，按 T3 `antigravityUsageReader` 的解法只读解码 agy 会话库 `gen_metadata` 用量：字段 2 未缓存输入、5 缓存读、4 缓存写、3/9/10 输出与思考）：
  - agy 把技能文件的绝对路径（位于账号 HOME 内）写进系统提示。独立账号映像原先每个租约用 `MkdirTemp(".mounted-")` 随机挂载点，系统提示每个 Run 都不同，续接 Run 的首个请求几乎全部全量失效（12-02～03 两个账号 62 次中 61 次 `cached=0`，约 16.9M 未缓存输入，占同期未缓存输入约 2/3；协调会话每次续接都是 20–50 万 token）。旧共享 profile（路径固定）同类请求均命中，运行中途请求也基本命中，与等待时长无关。
  - 现固定为 `<账号目录>/.mounted`：只在空的、仅属主可访问、非符号链接且未被挂载的目录上挂载；旧 lease 仍不能作用于后续挂载（释放时先 `CompareAndDelete` 登记再卸载，`verify()` 固定 attachment PID 与 fsid）。不要再改回随机挂载点或把任何每 Run 变化的路径放进 agy HOME 下会进入系统提示的位置。
  - 归一化挂载点与会话 ID 后，同一 Bot 的系统提示逐字节一致。所有非协调 ACP Run 固定挂同一个 `botsteam-tools`（不再按是否有上游依赖增减），项目 MCP 按 ID 排序，配置不变时 MCP 段不变。
- API：
  - `GET /api/antigravity`；
  - `POST /api/antigravity/{install,uninstall,login,login/cancel,refresh,clear-suspension}`。
  - `/api/models` 和 `/api/providers` 会合成 `antigravity-acp` 条目，并保留这个 provider ID 不允许占用。
- 前端：`web/provider-antigravity.js` 面板。输入栏在项目团队视图里、以及为 Leader 选模型时，会隐藏 ACP 模型。

### macOS 受控宿主命令（`botsteam-host-shell`）

日常命令仍用原生 shell。Seatbelt 继续限制 `security`、SecurityServer、钥匙串、`hdiutil` 和其他账号目录。因签名、磁盘镜像或嵌套沙箱测试受阻时，才使用独立私有 MCP 的单一工具 `HostShell`。仅 macOS 本地有效目录、可写任务、具备 `shell` 的角色挂载；不按命令失败、缓存是否命中或浏览器状态临时增减，不向 agy 导出审批令牌。SSH、只读、无目录、缺目录、仅压缩与 Windows 均不挂载。

`command` 必填，`cwd` 默认项目根，可用项目内相对或绝对路径。解析符号链接、拒绝受保护或越界目录，在审批前后核对 Run、角色和目录。每次展示完整命令与真实目录，只能人工批准一次，项目授权、Run 授权、Loop/Persist 自动批准均无效。**批准的是宿主用户权限下、账号沙箱外的整条命令**，工作目录限制不约束命令之后的文件访问；不要在命令或输出中包含秘密。宿主移除 `BOTSTEAM_*` 后运行 `/bin/zsh -lc`；`timeout_seconds` 为 1–600 秒（默认 120，不含审批），合并输出最多 128 KiB，返回 `exit_code`、`output`、`truncated`、`timed_out`。退出、超时或取消均由进程监管器清理进程组。

## 6. 浏览器与调研角色

- **优先复用右侧栏浏览器（`botsteam-browser`）。** 本地项目的 ACP Run 在桌面浏览器宿主在线、应用地址已知、角色允许 Browser 时，`session/new` / `session/resume` 改为追加 BotsTeam 自己的 `botsteam-browser` MCP（私有 Unix socket，工具名与 Pi 相同：`Browser`、`BrowserPreview`）。它驱动本对话在右侧栏显示的同一个 Chromium 页面（`persist:work-browser`，保留登录），不再准备或启动无界面 Chrome。每次调用都走与 Pi 相同的校验和授权：角色工具组、`browser_control` / `browser_observe` 项目授权或用户审批、真实任务范围、禁止访问应用源；该 Run 只在权限中心登记，不向 agy 导出任何令牌。活动行沿用 Pi 的 Browser 名称与结果隐私，只记录操作和去掉查询串的地址。`/browser` 改写为使用本对话浏览器；团队目录显示 `browser_runtime=panel`。宿主不在线（如无桌面端）、远程 SSH 项目或绑定失败时，回退到下文的无界面浏览器。
- **回退：Antigravity ACP 模型使用无界面浏览器，无开关。** 按服务商 `antigravity-acp` 路由，不按模型名、角色或普通 Gemini 服务商判断。首次符合 ACP 准入的模型运行会自动准备固定版本的 [Google Chrome DevTools MCP](https://github.com/ChromeDevTools/chrome-devtools-mcp)；设置、登录和模型检查不安装、不注入。宿主 Mac 需在 `/Applications` 安装 Chrome，并提供兼容的 Node.js/npm。安装从 npm 官方 registry 进行，禁用 lifecycle scripts；项目无法指定包、命令或参数。
- ACP `session/new` / `session/resume` 只追加这一项官方 stdio MCP。实际调用浏览工具时才以 `--headless --isolated` 启动临时 Chrome，不连接日常 Chrome、不需要 `DevToolsActivePort` 或远程调试、不保留网站登录。关闭遥测、CrUX 与 `file:` 导航；不更改 AGY 的会话或许可模式。
- 可直接描述要打开、点击、核对的内容。ACP 用户消息开头的 `/browser` 会改写为无界面交互请求，不交给 AGY 原生子代理。没有浏览器依赖或准备失败时，ACP 文本工作仍可继续；浏览任务应报告缺失原因，不回退到日常 Chrome。团队目录的 `browser_runtime=headless` 表示可准备，不是已连接证明。
- [AGY 原生 `/browser`](https://antigravity.google/docs/commands/browser) 是另一条连接日常 Chrome 的路径，BotsTeam 不用它作为 ACP 浏览器的后备。原生命令发现检查不启动浏览器、不发模型请求。静态资料调研仍可用 AGY 搜索、URL 阅读或源码，不必启动 Chrome。
- 「调研 / Researcher」是新团队的可删预设，默认预选 Antigravity，选定模型后启用；不自动加入已有团队。协调按当下成员和能力派工：擅长调研的成员可独立交付证据、推荐、取舍和限制；只有通用 Executor 时，可由它合并调研、实现与自测。
- ACP 调研完成后，协调恢复提示含已保存的结果；需要细节时可用 `task_result` 分页。同一协调根任务中已完成的调研，可用 `dependency_task_ids` 交给确实依赖该结果的下游；若已进入新的用户轮次，在简报中摘录必要结论并注明出处，不把旧 ID 当执行依赖。
- 本地 ACP 所有角色共用网页规则（`acpWebPolicy`）：用 AGY 网页搜索和 URL 阅读；需要 JS 渲染、交互，或 URL 阅读被拦截/内容不全时，用无界面浏览器 MCP；浏览器里按需提取（如 `evaluate_script`），只在要找可交互元素时整页快照。不自己写 curl/wget/urllib/requests 抓网页，只有 HTTP 行为本身是研究对象（状态码、头、API、复现项目自己的 HTTP 客户端）时才用 shell HTTP。SSH 会话没有本机网页工具。
- 实测（2026-11）：无界面浏览器 MCP 的 96 次调用中位 0.7 s；按调用 ID 配对，日志未见执行区间重叠。调用挨得近不等于并行，明显的等待多在相邻工具之间；整页快照也会增加后续上下文。活动列表分别显示「网页搜索 / 读取网页 / 无界面浏览器」，SSH MCP 调用按原生读写/命令名显示。

## 7. 测试

- `internal/acp`：假 agent 验证同文件连续编辑即使缺第一笔回执仍可推进，且不访问 BotsTeam 权限接口；`engine_e2e_test.go` 覆盖真实 engine、store、api 的直聊、远程准入、派工与续改。
- `internal/engine/acp_test.go`：覆盖各个拒绝点。
- 真实 agy 冒烟测试：`BOTSTEAM_REAL_AGY=1 go test ./internal/acp -run Real`，需用户主动开启，并使用临时 HOME，走未登录路径。
- Headless 本机验收：隔离源代码后端、官方 AGY 1.5.18、Chrome 158、Chrome DevTools MCP 1.14.0。冷启动只检查登录（没有 MCP 安装或开关），「调研」Bot 首轮收到 `/browser` 后自动准备官方包并读回点击结果；同一 ACP 会话用自然语言续接，复用官方包并读回另一随机验证码。两轮均核对 HeadlessChrome 请求、官方 MCP 点击事件和结束后的临时进程/档案清理，正式 App 和配置未改。

### 同一独立登录的额度查询（Mac / Windows）
新增独立账号使用 agy 原生目录；ACP 登录和 `agy usage --json` 使用同一个账号目录和租约。正式版不从共享钥匙串读取独立账号的登录，不复制凭据、不轮询，也不改动自动换号规则。旧登录和历史不迁移；macOS 旧账号可直接查额度（见「订阅额度」），Windows 旧账号需要用「添加 Google 账号」重新走官方登录，可以授权同一个 Google 账号。

macOS 在 agy 1.5.27 起为新账号启用这一布局，沿用原加密卷和 Seatbelt。Windows x64 的“安装兼容版”只安装通过现有隔离检查的官方版本（当前 1.5.25，双重校验归档与可执行文件），不自动替换当前版本，不更改系统上的 agy。Windows 仍只分离登录目录，不是不同 Windows 用户或进程沙箱。Windows 真实双账号验收仍需本机 A → B → A 测试。
