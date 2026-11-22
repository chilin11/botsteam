// Local-only remote-access settings. Secrets never enter browser storage.
(function () {
  "use strict";
  const node = (tag, className, text) => { const el = document.createElement(tag); el.className = className || ""; if (text !== undefined) el.textContent = text; return el; };
  class RemoteAccess {
    constructor(options) { this.options = options; this.config = null; this.busy = false; this.sequence = 0; }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    hide() { clearTimeout(this.hideTimer); if (this.bundle) { this.bundle.value = ""; this.bundle.hidden = true; } if (this.token) { this.token.type = "password"; this.show.textContent = this.text("显示", "Show"); this.show.setAttribute("aria-pressed", "false"); } }
    // Leaving the pane or closing Settings also closes any open pairing window.
    leave() { this.hide(); this.phone?.close(true); }
    feedback(message, error = false) { this.status.textContent = message; this.status.classList.toggle("is-error", error); }
    async request(path, options) { const result = await this.options.api(path, options); const data = await result.json(); if (!result.ok) throw new Error(data.error || `HTTP ${result.status}`); return data; }
    render() {
      const root = document.getElementById("remote-access-settings");
      root.replaceChildren();
      if (document.documentElement.dataset.remote === "true") {
        root.append(node("p", "field-hint", this.text("你正在远程访问。Token 只能在电脑本地的「设置 → 远程访问」查看或重置；其他工作台功能保持共用。", "You are connected remotely. View or reset the Token only in the computer's local Settings → Remote access. Other workbench features are shared.")));
        return false;
      }
      // Order follows what a user actually does: turn on → choose how the phone
      // reaches this computer → scan → manage devices. The shared Token is an
      // advanced fallback, so it lives in a collapsed section at the end.
      const card = node("section", "remote-access-card"), row = node("div", "setting-row"), description = node("div"), label = node("label", "", this.text("允许手机远程访问", "Allow phone & remote access"));
      this.toggle = node("input", "switch-input"); this.toggle.id = "remote-access-enabled"; this.toggle.type = "checkbox"; label.htmlFor = this.toggle.id;
      description.append(label, node("p", "field-hint", this.text("手机连上后可继续对话、看项目、处理授权；任务仍在这台电脑上运行。关闭后立即断开远程连接，本地使用不受影响。", "Continue chats, browse projects and handle approvals from your phone; tasks still run on this computer. Turning this off disconnects remote sessions; local use is unaffected.")));
      row.append(description, this.toggle);
      this.status = node("p", "remote-access-feedback"); this.status.setAttribute("role", "status"); this.status.setAttribute("aria-live", "polite");
      card.append(row, this.status);
      // Step 2: routes. LAN first — zero setup at home; HTTPS for use away from it.
      const pairing = node("section", "remote-connection-card");
      pairing.append(node("h4", "remote-pairing-title", this.text("手机怎么连到这台电脑", "How the phone reaches this computer")));
      const lanRow = node("div", "setting-row"), lanText = node("div"), lanLabel = node("label", "", this.text("同一 Wi‑Fi 直连", "Same Wi‑Fi (LAN)"));
      this.lanToggle = node("input", "switch-input"); this.lanToggle.id = "remote-lan-enabled"; this.lanToggle.type = "checkbox"; lanLabel.htmlFor = this.lanToggle.id;
      lanText.append(lanLabel, node("p", "field-hint", this.text("在家或办公室最省事：无需反代，扫码即连。明文 HTTP，只在信任的网络打开；仅已配对设备可登录，且不能输入密钥。", "Easiest at home or the office: no proxy, just scan. Cleartext HTTP, trusted networks only. Only paired devices can sign in, and secrets cannot be entered.")));
      lanRow.append(lanText, this.lanToggle); this.lanToggle.addEventListener("change", () => this.mutateLAN());
      const addressLabel = node("label", "", this.text("外出使用：HTTPS 地址（可选，只设一次）", "Away from home: HTTPS address (optional, set once)"));
      addressLabel.htmlFor = "remote-public-url";
      this.address = node("input", "grok-input"); this.address.id = "remote-public-url"; this.address.type = "url"; this.address.placeholder = "https://bots.example.com"; this.address.autocomplete = "off"; this.address.spellcheck = false; this.address.maxLength = 2048;
      const addressRow = node("div", "remote-token-row");
      this.saveAddress = node("button", "grok-btn grok-btn-subtle", this.text("保存地址", "Save address")); this.saveAddress.type = "button";
      addressRow.append(this.address, this.saveAddress);
      const hint = node("p", "field-hint", this.text("填手机能访问的 HTTPS 根地址，不带 /api。入口（cloudflared、Tailscale 或局域网 HTTPS 反代）需自行配置，BotsTeam 不会自动创建公网隧道。", "An HTTPS origin the phone can reach, without /api. Set up the entry yourself (cloudflared, Tailscale or a LAN HTTPS proxy); BotsTeam never creates a public tunnel."));
      pairing.append(lanRow, addressLabel, addressRow, hint);
      // Step 3: QR pairing and the device list.
      this.phone?.close(true);
      this.phone = window.BotsTeamRemotePairing ? new window.BotsTeamRemotePairing({ request: (path, options) => this.request(path, options), language: this.options.language }) : null;
      this.phone?.mount(pairing);
      card.append(pairing);
      // Advanced: shared Token, three-line details and proxy notes.
      const advanced = node("details", "remote-access-advanced");
      advanced.append(node("summary", "", this.text("高级：共用 Token 与其他连接方式", "Advanced: shared Token & other ways to connect")));
      const tokenLabel = node("label", "", this.text("共用 Token", "Shared Token")); tokenLabel.htmlFor = "remote-access-token";
      this.token = node("input", "grok-input"); this.token.id = "remote-access-token"; this.token.type = "password"; this.token.readOnly = true; this.token.autocomplete = "off"; this.token.spellcheck = false; this.token.setAttribute("aria-label", this.text("远程访问 Token", "Remote access Token"));
      this.show = node("button", "grok-btn grok-btn-subtle", this.text("显示", "Show")); this.show.type = "button"; this.show.setAttribute("aria-pressed", "false");
      const tokenRow = node("div", "remote-token-row"); tokenRow.append(this.token, this.show);
      const actions = node("div", "remote-token-actions");
      this.copy = node("button", "grok-btn grok-btn-subtle", this.text("复制 Token", "Copy Token"));
      this.rotate = node("button", "grok-btn grok-btn-subtle", this.text("重置 Token", "Reset Token"));
      this.refresh = node("button", "grok-btn grok-btn-subtle", this.text("刷新", "Refresh"));
      for (const button of [this.copy, this.rotate, this.refresh]) button.type = "button";
      actions.append(this.copy, this.rotate, this.refresh);
      const note = node("p", "remote-access-note", this.text("扫码配对更好：每台设备独立凭据，可单独移除。共用 Token 等同工作台钥匙，所有使用它的设备只能通过「重置 Token」一起撤销，请勿公开分享。", "Prefer QR pairing: each device gets its own credential and can be removed separately. The shared Token is your workbench key; devices using it can only be revoked together by resetting it. Never share it publicly."));
      this.copyConnectionButton = node("button", "grok-btn grok-btn-subtle", this.text("复制手机连接资料", "Copy phone connection details")); this.copyConnectionButton.type = "button";
      this.bundle = node("textarea", "grok-input remote-connection-bundle"); this.bundle.readOnly = true; this.bundle.hidden = true; this.bundle.setAttribute("aria-label", this.text("连接资料（含 Token，请勿分享）", "Connection details (contains Token; keep private)"));
      const legacy = node("p", "remote-access-note", this.text("连接资料是「地址 + 共用 Token」三行文本，需先保存 HTTPS 地址；在 APK 连接页点「其他方式：粘贴连接资料」导入。", "Connection details are three lines (address + shared Token) and need a saved HTTPS address. Import them with “Other way: paste connection details” on the APK connection screen."));
      const technical = node("p", "remote-access-note", this.text("端口与反代：默认监听 8099（本机与局域网）。本机 cloudflared 指向 127.0.0.1:8099，其他设备上的反代指向本机局域网 IP:8099；保留外部 Host，不要改写成 localhost。", "Port & proxy: the server listens on 8099 (local and LAN). Local cloudflared targets 127.0.0.1:8099; a proxy on another device targets this computer's LAN IP:8099. Preserve the external Host; never rewrite it to localhost."));
      advanced.append(tokenLabel, tokenRow, actions, note, legacy, this.copyConnectionButton, this.bundle, technical);
      card.append(advanced); root.append(card);
      this.address.addEventListener("input", () => { this.hide(); this.lock(this.busy); });
      this.saveAddress.addEventListener("click", () => this.savePublicURL());
      this.copyConnectionButton.addEventListener("click", () => this.copyConnection());
      this.toggle.addEventListener("change", () => this.mutate(false));
      this.rotate.addEventListener("click", () => this.mutate(true));
      this.refresh.addEventListener("click", () => this.load());
      this.show.addEventListener("click", () => { if (!this.config || this.busy) return; const reveal = this.token.type === "password"; this.hide(); if (reveal) { this.token.type = "text"; this.show.textContent = this.text("隐藏", "Hide"); this.show.setAttribute("aria-pressed", "true"); this.hideTimer = setTimeout(() => this.hide(), 60000); } });
      this.copy.addEventListener("click", () => this.copyToken());
      this.lock(true);
      return true;
    }
    lock(busy) {
      this.busy = busy;
      for (const el of [this.toggle, this.show, this.copy, this.rotate, this.address, this.lanToggle]) el.disabled = busy || !this.config;
      this.refresh.disabled = busy;
      this.saveAddress.disabled = busy || !this.config || this.address.value.trim() === (this.config.public_url || "");
      this.copyConnectionButton.disabled = busy || !this.config?.enabled || !this.config.public_url || this.address.value.trim() !== this.config.public_url;
      this.phone?.update(this.config, this.address.value.trim() !== (this.config?.public_url || ""), busy);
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
      try { const data = await this.request(rotate ? "/api/remote-access/rotate" : "/api/remote-access", {method: rotate ? "POST" : "PUT", body: rotate ? {revision: this.config.revision} : {revision: this.config.revision, enabled}}); this.apply(data); this.feedback(rotate ? this.text("Token 已重置，旧远程连接已失效。", "Token reset; previous remote sessions revoked.") : data.enabled ? this.text("远程访问已开启。", "Remote access enabled.") : this.text("远程访问已关闭，本地不受影响。", "Remote access disabled; local access unaffected.")); }
      catch (error) {
        // Never replay a failed write. Read back once to reconcile a lost reply.
        try { this.apply(await this.request("/api/remote-access")); } catch { this.config = null; this.token.value = ""; this.toggle.checked = false; }
        this.feedback(error.message, true);
      }
      finally { this.lock(false); }
    }
    async mutateLAN() {
      if (this.busy || !this.config) return;
      const enabled = this.lanToggle.checked;
      if (enabled && !confirm(this.text("局域网直连使用明文 HTTP：同一网络里的其他设备可能看到通信内容。只在家里或办公室等信任的 Wi‑Fi 打开。确定开启？", "LAN access uses cleartext HTTP: other devices on the network may see the traffic. Only enable it on a trusted Wi‑Fi. Enable?"))) { this.lanToggle.checked = false; return; }
      this.lock(true);
      try { this.apply(await this.request("/api/remote-access", { method: "PUT", body: { revision: this.config.revision, lan_enabled: enabled } })); this.feedback(enabled ? this.text("局域网直连已开启。", "LAN access enabled.") : this.text("局域网直连已关闭，局域网连接已断开。", "LAN access disabled; LAN connections closed.")); }
      catch (error) { try { this.apply(await this.request("/api/remote-access")); } catch { this.config = null; } this.feedback(error.message, true); } // read back, never replay
      finally { this.lock(false); }
    }
    async savePublicURL() {
      if (this.busy || !this.config) return;
      const draft = this.address.value.trim(); this.lock(true); this.hide();
      try { this.apply(await this.request("/api/remote-access", { method: "PUT", body: { revision: this.config.revision, public_url: draft } })); this.feedback(this.text("地址已保存；开启远程访问后可复制手机连接资料。", "Address saved; enable remote access to copy phone connection details.")); }
      catch (error) {
        try { this.apply(await this.request("/api/remote-access")); } catch { this.config = null; }
        this.address.value = draft; this.feedback(error.message, true);
      } finally { this.lock(false); }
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
