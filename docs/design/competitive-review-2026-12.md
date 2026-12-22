# 2026-12 竞品细节对照：Skydive / Hermes 1.0.x / Pi 1.10 / PI-Desktop

调研日期 2026-12-16。只借鉴机制和交互原则，在现有 Go / vanilla JS 中独立实现，不复制参考代码（PI-Desktop 为 LGPL-3.0）。

## 依据

| 对象 | 固定来源 |
| --- | --- |
| OpenAI Skydive（2026-12-14 发布） | [Meet Skydive](https://openai.com/index/meet-skydive/)、[Help Center: Using Skydive on your Mac](https://help.openai.com/en/articles/20001745-using-skydive-on-your-mac)、[learn.chatgpt.com/docs/features/skydive.md](https://learn.chatgpt.com/docs/features/skydive.md) |
| Hermes Agent | GitHub releases `v1.0.0`（2026-12-08，Olympus）、`v1.0.3`、`v1.0.4`、`canary.20261214T070524Z-v1.0.3`、`canary.20261214T150348Z-v1.0.4`、`canary.20261215T065603Z-v1.0.4` |
| Pi | `earendil-works/pi` releases `v1.9.0`、`v1.9.1`、`v1.10.0`（2026-12-11，仍是最新版；BotsTeam 已内置） |
| PI-Desktop | `vastsa/PI-Desktop` main `935688e4c0`（2026-12-15）；release `v0.25.0-beta.4`；PR #2850 #2851 #2852 #2855 #2901 #2905 #2906 #2907 #2909 #2912 #2913 #2914 #2916 #2929 #2951 #2155，commit `c94698cfde` |

skydive.com 是另一款同名的云端 Agent 平台，提供后台运行、完成通知和跨渠道记忆。BotsTeam 已经有相近能力，本文不再展开。

## 已具备（不重复做）

假死只重载渲染进程、CDP 不开 Runtime 与空闲页释放、远程大段粘贴内联、失焦暂停动画、Computer Use 不重放不确定输入、配置 CAS、通知收件箱、私密凭据输入。

## 落地状态（2026-12-16）

| 项 | 状态 | 位置 / 证据 |
| --- | --- | --- |
| P0-1 Loop 发布类命令逐次审批 | 做过，已按产品决定撤销（2026-12-22）：Loop 与 Persist 全程自动、不请求任何授权，见 `docs/design/loop-scheduling.md`。以下为当时记录 | `internal/permissions/publish_guard.go`、`internal/engine/unattended.go`；main.go 与 SSH `remote_run.go` 写入 `Run.Unattended`。测试 `TestUnattendedPublishAlwaysAsksOnceDespiteTrustedDefault`、`TestUnattendedTaskCoversLoopRunsAndTheirMembersOnly` |
| P0-2 系统提示补回 `<model>` | 已做 | 用 Pi 1.10 实测：`--system-prompt` 加上扩展返回的 systemPrompt 会整体替换，自带的 `<model>` 段丢失。`resources/extensions/control.ts` 按 Pi 原格式补回，模型切换时才变化 |
| P1-3 用户输入优先 | 已做（部分） | 只在“长期授权”下生效（项目策略或本 Run 授权，而非对这一步的逐次批准）：1 秒内有真实 HID 输入、且晚于本 helper 上次投递时拒绝并丢弃观察帧。`helper.m userActive`、`ActOptions.YieldToUser`；`native/tests/events.m` 与 `user_guard_test.go` 覆盖。**可见光标叠加层和全局双 Esc 急停未做**：前者需要在 helper 里显示 GUI 窗口，可能影响焦点校验；后者全局注册 Esc 会吞掉其他应用的按键。两者都须先在 VM 中验收 |
| P1-4 全局唤起 | 已做 | 只提供预设快捷键（默认 ⌃⌥Space，可关闭，不使用会占用输入法的 Control+Space），唤起窗口并定位到当前会话输入框，BotsTeam 在最前时再按一次隐藏。`desktop/quick-entry.cjs`、`web/quick-entry.js`，设置位于“外观”。系统级注册只做了单元测试，未在真机上按键验证 |
| P1-5 输入框 TTFT/TPS | 不做 | 团队 HUD 和回合用量已显示各成员的输出 tok/s；真正的实时 TTFT 需要新增流事件，收益低 |
| P1-6 代码字体中文回退 | 已做 | `web/style.css --font-mono` |
| P1-7 渲染层内存 | 已做 | 原因：`messageNodes/messageRefs/taskCards` 只在切换项目时清空，同一项目内访问过的会话 DOM 一直保留。现在只保留最近 3 个会话（`retainTimeline`）。测量 `scripts/timeline-memory-browser.cjs`（8 个会话 × 40 轮，3 次结果一致）：访问 8 个会话后 DOM 节点 177,966 → 70,966，监听器 4,003 → 1,803，渲染进程工作集约 340 → 285 MiB；被淘汰的会话再次打开时完整重建 |

## P0：小改动，但涉及安全或正确性

### 1. 无人值守的 Loop 不能执行发布类命令

- **参考**：Hermes v1.0.0 “Agents nobody is watching cannot ship code”（#163453）。系统自己发起的回合，不论命令怎么写，都会拒绝 merge、release 和推送 main，默认开启。
- **现状**：`internal/permissions/defaults.go:17` 的 `trusted` 模式默认授予 `shell`。`docs/design/loop-scheduling.md:30` 写明 Loop 迭代沿用普通授权，因此在 trusted 模式下，无人值守的 Loop 可以直接 `git push`。在非测试 Go 代码里没有找到针对 push、merge 或 publish 的拦截。
- **行为**：只要 Run 来自 Loop，执行 `git push`、`gh pr merge`、`gh release`、`npm/pnpm/cargo publish`、推送 tag、force push 时，**一律弹出审批卡**，现有授权都不能覆盖。Loop 卡片沿用“需要你处理”的提示。普通聊天行为不变。
- **验收**：在 trusted 模式下，Loop 执行 `git push origin main`、`git -C repo push`、`sh -c "git push"` 都会出现审批卡，并且没有任何网络写入；拒绝后任务得到明确错误；普通会话中的同一命令仍按原授权执行。这里只用保守的文本匹配：误判时只会多一次询问，不会直接阻断。文档要写明这不是沙箱。

### 2. 系统提示里缺少当前模型身份

- **参考**：Pi v1.9.1 在系统提示中加入 `model` 段，并说明“缺少这一段时，Qwen4 35B A3B 约有一半的回合会跳过推理”；v1.10.0 又修复了切换模型后这一段没有更新的问题。
- **现状**：`resources/extensions/control.ts:160` 通过 `before_agent_start` 整体替换 systemPrompt；`internal/engine/policy.go:112` 的 `systemPrompt()` 不包含模型名。**还需要实测**：抓取一次 Pi RPC 实际发出的 system prompt，确认 Pi 自带的 model 段和 codemode 段是否被覆盖掉。
- **验收**：如果确实缺失，就在稳定前缀的固定位置加一行 `Model: <provider>/<id>`。只有 Bot 的模型配置变化时这一行才变，避免每回合都让 prompt cache 失效。本地小模型抽样 20 个回合，确认推理没有被跳过。

## P1：体验打磨

### 3. Computer Use：可见、可抢回、可急停

依据 Skydive 的官方说明和 PI #2951：

- **可见的 Agent 光标**：只在操作点显示一个约 80×80 pt 的透明光标层，鼠标事件可以穿透，不抢焦点。仅截图观察时不显示。单击显示一圈，双击两圈，右击显示半圈异色，拖拽显示轨迹。开启“减少动态效果”时只显示静态标记。
- **用户输入优先**：Skydive 会在用户移动鼠标或打字时暂停 Agent。BotsTeam 在提交 `computer_action` 前，应读取距离上一次真实 HID 事件的时间（需要和 helper 自己合成的事件区分开）。如果用户在最近约 1 秒内操作过，就不提交，并返回“用户正在操作，已暂停”，不自动重试。
- **全局急停**：1 秒内按两次 Esc，或按菜单快捷键，立即结束当前 Computer Use 调用。**停止**和**最小化**是两个不同的动作，文案上要区分清楚（Skydive：Stop 会结束任务，X 只是最小化）。
- **剩余预算可见**：显示“本轮剩余 N 次输入”。截图观察不计次数；最后一次输入完成后结束循环，不再多发起一次模型请求。
- **验收**：在 VM 中按 `internal/computeruse/README.md` 的流程手动验收；移动鼠标后，下一次操作必须被拒绝且没有事件发出；两次 Esc 后，正在等待中的动作不会再提交。

### 4. 全局快速输入（Quick Entry）

- **参考**：Skydive 用一个全局快捷键（默认 Control+Space）在任何应用里唤出，可以拖到屏幕上方两侧角落。Hermes 的 Quick Entry 则带有这些约束：在主进程外验证提交、丢弃已取消的采集、选项过期时刷新、**结果未确认的转发不能重试**。
- **行为**：用户可以自定义快捷键，首次设置时检测冲突。按下后弹出一个小输入框，默认选中最近的项目和 Bot，可以切换。草稿和主窗口共用 `chat-state` 的草稿键。按 Esc 关闭但保留草稿。发送后显示“已提交到 <会话>”，点击可以跳转。如果响应丢失，显示“状态未知，请到会话中核实”，不会自动重发。
- **验收**：在其他应用全屏时能唤出；输入法组字过程中按 Enter 不会发送；项目在弹出期间被删除时，提交会被拒绝且草稿保留。

### 5. 运行中在输入框显示 TTFT/TPS

- **参考**：PI #2816 和 #2852。首个响应到达时立即显示 TTFT；TPS 最多每秒刷新一次；没有 provider 用量时标注“估算”；回合结束后隐藏。PI #2912 还会在窗口失焦时停止刷新这类空闲提示。
- **现状**：`web/activity.js:99` 只在活动详情里显示“首个 Provider 流事件延迟（非真实 TTFT）”，`web/pipeline.js:212` 计算的 TPS 只在流水线中显示。
- **验收**：数据只属于当前会话，切换会话不会串值；窗口失焦时停止刷新，回到前台后直接显示当前值；第一个 token 到达前显示“等待首字”。

### 6. 排版：回复字体和代码字体独立设置，代码字体补上中文回退

- **参考**：PI #2850 把字体拆成界面、回复、代码三个维度；内置 JetBrains Mono，让 Windows 和 macOS 的换行一致；中文字体使用明确的 CJK 回退层。
- **现状**：`web/typography.js` 只有一个字体族，加上正文字号和代码字号。`web/style.css:38` 的 `--font-mono` **没有中文字体**，代码里的中文注释会落到系统随机选择的字体上。
- **最小改动**：在 `--font-mono` 末尾加入 `"PingFang SC", "Microsoft YaHei"`。后续可选：增加独立的回复字体设置；旧设置缺少新字段时沿用现有值，升级后显示效果不变。

### 7. 长会话渲染层内存：先测量，再决定是否收缩

- **参考**：PI #2907 在回到最新并恢复跟随后，把挂载的历史行收回到 60 条（JS 堆从 32.5 降到 15.8 MiB）；#2905 给空闲会话快照设置 16 MiB 的估算字节预算；#2906 悬停 280 ms 后才预取，最多 2 路并发、4 页、2 MiB；#2916 没有可用锚点时跳过几何读取；`c94698c` 在终态结果落盘前保留任务快照。
- **做法**：用 150 轮合成会话，在 1200×688 视口下，记录“初始 / 翻到最早 / 回到最新”三个阶段 GC 后的 JS 堆和消息区 DOM 节点数，每组跑 5 次取中位数。只有当回到最新后 DOM 节点数没有回落时，才实施收缩。收缩时要保护可见内容、焦点、选区、正在编辑的表单和交互卡片。

## P2：较大的工程项目

8. **应用内更新和预览通道**（PI #2855、Hermes 1.0）。目前 BotsTeam 还没有自动更新。确认框要说清楚三点：测试版先到、与正式版共用本地数据、数据迁移后无法退回旧版本。需要重启时，要等正在运行的任务结束后再重启（Hermes “restarts politely”）。发布前必须测试“已发布的上一版本升级到新版本，并能自动重新打开”：Hermes v1.0.3 的 Windows 更新程序装好新版后无法重新打开应用，就是这一步漏测的例子。
9. **把 Chrome 登录状态导入内置浏览器**（PI #2155、Hermes 1.0）。Cookie 只在主进程处理，渲染进程只拿到配置文件名和数量；钥匙串弹窗要显示 BotsTeam 的签名身份；清除操作需要二次确认；Agent 和插件都不能调用。涉及隐私，需要单独评审。
10. **Prompt 缓存：只在划算时保活，并显示倒计时**（Hermes `cache_ttl: auto`）。现在 `web/cache-warming.js` 只有三档开关，可以在上下文环上显示缓存过期倒计时，让用户知道离开多久后成本会上升。
11. **用量阈值提醒**（Skydive）：10–40% 提醒 20 秒后自动消失，不打断；第一次达到 50% 时暂停一次，问是否继续，继续后在额度重置前不再询问；额度重置也不会自动恢复已暂停的任务，草稿保留。适合用在 Loop 和长时间团队运行上。
12. **Esc Esc 回溯**（Hermes）：浏览之前的提示词，编辑后重新发送。必须明确是从那里**分叉出新任务**，而不是改写历史，才能和现有任务权威模型保持一致。可以直接复用单 Bot 聊天已有的“从此回复分叉”（`web/fork-reply.js`），只需补上一个键盘入口和“从提示词分叉”。
13. **磁盘快满时拒绝创建 worktree，但提供绕过方式**（Hermes canary `c757d2f3`）；空间释放后，被拒绝的恢复操作仍然可以重试（`60f02fd5`）。

## 从这些项目里看到的共同做法

- 每个优化都附带可复现的测量：固定基线和候选 commit，每组跑 5 次取中位数，并写明“只测了什么、没测什么”。BotsTeam 已有的“非真实 TTFT”这类诚实标注值得保持。
- 结果不确定就不重放（PI #2951、Hermes Quick Entry、BotsTeam computeruse），这一点三方一致，新的入口都要遵守。
- 空闲时少做事：失焦时停止计时器、模型列表在打开时才刷新而不是定时刷新（Hermes v1.0.4）、清理空闲的快照和页面。

## 2026-12-22 补充：Pi 1.11 / Claude Code / Codex / 多 Agent 桌面工具

依据：Pi [v1.11.0](https://github.com/earendil-works/pi/releases/tag/v1.11.0) 更新日志全文；Claude Code [agent view](https://code.claude.com/docs/en/agent-view.md)、[agent teams](https://code.claude.com/docs/en/agent-teams.md) 官方文档；Emdash、Orca、T3 Code、Orchestrator、Claude Squad、Vibe Kanban 的 README。Codex 0.178/0.179 只看到第三方摘要（官方页面本次打不开），未用作实现依据。

| 做法 | 来源 | BotsTeam |
| --- | --- | --- |
| 按“需要你 / 运行中 / 完成”分组，等待时通知 | agent view、Orchestrator | 已有（最近会话筛选、⌘K、通知） |
| 每任务独立 worktree、逐行批注回传 | 各家 | 已有 |
| 空闲进程自动停止 | agent view 约 1 小时后停 | 不需要：每个 Run 结束即退出 |
| 长任务期间电脑不睡眠 | 无人值守的前提 | **本轮完成**（macOS） |
| 首屏与重载开销 | T3 Code 把性能当功能 | **本轮完成**：前端文件压缩并可复用 |
| PR / CI 状态显示在会话行，失败的检查交回原 Bot | agent view、Orchestrator、Orca | **本轮完成**（桌面和网页）：输入框下方 PR 按钮，用用户已登录的 `gh`，点击时才查询，不轮询 |
| Loop 用量上限与提醒 | Codex（二手来源） | **本轮完成**：按每轮已记录的用量累计，到达后在下一次运行前暂停并提醒 |
| 会话行显示一句当前进展，不额外请求模型 | agent view 最多 15 秒更新一次 | 只有状态；可选 |

不做：几十种 Agent CLI 适配、看板、云端虚拟机、插件市场、手机模拟器。它们各自带来常驻进程或大量依赖，和保持轻量冲突。

### Orca 与 T3 Code 源码

读的是源码，不是 README：T3 Code `b023624e`、Orca `315b321d`（均为 2026-12-22）。没有运行它们的代码。

| 做法 | 来源 | BotsTeam |
| --- | --- | --- |
| 自动认出 Agent 用 `gh pr create` 建的 PR | T3 Code | 已采用 |
| 把失败检查交回时，声明检查名和日志是不可信数据，并限制数量和长度 | Orca（最多 5 项、日志末尾 150 行） | 已采用，更短：列出全部失败项，最多附 3 份日志，每份末尾 100 行、约 5 KB |
| 先重新确认检查仍未通过再发送 | BotsTeam 自己的取舍 | 已做：重跑已通过时不发送 |
| 服务端每 2 分钟查看 PR，失败时自动唤醒 Agent | T3 Code | 不做：常驻轮询，而且会在用户不知情时消耗用量 |
| 订阅额度用尽后，到重置时间自动继续 | T3 Code | 没有；最值得做的下一项，对 Loop 尤其有用 |
| 为首屏、传输量和长会话各设一个性能基准并在 CI 拦截 | T3 Code | 已有手动测量脚本；按要求不加自动 CI |
| 一键重跑失败的检查 | Orca | 不做：会写入 GitHub，在网页点一下即可 |
| 插件系统、云端虚拟机、手机模拟器、几十种 Agent、多家代码托管 | 两者 | 不做，和保持轻量冲突（Orca 仓库约 5 万个文件） |
