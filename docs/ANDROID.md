# Android 与同端口远程访问

## 连接步骤（推荐：扫码配对）

1. 在**电脑本地**打开「设置 → 远程访问」，开启「允许手机远程访问」（默认关闭）。
2. 在「手机怎么连到这台电脑」选择路线：
   - **同一 Wi‑Fi 直连**：零配置，二维码使用电脑局域网 IP（明文 HTTP，只在可信网络打开；仅已配对设备可登录，且这条连接上不能输入密钥）。
   - **外出使用 HTTPS 地址**：先自行把 cloudflared 命名 Tunnel / Tailscale / HTTPS 反代指向同一后端端口（本机 `http://127.0.0.1:8099`，其他局域网设备 `http://电脑局域网IP:8099`），再保存该 HTTPS 根地址（不带 `/api`）。默认监听 `0.0.0.0:8099`，无需第二个后端。
3. 点「生成配对二维码」，用手机相机扫码，选「在 BotsTeam App 中打开」→「配对并连接」。二维码 2 分钟内有效、只能用一次；扫不了码时在 APK 填地址和二维码旁的 6 位配对码。没装 App 也可以选「在此浏览器中使用」。
4. 每台设备获得独立凭据，列在「已连接的设备」中，可单独移除；APK 用 Keystore 加密保存，下次打开自动连接，断网/切网自动重连。

**备用方式（共用 Token）**：「高级：共用 Token 与其他连接方式」里可复制 Token 或三行连接资料，在 APK 点「其他方式：粘贴连接资料」导入（剪贴板无有效资料时自动打开手动输入框）。所有使用共用 Token 的设备只能通过「重置 Token」一起撤销，仅建议在无法扫码时使用。

仅真实本机 loopback 来源 + loopback Host + 无反代标记的请求免登录；局域网来源即使伪造 `Host: localhost` 也不能免登录或访问本地 Token/内部接口。关闭远程访问不会停止本机任务；会撤销远程会话并断开其 SSE。桌面复制 Token/连接资料使用只写的主窗口原生接口，不受网页剪贴板权限限制。

## cloudflared 配置边界

命名 Tunnel 的 ingress 示例（凭据路径按实际配置）：

```yaml
tunnel: YOUR_TUNNEL_ID
credentials-file: /absolute/path/YOUR_TUNNEL_ID.json
ingress:
  - hostname: bots.example.com
    service: http://127.0.0.1:8099
    originRequest:
      httpHostHeader: bots.example.com
  - service: http_status:404
```

- **必须保留公网 Host**，或像上面显式设为同一个公网域名；绝不能把 `httpHostHeader` 写成 `localhost` / `127.0.0.1`。
- 不应移除反代来源头。后端只要看见转发标记就不会按本地免登录处理；即使反代错误地改成本机 Host，也拒绝请求。
- 应用不把 `X-Forwarded-For` 当可信用户身份，不用“请求来自 127.0.0.1”单独判定本机用户。
- 如果一个代理把公网请求的 Host、Origin 和所有转发标记都伪装成本机直连，单端口服务无法将其与真实本机请求区分。这个配置违反免登录本地入口的前提，禁止这样配置。
- 外部必须使用 HTTPS；反代到后端可使用可信局域网内的 HTTP 跳，须保留外部 Host 并发送 `X-Forwarded-Proto: https`。局域网明文 `http://电脑IP:8099` 仅在开启「同一 Wi‑Fi 直连」后接受**已配对设备**登录，共用 Token 不能经明文登录；不要在路由器上将 8099 映射到公网。后端拒绝直接公网来源。
- 默认端口开放到 IPv4 局域网（`0.0.0.0:8099`），系统防火墙仍可能需要允许 BotsTeam 的入站连接。要恢复仅本机，CLI 用 `-addr 127.0.0.1:8099`，桌面启动环境用 `BOTSTEAM_ADDR=127.0.0.1:8099`；桌面和模型内部回调始终访问 loopback，不使用通配地址。
- 聊天使用 SSE（含 15 秒心跳、事件游标恢复）；正式使用选择命名 Tunnel，并验收实际流式输出/断线恢复。临时 Quick Tunnel 不作为流式兼容性保证。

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

- 原生底部导航包含会话、Bot、项目、文件、设置；支持项目新建/重命名/归档会话、团队或单 Bot 发送、无目录单聊与聊天归入项目。
- 聊天支持流式增量与最终完整原文、原生 Markdown 子集、工具/思考详情、复制、按会话/任务范围停止、权限审批与交互提问；写操作失败保留草稿，不自动重发。
- 在手机添加项目填写的是 **电脑上的现有绝对路径**，不是 Android 文件路径。文件页可筛选、查看内容与 Diff、复制及经系统面板另存到手机；本版没有通用上传或远程文件编辑器。
- 模型、Provider、Bot 配置、技能、长期权限和 `/compact` 仍在电脑端设置。Electron 的本机目录选择器、嵌入式 Chromium/CDP guest、Computer Use 不迁移到 Android；Bot 的浏览器/电脑操作仍在电脑执行，不是桌面画面串流。
- 原生 Cookie/CSRF 仅驻内存，Token 由 Android Keystore 加密；草稿按 HTTPS 地址/项目/会话（单聊含 Bot）隔离，保存在应用私有偏好中但不加密。旧 WebView 网页草稿不导入原生端。
- 普通重连保留原生草稿；只有确认「清除已保存连接」才清除原生凭据/Keystore 密钥及草稿，并使进行中的旧登录失效，不重置服务器 Token 或删除电脑数据。
- 手机切后台暂停 SSE，回前台按内存事件投影游标续接；Activity 重建重放历史并恢复会话和发送目标，不承诺后台长连接。超出 1 MiB 的事件会明确暂停实时同步并提示历史可能不完整，避免无限重连；任务状态/授权继续轮询，完整内容请在电脑查看。
- 构建与签名、模拟器验收、平台限制见 `android/README.md`。当前提供同原调试密钥签名的更新 APK，不冒充生产签名发行版。

## 定向检查

```sh
go test -race ./internal/remoteaccess ./internal/api \
  -run 'TestRemoteAccess|TestServer_RESTEndpoints|TestBrowserHostAuthenticationIsSeparate' -count=1
node --test scripts/remote-access-regression.test.cjs scripts/settings-regression.test.cjs \
  scripts/web-regression.test.cjs scripts/layout-delivery-regression.test.cjs
go vet ./internal/api ./internal/remoteaccess
```

这些夹具不消耗付费模型额度；并不代替真实 Cloudflare 域名、Android 真机和已授权桌面操作验收。
