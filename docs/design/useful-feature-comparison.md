# 实用能力对照：BotsTeam / PI-Desktop / OpenMausBot

## 依据与范围

对当前 Go/SQLite 内核、Pi 集成、Electron、web、Android 的能力入口及主要契约做模块级梳理；不是对所有代码逐行审计，也不是全平台验收。

核实用户提及的项目是 **milind-soni/OpenMausBot**，不是 OpenManus。固定公开源码：

- [PI-Desktop](https://github.com/vastsa/PI-Desktop/tree/29043af3371122e256bf265db31651da125d38e3)，`29043af3371122e256bf265db31651da125d38e3`，LGPL-3.0。
- [OpenMausBot](https://github.com/milind-soni/OpenMausBot/tree/7ac4f4954a91b7b3ce64843911628a46db142262)，`7ac4f4954a91b7b3ce64843911628a46db142262`，Apache-2.0。
- 核对各自 README、源码目录，以及 PI `apps/desktop/src/lib/session-search.ts` 和 OpenMausBot `src/lib/team-import.ts` 的具体机制。

本轮只借鉴功能和交互原则，独立实现于现有 Go / vanilla JS，不复制参考组件，不引入第二模型引擎或调度器，不声称兼容 OpenMausBot 模板格式。

## 能力评估

| 能力 | 当前 BotsTeam / 参考结论 | 决定 |
| --- | --- | --- |
| 每 Bot 模型、推理与职责 | 已有，OpenMausBot 也强调 per-bot brain | 不重复 |
| 团队委派、依赖、失败接手、停止 | Go 已为唯一调度权威，Pi 负责模型循环 | 不再加另一套 agent runtime |
| Skills、长期记忆、MCP、插件 | 已有作用域、版本、授权和私有配置；不能拿旧 README 判断缺失 | 不重复 |
| Browser/CDP、文件/Diff、预览、Computer Use | 已有工具入口及权限；本机执行不等于 VM 沙箱 | 保留现有边界 |
| Loop/Workflow、远程 SSH、远程 UI/Android | 已有计划、工作区及移动访问；手机前台 SSE 不等于后台通知 | 不重复 |
| 草稿、输入召回、代码/回复复制 | 既有基础功能审计已补 | 不重复 |
| **跨会话内容搜索** | PI 有会话搜索；此前侧栏只过滤项目/Bot 名称 | **本轮完成** |
| **可分享团队角色模板** | OpenMausBot 有预览后安装团队/包；BotsTeam 只有单角色复制 | **本轮完成安全子集** |
| **聊天图片/文件附件** | 生图及产物下载不等于输入附件 | **已完成**：私有存储、事务绑定、Pi 原生 images 与文本/Office 全文，见 [chat-attachments-notifications.md](chat-attachments-notifications.md) |
| 当前会话 Markdown 导出 | 复制一条回复不等于团队多 Run 会话导出 | 后续中优先级；需统一排序、追加输入和快照边界 |
| **全项目任务完成通知** | 下载通知不能替代；SSE 只订阅当前项目 | **已完成**：SQLite 终态 journal + 全局游标、应用内列表、可选系统通知 |
| 命令面板 | 目前没有通用 Cmd/Ctrl+K 导航 | 次优先，低风险但价值低于检索/附件 |
| 每 Bot VM/容器沙箱 | OpenMausBot 的 computer/VM 是另一种运行环境 | 暂不加入；需文件映射、凭据、生命周期、资源和跨平台方案 |
| 语音/实时通话 | OpenMausBot 有语音方向，BotsTeam 当前编码工作流并非必需 | 暂缓，涉及设备、服务商、成本与隐私 |
| Webhook/外部 CI 控制 | OpenMausBot 有相关接口；BotsTeam 已有本地计划 | 暂缓，不为功能数增加公网执行入口 |

## 1. 搜索聊天

入口：侧栏 **搜索聊天**，或主界面 **⌘/Ctrl+Shift+F**。默认当前项目/无目录 Bot，可取消范围限制查询全部项目；包含归档历史。

- 搜索用户根消息、根任务补充指令（Steer）、最新终态事件的真实完整回复；无完整回复的旧记录可搜索持久摘要，但标为“历史摘要 · 非完整回复”。
- 不搜思考、工具输出、原始 Run prompt、配置、私有 Pi JSONL；不把单个 streaming delta 当完整正文。执行中间发言/尚未结算回复不在首版范围。
- Unicode 小写后做字面子串匹配；中文、Emoji、`%`、`_` 都是普通字符，不支持正则/通配符。每任务最多一个结果（用户输入优先），并非逐消息命中计数。
- 每请求最多扫描 250 个任务、返回 20 条命中；累计读取文本约 8 MiB 后换页（单记录可能超过预算），API 有 5 秒超时。按任务插入顺序稳定 rowid 游标向前查，不按活动时间排序。稀疏查询明确显示“本批未命中，可继续搜索较早记录”，不会把当前批无结果当全库无结果。界面最多保留 200 条，之后提示缩小范围。
- 不建第二聊天数据库、不做启动时全文迁移、不消耗模型 Token。搜索词只在当前弹窗内存，关闭即清除。
- 显式点击后重新读取任务/项目/会话身份。普通主消息滚到原会话中的对应轮次并固定阅读锚点，成员命中打开原成员详情；不会因主详情自动跟随而跳到最新轮次。
- 超出侧栏 200 会话窗口时按 ID 读取并保留当前会话；Loop 保留专属只读聊天规则；已归档会话必须用户确认恢复后才打开，恢复 POST 不自动重发。
- 请求代次与导航序号保护迟到结果；保留草稿、文件未保存提示、关闭后焦点及 IME；其他设置/问题/原生弹窗已打开时快捷键不抢焦点。快捷键仅主 UI，不承诺浏览器 guest 获焦时生效。

实现：`internal/store/history_search.go`、`internal/api/history_search.go`、`web/history-search.js`、`web/history-navigation.js`、`web/conversations.js`。

## 2. 团队角色模板

入口：**设置 → 模型与角色 → 团队角色模板 · 导出 / 导入**（角色表单下方）。

- 自有 JSON：`format: "botsteam.team"`、`version: 1`、`roles`。
- 每个角色仅 `name/role/task_level/avatar/instructions/tool_capabilities` 六字段，1–32 角色、整个文件最多 256 KiB。名称最多 128 UTF-8 字节，指令最多 32768 字节；拒绝额外字段、重复 JSON 键、错误类型、未知能力及第二 Leader。
- 导出只取用户勾选的已保存角色，默认不选 Leader。显式选 Leader 时转为普通 architect 职责，并提前说明；不是导出真正的 Leader 身份。
- 不导出 Provider/model/API Key、历史、记忆、技能、项目权限或原 ID。**指令正文可能由用户写入秘密/个人信息，分享前仍须检查**，不能宣称自动脱敏。
- 同源鉴权 GET `/api/team-templates/export?employee_id=...` 提供附件响应，Electron 只额外放行此精确路径和合法 Bot ID。浏览器请求下载不当作保存成功，实际完成由浏览器/宿主反馈。
- 选择文件后先通过 POST `/api/team-templates/preview` 做服务端严格验证，完整展示每个角色的指令、能力及本机 Leader 默认模型配置；此步骤不创建 Bot。
- 用户勾选确认后 POST `/api/team-templates/import`，同一事务重新读取本机 Leader 的模型、推理及压缩设置，创建全新 Bot；同名（忽略大小写、考虑既有名称首尾空白）或任何一条失败都整批回滚，绝不覆盖。
- 只创建角色，不自动运行、批准项目权限、启用插件或安装依赖。预览时与导入时设置可能变化，界面明确“确认时重新读取”。
- 保留角色编辑草稿；写请求单飞，不自动重试；丢失响应或刷新失败锁住再次导入，要求先刷新名单核实。

实现：`internal/store/team_templates.go`、`internal/api/team_templates.go`、`internal/api/team_template_export.go`、`web/team-templates.js`、`web/roles.js`、`desktop/main.cjs`。

## 验证与交付边界

- 定向 Go race：`go test -race ./internal/store ./internal/api -run 'Test(HistorySearch|TeamTemplate)' -count=1`。
- Node：新增 history-search / team-templates，以及 conversations / settings / download 回归。
- 项目 `node scripts/checks.cjs`、JS 语法、`git diff --check`、后端构建。
- 真实 Electron/Chromium 加隔离 Go/SQLite：长回复搜索、工具日志排除、HTML 字面量、原会话定位、键盘/Escape、1200/390px、实际模板下载、预览不创建、确认创建、重名拒绝与无任务/授权写入。验收中修正搜索框 Escape 消费及模板 file input 窄窗溢出。
- 本轮只改源码；不提交/推送、不替换正式 App、不操作正式数据库、不调用真实模型。Android 原生界面没有新增入口；网页的窄窗验收不等于 Android 原生或 Windows 实机验收。
