// Bounded task window per chat scope (project conversation, Loop or direct Bot chat).
// The server pages whole root turns: /api/tasks?...&tail_roots=N returns {tasks,page,scope}
// with absolute 1-based turn ordinals. This module only keeps what was read, keyed by
// those ordinals, so loaded ranges, gaps and turn numbers never depend on how much of
// the conversation is on screen. An older server answers with a plain array: that is the
// complete scope and is used as-is.
(function () {
  "use strict";
  const PAGE = 20, NEAR = 60, AROUND = 11, AFTER = 5, KEEP = 4, MAX_ROOTS = 100;
  const live = task => task?.status === "pending" || task?.status === "running";
  // Server order is created_at,id. RFC 3339 strings with different fraction lengths do not
  // sort as text; compare milliseconds, then the remaining sub-millisecond digits, then ID.
  function stamp(value) {
    const text = String(value || ""), ms = Date.parse(text), fraction = /\.(\d+)/.exec(text)?.[1] || "";
    return [Number.isFinite(ms) ? ms : 0, fraction.padEnd(9, "0").slice(3, 9)];
  }
  function compare(a, b) {
    const x = stamp(a.created_at), y = stamp(b.created_at);
    return x[0] - y[0] || (x[1] < y[1] ? -1 : x[1] > y[1] ? 1 : 0) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0);
  }
  const nonNegative = value => Number.isSafeInteger(value) && value >= 0;
  const ids = value => Array.isArray(value) ? value.filter(id => typeof id === "string" && id) : [];
  function rootsOf(list) {
    const byID = new Map(list.map(task => [task.id, task])), rootOf = new Map();
    const find = task => {
      if (rootOf.has(task.id)) return rootOf.get(task.id);
      const seen = new Set();
      let node = task;
      while (node.parent_id && byID.has(node.parent_id) && !seen.has(node.id)) { seen.add(node.id); node = byID.get(node.parent_id); }
      const root = node.parent_id ? "" : node.id; // a child whose root is not in this read stays unplaced
      for (const id of [task.id, ...seen]) rootOf.set(id, root);
      return root;
    };
    for (const task of list) find(task);
    return rootOf;
  }

  // Scope key = the app's timelineKey(): JSON [projectID, "project"|"bot", conversationID|botID].
  function url(key, options = {}) {
    const [project, type, id] = JSON.parse(key), query = new URLSearchParams({project_id: project || ""});
    if (type === "bot") { query.set("conversation_id", ""); query.set("direct_employee_id", id || ""); }
    else query.set("conversation_id", id || "");
    query.set("tail_roots", String(Math.max(1, Math.min(MAX_ROOTS, options.count || PAGE))));
    if (options.before) query.set("before_root_id", options.before);
    else if (options.after) query.set("after_root_id", options.after);
    else if (options.around) query.set("around_task_id", options.around);
    return `/api/tasks?${query}`;
  }

  class Window {
    constructor(key) {
      this.key = key; this.loaded = false; this.legacy = false; this.failed = false; this.version = 0;
      this.earlier = "idle"; this.gapStatus = new Map(); this.clear();
    }
    clear() {
      this.tasks = new Map(); this.rootOf = new Map(); this.ordinals = new Map(); this.byOrdinal = new Map();
      this.summary = {latest: "", total: 0, team: false, active: [], cleanup: []};
      this.cache = null; this.version++;
    }
    // Merges one read. Returns {legacy, roots, reset}: roots are the root IDs this read
    // refreshed; reset means earlier reads no longer matched and were dropped.
    apply(data) {
      if (Array.isArray(data)) return this.applyLegacy(data);
      if (!data || !Array.isArray(data.tasks) || !data.page || !data.scope || !nonNegative(data.page.first_ordinal) || !nonNegative(data.scope.total_roots)) throw new Error("Invalid task page");
      const list = data.tasks.filter(task => task && typeof task.id === "string"), page = data.page, scope = data.scope;
      const roots = list.filter(task => !task.parent_id).sort(compare).map(task => task.id), rootOf = rootsOf(list);
      const conflict = roots.some((id, index) => {
        const ordinal = page.first_ordinal + index, held = this.byOrdinal.get(ordinal), known = this.ordinals.get(id);
        return (held && held !== id) || (known && known !== ordinal);
      }) || (scope.latest_root_id && this.ordinals.has(scope.latest_root_id) && this.ordinals.get(scope.latest_root_id) !== scope.total_roots);
      // History was rewritten under us (turns removed or reordered): start over from this read.
      const reset = conflict || this.legacy;
      if (reset) { this.clear(); this.legacy = false; }
      const fresh = new Set(roots);
      for (const [id, root] of [...this.rootOf]) if (fresh.has(root)) { this.tasks.delete(id); this.rootOf.delete(id); }
      roots.forEach((id, index) => { const ordinal = page.first_ordinal + index; this.ordinals.set(id, ordinal); this.byOrdinal.set(ordinal, id); });
      for (const task of list) { const root = rootOf.get(task.id); if (!root || !this.ordinals.has(root)) continue; this.tasks.set(task.id, task); this.rootOf.set(task.id, root); }
      this.summary = {latest: typeof scope.latest_root_id === "string" ? scope.latest_root_id : "", total: scope.total_roots, team: !!scope.has_team_history, active: ids(scope.active_task_ids), cleanup: ids(scope.cleanup_task_ids)};
      // Turns past the conversation's end were removed.
      for (const [ordinal, id] of [...this.byOrdinal]) if (ordinal > this.summary.total) this.dropRoot(id);
      this.loaded = true; this.failed = false; this.cache = null; this.version++;
      return {legacy: false, roots, reset};
    }
    applyLegacy(list) {
      this.clear(); this.legacy = true;
      const tasks = list.filter(task => task && typeof task.id === "string"), rootOf = rootsOf(tasks);
      const roots = tasks.filter(task => !task.parent_id).sort(compare);
      roots.forEach((task, index) => { this.ordinals.set(task.id, index + 1); this.byOrdinal.set(index + 1, task.id); });
      for (const task of tasks) { this.tasks.set(task.id, task); this.rootOf.set(task.id, rootOf.get(task.id) || ""); }
      this.summary = {latest: roots.at(-1)?.id || "", total: roots.length, team: roots.some(task => task.mode !== "direct" || !!task.loop_id), active: tasks.filter(live).map(task => task.id), cleanup: []};
      this.loaded = true; this.failed = false; this.cache = tasks; this.version++;
      return {legacy: true, roots: roots.map(task => task.id), reset: false};
    }
    dropRoot(id) {
      const ordinal = this.ordinals.get(id);
      this.ordinals.delete(id); if (ordinal) this.byOrdinal.delete(ordinal);
      for (const [task, root] of [...this.rootOf]) if (root === id) { this.tasks.delete(task); this.rootOf.delete(task); }
    }
    // A locally confirmed write (cancel, new turn) without waiting for the next read.
    put(task) { if (task?.id && this.tasks.has(task.id)) { this.tasks.set(task.id, task); this.cache = null; this.version++; } }
    list() {
      if (!this.cache) this.cache = [...this.tasks.values()].sort(compare);
      return this.cache;
    }
    ordinal(taskID) { return this.ordinals.get(this.rootOf.get(taskID) || taskID) || 0; }
    root(taskID) { return this.rootOf.get(taskID) || ""; }
    has(taskID) { return this.tasks.has(taskID); }
    // Contiguous loaded turn ranges, oldest first.
    segments() {
      const out = [];
      for (const ordinal of [...this.byOrdinal.keys()].sort((a, b) => a - b)) {
        const last = out.at(-1);
        if (last && ordinal === last.end + 1) { last.end = ordinal; last.lastRoot = this.byOrdinal.get(ordinal); }
        else out.push({start: ordinal, end: ordinal, firstRoot: this.byOrdinal.get(ordinal), lastRoot: this.byOrdinal.get(ordinal)});
      }
      return out;
    }
    // Turns before the first loaded one (0 for a complete or legacy window).
    before() { if (!this.loaded || this.legacy) return 0; const first = this.segments()[0]; return first ? first.start - 1 : 0; }
    firstRoot() { return this.segments()[0]?.firstRoot || ""; }
    // Unloaded stretches between loaded ranges, and after the last one if newer turns are missing.
    gaps() {
      if (!this.loaded || this.legacy) return [];
      const segments = this.segments(), out = [];
      for (let i = 1; i < segments.length; i++) out.push({after: segments[i - 1].lastRoot, before: segments[i].firstRoot, count: segments[i].start - segments[i - 1].end - 1});
      const last = segments.at(-1);
      if (last && last.end < this.summary.total) out.push({after: last.lastRoot, before: "", count: this.summary.total - last.end});
      return out;
    }
    // Reads still needed after a tail read: active or cleanup-pending work outside it, and
    // turns held from earlier reads that were still unsettled and are no longer reported
    // as active (they ended; re-read them so a stale "running" never lingers).
    needs(fresh, unsettled = () => false) {
      if (this.legacy) return [];
      const refreshed = new Set(fresh), wanted = new Map(), flagged = new Set([...this.summary.active, ...this.summary.cleanup]);
      for (const id of flagged) {
        const root = this.rootOf.get(id);
        if (!root) wanted.set(`task:${id}`, id); else if (!refreshed.has(root)) wanted.set(root, root);
      }
      for (const [id, task] of this.tasks) {
        const root = this.rootOf.get(id);
        if (root && !refreshed.has(root) && !flagged.has(id) && (live(task) || unsettled(task))) wanted.set(root, root);
      }
      return [...new Set(wanted.values())];
    }
    // How to bring a task into view: null when already loaded or unknown to this window.
    // Within NEAR turns of the latest the range is filled up to the tail without a gap.
    plan(target) {
      const ordinal = this.ordinal(target), tail = this.segments().at(-1);
      if (!ordinal || !tail) return null;
      const near = this.summary.total - ordinal < NEAR;
      const segment = this.segments().find(item => item.start <= ordinal && ordinal <= item.end);
      if (!segment || segment === tail) return null;
      const gap = tail.start - segment.end - 1;
      if (gap <= 0) return null;
      return near ? {after: segment.lastRoot, count: Math.min(MAX_ROOTS, gap)} : segment.end - ordinal < AFTER * 2 ? {after: segment.lastRoot, count: Math.min(AFTER, gap)} : null;
    }
  }

  class Store {
    constructor(options = {}) { this.keep = options.keep || KEEP; this.windows = new Map(); }
    get(key) { return this.windows.get(key) || null; }
    ensure(key) {
      let win = this.windows.get(key);
      if (win) { this.windows.delete(key); this.windows.set(key, win); return win; }
      this.windows.set(key, win = new Window(key));
      while (this.windows.size > this.keep) this.windows.delete(this.windows.keys().next().value);
      return win;
    }
    drop(match) { for (const key of [...this.windows.keys()]) if (match(JSON.parse(key))) this.windows.delete(key); }
    reset() { this.windows.clear(); }
    // Everything known for this project: the current scope first, other cached scopes after.
    tasks(projectID, current) {
      const out = [], seen = new Set(), add = win => { for (const task of win.list()) if (!seen.has(task.id)) { seen.add(task.id); out.push(task); } };
      const first = this.windows.get(current);
      if (first) add(first);
      for (const [key, win] of this.windows) if (key !== current && JSON.parse(key)[0] === projectID) add(win);
      return out;
    }
  }

  // Pill banners reuse .history-gap-banner: "earlier" sits at the top of the timeline,
  // "gap" between two loaded ranges. One element per banner, updated in place.
  class Banner {
    constructor(kind, onLoad) {
      this.kind = kind;
      const el = this.el = document.createElement("div");
      el.className = `history-gap-banner task-window-banner is-${kind}`;
      el.setAttribute("role", "status");
      this.label = document.createElement("span");
      this.button = document.createElement("button");
      this.button.type = "button"; this.button.className = "text-btn";
      this.button.addEventListener("click", () => onLoad?.());
      el.append(this.label, this.button);
    }
    update({count = 0, status = "idle", english = false}) {
      const t = (zh, en) => english ? en : zh, earlier = this.kind === "earlier";
      this.el.dataset.status = status;
      if (status === "loading") {
        this.label.textContent = earlier ? t(`正在加载更早的 ${Math.min(PAGE, count) || PAGE} 轮…`, `Loading ${Math.min(PAGE, count) || PAGE} earlier turns…`) : t("正在加载此段…", "Loading this stretch…");
        this.button.hidden = true;
      } else if (status === "error") {
        this.label.textContent = t("加载失败", "Couldn’t load");
        this.button.textContent = t("重试", "Retry"); this.button.hidden = false;
      } else {
        this.label.textContent = earlier ? (count > 0 ? t(`更早还有 ${count} 轮`, `${count} earlier turns`) : t("更早还有记录", "Earlier history")) : t(`中间还有 ${count} 轮未加载`, `${count} turns not loaded`);
        this.button.textContent = earlier ? t("加载更早", "Load earlier") : t("加载此段", "Load this stretch");
        this.button.hidden = false;
      }
      this.button.disabled = status === "loading";
      return this.el;
    }
  }

  window.BotsTeamTaskWindow = Object.freeze({Store, Window, Banner, url, compare, PAGE, NEAR, AROUND, AFTER});
})();
