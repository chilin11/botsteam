# GPT Fast：逐 Bot 服务档位

> Fast 是 **服务档位（service tier）**，不是换模型、降推理或提示词优化。首版 `110f8c5` 已交付；本轮放宽 GPT 名称匹配、取消能力声明前置并改为闪电入口，已按用户授权构建并替换本地 App，交付记录见 `docs/STATUS.md`。测试只用隔离数据与假 Provider，不代表真实网关的速度、价格或可用性。

## 1. 合同

- **GPT leaf + 已配置协议**：支持 `gpt-*`、`provider/gpt-*` 和多级路径前缀，大小写不敏感；leaf 必须以 `gpt-` 开头且后缀非空，不接受空白、反斜线或其它模型名里的 `gpt` 子串。Provider/模型协议须为 `openai-completions` / `openai-responses`；手动 ID 只继承已配置 Provider 的协议，不凭名字猜测。
- **无需预先声明能力即可请求**：符合资格的 GPT 默认可请求 `fast`，显示“可请求 Fast · 服务商支持未验证”。`supported` 表示请求入口可用，**不证明服务商接受、加速或额外计费**。
- **显式网关覆盖仍有效**：`botsteam.serviceTier.mode=standard` 禁止 Fast；`priority` 改用旧 wire 值。已有 `verification=user-tested` 仅是用户声明；修改 wire 不自动伪造该标记。
- **逐 Bot、仅后续 Run**：每个 Bot 独立设置 `service_tier`，Run 启动时冻结；不继承给队友或子任务，不影响正在运行的 Run，不改 Provider/模型/思考强度。
- 三档：
  - `auto`（默认，兼容旧行为）：不发送字段，跟随服务商默认；**不是**显式关闭。不支持模型也可选 Auto 清除旧设置。
  - `default`：明确标准档，发送 `service_tier=default`；仅合资格 GPT/协议可保存和启动。
  - `fast`：默认发送 `service_tier=fast`；显式 `priority` 覆盖发送 `priority`；显式 standard-only 拒绝。
- API：`POST /api/employees/{id}` 省略 `service_tier` 保留原值；更新时显式空串拒绝，创建时空串视为 `auto`。`GET /api/models/service-tier` 返回资格与请求能力。保存失败保留原值、解除 busy 并允许重试，不自动重发。

## 2. 请求与观测分离

- Pi 扩展 `before_provider_request` 只在冻结 Provider/模型/协议匹配时写入 `service_tier`，其它字段与稳定前缀不变。
- `provider_stream_event` 读取实际档位（Chat Completions chunk 的 `service_tier`、Responses `response.completed` 的 `response.service_tier`），经 Run 绑定回调写入 `service_tier_config/requested/confirmed/fallback/unknown` 事件。
- Run 显示 `requested … · Fast n / standard n / fallback n / unknown n`。缺少响应证据为 **unknown，不冒称 Fast**；mixed 不显示为“全程 Fast”。HTTP 成功或闪电高亮只表示请求设置，不是实际加速证据。
- 不自动付费探测、重试、降级重发或切模型；不记录请求正文或密钥。

## 3. 界面

- **输入栏仅一个 SVG 闪电，无 Fast 文字**：30×28 按钮、16px 图标；开启时实心高亮，标准/Auto 时描边中性。`aria-pressed`、可访问名称与悬停提示包含当前状态。
- 点击闪电打开当前 Bot 的三档弹层，保留 wire、额外费用、回退/未知和仅后续 Run 的说明。不支持时仍可打开解释并用 Auto 清旧值；standard-only 可进入 Provider 设置修改限制。
- 设置 → 模型与角色保留 `GPT Fast` 下拉；服务商模型编辑器提供请求 wire 覆盖，不再要求先声明“已测试”。
- Run 卡片独立显示实际观测，不把闪电高亮当确认结果。

## 4. 远端（SSH）

远端沿用相同扩展：helper 经 env 白名单传入冻结档位，远端官方 Pi 发送请求，实际档位经受限回调回到本地 Go。真实 macOS、Linux arm64 SSH 夹具均验证三档 wire；断线/清理合同与 Fast 设置独立。

## 5. 验证与边界

- Go `piruntime`/`engine`/`api` service-tier 测试覆盖名称/协议/手动 ID、三档保存与冻结；前端 `scripts/service-tier-regression.test.cjs` 覆盖保存失败重试、旧值清除、图标无文字/状态/禁用逻辑。
- 真实 Chromium + 捆绑官方 Pi：未声明能力的 `gpt-custom`、`cpa/gpt-custom` 各从 UI 保存并运行 fast/default/auto，六次 wire 顺序均为 `fast/default/缺省`；刷新与切 Bot 保持各自设置、不串值。闪电另行检查实际 DOM、尺寸、主题状态与弹层。
- Linux arm64 真实 SSH：macOS→Linux 55 项、Linux→Linux 56 项有效断言通过，包含远端官方 Pi 三档与实际观测。
- 未验证任何真实 OpenAI/网关的接受、速度、价格、长期回退或缓存比例；用量统计不等于账单。
