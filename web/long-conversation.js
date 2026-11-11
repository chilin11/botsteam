// Presentation-only navigation and per-task checklists. No chat/event copy or API.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls || ""; if (text !== undefined) el.textContent = text; return el; };
  const reconcile = (parent, desired) => { for (let i = 0; i < desired.length; i++) if (parent.children[i] !== desired[i]) parent.insertBefore(desired[i], parent.children[i] || null); for (const child of Array.from(parent.children)) if (!desired.includes(child)) child.remove(); };
  class LongConversation {
    constructor(nav, options) {
      this.el = nav; this.o = options; this.batches = new Map(); this.checklists = new Map(); this.rows = new Map();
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
      for (const record of this.checklists.values()) record.el.remove();
      this.checklists.clear(); this.dialogList?.replaceChildren(); if (this.el) this.el.hidden = true;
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
        this.dialog = node("dialog", "long-conversation-directory"); this.dialog.setAttribute("aria-label", this.text("批次目录", "Batch directory"));
        const header = node("header", "long-directory-header"); this.dialogTitle = node("h2", "");
        const close = node("button", "icon-btn", "×"); close.type = "button"; close.setAttribute("aria-label", "关闭 / Close");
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
      const desired = [];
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
    todoHost(task) {
      for (const batch of this.batches.values()) {
        const item = batch._messages?.get(task.id);
        if (item) return item.todoHost;
      }
      const ref = this.o.cards()[task.id];
      if (!ref?.card || task.parent_id) return null;
      if (!ref.inlineTodoHost) { ref.inlineTodoHost = node("div", "task-checklist-host"); ref.card.appendChild(ref.inlineTodoHost); }
      return ref.inlineTodoHost;
    }
    renderTodos(tasks = this.tasks) {
      if (!window.BotsTeamTodos) return;
      const byID = new Map(tasks.map(task => [task.id, task])), rootOf = task => { let current = task, seen = new Set([task.id]); while (byID.has(current.parent_id) && !seen.has(current.parent_id)) { current = byID.get(current.parent_id); seen.add(current.id); } return current; };
      const roots = new Map(), lists = new Map();
      for (const task of tasks) { const id = rootOf(task).id; if (!roots.has(id)) roots.set(id, []); roots.get(id).push(task); const todos = this.o.todos(task.id); if (todos) lists.set(task.id, todos); }
      for (const record of this.checklists.values()) record.active = false;
      for (const turn of roots.values()) {
        const selection = window.BotsTeamTodos.select(turn, lists); if (!selection) continue;
        for (const group of selection.groups) {
          const host = this.todoHost(group.task); if (!host) continue;
          let record = this.checklists.get(group.task.id);
          if (!record) {
            const el = node("section", "todo-dock task-inline-todo");
            record = {el, active:true, ended:false};
            record.dock = new window.BotsTeamTodos.TodoDock(el, {language:() => this.o.english() ? "en" : "zh", name:this.o.name,
              onToggle:() => this.renderChecklist(record, record.ended && !record.dock.expanded)});
            this.checklists.set(group.task.id, record);
          }
          if (record.el.parentElement !== host) host.appendChild(record.el);
          record.active = true; record.selection = {rootID:selection.rootID, groups:[group]}; record.el.title = group.task.title || "";
        }
      }
      for (const [id, record] of this.checklists) {
        if (!byID.has(id)) { record.el.remove(); this.checklists.delete(id); continue; }
        this.renderChecklist(record);
      }
    }
    renderChecklist(record, retire = false) {
      const selection = window.getSelection?.(), held = record.dock.expanded || record.el.contains?.(document.activeElement) || selection && !selection.isCollapsed && record.el.contains?.(selection.anchorNode);
      record.ended = !record.active;
      if (!record.active && (retire || !held)) {
        const focused = record.el.contains?.(document.activeElement), host = record.el.parentElement;
        if (!record.el.hidden) record.dock.render(null); record.el.dataset.ended = "true";
        if (focused) host?.parentElement?.querySelector?.("button")?.focus?.({preventScroll:true}); return;
      }
      record.dock.render(record.selection); record.el.dataset.ended = String(record.ended);
      if (record.ended) {
        const label = record.el.querySelector?.(".todo-dock-label"); if (label) label.textContent = this.text("已结束 · 历史清单", "Ended · historical checklist");
      }
    }
    destroy() { this.reset(); this.observer?.disconnect(); this.dialog?.remove(); }
  }
  window.BotsTeamLongConversation = LongConversation;
})();
