# 代码结构与扩展指引

## 分层与状态所有权

BotsTeam 保留 Go + SQLite 控制面、默认 Pi 编码运行时（及可选的官方 Antigravity ACP 适配 `internal/acp`）、vanilla JS 网页、Electron 宿主和原生 Android。按职责增加内聚模块，不为了统一目录或减少行数迁移框架。

```text
web/ 或 android/ ── HTTP / SSE ── internal/api
                                    │
                       internal/engine ── internal/piruntime ── Pi RPC
                             │
                       internal/store ── SQLite
                             │
                       internal/core

desktop/ ── 启动/监督 Go 后端；受限 IPC 提供 Browser、凭据及原生系统能力
resources/extensions/control.ts ── Pi 工具与 Go 权限/执行 API 之间的薄适配
```

图表示主要调用方向，不是所有 import 的清单。具体边界：

| 位置 | 应负责 | 不应负责 |
| --- | --- | --- |
| 根目录 `main` 包 | 配置、依赖装配、进程启动与退出（`main.go`）；本地 Pi Run 准备（`local_run.go`）；监听地址（`listen.go`）；SSH 服务装配（`ssh_service.go`） | 新增业务分支、客户端状态 |
| `internal/core` | 跨层领域类型、状态与契约 | HTTP、UI、数据库连接、调度循环 |
| `internal/api` | 鉴权、请求解析、scope 校验、HTTP/SSE 协议 | 在 handler 内另建调度器或竞争任务历史 |
| `internal/engine` | 任务排队、执行、依赖、取消、租约和结算 | UI 展示、由模型自行决定权限 |
| `internal/store` | SQL、迁移、事务、revision/CAS | Pi RPC、HTTP 请求或前端状态 |
| `internal/piruntime` | Pi RPC、配置快照、会话与协议适配 | 第二套工具/模型重试循环或任务调度 |
| `internal/remotessh` | SSH/SFTP、helper 协议、远端执行及清理证明 | 把断线当停止成功、自动重放不确定写操作 |
| `web/` | 展示、用户意图、可丢弃缓存与异步响应隔离 | 持久任务状态的第二权威 |
| `desktop/` | Electron 生命周期、受限 IPC、系统集成 | 复制 Go 的业务/权限判断 |
| `android/` | 原生展示、连接、HTTP/SSE 客户端 | 自建后端或逐任务模拟服务端原子操作 |

`permissions`、`process`、`browserhost`、`credentialhost`、`remoteaccess`、`imagegen`、`mcpconfig`、`plugins`、`modelcatalog`、`search` 和 `safefile` 是按能力划分的模块。新增能力先找其状态和权限的现有所有者，避免创建通用大杂烩 `utils`/`manager`。

## 三个核心包的文件地图

同一个包内按领域分文件，入口文件只留装配。新增代码放进对应领域的文件，不要加回入口文件。

| 包 | 入口文件只保留 | 常找的代码在哪里 |
| --- | --- | --- |
| `internal/api` | `server.go`：`Server`、构造与路由表 | 任务 `tasks.go`，Bot `employees.go`，服务商 `providers.go`，会话 `conversations.go`，项目 `projects.go`，SSE `sse_events.go` |
| | `runtime.go`：Bot 工具桥 `serveRuntime` | 工具授权判定 `runtime_permission.go`，文件工具 `runtime_files.go`，Computer Use `computer_use.go`，SSH 工具 `ssh_runtime.go` |
| | `remote.go`：`RemoteService` 与连接身份 | SSH 的 HTTP 接口 `remote_routes.go`，远端 Run 准备 `remote_run.go`，重连 `remote_reconnect.go` |
| `internal/engine` | `engine.go`：`Engine`、`job`、构造与关闭 | 提交 `submit.go`，派工 `delegate.go`，停止/改派 `stop.go`，任务执行与派工循环 `lifecycle.go`，单次 Run `attempt*.go`（见下），事件发布 `events.go`，事件管线 `run_events.go`，工作区租约 `lanes.go`，并发槽 `scheduler.go` |
| `internal/store` | `db.go`：打开数据库与建表迁移 | 任务 `tasks.go`，Run `runs.go`，事件 `events.go`，Bot `employees.go`，项目 `projects.go`，内置数据 `seed.go` |

## 本轮明确的模块接口

### 文件编辑器

`web/file-editor.js` 的 `BotsTeamFileEditor` 独占文件身份、版本、保存基线、缺失状态、打开/Diff 请求代次和保存中状态。依赖通过构造参数传入，不读取 `app.js` 闭包变量。

- `open(path, mode)`、`save()`：文件读取、版本保存/合并、错误及迟到响应处理。
- `reset()`：导航失效旧读取/Diff、清空文件；尚未结算的旧项目保存继续保护退出。
- `canLeave()`、`hasUnsavedChanges()`：导航确认及退出保护；保存中也算未完成。
- `bind()`、`updateState()`：编辑器控件及只读/忙碌状态，绑定幂等。
- `path`、`dirty`、`saving`：只读查询；文件状态字段私有，不在入口维护镜像。

`app.js` 只装配依赖、转发 `openFile/saveCurrentFile`、组合全应用未保存状态。`Workbench` 保留面板、浏览器和 Markdown 预览，不接管 CAS 或文件导航代次。`window.BotsTeamHasUnsavedChanges` 是网页与桌面退出共用的契约。

### 角色编辑器与界面文案

`web/roles.js` 的 `BotsTeamRoles` 独占「设置 → 模型与角色」的编辑状态：正在编辑的角色、未保存草稿基线、保存锁，以及表单、模型选择器、思考等级和保存/删除/复制请求。成员名单、服务商和模型元数据仍由 `app.js` 持有，经构造参数的 getter 读取，保存后通过 `setEmployees/reloadEmployees` 写回。

- `open(id)`、`select(id)`、`load(id)`：打开/切换角色；有未保存修改时先确认。
- `save()`、`remove()`、`duplicate()`：请求与反馈；保存期间整面板锁定。
- `hasChanges()`、`canDiscard()`、`discard()`、`saving`：关闭设置、切换项目及退出保护共用的草稿契约。
- `renderList()`、`renderProviders()`、`refreshModels()`、`localize()`：名单、服务商或语言变化后的刷新入口。

`web/i18n.js` 是 `app.js` 与静态标记（`data-i18n`）共用的文案表，每个键一行 `[中文, English]`，缺一种语言一眼可见；功能模块的文案仍留在各自模块。静态标记里写成「中文 / English」的文本须带 `data-i18n-pair`（属性 `aria-label/title/placeholder` 自动处理），由 `localize.js` 只显示当前语言——该机制是显式 opt-in，不会作用于用户或模型文本。

技能与记忆只有一个入口：「设置 → 技能与记忆」；侧栏和 `+` 菜单都打开该分区。插件表格内嵌在「设置 → 插件」，不再叠加第二层弹窗。

### Engine 事件管线

`internal/engine/run_events.go` 集中可靠订阅、消息边界、文字/思考合批、工具变更观测及单一统计刷新 worker。`attempt_teardown.go` 保留唯一关闭顺序：停止刷新 → 最终统计 → 关闭 Client → 排空事件/清理 → 终态事务。提取事件处理不能改变这条顺序、可靠订阅或 SSH unknown 隔离。

### 会话历史：任务快照与事件流

- `/api/tasks?project_id=P[&conversation_id=C]`：不传 C 保留项目视图；传 C 只返回这段对话的根任务和成员。列表按批读取附件元数据、Loop、控制和清理状态。桌面工作台仍需项目任务快照来驱动跨会话的侧栏和控制；它不是单独的聊天正文库。
- `/api/events?project_id=P&conversation_id=C&after_id=N`：只回放 C 的事件；`stream_ready` 把历史和实时分开。可加 `project_updates=1` 接收其他会话的实时状态变动提示：`event: project_update`，`data: {}`，不带任务身份或正文。`stream_ready.after_id` 是本次读取已追平的水位，即便其他会话有更高事件号也不会一直等待。游标只能配合**相同项目、相同会话的已有投影**复用；不能跨会话取最大值。
- SSE 每页最多 200 条是传输分批，不是丢弃较早事件或按轮懒加载。桌面冷进入所选普通会话不依赖归档列表成功；12 秒是慢提示，不是请求失败或数据库超时。Android 任务正文、权限、待回答问题独立刷新，审批写请求不因读取恢复而重放。

### 只读旁问：独立于正式任务

- `web/side-chat.js` 通过 `POST /api/side-chat` 接收单次 SSE，不接入主会话事件流。`internal/api/side_chat.go` 按调用者、会话范围和 `request_id` 处理 `GET /api/side-chat/status`（远程请求也用它续租）与 `POST /api/side-chat/cancel`。终态不明时只查状态，不重发问题。
- `internal/engine/side_chat.go` 的 `Engine.SideChat` 每个会话范围只允许一个在途请求，尝试获取普通工作槽，不排队。`internal/store/side_chat_snapshot.go` 按记忆策略只读提取同范围根轮次，进行中内容标为未确认。独立短命 Pi Run 使用临时工作目录和 `--no-session`，不写主任务、Run、事件或会话记录，不继承主会话缓存键，也不预热缓存。清理未确认时保留范围和槽位；不支持 ACP 或 Loop 会话。
- 只读靠工具闭集，不靠提示词。`resources/extensions/control-side-chat.ts` 回报实际激活工具，`internal/piruntime/side_chat.go` 校验 Run ID、一次性挑战和工具集（空或仅桥接 `read`），通过后才允许发送问题。`serveRuntime` 对旁问身份只开放启动证明和限量文本读取；每次读取复核 Bot 能力、工作区绑定与项目常设 `file_read` 权限，不发起审批。

### 审批焦点与划选引用

- `web/approvals.js` 只在当前会话内持有焦点的审批卡上处理 `Y` / `N`，点击原有的「允许一次」或「拒绝」按钮。`Esc` 只移交焦点。沿用原按钮的过期检查和 `resolve()` 的提交锁、结果对账，不新增写入口。
- `web/message-selection.js` 只接受同一条 Bot 公开回复内的选区（含成员和旁问回复），不跨消息、不取思考或工具输出。引用以 `>` 纯文本插入当前草稿，不覆盖原文、不自动发送；新任务的 `titleFromDraft` 跳过引用行，正文保留引用。

### macOS 菜单栏与全局运行状态

`web/tray-status.js` 在通知同步后推送待处理动作数和运行中会话数。后者由 `web/sidebar-recent.js` 读取 `GET /api/conversations/recent?include_status=1&running=1`：`internal/store/recent_status.go` 的 `RunningCandidates` 从活跃任务和命令反查根会话，不受最近 50 条限制；`internal/api/recent_status.go` 先叠加待处理状态，再只返回 `running`。

`desktop/tray.cjs` 通过可信主窗 IPC 接收快照，用原生 Tray 和 Menu 展示，不新开渲染窗口或独立轮询。同步失败或快照满 10 秒未刷新时清除计数、显示未知。菜单只唤起主窗并传回导航引用，不能审批、回答或停止任务。

### 本机存储维护

`GET /api/storage` 查询主库、WAL、空闲页和可裁剪估算；`POST /api/storage/prune`（`{}`）手动执行一批；`PUT /api/storage/settings`（`{"auto_prune":true}`）更改 `app_settings` 中的开关。三者仅本机可用。自动维护默认关闭；启用后在启动和任务结算时检查，主库达到 512 MiB 才处理，每小时至多一次，无轮询。`internal/store/storage_outputs.go` 只改已成功结束任务和 Run 的指定大工具输出（普通任务 30 天、子任务 7 天，超过 4 KiB 留末尾 2 KiB 并标记），不删事件、聊天、失败诊断或还原记录。每批最多 32 条，事务内复核后增量回收至多 128 页。载荷减少与回收页估算不等于文件立即缩小。

新库用 `auto_vacuum=INCREMENTAL`；既有 `NONE` 库只复用空闲页，启动不重写。需切换时先关闭应用、备份完整数据库并预留重建空间，在同一维护连接依次执行 `PRAGMA auto_vacuum=INCREMENTAL; VACUUM; PRAGMA integrity_check;`，确认结果为 `ok`。

### Git 快照与工作树

`internal/gitref/index.go` 优先硬链接私有缓存索引到临时索引，失败时校验文件身份后复制并保留时间戳；Git 通过锁文件和重命名更新，不原地写共享 inode。`internal/worktree` 移除前核验仓库、路径、工作树身份与锁，遇到未完成的合并、变基、子模块或路径阻塞就拒绝。移除后再确认目录和注册均已消失；存储离线不算删除成功。

### 单次 Run 的执行（`attemptRun`）

`Engine.attempt` 创建一个 `attemptRun`，在同一个 goroutine 上按固定顺序执行：组装提示词 `attempt.go` → 宿主准备、引擎配置、启动进程、确认会话、首轮前收尾 `attempt_runtime.go` → 逐轮发送并等待 `attempt_rounds.go`。`attempt_teardown.go` 始终最后执行，是停进程、排空事件和写终态的唯一位置。新增步骤要放进这个顺序，不能另起收尾路径。

- 项目 stdio MCP：确认测试走真实 Pi 探测，工具定义不回传设置 API。`internal/mcpconfig/catalog.go` 只把指纹匹配的私有目录放进不可变 Run 快照，Pi 的 `control-mcp.ts` 与 ACP 的 `mcp-lazy-stdio` 各自处理本 Run 的缓存握手和首次调用。Pi 沿用 Run 进程组，ACP 继承账号沙箱；关闭先拒绝未答请求，不共享进程。详见 [ACP 设计](design/antigravity-acp.md)。
- AI credits 不足按 `quota` 归一化。仅在模型或代理明确给出有界重置时间且剩余预算允许时，[Loop 调度](design/loop-scheduling.md)才等待续跑，不额外探测余额。

### 跨运行时交接：原生会话优先

`internal/engine/main_handover.go` 核验交接检查点。ACP 未续上匹配的原生会话，或确认从 ACP 切回 Pi 时，`internal/engine/acp_recap.go` 的 `portableChatHandoff` 才为普通根任务补入可移植历史，不叠加 `conversation_recap`，不改热会话前缀。

`internal/engine/handoff_budget.go` 的纯函数 `FitHandoff` 也供旁问复用。已知目标窗口时，扣除当前提示估算和预留量（窗口的四分之一向上取整，至少 16,384 tokens），历史预算为 0–65,536 tokens；窗口未知时按 16,384 tokens 估算。优先保留最新请求、状态和已确认终答，再保留未完成现场与可核实的原始目标。长文本保留首尾，最终按每 token 4 字节核对含前缀和 JSON 转义的总长度，只裁历史，不截当前请求。

### 手机接口契约

APK 与桌面端分开升级，已安装的手机会继续读取旧字段。`internal/api/testdata/phone_contract.json` 记录手机使用的路由和字段类型，`phone_contract_test.go` 保证它们不被删除、改名或改类型；新增不受限。手机开始读取新字段后，运行 `go test ./internal/api -run TestPhoneContract -update-phone-contract` 补记，该命令只增不减。手机端对新接口仍沿用先探测、缺失时退回旧行为的做法（见 `android/README.md`）。

### Android 任务命令

`TaskCommands.java` 是不依赖 Android UI 的请求模块，集中 `create/stop/cancel` 的路径、不可变 payload 和单次发送；`MainActivity` 保留线程、busy、错误反馈和展示。

- Direct Stop 用一次 `/api/direct/stop`，项目 Direct 会话携带 `conversation_id`，无会话时仅指定 Bot scope。
- Team/Loop 根任务历史与 Direct scope 分开；执行详情的单任务取消保留 observed Run fencing。
- 409 或不确定传输失败不重试写请求；读取真实状态对账，不能回退逐项 cancel。

## 新功能放在哪里

1. **新增 API/领域行为**：先明确 `core` 契约；按领域在 `api/<feature>.go` 接入现有路由/鉴权；调度进 `engine`，事务进 `store`，测试放同包 `*_test.go`。不在前端补偿服务端原子性。
2. **新增 Pi 工具**：在 `resources/extensions/control.ts` 做薄转发，Go 执行端复用能力授权和 Run scope。工具说明受字符预算限制；不要另加运行时。改完 `control*.ts` 后运行 `node scripts/build-control-extension.cjs`，重新生成实际发布的 `control.cjs`（`npm run check` 和打包脚本会拦下过期文件）。本地与 SSH 的 Pi 均运行在本机，共用这份 `control.ts`（旧远端 Pi 扩展已删除）。
3. **新增网页功能**：沿用独立 `web/<feature>.js` 模块和显式依赖。新脚本加到 `web/index.html`，构造器提供方先于 `app.js`。VM 夹具使用该功能时也须加载真实模块，避免 stub 掩盖接入遗漏。
4. **新增 Electron 能力**：新建窄模块，由 `main.cjs` 装配；IPC 限可信主 frame，并同步 `desktop/package.cjs` 白名单。第三方 vendor 保留源码/许可证，不手改机械生成代码。
5. **新增 Android 任务操作**：优先扩展 `TaskCommands` 并补请求契约测试；连接/认证留在 `ApiClient`/现有安全模块。Activity 只处理用户意图，不散落业务端点。
6. **新增可回放状态**：复用 Go 持久事件和现有投影，按 task/Run/call 标识关联；不要增加另一份聊天历史或后台事件驱动的页面导航。

## 三条热路径

- **Run 启动**：每个 Run 都新起一个 Pi 进程，扩展放在全新的私有目录。Pi 每次都会编译 TypeScript 扩展，缓存按路径存，所以永远不命中。因此 Pi 只加载几行的 `control-entry.ts`，主体 `control.cjs` 预先生成、不再编译。Pi 自己的包只能在它编译过的文件里 `import()`，由入口传入。
- **流式渲染**：正文每帧都会变，单帧开销不能随回复变长。`web/markdown-dom.js` 复用源文本没变的 Markdown 块，只构建变化的部分；含引用式链接定义时整条重建。样式上不要在消息区的祖先元素上用 `:has()`，也不要写左侧只有标签名的相邻选择器（如 `span + span`），两者都会让浏览器每帧重算整段正文（`streaming-style-cost` 检查）。
- **打开页面**：`internal/api/static_assets.go` 对内嵌前端文件做 gzip 并带 ETag，浏览器可保留文件、每次只确认是否过期（未变返回 304），Chromium 也能复用已编译的脚本。登录检查在它之前；API 响应仍是 `no-store`。

PR 与检查状态由 `internal/ghpr` 调用用户本机的 `gh` 读取：只在点击时执行，只读，不轮询、不落库；BotsTeam 的令牌和 Git 环境变量不会传给它。会话对应哪个 PR 由 `store.ChatPullRequest` 判断：先看本会话 Bot 用 `gh pr create` 建的，再看本会话转成的分支，最后看目录当前分支。

Run 自身不访问外网：Pi 以 `PI_OFFLINE=1` 启动，不查询 `pi.dev`，只连所选模型。macOS 上有任务在执行时，`internal/keepawake` 用系统自带的 `caffeinate` 阻止空闲睡眠；等待用户、等待下一次 Loop 时不阻止，合盖和手动睡眠不受影响。`BOTSTEAM_KEEP_AWAKE=0` 可关闭。

## 接入检查

- `npm run check`：工具预算、安全 DOM、桌面白名单、前端入口脚本存在/语法/重复/构造器加载顺序、图标名已定义（未定义的名字会静默回落成机器人图标）、`control.cjs` 未过期、流式样式开销及 `exec.CommandContext` 棘轮；手机读取的 JSON 字段后端必须仍在写（`phone-json-keys`）。不限制文件行数和工具目录字符数，只有 `web/app.js` 和 `MainActivity.java` 两个超大文件只减不增：新功能放进自己的模块，确需增长时用 `--update` 改基线并说明原因。入口规则不是完整 JS 依赖分析，真实页面验收仍必要。
- `npm run check` 中的 `css-color-literals`：`scripts/checks.cjs` 按文件和规范化颜色值对照 `scripts/checks-baseline.json`，禁止新增裸色或增加次数。组件引用主题变量；仅 `web/style.css` 指定主题根下的自定义属性声明豁免。
- `npm run test:node`：运行 `scripts/` 和 `desktop/` 的 Node 回归，预加载 `scripts/test-network-guard.cjs`，仅允许回环网络和受限本机 IPC；违规即使被捕获也会使测试失败。这是防误联网检查，不是系统防火墙。单测同样预加载，例如 `node --test --require ./scripts/test-network-guard.cjs scripts/file-editor.test.cjs`。
- `BOTSTEAM_PI_PATH="$PWD/resources/pi-engine/pi" go test -count=1 -race ./...`、`go vet ./...`；开发时先选最小相关模块，集成负责人再集中做发布检查。
- `./scripts/mac-check.sh [--full]`：在真实 Mac 上检查当前代码（内置 Pi 能否运行、后端能否启动、防睡眠是否生效等），只用临时数据，不碰已安装的 App 和数据库。
- `npm run desktop:test`：隔离 Electron/Chromium 宿主验证，不使用正式数据库或付费模型。
- Android：在 `android/` 使用现有 Gradle 单测/编译入口；instrumentation 编译成功不代表模拟器用例已执行。

网页通过 `main.go` 的 `go:embed web/*` 编入后端。修改 JS 后必须重编后端，不能仅替换 Electron 文件并声称交付生效。构建、签名、Windows 原生与实际发布分别验收，见 README 和 `docs/design/windows-support.md`。

## 设计契约（未上线）

- [自托管端到端加密中继](design/encrypted-relay.md)：R0 评审稿，待 Noise 实现等依赖准入决策，尚未进入跨端实现。
- [更新后一次性恢复导航](design/update-resume.md)：预留契约，待自动更新器、安装结果和重启路径接线；只恢复导航，不自动续跑任务或重放操作。

## 保留的后续结构债

- 本地 Run 准备已提取为 `local_run.go` 的 `runPreparer`，有独立测试；但 Engine 与 `api.Server` 仍互相依赖，靠两个 atomic 指针后置装配，远端准备仍属于 `api.Server`。
- `web/app.js` 有不少回归用例直接匹配源码文本或按函数名切片执行。提取模块前先把相关用例改成行为测试，否则代码和安全网会同时变动。
- `app.js` 仍含聊天编排和时间线渲染（权限审批卡片已移到 `web/approvals.js`）；`MainActivity` 仍含连接/流/导航（聊天记录搜索已移到 `HistorySearch.java`，新面板照它的 `Host` 接口写法）。后续按真实功能边界逐步提取，不以一次清空入口或零大文件为目标。
- 时间线卡片（`createChatCard`）里仍构建一套始终隐藏的「执行详情」区域（上下文仪表、打断/继续/改派按钮）：主对话已是纯发言视图，这些操作实际由工作台成员详情与成员栏提供。它被大量回归用例引用，发布后再连同用例一起收敛。
- `style.css` 是按迭代叠加的单文件（约 1640 行），同一选择器在多处被后续规则覆盖；本轮只做定点修复。后续按区域拆分并合并重复断点，需配合真实页面截图回归。
