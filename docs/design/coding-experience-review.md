# Coding 体验与核心链路审查

## 范围与结论

按用户要求进行一轮 code-reviewer 只读审查，核对当前工作区源码：输入／草稿／会话、模型与指令、工具与权限、文件保存与预览、追问／停止／恢复、Leader 交付与历史回放。不是对整个产品的零缺陷保证，也不是对已有跨多轮 WIP 的全面重新验收。

审查发现 **3 项 P1、3 项 P2，均已在本地源码修复并完成定向验证**。没有第二轮泛审查；实现中只补核实到的集成边界。未提交、推送、打包替换、改正式数据库、调用真实模型或连接 VPS。

## 发现与修复

| 级别 | 原问题 | 修复与证据 |
| --- | --- | --- |
| P1 | UI 文件保存与 Bot 文件发布不共享锁，可能双方成功却丢修改 | `internal/api/file_locks.go` 规范路径短期锁，UI `files.go` 与 runtime `runtime_files.go` 共用，覆盖版本读取／检查／合并及发布；授权等待在锁外。真实两写入口并发测试及确定性锁屏障：持锁时两个入口均已到锁而不能发布，释放后保留异行修改或明确 409，别名规范化与锁回收检查。 |
| P1 | 单聊停止逐项等 cleanup，排队追问可能抢跑或因首错漏停 | `POST /api/direct/stop`，Go 调度锁内冻结目标、同事务持久标记全部目标，再 cancel 全部，最后等 cleanup；前端改为一次请求。覆盖无目录 Direct Bot 与项目内 Direct conversation（包括换过 Bot 的队列），拒绝混合团队／Loop scope，不停止其他会话／子任务。cleanup 成功及错误屏障下，B 均先取消且无 Run，A 仍在收尾；不强清 SSH unknown。 |
| P1 | 慢速打开 B 时继续编辑 A，B 响应直接覆盖新编辑 | 请求时留 editor snapshot；应用响应前重查新编辑并确认，拒绝时保留 A。保存中只保护正在保存的项目，不阻挡其他项目打开文件；旧保存响应仍受 project／sequence 隔离。 |
| P2 | 首次配置模型／Reasoning 自动建会话，草稿留在旧空 scope，输入框清空 | 对“为当前草稿创建会话”显式传 `adoptDraft`，选择时迁移当时最新的草稿，而非请求开始时的旧副本；普通显式新建／切换不迁移。涵盖创建请求期间继续输入。 |
| P2 | 首条消息 ACK 迟到，只查项目相同就强行选回新建会话 | 发送时冻结聊天导航代次；用户导航后不执行优先选择，包括 A-B-A。输入历史仍归 ACK 对应 scope。未导航时自动进入首会话，也迁移等待期间新输入的未发送草稿。 |
| P2 | 文件 dirty／保存中刷新或退出没有保护，桌面还会先停后端 | 网页和桌面共用 `BotsTeamHasUnsavedChanges`。`beforeunload` 加文件 dirty／保存中；`gracefulQuit.canQuit` 在隐藏窗口／停止后端前检查，取消不 teardown。Electron `will-prevent-unload` 保护刷新，确认丢弃后允许已清理的窗口退出，避免半退出。 |

## 停止接口边界

`POST /api/direct/stop`：`project_id`、`assigned_employee_id` 必填；项目内单 Bot 对话额外传 `conversation_id`。有 conversation 时停止该会话全部 Direct root（不按当前 Bot 漏掉旧 Bot 排队项）；无 conversation 时只停止同项目指定 Bot 的独立 Direct root。

成功 200：`{ok:true,task_ids:[...]}`。409 可能是 scope 拒绝（未应用）或已标记后 cleanup 不完整（带目标 IDs）；前端明确显示清理未完成并刷新真实状态，不自动重发、不解锁未知执行。服务端冻结的是接纳请求时的目标和 observed Run，不在等待清理后重新扫新任务。

## 验证

- Node 定向回归 **167/167**：web、conversation-models、conversations、quit-guard、legacy-ui-state、chat-state、workbench；保留既有跨项目保存迟到测试，并加慢文件读取／草稿迁移／迟到 ACK／dirty 与保存中离开／整体停止及 cleanup 错误回归。
- Go：`go test -race ./internal/engine ./internal/api ./internal/store -run 'Test(DirectStop|LocalFileLockBlocksRealHandlersAndReclaimsAliases|EditorRuntimeConcurrentPublication|RuntimeFileTools|Interrupt|.*FileMerge)' -count=1` 通过。实现代理此前还运行相关 Interrupt／File／Stop 定向测试与 race。
- `go vet ./internal/api ./internal/engine ./internal/store`、后端 `go build` 到 scratch、gofmt 检查、JS 语法、`node scripts/checks.cjs`、`git diff --check` 通过；未提高棘轮基线。
- **真实 Electron 隔离页面**：加载现有网页资源，仅替换启动入口以暴露当前函数，临时 HTTP 提供可控延迟，无 Pi／数据库。验证慢读取期间新编辑保留、首次模型配置保留最新草稿、迟到 ACK 后 B 会话／草稿保留；renderer 错误 0。
- **真实 Electron 关闭／刷新生命周期**：使用当前 main 中的确认、canQuit、will-prevent-unload 回调及真实 lifecycle 模块；确认框选择为测试注入，未人工点击 OS 弹窗。取消刷新／退出后未保存文件和自有测试子进程仍在；确认丢弃后才 prepare，观察到自有子进程正常退出，再完成 App 退出。隔离窗口／HTTP／子进程随夹具退出；没有操作正式 App。

## 尚未覆盖／不是完成声明

- 输入图片／文件附件、跨会话正文搜索仍是已知未实现功能，见 `basic-feature-audit.md`，不算这轮 bug 修复完成。
- 不合作的 Shell／外部编辑器不受进程内锁约束；文件锁不是 OS 文件系统事务。SSH 原有版本 CAS 保留，本轮未动态验证真实 VPS 写入／清理。
- 确定性锁测试证明两个真实处理函数遵守同一锁；未在生产代码加入“UI 读后、rename 前”的全局测试钩子。
- macOS 实测符号链接别名；Windows 缺符号链接权限时同一测试仍验证真实处理函数阻塞／回收，根别名子项需单独有权限环境验收。未重跑 Windows 原生 CI／实机。
- 未做付费 Provider、多模态协议、长期缓存、真实大任务和完整 UI 多尺寸／多主题矩阵；未承诺所有模型都遵循策略、没有其他缺陷。
