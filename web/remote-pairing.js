// Local-only phone pairing for Settings → Remote access: a two-minute QR /
// six-digit code, and the list of paired devices with per-device removal.
// The QR arrives as a module matrix and is drawn with SVG DOM nodes.
(function () {
  "use strict";
  const SVG = "http://www.w3.org/2000/svg";
  const node = (tag, className, text) => { const el = document.createElement(tag); el.className = className || ""; if (text !== undefined) el.textContent = text; return el; };
  const button = (label, kind) => { const el = node("button", `grok-btn ${kind || "grok-btn-subtle"}`, label); el.type = "button"; return el; };

  class RemotePairing {
    constructor(options) { this.options = options; this.offer = null; this.devices = []; this.ready = false; this.busy = false; this.sequence = 0; }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    request(path, options) { return this.options.request(path, options); }

    mount(parent) {
      const section = node("section", "remote-pairing");
      section.append(node("h4", "remote-pairing-title", this.text("连接手机", "Connect a phone")));
      this.hint = node("p", "field-hint");
      // Like upstream, each QR pins one route; the user picks it when both exist.
      this.routes = node("div", "remote-pairing-routes"); this.routes.setAttribute("role", "group"); this.routes.setAttribute("aria-label", this.text("连接方式", "Connection route"));
      this.routeHttps = button(this.text("HTTPS 地址", "HTTPS address")); this.routeLan = button(this.text("局域网", "LAN"));
      this.routes.append(this.routeHttps, this.routeLan); this.route = "";
      for (const [el, value] of [[this.routeHttps, "https"], [this.routeLan, "lan"]]) el.addEventListener("click", () => { if (this.offer) this.close(true); this.route = value; this.update(this.config, this.dirtyAddress, this.locked); });
      this.start = button(this.text("显示配对二维码", "Show pairing QR code"), "grok-btn-primary");
      this.panel = node("div", "remote-pairing-panel"); this.panel.hidden = true;
      this.qr = node("div", "remote-pairing-qr");
      const side = node("div", "remote-pairing-side");
      this.originLine = node("p", "remote-pairing-origin");
      this.code = node("div", "remote-pairing-code"); this.code.setAttribute("aria-label", this.text("6 位配对码", "Six-digit pairing code"));
      this.countdown = node("p", "field-hint");
      const steps = node("ol", "remote-pairing-steps");
      for (const step of [this.text("用手机相机或任意扫码工具扫描", "Scan with the phone camera or any QR scanner"), this.text("在打开的页面选择 App 或浏览器", "Choose the App or the browser on the page that opens"), this.text("没法扫码？在 App 登录页填上面的地址和 6 位码", "Can't scan? Enter the address above and the code on the App sign-in screen")]) steps.append(node("li", "", step));
      const actions = node("div", "remote-token-actions");
      this.copyLink = button(this.text("复制配对链接", "Copy pairing link"));
      this.cancel = button(this.text("取消", "Cancel"));
      actions.append(this.copyLink, this.cancel);
      side.append(this.originLine, this.code, this.countdown, steps, actions);
      this.panel.append(this.qr, side);
      this.status = node("p", "remote-access-feedback"); this.status.setAttribute("role", "status"); this.status.setAttribute("aria-live", "polite");
      const listTitle = node("h4", "remote-pairing-title", this.text("已连接的设备", "Paired devices"));
      this.list = node("ul", "remote-device-list");
      section.append(this.hint, this.routes, this.start, this.panel, this.status, listTitle, this.list);
      parent.append(section);
      this.start.addEventListener("click", () => this.begin());
      this.cancel.addEventListener("click", () => this.close(true));
      this.copyLink.addEventListener("click", () => this.copy());
      this.renderDevices();
      return section;
    }

    // Pairing needs remote access on and a route the phone can reach: the saved
    // HTTPS address and/or opt-in LAN. An open QR keeps its own route, so only
    // losing that route closes it.
    update(config, dirtyAddress, locked) {
      this.config = config; this.dirtyAddress = dirtyAddress; this.locked = Boolean(locked);
      const https = Boolean(config?.enabled && config.public_url), lan = Boolean(config?.enabled && config.lan_enabled);
      if (!this.hint) return;
      if (this.route === "https" && !https) this.route = ""; if (this.route === "lan" && !lan) this.route = "";
      if (!this.route) this.route = https ? "https" : lan ? "lan" : "";
      this.routes.hidden = !(https && lan);
      this.routeHttps.setAttribute("aria-pressed", String(this.route === "https")); this.routeLan.setAttribute("aria-pressed", String(this.route === "lan"));
      this.ready = this.route === "lan" ? lan : https && !dirtyAddress;
      // Not ready yet but one confirmation can fix it (turn on remote access and/or LAN).
      const lanSetup = Boolean(config && !config.public_url && !config.lan_enabled);
      this.canPrepare = Boolean(config && this.options.prepare && !dirtyAddress && (!config.enabled || lanSetup));
      this.hint.textContent = !config ? "" : dirtyAddress && !this.ready ? this.text("先保存下面修改的 HTTPS 地址。", "Save the edited HTTPS address below first.")
        : !config.enabled ? (lanSetup ? this.text("手机和电脑连同一个 Wi‑Fi，点下面的按钮：确认后自动开启远程访问和同一 Wi‑Fi 直连，然后用手机相机扫码。", "Put the phone on the same Wi‑Fi and click below: after one confirmation remote access and same‑Wi‑Fi access turn on, then scan with the phone camera.")
          : this.text("点下面的按钮：确认后开启远程访问，然后用手机相机扫码。", "Click below: after one confirmation remote access turns on, then scan with the phone camera."))
        : !this.route ? this.text("点下面的按钮会打开「同一 Wi‑Fi 直连」并显示二维码；外出使用可在下方保存 HTTPS 地址。", "Click below to turn on same‑Wi‑Fi access and show the QR code; to connect from elsewhere, save an HTTPS address below.")
        : this.route === "lan" ? this.text("手机连同一个 Wi‑Fi 后用相机扫码即可（二维码使用电脑的局域网 IP，明文连接，只在信任的网络使用）。", "Put the phone on the same Wi‑Fi and scan with the camera (the QR uses this computer's LAN IP; cleartext, trusted networks only).")
        : this.text(`手机将通过 ${config.public_url} 连接。每台设备获得独立凭据，可单独移除。`, `The phone connects through ${config.public_url}. Each device gets its own credential and can be removed separately.`);
      this.updateStartButton();
      if (config && this.offer && !(this.offer.route === "lan" ? lan : https)) this.close(true);
    }

    updateStartButton() {
      if (this.start) this.start.disabled = this.busy || this.locked || !(this.ready || this.canPrepare);
    }

    feedback(message, error = false) { this.status.textContent = message; this.status.classList.toggle("is-error", error); }

    drawQR(matrix) {
      const quiet = 4, size = matrix.size + quiet * 2, svg = document.createElementNS(SVG, "svg");
      svg.setAttribute("viewBox", `0 0 ${size} ${size}`); svg.setAttribute("role", "img");
      svg.setAttribute("aria-label", this.text("配对二维码", "Pairing QR code")); svg.setAttribute("shape-rendering", "crispEdges");
      const background = document.createElementNS(SVG, "rect");
      background.setAttribute("width", String(size)); background.setAttribute("height", String(size)); background.setAttribute("fill", "#ffffff");
      let d = "";
      matrix.rows.forEach((row, y) => { for (let x = 0; x < row.length; x++) if (row[x] === "1") d += `M${x + quiet} ${y + quiet}h1v1h-1z`; });
      const modules = document.createElementNS(SVG, "path");
      modules.setAttribute("d", d); modules.setAttribute("fill", "#111111");
      svg.append(background, modules);
      this.qr.replaceChildren(svg);
    }

    // The single "Connect a phone" action: finish setup if needed, then show the QR.
    async begin() {
      if (this.busy || this.locked) return;
      if (!this.ready) {
        if (!this.canPrepare || !(await this.options.prepare())) return;
        if (!this.ready) return; // e.g. no LAN address: prepare already reported it
      }
      return this.open();
    }

    async open() {
      if (this.busy || !this.ready) return;
      this.busy = true; this.updateStartButton(); this.feedback(this.text("正在生成…", "Creating…"));
      const sequence = ++this.sequence;
      try {
        const offer = await this.request("/api/remote-access/pairing", { method: "POST", body: { route: this.route } });
        if (sequence !== this.sequence) return;
        if (!/^\d{6}$/.test(offer?.code) || !Number.isSafeInteger(offer.expires_at) || !/^https?:\/\//.test(offer.link) || !Array.isArray(offer.qr?.rows) || offer.qr.rows.length !== offer.qr.size) throw new Error(this.text("配对信息格式错误", "Invalid pairing response"));
        this.offer = offer; this.drawQR(offer.qr);
        this.code.textContent = offer.code.slice(0, 3) + " " + offer.code.slice(3);
        // The App accepts a bare LAN "IP:port", so show exactly what one would type.
        const shown = offer.route === "lan" ? String(offer.origin).replace(/^http:\/\//, "") : offer.origin;
        this.originLine.textContent = offer.route === "lan" ? this.text(`电脑地址 ${shown} · 局域网明文，仅限可信 Wi‑Fi`, `Computer address ${shown} · cleartext LAN, trusted Wi‑Fi only`) : offer.origin;
        this.panel.hidden = false; this.start.hidden = true; this.feedback("");
        this.tick(); this.timer = setInterval(() => this.tick(), 1000);
        this.poll = setInterval(() => this.check(sequence), 2000);
      } catch (error) { if (sequence === this.sequence) this.feedback(this.explain(error.message), true); }
      finally { if (sequence === this.sequence) { this.busy = false; this.updateStartButton(); } }
    }

    explain(message) {
      if (/127\.0\.0\.1 only/.test(message)) return this.text("后端只监听本机（127.0.0.1），手机无法通过局域网访问；请改为监听 0.0.0.0 后重启。", message);
      if (/no private LAN address/.test(message)) return this.text("没有找到局域网地址，请先把电脑连上 Wi‑Fi 或有线网络。", message);
      if (/turn on LAN access/.test(message)) return this.text("请先打开「允许局域网直连」。", message);
      return message;
    }

    tick() {
      if (!this.offer) return;
      const left = Math.max(0, Math.round((this.offer.expires_at - Date.now()) / 1000));
      const remaining = `${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}`;
      this.countdown.textContent = left > 0 ? this.text(`${remaining} 后失效 · 仅能使用一次`, `Expires in ${remaining} · single use`) : "";
      if (left === 0) { this.stop(); this.feedback(this.text("二维码已过期，可重新生成。", "The QR code expired. Create a new one.")); }
    }

    async check(sequence) {
      try {
        const status = await this.request("/api/remote-access/pairing");
        if (sequence !== this.sequence || !this.offer) return;
        if (status.device) { this.stop(); this.feedback(this.text(`已连接：${status.device.name}`, `Connected: ${status.device.name}`)); this.loadDevices(); }
        else if (!status.active) { this.stop(); this.feedback(this.text("配对已结束，可重新生成。", "Pairing ended. Create a new code.")); }
      } catch { /* transient; the countdown still bounds the window */ }
    }

    stop() {
      clearInterval(this.timer); clearInterval(this.poll); this.timer = this.poll = null;
      this.offer = null; if (this.panel) { this.panel.hidden = true; this.start.hidden = false; this.qr.replaceChildren(); this.code.textContent = ""; }
    }

    // Leaving the tab or cancelling closes the window on the computer too.
    close(server) {
      const open = Boolean(this.offer); this.sequence++; this.stop(); this.busy = false;
      this.updateStartButton();
      if (server && open) this.request("/api/remote-access/pairing", { method: "DELETE" }).catch(() => {});
    }

    async copy() {
      if (!this.offer) return;
      try { await navigator.clipboard.writeText(this.offer.link); this.feedback(this.text("配对链接已复制，两分钟内在手机上打开。", "Pairing link copied. Open it on the phone within two minutes.")); }
      catch { this.feedback(this.text("无法复制，请直接扫码。", "Copy unavailable; scan the QR code instead."), true); }
    }

    async loadDevices() {
      try { const data = await this.request("/api/remote-access/devices"); this.devices = Array.isArray(data.devices) ? data.devices : []; }
      catch (error) { this.feedback(error.message, true); }
      this.renderDevices();
    }

    renderDevices() {
      if (!this.list) return;
      this.list.replaceChildren();
      if (!this.devices.length) { this.list.append(node("li", "remote-device-empty", this.text("还没有配对的设备。", "No paired devices yet."))); return; }
      const when = seconds => new Date(seconds * 1000).toLocaleString(this.options.language() === "en" ? "en" : "zh-CN", { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
      for (const device of this.devices) {
        const row = node("li", "remote-device-row"), info = node("div", "remote-device-info");
        info.append(node("span", "remote-device-name", device.name), node("span", "remote-device-meta", this.text(`最近使用 ${when(device.last_seen_at)} · 配对于 ${when(device.created_at)}`, `Last used ${when(device.last_seen_at)} · paired ${when(device.created_at)}`)));
        const remove = button(this.text("移除", "Remove"));
        remove.addEventListener("click", () => this.remove(device, remove));
        row.append(info, remove); this.list.append(row);
      }
    }

    async remove(device, control) {
      if (!confirm(this.text(`移除「${device.name}」？这台设备会立即断开，需要重新扫码才能再连接。`, `Remove “${device.name}”? It disconnects immediately and must pair again to reconnect.`))) return;
      control.disabled = true;
      try { const data = await this.request(`/api/remote-access/devices/${encodeURIComponent(device.id)}`, { method: "DELETE" }); this.devices = Array.isArray(data.devices) ? data.devices : []; this.feedback(this.text("设备已移除。", "Device removed.")); }
      catch (error) { this.feedback(error.message, true); await this.loadDevices(); return; } // never replay the delete; read back instead
      this.renderDevices();
    }
  }
  window.BotsTeamRemotePairing = RemotePairing;
})();
