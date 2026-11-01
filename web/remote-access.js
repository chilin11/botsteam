// Local-only remote-access settings. Secrets never enter browser storage.
(function () {
  "use strict";
  const node = (tag, className, text) => { const el = document.createElement(tag); el.className = className || ""; if (text !== undefined) el.textContent = text; return el; };
  class RemoteAccess {
    constructor(options) { this.options = options; this.config = null; this.busy = false; this.sequence = 0; }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    hide() { clearTimeout(this.hideTimer); if (this.token) { this.token.type = "password"; this.show.textContent = this.text("显示", "Show"); this.show.setAttribute("aria-pressed", "false"); } }
    feedback(message, error = false) { this.status.textContent = message; this.status.classList.toggle("is-error", error); }
    async request(path, options) { const result = await this.options.api(path, options); const data = await result.json(); if (!result.ok) throw new Error(data.error || `HTTP ${result.status}`); return data; }
    render() {
      const root = document.getElementById("remote-access-settings");
      root.replaceChildren();
      if (document.documentElement.dataset.remote === "true") {
        root.append(node("p", "field-hint", this.text("你正在远程访问。Token 只能在电脑本地的「设置 → 远程访问」查看或重置；其他工作台功能保持共用。", "You are connected remotely. View or reset the Token only in the computer's local Settings → Remote access. Other workbench features are shared.")));
        return false;
      }
      const card = node("section", "remote-access-card"), row = node("div", "setting-row"), description = node("div"), label = node("label", "", this.text("允许远程访问", "Allow remote access"));
      this.toggle = node("input", "switch-input"); this.toggle.id = "remote-access-enabled"; this.toggle.type = "checkbox"; label.htmlFor = this.toggle.id;
      description.append(label, node("p", "field-hint", this.text("关闭后立即断开远程连接，本地使用不受影响。", "Turning this off disconnects remote sessions without affecting local use.")));
      row.append(description, this.toggle);
      const tokenLabel = node("label", "", "Token"); tokenLabel.htmlFor = "remote-access-token";
      this.token = node("input", "grok-input"); this.token.id = "remote-access-token"; this.token.type = "password"; this.token.readOnly = true; this.token.autocomplete = "off"; this.token.spellcheck = false; this.token.setAttribute("aria-label", this.text("远程访问 Token", "Remote access Token"));
      this.show = node("button", "grok-btn grok-btn-subtle", this.text("显示", "Show")); this.show.type = "button"; this.show.setAttribute("aria-pressed", "false");
      const tokenRow = node("div", "remote-token-row"); tokenRow.append(this.token, this.show);
      const actions = node("div", "remote-token-actions");
      this.copy = node("button", "grok-btn grok-btn-primary", this.text("复制 Token", "Copy Token"));
      this.rotate = node("button", "grok-btn grok-btn-subtle", this.text("重置 Token", "Reset Token"));
      this.refresh = node("button", "grok-btn grok-btn-subtle", this.text("刷新", "Refresh"));
      for (const button of [this.copy, this.rotate, this.refresh]) button.type = "button";
      actions.append(this.copy, this.rotate, this.refresh);
      const note = node("p", "remote-access-note", this.text("服务默认监听 0.0.0.0:8099（本机与局域网）。cloudflared 在本机时指向 127.0.0.1:8099，在其他局域网设备上则指向本机的局域网 IP；保留外部 Host，不要改写为 localhost。APK 仍填写 HTTPS 地址和这里的 Token。持有 Token 的人可以操作工作台；请勿分享。Mac 需保持运行。", "The service listens on 0.0.0.0:8099 by default (local and LAN). Point local cloudflared at 127.0.0.1:8099, or use this computer's LAN IP from another LAN device. Preserve the external Host; never rewrite it to localhost. The APK still requires an HTTPS URL and this Token. The Token grants workbench access; keep it private. The Mac must remain running."));
      this.status = node("p", "remote-access-feedback"); this.status.setAttribute("role", "status"); this.status.setAttribute("aria-live", "polite");
      card.append(row, tokenLabel, tokenRow, actions, note, this.status); root.append(card);
      this.toggle.addEventListener("change", () => this.mutate(false));
      this.rotate.addEventListener("click", () => this.mutate(true));
      this.refresh.addEventListener("click", () => this.load());
      this.show.addEventListener("click", () => { if (!this.config || this.busy) return; const reveal = this.token.type === "password"; this.hide(); if (reveal) { this.token.type = "text"; this.show.textContent = this.text("隐藏", "Hide"); this.show.setAttribute("aria-pressed", "true"); this.hideTimer = setTimeout(() => this.hide(), 60000); } });
      this.copy.addEventListener("click", () => this.copyToken());
      this.lock(true);
      return true;
    }
    lock(busy) { this.busy = busy; for (const el of [this.toggle, this.show, this.copy, this.rotate]) el.disabled = busy || !this.config; this.refresh.disabled = busy; }
    apply(data) { if (!data || typeof data.enabled !== "boolean" || !/^bt_[0-9a-f]{64}$/.test(data.token) || !Number.isSafeInteger(data.revision)) throw new Error(this.text("远程设置返回格式错误", "Invalid remote settings response")); this.config = data; this.toggle.checked = data.enabled; this.token.value = data.token; this.hide(); }
    async load() {
      if (this.busy) return;
      const sequence = ++this.sequence;
      this.hide(); this.config = null;
      if (!this.render()) return;
      this.feedback(this.text("正在读取…", "Loading…"));
      try { const data = await this.request("/api/remote-access"); if (sequence !== this.sequence) return; this.apply(data); this.feedback(data.enabled ? this.text("远程访问已开启 · 与本地共用同一端口", "Remote access enabled · same port as local") : this.text("远程访问已关闭 · 本地无需登录", "Remote access off · local access stays password-free")); }
      catch (error) { if (sequence === this.sequence) this.feedback(error.message, true); }
      finally { if (sequence === this.sequence) this.lock(false); }
    }
    async mutate(rotate) {
      if (this.busy || !this.config) return;
      const enabled = this.toggle.checked;
      if ((rotate || enabled && !this.config.enabled) && !confirm(rotate ? this.text("重置后旧 Token 和所有远程会话会立即失效，确定继续？", "Reset the Token and immediately revoke all remote sessions?") : this.text("开启后，持有 Token 的人可远程操作当前工作台，包括项目文件与命令。确定开启？", "Anyone holding the Token can operate this workbench remotely, including project files and commands. Enable?"))) { this.toggle.checked = this.config.enabled; return; }
      this.lock(true); this.hide(); this.feedback(this.text("正在保存…", "Saving…"));
      try { const data = await this.request(rotate ? "/api/remote-access/rotate" : "/api/remote-access", {method: rotate ? "POST" : "PUT", body: rotate ? {revision: this.config.revision} : {revision: this.config.revision, enabled}}); this.apply(data); this.feedback(rotate ? this.text("Token 已重置，旧远程连接已失效。", "Token reset; previous remote sessions revoked.") : data.enabled ? this.text("远程访问已开启。", "Remote access enabled.") : this.text("远程访问已关闭，本地不受影响。", "Remote access disabled; local access unaffected.")); }
      catch (error) {
        // Never replay a failed write. Read back once to reconcile a lost reply.
        try { this.apply(await this.request("/api/remote-access")); } catch { this.config = null; this.token.value = ""; this.toggle.checked = false; }
        this.feedback(error.message, true);
      }
      finally { this.lock(false); }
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
