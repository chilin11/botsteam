# Windows 桌面支持：范围、构建与验收

## 结论与支持边界

**推荐 Windows 11 x64 为首要验收目标；当前提供有边界的原生构建/CI 路径，不宣称已经通过 Windows 实机验证。** 此次实现与离线测试在 macOS 完成，Windows 原生 Go/CGO、Electron、打包和 SQLite/Pi smoke **尚未在这里运行**；没有推送或主动触发 CI。新增 CI job 是待运行的门禁，不是已通过的证据。

| 系统/架构 | 当前定位 |
| --- | --- |
| Windows 11 x64 | 原生构建目标；原生 CI 与实机验收通过后才可发布 |
| Windows 10 x64 | 兼容性待原生测试；依赖最低版本不等于产品支持承诺 |
| Windows 7 / 8 / 8.1 | 不支持；不要以旧 Electron 或修改版本检测绕过 |
| Windows ARM64 | 上游 Pi/Electron 有资产，但本项目原生 CGO/SQLite 构建与验收通道尚未建立；脚本拒绝 ARM64，包括 ARM64 上的 x64 仿真构建 |
| Windows 32 位 | 不支持；Pi v1.4.0 没有 32 位 Windows 资产 |
| macOS | 现有 macOS 12+ 路径不变；仍使用受跟踪的 Mach-O Pi、`.app`、plist/icon/PkgInfo 与现有签名流程 |

能力也须分开：**Windows 客户端连接 Linux 工作区**不等于**远端 Windows 执行**。本路径不启用远端 Windows 执行产品承诺，也不提供 Windows computer-use/桌面输入自动化。`build/remote` 的多平台 helper 元数据不是这些能力已验收的证据。插件所需外部程序、Pi shell 工具、凭据存储、进程树清理和路径/ACL 行为仍须分别在 Windows 验证。

## 依据与借鉴（固定版本）

- [Electron v43.4.1 README](https://github.com/electron/electron/blob/v43.4.1/README.md)：Windows 10+，提供 ia32/x64/arm64。ia32 的移除发生在 Electron 44，**不是 43**；这里拒绝 32 位是整套资产/验收的限制。
- [Pi v1.4.0 Windows 文档](https://github.com/earendil-works/pi/blob/4a080252f06caf63a525d7873c5d94d3c23887e0/packages/coding-agent/docs/windows.md)与[构建 workflow](https://github.com/earendil-works/pi/blob/4a080252f06caf63a525d7873c5d94d3c23887e0/.github/workflows/build-binaries.yml)：该 release 固定 Bun 1.3.14；[对应 Bun 安装文档](https://github.com/oven-sh/bun/blob/bun-v1.3.14/docs/installation.mdx)要求 Windows 10 1809+。这是依赖下限，**不是 BotsTeam 已测试的最低系统版本**。
- [PI Desktop 固定提交](https://github.com/vastsa/pi-desktop/tree/ef4baeb92f68ffef5db70b82fcdab2b059774075)：其 Windows x64 NSIS/ZIP/portable 与 Electron + 原生构建 lane 可参考。BotsTeam 仅借鉴分平台资产/原生门禁模式；不复制其 scheduler/runtime，不增加 NSIS、打包框架或依赖。

## 固定 Pi 资产与来源

来源清单为 [`resources/pi-engine/windows.json`](../../resources/pi-engine/windows.json)，与 `internal/remotessh/manifest.go` 保持一致。固定 release **v1.4.0**，源码提交 **`4a080252f06caf63a525d7873c5d94d3c23887e0`**，不跟随 latest 或 npm/PATH 包装器。

| 官方完整 ZIP | bytes | SHA-256 | 本项目构建 |
| --- | ---: | --- | --- |
| `pi-windows-x64.zip` | 45136547 | `0f7256ea8bdac3af20012b94fdc1252a31cc6dc0d2f9b9eb539555d22e3e321b` | 原生 x64 |
| `pi-windows-arm64.zip` | 43770747 | `17ab17ee0e9088545c7dfa56d29490c45bd915425610b0db0cd937632f2df714` | 仅记录来源，未启用 |

精确下载地址：`https://github.com/earendil-works/pi/releases/download/v1.4.0/pi-windows-x64.zip`。官方 [`SHA256SUMS`](https://github.com/earendil-works/pi/releases/download/v1.4.0/SHA256SUMS)（822 bytes，SHA-256 `8b66581fc7439ac791cfc4a7dd9b88809a5ecd30c573327b30c4fab738be2a22`）与 release API digest 是 pin 的来源，不是代码签名。

下载器只将完整 ZIP 保存到唯一的 `PI_SCRATCH_DIR`/系统临时目录，流式限制大小并核验 bytes/SHA-256；校验失败即停止。原生 PowerShell `Expand-Archive` 解压完整目录后，再验证 Pi 版本、PE32+ AMD64、WASM、theme/assets、HTML export、docs/examples 及原生 companion；生成 `botsteam-provenance.json`，记录来源及**全部文件**的 bytes/SHA-256 清单。打包前后核验文件清单，拒绝缺文件、增文件、改文件和错误架构。

Windows 资产只进入 **`build/pi-engine-windows-x64`**，打包时以 `pi-engine` 目录名置于 Electron resources。**不能只复制 `pi.exe`，不能覆盖或解压到 `resources/pi-engine/pi`，不能混用 macOS/ARM64 资产。** 临时下载/解压目录在成功与失败时清理；本地构建输出保留以供检查。

## 在原生 Windows x64 构建

构建机前置条件（最终用户运行包不要求安装 Node/Go/Pi）：

1. Windows x64 + PowerShell **7+**（`pwsh`），Node.js **24.x x64**。
2. `go.mod` 指定的 Windows amd64 Go；可用的 **MinGW x64 GCC**。`CC` 可指定 GCC 可执行文件路径，否则从 PATH 查找 `gcc.exe`；`-dumpmachine` 必须为 x86_64 MinGW target。
3. 仓库根目录由调用者预先运行 `npm ci` 安装锁定工具；构建脚本**不运行 npm ci、不更改依赖**。首次 Go 编译/Electron 打包可能需要网络下载工具缓存。
4. 运行期本地 Shell 由 BotsTeam 控制扩展按平台选择：Windows 激活 Pi 的 `powershell` 工具，macOS/Linux 使用 `bash`；两者都归 Go 的 `shell` 权限检查。Windows 可用系统自带 Windows PowerShell，不要求另装 Git Bash、WSL 或 PowerShell 7；PowerShell 7 是**构建机**前置条件。Windows 客户端的 SSH 项目仍严格使用远端 Bash 工具，不在本机回退执行。

```powershell
# 从仓库根目录，以原生 x64 PowerShell 7 执行：
npm ci
$env:CC = 'C:\msys64\mingw64\bin\gcc.exe' # 按本机构建工具路径设置
$env:PATH = "$(Split-Path -Parent $env:CC);$env:PATH"
$env:CGO_ENABLED = '1'
node --test scripts/windows-packaging.test.cjs
node --test scripts/windows-runtime.test.cjs
go test -count=1 -v ./internal/store ./internal/plugins ./internal/process ./internal/safefile ./internal/remotessh
npm run desktop:test
npm run desktop:build:windows
node scripts/windows-smoke.cjs build/electron/BotsTeam-win32-x64
```

`desktop:build:windows` 等价于 `pwsh -NoProfile -File scripts/build-windows.ps1`。脚本验证原生 Windows/Node/Go/GCC 后固定 `CGO_ENABLED=1`，运行：

```text
go build -trimpath -buildvcs=false -o build/BotsTeam-backend.exe .
go run ./cmd/remote-assets -out build/remote
npm run desktop:vendor
npm run desktop:package
```

它不把 CGO=0 的 go-sqlite3 stub 当成功。只允许 Windows/amd64 Go 目标；`desktop/package.cjs` 默认选择本机平台/架构，允许用 `BOTSTEAM_PACKAGE_PLATFORM` / `BOTSTEAM_PACKAGE_ARCH` 显式确认，但**拒绝与本机不同的目标**及 Linux/ARM64/ia32 Windows。

输出：

- **`build/electron/BotsTeam-win32-x64/`**：解压式 Electron 应用目录，入口 `BotsTeam.exe`。
- `resources/BotsTeam-backend.exe`、完整 `resources/pi-engine/`、`resources/remote/`；`resources/app` 保留原有显式 desktop allowlist 和 LGPL source/module、锁文件，不复制仓库或开发 node_modules。
- models.dev 的 LICENSE/NOTICE 与 Mac 一样随 resources 分发。
- **`build/BotsTeam-Windows-x64.zip`**：PowerShell/.NET 创建，包含应用顶层目录及隐藏资产。解压到可写目录后运行；这是 portable **分发格式**，不代表应用把用户数据存进安装目录。
- 暂无 `.ico` 资产，故 Windows 暂用 Electron 默认图标；不生成假图标、不依赖 macOS `plutil`/icns。无 NSIS、自动安装或 Authenticode 签名；SmartScreen/组织策略可能阻止未签名程序，不能将关闭安全策略作为发布步骤。

`npm run desktop:fetch-pi-windows` 仅下载并输出 JSON（`directory`/`archive`），不解压、不更改受跟踪资源；独立使用时由调用者清理返回的临时目录。正常构建由 PowerShell 自动清理。

## Windows 启动与退出适配

打包应用的数据固定在 Electron `appData/BotsTeam`（通常为 `%APPDATA%/BotsTeam`），不将 macOS 的 `.app/Contents/MacOS` 相对路径迁移规则套到 Windows 安装目录。`.exe` 后端和 Pi 从应用 resources 定位；控制台子进程隐藏启动。Windows 插件使用原生 `.exe` 规则与最小系统环境，保留摘要同意、Go 审批和 kill-on-close Job 监督，不宣称是 OS 沙箱。

Node 在 Windows 上的 `SIGTERM` 是突然终止，不能触发 Go 的正常任务清理。桌面宿主因此持有后端私有 stdin 管道，并显式传 `-shutdown-on-stdin-eof`：退出或宿主崩溃关闭管道，Go 走正常 worker/预览服务/HTTP 清理，再等待真实进程退出；25 秒后才对持有的 ChildProcess 强制终止。不新增公开 shutdown API，不按端口/名称找进程。CLI 后端默认不监听 stdin EOF，macOS 的信号退出路径保持不变。

本次本机检查：14 项离线打包用例、4 项平台 Shell/管道退出回归、相关 Go race/vet、实际 Electron 浏览器夹具，以及隔离的 macOS 后端 SQLite 写入/重启/完整性与 Pi RPC/嵌入扩展加载均通过；Windows x64/ARM64 插件与 Job 测试仅交叉编译，未原生执行。官方 Windows x64 Pi 完整 ZIP 已真实下载，大小/SHA-256、237 个归档项中的 211 个文件、目录清单与原生 PE 均在 Mac 验证通过，未执行 Windows 二进制。这些均不代替 Windows 原生验收。

## CI 与发布门禁

`.github/workflows/build.yml` 新增独立 `windows-latest` x64 job：Node 24 + 原生 Go + MSYS2 MinGW GCC，显式 `CC` 与 `CGO_ENABLED=1`，依次运行离线 packaging fixtures、PowerShell 语法解析、真实 SQLite/store/plugin/process/safefile/remotessh 测试、现有 Electron Chromium browser test、原生构建及：

```text
node scripts/windows-smoke.cjs build/electron/BotsTeam-win32-x64
```

smoke 必须对**已打包** backend 验证 SQLite 可用、bundled Pi 能启动/协议可用，不调用付费模型，不使用日常数据库。CI 会从 smoke 的 PATH 移除 MinGW，防止构建机 DLL 掩盖运行时依赖。只有全部步骤通过才上传 ZIP；任何步骤失败均不上传。原有 `native-ssh-client` 的 CGO=0 job 保留并标为 **limited check**：它只能证明纯 Go SSH/ACL 等有限部分，不能证明桌面/SQLite 可用。macOS jobs 与现有 WIP 保留。

离线 fixtures 可在 macOS/Linux 执行，覆盖校验失败、错误 OS/架构的 PE、Pi companion 完整性/来源清单、原生目标选项、Mac plist/icon/resource 选项回归及 allowlist；**不能替代 Windows 原生测试**。首次原生 CI 与 Windows 11 实机验收仍是发布阻塞项；Windows 10、ARM64、远端 Windows 执行与 computer-use 不能从它们推导为已支持。
