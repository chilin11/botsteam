// Narrow Electron UI bridge. Browser guests never receive this bridge or app cookies.
(function () {
  "use strict";
  class NativeBrowser {
    static supported() { return !!window.webkit?.messageHandlers?.browserPanel?.postMessage; }
    constructor(options) { this.o = options; this.scope = ""; this.key = ""; this.epoch = 0; this.state = null; this.presentation = ""; }
    send(value) { return Promise.resolve(window.webkit.messageHandlers.browserPanel.postMessage(value)); }
    init() {
      window.addEventListener("botsteam-browser-state", event => { if (event.detail?.scope === this.scope) this.changed(event.detail); });
      window.addEventListener("resize", () => this.schedule());
      window.addEventListener("pagehide", () => this.hide());
      const slot = this.o.slot();
      if (window.ResizeObserver && slot) { this.resize = new ResizeObserver(() => this.schedule()); this.resize.observe(slot); }
      if (window.MutationObserver) {
        this.mutations = new MutationObserver(() => this.schedule());
        this.mutations.observe(document.body, { attributes: true, subtree: true, childList: true, attributeFilter: ["class", "hidden", "style", "open"] });
      }
    }
    changed(state) {
      if (!state || state.scope !== this.scope) return;
      this.state = state;
      this.o.onState(state);
      this.schedule();
    }
    sync() {
      const identity = this.o.context() || {}, key = JSON.stringify(identity);
      if (key === this.key && this.pending && !this.error) return this.pending;
      this.hide(); this.key = key; this.epoch++; this.scope = ""; this.state = null; this.presentation = ""; this.error = "";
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
          const state = await this.send({ op: "state", scope: this.scope });
          if (epoch !== this.epoch) return null;
          this.changed(state);
          return this.scope;
        } catch (error) { if (epoch === this.epoch) this.error = error.message || String(error); return null; }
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
    hide() {
      if (this.scope) this.send({ op: "present", scope: this.scope, visible: false }).catch(() => {});
      this.presentation = "";
    }
    schedule() { if (this.frame) return; this.frame = requestAnimationFrame(() => { this.frame = null; this.present(); }); }
    present() {
      if (!this.scope) return;
      const slot = this.o.slot(), rect = slot?.getBoundingClientRect();
      const overlay = [...document.querySelectorAll("#question-dialog[open], .grok-modal-overlay.active, #composer-popover:not([hidden]), [role='menu']:not([hidden]), [role='listbox']:not([hidden])")].some(el => el.getClientRects().length > 0);
      const visible = !!slot && !slot.hidden && this.o.visible() && !overlay && !!rect && rect.width > 0 && rect.height > 0;
      const bounds = visible ? { x: rect.x, y: rect.y, width: rect.width, height: rect.height } : undefined;
      const message = { op: "present", scope: this.scope, visible, ...(bounds ? { rect: bounds } : {}) }, stamp = JSON.stringify(message);
      if (this.presentation === stamp) return;
      this.presentation = stamp;
      this.send(message).catch(() => { if (this.presentation === stamp) this.presentation = ""; });
    }
  }
  window.BotsTeamNativeBrowser = NativeBrowser;
})();
