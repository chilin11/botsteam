# 团队轮次交互：一个 Bot，一行

状态：已实施。第一阶段（第 9 节步骤 1–7，前端）：`web/team-block.js`、`web/member-detail.js`、`web/team-block.css`；第二阶段（第 8 节）：`handoff.headline` 与提示词，实际做法见第 8 节。回归见 `scripts/team-block-regression.test.cjs`、`internal/engine/handoff_headline_test.go`、`internal/store/handoff_headline_test.go`。视觉稿见 Design 画布「BotsTeam 团队轮次交互设计」（执行中 / 已结束 / 失败与需要你 / 成员详情四个画板）。

## 1. 问题

团队执行时，同一个 Bot 同时出现在五个地方：

| 位置 | 现在的实现 |
| --- | --- |
| Leader 消息里的流水线 | `pipeline.js`，横向阶段图，默认折叠 |
| 时间线里的成员发言卡片 | `app.js` `createChatCard` + `messages.js` `ConversationUI.layout`（`.team-member-call`），长回复用 `setReplyClamp` 折叠 |
| 右侧成员栏 | `team-rail.js` |
| 输入框上方工作清单 | `todos.js` |
| 侧栏成员「运行中」 | `app.js` `renderSidebarBots` |

啰嗦感来自重复，而不是某一处信息太多。成员整段发言（Markdown、代码块、表格）进入主时间线，也让一轮对话的主线被淹没。

## 2. 原则

1. **主对话每轮只有一个声音：Leader。** 成员不在时间线里发整段话。
2. **一个 Bot 在一轮里只占一行，固定高度。** 行内容随状态原地替换，不累积、不增高。
3. **复杂内容按需打开。** 点一行进入工作台「成员详情」，那里才有完整回复与执行过程。
4. **动效只给正在执行的那一个。** 没有打字光标、头像动效；成员更新不带动时间线滚动。
5. **单聊不受影响。** 单聊里 Bot 的回复就是内容本身，保持现状。

## 3. 团队块（替代流水线 + 成员卡片）

位置：Leader 消息内、分派发生处（即现在流水线所在位置，沿用 `planAt` 切分）。

```
团队                                   1 / 3 完成
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━  ← 2px 进度条
✓  [头像] 高级后端   已加 max_rows 校验，超限返回 422     2 个文件
●  [头像] 高级前端   编辑 · web/src/Orders.tsx                [■]
○  [头像] 代码审查   等待 高级前端
```

### 3.1 行结构

- 网格：`状态图标 16px | 头像 24px | 名字 84px | 正文 1fr | 尾部 auto`，行高 ≥ 44px（触控）。
- 正文单行，`text-overflow: ellipsis`，完整内容放 `title`。
- 整行是一个 `<button>`，点击 = `focusTask(taskID)`（打开工作台成员详情）。
- 停止按钮是行尾独立的 44×44 `<button>`，只在该 Bot 本轮有未结束任务时出现；`aria-label="停止 {名字}"`。
- 同一 Bot 在一轮里被派了多项任务时仍是一行（沿用 `team-rail.js` `model()` 的按成员合并逻辑），尾部显示「2 项」。

### 3.2 状态与内容

| 状态（沿用 `pipeline.js` `nodeState().state`） | 图标 | 正文 | 尾部 |
| --- | --- | --- | --- |
| `queued` / `waiting` | 空心圆，灰 | 「等待 某某」/「排队中」（现有 label） | — |
| `running` | 实心点，绿；唯一有呼吸动效的元素 | 当前动作，见 3.3 | 停止按钮 |
| `approval` | 盾牌，琥珀 | 「等待你的授权 · {能力}」，琥珀字 | 停止按钮 |
| `done` / `approved` / `skipped` | 勾，绿 | 一句结论，见 3.4 | 「N 个文件」 |
| `changes` | 感叹号，琥珀 | 「需要修改 · {一句原因}」 | 「N 条遗留」 |
| `failed` | 叉，玫红 | 一句失败原因，白字 | 行下展开操作，见 3.5 |
| `blocked` / `stopped` | 横线，灰 | 「未执行 · {原因}」/「已停止」 | — |
| `stopping` | 实心点，灰 | 「停止中…」 | 停止按钮禁用 |

颜色只用现有 token：`--accent-emerald` / `--accent-amber` / `--accent-rose` / `--text-dim`。状态同时由图标形状区分，不只靠颜色。

### 3.3 执行中：当前动作

- 来源：`messages.js` 投影里该 Run 的 `lastActivity`（工具名 + 时间）与 `run.tools`，用 `activity.js` 的 `describe()` 得到类别标题。
- 格式：`{类别} · {对象}`，对象只取一个短值：文件取相对路径，命令取前 40 个字符，其余省略对象。
- 下一个动作直接覆盖。不显示参数全文、输出、思考过程。
- 刷新节流：同一行最多每 500ms 更新一次文本。
- 无工具调用（模型在想或在写）：显示「思考中」；有文本输出但无工具时显示「撰写中」。

### 3.4 完成：一句结论

取值顺序：

1. 交付 `handoff.summary` 的第一句（后续若后端加 `headline` 字段则优先用它，见第 7 节）。
2. 否则成员最终回复去掉 Markdown 标记后的第一句。
3. 截断上限 80 个字符；句子边界按 `。！？.!?\n` 切。

文件数取 `handoff.changed_files` 去重后的数量；没有交付时不显示尾部。

### 3.5 失败：唯一会增高的情况

失败行下方多出一行操作（左缩进对齐正文）：「让它继续」（= 现有 `continueTask`）、「改派…」（= 现有 `openRetry`）。这是团队块里唯一允许行高变化的情况，因为它需要你做决定。

### 3.6 头部与折叠

- 头部：左「团队」，右进度文案：执行中「N / M 完成」，结束后「M / M 完成 · {耗时}」，有异常时「1 项失败 · 1 项等你」（玫红）。
- 工作流运行时左侧改为「工作流 · {名称}」，有轮次再加「第 r/n 轮」（沿用现有字段）。
- **最新一轮**：始终展开。
- **更早的轮次**：自动收成一行按钮「✓ 团队  3 位成员全部完成 · 3 个文件  展开」，点击展开；用户手动展开过的保持展开（沿用 `root._expanded` 的做法）。
- 依赖关系不再画阶段图，只在等待行里写「等待 某某」。原阶段图可保留在成员详情或去掉，见第 8 节。

## 4. 时间线其余部分

- **Leader 发言**：保持现状（分派前一段 + 团队块 + 分派后的总结）。总结不受字数限制，但团队块已经承担了逐人进展，Leader 提示词中应避免逐人复述（见第 7 节）。
- **成员发言卡片**：在项目群聊中不再渲染。`ConversationUI.layout` 跳过 `children.has(entry.task.id)` 的 reply 条目；`setReplyClamp` 对成员的用法随之删除。
- **重试提示**（`chat-retry-notice`）：成员的重试只反映在其行的正文（「服务商限流 · 重试 2/5」），不再在时间线单独出现。
- **本轮改动 / 本轮用量**：两张可折叠卡片合并成一行小字链接，放在 Leader 总结下方：`本轮改动 · 3 个文件   用量 · 362K tokens`。点击「本轮改动」展开现有 `turn-changes` 列表；点击「用量」展开现有 `turn-usage` 明细。数据加载逻辑不变。

## 5. 其他重复出口

| 位置 | 处理 |
| --- | --- |
| 右侧成员栏 `team-rail.js` | 项目群聊中不再显示。单个 Bot 的停止已在其行尾。`model()` 的合并逻辑迁移给团队块复用。 |
| 工作清单 `todos.js` | 只在**单聊**中显示。团队中的清单进度体现在执行中那一行（例如「编辑 · Orders.tsx（2/3）」可选），完整清单放成员详情。 |
| 侧栏成员「运行中」 | 保留（跨对话的全局状态，不属于本轮）。 |
| 顶部团队控制条「N 项任务未结束 · 停止团队」 | 删除。停止整轮由输入区主按钮承担（见第 6 节），未结束数由团队块头部承担。 |

## 6. 输入区在团队执行中

- 占位文字：「补充一句，引导这一轮…」。
- 提示文字固定显示（不只在 `title`）：「Enter 引导这一轮」。
- 主按钮在团队执行中始终是「■ 停止整轮」（带文字的胶囊按钮）；输入框有文字时 Enter 发引导，按钮不变形。这样停止只有两个入口：整轮（主按钮）和单个 Bot（行尾）。
- 单聊的排队 / 引导 / 停止行为不变。

## 7. 成员详情（工作台）

点团队块任意一行打开，结构固定为：

1. 头部：头像、名字、任务标题、状态与耗时。
2. **结论**：同 3.4 的取值，但不截断，取 `handoff.summary` 全文。
3. **改动文件 · N**：`handoff.changed_files`，每项「看改动」= `openFile(path, "diff")`。
4. **验证**：`handoff.test_evidence`；以 `Engine observed` 开头的标注「来自工具记录」，否则标注「成员自报，未独立验证」（沿用 `delivery.js` 的判定）。
5. **遗留**：`handoff.unresolved_issues`，为空不显示。
6. 折叠区，默认收起：「完整回复」（成员原文 Markdown）、「执行过程 · N 步」（现有 `activity.js` 渲染）。
7. 失败 / 停止时，在头部下方给「让它继续 / 改派…」。

现有 `workbench.js` `renderMember` 里的其他字段（验收标准、assessment 等）收进「完整回复」上方的「任务说明」折叠项。

## 8. 后端与提示词（第二阶段，已实施）

原设想是在「交付工具」上加 `headline` 参数，但成员并没有交付工具：handoff 由引擎在 Run 结算时用成员最终回复生成（`summary` 即回复的有界副本）。因此改为「提示词约定首行 + 引擎确定性提取」，不新增工具、不改 `control.ts`，工具 schema 与缓存前缀不受影响：

1. **`headline` 字段**：`core.HandoffContract.Headline`（`json:"headline,omitempty"`），存储 `handoffs.headline` 列由 `migrateV2` 原地补加；`validateHandoff` 拒绝超过 120 个字符或含换行的值。
2. **提取**：`internal/engine/handoff.go` `replyHeadline()`，只对成员（有 parent）正常结算的最终回复取值；引擎写的失败、取消、Loop 摘要不产生 headline。取首个非空行；`ESCALATION_REQUIRED:` 取同行其后内容；`APPROVE` / `CHANGES_REQUESTED` 判定行取下一行；去掉行内 Markdown；标题、代码块、表格或以冒号结尾的引导句视为不是结论，返回空，前端回落到回复首句。超长截断到 120 字符。
3. **提示词**（`internal/engine/policy.go`，均为常量，改一次会让供应商缓存失效一次）：
   - 成员（basePolicy「Delegated tasks」）：最终回复先给 Leader 和成员详情看，团队对话只显示开头一句；以一句纯文本（不含 Markdown、标题或标签，≤120 字符，用户语言）陈述结果开头，再写细节；必需的标记行仍在最前。
   - 审查门（`reviewGateBrief`）：第一行判定，第二行一句总体结论。
   - Leader（leaderPolicy「final reply」）：团队对话已逐人显示状态和一句结论，总结讲整体结果、需要用户知道或决定的事、集成检查和遗留，不逐人复述。
   - 措辞只描述稳定契约（「团队对话只显示开头一句」），不写具体 UI 组件名，界面调整不必再改提示词。
4. **前端**：团队行与成员详情优先使用 `handoff.headline`；成员回复本身以同一句开头时，详情里不重复显示。

## 9. 实施步骤

建议按以下顺序，每步独立可发布、回归全绿：

1. **团队块组件**：新建 `web/team-block.js`（`BotsTeamTeamBlock`），输入 `plan`、`tasksByID`、投影里的 Run 状态，输出一个稳定 DOM 节点；内部复用 `pipeline.js` 的 `nodeState` / `view` 与 `team-rail.js` 的成员合并。替换 `app.js` `renderTimeline` 中 `ref.planSlot` 里的 `pipeline.create()`。
2. **隐藏成员卡片**：`messages.js` `ConversationUI.layout` 跳过子任务 reply；单聊路径不变。删除成员用的 `setReplyClamp` 调用。
3. **当前动作与结论**：团队块读取 `messageProjection.state(taskID)`；结论在交付到达后通过 `delivery.js` 的缓存读取（不要为每行主动请求交付，只在任务终态后读一次）。
4. **移除重复出口**：项目群聊中隐藏 `team-rail`、`todo-dock`、`team-control-bar`；调整 `layout.js` 中成员栏宽度计算。
5. **输入区**：`app.js` `updateSendStopButton` 的团队分支按第 6 节改文案与按钮形态；固定显示提示文字。
6. **成员详情重排**：`workbench.js` `renderMember` 按第 7 节分段。
7. **轮次折叠与页脚合并**：更早轮次的团队块收起；`turn-changes` / `turn-usage` 改为一行链接触发。
8. **（第二阶段）** 第 8 节的后端与提示词。

## 10. 验收

- 一轮 3 人的团队任务，执行中时主时间线可见内容为：用户消息、Leader 一句话、团队块（4 行以内）；无成员卡片、无右侧成员栏、无工作清单。
- 任意成员状态变化只改它自己那一行，时间线不滚动、其他行不重排。
- 每个成员行可键盘聚焦，Enter 打开成员详情；停止按钮有可读的 `aria-label`。
- 失败时行下出现「让它继续 / 改派…」，其他状态行高恒定。
- 更早轮次默认收成一行；手动展开状态在重渲染后保持。
- 单聊界面与现在完全一致。
- 390px 宽度下团队块不横向滚动：名字列收窄到 64px，尾部「N 个文件」隐藏。
- 回归：`node --test scripts/*.test.cjs` 中依赖成员卡片 DOM 的用例（`web-regression`、`messages-regression`、`rail-regression`、`pipeline-regression`）需按新结构更新断言，而不是删除覆盖的行为（停止只作用于该 Bot 本轮、迟到事件不串轮、跨项目隔离等）。

## 11. 未决

- 成员详情里是否保留原流水线阶段图（对复杂依赖有用）。默认：不保留，依赖用「等待 某某」表达。
- 宽屏是否需要一个常驻的全局「谁在忙」视图来替代成员栏。默认：不需要，侧栏成员的「运行中」已覆盖。
