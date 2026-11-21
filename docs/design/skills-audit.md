# Skills 审计与修正

## 结论

保留 **Go 权威 + SQLite 项目/Bot 私有技能 + 按需检索/读取**。Skills 是参考文档，不是系统指令、权限授予或另一套执行运行时。不自动扫描用户/项目技能目录，不把完整技能库注入每次模型请求。

本次对照固定上游源码，未复制上游实现：

- PI Desktop `ef4baeb92f68ffef5db70b82fcdab2b059774075`：[管理 IPC](https://github.com/vastsa/PI-Desktop/blob/ef4baeb92f68ffef5db70b82fcdab2b059774075/apps/desktop/electron/main/ipc/skills-ipc.ts)、[技能提示目录](https://github.com/vastsa/PI-Desktop/blob/ef4baeb92f68ffef5db70b82fcdab2b059774075/packages/agent-runtime/src/plugin-skills-prompt.ts)。
- Pi `2a32a605a9f18a5f0191f65358a2e764b2f69fc7`：[Skills 文档](https://github.com/earendil-works/pi/blob/2a32a605a9f18a5f0191f65358a2e764b2f69fc7/packages/coding-agent/docs/skills.md)、[资源加载器](https://github.com/earendil-works/pi/blob/2a32a605a9f18a5f0191f65358a2e764b2f69fc7/packages/coding-agent/src/core/resource-loader.ts)。
- OpenCode `97178e54b8c0940719a64f1a8595c794cbf1e50b`：[技能说明](https://github.com/anomalyco/opencode/blob/97178e54b8c0940719a64f1a8595c794cbf1e50b/packages/core/src/skill/instructions.ts)、[技能工具](https://github.com/anomalyco/opencode/blob/97178e54b8c0940719a64f1a8595c794cbf1e50b/packages/core/src/tool/plugin/skill.ts)。

## 能力比较

| 维度 | BotsTeam | 参考上游 |
| --- | --- | --- |
| 存储 | SQLite，唯一键 project + Bot + name；当前行与修订快照同事务 | PI Desktop/Pi 使用技能目录或包；OpenCode 支持配置/插件/虚拟技能 |
| 发现 | `skill_list(query)`，同项目/同 Bot/active，最多 5 条、序列化数组最多 6144 字节 | 上游常把 name/description/path 摘要作为工具或系统目录 |
| 正文 | `skill_read(id/name)` 按需读取；身份由任务推导 | PI Desktop Skill 工具、Pi 读取 SKILL.md、OpenCode skill 工具 |
| 内置技能 | 可信 Go embed 文档，保留名，不可被私有技能覆盖 | 上游也区分内置/插件/用户内容 |
| 管理 | 元数据列表、新建、点击按需预览；本次修复保存断链 | PI Desktop 有更完整 CRUD、启停、导入与分发 |
| 更新保护 | `expected_revision`，陈旧更新和同名新建冲突 | 不把上游文件编辑接口等同于本项目的 SQLite CAS |
| 资源/兼容 | 文档正文，不提供脚本/附件包、原生技能目录兼容、市场或 slash invocation | 上游可支持 scripts/references/assets、目录或包工作流 |

后两项能力差异不是权限漏洞，也不是本次必须重写运行时的理由。

## 已确认并修复的问题

### 1. 新建表单没有对应保存接口

原表单提交 `POST /api/skills`，后端只注册 GET，真实请求落入静态兜底返回 `404 text/plain`。表单随后解析 JSON，显示的是解析异常。

新增认证 UI 的 create-only POST：仅接受 `project_id/employee_id/name/description/body`；检查项目、成员、保留名与文档大小，成功返回 201 和 ID/revision。同 owner 同名返回 409，不隐式覆盖。仍经过现有 UI 身份与 CSRF 防护，模型不走这个管理入口。

### 2. 普通保存会重新启用已停用技能

原 runtime 强制 `Active:true`，同名 upsert 覆盖 active。新增 `SaveRuntimeSkill` 在事务中保留旧 active 状态；新建默认启用。内部明确管理保存仍可修改 active，运行时读/检索继续过滤 inactive。此修复**不代表新增启停 UI/API**。

### 3. 修订有历史却没有丢失更新保护

原保存总是把当前 revision 加一，但不检查调用者读到的版本，旧正文可以覆盖最新正文，历史仍在但当前内容回退。

现在 revision=0 仅用于新建；已有 name 必须提供当前 revision。工具字段为 `expected_revision`，从最近的 `skill_read` 取得；冲突要求重新读取，不自动重试覆盖。检查、当前行与历史快照在同一事务，提交成功后才更新调用者对象，无数据库表迁移。

### 4. 项目技能正文无法展开

全项目列表刻意不返回私有 body，原 UI 却只对有 body 的记录提供展开按钮，因此只有内置技能可预览。

保留元数据列表；新增认证 detail `GET /api/skills/{id}?project_id=...&employee_id=...`，点击时读取并以文本显示。管理预览可看 inactive，模型 runtime 仍只读 active。错误 owner 返回 404；不会把所有正文加入列表或模型启动上下文。

### 5. 重叠刷新与迟到保存破坏界面状态

列表以递增请求序号和项目身份隔离，只渲染最新请求；旧成功/错误、A→B→A 的旧请求不能覆盖当前内容。刷新保留已选作者。保存单飞，失败保留草稿，非 JSON HTTP 错误显示状态；请求期间改草稿或换项目不清空新内容，也不由延迟定时器关闭新抽屉。

## 运行边界与验证

- runtime owner 来自持久 task/真实 Run，不接受模型提供的项目或成员身份；`skill_read` 和检索保持 owner + active 过滤。
- Pi 使用 `--no-skills`、私有配置快照与显式冻结控制扩展，不隐式加载项目文件/全局目录。动态正文仅作为工具结果，不改固定系统/工具 schema。
- 已加载进 Pi 会话的旧正文不会因 DB 后续停用被从历史抹去；停用阻止后续检索/读取，不是历史安全擦除。
- 测试入口：`internal/store/skills_state_test.go`、`internal/engine/skills_state_test.go`、`internal/api/skills_test.go` 和 `scripts/settings-regression.test.cjs`。覆盖冲突、历史、inactive、owner、创建/读取、CSRF、按需正文、刷新竞态与草稿保护。
- 本次检查使用临时 SQLite 和本地夹具；不修改正式技能/数据库，不调用付费模型。源码修复不代表已安装应用自动更新。
- 修复前测试实际复现了 POST 404 与陈旧修订覆盖；修复后 58 项界面回归、Store 全量 race、相关 API/Engine 的 Skills/Memory race、Go vet 与项目静态检查通过。
- 真实 Electron 43.4.1 + 隔离 Go 后端/SQLite 联调通过：表单创建归属指定 Bot，列表不返回私有正文，点击仅一次 detail 读取、正文按字面文本展示；同名再提交返回冲突、原记录仍为 r1、失败草稿和抽屉保留，页面错误 0。

## 作用域、目录与 `/skill`（第二轮）

- **作用域**：`skills.project_id` / `employee_id` 可为 NULL，NULL 表示"所有项目 / 所有 Bot"。旧表通过 `migrateSkillScopes` 重建（关 FK、专用连接、校验行数），唯一索引 `ux_skills_scope` 按 `ifnull(...)` 去重。可见优先级：自身（项目+Bot）> 项目 > Bot > 全局；同名时更具体的生效。
- **Bot 自存仍是私有**：`skill_save` 必须带项目和 Bot；放宽作用域只能由用户在设置里编辑（PUT `/api/skills/{id}`，`active` + `expected_revision` CAS；DELETE 带 `expected_revision`）。
- **名称/大小**：名称按 SKILL.md 规范正则；说明 ≤1024 字符，正文 ≤32 KB。
- **目录不进系统提示**：首个任务消息带 `available_skills`（最多 20 条 / 4096 字节，不含内置），会话标记记录 `SkillsSHA`，后续轮次仅在 sha 变化时重发（撤销时发空列表 + 说明），保持提示缓存。
- **`/skill-name`**：任务以 `/名称` 开头时引擎附上 `invoked_skill` 正文；输入框斜杠菜单列出当前项目+Bot 可见的技能，停用的不出现。
- **导入/导出**：导入只读取 SKILL.md 的名称、说明、正文，脚本与附件不导入；导出为复制 SKILL.md 到剪贴板。
- 测试：`internal/store/skills_scope_test.go`、`internal/engine/skills_context_test.go`、`internal/api/skills_test.go`（`TestSkillScopesEditAndDelete`）、`scripts/settings-regression.test.cjs`。隔离后端 + 浏览器确认作用域标签、停用样式、斜杠补全。
