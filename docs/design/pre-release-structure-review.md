# 发布前结构审查与有限重构

## 范围

按用户要求，由 code-reviewer 对当前混合 WIP 工作区进行一轮只读结构审查，主代理落实必要修改并集中验证。目标是职责清楚、状态有唯一所有者、后续新增能力有明确落点，不是重写整个产品或零缺陷发布保证。

Go 已有按领域划分的 `internal` 包，未发现包导入循环；Electron 已有有效的宿主能力模块。保留现有 Go/SQLite/Pi、vanilla JS、Electron 与原生 Android 技术栈、目录根和业务协议，不改正式数据或数据库 schema。

## 发现与处理

| 级别/性质 | 证据与问题 | 本轮处理 |
| --- | --- | --- |
| P1，实际缺陷 | Android `MainActivity.stopCurrent` 仍逐项同步 cancel；首项清理失败后后续排队任务可能漏停，已与 Web 原子 DirectStop 漂移 | 新建纯 Java `TaskCommands` 集中创建/停止/单任务取消请求；Direct Stop 一次发送项目/Bot/可选会话 scope，409 不重放写操作，并读取真实状态。Team/Loop 与 Direct scope 分开，详情单任务取消保留 Run fencing。 |
| 中风险，维护债 | Web 编辑器身份、版本、dirty、读取/保存代次分布在入口和导航，预览又与 Workbench 交互 | 提取 `web/file-editor.js`，私有状态独占上述不变量；导航调用 `reset/canLeave`，退出复用 `hasUnsavedChanges`，Workbench 只提供面板和预览。保存期间的界面刷新也不能解除编辑锁；已删除文件只读 Diff，禁止保存为空文件。 |
| 中低风险，维护债 | Engine 同一生命周期文件混合 Run 结算与事件解码/合批/统计刷新 | 同包提取 `run_events.go`；原方法签名、可靠订阅、阈值、payload 和关闭顺序不变。`lifecycle.go` 从本轮开始的 931 行降为 724 行，仍唯一负责清理和终态落库。 |
| 中风险，后续维护债 | 本地 Run 准备在 `main.go`，远端准备属于 `api.Server`，通过后置 Server 指针装配 | 本轮不迁移。后续先提取本地 Run 准备服务/函数，避免发布前牵动远端清理、权限与调度。不是本轮新增功能性阻塞。 |

前端 `app.js` 从本轮开始的 3298 行降为 3134 行，新编辑器 224 行；仍有角色设置/聊天编排等可继续按功能提取，不宣称入口已完全模块化。Android 同样没有迁移连接/SSE/导航全部职责。

## 防止结构再次退化

- `docs/ARCHITECTURE.md` 说明各目录职责、状态所有权，以及 API、工具、网页、Electron、Android 的新增功能接入位置。
- 现有 `scripts/checks.cjs` 新增入口规则：本地脚本路径、文件存在、语法、重复加载，以及 `new window.BotsTeam*` 构造器提供方先于 `app.js`。这是有界检查，不是完整静态依赖分析。
- 新脚本加入 `web/index.html`；使用真实入口的 Web/Loop VM 夹具同步加载模块，保留既有未保存退出桥。
- 大文件基线仅收紧：删除已低于 800 行的生命周期项，`app.js` 上限降为 3134；未放宽现有大小/工具预算/安全规则。
- 新增独立编辑器测试，覆盖 CAS 合并基线、保存期间刷新不解锁、重复写抑制、A-B-A 迟到读取、删除文件只读、迟到 Diff、绑定幂等及旧项目保存退出保护。

## 实际验证

- **Node：483/483 通过**，`node --test scripts/*.test.cjs`，含新增入口规则和 4 个独立编辑器用例，以及原有跨项目、慢读取/迟到保存、未保存退出、Workbench/Loop/停止回归。
- **Go 全仓 race 通过**：`BOTSTEAM_PI_PATH="$PWD/resources/pi-engine/pi" go test -count=1 -race ./...`；`go vet ./...`、后端构建到 session scratch 通过。复用现有事件顺序、消息边界、工具观测等测试。
- `streamEvents`、`refreshRunStats` 与 HEAD 原实现的可执行 token 比较相同（排除注释/格式）；清理/终态方法未迁移。
- **Android 34 个 JVM 测试通过**，含 9 个新任务命令契约用例；`testDebugUnitTest` 与 `compileDebugAndroidTestJavaWithJavac` 离线命令成功。Instrumentation HTTP fixture 已补 Direct/409/跨 Bot 场景并编译成功，**未启动模拟器执行该 fixture**。
- **既有真实 Electron/Chromium 宿主检查通过**：`npm run desktop:test`，包括 Browser 隔离、IPC、迁移及自有子进程退出。
- **真实完整网页 + 新构建 Go 后端**：临时项目、SQLite、App 数据、端口和隐藏 Electron 窗口；未修改页面脚本，使用真实页面按钮打开/编辑文件。HTTP 代理仅设置保存请求屏障，切语言触发 UI 刷新时仍只读；释放后真实文件内容已更新、dirty 清除，Diff 实际渲染。仅 1 次文件 POST，0 个任务创建，renderer 错误 0。临时窗口/后端/代理在结束时关闭，未触及正式 App。
- 机械检查、JS 语法、Go 格式和 `git diff --check` 通过。

## 交付边界

仅本地源码与文档，保留本轮开始时的其他未提交改动；未提交、推送、打包/签名/替换 App、修改正式数据库、调用付费 Provider 或连接真实 VPS。Windows 原生、Android 模拟器/真机、完整发布包和外部模型/VPS 不属于本轮已验证范围。剩余结构债见架构指引，不以其存在阻塞本轮完成。
