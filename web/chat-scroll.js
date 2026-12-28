// One owner for transcript scrolling. Positioning a newly selected chat is
// separate from following its output. With `remember`, each chat keeps its last
// reading position in memory (anchored to a real message, not a pixel offset)
// and gets it back before the first paint when it is selected again.
(function () {
  "use strict";
  const REPIN = 48, GESTURE_MS = 250, ANCHOR_MS = 1500, SAVED = 200;
  const CANDIDATES = "summary,.message-markdown > *, .activity-heading, .member-inspector-card-title";
  const OWNERS = ["data-message-id", "data-task-id"];
  const editable = target => target?.closest?.("input,textarea,select,[contenteditable=true]");
  class FollowController {
    constructor(scroller, options = {}) {
      this.el = scroller; this.jump = options.jump; this.win = options.window || window;
      this.now = options.now || Date.now; this.scope = null; this.active = false;
      this.state = {bottom:true, initial:true, hasContent:false};
      this.expected = scroller.scrollTop; this.gestureUntil = 0; this.pointer = false;
      this.saved = options.remember ? new Map() : null; this.restoring = null;
      this.anchor = null; this.targets = new Set(); this.listeners = [];
      const Observer = options.ResizeObserver || (typeof ResizeObserver === "function" ? ResizeObserver : null);
      this.observer = Observer ? new Observer(() => { if (!this.rendering) this.correct(); }) : null;
      this.listen(scroller, "scroll", () => this.scrolled());
      this.listen(scroller, "wheel", event => {
        if (event.ctrlKey || !event.deltaY || Math.abs(event.deltaX || 0) >= Math.abs(event.deltaY) || this.nested(event.target, event.deltaY)) return;
        this.input(); if (event.deltaY < 0) this.release();
      }, {passive:true});
      this.listen(scroller, "pointerdown", event => {
        if (editable(event.target) || event.target?.closest?.("button,a,[role=button]")) return;
        if (this.nested(event.target, 0)) return;
        this.pointer = true; this.input();
      });
      for (const name of ["pointerup", "pointercancel", "blur"]) this.listen(this.win, name, () => {
        if (this.pointer) { this.pointer = false; this.gestureUntil = this.now() + GESTURE_MS; }
      });
      this.listen(scroller, "touchstart", event => { this.touchY = event.touches?.[0]?.clientY; }, {passive:true});
      this.listen(scroller, "touchmove", event => {
        const y = event.touches?.[0]?.clientY, dy = this.touchY === undefined ? 0 : this.touchY - y;
        this.touchY = y;
        if (!Number.isFinite(dy) || !dy || this.nested(event.target, dy)) return;
        this.input(); if (dy < 0) this.release();
      }, {passive:true});
      this.listen(scroller, "keydown", event => {
        if (event.defaultPrevented || editable(event.target) || this.nested(event.target, 0)) return;
        if (!["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End", " "].includes(event.key)) return;
        if (event.key === " " && event.target?.closest?.("button,a,[role=button]")) return;
        this.input(); if (["ArrowUp", "PageUp", "Home"].includes(event.key) || event.key === " " && event.shiftKey) this.release();
      });
      // Capture before the disclosure changes its height. Other buttons (copy,
      // download, stop) do not silently change the reader's follow preference.
      this.listen(scroller, "click", event => {
        const title = event.target?.closest?.("button[aria-expanded],summary,[role=button][aria-expanded]");
        if (title && scroller.contains?.(title)) this.hold(title);
      }, true);
      this.listen(scroller.ownerDocument, "selectionchange", () => {
        const selection = this.win.getSelection?.();
        if (!selection || selection.isCollapsed || !selection.rangeCount) return;
        const node = selection.anchorNode?.parentElement;
        if (!node?.closest?.(".message-markdown") || editable(node) || !scroller.contains?.(node) || !scroller.contains?.(selection.focusNode)) return;
        this.release();
        const block = node.closest("p,pre,li,blockquote,h3,h4,h5") || node, rect = block.getBoundingClientRect?.(), viewport = scroller.getBoundingClientRect();
        if (rect && rect.bottom > viewport.top && rect.top < viewport.bottom) this.anchor = {node:block, offset:rect.top - viewport.top};
        else this.capture();
      });
      if (this.jump) this.listen(this.jump, "click", () => this.resume());
    }
    // Any explicit anchor (hold, reveal, selection, restore, input) supersedes a capture
    // still queued from an earlier scroll event, exactly as when capture ran inline.
    get anchor() { return this._anchor; }
    set anchor(value) { this._anchor = value; this.captureDue = false; }
    // Scroll events can outpace frames; measure the reading anchor at most once per frame.
    queueCapture() {
      if (typeof this.win.requestAnimationFrame !== "function") { this.capture(); return; }
      this.captureDue = true;
      if (!this.captureFrame) this.captureFrame = this.win.requestAnimationFrame(() => { this.captureFrame = 0; this.flushCapture(); });
    }
    flushCapture() { if (this.captureDue) { this.captureDue = false; this.capture(); } }
    listen(target, name, fn, options) {
      target?.addEventListener?.(name, fn, options);
      this.listeners.push(() => target?.removeEventListener?.(name, fn, options));
    }
    nested(target, dy) {
      for (let node = target; node && node !== this.el; node = node.parentElement) {
        if (!this.win.getComputedStyle || node.nodeType !== 1) continue;
        const style = this.win.getComputedStyle(node);
        if (!/(auto|scroll)/.test(style.overflowY) || node.scrollHeight <= node.clientHeight + 1) continue;
        const max = node.scrollHeight - node.clientHeight;
        if (!dy || dy < 0 && node.scrollTop > 0 || dy > 0 && node.scrollTop < max - 1) return true;
      }
      return false;
    }
    input() { this.gestureUntil = this.now() + GESTURE_MS; this.anchor = null; this.restoring = null; }
    release() { this.state.bottom = false; if (!this.active) this.pendingRelease = true; this.updateJump(); }
    leave() {
      this.save();
      this.active = false; this.scope = null; this.anchor = null; this.restoring = null;
      this.pointer = false; this.gestureUntil = 0; this.pendingRelease = false;
    }
    // Remember where this chat was being read. Following the latest is stored as
    // such; otherwise the first visible reading node, keyed by its message owner.
    save() {
      if (!this.saved || !this.active || this.scope === null || !this.state.hasContent) return;
      if (this.restoring) return; // never overwrite a position that was not applied yet
      this.flushCapture();
      let spot = {bottom:true};
      if (!this.state.bottom) {
        if (!this.anchor || this.anchor.node.isConnected === false || !this.el.contains?.(this.anchor.node)) this.capture();
        const node = this.anchor?.node, viewport = this.el.getBoundingClientRect();
        const gap = Math.max(0, this.el.scrollHeight - this.el.clientHeight - this.el.scrollTop);
        spot = {bottom:false, gap, owner:null, index:-1, offset:0};
        for (const name of OWNERS) {
          const owner = node?.closest?.(`[${name}]`);
          if (!owner || !this.el.contains?.(owner)) continue;
          spot.owner = [name, owner.getAttribute(name)];
          spot.index = owner === node ? -1 : Array.from(owner.querySelectorAll(CANDIDATES)).indexOf(node);
          spot.offset = node.getBoundingClientRect().top - viewport.top;
          break;
        }
      }
      this.saved.delete(this.scope); this.saved.set(this.scope, spot);
      if (this.saved.size > SAVED) this.saved.delete(this.saved.keys().next().value);
    }
    forget(scope) { this.saved?.delete(scope); }
    begin(scope) {
      if (!this.active || this.scope !== scope) {
        const spot = this.pendingRelease ? null : this.saved?.get(scope);
        this.scope = scope; this.active = true; this.anchor = null;
        this.restoring = spot && !spot.bottom ? spot : null;
        Object.assign(this.state, {bottom:!this.pendingRelease && !this.restoring, initial:true, hasContent:false});
        this.pendingRelease = false; this.pointer = false; this.gestureUntil = 0; this.expected = this.el.scrollTop;
      } else { this.scrolled(); this.flushCapture(); if (!this.state.bottom && !this.anchor) this.capture(); }
      this.rendering = true;
      return this.state.initial;
    }
    end(hasContent) {
      this.rendering = false; this.state.hasContent = !!hasContent;
      if (hasContent) this.state.initial = false;
      // DOM clamping is not evidence of the user moving the scrollbar.
      this.expected = this.el.scrollTop;
      // Restore in the same task as the render, i.e. before the first paint.
      if (hasContent && this.restoring) this.restore();
      this.observe(); this.correct(); this.updateJump();
    }
    restore() {
      const spot = this.restoring; this.restoring = null;
      const [name, value] = spot.owner || [], owner = name ? Array.from(this.el.querySelectorAll?.(`[${name}]`) || []).find(el => el.getAttribute(name) === value) : null;
      const node = owner && spot.index >= 0 ? owner.querySelectorAll(CANDIDATES)[spot.index] || owner : owner;
      if (node) {
        const viewport = this.el.getBoundingClientRect();
        this.write(this.el.scrollTop + node.getBoundingClientRect().top - viewport.top - spot.offset);
        this.anchor = {node, offset:node.getBoundingClientRect().top - this.el.getBoundingClientRect().top};
      } else {
        // The anchored message is gone: keep the same distance from the latest.
        this.write(this.el.scrollHeight - this.el.clientHeight - spot.gap); this.capture();
      }
    }
    // Only a locally accepted send may adopt a server-assigned conversation ID
    // without becoming a new navigation intent. ACKs never resume following.
    retarget(scope) { if (this.active) this.scope = scope; }
    observe() {
      if (!this.observer) return;
      const targets = new Set([this.el, ...this.el.children]);
      for (const old of this.targets) if (!targets.has(old)) this.observer.unobserve?.(old);
      for (const target of targets) if (!this.targets.has(target)) this.observer.observe(target, {box:"border-box"});
      this.targets = targets;
    }
    scrolled() {
      if (!this.active || this.rendering) return;
      const top = this.el.scrollTop, delta = top - this.expected;
      if (Math.abs(delta) < .5) return;
      this.expected = top;
      const gesture = this.pointer || this.now() < this.gestureUntil;
      if (gesture) {
        const gap = Math.max(0, this.el.scrollHeight - this.el.clientHeight - top);
        if (delta < 0 && gap > 0) this.state.bottom = false;
        else if (delta > 0 && gap < REPIN) { this.state.bottom = true; this.anchor = null; }
        this.updateJump();
        if (!this.state.bottom) this.queueCapture();
      } else this.correct();
    }
    hold(title) {
      if (!this.active || !title.getBoundingClientRect) return;
      this.state.bottom = false; this.pointer = false; this.gestureUntil = 0;
      this.anchor = {node:title, offset:title.getBoundingClientRect().top - this.el.getBoundingClientRect().top, until:this.now() + ANCHOR_MS};
      this.updateJump();
    }
    // Whether the reader is scrolling right now (pointer held or a recent wheel/touch/key).
    userScrolling() { return this.active && (this.pointer || this.now() < this.gestureUntil); }
    // Older history is about to be inserted above the reader. Returns a function to call
    // after the insertion: the first visible message is put back where it was (within
    // 1px), even mid-gesture, and kept as the reading anchor. Following the latest is
    // left as it was; a follower's view is already held by the bottom.
    pin() {
      if (!this.active || this.state.bottom || !this.el.querySelectorAll) return () => {};
      const viewport = this.el.getBoundingClientRect();
      const visible = Array.from(this.el.querySelectorAll(`${CANDIDATES}, [data-message-id], [data-task-id]`)).map(node => ({node, rect:node.getBoundingClientRect()})).filter(item => item.rect.height > 0 && item.rect.bottom > viewport.top && item.rect.top < viewport.bottom);
      const node = (visible.find(item => item.rect.top >= viewport.top) || visible[0])?.node;
      if (!node) return () => {};
      const offset = node.getBoundingClientRect().top - viewport.top;
      return () => {
        if (!this.active || node.isConnected === false || !this.el.contains?.(node)) return;
        const drift = node.getBoundingClientRect().top - this.el.getBoundingClientRect().top - offset;
        if (Math.abs(drift) > .5) { this.el.scrollTop = this.el.scrollTop + drift; this.expected = this.el.scrollTop; }
        this.anchor = {node, offset:node.getBoundingClientRect().top - this.el.getBoundingClientRect().top};
      };
    }
    capture() {
      if (!this.active || this.state.bottom || !this.el.querySelectorAll) return;
      const viewport = this.el.getBoundingClientRect();
      const nodes = this.el.querySelectorAll(CANDIDATES);
      const candidates = Array.from(nodes).map(node => ({node, rect:node.getBoundingClientRect()})).filter(item => item.rect.height > 0 && item.rect.bottom > viewport.top && item.rect.top < viewport.bottom);
      const node = (candidates.find(item => item.rect.top >= viewport.top) || candidates[0])?.node;
      this.anchor = node ? {node, offset:node.getBoundingClientRect().top - viewport.top} : null;
    }
    correct() {
      if (!this.active || this.rendering || this.pointer) return;
      if (!this.state.bottom && this.now() < this.gestureUntil) return;
      this.flushCapture();
      let anchor = this.anchor;
      // After the disclosure settles, retain a visible reading node, not an
      // expired timer or an offscreen title. New input always clears this anchor.
      if (anchor?.until && this.now() > anchor.until) {
        const viewport = this.el.getBoundingClientRect();
        if (anchor.offset < 0 || anchor.offset >= viewport.bottom - viewport.top) this.capture();
        else delete anchor.until;
        anchor = this.anchor;
      }
      if (anchor && anchor.node.isConnected !== false && this.el.contains?.(anchor.node)) {
        const offset = anchor.node.getBoundingClientRect().top - this.el.getBoundingClientRect().top;
        if (Math.abs(offset - anchor.offset) > 1) this.write(this.el.scrollTop + offset - anchor.offset);
        // Adopt the actual reachable location at scroll boundaries, not a target
        // outside the document that would fight every subsequent layout.
        anchor.offset = anchor.node.getBoundingClientRect().top - this.el.getBoundingClientRect().top;
      } else {
        this.anchor = null;
        if (this.state.bottom) this.write(this.el.scrollHeight - this.el.clientHeight);
        else this.capture();
      }
    }
    write(top) {
      const max = Math.max(0, this.el.scrollHeight - this.el.clientHeight), target = Math.max(0, Math.min(top, max));
      if (Math.abs(this.el.scrollTop - target) > 1) {
        if (this.el.scrollTo) this.el.scrollTo({top:target, behavior:"instant"});
        else this.el.scrollTop = target;
      }
      this.expected = this.el.scrollTop;
    }
    reveal(target, inset = 16) {
      if (!target || !this.el.contains?.(target)) return false;
      this.release(); this.pointer = false; this.gestureUntil = 0;
      const viewport = this.el.getBoundingClientRect(), rect = target.getBoundingClientRect();
      this.anchor = null; this.write(this.el.scrollTop + rect.top - viewport.top - inset);
      if (!target.hasAttribute?.("tabindex")) target.setAttribute?.("tabindex", "-1");
      target.focus?.({preventScroll:true});
      this.anchor = {node:target, offset:target.getBoundingClientRect().top - viewport.top};
      this.updateJump(); return true;
    }
    resume() {
      this.anchor = null; this.state.bottom = true; this.restoring = null;
      this.gestureUntil = 0; this.pointer = false;
      this.correct(); this.updateJump();
    }
    updateJump() { if (this.jump) this.jump.hidden = !this.state.hasContent || this.state.bottom; }
    destroy() { this.leave(); if (this.captureFrame) this.win.cancelAnimationFrame?.(this.captureFrame); this.captureFrame = 0; this.observer?.disconnect(); this.targets.clear(); for (const remove of this.listeners) remove(); this.listeners = []; }
  }
  // Reconcile a readable view without detaching stable blocks/focus/selection.
  // Caller-owned projections and async delivery roots remain opaque; no cache.
  function updateReadingNode(current, next, refs = new Map(), opaque = new Set()) {
    refs.set(next, current);
    const cls = next.getAttribute?.("class") || next.className || "";
    if (opaque.has(cls)) return current;
    if (next._markdownOptions && window.BotsTeamMarkdownDOM) {
      window.BotsTeamMarkdownDOM.commit(current, next, next._markdownOptions); return current;
    }
    // Changed action closures must match their new DOM. Callers key action
    // groups by the identity captured by the handler (e.g. task ID).
    if (/^(BUTTON|A)$/i.test(next.tagName)) return current.isEqualNode?.(next) ? current : next;
    if (typeof current.className === "string" && current.className !== cls) current.className = cls;
    if (/^DETAILS$/i.test(next.tagName) && current.open !== next.open) current.open = next.open;
    if (next.attributes && current.setAttribute) {
      for (const attr of Array.from(next.attributes)) if (attr.name !== "open" && current.getAttribute(attr.name) !== attr.value) current.setAttribute(attr.name, attr.value);
    }
    if (!next.children.length) {
      if (current.textContent !== next.textContent) current.textContent = next.textContent;
      return current;
    }
    const key = el => `${el.tagName}:${el.dataset?.memberKey || el.getAttribute?.("class") || el.className || ""}`;
    const available = Array.from(current.children), desired = Array.from(next.children).map(child => {
      const index = available.findIndex(old => key(old) === key(child));
      return index < 0 ? child : updateReadingNode(available.splice(index, 1)[0], child, refs, opaque);
    });
    for (let i = 0; i < desired.length; i++) if (current.children[i] !== desired[i]) current.insertBefore(desired[i], current.children[i] || null);
    const keep = new Set(desired); for (const old of Array.from(current.children)) if (!keep.has(old)) old.remove();
    return current;
  }
  window.BotsTeamChatScroll = {FollowController, updateReadingNode};
})();
