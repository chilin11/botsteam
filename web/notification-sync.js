// Unified notification inbox sync (GET /api/notifications). The backend owns
// read/ignored receipts and the full pending (L1) snapshot; this module keeps a
// per-server cache, applies pages atomically and only then decides which new
// entries may become a desktop system notification. It never builds visible
// notification text: Electron's main process does, from the status enum only.
(function () {
  "use strict";
  const CURSOR = /^([0-9a-f]{32}):(0|[1-9][0-9]{0,18})$/, HEX32 = /^[0-9a-f]{32}$/, REF = /^[A-Za-z0-9_.-]{0,192}$/;
  const RESULT_STATUSES = ["completed", "failed", "interrupted"];
  const ACTION_KINDS = ["permission_pending", "question_pending", "credential_pending", "loop_waiting"];
  const MAX_ITEMS = 1000, MAX_DELIVERED = 3000, MAX_PAGES = 30, INPUT_WINDOW = 120000, RENEW = 10000;
  // Local, per-device preferences. They gate optional system notifications only;
  // the inbox, receipts and L1 cards are never switched off here.
  const DEFAULT_PREFS = Object.freeze({ system_enabled: true, action_required: true, task_problem: true, task_completed: false, transfer_result: true });
  const PREFS_KEY = "botsteam_notification_prefs_v1";

  function parseCursor(value) {
    const match = typeof value === "string" ? CURSOR.exec(value) : null;
    return match ? { epoch: match[1], seq: BigInt(match[2]) } : null;
  }
  const seqOf = id => parseCursor(id)?.seq ?? -1n;
  const compareIDs = (a, b) => { const x = seqOf(a), y = seqOf(b); return x < y ? -1 : x > y ? 1 : 0; };
  const ref = value => typeof value === "string" && REF.test(value);
  const category = entry => ACTION_KINDS.includes(entry.kind) ? "action_required" : entry.status === "completed" ? "task_completed" : "task_problem";
  // (project, conversation) identifies a session; (project, employee) only for
  // legacy direct chats without a conversation. Two empty references never match.
  function matchesView(view, target) {
    if (!view || !target || !view.project_id || view.project_id !== target.project_id) return false;
    if (target.conversation_id) return view.conversation_id === target.conversation_id;
    return !view.conversation_id && !!target.employee_id && view.employee_id === target.employee_id;
  }

  function readPrefs(storage) {
    try {
      const saved = JSON.parse(storage?.getItem?.(PREFS_KEY) || "{}"), out = { ...DEFAULT_PREFS };
      if (saved && typeof saved === "object") for (const key of Object.keys(DEFAULT_PREFS)) if (typeof saved[key] === "boolean") out[key] = saved[key];
      return out;
    } catch { return { ...DEFAULT_PREFS }; }
  }
  function writePrefs(storage, prefs) {
    const out = readPrefs(null);
    for (const key of Object.keys(DEFAULT_PREFS)) if (typeof prefs?.[key] === "boolean") out[key] = prefs[key];
    try { storage?.setItem?.(PREFS_KEY, JSON.stringify(out)); return { prefs: out, saved: true }; } catch { return { prefs: out, saved: false }; }
  }

  function cleanResult(item, epoch) {
    const id = parseCursor(item?.id);
    if (!id || id.epoch !== epoch || id.seq <= 0n || !RESULT_STATUSES.includes(item.status) || typeof item.created_at !== "string") return null;
    if (![item.task_id, item.project_id, item.conversation_id, item.employee_id].every(ref)) return null;
    return { id: item.id, status: item.status, created_at: item.created_at, task_id: item.task_id, project_id: item.project_id, conversation_id: item.conversation_id, employee_id: item.employee_id };
  }
  function cleanAction(item) {
    if (!item || typeof item.id !== "string" || item.id.length > 400 || !ACTION_KINDS.includes(item.kind) || typeof item.read !== "boolean") return null;
    if (![item.source_id, item.task_id, item.run_id, item.project_id, item.conversation_id, item.employee_id, item.loop_id].every(ref)) return null;
    return { id: item.id, kind: item.kind, source_id: item.source_id, read: item.read, task_id: item.task_id, run_id: item.run_id, project_id: item.project_id, conversation_id: item.conversation_id, employee_id: item.employee_id, loop_id: item.loop_id };
  }
  // Rejects the whole page on any malformed field: a partial page must never
  // replace the pending list or advance the cursor.
  function validPage(data) {
    if (!data || data.version !== 1 || !HEX32.test(data.server_id || "")) return null;
    const cursor = parseCursor(data.cursor), low = parseCursor(data.retained_from);
    if (!cursor || !low || low.epoch !== cursor.epoch || !["more", "reset", "gap"].every(key => typeof data[key] === "boolean")) return null;
    if (![data.items, data.read_ids, data.ignored_ids, data.pending].every(Array.isArray)) return null;
    const items = data.items.map(item => cleanResult(item, cursor.epoch)), pending = data.pending.map(cleanAction);
    if (items.includes(null) || pending.includes(null)) return null;
    const ids = list => list.every(id => parseCursor(id)?.epoch === cursor.epoch);
    if (!ids(data.read_ids) || !ids(data.ignored_ids)) return null;
    const presence = data.presence && typeof data.presence === "object" ? data.presence : {};
    const viewing = Array.isArray(presence.viewing) ? presence.viewing.filter(v => v && [v.project_id, v.conversation_id, v.employee_id].every(ref)) : [];
    return { server_id: data.server_id, cursor: data.cursor, retained_from: data.retained_from, more: data.more, reset: data.reset, gap: data.gap,
      items, read_ids: data.read_ids.slice(), ignored_ids: data.ignored_ids.slice(), pending, presence: { desktop_active: presence.desktop_active === true, viewing } };
  }

  // Merges one validated page into the cached record. Returns the next record
  // and the entries observed for the first time. Baselines (first contact,
  // reset), gap catch-up and the catch-up right after launch are recorded as
  // observed but never delivered; they stay unread in the inbox.
  function applyPage(prev, page, catchUp = false) {
    const base = prev && prev.server_id === page.server_id && parseCursor(prev.cursor)?.epoch === parseCursor(page.cursor).epoch ? prev : null;
    const items = base && !page.reset ? base.items.slice() : [], known = new Set(items.map(item => item.id)), fresh = [];
    for (const item of page.items) if (!known.has(item.id)) { known.add(item.id); items.push(item); fresh.push(item); }
    const low = parseCursor(page.retained_from).seq;
    let kept = items.filter(item => seqOf(item.id) >= low).sort((a, b) => compareIDs(a.id, b.id));
    if (kept.length > MAX_ITEMS) kept = kept.slice(-MAX_ITEMS);
    const delivered = new Set(prev && prev.server_id === page.server_id ? prev.delivered || [] : []), quiet = catchUp || page.reset || page.gap || !base?.initialized;
    const observed = [];
    for (const item of fresh) if (!delivered.has(item.id)) { delivered.add(item.id); if (!quiet) observed.push({ ...item, type: "result" }); }
    for (const item of page.pending) if (!delivered.has(item.id)) { delivered.add(item.id); if (!quiet) observed.push({ ...item, type: "action" }); }
    // Entries handled elsewhere (resolved L1, or read/ignored on another device)
    // lose their system notification. Only meaningful against a prior record.
    const read = new Set(page.read_ids), ignored = new Set(page.ignored_ids), retired = [];
    if (base) {
      const live = new Set(page.pending.map(item => item.id)), before = new Set([...base.read, ...base.ignored]);
      const readBefore = new Set(base.pending.filter(item => item.read).map(item => item.id));
      for (const item of base.pending) if (!live.has(item.id)) retired.push(item.id);
      for (const id of [...read, ...ignored]) if (!before.has(id)) retired.push(id);
      for (const item of page.pending) if (item.read && !readBefore.has(item.id)) retired.push(item.id);
    }
    const record = { v: 1, server_id: page.server_id, cursor: page.cursor, retained_from: page.retained_from, initialized: true,
      gap: !!(page.gap || (base && !page.reset && base.gap)), items: kept, read: [...read], ignored: [...ignored], pending: page.pending,
      delivered: [...delivered].slice(-MAX_DELIVERED) };
    return { record, observed, retired: [...new Set(retired)] };
  }

  // A poll started before a successful receipt can finish after it. Receipts
  // only advance, but never carry them across server, epoch or retention changes.
  function keepReceipts(record, current) {
    if (!current || record.server_id !== current.server_id || parseCursor(record.cursor).epoch !== parseCursor(current.cursor).epoch) return;
    const relevant = new Set(record.items.map(item => item.id));
    const ignored = new Set(record.ignored), read = new Set(record.read);
    for (const id of current.ignored) if (relevant.has(id)) ignored.add(id);
    for (const id of current.read) if (relevant.has(id)) read.add(id);
    record.ignored = [...ignored]; record.read = [...read].filter(id => !ignored.has(id));
    const actions = new Set(current.pending.filter(item => item.read).map(item => item.id));
    for (const item of record.pending) if (actions.has(item.id)) item.read = true;
  }

  class MemoryStore {
    constructor() { this.data = new Map(); this.persistent = false; }
    async get(key) { const value = this.data.get(key); return value === undefined ? null : JSON.parse(JSON.stringify(value)); }
    // mutate(current) returns the next value, or undefined to abort.
    async update(key, mutate) {
      const next = mutate(await this.get(key));
      if (next === undefined) return false;
      this.data.set(key, JSON.parse(JSON.stringify(next))); return true;
    }
  }
  // Same-origin tabs share one cache. Each write is a single readwrite
  // transaction whose mutate step checks the expected old cursor, so a late
  // response from another tab can never move the cursor backwards.
  class IndexedDBStore {
    constructor(factory, name = "botsteam-notifications") { this.factory = factory; this.name = name; this.persistent = true; this.db = null; }
    open() {
      if (!this.db) this.db = new Promise((resolve, reject) => {
        const request = this.factory.open(this.name, 1);
        request.onupgradeneeded = () => { if (!request.result.objectStoreNames.contains("kv")) request.result.createObjectStore("kv"); };
        request.onsuccess = () => resolve(request.result);
        request.onerror = () => reject(request.error || new Error("IndexedDB unavailable"));
        request.onblocked = () => reject(new Error("IndexedDB blocked"));
      });
      return this.db;
    }
    async get(key) {
      const db = await this.open();
      return new Promise((resolve, reject) => {
        const request = db.transaction("kv", "readonly").objectStore("kv").get(key);
        request.onsuccess = () => resolve(request.result ?? null); request.onerror = () => reject(request.error);
      });
    }
    async update(key, mutate) {
      const db = await this.open();
      return new Promise((resolve, reject) => {
        const tx = db.transaction("kv", "readwrite"), kv = tx.objectStore("kv"); let wrote = false;
        const request = kv.get(key);
        request.onsuccess = () => { const next = mutate(request.result ?? null); if (next !== undefined) { kv.put(next, key); wrote = true; } };
        tx.oncomplete = () => resolve(wrote); tx.onerror = () => reject(tx.error); tx.onabort = () => reject(tx.error || new Error("aborted"));
      });
    }
  }

  const randomHex = crypto => {
    const bytes = new Uint8Array(16);
    if (crypto?.getRandomValues) crypto.getRandomValues(bytes); else for (let i = 0; i < 16; i++) bytes[i] = Math.floor(Math.random() * 256);
    return Array.from(bytes, b => b.toString(16).padStart(2, "0")).join("");
  };

  class Sync {
    // options: api(path, init), store, origin, prefs(), bridge() (Electron
    // narrow API or null), foreground(), viewing(), onChange(), now(), timers.
    constructor(options) {
      this.o = options; this.record = null; this.status = "loading"; this.presence = { desktop_active: false, viewing: [] };
      this.clientID = options.clientID || randomHex(options.crypto); this.lastInput = -Infinity; this.failures = 0;
      this.polling = null; this.timer = null; this.presenceChain = Promise.resolve(); this.presenceKey = ""; this.presenceSent = -Infinity; this.presenceForeground = false;
      this.stopped = false; this.catchUp = false; this.observers = new Set();
      this.viewReceipts = new Set();
    }
    now() { return this.o.now ? this.o.now() : Date.now(); }
    changed() { try { this.o.onChange?.(); } catch { /* UI refresh failures stay local */ } }
    input() { this.lastInput = this.now(); }
    async start() {
      try {
        const alias = await this.o.store.get(`alias:${this.o.origin || ""}`);
        if (typeof alias === "string" && HEX32.test(alias)) this.record = await this.o.store.get(`server:${alias}`);
        if (this.record) { this.catchUp = true; this.changed(); }
      } catch { this.record = null; }
      return this.poll();
    }
    schedule() {
      if (this.stopped || !this.o.setTimeout) return;
      this.o.clearTimeout?.(this.timer);
      const backoff = this.failures ? Math.min(60000, 5000 * 2 ** Math.min(this.failures - 1, 4)) : 0;
      const idle = this.o.hiddenInterval && !this.o.bridge?.() && this.o.hidden?.() ? this.o.hiddenInterval : 5000;
      this.timer = this.o.setTimeout(() => this.poll(), Math.max(idle, backoff));
    }
    // fn(complete) after every round: true only when the full state was read. Returns a remover.
    observe(fn) { this.observers.add(fn); return () => { this.observers.delete(fn); }; }
    // One poller per Sync; overlapping calls share the running round. Resolves to `complete`.
    poll() {
      let complete = false;
      if (!this.polling) this.polling = this.round().then(done => (complete = done === true)).finally(() => {
        this.polling = null; this.schedule();
        for (const fn of this.observers) try { fn(complete); } catch { /* an observer never stops the sync */ }
      });
      return this.polling;
    }
    async round() {
      if (!this.record) this.status = "loading";
      for (let page = 0; page < MAX_PAGES; page++) {
        const prev = this.record, cursor = prev?.cursor;
        let response, data;
        try {
          response = await this.o.api(cursor ? `/api/notifications?cursor=${encodeURIComponent(cursor)}` : "/api/notifications");
          data = await response.json().catch(() => null);
        } catch { return this.fail("offline"); }
        if (response.status === 404) return this.fail("unsupported");
        if ([401, 403].includes(response.status)) return this.fail("auth");
        if (!response.ok) return this.fail("offline");
        const valid = validPage(data);
        if (!valid) return this.fail("offline");
        // Only the first page of a gap catch-up says gap=true (later pages start
        // inside the retained window). Stay quiet until the backlog ends, across
        // rounds too: those entries reach the inbox unread, never as popups.
        if (valid.gap) this.catchUp = true;
        if (!prev || prev.server_id !== valid.server_id) {
          // Another address may lead to a database we already cached: resume it
          // instead of replacing it with a fresh baseline.
          const cached = await this.o.store.get(`server:${valid.server_id}`).catch(() => null);
          if (cached?.cursor && cached.cursor !== cursor) { await this.switchServer(prev, cached); continue; }
        }
        const { record, observed, retired } = applyPage(prev, valid, this.catchUp);
        let committed = false;
        try {
          committed = await this.o.store.update(`server:${record.server_id}`, current => {
            // A baseline may only create the record; never overwrite another tab's.
            const expected = prev && prev.server_id === record.server_id ? prev.cursor : null;
            if ((current?.cursor ?? null) !== expected) return undefined;
            keepReceipts(record, current);
            return record;
          });
          if (committed) await this.o.store.update(`alias:${this.o.origin || ""}`, () => record.server_id);
        } catch { committed = false; }
        if (!committed) {
          // Another tab advanced this server first. Adopt its record; deliver nothing.
          const current = await this.o.store.get(`server:${record.server_id}`).catch(() => null);
          if (current) this.record = current;
          this.changed(); continue;
        }
        if (prev && prev.server_id !== record.server_id) this.closeAll(prev);
        if (prev !== this.record) keepReceipts(record, this.record);
        this.record = record; this.presence = valid.presence; this.failures = 0;
        this.status = record.gap ? "gap" : "ok";
        for (const id of retired) this.close(id);
        for (const entry of observed) if (this.shouldDeliver(entry)) this.deliver(entry);
        this.changed();
        if (!valid.more) { this.catchUp = false; return true; }
      }
    }
    async switchServer(prev, cached) {
      if (prev) this.closeAll(prev);
      this.record = cached;
      try { await this.o.store.update(`alias:${this.o.origin || ""}`, () => cached.server_id); } catch { /* alias is a hint */ }
    }
    fail(status) {
      // Failures never clear entries or advance the cursor.
      this.status = status; if (status !== "unsupported") this.failures++; this.changed();
    }
    unread(entry) {
      const record = this.record; if (!record) return false;
      if (entry.type === "action" || ACTION_KINDS.includes(entry.kind)) return !(record.pending.find(item => item.id === entry.id) || entry).read;
      return !record.read.includes(entry.id) && !record.ignored.includes(entry.id);
    }
    shouldDeliver(entry) {
      const bridge = this.o.bridge?.(), prefs = this.o.prefs();
      if (!bridge || !prefs.system_enabled || !prefs[category(entry)] || !this.unread(entry)) return false;
      if (this.presence.viewing.some(view => matchesView(view, entry))) return false;
      if (this.o.foreground() && matchesView(this.o.viewing(), entry)) return false;
      return true;
    }
    deliver(entry) {
      const bridge = this.o.bridge?.(); if (!bridge) return;
      const payload = { server_id: this.record.server_id, id: entry.id, status: entry.type === "action" ? entry.kind : entry.status,
        project_id: entry.project_id, conversation_id: entry.conversation_id, employee_id: entry.employee_id };
      Promise.resolve(bridge.show(payload)).catch(() => {});
    }
    close(id, record = this.record) {
      const bridge = this.o.bridge?.(); if (!bridge || !record) return;
      Promise.resolve(bridge.close({ server_id: record.server_id, id })).catch(() => {});
    }
    closeAll(record) { for (const id of [...record.pending.map(item => item.id), ...record.items.map(item => item.id)]) this.close(id, record); }
    view() {
      const record = this.record;
      if (!record) return { pending: [], results: [], unread: 0, unreadActions: 0, pendingCount: 0 };
      const read = new Set(record.read), ignored = new Set(record.ignored);
      const results = record.items.filter(item => !ignored.has(item.id)).map(item => ({ ...item, unread: !read.has(item.id) })).reverse();
      const pending = record.pending.map(item => ({ ...item, unread: !item.read }));
      const unreadActions = pending.filter(item => item.unread).length;
      return { pending, results, unreadActions, pendingCount: pending.length, unread: unreadActions + results.filter(item => item.unread).length };
    }
    // Receipts: only after a 200 is the local copy updated. 409/410 refresh and
    // are reported to the caller; a stale "mark all" is never retried.
    async receipt(body) {
      if (!this.record) return { ok: false, status: 0 };
      const response = await this.o.api("/api/notifications/receipt", { method: "POST", body: { server_id: this.record.server_id, ...body } });
      if (!response.ok) { if ([409, 410].includes(response.status)) this.poll(); return { ok: false, status: response.status }; }
      return { ok: true, status: 200 };
    }
    async local(mutate) {
      const server = this.record.server_id;
      try { await this.o.store.update(`server:${server}`, current => current ? mutate(current) : undefined); this.record = await this.o.store.get(`server:${server}`) || this.record; }
      catch { this.record = mutate({ ...this.record }); }
      this.changed();
    }
    // A visible chat is an acknowledgement, not a decision on any pending card.
    async readViewed() {
      const record = this.record;
      if (!record || this.stopped || !["ok", "gap"].includes(this.status) || !this.o.foreground()) return;
      const view = this.o.viewing();
      if (!view?.project_id || (!view.conversation_id && !view.employee_id)) return;
      const epoch = parseCursor(record.cursor).epoch;
      const key = JSON.stringify([record.server_id, epoch, view.project_id, view.conversation_id, view.employee_id]);
      if (this.viewReceipts.has(key)) return;
      const seen = new Set([...record.read, ...record.ignored]);
      const results = record.items.filter(item => !seen.has(item.id) && matchesView(view, item)).map(item => item.id);
      const actions = record.pending.filter(item => !item.read && matchesView(view, item)).map(item => item.id);
      if (!results.length && !actions.length) return;
      this.viewReceipts.add(key);
      const current = r => r?.server_id === record.server_id && parseCursor(r.cursor)?.epoch === epoch;
      try {
        const response = await this.receipt({result_ids: results, action_ids: actions, state: "read"});
        if (!response.ok || !current(this.record)) return;
        const apply = r => {
          if (!current(r)) return;
          const ids = new Set(results), pending = new Set(actions);
          return {...r, read: [...new Set([...r.read, ...r.items.filter(item => ids.has(item.id)).map(item => item.id)])],
            pending: r.pending.map(item => pending.has(item.id) ? {...item, read: true} : item)};
        };
        await this.o.store.update(`server:${record.server_id}`, apply).catch(() => {});
        if (!current(this.record)) return;
        this.record = apply(this.record);
        for (const id of [...results, ...actions]) this.close(id, record);
        this.changed();
      } catch { /* Keep unread until the next successful sync. */ }
      finally { this.viewReceipts.delete(key); }
    }
    async markRead(id) {
      const result = await this.receipt({ id, state: "read" });
      if (!result.ok) return result;
      await this.local(record => {
        const pending = record.pending.map(item => item.id === id ? { ...item, read: true } : item);
        return { ...record, pending, read: parseCursor(id) && !record.read.includes(id) ? [...record.read, id] : record.read };
      });
      this.close(id); return result;
    }
    async ignore(id) {
      if (!parseCursor(id)) return { ok: false, status: 400 };
      const result = await this.receipt({ id, state: "ignored" });
      if (!result.ok) return result;
      await this.local(record => ({ ...record, ignored: record.ignored.includes(id) ? record.ignored : [...record.ignored, id] }));
      this.close(id); return result;
    }
    // Marks exactly what the user saw: results through the shown cursor and the
    // listed unread pending items. Newer entries stay unread.
    async markAllRead() {
      const record = this.record; if (!record) return { ok: false, status: 0 };
      const actions = record.pending.filter(item => !item.read).map(item => item.id), through = record.cursor;
      const result = await this.receipt({ through_cursor: through, ...(actions.length ? { action_ids: actions } : {}), state: "read" });
      if (!result.ok) return result;
      const limit = seqOf(through);
      await this.local(current => {
        const readIDs = new Set(current.read);
        for (const item of current.items) if (seqOf(item.id) <= limit) readIDs.add(item.id);
        return { ...current, read: [...readIDs], pending: current.pending.map(item => actions.includes(item.id) ? { ...item, read: true } : item) };
      });
      for (const item of record.items) if (seqOf(item.id) <= limit) this.close(item.id);
      for (const id of actions) this.close(id);
      return result;
    }
    async clearGap() { if (this.record?.gap) await this.local(record => ({ ...record, gap: false })); if (this.status === "gap") this.status = "ok"; this.changed(); }
    // Presence: immediate on change, renewed every 10 s while in the
    // foreground, explicitly withdrawn when leaving it. Serialized per window.
    presenceBody() {
      const foreground = !!this.o.foreground(), view = foreground ? this.o.viewing() : null;
      const clean = value => (typeof value === "string" && REF.test(value) ? value : "");
      const project = clean(view?.project_id), conversation = project ? clean(view?.conversation_id) : "";
      return { server_id: this.record?.server_id || "", client_id: this.clientID, foreground, recent_input: foreground && this.now() - this.lastInput < INPUT_WINDOW,
        project_id: project, conversation_id: conversation, employee_id: project && !conversation ? clean(view?.employee_id) : "" };
    }
    presenceTick() {
      if (!this.record || this.stopped) return null;
      const body = this.presenceBody(), key = JSON.stringify(body), now = this.now();
      if (!body.foreground ? !this.presenceForeground : key === this.presenceKey && now - this.presenceSent < RENEW) return null;
      this.presenceKey = key; this.presenceSent = now; this.presenceForeground = body.foreground;
      this.presenceChain = this.presenceChain.then(async () => {
        try {
          const response = await this.o.api("/api/notifications/presence", { method: "POST", body });
          if (response.status === 409) { this.presenceKey = ""; this.poll(); }
          else if (!response.ok) this.presenceKey = "";
        } catch { this.presenceKey = ""; }
      });
      return this.presenceChain;
    }
    stop() { this.stopped = true; this.o.clearTimeout?.(this.timer); }
  }

  window.BotsTeamNotificationSync = Object.freeze({ Sync, MemoryStore, IndexedDBStore, applyPage, validPage, parseCursor, matchesView, category, readPrefs, writePrefs, DEFAULT_PREFS, PREFS_KEY, ACTION_KINDS });
})();
