# Remote SSH：远程工作区，本地团队控制

> **当前源码默认已改为本地 Agent + SSH 远端工具，尚未推送或安装。** Pi、CPA/Provider 请求、密钥、会话历史留在当前 App；远端仅执行文件操作、Git、Shell、构建与发布。新连接只安装小型 helper，不再下载或安装远端 Pi，也不再请求 Provider 投放。详见 [当前执行边界](ssh-local-agent.md)。下列原远端 Pi 设计与已发布版本的验收记录作为历史保留，不能当作新模式已在公网 VPS 验收。远端 Pi 的执行代码（helper 完整安装与 start/stop/rpc、Pi 归档、`internal/remotessh/control.ts`、`/api/ssh/pi-archives`）已从源码删除；helper 只接受 `tools_only` 安装，`cmd/remote-assets` 只生成 helper 与 `manifest.json`。

## 0. 历史远端 Pi 实现状态（非当前默认）

- **支持与验收分开**：`ssh_service.go` 的 `supportedSSHTargets` 按远端 `OS/arch:shell` 定义能力；客户端 macOS/Windows/Linux 使用同一 Go SSH/SFTP，不再按“只有某个客户端验过”锁死其他客户端。`ValidatedTargets` / `BOTSTEAM_SSH_ACCEPTANCE_TARGETS` 仅供精确组合的显式验收，不是日常连接 Linux 的必要配置。安装仍核验真实远端 OS/arch、helper/Pi SHA、私有目录与协议。
- **Linux 原生实测**：macOS arm64→Linux arm64 **55 项**、Linux arm64→Linux arm64 **56 项**有效断言通过。独立 Debian 12 容器原生运行于 Linux arm64 VM，glibc 2.36、服务端 UID10001；Linux 客户端使用真实 CGO SQLite 后端、非 root。客户端 PATH 为空，服务端无 Node/npm。容器不是公网 VPS，也不证明原生 amd64/Windows 已验。
- **amd64 兼容性实测**：macOS arm64→Linux amd64 在 Docker 模拟执行下 **57 项**有效断言通过，包括停止、断线隔离与回执恢复；未设置 `BOTSTEAM_SSH_ACCEPTANCE_TARGETS`，验证的是默认产品路径。此组验证 x64 官方 Pi/helper 实际执行，但不是原生 x86 性能/平台验收。夹具已修正模拟环境参数首项不同导致的进程漏检，并为异常退出显式记失败。
- **当前 pin（11-22）**：`manifest.go` 已升至官方 Pi **v1.6.0**（与 `resources/pi-engine/darwin.json`、`windows.json` 同版本，`scripts/pi-engine.test.cjs` 强制）；六个资产 hash/bytes 已核对，linux-x64 解包在现有 128MiB/300MiB 上限内（pi 117.6MiB，共 124.8MiB）。下面的远端实测记录基于当时的 v1.4.0，v1.6.0 尚未重跑远端验收。
- **链路已验**：固定官方 Pi v1.4.0 经应用 API 显式下载并校验；指纹核对/变更硬阻断、安装批准/复用、Provider 独立投放同意、目录/文件/CAS/穿越与 symlink 防护/Git diff、官方 Pi 远端工具与 Shell、历史续聊、停止；真实杀断 SSH→unknown 隔离且任务不落终态/阻止新任务→helper 清理 Pi→重连读取绑定回执→interrupted→恢复新 Run；离线不回退本地。历史 Mac→Mac 首版也已完整验收。
- **本轮修复**：官方 Linux arm64 `pi/pi` 为107260048字节，超过原100MiB单文件解包上限，已调至128MiB并保留总量300MiB/计数/路径/链接防护及回归；Unix-only flags 移入 `internal/safefile` 平台适配，Windows 全树交叉编译通过；Windows 本机信任库新增受保护 DACL 创建/owner-ACE-reparse 检查与 write-through 原子替换，不把 `chmod` 当 ACL。
- **原生 CI 入口**：Ubuntu/Windows job 构建后端并运行本机 trust/ACL/safefile 测试，推送后由 GitHub Actions 执行，运行结果单独核对。本机没有 Windows 原生运行环境，不以交叉编译冒称通过。Windows/Linux 整个桌面 App 的打包/安装/Computer Use 不随 SSH 核心改动宣称完成。
- **范围与前提**：Linux amd64/arm64 VPS 须提供 SSH exec、SFTP、POSIX shell、可执行私有目录及官方 Pi 兼容的系统 libc；本轮原生 Linux 基线为 Debian12/glibc2.36，musl/32-bit 不承诺。Git/项目工具缺失明确报错，不自动安装。网络、防火墙、账号及服务端策略仍会影响连通，不能保证任意主机都可连接。
- **仍未完成**：远端 Windows 文件/原生 Shell/Git 安全验收、真实 Debian 主机上的端口转发端到端验收、按 Browser scope 的 Electron 端口隔离、二进制 BrowserPreview、远端 sessions 定期清理、Leader→成员完整远端派工专门验收。主机信任、Provider 投放、Run 身份与 unknown 隔离合同均未放宽。

## 1. 推荐与非目标

**采用随 App 分发的共享 Go SSH/SFTP 内核 + 无调度权的最小 Go helper + 远端官方独立 Pi。** 客户端目标 macOS / Windows / Linux；远端目标 Linux / macOS / Windows。Electron/Chromium 与 Go/SQLite 留在本地，项目文件、Git、Shell、Pi 在选定远端；同一 UI、同一 Run 协议，不按平台另造产品。
- 单 Bot 与团队使用同一远程项目、现有任务/依赖/权限/用量合同；连接只是项目的一种位置，不建立“SSH 聊天”产品，不是把本地 `root_path` 改成 `ssh://` 或镜像后本地执行。
- 本地 Go/SQLite 是唯一身份、权限、队列、调度、Run 与终态权威；**官方独立 Pi 是唯一编码引擎**。helper 只执行明确命令、转发协议、约束文件访问和监督子进程；无 DB、队列、模型路由、派工、任务重试器或第二模型循环。
- **MVP 功能合同跨平台一致**：应用内 Host/指纹/认证、远端目录、单 Bot/团队、文件 CAS/Git/原生 Shell、手动 Dev 端口转发、本地 Browser。支持范围按远端能力定义，实测覆盖另列，不因客户端不是 Mac 就阻断 Linux VPS，也不把“Go 可编译”冒充全平台实机验收。基础路径不要求 WSL、Git Bash、Homebrew、Node/npm、OpenSSH 客户端或 Windows agent 服务。
- 远端仍须由管理员提供可达的 **SSH server（exec + SFTP subsystem）**、账号与可执行私有目录；这是服务端前提，不是要求客户端装 ssh。项目自己的 Git/编译器是显式工具能力，缺失只禁用相应操作，不借机安装一套外部运行环境。
- 不做完整 `ssh_config`、任意 ProxyCommand、GSSAPI/FIDO/交互 MFA、OAuth Provider、远程插件/MCP/Computer Use、无人值守断网续跑、远端调度后台、自动仓库镜像、自动项目依赖安装或完整终端。系统 SSH 至多为后续高级可选兼容后端，不是基础依赖或静默降级。
- SSH 加密仅保护传输。**远端同账号进程及管理员可读取 Run 配置、Provider 凭据、聊天、图片和项目；远端执行不是 OS 沙箱。** 不信任主机就不要投放凭据。

## 2. 参考源码：机制借鉴，不移植宿主

以下 PI-Desktop/OpenRemote-SSH 固定 commit 的源码证据沿用上一版，不重复广泛研究；PI-Desktop 是已有旧快照，**不称其为最新版本**。本次只补查 Go SSH/SFTP 能力、官方 Pi 同一固定发行矩阵和最小本地平台切口。未使用 Microsoft 闭源 Remote-SSH 作为开源证据。

| 来源 / 固定版本 / 许可证 | 精确源码与已核实机制 | BotsTeam 取舍 |
| --- | --- | --- |
| vastsa/PI-Desktop `79fb39b4524fed3542d325d7b6e0e62756feb76b`；[LICENSE:1–10](https://github.com/vastsa/PI-Desktop/blob/79fb39b4524fed3542d325d7b6e0e62756feb76b/LICENSE#L1-L10)，LGPLv3 | [ssh-transport.ts:118–160](https://github.com/vastsa/PI-Desktop/blob/79fb39b4524fed3542d325d7b6e0e62756feb76b/apps/desktop/electron/main/remote/ssh-transport.ts#L118-L160)：`assertSshArgument`、`sshCommonArgs`，系统 ssh、BatchMode、公钥/密码分支；使用 `accept-new` | 借阶段化连接/参数边界；**不照搬系统 ssh 必需依赖或自动接受新指纹** |
| 同上 | [ssh-askpass.ts:103–126](https://github.com/vastsa/PI-Desktop/blob/79fb39b4524fed3542d325d7b6e0e62756feb76b/apps/desktop/electron/main/remote/ssh-askpass.ts#L103-L126)：`createSshAskpass` 把密码写临时 0600 文件 | 不复制明文临时密码文件或 macOS askpass；改为 Go 内存认证与结构化 UI challenge |
| 同上 | [ssh-bootstrap.ts:274–387](https://github.com/vastsa/PI-Desktop/blob/79fb39b4524fed3542d325d7b6e0e62756feb76b/apps/desktop/electron/main/remote/ssh-bootstrap.ts#L274-L387)：探测远端平台→发行 SHA256→安装→loopback 转发→配对；[ssh-tunnel.ts:130–169](https://github.com/vastsa/PI-Desktop/blob/79fb39b4524fed3542d325d7b6e0e62756feb76b/apps/desktop/electron/main/remote/ssh-tunnel.ts#L130-L169)：`open` 单飞、失败清理 | 借阶段化进度、校验和失败清理；不采用远端 pi-host 配对服务器 |
| 同上 | [workspace-files.ts:9–32](https://github.com/vastsa/PI-Desktop/blob/79fb39b4524fed3542d325d7b6e0e62756feb76b/apps/pi-host/src/workspace-files.ts#L9-L32)：远端 realpath/stat 后做 list/read/diff/instructions；[app.ts:47–95](https://github.com/vastsa/PI-Desktop/blob/79fb39b4524fed3542d325d7b6e0e62756feb76b/apps/pi-host/src/app.ts#L47-L95)：`startPiHost` 建 RuntimeService、AgentHost、queueStore、PlanExecutionDispatcher | 证实其为真正远端执行架构，不只是 UI；**其远端队列/权限宿主不适合 BotsTeam 单权威边界**；源码 `ssh-bootstrap.ts:131–132` 还要求远端 Node ≥22，不照搬 |
| 同上 | [remote-host-connection.ts:217–249](https://github.com/vastsa/PI-Desktop/blob/79fb39b4524fed3542d325d7b6e0e62756feb76b/apps/desktop/electron/main/remote/remote-host-connection.ts#L217-L249)：generation fencing、掉线注销 backend、按 cursor 重建订阅 | 借 epoch 与只读恢复，不把重连理解成重放有副作用的任务 |
| jeanp413/open-remote-ssh `63b406e5806058e8df8421296011ad52de8ed95a`；[LICENSE.txt:1–21](https://github.com/jeanp413/open-remote-ssh/blob/63b406e5806058e8df8421296011ad52de8ed95a/LICENSE.txt#L1-L21)，MIT | [knownHosts.ts:205–249](https://github.com/jeanp413/open-remote-ssh/blob/63b406e5806058e8df8421296011ad52de8ed95a/src/ssh/knownHosts.ts#L205-L249)：`matchHostKey` 分 match/revoked/mismatch/unknown；[authResolver.ts:558–643](https://github.com/jeanp413/open-remote-ssh/blob/63b406e5806058e8df8421296011ad52de8ed95a/src/authResolver.ts#L558-L643)：首次与变更分开提示、存储读失败处理 | 借错误分层与双指纹比较；本方案更保守：变更硬阻断，不提供“更新并连接”，不继承其 accept 策略 |
| 同上 | [nativeClient.ts:78–128](https://github.com/jeanp413/open-remote-ssh/blob/63b406e5806058e8df8421296011ad52de8ed95a/src/ssh/nativeClient.ts#L78-L128)：ControlMaster/exec/forward 独立 argv；[authResolver.ts:241–268](https://github.com/jeanp413/open-remote-ssh/blob/63b406e5806058e8df8421296011ad52de8ed95a/src/authResolver.ts#L241-L268)：因 ssh2 不支持 GSSAPI 切 native | 该实现**不是所有连接都走 OpenSSH**；借错误分层，不引入 VS Code server、ControlMaster 或隐藏系统依赖 |

### 共享 Go 内核：能力证据与取舍
- 核对 `golang.org/x/crypto` **v0.45.0**：[client.go:189–220](https://github.com/golang/crypto/blob/v0.45.0/ssh/client.go#L189-L220) 提供 `HostKeyCallback(hostname, remote, key)`；[knownhosts.go:303–325,399–450](https://github.com/golang/crypto/blob/v0.45.0/ssh/knownhosts/knownhosts.go#L303-L325) 提供 unknown/mismatch `KeyError`、`RevokedError`、`New/Normalize/Line`；[keys.go:1233–1253](https://github.com/golang/crypto/blob/v0.45.0/ssh/keys.go#L1233-L1253) 提供 `ParsePrivateKey` / `ParsePrivateKeyWithPassphrase`；[tcpip.go:379–408,493](https://github.com/golang/crypto/blob/v0.45.0/ssh/tcpip.go#L379-L408) 可用 `DialContext` 建 SSH `direct-tcpip` channel。**库不解析完整 OpenSSH 配置，也不自动完成应用的信任持久化/UI/agent 发现。**
- 核对 `github.com/pkg/sftp` **v1.13.9**：[client.go:184–207](https://github.com/pkg/sftp/blob/v1.13.9/client.go#L184-L207) 在同一 `ssh.Client` 请求 SFTP；支持 Open/Read/Write/Stat/Lstat/ReadDir/RealPath/Rename。`PosixRename`、`File.Sync` 属可选服务端扩展（同文件 870、2155 行），不能假定 Windows 或任意 SFTP 服务端都有；SFTP 也不提供通用 Windows ACL / root-confined CAS 保证。
- 许可证：[x/crypto LICENSE](https://github.com/golang/crypto/blob/v0.45.0/LICENSE) 为 **BSD-3-Clause**；[pkg/sftp LICENSE](https://github.com/pkg/sftp/blob/v1.13.9/LICENSE) 为 **BSD-2-Clause**。未来分发须附版权/许可证及传递依赖清单。本次只核对源码，无新增 Go 依赖；这些版本是证据锚点，不是未来发布的安全版本承诺，实施须锁定安全审查后的版本。
- **推荐取舍**：多承担受限配置、跳板、agent 连接器与 OS 文件/进程适配，换来三平台一致的认证/host-key 结构化事件、无 askpass 文本解析、无需外部 ssh/sftp/scp。现有高级 OpenSSH 配置不会无损沿用；明确报“不支持”优于假兼容。基础功能不依赖 Unix socket / ControlMaster。

### 官方独立 Pi 发行与平台矩阵（资产存在 ≠ 可发布）
- 源码研究基线为 `badlogic/pi-mono` API 重定向到 `earendil-works/pi` 的固定 [v1.4.0](https://github.com/earendil-works/pi/releases/tag/v1.4.0)（2026-10-21），commit `4a080252f06caf63a525d7873c5d94d3c23887e0`。当时仅核对 API/[SHA256SUMS](https://github.com/earendil-works/pi/releases/download/v1.4.0/SHA256SUMS) 与源码；实施后已真实下载/运行 darwin-arm64、linux-arm64，以及模拟执行的 linux-x64，最新证据以第0节为准，不自动升级本地捆绑 Pi。
- [build-binaries.sh:108–159](https://github.com/earendil-works/pi/blob/4a080252f06caf63a525d7873c5d94d3c23887e0/scripts/build-binaries.sh#L108-L159) 明列六目标，`bun build --compile`，x64 baseline，Windows 输出 `pi.exe`；同架构 native helpers/WASM/theme 等随包。Windows 是 zip，Unix 是 tar.gz（165–174 行）；**不能只复制单个可执行文件或把 npm/PATH 包装当独立包**。

| OS / Go arch（Pi 名称） | 官方 v1.4.0 原生候选资产 / bytes | 客户端目标 | 远端目标与当前缺口 |
| --- | --- | --- | --- |
| macOS / arm64 | `pi-darwin-arm64.tar.gz` / 31,098,931 | 既有 App；连接 Mac/Linux 已验 | 支持；真实 SSH/RPC/文件/停止/断线回执已验 |
| macOS / amd64（x64） | `pi-darwin-x64.tar.gz` / 33,558,360 | SSH 核心可用，原生 App 未验 | 尚未开放，原生验收缺失 |
| Linux / amd64（x64） | `pi-linux-x64.tar.gz` / 42,645,744 | SSH 核心可用；原生桌面包未验 | 主要支持目标；amd64 模拟全链路通过，原生 x86 未验 |
| Linux / arm64 | `pi-linux-arm64.tar.gz` / 42,745,801 | 真实 Linux 后端连接 Linux 已验；桌面包未验 | 主要支持目标；Debian12/glibc2.36 原生全链路已验 |
| Windows / amd64（x64） | `pi-windows-x64.zip` / 45,136,547 | SSH 核心/本机 ACL 已适配；原生测试待 CI，桌面包未验 | 不支持，原生 Shell/文件/RPC 安全验收未完成 |
| Windows / arm64 | `pi-windows-arm64.zip` / 43,770,747 | SSH 核心可编译；原生测试/桌面包未验 | 发行有原生资产，但 BotsTeam 远端执行未开放 |
| 32-bit x86 / armv7、独立 musl 目标及其他 OS | 本次固定发行无对应专用资产 | 不开放/另立验收 | 发行缺口，不用 WSL、npm、Rosetta/x64 模拟器顶替 |

六平台 API digest 与 SHA256SUMS 本次逐项相等：
```text
darwin-arm64  79d9979d76a2a5adb7c28e27e9b44629928ccd0dc9fbb6ae7217860bd5e8be5d
darwin-x64    1bdefc9e1074c1de458ea9f2e43e6013ce49cd05326009b3de144037036585e2
linux-arm64   fa5829c7ef83ffeaebba015715c8306220f89b2aa8a00154efbba98dd5440156
linux-x64     f2e4e4329603223d03260cdb8bd5033dbdc1f73ba58ab8939db2e56546e115d2
windows-arm64 17ab17ee0e9088545c7dfa56d29490c45bd915425610b0db0cd937632f2df714
windows-x64   0f7256ea8bdac3af20012b94fdc1252a31cc6dc0d2f9b9eb539555d22e3e321b
```
- **Windows arm64 不能预设缺包，也不能仅见包名就宣称原生可用**：若最终兼容版本缺该资产，标 `native_asset_unavailable`；当前六目标的实际缺口是 BotsTeam 的发布清单、平台适配、Pi/RPC 集成和真机验收。（历史：当时本地捆绑 Pi 为 v1.3.0；现已统一为 v1.6.0 完整发行目录，见 `resources/pi-engine/BOTSTEAM.md`。）
- Windows Shell 要单独闸门：同 SHA [utils/shell.ts:80–138](https://github.com/earendil-works/pi/blob/4a080252f06caf63a525d7873c5d94d3c23887e0/packages/coding-agent/src/utils/shell.ts#L80-L138) 的 bash 路径仍找 Git Bash；但 [143–168](https://github.com/earendil-works/pi/blob/4a080252f06caf63a525d7873c5d94d3c23887e0/packages/coding-agent/src/utils/shell.ts#L143-L168) 和 [tools/powershell.ts:32–56](https://github.com/earendil-works/pi/blob/4a080252f06caf63a525d7873c5d94d3c23887e0/packages/coding-agent/src/core/tools/powershell.ts#L32-L56) 已有原生 PowerShell 工具，可回退系统 Windows PowerShell，不要求另装 PS7。[tools/index.ts:164–170](https://github.com/earendil-works/pi/blob/4a080252f06caf63a525d7873c5d94d3c23887e0/packages/coding-agent/src/core/tools/index.ts#L164-L170) 默认工具仍含 bash，故必须显式选择/授权映射 `powershell`、禁用 bash，并验启动/取消/输出编码；未通过就阻断，不让用户装 Git Bash 绕过。协议仍是同一 `shell` 能力，向模型/UI 明示方言，不翻译任意 bash 文本。

## 3. 真实接入点与组件图

| 当前代码（基线行号） | 当前事实 → 必需改动 |
| --- | --- |
| `internal/core/models.go:81–89,130–190` | Project 仅 `root_path`，Task/Run 已有真实身份 → 加显式 location 与执行快照，不复用路径字符串承载协议 |
| `internal/api/projects.go:14–26,39–72` | 本机 EvalSymlinks/Stat、按本地目录去重 → 按 location 分支；远程 resolve 在 helper 发生 |
| `internal/engine/lifecycle.go:92–133,206–218,288–375,377–428` | 本地目录、lane、Pi client、defer 清理后结算 → 提取执行目标/进程 transport；远端无清理确认不能走现有“本地进程已关闭即释放”路径 |
| `internal/engine/sessions.go:80–127,185–219` | 本地 SessionDir、同 Bot 并发回退、7 天回收 → SessionStore 分本地/远端；新 key 带 authority，回收前查 active/quarantine |
| `internal/piruntime/client.go:233–235,285,295–321` | 未分平台的 `Setpgid` / 负 PGID TERM/KILL → 提取 `ProcessSupervisor`（本地与 helper 共用实现合同），RPC codec/模型回读不变；关闭 SSH 不等于远端 Pi 退出 |
| `internal/permissions/broker.go:30–38,97–167` | Run 身份/冻结能力、Root 为本地路径 → Root 改成有类型 WorkspaceRef；远端 grant 要绑定 authority/root/epoch |
| `internal/api/runtime.go:119–205,276–335` | HTTP runtime 与本地 Lstat/allowedFile → 提取内部 Run dispatcher，支持受限 frame；不能直接把远端绝对路径送本机 Lstat |
| `internal/api/files.go:35–109,177–253` | os.Root、拒绝 symlink/特殊文件、512KiB、SHA256 冲突 → WorkspaceIO 适配；远端同合同，由 helper 执行根约束与 CAS |
| `resources/extensions/control.ts:39–40,64–109` | `BOTSTEAM_BRIDGE_URL/RUN_TOKEN` + fetch，原生工具 authorize/release → 远端 URL 指向 Run 的 helper loopback，不指向本地 8099；文件 CAS 与原生 Shell 方言映射需同一授权包装 |
| `internal/api/browser.go:73–161,191–210`；`browser_preview.go:19–34` | Go 推导 scope、Browser 在本地、静态预览读本地 → scope 纳入远端 authority；静态资源走 WorkspaceIO，不转成宿主 file:// |
| `web/projects.js:32–76`；`composer.js:35–55,88–98` | 原生本地选目录、底部 workspace 菜单 → 菜单加“连接 SSH…”；不要替换原本地选择器 |
| `web/workbench.js:101–129,179–181,439–440`；`desktop/main.cjs:147–165` | 现有原生 Browser / scoped guest 与选目录 IPC → 保留工作台；新增 Go 管理的转发元数据，main 不接管任务调度 |

```text
本地端：macOS / Windows / Linux               远端：Linux / macOS / Windows
┌ Electron · 同一三列工作台 ┐                 ┌ 项目原目录 / Git / 原生 Shell ┐
│ 本地 Chromium · scoped Browser │             └──────────▲────────────────┘
└────────────┬───────────────┘                            │
             │ Cookie + CSRF（仅本地）           官方独立 Pi（每 Run 一个）
┌────────────▼────────────────────┐                       ▲ stdio RPC
│ Go + SQLite：唯一控制面           │                       │
│ 身份 / 权限 / Task / Queue / Run │ ◀══ Go SSH channel ══▶│ 最小 Go helper
│ SSHManager / WorkspaceIO         │      多路受限帧         │ 文件 CAS / OS 路径
│ RuntimeFrameDispatcher           │ ── SFTP 安装 / 回读 ─▶ │ ProcessSupervisor
│ 内存 key signer / host callback  │                       │ Run loopback HTTP
└───────────┬─────────────────────┘                       └─────▲──────────┘
            └ 本地 loopback Dev 端口 ─ direct-tcpip ─ 远端 loopback Dev 服务
                  不开放 8099；不暴露宿主令牌；helper 无 DB/队列/模型路由
```

产品层仅提取 `ExecutionTransport`（启动/stdio/停止/清理确认）与 `WorkspaceIO`（resolve/list/read/CAS/diff/rules）；其下小适配器 `RemotePlatform`、`ProcessSupervisor` 和 `PrivateStorage` 隔离 OS 差异，不创建通用代理平台。SSHManager 持有 Go `ssh.Client` 的连接 epoch、session/SFTP/forward channels，不决定何时派工。

### SSH 跨平台 ≠ 整个 App 已跨平台：最小本地切口
| 已核对基线 | 最小切口 / 不顺手扩大范围 |
| --- | --- |
| `internal/piruntime/client.go:233–235,295–321`；`internal/plugins/manager.go:364–378` | 未按 OS 隔离的 PGID 代码会阻碍 Windows 编译/清理。Unix/Windows build-tag 实现 `ProcessSupervisor`，本地 Pi、helper 及未来插件共用；远程 MVP 禁用插件不等于可忽略其编译依赖 |
| `internal/computeruse/computeruse.go:93–97,117–150` | `/usr/bin/osascript` JXA、macOS TCC，非 darwin 已返回 Unsupported。保持平台能力闸门；Windows/Linux 本地 Computer Use 不随 SSH 项目承诺，远程项目所有平台均禁用；不借 SSH 顺手改写桌面自动化 |
| `desktop/main.cjs:80–85,120` | 资源路径仍固定 `BotsTeam-backend` / `pi-engine/pi`，需平台 manifest 选 `.exe`/原生资源；原生标题栏已有 darwin 分支可复用；同 UI/CDP 不另写 Windows 前端 |
| `scripts/build-app.sh:13–16,29–47`；`build-dmg.sh:22,47,105–113` | Mach-O、`.app/Contents`、codesign/plutil/DMG 均为 macOS 路线。未来平台发布器分 Windows/Linux 安装包、签名/资源定位/SQLite权限与升级回归；本次不改脚本、不构建 |
| `internal/api/projects.go:14–26,39–72`；`files.go:35–109` | 本地 filepath/目录权限不能处理异端路径；按 location 转 WorkspaceIO。本地 Windows 数据目录/ACL、路径规范化与文件替换同样需单独验收，不能把 0700 当 Windows 隐私保证 |

## 4. 体验：从工作目录进入，不新增 SSH 控制台

1. **入口**：输入底栏“工作目录 ▾”列出本地/SSH 最近项目，底部“添加本地文件夹…”、“连接 SSH…”；侧栏项目 `+` 复用相同菜单。Bot 单聊添加远程目录仍保留该 Bot/Direct 通道；有活动 Run 时不迁移其上下文，提示先结束；切换已有项目不停止后台工作。
2. **选 Host**：紧凑弹层显示别名、user@host:port、认证方式、远端 OS/arch 提示与上次状态；可添加 Host/用户/端口，不接受整段 ssh 命令。展示“内置 Go SSH · 密钥文件/内存解锁 · agent 可选”；平台是探测提示而非既定事实，不静默读取系统配置。
3. **身份确认**：结构化 host-key challenge 独立确认卡：实际目标、跳板、算法、完整 SHA256、“请通过可信渠道核对”；默认焦点取消。确认绑定 attempt/key，不把认证失败当首次指纹；密钥文件由本地原生选择器交给 Go 有界读取，口令一次性内存输入，不显示“保存密码”。
4. **准备环境**：验证主机 → 认证 → SFTP/平台与执行条件 → 用户确认安装计划 → SFTP 上传/读回 SHA256 → helper hello/Pi 协议检查。按实际阶段显示，不捏造百分比。显示本地/远端位置、安装路径、来源版本和兼容待验；失败停在对应阶段，不自动改走系统 SSH。
5. **选择远程目录**：从该账号远端 HOME 浏览、面包屑/绝对路径/只列目录；超时/空态/无权限明确。helper canonicalize 后确认，例如 Linux `/srv/work/atlas`、macOS `/Users/dev/Projects/atlas`、Windows `C:\Users\dev\Projects\atlas`；可“新建文件夹”（一级，见第10节），不 clone。特殊字符作为数据，不拼 shell。
6. **打开项目**：侧栏小 `SSH` 来源标；底栏 `SSH · dev-box /srv/work/atlas` 与连接点。首次为“每次询问”；“连接就绪”**不等于**“信任项目”。Bot 栏、Pipeline、工作台保持原位，不塞额外顶部工具栏。
7. **凭据披露**：首次运行前独立确认实际 Provider/端点及“仅将本 Run 必需密钥送到此主机”；可取消。只选目录不下发模型凭据。主机身份/Provider 变化重新确认；团队需列出各成员本轮会使用的 Provider，不能只确认 Leader。
8. **异常位置**：底栏提示连接，聊天中的一条状态卡提示受影响 Run；离线时可读历史/保留草稿，文件显示缓存与时间而非冒充最新。重连不清空聊天、不抢 Browser、不自动提交草稿。
9. **断开保护**：显示此连接所有项目的运行/排队数。默认“取消”；主动作“停止并断开”，需等全部清理确认。超时转“停止未确认”；危险次动作“仅关闭连接（远端可能仍运行）”须二次确认，仍保留隔离租约。不得显示“全部已停止”。

视觉：沿现有炭灰与低对比边界，仅 Bot 身份用紫/蓝/青；连接正常用小绿点，未知用琥珀，host key 变更用红色阻断卡。**紧凑成员栏 88px、常驻停止高 30px、查看与停止间距至少 10px**；1024px 保留侧栏与工作台，可纵向滚动。原型可选择本地 OS 与三种远端示例，但仍一套 UI、同一安全门；主题、键盘焦点、Escape、reduced-motion 保留。

## 5. 共享 SSH / SFTP bootstrap 的安全合同

### 配置子集、认证与 host key
- **应用 profile 是默认来源**：显式 `label,hostname,port,user,auth_method,identity_file_ref,remote_os_hint,remote_arch_hint,exec_shell_hint`，可选一个应用内 `jump_profile_id`。Host/DNS/IP/IPv6 独立解析；拒绝控制字符、命令/选项串，port 1–65535。不枚举用户 `.ssh`，不读取 Provider 配置作探测。
- 可选导入只解析用户明确选取的文本中 **单个字面 Host block + HostName/User/Port/一个 IdentityFile**；仅明确支持当前用户 `~/` 路径展开，其余 `%`/环境变量展开、通配/否定 Host、Include、Match、ProxyCommand、LocalCommand、RemoteCommand、自动转发、证书/GSSAPI 设置均拒绝并列明行号，不能静默忽略。`ProxyJump` 需显式转换为应用内单跳 profile 后逐台确认，MVP 不宣称链式跳板或完整 `ssh_config` 兼容，不调用 `ssh -G`。
- MVP 支持选取私钥文件（经验证的 OpenSSH/PEM 格式）和加密私钥口令，Go `ParsePrivateKey*` 内存解锁；口令错误可有限重试，未知格式/硬件密钥明确不支持。SSH password 可用同一内存 challenge；keyboard-interactive/MFA 后续另立合同。不要求先启动/解锁 agent；可选 Unix agent socket 或 Windows OpenSSH agent named-pipe 连接器逐平台验收，**Windows 服务未开启不影响密钥文件登录**。不转发 agent。
- profile 仅存文件引用/认证类型；私钥字节与 signer 只进受限生命周期内存，不上传私钥、不写 askpass/明文临时文件、不进入 argv/URL/日志/SSE/历史。经成功认证的密码/口令现在按用户选择的自然体验自动安全保存于本机系统保护的加密存储，不可用时仅保留当前 App 会话；详见 [SSH credentials](ssh-credentials.md)。主机指纹核验前不读取保存的密码，失败不覆盖旧项，设置可删除。原始密钥文件留在用户原位置。Go GC/OS swap/crash dump 无法保证彻底内存擦除，不能承诺抗本机管理员。
- **结构化信任**：Go handshake 的 `HostKeyCallback` 先查应用私有 known_hosts/pin，`KeyError.Want=[]` 才是 unknown、非空为 mismatch，`RevokedError` 硬阻断；文件缺失须有明确首次初始化状态，读取/解析失败不可当未知。callback 发 `{challenge_id,attempt_id,hop,target,algorithm,fingerprint,known_fingerprints,expires_at}` 给本地 UI 并有界等待，不解析 stderr/askpass 文本，不信 helper 自报指纹。
- 首次确认绑定实际目标/端口/hop/key 与连接 attempt，超时/取消撤销；原子写应用信任记录成功才继续该 key 握手。保存失败不降级为临时信任；后续握手校验真实 key 与应用 pin。应用不写系统 known_hosts；用户显式导入的信任文件只读验证，冲突一律阻断，删除文件也不能清掉既有 authority pin。
- key 变更/revoked：显示旧/新完整指纹、来源和目标，禁止“仍然连接”/自动更新；管理员独立核验后的专门信任管理操作有审计与 trust_revision，新 epoch 不继承旧 Run 凭据批准。多算法按明确批准 key 集合处理，不因协商新算法自动扩 pin；HostKeyAlias/主机证书/CA 尚未验的变体拒绝。
- 应用内单跳以第一段 Go SSH 的 `direct-tcpip` 承载下一次握手，两段各自验证 host key、各自认证、各自超时/指纹卡，不把最终密钥口令交给跳板；不让任意模型指定跳板。禁用 agent/X11 转发、PTY、任意本地程序与远程配置命令。不存在 `InsecureIgnoreHostKey` 或默认 accept-new 分支。
- 系统 SSH 如后续开放，入口标“高级兼容（需自行提供）”，独立 capability/信任/进程清理验收；若不能满足同一 host-key、秘密与清理边界就不开放。基础路线不因其缺失失败，不复用 ControlMaster 或 macOS askpass。

### 不依赖 POSIX 工具链的探测与安装
1. **先选小适配器，再确认真实目标**：profile 的 OS/arch/default-shell 提示只用于选择固定探测/启动模板；SSH banner、SFTP path 不能证明 OS。`RemotePlatform` 集中处理 POSIX shell、Windows cmd、Windows PowerShell 的不同 quoting/编码规则；不做任意通用 shell 探测。可用服务器原生内建探测，最终以带 nonce 的原生 helper hello 校验 OS/arch/用户/路径/能力；不匹配即中止，未知 shell 明确 unsupported。
2. **安装位置**：当前 Unix 默认 `${HOME}/.botsteam-remote/`；新增主机按用户名建议 Linux `/home/<user>`（root 为 `/root`）、macOS `/Users/<user>`（root 为 `/var/root`），高级设置保留显式 native/SFTP 自定义映射。目录浏览从远端账号实际 HOME 开始，不使用本地环境变量或强制 `/`。缺失的最后一级私有目录仅在安装计划获批后创建为0700，父目录须存在且 canonical、无链接、不可被其它账号写入；已有不安全目录拒绝，不自动改权限。`release-<manifest-hash>/` 并存，无 sudo/提权/服务注册，不覆盖活动 Run。Windows 远端当前仍不支持，后续原生路径/ACL 设计另验。详见 [轻量手机与远程连接](mobile-connection.md)。
3. **私有 staging 是安全前置**：SFTP 创建随机独占 staging，拒绝已有链接/特殊文件；Unix 校验 owner/mode，Windows 用受控原生 ACL 探测/设置验证当前 SID、必要 SYSTEM/管理员与非宽泛写权限，不用 chmod(0700) 假代 DACL。SFTP 协议不提供足够 ACL 证据时，由固定 Windows 原生适配步骤建立/核验；不能证明私有目录、HOME 可执行或受管策略允许就停止，尚不投放秘密。无需用户另装 ACL 工具。
4. **SFTP 上传与读回校验**：本地验证随签名 App 固定的 manifest 与官方完整 Pi 归档/helper；通过同一 SSH client 的 SFTP 上传，关闭写句柄，再以有界流读回每个工件，在本地 Go 计算 SHA256 比对。缺少服务端 hash 扩展不影响；不要求远端 `sh/uname/sha256sum/curl/tar/scp`。初始 helper 验证后从不可被非授权账号改写的 staging 启动，再用 Go 安全解包/验证完整资源并发布 ready marker；SHA256 不能防同账号/root 恶意换包，这与既定信任边界一致。
5. **exec 是字符串而非 argv**：SSH exec 仍可能由服务端默认 shell 解析。本地 Go 不调用 `sh -c`；远端仅发送适配器产生的固定探测/启动命令，工件路径/摘要来自受控安装计划，按 POSIX/cmd/PowerShell **分别**引用，不共用单引号函数、不直接插入用户路径。项目路径、文本、模型配置、认证数据一律在 helper 启动后走长度有界 stdin 帧；无法安全表达的安装路径/默认 shell 返回明确错误。Windows cmd 的 `% ! ^ &` 与 PowerShell 的反引号/引号、UTF-16/UTF-8 必须单列验收；PowerShell 是 OS 原生适配，不要求外部 PS7。
6. **文件原子性不是 SFTP 默认承诺**：协商 `posix-rename`/fsync 等扩展；缺失时由已验 helper 用目标 OS 原语完成验后发布（Unix rename+fsync；Windows 关闭句柄后原子替换/FlushFileBuffers 等），不伪造 Rename 的跨 OS 等价语义。解包拒绝绝对/逃逸路径、symlink/hardlink/reparse、设备/ADS、大小写碰撞、压缩炸弹；zip 与 tar.gz 均用 Go reader，不依赖外部解包器。失败只删本次临时资产，不碰项目。
7. manifest 至少含 `os,arch,os_min,libc_min,kernel_min,pi_version,pi_asset_url,pi_sha256,helper_sha256,extension_sha256,protocol_major,rpc_features,shell_kind,archive_format,size_limits`。HTTPS checksum 与包同源不是独立签名；清单随签名 App 固定，更新必须验证签名清单。native PE/Mach-O/ELF 架构、随包资源、执行策略/签名与安全软件阻断逐目标检验，不用模拟器绕过。
8. helper 启动后无 prompt 执行固定 `pi --version` / RPC 探测，核验 flags、扩展加载、模型设置回读、文件工具、Windows powershell 授权映射、abort/事件/统计；**不调用真实模型**。v1.4.0 只是候选，libc/最低 OS、TS 扩展/图片资源兼容尚未证明；没有证据就不显示真实 ready。卸载只清 App 所属且无 active/unknown 的版本，断开不卸载。

## 6. Runtime 回传：不是把 8099 反向转发

**选定方案：SSH stdio 多路帧 + 远端每 Run 专用 loopback HTTP 适配器。** 保留扩展目前的 fetch 形状，减少对 Pi 协议的侵入；无需另起 Node 服务。
1. Go 在本地创建 Run、冻结能力/项目授权快照，生成随机 `remote_cap`；只把它和必须配置通过已验证 SSH 帧发送。原 Broker token、UI Cookie、CSRF、Electron host Bearer 均不出本地端。
2. helper 给该 Run 开 `127.0.0.1:随机端口`（不是 0.0.0.0），设置远端 Pi 的 `BOTSTEAM_BRIDGE_URL` 与仅该 Run 的 `BOTSTEAM_RUN_TOKEN=remote_cap`。同机其他用户无 cap 不可调用；root/同账号不在隔离保证内。
3. 监听器只接受 POST `authorize/release/tool/browser/FileRead/FileApply` 及明确的文件内容分块路由，不代理任意 URL，不支持 CONNECT/重定向；`tool` 名单由本地冻结：todo、受限记忆/skill、真实 Leader 的委派/结果、BrowserPreview 等。禁用 catalog/plugin/MCP/Computer Use；保留 128KiB 工具参数上限，文件传输总文本仍 ≤512KiB，分块重组后只消费一次匹配内容 hash 的 grant，图片结果另有总量/分块上限。
4. helper 把调用变成 `{v,epoch,run_handle,request_id,kind,body}`；本地连接注册表把 handle 映射为实际 task/run/Bot/project，不接受远端覆写身份、scope、policy。帧大小/并发数/速率/超时有界，stderr 仅诊断；Pi RPC 与 runtime 回调分独立逻辑通道，不能因等待授权锁住 RPC/停止/心跳读取循环。
5. 本地 `RuntimeFrameDispatcher` 直接调用提取后的内部服务与 Broker，**不通过 HTTP 转发整个 serveRuntime，更不访问任意本机 API**。每次检查 current epoch、expected Run、冻结 tool allowlist、真实 Leader 身份与授权撤销；远端能请求授权，不能自己批准。
6. `request_id + body_hash` 去重，同 ID 不同内容拒绝；写入/委派单次投递，取消/超时返回 uncertain，不自动重发。授权 grant 还绑定 call_id、操作摘要、相对路径/版本与短 TTL，仅可消费一次；release 只能释放本 Run 的 call，不得释放别人的 lease。
7. 断线/取消立即撤销 cap、拒绝新调用、取消待审批；helper HTTP 失败关闭，不退回无授权 Pi。重连只允许探测/清理旧 Run，不给旧 epoch 补发授权、Shell 或 prompt。清理完成后删除该 listener、私密配置与扩展副本。
8. 文件包装复用**同一逐 Run loopback HTTP** 的严格 `FileRead/FileApply` 路由，不再必需 Unix socket；可选 pipe 必须同时实现 Unix UDS 与 Windows named pipe/ACL，不能只写 UDS 后声称跨平台。helper 只接受该 Run cap，并消费从本地授权响应中记住的一次性 grant（Run/epoch/call/path/version/content hash/TTL 须相符）；不能让 HTTP 调用者自带“已授权”布尔值。UI WorkspaceIO 同走 helper 文件执行器；官方 Pi 仍掌握模型工具循环，不增加宿主模型代理。
9. 握手先交换固定 magic、协议 major 与 attempt nonce；远端登录 banner 只允许有界前导诊断，不能被当 RPC 执行。帧 reader 单独排空，回调在有界 worker 中处理；协议错配/超额输出直接失败，不靠正则从任意 Shell 输出猜“成功”。

## 7. 连接状态与 Run 状态必须独立

```text
Connection: disconnected → verifying → awaiting_host_key → authenticating
          → checking → awaiting_install → installing → ready
ready → lost → reconnecting → reconciling → ready
任意阶段 → error；key_mismatch/revoked → blocked（不能自动重试）
用户断开：ready → disconnecting → disconnected（仍可能有 unknown Run）

Run execution: queued → preparing → starting → running / waiting_permission / waiting_children
                                  → stopping → cleanup_pending → terminal
               连接丢失/回执丢失 → unknown → reconciling → cleanup_pending / unknown
Terminal 仍使用 settled/failed/aborted；Task 仍使用现有终态语义。
```

- `connection=ready` 可同时有 `run=unknown`；UI 显示“连接已恢复 · 1 个运行待核实”，不变成“正在继续”。只读文件可恢复，冲突工作区新执行仍阻塞。
- helper 每 5s 接收心跳，建议 20s 未收到或 SSH EOF 时停止接纳请求，通过 `ProcessSupervisor` 执行 Pi abort→宽限→终止进程树→wait/event drain；时限须逐 OS 实测。Unix 使用私有进程组 TERM/KILL，不把 HUP 当跨平台保证；Windows 在恢复执行前把挂起创建的进程加入 Job Object，禁止 breakaway、设置 kill-on-close，核对进程/Job 完成与继承，不使用 `taskkill` 外部命令冒充监督。Job 分配/嵌套限制失败则不启动 Run。
- 不驻留独立调度服务；仅有界 receipt `{run,epoch,host_boot_identity,process_creation_identity,supervisor_instance,run_nonce,exit,cleanup}`，Unix 用 boot/starttime（macOS 不照抄 Linux `/proc`），Windows 用 boot/process creation time 与 Job 监督实例，不保存第二份任务权威。证明不了所有受监督子进程退出就 unknown；Unix setsid 逃组、Windows 外部服务/计划任务等逃逸副作用不受此监督保证，不冒充 OS 沙箱或回滚。
- 掉线后本地立即未知，冻结该 authority 的受影响队列与依赖；取消意图先落本地 DB，超时“停止未确认”。helper 崩溃/断电/Job handle 遗留时不能单靠 SSH close/PID/心跳过期宣称清理完成。
- 重连新 epoch，只读核对 host/boot/root 与旧 receipt；若旧 supervisor 仍在，经受保护的本地控制 endpoint（逐实例 loopback+内存能力，或 Unix UDS/Windows named pipe+原生访问控制）做 fenced stop。endpoint 仅接纳本地 Go 发来的有权 Run 请求；不凭可伪造 PID 文件杀进程，匹配创建时间/实例/run nonce，无法证明归属则管理员核查。
- 旧 Run 没有退出/清理证据就保留本地持久 quarantine 和工作区租约（含跨 App 重启）；不让取消 timeout 的 defer 释放。保留占用用量/执行位的未知标记，不谎报闲置；确认无进程后将中断任务结算为 interrupted/failed，明确停止者为 cancelled/aborted。输出/用量不全标 partial。
- 只有实际 event drain、清理 receipt、终态事务完成后释放租约；旧 epoch/迟到事件不能改变已结算结果。必要的“管理员已外部清理”人工解除为高风险审计动作，不是“忽略错误”按钮，也不声明副作用被撤销。
- **后台自动对账（11-23）**：`internal/api/remote_reconcile.go` 随后端常驻，发现 `unknown`（或 legacy cleaned+本地未结）执行即按 3s/10s/30s/1m/2m/5m（之后每 5 分钟）退避，只用已保存凭据重连同一 authority（新指纹/首次安装/需密码不自动处理，仍走面板），读取 helper 心跳超时后落盘的绑定回执；仅 confirmed 回执清隔离，不重放命令。无需用户打开 SSH 面板。
- **已结算回合保留真实结果**：模型回合已正常结束、仅卡在清理回执时，终态（完整回复/交接/状态）存入 `remote_executions.settled_json`；回执确认或人工确认后按真实结果 completed/failed 落库，下游依赖与 Leader 照常继续。未结束的回合仍为 interrupted+WIP。Leader yield 后断线仍按 interrupted 处理（未改）。
- **每轮每 Bot 一个停止入口**：冻结该 Bot 全部未结束 task + observed `expected_run_id`，现有人工派发暂停、部分失败与下游阻塞不变；Pipeline 只查看。停止 frontend 不停止独立 backend；断开共享 Host 则须列出所有受影响项目。
- 重连最多有界退避（如 1/2/5s，之后手动）；只重做连接/只读探测。新请求“继续”重新检查文件、权限和依赖，不复活旧 Pi；排队项也需清理确认后显式“恢复队列”，防止重连突然开工。

**已实现：断线提示与重连（2026-11）**：
- 任务因 SSH 不可达而失败时，摘要固定以 `SSH not connected: <原因>` 开头（`engine.RemoteOfflineSummaryPrefix`），不再是笼统的“Execution failed before a final result”。远端项目里这类任务卡（以及 `[WIP] The remote connection was lost…`）下方常驻「重新连接 SSH · 继续」，文件面板离线态也有「重新连接 SSH」。
- `POST /api/ssh/reconnect {project_id}`：按项目的 authority 找到指纹已固定的已保存主机，**只用已有凭据**重连（app 密钥 / 保存的密码 / 本会话内存）。结果：200 `ready`；409 `needs_credential`（附 `profile_id`，前端打开该主机的密码框）；409 `needs_decision`（新指纹或**首次**安装 helper，前端打开连接详情，**不代为批准**）；502 `offline`。同一 authority 单飞，失败 20s 冷却（用户点按钮时跳过冷却）。
- **helper 升级自动放行（2026-11）**：App 更新后 helper 哈希变化，若该已固定指纹主机的私有安装目录已存在且已有本 App 先前的 `release-*` 目录（`InstallPlan.Upgrade`），重连自动批准，只在旁边新建经 SFTP 回读校验的新 release，不覆盖、不删除旧版本；安装目录缺失（首次安装）、新指纹、需要密码仍停下交给用户。单次重连上限 150s，覆盖 Manager 2 分钟连接预算（含约 8MB helper 上传）。
- **短暂断网重试**：仅 `SSH TCP connection failed` 在同一次重连内等 2s、5s 再试，最多 3 次；凭据/指纹/安装决定不重试。
- 自动重连**只在任务执行时**发生（`api.WithReconnect` 标记 ctx：`RemoteWorkspace` 打开、远端 Run 启动）；文件列表等 UI 读取保持快速失败、显示离线。重连成功不重放旧任务，用户点「继续」才开新请求。

**已实现：免密登录（2026-11）**：类似 `ssh-copy-id`，但用 App 自己的密钥。
- 入口：设置 → Remote SSH → 已连接的**密码**主机 →「设置免密登录」（`POST /api/ssh/connections/{id}/setup-key {profile_id, profile_revision}`）。
- 流程：生成 ed25519（`<数据目录>/keys/<profileID>_ed25519`，0600，目录 0700），用 32 字节随机口令加密，口令存系统保护的加密存储（scope `ssh-key-passphrase` + 密钥路径）；存储不可用时退回未加密 0600 并在 UI 明示。经**已验证指纹**的现有连接以 `sh -c` + stdin 追加一行到远端 `~/.ssh/authorized_keys`（缺失时创建 0700/0600；已有文件不改权限、补换行；幂等 `added`/`present`；只接受单行 ssh-ed25519）。随后**仅用密钥**、仅接受已固定指纹做一次新登录验证，成功才把 profile 改为 `auth_method=key`，并删除保存的登录密码。失败则 profile 保持密码登录。
- 撤销：删除远端 `authorized_keys` 中以 ` botsteam-<profileID>` 结尾的那一行；本机删除密钥文件或把主机改回密码登录。“删除密码…”会同时删掉密钥口令，此后需改回密码登录再重新设置。Windows 目标暂不支持。

## 8. 文件、规则、历史与租约

- `WorkspaceRef={kind,authority_id,remote_os,path_flavor,canonical_root,root_identity}`；authority 关联已验证 host key、有效 user/port 与 install identity。Unix root identity 用设备/文件 ID，Windows 用 volume identity/file ID 与规范化句柄路径；不能只按别名去重或把同名 `/srv/app` 合并。改主机/目录新建项目，不搬旧历史。
- 远端路径在**远端 helper** 解析与约束，客户端不能用本机 `filepath.Clean/IsAbs/Rel` 解释异端路径。协议传结构化 volume/root + 相对组件，UI 展示原生路径；Windows 区分 `C:\...` 与驱动器相对 `C:...`，拒绝后者、设备命名空间、ADS、保留设备名、尾点/空格歧义。UNC 明确识别为 share 根，**MVP 默认拒绝 UNC/网络卷**，待 share identity/ACL/原子替换验收后单独开放，不误当本地盘或偷偷变为网络凭据请求。
- 大小写/Unicode 比较依据远端卷及目录真实语义，不能一概对 Windows/macOS lowercase；Windows case-sensitive directory、8.3 别名、junction/reparse point、macOS 规范化需句柄身份去重。租约按 authority + 规范身份/组件的父子重叠，不按原始字符串前缀；同一 Leader 回合独立成员仍并行，文件归属仍逐 Run。helper owner lock 只校验本地租约、不调度，旧 owner 未证明退出不偷锁，外部 Shell 不受锁约束。
- UI 与 Pi read/write/edit 共用 root-confined helper API：拒绝 `..`、symlink/reparse/junction 组件、特殊文件、helper 私有根；保留 512KiB 文本限制。Unix dirfd/no-follow 与 Windows no-follow 句柄/最终路径/文件 ID 校验处理根替换竞态，不把 RealPath+字符串前缀当安全边界。Pi 受控扩展保留工具名/形状，读返回 version，写/edit 带 expected_version；**只改 authorize 的 Lstat 不足以提供 CAS**。
- 版本变化返回 409，草稿保留、提供重读/比较，不自动覆盖/重放。helper 串行自身 CAS，Unix 临时文件+fsync+rename，Windows 同卷临时文件/原生 flush/replace、保持目标 DACL；文件占用/杀软/ACL 拒绝明确失败。0700/0600 仅 Unix，Windows `PrivateStorage` 必须建立并验证限制性 DACL；外部非协作编辑仍可竞争，不宣称任意 Shell 事务保证。
- Git 状态/diff 在远端读取；沿现有 cat-file HEAD 基线与禁用 hooks/textconv/external diff/fsmonitor 的思路，不让网页文件预览执行仓库脚本。Shell 改动继续标“未逐路径追踪”，不能拿 Git 当前状态冒充历史 changed_files。
- Run 启动前从远端根快照 `AGENTS.md/AGENTS.override.md/SYSTEM.md/APPEND_SYSTEM.md`，每文件 ≤64KiB，记录 hash/root identity，放任务消息而非动态 system；不发现深层规则，不热加载、不自动修改。启动读取失败就阻塞，不能沿用未知旧快照；规则全删显式 `[]`。运行时原生 edit/write 拒绝修改规则，Shell 仍按授权而非 OS 沙箱限制。
- Pi 持久历史留远端私有 `sessions/<key>/`；本地 SQLite 保存摘要/事件/checkpoint 引用与 hashes，不默认镜像完整 JSONL。key 推荐 `v2(authority_id,root_identity,project_id,conversation_or_direct_generation,Bot_id,Provider_id,endpoint_identity,model_id)`；不要将 secret 纳入 key。
- 同 Bot 并发继续独占一个持久会话，其余用私有 task session；不为缓存串行，不合并并行 JSONL、不继承父 Bot。直到退出/排空/结算才释放；审查门全新。闲置 7 天回收只在联网核验后执行，active/unknown 的历史不删。
- 历史缺失/损坏/版本不兼容显示“完整 Pi 历史不可续用”；用户可用本地交接摘要新建请求，但不得称为恢复原历史。上轮文件仍留原地；缓存命中与最终用量不保证，缺基线/断线计数仍标 unknown/partial。

## 9. Provider、配置与工具所在位置

| 数据/工具 | MVP 位置与能力 |
| --- | --- |
| SSH 私钥/agent/known_hosts | 私钥原文件由用户保管，Go 内存读取/解锁；认证成功的密码/口令由桌面系统保护的加密存储自动保存，缺安全存储则仅会话内存；不转发 agent，应用私有信任记录不改系统文件，profile 无 secret |
| Provider 配置 | 本地唯一配置来源；只投放当前 Run 所选 Provider 的最小 endpoint/model/auth/settings 与批准 env allowlist，不整体复制 agentDir/auth.json/所有环境。远端不可达的 localhost Provider 报错，不反向开放本机 Provider/API |
| 临时配置与秘密 | 非秘密配置/扩展可在逐 Run 私有目录落盘（Unix 0700/0600；Windows 限制性 DACL），secret/cap 经 SSH 帧进入 helper 内存，再用官方 Pi 已验环境变量/受控内存通道交付；不把密码/API key 写临时 auth.json/脚本/argv/事件。要求文件型秘密且无安全通道的 Provider 暂不支持；不因此改成第二模型路由。子进程环境/会话可能被同账号/root 读取，无法保证聊天工具输出不留秘密；清理目录不承诺安全擦除，建议短期可撤销 key，OAuth/刷新 token 暂不支持 |
| Pi/Shell/Git | 远端 OS 账号；官方完整原生 Pi 包，不走 PATH/npm。Unix Shell 与 Windows PowerShell 按冻结能力显式选择，不能把 bash 文本直接当 PowerShell；cmd 仅经独立已验适配开放。Git/项目编译器缺失报告对应能力不可用。Shell 继承 SSH 用户 HOME/登录 PATH/工具链变量（见第10节“权限与运行环境”）；禁远端隐式全局/项目扩展/MCP/skills/环境秘密，隔离 flags 与旧 `.pi/commands` 风险仍须阻断 |
| 记忆/skills/todo/派工 | 通过受限通道回本地现有服务，依真实 Run 绑定；skill 可以读取文字，但工具不支持时明确不可执行 |
| Browser / BrowserPreview | 仍为本地 Chromium。只有启用 Browser 能力且授权后才允许；页面/截图返回远端 Pi，首次披露此数据位置。不把本地桌面授权一并授予 |
| Computer Use / 插件 / MCP | **远程项目 MVP 全部不注册、后端拒绝**，包括现有本机 Computer Use 与本机插件/MCP；本地项目不受影响。后续须逐项声明 local/remote、独立授权、远端包兼容与进程清理，不能自动复制本机可执行路径 |

## 10. Browser 与端口转发

**权限与运行环境（2026-11）**：
- 新文件权限为 `0666 &^ umask`（Debian 默认 0644，与本地应用一致），不再固定 0600；已有文件保留原权限位与属组（`fchown` 尽力保持）。**他人拥有但 SSH 用户可写的共享文件改为原地写**，属主/属组/inode/硬链接不变，避免原子替换把属主改成 SSH 用户；仍校验同一 inode 与内容版本。新目录 `0755 &^ umask`。
- OS 拒绝（EACCES/EPERM/EROFS）统一报 `permission denied for the SSH user`（API 403），不再误报“路径越界”；链接与特殊文件仍是越界。
- Pi Run 环境按本地 `desktop/shell-path.cjs` 做法：真实 `HOME`、`USER/LOGNAME/SHELL`，登录 shell（`$SHELL -ilc`，有界 5s/64KiB，超时杀进程组）探测的 `PATH` 与工具链白名单（`JAVA_HOME/ANDROID_HOME/ANDROID_SDK_ROOT/ANDROID_NDK_HOME/GOPATH/GOROOT/NVM_DIR/…/GRADLE_USER_HOME`，仅绝对路径），合并系统 PATH，丢弃相对项。`PI_CODING_AGENT_DIR`、`TMPDIR` 仍为逐 Run 私有目录，Pi 仍禁用扩展/MCP/skills/上下文发现；Git 基线 plumbing 仍用隔离环境。效果：`~/.gitconfig`、`~/.ssh`、Gradle/npm 缓存、`/usr/local/go/bin`、nvm 与 Android SDK 与 SSH 登录时一致。不导入秘密类环境变量。
- Git 基线 plumbing 对所选根追加 `-c safe.directory=<root>`：他人拥有的共享仓库不再因 dubious ownership 失去 Diff 基线（只跑 rev-parse/cat-file，hooks/fsmonitor 已禁用）。
- 已在 Debian 13 容器以非 root（uid1000，umask 022/002）跑 remotessh 全包，并实测 uid2000 拥有的仓库基线与组可写共享文件编辑后属主/组/权限/inode 不变；非真实 VPS。

**文件夹（2026-11）**：远端目录选择器提供“新建文件夹”（`POST /api/ssh/connections/{id}/directories/create`，只在当前目录下建一级，拒绝路径分隔符、已存在项与 helper 私有目录），对应本地系统选择器的“新建文件夹”。Agent `write` 新文件（`expected_version=missing`）时与本地 write 一样自动创建缺失的父目录：逐级 `mkdirat` 后再以 `O_NOFOLLOW` 打开，链接/文件冒充目录仍拒绝，版本冲突不建任何目录。

**下载到本机（2026-11）**：远程项目的文件面板每个文件可“下载”，面板头可“下载整个项目（zip）”；点开二进制/超 512 KiB 的文件会改为询问是否下载（文件列表也因此列出大文件）。`GET /api/files/download?project_id=&path=[&folder=1][&check=1]`：`check=1` 只预检并返回 `{name, files, bytes}`，错误留在 App 内，用户确认后再取正文。helper 新增 `read_chunk`（每段 ≤512 KiB 原始字节，沿用 `O_NOFOLLOW` 根内逐级打开，只读普通文件；每段核对 dev/inode/size/mtime，变化即中止下载）。文件夹按 zip 流式输出：保留权限位（`gradlew` 等仍可执行），已压缩格式 Store；与文件面板同样跳过 `.git`、`.env*`、密钥/凭据，另跳过依赖目录（`node_modules`、`.venv`、`.gradle` 等）；上限 20000 个文件 / 2 GiB，超限在开始前给出 413。Electron 只放行本 App 源的 `/api/files/download` 下载，不预设路径，由系统保存对话框选位置，完成后通知可点开 Finder；其它下载仍全部拒绝。旧 helper 不认识 `read_chunk` 时返回“需重连以重装远端组件”（409）。

**Bot 读远端图片（2026-11）**：SSH `read` 遇到 `.png/.jpg/.jpeg/.gif/.webp` 时复用同一 `read_chunk` 读完整原始字节（≤20 MiB），按文件签名和结尾标记（PNG IEND、JPEG EOI、GIF trailer、WebP RIFF 长度）校验后返回 `image_base64`；本地扩展再用 Pi 导出的 `resizeImage` 解码并缩放（与本地原生 read 相同上限），模型无 image 输入则明确报错不发送。此前 Bot 只能经 Shell `base64` 绕道，而 Shell 输出只保留前 128 KiB，截断的 PNG 进入会话后上游返回 400 “Could not process image”，且之后每次请求都失败。扩展另有 `attachImageGuard`：`tool_result` 在图片进入历史前、`context` 在每次请求前做同样的结构校验，纠正错标的 MIME，把不可用的图片换成简短说明（不缩放，Computer Use/Browser 截图坐标不变），旧会话里已有的坏图也随之自愈。上游图片错误归类为 `image_invalid`，并解析 Pi 的 `400 {json}` 错误格式。

**已实现（2026-11）**：没有单独的“端口”面板，入口就是工作台地址栏和 Agent 的 `Browser` 工具。
- 远程项目里 `http(s)://localhost|127.x|[::1]:PORT` 一律表示 **SSH 主机**的 `127.0.0.1:PORT`。工作台导航前调 `POST /api/browser/forward`（UI 认证 + CSRF，仅远程项目、仅 loopback URL）；Agent 的 `Browser navigate` 在 Browser 授权**通过之后**由 Go 自动建立转发并改写 URL。其他 URL 不变，本地项目不受影响。
- 本地端优先使用**同一端口号**，让绝对重定向、CORS Origin、HMR 地址保持一致；若本机 `127.0.0.1`/`::1` 上该端口已有服务则改用随机端口，**绝不遮蔽本机服务**。转发失败（未连接、端口满、远端 8099）直接报错，不回退到本机 localhost。
- 转发按 连接/项目/远端端口 复用，生命周期跟随 SSH 连接（不随单次请求结束）；断线或新 epoch 即释放，重连后再次导航自动重建。每连接最多 16 个，单 TCP 连接仍有 30 分钟/256MiB 上限（HMR WebSocket 会自动重连）。
- 与下文原设计的差异：`browser_scope` 只作元数据，**未实现**“其他 scope guest 禁止访问 forward URL”；loopback listener 对本机其他进程本就不形成认证隔离。Agent 启动的 Dev 服务随 Run 进程组清理，需要在同一 Run 内检查；长期预览请在远端用 tmux/systemd 自行启动。

- 工作台轻量“端口”入口，不加全局 SSH 顶栏。用户输入远端 1–65535，目标仅 `127.0.0.1`；本地随机 loopback listener，禁 0.0.0.0、SOCKS、任意 LAN、反向转发及把本地 8099 当入口。不自动扫描或转发日志中端口。
- Go 创建 `{forward_id,authority_id,project_id,browser_scope,connection_epoch,remote_port,local_port}`；scope 从真实 conversation/direct generation/根任务推导。本地 `net.Listen("tcp", "127.0.0.1:0")` 接受连接后，用已验证 `ssh.Client` 的 `DialContext(ctx, "tcp", target)`（target 固定为 `127.0.0.1:<remote_port>`）建 **direct-tcpip channel**，限并发/字节/时间、取消双向复制；服务端拒绝转发即失败，不依赖 `ssh -L` 或 ControlMaster。监听成功与远端服务健康分别标识，不能仅见任意 listener 就称成功。
- scope 内显式“在浏览器打开”或真实 Run Browser 控制可导航；其他 scope guest 禁止访问该 forward URL（含重定向/子请求），Electron guest 网络校验覆盖。仅连接隔离，**不对同一本地机器其他进程形成认证隔离**；Dev 服务不承载管理秘密，默认不打开外部系统浏览器。
- 失联关闭本地 listener，保留当前页面/表单但标“端口离线”；重连需手动恢复转发、手动刷新，不从后台文件变化、完成事件或历史重放自动导航。会话关闭/项目撤销/断开时释放转发；只收起工作台不销毁页面。
- 远端 BrowserPreview 文件由 helper 有界读取，经本地同一静态能力 URL/CSP 沙箱提供相对资源；不访问远端任意 HTTP，不映射 `file://`，不把文件复制成默认开发镜像。失联显示不可读取，不能用旧缓存假装刷新成功。

**已实现：预览服务与端口（2026-11）**：
- helper 新增 `ports`（只读 `/proc/net/tcp{,6}` 列出 loopback/通配监听端口；非 Linux 返回不支持）与 `service_start/stop/status`（每项目一个用户启动的预览命令，`$PORT` 注入，日志有界；随 SSH 连接结束而停止）。API：`GET/POST /api/preview-services`、`GET /api/remote/ports`。本地项目同样可用，服务随 App 退出停止，且不继承 `BOTSTEAM_*` 环境变量。预览服务只能由用户在工作台启动，模型不能启动，也不是任务 Run。
- 远端二进制资源（图片、PDF 等，≤8 MiB）经 `read_chunk` 读取并以与本地相同的 CSP/Content-Type 提供；旧 helper 退回文本读取。PDF 使用 Chromium 内置查看器（仅允许其进入子框架，禁止顶层导航）。

## 11. 最小数据/API 草案（新增，不是现有接口承诺）

| 实体 | 建议新增字段 / 约束 |
| --- | --- |
| `ssh_profiles` | `id,label,hostname,user,port,revision,auth_method,identity_file_ref,jump_profile_id,remote_os_hint,remote_arch_hint,exec_shell_hint,config_source`；仅明示子集、无 secret，不改变已有 Run 目标 |
| `ssh_authorities` | `id,profile_id,verified_hostkeys,remote_user,remote_port,remote_os,remote_arch,path_flavor,install_id,trust_revision`；pin 与 Go handshake key 同源核验，不信 helper 自报 key |
| `projects` | `location_kind DEFAULT 'local', ssh_authority_id NULL, remote_root NULL, root_identity NULL`；本地 `root_path` 原样保留，SSH 项目 `root_path=''`，严格禁止退回 workspaceRoot。所有消费者先按 kind 分支 |
| `tasks` | 创建时冻结 `workspace_ref/target_revision`，继续使用 project/conversation/channel/parent/dependency/人工暂停；旧任务默认 local；排队恢复不改变原 target |
| `runs` | `execution_target_snapshot,connection_epoch,execution_state,cleanup_state,remote_receipt_ref,last_observed_at,stop_requested_at`；原 status 表终态，新增 unknown 观察态不能覆盖它；本地已有 Run 兼容默认值 |
| `remote_leases` | `authority/root/range,owner_install_id,task_id,run_id,epoch,state`；quarantine 必须落本地 DB，进程重启不丢；无第二队列 |
| `forwards` | 上节字段与 expires/状态；可仅存本地会话内存，App 重启不自动重开；SSH profile 持久化不代表持续授权 |

- 本地 UI API 沿用 Cookie+CSRF：`GET/POST /api/ssh/profiles`、`PATCH .../{id}`（revision CAS）；不返回完整配置/agent key 列表/secret。能力与实测证据分开说明，不把 UI 下拉目标或请求成功当实际运行验收。
- `POST /api/ssh/connections {profile_id,profile_revision}` → attempt_id；`GET .../{id}` → stage、local_platform、remote_platform/arch（hint 与 observed 分开）、shell_kind、capabilities、脱敏错误；SSE `ssh_connection_changed` 带 epoch，旧请求不抢当前选择。
- `POST .../{id}/trust {challenge_id,attempt_id,hop,fingerprint,decision}` 仅当前首次 challenge 有效；`POST .../{id}/auth {challenge_id,attempt_id,credential}` 一次性内存，鉴权/CSRF、请求大小/超时、禁止 body 日志/SSE/DB；文件引用由原生 picker 限权交给 Go，浏览器不读取私钥正文。`POST .../{id}/install {manifest_hash,observed_platform}` 是具体安装同意，不是通用执行 API。
- `POST .../{id}/directories {path_flavor,absolute_path}` 返回远端显示路径、结构化 root/volume、canonical identity 和受限能力；`POST /api/projects/open-remote {connection_id,canonical_root,root_identity}` 在 Go/helper 核验去重。路径不能送本机 `canonicalProjectRoot`，UNC 不支持须专门错误。
- 现有 files/read/save/diff 路由保持 project_id/path/version 形状，服务端路由到 WorkspaceIO；离线 503、版本冲突 409、需要版本 428、越界 403；任何写入失败不自动重试。
- 现有任务提交/按 Bot 停止/委派接口继续用；停止保留 `expected_run_id`。`POST .../{id}/disconnect {mode,expected_epoch}` 活动 Run 冲突返回 409 与真实清单；force-transport 仅断传输，不返回“已停止”。
- `POST /api/ssh/forwards {project_id,conversation_or_direct_context,remote_port}`、`DELETE .../{id}`；scope 由本地 Go 重算。远端 protocol frame 没有这些管理接口，也无创建 profile/授予权限的能力。
- 加法迁移与 schema 版本检测；旧本地项目 ID/路径/历史/权限不变、不自动变成 remote；旧客户端遇 remote 项目须明确不支持，不得把空 root 回退到本地源码。新 Host/目录永远不继承旧 local 的信任项目策略。

## 12. 分阶段交付与高风险验收

**P0：跨平台基础闸门。** 先抽出本地 ProcessSupervisor/资源定位的编译切口，验证三客户端同 Go SSH/SFTP 内核的 host-key/内存认证；逐远端 OS/arch 锁定官方 Pi + helper + extension manifest，核对 SFTP path/ACL、启动 shell、Run loopback、Windows 原生 PowerShell 与 Job Object。任何失败保留具体不可用原因，不降级到外部依赖。
**P1：同一远程工作区 MVP。** Host→结构化信任→认证→SFTP 安装→远端目录→单 Bot/团队→CAS/Git/原生 Shell→掉线/停止/清理→历史；本地 Browser/direct-tcpip 手动转发一起验收。六种客户端目标与六种远端目标形成 36 个 OS/arch 组合，**当前 Remote SSH 全部为未实现/待验**；后续按实际 OS 版本/arch 逐格放行，未验格显示“兼容待验”。不根据一个 Mac→Linux 成功外推全部，也不以“先只支持 Mac”替代跨平台合同。
**P2：明确高级能力。** 更广 ssh_config、可选系统 SSH/认证插件、多跳、UNC/网络卷、远程 MCP/插件和本地非 macOS Computer Use 分别立项；脱机任务另做安全决策，不扩大 helper 权威。现有本地项目/数据与 Browser 回归仍是发布前置，本设计不实施迁移。

最小验收清单（后续实现必须验证；**本设计未执行这些集成测试**）：
- [ ] **信任/认证**：三客户端首次取消不安装/不发凭据；unknown/mismatch/revoked/读失败/跳板变更分层、迟到确认失效；加密 key 错口令/取消、无 agent 服务仍能文件登录，无临时明文/日志秘密；未知 ssh_config 指令显式拒绝。
- [ ] **注入与安装**：POSIX/cmd/PowerShell 分别覆盖空格/引号/换行/`$()`/`% ! ^ &`/中文；项目路径仅数据。无 Node/OpenSSH 客户端/WSL/Git Bash 的干净客户端仍工作；远端只有原生 server+SFTP+系统 shell、不装 curl/tar/sha256sum。错 hash/PE-ELF-Mach-O 架构/最低 OS/libc/归档/ACL/并发安装不留下 ready。
- [ ] **通道**：逐 Run HTTP 文件路由 cap+一次性 grant；跨 Run/epoch/call/body 重放、路径篡改、超额 frame 拒绝；远端不能访问 8099/宿主 Bearer；审批不阻塞停止/心跳；禁用工具 Go 侧同样拒绝。
- [ ] **凭据**：仅实际 Provider/Run 子集；团队多 Provider 逐项披露；口令/key/API key 不写临时文件/argv/事件；必要子进程环境有泄露边界披露，非秘密残留可清理，OAuth/本机 localhost 端点不被静默转发。
- [ ] **未知态**：Shell 已生效但回执丢失、helper 崩溃、拔网/睡眠、Go 重启、PID 复用均不自动重发；unknown 不释放相交工作区，重连不把终态改为 running。
- [ ] **停止与团队**：同 Bot 多步骤一个停止入口，expected_run_id 拒绝迟到 attempt，部分失败可见；独立兄弟继续、下游阻塞、人工派发暂停保持；停止等待清理，不承诺回滚。
- [ ] **文件/历史**：UI/两个 Bot CAS 409；根替换/symlink/FIFO/junction/reparse/ADS/盘符相对/UNC拒绝、大小写目录/8.3/Unicode/ACL/Windows占用文件逐项；规则删除 `[]`；不同 authority 不串历史，同 Bot 并发不互写 JSONL、不强行串行；损坏历史不假续用。
- [ ] **Browser**：只在本机 loopback 监听、跨 scope 请求/跳转拒绝；后台事件/重连不刷新表单；远程项目不能调用本机 Computer Use/插件/MCP；旧本地 Browser 行为不变。
- [ ] **可用性**：1024×680 深浅色、Tab/Escape/焦点回收/reduced-motion；长路径与完整指纹可读、停止常驻；错误时草稿/未保存内容保留；真实状态文本不依赖颜色。
- [ ] **平台发布**：六个原生目标分别验证 PE/Mach-O/ELF 架构与资源、Windows arm64 无 x64 模拟、Linux libc/最低版本、macOS 签名；Unix 逃组和 Windows Job 分配/子孙进程/kill-on-close/清理证明；36 组合只标实际通过的格，缺资产时不能 npm/WSL 顶替。

### 本次跨平台修订的验证边界
- 原型纯内存、自包含 HTML/CSS/JS，无 fetch/WebSocket/外网资源/真实凭据/生产 localStorage。只做脚本语法与简单静态检查，不引入测试框架；具体结果见下方本次记录。
- 本次只读相关约定、上述本地源码与公开固定源码/发行元数据；六平台 API digest 对照 SHA256SUMS 相等。未下载 Pi 二进制、未接真实 SSH/8099/生产 DB、未读用户 SSH/Provider 配置、未构建/安装/提交/推送、未调用产品模型；未研究或修改 Fast。
- **未验**：所有真实跨平台连接/包/进程清理/RPC、secret 内存生命周期、ACL/路径/SSH server 变体、原生 Electron 与修订版真实浏览器布局。原型三平台切换是位置展示，不能当支持证据；下方保留的旧浏览器记录只针对旧版交互。

### 本次简单静态检查
- 通过 `node --check`（从原型提取内联 JS 到 scratch）；HTML 静态扫描 **83 个唯一 ID、103 个字面 DOM/ARIA 引用**，动作引用无缺失，外部资源 0；脚本无网络/持久化 API 调用。
- 三本地 OS、四 Host、三远端目录样例的 home/root/project 与全部子路径引用一致；保留 88px 成员栏、30px 停止、10px 间距、深浅主题与 reduced-motion CSS 声明。两文件 whitespace 检查通过。以上是语法/静态证据，不是点击、视觉或原生平台运行验证；本次未启动浏览器、未增测试框架。

### 原型浏览器核对（主代理补充）
- 已操作入口→Host→首次指纹→安装同意→远程目录→就绪；首次指纹与凭据披露均须显式勾选，连接就绪时 Bot 仍待命，操作授权另行确认。
- 现有 Playwright + 隔离 Chrome 检查通过：1024×680 深浅色无页面溢出，紧凑 Bot 栏 88px、停止高 30px、与查看入口间距 ≥10px；按 Bot 停止不影响独立成员，活动 Run 断开可取消，端口只显示 loopback，Escape 与 reduced-motion 生效。
- 掉线/重连保留未发送草稿，旧 Run 仍为未知且不自动续跑；指纹变化显示旧/新值并硬阻断。无页面脚本错误或外网请求，隔离浏览器已关闭；截图经目视核对。
- 以上仅证明网页原型的设计交互与布局，不代表真实 SSH、远端 Pi/helper、原生 Electron、发行安装、密钥处理或进程清理已验证；实现仍按 P0 闸门推进。
