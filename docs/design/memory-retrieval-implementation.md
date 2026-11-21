# 记忆召回：一次可独立交付的实施计划

**决策：先修「有资格却没进候选」和「存了却读不到」，再给显式 `memory_search` 接一个可关闭的本地编码器。** 前两项不依赖模型即可上线。本文为实施前合同，不是已实现或已验收说明。沿用 [现行边界](../MEMORY.md) 与 [V2 的行为验收](memory-v2.md#5-上线门槛对照的是行为不是命中数)；不做导航、跨会话接续、聊天搜索、跨项目自动提示或后台总结。

| 已复现的基线（不重读正式库） | 本轮可证伪的判断 |
| --- | --- |
| 2000 个汉字 + 300 B evidence 已完整入库；词法精确命中，runtime 却返回 `[]`。 | 不是 SQLite 丢字，是返回行加来源、解释及 JSON 转义后超出 6144 B。 |
| 起步检索先取全可见 Top100，再过滤环境、送达游标；100 条未知环境高分项能挤掉合格项。 | 不加大 TopK；把资格判断放到截断前。 |
| 「安卓怎么打包」「双击输入框没反应」「升级出错怎么恢复旧服务」分别漏掉 wrapper、焦点丢失、蓝绿回退；技术词及明确中文别名可中。 | 测改写补召；不能以提高近义召回为由牺牲 `Gradle wrapper`、`:app:assembleDebug` 或明确别名。 |
| 176 条有效 Bot 记录；164 条可溯源中 128 条在另一轮送达。 | 足以做小规模可见集对比，不证明采用、少问或需要向量库。 |

## 1．起步包：先筛，再排，再按最终字节装包（默认启用）

1. `internal/engine/memory_context.go:97` 保留原触发、游标审计、失效优先和通用刷新。只对非空具体目标 + Go 推导的可信工作区发起**词法**查询。
2. `internal/store/memory.go:654,764` 提取共用 task-owner 校验和可见范围谓词；增加内部 `SearchStartupMemories(..., env, excludeRefs, limit)`，不让 Pi 指定项目、环境或排除集。普通 `SearchTaskMemories` 仍允许本人跨项目经验及原有 global/project/task 范围。
3. 数据流：`当前 task ACL ∩ recorded/validated ∩ 本项目 ∩ source_environment 完全相等 ∩ 非 global → 排除已确认的同 id@revision → 原秘密/别名/长度过滤 → ExplainMemoryMatch → 原排序/Top100`。未知/无目录不回包；排除至多现有 128 个 pins，可在 scan 循环跳过，**不能在 Top100 后才跳过**。不同修订不被旧 pin 屏蔽；真实 refresh 沿现有重检合同，不把失效项当正文候选。
4. 在最终 packet 上逐条试 `json.Marshal`，加 header/换行后 ≤3072 B、正文 ≤2 条；放不下整条就试下一条，不剪正文、不发分页提示、不截原任务。ACL/失效审计失败不以语义或旧结果补位。

## 2．主动查：保留旧数组，给大记录一条读到末尾的路（默认实现）

- 入口在 `internal/engine/knowledge.go:42,94`；本地 `resources/extensions/control.ts` 和 SSH 的 `internal/remotessh/control.ts` 同步描述，不增加工具名，不给 runtime 开用户管理/历史修订 API。
- 协议：旧 `{query}` 保留原行/数组形状和 ≤5 条/6144 B；新版扩展在查询转发时带 `allow_deferred:true`。完整行优先按原次序尝试；**单行独放仍超预算**时才以 `{id,revision,representation:"deferred",trust,read_required:true}` 原位替代。仅当剩余预算不足不必把可整读行都降为卡片。`[]` 仍表示无可返回结果。升级后旧助手可继续发 `{query}`；部署顺序先 Go、后扩展，独立老后端不宣称支持新读法。
- 同名工具增加与 `query` 互斥的 `{ref:{id,revision},cursor?:…}`。从 run 得身份；每页重新校验 task/owner、现行 ACL、有效态、秘密过滤和**精确当前修订**（`internal/store/memory_audit.go:13` 还会查到 revoked，只可作为校验起点）。不可见/不存在/非活跃同一无资料错误；仍可见但已换版仅提示重搜，不返回新旧正文或改读历史。cursor 是与 id/rev 绑定的有界定位值，不是授权。
- 一页也是单元素 JSON 数组。页带 `id,revision,representation:"parts",parts:[{field,offset,text}],next_cursor,done`，按固定字段次序覆盖标题、完整正文、依据及来源/适用性/信任等详情；字符串分段取 Unicode 边界，`offset` 为该字段 UTF-8 字节位置。测**整个**序列化数组（含转义和游标）≤6144 B；游标必须向前，拒绝非法/越界值。搜索提示无正文；第一页不是摘要，须同版从头连续取到 `done:true` 方可依此行动。中途撤销、换版、超时或缺页则丢弃残段并重搜，不拼接不同修订。
- 新增/替换保留 `validateMemory` 既有单字段上限和 CAS；复用一个确定性 detail/page 编码器，写入前用最终规范化字段确认每页可推进、可在有限页内无损结束，否则明确拒写，不能成功后才发现不可读。可变查询解释/项目显示名不作为必读正文。旧记录同一路径按需编码；不迁移、不缩短、不批量改写正式数据。
- `internal/engine/memory_receipts.go:12`：HTTP 返回/预取均非 ACK。成功的 Pi 工具回执才把**暴露过的** id@rev 纳入失效游标；卡片/页不算整篇读完，连续分页在同 run 按同引用去重计数。整包仍以 prompt 接受为准；ACK 丢失、压缩、取消、marker 写失败沿现有保守语义。活动/marker 只含引用、结果码，不加 query、分页文本、模型输入、向量或私有错误。

## 3．语义：只在显式弱/零命中时补，不改自动包（默认关闭）

| 顺序 | 实施接口与停止点 |
| --- | --- |
| ① 守住精确项 | `internal/store/memory_retrieval.go:91` 保留 keyword 匹配与解释。非泛词查询在原结果中有完整技术标识（保留标点/词界）、完整专有短语或精确别名，即按原词法排序返回，**不调用编码器**。只有部分词覆盖或零命中且 query 有有效概念才进下一步；泛词、秘密样式、ref 读取直接跳过。 |
| ② 给编码器的输入 | `internal/engine/knowledge.go` 仅在上述分支调用新 `internal/engine/memory_semantic.go`。store 先取当前 run **可读且有效**的候选，不经过词法预过滤（零重叠也应有机会）；对每条执行同一 runtime 安全筛选。仅使用 query 和这些条目的标题/别名/正文；不拼聊天、依据日志、主机/路径元数据、provider 配置。可见候选超过试点上限 256 条则本次退回词法，不做全库向量 TopK 后验权。 |
| ③ 派生，不另立事实源 | Go 接口 `Embed(ctx, []string) ([][]float32,error)`；进程内 cache 最多 1024 项，按现行 `id@revision` 复用，编码器别名和输入模板随进程固定。只在授权主动查询中处理。未就绪或超预算退回词法，已完成的批次可以留给下次主动查询。不缓存 query、不启动后台索引、无迁移和向量库；归档/修订后重新验权/版本/状态。换权重必须换别名并重启 BotsTeam。 |
| ④ 合并 | 对有效且维度相同的向量作归一化点积，阈值按指定模型的独立标注开发集定、配置随 digest 锁定，不设伪概率；未校准模型限显式实验，不自动发布。保留第一条有据弱词法项，再试最多两条过阈值语义项，其余按原词法顺序；只按 id@rev 去重，同文不同 owner 不合并。语义并列以稳定 ID 排，标 `retrieval.method:"semantic"`，不伪造 matched_terms，不升级 trust。最终复用第 2 节预算器，语义不另占预算。 |
| ⑤ 失败返回什么 | 语义支路 1 s 截止，单工不排队，最多 16 个输入一批；取消即停，不重试、无常驻任务。服务出错短暂退避；超时、模型缺失、坏响应或版本不符只走词法，不转对话模型。 |

**实现接入：** 接受可信离线本机服务的 OpenAI 格式 `/v1/embeddings`，采用 E5 的 `query:`/`passage:` 格式。显式 `-memory-embedding-addr`、`-memory-embedding-model`，空配置关闭；不探测服务、不启动模型、不带权重、没有新增配置页。最初尝试的 GGUF 转换版不能稳定编码整批文本，因此下面以原作者 ONNX 作为复跑基准。详情见 [记忆文档](../MEMORY.md#本地语义补召实验性默认关)。

从 MIT [固定模型版本](https://huggingface.co/intfloat/multilingual-e5-small/tree/614241f622f53c4eeff9890bdc4f31cfecc418b3) 下载以下两文件放到 `$E5_DIR`。先核对 SHA-256，再在单独 Python 环境启动源码自带的验收脚本（不随包分发）：

| 上游文件 → 本地名 | SHA-256 |
| --- | --- |
| `onnx/model.onnx` → `model.onnx` | `ca456c06b3a9505ddfd9131408916dd79290368331e7d76bb621f1cba6bc8665` |
| `tokenizer.json` → `tokenizer.json` | `0b44a9d7b51c3c62626640cda0e2c2f70fdacdc25bbbd68038369d14ebdf4c39` |

```sh
uv venv "$VENV"
uv pip install --python "$VENV/bin/python" onnxruntime==1.32.0 tokenizers==0.23.3 numpy==2.5.5
TOKENIZERS_PARALLELISM=false "$VENV/bin/python" scripts/memory-e5-local.py --directory "$E5_DIR" --port 18085
```

另开终端，显式用临时库的质量门禁（不配置日常 App）：

```sh
BOTSTEAM_TEST_MEMORY_EMBEDDING_ADDR=127.0.0.1:18085 \
BOTSTEAM_TEST_MEMORY_EMBEDDING_MODEL=bots-memory-e5-onnx-ca456c06 \
go test -count=1 -v ./internal/engine -run '^TestMemorySemanticRealEncoder$'
```

## 4．按顺序验收与发布

以下均为**拟新增的门槛，不是成绩单**。每步用临时 SQLite/合成仓库，不接正式库、凭据或付费 provider。先合并 ①②，再合并默认关闭的 ③；④⑤单列结果，不能用前者替后者。

| 关卡 | 输入 → 必须观察到的结果 |
| --- | --- |
| ① 起步与 ACK | `internal/store` + `internal/engine/memory_context_test.go`：100 条高分未知/异环境和一批已送达同版项，再放一条低分同项目同环境有效项 → 低分项入包、干扰项全不进；他 Bot/异项目/global/无目录/撤销不入、改变 rev 先失效、预算极限不截尾、连续轮不重复、刷新仍审计。失 ACK 不伪造送达。 |
| ② 详情与兼容 | 用旧格式 fixture 和新 save 各造 2000 汉字 + 300 B evidence、引号/换行/HTML 转义、emoji、正文末尾「**不要发布**」与依据末尾限制。关键词 → 卡 → 逐页重组与 DB 逐字段字节相同；每次 ≤6144 B、旧数组可解析、小行仍直出；未完成不采用。跨 Bot ID、旧 rev、中途归档/改版权限、伪 cursor、远程工具同测；未知 ID 与失权不区分。检查 prompt、事件及 marker，无额外正文泄露、无每页增长的送达统计。 |
| ③ 确定性 encoder fixture（CI 必跑） | 新 `internal/engine/memory_semantic_test.go` 注入固定向量、spy 和阻塞/坏响应：精确词与显式别名排序不变且零编码；弱/零命中才可能补召；反例低于阈值为空。越权/失效哨兵既不入 encoder 输入也不出结果；同 id 错 rev、错 digest、错误维度、撤销竞态、超额候选均不采用。关闭/强命中/自动包/普通聊天零 dial，启用仅允许 loopback；代理、重定向、云 tag 必拒。100/256 条临时记录，报词法与确定性暖路径 p50/p95（目标额外 p95 ≤50 ms）、阻塞取消在 1 s 截止＋调度容差返回原结果。 |
| ④ 真编码器质量（可选运行，宣称收益前必过） | 用**已安装且离线**的具体 tag+digest，记录硬件、冷/暖延迟、cache 命中与回退次数。冻结阈值后，在未用于调阈值的三类改写各 ≥5 个、无关/相似反例 ≥10 个上与关键词同库盲标对照；原三例至少 2/3 从漏到正确 Top3，保留集正确 Top3 总数净增，精确词第一名零退步、反例新增错误 Top3 ≤1/10。暖手查 p95 <1 s。无本地服务/权重标 **SKIP，真实语义未知**；失败保留词法默认，不冒称 fake upstream 或手写 embedding 证明质量。 |
| ⑤ 用户收益（独立于送达） | 固定一批有可复用决定/方法及不适用条件的合成任务；同任务、同工作区、同执行模型、同工具结果，随机盲序对照「正常召回」和「屏蔽目标引用」，两组固定库、禁新增 save。分别计每题**已能回答却再次问用户**与**同条件重复无益探查**，标出必须执行的目标侧核对；盲评动作及独立产物/测试。有非零基线的两项各降 ≥30%，基线为零必须保持零，不称改善；必要检查和任务正确率不退、不适用案例零误用。脚本化 Pi 只证明接线；无真实自愿/本地执行对照则记「行为收益未测」，不拿保存/送达/命中数代替。 |

实施者按关卡补 `memory_enhancement_test.go`、`memory_context_test.go`、`memory_semantic_test.go` 和本地/SSH 工具合同；最后用临时 bundled Pi + fake upstream 定向核对 JSON、ACK、预算及隐私。更新 `docs/MEMORY.md` 区分已交付默认与可选实验；先发布可读性与候选修复，若真实质量/时延不过线只关闭编码器，不动原 SQLite 与权限。

### 本轮隔离结果

- 候选截断、长记录无损分页、修订撤销及份额上限均有回归；两项修复不需要外部编码器或迁移。
- macOS Apple M4 上用上面的 E5 ONNX，18 个改写查询正确 Top3：词法 2/18，混合 11/18；原 3 个漏召补回 2 个；3 个精确第一名不变；10 个无关查询新增 1 个误召。绝对阈值 0.855，并在至少 5 个候选时要求高于中位数 0.035；冷约 70 ms、暖 p95 约 9 ms（小型合成库，不外推到正式负载）。
- 真实对话模型是否少问、少查仍未测；不按命中或送达宣称行为收益，语义继续默认关闭。
