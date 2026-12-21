// 本轮审阅: a read-only, cross-file review of one turn inside the workbench
// Files tab (no extra tab). Line comments join the conversation's draft
// comments (ReviewComments) with an author hint; "send back" always goes
// through the coordinator: Steer while the turn runs, a new turn once it ended.
// Nothing here reads the current file as a stand-in for the turn's result.
(function () {
  "use strict";
  const { node } = window.BotsTeamDom;
  const SEGMENT = 12, MAX_DIFF_BYTES = 512 * 1024, MAX_EDITS = 2000, CONCURRENCY = 3, POLL_MS = 5000, EVIDENCE_POLLS = 60;
  const NO_SNAPSHOT = ["ssh", "not_git_repository", "workspace_unavailable"];
  // "已看" per turn on this device: projectID + conversation scope + root task, path -> review_version.
  const VIEWED_PREFIX = "botsteam_turn_viewed:", VIEWED_MAX = 200;
  // The server's per-file content version. Without one nothing is restored from storage.
  const versionOf = summary => typeof summary?.review_version === "string" && summary.review_version.length > 0 && summary.review_version.length <= 256 ? summary.review_version : "";

  // Unified diff text -> hunks of rows with old/new line numbers.
  function parseUnified(diff) {
    const hunks = [];
    let hunk = null, oldLine = 1, newLine = 1;
    for (const line of String(diff || "").split("\n")) {
      const head = /^@@\s+-(\d+)(?:,\d+)?\s+\+(\d+)(?:,\d+)?\s+@@/.exec(line);
      if (head) { oldLine = Number(head[1]) || 1; newLine = Number(head[2]) || 1; hunk = { header: line, rows: [] }; hunks.push(hunk); continue; }
      if (!hunk || !line || line.startsWith("\\")) continue;
      const kind = line[0] === "+" ? "add" : line[0] === "-" ? "del" : "context";
      hunk.rows.push({ kind, oldLine: kind === "add" ? 0 : oldLine++, newLine: kind === "del" ? 0 : newLine++, text: line.slice(1) });
    }
    return hunks;
  }
  // Mirrors the server's 512 KiB / 2000-edit guard so a large response is never drawn line by line.
  function oversized(data) {
    if (data?.truncated) return true;
    const diff = String(data?.diff || "");
    if (diff.length > MAX_DIFF_BYTES) return true;
    let edits = 0;
    for (const line of diff.split("\n")) if ((line[0] === "+" || line[0] === "-") && !line.startsWith("+++") && !line.startsWith("---") && ++edits > MAX_EDITS) return true;
    return (data?.operations || []).reduce((sum, op) => sum + (op.lines?.length || 0), 0) > MAX_EDITS;
  }
  function summarize(files) {
    let additions = 0, deletions = 0, partial = false;
    const members = new Set();
    for (const file of files) {
      if (file.stats_known) { additions += Number(file.additions) || 0; deletions += Number(file.deletions) || 0; } else partial = true;
      for (const author of file.authors || []) if (author.employee_id) members.add(author.employee_id);
    }
    return { files: files.length, additions, deletions, partial, members: members.size };
  }
  const signature = file => JSON.stringify([file.review_version ?? null, file.status, file.baseline, file.additions, file.deletions, file.stats_known, file.truncated, file.binary, file.has_running, file.has_unfinished, (file.authors || []).map(a => `${a.task_id}:${a.status}`)]);
  const validPath = path => typeof path === "string" && path.length > 0 && path.length <= 512 && !/[\\\x00-\x1f]/.test(path) && path.split("/").every(part => part && part !== "." && part !== "..");

  class TurnReview {
    // options: api, project(), language(), scope(), name(id), comments(), evidence(), host(),
    // task(id), send(rootID) -> Promise<{mode}>, inspect(taskID), snapshot(path, rootID, back), notice(text, error),
    // restore() -> TurnRestore, running() shows running conversations, copy(text) -> Promise
    constructor(options) { this.o = options; this.marks = new Map(); this.viewedScope = ""; this.state = null; this.storageFailed = false; }
    english() { return this.o.language() === "en"; }
    text(zh, en) { return this.english() ? en : zh; }
    name(id) { return this.o.name?.(id) || id || ""; }
    get current() { return this.state && !this.state.closed ? this.state : null; }

    // "已看" marks: a file version the user ticked. Versioned marks persist on this device
    // per project + conversation + root turn and come back only for the same version; a
    // mark without a server version lasts for this conversation visit only. Opening a
    // file never marks it, and a mark is never a server-side verification.
    syncViewedScope() { const scope = String(this.o.scope?.() || ""); if (scope !== this.viewedScope) { this.marks.clear(); this.viewedScope = scope; } }
    storage() { if (this.o.storage !== undefined) return this.o.storage; try { return typeof localStorage === "undefined" ? null : localStorage; } catch { return null; } }
    viewedKey(s) { return VIEWED_PREFIX + JSON.stringify([s.projectID, s.scope, s.rootID || s.id]); }
    marksFor(s) {
      this.syncViewedScope();
      const key = this.viewedKey(s);
      let marks = this.marks.get(key);
      if (marks) return marks;
      marks = new Map();
      if (s.rootID) {
        try {
          const saved = JSON.parse(this.storage()?.getItem(key) || "null");
          if (saved?.v === 1 && saved.files && typeof saved.files === "object") for (const [path, version] of Object.entries(saved.files)) if (validPath(path) && typeof version === "string" && version) marks.set(path, version);
        } catch { /* unreadable storage: start empty, in memory */ }
        this.marks.set(key, marks);
      }
      return marks;
    }
    isViewed(s, f) {
      const mark = f ? this.marksFor(s).get(f.path) : undefined, version = versionOf(f?.summary);
      return mark !== undefined && (version ? mark === version : mark === "");
    }
    viewedCount(s) { return s.order.filter(path => this.isViewed(s, s.files.get(path))).length; }
    persistViewed(s) {
      if (!s.rootID) return;
      const key = this.viewedKey(s), files = {};
      for (const [path, version] of this.marksFor(s)) if (version) files[path] = version;
      const store = this.storage();
      if (!store) return;
      try {
        if (!Object.keys(files).length) store.removeItem?.(key);
        else { store.setItem(key, JSON.stringify({ v: 1, at: Date.now(), files })); this.pruneViewed(store); }
        this.storageFailed = false;
      } catch { this.storageFailed = true; } // memory keeps working; the note says it will not last
    }
    // Keeps the newest VIEWED_MAX turns.
    pruneViewed(store) {
      if (!Number.isInteger(store.length) || typeof store.key !== "function" || store.length <= VIEWED_MAX) return;
      const entries = [];
      for (let i = 0; i < store.length; i++) { const key = store.key(i); if (key?.startsWith(VIEWED_PREFIX)) { let at = 0; try { at = Number(JSON.parse(store.getItem(key))?.at) || 0; } catch { /* oldest */ } entries.push([at, key]); } }
      if (entries.length <= VIEWED_MAX) return;
      entries.sort((a, b) => a[0] - b[0]);
      for (const [, key] of entries.slice(0, entries.length - VIEWED_MAX)) store.removeItem?.(key);
    }
    // A mark whose version no longer matches is dropped, so an older reading never
    // counts for new content (and does not come back if the version flips back).
    dropStaleMark(s, f, changed = false) {
      const marks = this.marksFor(s), mark = marks.get(f.path);
      if (mark === undefined) return false;
      const version = versionOf(f.summary);
      if (version ? mark === version : mark === "" && !changed) return false;
      marks.delete(f.path); this.persistViewed(s);
      return true;
    }

    open(taskID, projectID, options = {}) {
      const project = this.o.project();
      if (!taskID || !project || project.id !== projectID) return false;
      const live = this.current;
      if (live && live.projectID === projectID && live.scope === String(this.o.scope?.() || "") && (live.id === taskID || live.rootID === taskID || live.members.has(taskID))) {
        if (options.focus) this.focus(live, options.focus);
        return true;
      }
      this.syncViewedScope();
      const s = { id: taskID, rootID: "", projectID, scope: String(this.o.scope?.() || ""), members: new Set(), files: new Map(), order: [], limit: SEGMENT, focus: options.focus || "", active: 0, closed: false, tocCollapsed: true, evidenceOpen: true, sequence: 0 };
      this.build(s);
      const host = this.o.host?.();
      if (!host?.mountTurnPane) return false;
      if (!host.mountTurnPane(s.els.pane, () => this.closed(s))) return true; // the host already said why
      this.state = s;
      s.unsubscribe = this.o.comments?.()?.subscribe?.(() => { if (!s.closed) this.renderBar(s); });
      s.restoreOff = this.restoreUI()?.on?.((rootID, reason) => {
        if (s.closed) return;
        if (s.rootID) { if (rootID === s.rootID || rootID === "*") this.restoreChanged(s, reason); }
        else this.restoreBeforeRoot(s, rootID); // directory not back yet
      });
      this.renderBar(s);
      this.loadDirectory(s);
      this.loadEvidence(s);
      return true;
    }
    close() { if (this.current) this.o.host?.()?.closeTurn?.(); }
    // The conversation's workspace state changed (switch, finish, Loop): only the finish controls update.
    refreshWorkspace() { const s = this.current; if (s?.data) this.o.workspace?.()?.renderReview(s.els.workspace, this.o.task?.(s.rootID)); }
    closed(s) {
      s.closed = true; clearTimeout(s.timer); clearTimeout(s.evTimer); s.unsubscribe?.(); s.restoreOff?.();
      if (this.state === s) this.state = null;
    }
    stale(s, sequence) { return s.closed || this.state !== s || this.o.project()?.id !== s.projectID || (sequence !== undefined && sequence !== s.sequence); }

    build(s) {
      const t = (zh, en) => this.text(zh, en), els = {};
      els.pane = node("section", "turn-review"); els.pane.setAttribute("aria-label", t("本轮审阅", "Turn review"));
      els.scroll = node("div", "turn-review-scroll");
      els.head = node("header", "turn-review-head");
      const bar = node("div", "turn-review-titlebar");
      els.title = node("h3", "turn-review-title", t("本轮审阅 · 只读", "Turn review · read only"));
      els.turn = node("span", "turn-review-turn");
      els.close = node("button", "text-btn turn-review-close", t("关闭", "Close")); els.close.type = "button";
      els.close.setAttribute("aria-label", t("关闭本轮审阅", "Close turn review"));
      els.close.addEventListener("click", () => this.close());
      bar.append(els.title, els.turn, els.close);
      els.stats = node("p", "turn-review-stats", t("读取本轮目录…", "Reading this turn’s files…"));
      els.baseline = node("p", "turn-review-baseline");
      els.evidence = node("div", "turn-review-evidence");
      els.notices = node("div", "turn-review-notices"); els.notices.setAttribute("role", "status");
      els.restore = node("div", "turn-review-restore"); els.restore.hidden = true;
      els.workspace = node("div", "turn-review-workspace"); els.workspace.hidden = true;
      els.head.append(bar, els.stats, els.baseline, els.evidence, els.restore, els.workspace, els.notices);
      els.main = node("div", "turn-review-main");
      els.toc = node("nav", "turn-review-toc is-collapsed"); els.toc.setAttribute("aria-label", t("本轮文件目录", "Files in this turn"));
      els.tocToggle = node("button", "turn-review-toc-toggle"); els.tocToggle.type = "button";
      els.tocBody = node("div", "turn-review-toc-body"); els.tocBody.id = `turn-review-toc-${Math.random().toString(36).slice(2, 10)}`;
      els.tocToggle.setAttribute("aria-controls", els.tocBody.id); els.tocToggle.setAttribute("aria-expanded", "false");
      els.tocToggle.addEventListener("click", () => { s.tocCollapsed = !s.tocCollapsed; this.renderTocState(s); });
      els.viewedNote = node("p", "turn-review-note");
      els.list = node("ul", "turn-review-toc-list");
      els.tocMore = node("button", "text-btn turn-review-more"); els.tocMore.type = "button"; els.tocMore.hidden = true;
      els.tocMore.addEventListener("click", () => this.more(s));
      els.tocBody.append(els.viewedNote, els.list, els.tocMore);
      els.toc.append(els.tocToggle, els.tocBody);
      els.files = node("div", "turn-review-files");
      els.filesMore = node("button", "grok-btn grok-btn-subtle turn-review-more"); els.filesMore.type = "button"; els.filesMore.hidden = true;
      els.filesMore.addEventListener("click", () => this.more(s));
      els.main.append(els.toc, els.files);
      els.scroll.append(els.head, els.main);
      els.footer = node("footer", "turn-review-bar");
      els.count = node("span", "turn-review-count");
      els.route = node("span", "turn-review-route");
      els.barNote = node("p", "turn-review-bar-note"); els.barNote.setAttribute("role", "status");
      els.send = node("button", "grok-btn grok-btn-primary turn-review-send", t("发回团队修改", "Send back to team")); els.send.type = "button";
      els.send.addEventListener("click", () => this.sendBack(s));
      els.actions = node("div", "turn-review-bar-actions"); els.actions.append(els.send);
      els.summary = node("p", "turn-review-summary"); els.summary.hidden = true;
      const info = node("div", "turn-review-bar-info"); info.append(els.count, els.route);
      els.footer.append(info, els.actions, els.summary, els.barNote);
      els.pane.append(els.scroll, els.footer);
      s.els = els;
      this.skeleton(s);
    }
    skeleton(s) {
      const bars = n => Array.from({ length: n }, () => { const item = node("li", "turn-review-skeleton"); item.setAttribute("aria-hidden", "true"); return item; });
      s.els.list.replaceChildren(...bars(4));
      const block = node("div", "turn-review-skeleton-block"); block.setAttribute("aria-hidden", "true");
      s.els.files.replaceChildren(block);
      s.els.tocToggle.textContent = this.text("文件目录 · 读取中…", "Files · loading…");
    }

    async loadDirectory(s, refresh = false) {
      const sequence = refresh ? s.sequence : ++s.sequence;
      try {
        const response = await this.o.api(`/api/tasks/${encodeURIComponent(s.id)}/review?project_id=${encodeURIComponent(s.projectID)}`);
        const data = await response.json();
        if (this.stale(s, sequence)) return;
        if (!response.ok) throw new Error(response.status === 404 ? this.text("找不到该轮，或它不属于当前项目。", "Turn not found in this project.") : data?.error || `HTTP ${response.status}`);
        if (!data || data.project_id !== s.projectID || typeof data.task_id !== "string" || !data.task_id || !Array.isArray(data.files)) throw new Error("Review belongs to a different task or project");
        if (refresh) return this.merge(s, data);
        s.rootID = data.task_id; s.data = data; s.error = "";
        s.files.clear(); s.order = [];
        for (const file of data.files) this.addFile(s, file);
        const focus = s.focus ? s.order.indexOf(s.focus) : -1;
        s.limit = Math.max(SEGMENT, Math.ceil((focus + 1) / SEGMENT) * SEGMENT);
        this.render(s);
        // Root identity is known now: evidence read for another root is read
        // again, otherwise its display is re-checked against this root's lock.
        s.restorePending = this.restorePending(s);
        if (s.evReloadOnRoot || s.evidence && s.evidence.task_id !== s.rootID) { s.evReloadOnRoot = false; s.evRefreshing = true; this.loadEvidence(s); } else this.renderEvidence(s);
        if (focus >= 0) this.focus(s, s.focus, true);
        this.schedule(s);
        this.loadRestore(s);
      } catch (error) {
        if (this.stale(s, sequence)) return;
        if (refresh) { this.schedule(s); return; }
        s.error = error.message || String(error);
        this.renderDirectoryError(s);
        if (s.evReloadOnRoot) { s.evReloadOnRoot = false; this.loadEvidence(s); } // never left waiting on a root that will not come
      }
    }
    addFile(s, summary) {
      if (!validPath(summary?.path) || s.files.has(summary.path)) return null;
      const f = { path: summary.path, summary, sig: signature(summary), status: "idle", rows: [] };
      for (const author of summary.authors || []) if (author.task_id) s.members.add(author.task_id);
      s.files.set(f.path, f); s.order.push(f.path);
      if (s.rootID) this.dropStaleMark(s, f);
      return f;
    }
    renderDirectoryError(s) {
      const retry = node("button", "text-btn", this.text("重新读取", "Retry")); retry.type = "button";
      retry.addEventListener("click", () => { this.skeleton(s); s.els.stats.textContent = this.text("读取本轮目录…", "Reading this turn’s files…"); this.loadDirectory(s); });
      const box = node("div", "turn-review-error"); box.setAttribute("role", "alert");
      box.append(node("p", "", this.text("本轮目录读取失败：", "Could not read this turn: ") + s.error), retry);
      s.els.stats.textContent = this.text("读取失败", "Failed to load");
      s.els.list.replaceChildren(); s.els.files.replaceChildren(box);
      s.els.tocToggle.textContent = this.text("文件目录", "Files");
    }

    render(s) {
      this.renderHead(s);
      s.els.list.replaceChildren(); s.els.files.replaceChildren();
      if (!s.order.length) {
        s.els.files.appendChild(node("p", "turn-review-empty", s.data.shell_untracked ? this.text("本轮没有逐项追踪到文件写入；成员运行过终端命令，其文件影响未逐项追踪。", "No per-file writes were tracked this turn; members ran shell commands whose file effects were not tracked.") : this.text("本轮没有记录到文件改动。", "No file changes were recorded this turn.")));
      }
      this.extend(s);
      this.renderTocState(s);
      if (!s.tocInit) { s.tocInit = true; const width = s.els.pane.getBoundingClientRect?.().width; s.tocCollapsed = !!width && width < 560; this.renderTocState(s); }
    }
    // Appends entries up to the current segment limit; never reorders what is already shown.
    extend(s) {
      const shown = s.order.slice(0, s.limit);
      for (const path of shown) {
        const f = s.files.get(path);
        if (!f.item) { this.buildEntry(s, f); s.els.list.appendChild(f.item); }
        if (!f.section) { this.buildSection(s, f); s.els.files.appendChild(f.section); }
      }
      const rest = s.order.length - shown.length;
      for (const button of [s.els.tocMore, s.els.filesMore]) {
        button.hidden = rest <= 0;
        button.textContent = rest > 0 ? this.text(`继续加载 ${Math.min(rest, SEGMENT)} 个文件（还有 ${rest} 个）`, `Load ${Math.min(rest, SEGMENT)} more file${rest === 1 ? "" : "s"} (${rest} left)`) : "";
      }
      if (rest > 0) s.els.files.appendChild(s.els.filesMore); else s.els.filesMore.remove?.();
      this.pump(s);
    }
    more(s) { s.limit += SEGMENT; this.extend(s); this.renderTocState(s); }

    flags(f) {
      const t = (zh, en) => this.text(zh, en), summary = f.summary, flags = [];
      if (summary.multiple_authors) flags.push(["multi", t("多人修改", "Several authors")]);
      if (summary.has_running) flags.push(["running", t("未完成 · 仍在写入", "Unfinished · still writing")]);
      else if (summary.has_unfinished) flags.push(["unfinished", t("含未完成成员", "Includes unfinished work")]);
      if (f.detail?.drifted === true) flags.push(["drift", t("本轮后又被修改", "Changed after this turn")]);
      if (f.restored) flags.push(["restored", t("已还原", "Restored")]);
      if (f.missingRecord) flags.push(["untracked", t("未逐项追踪", "Not tracked per write")]);
      return flags;
    }
    authors(f) {
      const names = [...new Set((f.summary.authors || []).map(author => this.name(author.employee_id)).filter(Boolean))];
      return names;
    }
    counts(summary) {
      const t = (zh, en) => this.text(zh, en);
      if (summary.binary) return t("二进制", "binary");
      if (!summary.stats_known) return t("增删行未知", "line counts unknown");
      return `+${Number(summary.additions) || 0} −${Number(summary.deletions) || 0}`;
    }
    buildEntry(s, f) {
      const item = node("li", "turn-review-entry"), check = node("input", "turn-review-viewed"), go = node("button", "turn-review-entry-go");
      check.type = "checkbox"; go.type = "button";
      check.addEventListener("change", () => this.setViewed(s, f, check.checked));
      go.addEventListener("click", () => { this.focus(s, f.path); if (s.els.pane.getBoundingClientRect?.().width < 560) { s.tocCollapsed = true; this.renderTocState(s); } });
      f.item = item; f.check = check; f.go = go;
      item.append(check, go);
      this.renderEntry(s, f);
    }
    renderEntry(s, f) {
      const t = (zh, en) => this.text(zh, en), names = this.authors(f), flags = this.flags(f), viewed = this.isViewed(s, f);
      const who = names.length ? names.join(t("、", ", ")) : t("作者未知", "author unknown");
      const flagBox = node("span", "turn-review-flags");
      for (const [kind, label] of flags) { const flag = node("span", `turn-review-flag is-${kind}`, label); flagBox.appendChild(flag); }
      f.go.replaceChildren(node("span", "turn-review-entry-path", f.path), node("span", "turn-review-entry-meta", `${who} · ${this.counts(f.summary)}`), flagBox);
      f.go.setAttribute("aria-label", [t(`查看 ${f.path}`, `Go to ${f.path}`), who, ...flags.map(flag => flag[1]), viewed ? t("已看", "viewed") : ""].filter(Boolean).join(" · "));
      f.check.checked = viewed;
      f.check.setAttribute("aria-label", t(`已看 ${f.path}`, `Viewed ${f.path}`));
      f.item.classList.toggle("is-viewed", viewed);
      f.item.dataset.incomplete = String(!!(f.summary.has_running || f.summary.has_unfinished));
    }
    buildSection(s, f) {
      const section = node("section", "turn-review-file"), head = node("header", "turn-review-file-head"), notes = node("div", "turn-review-file-notes"), body = node("div", "turn-review-file-body");
      const restore = node("div", "turn-review-file-restore"); restore.hidden = true;
      section.tabIndex = -1; section.dataset.path = f.path;
      f.section = section; f.head = head; f.notes = notes; f.body = body; f.restoreBox = restore;
      section.append(head, restore, notes, body);
      this.renderSectionHead(s, f);
      this.renderFileRestore(s, f);
      this.renderFile(s, f);
    }
    renderSectionHead(s, f) {
      const t = (zh, en) => this.text(zh, en), names = this.authors(f), summary = f.summary;
      const labels = { modified: t("已修改", "Modified"), added: t("新增", "Added"), deleted: t("已删除", "Deleted"), renamed: t("重命名", "Renamed"), recorded: t("写入记录", "Recorded writes") };
      const status = node("span", `diff-status-pill ${["modified", "added", "deleted"].includes(summary.status) ? summary.status : "modified"}`, labels[summary.status] || summary.status || labels.recorded);
      const viewed = node("label", "turn-review-viewed-label"), box = node("input", "turn-review-viewed");
      box.type = "checkbox"; box.checked = this.isViewed(s, f);
      box.addEventListener("change", () => this.setViewed(s, f, box.checked));
      viewed.append(box, node("span", "", t("已看", "Viewed")));
      const flags = node("span", "turn-review-flags");
      for (const [kind, label] of this.flags(f)) flags.appendChild(node("span", `turn-review-flag is-${kind}`, label));
      const path = node("h4", "turn-review-file-path", f.path);
      f.head.replaceChildren(path, status, node("span", "turn-review-file-counts", this.counts(summary)), node("span", "turn-review-file-who", names.length ? names.join(t("、", ", ")) : t("作者未知（仅快照记录）", "Author unknown (snapshot only)")), flags, viewed);
      f.headCheck = box;
      f.section.classList.toggle("is-viewed", box.checked);
    }
    // Only this explicit tick records a mark, for the version shown right now.
    setViewed(s, f, on) {
      const marks = this.marksFor(s);
      if (on) marks.set(f.path, versionOf(f.summary)); else marks.delete(f.path);
      this.persistViewed(s);
      if (f.item) this.renderEntry(s, f);
      if (f.headCheck) f.headCheck.checked = on;
      f.section?.classList.toggle("is-viewed", on);
      this.renderHead(s);
      this.renderTocState(s);
    }
    renderTocState(s) {
      const viewed = this.viewedCount(s);
      s.els.toc.classList.toggle("is-collapsed", s.tocCollapsed);
      s.els.tocToggle.setAttribute("aria-expanded", String(!s.tocCollapsed));
      if (s.data) s.els.tocToggle.textContent = this.text(`文件目录 · ${s.order.length} 个 · 已看 ${viewed}`, `Files · ${s.order.length} · ${viewed} viewed`);
    }
    focus(s, path, initial = false) {
      const index = s.order.indexOf(path);
      if (index < 0) { if (!initial) this.o.notice?.(this.text(`本轮记录中没有 ${path}`, `${path} is not in this turn’s records`), true); return; }
      if (index >= s.limit) { s.limit = Math.ceil((index + 1) / SEGMENT) * SEGMENT; this.extend(s); this.renderTocState(s); }
      const f = s.files.get(path);
      if (f.status === "idle") { f.priority = true; this.pump(s); }
      for (const other of s.files.values()) other.item?.classList.toggle("is-current", other === f);
      f.section?.scrollIntoView?.({ block: "start" });
      f.section?.focus?.({ preventScroll: true });
    }

    canSnapshot(s) { return !!s.data && !NO_SNAPSHOT.includes(s.data.reason) && !window.BotsTeamWorkspace?.isRemote?.(this.o.project()); }
    baselineText(s) {
      const t = (zh, en) => this.text(zh, en), reason = s.data.reason;
      const why = {
        ssh: t("远端项目无本轮快照，只有写入记录。", "Remote (SSH) projects have no turn snapshot; showing recorded writes only."),
        not_git_repository: t("非 Git 目录，无本轮快照，只有写入记录。", "Not a Git repository: no turn snapshot, recorded writes only."),
        workspace_unavailable: t("工作区不可用，只有写入记录。", "Workspace unavailable: recorded writes only."),
        turn_running: t("本轮仍在运行，结束后才有快照对比；当前显示写入记录。", "The turn is still running; a snapshot comparison is available after it ends. Showing recorded writes."),
        snapshot_unavailable: t("本轮缺少结束快照，只显示写入记录，不用当前工作区冒充。", "This turn has no end snapshot; showing recorded writes, never the current workspace."),
        snapshot_diff_unavailable: t("快照对比失败，改为显示写入记录。", "Snapshot comparison failed; showing recorded writes instead."),
        workspace_changed: t("该轮所在的独立工作区已切换或移除；这里显示该轮自己的历史记录，不读取主目录的当前文件。", "This turn’s separate workspace was switched or removed; its own history is shown here, never the main folder’s current files.")
      }[reason] || "";
      const base = s.data.baseline === "turn_snapshot" ? t("对比基线：本轮起点快照 → 本轮结束快照（只读）", "Baseline: turn start snapshot → turn end snapshot (read only)") : t("对比基线：写入记录（按写入顺序保留的增删行，不是当前 Git 状态）", "Baseline: recorded writes (retained in write order; not the current Git state)");
      return why ? `${base} · ${why}` : base;
    }
    renderHead(s) {
      if (!s.data) return;
      const t = (zh, en) => this.text(zh, en), view = summarize(s.order.map(path => s.files.get(path).summary)), viewed = this.viewedCount(s);
      const task = this.o.task?.(s.rootID), running = this.running(s);
      s.els.turn.textContent = [task?.title ? `「${String(task.title).slice(0, 60)}」` : "", running ? t("运行中", "running") : ""].filter(Boolean).join(" · ");
      s.els.turn.title = s.rootID;
      const lines = view.partial ? t(`+${view.additions} −${view.deletions}（部分统计）`, `+${view.additions} −${view.deletions} (partial)`) : `+${view.additions} −${view.deletions}`;
      s.els.stats.textContent = t(`${view.files} 个文件 · ${lines} · ${view.members} 位成员 · 已看 ${viewed}/${view.files}`, `${view.files} file${view.files === 1 ? "" : "s"} · ${lines} · ${view.members} member${view.members === 1 ? "" : "s"} · ${viewed}/${view.files} viewed`);
      s.els.baseline.textContent = this.baselineText(s);
      const versioned = s.order.some(path => versionOf(s.files.get(path).summary));
      s.els.viewedNote.textContent = this.storageFailed ? t("本机无法保存「已看」，只在本次打开期间保留。", "“Viewed” marks cannot be saved on this device; they last while this review is open.")
        : versioned ? t("「已看」按文件版本保存在本机；文件再被修改会自动取消。它只是你的阅读记录，不代表服务端核验。", "“Viewed” marks are saved on this device per file version and clear when a file changes again. They record your reading, not a server check.")
        : t("「已看」只在本次会话中保留，切换会话后清除（服务端未提供文件版本）。", "“Viewed” marks last for this conversation only; switching conversations clears them (the server sent no file versions).");
      // Finishing a separate workspace (merge / branch / discard) for this conversation; the restore
      // controls above stay driven only by the server's restore-capabilities.
      this.o.workspace?.()?.renderReview(s.els.workspace, this.o.task?.(s.rootID));
      const notices = [];
      const notice = (kind, text, action) => { const item = node("p", `turn-review-notice is-${kind}`, text); if (action) item.appendChild(action); notices.push(item); };
      if (running) notice("running", t("成员仍在写入，内容会更新；新文件追加在末尾，不会打乱你已看的位置。", "Members are still writing; content will update. New files are appended at the end without moving what you have read."));
      if (s.finished) {
        const reload = node("button", "text-btn", t("刷新为最终结果", "Refresh to final result")); reload.type = "button";
        reload.addEventListener("click", () => this.reload(s));
        notice("finished", t("本轮已结束。", "This turn has ended. "), reload);
      }
      if (s.data.shell_untracked) notice("info", t("有成员运行过终端命令，其文件影响未逐项追踪。", "Members ran shell commands whose file effects were not tracked per file."));
      else if (s.data.incomplete) notice("info", t("写入记录不完整（超过读取上限或含无法识别的路径），以下可能遗漏文件。", "Recorded writes are incomplete (read limit or unrecognised paths); files may be missing below."));
      const drifted = s.order.filter(path => s.files.get(path).detail?.drifted === true).length;
      if (drifted) notice("drift", t(`${drifted} 个文件在本轮之后又被修改；下方仍显示本轮内容，批注按代码摘录定位。`, `${drifted} file${drifted === 1 ? " was" : "s were"} changed after this turn; the turn’s content is still shown and comments are anchored by code excerpt.`));
      s.els.notices.replaceChildren(...notices);
      this.renderBar(s);
    }
    running(s) {
      const task = this.o.task?.(s.rootID);
      if (task && task.id === s.rootID) return !["completed", "failed", "cancelled", "interrupted"].includes(task.status);
      return !!s.data?.running;
    }

    pump(s) {
      if (s.closed) return;
      while (s.active < CONCURRENCY) {
        const shown = s.order.slice(0, s.limit).map(path => s.files.get(path));
        const next = shown.find(f => f.status === "idle" && f.priority) || shown.find(f => f.status === "idle");
        if (!next) return;
        this.loadFile(s, next);
      }
    }
    async loadFile(s, f, baseline = "") {
      const sequence = s.sequence, attempt = f.attempt = (f.attempt || 0) + 1;
      f.status = "loading"; f.error = ""; f.priority = false; s.active++;
      this.renderFile(s, f);
      try {
        const response = await this.o.api(`/api/tasks/${encodeURIComponent(s.rootID)}/review/file?project_id=${encodeURIComponent(s.projectID)}&path=${encodeURIComponent(f.path)}${baseline ? `&baseline=${encodeURIComponent(baseline)}` : ""}`);
        const data = await response.json();
        if (this.stale(s, sequence) || f.attempt !== attempt) return;
        if (!response.ok) throw new Error(data?.error || `HTTP ${response.status}`);
        if (!data || data.task_id !== s.rootID || data.project_id !== s.projectID || data.path !== f.path || !Array.isArray(data.operations)) throw new Error("Review file belongs to a different task, project or path");
        f.detail = data; f.status = "ready"; f.updated = false;
        f.missingRecord = !data.diff && !data.operations.length && !data.binary && !data.truncated && data.reason !== "private";
      } catch (error) {
        if (this.stale(s, sequence) || f.attempt !== attempt) return;
        f.status = "error"; f.error = error.message || String(error);
      } finally {
        if (s.sequence === sequence) s.active--;
        if (!this.stale(s, sequence) && f.attempt === attempt) {
          this.renderFile(s, f); this.renderSectionHead(s, f); if (f.item) this.renderEntry(s, f);
          if (f.detail?.drifted === true) this.renderHead(s);
        }
        if (!this.stale(s, sequence)) this.pump(s);
      }
    }

    updatedNote(s, f) {
      const t = (zh, en) => this.text(zh, en), reload = node("button", "text-btn", t("重新读取", "Reload"));
      reload.type = "button"; reload.setAttribute("aria-label", t(`重新读取 ${f.path}`, `Reload ${f.path}`));
      reload.addEventListener("click", () => { f.updated = false; this.loadFile(s, f); });
      const item = node("p", "turn-review-file-note is-updated", t("该文件在你打开后有新的写入。", "This file has new writes since you opened it. "));
      item.appendChild(reload);
      return item;
    }
    renderFile(s, f) {
      if (!f.body) return;
      const t = (zh, en) => this.text(zh, en), english = this.english(), notes = [];
      const note = (kind, text, action) => { const item = node("p", `turn-review-file-note is-${kind}`, text); if (action) item.appendChild(action); notes.push(item); };
      if (f.updated) notes.push(this.updatedNote(s, f));
      if (f.status === "idle" || f.status === "loading") {
        f.notes.replaceChildren(...notes);
        const skeleton = node("div", "turn-review-skeleton-block is-file"); skeleton.setAttribute("aria-hidden", "true");
        const label = node("p", "sr-only", t("正在读取差异…", "Loading diff…"));
        f.body.replaceChildren(label, skeleton); return;
      }
      if (f.status === "error") {
        const retry = node("button", "text-btn", t("重新读取", "Retry")); retry.type = "button";
        retry.setAttribute("aria-label", t(`重新读取 ${f.path}`, `Retry ${f.path}`));
        retry.addEventListener("click", () => this.loadFile(s, f));
        const box = node("div", "turn-review-error"); box.setAttribute("role", "alert");
        box.append(node("p", "", t("该文件读取失败：", "Could not read this file: ") + f.error), retry);
        f.notes.replaceChildren(...notes); f.body.replaceChildren(box); return;
      }
      const data = f.detail, content = [];
      if (data.drifted === true) note("drift", t("该文件在本轮之后又被修改。下方是本轮内容，不是当前文件；批注按代码摘录定位。", "This file changed after this turn. Below is the turn’s content, not the current file; comments are anchored by code excerpt."));
      const empty = text => content.push(node("p", "turn-review-file-empty", text));
      if (data.reason === "private") empty(t("涉及可能的敏感数据，未展示差异。", "Potentially sensitive data; diff not shown."));
      else if (oversized(data)) empty(t("文件或改动过大，无法逐行展示（上限 512 KiB / 2000 处编辑）。", "File or change is too large to display line by line (512 KiB / 2000 edits)."));
      else if (data.binary) empty(t("二进制文件有变化，无法逐行对比。", "Binary file changed; no line diff."));
      else if (data.baseline === "turn_snapshot" && data.diff) content.push(...this.renderUnified(s, f, data));
      else if (data.operations.length) {
        note("info", t("按写入顺序显示当时保留的增删行，不是当前 Git 状态或整轮净差异。", "Retained additions and deletions in write order; neither the current Git state nor a net turn diff."));
        if (data.omitted_earlier) note("info", t("仅显示最近 32 次写入。", "Only the latest 32 writes are shown."));
        content.push(...this.renderOperations(s, f, data, english));
      } else {
        const snapshot = this.canSnapshot(s) ? node("button", "text-btn", t("改看本轮快照对比", "View turn snapshot diff")) : null;
        if (snapshot) { snapshot.type = "button"; snapshot.addEventListener("click", () => this.o.snapshot?.(f.path, s.rootID, () => this.open(s.rootID, s.projectID, { focus: f.path }))); }
        empty(data.status === "unchanged" ? t("本轮前后内容一致（可能改动后又改回）。", "Same content before and after this turn (possibly changed and reverted).") : t("仅终端命令写入或记录已过期，未逐项追踪；不会读取当前文件替代。", "Written only by shell commands or the record expired; not tracked per write. The current file is not used as a substitute."));
        if (snapshot) content.push(snapshot);
      }
      f.notes.replaceChildren(...notes);
      f.body.replaceChildren(...content);
    }
    lineButton(s, f, hunk, row) {
      const t = (zh, en) => this.text(zh, en), old = row.kind === "del", number = old ? row.oldLine : row.newLine || row.oldLine;
      const element = node("div", `diff-line ${row.kind}`), button = node("button", "turn-review-line", String(number || ""));
      button.type = "button";
      button.setAttribute("aria-label", t(`批注 ${f.path} 第 ${number} 行${old ? "（旧行）" : ""}`, `Comment on ${f.path} line ${number}${old ? " (deleted)" : ""}`));
      button.title = t("点击批注此行；Shift+点击或 Shift+Enter 框选多行", "Click to comment; Shift+click or Shift+Enter selects a range");
      const entry = { ...row, element, hunk };
      button.addEventListener("click", event => this.annotate(s, f, entry, !!event.shiftKey));
      // Keyboard range: Shift+Enter / Shift+Space extends from the last chosen line.
      button.addEventListener("keydown", event => { if (event.shiftKey && (event.key === "Enter" || event.key === " ")) { event.preventDefault(); this.annotate(s, f, entry, true); } });
      element.append(button, node("span", "diff-line-gutter", row.kind === "add" ? "+" : old ? "−" : " "), node("span", "diff-line-text", row.text));
      hunk.entries.push(entry); f.rows.push(entry);
      return element;
    }
    renderUnified(s, f, data) {
      f.rows = []; f.anchor = null;
      const authors = this.authors(f).join(this.text("、", ", "));
      return parseUnified(data.diff).map(parsed => {
        const box = node("div", "diff-hunk"), hunk = { entries: [], author: authors };
        box.appendChild(node("div", "diff-hunk-header", authors ? `${parsed.header} · ${authors}` : parsed.header));
        for (const row of parsed.rows) box.appendChild(this.lineButton(s, f, hunk, row));
        return box;
      });
    }
    renderOperations(s, f, data, english) {
      f.rows = []; f.anchor = null;
      const t = (zh, en) => english ? en : zh;
      return data.operations.map(op => {
        const box = node("div", "diff-hunk"), who = this.name(op.employee_id), at = Date.parse(op.at);
        const tool = op.source === "acp" ? t("Antigravity 工具报告", "Antigravity tool report") : op.tool || "";
        const head = node("div", "diff-hunk-header", [who, tool, Number.isFinite(at) ? new Date(at).toLocaleTimeString(english ? "en" : "zh", { hour12: false }) : "", op.created ? t("新建", "created") : ""].filter(Boolean).join(" · "));
        head.title = `${op.task_id || ""} · ${op.at || ""}`;
        box.appendChild(head);
        if (op.reason || !op.lines?.length) {
          box.appendChild(node("p", "turn-review-file-empty", op.reason === "private" ? t("涉及可能的敏感数据，未保留差异。", "Potentially sensitive data; diff not retained.") : op.reason ? t("改动超过记录上限，未保留差异。", "Change exceeded the retention limit; diff unavailable.") : t("已写入，文本没有变化。", "Write completed with no text change.")));
          return box;
        }
        const hunk = { entries: [], author: who };
        for (const line of op.lines) {
          const kind = line.kind === "+" ? "add" : "del", number = Number(line.number) || 0;
          const text = String(line.text || "").replace(/\r?\n$/, "");
          box.appendChild(this.lineButton(s, f, hunk, { kind, oldLine: kind === "del" ? number : 0, newLine: kind === "add" ? number : 0, text }));
        }
        return box;
      });
    }
    annotate(s, f, entry, shift) {
      const comments = this.o.comments?.();
      if (!comments) return;
      if (comments.usage?.().full) { this.o.notice?.(comments.limitText(), true); this.renderBar(s); return; }
      // A range stays inside one hunk: write records number each write on its own.
      const anchor = shift && f.anchor && f.anchor.hunk === entry.hunk ? f.anchor : entry;
      if (!shift || anchor === entry) f.anchor = entry;
      const rows = entry.hunk.entries, i1 = rows.indexOf(anchor), i2 = rows.indexOf(entry);
      const slice = rows.slice(Math.min(i1, i2), Math.max(i1, i2) + 1);
      for (const row of f.rows) row.element.classList.remove("is-selected");
      for (const row of slice) row.element.classList.add("is-selected");
      const first = slice[0], last = slice[slice.length - 1], side = slice.every(row => row.kind === "del") ? "old" : "new";
      const number = row => side === "old" ? row.oldLine : row.newLine || row.oldLine;
      const multi = f.summary.multiple_authors ? this.text("（多人修改）", " (several authors)") : "";
      comments.openInlinePopover(last.element, {
        path: f.path, startLine: number(first), endLine: number(last), side, snippet: slice.map(row => row.text).join("\n"), mode: "diff",
        author: entry.hunk.author ? entry.hunk.author + multi : "", turn: s.rootID,
        onSaved: () => { for (const row of slice) row.element.classList.remove("is-selected"); this.renderBar(s); }
      });
    }

    renderBar(s) {
      const t = (zh, en) => this.text(zh, en), comments = this.o.comments?.(), usage = comments?.usage?.() || { count: 0, full: false };
      s.els.count.textContent = t(`${usage.count} 条批注`, `${usage.count} comment${usage.count === 1 ? "" : "s"}`);
      s.els.count.title = t("当前会话草稿中的全部代码批注，发送时一起附上。", "All code comments in this conversation’s draft are sent together.");
      s.els.route.textContent = this.running(s) ? t("本轮运行中 · 作为补充发给本轮", "Turn running · sent as guidance to this turn") : t("本轮已结束 · 经协调员发起新一轮修改", "Turn ended · the coordinator starts a new turn");
      s.els.send.disabled = !comments || !usage.count || !!s.sending || !s.rootID;
      s.els.send.setAttribute("aria-busy", String(!!s.sending));
      s.els.send.textContent = s.sending ? t("正在发送…", "Sending…") : t("发回团队修改", "Send back to team");
      const note = s.sendError || (usage.full ? comments.limitText() : s.sent || "");
      s.els.barNote.textContent = note;
      s.els.barNote.hidden = !note;
      s.els.barNote.classList.toggle("is-error", !!s.sendError || usage.full);
      this.renderSummary(s);
    }
    async sendBack(s) {
      if (s.sending || s.closed || !s.rootID) return;
      s.sending = true; s.sendError = ""; s.sent = "";
      this.renderBar(s);
      try {
        const result = await this.o.send(s.rootID);
        if (s.closed) return;
        s.sent = result?.mode === "steer" ? this.text("已作为补充发给本轮，由服务端分发给运行中的成员。", "Sent as guidance to this turn; the server delivers it to running members.")
          : result?.mode === "queued" ? this.text("本轮不支持中途补充，已排队为下一轮，由协调员处理。", "This turn cannot take guidance mid-run; queued as the next turn for the coordinator.")
          : this.text("已发给协调员，作为新一轮处理。", "Sent to the coordinator as a new turn.");
      } catch (error) {
        if (s.closed) return;
        s.sendError = this.text("发送失败，批注已全部保留：", "Send failed; all comments were kept: ") + (error.message || String(error));
      } finally {
        s.sending = false;
        if (!s.closed) this.renderBar(s);
      }
    }

    schedule(s) {
      clearTimeout(s.timer);
      if (s.closed || !s.data?.running) return;
      s.timer = setTimeout(() => { if (!s.closed) { this.loadDirectory(s, true); this.loadEvidence(s); } }, POLL_MS);
    }
    // Running turn: update flags in place, append new files, mark changed files
    // instead of redrawing them, so the reading position never jumps.
    merge(s, data) {
      const wasRunning = s.data.running;
      s.data = { ...data, files: s.data.files };
      for (const summary of data.files) {
        const f = s.files.get(summary?.path);
        if (!f) { this.addFile(s, summary); continue; }
        const sig = signature(summary);
        if (sig === f.sig) continue;
        f.sig = sig; f.summary = summary;
        // New content never inherits the earlier "已看"; without versions any change clears it.
        this.dropStaleMark(s, f, true);
        // Loaded content is kept (an open comment box survives); only a note is added.
        if ((f.status === "ready" || f.status === "error") && !f.updated) { f.updated = true; f.notes?.prepend?.(this.updatedNote(s, f)); }
        if (f.section) this.renderSectionHead(s, f);
        if (f.item) this.renderEntry(s, f);
      }
      if (wasRunning && !data.running) { s.finished = true; this.loadRestore(s); }
      this.extend(s); this.renderHead(s); this.renderTocState(s);
      this.schedule(s);
    }
    reload(s) {
      s.sequence++; s.finished = false; s.files.clear(); s.order = []; s.members.clear(); s.data = null; s.active = 0; s.limit = SEGMENT; s.focus = ""; s.caps = null; s.capsError = "";
      s.els.notices.replaceChildren(); s.els.stats.textContent = this.text("读取本轮目录…", "Reading this turn’s files…");
      this.skeleton(s);
      this.loadDirectory(s); this.loadEvidence(s);
    }

    async loadEvidence(s) {
      const evidence = this.o.evidence?.();
      if (!evidence) { s.els.evidence.hidden = true; return; }
      const sequence = s.evSequence = (s.evSequence || 0) + 1;
      clearTimeout(s.evTimer);
      if (!s.evidence || s.evRefreshing) this.renderEvidence(s);
      try {
        const data = await evidence.fetch(s.rootID || s.id, s.projectID);
        if (s.closed || s.evSequence !== sequence) return;
        s.evidence = data; s.evidenceError = ""; s.evidenceLost = false; s.evRefreshing = false;
      } catch (error) {
        if (s.closed || s.evSequence !== sequence) return;
        // A failed re-read never keeps showing the earlier (possibly approved) reply.
        s.evidenceLost = s.evidenceLost || !!s.evidence; s.evidence = null; s.evRefreshing = false;
        s.evidenceError = error.message || String(error);
      }
      this.renderEvidence(s);
      // Background commands may exit after the turn: keep the strip current.
      if (!s.data?.running && s.evidence && window.BotsTeamTurnEvidence?.hasRunning(s.evidence) && (s.evPolls = (s.evPolls || 0) + 1) <= EVIDENCE_POLLS) {
        s.evTimer = setTimeout(() => { if (!s.closed) this.loadEvidence(s); }, POLL_MS);
      }
    }
    // The footer summary reads the same evidence, so it follows every evidence render.
    renderEvidence(s) { this.renderEvidenceStrip(s); this.renderSummary(s); }
    renderEvidenceStrip(s) {
      const t = (zh, en) => this.text(zh, en), box = s.els.evidence, Evidence = window.BotsTeamTurnEvidence;
      if (!Evidence) { box.hidden = true; return; }
      box.hidden = false;
      if (!s.evToggle) {
        s.evToggle = node("button", "turn-review-evidence-toggle"); s.evToggle.type = "button";
        s.evList = node("div", "turn-review-evidence-list"); s.evList.id = `turn-review-evidence-${Math.random().toString(36).slice(2, 10)}`;
        s.evToggle.setAttribute("aria-controls", s.evList.id);
        s.evToggle.addEventListener("click", () => { s.evidenceOpen = !s.evidenceOpen; this.renderEvidence(s); });
        box.replaceChildren(s.evToggle, s.evList);
      }
      if (s.evidenceError && !s.evidence) {
        const retry = node("button", "text-btn", t("重新读取", "Retry")); retry.type = "button";
        retry.addEventListener("click", () => this.loadEvidence(s));
        s.evToggle.textContent = s.evidenceLost ? t("检查 · 读取失败 · 状态未知", "Checks · failed to load · state unknown") : t("检查 · 读取失败", "Checks · failed to load");
        s.evToggle.dataset.tone = s.evidenceLost ? "attention" : "neutral";
        const notes = [node("p", "turn-evidence-note", s.evidenceError)];
        if (s.evidenceLost) notes.push(node("p", "turn-evidence-note", t("未能重新读取本轮检查，此前显示的检查与审查结论可能已过期，不作为当前依据。", "This turn’s checks could not be read again. The checks and verdicts shown before may be out of date and no longer count as current.")));
        s.evList.hidden = false; s.evList._signature = ""; s.evList._rows = null; s.evList.replaceChildren(...notes, retry);
        return;
      }
      if (!s.evidence) { s.evToggle.textContent = t("检查 · 读取中…", "Checks · loading…"); s.evToggle.dataset.tone = "neutral"; s.evList.hidden = true; return; }
      // While this turn's restore is unconfirmed (or being re-read) the cached approval is history only.
      const data = this.evidenceData(s), view = Evidence.summarize(data, this.english());
      const label = view.meta ? `${view.title} · ${view.meta}` : view.title;
      if (s.evToggle.textContent !== label) s.evToggle.textContent = label;
      s.evToggle.dataset.tone = view.tone;
      s.evToggle.setAttribute("aria-expanded", String(s.evidenceOpen));
      s.evList.hidden = !s.evidenceOpen;
      if (s.evidenceOpen) Evidence.renderList(s.evList, data, this.english(), { name: id => this.name(id), inspect: this.o.inspect });
    }
    // The turn's root: from the directory, or until then the evidence reply's own task_id.
    evidenceRoot(s) { return s.rootID || (typeof s.evidence?.task_id === "string" ? s.evidence.task_id : ""); }
    // With restore support, no approval reads as current before the root is known.
    rootConfirmed(s) { return !this.restoreUI() || !!this.evidenceRoot(s); }
    restorePending(s) { const R = this.restoreUI(), root = this.evidenceRoot(s); return !!(R && root && R.pending?.(root)); }
    // Event stream reconnected: anything may have happened meanwhile, so read
    // the open turn's restore conditions and evidence again.
    refresh() {
      const s = this.current;
      if (!s) return false;
      if (s.rootID) this.loadRestore(s);
      if (s.evidence) s.evRefreshing = true;
      this.loadEvidence(s);
      return true;
    }

    // 安全还原: capabilities only decide what is shown; the server re-checks on confirm.
    restoreUI() { return this.o.restore?.() || null; }
    async loadRestore(s) {
      const R = this.restoreUI();
      if (!R || !s.rootID || s.closed) return;
      const sequence = s.restoreSeq = (s.restoreSeq || 0) + 1;
      s.restoreLoading = true; this.renderRestore(s);
      try {
        const data = await R.capabilities(s.rootID, s.projectID);
        if (s.closed || s.restoreSeq !== sequence) return;
        s.caps = data; s.capsError = "";
      } catch (error) {
        if (s.closed || s.restoreSeq !== sequence) return;
        s.caps = null; s.capsError = error.message || String(error);
      }
      s.restoreLoading = false;
      this.renderRestore(s);
    }
    // A restore event while the directory (and so the root) is still loading.
    // Root known from the evidence reply: a new lock downgrades at once; anything
    // else (lock lifted, receipt, released) makes the cached reply stale, so it
    // is read again and stays downgraded until then. Root unknown: drop the reply
    // in flight, stay downgraded and read again once the root is resolved.
    restoreBeforeRoot(s, rootID) {
      const root = this.evidenceRoot(s);
      if (!root) { s.evSequence = (s.evSequence || 0) + 1; s.evRefreshing = true; s.evReloadOnRoot = true; this.renderEvidence(s); return; }
      if (rootID !== root && rootID !== "*") return;
      const pending = this.restorePending(s);
      s.restorePending = pending;
      if (pending) { this.renderEvidence(s); return; }
      s.evRefreshing = true; this.renderEvidence(s);
      if (s.evReloadQueued) return; // one release emits for the root and then "*": read once
      s.evReloadQueued = true;
      Promise.resolve().then(() => { s.evReloadQueued = false; if (!s.closed) { s.evRefreshing = true; this.loadEvidence(s); } });
    }
    restoreChanged(s, reason = "") {
      const R = this.restoreUI(), restored = R.restored(s.rootID);
      const signature = JSON.stringify([...restored].map(([path, receipt]) => [path, receipt.operation_id]));
      const pending = this.restorePending(s), settled = !!s.restorePending && !pending;
      s.restorePending = pending;
      this.renderRestore(s);
      // A new restore, recovery, released block or a settled unconfirmed restore
      // changes what is allowed next and what the checks still prove: ask the
      // server again for both. Until then the cached approval stays downgraded.
      if (signature !== s.restoredSignature || reason === "released" || settled) { s.restoredSignature = signature; if (s.evidence) s.evRefreshing = true; this.loadRestore(s); this.loadEvidence(s); }
      else this.renderEvidence(s);
    }
    patchOnly(s) {
      const R = this.restoreUI();
      return s.caps ? R.patchOnly(s.caps.reason) : !!s.capsError && ["ssh", "not_git_repository"].includes(s.data?.reason);
    }
    renderRestore(s) {
      const R = this.restoreUI(), box = s.els.restore;
      if (!R || !s.rootID) { box.hidden = true; return; }
      const t = (zh, en) => this.text(zh, en), caps = s.caps, lock = R.lock(s.rootID), busy = R.blocked(s.rootID);
      const restored = R.restored(s.rootID), parts = [];
      s.restoredPaths = restored;
      if (s.restoredSignature === undefined) s.restoredSignature = JSON.stringify([...restored].map(([path, receipt]) => [path, receipt.operation_id]));
      const line = node("div", "turn-review-restore-line");
      const whole = node("button", "grok-btn grok-btn-subtle turn-review-restore-turn", t("撤销本轮全部改动…", "Undo all changes in this turn…")); whole.type = "button";
      const wholeReason = caps ? caps.reason || (caps.whole_turn.allowed ? "" : caps.whole_turn.reason || "") : "";
      whole.disabled = !caps || !caps.whole_turn.allowed || !!caps.reason || busy;
      whole.addEventListener("click", () => { if (!whole.disabled) R.open({ rootID: s.rootID, projectID: s.projectID, scope: "turn" }); });
      line.appendChild(whole);
      const why = (text, kind = "") => { const item = node("p", `turn-review-restore-why${kind ? ` is-${kind}` : ""}`, text); parts.push(item); return item; };
      if (lock) {
        const item = why(t("还原状态未知，请先刷新核实。核实前不能再次还原，也不会自动重试。", "Restore state unknown; refresh to check. Restoring is locked until then and nothing is retried.") + (lock.message ? ` ${lock.message}` : ""), "unknown");
        item.setAttribute("role", "alert");
        const verify = node("button", "text-btn", lock.verifying ? t("正在核实…", "Checking…") : t("刷新核实", "Refresh to check")); verify.type = "button"; verify.disabled = !!lock.verifying;
        verify.addEventListener("click", async () => { await R.verify(s.rootID); if (!s.closed) this.loadRestore(s); });
        item.appendChild(verify);
        if (lock.operationID) item.appendChild(this.reconcileButton(s, lock.operationID));
      } else if (s.capsError) {
        const item = why(t("无法读取还原条件：", "Could not read restore conditions: ") + s.capsError, "error");
        const retry = node("button", "text-btn", t("重新读取", "Retry")); retry.type = "button";
        retry.addEventListener("click", () => this.loadRestore(s)); item.appendChild(retry);
      } else if (!caps) why(t("正在检查还原条件…", "Checking restore conditions…"));
      else if (caps.reason === "restore_in_progress" && typeof caps.operation_id === "string" && caps.operation_id) {
        // A half-confirmed restore blocks the project: offer the explicit
        // reconciliation instead of another status refresh.
        const item = why(t("有一次还原尚未确认完成，项目已暂停新的还原和新任务。请对账核实：逐个查看文件现场后由你确认解除封锁。", "A restore has not been confirmed; new restores and new tasks are paused. Reconcile: review each file, then confirm to release the block."), "unknown");
        item.setAttribute("role", "alert");
        item.appendChild(this.reconcileButton(s, caps.operation_id));
      } else if (wholeReason) {
        const item = why(R.reason(wholeReason), caps.reason ? "blocked" : "");
        if (wholeReason === "active_sessions_running" && this.o.running) {
          const look = node("button", "text-btn", t("查看运行中会话", "View running conversations")); look.type = "button";
          look.addEventListener("click", () => this.o.running()); item.appendChild(look);
        }
        if (R.patchOnly(caps.reason)) why(t("可在各文件处「复制反向补丁」，自行核对后应用。", "Use “Copy reverse patch” on each file and apply it after checking."));
      }
      if (restored.size) why(t(`已还原 ${restored.size} 个文件，可在文件处或时间线「恢复」。下方仍显示本轮内容；本轮检查证据描述的是还原前的文件。`, `${restored.size} file${restored.size === 1 ? "" : "s"} restored; use “Recover” on the file or in the timeline. The turn’s content is still shown below; its checks describe the files before the restore.`), "restored");
      box.replaceChildren(line, ...parts); box.hidden = false;
      for (const f of s.files.values()) {
        const was = !!f.restored; f.restored = restored.has(f.path);
        if (f.restoreBox) this.renderFileRestore(s, f);
        if (was !== f.restored) { if (f.section) this.renderSectionHead(s, f); if (f.item) this.renderEntry(s, f); }
      }
    }
    renderFileRestore(s, f) {
      const R = this.restoreUI(), box = f.restoreBox;
      if (!R || !box || !s.rootID) { if (box) box.hidden = true; return; }
      const t = (zh, en) => this.text(zh, en), caps = s.caps, busy = R.blocked(s.rootID), done = s.restoredPaths?.get(f.path), parts = [];
      if (done) {
        const undo = node("button", "text-btn turn-review-recover", t("恢复", "Recover")); undo.type = "button"; undo.disabled = busy;
        undo.setAttribute("aria-label", t(`恢复 ${f.path} 到还原前`, `Recover ${f.path} to before the restore`));
        undo.addEventListener("click", () => R.undo(s.rootID, s.projectID, done.recovery_id || done.operation_id));
        parts.push(node("span", "turn-review-restored", t("已还原到本轮之前", "Restored to before this turn")), undo);
      } else if (this.patchOnly(s)) {
        const copy = node("button", "text-btn turn-review-patch", t("复制反向补丁…", "Copy reverse patch…")); copy.type = "button";
        copy.setAttribute("aria-label", t(`复制 ${f.path} 的反向补丁`, `Copy a reverse patch for ${f.path}`));
        copy.addEventListener("click", () => this.showPatch(s, f));
        parts.push(copy);
      } else {
        const entry = caps?.files.find(file => file.path === f.path);
        const reason = !caps ? "" : caps.reason || (!entry ? "path_not_in_turn" : entry.allowed ? "" : entry.reason || "unsupported_file_type");
        const button = node("button", "text-btn turn-review-restore-file", t("还原此文件到本轮之前…", "Restore this file to before this turn…")); button.type = "button";
        button.setAttribute("aria-label", t(`还原 ${f.path} 到本轮之前`, `Restore ${f.path} to before this turn`));
        button.disabled = !caps || !!reason || busy;
        if (reason) button.title = R.reason(reason);
        else if (busy) button.title = t("还原状态未知或正在还原，请先刷新核实", "A restore is running or its state is unknown; refresh to check first");
        button.addEventListener("click", () => { if (!button.disabled) R.open({ rootID: s.rootID, projectID: s.projectID, scope: "file", path: f.path }); });
        parts.push(button);
        // Global reasons are explained once in the head; file-specific ones here.
        if (reason && !caps.reason) {
          const note = node("span", "turn-review-restore-why", R.reason(reason));
          if (reason === "file_modified_after_turn" && this.o.snapshot && this.canSnapshot(s)) {
            const look = node("button", "text-btn", t("查看差异", "View difference")); look.type = "button";
            look.addEventListener("click", () => this.o.snapshot(f.path, s.rootID, () => this.open(s.rootID, s.projectID, { focus: f.path })));
            note.appendChild(look);
          }
          parts.push(note);
        }
      }
      if (f.patch) parts.push(f.patch);
      box.replaceChildren(...parts); box.hidden = !parts.length;
      f.section?.classList.toggle("is-restored", !!done);
    }
    reconcileButton(s, operationID) {
      const t = (zh, en) => this.text(zh, en), button = node("button", "text-btn turn-review-reconcile", t("对账核实…", "Reconcile…")); button.type = "button";
      button.addEventListener("click", () => this.restoreUI().reconcile({ rootID: s.rootID, projectID: s.projectID, operationID }));
      return button;
    }
    // Non-Git / SSH: show the reverse patch for manual use; never apply it here.
    showPatch(s, f) {
      const t = (zh, en) => this.text(zh, en), result = window.BotsTeamTurnRestore.reversePatch(f.path, f.detail);
      if (result.error) {
        this.o.notice?.(result.error === "unloaded" ? t(`${f.path} 的差异仍在读取，请稍后再试。`, `${f.path} is still loading; try again shortly.`) : t("写入记录不完整（内容被截断、早期写入已过期、二进制或涉及敏感数据），无法生成可靠的反向补丁。", "The write records are incomplete (truncated, expired, binary or sensitive); no reliable reverse patch can be built."), true);
        return;
      }
      const box = node("div", "turn-review-patch-box"), area = node("textarea", "turn-review-patch-text");
      area.readOnly = true; area.value = result.text; area.rows = Math.min(14, result.text.split("\n").length);
      area.setAttribute("aria-label", t(`${f.path} 的反向补丁`, `Reverse patch for ${f.path}`));
      const copy = node("button", "text-btn", t("复制", "Copy")), close = node("button", "text-btn", t("收起", "Hide")); copy.type = close.type = "button";
      const note = node("p", "turn-review-restore-why", result.context
        ? t("在项目目录用 git apply 或 patch -p1 应用；若文件在本轮后又被修改，补丁可能无法应用。应用前请人工核对。", "Apply with git apply or patch -p1 in the project folder; it may not apply if the file changed after this turn. Check it before applying.")
        : t("按写入记录生成的零上下文补丁：用 git apply --unidiff-zero 或 patch -p1 应用；应用前请人工核对。", "Zero-context patch built from write records: apply with git apply --unidiff-zero or patch -p1, and check it first."));
      copy.addEventListener("click", async () => {
        try { await (this.o.copy ? this.o.copy(result.text) : navigator.clipboard.writeText(result.text)); copy.textContent = t("已复制", "Copied"); }
        catch { area.focus?.(); area.select?.(); this.o.notice?.(t("无法写入剪贴板，请手动复制文本框内容。", "Could not write to the clipboard; copy the text manually."), true); }
      });
      close.addEventListener("click", () => { f.patch = null; this.renderFileRestore(s, f); });
      const actions = node("div", "turn-review-patch-actions"); actions.append(copy, close);
      box.append(note, area, actions);
      f.patch = box; this.renderFileRestore(s, f);
    }
    // The checks as shown above: while a restore is unconfirmed or being re-read, cached approvals are history only.
    evidenceData(s) {
      const Evidence = window.BotsTeamTurnEvidence;
      if (!Evidence || !s.evidence) return null;
      return s.evRefreshing || this.restorePending(s) || !this.rootConfirmed(s) ? Evidence.pendingView(s.evidence) : s.evidence;
    }
    // "已看 N/M · 检查：…" in the review footer.
    renderSummary(s) {
      const t = (zh, en) => this.text(zh, en), els = s.els, Evidence = window.BotsTeamTurnEvidence, english = this.english();
      if (!s.data) { els.summary.hidden = true; return; }
      const total = s.order.length, viewed = this.viewedCount(s), partial = !!(s.data.incomplete || s.data.shell_untracked);
      let checks;
      if (!Evidence || !this.o.evidence?.()) checks = t("检查：未读取", "Checks: not read");
      else if (s.evidenceError && !s.evidence) checks = t("检查：读取失败 · 状态未知", "Checks: failed to load · state unknown");
      else if (!s.evidence) checks = t("检查：读取中…", "Checks: loading…");
      else {
        const data = this.evidenceData(s), view = Evidence.summarize(data, english);
        checks = view.meta ? `${t("检查：", "Checks: ")}${view.meta}` : `${t("检查：", "Checks: ")}${view.title}`;
      }
      els.summary.textContent = `${t(`已看 ${viewed}/${total}`, `Viewed ${viewed}/${total}`)}${partial ? t("（范围不完整）", " (incomplete)") : ""} · ${checks}`;
      els.summary.hidden = false;
    }
  }
  TurnReview.parseUnified = parseUnified;
  TurnReview.oversized = oversized;
  TurnReview.summarize = summarize;
  window.BotsTeamTurnReview = TurnReview;
})();
