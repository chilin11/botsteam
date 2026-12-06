// Presentation only: app.js owns the current mode and all task dispatch.
(function () {
  "use strict";
  class SendModeMenu {
    constructor(wrap, changed) {
      this.wrap = wrap;
      this.toggle = wrap.querySelector("#send-mode");
      this.menu = wrap.querySelector("#send-mode-menu");
      this.items = [...this.menu.querySelectorAll("[data-send-mode]")];
      this.toggle.addEventListener("click", () => this.menu.hidden ? this.open() : this.close(true));
      this.toggle.addEventListener("keydown", e => {
        if (!["ArrowDown", "ArrowUp"].includes(e.key)) return;
        e.preventDefault(); this.open(e.key === "ArrowUp" ? -1 : 0);
      });
      for (const item of this.items) {
        item.tabIndex = -1;
        item.addEventListener("click", () => {
          if (this.menu.hidden || this.wrap.hidden || this.toggle.disabled || item.disabled) return;
          this.toggle.value = item.dataset.sendMode; this.close(); changed();
        });
      }
      this.menu.addEventListener("keydown", e => {
        const items = this.enabled(), index = items.indexOf(document.activeElement);
        if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); this.close(true); return; }
        if (!items.length) return;
        const delta = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0;
        if (!delta && !["Home", "End"].includes(e.key)) return;
        e.preventDefault();
        items[delta ? (index + delta + items.length) % items.length : e.key === "Home" ? 0 : items.length - 1].focus();
      });
      for (const event of ["pointerdown", "focusin"]) document.addEventListener(event, e => {
        if (!this.menu.hidden && !this.wrap.contains(e.target)) this.close();
      });
    }
    enabled() { return this.items.filter(item => !item.disabled); }
    open(index) {
      if (this.wrap.hidden || this.toggle.disabled) return;
      const items = this.enabled(); if (!items.length) return;
      this.menu.hidden = false; this.toggle.setAttribute("aria-expanded", "true");
      (index === undefined ? items.find(item => item.dataset.sendMode === this.toggle.value) || items[0] : items.at(index))?.focus();
    }
    close(focus = false) {
      this.menu.hidden = true; this.toggle.setAttribute("aria-expanded", "false");
      if (focus) this.toggle.focus();
    }
    sync(scope, steerDisabled) {
      if (this.scope !== scope || this.wrap.hidden || this.toggle.disabled) {
        const lostFocus = !this.menu.hidden && this.menu.contains(document.activeElement);
        this.close();
        if (lostFocus && !this.wrap.hidden && !this.toggle.disabled) this.toggle.focus();
      }
      this.scope = scope;
      for (const item of this.items) {
        const mode = item.dataset.sendMode;
        item.disabled = mode === "steer" && steerDisabled;
        item.setAttribute("aria-checked", String(mode === this.toggle.value));
      }
    }
  }
  window.BotsTeamSendModeMenu = SendModeMenu;
})();
