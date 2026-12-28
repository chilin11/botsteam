# Chromium Browser 与桌面宿主

## 分层

- **Electron/Chromium 替换 WKWebView 宿主**。原 `web/` 的 vanilla JavaScript 页面继续使用，不重写 React，也不让 CDP 充当前端框架。
- **Go + SQLite 是任务、调度、权限和事件的唯一权威**；Pi 独立原生 RPC 是唯一编码引擎。Electron 不运行第二套代理队列。
- Browser 使用真实 `WebContentsView` 与 Chromium CDP，AX 快照、UID 输入和截图都来自目标 guest，不是页面脚本伪造的 DOM 模拟。
- 唯一发布入口为 `desktop/main.cjs`；旧 Swift/WKWebView 启动器已删除，仅保留旧数据/界面偏好的只读迁移。后端在 `Contents/Resources/BotsTeam-backend`，Pi 在 `Contents/Resources/pi-engine/pi`。用户无需另装 Node/npm、Chrome 或 Pi。

PI-Desktop 的 Electron/CDP 架构经过源码核对。本实现不依赖其主程序。Codex 内部架构未在本项目中核实，不据此作兼容承诺。

## 页面与安全边界

- scope 由 Go 从真实项目、conversation、direct Bot/generation 或无 conversation 的实际根任务推导，模型不能自行指定 scope/project。
- 每 scope 独立页面；项目会话中的 Leader/成员共享该会话页面。不同会话不默认操作当前可见页。
- 最多保留 8 页，隐藏页面用后台窗口承载，收起面板/切会话只 detach，不主动销毁；空闲页通过 LRU 淘汰。
- Browser 的持久 Cookie 分区与 App UI 完全独立。多个工作页共享 Browser 登录分区，但不能取得 App Cookie、preload 或 IPC。
- guest 禁用 Node，启用 context isolation/sandbox；默认拒绝权限、弹窗和下载。只允许 http(s)/about:blank 导航，重定向同样检查。
- guest 的 App 服务导航及网络请求被阻断；唯独 Go 校验后生成的 `/preview/` 能力 URL 可访问项目静态预览。静态预览另有 opaque-origin CSP 沙箱，不开放 API、联网、表单或宿主权限。
- App IPC 仅允许自身来源的主 frame，只有选目录、语言与 Browser panel 三个入口。宿主令牌只在 Electron main/Go 间传递，Go 在启动子进程前从环境中消费并移除。
- Host poll/result/state 是独立认证端点，UI Cookie、普通登录令牌和 run 令牌都不能冒充宿主。
- 操作串行、有界且只投递一次；超时不重投。超时/取消不证明远程副作用从未发生，后续应先观察。
- App 默认不开放远程调试。只有显式 `BOTSTEAM_DATA_HOME` 隔离启动且设置 `BOTSTEAM_REMOTE_DEBUG_PORT` 时才启用测试调试端口。

应用权限和 guest 沙箱不是限制所有 Shell/插件的 OS 沙箱；TCC、签名和公证也各自独立。

## Bot 工具

按需通过 `skill_list` / `skill_read` 读取内置 `browser-use`（`builtin_browser_use`），不注入启动目录，不新增角色。

- `Browser`：navigate、snapshot、screenshot、click、fill、press、console、evaluate、受限 cdp，以及 back/forward/reload。
- `fill` 走浏览器真实编辑管线（全选后 `Input.insertText`，空值发 Delete），React/Vue 等受控输入能收到变更；`<select>` 按选项值或显示文字选择，日期/颜色/滑块用原型 setter，checkbox/radio 等不可填写目标直接报错而不是覆写文本。`press` 发送一个可信按键或组合键（Enter、Tab、Escape、方向键、`Control+k` 等）到当前焦点，带 `uid`+`snapshot_id` 时先聚焦该元素。
- snapshot 每行附当前值与交互状态（`value="…"`、checked、expanded/collapsed、selected、disabled、focused、required、invalid 等，值截断到 120 字），密码由 Chromium 掩码。
- `preview_service({action})`：Bot 操作项目唯一的预览服务（即 Browser 面板「预览服务」，每项目一个、随 App 保持）。`status` 返回运行状态、端口、`url` 与最近 4 KiB 输出；`start` 需 `command`+`port`，在项目根以 `PORT` 环境变量前台运行，**每次启动都单独征求一次用户批准**（`AskOnce`：项目/默认 Shell 授权不生效，卡片只提供「允许一次 / 拒绝」），已有运行中的服务返回 409 而不替换；`stop` 走普通 Shell 授权并结束整个进程组。命令含 `&`/nohup/setsid/disown 直接拒绝。仅本地项目；SSH 项目与只读任务不可用。工具结束后网页刷新预览服务面板。
- `BrowserPreview({path})`：把真实相对项目文件直接导航到当前任务所属的 Chromium guest，后台会话也有效。不是视觉验收。
- 原 `preview_file` 保留 Web 调试入口的显示请求；原生 Browser 不从后台完成/预览事件自动导航当前页，自动控制只走真实 run 的 Browser/BrowserPreview 授权路径。事件不能代替导航或截图证据。
- 本地文件先实际写入并读回，再 BrowserPreview，然后 snapshot/screenshot。已有 Dev URL 时优先导航运行服务，刷新不退回静态 index.html。
- snapshot 返回真实 AX tree 与 `snapshot_id`；click/fill（以及带 uid 的 press）必须使用该 scope 最新快照的 UID 和 snapshot_id。导航、点击、填写和脚本改变页面后重新观察。
- 观察需要 `browser_observe`；导航/控制/脚本需要 `browser_control`。旧 `browser_read` 插件授权不自动升级。无目录单聊必须先添加工作目录，不能借临时 CWD 绕过。
- AX 语义、导航成功或页面 HTML 不等于视觉检查；只有实际取得并检查截图才可报告视觉结论。
- SSH 项目：浏览器仍在本机，但 `http://localhost:端口` / `127.0.0.1:端口` 在授权后经 SSH direct-tcpip 转发到**远端同一 loopback 端口**（`internal/api/remote_forward.go`），转发失败直接报错、不退回本机服务。远端工具说明、通用策略和 `browser-use` 技能都告诉 Bot：在 SSH 主机上只监听 127.0.0.1 起服务（静态页用临时 HTTP 服务），再导航到 localhost；不要为浏览器把服务暴露到局域网。远端没有 BrowserPreview，也不能用 `file://`。
- screenshot 返回有界 JPEG；页面 AX、输入、脚本、console、HTML 和图片不保存为 SQLite 活动事件。**Pi 的私有会话历史仍可能保存工具返回及图片**，这不等于所有落盘历史都被删除。

## 旧数据与界面状态

继续使用原 dataHome、数据库、`.botsteam` 配置与 Workspace，不复制覆盖活动数据库。隔离测试显式设置 `BOTSTEAM_DATA_HOME`。

首次换壳只读迁移 App 旧来源的 WK localStorage，导入 `botsteam_` 前缀 string 项（草稿、视图、布局等）。中间导入文件位于 `Desktop/ui-state-import.json`、0600；成功后删除并记录一次性完成标记，避免以后用 WK 旧状态覆盖 Electron 新草稿。Electron 页面/窗口偏好位于 dataHome 的 `Desktop/`，与 guest 隔离。

## 完成态用量

`GET /api/tasks/{rootID}/usage` 只在根进入终态（completed / cancelled / failed / interrupted）、所有真实后代终态、所有 Run 结束且 engine job 清理完成后返回 ready 与统计，并带根 `status`。**已停止/失败的轮次同样计入**：它们真实消耗了 Token（正式库只读核对时约占全部已结算用量的 28%），此前只统计 completed 会少算。前端在回合末尾显示默认折叠的“本轮用量”，停止/失败轮次在摘要后标“已停止 / 失败”；一次模型都没调用就失败的轮次不显示用量行。

`GET /api/tasks/{rootID}/conversation-usage`（多轮）：以该根所属会话为范围（项目会话按 `conversation_id`，单聊按该 Bot 的 direct 频道），在**同一只读事务**内对每一轮套用与上面完全相同的规则，返回逐轮 `turns`（`ready/complete/tokens/status`）以及 `rounds / counted_rounds / live_rounds / unknown_rounds`、`tokens`。会话总量**只由逐轮相加**得出（`ConversationUsage.Summarize` 是唯一求和点）；进行中或仍在清理的轮次只计数不求和，结算后无任何可用快照的轮次计为 unknown 而不是 0；仍有 engine job 的轮次被围栏为 live。

显示口径（桌面与 Android 一致）：只显示**总 Token**（十进制 K/M/B，中英文相同）和**缓存率** = 缓存读 ÷（输入 + 缓存读 + 缓存写）；无输入侧 Token 时不显示缓存率，部分命中不取整成 0% 或 100%。桌面“本轮用量”只显示当前轮（如 `11.16M Tokens · 缓存 95%`），不读会话用量，也不再有“截至本轮累计 / 本会话累计”行。Android 每轮下方显示“本轮用量 X tokens · 缓存 N%”（仅本轮），点按打开后台任务并定位到该轮的各 Bot 用量；后台任务顶部保留会话累计卡（总量 + 轮数 + 缓存率 + 不完整原因）。电脑端旧版本没有会话接口（404）时 Android 退回逐轮显示，绝不在客户端自行求和。

- 每 Run 只取最后一份 `context_usage`（按 `ix_events_task` 逐 Run 取最新一条，不再对整张 events 表开窗），绝不累加过程累计快照。
- 续聊先读取会话基线并扣除旧轮用量；基线丢失/计数回退标 unknown，不冒充零。
- Run 记录显式 `usage_scope` / `usage_final`；旧版累计或无效记录不计入精确总量，未取得最终快照标 partial。
- 展开每 Bot 一行：实际模型、总 Token、缓存率；输入/输出/缓存读写精确值在悬停提示里。缺失/partial 只显示已知小计与说明。
- Token 消耗与上下文占用不同；不展示估算账单，不把缓存读当普通输入计费。

## 许可证与复现

浏览器控制模块基于 PI-Desktop `79fb39b` 的 `browser-cdp.ts`，独立适用 **LGPLv3**。BotsTeam 对隐藏窗口截图、焦点模拟、CDP 会话与截图尺寸、表单输入和无障碍树做了修改，详见 [NOTICE](../desktop/vendor/pi-browser-cdp/NOTICE)。[模块目录](../desktop/vendor/pi-browser-cdp/)保留修改后的 TypeScript 源码、转译后的 CJS、LGPLv3 和 GPLv3 全文。App 使用 `asar:false`，随包提供宿主源码、转译脚本与锁定构建清单，允许替换和调试模块。

```sh
npm ci
npm run desktop:test
BOTSTEAM_PI_PATH="$PWD/resources/pi-engine/pi" go test -count=1 -race ./...
npm run test:node
./scripts/build-app.sh
BOTSTEAM_DMG_NO_FINDER=1 ./scripts/build-dmg.sh
```

Go 的 `TestBundledBrowserUsesRealChromiumAndDoesNotPersistPageData` 使用真实捆绑 Pi 与 Electron、本地模型/HTML 夹具，覆盖 BrowserPreview → AX → fill → snapshot → click → screenshot → console/evaluate，并检查图片回到 Pi、活动事件无页面/输入秘密；不调用付费模型。

## Windows 适配边界

[Windows x64 便携包](design/windows-support.md)与 macOS 共用 Electron/Chromium、WebContentsView 和 CDP。Windows 构建按清单下载并校验完整的官方 Pi 发行包；Go 后端通过 [Windows Job Object](../internal/process/process_windows.go) 管理子进程树。浏览器控制不需要桌面输入权限，原生 Computer Use 仅支持 macOS。
