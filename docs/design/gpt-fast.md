# GPT Fast：逐 Bot 服务档位

> 已实现（未提交）。基线 `75a1331`。Fast 是 **服务档位（service tier）**，不是换模型、降推理或提示词优化。本地捆绑 Pi 与远端官方 Pi v1.4.0 均已用 LAN 假 Provider 实测请求字段与回执观测；未调用付费模型，不代表任何真实网关的速度、价格或可用性。

## 1. 合同

- **只给 GPT**：模型 ID 须匹配 GPT 家族（`^(openai/)?gpt-N[.N][a-z](-suffix)*$`，`internal/piruntime/service_tier.go`），且 Provider 协议为 `openai-completions` / `openai-responses`。只有 `gpt` 子串或“兼容 OpenAI 协议”都不够。
- **能力须显式声明**：在服务商 → 模型编辑器为该模型声明 `botsteam.serviceTier`：`standard`（只允许标准档）、`fast` 或 `priority`（用户已测试该网关接受此 wire 值，记为 `verification: user-tested`）。未声明 = 未验证 = 禁止 Fast；声明是用户陈述，不是自动验证。
- **逐 Bot、仅后续 Run**：每个 Bot 独立设置 `service_tier`，Run 启动时冻结；不继承给队友或子任务，不影响正在运行的 Run，不改 Provider/模型/思考强度。
- 档位取值：
  - `auto`（默认，兼容旧行为）：不发送字段，跟随服务商默认；**不是**显式关闭。
  - `default`：明确标准档，发送 `service_tier=default`；能力未知时拒绝保存/启动，而不是静默不发。
  - `fast`：发送声明的 wire 值（`fast` 或旧 `priority`）；未声明能力时拒绝。
- API：`POST /api/employees/{id}` 省略 `service_tier` 保留原值；更新时显式空串被拒绝（避免“清空”与“保持”歧义）；创建时空串视为 `auto`。`GET /api/models/service-tier` 返回资格与能力。

## 2. 请求与观测分离

- 注入点：Pi 扩展 `before_provider_request` 只在冻结的 Provider/模型/协议完全匹配时写入 `service_tier`，其它字段与稳定前缀不变（不污染提示缓存前缀）。
- 观测点：`provider_stream_event` 读取响应中的实际档位（Chat Completions chunk 的 `service_tier`、Responses `response.completed` 的 `response.service_tier`），经 Run 绑定回调写入事件：`service_tier_config`、`service_tier_requested`、`service_tier_confirmed`、`service_tier_fallback`、`service_tier_unknown`。
- UI 每个 Run 显示 `requested … · Fast n / standard n / fallback n / unknown n`。缺少实际档位证据记为 **unknown，不冒称 Fast**；mixed 不显示为“全程 Fast”。
- 不自动付费重试、不降级重发、不切换模型；不记录请求正文或密钥。

## 3. 界面

- 输入栏 `Fast · Auto/On/Off`：当前对象 Bot 的档位弹层（三项含 wire 值说明与费用/回退提示）；能力未声明时 Fast 项禁用。
- 设置 → 模型与角色：`GPT Fast` 下拉与提示；服务商模型编辑器：能力声明下拉（“未验证 · 禁止 Fast / 仅标准档 / 我已测试 fast / 我已测试 priority”）。
- Run 卡片：上述请求/实际档位统计行。

## 4. 远端（SSH）

远端 Run 使用同一扩展逻辑：helper 以 env 白名单传入冻结档位，远端 Pi 发出请求，实际档位经受限回调回到本地 Go 记录。已在真实 sshd + 远端官方 Pi + 假 Provider 上验证 wire `fast` 与 confirmed 事件。

## 5. 验证与边界

- Go：`piruntime`/`engine`/`api` service-tier 单测；前端 `scripts/service-tier-regression.test.cjs`。
- 真实进程：本地捆绑 Pi fast/default/auto 三档 wire 正确（auto 不发字段）；远端官方 Pi fast 正确；UI 中切换 Bot 档位后仅该 Bot 变化，Run 卡片显示 confirmed。
- 未验证：任何真实 OpenAI/网关是否接受、加速或额外计费；长时间 Run 的档位回退比例；缓存命中率。用量统计不等于账单。
