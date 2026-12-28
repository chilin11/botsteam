# Windows 桌面支持：范围、构建与验收

## 结论与支持边界

**BotsTeam v1.1.0 的 Windows 目标是 x64 免安装便携包** `BotsTeam-1.1.0-Windows-x64.zip`。原生 Windows CI 负责构建和包内冒烟检查；Windows Server runner 的结果不能代替 Windows 11 或 Windows 10 实机验收。

| 系统/架构 | 当前定位 |
| --- | --- |
| Windows 11 x64 | 原生构建目标；原生 CI 与实机验收通过后才可发布 |
| Windows 10 x64 | 兼容性待原生测试；依赖最低版本不等于产品支持承诺 |
| Windows 7 / 8 / 8.1 | 不支持；不要以旧 Electron 或修改版本检测绕过 |
| Windows ARM64 | 上游 Pi/Electron 有资产，但本项目原生 CGO/SQLite 构建与验收通道尚未建立；脚本拒绝 ARM64，包括 ARM64 上的 x64 仿真构建 |
| Windows 32 位 | 不支持；本项目只构建 Windows x64 |
| macOS | 现有 macOS 12+ 路径不变；使用受跟踪的完整官方 darwin-arm64 发行目录（`darwin.json` 固定，见 [`BOTSTEAM.md`](../../resources/pi-engine/BOTSTEAM.md)）、`.app`、plist/icon/PkgInfo 与现有签名流程 |

能力也须分开：**Windows 客户端连接 Linux 工作区**不等于**远端 Windows 执行**。本路径不启用远端 Windows 执行产品承诺，也不提供 Windows computer-use/桌面输入自动化。`build/remote` 的多平台 helper 元数据不是这些能力已验收的证据。插件所需外部程序、Pi shell 工具、凭据存储、进程树清理和路径/ACL 行为仍须分别在 Windows 验证。

## 依据与借鉴（固定版本）

- [Electron v43.4.1 README](https://github.com/electron/electron/blob/v43.4.1/README.md)：Windows 10+，提供 ia32/x64/arm64。ia32 的移除发生在 Electron 44，**不是 43**；这里拒绝 32 位是整套资产/验收的限制。
- [Pi v1.11.0 源码](https://github.com/earendil-works/pi/tree/968e93846beaa5c881d32ed95dd8b7be072e323f)：Windows 构建使用该版本的完整官方 x64 发行包，不从依赖的系统要求推断 BotsTeam 的最低支持版本。
- [PI Desktop 固定提交](https://github.com/vastsa/pi-desktop/tree/ef4baeb92f68ffef5db70b82fcdab2b059774075)：其 Windows x64 NSIS/ZIP/portable 与 Electron + 原生构建 lane 可参考。BotsTeam 仅借鉴分平台资产/原生门禁模式；不复制其 scheduler/runtime，不增加 NSIS、打包框架或依赖。

## 固定 Pi 资产与来源

来源清单为 [`resources/pi-engine/windows.json`](../../resources/pi-engine/windows.json)，与 `internal/remotessh/manifest.go` 保持一致。三处 pin（`darwin.json`、`windows.json`、`manifest.go`）同一版本，由 `scripts/pi-engine.test.cjs` 强制。固定 release **v1.11.0**，源码提交 **`968e93846beaa5c881d32ed95dd8b7be072e323f`**，不跟随 latest 或 npm/PATH 包装器。

| 官方完整 ZIP | bytes | SHA-256 | 本项目构建 |
| --- | ---: | --- | --- |
| `pi-windows-x64.zip` | 62102743 | `551ef784e8cb1e9ad72fe0ba266302072517794e695db2463c1b6f5a39115811` | 原生 x64 |
| `pi-windows-arm64.zip` | 56778990 | `83f550a7f79a390394ece85068c71aae527a70c9282040db0af3253eac846464` | 仅记录来源，未启用 |

[官方下载地址](https://github.com/earendil-works/pi/releases/download/v1.11.0/pi-windows-x64.zip)。官方 [`SHA256SUMS`](https://github.com/earendil-works/pi/releases/download/v1.11.0/SHA256SUMS)（823 bytes，SHA-256 `472f825cedf4fb271de6b4a3662c5236ae6fe844f1c544b28e8790e540952100`）与 release API digest 是 pin 的来源，不是代码签名。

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
npm run desktop:test:packaging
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
go run ./cmd/plugin-assets -out build/plugins
npm run desktop:vendor
npm run desktop:package
```

它不把 CGO=0 的 go-sqlite3 stub 当成功。只允许 Windows/amd64 Go 目标；`desktop/package.cjs` 默认选择本机平台/架构，允许用 `BOTSTEAM_PACKAGE_PLATFORM` / `BOTSTEAM_PACKAGE_ARCH` 显式确认，但**拒绝与本机不同的目标**及 Linux/ARM64/ia32 Windows。

输出：

- **`build/electron/BotsTeam-win32-x64/`**：解压式 Electron 应用目录，入口 `BotsTeam.exe`。
- `resources/BotsTeam-backend.exe`、完整 `resources/pi-engine/`、`resources/remote/`、`resources/plugins/`；`resources/app` 保留原有显式 desktop allowlist 和 LGPL source/module、锁文件，不复制仓库或开发 node_modules。
- models.dev 的 LICENSE/NOTICE 与 Mac 一样随 resources 分发。
- **`build/BotsTeam-Windows-x64.zip`**：PowerShell/.NET 创建，包含应用顶层目录及隐藏资产。解压到可写目录后运行；这是 portable **分发格式**，不代表应用把用户数据存进安装目录。
- 暂无 `.ico` 资产，故 Windows 暂用 Electron 默认图标；不生成假图标、不依赖 macOS `plutil`/icns。无 NSIS、自动安装或 Authenticode 签名；SmartScreen/组织策略可能阻止未签名程序，不能将关闭安全策略作为发布步骤。

`npm run desktop:fetch-pi-windows` 仅下载并输出 JSON（`directory`/`archive`），不解压、不更改受跟踪资源；独立使用时由调用者清理返回的临时目录。正常构建由 PowerShell 自动清理。

## Windows 启动与退出适配

打包应用的数据固定在 Electron `appData/BotsTeam`（通常为 `%APPDATA%/BotsTeam`），不将 macOS 的 `.app/Contents/MacOS` 相对路径迁移规则套到 Windows 安装目录。`.exe` 后端和 Pi 从应用 resources 定位；控制台子进程隐藏启动。Windows 插件使用原生 `.exe` 规则与最小系统环境，保留摘要同意、Go 审批和 kill-on-close Job 监督，不宣称是 OS 沙箱。

Node 在 Windows 上的 `SIGTERM` 是突然终止，不能触发 Go 的正常任务清理。桌面宿主因此持有后端私有 stdin 管道，并显式传 `-shutdown-on-stdin-eof`：退出或宿主崩溃关闭管道，Go 走正常 worker/预览服务/HTTP 清理，再等待真实进程退出；25 秒后才对持有的 ChildProcess 强制终止。不新增公开 shutdown API，不按端口/名称找进程。macOS 桌面宿主也使用同一条私有管道，防止宿主异常退出后遗留后端。两端都在任务清理后取消仍在等待的事件流和长轮询，再等待 HTTP 退出。CLI 后端默认不监听 stdin EOF，仍支持信号退出。

## CI 与发布门禁

[全平台构建](../../.github/workflows/build.yml)与 [Windows 专项构建](../../.github/workflows/build-windows.yml)均包含 `windows-latest` x64 job：Node 24 + 原生 Go + MSYS2 MinGW GCC，显式 `CC` 与 `CGO_ENABLED=1`，依次运行离线 packaging fixtures、PowerShell 语法解析、真实 SQLite/store/plugin/process/safefile/remotessh 测试、现有 Electron Chromium browser test、原生构建及：

```text
node scripts/windows-smoke.cjs build/electron/BotsTeam-win32-x64
```

smoke 必须对**已打包** backend 验证 SQLite 可用、bundled Pi 能启动/协议可用，不调用付费模型，不使用日常数据库。CI 会从 smoke 的 PATH 移除 MinGW，防止构建机 DLL 掩盖运行时依赖。只有全部步骤通过才上传 ZIP；任何步骤失败均不上传。原有 `native-ssh-client` 的 CGO=0 job 保留并标为 **limited check**：它只能证明纯 Go SSH/ACL 等有限部分，不能证明桌面/SQLite 可用。

离线夹具不能替代 Windows 原生测试。[历史运行 42160882256](https://github.com/chilin11/botsteam/actions/runs/42160882256) 使用的是 Pi 1.4.0，不能作为当前版本的验收证据。发布前应核对对应提交的原生测试、包内冒烟结果和 ZIP 上传状态，再在目标系统上实际启动验证。

## Windows 桌面排查提示

- 下载便携 ZIP 后先完整解压，再运行 `BotsTeam.exe`；不要只复制 exe。升级不需要删除 `%APPDATA%\BotsTeam`，旧库升级会保留已有的记忆修订记录。
- 若启动失败，查看 `%APPDATA%\BotsTeam\Desktop\logs\backend.log`。默认端口 `8099` 被占用时，可在 PowerShell 中设置 `$env:BOTSTEAM_ADDR='127.0.0.1:18109'`，再启动程序；这是本机访问地址，不提供局域网连接。
- 本地预览命令使用 Windows PowerShell 5.1。若系统策略不允许运行 `npm.ps1`，预览命令可填 `npm.cmd run dev`；应用不会更改 PowerShell 的执行策略。
- Windows 仍不提供桌面 Computer Use、受管 Bash 后台任务和基于 PTY 的 Pi 订阅登录。Windows 客户端可连接 Linux/macOS SSH 工作区，但 Windows 不能作为 SSH 工作区的目标主机。附件写入项目需要文件系统支持硬链接。
