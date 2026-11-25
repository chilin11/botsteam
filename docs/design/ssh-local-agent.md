# SSH 工作区：本地 Agent，远端工具

## 当前边界

- Go/SQLite 仍是唯一任务、身份、权限、用量与终态权威；使用原有 Pi Client 和事件泵，不增加模型代理或第二调度器。
- Pi 在当前 App 的本机启动，直接使用原本的 Provider/CPA 配置。模型 API key、认证文件、模型配置、系统提示与 Pi 会话历史不作为 SSH Run 配置发送。
- 远端只安装随 App 固定的小型 Go helper；SFTP 回读校验 helper，hello 验证 nonce、OS/arch、路径与协议。首次安装保留明确批准；不再下载远端 Pi、Node 或项目依赖。
- helper 构建使用 `-trimpath -buildvcs=false` 和空 build ID，避免只改本地 UI/提交号就改变 helper SHA、要求重复安装；真正的 helper 源码、依赖或 Go 工具链变化仍按实际二进制 SHA 校验并显式批准，不放宽远端回读与协议校验。
- `ToolRunRequest` 只有 Run/nonce/workspace；严格拒绝新增 `env`、Provider、模型等字段。旧 Provider 投放 API 返回 410；新前端不显示或调用投放接口。
- 本地 pinned 扩展将 read/ls/grep/find 与原生 write/edit 的文件操作路由到 Go（grep/find 由 helper 内置的有界 Go 搜索执行，不依赖远端 rg/fd；旧 helper 返回需重装），再经 SSH 使用原 root-confined/no-follow/CAS 文件执行器。写入保留逐 Run 文件租约、项目授权、不可改写规则文件、版本冲突拒绝；无本机文件回退。
- bash 在远端项目目录执行，使用远端账号的 HOME、PATH 和允许的工具链变量。Go 批准后才发送命令；不复制 App/Pi 的环境变量、Provider key 或 runtime token。命令返回有界输出、实际退出码与清理状态，调用 ID 不重放。
- Browser 仍在本机，已有 SSH loopback 转发按原 Browser scope 使用。远端项目不启用本机 MCP、插件、Computer Use、原生本机 Shell 或本机文件工具回退。

## Key 与发布的含义

“Key 留在 App”指不自动导出当前 App 存储的各种凭据到 SSH。远端已有的部署身份、主机权限与用户命令自己的凭据来源仍属于远端账号；不承诺远端不读取它本来就有的 Key。构建通常不需模型 Key；部署若需要新的签名/发布身份，必须单独设计和授权，不能把 Provider Key 注入远端解决，也不能无凭据宣称部署成功。

App 必须在线负责 Agent 与模型请求；SSH 中断不会让远端继续对话。命令按远端 OS 账号执行，不是沙箱。用户批准的 Shell 可以访问项目外文件、网络与远端已有凭据，发布/外部服务等副作用不被撤销。显式外传文件内容仍然是命令本身的作用，不能把“不自动转发 Key”宣传为防恶意命令的 DLP。

## 会话、停止与断线

- 新 SSH Agent 使用 `ssh-` 命名空间的本地私有 JSONL；与原远端 Pi checkpoint 分离。旧远端历史、release 与项目文件不移动、不删除，不假装已迁移。
- 恢复依赖本机真实历史文件；缺失不会把远端 checkpoint 当成本机历史继续。继续任务、交接游标、每轮用量沿用既有结算规则。
- 工具会话按 connection epoch、Run、nonce、workspace 绑定，首次工具调用才建立，之前已持久化执行 fence。文件与 Shell 都固定于该会话的连接，旧会话从不跟随 authority 的重连；helper 拒绝已关闭 Run 的文件句柄，清理须等待已接纳文件操作完成。每条实际 Shell 使用原 `process.Supervisor` 监督进程组，并有独立超时。
- 运行中 Run 的连接丢失（路由器重启/断网）后，下一次工具调用只用已保存凭据自动重连（新主机指纹、首次安装、缺密码仍交给用户），在新连接上核对项目根身份并读取旧会话的持久回执；仅 `confirmed` 才在 SQLite 中把该 Run 的 fence 原子改到新会话（新 nonce/epoch，仅 `running` 状态），再在新连接上建立新工具会话（`internal/api/remote_tools_rebind.go`）。被断线打断的调用照常报错、不重放；回执未就绪就报离线、稍后重试。Run 清理开始后绑定冻结，不再迁移，引擎按当前 fence 结算。空闲（不再持有 Run/工具会话/转发）的 lost 连接会被回收，避免反复断网耗尽 64 条连接上限。
- Run 结束/取消须 join 远端命令，持久化清理回执后才清除执行登记。`HostBootIdentity=tool-session` 明示回执证明的是本 helper 工具会话，不伪造未启动的 OS 进程身份；其中每条真实命令仍由原生进程监督器确认退出。
- 断线/清理不确定仍走 SQLite unknown/quarantine；不因本地 Pi 退出就声称远端已停止。重连只读核对旧回执，不重放命令、写入或模型请求。
- SSH 连接由主机连接管理器持有，不属于某个 Bot/模型/Run；模型切换、正常工具失败、任务取消和长时间构建不主动关闭共享连接。没有累计查询/命令次数上限，也不添加固定两天的寿命。网络/服务端关闭、helper 退出、明确断开和持续无接收数据的连接级超时仍可结束连接。
- helper 协议 v2 按实际入队顺序分配递增请求 ID，只记录接收位置，不保留终身请求表或回包缓存；旧 ID 只拒绝、不再执行、不关闭共享连接。已取消但未写出的请求跳过，已开始写出的帧完成传输后按结果不确定处理，绝不自动重试副作用。
- 瞬时并发/队列限制只保护内存与当前请求，不作为连接使用配额；心跳不占普通工具 worker。存活观察沿用 5 秒探测/20 秒无接收数据窗口，不把单次慢查询等同于掉线。重连后只核验同一主机的旧回执，Run/epoch/nonce 必须匹配；本地 Run 收尾在解除隔离之前完成。

### 开源实现对照

- [Open Remote SSH：SSHConnection.exec / close](https://github.com/jeanp413/open-remote-ssh/blob/63b406e5806058e8df8421296011ad52de8ed95a/src/ssh/sshConnection.ts)：命令 channel 关闭只结算该命令，主连接显式关闭独立管理；native client 同样以长期 ControlMaster 复用认证连接。
- [VS Code：IPC 请求取消](https://github.com/microsoft/vscode/blob/aee59f2f5c113e35959fd9779f278dc048708c5e/src/vs/base/parts/ipc/common/ipc.ts)：取消定位单个 request，完成后移除 handler，不以终身调用数判定连接寿命。
- [VS Code：PersistentProtocol](https://github.com/microsoft/vscode/blob/aee59f2f5c113e35959fd9779f278dc048708c5e/src/vs/base/parts/ipc/common/ipc.net.ts) / [连接恢复](https://github.com/microsoft/vscode/blob/aee59f2f5c113e35959fd9779f278dc048708c5e/src/vs/platform/remote/common/remoteAgentConnection.ts)：依据消息编号识别已处理消息，ACK 后移除发送缓存；以收包静默/断链触发恢复。这里只借鉴生命周期与接收位置，不复制其消息重发为 Shell 命令重跑。当前 BotsTeam 不因此声称已实现 VS Code 同等级的透明 socket 恢复。

## 目录与连接

- 连接主机与工程目录独立：添加/重连只完成主机信任、认证和工具准备；就绪后显示“完成”，不查询目录、不创建/切换项目，关闭窗口保持连接。新建或打开远程工程时才显式选择主机及目录，并复用已有连接。
- 推荐私有工具安装区 `<远端 HOME>/.botsteam-remote`（不是工程目录），项目位于独立子目录，例如 `<HOME>/projects/app`。工程目录选择器从账号实际 HOME 开始。
- 将整个 `/home/<user>`、`/Users/<user>` 或 root HOME 设为运行区，会使其全部后代成为私有区，导致新建/打开项目被拒绝。现在明确诊断 `private_install_base_is_account_home`，表单提供 `.botsteam-remote` 修正入口；只改表单，保存/安装仍需用户动作，不 chmod、移动或删除现有远端目录。
- compact 地址支持 `user@host:port` 和方括号 IPv6。已保存主机重连只补本次凭据，使用真实 profile revision；编辑另设入口。主机信任为完整指纹的单一明确决策；安装另行批准。连接管理不提供工程目录选择，工程入口独立；关闭 UI 不断开连接。

## 检查与限制

- helper 协议测试覆盖秘密字段拒绝、远端 Shell/退出码、重复命令不重放、取消进程组、持久回执、并发停止、丢失开始 ACK 的清理、旧文件 Run/句柄不能跨重连或清理后写入，以及 HOME 冲突/私有区保护。
- 本地真实 bundled Pi + 假 OpenAI 服务 + 临时 loopback SSH/SFTP + 实际 helper/文件执行器/受监督 Shell 的集成夹具，检查本地 Provider 认证、远端读取/编辑/构建、远端文件不含 Provider 配置、清理回执与本地 JSONL。夹具只替代上传 helper 工件的 exec 分发，不是公网 VPS 或真实 CPA 验收。
- UI 行为回归覆盖地址解析、凭据清除、profile revision、不投放 Provider、不下载远端 Pi、目录修正、连续阶段推进、迟到响应与重复动作隔离。
- 真实 VPS、真实部署服务、物理手机与不同 OS/架构的新模式原生验收需另行执行；旧远端 Pi 验收不能直接沿用为新模式已通过的证据。
