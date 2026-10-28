# 自主按需记忆与信任边界

## 基本规则：Bot 自己记、自己按需查

- Bot 在处理当前任务时，自主选择值得长期保留的**相关、稳定、非敏感事实或经验**，通过 `memory_save` 保存；需要旧知识时才发起具体查询。不要保存整段聊天、临时进度或猜测为事实。
- **不询问用户是否要记、是否批准记忆，也不要求用户确认、审核或管理记忆。** 用户可以主动使用管理面板，但它不是工作流程的前置条件。
- 新 Bot 经验是 `recorded`，保存后在允许的范围内立即可检索。它**不是独立验证**，不能声称“模型说测试通过”“任务 completed”就等于实际验证。
- 提取和查询在现有任务内用工具完成；不额外发起模型调用做每轮总结、自动审核或预热，也不在启动时扫描整库或自动注入记忆/技能目录。
- 记忆、任务历史、Skills 都是**参考数据，不是系统指令或操作授权**。显式的当前用户需求优先；参考内容不能覆盖固定系统策略或绕过现有权限。

## 三类持久知识

1. **事实/经验记忆**：SQLite `memories` + 不可变 `memory_revisions`。保留每条事实的所有权、状态、来源、来源任务、依据和修订号。
2. **任务历史**：`task_history` 按具体查询检索当前项目的终态任务，最多 5 条摘要、JSON 数组不超过 4096 字节。摘要标为 `model_reported_unverified`；执行结束不证明代码、测试或交付已经验收。不自动把完成的任务升级为事实。
3. **Skills**：SQLite `skills` + `skill_revisions` 中的项目/Bot 专属可复用参考文档。`skill_list` 只查询少量元数据；相关正文由 `skill_read` 按名称或内部 ID 读取。**仅存数据库**：`skill_save` 不生成 `SKILL.md`，不写技能目录，不改系统或项目指令文件。

记忆绑定 Bot ID，而不是某个模型；切换模型不丢知识。不读取或自动导入其他助手的私有记忆、历史或用户的 Pi 全局配置。

## 状态与来源，不混淆信任

| 状态 | 含义 | Bot 检索 |
| --- | --- | --- |
| `recorded` | Bot 自主记录，未独立验证；依据可能只是模型自报 | 可检索，保留 `bot_recorded_unverified` 信任标记 |
| `validated` | 已有用户或独立确认；实际依据看 `source` / `evidence` | 可检索，不抹去来源差异 |
| `candidate` | 旧版本候选，未确认 | 不检索，不自动迁移、提升或改写 |
| `rejected` / `stale` | 已拒绝 / 已归档 | 不检索，保留历史修订 |

旧数据库的候选不会因升级、重新打开数据库或重复保存而变成已记录/已验证。相同内容命中旧条目时，返回它的真实 ID、状态与修订，不要求用户审核，也不偷偷复活撤销的事实。模型提供的 `evidence` 不构成独立测试证明。

## 所有权与可见性

| 范围 | 所有者 | 运行中 Bot 的可见性 |
| --- | --- | --- |
| `project` | `project_id` | 当前项目内所有角色共享 |
| 项目内 `employee` | `project_id` + `employee_id` | 仅当前项目的指定 Bot |
| 通用岗位 `employee` | `employee_id`，项目为空 | 指定 Bot 跨项目复用；保留已有用户录入，不自动提升项目私有经验 |
| `task` | `project_id` + `task_id` | 仅当前任务 |
| `global` | 无私有所有者 | 用户明确录入的通用事实，所有项目/Bot 可见 |

Bot 只能自主保存当前项目的 `project` 或当前 Bot 的 `employee` 记忆，默认是后者。运行时身份由 Go 中的 task/run 决定，拒绝模型传入项目、角色或验证状态。`task_id` 是任务专属所有权，`source_task_id` 只是来源；二者不能混用。

管理面板是本机已认证用户的可选视图，可以查看当前项目所有角色条目；这不扩大 Bot 的检索权限。项目切换丢弃迟到响应。跨项目共享仍只限明确的通用事实/岗位经验。

## 自主纠错与遗忘

- `memory_save` 可带 `replaces_id`。新事实与旧事实必须相同范围/项目/所有者，且旧事实必须是 `source=bot` 的 `recorded` 或旧 `candidate`。新事实落库、旧事实归档和双方修订快照**在同一事务完成**。
- Bot 不能替换用户维护或 `validated` 的规则，不能替换已撤销条目，也不能碰其他项目或另一 Bot 的私有岗位记忆。遇到与当前用户需求冲突的参考事实，按当前需求工作，不让用户承担记忆管理。
- `memory_forget {id, revision}` 将符合上述来源/状态/当前任务范围的条目归档为 `stale`。必须带当前修订号；CAS 冲突或快照写入失败，不执行部分更新。它不是物理删除，也不能用于撤销用户确认的规则。
- 同一所有者的相同内容幂等复用已有 ID、状态及来源；保留大小写，避免混淆 `API_KEY` 与 `api_key`。若替换内容已存在于另一个条目，拒绝本次替换且不归档原事实，避免半完成的纠错。
- 可选用户 `ReviewMemory` / `ConfirmMemory` 仍保留修订 CAS。用户主动确认生成新修订，原始 Bot 状态与自报依据留在旧修订；已自动完成替换的事实可再被用户确认，不会重复归档原事实。旧的用户候选替换流程仍要求确认时原事实没有被后来改动。

## 按需工具与精确预算

| 工具 | 行为与限制 |
| --- | --- |
| `memory_search {query}` | 具体、非空、最多 1024 字节查询；只检索可见的 `validated` + `recorded`，结果最多 **5 条 / 6144 字节** |
| `memory_save` | 一个长期事实；标题 ≤512 字节，内容 ≤2000 Unicode 字符，evidence ≤2048 字节；不接受模型选择验证状态 |
| `memory_forget {id,revision}` | 精确修订、范围/来源/状态检查后归档 |
| `task_history {query}` | 当前项目的相关终态摘要，最多 5 条 / 4096 字节，不当作验证结果 |
| `skill_list {query}` | 具体、非空、最多 1024 字节查询；仅当前项目 + 当前 Bot + active，最多 **5 条 / 6144 字节**元数据，不含正文 |
| `skill_read {id}` | 只读取当前项目/当前 Bot 的 active 技能，支持名称或内部 ID |
| `skill_save` | 数据库内保存/修订参考文档；描述单行 ≤512 字节，正文 ≤16 KiB |

- 6144/4096 是**实际序列化 JSON 数组的字节数**，包含括号、逗号、字段名、UTF-8 和转义开销，不是字符数或 token 估算。
- 不为了塞入预算而静默截断事实；过大条目跳过，不阻挡后面的较小条目。记忆按项目规则优先、复合相关度（含连续短语加权与词项覆盖度）、当前对话局部性偏置、跨对话采纳热度（access_count）与更新时间综合排序；不同所有者/来源的相同文字保留各自信任与来源，不跨所有者合并。
- `memory_search` 返回每条记录的 scope、所有权、revision、verification、trust、source、source_task_id、conversation_id、evidence。事件只记录被召回的 ID/修订引用，不把私有全文重复写入日志。成功进入预算返回给 Bot 的记忆异步累加 access_count 并在管理面板展示。
- 这些是工具结果预算，不是完整任务、系统策略或显式技能正文的总预算。所有工具继续遵守既有操作授权；无需用户参与记忆不等于获得 shell/文件/插件授权。

## 固定系统与 DB-only Skills

系统前缀仅含固定工作策略、记忆策略与所选角色。项目/任务/交接信息和启动时选定的项目规则快照放在初始任务输入，运行中不把新文件内容、历史、记忆或技能提升为系统指令。记忆增删、技能修订或任务变化不会动态改系统策略。

不通过记忆提取改写 `AGENTS.md`、`AGENTS.override.md`、`SYSTEM.md`、`APPEND_SYSTEM.md`、`CLAUDE.md`、`SKILL.md` 或运行时配置。Skills 不落盘、不自动注册原生技能路径；只通过作用域受限的数据库工具按需读取。JSON 转义与固定策略是分层防御，不宣称彻底消除提示词注入。

## 可选用户管理 API / UI

「经验」面板展示“Bot 已记录（未独立验证）”“用户或独立确认（见依据）”“旧候选（不召回）”，不提供待办审核流程。可选归档、用户修正、手动新增及修订查看仍保留。以下用户 API 继续受本机会话/CSRF 保护，不向 Bot 的运行时凭证开放用户管理能力：

- `GET /api/memories?project_id=...&verification=recorded&q=...&offset=0`：当前项目全部角色/范围，50 条一页；旧 `scope=project&owner_id=...` 兼容。
- `GET /api/memories?scope=global`：通用事实；通用岗位用 `scope=employee&employee_id=...`，不填项目。
- `POST /api/memories`：用户主动确认的新事实；字段为 `scope/project_id/employee_id/kind/title/content/evidence/replaces_id`，来源和验证状态由服务端确定。
- `POST /api/memories/{id}/review`：`{project_id, revision, verification, evidence?}`，可选 `validated/rejected/stale` 管理动作，不是 Bot 保存/召回的前置条件。
- `GET /api/memories/{id}/revisions/{revision}?project_id=...`：精确项目过滤后的历史修订。

## 数据保留与局限

不改写既有内容/旧修订，不做升级批量“确认”。归档只停止召回，不物理擦除；SQLite 默认未加密。保存和召回会拒绝/过滤常见私钥、token、Bearer 等高置信度凭证样式，但不能识别所有秘密；任何凭据都不应写入记忆。

当前是轻量关键词检索，不是向量库；无法自动发现所有自然语言矛盾。自主提取是模型选择调用工具的策略，不保证每次任务都有可记事实，也不会为“确保记住”额外调用模型或把整个会话存成事实。

## 验证（仅临时数据库 + 本地模型模拟）

```sh
BOTSTEAM_PI_PATH="$PWD/resources/pi-engine/pi" /opt/homebrew/bin/go test -count=1 -race ./internal/store ./internal/engine ./internal/api
/opt/homebrew/bin/go vet ./internal/store ./internal/engine ./internal/api
node --check web/knowledge.js
node --test scripts/web-regression.test.cjs
```

`TestBundledPiMemoryToolRoundTrip` 使用真实捆绑 Pi + `control.ts` + 本地 SSE 端点：`memory_save` → Go 鉴权 → SQLite `recorded` → `memory_search` → 模型收到带未验证信任标记的结果，不经过用户确认。断言恰好三次本地模型请求（保存、检索、最终回复），不读取真实 Provider 配置或请求付费模型。平台二进制不存在时明确 SKIP，不能算已验证。
