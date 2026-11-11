// Small persistent workbench layout; no runtime or model state is stored here.
(function () {
  "use strict";
  const key = "botsteam_workbench_layout";
  const sidebarKey = "botsteam_sidebar_width";
  const tabs = ["preview", "files", "member"];
  class Layout {
    constructor() {
      let saved;
      try { saved = JSON.parse(localStorage.getItem(key) || "null"); } catch { /* use defaults */ }
      this.opened = saved?.open === true;
      this.tab = tabs.includes(saved?.tab) ? saved.tab : "preview";
      this.preferred = Number.isFinite(saved?.width) && saved.width >= 280 && saved.width <= 1000 ? saved.width : null;
      let savedSidebar;
      try { savedSidebar = Number(localStorage.getItem(sidebarKey)); } catch { /* use defaults */ }
      this.sidebarWidth = Number.isFinite(savedSidebar) && savedSidebar >= 180 && savedSidebar <= 460 ? savedSidebar : null;
    }
    init() {
      this.initWorkbenchResizer();
      this.initSidebarResizer();
      this.backdrop = document.getElementById("workbench-backdrop");
      this.backdrop?.addEventListener("click", () => this.setOpen(false));
      document.addEventListener("keydown", event => {
        if (!this.overlay || document.querySelector?.("dialog[open],.grok-modal-overlay.active")) return;
        if (event.key === "Escape") { event.preventDefault(); event.stopImmediatePropagation(); this.setOpen(false); }
        if (event.key !== "Tab") return;
        const items = Array.from(this.drawer.querySelectorAll('button:not(:disabled),a[href],input:not(:disabled),textarea:not(:disabled),select:not(:disabled),[tabindex="0"]')).filter(item => item.getClientRects().length && !item.closest("[hidden]"));
        const first = items[0], last = items.at(-1), focus = document.activeElement;
        if (!first) { event.preventDefault(); return; }
        if (event.shiftKey && (focus === first || !items.includes(focus))) { event.preventDefault(); last.focus({preventScroll:true}); }
        else if (!event.shiftKey && (focus === last || !items.includes(focus))) { event.preventDefault(); first.focus({preventScroll:true}); }
      });
      if (typeof ResizeObserver !== "undefined") {
        const vp = document.querySelector(".app-viewport"); if (vp) new ResizeObserver(() => { this.apply(); this.applySidebar(); }).observe(vp);
        const sb = document.getElementById("app-sidebar"); if (sb) new ResizeObserver(() => this.apply()).observe(sb);
      }
      window.addEventListener("resize", () => { this.apply(); this.applySidebar(); });
      this.apply();
      this.applySidebar();
    }
    initWorkbenchResizer() {
      this.drawer = document.getElementById("files-drawer");
      this.handle = document.getElementById("workbench-resizer");
      const handle = this.handle;
      if (!handle || !this.drawer) return;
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
    }
    sidebarBounds() {
      const total = document.querySelector(".app-viewport")?.getBoundingClientRect().width || window.innerWidth;
      return { min: 180, max: Math.min(460, Math.round(total * 0.4)) };
    }
    resizeSidebar(width) {
      const { min, max } = this.sidebarBounds();
      this.sidebarWidth = Math.round(Math.max(min, Math.min(max, width)));
      this.applySidebar();
    }
    applySidebar() {
      const handle = document.getElementById("sidebar-resizer");
      const { min, max } = this.sidebarBounds();
      const style = document.documentElement?.style;
      // Only an explicit preference overrides the stylesheet's responsive default.
      if (this.sidebarWidth === null) style?.removeProperty?.("--sidebar-user-width");
      else style?.setProperty("--sidebar-user-width", `${Math.round(Math.max(min, Math.min(max, this.sidebarWidth)))}px`);
      const width = Math.round(document.getElementById("app-sidebar")?.getBoundingClientRect().width || this.sidebarWidth || 252);
      if (handle) {
        handle.setAttribute("aria-valuemin", String(min));
        handle.setAttribute("aria-valuemax", String(max));
        handle.setAttribute("aria-valuenow", String(width));
      }
    }
    saveSidebar() {
      try {
        if (this.sidebarWidth) localStorage.setItem(sidebarKey, String(this.sidebarWidth));
        else localStorage.removeItem(sidebarKey);
      } catch {}
    }
    initSidebarResizer() {
      const handle = document.getElementById("sidebar-resizer");
      const sidebar = document.getElementById("app-sidebar");
      if (!handle || !sidebar) return;
      handle.addEventListener("pointerdown", event => {
        if (event.button !== 0 || this.sidebarDrag) return;
        event.preventDefault();
        handle.focus({ preventScroll: true });
        this.sidebarDrag = { id: event.pointerId, x: event.clientX, width: sidebar.getBoundingClientRect().width, previous: this.sidebarWidth };
        handle.setPointerCapture(event.pointerId);
        document.documentElement.classList.add("is-resizing-sidebar");
      });
      handle.addEventListener("pointermove", event => {
        if (this.sidebarDrag?.id !== event.pointerId) return;
        this.sidebarPointerX = event.clientX;
        if (this.sidebarFrame) return;
        this.sidebarFrame = requestAnimationFrame(() => {
          this.sidebarFrame = null;
          if (this.sidebarDrag) this.resizeSidebar(this.sidebarDrag.width + (this.sidebarPointerX - this.sidebarDrag.x));
        });
      });
      const finish = (event, cancel) => {
        if (this.sidebarDrag?.id !== event.pointerId) return;
        if (this.sidebarFrame) { cancelAnimationFrame(this.sidebarFrame); this.sidebarFrame = null; }
        if (cancel) this.sidebarWidth = this.sidebarDrag.previous;
        else this.resizeSidebar(this.sidebarDrag.width + (event.clientX - this.sidebarDrag.x));
        this.sidebarDrag = null;
        if (handle.hasPointerCapture(event.pointerId)) handle.releasePointerCapture(event.pointerId);
        document.documentElement.classList.remove("is-resizing-sidebar");
        this.applySidebar();
        this.saveSidebar();
      };
      handle.addEventListener("pointerup", event => finish(event, false));
      handle.addEventListener("pointercancel", event => finish(event, true));
      handle.addEventListener("lostpointercapture", event => finish(event, true));
      handle.addEventListener("dblclick", () => {
        this.sidebarWidth = null;
        this.applySidebar();
        this.saveSidebar();
      });
      handle.addEventListener("keydown", event => {
        if (event.key === "Escape" && this.sidebarDrag) { event.preventDefault(); event.stopPropagation(); finish({ pointerId: this.sidebarDrag.id }, true); return; }
        if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
        event.preventDefault();
        const { min, max } = this.sidebarBounds(), current = this.sidebarWidth ?? sidebar.getBoundingClientRect().width;
        this.resizeSidebar(event.key === "Home" ? min : event.key === "End" ? max : current + (event.key === "ArrowRight" ? 16 : -16));
        this.saveSidebar();
      });
      this.applySidebar();
    }
    bounds() {
      const total = document.querySelector(".app-viewport")?.getBoundingClientRect().width || window.innerWidth;
      const sidebar = document.getElementById("app-sidebar")?.getBoundingClientRect().width || 252;
      return { min: 280, max: Math.max(280, Math.min(1000, total - sidebar - 320)) };
    }
    resize(width) { const { min, max } = this.bounds(); this.preferred = Math.round(Math.max(min, Math.min(max, width))); this.apply(); }
    apply() {
      if (!this.drawer) return;
      const { min, max } = this.bounds();
      const width = Math.round(Math.max(min, Math.min(max, this.preferred ?? window.innerWidth * 0.36)));
      this.drawer.style.setProperty("--workbench-width", `${width}px`);
      if (this.handle) {
        this.handle.setAttribute("aria-valuemin", String(min)); this.handle.setAttribute("aria-valuemax", String(max)); this.handle.setAttribute("aria-valuenow", String(width));
      }
      this.syncOverlay();
    }
    syncOverlay() {
      const overlay = window.innerWidth <= 1100 && this.drawer.classList.contains("open");
      this.drawer.inert = !this.drawer.classList.contains("open");
      if (this.backdrop) this.backdrop.hidden = !overlay;
      if (overlay === !!this.overlay) return;
      this.overlay = overlay;
      if (overlay) {
        this.drawer.setAttribute("role", "dialog"); this.drawer.setAttribute("aria-modal", "true");
        this.inertBefore = new Map();
        for (const part of document.querySelectorAll(".chat-workspace,#app-sidebar,#btn-sidebar-backdrop")) { this.inertBefore.set(part, part.inert); part.inert = true; }
        if (!this.drawer.contains(document.activeElement)) { this.returnFocus = document.activeElement; document.getElementById("btn-close-files")?.focus?.({preventScroll:true}); }
      } else {
        this.drawer.removeAttribute("role"); this.drawer.removeAttribute("aria-modal");
        for (const [part, inert] of this.inertBefore || []) part.inert = inert;
        this.inertBefore = null;
        if (!this.drawer.classList.contains("open")) this.returnFocus?.focus?.({preventScroll:true});
      }
    }
    setOpen(open, persist = true) {
      if (persist) this.opened = !!open;
      this.drawer.classList.toggle("open", !!open);
      this.syncOverlay();
      document.getElementById("btn-context-files")?.setAttribute("aria-expanded", String(!!open));
      if (open) this.apply();
      if (persist) this.save();
    }
    selectTab(tab) { if (tabs.includes(tab)) { this.tab = tab; this.save(); } }
    save() { try { localStorage.setItem(key, JSON.stringify({ open: this.opened, tab: this.tab, width: this.preferred })); } catch { /* preferences must not block work */ } }
  }
  window.BotsTeamLayout = Layout;
})();
