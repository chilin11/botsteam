# 安全政策 / Security Policy

[English](#english)

## 报告漏洞

**请不要在公开的 Issue、Discussion 或 Pull Request 中披露尚未修复的漏洞。**

- 首选：通过 GitHub 的[私密漏洞报告](https://github.com/chilin11/botsteam/security/advisories/new)提交，只有维护者能看到。
- 如果无法使用：开一个 Issue，只说明"需要私下报告安全问题"，不写任何细节，等维护者提供私下联系方式。

报告中请尽量包含：

- 受影响的版本和平台（macOS、Windows、Android 或 SSH 远端）
- 复现步骤或最小示例
- 可能造成的影响

请先删除日志和截图里的 API Key、令牌、SSH 凭据、数据库内容和个人路径。请只在自己的设备和账号上测试。

本项目不承诺固定的响应时间，目前没有漏洞奖金。

## 支持的版本

| 版本 | 安全修复 |
|---|---|
| 桌面 1.1.x | 支持 |
| Android 3.22-native | 支持 |
| 更早版本 | 不支持，请升级 |

修复只随新版本发布，不回补旧版本。

## 安全边界

使用前请了解 BotsTeam 能保护什么、不能保护什么。

- **不是操作系统沙箱。** 权限档位和工作区限制由应用执行。Shell 命令、原生插件和 MCP 服务以你的系统账号运行，获准后可以访问该账号能访问的内容。只对完全信任的代码仓库开启"信任项目"。
- **本地优先，但不是离线。** 项目、聊天记录和设置存放在你的电脑上。提示词、相关代码和附件会发送给你配置的模型服务商；联网搜索、网页读取、浏览器、MCP 和 SSH 也会按你的配置访问外部服务。已发送的内容无法撤回。
- **默认监听所有网络接口。** 后端默认地址是 `0.0.0.0:8099`。只有本机回环请求免登录，局域网和公网访问需要开启远程访问并通过认证。只在本机使用时，请设置 `BOTSTEAM_ADDR=127.0.0.1:8099`。
- **局域网连接可能是明文 HTTP。** 它只接受已扫码配对的设备，但不能防止同一网络中的窃听。在不可信的网络中，请使用 HTTPS 或加密隧道。
- **凭据保存在本机。** SSH 密码和密钥口令加密存储；模型服务商的 Key 和 OAuth 令牌保存在仅当前用户可读的私有文件中，没有额外加密。能以你的账号运行的程序可以读取这些文件。
- **模型输出不可信。** 网页、仓库文件和工具结果可能包含提示注入。批准命令、写入和桌面操作前，请先核对内容。

下列情况通常不算漏洞：用户已批准的命令造成的后果、已取得本机账号权限的攻击者，以及模型给出错误答案。绕过审批、越过项目边界、未经认证的访问和凭据泄露都属于漏洞，请报告。

## 贡献者须知

不要提交私钥、签名证书、`.env` 文件、API Key、数据库或 `.botsteam/` 目录。如果不慎提交，请立即吊销并更换凭据；只从 Git 历史中删除是不够的。

---

## English

### Reporting a vulnerability

**Do not disclose unfixed vulnerabilities in public issues, discussions or pull requests.**

- Preferred: use GitHub's [private vulnerability reporting](https://github.com/chilin11/botsteam/security/advisories/new). Only maintainers can see the report.
- If that is unavailable, open an issue that says only that you need to report a security problem privately. Leave out all details and wait for a private contact.

Include the affected version and platform, steps to reproduce and the likely impact. Remove API keys, tokens, SSH credentials, database contents and personal paths first. Test only on your own devices and accounts.

There is no guaranteed response time and currently no bug bounty.

### Supported versions

Security fixes go into new releases of desktop 1.1.x and Android 3.22-native. Earlier versions are not supported.

### Security boundaries

- **Not an operating system sandbox.** The app enforces permission modes and workspace limits. Shell commands, native plugins and MCP servers run as your user account. Use "Trust project" only for repositories you fully trust.
- **Local-first, not offline.** Projects, chats and settings stay on your computer. Prompts, relevant code and attachments go to the model providers you configure. Web search, page fetching, the browser, MCP and SSH also contact external services as configured. Sent data cannot be recalled.
- **Listens on all interfaces by default** (`0.0.0.0:8099`). Only loopback requests skip sign-in; LAN and internet access must be enabled and authenticated. For local use only, set `BOTSTEAM_ADDR=127.0.0.1:8099`.
- **LAN connections may use plain HTTP.** Only paired devices are accepted, but traffic can be observed on the same network. Use HTTPS or an encrypted tunnel on untrusted networks.
- **Credentials stay on your computer.** SSH passwords and passphrases are encrypted. Provider keys and OAuth tokens are in private files readable only by your user, without further encryption.
- **Model output is untrusted.** Web pages, repository files and tool results can contain prompt injection. Review commands, writes and desktop actions before approving them.

Bypassing approvals, crossing project boundaries, unauthenticated access and credential leaks are vulnerabilities. The results of a command you approved, or an attacker who already controls your user account, generally are not.

### Contributors

Never commit private keys, signing certificates, `.env` files, API keys, databases or the `.botsteam/` directory. If you do, revoke and replace the credential immediately; removing it from Git history is not enough.
