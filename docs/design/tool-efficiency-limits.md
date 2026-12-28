# 工具效率：限制、复用与验证

本表针对代码工具和 Run 执行链路。各预算分别限制候选集合、内存估算、模型可见结果或执行风险；不是模型的上下文窗口。源码中的常量是运行时依据。

| 路径 | 当前约束与取舍 | 依据 |
| --- | --- | --- |
| `find` / `grep` | 保留 1,000 条路径 / 500 个匹配、64 KiB 输出预算、1 MiB 文本文件限制。避免把内部枚举量直接变成提示词长度。 | `internal/search/search.go` Budgets、Find、Grep |
| `read_symbol` / `test_impact` / `code_context` | 内部枚举统一为最多 4,096 条路径、256 KiB 路径预算；扫描按 64 MiB 估算工作量停止。超过预算仍报告截断或不完整，不承诺穷举仓库。 | `internal/search/search.go` IndexPaths；`internal/codeindex/{index,scan}.go` |
| 符号与影响分析 | 32 个请求符号，正文预算最多 32,768 字节，单符号调用方最多 32 条。影响分析最多 32 个文件；直接模式合计超过 24 个测试时折叠仅由同包推断的 Go 测试，报告 `omitted_package_tests`；`expanded` 展开。命令建议每类至多 12 个 Go 包或 Node 测试，超过时报告 `suggested_checks_capped`。 | `internal/codeindex/{symbols,impact}.go` |
| `code_context` | 默认估算 4,000 tokens，允许 512–12,000，候选片段选择另受 48 KiB 估算限制；不是完整 JSON 包络的硬长度。优先指定路径而非无差别扩大上下文。 | `internal/codeindex/context.go` BuildContext |
| 解析缓存 | 单个 Index 内完整文档 2,048 项 / 28 MiB、依赖摘要 4,096 项 / 4 MiB，按估算权重分别逐项淘汰；不是进程 RSS 上限。每次都重新检查路径和读取内容，按工作区身份、权限范围、路径及 SHA-256 复用解析，不依赖 mtime。身份或权限为空不复用。 | `internal/codeindex/index.go` parse、parseCache.get |
| 并发 | 单个共享 Index 同时最多两次扫描，单次源码扫描最多四路读；等待可取消。同一分区同一版本的并发解析合并；不跨进程复用，不合并写入、权限检查或不同工作区的结果。单文件直接读取不排在整库扫描后。 | `internal/codeindex/{index,scan}.go`；`internal/search/search.go` ScanPaths |
| `read_batch` | 每批 16 个文件、每文件 16 个区间、单文件 512 KiB、返回 64 KiB 预算。保留敏感路径单独授权。 | `internal/readbatch/read.go`；`internal/api/read_batch.go` |
| `apply_patch` | 8 条路径、128 KiB 补丁、512 KiB 文件。扩大写集合会提高版本冲突及部分写入的影响，保留全量写前检查。 | `internal/patch/patch.go` |
| Git | 256 条路径、路径合计 8,192 字节、单路径 1,024 字节，默认 5 条提交、最多 20 条，15 秒超时。`limit` 仅限制提交。若 `incomplete`，可按所需 `include` 单独查询，例如仅 `untracked`。只查已跟踪状态时不枚举未跟踪文件。 | `internal/gitref/inspect.go` Inspect、inspectCheckout、inspectView.file |
| Run 与外部服务 | 主程序 `BOTSTEAM_CONCURRENCY` 默认 8、环境变量范围 1–64；不随索引并发放大。代码查询服务池默认 4 实例、空闲 120 秒；ACP 无进度默认 5 分钟。保留模型长参数生成和清理余量。 | `main.go`；`internal/codequery/pool.go`；`internal/acp/bridge_progress.go` |
| 托管命令 | 管理器存活任务限制 32，单次等待最多 30 秒，命令超时最多 6 小时。等待结束不是命令成功，也不允许绕过写隔离转后台。 | `internal/engine/command_jobs.go` |

## 只在当前 Pi 请求里压缩

`resources/extensions/control.ts` 的 `attachToolContext` 和图片修复在 `context_with_system` 处理请求副本，保留系统消息、工具声明及中途增量的原始位置。普通 `context` 钩子返回修改后的消息时 Pi 可能把中途增量重放到首条系统消息中，见 `resources/pi-engine/docs/extensions.md` 的 `context`、`context_with_system` 和 `Dynamic Tool Loading`。

Git 每条路径只展示一次，保留暂存/工作区两套统计、归属和不完整标记。`read` 在相同路径、偏移、行数和正文完全一致时折叠；新 `read_batch` 回执按路径、完整版本和行号对齐，逐行比较原文（保留换行符），只折叠当前请求中前文已展示的连续相同片段，最少 256 个 JS 字符。旧回执没有 `details.readProjection=2` 时仍按整段精确匹配，避免升级后回写旧前缀。错误、强制读取和截断批次不复用；压缩移除前文后重新提供原文。保留完整的工具返回和持久化正文，不省略授权或读盘，不改 ACP 原生上下文。

本地 Pi 顶层文本 `read` 还支持跨窗口复用。只有两次都带 `details.nativeReadProjection=1` 的可见回执才启用，旧消息仍执行原精确匹配。每次请求按路径暂存最近一页，不跨请求保留；仅比较同一绝对行号的完整行，换行符也要一致。复用 `foldReadWindow` 的 256 字符下限，保留页末行、翻页提示和变化行；没有版本凭据，绝不推断整个文件未变。截断、强制读取、超过 2,000 行的窗口、图片、日志、嵌套脚本和 SSH 不启用新规则。先折叠再加协作提示。集成样本在两次实读间改写中间一行，原始回执 4,079 字节、第二页送模正文 219 字节；不是线上 Token 或往返节省量。

本地和 SSH 的项目 `grep` 只对带 `details.grepProjection=1` 的新回执应用 `compactGrepView`。同一结果按路径、行号合并内容相同的重叠行，`match` 优先于 `context`；无前后文且每文件只有一个命中时直接给出路径、行号、正文三列。保留搜索、跳过文件数和截断标记。重复命中、内容冲突、未知命中字段或不足 128 个 JS 字符的节省均保留原文。旧记录、运行日志和失败回执不转换。`turn_end` 的工具发现与 codemode 仍使用未压缩的 `matches`。不跨搜索猜测文件版本。

启动模型不匹配时，`internal/piruntime/startup.go` 复用设置完成后的原生状态读回；自动压缩设置如有变更仍单独读回。已经匹配的常规路径没有减少确认步骤。

## Pi 按需声明只读工具

引擎通过 `internal/engine/cache_stagger.go` 的 `applyRunCacheEnv` 设置 `BOTSTEAM_CACHE_KEY`。有该路由键时，启用延迟发现且允许文件工具的新 Pi 会话从首轮就固定提供 `read_batch`、`code_context`，以少量首轮声明换取后续稳定；旧会话按恢复时已有的工具集，不追补这两项。搜索结果不会自动改变此类会话的工具声明。显式 `tool_search`、角色权限或模型变化仍可改变工具集，不能保证供应商缓存命中。SSH 仅限当前允许清单，不改写权限。

无缓存路由键时保留按需声明：按 `turn_end` 的已完成顶层调用和结果配对。单轮 `read`、`find`、`grep` 合计涉及至少两个不同的项目相对路径，就在下一次请求加入 `read_batch`；`grep` 命中至少六个不同的 Go 或 JS/TS 系列文件时，同时加入 `code_context`。失败、日志读取、嵌套调用和未完成轮次不计。

`TestBundledPiOffersReadToolsAfterSearch` 验证无路由键时不增加首轮常驻声明，两项声明合计新增量以 2 KiB 为回归预算。`TestBundledPiCachePrefixAcrossOverlapAndResume` 对 Responses 和 Chat Completions 各八次有路由键的请求（不支持托管 Bash 的平台为七次）逐字节比较工具与历史消息，并校验缓存键、亲和标头、重叠读取及跨进程恢复。`checkGrepProjection` 从原始工具事件重建应展示的行，与第二次模型请求逐行核对路径、行号、内容及命中类型，要求该密集命中样本的正文至少减半。两者用随附 Pi、真实 Go 工具桥和本地脚本化模型，不预测线上命中率。

- `python3 scripts/tool-efficiency.py --hours 24` 的缓存部分按协议和同一 Run 内相邻请求的系统/工具指纹分组。仅统计有完整用量的已结算请求，按 `sum(cacheRead) / sum(input + cacheRead + cacheWrite)` 计算；缺失样本不能当作零命中，指纹相同不意味着网关路由、TTL 或历史内容相同。旧版 Responses 缺失系统指纹时只比较工具。新版本还识别 `input` 内的 `system` / `developer` 项，不采集正文。

## 同一成员会话的重复交付

`internal/engine/assemble.go` 仍从 `DependencyDeliveries` 读取已声明、已完成且获准的上游任务。首次和续接任务的原始提示保留整篇回复。普通成员任务有版本明确、至少 1,024 UTF-8 字节的内联回复时，在任务 ID 后附 `delivery_offset_v1`，即从任务目标开头到交付 JSON 的字节偏移。目标中出现伪造的交付标题不能替代这个边界。系统提示、工具声明和批次共用前缀不承载上游正文。

Pi 的 `compactDeliveries` 每次仅在当前请求内从前往后比对。父任务、上游任务、上游成员、正版本号和完整回复全部一致，且另一条任务消息中的全文仍可见，才将本次重复正文改为 `reply_mode: identical_in_context` 和 `reply_in_assignment`。新目标、权限、阻塞项和证据仍以本次为准；引用不是文件版本证明或验证结论。若压缩移除前文、版本变更、正文修订、边界不符、旧记录或审阅任务未标记，则保留全文。没有跨会话索引，不转发工具记录或源码，不替代编辑前读取。原生 ACP 不使用此投影。

`TestBundledPiMemberReusesOnlyVisibleIdenticalDelivery` 通过本地模型端点对 Chat Completions 和 Responses 分别启动三次随附 Pi，核对首次全文、续接引用、修订后恢复全文，逐字节比较已有消息、工具与缓存键。首请求的最新用户正文与投影完全匹配时，`model_observation.delivery_saved_bytes` 只上报该次正文差额（上限 32 MiB），不含交付内容、任务 ID 或路径。`python3 -B scripts/tool-efficiency.py --hours 168` 只汇总有该字段且已结算的首请求，不能据此推断计费 Token、缓存命中或省下的调查次数。

## 对话内操作与协作定位

`web/composer.js` 的模型行可直接切换，也可先点右侧推理档位再一次保存。项目会话写会话覆盖，单聊写 Bot 默认值；仍经过 Gemini 档位、ACP 范围、上下文压缩确认和版本回读。按 ↑↓ 浏览、→ 进入推理入口；搜索框回车仅在非空且唯一匹配时直接选择。输入法组合、权限提升确认和切换工作区的保护不变。

团队批次进度按已派任务而非成员去重，成员数与停止操作仍按 Bot 聚合。`web/team-block.js` 复用同一组任务节点生成任务图、状态入口和计数，优先定位待答问题与审批，仅导航，不替用户回答、审批或重试。失败设置入口只认结构化失败类型，不解析回复正文或从模型输出生成链接。`scripts/single-chat-layout-regression.test.cjs` 在真实 Chromium 检查键盘操作、焦点、窄屏与保存次数；会话、问题、团队和主对话测试覆盖取消、跨会话、已改派和延迟回执。

## 效率与用量设置

进入页面才请求当前根任务的 `conversation-usage?summary=1` 和全局 Pi 保活设置；仅传轮数、统计完整性和用量汇总，不向渲染进程传逐轮记录。后端仍按同一规则核算全对话，切换会话、离开页面、重复刷新均取消旧用量请求并丢弃迟到回执。色条为已结算 Token 构成，缓存占比复用 `TurnUsage.cache`，即缓存读取除以非缓存输入、缓存读取和写入之和。部分统计标明轮数与缺失，未知用量不填零。并发、队列和交互预留复用已有 `/api/status` 轮询，不修改调度策略；不据此推算成本或性能提升。

`POST /api/employees/batch/compaction` 只接受 1–128 个有 ID 与 `updated_at` 的成员，目标为 50–90 的整数或 0（关闭但保留各自阈值）。不默认选中任何人，排除已一致成员；有未保存角色草稿时阻止提交。确认后由 `employeeMu` 和同一数据库事务核对全批版本，删除或变更返回 409 并回滚。只有回执与重读成员配置一致才显示已核对，失败不自动重放。`TestEmployeeCompactionAtomicAndVersioned` 覆盖并发修改及字段隔离。

服务商的模型列表只证明目录接口返回过哪些 ID，不验证推理权限。`internal/modelcatalog/catalog.go` 从已有 models.dev 快照读取基础输入与输出参考单价，仅当模型来源唯一、服务地址精确匹配且两项均有效时随 `Hints` 提供；不为中转站套用上游价格，不写入模型配置或参与推荐和计费。

## 服务商模型选择与单次文本测试

参考查询时的分支源码：[Codex `2a75523` 快选、当前模型与完整列表](https://github.com/openai/codex/blob/2a755237a77d340c532f0c107531beb5405f61b5/codex-rs/tui/src/chatwidget/model_popups.rs#L201-L241)，[OpenCode `e35c4f7` 如何判定已有连接](https://github.com/anomalyco/opencode/blob/e35c4f7d9e9054b575b104c08826ea04d599c7e0/packages/tui/src/util/connected-provider.ts#L3-L16)。后者检查连接、目录和弃用状态，不推断实时推理成功。BotsTeam 在 `web/settings.js` 中保留完整目录，支持只看已选、多关键词交集筛选和按需展开参数。默认容量、目录资料和手动配置分开标记，推荐仅取当前列表返回的候选。筛选不改变选择，批量动作按筛选结果生效。

`web/provider-wizard.js` 只在 API Key/兼容服务的已选模型旁提供测试。自动获取列表仍是只读目录检查；测试独立要求用户确认计费风险、目标主机、协议、模型和固定短句。`POST /api/providers/test-inference` 要求 `confirmed:true`，与目录共用同标识、地址及协议的已存密钥检查，拒绝自定义提示词。`internal/piruntime/inference_check.go` 按四种协议发一次短文本请求（请求输出上限 64 Token，20 秒超时，读取上限 256 KiB），不跟随重定向或切换认证重试，不发送工程、会话、工具或其他模型参数。仅识别对应协议的 OK 文本，回传固定分类和 HTTP 状态，不回传供应商正文。切换地址、协议、密钥或编辑对象后废弃过期结果；取消等待不代表上游未计费。成功只证明此请求收到预期文本，不保证 Pi 完整配置、工具、流式、额度或长上下文能力。`TestProviderInferenceCheck` 使用本地 HTTP 端点，`scripts/settings-regression.test.cjs` 覆盖确认、过期回执、筛选和空列表；未以线上账户验证。

复查约束：草稿密钥绑定输入时的地址，变更地址或路径后清空并暂停自动拉取，不把旧密钥带到新地址。刷新目录保留已选项，不混入已消失的未选项；目录本身不算配置改动。保存必须先收到同 ID 的成功回执，再核对重读的地址、协议、已选模型 ID 及适用的认证标志，未核对不显示生效，不自动重试。脱敏回读只能确认密钥存在，不能验证密钥内容。文本测试若明确标为用户消息、截断或未完成，不认作成功。

## 长对话整理与恢复

`internal/engine/context_compaction.go` 只在 BotsTeam 发起的 Pi 压缩 RPC 没有指定保留要求时传入 `defaultCompactionFocus`。覆盖续接前的阈值检查、已开启的空闲整理和留空的手动压缩。要求在摘要中区分已执行检查、待验证项与过期证据，并保留最新目标、决策理由、代码位置和下一步。普通请求、已有历史与用户自填要求不改写；默认引导不作为用户保留备注展示。Pi 自己在轮内触发的恢复及 Antigravity 原生 `/compact` 保持原样。摘要由模型生成，不是凭证；不保证保留所有细节，也不保证跨压缩命中供应商缓存。

设置顶部可搜索分区和常用选项，只匹配静态标签与关键词。模型与角色页的自动压缩按角色保存，50%–90% 可逐点调整，60%、75% 和 90% 为快捷值；预览按当前模型窗口估算，不是实时占用或账单。关闭后保留原阈值。`TestThresholdCompactionRunsBetweenTurnsNotMidTurn` 验证时机，`TestBundledMemoryPromptReceiptCorrectionAndCompaction` 通过真实 Pi 和本地模型端点检查摘要请求及后续输入。

`web/context.js` 的主会话圆环展开后显示窗口剩余量、已用量和 Bot 自动压缩阈值；只使用主会话 `contextUsage`，不以累计计费量、子任务或缓存读取量代替。上一轮读数、压缩后估算、配置窗口与未知值单独标明。阈值差额仅按本轮原始读数和实际窗口计算，达到阈值不是压缩成功的证据。可从浮层跳转到当前 Bot 的全局压缩设置，不直接修改配置；`web/provider-wizard.js` 只在服务商页激活时复位该页滚动位置。悬停、聚焦或触摸可查看，键盘 Enter 进入、Esc 收起。

交互参考（查询时的分支提交，不等于发行版）：[Codex `8988ceb` 状态栏](https://github.com/openai/codex/blob/8988ceb862ebc00965dadb2fda119d478f9fdfcb/codex-rs/tui/src/chatwidget/status_surfaces.rs#L907-L912) 分列剩余和已用百分比；[OpenCode `87cd485` 上下文侧栏](https://github.com/anomalyco/opencode/blob/87cd485637992196b3d4f6aafb283a675b739f9b/packages/tui/src/feature-plugins/sidebar/context.tsx#L34-L42) 按数据可用性展示占比及缓存情况。BotsTeam 保留现有圆环与独立效率页，未把缓存占比混入窗口容量。

## 派工时复用协调者的定位

`internal/engine/dispatch_reads.go` 复用下文的读取窗口和引用规则。普通本地 Pi 协调者在当前 Run 内记录成功的顶层 `read` 和 `read_batch`，发生写入或影响范围未知的操作时清空。单人委派和批量派工提交后冻结坐标；只按成员自己的标题、描述（含验收条件）、具体文件分工及 `shared_context` 筛选。不从同级任务、上轮上下文或模型编写的工具参数中获取读取凭据。不增加普通派工的数据库查询。保存的工作流不套用临时建议。

先出方案的读取来自已批准修订的提案 Run。通过原有目录绑定复核后，在启动屏障放行前、引擎锁外一次回看最多 96 条工具事件（100 ms 预算），失败仅省略提示。不改方案、审批摘要、派工回执或权限。成员在新会话与延续会话的 `task_id` 之后收到 `suggested_read_batch`，共享前缀、系统和工具声明不变。已完成依赖的建议优先，共用 4 文件、每文件 2 段、240 行和 768 字节上限。提示不代替成员授权或读盘，不用于 SSH、ACP、审阅门、无文件能力或工作区不可用的任务。

`TestBundledPiDelegatesWritesAndPreviews` 和 `TestBundledPiBatchPlanDependenciesAndConvergence` 在协调者读取后改变磁盘内容，核对成员首个请求中的定位及下次请求中最新的 25 行窗口和版本。`TestPlanFirstRestart` 用持久化读取事件测试重启审批与两个成员的模型请求。`scripts/tool-efficiency.py` 按成员 Run 统计首次顶层调用前主任务已有读取、成员之后读相同路径的情况，首次重合用批读单列；不能据此确定行号相同、采纳建议或产生节省。

## 上游读过、回复中也点名的代码位置

`internal/engine/delivery_reads.go` 在本地 Pi 成员的当前 Run 内收集顶层成功 `read` 的请求窗口和 `read_batch` 的完整返回区间。前者不是实际返回行数的证明。只保留普通项目相对路径，排除私密、隐藏、日志、失败和未确认项。每个路径最多保留最近 8 个窗口，最多 64 个路径。已观察到对该文件的写入会清除旧窗口；切换执行尝试不沿用先前读取。只从成功交付的最终回复中提取明确提及的路径，最多处理 128 KiB、256 处引用。`文件:行`、`文件:起-止` 与 `文件#L起-L止` 必须落在上游窗口内，向前后最多扩展 12 行并合并重叠。没有行号时只建议最近一次不超过 120 行的小窗口。位置不是源码、版本或验证结论。

`delivery_version.cited_reads` 仅保存入选路径和坐标。`DependencyDeliveries` 在原有交付查询内按任务和完成 Run 取对应版本；普通本地 Pi 成员只在同父任务、同工作区路径标识、同交付修订、声明依赖、可读完整回复且启用文件工具时，得到 `dependency_deliveries[].suggested_read_batch`。每次分派合计最多 4 个文件、每文件 2 段、240 行，参数字段预算 768 字节，元数据紧张时先舍弃建议。建议不会自动执行，不改变工具声明。下游仍须通过自己的 `read_batch` 授权和读盘，检查返回的 SHA-256、路径状态和当前行内容；位置失效应重新定位。旧交付、审阅、SSH、原生 ACP 和不满足条件的任务仍按原方式接收回复。

本地 Pi 协调者有文件与规划能力时，`leaderReadBatch` 复用 `deliveryStates` 已取回的版本记录，不增加数据库往返。普通交付和先出方案的交付都在摘要裁剪、游标过滤完成后再生成一个顶层 `suggested_read_batch`。每份交付只能使用自己当前可见摘要引用的已观察窗口，再跨交付按路径合并重叠和相邻范围。跳过失败、审阅、修订不符、适用性未知或已失效的记录。沿用 4 文件、每文件 2 段、240 行与 768 字节参数上限；交付加提示超出 12 KiB 时保留交付、舍弃提示。已确认的交付在增量恢复时不重发。提示只进入当前用户消息，不自动读盘，不变更系统提示、工具声明、授权或交付游标。

`go test -race -count=1 -run '^(TestDeliveryRead.*|TestLeaderReadBatch.*|TestBundledPiDependencyReadsCurrentRanges|TestBundledPiMemberReusesOnlyVisibleIdenticalDelivery|TestBundledPiDelegatesWritesAndPreviews)$' ./internal/engine ./internal/api` 覆盖边界、版本更新及恢复。两个真实 Pi 成员和协调者通过 Go 工具桥与本地脚本化模型完成交接；两次交付后分别修改文件，验证下游与协调者各自取回新内容与版本。另测协调者原会话真实恢复后的工具声明、参数和回执。验证的是交付及可执行性，不是线上模型采纳率。

`scripts/tool-efficiency.py` 按同一主任务汇总多个已完成子任务同路径读取，以及成员完成后主任务读回的相同路径和一次批读命中多个路径的次数。只计窗口内能配对的成功顶层调用，成员读取须与完成事件同 Run，按调用内路径去重；不输出路径或读取最终回复正文。路径相同不代表版本、区间或目的相同，不可直接计作重复劳动或节省。

## 区分长工具调用和无新活动

`web/messages.js` 按 Run 与调用 ID 维护未结束的工具开始时间。主对话在工具调用满 10 秒后展示等待时长，并行时显示未返回项数和最早开始的一项；包含审批等待，不代表进程实际耗时。无打开工具且处在启动、响应或输出阶段时，满 60 秒无新活动才作静默提示。审批、提问、退避、清理和委派等待优先；重连时不依据静默推断卡死、失败或自动重试。主对话复用现有连接状态刷新，团队图复用现有可见时钟，不额外发请求。活动详情的请求诊断支持 `delivery_saved_bytes`，只对已结算首请求说明交付正文减少的字节数，非账单。

同一 Run 内有多个调用同时未结束、且其中一部分已返回时，主对话和团队图显示已返回数 / 已观察到的总数。按调用 ID 配对，只计顶层调用，全部结束后下一批重新计数。失败也算返回，不表示测试通过；时间仍从最早未返回的调用开始计算。

## 并行操作与失败记录定位

`web/team-block.js` 的 `actionText` 同时供聊天和团队成员状态使用。至少两个有明确顶层调用 ID 的工具未返回时，按改动、命令、读取、查找、其他工具汇总；最多展示两类，`×N` 是该类调用数，`+N` 是未列出的调用数，不表示完成或节省时间。并行摘要不拼接参数、路径或命令。单项沿用原状态，重试、审批和提问仍走各自流程。

`web/member-history.js` 在已有相邻探索分组中纳入完整批读和结束的代码查询，按调用次数而非文件数汇总。协作占用、明细异常、结果不完整、未确认和失败不并入这类分组。`web/activity.js` 渲染同一份记录时保留失败行引用，`web/workbench.js` 仅为当前选中任务汇集各 Run 的失败记录；有记录才出现定位入口，按列表从后向前循环，打开所在历史折叠并使用 `web/chat-scroll.js` 定位到吸顶栏下方。工具失败不是任务失败，不自动重试，不请求新数据。`scripts/member-history-regression.test.cjs` 覆盖相同调用 ID 跨 Run、折叠历史、重放修正及主会话跨轮隔离。

源码参考（核对时的分支提交）：[Codex `247d937` 的执行分组与失败边界](https://github.com/openai/codex/blob/247d9372d26b2b0cd596f32a68515392e3e232a5/codex-rs/tui/src/exec_cell/model.rs#L144-L162)、[只读操作分类](https://github.com/openai/codex/blob/247d9372d26b2b0cd596f32a68515392e3e232a5/codex-rs/tui/src/exec_cell/model.rs#L272-L282)，以及 [OpenCode `e35c4f7` 的行内失败交互](https://github.com/anomalyco/opencode/blob/e35c4f7d9e9054b575b104c08826ea04d599c7e0/packages/tui/src/routes/session/index.tsx#L3271-L3298)。BotsTeam 只用现有结构化状态，不从错误正文猜测权限或结果。

## 写入后直接带回测试范围

Pi 的 `edit` / `write` 收到 Go 确认的非私密、非空改动和 `impact_path` 后，或 `apply_patch` 完成且有 `changed_paths` 后，使用 Pi `ctx.executeTool` 调用已有 `test_impact`，不需要模型再发一轮请求。只处理 Go、JS/TS 系列、Java、Kotlin；单文件有新增语法错误时优先报告诊断。多路径补丁合并为一次直接分析。每个 Run 最多尝试四次，全部路径均已尝试时跳过；1.5 秒取消信号，建议最多 1,536 字节。工具不可用、失败、超限、确认不完整或取消时保留写入回执，绝不重放写入。此处只返回 `suggested_not_run`、不完整标记和结构化 cwd/argv，不执行命令，不构成验证证据。SSH 必须有对应允许项；原生 ACP 不经此 Pi 扩展。

当本地受管 Bash 已启用且在活动工具中，`afterWrite` 每个 Run 最多在一条测试建议附加 `same_turn`：检查就绪时，将本来就需要的独立只读操作与前台检查同轮发出，不同时写文件或读取检查产物。超过原有 1,536 字节预算先舍弃该提示。不改系统提示、工具声明或历史消息，不替模型执行命令。普通 Bash 仍须等退出并完成进程清理，不能将启动、等待或进度当成成功。Pi 同一条消息内先顺序预检再并发执行（`resources/pi-engine/docs/extensions.md` 的 `tool_call`、`tool_result`、Execution mode）。

`TestBundledPiPostWriteImpactAndStalePatch` 在支持托管 Bash 的平台用启动标志让真实 `go test` 与 `read_batch` 互等：测试已启动才放行批读，读完才允许测试结束，检查下一次供应商请求包含两条回执。只证明链路可用，并非线上模型采纳率。`scripts/tool-efficiency.py` 以可见命令形式粗分测试或检查，仅统计同 Run 同一消息内配对、等待至少 5 秒的顶层 Bash，分别列出当轮唯一调用和其间有同轮只读调用返回的次数。统计包含审批与失败，命令可能截断或误分类，不推算节省时间。

补丁规划失败保留首个 `recheck_path`，本地与新版 SSH helper 发现多处版本冲突时还按路径顺序返回 `recheck_paths`，复用写前快照，不返回新版本或文件内容。语法、版本和上下文错误分别给出修正提示。移动目标已发布而源文件删除失败时，`partial` 和 `changed_paths` 保留目标路径。

Pi 仅留本 Run 最近 32 个合格文件的路径、旧版本和上次成功读取的小窗口（每文件最多 4 段、120 行）。只有全部冲突路径都匹配补丁所用旧版本才提供 `suggested_read_batch`（`force:true`，总计不超过 240 行、1 KiB 参数）。仅指向旧坐标，当前行号可能变化；不自动读取、覆盖或重放补丁。`TestBundledPiPostWriteImpactAndStalePatch` 让本地脚本化模型取用建议，再核对实际下一请求中的两个文件正文与磁盘 SHA-256。`scripts/tool-efficiency.py` 分列 `recheckSuggested` 和 `recheckMatched`：下一次批读在新补丁前、顺序和区间一致且强制完整读回才匹配，仅记布尔字段。并发、调整范围或窗口截断可导致漏计，匹配也不代表冲突已解决。

## 读取时提示队友占用

写入时才发现文件归属冲突，已经浪费了一轮补丁生成。`Broker.ReadConflicts` 在本地与 SSH 的 `read`、`read_batch` 时顺带检查：只看同项目、同根目录、同 SSH、同绑定修订且仍在运行的可写成员，返回 `teammate_claim`（已占用，优先）或 `teammate_scope`（分工范围）。不占用文件、不返回任务标题或成员身份；只读任务不提示，单次最多 16 个路径。

Pi 扩展在结果 `details.readConflictV1` 记录当时的观察，请求投影据此在 `read` 前加一行、给 `read_batch` 加 `write_notice`。历史消息不重新查询归属，前缀因此保持稳定；`codemode` 内的嵌套调用和原生 ACP 不加提示。批量结果附加标记后若超过 64 KiB 回执预算就省略标记，正文优先。

提示只供规划，写入时的归属检查仍是唯一准绳，忽略提示照样被拒绝。`TestBundledPiParallelMembersWithFileOwnership` 用真实 Pi 和本地脚本化模型核对提示先于争用写入到达；`TestReadConflictsArePrivateScopedAndNonReserving` 核对隔离、释放和结束。事件只留布尔 `readConflict`，活动记录显示“队友负责中”，`scripts/tool-efficiency.py` 单列次数，不代表已避免冲突。

## 托管 Bash 的输出和进程回执

`internal/engine/command_jobs.go` 对 `verification.Classify` 接受的命令只留进程回执。普通 Shell 不能证明离线、确定性、依赖封闭或并发写入代次；`IsolatedCommand` 也只保证写隔离。`verification.ProcessSnapshot` 只计算工作区和命令标识，不为注定不可复用的结果执行前后两次目录遍历，不生成虚构的写入代次。按本机作业 ID 关联进程回执，不把供应商调用 ID 当证据库标识。仍由 `Finalize` 判定清理状态、退出码和 `recheck_required`，交付版本绑定及授权范围不变。可信输入的 `Sample`、`Match` 检查没有放宽。再次请求命令仍真实执行，不把退出 0 当成测试结论。

`resources/extensions/control-command.ts` 仅为新的本地托管 Bash 回执标记 `outputProjection=1`。`compactCommandView` 在模型请求中将相邻 `路径:行号:` 的相同路径提取为 `output_parts` 的 `line_prefix`；字符串片段原样保留，对象片段在 `text` 每行前补回该前缀即可还原。整条回执至少缩短 128 个 JS 字符才使用。旧版、错误、后台、截断、日志摘要以及 SSH 回执不转换。不跨命令引用输出，不改原始工具结果、进程状态、日志权限和持久化记录。

## 多 Bot 实时协作摘要

`web/team-block.js` 在每批任务结构图上方复用原等待区。按真实任务而不是 Bot 计数，剩余指本批未结束的任务，不包含已失败或已被后续任务替代的历史项。失败、待修改、阻塞单独提示。提问和授权优先；同一运行的待处理事件先于任务阶段刷新时也可定位。不代答、授权、重试或停止。普通项默认与提醒合计显示四行，超出可展开；需要用户处理和异常的行不受四行限制。完成项从摘要移除，图和对话仍保留。

执行中的行优先显示已发布清单的当前项、待办数量和首项，没有清单就用任务标题。没有根据工具调用数推算进度或剩余时长。`web/pipeline.js` 合并计划内依赖与持久化依赖 ID，按同一父任务、项目、对话和频道筛选，已完成上游不再列入等待。行尾的等待数只计本批直接等待这份交付的任务，前序批次来源不计入本批总数。显式队列、清理、暂停等状态优先。复用 `todo_update` 与现有事件刷新，不增加轮询、模型请求或额外存储。

`scripts/web-regression.test.cjs` 检查任务清单事件到聊天摘要、过期事件和回复隔离；`scripts/{team-block,pipeline}-regression.test.cjs` 覆盖多任务、跨批次、请求时序和取消。`PI_SCRATCH_DIR=$(mktemp -d) node scripts/delegation-diagram-browser.cjs` 用隔离 Electron 验证宽窄屏、焦点、键盘定位和展开收起。

## 复测

- `go test -v -run '^(TestCommandJobProcessOnlyEvidenceDoesNotSkipReruns|TestBundledPiCachePrefixAcrossOverlapAndResume)$' ./internal/engine ./internal/api`：同一测试命令实际执行两次，失败结果与包含分隔符的调用均绑定到真实交付；托管 Bash 输出在请求中逐行还原，恢复后前缀不变。
- `go test -run '^$' -bench '^BenchmarkCommandReceiptInputs$' -benchmem -benchtime=300ms -count=2 ./internal/verification`：256 个 4 KiB 文件，比较两次文件树采样与仅生成进程标识的成本，不含命令执行、授权和数据库开销。

- `go test -v -run '^(TestBundledPiPostWriteImpactAndStalePatch|TestPatchMoveKeepsPublishedDestinationOnDeleteFailure)$' ./internal/api`：用本地脚本化模型检查真实 Pi 的嵌套调用、下一次请求内容、实际文件和过期版本回执；另测部分移动。

- `go test ./internal/codeindex -run '^$' -bench '^BenchmarkProjectQueries/(WarmImpact|Impact)$' -benchmem -benchtime=6x -count=2`：同一检出目录、同一请求，比较冷查询和预热后查询；同时核对模块集合与不完整标记。不要把工具耗时换算成整体任务提速。
- `python3 scripts/tool-efficiency.py --hours 24`：本项目本地只读统计，可用 `--project`、`--db`、`--exclude-task` 选取样本。Bash 候选仅按可见命令外形粗分，不执行、不输出命令或正文；复合命令、截断和未配对事件可能漏计。不能用总 Bash 次数推算可替代次数，也不能把历史数据当作新版本已生效的证据。
- `go test -v -run '^TestBundledPiOffersReadToolsAfterSearch$' ./internal/api`：检查当前平台随附 Pi 实际收到的声明、声明字节数和工具结果。
- 统计脚本按 Run 的 `assistant_message_start` 分组；按调用 ID 中 `/` 排除嵌套调用，缺失轮次边界时不推断。比较相同窗口内的多路径 `read` 轮次、单独 `tool_search` 后紧接批读或代码上下文的轮次。前者不等于可减少的模型请求数，后者也不证明当时已满足按需声明条件。
- `go test -race ./internal/codeindex ./internal/search`，`node --test scripts/tool-efficiency.test.cjs scripts/control-wiring.test.cjs scripts/image-guard.test.cjs`，`node scripts/build-control-extension.cjs --check`。
