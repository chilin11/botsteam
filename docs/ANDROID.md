# Android 与同端口远程访问

## 连接步骤

1. 使用含远程访问功能的新版 BotsTeam 后端/桌面 App。
2. 在**电脑本地**打开「设置 → 远程访问」，开启开关，点击「复制 Token」。默认关闭；Token 可显示/隐藏，重置须确认。
3. 将 Cloudflare **命名 Tunnel** 的公网 HTTPS 域名反代到同一个后端端口：cloudflared 在本机用 `http://127.0.0.1:8099`，在其他局域网设备用 `http://电脑局域网IP:8099`（使用自定义端口时对应修改）。默认监听 `0.0.0.0:8099`，无需第二个后端。
4. 在 APK 填写 HTTPS 根地址与 Token，连接后加载服务端同一套网页；不用 `/api` 后缀。

仅真实本机 loopback 来源 + loopback Host + 无反代标记的请求免登录；局域网来源即使伪造 `Host: localhost` 也不能免登录或访问本地 Token/内部接口。关闭远程访问不会停止本机任务；会撤销远程会话并断开其 SSE。重置 Token 后手机需重新填写新值。桌面「复制 Token」使用只写 Token 的主窗口原生接口，不受网页剪贴板权限限制。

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
- 外部必须使用 HTTPS；反代到后端可使用可信局域网内的 HTTP 跳，须保留外部 Host 并发送 `X-Forwarded-Proto: https`。不允许浏览器/APK 直接用 `http://电脑IP:8099` 明文登录；不要在路由器上将 8099 映射到公网。后端拒绝直接公网来源。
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

## 共用功能与原生边界

网页、项目、会话、消息、派工、工具活动、授权、提问、设置、文件与 Diff API 共用现有实现；手机不运行 Pi，不复制项目到手机。

- 在手机添加项目时填写的是 **Mac 上的绝对路径**，不是 Android 文件路径；选择现有项目则直接使用。
- Electron 的本机系统文件夹选择器、嵌入式 Chromium/CDP guest、macOS Computer Use 不会迁移到 Android。Bot 的浏览器/电脑操作仍在 Mac 执行；这不是桌面画面串流客户端。
- Android 原生外壳的构建、凭据保存和平台限制见 `android/README.md`。
- 手机切后台后不承诺维持 SSE。回前台由同一网页恢复游标；写操作不因网络失败自动重发。

## 定向检查

```sh
go test -race ./internal/remoteaccess ./internal/api \
  -run 'TestRemoteAccess|TestServer_RESTEndpoints|TestBrowserHostAuthenticationIsSeparate' -count=1
node --test scripts/remote-access-regression.test.cjs scripts/settings-regression.test.cjs \
  scripts/web-regression.test.cjs scripts/layout-delivery-regression.test.cjs
go vet ./internal/api ./internal/remoteaccess
```

这些夹具不消耗付费模型额度；并不代替真实 Cloudflare 域名、Android 真机和已授权桌面操作验收。
