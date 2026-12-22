<div align="center">

<img src="resources/packaging/AppIcon.png" width="88" height="88" alt="BotsTeam App Icon" />

# BotsTeam

**你自己的本地 AI 开发团队 — 桌面并行写代码，手机随时接着聊。**

协调员与架构、设计、前后端、测试、代码审查等专职 Bot 在你的电脑上拆任务、并行开发、带着真实交付接力；<br/>
聊天与记忆优先存储在本机，模型请求按配置发送，在 Mac 上实时掌控全局，离座也能拿起 Android 手机无缝接管。

<p>
  <a href="https://github.com/chilin11/botsteam/releases/tag/v1.0.0"><img src="https://img.shields.io/badge/Release-v1.0.0-c8a464?style=flat-square" alt="Release v1.0.0" /></a>
  <img src="https://img.shields.io/badge/macOS-Apple%20Silicon-4b6b8a?style=flat-square&logo=apple&logoColor=white" alt="macOS Apple Silicon" />
  <img src="https://img.shields.io/badge/Android-3.12%20Native-4f7d63?style=flat-square&logo=android&logoColor=white" alt="Android 3.12 Native" />
  <img src="https://img.shields.io/badge/Engine-Pi%20v1.11.0%20%C2%B7%20Codemode-6d5b8c?style=flat-square" alt="Pi v1.11.0 Codemode" />
  <img src="https://img.shields.io/badge/Local--First-Go%20%2B%20SQLite-525c6b?style=flat-square" alt="Local-First Go + SQLite" />
</p>

<p>
  <a href="#获取与下载"><strong>下载 v1.0.0</strong></a> ·
  <a href="#核心亮点">核心亮点</a> ·
  <a href="#认识你的-7-位团队成员">团队成员</a> ·
  <a href="#3-分钟快速上手">快速上手</a> ·
  <a href="#日常高效工作流">日常微操</a> ·
  <a href="#android-原生手机端">手机连接</a> ·
  <a href="#远程-ssh-linux-项目">远程 SSH</a> ·
  <a href="#架构与安全边界">架构与安全</a> ·
  <a href="#源码构建与开发">源码构建</a>
</p>

<br/>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/readme-hero-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/images/readme-hero-light.svg" />
  <img alt="BotsTeam v1.0 — 7 位专职 AI 成员并行协作拓扑" src="docs/images/readme-hero-dark.svg" width="100%" />
</picture>

</div>

---

## 获取与下载

前往 **[GitHub Releases · v1.0.0](https://github.com/chilin11/botsteam/releases/tag/v1.0.0)** 直接下载预编译成品（零 Node / npm / Chrome / Pi 前置依赖，装上即用）：

| 平台 | 推荐安装包 | 说明 |
| --- | --- | --- |
| **macOS · Apple Silicon** | `BotsTeam-1.0.0-macOS-arm64.dmg`<br/>或 `BotsTeam-1.0.0-macOS-arm64.app.zip` | 两种格式包含同一应用；内置官方 Pi、Electron/Chromium 与 Go/SQLite 后端。 |
| **Android 8.0+** | `BotsTeam-Android-3.12-native-release.apk` | `3.12-native`（code 15）纯 Java 原生正式签名版；连接电脑服务使用，手机端不跑模型。 |
| **完整性校验** | `SHA256SUMS.txt` | 所有成品均从 `v1.0.0` 提交本机编译并附带 SHA-256 校验值。 |

> [!NOTE]
> - **macOS 首次打开**：当前桌面包采用本地签名、未经 Apple 公证；若系统拦截，可右键 App 选择「打开」或在「系统设置 → 隐私与安全性」放行。
> - **Android 升级提示**：`3.12-native` 首次启用 BotsTeam 专用正式发布证书（SHA-256：`76dddd8c045056cb585951202e17df87a575e85dc74b47791b1e32b1ac03accb`），无法覆盖旧 debug APK；请先保留本地草稿，卸载旧版后再安装并重新扫码配对。
> - **当前覆盖范围**：v1.0.0 暂不提供 Windows、Intel Mac 或 Linux 桌面安装包；Windows 桌面不支持 Computer Use（源码构建入口见[源码构建与开发](#源码构建与开发)）。

---

## 核心亮点

<table>
  <tr>
    <td width="50%" valign="top">
      <h3>🧩 真团队并行协作，而非单框套壳</h3>
      协调员阅读真实项目后按需拆出 <strong>1–8 个子任务</strong>（可加 1 个独立只读审查门），入口默认共 <strong>8 个模型运行槽</strong>，其中 2 个为交互请求预留，后台成员和 Loop 最多占用 6 个；下游自动拿到上游真实交付，而不是口头复述。支持自定义角色与 <code>botsteam.team</code> 便携团队模板。
    </td>
    <td width="50%" valign="top">
      <h3>🎛️ 每个 Bot 独立选模型、推理与 Fast</h3>
      把钱花在刀刃上：跑测试用便宜工具模型，架构和审查配最强推理模型（甚至<strong>跨厂商交叉审查</strong>）。支持 OpenAI / Codex Responses 线路逐 Bot 一键开启 <strong>GPT Fast</strong>（<code>priority</code>），协调员绝不暗改你的模型配置。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <h3>📦 开箱即用 · 本地存储，按需调用模型</h3>
      随包内置官方 <strong>Pi（普通任务支持 Codemode）</strong>、Chromium 与 Go/SQLite 控制面，免装 Node/npm/Chrome/Pi。支持 API Key 与 <strong>ChatGPT / Claude / Copilot / Kimi / Grok</strong> 订阅登录，也可选用 Antigravity ACP（需单独配置 agy）。外部模型会收到发送给它的提示词、相关代码、工具结果和记忆参考。
    </td>
    <td width="50%" valign="top">
      <h3>👀 看得见、插得进、停得住</h3>
      主聊天区实时高亮任务结构图，右侧工作台直看 Diff、内置浏览器与成员完整执行流。运行中随时 <strong>Steer 补充要求</strong>，单点「■ 停止」单个 Bot 不影响队友，中断后保留已写文件一键「继续」或「改派」。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <h3>⚡ 实测热缓存续用 · 诚实透明统计</h3>
      固定系统前缀 + 按「服务商 + 模型」实测的 <strong>5–60 分钟自适应缓存窗口</strong>：缓存还热就续接，冷却自动开新会话避免全价重发旧史，另可选 Prompt 缓存保活。回合报告列出改动文件、总 Token、缓存率，以及有实测数据时的输出速度（tok/s）。
    </td>
    <td width="50%" valign="top">
      <h3>📱 桌面 + Android 原生 + 远端 Linux</h3>
      Mac 端内置隔离 Chromium 浏览器与原生 <strong>macOS Computer Use</strong>；离座用纯 Java 原生 Android App 两步扫码接着聊、批权限、连 SSH；Linux 服务器工程免装 Node/Pi，并支持 <code>localhost</code> 隧道穿透预览。
    </td>
  </tr>
</table>

### 为什么选 BotsTeam？

| 你真正关心的 | 常见单 Agent 编码工具 | BotsTeam 1.0 |
| --- | --- | --- |
| **复杂大任务** | 单个上下文从头硬扛，容易顾此失彼 | 协调员按职责拆成 DAG（1–8 步 + 可选审查门），前后端并行写码，工作区写租约防互踩 |
| **模型与成本** | 通常全局只能切一个模型 | **逐 Bot 独立选服务商、模型、推理强度与 GPT Fast**；简单活省钱、硬骨头用强模型 |
| **做到一半想改** | 往往只能整轮中止重来 | 运行中直接 **Steer 补充**；**单停某个 Bot** 不伤队友；**继续 / 改派**保留已写进度 |
| **经验是否沉淀** | 下次开新对话又从零教起 | Bot 自主记录与检索经验（CAS 纠错、跨项目默认只自动提示引用），项目知识与私有经验严格隔离 |
| **Prompt 缓存** | 依赖会话碰运气，统计不透明 | 固定前缀 + 实测热缓存窗口续用 + 可选保活；每轮显示真实总 Token 与缓存命中率 |
| **使用场景** | 必须守在电脑前 | **macOS 桌面 + Android 纯原生客户端**（扫码/HTTPS）+ **Linux SSH 远程工程** |

---

## 认识你的 7 位团队成员

默认内置 7 位职责清晰的陶瓷形象 Bot——你可以只启用其中几位，也可以新建任意专长成员，或导入/导出 `botsteam.team` 团队模板：

桌面侧栏可在「项目」和「最近」之间切换：最近会话按实际活动排序，项目聊天与 Bot 私聊都能直接打开。团队区平时只列正在运行的 Bot，搜索成员名可以发起空闲 Bot 的单聊。

| 成员 | 角色定位 | 什么时候派给它 | 模型搭配建议 |
| --- | --- | --- | --- |
| **协调** `Coordinator` | 团队入口 · 需求梳理与验收 | 明确小事直接完成；复杂任务按职责分批派工、整合最终交付 | 理解与拆解能力均衡的主力模型 |
| **架构** `Architect` | 系统怎样实现 · 技术契约 | 明确模块通信、数据持久化、并发与恢复边界，交给实现方 | 强推理模型 |
| **设计** `Designer` | 产品应该怎样用 · 体验验收 | 新 App、复杂页面或流程重设计：定义信息层级、操作和状态，维护设计规范并对照成品验收 | 擅长产品判断与视觉理解的模型 |
| **前端** `Frontend` | 把设计做成可用界面 | 按用户流程和接口契约实现页面、组件、状态与数据对接；既定样式微调不需要单独设计环节 | 编码速度与质量均衡的模型 |
| **后端** `Backend` | API · 数据库与并发业务 | 服务端逻辑、SQLite/数据库迁移、并发安全与性能调优 | 强编码与系统设计模型 |
| **测试** `Tester` | 构建测试 · 复现与端到端检查 | 独立复现问题、跑测试构建、浏览器端到端验证；**只报告不改码** | 便宜且工具调用稳定的高性价比模型 |
| **审查** `Reviewer` | 只读代码审查门 | 有安全、数据、并发或接口契约风险时在最后追加，核对 Diff 与证据 | **最强推理模型，建议与实现方不同厂商** |

- **按需启用，不强迫配满整队**：未配模型的成员默认停用，绝不偷偷借用协调员模型。想单聊时只需启用 1 位成员；团队模式至少启用协调员。
- **精细控制每名成员**：可填写**适合委派的任务**（进入协调员团队目录）、单独开关 `文件 / Shell / Browser / Computer Use / 审查 / 统筹` 工具组；同职责配置多级别成员时支持一次有界能力升级（`ESCALATION_REQUIRED:`）。详见 [按职责派工与缓存续用](docs/DELEGATION.md)。

---

## 3 分钟快速上手

### 1. 安装应用
下载 `BotsTeam-1.0.0-macOS-arm64.dmg`（或 `.app.zip`），把 **BotsTeam** 拖进「应用程序」即可运行。不需要提前安装 Node、npm、Chrome 或 Pi。

### 2. 连接模型服务，启用想用的成员
打开 **设置 → 服务商**：
- **API Key**：选择预设或自定义服务商（支持搜索），粘贴 Key 后自动拉取模型列表并预选推荐模型；也可以直接粘贴完整接口 URL，自动识别协议。
- **订阅登录**：直接用 **ChatGPT Plus/Pro、Claude Pro/Max、GitHub Copilot、Kimi Code、Grok (xAI)** 账号登录（macOS）。
- **WorkBuddy 订阅**：选择「WorkBuddy 中国版」或「WorkBuddy 国际版」→ 添加账号 → 在浏览器完成 OAuth → 刷新模型列表，勾选并保存。不需要安装或隔离 CLI，也不导入 WorkBuddy 桌面端凭据。可手动切号，或开启同区多账号轮换：每个新 Run 只从支持所选模型的账号中选一个，进行中不换号。
- 模型上下文/输出容量及视觉能力自动按内置 `models.dev` 离线快照补全，无法确认时明确标为未知。

再打开 **设置 → 模型与角色**，为要上场的成员选择服务商与模型、勾选启用并保存。

### 3. 打开本地文件夹，直接开干
1. 点击侧栏 `+` 或按 <kbd>⌘</kbd> + <kbd>O</kbd> 选择本地文件夹——**文件夹就是项目**，直接使用原目录，无需预先上传整个仓库。
2. 在输入框底栏选择发给 **团队（由协调员统筹）** 或 **某个 Bot**，旁边可即时切换模型、推理强度和权限模式。
3. 描述你想交付的结果，回车发送。

> [!TIP]
> 想先随便聊聊或头脑风暴？直接点击侧栏里的任意 Bot 即可开始**无目录单聊**；决定动手改代码时，再在输入框底栏直接挂上项目目录即可。

---

## 日常高效工作流

### ∞ Persist · 持续执行

在桌面或 Android 的输入栏点 **∞**，或直接输入 `/persistent 目标`（也支持 `/persist`、`/goal`）。例如：

> /goal 修好登录页在窄屏上的布局，保留现有交互，在 360px 和 1280px 下检查并汇报结果。

- 默认关闭，只作用于这条任务。单 Bot 和团队都可用。运行中可以 Steer 补充要求或随时停止。**全程自动，不请求任何授权**（包括终端、sudo、推送和部署），Bot 提问时会让它自行判断并在汇报里说明假设。
- Bot 依据目标和实际证据自查，有缺口就在同一任务里继续。完成是模型自报，不是独立验收。遇到无法解决的阻碍、连续两次缺失有效检查结果或达到 **12 轮** 上限会停止并标记未完成；可能比普通聊天消耗更多 Token。
- 明确要求监看变化时，Bot 可在检查间休息 10–300 秒，休息期间不发起模型请求。停止或应用重启后不会自动重跑；手动「继续」会保留 Persist 模式，重新计算轮次。
- 这是 BotsTeam 引擎的任务级实现，不是 OpenAI 原生推理参数；不改变模型或推理档位。定时、重复执行用 Loop，不与 Persist 叠加。

### 运行中随时微操

在「最近」点 **运行中 · 数量**，可以只看正在执行的会话，再点一次恢复。桌面项目下正在执行的对话不会折叠到「较早对话」里。任务结束后，点击本轮用量查看各 Bot 的 Token、缓存率与实测输出速度；没有测量值的指标不显示。

| 你想做什么 | 怎么做 |
| --- | --- |
| **中途补充要求（Steer）** | 运行中继续输入并回车，作为补充指令送达当前正在干活的 Bot |
| **只停一个 Bot** | 点击团队栏该成员旁常驻的 **■ 停止**，只中止它这一轮，队友继续跑 |
| **停止整轮对话** | 点击输入框停止按钮或按 <kbd>⌘</kbd> + <kbd>.</kbd> |
| **中断/失败后接着做** | 点 **继续（新请求）** 或 **调整 / 改派**，保留已写文件与进度，不重复派工 |
| **回答 Bot 提问** | 需要你做产品或方案抉择时，聊天区自动弹出选项卡片 |
| **精细审批权限** | 授权卡紧贴输入框，支持「允许一次 / 对项目持续授权 / 拒绝」 |

### 看清每一步，拒绝黑盒

- **主聊天时间线**：按「你的请求 → 实时任务结构图 → 各 Bot 发言」组织，运行中的节点与连线高亮；成员先用一句话报开工，长回复默认精简看结果、一键展开完整原文，主 Bot 最终答复绝不截短。
- **右侧工作台**（<kbd>⌘</kbd> + <kbd>J</kbd>）：集成**内置 Chromium 浏览器**、**代码编辑与 Diff**、**项目预览服务**（本地/SSH 一键启停）以及**成员执行详情**（思考、脱敏工具调用、命令与真实退出码、交付物）。
- **每轮收尾清单**：单聊和团队都能在「本轮改动」点文件，打开只读差异，按次查看当时记录的增删行和修改者；没有留存记录时不拿当前 Git 状态顶替。「本轮用量」显示总 Token、缓存命中率和逐 Bot 明细。
- **Context 圆环**：实时显示主会话上下文占用，一键或输入 `/compact [保留重点]` 压缩会话。

- **Pull Request 与检查**：输入框下方的 PR 按钮，通过你本机已登录的 GitHub 命令行工具 `gh` 查看本会话的 PR、审阅状态和检查结果，点击时才查询。未通过的检查可以连同日志末尾一键交回给 Bot 修复。需要先安装 `gh` 并运行 `gh auth login`；SSH 项目暂不支持。

### 记忆、技能、工作流与 Loop

- **自主经验记忆**：Bot 在干活时自主记录、召回与纠错（CAS 并发保护、保留来源与工作区依据，不打扰你审批）。用户确认的核心事实进入 `project_core`。跨项目经验按接收项目设置：默认 `ref_only` 只自动提示引用，同一 Bot 仍可主动取原文；`summary` 允许强匹配摘要，`off` 禁止跨项目召回。可在「设置 → 技能与记忆」随时检索、修正或归档。详见 [记忆机制](docs/MEMORY.md)。
- **Skills**：在设置中编写或导入技能，可限定项目或特定 Bot；对话里输入 `/技能名` 即刻调用。
- **工作流（Workflows）**：将常用的「谁做什么、谁等谁」保存为全局 DAG 流程模板，协调员遇到匹配任务时自动选用或由你点名触发。
- **Loop 自治循环**：让单个 Bot 或整套工作流按固定间隔或次数重复运行，支持完成条件、结束时间与用量上限（到达后在下一次运行前暂停并提醒；仅在 App 运行期间执行）。每次运行全程自动，不请求任何授权。

### 顺手细节与快捷键

- **多模态附件**：拖放或粘贴图片（PNG / JPEG / WebP）、纯文本与 Office 文档（DOCX / XLSX / PPTX），每条最多 4 个。
- **全局搜索 & 通知收件箱**：<kbd>⌘</kbd> + <kbd>K</kbd> 跨项目全文检索聊天记录并跳回原处；侧栏「通知」汇总所有项目的“需要你处理”（授权、回答、凭据、Loop 等待）与任务结果（已完成 / 失败 / 已中断），电脑与手机共享已读状态。桌面 App 可弹系统通知（默认：待处理与失败/中断开、完成关；锁屏只显示“状态 · 项目 · 会话”，不含正文与路径；正在查看的会话不弹），在「设置 → 通知」调整；网页版只用收件箱。详见 [统一通知](docs/design/chat-attachments-notifications.md#统一通知收件箱--待处理--系统通知)。
- **图像生成 & 外观定制**：配置默认图像模型即可让 Bot 直接生图/改图；支持深色/浅色/跟随系统、正文与代码字号独立调节、中英文界面一键切换。

**常用快捷键**（Windows/Linux 将 `⌘` 换为 `Ctrl`）：
<kbd>⌘N</kbd> 新对话 · <kbd>⌘O</kbd> 打开文件夹 · <kbd>⌘K</kbd> 搜索 · <kbd>⌘,</kbd> 设置 · <kbd>⌘B</kbd> 切换侧栏 · <kbd>⌘J</kbd> 开关工作台 · <kbd>⌘.</kbd> 停止

---

## Android 原生手机端

**BotsTeam for Android（`3.12-native`）** 采用纯 Java 平台视图编写，**零 WebView、零后台常驻耗电服务、手机不跑模型也不复制代码**——所有任务都在你的电脑上真实运行，手机端是轻量、顺滑的原生遥控工作台。

### 两步连上电脑（同一 Wi‑Fi，零配置）

1. 电脑端打开 **设置 → 远程访问**，点击 **显示配对二维码**（首次会弹出一次确认，确认后自动开启远程访问与「同一 Wi‑Fi 直连」）。
2. 手机相机扫码 → **在 BotsTeam App 中打开** → **配对并连接**（没装 App 也可直接「在此浏览器中使用」）。

之后启动自动重连，切换 Wi‑Fi/蜂窝或电脑短暂休眠恢复后自动续接；无法扫码时填电脑地址（如 `192.168.1.5:8099`，免写 `http://`）和 6 位配对码即可。

### 外出远程使用（任意 HTTPS 反代 + 一键自检）

支持任何能转发到本机 `8099` 端口的 HTTPS 入口——**cloudflared、Caddy、nginx、Tailscale Serve** 均可，只需保留原 `Host` 并携带 `X-Forwarded-Proto: https`：
- 在电脑「连接方式」填一次你的 HTTPS 域名并保存，电脑会**自动从外网发起一次探测诊断**，若 Host 被改写、缺协议头或套了 Cloudflare Access 登录页，直接精确指出哪一项。
- 配置好后，配对二维码自动带上外网地址，**手机端免输域名**；每台手机持有独立凭据（Android Keystore AES-256-GCM 加密），可随时在电脑上单独踢下线。

### 手机上完整能做的事
- 团队/单 Bot 流式对话、运行中 **Steer**、单停成员与整轮停止、提问回复与权限审批
- 切换项目权限模式（11 项能力自定义与撤销）、浏览/查看代码 Diff 并保存到手机
- 浏览并新建电脑目录、**在手机上直接打开与重连 SSH 远程 Linux 工程**（支持一次性凭据/sudo 审批）
- 后台任务看板（进度、逐 Bot Token 与缓存率）、GPT Fast 快捷开关、附件、跨项目搜索、通知、Loop/工作流查看、明暗主题与轻触反馈

> 深入指南：[Android 与远程访问配置](docs/ANDROID.md) · [HTTPS 反代要求](docs/ANDROID.md#https-反代要求通用cloudflaredcaddynginxtailscale-serve) · [Android 客户端说明与构建](android/README.md)

---

## 远程 SSH Linux 项目

代码躺在远端 Linux 服务器或开发机上？直接在 BotsTeam 打开远程工程，体验和本地项目几乎一致：

- **极简远端架构**：文件、Git、Shell 和构建全在远端执行；**Pi 或支持 SSH 的 ACP 在本机运行，由本机向配置的模型服务发起请求**，不用把模型密钥交给 SSH 主机。远端只自动安装一个与 App 版本锁定的小型 Go Helper，**无需安装 Node 或 Pi**。
- **平台与安全**：支持 Linux `amd64` / `arm64`；首次连接分别确认主机指纹与 Helper 安装；SSH 密码/口令仅加密保存在本机，永不导出。
- **一键免密 & 智能重连**：已连接的密码主机支持一键配置 App 专用 `ed25519` 免密登录；网络断开时清晰提示 `SSH not connected` 并提供 **重新连接 SSH · 继续**，仅在遇到新指纹或缺少密码时才停下询问你。
- **远端 Web 穿透预览**：远端启动的 `127.0.0.1:PORT` 开发服务经授权后自动通过 SSH `direct-tcpip` 转发到本机内置 Chromium 浏览器，**无需把端口暴露到公网或局域网**。

> 深入指南：[SSH 支持与验收范围](docs/design/remote-ssh.md) · [SSH 凭据与信任](docs/design/ssh-credentials.md)

---

## 扩展能力矩阵

| 能力 | 特性与亮点 | 安全与使用边界 |
| --- | --- | --- |
| **内置 Chromium Browser** | 真实 `WebContentsView` + CDP；Bot 可导航、读取 AX 快照、点击、填写表单、截取 JPEG 视觉验证；支持 `localhost` 开发服务与 SSH 隧道预览 | 每会话独立页面（最多 8 页 LRU），登录 Cookie 分区与 App UI 完全隔离；观察与控制分开审批 |
| **macOS Computer Use** | 原生 Objective-C 驱动（macOS 14+ 用 `ScreenCaptureKit`，Quartz Unicode 输入**不污染剪贴板**），支持多模态 Bot 观察主屏并操作原生桌面应用 | 「屏幕录制」与「辅助功能」独立检查与审批，可仅限本次运行；前台焦点变化自动中止，绝不盲目重放输入；SSH 项目不可控本机桌面 |
| **MCP 生态兼容** | 支持 **stdio** 与 **Streamable HTTP**（含 OAuth 登录）；支持从 **Claude / Cursor / VS Code / OpenCode** 粘贴 JSON 一键预览导入与去敏导出 | 导入默认全部停用，不自动运行或联网；逐工具经过项目权限审批 |
| **随包原生官方插件** | 内置 3 款免 Node/Python 原生 Go 插件：<br/>• `devkit`：高精度计算、时区/时间戳、哈希、编解码/JWT、UUID、RE2 正则<br/>• `doc-reader`：读取 `.docx / .xlsx / .pptx` 文本结构<br/>• `deps-audit`：离线锁文件盘点 + OSV 漏洞查询 | 默认停用，需手动开启；仍受项目权限审批，官方身份不绕过授权 |
| **GPT Fast & 缓存保活** | GPT 模型在 OpenAI / Codex Responses 线路支持**逐 Bot 一键开启 Fast**（`priority` 档位）；另可在「设置 → 服务商」选择 Prompt 缓存保活（关闭 / 运行中 / 运行中 + 空闲） | Fast 与缓存保活默认关闭，开启可能产生额外模型配额/费用，不承诺固定提速或命中比例 |

<details>
<summary><strong>🖥️ 首次开启 macOS Computer Use 引导（点击展开）</strong></summary>

1. 打开 **设置 → 权限 → Computer Use 系统权限**。
2. 按需分别申请 **屏幕录制**（用于截屏观察）与 **辅助功能**（用于鼠标/键盘控制），返回 App 复查状态；若系统提示需要重启应用，请重启一次。
3. 打开一个有目录的**本地项目**，选择支持图片输入的 Bot，并确认其「Computer Use」工具组已勾选启用。
4. 遇到「桌面观察 / 桌面控制」审批卡时，连续操作建议分别选择 **仅本次运行允许**；不需要永久开启「信任项目」，只看屏幕也不必批准控制权限。

</details>

> 深入指南：[插件与 MCP 兼容](docs/PLUGINS.md) · [Chromium Browser 与宿主设计](docs/BROWSER.md) · [macOS Computer Use 驱动](internal/computeruse/README.md)

---

## 架构与安全边界

<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/readme-architecture-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="docs/images/readme-architecture-light.svg" />
    <img alt="BotsTeam v1.0 本地控制面、双端协同与执行架构图" src="docs/images/readme-architecture-dark.svg" width="100%" />
  </picture>
</div>

<br/>

### 三条硬核工程原则

1. **Go 是唯一调度者**：任务队列、依赖拓扑、工作区写租约、权限审批、持久化事件与恢复全部由 Go + SQLite 负责；Pi RPC 或 Antigravity ACP 负责各自的模型与工具循环。
2. **只报告真实发生的事**：改动文件清单来自引擎实际观测到的写入，不是模型自报；Token、缓存率与模型容量无法确认时明确标为未知，绝不猜 `0`。
3. **失败绝不盲目重放**：文件写入、Shell 与桌面输入从不自动重放；模型瞬时网络错误由 Pi 原生有界重试，成员彻底失败时由协调员接手体面收尾。

自动审查门只检查已有交付、文件和证据，不执行命令、写文件、控制浏览器或桌面。Pi 本地与 SSH、ACP SSH 支持该模式。当前本地 ACP 无法保证原生工具强制只读，因此拒绝自动审查，不自动改派；普通 reviewer 的实施任务不受这项限制。

### 数据位置、网络与安全说明

- **本地数据存储**：macOS 默认存放在 `~/Library/Application Support/BotsTeam/`（若 App 旁已有历史 `botsteam.db` 则原地继续使用）。
- **历史边界**：本地存储不等于离线推理。归档或收紧跨项目策略不能撤回已发送的请求、已有聊天记录或模型上下文。
- **权限分级与撤销**：输入框底栏提供 **每次询问 / 允许项目编辑 / 信任项目** 三档预设及 **11 项能力细粒度自定义**；所有授权绑定「项目 + 实际目录 + 能力」，随时一键撤销。
- **网络访问隔离**：后端默认监听 `0.0.0.0:8099`。**仅真实本机 loopback 请求免登录**；局域网与公网访问必须显式开启远程访问并认证，且局域网明文仅接受已扫码配对的设备。若只想纯本机使用，设置环境变量 `BOTSTEAM_ADDR=127.0.0.1:8099` 即可。
- **凭据加密**：Android 端使用 Keystore AES-256-GCM 加密连接凭据；本机 SSH 密码与密钥口令加密存储且不外传；服务商 OAuth/Key 仅存 `0600` 私有文件。

> [!IMPORTANT]
> **诚实边界说明**：权限模式与工作区访问控制**不是操作系统级沙箱**——Shell 命令、原生插件和 MCP 服务仍以你的系统账号运行。请只对完全信任的代码仓库开启「信任项目」。

---

## 源码构建与开发

**技术栈**：`Go + SQLite (WAL)` 控制面 · 官方 `Pi Coding Agent v1.11.0 (RPC)` 或可选 `Antigravity (ACP)` · `Electron 43 / Chromium` 桌面宿主 + 原生 JS 前端 · `Java` 原生 Android 客户端。

### macOS 本地构建与打包

```sh
# 一次性：生成本机自签名身份，避免每次重编后钥匙串与系统授权失效
./scripts/make-signing-identity.sh

# 编译 Go 后端、原生插件、Computer Use Helper 并打包 macOS App
./scripts/build-app.sh
open BotsTeam.app

# 制作拖拽安装的 DMG
./scripts/build-dmg.sh
```

### 运行测试与检查

```sh
# 机械规范检查（工具预算、DOM 安全、脚本顺序、桌面白名单）
npm run check

# Go 全量并发竞态测试 & 静态检查（使用随包 Pi 与本地夹具，不消耗付费额度）
BOTSTEAM_PI_PATH="$PWD/resources/pi-engine/pi" go test -count=1 -race ./...
go vet ./...

# 前端回归测试 & Electron/Chromium 隔离宿主测试
node --test scripts/*.test.cjs </dev/null
npm ci && npm run desktop:test
```

### 其他平台与独立后端

- **Android 客户端**：`cd android && ./gradlew assembleDebug`（需 JDK 17 与 Android SDK 36，详见 [android/README.md](android/README.md)）。
- **Windows x64（开发中）**：原生构建入口 `scripts/build-windows.ps1`（免安装便携 ZIP，仍在原生验收中，详见 [Windows 支持](docs/design/windows-support.md)）。
- **独立运行 Go 后端**：

```sh
./BotsTeam.app/Contents/Resources/BotsTeam-backend \
  -addr 127.0.0.1:8099 -db /abs/botsteam.db -data-dir /abs/private-data
```

支持可选参数：`-pi`、`-agent-dir`、`-import-provider`、`-concurrency`、`-open`（默认不导入其他工具的 Provider 配置）。

<details>
<summary><strong>📋 手动发布构建产物规范（维护者参考）</strong></summary>

推送代码、开 PR 与打标签均不会自动触发 GitHub Actions。默认在目标平台本机测试与构建；仅当需要 GitHub 托管环境时，到 **Actions → BotsTeam Manual Build → Run workflow** 手动触发。

1. 在干净的发布提交上使用上述脚本构建并实际启动验证：macOS 上传 `.dmg`（及可选 `.app.zip`），Windows x64 上传 `build/BotsTeam-Windows-x64.zip`，Android 上传由固定正式证书签名的 `.apk`；只上传已验收的平台（macOS 本机自签名包不等同于 Apple 公证，Android debug APK 不可充当正式版）。
2. 为每个成品标明版本、平台与架构并计算 SHA-256（macOS：`shasum -a 256`；Windows：`Get-FileHash -Algorithm SHA256`）。在 **Releases → Draft a new release** 选择对应标签，附上成品、`SHA256SUMS.txt` 与更新说明后发布。
3. 成品仅放在 Release 附件中，绝不提交进源码仓库，也不上传签名密钥、数据库或用户配置。

</details>

---

## 文档索引

| 主题 | 文档 |
| --- | --- |
| 代码结构与扩展指引 | [ARCHITECTURE.md](docs/ARCHITECTURE.md) |
| 按职责派工、分级与热缓存续用 | [DELEGATION.md](docs/DELEGATION.md) |
| 自主记忆与纠错机制 | [MEMORY.md](docs/MEMORY.md) |
| 日常聊天交互细节 | [INTERACTION.md](docs/INTERACTION.md) |
| 插件与 MCP 兼容 | [PLUGINS.md](docs/PLUGINS.md) |
| Chromium Browser 与桌面宿主 | [BROWSER.md](docs/BROWSER.md) |
| Android 与远程访问 | [ANDROID.md](docs/ANDROID.md) · [手机连接设计](docs/design/mobile-connection.md) · [android/README.md](android/README.md) |
| SSH 远程工程与工作区并发 | [remote-ssh.md](docs/design/remote-ssh.md) · [ssh-credentials.md](docs/design/ssh-credentials.md) · [workspace-lanes.md](docs/design/workspace-lanes.md) |
| macOS Computer Use 原生驱动 | [internal/computeruse/README.md](internal/computeruse/README.md) |
| Loop 调度与模型重试 | [loop-scheduling.md](docs/design/loop-scheduling.md) · [model-retry.md](docs/design/model-retry.md) |
| Pi 引擎版本与升级策略 | [resources/pi-engine/BOTSTEAM.md](resources/pi-engine/BOTSTEAM.md) |
| 验收记录与已知边界 | [STATUS.md](docs/STATUS.md) |

---

<p align="center">
  <sub>
    Browser 内核复用 <a href="https://github.com/vastsa/PI-Desktop">PI-Desktop</a> 的独立 LGPLv3 模块，保留可替换源码、许可证与构建说明；<br/>
    交互设计参考了 <a href="https://github.com/vastsa/PI-Desktop">PI-Desktop</a> 与 <a href="https://github.com/deepseek-ai/deepseek-harness">DSH</a>，均在本项目中独立实现。
  </sub>
</p>
