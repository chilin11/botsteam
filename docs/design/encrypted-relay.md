# P1-1 R0 ADR：自托管端到端加密中继

**状态：评审稿，未批准上线。** R0 冻结评审对象和验收方法，不是可用的中继。当前不改依赖、构建、存储、网络入口或 UI。首个可发布单元是 Go 桌面后端、自托管转发端和 Android 原生 App 三者一起通过 R3。用户仍需一台公网可达的服务器；已有 HTTPS、反代、Tailscale 或局域网的用户无须迁移。

## 1. 决定与现状

```text
桌面 Go 后端 ──出站 TLS / REGISTER──► 用户的 relay ◄──出站 TLS / JOIN── Android App
            ◄══════════════ Noise IK：每台手机独立会话 ══════════════►
      remoteaccess → 受限工作台操作                         现有任务、草稿、事件消费逻辑
```

- `cmd/botsteam-relay/` + `internal/relay/` 仅处理 TLS、注册、路由、配额和密文字节。使用 Go 标准库的有序 TLS/TCP，不需要 WebSocket、HTTP 代理、数据库、消息队列或新端口映射到桌面。转发二进制不依赖工作台 API、store、engine、SQLite、Pi、Electron 或 Noise。独立检查依赖图。无托管账号、管理后台、离线投递或多中继选线。
- **桌面主动拨出**，只在远程访问开启且已配置时维持一条注册连接；无配置不创建 worker。保存前检测是本机显式触发的短连接，不开配对、不隐式开启远程访问。每个手机会话有独立 Noise 状态和取消树。桌面不开放新入站监听，不修改 8099 的 Host、反代、loopback 免登录条件。
- Android 在现有业务层下分开直连 HTTP 与中继传输；不把 relay 伪装成工作台 origin。`ApiClient.java`、`NativeClient.java` 目前直接使用 `HttpURLConnection`，并没有现成的透明隧道接口。首版无浏览器客户端、WebView 或由中继下发的脚本；Web 仅在本机负责设置、二维码与设备管理。
- 洁净室只依据公开 Noise 规范、候选库公开接口和本仓库行为独立定义封装与测试。不取用、翻译或移植 Kettu（AGPL-3.0）的源码、协议常量、样例、资产或测试。拒绝自写 DH、AEAD、KDF、Noise 状态机及“TLS 在中继终止就算 E2EE”。

本地依据（基线 `d123b6d5b465`）：[Android 连接与认证](../ANDROID.md)、[本地分流](../../internal/api/security.go) `serveSecure`、[远程边界](../../internal/api/remote_access.go) `serveRemote` / `lanSecretWrite`、[设备](../../internal/remoteaccess/devices.go) `OpenPairing` / `Redeem` / `Revoke`、[会话](../../internal/remoteaccess/manager.go) `Configure` / `LoginWith` / `Authenticate`。下文为拟议契约，不将新增规则描述成现有保护。

## 2. 依赖与许可裁决

协议依据：[The Noise Protocol Framework，Revision 34，2018-07-11](https://noiseprotocol.org/noise.html) §3、§5–7（尤其 §7.5、§7.7）、§11.2、§12–14。锁定下列评估版本，不把仓库默认分支、同名 Maven 制品或快照当作发行来源。

| 边界 | 核对到的事实 | 裁决 |
| --- | --- | --- |
| 转发端与外层 TLS | Go `crypto/tls`、`crypto/x509`、`net`；Android 平台 TLS、Keystore。当前 [go.mod](../../go.mod) 有间接 `golang.org/x/crypto v0.45.0`（[BSD-3-Clause](https://github.com/golang/crypto/blob/v0.45.0/LICENSE)），没有 Noise；[App 构建](../../android/app/build.gradle) 为 Java 17、minSdk 26，当前声明仅测试依赖。 | 不新加 npm/Go 模块或 Android 运行库。已有密码原语不等于有经审查的 Noise 实现。 |
| 桌面候选 `github.com/flynn/noise v1.1.0` | [LICENSE](https://github.com/flynn/noise/blob/v1.1.0/LICENSE) 为 BSD-3-Clause；[go.mod](https://github.com/flynn/noise/blob/v1.1.0/go.mod) 列 `x/crypto` 和 `gopkg.in/check.v1`，不等于本项目最终链接清单。[patterns.go](https://github.com/flynn/noise/blob/v1.1.0/patterns.go) 有 IK，[state.go](https://github.com/flynn/noise/blob/v1.1.0/state.go) 有 PeerStatic、ChannelBinding 和有序 CipherState。 | 许可可作为候选：源码保留版权、条件和免责，二进制随附同等声明，不得借原作者背书。**不是已准入依赖**，也不按其旧清单降级仓库模块。 |
| Android 候选 `rweather/noise-java`，提交 `49377b6dfc6a1e75740bce2318118291a57c0d6e` | [LICENSE.txt](https://github.com/rweather/noise-java/blob/49377b6dfc6a1e75740bce2318118291a57c0d6e/LICENSE.txt) 为 MIT；[pom.xml](https://github.com/rweather/noise-java/blob/49377b6dfc6a1e75740bce2318118291a57c0d6e/pom.xml) 为 `1.0-SNAPSHOT`，JUnit、JAXB 仅 test；[README](https://github.com/rweather/noise-java/blob/49377b6dfc6a1e75740bce2318118291a57c0d6e/README.md) 自称参考实现，有纯 Java 回退；[HandshakeState](https://github.com/rweather/noise-java/blob/49377b6dfc6a1e75740bce2318118291a57c0d6e/src/main/java/com/southernstorm/noise/protocol/HandshakeState.java) 支持 prologue、split、握手哈希。 | 随副本或实质部分附原版权和许可全文，保留免责。仅为互操作候选；没有据此验证 Maven 坐标、维护状态、Android 安全性或发行制品。禁止直接追踪 SNAPSHOT。 |

**门禁：许可文本允许评估，不代表安全审计或批准引入。** 现行零新增第三方 Go 依赖下，桌面没有合规的现成 Noise 库，R1 跨端实现暂不放行。须先获得明确依赖决策，锁定可追溯版本、校验和、最终运行/测试传递依赖、分发声明、维护与漏洞复核、API 26 兼容和密钥处理评审；Android 离线扫码能力也须独立核准。没有获批实现就停在 R0，不以复制库、隐式下载、动态加载或自制密码协议绕过。若改库，重新做许可和同一组向量验收。此稿未生成制品、未证明两库互通。

## 3. 威胁模型与信任根

保护对象：对话、代码、任务结果、审批和动作完整性、配对授权、长期身份以及本机特权边界。信任已安装且完整的 App、桌面后端、本机设置页、双方 OS 的密钥保护与随机源；用户通过可信控制台获取部署资料，并在自己电脑上当面扫码。**不信任中继对业务身份、消息次序或可用性作任何保证**。

| 对手或故障 | 必须保证 | 剩余风险 / 处理 |
| --- | --- | --- |
| 网络监听、伪 DNS、错误证书、替换主机 | 外层逐跳证书与 SPKI 验证，通过前零注册数据；内层桌面静态公钥来自本机 QR | 首次部署资料被替换时不能靠同一网络自证，须带外重核；换主机重新配置 |
| 恶意或被接管的 relay，错路由、窜改、复制、延迟、截断 | Noise 绑定双方密钥、路由和连接代次；不接受早期业务数据、旧密文或未完整认证的请求；失败关流 | relay 可见双方 IP、路由、连接标识、控制类型、时间、长度及流量关联，可拒绝服务；不能宣称匿名、隐藏流量或保证送达 |
| 注册密钥泄露、他人抢注、枚举路由、洪泛、慢读 | 注册不等于设备授权；限制资源、拒绝抢占、无任意拨号和存储转发 | 可影响可用性，须轮换注册资料；泄露不授予桌面私钥或工作台身份 |
| 偷拍有效 QR、恶意深链、假桌面 | 仅 App 内可信扫码、确认后才兑换；短时单用、桌面显示消费设备，另开窗口即失效 | QR 是持有者凭证，先兑换者可能获权；怀疑泄露立即关窗、核对并移除陌生设备。假 QR 不能通过自带公钥证明来源 |
| 被盗手机、撤销竞态、越权设备、恶意请求和响应 | 每连接证明手机私钥；逐请求授权、闭集操作、限制 DTO、撤销关流；文本只作数据 | 已配对手机有真实用户能力，可读会话、提交任务或批准操作；不是多租户隔离或 OS 沙箱。撤销不能收回已见内容或回滚已提交动作 |
| 端点失陷、用户自行粘贴秘密、供应链受损 | 私有存储、最小留存、日志脱敏、固定制品、凭据入口屏蔽 | 不保护被控制的端点、截图、用户写入普通正文的秘密、模型供应商侧处理；密钥失陷要换钥并重新配对。不承诺失陷后自动恢复安全 |

中继仅持有服务自身 TLS 私钥、注册验证资料和内存路由表；不保存业务帧或握手历史。两端和中继只记录聚合计数、阶段和枚举错误，禁记完整地址链接、IP 明细、路由标识、二维码、注册凭据、密钥、握手、请求体或响应；异常、通知、审计和崩溃上报同样脱敏。

## 4. 可信引导与两层认证

### 4.1 部署与 TLS

1. 管理员在可信服务器控制台生成 TLS 身份、随机 `route`（16 字节）、随机 `reg`（32 字节）。一次性向管理员展示私密导入串 `BTR1:<authority>:<pin>:<route>:<reg>`；`authority` 在此串中为规范 `host:port` 的 ASCII 字节再作 base64url，避免 IPv6 分隔歧义。后三段分别为 32、16、32 字节的无填充 base64url。中继仅存注册密钥摘要，恒时比较；不通过命令行参数、URL 查询或公网页面投递。用户经已核验的控制台或 SSH 把串交给本机设置页，独立核对主机和完整指纹；不接受首次联网现学的指纹（TOFU）。
2. `host:port` 只允许小写 ASCII DNS 名、规范 IPv4 或方括号包围的规范 IPv6，显式十进制端口 1–65535，无前导零、用户名、路径、区段 ID、查询、重定向或代理转发。只拨用户确认的公网单播地址；每次解析过滤本机、保留、内网、链路本地、映射及混合不安全结果，直接拨校验过的 IP，证书仍验原主机，杜绝二次解析。测试回环仅在隔离测试夹具中注入。
3. 桌面与手机分别建立专用 TLS 上下文，优先 TLS 1.3，最低 1.2（仅 ECDHE + AEAD），禁早期数据、跨配置复用、明文回退。`pin = SHA-256(叶证书 DER SubjectPublicKeyInfo)`，不是整证书、PEM、裸公钥或字符串哈希。Go 取 `RawSubjectPublicKeyInfo`，Android 取经验证等价的公钥 X.509 编码；严格解码并恒时比较 32 字节。DNS 模式必须系统信任链、有效期、服务端用途、主机 SAN **及** pin 全通过。
4. 无域名模式限定公网 IP 字面量。受信 IP 证书仍须通过系统链、IP SAN、有效期、用途和 pin 检查；自签时限单张自签服务器证书，要求 IP SAN 精确匹配、有效期、签名、自签关系、允许的算法、数字签名和 serverAuth 用途、非 CA、无未识别关键扩展。仅已带外固定 SPKI 的这张叶可作为本连接的专用信任锚；按平台库完整验证，不把对端任意链当根。不全局改 TrustManager、HostnameVerifier 或关闭证书检查；专用验证路径若不能保证等价检查则拒绝该模式。握手验证完成前不发 `REGISTER`、`JOIN` 或 Noise 帧。
5. 连接检测以 `CHECK` 验证 TLS、版本与注册资料，不抢占在线桌面；成功且本机写入授权、CSRF、配置代次均未变化，才在桌面私有数据目录以 `safefile` 原子替换独立的中继配置并关闭旧代。配置含注册秘密，不并入现有 `Config` 的本机可读投影；损坏只禁用中继。失败保留编辑输入和原配置；保存后仅显示主机，密钥不回显。指纹不符、版本不合、认证失败停止重试，没有“仍然继续”。同公钥续证仍须通过全部检查；换 SPKI 或地址需重新带外导入并给手机重新扫码，不接收中继自报新 pin。

### 4.2 v2 二维码

当前 [PairingLink.java](../../android/app/src/main/java/com/chi/botsteam/android/PairingLink.java) 只认 `botsteam://pair?v=1&url=…&code=…&name=…` 的字段集合；直连仍由原解析器处理。**v2 是 App 内扫码的独立数据格式，不是网址、浏览器落地页或交给系统隐式 Intent 的秘密深链。**

```text
BTP2:<base64url(UTF-8 JSON)>
{ "v":2, "relay":"<host:port>", "pin":"<32>", "route":"<16>",
  "desktop":"<32>", "secret":"<32>", "exp_ms":<Unix毫秒整数>, "name":"<显示名>" }
```

上式为字段语法，尖括号数字为解码后字节数。全篇 base64url 均为 RFC 4648 URL 安全字母、无填充、重编码完全相等。QR 总长 ≤ 2048 ASCII 字节；仅允许上述必填字段各一次，严格 UTF-8、单对象、无尾随数据、无替代键或类型转换。`desktop` 是桌面 Noise X25519 静态公钥，`secret` 是独立 256 位随机一次性秘密，**不是**注册密钥、共用 Token、设备 Token 或六位码。`name` 最多 60 个 Unicode 码点，清理控制、格式及换行字符，仅供显示。扫码后显示名称、主机及可核对的桌面公钥指纹，用户明确确认前不联网。App 预检时间，桌面按自身时钟和窗口裁决；未知版本、坏码、过期、身份变化不降级为 v1 或 LAN。

本机 `remoteaccess.Manager` 同一时间只开一个带路线的窗口。v2 仅保留内存中的秘密摘要、到期时间、路线代次、尝试数和已消费视图；复用 2 分钟、5 次错误、20 台设备上限以及登录限流原则。新窗口替代旧窗口，关窗、关闭远程、重置、换配置、重启失效。**双向隔离兑换**：v1 `Redeem` 必须拒绝 v2 窗口，v2 不接受 v1 秘密或手工码。中继失败计数另限额，不让匿名 JOIN 耗尽直连登录预算。

## 5. 有序传输与消息封装（拟定 wire v1）

外层版本、QR 版本与 Noise 名称分别校验，不协商降级。以下数字均为无符号大端，`||` 为直接拼接，固定宽度字段传原始字节。

### 5.1 中继可见的外层

每帧 `version:u8=1 | kind:u8 | cid:16 | length:u16 | payload:length`；先完整读 20 字节头，按类型限长再分配，拒绝未知值、截断、越界及不合阶段的帧。每个 TLS 连接首帧只允许 REGISTER、CHECK 或 JOIN，后续控制与数据帧如下：

| kind（十进制） | cid 与载荷 | 行为 |
| --- | --- | --- |
| 1 REGISTER / 2 CHECK | 全零；`route:16` 后接 `reg:32` | 桌面注册或仅检测；验证成功回 4 OK（同 cid、空载荷），CHECK 随后关闭。每 route 一条注册连接，不挤掉在线者 |
| 3 JOIN | App 新生成的非零随机 cid；`route:16` | 每台手机每次连接新建 TLS；只允许加入已在线 route，拒绝重复活跃 cid。中继先向对应桌面发送 5 OPEN（同 cid、空载荷），再向手机回 OK |
| 6 DATA | 已打开的 cid；恰一条 Noise 消息，1–65535 字节 | 按连接角色和归属双向转发，禁止手机指定其他 cid 或 route。手机收到 OK 才发第一条；同一 cid 严格保序 |
| 7 CLOSE / 8 PING / 9 PONG | CLOSE 同 cid、1 字节原因；心跳零 cid、空载荷 | 原因 1 协议、2 注册失败、3 忙或不可达、4 结束。注册连接断开要清掉其全部 cid，单手机退出只清该 cid；心跳只证明外层活性 |

初始硬限额：每进程最多 256 个 TLS 连接（含未认证），每 IP 最多 16 个、每分钟最多 30 次新连接，每 route 最多 20 个 cid，桌面另限同时 4 个未认证握手；每 cid 每向待写 ≤ 8 帧且 ≤ 256 KiB，全局待写 ≤ 32 MiB，每 route 每向 ≤ 4 MiB/s（同额突发）。按 cid 公平排队，慢读、超额、写阻塞 10 秒即关对应流，不丢帧续传；受损注册链断开时隔离到该路线。TLS、首帧、Noise 到首个认证结果各限 10 秒；外层每 20 秒心跳、60 秒无响应断开。端点独立执行上限，不依赖中继诚实限流。认证后还需端到端活性检查，不能让中继伪造 PONG 续命。

### 5.2 只有端点可读的内层

固定 `Noise_IK_25519_ChaChaPoly_SHA256`。手机为 initiator，桌面为 responder。扫码已可信取得桌面公钥，故用 IK 而非匿名协商后首次信任。双方静态密钥独立于 TLS、注册资料和工作台 Token；手机对每个桌面独立生成，私钥由 Android Keystore 持有的不可导出包装密钥加密，排除备份，不假定 API 26 能硬件执行 X25519。桌面身份文件用私有数据目录及 `safefile` 同目录原子写；丢失或无法解密时不静默生成替代身份。密钥替换废止旧绑定，须重新扫码。

```text
prologue = ASCII("BotsTeam/relay/1") || 0x00 || route:16 || cid:16 || pin:32
预消息     桌面 → 手机   s（扫码取得，线上不重发）
DATA 1     手机 → 桌面   e, es, s, ss      空 payload，96 字节
DATA 2     桌面 → 手机   e, ee, se         空 payload，48 字节
Split      k1 手机 → 桌面，k2 桌面 → 手机，按库的发送/接收角色映射
DATA 3+    手机 → 桌面   PAIR 或 AUTH；桌面 → 手机 READY 或 ERROR；之后才可请求
```

双方每次用系统 CSPRNG 生成全新临时密钥，库校验密钥长度、无效 DH 和认证标签。**IK 第一条可被重放，绝无配对、授权、查询、写入或业务响应**；只有完成 Split 后第一条加密消息才证明发起者持有本次密钥。不得把 cid、SPKI 或注册成功当作桌面身份。双方按 Noise 规范有序收发，空附加数据，库管理隐式方向计数器，不外传 nonce、不跳号、不复用、不并发操作同一个方向状态。失败即销毁本会话，绝不尝试其他套件或重新解密。每方向达到 2²⁰ 条或连接 1 小时前主动排空换新握手，未结算写按未知处理；不支持 0-RTT、恢复旧密钥或跨连接缓存密文。

加密明文 `type:u8 | flags:u8 | stream:u32 | part:u32 | chunk:0..65509`，10 字节头加 16 字节认证标签，密文 ≤ 65535 字节。`flags` 只允许 0 或 1（最后一片），`part` 从 0 连续递增。每方向每流同一时刻只有一个逻辑消息在组装，完整后下一消息从 0 开始。禁止压缩、混用类型、溢出和部分分派。逻辑消息为严格 UTF-8 JSON 对象，拒绝重复键、未知请求字段、深度 > 16、尾随内容；例外为空载荷的心跳与结束帧。JSON 内 `secret`、`csrf` 均为 32 字节的 base64url，`device_id` 为现有 32 个小写十六进制字符，时间为 Unix 毫秒整数。

| type | stream / 内容 | 约束 |
| --- | --- | --- |
| 1 PAIR / 2 AUTH | 0；`{secret,name}` / `{}` | 首条二选一，单片 ≤ 1 KiB；名称是手机显示名。AUTH 只查询既有密钥绑定，不创建记录；失败不得自动转 PAIR |
| 3 READY / 4 ERROR | 0；`{device_id,csrf,expires_ms}` / `{code}` | 桌面签发连接内随机 32 字节 CSRF，绑定本次身份，仅内存；错误为有限枚举，不发 Cookie 或 Bearer。失败关流 |
| 5 REQUEST | 手机发起，严格递增非零奇数；`{op,args}`，写另带 `csrf` | 最多 8 个在途流，含一条事件订阅。逻辑请求 ≤ 256 KiB 且不超过现有端点限制；组装限 10 秒。流号永不复用 |
| 6 RESULT / 7 EVENT / 8 END | 原流号；`{status,data}` 或 `{status,code}`；事件 `{id,event,data}`；END 空 | 普通请求恰一个完整 RESULT 即终态，≤ 2 MiB。订阅 200 RESULT 后可持续 EVENT，单事件 ≤ 1 MiB，END 结束。非 200 直接终止。未知流或终态后再到数据视为协议错 |
| 9 PING / 10 PONG | 0，空 | 手机每 20 秒发起，60 秒未收到认证回应则销毁会话；后台主动断流 |

每连接累计未组装明文 ≤ 4 MiB，端点全局 ≤ 32 MiB；超限在执行前拒绝，无法保证完整帧时断流。单写入者分配发送顺序，读取按序解密再分派，长订阅不占独立无界队列。普通请求 60 秒未结算即断开核对，业务停止另走明确操作，断流不等于任务取消。切换订阅时手机可对原订阅流发单片 END，仅释放该订阅；桌面停止投递并回 END，手机丢弃途中旧事件、收到终态后再开新流。认证错误码限 `invalid_pair`、`unauthorized`、`busy`、`storage`、`incompatible`；业务错误沿用已审查状态码及安全投影，不穿透堆栈和原始错误。

## 6. 设备身份与远程授权

### 一份权威、两类凭证

[现有设备文件](../../internal/remoteaccess/devices.go) 严格拒绝未知字段，设备只持有 `TokenHash` 等固定字段。v2 复用原文件、设备 ID、展示、数量、最后活动和撤销通道；**不发可用于 HTTPS/LAN 登录的 Token**。建议以带用途的验证值复用现有 64 个小写十六进制字符的字段：

```text
TokenHash(v1) = hex(SHA-256(ASCII("bt_…")))                         （现有，不动）
TokenHash(v2) = hex(SHA-256(ASCII("BotsTeam/relay-device/1") || 0x00
                            || desktopStaticPublic:32 || phoneStaticPublic:32))
```

这只是已认证公钥的索引，**不是认证协议或秘密**。仅从成功握手的 `PeerStatic` 和本机公钥计算，禁止客户端提交公钥、摘要或设备 ID 代替私钥证明。与直连 `validToken` 的 `bt_` 输入域分离，恒时遍历比较。直连登录不得新增“接受摘要”分支。旧版本读取文件仍可列出和删除设备，不能通过 v1 使用 v2 记录。换桌面密钥后旧绑定不匹配，须提示清理原设备；仅更换中继时，经新可信二维码确认同一双方密钥允许复用原设备，不重复占名额。

- `PAIR`：在 `Manager` 锁内重验 Enabled、会话修订、路线代次、窗口、限流及秘密；同一原子临界区核对已有绑定或生成设备 ID，私有持久化成功再发布、消费并清空秘密，最后才回 READY。失败不授权，存储结果不明即关窗、停用该次配对并要求本机核对；并发兑换最多一台成功。手机**先**安全保存待绑定身份再发 PAIR。回执丢失只允许同一私钥新握手 AUTH 核对；查不到则由用户看设备列表、重新开窗，不自动重发秘密。
- `AUTH`：每次新握手重查绑定；命中才能构造非 Bearer 的远程 `Identity{DeviceID, Changed, Revoked, Expires, CSRF}`。`Expires` 取现有会话寿命和本次连接上限较早者。会话快照绑定 `SessionRevision`（按现有兼容规则）与独立中继配置代次，不拿地址修改用的普通 `Revision` 冒充授权代次。每条请求及写入准入前重验；先撤销则不分派，已提交则不承诺回滚。
- `Revoke` 持久化成功才发布并关闭该设备全部连接、订阅和排队请求；失败不得显示已移除。`Changed`、关闭远程、Token 重置、到期、替换/移除路线、进程退出均取消相应上下文并丢弃迟到响应。重置断开旧会话，不悄悄删除设备；和直连一样，保留设备只可重新认证，永久吊销须移除设备。单独关 LAN 不影响中继；中继故障不关闭 LAN 或 HTTPS。禁止在 Manager 锁内等待网络或任务结束。

### 解密后仍是远程请求

从 `serveRemote` 抽取共享远程端点限制、身份撤销、请求限额和工作台授权逻辑；HTTP 分支保留 Host、来源、Origin、Cookie、CSRF 与本机隔离。中继走独立的**已验证远程身份 + 枚举操作 + 类型化参数**入口，不发往 loopback，不伪造 HTTP 来源，不接收 URL、方法、Header、Cookie、代理字段、任意路径或重定向。先检查远程公共禁区，再做更窄的操作白名单、CSRF、项目/会话/任务归属和实时授权，最后才可标记 `InteractiveWorkbenchRequest` 并调用同一业务处理。不能直接把消息喂给通用 mux。

| 初版 op（其余全拒绝） | 对照现有 [手机契约](../../internal/api/testdata/phone_contract.json) 与限制 |
| --- | --- |
| `projects`、`employees`、`conversations`、`tasks`、`task` | 对应 GET 项目、Bot、会话、分页任务、单任务；只投影必要字段。按 ID 查询须验证实际归属，禁止空 scope 自动猜默认项目 |
| `permissions`、`questions`、`events` | 对应 GET 待处理和 `/api/events`；仅普通交互，过滤凭据、未审查事件及敏感字段，禁止透传原始内部事件。事件使用现有移动投影再作闭集过滤；过滤导致缺口要通知重读 |
| `submit`、`cancel`、`resolve`、`answer` | 仅对应 `POST /api/tasks`、`/api/tasks/{id}/cancel`、`/api/permissions/{id}/resolve`、`/api/questions/{id}/answer`。严格 DTO，限制已有会话的正常文本任务、指定任务取消、当前普通审批一次性允许或拒绝、普通问题回答。提交不得附带内部身份、策略覆盖、凭据或任意工具参数；审批/问题类型与有效期从服务端实时取得，不能由客户端自报 |

拒绝 `/api/runtime`、`browser-host`、`credential-host`、`remote-access`（含登录、配对、Token 管理）、`computer-use`、`antigravity`、`web-search`、`workbuddy`、`storage`、`session` 及子路径、预览、任意文件/代理、插件管理与权限策略修改等。**首版禁止输入 API Key、SSH 密码/私钥/口令、共用 Token、MCP 环境秘密、账号登录凭据**：App 不呈现输入或代填，后端拒绝 providers、MCP、SSH、凭据问题及回答、密钥写入和变体，无法判定的交互不放行。提示改在电脑操作。普通消息不提供秘密输入渠道，也不能保证自动识别用户自行写入正文的所有秘密。未在闭集内的手机功能明确不可用，不切到其他路线补发。

## 7. 重连只恢复读取

- 仅临时网络错误用带抖动的指数退避（1 秒起、上限 60 秒），前台切网递增代次、取消旧 transport。新 TLS、新 cid、新 Noise、新 AUTH；无离线发送箱、库级 POST 重试、自动换路或自动重配。身份拒绝、指纹错误、配置删除立即停止。草稿、回执和游标按桌面身份、设备、项目及会话/单聊 Bot 隔离，不按共享中继主机合并。
- 对照 [SSE](../../internal/api/sse_events.go) 的 `mobile=1`、`after_id`、`stream_ready`、`binding_revision` 与 15 秒心跳；仅在完整事件成功应用后推进同 scope 游标，ID 按十进制字符串传输，控制事件无 ID。去重、缺口或绑定变化先拉权威快照，恢复任务与待处理核对后再开放写操作。流结束或收到一半不能当作业务成功。
- **每个用户动作只提交一次，不声称网络恰好一次。** 提交前记录现有移动回执；响应缺失、409、超时、断网、进程重启时锁住相应动作、保留草稿，仅读取。按 [MainActivity.checkSubmission](../../android/app/src/main/java/com/chi/botsteam/android/MainActivity.java) 读取 `task_mobile_<id>` 并核对 scope 与内容；审批、回答、取消重新读取待处理和任务状态，消失不证明由我操作。找不到或不匹配即显示未确认，由用户核实。PAIR、所有写请求、停止、审批均不得重放；旧代结果不可清除新草稿。

## 8. 互操作向量规范与退出门槛

R1 使用同一份**公开测试数据**，Go 与 Java 独立读写、互换输出并以真实双向连接复核。每例 JSON 包含 `case`、`wire`、`protocol`、`inputs`、`expected`、`failure_stage`（成功为 null）、`effects`（注册、设备持久化、业务分派次数）。二进制值统一小写 hex，不含空格；线上 QR 仍按上文 base64url。向量及来源版本随评审冻结，不能在断言中用被测实现现算期望。只在测试注入固定熵、时钟和专用测试证书，发行包不得存在固定密钥或测试信任开关。

| 用例 | 固定输入 / 必须对比的输出 |
| --- | --- |
| IK-01 | `seq(n,k)` 表示从 n 起连续 k 个递增字节；手机静态、桌面静态、手机临时、桌面临时的 32 字节私钥输入分别从十六进制 `00/20/40/60` 起，route、cid 各 16 字节从 `80/90` 起，pin、secret 各 32 字节从 `a0/c0` 起。按库导入原始 X25519 私钥。对比双方公钥、完整 prologue、两条空载握手字节、最终握手哈希、方向映射、首条及第二条双向传输密文与解密字节 |
| FRAME-01 | 外层 PING 为 `01 08` 加 18 个零字节；内层 AUTH `{}` 为 `020100000000000000007b7d`。接 IK-01，首发 AUTH、回 `READY`，再以流 1 发 `{"op":"projects","args":{}}`、回 `{"status":200,"data":[]}`，均为单片；固定设备 ID 为 32 个字符 `1`，CSRF 取 `seq(0xe0,32)`，`expires_ms=1800003600000`。JSON 按表列键序、无空白、非 ASCII 直接 UTF-8，记录各帧含长度完整 hex；另测零长、65509 与 65510 分片、跨片中文、截断、错误 part、重复流号、慢读 |
| PAIR-01 | 复用 IK-01 静态身份与测试 pin、route、secret，cid 改 `seq(0x70,16)`，手机和桌面临时输入分别改从 `10/30` 起。固定 `now_ms=1800000000000`，期限 +120000，QR 按 §4.2 字段顺序、主机 `relay.example:443`（仅编解码，不联网）、桌面名 `桌面甲`，PAIR 手机名 `手机甲`，READY 字段同 FRAME-01。冻结完整 QR、PAIR、设备索引、READY；同窗并发两手机仅一条持久化，过期边界、六位码、v1/v2 混用、重复键、过长、旧客户端、ACK 丢失后 AUTH 和撤销后重连逐项断言 |
| TRUST-01 | 独立有效 DNS 证书链及自签 IP SAN 测试证书，冻结 DER、参考时钟、预期 SPKI 摘要、通过/拒绝阶段；错主机、错 pin、整证书哈希误用、过期、换钥、恶意重定向、私网解析都必须在发送凭据前失败 |
| FAIL-01 | 错桌面公钥、不同 prologue、错误认证标签、重放握手首帧、旧连接密文、错序、跨 cid、未授权 op、错误 CSRF、撤销与分派竞态：拒绝时不产生新应用写入。另测提交后断线、SSE 半帧、重连迟到响应、后台切网：已提交最多一次，只发读取核对 |

向量中的 `seq` 仅定义单元测试输入；重新建连的真实试验始终使用新密钥。表中给出格式与确定性输入，不冒充已生成或验证的密码学输出。

| 阶段 | 放行所需证据；任一失败不进入下一阶段 |
| --- | --- |
| R1 独立验证，不开放入口 | 先解除第 2 节依赖门禁；提交锁定来源、许可清单、跨端黄金向量、Go↔Java 实际收发和错误矩阵。独立 relay 依赖图干净；并发/竞态、限流、错路由、故障断流、连接与内存回收、日志脱敏通过。安全评审核准协议与实现后再接真实工作台 |
| R2 后端与 App 闭环，不发布设置 | 实现桌面出站、受限远程适配、v2 扫码和 Android 传输；验证每个 op、拒绝清单、窗口竞争、配置代次、单设备撤销、关闭/重置、进程重启、事件游标、回执丢失与无重复写。HTTPS/LAN、浏览器与 App v1、旧设备文件和未配置零连接均回归。Go 定向 race/vet、`scripts/remote-access-regression.test.cjs`、`scripts/android-connection-regression.test.cjs`、Android 离线单测和构建是必要非充分条件 |
| R3 产品与发布 | 最后接入现有远程访问折叠项、保存并检测、主机摘要、更换/移除和原设备列表；多路线才显示切换，顺序 HTTPS → 加密中继 → 局域网，不自动故障转写。实测最低支持版本和当前 Android 真机跨网、自托管无域名、证书轮换、错指纹不可绕过、设备立即断开、中继宕机不影响原路线；核对中英文、键盘、读屏、隐私文案、部署与恢复指南。仅安全评审和三端验收均通过后才可宣传端到端保护，并披露元数据可见性 |
