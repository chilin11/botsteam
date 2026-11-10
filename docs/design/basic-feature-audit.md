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

1. **聊天图片／文件附件**：PI 有 `features/chat/composer/hooks/useComposerAttachments.ts`、`image-attachments.ts`、`directory-attachments.ts`。BotsTeam 当前文本任务创建链未提供完整上传／附件快照协议；生图、输出图片下载、文件路径链接不等于输入附件。优先级高，需要冻结附件所有权、大小／类型限制、私有存储、模型多模态协议、SSH／无目录兼容，再做 UI；不能仅往提示词拼本机路径。
2. **跨会话正文搜索**：PI 有 `components/SearchDialog.tsx`、`hooks/use-session-search.ts`、`lib/session-search.ts`。BotsTeam 当前侧栏仅搜索项目／成员，不是持久化会话内容搜索。应复用 SQLite 的现有真实消息／事件，给有界分页结果和原会话定位；不额外复制一份聊天数据库。

上述是本轮源码核对到的具体缺口，不表示其他功能全部齐全。后续推荐先做输入附件，再做跨会话搜索；不以更换引擎或插件框架作为前置。

## 验证与发布边界

定向命令：`node --test scripts/chat-state-regression.test.cjs scripts/workbench-regression.test.cjs scripts/download-regression.test.cjs scripts/messages-regression.test.cjs scripts/conversations-regression.test.cjs scripts/web-regression.test.cjs`；`node scripts/checks.cjs`；JS 语法及 `git diff --check`。

本轮只改本地源码；没有提交、推送、打包替换、操作正式数据库、调用真实模型或连接 VPS。真实 Electron 的隔离页面键盘／剪贴板冒烟与完整正式 App 验收分开记录。

结果：172 项定向 Node 回归全部通过，机械检查、3 份 JS 语法及 diff 空白检查通过。真实 Electron 隔离 HTML 使用原生键盘事件验证 ↑ 召回／Alt+↓ 返回草稿，真实 clipboard 内容与 Unicode／HTML 字面量源码一致；320px 代码区域按钮可见且不越界、无脚本节点。夹具最初有多行字符串转义错误，修正后通过；临时窗口已退出。未截图或宣称完整 App UI／多主题验收。
