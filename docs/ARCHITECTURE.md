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

### 单次 Run 的执行（`attemptRun`）

`Engine.attempt` 创建一个 `attemptRun`，在同一个 goroutine 上按固定顺序执行：组装提示词 `attempt.go` → 宿主准备、引擎配置、启动进程、确认会话、首轮前收尾 `attempt_runtime.go` → 逐轮发送并等待 `attempt_rounds.go`。`attempt_teardown.go` 始终最后执行，是停进程、排空事件和写终态的唯一位置。新增步骤要放进这个顺序，不能另起收尾路径。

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
- `node --test scripts/*.test.cjs`：现有 UI/协议回归；编辑器独立用例在 `scripts/file-editor.test.cjs`。
- `BOTSTEAM_PI_PATH="$PWD/resources/pi-engine/pi" go test -count=1 -race ./...`、`go vet ./...`；开发时先选最小相关模块，集成负责人再集中做发布检查。
- `./scripts/mac-check.sh [--full]`：在真实 Mac 上检查当前代码（内置 Pi 能否运行、后端能否启动、防睡眠是否生效等），只用临时数据，不碰已安装的 App 和数据库。
- `npm run desktop:test`：隔离 Electron/Chromium 宿主验证，不使用正式数据库或付费模型。
- Android：在 `android/` 使用现有 Gradle 单测/编译入口；instrumentation 编译成功不代表模拟器用例已执行。

网页通过 `main.go` 的 `go:embed web/*` 编入后端。修改 JS 后必须重编后端，不能仅替换 Electron 文件并声称交付生效。构建、签名、Windows 原生与实际发布分别验收，见 README 和 `docs/design/windows-support.md`。

## 保留的后续结构债

- 本地 Run 准备已提取为 `local_run.go` 的 `runPreparer`，有独立测试；但 Engine 与 `api.Server` 仍互相依赖，靠两个 atomic 指针后置装配，远端准备仍属于 `api.Server`。
- `web/app.js` 有不少回归用例直接匹配源码文本或按函数名切片执行。提取模块前先把相关用例改成行为测试，否则代码和安全网会同时变动。
- `app.js` 仍含聊天编排和时间线渲染（权限审批卡片已移到 `web/approvals.js`）；`MainActivity` 仍含连接/流/导航（聊天记录搜索已移到 `HistorySearch.java`，新面板照它的 `Host` 接口写法）。后续按真实功能边界逐步提取，不以一次清空入口或零大文件为目标。
- 时间线卡片（`createChatCard`）里仍构建一套始终隐藏的「执行详情」区域（上下文仪表、打断/继续/改派按钮）：主对话已是纯发言视图，这些操作实际由工作台成员详情与成员栏提供。它被大量回归用例引用，发布后再连同用例一起收敛。
- `style.css` 是按迭代叠加的单文件（约 1640 行），同一选择器在多处被后续规则覆盖；本轮只做定点修复。后续按区域拆分并合并重复断点，需配合真实页面截图回归。
