# 聊天附件与统一通知

## 聊天图片／文件附件

桌面/Web 输入框的回形针按钮支持选择文件，也可向输入区拖放文件或粘贴图片。每条新消息最多 4 个附件，每个原文件最多 8 MiB。

- **图片**：PNG、JPEG（完整解码校验）、静态 WebP；单边 ≤ 8192、≤ 1600 万像素，每轮图片合计 ≤ 4 MiB。不做重编码，超出直接拒绝；GIF 暂不支持。
- **文本**：`.txt/.md/.csv/.tsv/.json/.yaml/.yml/.log/.xml`，须为 UTF-8，单个 ≤ 128 KiB。源码文件建议直接让 Bot 读取工作区，而非作为附件。
- **Office**：DOCX/XLSX/PPTX 提取文字（XLSX 含隐藏表，最多 64 张），提取结果 > 128 KiB 时拒绝，不截断。
- 每个项目最多 32 个未发送草稿附件，不自动过期，需用户移除。

- 图片通过 Pi 原生 `prompt.images`（`type/data/mimeType`）发送，不把图片文件名或本机路径冒充视觉输入。
- UTF-8 文本及 DOCX/XLSX/PPTX 提取结果作为本轮用户数据发送，不进入固定 system prompt。Office 复用项目已有有界 OOXML 读取器；文字提取不等于保留原版式、图片、图表或执行宏。
- 不支持的 PDF、GIF、旧 Office 二进制、压缩包、可执行文件等在上传时明确拒绝，不以“已上传”冒充模型可读。
- 发送图片前检查当前模型：Pi 设置 `images.blockImages` 或模型 `input` 不含 `image` 时任务明确失败，不以占位文字代替。
- 附件只在任务首次 prompt 发送一次；Leader 恢复、Loop 后续轮次不重复；Pi 会话丢失后的重跑会重新发送。委派成员不会自动收到附件。
- 支持附件-only 消息，界面补充“请查看附件”。任务运行中暂不接受附件 Steer：文字和附件保留在草稿，等待本轮结束后发送；不能只发文字却悄悄丢掉附件。
- 草稿按项目、会话和所选 Bot 隔离。上传期间不可移除在途文件；失败不自动重发，用户可以移除后重新选择。只有任务创建成功回执才移除对应草稿。
- 草稿附件列表仅在当前页面内存保留，不写 localStorage；刷新会丢失未发列表。已发附件由任务元数据恢复，可预览图片和下载原文件。普通文件下载不内联渲染 HTML/脚本。

### 数据与接口

- `POST /api/attachments?project_id=&conversation_id=&channel=&employee_id=&name=`：经既有 UI 认证与 CSRF，单文件原始 body，`Content-Type: application/octet-stream`。
- 上传返回 `{id,name,mime_type,size,kind}`；`POST /api/tasks` 的 `attachment_ids` 引用这些 ID。任务创建事务校验归属并绑定附件，避免先启动 Pi 再补绑定的竞态。
- `GET /api/attachments/{id}?project_id=`：安全图片预览；`download=1` 下载原文件。
- `DELETE /api/attachments/{id}?project_id=&conversation_id=&channel=&employee_id=`：仅移除未发送且归属匹配的草稿；不能删除任务已绑定附件。
- 原文件保存在应用私有目录，随机 ID，不使用用户文件名构造路径，不写入工程目录。SQLite 保持归属元数据，事件不保存图片 base64 或文件正文。
- SSH 工作区仍由本机 Pi 发送附件，不上传到 SSH 工程、不把本机私有路径交给远端文件工具；无目录聊天也不因此获得文件/Shell 权限。
- 模型输入仍可能写进 Pi 私有会话 JSONL，并发送至所选 Provider；附件不是只在本机浏览，发送前应检查敏感内容。

## 统一通知（收件箱 · 待处理 · 系统通知）

电脑上的 Go 后端是唯一事实来源：任务结果日志 + 当前待处理快照 + 跨端已读。桌面 App、浏览器和已配对的手机都读同一个接口，不引入推送中继、FCM 或 APNs。

### 分级

| 级别 | 内容 | 应用内 | 系统通知默认 |
|---|---|---|---|
| L1 需要你处理 | 需要你授权、需要你回答、需要凭据、Loop 等待处理 | 收件箱顶部醒目卡片 + 未读数 | 开 |
| L2 任务结果 | 失败、已中断 | 收件箱 + 未读数 | 开 |
| L2 任务结果 | 已完成 | 收件箱 + 未读数 | **关**（设置中可开） |
| L2/L3 本机下载 | 下载完成 / 下载失败（手机：已保存到手机） | 发起设备的应用内提示，不进收件箱、不跨端 | 仅窗口/App 不在前台时 |
| L4 即时反馈 | 保存、复制、发送回执等 | 仅应用内 | 永不 |

“已完成”只表示任务结算，不等于验收通过。子任务、用户主动取消、重复终态不产生结果条目。

### 后端接口（`internal/api/notifications.go`）

- `GET /api/notifications[?cursor=<epoch:seq>]`：全项目，返回 `version/server_id/cursor/retained_from/more/reset/gap/items/read_ids/ignored_ids/pending/presence`。游标是十进制字符串，客户端不用 JS `Number` 比较。无游标、异代或超前游标 → `reset=true` 只建基线；过旧游标 → `gap=true`，追赶不逐条补弹。服务端保留最近 1000 条结果，每页 50 条。
- `pending` 是四个来源都成功取得后的**完整快照**；临时失败返回 `503`，客户端保留原卡片，不当成空列表。条目从成功快照中消失即撤卡、减数、关闭对应系统通知。
- `POST /api/notifications/receipt`：单条 `{server_id,id,state:"read"|"ignored"}`（L1 只能 `read`）；全部已读 `{server_id,through_cursor,action_ids?,state:"read"}` 只标记用户看到的截点与列明的 L1，不清掉并发新条目。`409/410` 先刷新，不用新截点自动重试旧的“全部已读”。“已读”不等于已处理：已读的 L1 仍显示在待处理区（“已读 · 仍待处理”）。
- `POST /api/notifications/presence`：每个窗口一个随机 `client_id`，进入/切换会话、焦点变化立即上报，前台每 10 秒续约，离开前台报 `foreground:false`；服务端 30 秒过期。只有本机认证分支可贡献 `desktop_active`，远程设备只能贡献 `viewing`。
- 旧 `GET /api/task-notifications` 保持原响应，供旧客户端使用。

### 桌面与 Web（`web/notification-sync.js`、`web/notifications.js`）

- 侧栏「通知」：未读数徽标（有未读 L1 时为醒目色），收件箱分“需要你处理”与“任务结果”两区；支持单条已读、移除（仅 L2）、全部已读；读取中、读取失败可重试、离线显示上次内容、认证失效、缺口提示均有明确状态。
- 缓存按 `server_id` 存在 IndexedDB，同源标签共享；写入在单个事务内比对旧游标，迟到响应不会让游标倒退，也不会在两个标签重复投递。同一数据库换地址（LAN/HTTPS）沿用缓存游标，不重建基线丢未读。
- 每页先合并、写库成功，**之后**才决定系统投递；`(server_id,id)` 第一次被看到即记为已观察，无论是否弹出、是否被抑制，之后都不重播。首次连接、`reset`、`gap` 批次永不弹；服务端只在缺口追赶的第一页标 `gap=true`，因此客户端从该页起保持静默，直到某页 `more=false`（跨轮续页也一样），追赶到的条目只以未读进入收件箱。
- 投递条件：新条目、未读、对应分类开启、桌面支持；任一设备正在查看该会话（`presence.viewing`），或本窗口聚焦且正在显示该会话时不弹，仍记入收件箱。会话按 `(project_id,conversation_id)` 匹配，只有历史单聊才退回 `(project_id,employee_id)`，两者都空不匹配。
- 点击条目：先重新拉取核实仍有效，再复用历史搜索的导航（核对任务归属、保留未保存修改保护、已归档会话先确认恢复），定位对应回合；L1 打开既有授权卡/问题卡/凭据面板/Loop 计划，**从不代为执行业务操作**。只有成功展示目标才写已读；失效的 L1 提示“此项已处理或已过期”。
- 「设置 → 通知」：系统通知总开关、需要你处理（开）、任务失败与中断（开）、任务完成（关）、下载结果（开，仅后台）。偏好只存本机 `localStorage`，不同步到其他设备；总开关只控制额外的系统通知，不关闭收件箱和已读同步。普通浏览器不请求网页通知权限，设置页说明只能使用收件箱。

### Electron（`desktop/notifications.cjs`）

- `desktop/ui-permissions.cjs` 继续拒绝网页 `Notification` 权限。preload 只向可信主 frame 暴露 `window.botsteamNotifications.{show,close,windowState,setDownloadSetting}`；对应 IPC `botsteam:notification-show/close/window/download-setting` 经 `ipc()` 每次复验 `trustedAppSender`。
- `show` 只接受 `{server_id,id,status,project_id,conversation_id,employee_id}`，状态必须是词表枚举且与 ID 前缀匹配，引用只能是不透明标识；多一个字段（如 `title/body/url/path/icon`）即拒绝。main 自建文案：**“状态” + “项目 #短码 · 会话 #短码”**（短码为引用的 SHA-256 前 4 位，会话标题可能截自首条消息，因此不上锁屏）；不含回复、问题、命令、主机账号、密码、文件名或路径。按 `(server_id,id)` 去重并保存句柄，`close` 撤下已处理条目。
- 点击系统通知：恢复并聚焦主窗口，只向可信主 frame 发 `{server_id,id}`，由渲染进程重新核实后导航。
- 窗口状态 `foreground = 可见 && 聚焦 && 未最小化 && 未锁屏`，`recent_input` 为 120 秒内有键鼠输入；变化时推送给渲染进程，用于本机抑制与 presence 心跳。
- 下载：`will-download` 在 **`done` 时**判断窗口是否在前台。前台 → 只回传应用内结果（含无跟踪 ID 的图片/附件/模板下载的通用“下载完成/下载失败”提示）；后台且“下载结果”开启 → 系统通知“下载完成 / 下载失败”，正文不含文件名或路径，点击由 main 用真实保存路径在 Finder/资源管理器中定位；取消不提示。普通浏览器的下载请求不报告为“下载完成”。

### 边界

- 轮询约每 5 秒一次（隐藏的浏览器标签放慢到 30 秒；Electron 失焦仍按 5 秒），系统休眠或节流会延迟。**App 退出后没有推送**；离线设备上已弹出的系统通知无法即时撤回，点击时会复核。
- 原生 `show()` 成功不证明操作系统实际展示（勿扰、系统通知设置仍由用户控制）。

### Android（`android/`，详见 [Android 客户端说明](../../android/README.md)）

- 同一接口与词表：App 打开且能连上电脑时轮询 `GET /api/notifications`，收件箱分“需要你处理”（L1 完整快照）与“任务结果”；单条已读、“全部已读”（只到屏幕上的游标与列出的 L1）和“从收件箱移除”经 `/api/notifications/receipt` 与桌面共享；进入/离开会话时上报 presence，前台每 10 秒续约，退到后台立即撤销。电脑端没有新接口时退回旧日志接口：只有任务结果，已读只存手机，不发系统通知。
- 权限：Android 13+ 在主界面恢复并获得焦点后主动请求一次 `POST_NOTIFICATIONS`（未配对也请求），先持久记录“已询问”再弹窗，旋转、拒绝、重启都不再弹；下载时不再申请。拒绝后收件箱与下载照常工作，「设置 → 通知」显示“系统通知已关闭”并一键跳到系统的应用通知设置。
- 持久化：每个 `server_id` 一条私有记录（任务结果、未读/忽略集、游标、L1 快照），每页一次 `commit()` 写入并检查结果；写入失败不推进游标、不发系统通知。同一台电脑换地址时沿用原游标，不用空基线覆盖未读。首次连接或重置只建基线；缺口追赶的条目进入收件箱为未读，不逐条弹出。
- 系统通知：固定渠道 `action_required`、`task_problem`、`task_completed`（默认关）、`transfers`（下载进度，沿用原 ID）、`transfer_result`；已存在的渠道不重建，用户已关闭旧下载渠道时“下载结果”开关默认关。文案只有“状态 · 项目 #短码 · 会话 #短码”；任一端正在查看的会话不弹；电脑正在使用时手机静默任务结果（可关），L1 照常提醒；每轮最多 5 条。L1 处理后或在别处已读，下一轮同步撤下对应通知。点击先重新拉取核实，校验任务归属后打开会话，成功后才写已读。
- 下载：进度通知不含文件名；结果按完成瞬间 App 是否在前台只报一处（前台应用内、后台系统通知），成功可打开或分享文件，失败可确认后重试（重新校验连接与来源、重新选择保存位置）；只有 `deleteDocument()` 确认删除时才说“已删除不完整文件”。
- 验证现状：`./gradlew testDebugUnitTest assembleDebug assembleDebugAndroidTest lintDebug` 通过（含 `NotificationModelTest`）；真机/模拟器上的首次权限弹窗、杀进程后未读恢复、前后台下载互斥与实际通知展示**尚未实机验证**。

## 验证方式与交付边界

- 前端/桌面：`node --test scripts/notifications-regression.test.cjs scripts/download-regression.test.cjs scripts/attachments.test.cjs scripts/ui-permissions.test.cjs`；`node scripts/notifications-browser.cjs` 在真实 Electron 中渲染收件箱与设置页（假后端返回契约结构）；`npm run desktop:test` 覆盖 IPC 来源拒绝与网页通知权限拒绝。
- 后端：`go test ./internal/store ./internal/api ./internal/engine -run Notification` 等通知专项测试。
- Android：`cd android && ./gradlew testDebugUnitTest assembleDebug`；设备/模拟器仪器测试尚未执行。
- 未在真实操作系统通知中心逐项人工验收（横幅、锁屏、勿扰），也未在 Windows 实机验证；附件部分的验证方式不变。
