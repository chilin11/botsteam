# Antigravity ACP：Windows 多账号隔离与自动换号（设计定稿）

状态：设计定稿（2026-12-08），待实施。macOS 方案见 [antigravity-acp.md §4](antigravity-acp.md#4-账号与凭据)，本文不改变 macOS 行为。

## 0. 结论

- **macOS 那套方法不能原样搬到 Windows 普通用户环境。** 加密卷（VHD/VHDX 挂载、BitLocker）需要管理员；Windows 也没有不需管理员的“默认放行、只禁凭据库”类沙箱（Seatbelt 的对应物）。
- **多账号和自动换号在 Windows 上可以做**，靠的是另一种隔离：每个账号单独一个 agy profile 目录，并用 agy 自带的 `AGY_CLI_FORCE_FILE_TOKEN_STORAGE` 开关，让它使用本账号的文件，而不使用同一 Windows 用户的官方 IDE/CLI 共享凭据 `gemini:antigravity`。§1 观察到空 profile 的文件分支，真实登录和退出仍须按 §8 验收。
- **和 macOS 的强度差异要向用户说明：** 本方案提供应用层凭据分离，不提供进程沙箱。以同一 Windows 用户身份运行的程序，包括 agy 执行的命令，技术上能读到其他账号的登录文件。Windows 可以自建真正的隔离，但要更换安全主体或运行环境；不能同时保证零配置、原用户的工具环境完全不变和强制凭据边界（§2）。
- 在免管理员、保留原用户工具环境的前提下推荐：**独立 profile + 强制文件令牌 + 已验证制品的本机离线核准 + 本机默认账号（需同意）与独立账号并存**。BotsTeam 不碰令牌、不改官方二进制。

## 1. 本机核实依据（2026-12-08，Windows 11 Pro 26300，managed agy 1.5.25）

| 观察 | 来源 | 含义 |
|---|---|---|
| 现有 Windows 本机默认账号已登录，但 `…\antigravity\profile` 下**没有任何令牌文件**（只有 `cache\acp-auth-state.json`=`{"methodId":"oauth-personal"}`） | 只读列目录 | 令牌不在 profile 里 |
| `cmdkey /list` 只有一个相关条目：`LegacyGeneric:target=gemini:antigravity`（User `antigravity`，本机持久） | `cmdkey` 只列目标名，不读密文 | 不论 `--gemini-dir` 指向哪里，所有 profile 共用这一个 Windows 凭据条目（go-keyring → wincred）。等同 macOS 上共享的钥匙串条目 |
| 二进制包含 `zalando/go_keyring … keyring_windows.go`、`danieljoos/wincred`、`CredReadW/CredWriteW/CredDeleteW`，以及 `compositeTokenStorage.peekKeyringStoredToken / migrateKeyringAndApplyFileMetadata / healKeyringTokenFromFile` | 只读扫描 `agy.exe` 字符串 | 机制与 macOS 1.5.20 相同：默认路径每次启动都会查看或迁移共享条目 |
| 内嵌更新日志 1.5.16：“Fixed running agy over SSH on macOS always bypassing your existing macOS Keychain … now reuses it” | 同上 | 伪造 `SSH_CONNECTION` 已不能绕过系统凭据库。T3 用的那套提示在 Windows 上也不可靠 |
| 二进制包含 `AGY_CLI_FORCE_FILE_TOKEN_STORAGE` 和日志文案 `Using file-based token storage because AGY_CLI_FORCE_FILE_TOKEN_STORAGE is set` | 同上 | 官方支持的“调用方要求文件存储”开关（不同于已移除的 `AGY_ACP_FORCE_FILE_STORAGE`） |
| **临时目录探测**：全新 `--gemini-dir`，设 `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1` 后发 ACP `initialize` 和 `session/new`。日志依次出现 `composite_token_storage.go:234 Using file-based token storage because AGY_CLI_FORCE_FILE_TOKEN_STORAGE is set` 和 `Silent sign-in failed`；`session/new` 返回 **-32000 Authentication required**；探测前后 `gemini:antigravity` 都在，也没有新增凭据条目 | 本次一次性探测，未登录、未登出；临时目录已删除 | 带上该开关时，独立 profile **不会继承**本机默认登录。共享条目未被删除或改名 |

**尚未核实，必须在实施验收中真实确认（§8）：** 开着这个开关 `--login` 时令牌写进账号 profile，且 Windows 凭据条目不变；`logout` 只删本账号文件；A/B 两个账号交替使用不串号。探测未覆盖这三点，因为都需要真实 Google 登录。

外部参考（本次未在非管理员环境复测，当前 shell 是提权的）：Microsoft `AttachVirtualDisk` 需要 `SE_MANAGE_VOLUME_NAME` 特权，默认只有管理员有；BitLocker 加密 VHD 也需要管理员。

## 2. “同样的方法”逐项可行性

| macOS 组件 | Windows 对应 | 普通用户可行？ | 结论 |
|---|---|---|---|
| 加密稀疏镜像（hdiutil，无需 root） | VHDX + BitLocker | 否（需管理员/UAC） | 不采用 |
| | EFS（`EncryptFile`） | Pro/Enterprise 可以，Home 不行；首次使用会弹出“备份加密密钥”通知；管理员重置密码会导致无法解密 | 本期不做，作为可选后续（§9） |
| | DPAPI 打包/解包整个账号目录 | 可行，但使用期间仍是明文；会话库达数 MB 到数百 MB，首个和最后一个 Run 都要等；崩溃会留下明文 | 不采用：代价高，收益只有离线防护 |
| 钥匙串存镜像密钥 | 凭据管理器 / DPAPI | 可行 | 没有镜像就不需要密钥，不采用 |
| Seatbelt 禁止 agy 访问钥匙串和其他账号目录 | AppContainer / LPAC | 技术上可行 | **不采用**：默认拒绝，会挡住项目文件、shell/git/node、loopback 和子进程，破坏 agy 原生工具。只放行项目目录又得改用户目录的 ACL |
| | 受限令牌 / 低完整性 | 可行 | 是访问检查手段，不会自动换掉当前登录身份或禁止读取某一条通用凭据。按对象配 ACL 才能约束目录；低完整性默认主要禁止向上写，不是禁止向上读。 |
| | 每个账号一个标准 Windows 用户 | 配置新用户需管理员；已有用户另计 | 真正可行的较强选项；原生程序仍能执行，但以另一用户的工具配置和授权运行。代价见下。 |
| | DLL 注入或钩子 | — | 磁盘上的 exe 可以不变，但运行时已被插桩；不是内核访问控制，不能作为凭据边界。 |
| T3 风格的环境提示 | `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1` + 独立 `--gemini-dir` | 可行，已实测 | **采用**，作为凭据分离的实际机制 |

### 2.1 自建的是哪种沙箱？

`accountvault_sandbox_darwin.go:accountProfile` 的目标是禁止触碰钥匙串和其他账号目录，而不是把任意不可信代码关进通用虚拟机。Windows 要同时评估**调用 `CredReadW` 的登录主体**、**访问文件时的令牌**和**工具/子进程是否仍在同一边界内**。`CRED_PERSIST_LOCAL_MACHINE` 是同一用户在这台电脑上的持久化范围，不是全机所有用户共用一条凭据。

- **AppContainer / LPAC（可在普通用户下构造）。** 内核隔离真实有效，按包 SID、能力与资源 ACL 放行；LPAC 进一步收窄默认访问。不是“照旧访问一切，唯独拒绝这个 WinCred target”。工程上要给项目、工具、缓存、管道、回调网络等逐一授权或通过代理提供；子进程也必须受限。管理员可预配 ACL/代理，但把 git、shell 或任意命令交给不受限的宿主执行就失去了边界。适合限定工具清单，不适合透明复用任意原用户配置。
- **受限令牌 / deny-only SID / MIC。** 普通用户可从自己的令牌降权；deny-only 将已有 SID 用于拒绝匹配，restricting SID 会增加一轮访问检查，不是另一个登录账户。DACL 可以区分被正确标记的文件，但改自己管理的 DACL 不会给 Credential Manager 增加“按调用进程拒绝这个 target”的 ACL。低完整性默认 no-write-up，不保证 no-read-up。管理员可以部署更多对象策略，仍不能仅凭这几位令牌标志达到三项目标。
- **Job Object（普通用户可用）。** 适合进程树回收、禁止脱离、资源上限；`KILL_ON_JOB_CLOSE` 不是文件或凭据访问检查，即使提权也不是。EFS、DPAPI、BitLocker 保护静态数据；如果子进程仍是有权解密的原用户，也不是这个运行期边界。
- **每个 ACP 账号一个标准 Windows 账户（较强方案）。** provisioning 新 SID/本地账户或安装最小授权服务需要管理员；若已预配账户，普通启动器可以在登录策略许可且能安全提供该账户凭据时使用 `CreateProcessWithLogonW(LOGON_WITH_PROFILE)`。需要真正切换本地用户，不能用只换网络凭据的 `LOGON_NETCREDENTIALS_ONLY`。每个 SID 单独 profile 和凭据集；只给它自己的账号目录权限，共用程序只读、项目单独授权，兄弟账号/宿主私密目录不可读；不继承宿主凭据句柄、环境或不受限命令代理。无需改官方 exe；机器级 git/node/shell 仍可运行，但原用户的 npm、SSH agent、Git 凭据、按用户安装的工具、浏览器登录回调等不能承诺照搬。安装服务可把反复 UAC 换成一次配置，但后续仍要安全管理账户增删、密码、profile、项目 ACL、按 SID 鉴权的 IPC 和卸载残留；不能把密码放在命令行/环境/日志里。普通同用户目录 DACL 不是这个方案，单一共用辅助 SID 也隔不开各独立账号。保护对象是宿主凭据与兄弟账号，不防本机管理员，也不把可写共享项目变成可信数据。
- **用户态 API Hook / Detours。** 同权限有时就能插桩，管理员可扩大覆盖；两者都不是系统拒绝访问。替代 API、未插桩的子进程或宿主代理不受保证。还要跟随架构、CLI/OS 更新、签名与安全软件兼容，违反不改造官方运行过程的原则。
- **内核 Minifilter / Sandboxie 类系统级方案。** 普通用户不能自行部署驱动。签名驱动和提权服务可以按主体约束文件 I/O，但通用凭据经系统服务按调用令牌提供，磁盘过滤器不等于逐目标拦 `CredReadW`。要再设计凭据/IPC 隔离、子进程标记和授权代理；需持续处理驱动签名、HVCI、系统更新和故障恢复。第三方沙箱要逐版本验收其安全模式与共享资源，不是一个项目内小补丁。
- **WSL / 容器 / Windows Sandbox / Hyper-V。** 已安装的组件有些可由普通用户启动；启用虚拟化、Windows 可选功能、容器服务及权限常需管理员且有版本限制。WSL 默认挂载宿主盘并支持 Win32 互操作，不是宿主 Windows 用户的自动保护层；禁用互操作/挂载则换成 Linux 工具链。Windows 进程隔离容器与宿主共享内核；较强方案用 Hyper-V 隔离/独立 VM，每账号独立且无宿主凭据/任意可写共享。Windows Sandbox 默认是临时客体，要另配持久化、工具、项目和 IPC；完整 VM 可持久化但同样运行客体工具。均不是“透明保留当前宿主开发环境”。

**产品决策点：** 若要免管理员和原用户工具配置，保留 §3 的文件令牌方案，并明确它不防同用户代码。如果要求由 OS 禁止读取宿主凭据及兄弟账号文件，优先评估“一账号一标准 Windows 用户”，前提是接受管理员配置、独立工具配置和受控项目授权；不是给同一套 §3.2 启动代码简单加一次 UAC。若还要求抵御任意不可信工具，需单独定义共享工作区/宿主代理的威胁模型，不由本设计承诺。

机制定位：Windows SDK 10.0.26100.0 `um/wincred.h:CredReadW`、`um/winbase.h:CreateProcessWithLogonW`、`um/securitybaseapi.h:CreateRestrictedToken`、`um/userenv.h:CreateAppContainerProfile`、`um/winnt.h:SECURITY_CAPABILITIES` / `SYSTEM_MANDATORY_LABEL_*` / `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`。接口语义可对照 Microsoft Learn：[CredReadW（当前令牌登录会话的凭据集）](https://learn.microsoft.com/windows/win32/api/wincred/nf-wincred-credreadw)、[CreateProcessWithLogonW（两种 logon flags）](https://learn.microsoft.com/windows/win32/api/winbase/nf-winbase-createprocesswithlogonw)、[AppContainer isolation](https://learn.microsoft.com/windows/win32/secauthz/appcontainer-isolation)、[Restricted tokens](https://learn.microsoft.com/windows/win32/secauthz/restricted-tokens)、[Mandatory Integrity Control](https://learn.microsoft.com/windows/win32/secauthz/mandatory-integrity-control)、[Job Objects](https://learn.microsoft.com/windows/win32/procthread/job-objects)。上述兼容性是工程边界，不是已经在普通用户机器逐项跑过的结果。

## 3. 推荐方案

### 3.1 存储布局（与 macOS 同构，没有挂载层）

```
<data>\antigravity\
  accounts.json  rotation.json  local-account-consent  probe.json  profile\   (本机默认账号，原样保留)
  isolation-check.json                       (新增：制品/策略核验诊断缓存，不是授权源)
  accounts\a-<32hex>\                        (私有 DACL，不允许重解析点)
      .lease.lock                            (私有文件；LockFileEx 独占锁)
      home\                                  (= privateRoot，固定路径，保证提示缓存稳定)
          profile\antigravity-acp\…          (agy 的令牌文件、原生会话、日志)
          tmp\
      probe.json                             (与 macOS 相同：账号级检查缓存放在账号目录)
  accounts\.deleting-<id>-<rand>\            (删除中转区，启动时清理)
```

- 所有目录和文件使用 `safefile` 的 Windows 私有安全描述符（owner = 当前用户，DACL 只给 user/SYSTEM/Administrators），每次打开都用 `CheckPrivateWindowsPath` 校验：拒绝重解析点、拒绝其他账号的 ACE。
- `home` 路径固定，不随机（与 macOS `.mounted` 的理由相同：agy 把技能路径写进系统提示）。

### 3.2 启动隔离（`isolateAccountCommand` 的 Windows 实现）

- 前提：该账号已有本进程签发的 lease，且 `home` 的文件身份（卷序列号 + 文件索引）与 lease 一致，仍然私有、不是重解析点；`cmd.Path` 是绝对路径；`--gemini-dir` 落在 `home` 内（Windows 上路径比较不区分大小写）。
- 环境变量：
  - 去掉：`GOOGLE_*`、`GEMINI_*`、`BOTSTEAM_*`、`removedEnv` 中的项、`AGY_CLI_FORCE_FILE_TOKEN_STORAGE`（之后重新设置）、`SSH_CONNECTION/SSH_CLIENT/SSH_TTY`（Windows 上**不再伪造 SSH**，以免改变 agy 打开浏览器登录的行为）。
  - 设置：`AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1`、`GEMINI_HOME=<home>\profile`、`AGY_CLI_DISABLE_AUTO_UPDATE=true`，以及 `environment()` 已有的 `TMP/TEMP/TMPDIR/NO_COLOR`。
  - **旧布局本地 ACP 保留** `USERPROFILE/APPDATA/LOCALAPPDATA/HOME`：agy 的原生工具（git、npm、python、PowerShell 模块）要以用户本人的配置运行，这与现有“agy 以你的 Windows 用户身份运行原生工具”的说明一致。令牌位置由 `--gemini-dir` 加该开关决定，与 USERPROFILE 无关。
- **SSH 限定环境**：保留必要的临时目录、区域、代理与证书配置，由 Windows 系统 API 重建系统路径和命令解释器，不继承 SSH agent、开发工具启动配置和任意宿主变量。旧布局独立账号的 HOME/AppData 使用 Run 私有临时目录，原登录仍由账号 profile 提供；原生布局保持账号专属目录，已授权默认账号保留原用户目录。环境清理后只注入本轮绑定路径。
- Windows 启动 SSH 进程前对项目 hooks 和本轮 settings 重新生成并逐字节比对，校验 ACL、拒绝父目录重解析点；持有禁止写入和删除的文件句柄，直到 Job 清理得到确认。此措施保护这两个文件，不阻止同用户代码任意读取其他路径或访问系统凭据库。
- 不包裹任何沙箱进程；进程仍由现有 `process` 包放进 Job（`KILL_ON_JOB_CLOSE`）。
- **本机默认账号**的启动必须把 `AGY_CLI_FORCE_FILE_TOKEN_STORAGE` 加进 `removedEnv`。否则用户全局设置了这个变量时，“本机默认账号”就不是 IDE/CLI 那份登录了。

### 3.3 离线兼容性自检：发布时验证行为，用户机只核准实物

**修订结论：不在用户机器上为自检启动 agy，不发送 `initialize` 或 `session/new`，也不运行未证明纯本地的 CLI 子命令。** 旧设计的单条 `initialize` 在 1.5.25 上等待 20 秒未得到存储日志。该 Windows amd64 映像的 Go 调用点显示 `handleInitialize` 做能力协商；`handleSessionNew → openSession → ensureBackendWithOptions / requireAuth` 则进入后端/认证路径。`newACPAuthManager → auth.NewManager → auth.NewBackendTokenStore → NewCompositeTokenStorage`，后端还有 `backend.NewServerBackend → auth.NewCLITokenStorage → NewCompositeTokenStorage`。该构造函数调用 `forceFileFromEnv` 并可记录格式化的 `Using file-based token storage because %s is set`。这与 §1 的双请求结果相符；不是“协议初始化后延迟打印”，也不能靠扫 exe 找到一条日志就放行。未建立任何只读子命令对未知版本的无网保证。无效代理、清代理例外、空 HOME、禁遥测、`-32000` 或等待超时都不是出网/凭据边界。

**发布侧信任输入：** 在 BotsTeam 后端随受信发布内置小型批准清单，键为 `(OS, PE 架构, 精确版本, 实际 exe 的 SHA-512, 策略修订号)`；初期不设在线更新清单。证据不足不入表。官方安装清单证明下载完整，不等于批准该构建的文件令牌行为。每个新增/变更构建须在隔离的发布验证环境复核：干净 Windows 客体、宿主侧断开全部虚拟网卡、无真实账户/宿主目录/凭据转发、只从只读介质输入制品，空 profile 与空工作目录。使用 §3.2 同一组参数和环境（无 MCP），发 `initialize` 并等对应成功响应，再发 `session/new`；仅接受同次新日志中明确的强制文件存储分支，且对应请求返回 `-32000 Authentication required`，不接受任意 `-32000`、网络失败或成功创建会话。单独的无开关空 profile 对照不应得到强制开关标志。须有针对该映像的凭据路径证据（例如客体内不记录秘密值的凭据 API 观测），排除受检路径读写删除共享目标；仅 `cmdkey /list` 未变不能证明没有读/同名覆写。记录制品摘要、平台、策略、观测与限度，销毁客体。对首次发行及登录/退出路径发生变化的构建，§8 真实 A/B/D 验收仍是发布门槛，不能以空 profile 试验代替。

**用户机契约（B3）：**

1. 未安装返回 `not_installed`；版本低于 `MinWindowsIsolationVersion="1.5.25"` 返回 `unverified/runtime_too_old`。其余先为 `checking`。安装成功、启动发现未核准或用户点“重新检查”时后台单飞；不占账号 lease，不用用户的登录状态、代理、网络或 `cmdkey`。
2. 对受管 `versions/<version>/agy.exe` 做安全路径/普通文件校验（拒绝重解析及越界），打开指向实际映像的只读句柄，核 PE 平台和受信发布清单，流式计算**实际文件内容** SHA-512。要求实际摘要、`active.json.sha512`、批准清单三者一致，版本/架构/策略精确相符；不是版本下限、签名厂商、文件大小、字串或任意 `active.json` 匹配就通过。Windows 的 `install.go:(*Manager).install1` 在校验下载后复制原始 exe；`manager.go:Executable` 的现存大小检查本身不足以批准。失败或没有条目 → `unverified/check_failed`，校验期限到达（建议 30 秒，可取消）→ `unverified/check_timeout`。未知新版不自动变成 ready；需要发布已审清单，不允许 UI 绕过。
3. 结果只归属被核验的安装代。计算结束重新核对受管根/active 安装记录及映像文件身份；若安装已换代，丢弃结果，检查新代。用受管安装互斥和禁止写/删除共享的映像句柄（含稳定父路径）或同等机制，将核准绑定到实际启动的映像；失效时先撤销 ready，再复核，不能拿旧 ready 启动新文件。`isolation-check.json` 可原子缓存 UI 诊断（含策略号、版本、架构、实际摘要），**不是授权源**；重启重新核对实物，不接受手改 `ok`。只有持续持有稳定映像/父路径时才能复用同代内存核准，不必每个 Run 都读几百 MB；安装/卸载取得独占后先撤销核准、关闭保护句柄再替换或删除。没有持续防替换保证时须在启动前重新核实并保持到进程创建。策略/环境构造契约变化同样使缓存失效。
4. 独立账号所有准入（新建、选择、登录、检查、退出、Run、自动换号）共用同一核验结果，实际启动一律经过 §3.2 的统一构造器，大小写不敏感地清除重复/冲突继承项，再写唯一 `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1` 和受约束 profile。无法构造预期环境也拒绝启动。只暂停独立账号、保留数据；本机默认账号仍需原有同意，不能作静默回退。前端状态/原因码及 `POST /api/antigravity/isolation/check` 不变；“重新检查”重算本地证明，不触发网络探测。

**本次可复核依据与发行边界：** 临时目录内对照验证：Windows amd64（PE `0x8664`）1.5.25、本机实际 exe 与安装记录摘要均为 `e1fed5a7e87a1235822a3714f898481bffa0597be98fa72bc6b1fce7e31930daf1b0d47c1d6ba949202d8853862551b3c9ab382d7c935a7af0e1d0bbc646f2e5`；对该摘要作测试 pin，真实文件匹配，同大小替身即使沿用元数据也不匹配，未知版本配真实文件亦不匹配。静态读取调用点、核准实物均未执行 agy，各次完整 `cmdkey /list` 前后一致，临时目录已清理。这是**候选指纹和离线门禁证据，不是发布批准**。§1 的此前动态观察没有记录当时文件摘要，本轮没有进行断网客体行为认证或真实账号验收。B1–B6 可以实施；在首个构建取得发布证据前，生产批准表保持为空、独立账号保持暂停。该门禁认证“已知官方制品配约定启动参数”，不认证任意同用户程序不能读文件。**实施补记：** 用户确认将上文精确 SHA-512 的 Windows amd64 agy 1.5.25 纳入初始内置批准清单，用于本机 §8 验收；断网客体和真实账号验收尚未完成。

### 3.4 本机默认账号与独立账号并存

- Windows **不**调用 `RequireIsolatedAccounts()`（`main.go` 已经如此）。账号表恢复读取 `accounts.json`；`local` 固定是第一项，显示为“本机默认账号”。
- `local` 照旧受 `local-account-consent` 约束：未同意时不能选中、检查或运行，也不显示它的邮箱和旧检查结果。同意、撤销的接口和语义都不变。
- 独立账号受 §3.3 的门槛约束，与是否同意本机默认账号无关。
- 默认选中：升级后 `accounts.json` 不存在 → 选中 `local`，与现状一致。“+ 添加 Google 账号”会选中新账号（现有 `NewAccountAndLogin`）。删除当前账号时按现有规则回退到第一个独立账号，没有独立账号时回到 `local`。
- 撤销同意时，如果当前选中 `local`，**不自动切换**；只更新状态行，提示用户授权或切换。

### 3.5 自动换号（复用 `rotation.go`，算法不变）

- Windows 允许开启（`rotation.json`，默认关闭，沿用 macOS 的风险确认）。
- 只在 `managed()` 且已登录的独立账号之间切换；`local` 不会被换出，也不会被换入（现有 `!current.managed()` 已保证）。隔离状态不是 `ready` 时不换号，返回 `errNoRotation`，由 Bot 的备用模型接手。
- “换号并继续”卡片（`web/acp-switch.js`）已经排除 `local`，Windows 不需要改。

### 3.6 与 macOS 的强度差异（文案依据）

| | macOS | Windows（本方案） |
|---|---|---|
| 账号间凭据分离 | 是 | 是（各自的文件令牌） |
| 不碰本机默认/IDE 登录 | 是（Seatbelt 拒绝钥匙串） | 是（靠 agy 官方开关，加版本门槛和自检把关） |
| 静态加密 | 加密镜像（密钥在钥匙串） | 无额外加密：只有私有 ACL；若开启了 BitLocker 或设备加密，由它保护 |
| 防同用户其他程序或 agy 执行的命令读取 | 部分（Seatbelt 拒绝其他账号目录和钥匙串） | **否** |
| 需要管理员 | 否 | 否 |

## 4. 兼容与迁移规则

1. 升级不迁移、不删除任何东西：`local-account-consent`、`probe.json`、`profile\` 原样保留；已同意的用户继续用本机默认账号，路径不变，提示缓存不受影响。
2. 不把默认登录“搬进”独立账号（BotsTeam 不接触令牌）。用户要用同一个 Google 地址，就新增账号再登录一次，这是一次独立授权。
3. 原生会话按账号分开：切到独立账号后，旧对话会开新的原生会话并附上续接说明（与 macOS 相同）。
4. 降级到旧版 Windows 构建：`localDefaultOnly()` 会忽略 `accounts.json` 和 `accounts\`，独立账号看不见但数据完好；再次升级即恢复。`rotation.json` 被旧版忽略。
5. `consentLocked()` 的门控从 `localDefaultOnly()` 改为 `host()=="windows"`；文件格式不变。
6. API 枚举：新后端在 Windows 上返回 `account_mode="isolated"`。前端继续兼容旧后端的 `"local_default"`（保留现有分支）。

## 5. 后端契约

### 5.1 `GET /api/antigravity` → `capabilities` 新增和变更

| 字段 | 取值 | 说明 |
|---|---|---|
| `account_mode` | darwin、windows：`"isolated"`；其他：`"unavailable"` | Windows 不再返回 `local_default` |
| `account_isolation` | `"encrypted_sandbox"`（darwin）/ `"separate_profile"`（windows）/ `""` | 新增，决定说明文案 |
| `isolation_state` | `"ready"` / `"checking"` / `"unverified"` / `"not_installed"` | 新增。darwin 安装后恒为 `ready` |
| `isolation_min_version` | Windows 上目录中最早的兼容版本 | 仅供提示，不能单靠版本授权 |
| `isolation_reason_code` | `""` / `"runtime_too_old"` / `"build_unverified"` / `"architecture_mismatch"` / `"image_mismatch"` / `"check_failed"` / `"check_timeout"` | 新增，前端据此本地化 |
| `isolation_reason` | 英文说明 | 新增，兜底显示 |
| `local_account` | `"hidden"`（darwin）/ `"consent"`（windows） | 新增，是否显示本机默认账号行 |
| `local_account_consent` | 不变 | |
| `local_acp` | windows：已安装 && 未封停 && 无 storageErr && (`consent` \|\| `isolation_state=="ready"`) | 变更 |

其余字段（`accounts[]`、`active_account`、`auto_rotate`、`needs_account`、`account_maintenance`、`running`、`login`、`check_error`…）结构不变。补充以下语义：
- Windows 的 `accounts[]` 包含 `local`（`isolated:false`）；只有已同意时才带邮箱和检查结果。
- `needs_account`（Windows）：当前选中 `local` 且未同意时为 `true`。

### 5.2 API

- 已有接口在 Windows 上放开：`accounts/new`、`accounts/select`、`accounts/delete`、`rotation`、`login`、`login/cancel`、`logout`（仅独立账号）、`refresh`、`clear-suspension`。错误一律返回 409 和 `error` 文案，与现状一致。
- `accounts/select` 选择 `local` 而未同意时 → 409 `ErrLocalAccountConsent`；选择独立账号而隔离状态不是 ready 时 → 409 `ErrIsolationUnverified`。
- `accounts/new`、独立账号的 `login/refresh/logout` 在隔离状态不是 ready 时 → 409 `ErrIsolationUnverified`（"isolated Antigravity accounts are paused: this agy version has not passed the Windows isolation check"）。
- **新增** `POST /api/antigravity/isolation/check`：本机接口，与其他 antigravity 接口同等鉴权；后台单飞重跑自检，立即返回状态（`isolation_state="checking"`）。正在安装时返回 409 `ErrBusy`。
- `POST /api/antigravity/consent`：不变（CSRF、`users==0`）。

### 5.3 准入（`LocalAdmission` / `bindAccount`）

- windows 且当前是 `local`：需要已同意，否则 `ErrLocalAccountConsent`。
- windows 且当前是独立账号：需要 `isolation_state=="ready"`，否则 `ErrIsolationUnverified`。
- 封停、storageErr 的检查与现状一致。`sharedDisabled()` 改为只在“windows + local + 未同意”或 `isolatedOnly` 时为真。

### 5.4 并发与锁

- 注册表锁、`users` 计数、`exclusive` 维护独占：完全复用。登录、检查、退出、安装/卸载、删除、改同意都要求独占，与 Run 冲突时返回 `ErrBusy`。切换账号在 Run 进行中允许，在维护期间拒绝；在跑的 Run 保持原账号。
- 账号 lease：进程内用 `vaultUse` 引用计数；第一个使用者对 `<id>\.lease.lock` 取 `LockFileEx(EXCLUSIVE|FAIL_IMMEDIATELY)`，计数归零时释放。锁不上（另一个 BotsTeam 进程在用）→ `"Antigravity account storage is in use by another BotsTeam process"`。进程退出后系统自动释放锁，没有残留。
- release 不需要卸载动作，Windows 下 `detachVault` 不会产生 storageErr；但仍要先等 `cleanupWG`（`retireTemp`）结束，再释放锁。
- 同一账号的多个 Run 共用一个 profile（macOS 已在 agy 上验证过并发 profile 行为；Windows 在 §8 复验）。

### 5.5 失败、恢复与卸载边界

- `internal/acp/windows_catalog.go` 集中维护已验证的 x64 文件及归档摘要。普通版仍使用官方滚动清单；额度预览版使用目录中最新的兼容包。已验证安装更新前及切换锁内均检查候选资格，未验证的更新返回 `install.state=failed, phase=isolation_protected`，不替换现有版本。
- 激活前固定目标文件和父目录，复核 PE 架构、长度、SHA-512 和文件身份。跨版本切换在写入 `active.json` 成功后才清理旧目录；同版本修复失败时尝试恢复原目录。不是首次启动后或断电后的回滚。
- 手动运行 `.github/workflows/check-windows-acp.yml` 在临时 Windows 主机验证最新官方发行物与 ACP 握手，摘要仅供评审，不自动批准独立账号。真实账号仍需按第 8 节验收。

| 场景 | 行为 |
|---|---|
| 自检失败或超时 | 独立账号暂停（不能选、登录、运行、换号），数据保留；本机默认账号不受影响；可“重新检查” |
| `accounts/new` 无法启动登录 | 回滚，删除空账号并恢复原选择（现有逻辑） |
| 登录中途取消或超时 | 账号保留为“未登录”，可以“用 Google 登录”或删除 |
| 登录完成但检查无法确认身份 | 沿用现有 `login.failed` 文案 |
| BotsTeam 崩溃 | Job 会结束 agy 进程树；锁自动释放；临时目录在下次 lease 时清理 |
| 删除账号 | 要求 `users==0` 且锁可取得；先把 `<id>` 改名为 `.deleting-<id>-<rand>`（原子操作，文件被占用时失败）→ 写注册表 → 后台 `RemoveAll`（不跟随重解析点）。改名失败 → 409 “账号文件正被占用…”，注册表不变。启动时清理残留的 `.deleting-*` |
| 注册表损坏 | 沿用 `errAccountStore`：不选中任何账号，设置页报错 |
| 卸载运行时 | 账号和登录保留（与 macOS 相同） |
| 卸载 BotsTeam | 不会删除 `%APPDATA%\BotsTeam`；独立账号的登录文件会留下。BotsTeam 从不为独立账号写 Windows 凭据条目，所以凭据管理器里没有残留。文案提示用户先在设置里删除账号，或手动删除 `antigravity\accounts` |
| 删除或退出独立账号 | 不撤销 Google 端授权（与 macOS 相同）；封停卡片里已有撤销授权入口 |

## 6. 前端（`web/provider-antigravity.js`）

### 6.1 Windows 设置页状态（标题状态行，按优先级）

1. 未安装 →“未安装”（现有）
2. 被封停 → 现有文案
3. 当前选中 `local` 且未同意 →“请添加 Google 账号或授权本机默认账号”
4. 当前是独立账号且隔离状态不是 ready →“独立账号暂停使用”
5. 已登录 →“已登录 · 邮箱”
6. 其他 →“已安装 · 未登录”

### 6.2 账号区（Windows 用一个列表，取代现有 `antigravityLocalAccount` 卡片）

- 标题“Google 账号”，下面是 `separate_profile` 说明（§6.3-A）。
- 列表行：先列独立账号（注册表顺序），最后一行是“本机默认账号”，带标签“与官方 IDE/CLI 共用”。
  - 独立账号行：切换 / 删除（现有）。隔离状态不是 ready 时，“切换”禁用，行内提示“此 agy 版本未通过隔离检查，暂停使用”。
  - 本机默认账号行：未同意时显示“授权使用…”（沿用现有确认文案），同意后变为“切换”（当前未选中时）和“撤销授权”（文字按钮）。Run 或维护进行中全部禁用。
- 隔离横幅（隔离状态不是 ready 且不是 not_installed）：
  - checking：“正在检查此版本 agy 能否单独保存每个账号的登录…”
  - unverified：“独立账号暂不可用：{原因}。本机默认账号不受影响。”并附“重新检查”按钮，调用 `isolation/check`。
- “+ 添加 Google 账号”：没有可用账号时作为主按钮，否则为次按钮；隔离状态不是 ready 时禁用，`title` 显示原因。**Windows 上第一次添加（还没有独立账号时）**先弹出 §6.3-B 确认，取消就不发请求。
- 自动换号勾选：至少有一个独立账号时显示；隔离状态不是 ready 时禁用；确认文案沿用；下方加 §6.3-C 提示。
- 使用说明列表：Windows 下追加 §6.3-D 卸载提示；“自动换号默认关闭…”这一条改为 Windows 也显示。
- macOS 渲染完全不变（`local_account==="hidden"` 时走现有池）。

### 6.3 文案（zh / en）

- A 说明：「每个独立账号的登录单独保存在 BotsTeam 数据目录里，只有你的 Windows 用户能访问，不使用也不改动本机默认登录（官方 IDE/CLI）。Windows 上没有 macOS 那样的加密卷和进程沙箱：以你的 Windows 用户身份运行的程序，包括 Antigravity 执行的命令，技术上能读取这些登录文件。」/ "Each separate account's sign-in is stored on its own in the BotsTeam data folder, accessible only to your Windows user. It never uses or changes this computer's default sign-in (official IDE/CLI). Windows has no encrypted volume or process sandbox like macOS: programs running as your Windows user, including commands Antigravity runs, can technically read these sign-in files."
- B 首次添加确认：「在 Windows 上添加独立 Google 账号：官方 agy 会把登录保存为这台电脑上一个单独的登录文件，不写入 Windows 凭据管理器，也不影响官方 IDE/CLI 的登录。它没有额外的加密卷或进程沙箱，同一 Windows 用户下的程序（包括 Antigravity 执行的命令）技术上可以读取。继续并打开 Google 登录？」/ "Add a separate Google account on Windows: the official agy saves its sign-in as its own file on this computer, not in Windows Credential Manager, and the official IDE/CLI sign-in is unaffected. There is no extra encrypted volume or process sandbox, so programs running as the same Windows user (including commands Antigravity runs) can technically read it. Continue and open Google sign-in?"
- C 换号提示：「只在独立账号之间切换，本机默认账号不参与。」/ "Switches only between separate accounts; the default account is never used."
- D 卸载：「卸载 BotsTeam 不会自动删除独立账号的登录文件。要清除，请先在这里删除账号，或删除数据目录中的 antigravity\accounts 文件夹。」/ "Uninstalling BotsTeam does not remove separate accounts' sign-in files. Delete the accounts here first, or delete the antigravity\accounts folder in the data folder."
- 原因码：`runtime_too_old`「需要 Antigravity 1.5.25 或更新版本，请点“更新”」；`check_failed`「这个 agy 版本没有确认会把登录单独保存」；`check_timeout`「检查超时」。
- 删除时文件被占用：「账号文件正被其他程序占用，未删除。请关闭残留的 Antigravity 进程后重试。」
- 被另一个进程占用：「这个账号正被另一个 BotsTeam 进程使用。」

### 6.4 体验验收

1. 升级后，已同意本机默认账号的用户打开设置：列表里只有“本机默认账号”（已选中、显示邮箱、已登录），对话可以直接运行；不出现任何确认框。
2. 未同意的用户：标题状态行显示 §6.1-3；“+ 添加 Google 账号”是主按钮；本机默认账号行显示“授权使用…”。
3. 第一次点“+ 添加”时出现 §6.3-B；取消后没有发出任何请求；确认后进入现有的“等待浏览器登录”流程。登录成功后，新行显示 Google 地址并成为默认账号。第二次添加不再弹确认。
4. 隔离检查失败时：横幅可见；添加、切换、自动换号均禁用，并显示原因；本机默认账号仍可切换和运行；“重新检查”有等待状态和结果。
5. Run 进行中：切换可用并显示“仅对新 Run 生效”；删除、授权、撤销、登录禁用。维护进行中：切换也禁用。
6. 自动换号开启后，额度停下时任务卡显示切换事件，并换到下一个已登录的独立账号；本机默认账号永远不会被选作换号目标。
7. 窄屏（手机宽度）下，行内按钮不溢出，“与官方 IDE/CLI 共用”标签可以换行。
8. 中英文切换后，以上所有文案都有对应译文。

## 7. 实施拆分

**后端（internal/acp、internal/api、main.go 不需要改）**
- B1 新增 `accountvault_windows.go`：`openAccountVault`（私有目录、`LockFileEx`、固定 `home`、lease 身份）、`removeAccountVault`（改名中转区 + 后台删除 + 启动清理）、`isolateAccountCommand`（§3.2）。`accountvault_unsupported.go` 的构建标签改为 `!darwin && !windows`。
- B2 策略改造：`local_account.go`、`accounts.go`、`account_use.go`、`rotation.go`、`manager.go`、`account_logout.go`、`capabilities.go` 中，把 `localDefaultOnly()` 的整体锁定改成“windows：local 需同意，独立账号需隔离 ready”；去掉 `CreateAccount` 里 `runtime.GOOS != "darwin"` 的拒绝；`listLocked` 不再强制只有 local。
- B3 按 §3.3 实现不执行 agy 的本机离线核准（`isolation_check_windows.go` 加跨平台 stub）：受信的精确制品批准表、实际映像校验与启动绑定、单飞、安装后触发、`ErrIsolationUnverified`、仅作诊断的 `isolation-check.json`。测试可注入候选 pin；生产不得因此放行。覆盖同大小替身、未知版本/架构、陈旧缓存及安装换代不复用 ready。
- B4 `agent.go` 的 `removedEnv` 加入 `AGY_CLI_FORCE_FILE_TOKEN_STORAGE`。
- B5 `capabilities` 新字段（§5.1）、`POST /api/antigravity/isolation/check` 路由。
- B6 测试：改写 `windows_policy_test.go`（新策略矩阵）；新增 `accountvault_windows_test.go`（锁冲突、重解析点和非私有 ACL 拒绝、`--gemini-dir` 越界拒绝、环境变量组合、删除时占用回滚）；`accounts_test`/`rotation` 用 `hostOS="windows"` 加注入的 `openVault` 覆盖“local 不参与换号”；更新 `antigravity_consent_test.go` 中 Windows 分支对 `account_mode` 的断言。
- B7 更新 `docs/design/antigravity-acp.md` §4，加入 Windows 小节，链接本文。

**前端**
- F1 `web/provider-antigravity.js`：按 `local_account==="consent"` 渲染 Windows 合并列表、隔离横幅、首次添加确认、换号提示、卸载提示、原因码本地化；保留 `local_default` 分支以兼容旧后端。
- F2 `web/acp-switch.js`、`web/runtime-capabilities.js`：预计不用改，需复核 Windows 下的行为。
- 样式沿用现有 `antigravity-pool-*` 类；新增的标签使用现有 `subscription-status` 样式。

## 8. 验证范围

- 单元（Windows 主机）：`go test ./internal/acp -run "Windows|Account|Rotation|Isolation"`、`go test ./internal/api -run Antigravity`。macOS 回归由集成负责人在 Mac 上执行。
- **非提权**运行：普通用户（非管理员 shell）启动 BotsTeam，完成添加、登录和运行。当前开发 shell 是提权的，不能代表非提权环境。
- 真实账号验收（需要用户参与，两个 Google 账号 A、B，以及已同意的本机默认账号 D）：
  1. 记录 `cmdkey /list:gemini:antigravity` 的输出，并在本机默认账号上点“检查登录与模型”，得到 D 的邮箱。
  2. 添加 A 并登录 → 列表显示 A 的地址。确认 `accounts\<A>\home\profile\antigravity-acp` 下出现令牌文件（只看文件名），`cmdkey` 输出不变，再检查 D 仍是原邮箱。
  3. 添加 B → 按 A → B → A → D 的顺序依次“检查登录与模型”，每次身份都对。重启 BotsTeam 后再检查一遍。
  4. A、B 并发运行各一个任务；删除 B，A 仍可运行，D 仍是原邮箱；官方 IDE/CLI（如已安装）仍保持登录。
  5. A 执行“退出当前独立账号”→ A 变为未登录，D 和 `cmdkey` 不变。
  6. 开启自动换号，在 A 遇到额度或限流停下时（可以用假上游或自然触发），确认换到 B 并继续，D 永远不被选中。
  - 第 2 步如果出现凭据条目变化，或 D 的身份变化，就立即停止发布，把该版本标记为不可用。

## 9. 需要用户知情的取舍（不阻塞实施，推荐项已定）

1. **隔离强度**（推荐：接受）。Windows 版只做到“凭据分离 + 不碰默认登录”，没有 macOS 的进程沙箱。另一个选项是不上线，继续只用本机默认账号。用户已要求在 Windows 上实现，所以按推荐执行，并用 §6.3-B 的首次确认让用户知情。
2. **静态加密**（推荐：本期不做额外加密，依靠私有 ACL 和系统盘的 BitLocker/设备加密）。可选后续：Pro/Enterprise 上对 `accounts\` 启用 EFS，Home 版跳过。代价是系统通知、密钥丢失风险，以及 Home 不支持。
3. 后续可考虑（不在本批）：macOS 也加上 `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1` 作为纵深防御。macOS 现有路径已经验证过，本批不改。

### Windows x64 独立额度预览（2026-12-09）

- 仅预览构建通过 `-X botsteam/internal/acp.windowsNativeQuotaPreview=1` 为新账号写入 `windows-native-quota-v1`。普通构建仍使用原来的新增账号方式；旧账号不迁移、不复制登录文件。
- 预览构建的安装按钮下载 Google 官方 1.5.25 发布 ZIP，先校验归档 SHA-256，再校验唯一解出的 Windows 可执行文件的 SHA-512。它与现有隔离门禁的批准项完全一致，不放行滚动清单中的未批准版本。
- 登录与额度使用同一个受租约保护的账号 HOME、`.gemini/antigravity-cli` 和固定的 file-token 配置。额度只运行官方 `agy usage --json`，不读写或转存凭据。它们仍以同一个 Windows 用户运行，这不是 Windows 用户级沙箱。
- 预览包独用 `%APPDATA%\BotsTeam-Quota-Preview-v1` 和回环端口 `127.0.0.1:17869`，不能作为覆盖安装。验收：从现有「添加账号」界面登录 A、刷新；登录 B、刷新；切回 A、刷新，对照官方显示；可选退出 B 后验证 A。无需发原始日志、登录码或凭据。
- 当前已验证官方 ZIP 和精确 exe、完成 Windows x64（启用 CGO/SQLite）交叉构建，编译了 Windows 双账号测试，并通过 macOS 上的定向回归。真实 Windows 双账号的 Google 登录与额度尚未验收。
