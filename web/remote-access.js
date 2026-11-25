// Local-only remote-access settings. Secrets never enter browser storage.
(function () {
  "use strict";
  const node = (tag, className, text) => { const el = document.createElement(tag); el.className = className || ""; if (text !== undefined) el.textContent = text; return el; };
  const button = label => { const el = node("button", "grok-btn grok-btn-subtle", label); el.type = "button"; return el; };
  const statusLine = () => { const el = node("p", "remote-access-feedback"); el.setAttribute("role", "status"); el.setAttribute("aria-live", "polite"); return el; };
  class RemoteAccess {
    constructor(options) { this.options = options; this.config = null; this.busy = false; this.sequence = 0; }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    hide() { clearTimeout(this.hideTimer); if (this.bundle) { this.bundle.value = ""; this.bundle.hidden = true; } if (this.token) { this.token.type = "password"; this.show.textContent = this.text("显示", "Show"); this.show.setAttribute("aria-pressed", "false"); } }
    // Leaving the pane or closing Settings also closes any open pairing window.
    leave() { this.hide(); this.phone?.close(true); }
    feedback(message, error = false) { this.status.textContent = message; this.status.classList.toggle("is-error", error); }
    async request(path, options) { const result = await this.options.api(path, options); const data = await result.json(); if (!result.ok) throw new Error(data.error || `HTTP ${result.status}`); return data; }
    putConfig(fields) {
      return this.request("/api/remote-access", { method: "PUT", body: { revision: this.config.revision, ...fields } });
    }
    // A failed write may have reached the server. Read once; never resend it.
    async readBackConfig() {
      try { this.apply(await this.request("/api/remote-access")); }
      catch { this.config = null; }
    }
    render() {
      const root = document.getElementById("remote-access-settings");
      root.replaceChildren();
      if (document.documentElement.dataset.remote === "true") {
        root.append(node("p", "field-hint", this.text("你正在远程访问。Token 只能在电脑本地的「设置 → 远程访问」查看或重置；其他工作台功能保持共用。", "You are connected remotely. View or reset the Token only in the computer's local Settings → Remote access. Other workbench features are shared.")));
        return false;
      }
      // Keep the main switch and phone pairing ahead of routes and advanced settings.
      const card = node("section", "remote-access-card"), row = node("div", "setting-row"), description = node("div"), label = node("label", "", this.text("允许手机远程访问", "Allow phone & remote access"));
      this.toggle = node("input", "switch-input"); this.toggle.id = "remote-access-enabled"; this.toggle.type = "checkbox"; label.htmlFor = this.toggle.id;
      description.append(label, node("p", "field-hint", this.text("手机连上后可继续对话、看项目、处理授权；任务仍在这台电脑上运行。关闭后立即断开远程连接，本地使用不受影响。", "Continue chats, browse projects and handle approvals from your phone; tasks still run on this computer. Turning this off disconnects remote sessions; local use is unaffected.")));
      row.append(description, this.toggle);
      this.status = statusLine();
      card.append(row, this.status);
      this.phone?.close(true);
      this.phone = window.BotsTeamRemotePairing ? new window.BotsTeamRemotePairing({ request: (path, options) => this.request(path, options), language: this.options.language, prepare: () => this.prepareForPairing() }) : null;
      if (this.phone) { const quick = node("section", "remote-connection-card"); this.phone.mount(quick); card.append(quick); }
      card.append(this.renderRoutes(), this.renderAdvanced());
      root.append(card);
      this.toggle.addEventListener("change", () => this.mutate(false));
      this.lock(true);
      return true;
    }
    renderRoutes() {
      const routes = node("section", "remote-connection-card");
      routes.append(node("h4", "remote-pairing-title", this.text("连接方式", "Connection routes")));
      const lanRow = node("div", "setting-row"), lanText = node("div"), lanLabel = node("label", "", this.text("同一 Wi‑Fi 直连", "Same Wi‑Fi (LAN)"));
      this.lanToggle = node("input", "switch-input"); this.lanToggle.id = "remote-lan-enabled"; this.lanToggle.type = "checkbox"; lanLabel.htmlFor = this.lanToggle.id;
      lanText.append(lanLabel, node("p", "field-hint", this.text("在家或办公室最省事：无需反代，扫码即连。明文 HTTP，只在信任的网络打开；仅已配对设备可登录，且不能输入密钥。", "Easiest at home or the office: no proxy, just scan. Cleartext HTTP, trusted networks only. Only paired devices can sign in, and secrets cannot be entered.")));
      lanRow.append(lanText, this.lanToggle); this.lanToggle.addEventListener("change", () => this.mutateLAN());
      const addressLabel = node("label", "", this.text("外出使用：HTTPS 地址（可选，只设一次）", "Away from home: HTTPS address (optional, set once)"));
      addressLabel.htmlFor = "remote-public-url";
      this.address = node("input", "grok-input"); this.address.id = "remote-public-url"; this.address.type = "url"; this.address.placeholder = "https://bots.example.com"; this.address.autocomplete = "off"; this.address.spellcheck = false; this.address.maxLength = 2048;
      const addressRow = node("div", "remote-token-row");
      this.saveAddress = button(this.text("保存地址", "Save address"));
      this.checkButton = button(this.text("检测", "Check"));
      addressRow.append(this.address, this.saveAddress, this.checkButton);
      const hint = node("p", "field-hint", this.text("在电脑上填一次就行，手机扫码会自动带上。只填域名根地址（如 https://bots.example.com），不带 /api。任何把这个域名转到本机 8099 端口的反代都可以（cloudflared、Caddy、nginx、Tailscale Serve…），需保留原 Host 并带 X-Forwarded-Proto: https。", "Enter it once on the computer; the QR code carries it to the phone. Use the origin only (e.g. https://bots.example.com), without /api. Any proxy that forwards this name to port 8099 works (cloudflared, Caddy, nginx, Tailscale Serve…) as long as it keeps the original Host and sends X-Forwarded-Proto: https."));
      this.checkStatus = statusLine();
      routes.append(lanRow, addressLabel, addressRow, this.checkStatus, hint);
      this.address.addEventListener("input", () => { this.hide(); this.lock(this.busy); });
      this.saveAddress.addEventListener("click", () => this.savePublicURL());
      this.checkButton.addEventListener("click", () => this.checkAddress());
      return routes;
    }
    renderAdvanced() {
      const advanced = node("details", "remote-access-advanced");
      advanced.append(node("summary", "", this.text("高级：共用 Token 与其他连接方式", "Advanced: shared Token & other ways to connect")));
      const tokenLabel = node("label", "", this.text("共用 Token", "Shared Token")); tokenLabel.htmlFor = "remote-access-token";
      this.token = node("input", "grok-input"); this.token.id = "remote-access-token"; this.token.type = "password"; this.token.readOnly = true; this.token.autocomplete = "off"; this.token.spellcheck = false; this.token.setAttribute("aria-label", this.text("远程访问 Token", "Remote access Token"));
      this.show = button(this.text("显示", "Show")); this.show.setAttribute("aria-pressed", "false");
      const tokenRow = node("div", "remote-token-row"); tokenRow.append(this.token, this.show);
      const actions = node("div", "remote-token-actions");
      this.copy = button(this.text("复制 Token", "Copy Token"));
      this.rotate = button(this.text("重置 Token", "Reset Token"));
      this.refresh = button(this.text("刷新", "Refresh"));
      actions.append(this.copy, this.rotate, this.refresh);
      const note = node("p", "remote-access-note", this.text("扫码配对更好：每台设备独立凭据，可单独移除。共用 Token 等同工作台钥匙，所有使用它的设备只能通过「重置 Token」一起撤销，请勿公开分享。", "Prefer QR pairing: each device gets its own credential and can be removed separately. The shared Token is your workbench key; devices using it can only be revoked together by resetting it. Never share it publicly."));
      this.copyConnectionButton = button(this.text("复制手机连接资料", "Copy phone connection details"));
      this.bundle = node("textarea", "grok-input remote-connection-bundle"); this.bundle.readOnly = true; this.bundle.hidden = true; this.bundle.setAttribute("aria-label", this.text("连接资料（含 Token，请勿分享）", "Connection details (contains Token; keep private)"));
      const legacy = node("p", "remote-access-note", this.text("连接资料是「地址 + 共用 Token」三行文本，需先保存 HTTPS 地址；在 APK 连接页点「其他方式：粘贴连接资料」导入。", "Connection details are three lines (address + shared Token) and need a saved HTTPS address. Import them with “Other way: paste connection details” on the APK connection screen."));
      const technical = node("p", "remote-access-note", this.text("端口与反代：默认监听 8099（本机与局域网）。本机 cloudflared 指向 127.0.0.1:8099，其他设备上的反代指向本机局域网 IP:8099；保留外部 Host，不要改写成 localhost。", "Port & proxy: the server listens on 8099 (local and LAN). Local cloudflared targets 127.0.0.1:8099; a proxy on another device targets this computer's LAN IP:8099. Preserve the external Host; never rewrite it to localhost."));
      advanced.append(tokenLabel, tokenRow, actions, note, legacy, this.copyConnectionButton, this.bundle, technical);
      this.copyConnectionButton.addEventListener("click", () => this.copyConnection());
      this.rotate.addEventListener("click", () => this.mutate(true));
      this.refresh.addEventListener("click", () => this.load());
      this.show.addEventListener("click", () => { if (!this.config || this.busy) return; const reveal = this.token.type === "password"; this.hide(); if (reveal) { this.token.type = "text"; this.show.textContent = this.text("隐藏", "Hide"); this.show.setAttribute("aria-pressed", "true"); this.hideTimer = setTimeout(() => this.hide(), 60000); } });
      this.copy.addEventListener("click", () => this.copyToken());
      return advanced;
    }
    lock(busy) {
      this.busy = busy;
      for (const el of [this.toggle, this.show, this.copy, this.rotate, this.address, this.lanToggle]) el.disabled = busy || !this.config;
      this.refresh.disabled = busy;
      const savedURL = this.config?.public_url || "", dirtyAddress = this.address.value.trim() !== savedURL;
      this.saveAddress.disabled = busy || !this.config || !dirtyAddress;
      this.checkButton.disabled = busy || this.checking || !savedURL || dirtyAddress;
      this.copyConnectionButton.disabled = busy || !this.config?.enabled || !savedURL || dirtyAddress;
      this.phone?.update(this.config, dirtyAddress, busy);
    }
    apply(data) { if (!data || typeof data.enabled !== "boolean" || !/^bt_[0-9a-f]{64}$/.test(data.token) || !Number.isSafeInteger(data.revision) || (data.public_url !== undefined && typeof data.public_url !== "string") || (data.lan_enabled !== undefined && typeof data.lan_enabled !== "boolean")) throw new Error(this.text("远程设置返回格式错误", "Invalid remote settings response")); this.config = data; this.toggle.checked = data.enabled; this.token.value = data.token; this.address.value = data.public_url || ""; this.lanToggle.checked = data.lan_enabled === true; this.hide(); }
    async load() {
      if (this.busy) return;
      const sequence = ++this.sequence;
      this.hide(); this.config = null;
      if (!this.render()) return;
      this.feedback(this.text("正在读取…", "Loading…"));
      try { const data = await this.request("/api/remote-access"); if (sequence !== this.sequence) return; this.apply(data); this.phone?.loadDevices(); this.feedback(data.enabled ? this.text("远程访问已开启 · 与本地共用同一端口", "Remote access enabled · same port as local") : this.text("远程访问已关闭 · 本地无需登录", "Remote access off · local access stays password-free")); }
      catch (error) { if (sequence === this.sequence) this.feedback(error.message, true); }
      finally { if (sequence === this.sequence) this.lock(false); }
    }
    async mutate(rotate) {
      if (this.busy || !this.config) return;
      const enabled = this.toggle.checked;
      if ((rotate || enabled && !this.config.enabled) && !confirm(rotate ? this.text("重置后旧 Token 和所有远程会话会立即失效，确定继续？", "Reset the Token and immediately revoke all remote sessions?") : this.text("开启后，已配对的设备和持有共用 Token 的人可远程操作当前工作台，包括项目文件与命令。确定开启？", "Paired devices and anyone holding the shared Token can operate this workbench remotely, including project files and commands. Enable?"))) { this.toggle.checked = this.config.enabled; return; }
      this.lock(true); this.hide(); this.feedback(this.text("正在保存…", "Saving…"));
      try {
        const data = rotate ? await this.request("/api/remote-access/rotate", { method: "POST", body: { revision: this.config.revision } }) : await this.putConfig({ enabled });
        this.apply(data);
        this.feedback(rotate ? this.text("Token 已重置，旧远程连接已失效。", "Token reset; previous remote sessions revoked.") : data.enabled ? this.text("远程访问已开启。", "Remote access enabled.") : this.text("远程访问已关闭，本地不受影响。", "Remote access disabled; local access unaffected."));
      } catch (error) {
        await this.readBackConfig();
        if (!this.config) { this.token.value = ""; this.toggle.checked = false; }
        this.feedback(error.message, true);
      }
      finally { this.lock(false); }
    }
    async mutateLAN() {
      if (this.busy || !this.config) return;
      const enabled = this.lanToggle.checked;
      if (enabled && !confirm(this.text("局域网直连使用明文 HTTP：同一网络里的其他设备可能看到通信内容。只在家里或办公室等信任的 Wi‑Fi 打开。确定开启？", "LAN access uses cleartext HTTP: other devices on the network may see the traffic. Only enable it on a trusted Wi‑Fi. Enable?"))) { this.lanToggle.checked = false; return; }
      this.lock(true);
      try { this.apply(await this.putConfig({ lan_enabled: enabled })); this.feedback(enabled ? this.text("局域网直连已开启。", "LAN access enabled.") : this.text("局域网直连已关闭，局域网连接已断开。", "LAN access disabled; LAN connections closed.")); }
      catch (error) { await this.readBackConfig(); this.feedback(error.message, true); }
      finally { this.lock(false); }
    }
    // "Connect a phone" in one step: after a single confirmation turn on what is
    // missing — remote access, and LAN when no HTTPS address is saved. Each write
    // is fenced by the current revision; a failure is read back, never replayed.
    async prepareForPairing() {
      if (this.busy || !this.config) return false;
      const enable = !this.config.enabled, lan = !this.config.public_url && !this.config.lan_enabled;
      if (!enable && !lan) return true;
      const message = (enable ? this.text("开启后，已配对的手机可以远程操作这个工作台，包括项目文件和命令。", "Paired phones will be able to operate this workbench remotely, including project files and commands.") : "")
        + (lan ? (enable ? "\n\n" : "") + this.text("将开启「同一 Wi‑Fi 直连」：明文 HTTP，只在家里或办公室等信任的 Wi‑Fi 使用；只有扫码配对的设备能登录。", "“Same Wi‑Fi (LAN)” will be turned on: cleartext HTTP, for a trusted home or office Wi‑Fi only; only devices paired by QR can sign in.") : "")
        + "\n\n" + this.text("继续并显示配对二维码？", "Continue and show the pairing QR code?");
      if (!confirm(message)) return false;
      this.lock(true); this.hide(); this.feedback(this.text("正在开启…", "Turning on…"));
      try {
        if (enable) this.apply(await this.putConfig({ enabled: true }));
        if (lan) this.apply(await this.putConfig({ lan_enabled: true }));
        this.feedback(this.config.lan_enabled && !this.config.public_url ? this.text("远程访问已开启 · 同一 Wi‑Fi 直连", "Remote access on · same Wi‑Fi (LAN)") : this.text("远程访问已开启。", "Remote access enabled."));
        return true;
      } catch (error) {
        await this.readBackConfig();
        this.feedback(error.message, true);
        return false;
      } finally { this.lock(false); }
    }
    async savePublicURL() {
      if (this.busy || !this.config) return;
      const draft = this.address.value.trim(); this.lock(true); this.hide();
      let saved = false;
      try { this.apply(await this.putConfig({ public_url: draft })); saved = Boolean(this.config.public_url); this.feedback(this.text("地址已保存。", "Address saved.")); }
      catch (error) {
        await this.readBackConfig();
        this.address.value = draft; this.feedback(error.message, true);
      } finally { this.lock(false); }
      if (saved) await this.checkAddress(); // tell right away whether the phone will get through
      else if (this.checkStatus) this.checkStatus.textContent = "";
    }
    // Ask the computer to reach its own saved address from outside. A failed
    // check changes nothing; it only explains which proxy setting is off.
    async checkAddress() {
      if (this.busy || this.checking || !this.config?.public_url) return;
      this.checking = true; this.lock(false);
      this.checkStatus.classList.toggle("is-error", false);
      this.checkStatus.textContent = this.text(`正在从外网访问 ${this.config.public_url} …`, `Reaching ${this.config.public_url} from outside…`);
      try {
        const result = await this.request("/api/remote-access/check", { method: "POST", body: {} });
        this.checkStatus.textContent = this.explainCheck(result);
        this.checkStatus.classList.toggle("is-error", !result.ok);
      } catch (error) { this.checkStatus.textContent = error.message; this.checkStatus.classList.toggle("is-error", true); }
      finally { this.checking = false; this.lock(this.busy); }
    }
    explainCheck(result) {
      const status = result.status ? ` (HTTP ${result.status})` : "";
      const reasons = {
        ok: [`✓ 已通：${result.url} 能连到这台电脑（${result.ms} 毫秒）。手机扫码即可，不用输入域名。`, `✓ Working: ${result.url} reaches this computer (${result.ms} ms). Just scan the QR code; no typing on the phone.`],
        dns: ["找不到这个域名（DNS 无法解析）。检查拼写，或确认隧道 / DNS 记录已创建。", "The name does not resolve (DNS). Check the spelling, or that the tunnel / DNS record exists."],
        certificate: ["HTTPS 证书无效或与域名不符。", "The HTTPS certificate is invalid or does not match the name."],
        timeout: ["访问超时：隧道或反代没有响应。", "Timed out: the tunnel or proxy did not answer."],
        unreachable: ["连接被拒绝：这个地址上没有在运行的 HTTPS 入口。", "Connection refused: nothing serves HTTPS at this address."],
        network: ["网络错误，无法访问这个地址。", "Network error; the address could not be reached."],
        host_rewritten: ["反代把 Host 改成了 localhost / 127.0.0.1。请保留原 Host（cloudflared 不要把 httpHostHeader 设为 localhost；nginx 加 proxy_set_header Host $host）。", "The proxy rewrote Host to localhost / 127.0.0.1. Keep the original Host (cloudflared: no httpHostHeader: localhost; nginx: proxy_set_header Host $host)."],
        missing_https_header: ["反代没有告诉 BotsTeam 这是 HTTPS 请求。请加上 X-Forwarded-Proto: https（nginx：proxy_set_header X-Forwarded-Proto $scheme）。", "The proxy did not mark the request as HTTPS. Send X-Forwarded-Proto: https (nginx: proxy_set_header X-Forwarded-Proto $scheme)."],
        proxy_not_private: ["反代从公网 IP 连到了这台电脑，被拒绝。反代需在本机、同一局域网或 Tailscale 内，指向 127.0.0.1:8099 或局域网 / Tailscale IP:8099。", "The proxy connects from a public IP and is refused. Run it on this computer, the same LAN or your tailnet, pointing at 127.0.0.1:8099 or the LAN / Tailscale IP:8099."],
        other_instance: ["这个地址连到了另一个 BotsTeam（或另一台电脑），不是这台。检查隧道指向的地址和端口。", "This address reaches a different BotsTeam (or computer), not this one. Check where the tunnel points."],
        proxy_no_backend: ["隧道 / 反代在线，但连不到这台电脑上的 BotsTeam。检查它指向的地址和端口（默认 8099）。", "The tunnel / proxy is up but cannot reach BotsTeam here. Check its target address and port (default 8099)."],
        access_login: ["这个域名前面有 Cloudflare Access 登录页，App 无法通过。请为这个域名关闭 Access 或加 Bypass 规则（BotsTeam 自己有配对与登录）。", "A Cloudflare Access login page sits in front of this name and the App cannot pass it. Remove Access or add a Bypass rule (BotsTeam has its own pairing and sign-in)."],
        redirect: ["地址被重定向到别处。请填最终的 HTTPS 根地址，或去掉反代上的跳转。", "The address redirects elsewhere. Enter the final HTTPS origin, or remove the redirect on the proxy."],
        not_botsteam: ["这个地址有响应，但不是 BotsTeam。检查隧道 / 反代指向的服务。", "Something answered, but it is not BotsTeam. Check the tunnel / proxy target."],
      };
      const [zh, en] = reasons[result.reason] || [`检测失败：${result.reason}`, `Check failed: ${result.reason}`];
      return this.text(zh, en) + (result.ok ? "" : status);
    }
    async copyConnection() {
      if (this.busy || this.copyConnectionButton.disabled || !this.config) return;
      const value = { url: this.config.public_url, token: this.config.token }, text = `BOTSTEAM-CONNECT-1\n${value.url}\n${value.token}`;
      try {
        const nativeCopy = window.webkit?.messageHandlers?.copyRemoteConnection;
        if (nativeCopy?.postMessage) { if (!(await nativeCopy.postMessage(value))?.ok) throw new Error("Copy unavailable"); }
        else { if (!navigator.clipboard?.writeText) throw new Error("Copy unavailable"); await navigator.clipboard.writeText(text); }
        this.feedback(this.text("连接资料已复制。在手机 APK 导入即可；请勿公开分享。", "Connection details copied. Import them in the phone APK; keep them private."));
      } catch {
        this.bundle.value = text; this.bundle.hidden = false; this.bundle.focus(); this.bundle.select();
        clearTimeout(this.hideTimer); this.hideTimer = setTimeout(() => this.hide(), 60000);
        this.feedback(this.text("无法自动复制，已选中连接资料，请手动复制；一分钟后隐藏。", "Clipboard unavailable. Copy the selected connection details manually; hidden after one minute."), true);
      }
    }
    async copyToken() {
      if (this.busy || !this.config) return;
      try {
        const nativeCopy = window.webkit?.messageHandlers?.copyRemoteAccessToken;
        if (nativeCopy?.postMessage) {
          const result = await nativeCopy.postMessage({token: this.config.token});
          if (!result?.ok) throw new Error("Native copy failed");
        } else {
          if (!navigator.clipboard?.writeText) throw new Error("Clipboard unavailable");
          await navigator.clipboard.writeText(this.config.token);
        }
        this.feedback(this.text("Token 已复制，请勿分享。", "Token copied; keep it private."));
      } catch { this.token.type = "text"; this.token.focus(); this.token.select(); this.show.textContent = this.text("隐藏", "Hide"); this.show.setAttribute("aria-pressed", "true"); clearTimeout(this.hideTimer); this.hideTimer = setTimeout(() => this.hide(), 60000); this.feedback(this.text("无法自动复制，已选中 Token，请手动复制。", "Could not access the clipboard. Token selected; copy it manually."), true); }
    }
  }
  window.BotsTeamRemoteAccess = RemoteAccess;
})();
