# BotsTeam

**你自己的本地 AI 开发团队。** 协调员和架构师、前后端、代码审查等 Bot 在你的电脑上拆任务、并行写代码、互相交接；你在桌面上看着他们干活，也可以拿起手机接着聊。

- 🧑‍🤝‍🧑 **团队，而不只是一个聊天框**：协调员读真实项目、出计划，按专长和难度把活派给合适的 Bot；成员并行执行、带着上游结果接力，最后由协调员统一汇报。
- 📦 **装上就能用**：App 自带官方 Pi 编码引擎（v1.6.0）、Electron/Chromium 和 Go/SQLite 后端，不需要安装 Node、npm、Chrome 或 Pi。
- 🔒 **数据和密钥留在本机**：项目、聊天、记忆都在本地 SQLite；模型 Key 不离开电脑，SSH 远端只安装一个小 helper。
- 👀 **看得见、停得住**：每个 Bot 的思考、工具调用和改动实时可见；可以单独停一个 Bot、补充指令或从中断处继续。
- 📱 **手机原生 App**：扫码配对，在手机上继续对话、审批权限、看文件和 Diff，任务仍在电脑上跑。

---

## 目录

- [为什么选 BotsTeam](#为什么选-botsteam)
- [快速开始](#快速开始)
- [日常使用](#日常使用)
- [手机连接](#手机连接)
- [远程 SSH 项目](#远程-ssh-项目)
- [扩展能力](#扩展能力)
- [安全与数据](#安全与数据)
- [构建与开发](#构建与开发)
- [文档索引](#文档索引)

---

## 为什么选 BotsTeam

| 你关心的 | 常见单 Agent 编码工具 | BotsTeam |
| --- | --- | --- |
| 大任务怎么做 | 一个模型从头做到尾 | 协调员拆成 1–8 个子任务（可加 1 个审查门），按依赖并行，下游自动拿到上游的真实交付 |
| 用什么模型 | 通常全局一个模型 | **每个 Bot 独立选模型和推理强度**：简单活给便宜模型，难活给强模型，协调员不会暗改配置 |
| 谁来做 | 同一个助手 | 预设协调员、架构师、前端开发、进阶前端、后端开发、进阶后端和代码审查；可另建成员 |
| 做到一半想改 | 只能停掉重来 | 运行中直接「补充」指令；停止单个 Bot 不影响其他人；「继续」带着已完成的工作接着做 |
| 下次还记得吗 | 每次从零开始 | Bot 自己记经验、写技能，跟着 Bot 跨项目走；项目知识与他人私有经验隔离 |
| 在哪里用 | 坐在电脑前 | 桌面 App + Android 原生客户端（扫码配对），以及 SSH 远程 Linux 项目 |
| 缓存与成本 | 视工具而定 | 固定系统前缀 + 稳定会话续用，提高 Prompt 缓存命中；每轮显示总 Token 和缓存率 |

**设计原则**

- **Go 是唯一调度者**：任务队列、工作区租约、审批、交付和恢复都由后端负责；Pi 只负责模型与工具循环，不存在两套代理互相打架。
- **只报告真实发生的事**：改动文件来自引擎实际观察到的写入，不是模型自报；用量未知就显示未知，不猜 0。
- **失败不乱重试**：写操作从不自动重放；模型瞬时错误由 Pi 原生有界重试，成员彻底失败时由协调员接手收尾。

---

## 快速开始

### 1. 安装

macOS（Apple Silicon）：打开 `BotsTeam.dmg`，把 BotsTeam 拖进「应用程序」。也可以从源码构建，见[构建与开发](#构建与开发)。

### 2. 添加模型服务，启用需要的成员

在「设置 → 服务商」连接模型服务：

- **API Key**：选择服务商（支持搜索、自定义地址），粘贴 Key 后自动拉取模型列表，并预选少量推荐模型；也可以直接粘贴完整接口 URL，自动识别协议。
- **订阅登录**：ChatGPT、Claude、GitHub Copilot、Kimi、xAI 等可直接用账号登录（macOS）。

模型容量按内置 models.dev 快照自动补全，无法确认时明确标为未知。

然后打开「设置 → 模型与角色」，为要使用的成员选择服务商和模型，启用并保存。团队模式至少需要启用协调员；只想单聊时，启用一位成员即可，不必配置整队。

### 3. 打开项目，开始工作

1. 侧栏 `+` 或 `⌘O` 选择一个本地文件夹——**文件夹就是项目**，文件留在原地，不上传、不复制。
2. 在输入框底栏选择发给 **团队（由协调员接收）** 还是 **某个 Bot**，旁边可以切换模型、推理强度和权限模式。
3. 描述你要的结果，回车发送。

想先随便聊聊？直接点侧栏里的某个 Bot，就是不绑定目录的单聊；需要动文件时再在底栏添加目录。

---

## 日常使用

### 团队模式与单 Bot

- **团队模式**：协调员先查看项目，再决定自己做还是派工。计划卡展示每个任务的负责人、依赖和选人理由；成员按依赖分阶段执行，同一阶段并行（默认最多 4 个同时运行）。较复杂或有风险的改动，协调员可以追加一次只读代码审查。
- **哪些成员能接任务**：在「设置 → 模型与角色」为成员选择服务商和模型，并启用该成员。未配置模型时默认停用，不会借用协调员或全局模型。手动停用保留模型和聊天历史；重新启用后可再接任务。
- **怎么选人**：在可用成员中，先看职责和专长，再看任务级别。例如，后端开发负责按现有接口实现功能，进阶后端处理未定的接口设计或并发问题。预设名不是权限，也不锁定可调的任务级别。见[分级派工](docs/DELEGATION.md)。
- **单 Bot**：直接和某个 Bot 一对一完成整件事，不必经过协调员；仍遵守该 Bot 的工具设置和项目授权。

### 运行中

| 操作 | 怎么做 |
| --- | --- |
| 补充要求 | 运行中继续输入并回车，作为「补充」送达当前执行中的 Bot |
| 停止一个成员 | 团队栏里该 Bot 旁常驻的「■ 停止」，只停它这一轮的工作 |
| 停止整个对话 | 输入框的停止按钮或 `⌘.` |
| 接着做 | 中断/失败的任务点「继续（新请求）」或「调整 / 改派」，保留已写文件和进度，不重复派工 |
| 回答提问 | Bot 需要你决定时会自动弹出选项卡片 |
| 审批权限 | 授权卡片紧贴输入框，可允许一次、对项目持续授权或拒绝 |

### 看清每一步

- **主聊天**：按「你的请求 → 任务结构图 → 各 Bot 发言」组织，执行中的节点和连线高亮。
- **右侧工作台**（`⌘J`）：内置 Browser、文件与代码 Diff、成员执行详情（思考、工具、命令与退出码、交付）。
- **每轮末尾**：本轮改动的文件（谁改的、增删行数）和本轮用量（总 Token + 缓存率），默认折叠。
- **Context 圆环**：显示主会话已用上下文，可一键或用 `/compact [保留重点]` 压缩。

### 权限模式

底栏权限按钮提供 **每次询问 / 允许项目编辑 / 信任项目** 三档，也可以逐项自定义；授权绑定「项目 + 实际目录 + 能力」，可随时撤销。设置里可以设全局默认模式。每个 Bot 还可以单独关闭文件、Shell、Browser、Computer Use 等工具组。

### 记忆与技能

- Bot 按需自己记录、查询和纠正经验，不需要你审批；经验跟随 Bot 跨项目，本项目优先。
- **Skills**：在设置中编写或导入 `SKILL.md`，可限定到项目或 Bot；对话中用 `/技能名` 直接调用。
- 设置 →「技能与记忆」可以检索、修正、归档所有记忆。

### Loop 与工作流

- **工作流**：保存「哪个 Bot 做什么、等谁」的流程模板，协调员可在合适的任务里选用。
- **Loop**：让单个 Bot 或一个工作流按间隔重复运行，可设次数、结束时间或完成条件；主 Bot 也能在对话中自己创建 Loop。Loop 只在 App 运行时执行。

### 其他好用的

- **附件**：拖放/粘贴图片（PNG/JPEG/WebP）、文本和 Office 文档（DOCX/XLSX/PPTX），每条最多 4 个。
- **搜索**：`⌘K` 搜索所有项目的聊天记录，点击回到原位置。
- **通知**：侧栏「通知」汇总所有项目的任务完成、失败和中断。
- **图像生成**：设置默认图像模型后，Bot 可以直接生成或编辑图片。
- **外观**：深色/浅色/跟随系统，正文和代码字号独立调节，中英文界面。

**快捷键**（Windows/Linux 用 `Ctrl`）：`⌘N` 新对话 · `⌘O` 打开文件夹 · `⌘K` 搜索 · `⌘,` 设置 · `⌘B` 侧栏 · `⌘J` 工作台 · `⌘.` 停止

---

## 手机连接

Android 原生客户端（Android 8.0+），连接电脑上正在运行的 BotsTeam；手机上不运行模型，也不复制项目。

**三步连上：**

1. 电脑打开「设置 → 远程访问」，开启 **允许手机远程访问**。
2. 选择手机怎么到达电脑：
   - **同一 Wi‑Fi 直连**——在家或办公室最省事，无需任何配置（明文 HTTP，只在可信网络使用）；
   - **HTTPS 地址**——外出使用，需要你自己的 cloudflared / Tailscale / HTTPS 反代，地址只设一次。
3. 点「生成配对二维码」，用手机相机扫码，选「在 BotsTeam App 中打开」。扫不了时在 App 里输入地址和 6 位配对码。

每台手机都有独立凭据，可在电脑上单独移除；App 加密保存连接，下次打开自动连上，切换网络或电脑短暂离线时自动重连。

**手机上能做的**：项目和会话导航、团队/单 Bot 流式对话、补充与停止、提问和权限审批、项目权限模式、附件、聊天搜索、通知、文件浏览/Diff/下载、浏览电脑文件夹添加项目、重连已有 SSH 工程、查看 Loop 与工作流。模型、服务商、Bot 配置等仍在电脑上设置。

详细说明：[Android 与远程访问](docs/ANDROID.md) · [Android 客户端构建](android/README.md)

---

## 远程 SSH 项目

代码在 Linux 服务器上？在 BotsTeam 里打开远程工程即可：

- **文件、Git、Shell、构建都在远端**；Pi、模型请求、Key、会话历史和调度都留在本机。远端只安装一个随 App 固定版本的小型 Go helper，不需要 Node 或 Pi。
- 支持 Linux amd64/arm64；首次连接时分别确认主机指纹和 helper 安装。
- 已连接的密码主机可以 **一键设置免密登录**（App 专用 ed25519 密钥）。
- 连接长期复用；断线时任务会提示「SSH not connected」并提供「重新连接 SSH · 继续」，用已保存凭据自动重连，需要你决定的情况（新指纹、缺密码）才会停下来问你。

详见 [SSH 支持与验收范围](docs/design/remote-ssh.md) · [SSH 凭据](docs/design/ssh-credentials.md)

---

## 扩展能力

| 能力 | 说明 |
| --- | --- |
| **Browser** | 内置 Chromium，Bot 可以打开、操作和截图网页；每个会话独立页面，登录分区与 App 隔离 |
| **Computer Use**（macOS） | Bot 截图并操作桌面应用；每次操作需授权，首次使用需开启屏幕录制和辅助功能权限 |
| **MCP** | 支持 stdio / Streamable HTTP 服务，可从 Claude、Cursor、VS Code、OpenCode 配置导入；默认停用，逐工具授权 |
| **官方插件** | 开发工具箱、Office 文档读取、依赖漏洞审计等，随包提供、默认停用 |
| **GPT Fast** | GPT 模型可按 Bot 一键开启 Fast 请求（可能额外计费） |
| **Prompt 缓存保活** | 可选「运行中」或「运行中 + 空闲」保活，默认关闭 |

详见 [插件与 MCP](docs/PLUGINS.md) · [Browser 与宿主设计](docs/BROWSER.md)

---

## 安全与数据

- **数据位置**：macOS 默认 `~/Library/Application Support/BotsTeam/`（若 App 旁已有 `botsteam.db` 则继续使用原位置）。
- **网络**：后端默认监听 `0.0.0.0:8099`。只有真实本机请求免登录；局域网和公网必须开启远程访问并认证，局域网明文只接受已配对设备。用 `BOTSTEAM_ADDR=127.0.0.1:8099` 可限制为仅本机。
- **凭据**：手机凭据由 Android Keystore 加密；SSH 密码/口令加密保存在本机，不导出到远端。
- **边界**：权限模式和工作区 ACL **不是 OS 沙箱**——Shell、插件和 MCP 以你的系统账号运行。只给信任的项目开启「信任项目」。

---

## 构建与开发

```sh
# 一次性：生成本机自签名身份，避免每次重建后钥匙串/系统授权失效
./scripts/make-signing-identity.sh

# 构建并运行 macOS App
./scripts/build-app.sh
open BotsTeam.app

# 制作拖拽安装的 DMG
./scripts/build-dmg.sh
```

- **Android**：`cd android && ./gradlew assembleDebug`（需要 JDK 17 与 Android SDK，见 [android/README.md](android/README.md)）。
- **Windows x64**：原生构建入口 `scripts/build-windows.ps1`，免安装 ZIP，仍在验收中，见 [Windows 支持](docs/design/windows-support.md)。
- **独立运行后端**：

  ```sh
  ./BotsTeam.app/Contents/Resources/BotsTeam-backend \
    -addr 127.0.0.1:8099 -db /abs/botsteam.db -data-dir /abs/private-data
  ```

  其他参数：`-pi`、`-agent-dir`、`-import-provider`、`-concurrency`、`-open`。默认不导入其他工具的 Provider 配置。

**测试**

```sh
BOTSTEAM_PI_PATH="$PWD/resources/pi-engine/pi" go test -count=1 -race ./...
go vet ./...
node --test scripts/*.test.cjs </dev/null
npm ci && npm run desktop:test
```

集成测试使用随包 Pi 和本地模型夹具，不消耗真实模型额度。

### 手动发布构建产物

推送代码、开 PR、打标签均不会自动运行 GitHub Actions。通常在目标平台本机测试、构建；只有需要 GitHub 托管的环境时，才到 **Actions → BotsTeam Manual Build → Run workflow** 手动运行整套任务（仍消耗 Actions 额度）。

1. 从要发布的干净提交，使用上面的脚本构建并实际启动验证。macOS 上传 `.dmg`，Windows x64 上传 `build/BotsTeam-Windows-x64.zip`，Android 上传用固定发布密钥签名的 `.apk`；只上传已验收的平台。macOS 本机自签名包不等于已公证的分发包，Android debug APK 也不当作正式版。
2. 给成品标明版本、平台和架构，计算 SHA-256（macOS：`shasum -a 256`；Windows：`Get-FileHash -Algorithm SHA256`）。在 **Releases → Draft a new release** 选择与构建提交对应的标签，附上成品、校验值和更新说明，核对后再发布。
3. 成品放在 Release 附件里，不提交进源码仓库，也不上传签名密钥、数据库或用户配置。仓库为私有时，Release 也仅对有仓库访问权限的账号可见。

**技术栈**：Go + SQLite（WAL）控制面 · 官方 Pi Coding Agent（RPC）编码引擎 · Electron/Chromium 桌面宿主 + 原生 JS 前端 · Java 原生 Android 客户端。

---

## 文档索引

| 主题 | 文档 |
| --- | --- |
| 代码结构与扩展指引 | [ARCHITECTURE](docs/ARCHITECTURE.md) |
| 分工、分级与缓存续用 | [DELEGATION](docs/DELEGATION.md) |
| 记忆机制 | [MEMORY](docs/MEMORY.md) |
| 日常交互细节 | [INTERACTION](docs/INTERACTION.md) |
| 插件与 MCP | [PLUGINS](docs/PLUGINS.md) |
| Browser 与宿主 | [BROWSER](docs/BROWSER.md) |
| Android 与远程访问 | [ANDROID](docs/ANDROID.md) · [手机连接设计](docs/design/mobile-connection.md) |
| SSH 远程工程 | [remote-ssh](docs/design/remote-ssh.md) · [工作区并发](docs/design/workspace-lanes.md) |
| Loop 调度 | [loop-scheduling](docs/design/loop-scheduling.md) |
| 模型重试 | [model-retry](docs/design/model-retry.md) |
| Pi 引擎版本与升级 | [BOTSTEAM.md](resources/pi-engine/BOTSTEAM.md) |
| 验收记录与已知边界 | [STATUS](docs/STATUS.md) |

Browser 内核复用 PI-Desktop 的独立 LGPLv3 模块，保留可替换源码、许可证与构建说明；交互设计参考了 [PI-Desktop](https://github.com/vastsa/PI-Desktop) 与 [DSH](https://github.com/deepseek-ai/deepseek-harness)，均在本项目中独立实现。
