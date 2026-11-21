# 聊天附件与全项目任务通知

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

## 全项目任务完成通知

侧栏“通知”是独立于当前项目 SSE 和文件下载通知的入口。

- SQLite 终态 trigger 在同一事务中记录根任务 `completed/failed/interrupted`。子任务和用户主动取消不刷屏；终态表示任务结算，不等于项目已独立验收成功。
- `GET /api/task-notifications[?cursor=epoch:sequence]` 是全项目分页接口。首次仅建立游标，不轰炸旧历史；断线按持久游标补齐和去重。服务端最近 1000 条、每页 50 条，超出保留范围明确标记缺口。
- 页面保存最近 100 条通知、未读状态、游标和开关；关闭接收仍推进游标，不重播关闭期间通知。支持 Web Locks 的浏览器对同源标签轮询串行化。
- 应用内通知默认开启，**系统通知默认关闭**，可在通知面板显式开启。原生通知使用可信主 frame 的窄 IPC，固定隐私文案，不传任务正文、文件路径或任意 URL；失败/权限拒绝时应用内列表仍可用。
- 点击通知复用历史导航，重新核实任务归属，保留未保存文件保护与归档恢复确认，定位对应回合而非最新任务。
- 轮询通常每 5 秒一次，后台节流、休眠或断线会延迟。**不提供 App 退出后的推送**；原生 `show()` 成功也不证明操作系统实际展示。

## 验证方式与交付边界

- 前端：`node --test scripts/attachments.test.cjs scripts/task-notifications.test.cjs scripts/download-regression.test.cjs`。
- 后端：附件归属／事务／文件验证与通知游标专项测试；捆绑 Pi 配本地假 Provider 验证真实多模态 wire，不调用付费模型。
- 集成：真实 Electron + 隔离 Go/SQLite + 捆绑 Pi + loopback 假模型，检查上传、模型请求、历史回显、下载、跨项目通知、原会话定位与窄屏。
- 本次仅源码，不提交或推送、不替换已安装 App、不操作正式数据库。Android 原生客户端未新增附件选择或系统通知入口；网页窄屏验证不冒充 Android/Windows 实机验收。
