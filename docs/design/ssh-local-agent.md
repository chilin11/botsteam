# SSH 工作区：本地 Agent，远端工具

## 当前边界

- Go/SQLite 仍是唯一任务、身份、权限、用量与终态权威；使用原有 Pi Client 和事件泵，不增加模型代理或第二调度器。
- Pi 在当前 App 的本机启动，直接使用原本的 Provider/CPA 配置。模型 API key、认证文件、模型配置、系统提示与 Pi 会话历史不作为 SSH Run 配置发送。
- 远端只安装随 App 固定的小型 Go helper；SFTP 回读校验 helper，hello 验证 nonce、OS/arch、路径与协议。首次安装保留明确批准；不再下载远端 Pi、Node 或项目依赖。
- `ToolRunRequest` 只有 Run/nonce/workspace；严格拒绝新增 `env`、Provider、模型等字段。旧 Provider 投放 API 返回 410；新前端不显示或调用投放接口。
- 本地 pinned 扩展将 read/ls 与原生 write/edit 的文件操作路由到 Go，再经 SSH 使用原 root-confined/no-follow/CAS 文件执行器。写入保留逐 Run 文件租约、项目授权、不可改写规则文件、版本冲突拒绝；无本机文件回退。
- bash 在远端项目目录执行，使用远端账号的 HOME、PATH 和允许的工具链变量。Go 批准后才发送命令；不复制 App/Pi 的环境变量、Provider key 或 runtime token。命令返回有界输出、实际退出码与清理状态，调用 ID 不重放。
- Browser 仍在本机，已有 SSH loopback 转发按原 Browser scope 使用。远端项目不启用本机 MCP、插件、Computer Use、原生本机 Shell 或本机文件工具回退。

## Key 与发布的含义

“Key 留在 App”指不自动导出当前 App 存储的各种凭据到 SSH。远端已有的部署身份、主机权限与用户命令自己的凭据来源仍属于远端账号；不承诺远端不读取它本来就有的 Key。构建通常不需模型 Key；部署若需要新的签名/发布身份，必须单独设计和授权，不能把 Provider Key 注入远端解决，也不能无凭据宣称部署成功。

App 必须在线负责 Agent 与模型请求；SSH 中断不会让远端继续对话。命令按远端 OS 账号执行，不是沙箱。用户批准的 Shell 可以访问项目外文件、网络与远端已有凭据，发布/外部服务等副作用不被撤销。显式外传文件内容仍然是命令本身的作用，不能把“不自动转发 Key”宣传为防恶意命令的 DLP。

## 会话、停止与断线

- 新 SSH Agent 使用 `ssh-` 命名空间的本地私有 JSONL；与原远端 Pi checkpoint 分离。旧远端历史、release 与项目文件不移动、不删除，不假装已迁移。
- 恢复依赖本机真实历史文件；缺失不会把远端 checkpoint 当成本机历史继续。继续任务、交接游标、每轮用量沿用既有结算规则。
- 工具会话按 connection epoch、Run、nonce、workspace 绑定，首次工具调用才建立，之前已持久化执行 fence。文件与 Shell 都固定于原连接，不跟随 authority 的重连；helper 拒绝已关闭 Run 的文件句柄，清理须等待已接纳文件操作完成。每条实际 Shell 使用原 `process.Supervisor` 监督进程组，并有独立超时。
- Run 结束/取消须 join 远端命令，持久化清理回执后才清除执行登记。`HostBootIdentity=tool-session` 明示回执证明的是本 helper 工具会话，不伪造未启动的 OS 进程身份；其中每条真实命令仍由原生进程监督器确认退出。
- 断线/清理不确定仍走 SQLite unknown/quarantine；不因本地 Pi 退出就声称远端已停止。重连只读核对旧回执，不重放命令、写入或模型请求。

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
