// Small persistent workbench layout; no runtime or model state is stored here.
(function () {
  "use strict";
  const key = "botsteam_workbench_layout";
  const tabs = ["preview", "files", "tools", "member"];
  class Layout {
    constructor() {
      let saved;
      try { saved = JSON.parse(localStorage.getItem(key) || "null"); } catch { /* use defaults */ }
      this.opened = saved?.open === true;
      this.tab = tabs.includes(saved?.tab) ? saved.tab : "preview";
      this.preferred = Number.isFinite(saved?.width) && saved.width >= 280 && saved.width <= 1000 ? saved.width : null;
    }
    init() {
      this.drawer = document.getElementById("files-drawer");
      this.handle = document.getElementById("workbench-resizer");
      const handle = this.handle;
      handle.addEventListener("pointerdown", event => {
        if (event.button !== 0 || this.drag) return;
        event.preventDefault();
        handle.focus({ preventScroll: true });
        this.drag = { id: event.pointerId, x: event.clientX, width: this.drawer.getBoundingClientRect().width, previous: this.preferred };
        handle.setPointerCapture(event.pointerId);
        document.documentElement.classList.add("is-resizing-workbench");
      });
      handle.addEventListener("pointermove", event => {
        if (this.drag?.id !== event.pointerId) return;
        this.pointerX = event.clientX;
        if (this.frame) return;
        this.frame = requestAnimationFrame(() => { this.frame = null; if (this.drag) this.resize(this.drag.width + this.drag.x - this.pointerX); });
      });
      const finish = (event, cancel) => {
        if (this.drag?.id !== event.pointerId) return;
        if (this.frame) { cancelAnimationFrame(this.frame); this.frame = null; }
        if (cancel) this.preferred = this.drag.previous;
        else this.resize(this.drag.width + this.drag.x - event.clientX);
        this.drag = null;
        if (handle.hasPointerCapture(event.pointerId)) handle.releasePointerCapture(event.pointerId);
        document.documentElement.classList.remove("is-resizing-workbench");
        this.apply(); this.save();
      };
      handle.addEventListener("pointerup", event => finish(event, false));
      handle.addEventListener("pointercancel", event => finish(event, true));
      handle.addEventListener("lostpointercapture", event => finish(event, true));
      handle.addEventListener("dblclick", () => { this.preferred = null; this.apply(); this.save(); });
      handle.addEventListener("keydown", event => {
        if (event.key === "Escape" && this.drag) { event.preventDefault(); event.stopPropagation(); finish({ pointerId: this.drag.id }, true); return; }
        if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
        event.preventDefault();
        const { min, max } = this.bounds(), width = this.drawer.getBoundingClientRect().width;
        this.resize(event.key === "Home" ? min : event.key === "End" ? max : width + (event.key === "ArrowLeft" ? 24 : -24));
        this.save();
      });
      if (typeof ResizeObserver !== "undefined") new ResizeObserver(() => this.apply()).observe(document.querySelector(".app-viewport"));
      if (typeof ResizeObserver !== "undefined") new ResizeObserver(() => this.apply()).observe(document.getElementById("app-sidebar"));
      if (typeof ResizeObserver !== "undefined") new ResizeObserver(() => this.apply()).observe(document.getElementById("team-rail"));
      window.addEventListener("resize", () => this.apply());
      this.apply();
    }
    bounds() {
      const total = document.querySelector(".app-viewport").getBoundingClientRect().width;
      const sidebar = document.getElementById("app-sidebar").getBoundingClientRect().width;
      const rail = document.getElementById("team-rail");
      const railWidth = rail.hidden ? 0 : window.innerWidth >= 1600 && rail.dataset.collapsed !== "true" ? 236 : 52;
      return { min: 280, max: Math.max(280, Math.min(1000, total - sidebar - railWidth - 320)) };
    }
    resize(width) { const { min, max } = this.bounds(); this.preferred = Math.round(Math.max(min, Math.min(max, width))); this.apply(); }
    apply() {
      if (!this.drawer) return;
      const { min, max } = this.bounds();
      const width = Math.round(Math.max(min, Math.min(max, this.preferred ?? window.innerWidth * 0.36)));
      this.drawer.style.setProperty("--workbench-width", `${width}px`);
      this.handle.setAttribute("aria-valuemin", String(min)); this.handle.setAttribute("aria-valuemax", String(max)); this.handle.setAttribute("aria-valuenow", String(width));
    }
    setOpen(open, persist = true) {
      if (persist) this.opened = !!open;
      this.drawer.classList.toggle("open", !!open);
      document.getElementById("btn-context-files").setAttribute("aria-expanded", String(!!open));
      if (open) this.apply();
      if (persist) this.save();
    }
    selectTab(tab) { if (tabs.includes(tab)) { this.tab = tab; this.save(); } }
    save() { try { localStorage.setItem(key, JSON.stringify({ open: this.opened, tab: this.tab, width: this.preferred })); } catch { /* preferences must not block work */ } }
  }
  window.BotsTeamLayout = Layout;
})();
