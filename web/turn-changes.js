// Read-only "what this turn changed" summary from durable member handoffs.
// Paths come from persisted deliveries, never from the current Git state.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  const VISIBLE = 12;
  class TurnChanges {
    // options: api(url), project(), language(), open(path), name(employeeID)
    constructor(options) { this.o = options; this.cards = new Map(); this.requests = new Map(); this.scope = ""; }
    // Re-selecting the same project keeps cached summaries; stamps still detect changes.
    reset() { const scope = this.o.project()?.id || ""; if (scope === this.scope && this.cards.size) return; this.cards.clear(); this.requests.clear(); this.scope = scope; }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    // Returns the card for a settled team turn, or null while members still run.
    card(group, latest) {
      const project = this.o.project();
      if (!project || !group.children.length || !group.children.every(task => terminal(task.status))) return null;
      if (this.scope !== project.id) this.reset();
      // Order-independent: replayed events can reorder members without changing them.
      const stamp = group.children.map(task => `${task.id}:${task.status}:${task.updated_at || ""}`).sort().join("|");
      let entry = this.cards.get(group.id);
      if (!entry) {
        const el = node("details", "turn-changes"), summary = node("summary", "turn-changes-head"), title = node("span", "turn-changes-title"), meta = node("span", "turn-changes-meta"), body = node("div", "turn-changes-body");
        summary.append(title, meta); el.append(summary, body); el.dataset.parentTaskId = group.id;
        entry = { el, title, meta, body, stamp: "", data: null, expanded: false };
        el.open = false;
        el.addEventListener("toggle", () => { if (el.open) this.load(group.id, entry); });
        this.cards.set(group.id, entry);
      }
      if (entry.stamp !== stamp) { entry.stamp = stamp; entry.data = null; entry.body.replaceChildren(); }
      this.render(entry);
      if (entry.el.open) this.load(group.id, entry);
      return entry.el;
    }
    async load(id, entry) {
      if (entry.data || entry.loading === entry.stamp) return;
      const scope = this.o.project()?.id || "", stamp = entry.stamp, key = `${scope}:${id}:${stamp}`;
      entry.loading = stamp; entry.error = "";
      this.render(entry);
      try {
        if (!this.requests.has(key)) {
          this.requests.set(key, this.o.api(`/api/tasks/${encodeURIComponent(id)}/changes`).then(async response => {
            const data = await response.json();
            if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
            if (data.task_id !== id || data.project_id !== scope || !Array.isArray(data.members)) throw new Error("Turn changes belong to a different task or project");
            return data.members;
          }));
          if (this.requests.size > 64) this.requests.delete(this.requests.keys().next().value);
        }
        const members = await this.requests.get(key);
        if (this.o.project()?.id !== scope || entry.stamp !== stamp || this.cards.get(id) !== entry) return;
        entry.data = members;
      } catch (error) {
        this.requests.delete(key);
        if (this.o.project()?.id !== scope || entry.stamp !== stamp) return;
        entry.error = error.message || String(error);
      } finally {
        if (entry.loading === stamp) entry.loading = "";
      }
      this.render(entry);
    }
    summarize(members) {
      const root = window.BotsTeamWorkspace.root(this.o.project()) || "", files = new Map(), shell = [], reported = [];
      for (const member of members) {
        const name = this.o.name(member.employee_id) || member.employee_id;
        const paths = [...new Set((member.changed_files || []).map(path => window.BotsTeamMessages.localPath(path, root)).filter(Boolean))];
        if (member.shell) shell.push(name);
        if (paths.length && !member.observed) reported.push(name);
        for (const path of paths) {
          const file = files.get(path) || { path, members: [], incomplete: false };
          if (!file.members.includes(name)) file.members.push(name);
          if (member.status !== "completed") file.incomplete = true;
          files.set(path, file);
        }
      }
      return { files: [...files.values()], shell, reported, owners: new Set(members.filter(m => (m.changed_files || []).length).map(m => m.employee_id)).size };
    }
    render(entry) {
      entry.title.textContent = this.text("本轮改动", "Changes this turn");
      if (!entry.data) {
        entry.meta.textContent = entry.loading ? this.text("读取中…", "Loading…") : entry.error ? this.text("读取失败", "Failed to load") : "";
        if (entry.error) {
          const retry = node("button", "text-btn", this.text("重新读取", "Retry")); retry.type = "button";
          retry.addEventListener("click", () => { entry.error = ""; this.load(entry.el.dataset.parentTaskId, entry); });
          entry.body.replaceChildren(node("p", "turn-changes-note", entry.error), retry);
        } else if (entry.loading) entry.body.replaceChildren(node("p", "turn-changes-note", this.text("读取成员交付…", "Reading member deliveries…")));
        return;
      }
      const view = this.summarize(entry.data), { files } = view;
      entry.meta.textContent = files.length ? this.text(`${files.length} 个文件 · ${view.owners} 位成员`, `${files.length} file${files.length === 1 ? "" : "s"} · ${view.owners} member${view.owners === 1 ? "" : "s"}`) : this.text("无文件改动记录", "No file changes recorded");
      const parts = [];
      if (files.length) {
        const list = node("ul", "turn-changes-list"), shown = entry.expanded ? files : files.slice(0, VISIBLE);
        for (const file of shown) {
          const item = node("li", ""), button = node("button", "turn-changes-row"); button.type = "button";
          const flags = [file.members.join(this.text("、", ", "))];
          if (file.members.length > 1) flags.push(this.text("多人修改", "edited by several"));
          if (file.incomplete) flags.push(this.text("含未完成成员", "includes unfinished work"));
          button.dataset.incomplete = String(file.incomplete);
          button.append(node("span", "turn-changes-path", file.path), node("span", "turn-changes-who", flags.join(" · ")));
          button.title = `${file.path}\n${flags.join(" · ")}`;
          button.addEventListener("click", () => this.o.open(file.path, "diff"));
          item.appendChild(button); list.appendChild(item);
        }
        parts.push(list);
        if (files.length > VISIBLE) {
          const more = node("button", "text-btn turn-changes-more", entry.expanded ? this.text("收起", "Show less") : this.text(`查看全部 ${files.length} 个文件`, `Show all ${files.length} files`)); more.type = "button";
          more.addEventListener("click", () => { entry.expanded = !entry.expanded; this.render(entry); });
          parts.push(more);
        }
      }
      parts.push(node("p", "turn-changes-note", this.text("来自成员持久交付中引擎观测到的 write/edit，不是当前 Git 状态；检查结论以各成员交付为准。", "From engine-observed write/edit in persisted member deliveries, not the current Git state; check results remain member-reported.")));
      if (view.reported.length) parts.push(node("p", "turn-changes-note", this.text(`${view.reported.join("、")} 的文件为旧版成员自报，未经引擎观测。`, `Files from ${view.reported.join(", ")} are legacy member reports, not engine-observed.`)));
      if (view.shell.length) parts.push(node("p", "turn-changes-note", this.text(`${view.shell.join("、")} 运行或尝试过终端命令，其文件影响未逐项追踪。`, `${view.shell.join(", ")} ran or attempted shell commands; their file effects were not tracked per path.`)));
      entry.body.replaceChildren(...parts);
    }
  }
  // Group chat: the settled-turn cards ("本轮改动", "本轮用量") collapse into one
  // line of small links under the Leader's summary. Each link opens its card's
  // existing body below; loading and data stay inside the cards themselves. The
  // card's live title/meta nodes move into the link (so async updates show) and
  // restore() hands them back when the same card is laid out as a normal card
  // again (the conversation switched to a single-Bot view).
  const footers = new Map();
  TurnChanges.footer = (group, cards) => {
    cards = cards.filter(Boolean);
    if (!cards.length) return null;
    let box = footers.get(group.id);
    if (!box) {
      box = node("div", "turn-footer"); box._links = node("div", "turn-footer-links"); box.appendChild(box._links);
      footers.set(group.id, box); if (footers.size > 128) footers.delete(footers.keys().next().value);
    }
    const links = cards.map(card => {
      if (!card._link) {
        const link = node("button", "turn-footer-link"); link.type = "button"; link.dataset.for = card.className;
        link.addEventListener("click", () => { card.open = !card.open; link.setAttribute("aria-expanded", String(card.open)); });
        card._link = link; card._summary = card.children[0];
      }
      const parts = Array.from(card._summary?.children || []);
      if (parts.length) card._link.append(...parts);
      card._link.setAttribute("aria-expanded", String(!!card.open));
      return card._link;
    });
    const sync = (parent, nodes) => { nodes.forEach((child, index) => { if (parent.children[index] !== child) parent.insertBefore(child, parent.children[index] || null); }); for (const child of Array.from(parent.children).slice(nodes.length)) child.remove(); };
    sync(box._links, links); sync(box, [box._links, ...cards]);
    return box;
  };
  TurnChanges.restore = card => {
    if (card?._link && card._summary && card._link.children.length) card._summary.append(...Array.from(card._link.children));
    return card;
  };
  window.BotsTeamTurnChanges = TurnChanges;
})();
