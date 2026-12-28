// Recent is a read-only index of chat scopes, not a second conversation store.
// Each row carries the server's live status; when that status cannot be read
// the whole column says "status unknown" instead of keeping an older value.
// The same reads (and open()) also serve the quick-jump panel and "next item that
// needs me", whether or not the Recent tab is showing, and the "项目" rail: with
// sidebar_project_id the server adds that project's other chats after the 50 recent rows.
(function () {
  "use strict";
  const byId = id => document.getElementById(id), page = 10, REFRESH_MS = 5000, STATUS_WAIT_MS = 2000;
  // The visible project rail is refreshed by the 3 s status poll: a younger cache would skip a tick.
  const PROJECT_REFRESH_MS = 2500, RECENT_LIMIT = 50;
  const RECENT_URL = "/api/conversations/recent?include_status=1", ACTIONABLE_URL = `${RECENT_URL}&actionable=1`;
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls; el.textContent = text; return el; };
  const STATUSES = ["running", "needs_attention", "failed", "idle"];
  const NEEDS_ME = new Set(["needs_attention", "failed"]);
  const ATTENTION = ["permission", "question", "credential", "loop_waiting"];
  // "Next item that needs me" cycles only these; failed chats are listed, never cycled.
  const CYCLE = ["needs_attention"];
  const FILTER_KEY = "botsteam_recent_needs_me";
  // Sidebar preferences are local only: a full or unavailable storage must not block the rail.
  const readPref = key => { try { return localStorage.getItem(key); } catch { return null; } };
  const writePref = (key, value) => { try { localStorage.setItem(key, value); } catch { /* session-only preference */ } };
  // Status words; needs_attention is named by what the user has to do.
  function statusLabel(r, en) {
    if (!r.statusKnown) return en ? "Status unknown" : "状态未知";
    if (r.status === "needs_attention") return {permission:en ? "Needs your approval" : "等你授权", question:en ? "Needs your answer" : "等你回答", credential:en ? "Needs credentials" : "等你提供凭据", loop_waiting:en ? "Loop needs you" : "Loop 等你处理"}[r.attention_type] || (en ? "Needs you" : "等你处理");
    return {running:en ? "Running" : "运行中", failed:en ? "Failed" : "失败", idle:en ? "Idle" : "空闲"}[r.status];
  }
  const validRow = r => r?.project_id && (r.channel === "direct" ? r.employee_id && !r.conversation_id : r.channel === "project" && r.conversation_id);
  function withStatus(r) {
    const known = STATUSES.includes(r.status) && (r.status !== "needs_attention" || ATTENTION.includes(r.attention_type));
    return {...r, statusKnown: known};
  }
  const rowKey = r => JSON.stringify([r.project_id, r.channel, r.conversation_id || "", r.employee_id || ""]);
  // A late status read counts as unknown; the read itself keeps going and fills the cache.
  function within(promise, ms) {
    let timer;
    return Promise.race([promise, new Promise(resolve => { timer = setTimeout(() => resolve(null), ms); })]).finally(() => clearTimeout(timer));
  }
  class RecentRail {
    constructor(o) {
      this.o = o; this.limit = page; this.click = 0; this.loadSeq = 0; this.list = byId("sidebar-recent-list");
      this.needsMe = readPref(FILTER_KEY) === "1";
      this.bar = byId("sidebar-recent-filter");
      if (this.bar) {
        this.filter = node("button", "sidebar-recent-filter", ""); this.filter.type = "button";
        this.filter.addEventListener("click", () => this.setFilter(!this.needsMe));
        this.runningFilter = node("button", "sidebar-recent-filter is-running", ""); this.runningFilter.type = "button";
        this.runningFilter.addEventListener("click", () => this.setFilter(false, !this.runningOnly));
        this.bar.replaceChildren(this.filter, this.runningFilter);
      }
      this.tabs = [byId("tab-sidebar-projects"), byId("tab-sidebar-recent")];
      this.tabs.forEach((tab, i) => {
        tab.addEventListener("click", () => this.select(i));
        tab.addEventListener("keydown", e => {
          const next = {ArrowLeft:1-i, ArrowRight:1-i, Home:0, End:1}[e.key];
          if (next !== undefined) { e.preventDefault(); this.select(next); this.tabs[next].focus(); }
        });
      });
      this.select(readPref("botsteam_sidebar_chat_tab") === "recent" ? 1 : 0);
    }
    select(i) {
      this.active = i === 1; this.click++;
      this.tabs.forEach((tab,j) => { tab.setAttribute("aria-selected", String(i===j)); tab.tabIndex = i===j ? 0 : -1; });
      byId("sidebar-project-list").hidden = this.active; this.list.hidden = !this.active;
      if (this.bar) this.bar.hidden = !this.active;
      writePref("botsteam_sidebar_chat_tab", this.active ? "recent" : "projects");
      if (this.active) { this.render(); return this.refresh(true); }
    }
    setFilter(on, running = false) {
      const global = this.globalView;
      this.globalView = null;
      this.runningOnly = running;
      this.needsMe = !!on; this.limit = page;
      writePref(FILTER_KEY, this.needsMe ? "1" : "0");
      this.render();
      if (global) this.recent();
    }
    async read(url) {
      const res = await this.o.api(url); if (!res.ok) throw new Error(`HTTP ${res.status}`);
      return res.json();
    }
    // Only visible consumers read: the Recent column, the project rail of the current
    // project, or (when the app asks for it) the approval banner's other-chat count.
    refresh(force = false) {
      if (this.active && this.globalView) {
        const view = this.globalView;
        return this[view.kind](force ? 0 : REFRESH_MS).then(result => {
          if (this.globalView !== view) return;
          view.result = result;
          this.render();
          return result;
        });
      }
      if (this.active) return this.recent(force ? 0 : REFRESH_MS);
      if (this.projectsVisible()) return this.recent(force ? 0 : PROJECT_REFRESH_MS);
      if (this.o.background?.()) return this.recent(force ? 0 : REFRESH_MS);
      return Promise.resolve();
    }
    projectsVisible() {
      const list = byId("sidebar-project-list"), toggle = byId("btn-sidebar-toggle");
      return !!this.o.sidebarProject?.() && !!list && !list.hidden && toggle?.getAttribute("aria-expanded") !== "false";
    }
    // A live project update (SSE) or an approval change: the next poll reads again.
    invalidate() { this.fetched = 0; this.actionableRows = this.runningRows = null; }
    scope() { return (this.o.sidebarProject?.() || "").trim(); }
    url(scope) { return scope ? `${RECENT_URL}&sidebar_project_id=${encodeURIComponent(scope)}` : RECENT_URL; }
    // Shared recent read, independent of the tab: one read at a time per project scope,
    // callers share the read in flight, and a result younger than maxAge is reused. A read
    // for an earlier project scope can never overwrite a newer one.
    recent(maxAge = REFRESH_MS) {
      const scope = this.scope();
      if (this.inflight && this.inflightScope === scope) return this.inflight;
      if (!this.inflight && (this.loadedScope || "") === scope && Date.now() - this.fetched < maxAge) return Promise.resolve(this.snapshot());
      this.fetched = Date.now(); this.inflightScope = scope;
      const seq = ++this.loadSeq;
      const flight = this.load(scope, seq).then(() => this.snapshot()).finally(() => {
        if (this.inflight === flight) this.inflight = null;
        if (seq !== this.loadSeq) return;
        this.render();
        // Other consumers (project rail, approval banner) repaint only when the statuses changed.
        const stamp = JSON.stringify([this.loadedScope, this.failed, this.statusKnown, this.rows]);
        if (stamp !== this.statusStamp) { this.statusStamp = stamp; this.o.onStatus?.(); }
      });
      this.inflight = flight;
      return flight;
    }
    // What the last read returned, without reading again (rows is null before the first read).
    snapshot() { return {rows: this.rows || null, known: !!this.statusKnown, failed: !!this.failed, at: this.fetched || 0, scope: this.loadedScope || ""}; }
    // Status of one ordinary chat of the project rail, matched by project + channel +
    // conversation (never a direct chat or a Loop). null: nothing to show (not read yet, or
    // a chat without turns); "unknown" when the status cannot be read or the server did
    // not cover it (an older server ignores sidebar_project_id).
    conversationStatus(projectID, item) {
      if (!this.rows || !projectID || !item?.id || item.loop_id) return null;
      const en = this.o.language() === "en", unknown = {state: "unknown", label: statusLabel({statusKnown: false}, en)};
      if (this.failed || !this.statusKnown) return unknown;
      const row = this.index?.get(rowKey({project_id: projectID, channel: "project", conversation_id: item.id}));
      if (row) return row.statusKnown ? {state: row.status, label: statusLabel(row, en), row} : unknown;
      if (!(item.turn_count > 0)) return null;
      // Fewer rows than one page means every chat with a turn was listed: it is idle.
      return this.rows.length < RECENT_LIMIT ? null : unknown;
    }
    // Tray and its overflow list share a global read, never the truncated Recent cache.
    running(maxAge = REFRESH_MS) {
      if (this.runningFlight) return this.runningFlight;
      if (this.runningRows && Date.now() - this.runningRows.at < maxAge) return Promise.resolve(this.runningRows);
      const at = Date.now();
      this.runningFlight = this.read(`${RECENT_URL}&running=1`).then(rows => {
        if (!Array.isArray(rows) || !rows.every(r => validRow(r) && r.status === "running")) throw new Error("Invalid running list");
        return {rows:rows.map(withStatus), known:true, at};
      }).catch(() => ({rows:[], known:false, at:0})).then(result => (this.runningRows = result))
        .finally(() => { this.runningFlight = null; });
      return this.runningFlight;
    }
    // Chats waiting for the user, not cut by the 50-row recent list.
    // Older servers ignore actionable=1 (all recent rows come back) or reject it (the
    // shared recent read is used); either way the filter here is the same.
    actionable(maxAge = REFRESH_MS) {
      if (this.actionableFlight) return this.actionableFlight;
      if (this.actionableRows && Date.now() - this.actionableRows.at < maxAge) return Promise.resolve(this.actionableRows);
      this.actionableFlight = this.loadActionable().then(result => (this.actionableRows = result)).finally(() => { this.actionableFlight = null; });
      return this.actionableFlight;
    }
    actionableSnapshot() { return this.actionableRows || null; }
    async loadActionable() {
      const at = Date.now(), pick = rows => rows.filter(validRow).map(withStatus).filter(r => r.statusKnown && CYCLE.includes(r.status));
      try {
        const rows = await this.read(ACTIONABLE_URL);
        if (!Array.isArray(rows)) throw new Error("Invalid actionable list");
        const selected = pick(rows);
        return {rows: selected, known: true, at, partial: selected.length !== rows.length};
      } catch {
        const recent = await this.recent(REFRESH_MS);
        // Unknown status is never cached, so the next press reads again.
        return recent.known && !recent.failed ? {rows: pick(recent.rows || []), known: true, at, partial:true} : {rows: [], known: false, at: 0};
      }
    }
    async load(scope = "", seq = this.loadSeq) {
      let rows, known = true, failed = false;
      try {
        try {
          rows = await this.read(this.url(scope));
          if (!Array.isArray(rows)) throw new Error("Invalid recent status");
        } catch {
          // Status is unreadable: list the chats, but every status is unknown.
          known = false;
          rows = await this.read("/api/conversations/recent");
          if (!Array.isArray(rows)) throw new Error("Invalid recent list");
        }
      } catch { failed = true; }
      if (seq !== this.loadSeq) return; // a newer read (another project scope) owns the snapshot
      this.loadedScope = scope;
      if (failed) {
        this.failed = true; this.statusKnown = false;
        if (this.rows) this.rows = this.rows.map(r => ({...r, statusKnown:false}));
      } else {
        this.rows = rows.filter(validRow).map(r => known ? withStatus(r) : {...r, statusKnown:false}); this.statusKnown = known; this.failed = false;
      }
      this.index = new Map((this.rows || []).map(r => [rowKey(r), r]));
    }
    render() {
      if (!this.active) return;
      const o = this.o, en = o.language() === "en", query = o.query();
      if (this.query !== query) { this.query = query; this.limit = page; }
      // Rows after the first page are the project rail's scope, not recent chats.
      const global = this.globalView, result = global?.result;
      const known = global ? result?.known && !result.partial : this.statusKnown;
      const failed = global ? !!result && !known : this.failed;
      const source = global ? (known ? result.rows : null) : this.rows?.slice(0, RECENT_LIMIT);
      const all = (source || []).map(r => ({r, ...this.describe(r), selected:o.selected(r), unread:window.BotsTeamNotifications?.hasUnread?.(r.project_id, r.conversation_id, r.employee_id)}))
        .filter(x => !query || `${x.title} ${x.scope}`.toLowerCase().includes(query));
      // The filter needs a readable status; without one every chat stays listed.
      const filtering = (this.needsMe || this.runningOnly) && !!known;
      const running = all.filter(x => x.r.statusKnown && x.r.status === "running");
      const rows = !filtering ? all : this.runningOnly ? running : all.filter(x => x.r.statusKnown && NEEDS_ME.has(x.r.status));
      const waiting = known ? all.filter(x => x.r.statusKnown && NEEDS_ME.has(x.r.status)).length : 0;
      const visible = rows.slice(0, this.limit), more = Math.min(page, rows.length-visible.length);
      this.renderFilter(en, waiting, running.length, !!known);
      const stamp = JSON.stringify([en, global?.kind, query, !!source, failed, known, this.needsMe, this.runningOnly, more, visible]);
      if (this.stamp === stamp) return; this.stamp = stamp;
      const list = this.list, focus = list.contains(document.activeElement) && document.activeElement.dataset.recentKey;
      list.replaceChildren();
      if (failed) {
        const retry = node("button", "sidebar-recent-more", en ? "Couldn’t refresh · status unknown · Retry" : "未能刷新 · 状态未知 · 重试"); retry.type = "button";
        retry.onclick = () => this.refresh(true); list.appendChild(retry);
      } else if (source && !known && (this.needsMe || this.runningOnly)) list.appendChild(node("p", "sidebar-recent-unknown", en ? "Status unknown; cannot filter, showing every chat." : "状态未知，无法筛选，已显示全部会话。"));
      if (!visible.length && !failed) list.appendChild(node("p", "sidebar-empty", !source ? (en ? "Loading chats…" : "正在读取会话…") : filtering && this.runningOnly && !query ? (en ? "No recent chats running" : "最近会话中暂无运行任务") : filtering && !query ? (en ? "Nothing needs you right now" : "目前没有需要你处理的会话") : query ? (en ? "No matches" : "没有匹配项") : (en ? "No recent chats" : "暂无最近会话")));
      for (const {r, title, scope, selected, state, unread} of visible) {
        const row = node("button", "sidebar-item sidebar-recent-row", ""); row.type = "button"; row.title = `${title} · ${scope} · ${state}`;
        if (unread) {
          row.className += " has-unread";
          row.setAttribute("aria-description", en ? "Unread" : "未读");
        }
        row.dataset.recentKey = rowKey(r);
        row.dataset.status = r.statusKnown ? r.status : "unknown";
        if (selected) row.setAttribute("aria-current", "page");
        row.setAttribute("aria-label", `${title} · ${scope} · ${state}`);
        const line = node("span", "sidebar-recent-line", ""), dot = node("span", "sidebar-recent-dot", ""); dot.setAttribute("aria-hidden", "true");
        line.append(dot, node("span", "sidebar-item-name", title));
        const meta = node("small", "sidebar-project-path sidebar-recent-meta", "");
        meta.append(node("span", "sidebar-recent-scope", scope), node("span", "sidebar-recent-status", state));
        row.append(line, meta);
        row.onclick = () => this.open(r); list.appendChild(row);
      }
      if (more) {
        const btn = node("button", "sidebar-recent-more", en ? `Show ${more} more` : `再显示 ${more} 条`); btn.type = "button";
        btn.onclick = () => { const at = this.limit; this.limit += page; this.render(); list.querySelectorAll(".sidebar-recent-row")[at]?.focus(); }; list.appendChild(btn);
      }
      if (focus) [...list.children].find(el => el.dataset.recentKey === focus)?.focus({preventScroll:true});
    }
    // Display words for one row: title (a direct chat shows the Bot's name), scope and status.
    describe(r) {
      const o = this.o, en = o.language() === "en", direct = r.channel === "direct";
      const title = direct ? o.name(r.employee_id) || r.title : r.title;
      const scope = direct && r.project_id.startsWith("direct_") ? (en ? "Direct chat" : "私聊") : r.project_name;
      return {title, scope, state: statusLabel(r, en)};
    }
    // Whether this row is the chat on screen.
    current(r) { return !!this.o.selected?.(r); }
    // Command-palette entry: show Recent (opening a collapsed sidebar) with the filter set.
    showNeedsMe(on) {
      const toggle = byId("btn-sidebar-toggle");
      if (toggle && toggle.getAttribute("aria-expanded") === "false") toggle.click();
      if (!this.active) this.select(1);
      this.setFilter(on);
      this.filter?.focus();
      return true;
    }
    async openFilter(kind) {
      if (kind !== "running" && kind !== "actionable") return false;
      const toggle = byId("btn-sidebar-toggle"), search = byId("sidebar-search-input");
      if (toggle?.getAttribute("aria-expanded") === "false") toggle.click();
      if (search?.value) { search.value = ""; search.dispatchEvent(new Event("input", {bubbles:true})); }
      const view = this.globalView = {kind};
      this.runningOnly = kind === "running"; this.needsMe = !this.runningOnly; this.limit = page;
      if (this.active) this.render();
      const read = this.active ? this.refresh(true) : this.select(1);
      (this.runningOnly ? this.runningFilter : this.filter)?.focus();
      const result = await read;
      if (!this.active || view !== this.globalView) return false;
      return !!result?.known && !result.partial;
    }
    renderFilter(en, waiting, count, known) {
      if (!this.filter) return;
      this.filter.textContent = known && waiting ? (en ? `Only what needs me · ${waiting}` : `只看需要我 · ${waiting}`) : (en ? "Only what needs me" : "只看需要我");
      this.filter.setAttribute("aria-pressed", String(this.needsMe));
      this.filter.disabled = !this.rows && !this.globalView;
      this.filter.title = this.globalView?.kind === "actionable" ? (en ? "All chats waiting for you" : "所有等你处理的会话") : known ? (en ? "Show chats waiting for your approval or answer, or failed ones" : "只显示等你授权或回答和失败的会话") : (en ? "Status unknown; the filter cannot apply right now" : "状态未知，暂时无法筛选");
      this.filter.dataset.unknown = String(!known);
      this.runningFilter.textContent = (en ? "Running" : "运行中") + (known && this.globalView?.kind !== "actionable" ? ` · ${count}` : "");
      this.runningFilter.setAttribute("aria-pressed", String(!!this.runningOnly));
      this.runningFilter.disabled = !known && !this.runningOnly;
      this.runningFilter.dataset.unknown = String(!known);
      this.runningFilter.title = this.globalView?.kind === "running" ? (en ? "All running chats" : "所有运行中的会话") : en ? "Only running chats in Recent" : "只看最近会话里正在运行的任务";
    }
    // Restore links here ("查看运行中会话"): show Recent with every chat and focus a running one.
    reveal(status = "running") {
      const toggle = byId("btn-sidebar-toggle");
      if (toggle && toggle.getAttribute("aria-expanded") === "false") toggle.click();
      if (this.needsMe || this.runningOnly) this.setFilter(false);
      if (!this.active) this.select(1);
      const focus = () => {
        const row = [...this.list.querySelectorAll(".sidebar-recent-row")].find(el => el.dataset.status === status);
        if (row) { row.scrollIntoView?.({block:"nearest"}); row.focus(); return true; }
        return false;
      };
      if (focus()) return true;
      this.refresh(true).then(() => { if (!focus()) this.o.notice?.(this.o.language() === "en" ? "No running chats found in Recent; the status may have changed." : "「最近」里没有找到运行中的会话，状态可能已更新。"); });
      return false;
    }
    // Resolves "attend" (waiting card located), "open"
    // (chat opened; the caller may focus the composer) or false (nothing changed).
    // A newer open() or a tab switch supersedes this one.
    async open(r) {
      const o = this.o, seq = ++this.click, nav = o.navigation(), en = o.language() === "en";
      const current = () => seq === this.click && o.navigation() === nav;
      if (o.busy()) { o.notice(en ? "Wait for the current operation to finish." : "请等待当前操作完成。"); return false; }
      // Waiting for the user: the notification path opens the chat (with the same
      // unsaved-edit protection) and brings the waiting card into view.
      const attend = r.statusKnown && r.status === "needs_attention" && !!r.notification_id && !!o.attend;
      if (attend) {
        try { if (await o.attend(r)) { this.handled(); return "attend"; } }
        catch { /* fall back to opening the chat */ }
        if (!current()) return false;
      }
      try {
        const pid = encodeURIComponent(r.project_id), direct = r.channel === "direct";
        const [project, chat] = await Promise.all([this.read(`/api/history/projects/${pid}`), direct ? null : this.read(`/api/conversations/${encodeURIComponent(r.conversation_id)}?project_id=${pid}`)]);
        if (!current() || o.busy()) return false;
        if (project?.id !== r.project_id || (direct ? r.project_id.startsWith("direct_") && project.default_employee_id !== r.employee_id : !chat || chat.project_id !== project.id || chat.id !== r.conversation_id || chat.archived || (chat.loop_id || "") !== (r.loop_id || ""))) throw new Error(en ? "Chat no longer available" : "会话已变更或不再可用");
        // activateProject guards cross-project edits; guard same-project changes too.
        if (o.project()?.id === project.id && !o.canLeave()) return false;
        if (!o.activateProject(project, direct ? {type:"bot",id:r.employee_id} : {type:"project",id:project.id})) return false;
        if (chat && !o.conversations()?.openHistory(chat)) { o.notice(en ? "Could not open chat" : "未能打开会话"); return false; }
        this.render();
        if (attend) { o.notice(en ? "Opened the chat; the waiting item may already be handled." : "已打开会话；待处理项可能已被处理。"); this.handled(); return "stale"; }
        return "open";
      } catch (error) { if (current()) { o.notice(error.message); this.handled(); } return false; }
    }
    // Statuses just changed (or were wrong): the next read goes to the server.
    handled() {
      this.actionableRows = this.runningRows = null;
      if (this.active) this.refresh(true); else this.fetched = 0;
    }
    // ⌘⇧K: open the next chat waiting for the user (approval, answer, credentials, Loop).
    // The current chat is skipped; the end wraps to the first.
    // Presses while a jump is still running are dropped, not queued.
    async nextAttention() {
      const o = this.o, en = o.language() === "en", say = text => (o.inform || o.notice)(text);
      if (this.jumping) return false;
      if (o.busy()) { say(en ? "Wait for the current operation to finish." : "请等待当前操作完成。"); return false; }
      this.jumping = true;
      try {
        const result = await within(this.actionable(REFRESH_MS), STATUS_WAIT_MS);
        if (!result?.known) { say(en ? "Status unknown; can’t jump to chats that need you right now" : "状态未知，暂时无法跳转到待处理会话"); return false; }
        const seen = new Set(), list = [];
        for (const status of CYCLE) for (const r of result.rows) {
          const key = rowKey(r);
          if (r.status === status && !seen.has(key)) { seen.add(key); list.push(r); }
        }
        if (!list.length) { say(en ? "Nothing needs you right now" : "目前没有需要你处理的会话"); return false; }
        const at = list.findIndex(r => o.selected(r));
        if (at >= 0 && list.length === 1) {
          say(en ? "Only this chat is waiting for you." : "只有当前会话在等你处理");
          const r = list[0];
          // Bring the waiting card into view; nothing navigates.
          try {
            if (r.status === "needs_attention" && r.notification_id) await o.attend?.(r);
          } catch { /* the notice above already says where things stand */ }
          return false;
        }
        const index = at >= 0 ? (at + 1) % list.length : 0, target = list[index];
        const outcome = await this.open(target);
        if (outcome && outcome !== "stale") {
          const {title, state} = this.describe(target);
          say(en ? `Jumped to: ${title} · ${state} (${index + 1}/${list.length})` : `已跳到：${title} · ${state}（${index + 1}/${list.length}）`);
          if (outcome === "open") o.focusComposer?.();
        }
        return !!outcome;
      } finally { this.jumping = false; }
    }
  }
  RecentRail.statusLabel = statusLabel;
  RecentRail.key = rowKey;
  RecentRail.ATTENTION = ATTENTION;
  window.BotsTeamRecentRail = RecentRail;
})();
