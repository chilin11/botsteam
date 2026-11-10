// Live working checklists (PI-Desktop TodoDock): bots publish them with todo_write; each
// todo_update event replaces that task's list. The dock above the composer shows the latest
// turn in the current view, collapsed to "2/5 done · current step" until expanded.
(function () {
  "use strict";
  const STATUSES = new Set(["pending", "in_progress", "completed", "cancelled"]);
  const node = (tag, cls, text) => { const el = document.createElement(tag); if (cls) el.className = cls; if (text !== undefined) el.textContent = text; return el; };

  // Parses an event payload; anything malformed yields null and is ignored.
  function parse(payload) {
    try {
      const data = typeof payload === "string" ? JSON.parse(payload) : payload;
      if (!Array.isArray(data?.todos) || data.todos.length > 50) return null;
      const todos = [];
      for (const item of data.todos) {
        if (!item || typeof item.content !== "string" || !STATUSES.has(item.status)) return null;
        todos.push({ content: item.content.slice(0, 500), status: item.status });
      }
      return todos;
    } catch { return null; }
  }

  function progress(todos) {
    const completed = todos.filter(t => t.status === "completed").length;
    const cancelled = todos.filter(t => t.status === "cancelled").length;
    const total = todos.length - cancelled;
    const finished = todos.every(t => t.status === "completed" || t.status === "cancelled");
    return { completed, total, finished, allCancelled: todos.length > 0 && cancelled === todos.length, current: todos.find(t => t.status === "in_progress") || null };
  }

  // tasks: tasks visible in the current view. lists: Map(taskID -> todos).
  // Returns {rootID, groups:[{task, todos}]} for the newest turn, or null when that turn has none.
  function select(tasks, lists) {
    if (!tasks?.length) return null;
    const byID = new Map(tasks.map(task => [task.id, task]));
    const rootOf = task => { let current = task, guard = 0; while (current.parent_id && byID.has(current.parent_id) && guard++ < 32) current = byID.get(current.parent_id); return current; };
    const time = task => Date.parse(task.created_at || "") || 0;
    let latest = null;
    for (const task of tasks) { const root = rootOf(task); if (!latest || time(root) > time(latest) || (time(root) === time(latest) && root.id > latest.id)) latest = root; }
    if (!latest) return null;
    const groups = tasks.filter(task => rootOf(task).id === latest.id && lists.get(task.id)?.length)
      .sort((a, b) => (a.id === latest.id ? -1 : b.id === latest.id ? 1 : time(a) - time(b)))
      .map(task => ({ task, todos: lists.get(task.id) }));
    return groups.length ? { rootID: latest.id, groups } : null;
  }

  let nextDockID = 0;
  class TodoDock {
    // options: language(), name(employeeID) -> display name
    constructor(container, options) { this.el = container; this.o = options; this.expanded = false; this.rootID = ""; this.listID = `todo-dock-list-${++nextDockID}`; this.el?.setAttribute?.("tabindex", "0"); }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    statusLabel(status) {
      return { pending: this.text("待办", "Pending"), in_progress: this.text("进行中", "In progress"), completed: this.text("已完成", "Completed"), cancelled: this.text("已取消", "Cancelled") }[status];
    }
    render(selection) {
      const el = this.el; if (!el) return;
      if (!selection) { el.hidden = true; el.replaceChildren(); el.classList.toggle("is-multi", false); this.signature = ""; this.docks?.clear(); return; }
      if (selection.groups.length > 1 || this.docks?.size) { this.renderGroups(selection); return; }
      if (selection.rootID !== this.rootID) { this.rootID = selection.rootID; this.expanded = false; }
      // Timeline renders are frequent; rebuild only when what the dock shows changed (keeps focus).
      const signature = JSON.stringify([this.o.language(), this.expanded, selection.groups.map(group => [group.task.id, group.task.assigned_employee_id, this.o.name(group.task.assigned_employee_id), group.todos])]);
      if (signature === this.signature && !el.hidden) return;
      const oldHeader = el.querySelector?.(".todo-dock-header");
      const restoreFocus = oldHeader && document.activeElement === oldHeader;
      const scrollTop = this.expanded ? el.querySelector?.(".todo-dock-list")?.scrollTop || 0 : 0;
      const dockScrollTop = el.scrollTop || 0;
      this.signature = signature; this.taskID = selection.groups[0]?.task.id;
      // Every checklist belongs to one Bot: the collapsed header shows that Bot and
      // its own progress (never a sum across Bots); expanding lists each Bot apart.
      const owner = group => this.o.name(group.task.assigned_employee_id) || group.task.title || "";
      const focus = selection.groups.find(group => progress(group.todos).current) || selection.groups.find(group => !progress(group.todos).finished) || selection.groups.at(-1);
      const p = progress(focus.todos);
      const others = selection.groups.length - 1;
      el.hidden = false; el.replaceChildren();
      // The dock element persists, so its progress line transitions between updates.
      el.style?.setProperty?.("--todo-progress", String(p.total ? p.completed / p.total : 0));
      el.classList.toggle("is-expanded", this.expanded);
      const header = node("button", "todo-dock-header"); header.type = "button";
      header.setAttribute("aria-expanded", String(this.expanded)); header.setAttribute("aria-controls", this.listID);
      header.title = this.expanded ? this.text("收起清单", "Collapse checklist") : this.text("展开清单", "Expand checklist");
      const symbol = node("span", "todo-dock-symbol" + (p.finished ? " is-done" : ""), p.allCancelled ? "⊘" : p.finished ? "✓" : "◐"); symbol.setAttribute("aria-hidden", "true");
      const who = node("span", "todo-dock-owner", owner(focus)); who.title = this.text(`${owner(focus)} 的清单`, `${owner(focus)}'s checklist`);
      const label = node("span", "todo-dock-label", p.allCancelled ? this.text("已取消", "Cancelled") : p.finished ? this.text(`${p.completed}/${p.total} 已完成`, `${p.completed}/${p.total} done`) : this.text(`${p.completed}/${p.total} 完成`, `${p.completed}/${p.total} done`));
      header.append(symbol, who, label);
      if (p.current && !this.expanded) {
        const current = node("span", "todo-dock-current", p.current.content);
        current.title = p.current.content; header.appendChild(current);
      }
      if (others > 0) header.appendChild(node("span", "todo-dock-others", this.text(`另 ${others} 个 Bot`, `+${others} Bot${others > 1 ? "s" : ""}`)));
      const chevron = node("span", "todo-dock-chevron", this.expanded ? "▾" : "▴"); chevron.setAttribute("aria-hidden", "true");
      header.appendChild(chevron);
      header.addEventListener("click", () => { this.expanded = !this.expanded; this.render(selection); this.el.querySelector?.(".todo-dock-header")?.focus?.({preventScroll: true}); });
      el.appendChild(header);
      const list = node("div", "todo-dock-list"); list.id = this.listID; list.hidden = !this.expanded; list.setAttribute("role", "list");
      for (const group of selection.groups) {
        const gp = progress(group.todos);
        list.appendChild(node("div", "todo-dock-group", `${owner(group)} · ${gp.completed}/${gp.total}`));
        for (const todo of group.todos) {
          const row = node("div", `todo-dock-row is-${todo.status}`); row.setAttribute("role", "listitem");
          const mark = node("span", "todo-dock-row-symbol", todo.status === "completed" ? "✓" : todo.status === "in_progress" ? "•" : todo.status === "cancelled" ? "−" : "");
          mark.setAttribute("role", "img"); mark.setAttribute("aria-label", this.statusLabel(todo.status)); mark.title = this.statusLabel(todo.status);
          const content = node("span", "todo-dock-row-content", todo.content); content.title = todo.content;
          row.append(mark, content); list.appendChild(row);
        }
      }
      el.appendChild(list);
      if (this.expanded) list.scrollTop = scrollTop;
      el.scrollTop = dockScrollTop;
      if (restoreFocus) header.focus({preventScroll: true});
    }
    renderGroups(selection) {
      // Independent Bot headers: progress and expand state are never aggregated.
      this.docks ||= new Map(); this.el.hidden = false; this.el.classList.toggle("is-multi", true);
      const scrollTop = this.el.scrollTop || 0;
      const desired = [];
      for (const group of selection.groups) {
        let dock = this.docks.get(group.task.id);
        if (!dock) { dock = new TodoDock(node("section", "todo-dock-bot"), this.o); if(group.task.id===this.taskID){dock.rootID=this.rootID;dock.expanded=this.expanded;} this.docks.set(group.task.id, dock); }
        dock.render({rootID:selection.rootID,groups:[group]}); desired.push(dock.el);
      }
      if (this.el.children.length !== desired.length || desired.some((child,index) => this.el.children[index] !== child)) this.el.replaceChildren(...desired);
      for (const [id,dock] of this.docks) if (!desired.includes(dock.el)) this.docks.delete(id);
      this.el.scrollTop = scrollTop;
    }
  }

  window.BotsTeamTodos = { parse, progress, select, TodoDock };
})();
