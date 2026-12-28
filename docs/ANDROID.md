# Android 与同端口远程访问

## 连接步骤（同一 Wi‑Fi，两步）

1. 手机和电脑连同一个 Wi‑Fi。电脑打开「设置 → 远程访问」，点 **显示配对二维码**。
   - 第一次点时会弹出**一个**确认框，说明将开启远程访问和「同一 Wi‑Fi 直连」（明文 HTTP，只在可信网络使用；仅扫码配对的设备能登录，这条连接上不能输入密钥）。确认后自动开启两个开关并立即显示二维码；以后再点不再询问。
   - 已保存 HTTPS 地址时只开启远程访问，二维码走 HTTPS。
2. 用手机相机扫码，点「在 BotsTeam App 中打开」→「配对并连接」。没装 App 也可以选「在此浏览器中使用」。

完成后电脑上「已连接的设备」会出现这台手机，可单独移除；APK 用 Keystore 加密保存凭据，下次打开自动连接，断网/切网自动重连。二维码 2 分钟内有效、只能用一次，过期再点一次即可。

**扫不了码**：在 APK 连接页填二维码旁显示的「电脑地址」和 6 位配对码，点「连接工作台」。地址可以只写 `192.168.1.5:8099` 或 `192.168.1.5`（私有 IPv4 自动补 `http://`，缺端口补默认 `8099`），域名可以只写 `bots.example.com`（自动补 `https://`）；明确写了协议的按原样校验。公网 IP、`localhost`、带路径/查询的地址仍会被拒绝。

**外出使用**：在同一页「连接方式」填一次 HTTPS 根地址（如 `https://bots.example.com`，不带 `/api`），点「保存地址」。保存后电脑会自动从外网访问一次这个地址并显示结果（也可随时点「检测」）。之后二维码会带上这个地址，**手机不用输入域名**。BotsTeam 不自动创建隧道，也不读取你的反代配置：它无法知道你的隧道或反代用的是哪个域名，而从请求头自动猜测可以被局域网伪造，所以要你在电脑上填写这一次。两条路线都开时，二维码上方可切换「HTTPS 地址 / 局域网」。

**备用方式（共用 Token）**：「高级：共用 Token 与其他连接方式」里可复制 Token 或三行连接资料，在 APK 点「其他方式：粘贴连接资料」导入（剪贴板无有效资料时自动打开手动输入框）。所有使用共用 Token 的设备只能通过「重置 Token」一起撤销，仅建议在无法扫码时使用；局域网明文连接不接受共用 Token。

### 连不上时

| 提示 | 原因与处理 |
| --- | --- |
| 电脑没有响应 | 电脑休眠、BotsTeam 没开，或不在同一 Wi‑Fi（访客网络/AP 隔离也会挡住）。macOS 首次可能弹出「允许传入连接」，选允许。 |
| 配对码无效、已用过或已过期 | 二维码超过 2 分钟或已被使用，在电脑上再点一次「显示配对二维码」。 |
| 局域网只接受扫码配对的设备 | 局域网上不能用共用 Token，改用扫码或 6 位配对码。 |
| 电脑未开启「允许局域网直连」 | 在电脑「连接方式」打开「同一 Wi‑Fi 直连」，或直接点「显示配对二维码」。 |
| 电脑上提示没有找到局域网地址 / 只监听本机 | 电脑没连网络，或用 `BOTSTEAM_ADDR=127.0.0.1:8099` 启动；恢复默认 `0.0.0.0:8099` 后重启。 |
| 隧道已连通，但 BotsTeam 没有响应 | HTTPS 入口正常但电脑端没在跑，确认电脑开机且 App 运行。 |
| 「检测」提示 Host 被改 / 缺 HTTPS 标记 / 公网来源 / Access 登录页 | 见下方「HTTPS 反代要求」。 |

仅真实本机 loopback 来源 + loopback Host + 无反代标记的请求免登录；局域网来源即使伪造 `Host: localhost` 也不能免登录或访问本地 Token/内部接口。关闭远程访问不会停止本机任务；会撤销远程会话并断开其 SSE。桌面复制 Token/连接资料使用只写的主窗口原生接口，不受网页剪贴板权限限制。

## HTTPS 反代要求（通用：cloudflared、Caddy、nginx、Tailscale Serve…）

任何能把你的域名转发到这台电脑 8099 端口的 HTTPS 入口都可以，BotsTeam 只要求三点。不满足时，「检测」会直接指出是哪一点：

1. **保留原 Host**：转给后端的 `Host` 仍是 `bots.example.com`，不能改成 `localhost` / `127.0.0.1`（否则返回 `host_rewritten`）。
2. **标明 HTTPS**：带 `X-Forwarded-Proto: https`（否则返回 `missing_https_header`）。外部必须是 HTTPS；反代到后端这一跳可以是 HTTP。
3. **反代在可信网络里**：反代连到后端的来源必须是本机、局域网（RFC 1918）或 Tailscale（`100.64/10`、`fd7a:…`）地址。公网服务器直连 8099 会被拒（`proxy_not_private`），也不要在路由器上把 8099 映射到公网。

| 入口 | 指向 | 注意 |
| --- | --- | --- |
| cloudflared 命名 Tunnel（本机或同局域网 / Tailscale 的另一台机器） | `http://127.0.0.1:8099`，或 `http://电脑局域网IP:8099` / `http://电脑Tailscale IP:8099` | 默认就保留 Host、带 HTTPS 标记，无需额外设置；`httpHostHeader` 留空或填同一域名，**不要**填 localhost。Zero Trust 面板配置的 Public Hostname 同理（HTTP Host Header 留空）。这个域名**不要**套 Cloudflare Access 登录（App 过不去，检测会提示 `access_login`），BotsTeam 自己有配对和登录。 |
| cloudflared Quick Tunnel（`*.trycloudflare.com`） | 同上 | 每次启动域名都会变，需要重新填写地址并重新扫码；只适合临时使用，不保证流式输出稳定。 |
| Caddy | `reverse_proxy 127.0.0.1:8099` | 默认即满足要求。 |
| nginx | `proxy_pass http://127.0.0.1:8099;` | 默认会改 Host，也不带协议标记，需加 `proxy_set_header Host $host;` 和 `proxy_set_header X-Forwarded-Proto $scheme;`。SSE 已带 `X-Accel-Buffering: no`，不用额外关缓冲。 |
| Tailscale Serve | `tailscale serve --bg 8099`（HTTPS 域名 `电脑名.tailnet名.ts.net`） | 默认即满足要求；手机需登录同一个 tailnet。也可以不用 HTTPS，开启「同一 Wi‑Fi 直连」后在 App 直接填 Tailscale IP（如 `100.101.102.103`），这条连接按局域网明文处理。 |

表中的默认行为以各工具当前版本为准；保存地址后以「检测」结果为准。

命名 Tunnel 的 ingress 示例（凭据路径按实际配置）：

```yaml
tunnel: YOUR_TUNNEL_ID
credentials-file: /absolute/path/YOUR_TUNNEL_ID.json
ingress:
  - hostname: bots.example.com
    service: http://127.0.0.1:8099
  - service: http_status:404
```

安全边界：

- 不应移除反代来源头。后端只要看见转发标记，就不会按本地免登录处理。
- 应用不把 `X-Forwarded-For` 当可信用户身份，也不会只凭“请求来自 127.0.0.1”就判定为本机用户。
- 如果一个代理把公网请求的 Host、Origin 和所有转发标记都伪装成本机直连，单端口服务无法把它和真实本机请求区分开。这种配置违反了本地免登录入口的前提，禁止这样配置。
- 「检测」由电脑向保存的地址发一次 `GET /api/remote-access/probe`，带一次性随机口令（30 秒内有效，用后作废）。只有经你的反代回到这台电脑的同一进程，才能应答这个口令，所以能区分「连到了别的 BotsTeam」。这个探测接口不返回任何其他信息；远程访问关闭时也能检测，但其他远程接口仍然拒绝。检测不跟随重定向，也不修改任何设置。
- 默认端口开放到 IPv4 局域网（`0.0.0.0:8099`），系统防火墙仍可能需要允许 BotsTeam 的入站连接。要恢复仅本机访问，CLI 用 `-addr 127.0.0.1:8099`，桌面启动环境用 `BOTSTEAM_ADDR=127.0.0.1:8099`。桌面和模型内部回调始终访问 loopback，不使用通配地址。
- 聊天使用 SSE（含 15 秒心跳、事件游标恢复）。正式使用请选择命名 Tunnel 或固定域名的反代，并实际验收流式输出和断线恢复。

## 认证与数据

- 独立 256-bit 随机远程 Token。与本机启动令牌、Pi Run token、Electron Browser host token 不通用。
- Token 明文仅因本地可查看需求保存在私有数据目录的 `remote-access.json`（0600、原子替换）；不进 SQLite、事件、聊天、URL 或浏览器 localStorage。
- 只有本地已认证会话可以读取/开启/关闭/重置 Token；本地写入仍要求原有 CSRF，或本机启动 Bearer。远程持有 Token 也不能反查/重置它。
- 远程登录为 `POST /api/remote-access/login`，JSON `{ "token": "..." }`。成功发 HttpOnly / Secure / SameSite=Strict、最长 30 天的独立远程 Cookie，返回当前 CSRF。`/api/session` 在远程仅回读已认证会话，不能免 Token 登录。
- 普通远程写入继续要求 CSRF；原始远程 Token 可用于非浏览器 Bearer API。未知凭据不自动退回本机登录。
- Cookie 签名绑定 Host、有效期与设置 revision；后端重启可续用，关闭/重置后旧 Cookie 失效，已打开的 SSE 也被取消。
- 远程身份不允许访问 `/api/runtime/*`、`/api/browser-host/*`、Token 管理接口；这些是内部身份，不是另一套用户功能。
- Token 具有当前工作台的用户级操作权限，包含配置、项目和操作审批。不是多用户隔离，也不是 OS 沙箱；不要分享。

## 原生功能与边界

Android 使用 Java/平台原生控件，通过现有 HTTPS API 访问同一项目、会话、任务与事件；不嵌入 WebView，不在手机运行 Pi，也不复制项目到手机。

- 侧栏分为最近、项目和 Bots，并提供文件与设置入口；支持项目新建/重命名/归档会话、团队或单 Bot 发送、无目录单聊与聊天归入项目。
- 聊天支持流式增量与最终完整原文、原生 Markdown 子集、工具/思考详情、复制、按会话/任务范围停止、权限审批与交互提问；写操作失败保留草稿，不自动重发。
- 在手机添加项目填写的是 **电脑上的现有绝对路径**，不是 Android 文件路径。文件页可筛选、查看内容与 Diff、复制及经系统面板另存到手机；本版没有通用上传或远程文件编辑器。
- 手机可改会话模型与 Bot 默认模型、调项目权限、发 `/compact`。Provider 凭据、Antigravity 账号、SSH 主机配置、MCP 安装仍在电脑端。Electron 的浏览器和 Computer Use 也在电脑上执行，不是桌面画面串流。
- 原生 Cookie/CSRF 仅驻内存，Token 由 Android Keystore 加密；草稿按 HTTPS 地址/项目/会话（单聊含 Bot）隔离，保存在应用私有偏好中但不加密。旧 WebView 网页草稿不导入原生端。
- 普通重连保留原生草稿；只有确认「清除已保存连接」才清除原生凭据/Keystore 密钥及草稿，并使进行中的旧登录失效，不重置服务器 Token 或删除电脑数据。
- 手机切后台暂停 SSE，回前台或切网后先核对任务和审批状态再开放对应写操作。Activity 重建后恢复会话、发送目标和未确认的任务回执，不承诺后台长连接，也不自动重发。`3.22-native` 配合新版后端可把大工具事件改为预览，并对其他超大事件显示历史缺口后继续接收；旧后端仍保留超过 1 MiB 即暂停的保护。配套后端未升级时，丢失的发送回执不能按 ID 精确核对。
- [Android 构建与验收](../android/README.md)中的调试签名仅用于开发。CI 只上传 debug APK；`3.22-native`（versionCode 25）的 Release 附件 `BotsTeam-Android-3.22-native-release.apk` 由维护者在本地用正式证书签名。证书指纹和升级注意事项见[下载说明](../README.md#获取与下载)。

## 定向检查

```sh
go test -race ./internal/remoteaccess ./internal/api \
  -run 'TestRemoteAccess|TestServer_RESTEndpoints|TestBrowserHostAuthenticationIsSeparate' -count=1
node --test scripts/remote-access-regression.test.cjs scripts/settings-regression.test.cjs \
  scripts/web-regression.test.cjs scripts/layout-delivery-regression.test.cjs
go vet ./internal/api ./internal/remoteaccess
```

这些夹具不消耗付费模型额度；并不代替真实 Cloudflare 域名、Android 真机和已授权桌面操作验收。
