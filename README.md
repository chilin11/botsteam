<div align="center">

<img src="resources/packaging/AppIcon.png" width="88" height="88" alt="BotsTeam 图标" />

# BotsTeam

**跑在你自己电脑上的 AI 开发团队。**

协调员拆任务，架构、设计、前后端、测试、审查并行推进。<br/>
每个 Bot 用自己的模型，你随时能看、能插话、能叫停。

<p>
  <a href="https://github.com/chilin11/botsteam/releases/tag/v1.1.0"><img src="https://img.shields.io/badge/Release-v1.1.0-c8a464?style=flat-square" alt="Release v1.1.0" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache--2.0-4f7d63?style=flat-square" alt="License Apache-2.0" /></a>
  <img src="https://img.shields.io/badge/macOS-Apple%20Silicon-4b6b8a?style=flat-square&logo=apple&logoColor=white" alt="macOS Apple Silicon" />
  <img src="https://img.shields.io/badge/Windows-x64-4b6b8a?style=flat-square" alt="Windows x64" />
  <img src="https://img.shields.io/badge/Android-3.22%20Native-4f7d63?style=flat-square&logo=android&logoColor=white" alt="Android 3.22 Native" />
  <img src="https://img.shields.io/badge/Engine-Pi%20v1.11.0-6d5b8c?style=flat-square" alt="Pi v1.11.0" />
</p>

<p>
  <a href="#获取与下载"><strong>下载</strong></a> ·
  <a href="#核心特点">核心特点</a> ·
  <a href="#默认团队">默认团队</a> ·
  <a href="#快速上手">快速上手</a> ·
  <a href="#安全边界">安全边界</a> ·
  <a href="#源码构建">源码构建</a> ·
  <a href="#文档">文档</a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/readme-architecture-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/images/readme-architecture-light.svg" />
  <img alt="BotsTeam 1.1 架构：桌面与 Android 客户端、Go + SQLite 控制面、Pi 引擎与本机或 SSH 执行环境" src="docs/images/readme-architecture-dark.svg" width="100%" />
</picture>

</div>

## 核心特点

### 真正并行的团队

- **按依赖并行**：协调员先读项目，再拆成 1–8 个子任务，可另加一道只读审查。没有依赖的任务同时跑，下游直接拿到上游的完整交付。
- **写入有归属**：写租约记录每个文件由谁在改，并核对版本。冲突的文件写入会被拒绝，不会悄悄覆盖；Shell 命令不受这项保护。
- **小事不折腾**：简单任务由协调员直接完成，也可以跳过团队，单独找某个 Bot 聊。

### 每个 Bot 单独配模型

- **各用各的**：服务商、模型和推理强度逐个设置。测试用便宜模型，架构和审查用强模型，还能跨厂商交叉审查。
- **GPT Fast**：支持的 GPT 模型可逐个 Bot 开启优先处理，默认关闭，可能增加费用。
- **接入方式多**：支持 API Key 和自定义接口，也支持 ChatGPT、Claude、Copilot、Kimi、Grok、WorkBuddy 订阅登录，以及通过 ACP 运行的 Antigravity。部分订阅登录在 Windows 上暂不可用。

### 随时插手

| 你想 | 可以这样做 |
| --- | --- |
| 开工前先看分工 | 打开 **先出方案**，确认前不派工、不写文件 |
| 中途补充要求 | 直接输入并发送，**Steer** 会送达正在工作的 Bot |
| 只停一个成员 | 点它旁边的 **■ 停止**，其他成员继续 |
| 接着做或换人做 | 选择 **继续** 或 **调整 / 改派**，已写的文件都会保留 |
| 顺便问个问题 | 用只读的 **旁问**，不影响正在跑的任务 |

### 省 Token，账目透明

- **热缓存续用**：按服务商和模型实测 5–60 分钟的缓存窗口。缓存还热就续接，冷了就开新会话，避免全价重发历史。
- **每轮有账**：显示改动文件、总 Token、缓存率和逐 Bot 明细。拿不到的数据标为未知，不写成 0。

### 从写代码到看结果

- **内置浏览器**：Bot 可以打开页面、点击、填表和截图，登录状态与应用界面隔离。
- **联网搜索**：默认使用 Keenable，免密钥但有限额，也可以换成 Brave Search。
- **Computer Use（仅 macOS）**：Bot 可以观察和操作桌面应用，观察与控制分开授权。
- **Linux SSH 工程**：文件、命令和构建都在远端执行。远端只装一个小型 Go Helper，不需要 Node 或 Pi，网页服务可通过隧道在本机预览。
- **扩展**：兼容 stdio 和 Streamable HTTP 的 MCP，可导入 Claude、Cursor、VS Code、OpenCode 配置。另附 3 款官方插件，默认停用。

### 离开电脑也能继续

- **原生 Android**：纯 Java 编写，不用 WebView。扫码配对后，可以聊天、Steer、审批、看 Diff，也能打开 SSH 工程。
- **任务仍在电脑上跑**：手机不运行模型，也不复制项目。同一 Wi‑Fi 可直连，外出时走你自己的 HTTPS 入口。

### 越用越顺手

- **记忆与技能**：Bot 会记录、检索和纠正经验，也可以用 `/技能名` 调用你写的技能。
- **工作流与 Loop**：把常用分工存成模板，或按间隔、次数重复运行。
- **Persist**：输入 `/goal 目标`，Bot 会持续执行并自查，最多 12 轮。

> [!WARNING]
> Persist 和 Loop 全程自动，不会请求授权，包括终端、推送和部署。请只在信任的项目中使用。

## 默认团队

内置 7 位成员，可以改名、停用或新建，也能用 `botsteam.team` 模板分享整套配置。

| 成员 | 负责什么 | 模型建议 |
| --- | --- | --- |
| **协调** | 理解需求、拆分任务、整合验收 | 能力均衡的主力模型 |
| **架构** | 模块边界、数据与接口契约 | 强推理模型 |
| **设计** | 信息层级、交互状态、体验验收 | 视觉理解好的模型 |
| **前端** | 页面、组件、状态与数据对接 | 速度与质量均衡的模型 |
| **后端** | API、数据库、并发与性能 | 强编码模型 |
| **测试** | 复现问题、跑测试、端到端检查，只报告不改码 | 工具调用稳定的低价模型 |
| **审查** | 只读核对 Diff、风险与证据 | 最强推理模型，最好换一家厂商 |

没有配置模型的成员默认停用，不会借用其他成员的模型。

### 示例：一套三厂商混搭配置

实际使用中可以按角色强项混用多家模型，给关键角色配上跨厂商备选模型，也可以按需新建成员（例如「调研」）：

| 成员 | 主模型与档位 | 备选模型 | 搭配思路 |
| --- | --- | --- | --- |
| **协调** | Gemini（Antigravity ACP） | — | 全局理解、拆任务与整合验收 |
| **架构** | GPT 旗舰（高推理 · Fast） | Claude Opus（高推理） | 高推理把关边界与契约，跨厂商兜底 |
| **设计 / 前端** | Claude Opus（高推理） | GPT（Fast） / Gemini（ACP） | 侧重界面审美、交互细节与前端工程 |
| **后端 / 测试** | GPT 旗舰（中推理 · Fast） | — | 中推理兼顾后端实现与测试回归速度 |
| **审查 / 调研*** | Gemini（Antigravity ACP） | GPT（中推理 · Fast） | 与实现方跨厂商交叉审查；*调研为自定义角色 |

## 获取与下载

在 [Releases · v1.1.0](https://github.com/chilin11/botsteam/releases/tag/v1.1.0) 下载。桌面包已内置 Pi、Chromium 和后端，无需另装 Node.js 或 Chrome。

| 平台 | 文件 | 说明 |
| --- | --- | --- |
| **macOS** Apple Silicon | [`BotsTeam-1.1.0-macOS-arm64.dmg`](https://github.com/chilin11/botsteam/releases/download/v1.1.0/BotsTeam-1.1.0-macOS-arm64.dmg)<br/>[`BotsTeam-1.1.0-macOS-arm64.app.zip`](https://github.com/chilin11/botsteam/releases/download/v1.1.0/BotsTeam-1.1.0-macOS-arm64.app.zip) | 内容相同，任选其一 |
| **Windows** x64 | [`BotsTeam-1.1.0-Windows-x64.zip`](https://github.com/chilin11/botsteam/releases/download/v1.1.0/BotsTeam-1.1.0-Windows-x64.zip) | 免安装便携包，暂无 Computer Use |
| **Android** 8.0+ | [`BotsTeam-Android-3.22-native-release.apk`](https://github.com/chilin11/botsteam/releases/download/v1.1.0/BotsTeam-Android-3.22-native-release.apk) | `3.22-native`（code 25），需连接电脑使用 |
| **校验** | [`SHA256SUMS.txt`](https://github.com/chilin11/botsteam/releases/download/v1.1.0/SHA256SUMS.txt) | 安装前请核对 SHA-256 |

- **macOS 首次打开**：应用使用本地或 ad-hoc 签名，未经 Apple 公证。如果被系统拦截，先核对校验值，再到 **系统设置 → 隐私与安全性** 点 **仍要打开**。
- **Windows 首次打开**：便携包没有 Authenticode 签名，SmartScreen 可能提示，请先核对来源和校验值。
- **Android 升级**：同一证书签名的正式版可以直接覆盖安装。调试版不行，请先保存草稿，卸载后再安装并重新配对。

正式 APK 的签名证书 SHA-256：

```text
76dddd8c045056cb585951202e17df87a575e85dc74b47791b1e32b1ac03accb
```

## 快速上手

**1. 安装。** macOS 把 BotsTeam 拖进「应用程序」；Windows 完整解压 ZIP，再运行 `BotsTeam.exe`。

**2. 连接模型。** 在 **设置 → 服务商** 填 API Key 或登录订阅，然后到 **设置 → 模型与角色** 为成员选模型并启用。只启用一位也能用，团队模式需要启用协调。

**3. 打开项目。** 按 <kbd>⌘O</kbd> 选择文件夹，在输入框选 **团队** 或某个 Bot，说清楚想要的结果，发送。

> [!TIP]
> 只想聊聊？点侧栏里的任意 Bot，不选文件夹也能开始。

**连接手机：** 电脑上打开 **设置 → 远程访问 → 显示配对二维码**，用手机扫码。外网访问见 [Android 与远程访问](docs/ANDROID.md)。

**常用快捷键**（Windows 用 `Ctrl` 代替 `⌘`）：<kbd>⌘N</kbd> 新对话 · <kbd>⌘K</kbd> 搜索 · <kbd>⌘J</kbd> 工作台 · <kbd>⌘B</kbd> 侧栏 · <kbd>⌘.</kbd> 停止 · <kbd>⌘,</kbd> 设置

## 安全边界

- **数据存在本机**：聊天、记忆和凭据都保存在你的电脑上，没有 BotsTeam 云端。但模型服务商会收到完成任务所需的提示词、代码、工具结果和记忆。
- **权限可收回**：提供每次询问、允许项目编辑、信任项目三档，也可单独设置 11 项能力，随时撤销。
- **远程访问需开启**：后端默认监听 `0.0.0.0:8099`，只有本机请求免登录，其他设备须先开启远程访问并通过认证。只在本机使用时，可设置 `BOTSTEAM_ADDR=127.0.0.1:8099`。
- **失败不盲目重放**：文件写入、命令和桌面输入都不会自动重做。

> [!IMPORTANT]
> 权限控制不是操作系统沙箱。命令、插件和 MCP 服务仍以你的系统账号运行，请只信任可靠的代码仓库。

发现漏洞请按 [安全政策](SECURITY.md) 私下报告。

## 源码构建

需要 Go（版本见 [`go.mod`](go.mod)，当前为 1.27.3）、Node.js 24+ 和 C 编译器。macOS 装 Xcode 命令行工具，Windows 装 MinGW x64。

```sh
git clone https://github.com/chilin11/botsteam.git
cd botsteam
npm ci

# macOS：构建应用和 DMG
./scripts/build-app.sh
./scripts/build-dmg.sh

# macOS：退出 BotsTeam 后，用新构建升级已安装的版本
/usr/bin/python3 scripts/install-mac.py install
```

经常重编的话，先运行一次 `./scripts/make-signing-identity.sh`，可避免每次重新授权。

- **Windows**：在 PowerShell 7 中运行 `npm run desktop:build:windows`，环境要求见 [Windows 支持](docs/design/windows-support.md)。
- **Android**：需要 JDK 17 和 Android SDK 36，步骤见 [android/README.md](android/README.md)。

**测试与检查：**

```sh
npm run check
npm run test:node
npm run desktop:test
go vet ./...

# macOS 上让 Go 测试使用仓库内的 Pi，避免误用本机旧版本
export BOTSTEAM_PI_PATH="$PWD/resources/pi-engine/pi"
go test -count=1 -race ./...
```

<details>
<summary><strong>维护者：手动发布</strong></summary>

推送、PR 和标签都不会自动触发构建。需要托管环境时，到 **Actions → BotsTeam Manual Build → Run workflow** 手动运行。

1. 在干净的发布提交上构建，并在目标平台实际启动验证。Android 正式 APK 由维护者在本地签名，不能用 debug APK 代替。
2. 按[下载表](#获取与下载)重命名附件，再生成 `SHA256SUMS.txt`。macOS 用 `shasum -a 256`，Windows 用 `Get-FileHash -Algorithm SHA256`。
3. 在 **Releases → Draft a new release** 选择标签，上传已验收的附件和更新说明。

成品只放在 Release 附件中。不要提交成品、签名密钥、数据库或用户配置。

</details>

## 文档

| 主题 | 文档 |
| --- | --- |
| 架构与扩展 | [ARCHITECTURE](docs/ARCHITECTURE.md) · [Pi 引擎](resources/pi-engine/BOTSTEAM.md) · [Antigravity ACP](docs/design/antigravity-acp.md) |
| 派工与缓存 | [DELEGATION](docs/DELEGATION.md) · [工作区并发](docs/design/workspace-lanes.md) |
| 记忆 | [MEMORY](docs/MEMORY.md) |
| 聊天与导出 | [INTERACTION](docs/INTERACTION.md) · [对话导出](docs/conversation-export.md) |
| 插件与 MCP | [PLUGINS](docs/PLUGINS.md) |
| 浏览器与桌面控制 | [BROWSER](docs/BROWSER.md) · [Computer Use](internal/computeruse/README.md) |
| Android 与远程访问 | [ANDROID](docs/ANDROID.md) · [连接设计](docs/design/mobile-connection.md) · [客户端构建](android/README.md) |
| SSH 工程 | [远程 SSH](docs/design/remote-ssh.md) · [凭据与信任](docs/design/ssh-credentials.md) |
| Loop 与重试 | [Loop 调度](docs/design/loop-scheduling.md) · [模型重试](docs/design/model-retry.md) |
| Windows | [支持范围与构建](docs/design/windows-support.md) |
| 验证记录 | [STATUS](docs/STATUS.md) |
| 许可与安全 | [LICENSE](LICENSE) · [SECURITY](SECURITY.md) · [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES.md) |

---

<p align="center">
  <sub>
    BotsTeam 主项目采用 <a href="LICENSE">Apache-2.0</a> 许可，第三方组件适用<a href="THIRD_PARTY_NOTICES.md">各自的许可</a>。<br/>
    浏览器内核使用 <a href="https://github.com/vastsa/PI-Desktop">PI-Desktop</a> 的 LGPLv3 模块（有修改），随包附源码、许可证和替换说明。<br/>
    交互设计参考了 PI-Desktop 与 <a href="https://github.com/deepseek-ai/deepseek-harness">DSH</a>，均为独立实现。感谢这些项目。
  </sub>
</p>
