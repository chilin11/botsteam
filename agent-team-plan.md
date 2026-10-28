# Kandev Office 增量方案（备选路线）

> 状态：源码核验后的设计修订，**尚未实现，也未完成运行实测**。  
> 修订日期：2026-10-27。  
> 审计底座：`kdlbs/kandev@0b1017d81547f44c6dddaf52ed1471767e499c1b`。  
> 本文保留 Kandev 增量路线及静态审计依据。按最新精简/自主扩展需求，当前主线改为[独立团队内核方案](/Users/chi/Documents/botsteam/team-kernel-plan.md)；以下不作为当前开发指令。原上传文件未修改。

## 1. 结论与不变的目标

**本路线可行，适用于优先少重写、愿意沿用 Kandev 产品模型的场景；当前推荐已改为独立团队内核，不直接 fork 整个平台。**

目标仍然是一支长期存在的开发团队：Leader 理解需求、安排工作、验收并组织集成；Frontend、Backend、Reviewer 等员工具有固定身份、独立模型配置和可跨项目复用的专业经验。用户通过一个工作台看清工作、变更、审批和成本。

但这不是“已有 Memory 表加几个页面”即可完成的轻量接线。两个真正的新工作是：

1. **可信交付闭环**：Agent 结束运行，不代表代码已被测试、审查、集成和批准。
2. **受控经验迁移**：有历史记忆，不代表有授权、可检索、可验证、不会泄露项目事实的专业知识。

推荐顺序是：**先跑通真实派工交付，再做小而完整的人工审核记忆，再加强并行集成，最后自动化提炼。** 不先建设完整知识管理平台，也不等所有 UI 做完才第一次交付代码。

### 第一版明确边界

- 单机、单个可信操作员；跨项目经验先限于同一 Office workspace 内。
- 首个平台为 macOS Apple Silicon；其他平台后续独立验收。
- 持久员工不等于常驻进程；无任务时不启动全部模型。
- 先验证一个可用 CLI/provider 路径，再验证第二个；不要求三个执行器同时上线。
- 保留现有聊天、任务、终端、Diff、审批和模型选择界面，增量扩展。
- 默认不自动推送、不修改生产环境、不自动更新用户主分支。
- Pi Desktop 不作为运行依赖，不读取其凭据、私有数据库或私有 IPC。
- 无向量服务、无新 Node 编排服务、无第二套任务调度器。

## 2. 上游事实与尚未证明的事项

### 2.1 本次直接核验的事实

| 项目 | 结论 | 对实施的影响 |
|---|---|---|
| 运行形态 | Go 服务嵌入编译后的 Vite Web UI；已有 Tauri shell | 不需要新造桌面壳或 Node Web 服务 |
| 构建完整性 | 后端单独编译时可能嵌入 fallback shell；根构建会同步真正 Web 资源 | “Go 编译成功”不能代替完整 UI 验收 |
| Office 稳定性 | 上游明确标记 experimental，生产默认关闭 | 固定提交、独立开发数据目录、保留 feature flag |
| Pi 执行路径 | 已有 `PiACP`、managed npm runtime、项目级 MCP 配置策略 | 复用 adapter；Pi Agent 自身仍可能需要 Node |
| FTS5 | 后端 Makefile 已使用 `-tags fts5`；使用 `mattn/go-sqlite3` | 沿用 CGO/FTS5 构建链，不另换数据库驱动 |
| 桌面生命周期 | 关闭窗口进入 `shutdown_and_exit` 并停止后端 | 不能宣称默认关窗后继续工作 |
| 许可证 | 仓库 LICENSE 为 AGPL-3.0 | 私用与分发/网络提供修改版服务的义务分别确认 |
| HTTP 身份 | 有 auth middleware；禁用认证时注入单用户 admin 身份 | 不将现有单用户模式宣传成多租户隔离 |
| 持久员工 | 复用 settings AgentProfile，身份受 workspace 约束 | 同一 workspace 下多项目复用，不新造 role 主键 |
| 独立模型 | 普通 profile 选择不永久复制其 model；已有动态 execution profile 绑定 | 优先验证动态绑定及 feature flag，必要时补具体 profile pin |
| 真派工 | Office 已桥接 core task 创建与 task starter | 不重造调度器；验证实际代码结果 |
| 并行隔离缺口 | 子任务默认 `inherit_parent`；Office create 拒绝 isolation/blocker 字段 | 先串行；并行前补经过授权的参数透传 |
| 项目记忆 | 读写按当前 agent ID；唯一键是 agent + layer + key | 同一 project namespace 仍是每个员工一份，不是真共享 |
| 记忆召回 | 已有 prompt builder 没有自动加载 AgentMemory | 需补受控的运行前检索/注入，不能仅新增 CRUD |
| 生命周期 | 已有重试、预算准入和 Work→Review→Approval→Done | 复用这些机制，新增的重点是绑定代码版本的交付证据 |

以上依据见第 12 节固定提交链接；第 12.1 节列出 Office 的关键调用点与改造接入位置。

### 2.2 本次没有验证

- 未安装构建依赖、未启动 Kandev、未运行上游 Go/前端/E2E 测试。
- 当前审计 shell 的 PATH 中未发现 `go`；这是本次没有进行构建验证的环境条件，不是项目不可行的结论。
- 未验证用户 CPA 网关的具体模型、认证、流式输出、工具调用、取消和计量兼容性。
- 未测量实际 CPU/RSS、启动时间、任务成功率或专业记忆收益。
- 未审计 Pi Desktop RACP 当前版本的外部可用性；本版不依赖它。

**源码存在 ≠ 运行可靠 ≠ 对用户配置兼容。** 下述阶段验收就是用来逐项消除这些不确定性。

## 3. 相比原方案的关键调整

| 原设计倾向 | 修订 |
|---|---|
| 第一批 PR 同时做多张表、服务、权限、检索、完整 Memory UI | 拆成底座验证、存储/权限、注入/UI等可独立验收的小 PR |
| 自动经验提炼早于完整代码交付验证 | 先有真实交付证据和人工审核，再自动产生候选 |
| 为团队单列 Orchestrator / Executor 抽象 | 复用现有 task/run/workflow/provider，扩展策略与验收，不双轨运行 |
| 把 `role_id` 当作新员工主键 | 复用 Office 持久 agent profile 身份，避免第二套身份系统 |
| `project` namespace 暗示共享项目事实 | 必须按实际 project owner 存储、按主体授权，不能只改前缀 |
| CLI idle、任务 done、代码成功容易混淆 | 运行状态保留上游，另行判断交付验收结果 |
| FTS5 就是检索方案 | 明确 tokenizer、中英文短语、短词、版本与代码标识符的验收 |
| 硬预算可由 Token/美元统计直接实现 | 区分估算/已报告用量，承认在途请求与未知计量的限制 |
| 后期再检查退出恢复 | 最小版本就验证重启、中断、重复事件与取消 |

## 4. 架构：不再新造一个平台

```text
已有 Tauri / 浏览器 + Kandev Web UI
                   │
已有 Go Backend：Office identities / tasks / runs / workflow / approvals
                   │
       ┌───────────┴─────────────────────┐
       │                                  │
交付策略与证据扩展                    经验 / 项目知识扩展
- 明确任务契约                       - 正确 owner 与读取策略
- 绑定代码版本的验收                  - 人工审核与修订历史
- 依赖 / 并发 / 取消守卫              - 检索、注入与使用记录
- 集成前核验与恢复                    - 后期候选提炼
       │                                  │
已有执行 profiles / ACP adapters        已有 SQLite / migration 体系
       │
已有 Agent 运行与 worktree 管理
```

不新增通用 executor interface、不重做事件总线、不另建任务数据库。不为图中每个框先建一组文件；先找现有 service 和生命周期接入点，只有稳定领域逻辑才独立成模块。

### 4.1 身份和领域映射

- **员工身份**：Office 持久 agent profile ID；职位名、显示名和模型名都不是身份。
- **角色模板**：Frontend/Backend 等职责说明，可复用但不能据此跨团队读取记忆。
- **执行配置**：普通 profile 的 `ApplyProfileConfiguration` 仅设置 provider-family，不永久复制 model/flags。独立模型优先复用已有动态 execution profile 绑定；启用其 feature flag 并核对运行实际使用的 profile/model。若这条路径过重，才在原路由中补最小 concrete profile pin，不再造 resolver。
- **跨项目上下文**：换模型不换员工 ID，但项目 B 使用新的 provider session，不自动带入项目 A 的完整对话；已有 continuation summary 也须按项目边界核对。员工经验持久化不等于供应商原生聊天会话可跨项目/跨 provider 迁移。
- **专业经验 owner**：完整 workspace 边界 + 员工 ID。首版不做跨 workspace 自动共享。
- **项目知识 owner**：现有项目 ID + workspace 边界。必须先核清 Office project、coding workspace、repository 和 worktree 的映射；不得用目录名或任意仓库路径当项目主键。
- **任务/运行**：沿用上游关联 ID；不能从 HTTP 请求体接收一个 agent ID 就信任其调用身份。

团队配置从上游 Settings/数据库/UI 进入，不新引入第二份权威 YAML。

### 4.2 默认团队和调度

持久身份：Leader、Frontend、Backend；Reviewer 按任务调用，身份和策略仍可持久。

- 小任务允许 Leader 单人完成。
- 明确边界的任务才委派；先串行验证，再并行。
- 首版全局最多同时运行 2 个模型执行进程，且包含 Leader、Reviewer、提炼器，不只是可写 Worker；复用并核验已有 scheduler 准入。
- Leader 等待子任务时应让出执行名额；如果现有 CLI 生命周期无法做到，就降低实际并行，不让父任务占满名额导致子任务永远排队。
- 同一员工首版最多 1 个可写任务；后期再允许多运行并处理记忆版本竞争。
- 任务有明确依赖、验收条件和修改边界；没有准备好上下文的任务不启动。
- 编译失败、接口冲突、超预算或多次无进展回到 Leader/用户，不生成无限自我修复链。

## 5. 必须先有的代码交付闭环

### 5.1 一次实际交付

1. Leader 得到目标、项目和约束，形成简短任务契约及验收命令。
2. 根据现有能力创建/委派实际 coding task；不能用 Office 内部消息代替代码任务。
3. Worker 在受管理的工作区完成修改并提交结果。
4. 后端/执行器收集真实 Git、命令退出码和日志引用，Worker 的文字摘要只作说明。
5. Reviewer 审查**特定 diff/commit**；不以另一位 Agent 的“我已经测试”代替证据。
6. Leader 组织候选集成，运行必要测试。
7. 用户查看 diff、测试与风险；首版由用户确认最终落地。
8. 完成后可人工提炼一条经验；交付不依赖提炼成功。

### 5.2 交付证据最小契约

逻辑字段，不是宣称上游已有此 API：

```text
task_id / run_id / attempt_id / workspace_id
repository_id / base_sha / result_sha
changed_paths / artifact_or_log_reference
checks[]: command_id, tested_sha_or_tree, exit_code, start/end time, log_digest
review: reviewed_sha, verdict, reviewer_identity, policy_version
integration: expected_target_sha, candidate_sha, checks, approval_reference
```

项目验收命令来自用户认可的配置；测试命令本身是代码执行，仍受与 Agent 相同的信任边界约束。固定模板之外的危险命令需确认。

**验收约束：**

- 未运行、被跳过、超时和取消不得记为通过。
- 没有自动测试的仓库可以记录人工验收，但必须明确显示“未进行自动测试”，不能伪造绿灯。
- Review、测试和批准绑定具体代码版本；修改源文件、换 commit 或改变目标分支后，应重新判断证据有效性。
- 测试期间产生源代码改动时，不能继续将旧 SHA 标为已验证；构建产物与预期忽略文件单独处理。
- 只保存经过脱敏的摘要，原日志受项目权限控制；不能把任意路径/URL视为可信证据并自动执行或获取。
- 收集器能降低误报，**不是对同一 OS 用户下恶意 Agent 的防篡改保证**。

### 5.3 多 Worker 集成

**现有接口限制必须先补：** `office/runtime/actions.go` 当前拒绝 `blocked_by`、`workspace_mode` 等字段；`task/service/service_child_task.go` 默认子任务 `inherit_parent`。不同 Agent/session 不自动等于不同 worktree。

先在现有 Actions → Office service → core task adapter/child spec 链路透传受校验的 isolation、blockers 和幂等身份，校验同 workspace、依赖对象与可选执行策略；复用 core 的工作区/依赖能力，不能只删除输入拒绝逻辑就算完成。增加参数映射和拒绝越权测试后，才开启并行可写任务。

每个并行可写任务一个已有 worktree；职责边界用于协调，不冒充文件系统访问控制。现有 Work→Review→Approval 的 participant/quorum 机制继续使用；补充 commit 绑定和集成验收，而不是重建 Review 系统。Agent 工作流表决、人的治理审批和最终 Git 落地分别记录；Inbox 中批准请求不等于 Git 已合并，副作用失败必须可见。

- 接口契约先行；按依赖完成顺序在独立集成 worktree 组成候选结果。
- 集成串行化；记录输入 base/worker SHA 和输出 candidate SHA。
- 冲突停在 integration blocked，保留各分支，返回 Leader/用户；不自动丢弃任一方改动。
- 最终落地前核验目标仍为批准时的 `expected_target_sha`，变化后重新集成/测试/批准。
- 首版不自动更新主分支；未来自动模式也只能通过受控门槛，不允许绕过门槛的工具路径。
- 不 force push、不自动删除脏 worktree、不以 `reset --hard`“回滚”用户目录。

### 5.4 幂等、取消与恢复

复用现有恢复/事件能力，增量验证以下不变量；只有发现缺口才补必要持久化：

- 同一任务 attempt 的创建/完成重放不重复建任务、重复提炼或重复集成。
- 数据库记录与 Git 操作无法成为一个事务；先记录意图，执行后记录观察结果，重启时对实际 Git 状态核对。
- 结果不确定时进入“需要核对”，不盲目重跑 Git 操作，也不宣称 exactly-once。
- 取消父任务后停止新派工、处理已启动子任务，并仅回收本系统拥有的进程。
- 中断不删除工作目录、不自动判成功，下一次启动能看到恢复/重试选择。
- 保留上游 Task/Run 枚举，避免再建一套权威状态机；交付门槛作为有版本的验收记录，UI综合展示。

## 6. 记忆 MVP：先可用、可解释、可撤销

### 6.1 三种数据，不混用

| 类型 | 主体 | 默认行为 |
|---|---|---|
| 专业经验 | workspace + 持久员工身份 | 同一员工跨项目读取，经人审核才允许注入 |
| 项目知识 | workspace + 项目 | 授权参与者共享；项目事实不自动跨项目 |
| 任务上下文/会话 | 现有 task/run/session | 保留原机制，不复制成一套新聊天库 |

原 runtime 的 `projects/P/key` 实际保存为“当前 agent + project:P + key”，授权函数只检查 workspace、memory capability 及 agent-self，并没有项目对象/成员判断。改成共享存储前必须补真实 project 归属和调用者权限；不能直接去掉 SQL 中的 agent 条件。

保留已有 operating/knowledge KV 作为工作笔记，不重复导入新经验表，不因为已持久化就自动视为 validated。新增领域仅承载受治理经验和真实项目共享知识；存储实现尽量复用已有 repository/migration 模式。

不从原有 `project:*` 前缀批量猜测归属或自动合并旧条目。先审计、只读展示，能确定 project owner 且获确认后再迁移；无法确定则留在原存储。

### 6.2 建议的最小数据设计

具体名称、外键和迁移按上游组织实现；以下是新增领域的数据要求，不是可直接复制的完整 SQL：

- `team_experiences`：owner、标题、问题/解决方式、适用条件/反例、技术栈/版本、状态、修订号、审核主体/时间。
- `team_project_knowledge`：project owner、kind、内容、修订号、修改主体/时间。
- 证据/修订/使用记录：按现有模式复用或附表，保留内容 digest、run/commit、审核依据、注入过的条目 ID + revision。
- 同一对象的编辑采用期望修订号，避免并发静默覆盖；审核后编辑必须撤销原审核有效性。
- role/project owner 不允许为空或相互混用；所有读取、搜索、编辑、导出和证据预览都执行相同作用域判断。
- 删除、撤销、stale 标记同步更新检索索引；支持重建索引与明确的备份/恢复。

状态统一为 `candidate / validated / rejected / stale`。`validated` 意味着“按当前审核规则有依据地批准”，**不表示该经验是普遍真理**。

首版不需要模型自评分 `confidence: 0.85`，也不凭使用次数自动提高可信度。成功测试证明了特定场景的结果，并不能单独证明总结出的因果关系。

### 6.3 跨项目晋升和证据隐私

项目完成并不会自动获得贡献通用经验的许可。默认关闭项目自动贡献，用户可明确允许人工提名。

晋升步骤：选取具体教训 → 改写为通用描述 → 移除项目专有内容 → 核对证据与适用条件 → 用户批准 → 建立专业经验副本。

特别注意：**正文脱敏，不等于来源元数据也安全。**

- 跨项目可见的是通用内容和允许公开的证据摘要。
- 私有项目名称、任务标题、代码、文件路径、commit 链接和原测试日志另受源项目权限控制。
- 无源项目权限者不能从经验页或导出接口反查这些私有细节。
- 删除来源或撤销访问后，不能留下能绕过权限的缓存；保留合适的失效说明，不自动公开历史快照。
- 经验发送给外部模型属于数据出站，遵从当前项目的 provider/数据策略，不因“本地存储”就视为从未外传。

### 6.4 检索与上下文注入

第一版采用结构化过滤 + SQLite 全文/关键词检索，不安装向量数据库。

顺序：**身份/项目授权 → 状态、有效期、技术栈过滤 → 搜索排名 → 去重 → 预算截断 → 注入并记录 revision**。

- 默认仅注入 validated 经验；candidate 只在审核界面显示。
- 每次默认最多 5 条，总计约 2,000 tokens；无相应 tokenizer 时保守截断并标记估算。
- 当前用户要求、项目政策、真实源码与测试优先于记忆。
- 把经验作为带来源的数据片段，不当作更高优先级指令；经验中的工具/权限指示不得修改系统权限。
- 同一运行的经验包有版本快照；不在每次事件中重复注入整个记忆库。
- 检索无结果应正常工作；相关性不足不强塞条目。
- 区分“被检索”“被注入”“Agent声称使用”“验收有改善”，后者需要评估，不能由点击/注入次数推导。

**FTS5 的工程要求：**

- 继续使用上游 `-tags fts5` 构建；发布前用实际二进制检查功能，不能用系统 sqlite3/Python 的能力代替。
- 英文和代码标识符保留词检索；中文先选择轻量 n-gram/已有 trigram 能力作为可评估基线，短词使用受限的转义字面匹配兜底。
- 字面匹配限制数据量和返回数，不能用它替代跨库无界扫描；不足时再决定引入分词/嵌入。
- BM25 的排序方向、转义、中文短词、框架版本冲突都需测试。
- FTS 不可用时显式显示降级状态，不能让搜索失败导致主应用无法启动。

本次独立 Python SQLite 实验：`unicode61` 存入“移动端布局避免按钮覆盖”，整句能命中，“按钮覆盖”和“按钮”均未命中。**这是 tokenizer 行为演示，不是对 Kandev 运行二进制的测试。**

### 6.5 最少 UI

复用现有 Agent Memory 页：专业经验、项目知识；本次任务使用记录放入现有 Task/Run 详情。

只需先支持新增候选、搜索、检查来源、人工批准/拒绝/标为 stale，以及显示“本次注入了哪些经验”。复杂组织图、自动合并重复项、知识图谱和高级导出不作为首个版本前提。

## 7. 安全、连接与成本：写清能保证什么

### 7.1 本机可信协作，不伪装成恶意 Agent 沙箱

worktree 防止文件修改相互覆盖，但多个进程以同一 macOS 用户运行时，通常仍可访问同一用户的文件、配置或凭据。应用内 ACL 管住应用 API，**不能替代 OS 级隔离**。

第一版只支持用户信任的仓库、工具和 Agent 配置；不承诺阻止恶意 Worker 读其他项目。需要处理互不信任项目时，使用受限制的容器/其他执行隔离，并单独核验 home、挂载、网络、凭据和工具可达性，不能仅增加 ACL 后宣布完成。

- 复用现有 HTTP/agent runtime 身份机制；调用主体从服务端上下文取得。
- 首版只绑定 loopback，不开放局域网；验证 Origin、认证与运行令牌边界。
- 禁止普通 Worker自行晋升 validated、修改预算、扩大权限或批准自身最终落地。
- 最小限度保留审计，不重复保存明文 prompt/密钥/原日志。

### 7.2 模型接入

首选现有 Kandev CLI/ACP adapters + 用户授权的 CPA endpoint。

先验一个 profile 的流式响应、模型选择、工具、审批、取消、错误恢复和用量报告；第二条路径通过后才宣传独立混合模型团队。不同 CLI 的 base URL、认证变量和 API 形态分别配置，不假设一个网关地址天然兼容所有执行器。

Pi ACP 专测项目 `.pi/mcp.json` 的生成、合并、清理与双 worktree 同时使用；桌面已有工具不会自动变成 CLI 工具。不得覆盖用户无关 MCP 配置或把 session token 留在可提交文件中。

Pi Desktop Bridge 暂不建设。未来只有得到公开协议、明确配对和能力协商支持时才单独立项，不读私有凭据，不把远程会话控制协议当作供应商 API 代理。

### 7.3 成本控制

复用已有预算与 cost tracking，先证明它覆盖实际选用的运行路径：

- 同时限制并发、总运行时间、单任务尝试次数、委派深度/次数与提炼频率。
- 产品默认额外修复最多 1 次；这是拟调整的策略，不是上游当前默认。上游已有普通失败重试、provider fallback 上限与 auto-pause；在原机制中配置/收紧，并区分传输重试与模型修复，不能再套一层重试导致次数相乘。
- 用量缺失标记 unknown，不能显示为零；Token 估算与供应商报告分开。
- API 标价估值、CPA 额度和真实账单分开，不把订阅额度当作美元已支付费用。
- 启动前做预算准入，运行中做停止/取消；若执行器缺少精确实时计量，要明确预算可能被在途请求超出，不能承诺绝对硬封顶。

## 8. 生命周期、升级与 fork 维护

- 首版桌面模式：明确显示退出将停止本地执行；有运行中任务时提示确认，重启后恢复/核对，不将 interrupted 当 completed。
- 后台继续运行是独立可选能力：必须明确 Go 服务归属、单实例锁、认证、GUI 重连和退出策略。不能只忽略窗口关闭事件就算完成。
- 使用独立 app identifier、数据目录、端口/配置和备份；不得覆盖已安装 Kandev 或 PI-Desktop 数据。
- fork 发布前禁用上游自动更新，或替换为自己的受签名更新渠道；现有 Tauri 配置指向上游，不能原样沿用。
- 每次数据库迁移前做一致备份；不能在运行中的 WAL 数据库上仅复制主文件充当备份。
- feature flag 关闭只保证扩展不参与运行，**不等于数据库已降级**。二进制回退兼容性须测试；不兼容则使用匹配备份恢复。
- 尽量做新增领域与小范围接入，保留上游配置/权限/事件路径；定期锁定新提交并做回归，不长期跟随未固定的 main。
- 分发时保留许可证及相关声明，确认 AGPL 对修改版源码、分发和网络交互适用的义务；若未来要闭源商业化，先解决许可路径，而不是假定可行。

## 9. 实施里程碑与止损条件

每个里程碑结束都应有可运行产物和真实结果。以下是待执行工作，不是已完成清单。

### M0：底座和单次真实派工验证（Go/No-Go）

**做什么**：固定源码、确认许可；依上游工具链构建原版完整 UI/Go/Tauri；独立数据目录开启 Office；接入一个可用 provider；Leader 串行委派一个小改动，交付真实 diff 和测试；验证停止、取消、重启；记录完整进程树的空闲/单任务 CPU/RSS。

优先测试动态 execution profile 绑定及对应 feature flag，明确普通 profile 不等于固定模型；如果该能力不能满足要求，先评估最小 profile pin。新增第二条模型路径时，必须从实际 run/CLI 观察核对两名员工各自选中的模型，而不是只看设置页。

**通过条件**：不依赖自造 executor 或私有 Pi Desktop 桥就能完成；Worker 真正在正确代码任务/工作区运行；GUI 能找到任务和结果。

**止损条件**：Office 无法可靠联动现有 coding engine，或所需 provider 不兼容。先缩小修复范围；若必须重造调度器，暂停新功能并重审底座，不继续堆 Memory/UI。

### M1：最小交付证据 + 人工专业经验闭环

**做什么**：复用实际任务结果并补必要验收记录；新增明确 owner 的经验/项目知识、权限、修订、检索；少量 UI 与执行前上下文接入；人工提名和批准，不启用自动提炼。

**通过条件**：项目 A 完成一次修改后，人工批准一条通用经验；相同员工在项目 B 的新运行可检索并注入，重启后仍在；同项目授权员工可共享项目知识；未经授权者在 API、搜索、证据预览、导出上均看不到私有项目内容。

**否定测试**：candidate 不被自动注入；审核后改动失效；错误 owner、跨 workspace ID、旧修订号、过期条目、中文短词和有害记忆都按规则处理。

### M2：两个 Worker 的可靠并行与集成

**做什么**：补齐 Office runtime 到 core task 的受校验 workspace isolation / blockers 参数链路；沿用已有调度/工作流，加入最小依赖契约和必要策略；Frontend/API 两个 worktree；独立集成候选；绑定版本的测试/Review/用户确认；冲突与重启恢复。

**通过条件**：一个小型全栈 feature 合成候选后通过集成验收；两 Worker 都结束但集成失败时任务不得完成；目标分支变化使旧批准失效；冲突、重复事件和取消不覆盖用户改动、不重复落地。

### M3：自动候选提炼和工作台补全

**做什么**：只从有验收记录的结果提炼；对输入大小、模型调用和并发设限；幂等生成 candidate；人工晋升；显示模型/状态/阻塞/注入经验与计量来源。提炼失败不影响交付结果。

**通过条件**：失败测试、缺失证据和模型虚构来源不能自动得到 validated；能关闭/撤销提炼；任务重复完成通知不产生重复候选。

不在此阶段默认开放自动晋升；即使未来开放，也需单独的低风险策略与可撤销审计。

### M4：可选增强，不阻塞核心版本

语义检索、跨 workspace 经验包、后台服务、多平台、Pi Desktop bridge 和高级组织图各自独立立项。只在有实际需求和评估结果时增加。

## 10. 建议 PR 拆分

| PR | 交付 | 验收 |
|---|---|---|
| 0 | 源码复用 ADR、独立配置、真实派工 smoke、性能基线采集方法 | M0，先作选型确认 |
| 1 | 交付证据的最小增量 + 记忆数据/owner/权限/修订 | Go 单测、负向权限、迁移/重启 |
| 2 | 检索、运行前注入、最小 Memory UI | M1 的 A→B 完整链路 |
| 3 | 并发/依赖和集成验收的必要扩展 | M2，包括冲突与恢复 |
| 4 | 有预算且幂等的自动 candidate 提炼 | M3，默认人工晋升 |

每个 PR 只补缺口，避免在第一个 PR 同时做完整编排器、知识平台与新首页。

## 11. 测试与效用评估

### 必测矩阵

| 类别 | 关键场景 |
|---|---|
| 构建 | 完整 Web 资源嵌入、CGO/FTS5、Tauri bundle 能启动 |
| 模型 | 一个与第二个 profile、工具与 MCP、取消、错误、计量 unknown |
| 身份/授权 | 员工换模型不换身份、同项目共享、跨项目/跨 workspace 负例、直接猜 ID |
| 记忆 | 状态/版本、撤销、删除索引一致、中文/英文/代码词、注入预算与恶意指令 |
| 隐私 | 正文与来源元数据分别授权、缓存失效、日志脱敏、外部模型出站策略 |
| 交付 | 测试真失败、无测试、旧 SHA、Review 后变更、主分支变化 |
| 并行 | 独立 worktree、依赖等待、冲突阻断、集成测试失败、已有脏目录 |
| 恢复 | 取消父任务、提炼失败、完成事件重放、Git 操作后落库前崩溃 |
| 桌面 | 关窗/退出行为、运行中退出确认、单实例、重启可见性 |
| 数据 | 升级、一致备份、匹配版本恢复、flag关闭不破坏主路径 |

### 不只证明“检索命中”

先做少量固定案例验证流程，再扩大为约 20 个跨项目任务的配对评估：相同仓库起点、任务、模型配置和工具权限，分别关闭/开启经验，随机化执行顺序，采用隔离数据库与会话，禁止把目标任务答案提前放进经验库。

比较首轮验收通过率、人工返工、重复问题、总 Token、时间和额外成本；记录任务个体结果与波动，不能用一次成功断言“越用越聪明”。安全、基本恢复和交付门槛不等待统计收益评估才实现。

## 12. 固定源码依据与本次核验记录

所有链接固定到本次审计提交，不引用浮动 main 作为未来契约。源码路径可验证存在；文档声明只代表上游说明，不代替运行测试。

- [发行形态与 Office experimental 声明](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/README.md)：发行说明约第 24 行，Office 约第 68 行。
- [AGPL LICENSE](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/LICENSE)。
- [完整构建入口](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/Makefile)：`build` 约第 291 行，`sync-embedded-web` 约第 482 行。
- [嵌入资源与 fallback](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/webapp/embedded/assets.go)：第 8 行。
- [CGO/FTS5 build/test](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/Makefile)：`build-kandev` 约第 262 行，`test` 约第 378 行。
- [SQLite 依赖与 Go 版本](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/go.mod)：Go 1.26.0、mattn/go-sqlite3。
- [Pi ACP adapter](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/agent/agents/pi_acp.go)：运行路径约第 87 行。
- [Pi MCP 注入决策](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/docs/decisions/0020-pi-project-mcp-config-injection.md)：第 9 行起的限制与处理。
- [桌面关闭/退出](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/desktop/src-tauri/src/main.rs)：第 114 行和第 357 行。
- [桌面打包与上游 updater](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/desktop/src-tauri/tauri.conf.json)：第 38 行。
- [HTTP 身份处理中禁用认证的行为](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/auth/httpmw/middleware.go)：第 33 行。

本次还检查了原方案列出的 10 个不同 Kandev 源码/文档路径：在固定提交均存在。执行了独立 SQLite 中文 tokenizer 小实验，并确认审计源码工作树无修改。

### 12.1 Office 领域：已追踪的复用与缺口

以下均为固定提交的静态调用链，不是已通过的集成测试：

1. **身份和独立模型**：[Office models](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/office/models/models.go) 第 48 行别名复用 settings profile；[ApplyProfileConfiguration](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/office/agents/service.go) 第 543 行区分普通 profile 和动态执行绑定；[scheduler integration](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/office/service/scheduler_integration.go) 约第 1050 行避免旧路由覆盖动态绑定。
2. **记忆真实 owner**：[runtime handler](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/office/runtime/handler.go) 第 312 行读取使用 `runCtx.AgentID`，第 335 行写入同一 owner；[SQLite memory](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/office/repository/sqlite/memory.go) 第 14 行的 UPSERT 冲突键为 `(agent_profile_id, layer, key)`；[namespace auth](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/office/runtime/memory.go) 第 48 行没有 project 对象授权。
3. **自动召回缺口**：[BuildAgentPrompt](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/office/service/prompt_builder.go) 第 719 行组装 continuation summary、instructions 和 wake context，并不自动检索 AgentMemory；已有 memory skill 的主动读写不是自动学习闭环。
4. **真实 coding task 桥**：[backend adapters](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/backendapp/adapters_office.go) 第 225 行起创建 core task，第 312 行起桥接 child task；[Office runtime create](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/office/runtime/actions.go) 第 72 行列出不支持的依赖/工作区字段；[core child task](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/task/service/service_child_task.go) 第 44 行起继承父项目并默认共享父执行工作区。
5. **不要重复建设的治理能力**：[failure retry](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/office/service/retry.go) 第 17 行起已有重试退避；[budget admission](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/internal/office/service/budget_admission.go) 第 33 行起在实际 launch 前检查；[默认 Office workflow](https://github.com/kdlbs/kandev/blob/0b1017d81547f44c6dddaf52ed1471767e499c1b/apps/backend/config/workflows/office-default.yml) 第 23 行起已有 Work→Review→Approval→Done 和表决门禁。它们不是自动测试、Git 合并及最终人工批准已经可靠完成的证明。

## 最终建议

**同意核心方向，不建议按原七阶段大蓝图直接开工。** 先用 M0 验证上游真实交付能力，再以 M1 的“实际代码结果 → 人工审核通用经验 → 下个项目的新运行复用”证明差异化价值。这个闭环成立后，才值得投入自动化提炼、复杂并行和更漂亮的团队工作台。
