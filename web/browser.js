// Narrow Electron UI bridge. Browser guests never receive this bridge or app cookies.
(function () {
  "use strict";
  // Native views paint above the DOM; any of these open overlays hides the guest.
  const OVERLAYS = "#question-dialog[open], .grok-modal-overlay.active, #composer-popover:not([hidden]), [role='menu']:not([hidden]), [role='listbox']:not([hidden]), dialog.image-lightbox[open]";
  const SVG = "http://www.w3.org/2000/svg";
  const SPEAKER = { idle: ["M4 9h4l5-4v14l-5-4H4z"], audible: ["M4 9h4l5-4v14l-5-4H4z", "M16 9a4 4 0 0 1 0 6", "M18.5 6.5a8 8 0 0 1 0 11"], muted: ["M4 9h4l5-4v14l-5-4H4z", "m16 9 6 6", "m22 9-6 6"] };
  class NativeBrowser {
    static supported() { return !!window.webkit?.messageHandlers?.browserPanel?.postMessage; }
    constructor(options) { this.o = options; this.scope = ""; this.key = ""; this.epoch = 0; this.state = null; this.presentation = ""; this.resetAudio(); }
    send(value) { return Promise.resolve(window.webkit.messageHandlers.browserPanel.postMessage(value)); }
    init() {
      window.addEventListener("botsteam-browser-state", event => { if (event.detail?.scope === this.scope) this.changed(event.detail); });
      window.addEventListener("resize", () => this.schedule());
      window.addEventListener("pagehide", () => this.hide());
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
      this.renderMute();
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
      if (typeof document.createElementNS !== "function") { button.textContent = state === "muted" ? "🔇" : "🔊"; return; }
      const svg = document.createElementNS(SVG, "svg");
      for (const [key, value] of Object.entries({ viewBox: "0 0 24 24", width: "14", height: "14", fill: "none", stroke: "currentColor", "stroke-width": "1.8", "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true" })) svg.setAttribute(key, value);
      for (const d of SPEAKER[state]) { const p = document.createElementNS(SVG, "path"); p.setAttribute("d", d); svg.appendChild(p); }
      button.replaceChildren(svg);
    }
    hide() {
      if (this.scope) this.send({ op: "present", scope: this.scope, visible: false }).catch(() => {});
      this.presentation = "";
    }
    schedule() { if (this.frame) return; this.frame = requestAnimationFrame(() => { this.frame = null; this.present(); }); }
    present() {
      this.renderMute();
      if (!this.scope) return;
      const slot = this.o.slot(), rect = slot?.getBoundingClientRect();
      const overlay = [...document.querySelectorAll(OVERLAYS)].some(el => el.getClientRects().length > 0);
      const visible = !!slot && !slot.hidden && this.o.visible() && !overlay && !!rect && rect.width > 0 && rect.height > 0;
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
