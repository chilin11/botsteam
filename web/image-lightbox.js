/* Unified conversation image viewer: attachments and generated images share one
   native <dialog>. One message is one group; only same-origin durable /api/ URLs
   are shown. browser.js hides the native Chromium view while it is open. */
(function () {
  "use strict";
  const MIN = 0.1, MAX = 8, STEP = 1.25;
  const clamp = (value, low, high) => Math.min(high, Math.max(low, value));
  // "Fit" never enlarges a small image beyond 100%.
  const fitScale = (nw, nh, sw, sh) => nw > 0 && nh > 0 && sw > 0 && sh > 0 ? clamp(Math.min(1, sw / nw, sh / nh), MIN, MAX) : 1;
  // Zoom about point (px, py), measured from the stage centre, keeping it fixed.
  const zoomAt = (view, next, px = 0, py = 0) => {
    const scale = clamp(next, MIN, MAX), ratio = scale / view.scale;
    return { scale, x: px - (px - view.x) * ratio, y: py - (py - view.y) * ratio };
  };
  const safeURL = value => typeof value === "string" && /^\/api\/[^\s]*$/.test(value) && !value.startsWith("//");
  const node = (tag, cls, text) => { const el = document.createElement(tag); if (cls) el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  const button = (cls, text, label) => { const el = node("button", cls, text); el.type = "button"; if (label) { el.title = label; el.setAttribute("aria-label", label); } return el; };
  let current = null;

  class Lightbox {
    constructor({ items, index, opener, english }) {
      this.items = items; this.index = clamp(index | 0, 0, items.length - 1); this.opener = opener; this.english = !!english;
      this.view = { scale: 1, x: 0, y: 0 }; this.fit = 1; this.state = "loading"; this.loadToken = 0; this.pointers = new Map();
      this.build();
    }
    text(zh, en) { return this.english ? en : zh; }
    build() {
      const t = (zh, en) => this.text(zh, en);
      const dialog = this.dialog = node("dialog", "image-lightbox");
      dialog.setAttribute("aria-label", t("图片查看器", "Image viewer"));
      const bar = node("header", "image-lightbox-bar"), heading = node("div", "image-lightbox-title");
      this.title = node("strong", ""); this.count = node("span", "image-lightbox-count"); heading.append(this.title, this.count);
      const tools = node("div", "image-lightbox-tools");
      this.zoomOut = button("icon-btn", "−", t("缩小", "Zoom out"));
      this.zoomLevel = button("text-btn image-lightbox-zoom", "100%", t("适应窗口", "Fit to window"));
      this.zoomIn = button("icon-btn", "+", t("放大", "Zoom in"));
      this.copyButton = button("text-btn", t("复制", "Copy"), t("复制图片", "Copy image"));
      this.download = node("a", "text-btn", t("下载", "Download"));
      this.closeButton = button("icon-btn", "×", t("关闭", "Close"));
      tools.append(this.zoomOut, this.zoomLevel, this.zoomIn, this.copyButton, this.download, this.closeButton);
      bar.append(heading, tools);
      const stage = this.stage = node("div", "image-lightbox-stage");
      this.image = node("img", "image-lightbox-image"); this.image.draggable = false; this.image.decoding = "async";
      const message = this.message = node("div", "image-lightbox-message"); message.setAttribute("role", "status");
      this.messageText = node("span", ""); this.retry = button("text-btn", t("重试", "Retry"));
      this.downloadOriginal = node("a", "text-btn", t("下载原文件", "Download original"));
      message.append(this.messageText, this.retry, this.downloadOriginal);
      stage.append(this.image, message);
      this.prev = button("image-lightbox-nav image-lightbox-prev", "‹", t("上一张", "Previous image"));
      this.next = button("image-lightbox-nav image-lightbox-next", "›", t("下一张", "Next image"));
      this.toast = node("div", "image-lightbox-toast"); this.toast.setAttribute("role", "status"); this.toast.hidden = true;
      dialog.append(bar, stage, this.prev, this.next, this.toast);
      this.wire();
    }
    wire() {
      this.closeButton.addEventListener("click", () => this.close());
      this.zoomIn.addEventListener("click", () => this.zoomBy(STEP));
      this.zoomOut.addEventListener("click", () => this.zoomBy(1 / STEP));
      this.zoomLevel.addEventListener("click", () => this.fitView());
      this.copyButton.addEventListener("click", () => this.copy());
      this.retry.addEventListener("click", () => this.load());
      this.prev.addEventListener("click", () => this.step(-1));
      this.next.addEventListener("click", () => this.step(1));
      this.image.addEventListener("load", () => this.loaded());
      this.image.addEventListener("error", () => this.failed());
      this.dialog.addEventListener("cancel", event => { event.preventDefault(); this.close(); });
      this.dialog.addEventListener("close", () => this.closed());
      this.dialog.addEventListener("keydown", event => this.key(event));
      this.stage.addEventListener("wheel", event => {
        if (this.state !== "ready") return;
        event.preventDefault();
        const p = this.point(event);
        this.apply(zoomAt(this.view, this.view.scale * Math.exp(-(event.deltaY || 0) * (event.ctrlKey ? 0.01 : 0.0015)), p.x, p.y));
      }, { passive: false });
      this.stage.addEventListener("dblclick", event => {
        if (this.state !== "ready") return;
        const p = this.point(event), atFit = Math.abs(this.view.scale - this.fit) < 0.001;
        if (atFit && this.fit !== 1) this.apply(zoomAt(this.view, 1, p.x, p.y)); else this.fitView();
      });
      this.stage.addEventListener("pointerdown", event => this.pointerDown(event));
      this.stage.addEventListener("pointermove", event => this.pointerMove(event));
      for (const name of ["pointerup", "pointercancel"]) this.stage.addEventListener(name, event => this.pointerUp(event));
    }
    point(event) {
      const rect = this.stage.getBoundingClientRect?.() || { left: 0, top: 0, width: 0, height: 0 };
      return { x: (event.clientX ?? 0) - rect.left - rect.width / 2, y: (event.clientY ?? 0) - rect.top - rect.height / 2 };
    }
    pointerDown(event) {
      if (this.state !== "ready") return;
      this.pointers.set(event.pointerId, { x: event.clientX, y: event.clientY, startX: event.clientX, startY: event.clientY });
      this.stage.setPointerCapture?.(event.pointerId);
      if (this.pointers.size === 2) { const [a, b] = [...this.pointers.values()]; this.pinch = { distance: Math.hypot(a.x - b.x, a.y - b.y) || 1, scale: this.view.scale }; }
    }
    pointerMove(event) {
      const pointer = this.pointers.get(event.pointerId);
      if (!pointer) return;
      const dx = event.clientX - pointer.x, dy = event.clientY - pointer.y;
      pointer.x = event.clientX; pointer.y = event.clientY;
      if (this.pointers.size === 2 && this.pinch) {
        const [a, b] = [...this.pointers.values()], mid = this.point({ clientX: (a.x + b.x) / 2, clientY: (a.y + b.y) / 2 });
        this.apply(zoomAt(this.view, this.pinch.scale * (Math.hypot(a.x - b.x, a.y - b.y) / this.pinch.distance), mid.x, mid.y));
      } else if (this.pointers.size === 1 && this.view.scale > this.fit + 0.001) {
        this.apply({ ...this.view, x: this.view.x + dx, y: this.view.y + dy });
      }
    }
    pointerUp(event) {
      const pointer = this.pointers.get(event.pointerId);
      this.pointers.delete(event.pointerId);
      if (this.pointers.size < 2) this.pinch = null;
      // At "fit", a horizontal touch swipe switches images within the message.
      if (pointer && event.type === "pointerup" && event.pointerType === "touch" && !this.pointers.size && Math.abs(this.view.scale - this.fit) < 0.001) {
        const dx = event.clientX - pointer.startX, dy = event.clientY - pointer.startY;
        if (Math.abs(dx) > 50 && Math.abs(dy) < 40) this.step(dx < 0 ? 1 : -1);
      }
    }
    key(event) {
      if (event.isComposing) return;
      const handled = () => { event.preventDefault(); event.stopPropagation(); };
      if (event.key === "Escape") { handled(); this.close(); }
      else if (event.key === "ArrowLeft") { handled(); this.step(-1); }
      else if (event.key === "ArrowRight") { handled(); this.step(1); }
      else if (event.key === "+" || event.key === "=") { handled(); this.zoomBy(STEP); }
      else if (event.key === "-" || event.key === "_") { handled(); this.zoomBy(1 / STEP); }
      else if (event.key === "0") { handled(); this.fitView(); }
      else if (event.key === "Tab") {
        // Keep focus inside the viewer.
        const focusable = [this.zoomOut, this.zoomLevel, this.zoomIn, this.copyButton, this.download, this.closeButton, this.retry, this.downloadOriginal, this.prev, this.next]
          .filter(el => !el.hidden && !el.disabled && !(el.tagName === "A" && !el.getAttribute?.("href")) && !(el.parentNode?.hidden));
        if (!focusable.length) { handled(); return; }
        const at = focusable.indexOf(document.activeElement), next = event.shiftKey ? (at <= 0 ? focusable.length - 1 : at - 1) : (at < 0 || at === focusable.length - 1 ? 0 : at + 1);
        handled(); focusable[next].focus();
      }
    }
    get item() { return this.items[this.index]; }
    render() {
      const item = this.item, many = this.items.length > 1;
      this.title.textContent = item.title || item.name;
      this.count.textContent = many ? `${this.index + 1} / ${this.items.length}` : ""; this.count.hidden = !many;
      this.prev.hidden = this.next.hidden = !many;
      this.prev.disabled = this.index === 0; this.next.disabled = this.index === this.items.length - 1;
      const ready = this.state === "ready", gone = this.state === "unavailable";
      this.copyButton.disabled = !ready;
      for (const el of [this.zoomIn, this.zoomOut, this.zoomLevel]) el.disabled = !ready;
      for (const link of [this.download, this.downloadOriginal]) {
        if (gone) { link.removeAttribute?.("href"); link.setAttribute("aria-disabled", "true"); }
        else { link.href = item.downloadURL; link.download = item.downloadName || item.name; link.setAttribute("aria-disabled", "false"); }
      }
      this.message.hidden = ready;
      this.messageText.textContent = this.state === "loading" ? this.text("正在加载图片…", "Loading image…")
        : this.state === "error" ? this.text("图片加载失败", "Image failed to load") : gone ? this.text("图片已不可用", "Image is no longer available") : "";
      this.retry.hidden = this.state !== "error"; this.downloadOriginal.hidden = this.state !== "error";
      this.image.hidden = !ready;
      this.image.alt = item.name;
      this.dialog.dataset.state = this.state;
    }
    load() {
      const token = ++this.loadToken;
      this.state = "loading"; this.pointers.clear(); this.pinch = null;
      this.view = { scale: 1, x: 0, y: 0 };
      this.render();
      // Setting src (even to the same URL after an error) starts a new fetch.
      this.imageToken = token;
      this.image.src = this.item.src;
    }
    loaded() {
      if (this.imageToken !== this.loadToken) return;
      this.state = "ready";
      this.render(); this.fitView();
    }
    async failed() {
      const token = this.loadToken;
      if (this.imageToken !== token) return;
      let state = "error";
      // A missing or expired resource is not retryable; network errors are.
      try {
        const response = await fetch(this.item.src, { method: "HEAD", credentials: "same-origin", cache: "no-store" });
        if (response.status === 404 || response.status === 410) state = "unavailable";
      } catch { /* Keep "error" with a manual retry. */ }
      if (token !== this.loadToken || current !== this) return;
      this.state = state; this.render();
    }
    fitView() {
      const width = this.stage.clientWidth, height = this.stage.clientHeight;
      this.fit = fitScale(this.image.naturalWidth, this.image.naturalHeight, width, height);
      this.apply({ scale: this.fit, x: 0, y: 0 });
    }
    zoomBy(factor) { if (this.state === "ready") this.apply(zoomAt(this.view, this.view.scale * factor)); }
    apply(view) {
      this.view = { scale: clamp(view.scale, MIN, MAX), x: view.x, y: view.y };
      if (this.image.style) this.image.style.transform = `translate(-50%, -50%) translate(${this.view.x}px, ${this.view.y}px) scale(${this.view.scale})`;
      this.zoomLevel.textContent = `${Math.round(this.view.scale * 100)}%`;
      this.dialog.classList?.toggle("is-zoomed", this.view.scale > this.fit + 0.001);
    }
    step(delta) {
      const next = this.index + delta;
      if (next < 0 || next >= this.items.length || next === this.index) return;
      this.index = next; this.load();
    }
    async copy() {
      if (this.state !== "ready") return;
      const item = this.item, image = this.image;
      const png = async () => {
        const response = await fetch(item.src, { credentials: "same-origin" });
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const blob = await response.blob();
        if (blob.type === "image/png") return blob;
        // Clipboard image writes are PNG-only: re-encode the decoded same-origin image.
        const canvas = document.createElement("canvas"); canvas.width = image.naturalWidth; canvas.height = image.naturalHeight;
        canvas.getContext("2d").drawImage(image, 0, 0);
        return await new Promise((resolve, reject) => canvas.toBlob(out => out ? resolve(out) : reject(new Error("encode failed")), "image/png"));
      };
      try {
        if (!navigator.clipboard?.write || typeof ClipboardItem !== "function") throw new Error("unsupported");
        await navigator.clipboard.write([new ClipboardItem({ "image/png": png() })]);
        this.notify(this.text("已复制图片", "Image copied"), false);
      } catch { this.notify(this.text("无法复制，可改用下载", "Couldn't copy; use Download instead"), true); }
    }
    notify(message, error) {
      if (current !== this) return;
      clearTimeout(this.toastTimer);
      this.toast.textContent = message; this.toast.hidden = false; this.toast.dataset.error = String(!!error);
      this.toastTimer = setTimeout(() => { this.toast.hidden = true; }, 2000);
    }
    show() {
      document.body.appendChild(this.dialog);
      this.dialog.showModal();
      this.load();
      this.closeButton.focus();
    }
    close() { if (this.dialog.open) this.dialog.close(); else this.closed(); }
    closed() {
      if (this.done) return;
      this.done = true; this.loadToken++; clearTimeout(this.toastTimer);
      this.dialog.remove();
      // A viewer replaced by a newer one must not steal focus back to its opener.
      const active = current === this;
      if (active) current = null;
      if ((active || !current) && this.opener?.isConnected !== false) this.opener?.focus?.();
    }
  }
  // items: [{src, name, title?, downloadURL, downloadName?}]; unsafe entries are dropped
  // (the index follows the remaining items). Returns the viewer or null.
  function open({ items, index = 0, opener = document.activeElement, english = false } = {}) {
    const list = [], target = Array.isArray(items) ? items[index] : null;
    for (const item of Array.isArray(items) ? items : []) {
      if (item && safeURL(item.src) && safeURL(item.downloadURL) && typeof item.name === "string") list.push(item);
    }
    if (!list.length) return null;
    current?.close();
    const viewer = new Lightbox({ items: list, index: Math.max(0, list.indexOf(target)), opener, english });
    current = viewer; viewer.show();
    return viewer;
  }
  window.BotsTeamImageLightbox = Object.freeze({ open, close: () => current?.close(), get current() { return current; }, fitScale, zoomAt, MIN, MAX });
})();
