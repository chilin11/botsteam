// Presentation-only batch navigation. No chat/event copy or API.
(function () {
  "use strict";
  const { node } = window.BotsTeamDom;
  const reconcile = (parent, desired) => { for (let i = 0; i < desired.length; i++) if (parent.children[i] !== desired[i]) parent.insertBefore(desired[i], parent.children[i] || null); for (const child of Array.from(parent.children)) if (!desired.includes(child)) child.remove(); };
  class LongConversation {
    constructor(nav, options) {
      this.el = nav; this.o = options; this.batches = new Map(); this.rows = new Map();
      this.scope = null; this.tasks = []; this.seen = new Set();
      if (nav) {
        this.label = node("span", "long-conversation-context");
        this.current = node("button", "text-btn", ""); this.current.type = "button";
        this.directory = node("button", "text-btn", ""); this.directory.type = "button"; this.directory.setAttribute("aria-haspopup", "dialog");
        nav.append(this.label, this.current, this.directory); nav.hidden = true;
        this.current.addEventListener("click", () => this.revealBatch(this.list().find(batch => batch._batchInfo.active)));
        this.directory.addEventListener("click", () => this.openDirectory());
      }
      document.body?.classList?.add("long-conversation-ready");
      const Observer = typeof ResizeObserver === "function" ? ResizeObserver : null;
      this.observer = Observer ? new Observer(() => this.reflow()) : null;
      this.observer?.observe(this.o.timeline());
    }
    text(zh, en) { return this.o.english() ? en : zh; }
    reset() {
      this.scope = null; this.closeDirectory(false); this.batches.clear(); this.rows.clear(); this.seen.clear();
      this.dialogList?.replaceChildren(); if (this.el) this.el.hidden = true;
    }
    begin(scope, tasks) {
      if (scope !== this.scope) { this.reset(); this.scope = scope; }
      this.tasks = tasks; this.seen = new Set();
    }
    register(batch) {
      if (!batch?._batchInfo) return batch;
      this.batches.set(batch._batchInfo.id, batch); this.seen.add(batch._batchInfo.id); return batch;
    }
    list() { return [...this.batches.values()]; }
    finish() {
      for (const id of this.batches.keys()) if (!this.seen.has(id)) this.batches.delete(id);
      const list = this.list(), active = list.filter(batch => batch._batchInfo.active);
      if (this.el) {
        this.el.hidden = !list.length;
        this.label.textContent = this.text(`${list.length} 批委派`, `${list.length} dispatch batches`);
        this.current.textContent = this.text(`回到当前活动${active.length ? ` · ${active.length} 批` : ""} ↓`, `Current activity${active.length ? ` · ${active.length}` : ""} ↓`);
        this.current.hidden = !active.length; this.directory.textContent = this.text("批次目录", "Batch directory");
      }
      if (this.dialog?.open) this.renderDirectory(); this.reflow();
    }
    reflow() {
      for (const batch of this.batches.values()) batch._structure?.reflow?.();
    }
    revealBatch(batch, taskID) {
      if (!batch) return false;
      this.closeDirectory(false);
      for (let parent = batch.parentElement; parent; parent = parent.parentElement) if (parent.tagName?.toLowerCase() === "details") parent.open = true;
      batch._reveal?.(); batch._structure?.reflow?.();
      const item = taskID && batch._messages?.get(taskID), target = item?.name || batch._refs?.title || batch;
      this.o.scroll()?.reveal?.(target); return true;
    }
    revealTask(id) {
      const batch = this.list().find(item => item._batchInfo.taskIDs.includes(id));
      if (batch) return this.revealBatch(batch, id);
      const ref = this.o.cards()[id];
      if (ref?.card) { this.o.scroll()?.reveal?.(ref.nameNode || ref.card); return true; }
      this.o.focus?.(id); return false;
    }
    openDirectory() {
      if (!this.dialog) {
        this.dialog = node("dialog", "long-conversation-directory");
        const header = node("header", "long-directory-header"); this.dialogTitle = node("h2", "");
        const close = this.dialogClose = node("button", "icon-btn", "×"); close.type = "button";
        close.addEventListener("click", () => this.closeDirectory()); header.append(this.dialogTitle, close);
        this.dialogList = node("div", "long-directory-list"); this.dialog.append(header, this.dialogList);
        this.dialog.addEventListener("close", () => { if (this.restoreDirectoryFocus) this.directory?.focus?.({preventScroll:true}); this.restoreDirectoryFocus = true; });
        document.body?.appendChild(this.dialog);
      }
      this.restoreDirectoryFocus = true; this.renderDirectory();
      if (!this.dialog.open) { if (this.dialog.showModal) this.dialog.showModal(); else { this.dialog.open = true; this.dialog.hidden = false; } }
    }
    closeDirectory(restore = true) {
      if (!this.dialog?.open) return;
      this.restoreDirectoryFocus = restore;
      if (this.dialog.close) this.dialog.close(); else { this.dialog.open = false; this.dialog.hidden = true; }
      if (restore) this.directory?.focus?.({preventScroll:true});
    }
    renderDirectory() {
      this.dialogTitle.textContent = this.text("批次目录", "Batch directory");
      this.dialog.setAttribute("aria-label", this.dialogTitle.textContent);
      this.dialogClose.setAttribute("aria-label", this.text("关闭", "Close"));
      const desired = [];
      const earlier = this.o.earlier?.();
      if (earlier && earlier.count > 0) {
        if (!this.earlierRow) {
          const button = node("button", "long-directory-item long-directory-earlier"), title = node("strong", ""), state = node("span", ""); button.type = "button";
          button.append(title, state); button.addEventListener("click", () => { const cur = this.o.earlier?.(); if (cur && !cur.loading) cur.load?.(); });
          this.earlierRow = {button, title, state};
        }
        this.earlierRow.button.disabled = !!earlier.loading;
        this.earlierRow.title.textContent = this.text(`更早 ${earlier.count} 轮未加载`, `${earlier.count} earlier turns not loaded`);
        this.earlierRow.state.textContent = earlier.loading ? this.text("加载中…", "Loading…") : this.text("加载", "Load");
        desired.push(this.earlierRow.button);
      }
      for (const batch of this.list()) {
        const info = batch._batchInfo; let row = this.rows.get(info.id);
        if (!row) {
          const button = node("button", "long-directory-item"), title = node("strong", ""), state = node("span", ""); button.type = "button";
          button.append(title, state); button.addEventListener("click", () => this.revealBatch(this.batches.get(info.id))); row = {button, title, state}; this.rows.set(info.id, row);
        }
        row.title.textContent = this.text(`第 ${info.number} 批 · `, `Batch ${info.number} · `) + info.title;
        row.state.textContent = info.active ? this.text("活动中", "Active") : info.warning ? this.text("已结束 · 有历史警示", "Ended · historical warning") : this.text("已结束", "Ended");
        row.button.dataset.state = info.active ? "active" : info.warning ? "warning" : "ended"; desired.push(row.button);
      }
      reconcile(this.dialogList, desired);
    }
    // Only directly adjacent quiet batches in one dispatch slot may share an
    // initial history shell. Never cross Leader words, steer messages or turns.
    placeBoards(slot, boards) {
      if (!slot._longHistory) {
        slot._longHistory = new Map(); let run = [];
        const flush = () => {
          if (run.length > 1) {
            const group = node("details", "long-history"), summary = node("summary", "long-history-summary");
            group.appendChild(summary); const record = {group, summary, members:[...run]};
            for (const board of run) slot._longHistory.set(board, record);
          }
          run = [];
        };
        for (const board of boards) { const info = board._batchInfo; if (info?.settled && !info.warning && board.dataset.collapsed === "true") run.push(board); else flush(); } flush();
      }
      const desired = [], used = new Set();
      for (const board of boards) {
        const record = slot._longHistory.get(board);
        if (!record) { desired.push(board); continue; }
        if (used.has(record)) continue; used.add(record);
        const members = boards.filter(item => record.members.includes(item));
        if (members.some(item => item._batchInfo.active)) record.group.open = true;
        record.summary.textContent = this.text("较早批次", "Earlier batches") + ` · ${members.map(item => item._batchInfo.number).join(" · ")}`;
        reconcile(record.group, [record.summary, ...members]); desired.push(record.group);
      }
      reconcile(slot, desired);
    }
    destroy() { this.reset(); this.observer?.disconnect(); this.dialog?.remove(); }
  }
  window.BotsTeamLongConversation = LongConversation;
})();
