// Read-only turn file list from successful tool events and durable deliveries.
// The diff uses only retained changes from that turn, never the current Git state.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const { node } = window.BotsTeamDom;
  const VISIBLE = 12;
  // These are literal filenames from tools, not Markdown URLs (# and % are data).
  function receiptPath(value, root) {
    // Windows workspaces (C:\… or \\server\… roots) report native "\" paths and
    // compare case-insensitively; POSIX roots keep the strict rules.
    const windows = /^(?:[A-Za-z]:[\\/]|\\\\)/.test(String(root || ""));
    if (windows && typeof value === "string") value = value.replace(/\\/g, "/");
    if (typeof value !== "string" || /[\\\x00-\x1f]|\[(?:bounded|redacted)\]/.test(value)) return null;
    const prefix = String(root || "").replace(/\\/g, "/").replace(/\/+$/, "");
    const under = prefix && (windows ? value.toLowerCase().startsWith(prefix.toLowerCase() + "/") : value.startsWith(prefix + "/"));
    const path = (under ? value.slice(prefix.length+1) : value).replace(/^(\.\/)+/, "");
    return path.length <= 512 && !/[\\:\x00-\x1f]/.test(path) && path.split("/").every(part => part && part !== "." && part !== "..") ? path : null;
  }
  class TurnChanges {
    // options: api(url), project(), language(), open(path), name(employeeID), review(taskID, projectID)?
    constructor(options) { this.o = options; this.cards = new Map(); this.requests = new Map(); this.scope = ""; }
    // Re-selecting the same project keeps cached summaries; stamps still detect changes.
    reset() { const scope = this.o.project()?.id || ""; if (scope === this.scope && this.cards.size) return; this.cards.clear(); this.requests.clear(); this.scope = scope; }
    // Single-Bot chats have no footer line: show the card directly.
    single(group) { return this.card(group); }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    card(group, latest) {
      const project = this.o.project(), root = group.root;
      if (!project || (root?.project_id && root.project_id !== project.id) || !group.children.every(task => terminal(task.status))) return null;
      const rootPaths = (group.entries || []).find(entry => entry.kind === "user" && entry.task.id === group.id)?.changedFiles || [];
      const paths = rootPaths.filter(path => receiptPath(path, window.BotsTeamWorkspace.root(project)));
      const rootFiles = root && paths.length ? {task_id:root.id, employee_id:root.assigned_employee_id, status:root.status, changed_files:paths, observed:true} : null;
      if (!group.children.length && (!rootFiles || !terminal(root.status))) return null;
      if (this.scope !== project.id) this.reset();
      // Order-independent: replayed events can reorder members without changing them.
      const stamp = group.children.map(task => `${task.id}:${task.status}:${task.updated_at || ""}`).sort().join("|");
      const rootStamp = JSON.stringify(rootFiles);
      let entry = this.cards.get(group.id);
      if (!entry) {
        const el = node("details", "turn-changes"), summary = node("summary", "turn-changes-head"), title = node("span", "turn-changes-title"), meta = node("span", "turn-changes-meta"), body = node("div", "turn-changes-body");
        summary.append(title, meta); el.append(summary, body); el.dataset.parentTaskId = group.id;
        entry = { el, title, meta, body, projectID:project.id, stamp: null, data: null, expanded: false, rootFiles:null, rootStamp:"" };
        el.open = false;
        el.addEventListener("toggle", () => { if (el.open) this.load(group.id, entry); });
        if (this.o.review) {
          // "审阅全部": every hunk of the turn in one commentable view.
          const review = node("button", "turn-footer-link turn-footer-review"); review.type = "button";
          review.addEventListener("click", event => { event.preventDefault?.(); event.stopPropagation?.(); this.o.review(group.id, entry.projectID); });
          summary.appendChild(review); el._extra = entry.review = review;
        }
        this.cards.set(group.id, entry);
      }
      const changed = entry.stamp !== stamp || entry.rootStamp !== rootStamp || entry.language !== this.o.language();
      if (entry.stamp !== stamp) { entry.stamp = stamp; entry.data = group.children.length ? null : []; entry.body.replaceChildren(); }
      entry.rootStamp = rootStamp; entry.rootFiles = rootFiles; entry.language = this.o.language();
      if (changed) this.render(entry);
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
        const paths = [...new Set((member.changed_files || []).map(path => receiptPath(path, root)).filter(Boolean))];
        if (member.shell) shell.push(name);
        if (paths.length && !member.observed) reported.push(name);
        for (const path of paths) {
          const file = files.get(path) || { path, members: [], owners: [], incomplete: false };
          file.owners.push({task:member.task_id, name});
          if (!file.members.includes(name)) file.members.push(name);
          if (member.status !== "completed") file.incomplete = true;
          files.set(path, file);
        }
      }
      return { files: [...files.values()], shell, reported, owners: new Set(members.filter(m => (m.changed_files || []).length).map(m => m.employee_id)).size };
    }
    render(entry) {
      entry.title.textContent = this.text("本轮改动", "Changes this turn");
      if (entry.review) {
        entry.review.textContent = this.text("审阅全部", "Review all");
        entry.review.setAttribute("aria-label", this.text("审阅全部本轮改动并批注", "Review and comment on all changes this turn"));
        entry.review.hidden = !!entry.data && !this.summarize(entry.rootFiles ? [entry.rootFiles, ...entry.data] : entry.data).files.length;
      }
      if (!entry.data) {
        entry.meta.textContent = entry.loading ? this.text("读取中…", "Loading…") : entry.error ? this.text("读取失败", "Failed to load") : "";
        if (entry.error) {
          const retry = node("button", "text-btn", this.text("重新读取", "Retry")); retry.type = "button";
          retry.addEventListener("click", () => { entry.error = ""; this.load(entry.el.dataset.parentTaskId, entry); });
          entry.body.replaceChildren(node("p", "turn-changes-note", entry.error), retry);
        } else if (entry.loading) entry.body.replaceChildren(node("p", "turn-changes-note", this.text("读取成员交付…", "Reading member deliveries…")));
        return;
      }
      const view = this.summarize(entry.rootFiles ? [entry.rootFiles, ...entry.data] : entry.data), { files } = view;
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
          const label = this.text("查看差异", "View diff");
          const tail = node("span", "turn-changes-action", label); tail.setAttribute("aria-hidden", "true");
          button.append(node("span", "turn-changes-path", file.path), node("span", "turn-changes-who", flags.join(" · ")), tail);
          button.title = `${label} · ${file.path}\n${flags.join(" · ")}`;
          button.setAttribute("aria-label", `${label} · ${file.path}`);
          button.addEventListener("click", () => this.o.open(file.path, entry.el.dataset.parentTaskId, entry.projectID, file.owners));
          item.appendChild(button); list.appendChild(item);
        }
        parts.push(list);
        if (files.length > VISIBLE) {
          const more = node("button", "text-btn turn-changes-more", entry.expanded ? this.text("收起", "Show less") : this.text(`查看全部 ${files.length} 个文件`, `Show all ${files.length} files`)); more.type = "button";
          more.addEventListener("click", () => { entry.expanded = !entry.expanded; this.render(entry); });
          parts.push(more);
        }
      }
      parts.push(node("p", "turn-changes-note", this.text("来自本轮写入事件和成员交付，不是当前 Git 状态。点击文件查看当时保留的差异。", "From recorded writes and member deliveries, not the current Git state. Select a file to view its retained diff.")));
      if (view.reported.length) parts.push(node("p", "turn-changes-note", this.text(`${view.reported.join("、")} 的文件为旧版成员自报，未经引擎观测。`, `Files from ${view.reported.join(", ")} are legacy member reports, not engine-observed.`)));
      if (view.shell.length) parts.push(node("p", "turn-changes-note", this.text(`${view.shell.join("、")} 运行或尝试过终端命令，其文件影响未逐项追踪。`, `${view.shell.join(", ")} ran or attempted shell commands; their file effects were not tracked per path.`)));
      entry.body.replaceChildren(...parts);
    }
  }
  TurnChanges.renderPatch = (viewer, data, english, employeeName, owners) => {
    const t = (zh, en) => english ? en : zh, ops = data.operations, content = node("div", "diff-content");
    viewer.replaceChildren(content);
    const note = text => content.appendChild(node("p", "turn-changes-note", text));
    if (!ops.length) return note(t("没有保留该文件的差异。写入可能来自旧轮次、已过期的记录、二进制，或未提供差异的 Shell / 原生工具。不会读取当前文件替代。", "Diff unavailable: the receipt may be old or expired, binary, or from a shell or native tool that did not report a diff. The current file is not a substitute."));
    note(t("按写入顺序显示当时保留的增删行，不是当前 Git 状态或整轮净差异。", "Retained additions and deletions, in write order. This is neither the current Git state nor a net turn diff."));
    if (data.omitted_earlier) note(t("仅显示最近 32 次写入。", "Only the latest 32 writes are shown."));
    for (const owner of owners || []) if (!ops.some(op => op.task_id === owner.task)) note(t(`${owner.name}：没有保留的差异。`, `${owner.name}: no retained diff.`));
    for (const op of ops) {
      const group = node("section", "diff-hunk"), who = employeeName?.(op.employee_id) || op.employee_id, time = new Date(op.at).toLocaleTimeString(english ? "en" : "zh");
      const tool = op.source === "acp" ? t("Antigravity 工具报告", "Antigravity tool report") : op.tool;
      const head = node("div", "diff-hunk-header", `${who} · ${tool} · ${time}${op.created ? t(" · 新建", " · created") : ""}`); head.title = `${op.task_id} · ${op.at}`; group.appendChild(head); content.appendChild(group);
      if (op.reason || !op.lines?.length) {
        group.appendChild(node("p", "turn-changes-note", op.reason === "private" ? t("涉及可能的敏感数据，未保留差异。", "Potentially sensitive data; diff not retained.") : op.reason ? t("改动超过记录上限，未保留差异。", "Change exceeded the retention limit; diff unavailable.") : t("已写入，文本没有变化。", "Write completed with no text change."))); continue;
      }
      for (const line of op.lines) {
        const row = node("div", `diff-line ${line.kind === "+" ? "add" : "del"}`), text = line.text.endsWith("\r\n") ? line.text.slice(0,-2) + " ␍" : line.text.endsWith("\n") ? line.text.slice(0,-1) : line.text + t(" 〔无行尾换行〕", " [no final newline]");
        row.append(node("span", "diff-line-gutter", line.kind), node("span", "diff-line-text", `${line.number} │ ${text}`)); group.appendChild(row);
      }
    }
  };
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
      const parts = Array.from(card._summary?.children || []).filter(child => child !== card._extra);
      if (parts.length) card._link.append(...parts);
      card._link.setAttribute("aria-expanded", String(!!card.open));
      return card._extra ? [card._link, card._extra] : [card._link];
    }).flat();
    const sync = (parent, nodes) => { nodes.forEach((child, index) => { if (parent.children[index] !== child) parent.insertBefore(child, parent.children[index] || null); }); for (const child of Array.from(parent.children).slice(nodes.length)) child.remove(); };
    sync(box._links, links); sync(box, [box._links, ...cards]);
    return box;
  };
  TurnChanges.restore = card => {
    if (card?._link && card._summary && card._link.children.length) card._summary.append(...Array.from(card._link.children));
    if (card?._extra && card._summary && card._summary.lastChild !== card._extra) card._summary.appendChild(card._extra);
    return card;
  };
  TurnChanges.receiptPath = receiptPath;
  window.BotsTeamTurnChanges = TurnChanges;
})();
