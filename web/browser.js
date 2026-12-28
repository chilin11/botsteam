// Narrow Electron UI bridge. Browser guests never receive this bridge or app cookies.
(function () {
  "use strict";
  // Native views paint above the DOM; any of these open overlays hides the guest.
  // Any modal <dialog> also counts, so a new dialog is never painted under the guest.
  const OVERLAYS = "#question-dialog[open], .grok-modal-overlay.active, #composer-popover:not([hidden]), [role='menu']:not([hidden]), [role='listbox']:not([hidden]), dialog.image-lightbox[open], .jump-palette[open], .history-search-dialog[open], dialog[open]:modal";
  const SVG = "http://www.w3.org/2000/svg";
  const CROSSHAIR = ["M12 3v4", "M12 17v4", "M3 12h4", "M17 12h4", "M12 7a5 5 0 1 0 0 10a5 5 0 1 0 0-10"];
  const PICK_ID = /^[a-f0-9]{32}$/;
  const SPEAKER = { idle: ["M4 9h4l5-4v14l-5-4H4z"], audible: ["M4 9h4l5-4v14l-5-4H4z", "M16 9a4 4 0 0 1 0 6", "M18.5 6.5a8 8 0 0 1 0 11"], muted: ["M4 9h4l5-4v14l-5-4H4z", "m16 9 6 6", "m22 9-6 6"] };
  class NativeBrowser {
    static supported() { return !!window.webkit?.messageHandlers?.browserPanel?.postMessage; }
    constructor(options) {
      this.o = options; this.scope = ""; this.key = ""; this.epoch = 0; this.state = null; this.presentation = ""; this.resetAudio();
      this.pick = null; this.pickContext = options.pickContext || null; this.pickHandler = options.onElementPicked || null;
    }
    send(value) { return Promise.resolve(window.webkit.messageHandlers.browserPanel.postMessage(value)); }
    init() {
      window.addEventListener("botsteam-browser-state", event => { if (event.detail?.scope === this.scope) this.changed(event.detail); });
      window.addEventListener("resize", () => this.schedule());
      window.addEventListener("pagehide", () => this.hide());
      window.addEventListener("botsteam-browser-pick", event => this.pickResult(event.detail));
      // Esc while picking (focus in the app); Esc inside the page is stopped by the host.
      window.addEventListener("keydown", event => {
        if (!this.pick || event.key !== "Escape" || event.isComposing || event.keyCode === 229) return;
        event.preventDefault(); event.stopPropagation?.(); this.cancelPick();
      }, true);
      const slot = this.o.slot();
      if (window.ResizeObserver && slot) { this.resize = new ResizeObserver(() => this.schedule()); this.resize.observe(slot); }
      if (window.MutationObserver) {
        // Transcript updates (every streaming frame) never move the slot or open an overlay; the
        // timeline's own attributes and everything outside it still reschedule.
        const timeline = document.getElementById?.("chat-timeline");
        const transcript = record => !!timeline && record.target !== document.body && (record.target === timeline ? record.type === "childList" : !!timeline.contains?.(record.target));
        this.mutations = new MutationObserver(records => { if (!Array.isArray(records) || !records.every(transcript)) this.schedule(); });
        this.mutations.observe(document.body, { attributes: true, subtree: true, childList: true, attributeFilter: ["class", "hidden", "style", "open"] });
      }
      const byId = id => (this.o.element ? this.o.element(id) : document.getElementById?.(id)) || null;
      this.muteButton = byId("btn-browser-mute"); this.muteStatus = byId("browser-mute-status"); this.tab = byId("workbench-tab-preview");
      this.muteButton?.addEventListener("click", () => this.toggleMute());
      this.mountPicker(byId);
      this.renderMute();
    }
    // Element picker -> composer draft chips. The app injects where results go
    // (onElementPicked) and whether this conversation can send (setPickContext);
    // without a handler the button is never shown.
    setPickContext(fn) { this.pickContext = typeof fn === "function" ? fn : null; this.renderPick(); }
    onElementPicked(fn) { this.pickHandler = typeof fn === "function" ? fn : null; this.renderPick(); }
    mountPicker(byId) {
      this.pickButton = byId("btn-browser-pick"); this.pickStatusEl = byId("browser-pick-status");
      const anchor = this.muteButton, parent = anchor?.parentElement || anchor?.parentNode;
      if (!this.pickButton && parent && typeof document.createElement === "function") {
        const button = document.createElement("button");
        button.type = "button"; button.id = "btn-browser-pick"; button.className = "icon-btn browser-pick-toggle"; button.hidden = true;
        button.setAttribute("aria-pressed", "false");
        this.icon(button, CROSSHAIR);
        const status = document.createElement("span");
        status.id = "browser-pick-status"; status.className = "browser-pick-status"; status.hidden = true;
        status.setAttribute("role", "status"); status.setAttribute("aria-live", "polite");
        parent.insertBefore(button, anchor); parent.insertBefore(status, anchor);
        this.pickButton = button; this.pickStatusEl = status;
      }
      this.pickButton?.addEventListener("click", () => { if (this.pick) this.cancelPick(); else this.startPick(); });
    }
    readPickContext() {
      try { const value = this.pickContext?.(); return value && typeof value === "object" ? value : null; } catch { return null; }
    }
    pageReady() { return !!this.scope && /^https?:/i.test(String(this.state?.url || "")); }
    pickBlocked() {
      const text = (zh, en) => this.o.text(zh, en);
      if (!this.pageReady()) return text("先打开一个网页", "Open a web page first");
      const ctx = this.readPickContext();
      if (!ctx || ctx.canSend === false || typeof ctx.draftKey !== "string" || !ctx.draftKey) return ctx?.reason || text("当前会话不能发送消息", "This conversation can't send messages");
      return "";
    }
    renderPick() {
      const button = this.pickButton;
      if (!button) return;
      const text = (zh, en) => this.o.text(zh, en), shown = !!this.scope && !!this.pickHandler, picking = !!this.pick;
      // The app context moved on (another draft, read-only, archived): stop picking.
      if (picking) { const ctx = this.readPickContext(); if (!ctx || ctx.canSend === false || ctx.draftKey !== this.pick.draftKey || ctx.navigation !== this.pick.navigation) { this.cancelPick(); return; } }
      const blocked = shown && !picking ? this.pickBlocked() : "";
      button.hidden = !shown;
      button.disabled = !shown || (!picking && !!blocked);
      button.setAttribute("aria-pressed", String(picking));
      button.classList?.toggle("is-active", picking);
      const label = picking ? text("退出选择元素（Esc）", "Stop picking (Esc)") : blocked || text("选择页面元素加入输入框", "Pick an element");
      button.title = label; button.setAttribute("aria-label", label);
    }
    pickStatus(message, tone = "hint", ms = 0) {
      const status = this.pickStatusEl;
      if (!status) return;
      clearTimeout(this.pickStatusTimer);
      status.textContent = message || ""; status.hidden = !message;
      if (status.dataset) status.dataset.tone = tone;
      if (message && ms > 0) this.pickStatusTimer = setTimeout(() => { status.hidden = true; status.textContent = ""; }, ms);
    }
    requestID() {
      const bytes = new Uint8Array(16);
      (window.crypto || globalThis.crypto).getRandomValues(bytes);
      return Array.from(bytes, b => b.toString(16).padStart(2, "0")).join("");
    }
    async startPick() {
      if (this.pick || !this.scope || !this.pickHandler || this.pickBlocked()) { this.renderPick(); return; }
      const ctx = this.readPickContext(), text = (zh, en) => this.o.text(zh, en);
      const pick = { id: this.requestID(), scope: this.scope, key: this.key, epoch: this.epoch, draftKey: ctx.draftKey, navigation: ctx.navigation };
      this.pick = pick; this.renderPick();
      this.pickStatus(text("点选页面元素 · Esc 退出", "Click an element on the page · Esc to exit"), "hint");
      this.present(); // the host accepts only the tab currently shown in the panel
      if (this.pick !== pick) return; // presenting found it hidden and already cancelled
      try { await this.send({ op: "pick_start", scope: pick.scope, request_id: pick.id }); }
      catch (error) {
        if (this.pick !== pick) return;
        this.pick = null; this.renderPick();
        this.pickStatus(this.pickReasonText(/pick:([a-z_]+)/.exec(String(error?.message || error))?.[1] || ""), "error", 4000);
      }
    }
    // Idempotent; also used for every automatic exit (tab, drawer, overlay, context, Esc).
    cancelPick() {
      const pick = this.pick;
      if (!pick) return;
      this.pick = null; this.renderPick(); this.pickStatus("");
      this.send({ op: "pick_cancel", scope: pick.scope, request_id: pick.id }).catch(() => {});
    }
    pickReasonText(reason) {
      const text = (zh, en) => this.o.text(zh, en);
      switch (reason) {
        case "no_page": return text("先打开一个网页", "Open a web page first");
        case "busy": case "model_command": return text("Bot 正在操作这个页面，请稍后再试", "A Bot is using this page; try again shortly");
        case "not_focused": case "blurred": return text("应用窗口未聚焦，已退出选择元素", "The window lost focus; picking stopped");
        case "not_visible": return text("浏览器未显示，无法选择元素", "Browser isn't shown; can't pick");
        case "timeout": return text("30 秒内未选择，已退出选择元素", "Nothing picked in 30 seconds; picking stopped");
        case "sensitive": return text("不能选择输入框、可编辑区域或密码等敏感元素", "Inputs, editable areas and password fields can't be picked");
        case "hidden": return text("这个元素不可见，请选择可见元素", "This element isn't visible; pick a visible one");
        case "frame": return text("跨源 iframe 内部未读取，请选择 iframe 外的元素", "Cross-origin iframe content isn't read; pick outside the iframe");
        default: return text("未能读取这个元素，请再试一次", "Couldn't read this element; try again");
      }
    }
    pickResult(detail) {
      const pick = this.pick;
      if (!pick || !detail || !PICK_ID.test(String(detail.request_id)) || detail.request_id !== pick.id || detail.scope !== pick.scope) return;
      if (detail.host_epoch && this.hostEpoch && detail.host_epoch !== this.hostEpoch) return;
      this.pick = null; this.renderPick();
      if (detail.status === "cancelled") {
        const notify = ["timeout", "model_command", "blurred"].includes(detail.reason);
        this.pickStatus(notify ? this.pickReasonText(detail.reason) : "", "error", 4000);
        return;
      }
      if (detail.status !== "picked") { this.pickStatus(this.pickReasonText(detail.reason), "error", 4000); return; }
      // Delivered only to the tab, conversation and draft the pick was started from.
      const ctx = this.readPickContext();
      if (pick.scope !== this.scope || pick.key !== this.key || pick.epoch !== this.epoch || !ctx || ctx.canSend === false || ctx.draftKey !== pick.draftKey || ctx.navigation !== pick.navigation) { this.pickStatus(""); return; }
      let result = null;
      try { result = this.pickHandler?.(detail.sample, { draftKey: pick.draftKey, navigation: pick.navigation, scope: pick.scope }) || null; } catch { result = null; }
      const text = (zh, en) => this.o.text(zh, en);
      if (result?.ok) this.pickStatus(text(`已加入输入框：元素 ${result.number} · ${result.label || ""}`, `Added to message: Element ${result.number} · ${result.label || ""}`).replace(/ · $/, ""), "success", 2500);
      else if (result?.duplicate) this.pickStatus(result.message || text(`元素 ${result.number} 已在输入框中`, `Element ${result.number} is already in the message`), "hint", 2500);
      else this.pickStatus(result?.message || this.pickReasonText(""), "error", 4000);
    }
    resetAudio() { this.audio = { muted: false, audible: false }; this.hostEpoch = ""; this.revision = 0; this.muteBusy = false; }
    // Late pushes/responses for this scope are dropped by host_epoch + revision.
    fresh(state) {
      if (typeof state.host_epoch !== "string" || !Number.isSafeInteger(state.revision)) return true;
      if (state.host_epoch === this.hostEpoch && state.revision < this.revision) return false;
      this.hostEpoch = state.host_epoch; this.revision = state.revision;
      return true;
    }
    changed(state) {
      if (!state || state.scope !== this.scope || !this.fresh(state)) return;
      if (typeof state.muted === "boolean") this.audio = { muted: state.muted, audible: !!state.audible };
      this.state = state;
      this.o.onState(state);
      this.renderMute();
      this.schedule();
    }
    sync() {
      const identity = this.o.context() || {}, key = JSON.stringify(identity);
      if (key === this.key && this.pending && !this.error) return this.pending;
      this.cancelPick();
      this.hide(); this.key = key; this.epoch++; this.scope = ""; this.state = null; this.presentation = ""; this.error = "";
      this.resetAudio(); this.renderMute();
      this.o.onState(null);
      const epoch = this.epoch;
      this.pending = (async () => {
        if (!identity.project_id) return null;
        try {
          const params = new URLSearchParams(Object.entries(identity).filter(([, value]) => typeof value === "string" && value));
          const response = await this.o.api(`/api/browser/context?${params}`), data = await response.json();
          if (epoch !== this.epoch) return null;
          if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
          if (!data.available) throw new Error(this.o.text("Chromium 浏览器宿主尚未连接。", "Chromium browser host is not connected."));
          if (!/^[a-f0-9]{32}$/.test(data.scope)) throw new Error("Invalid browser context");
          this.scope = data.scope;
          // Reading state never creates a hidden page; it restores the mute icon before any load.
          const state = await this.send({ op: "state", scope: this.scope });
          if (epoch !== this.epoch) return null;
          this.changed(state);
          return this.scope;
        } catch (error) { if (epoch === this.epoch) { this.error = error.message || String(error); this.renderMute(); } return null; }
      })();
      return this.pending;
    }
    async action(op, fields = {}) {
      const pending = this.sync(), epoch = this.epoch;
      await pending;
      if (epoch !== this.epoch) return null; // a navigation requested in A must never target B
      // sync() itself may have changed identity; only a scope from the current request is usable.
      const scope = this.scope, key = this.key;
      if (!scope) throw new Error(this.error || this.o.text("请先选择会话。", "Select a conversation first."));
      const state = await this.send({ ...fields, op, scope });
      if (this.scope === scope && this.key === key) this.changed(state);
      return state;
    }
    // Sets (never toggles host-side) this tab's mute; failure keeps the old icon and is not retried.
    async toggleMute() {
      if (!this.scope || this.muteBusy) return;
      const scope = this.scope, key = this.key, muted = !this.audio.muted, current = () => this.scope === scope && this.key === key;
      this.muteBusy = true; this.renderMute();
      try {
        const state = await this.send({ op: "set_muted", scope, muted, expected_revision: this.revision });
        if (current()) this.changed(state);
      } catch (error) {
        if (current()) {
          this.flash(`${this.o.text("静音切换失败：", "Couldn't change mute: ")}${error?.message || error}`);
          // Refresh the displayed state only; the write itself is never replayed.
          this.send({ op: "state", scope }).then(state => { if (current()) this.changed(state); }).catch(() => {});
        }
      } finally { if (current()) { this.muteBusy = false; this.renderMute(); } }
    }
    flash(message) {
      const status = this.muteStatus;
      if (!status) return;
      clearTimeout(this.flashTimer);
      status.textContent = message; status.hidden = false;
      this.flashTimer = setTimeout(() => { status.hidden = true; status.textContent = ""; }, 4000);
    }
    renderMute() {
      this.renderPick();
      const button = this.muteButton, text = (zh, en) => this.o.text(zh, en);
      const ready = !!this.scope, { muted, audible } = this.audio;
      if (button) {
        button.hidden = !ready && !this.error;
        button.disabled = !ready || this.muteBusy;
        button.setAttribute("aria-pressed", String(ready && muted));
        button.setAttribute("aria-busy", String(!!this.muteBusy));
        const state = ready && muted ? "muted" : ready && audible ? "audible" : "idle";
        const label = !ready ? (this.error || text("Chromium 浏览器宿主尚未连接。", "Chromium browser host is not connected."))
          : muted ? text("已静音此标签页（点击取消静音）", "This tab is muted (click to unmute)")
          : audible ? text("此标签页正在播放声音，点击静音", "This tab is playing audio; click to mute") : text("静音此标签页", "Mute this tab");
        button.title = label; button.setAttribute("aria-label", label);
        if (button.dataset && button.dataset.state !== state) { button.dataset.state = state; this.icon(button, state); }
      }
      // While the Browser tab is in the background, mark the source of sound.
      const playing = ready && audible && !muted && !this.o.visible();
      if (this.tab?.classList) {
        this.tab.classList.toggle("is-audible", playing);
        if (playing) this.tab.setAttribute("aria-description", text("浏览器标签页正在播放声音", "Browser tab is playing audio"));
        else this.tab.removeAttribute?.("aria-description");
      }
    }
    icon(button, state) {
      const paths = Array.isArray(state) ? state : SPEAKER[state];
      if (typeof document.createElementNS !== "function") { button.textContent = Array.isArray(state) ? "⌖" : state === "muted" ? "🔇" : "🔊"; return; }
      const svg = document.createElementNS(SVG, "svg");
      for (const [key, value] of Object.entries({ viewBox: "0 0 24 24", width: "14", height: "14", fill: "none", stroke: "currentColor", "stroke-width": "1.8", "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true" })) svg.setAttribute(key, value);
      for (const d of paths) { const p = document.createElementNS(SVG, "path"); p.setAttribute("d", d); svg.appendChild(p); }
      button.replaceChildren(svg);
    }
    hide() {
      this.cancelPick();
      if (this.scope) this.send({ op: "present", scope: this.scope, visible: false }).catch(() => {});
      this.presentation = "";
    }
    schedule() { if (this.frame) return; this.frame = requestAnimationFrame(() => { this.frame = null; this.present(); }); }
    // Closing the panel while Browser is shown gives the keyboard back to the
    // composer; switching to another workbench tab does not.
    trackPanel() {
      const shown = !!this.o.visible(), closed = this.panelShown && !shown;
      this.panelShown = shown;
      if (!closed) return;
      const byId = id => document.getElementById?.(id) || null, drawer = byId("files-drawer");
      if (drawer && !drawer.classList.contains("open")) this.focusComposer(byId("chat-input-text"), drawer);
    }
    focusComposer(input, drawer) {
      if (!input || input.disabled || input.readOnly || !input.getClientRects().length) return;
      if ([...document.querySelectorAll(`${OVERLAYS}, dialog[open]`)].some(el => el.getClientRects().length > 0)) return;
      // The user already went on typing somewhere else.
      const active = document.activeElement;
      if (active && !drawer.contains(active) && active.matches?.("input, textarea, select, [contenteditable='true']")) return;
      input.focus({ preventScroll: true });
    }
    present() {
      this.renderMute();
      this.trackPanel();
      if (!this.scope) return;
      const slot = this.o.slot(), rect = slot?.getBoundingClientRect();
      const overlay = [...document.querySelectorAll(OVERLAYS)].some(el => el.getClientRects().length > 0);
      const visible = !!slot && !slot.hidden && this.o.visible() && !overlay && !!rect && rect.width > 0 && rect.height > 0;
      // Switching tab, closing the workbench or opening any overlay ends picking.
      if (this.pick && (!visible || this.pick.scope !== this.scope)) this.cancelPick();
      const bounds = visible ? { x: rect.x, y: rect.y, width: rect.width, height: rect.height } : undefined;
      const message = { op: "present", scope: this.scope, visible, ...(bounds ? { rect: bounds } : {}) }, stamp = JSON.stringify(message);
      if (this.presentation === stamp) return;
      this.presentation = stamp;
      this.send(message).catch(() => { if (this.presentation === stamp) this.presentation = ""; });
    }
  }
  NativeBrowser.OVERLAYS = OVERLAYS;
  window.BotsTeamNativeBrowser = NativeBrowser;
})();
