# 基础功能对照：PI Desktop / DeepSeek Harness

## 本轮对照范围

固定公开源码，不凭产品名猜功能：

- PI Desktop `078bc3061953a6f50eef0b4151e80207313c5e97`，LGPL-3.0，https://github.com/vastsa/PI-Desktop 。
- DeepSeek Harness `fcc0ad462172522aaf5c93a7b2e01f6b9f0b0159`，MIT，https://github.com/deepseek-ai/deepseek-harness 。

只借交互机制，以下代码在现有 vanilla JS 中独立实现，不复制参考组件、不换 Pi 引擎、不引入 Cordis 或第二调度器。不是完整产品能力认证。

## 本轮已补

### 已发送输入召回

参考 PI 的 `apps/desktop/src/lib/composer-input-history.ts`（会话分桶、只记已接受输入、损坏存储不影响发送）。

- 输入框为空时 ↑ 取上一条；Alt+↑ / Alt+↓ 浏览，回到末尾恢复进入浏览前的草稿。普通方向键不抢非空草稿编辑；输入法、选择文本与系统组合键保留。
- 同草稿 scope 隔离项目、Bot、会话。成功响应写发送时的冻结 scope，不按响应到达时的当前视图；失败不入历史，浏览不发送、不创建任务。
- 本地 localStorage 最多 20 个 scope，每个 50 条，单条最多 16384 字符，总序列化预算 128 Ki 字符；相邻相同输入去重。长输入仍可正常发送，只不记快捷历史。
- 输入历史和草稿一样是本地明文，不是秘密保险库；删除项目／会话时同步移除对应历史。不是额外的模型上下文，不注入请求。
- 参考 Harness `apps/web/tests/draft-initialization.e2e.ts` 的草稿／编辑行为保护边界，不为新增快捷键替换编辑器。

### 代码块复制

参考 Harness `packages/client/ui-primitives/src/markdown/CodeBlock.tsx`、`CodeToolbar.tsx` 和 `tests/code-block.client.spec.tsx`：独立复制入口，只复制源代码，不带按钮／语言／下载文字，等待真实剪贴板成功才显示已复制，失败就地重试。

- 标准 lexer 与无 lexer 回退共用入口；代码保持 literal text，不执行 HTML；原下载按钮保持。
- 本轮没有照搬语法高亮、行号、编辑器框架，避免把轻量回复渲染变成第二 IDE。

## 已有，不重复建设

| 能力 | BotsTeam 已有路径 / 机制 |
| --- | --- |
| 草稿与视图恢复 | `web/chat-state.js`、`web/app.js`，按 scope 草稿、有界保存、迟到视图保护 |
| 停止、排队追问、审批／提问 | 既有 Go 调度、Run fencing、输入栏卡片；不另建客户端权威队列 |
| 长任务／重试／恢复 | Pi 原生有界 provider 重试，Go 管进程与清理，远端未知态不伪造成功 |
| 工具结果、回合改动、成员详情 | 持久事件 Projection、按需详情、真实文件与退出码，非模型自报测试提升为验证 |
| Skills / Memory / MCP / Plugins | 已分别审计，不引入 Harness 的全部插件架构替换现有安全边界 |
| Browser / Preview / 远端端口 | 有显式入口和 scope，后台事件不导航用户正在操作的页面 |

## 明确仍缺的基础能力（未宣称完成）

后续状态：跨会话内容搜索已在 [实用功能对照](useful-feature-comparison.md) 对应迭代实现；以下第 2 项保留当时缺口背景，不再代表当前未完成状态。聊天输入附件仍未实现。

1. **聊天图片／文件附件**：PI 有 `features/chat/composer/hooks/useComposerAttachments.ts`、`image-attachments.ts`、`directory-attachments.ts`。BotsTeam 当前文本任务创建链未提供完整上传／附件快照协议；生图、输出图片下载、文件路径链接不等于输入附件。优先级高，需要冻结附件所有权、大小／类型限制、私有存储、模型多模态协议、SSH／无目录兼容，再做 UI；不能仅往提示词拼本机路径。
2. **跨会话正文搜索**：PI 有 `components/SearchDialog.tsx`、`hooks/use-session-search.ts`、`lib/session-search.ts`。BotsTeam 当前侧栏仅搜索项目／成员，不是持久化会话内容搜索。应复用 SQLite 的现有真实消息／事件，给有界分页结果和原会话定位；不额外复制一份聊天数据库。

上述是本轮源码核对到的具体缺口，不表示其他功能全部齐全。后续推荐先做输入附件，再做跨会话搜索；不以更换引擎或插件框架作为前置。

## 验证与发布边界

定向命令：`node --test scripts/chat-state-regression.test.cjs scripts/workbench-regression.test.cjs scripts/download-regression.test.cjs scripts/messages-regression.test.cjs scripts/conversations-regression.test.cjs scripts/web-regression.test.cjs`；`node scripts/checks.cjs`；JS 语法及 `git diff --check`。

本轮只改本地源码；没有提交、推送、打包替换、操作正式数据库、调用真实模型或连接 VPS。真实 Electron 的隔离页面键盘／剪贴板冒烟与完整正式 App 验收分开记录。

结果：172 项定向 Node 回归全部通过，机械检查、3 份 JS 语法及 diff 空白检查通过。真实 Electron 隔离 HTML 使用原生键盘事件验证 ↑ 召回／Alt+↓ 返回草稿，真实 clipboard 内容与 Unicode／HTML 字面量源码一致；320px 代码区域按钮可见且不越界、无脚本节点。夹具最初有多行字符串转义错误，修正后通过；临时窗口已退出。未截图或宣称完整 App UI／多主题验收。

## 交付就绪对照（第二轮）

对照 PI-Desktop 安装包内置界面文案（menu / nav / chat / session / onboarding）逐项核对，并在隔离后端 + 假 OpenAI 流式上游 + 无头 Chrome（CDP，不发系统输入）实测。

### 实测通过（未改代码）

发送与流式渲染（Markdown 表格、代码块复制、列表、本轮用量）；运行中追加为「已排队 · 尚未送达」；停止后标「已停止 · 未完成」、未送达追加可「恢复到草稿」；刷新后历史保留；重命名／归档／删除会话；失败任务「继续 / 调整改派」；斜杠命令；跨会话搜索；附件；全项目通知。

### 本轮补齐

| 缺口 | 处理 |
| --- | --- |
| 无快捷键与菜单（仅 `⌘⇧F`） | `web/app-commands.js`：`⌘N/⌘O/⌘,/⌘K/⌘B/⌘J/⌘.`，与 PI-Desktop 默认绑定一致；只按已有按钮，模态框打开时仅保留停止。桌面菜单新增「文件／显示」，`registerAccelerator:false` + 页面已处理时 400ms 去重，避免 macOS 菜单再触发一次 |
| 首次无模型：发送后只得到英文 “Execution failed before a final result” | `web/model-gate.js`：目标 Bot 解析不到模型时输入框上方显示「添加模型服务」卡片，发送被拦截、草稿保留、按钮直达「添加服务商」；`onProviders` 重新拉取成员，添加服务商后卡片即时消失。引擎 `ErrModelNotConfigured` 给出明确摘要 |
| 删除服务商后：失败显示「Pi 进程意外退出」，且该会话之后每条消息都失败 | Pi 退出时只匹配其两条固定 CLI 错误签名，归类为 `model_unavailable`（不回显 stderr）；主会话交接跳过从未确认启动（无 `effective_model` 且未结算）的 Run，真实历史仍由会话 marker 校验保护。`bundled_missing_model_test.go` 用真实 Pi 覆盖：删除→明确失败→恢复→同会话带上下文继续；去掉修复时该测试失败 |
| 通知按钮切换语言后最多 5 秒仍是旧语言 | `localize.js` 广播 `botsteam-language`，通知模块即时重绘 |
| 引擎固定英文摘要在中文界面原样显示 | `messages.js` 仅按完整句精确匹配本地化，不改写模型回复 |

### 仍缺（未宣称完成）

- 当前会话导出 Markdown、表格复制为 Markdown／导出 CSV、Mermaid 渲染、`@文件` 引用、编辑已发送消息／分叉、会话置顶。原生选择 + `⌘C`、单条回复复制、↑ 召回可部分替代。
- 应用内检查更新；macOS 公证（当前为本机自签名 + ad-hoc DMG，换机安装会触发 Gatekeeper 提示）。
- 设置里保存角色会把 API 解析出的默认模型写成显式选择（既有行为）；之后删除该服务商时依靠上面的 `model_unavailable` 提示引导改选。

## 上线前基础场景（第三轮）

隔离后端 + 假 OpenAI 兼容上游 + 无头 Chrome（CDP）+ 用户级 sshd（127.0.0.1，独立 host key 与远端 HOME），按真实 UI 操作走 Provider / Role / Remote SSH / Loop；对照 PI-Desktop 最新源码（Provider 端点归一、SSH bootstrap `uname` 探测）。

| 问题 | 处理 |
| --- | --- |
| 无目录单聊里未单独设模型的 Bot：侧栏/设置显示跟随 Leader，实际运行却用按字母序第一个模型 | `ResolveEmployeeModel`：项目没有 Leader（无目录单聊）时跟随团队 Leader `bot_leader` |
| 新服务商自动发现的 `gpt-4.1-mini` 等非推理模型被存成 `reasoning:true`，请求带 `reasoning_effort`（官方 API 会 400） | `/api/providers/test` 仅当 models.dev 所有匹配来源都发布为非推理时设 `reasoning:false`；已保存的值不改 |
| 裸域名 / `localhost:端口` 不补协议；Gemini 完整接口 URL 不去 `/models/...` | `detectEndpoint` 补 `https://`（回环为 `http://`），Gemini 去掉操作路径 |
| SSH 选错系统/架构（默认 Linux x64）只显示 “Failed · EOF” | 认证后、安装前执行 `uname -s; uname -m`；不一致给出 `remote_platform_mismatch` 与「改为探测到的平台并编辑」按钮，不自动改已保存配置；探测失败或输出不可信时保持原流程 |
| Loop 最后一行写成 `**LOOP_STATUS: COMPLETE**` 等 Markdown 形式即被判无效并暂停 | 仍要求独立最后一行、不能带正文前缀，但容忍 `*`/`` ` ``/`_` 包裹、末尾句号、大小写与冒号空格 |
| Loop 弹窗英文显示 “Project：botsteam (当前工作区)” | 与侧栏共用 `projectDisplayName`，英文用半角冒号 |

实测通过：Provider 添加/自动发现/推荐/保存/401·不通·404 提示；Role 改模型、新建、删除；SSH 指纹确认→安装批准→Ready→远端 read/授权后 bash→sshd 重启后发消息自动重连；Loop 按次数（暂停后恢复跑完）、按间隔到结束时间自动完成、手动停止、侧栏 Loop 组。

观察（未改）：新建 Bot 与「Match team lead」都把 Leader 当前模型显式写入，之后改 Leader 模型不会跟随；预置成员留空才跟随。
