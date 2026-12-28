'use strict';
// Unified notification inbox (web/notification-sync.js), Electron structured
// notifications (desktop/notifications.cjs) and their wiring.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.resolve(__dirname, '..');
const read = file => fs.readFileSync(path.join(root, file), 'utf8');

function loadSync() {
  const window = {};
  vm.runInNewContext(read('web/notification-sync.js'), { window });
  return window.BotsTeamNotificationSync;
}
const S = loadSync();
const SERVER = 'a'.repeat(32), OTHER = 'b'.repeat(32), E = 'e'.repeat(32), E2 = 'f'.repeat(32);
const c = (n, epoch = E) => `${epoch}:${n}`;
const result = (n, status = 'failed', extra = {}) => ({ id: c(n), status, created_at: '2026-12-11T00:00:00Z', task_id: `t${n}`, project_id: 'p', conversation_id: `c${n}`, employee_id: 'bot_x', ...extra });
const action = (id, extra = {}) => ({ id, kind: 'question_pending', source_id: id.slice(2), read: false, task_id: 't', run_id: 'r', project_id: 'p', conversation_id: 'cq', employee_id: '', loop_id: '', ...extra });
const page = (over = {}) => ({ version: 1, server_id: SERVER, cursor: c(0), retained_from: c(0), more: false, reset: false, gap: false, items: [], read_ids: [], ignored_ids: [], pending: [], presence: { desktop_active: false, viewing: [] }, ...over });
const json = (status, body) => ({ ok: status >= 200 && status < 300, status, json: async () => body });

function harness({ prefs = {}, store = new S.MemoryStore(), bridge = true, origin = 'http://127.0.0.1:8099' } = {}) {
  const calls = [], shown = [], closed = [], responses = [];
  let foreground = true, viewing = null, now = 1000000;
  const api = async (url, init) => {
    calls.push({ url, init });
    const next = responses.shift();
    if (!next) throw new Error(`unexpected request ${url}`);
    return typeof next === 'function' ? next(url, init) : next;
  };
  const native = { show: payload => { shown.push(payload); return { submitted: true }; }, close: ref => { closed.push(ref); return { ok: true }; } };
  const sync = new S.Sync({ api, store, origin, prefs: () => ({ ...S.DEFAULT_PREFS, ...prefs }), bridge: () => (bridge ? native : null),
    foreground: () => foreground, viewing: () => viewing, now: () => now, clientID: '1'.repeat(32) });
  return { sync, calls, shown, closed, store, queue: (...items) => responses.push(...items), pending: () => responses.length,
    set: values => { if ('foreground' in values) foreground = values.foreground; if ('viewing' in values) viewing = values.viewing; if ('now' in values) now = values.now; } };
}

test('first contact only records a baseline: current pending items and old history never pop', async () => {
  const h = harness();
  h.queue(json(200, page({ reset: true, cursor: c(42), retained_from: c(1), pending: [action('q:Q1')] })));
  await h.sync.poll();
  assert.equal(h.calls[0].url, '/api/notifications', 'first request omits the cursor');
  assert.equal(h.sync.record.cursor, c(42));
  assert.deepEqual(h.shown, [], 'baseline is silent');
  assert.equal(h.sync.view().pendingCount, 1);
  assert.equal(h.sync.view().unread, 1, 'baseline pending still counts as unread in the app');
  // The same pending item in the next page is not "new" either.
  h.queue(json(200, page({ cursor: c(42), retained_from: c(1), pending: [action('q:Q1')] })));
  await h.sync.poll();
  assert.equal(h.calls[1].url, `/api/notifications?cursor=${encodeURIComponent(c(42))}`);
  assert.deepEqual(h.shown, []);
});

test('new results deliver once per (server,id) by category; completions are off by default', async () => {
  const h = harness();
  h.queue(json(200, page({ reset: true, cursor: c(1) })));
  await h.sync.poll();
  h.queue(json(200, page({ cursor: c(4), items: [result(2, 'failed'), result(3, 'completed'), result(4, 'interrupted')], pending: [action('p:P1', { kind: 'permission_pending' })] })));
  await h.sync.poll();
  assert.deepEqual(h.shown.map(n => [n.id, n.status]), [[c(2), 'failed'], [c(4), 'interrupted'], ['p:P1', 'permission_pending']]);
  for (const n of h.shown) assert.deepEqual(Object.keys(n).sort(), ['conversation_id', 'employee_id', 'id', 'project_id', 'server_id', 'status'], 'only structured references cross the bridge');
  h.queue(json(200, page({ cursor: c(4), items: [], pending: [action('p:P1', { kind: 'permission_pending' })] })));
  await h.sync.poll();
  assert.equal(h.shown.length, 3, 'nothing is replayed');
  const on = harness({ prefs: { task_completed: true } });
  on.queue(json(200, page({ reset: true, cursor: c(1) })), json(200, page({ cursor: c(2), items: [result(2, 'completed')] })));
  await on.sync.poll(); await on.sync.poll();
  assert.deepEqual(on.shown.map(n => n.status), ['completed']);
  const off = harness({ prefs: { system_enabled: false } });
  off.queue(json(200, page({ reset: true, cursor: c(1) })), json(200, page({ cursor: c(2), items: [result(2)] })));
  await off.sync.poll(); await off.sync.poll();
  assert.deepEqual(off.shown, []);
  assert.equal(off.sync.view().unread, 1, 'disabling system notifications keeps the inbox entry');
  // Observed while switched off: the next page does not replay it.
  off.queue(json(200, page({ cursor: c(2), items: [result(2)] })));
  await off.sync.poll();
  assert.ok(off.sync.record.delivered.includes(c(2)));
  const web = harness({ bridge: false });
  web.queue(json(200, page({ reset: true, cursor: c(1) })), json(200, page({ cursor: c(2), items: [result(2)] })));
  await web.sync.poll(); await web.sync.poll();
  assert.equal(web.sync.view().unread, 1, 'plain web keeps the inbox without system notifications');
});

test('a session viewed on any device, or focused locally, is not notified; other sessions are', async () => {
  const h = harness();
  h.queue(json(200, page({ reset: true, cursor: c(1) })));
  await h.sync.poll();
  h.queue(json(200, page({ cursor: c(3), items: [result(2), result(3)], presence: { desktop_active: true, viewing: [{ project_id: 'p', conversation_id: 'c2', employee_id: '' }] } })));
  await h.sync.poll();
  assert.deepEqual(h.shown.map(n => n.id), [c(3)], 'remote viewer suppresses only its own session');
  h.set({ viewing: { project_id: 'p', conversation_id: 'c4', employee_id: '' }, foreground: true });
  h.queue(json(200, page({ cursor: c(5), items: [result(4), result(5)] })));
  await h.sync.poll();
  assert.deepEqual(h.shown.map(n => n.id), [c(3), c(5)], 'focused local view suppresses its session');
  h.set({ foreground: false });
  h.queue(json(200, page({ cursor: c(6), items: [result(6, 'failed', { conversation_id: 'c4' })] })));
  await h.sync.poll();
  assert.deepEqual(h.shown.map(n => n.id), [c(3), c(5), c(6)], 'a blurred window no longer suppresses');
  assert.equal(h.sync.view().unread, 5, 'suppressed entries remain unread');
  assert.equal(S.matchesView({ project_id: 'p', conversation_id: '', employee_id: '' }, { project_id: 'p', conversation_id: '', employee_id: '' }), false, 'two empty sessions never match');
  assert.equal(S.matchesView({ project_id: 'p', conversation_id: '', employee_id: 'bot_a' }, { project_id: 'p', conversation_id: '', employee_id: 'bot_a' }), true, 'legacy direct chat falls back to the employee');
  assert.equal(S.matchesView({ project_id: 'p', conversation_id: 'x', employee_id: '' }, { project_id: 'q', conversation_id: 'x', employee_id: '' }), false);
});

test('epoch reset and gap catch-up are silent; reset clears old-generation entries', async () => {
  const h = harness();
  h.queue(json(200, page({ reset: true, cursor: c(1) })), json(200, page({ cursor: c(2), items: [result(2)] })));
  await h.sync.poll(); await h.sync.poll();
  assert.equal(h.shown.length, 1);
  h.queue(json(200, page({ reset: true, cursor: c(9, E2), retained_from: c(1, E2), pending: [action('q:NEW')] })));
  await h.sync.poll();
  assert.equal(h.shown.length, 1, 'reset batch never pops');
  assert.equal(h.sync.view().results.length, 0, 'old epoch entries are dropped');
  h.queue(json(200, page({ gap: true, cursor: c(1500, E2), retained_from: c(500, E2), items: [result(500, 'failed', { id: c(500, E2) }), result(1500, 'failed', { id: c(1500, E2) })], pending: [action('q:NEW')] })));
  await h.sync.poll();
  assert.equal(h.shown.length, 1, 'gap catch-up never pops individually');
  assert.equal(h.sync.status, 'gap'); assert.equal(h.sync.record.gap, true);
  await h.sync.clearGap(); assert.equal(h.sync.record.gap, false);
});

test('multi-page gap catch-up stays silent after the first page reports gap, also across rounds', async () => {
  // The backend sets gap only on the first page; later pages (cursor inside the
  // retained window) come back gap=false while more=true.
  const h = harness();
  h.queue(json(200, page({ reset: true, cursor: c(10) })));
  await h.sync.poll();
  assert.equal(h.sync.catchUp, false, 'a running desktop is not in catch-up');
  h.queue(
    json(200, page({ gap: true, more: true, cursor: c(1050), retained_from: c(1001), items: [result(1001), result(1050)] })),
    json(200, page({ gap: false, more: true, cursor: c(1100), retained_from: c(1001), items: [result(1051), result(1100, 'interrupted')], pending: [action('q:OLD')] })),
    json(200, page({ gap: false, more: false, cursor: c(1150), retained_from: c(1001), items: [result(1150)], pending: [action('q:OLD')] })));
  await h.sync.poll();
  assert.equal(h.calls.length, 4, 'all catch-up pages were read in one round');
  assert.deepEqual(h.shown, [], 'no page of a gap catch-up pops a system notification');
  assert.equal(h.sync.view().unread, 6, 'caught-up entries stay unread in the inbox');
  assert.equal(h.sync.catchUp, false, 'catch-up ends with the last page');
  h.queue(json(200, page({ cursor: c(1151), retained_from: c(1001), items: [result(1151)], pending: [action('q:OLD')] })));
  await h.sync.poll();
  assert.deepEqual(h.shown.map(n => n.id), [c(1151)], 'entries after the backlog notify again; the old L1 is not replayed');

  // The backlog continues after a failed request (the next scheduled round).
  const r = harness();
  r.queue(json(200, page({ reset: true, cursor: c(10) })));
  await r.sync.poll();
  r.queue(json(200, page({ gap: true, more: true, cursor: c(1050), retained_from: c(1001), items: [result(1050)] })), json(503, { error: 'busy' }));
  await r.sync.poll();
  assert.equal(r.sync.catchUp, true, 'an interrupted catch-up stays quiet');
  r.queue(json(200, page({ gap: false, more: false, cursor: c(1100), retained_from: c(1001), items: [result(1100)] })));
  await r.sync.poll();
  assert.deepEqual(r.shown, [], 'the remaining backlog in a later round is still silent');
  assert.equal(r.sync.view().unread, 2);
  assert.equal(r.sync.catchUp, false);
});

test('retention trims to the server window and at most 1000 entries; more=true pages continue in one round', async () => {
  const h = harness();
  h.queue(json(200, page({ reset: true, cursor: c(0) })));
  await h.sync.poll();
  const many = Array.from({ length: 50 }, (_, i) => result(i + 1));
  h.queue(json(200, page({ cursor: c(50), more: true, items: many })), json(200, page({ cursor: c(60), retained_from: c(11), items: Array.from({ length: 10 }, (_, i) => result(51 + i)) })));
  await h.sync.poll();
  assert.equal(h.calls.length, 3, 'more=true fetched the next page immediately');
  assert.equal(h.calls[2].url, `/api/notifications?cursor=${encodeURIComponent(c(50))}`);
  assert.equal(h.sync.record.items.length, 50, 'entries below retained_from are dropped');
  assert.equal(h.sync.record.items[0].id, c(11));
  assert.equal(h.sync.view().results[0].id, c(60), 'newest first');
  assert.equal(S.applyPage(null, S.validPage(page({ cursor: c(1200), items: Array.from({ length: 1200 }, (_, i) => result(i + 1)) }))).record.items.length, 1000);
});

test('read elsewhere or resolved L1 closes the system notification; 503 keeps the cards', async () => {
  const h = harness();
  h.queue(json(200, page({ reset: true, cursor: c(1) })), json(200, page({ cursor: c(2), items: [result(2)], pending: [action('q:A'), action('c:B', { kind: 'credential_pending' })] })));
  await h.sync.poll(); await h.sync.poll();
  assert.equal(h.shown.length, 3);
  h.queue(json(503, { error: 'notifications temporarily unavailable; retry later' }));
  await h.sync.poll();
  assert.equal(h.sync.status, 'offline');
  assert.equal(h.sync.view().pendingCount, 2, '503 is not an empty snapshot');
  assert.deepEqual(h.closed, []);
  h.queue(json(200, page({ cursor: c(2), read_ids: [c(2)], pending: [action('q:A', { read: true })] })));
  await h.sync.poll();
  assert.deepEqual(h.closed.map(ref => ref.id).sort(), [c(2), 'c:B', 'q:A'].sort());
  const v = h.sync.view();
  assert.equal(v.pendingCount, 1, 'read L1 stays pending'); assert.equal(v.unread, 0);
});

test('malformed pages and auth failures never advance the cursor or replace pending', async () => {
  const h = harness();
  h.queue(json(200, page({ reset: true, cursor: c(3), pending: [action('q:A')] })));
  await h.sync.poll();
  for (const bad of [page({ cursor: c(5), pending: [action('q:A', { kind: 'unknown' })] }), page({ cursor: c(5), items: [result(4, 'cancelled')] }), page({ cursor: '5' }), page({ version: 2 }), page({ cursor: c(5), items: [result(4, 'failed', { project_id: '/etc/passwd' })] })]) {
    h.queue(json(200, bad));
    await h.sync.poll();
    assert.equal(h.sync.record.cursor, c(3)); assert.equal(h.sync.status, 'offline'); assert.equal(h.sync.view().pendingCount, 1);
  }
  h.queue(json(401, { error: 'login required' }));
  await h.sync.poll();
  assert.equal(h.sync.status, 'auth'); assert.equal(h.sync.record.cursor, c(3));
});

test('receipts: single read/ignore, mark-all uses the shown cursor and listed L1 only; 409 is not retried', async () => {
  const h = harness();
  h.queue(json(200, page({ reset: true, cursor: c(1) })), json(200, page({ cursor: c(3), items: [result(2), result(3)], pending: [action('q:A'), action('q:B', { read: true })] })));
  await h.sync.poll(); await h.sync.poll();
  h.queue(json(200, { ok: true }));
  assert.equal((await h.sync.markRead(c(2))).ok, true);
  assert.deepEqual(JSON.parse(JSON.stringify(h.calls.at(-1).init.body)), { server_id: SERVER, id: c(2), state: 'read' });
  assert.equal(h.sync.view().results.find(r => r.id === c(2)).unread, false);
  assert.equal((await h.sync.ignore('q:A')).ok, false, 'L1 cannot be ignored');
  h.queue(json(200, { ok: true }));
  await h.sync.ignore(c(3));
  assert.equal(h.sync.view().results.length, 1, 'ignored entry is hidden');
  h.queue(json(200, { ok: true }));
  await h.sync.markAllRead();
  assert.deepEqual(JSON.parse(JSON.stringify(h.calls.at(-1).init.body)), { server_id: SERVER, through_cursor: c(3), action_ids: ['q:A'], state: 'read' });
  assert.equal(h.sync.view().unread, 0);
  // Concurrent newer entry stays unread after a later mark-all of an older view.
  h.queue(json(200, page({ cursor: c(4), items: [result(4)], read_ids: [c(2)], ignored_ids: [c(3)], pending: [action('q:A', { read: true }), action('q:B', { read: true }), action('q:C')] })));
  await h.sync.poll();
  assert.equal(h.sync.view().unread, 2, 'E:4 and q:C are new and unread');
  const before = h.calls.length;
  h.queue(json(409, { error: 'changed' }), json(200, page({ cursor: c(4), items: [], read_ids: [c(2)], ignored_ids: [c(3)], pending: [action('q:A', { read: true }), action('q:B', { read: true }), action('q:C')] })));
  const conflict = await h.sync.markAllRead();
  assert.deepEqual([conflict.ok, conflict.status], [false, 409]);
  await h.sync.polling;
  assert.equal(h.calls.filter((call, i) => i >= before && call.url === '/api/notifications/receipt').length, 1, 'stale mark-all is not retried with a newer cursor');
  assert.equal(h.sync.view().unread, 2);
});

test('relaunch: the catch-up round after start is silent, later rounds deliver', async () => {
  const store = new S.MemoryStore();
  const first = harness({ store });
  first.queue(json(200, page({ reset: true, cursor: c(1) })));
  await first.sync.poll();
  const relaunched = harness({ store });
  relaunched.queue(json(200, page({ cursor: c(3), items: [result(2), result(3)] })));
  await relaunched.sync.start();
  assert.deepEqual(relaunched.shown, [], 'results finished while the app was closed do not pop');
  assert.equal(relaunched.sync.view().unread, 2, 'they are unread in the inbox');
  relaunched.queue(json(200, page({ cursor: c(4), items: [result(4)] })));
  await relaunched.sync.poll();
  assert.deepEqual(relaunched.shown.map(n => n.id), [c(4)]);
});

test('observers hear every round once, and only a fully read state counts as complete', async () => {
  const h = harness(), heard = [];
  h.sync.observe(() => { throw new Error('observer'); });
  const leave = h.sync.observe(complete => heard.push([complete, h.sync.polling]));
  h.queue(json(200, page({ reset: true, cursor: c(1), more: true })), json(200, page({ cursor: c(2) })));
  const [first, shared] = [h.sync.poll(), h.sync.poll()];
  assert.equal(first, shared); assert.equal(await first, true);
  h.queue(json(503, {})); assert.equal(await h.sync.poll(), false);
  h.queue(json(200, page({ cursor: c(3), more: true })), json(401, {})); assert.equal(await h.sync.poll(), false, 'a round cut off after its first page is incomplete');
  assert.deepEqual(heard, [[true, null], [false, null], [false, null]]);
  leave(); h.queue(json(200, page({ cursor: c(3) }))); await h.sync.poll(); assert.equal(heard.length, 3);
});

test('two tabs share one cache: a late response cannot move the cursor backwards', async () => {
  const store = new S.MemoryStore();
  const a = harness({ store }), b = harness({ store });
  a.queue(json(200, page({ reset: true, cursor: c(5) })));
  await a.sync.poll();
  await b.sync.start().catch(() => {}); // b loads the shared record but has no response queued
  b.sync.status = 'ok';
  assert.equal(b.sync.record.cursor, c(5));
  a.queue(json(200, page({ cursor: c(7), items: [result(6), result(7)] })));
  await a.sync.poll();
  // b's response for the old cursor arrives after a advanced the shared record.
  b.queue(json(200, page({ cursor: c(6), items: [result(6)] })), json(200, page({ cursor: c(7) })));
  await b.sync.poll();
  assert.equal((await store.get(`server:${SERVER}`)).cursor, c(7));
  assert.equal(b.sync.record.cursor, c(7));
  assert.deepEqual(b.shown, [], 'the losing tab delivers nothing');
  assert.equal(a.shown.length, 2);
});

test('a new address leading to a cached database resumes it instead of re-baselining', async () => {
  const store = new S.MemoryStore();
  const first = harness({ store, origin: 'http://127.0.0.1:8099' });
  first.queue(json(200, page({ reset: true, cursor: c(5) })), json(200, page({ cursor: c(6), items: [result(6)] })));
  await first.sync.poll(); await first.sync.poll();
  const second = harness({ store, origin: 'https://192.168.1.2:8443' });
  second.queue(json(200, page({ reset: true, cursor: c(6) })), json(200, page({ cursor: c(6) })));
  await second.sync.start();
  assert.equal(second.calls[1].url, `/api/notifications?cursor=${encodeURIComponent(c(6))}`);
  assert.equal(second.sync.view().results.length, 1, 'cached unread entries survive');
  assert.equal(second.sync.view().unread, 1);
  const other = harness({ store, origin: 'http://127.0.0.1:8099' });
  other.queue(json(200, page({ server_id: OTHER, cursor: c(6) })));
  await other.sync.start();
  assert.equal(other.calls[0].url, `/api/notifications?cursor=${encodeURIComponent(c(6))}`);
  assert.equal(other.sync.record.server_id, OTHER);
  assert.equal(other.sync.view().results.length, 0, 'another database never inherits entries');
});

test('presence: immediate on change, renewed every 10 s while in front, withdrawn once on leaving', async () => {
  const h = harness();
  h.queue(json(200, page({ reset: true, cursor: c(1) })));
  await h.sync.poll();
  h.set({ viewing: { project_id: 'p', conversation_id: 'c1', employee_id: 'bot_x' }, now: 2000000 });
  h.sync.input();
  h.queue(json(200, { ok: true, ttl_seconds: 30 }));
  await h.sync.presenceTick();
  const body = JSON.parse(JSON.stringify(h.calls.at(-1).init.body));
  assert.deepEqual(body, { server_id: SERVER, client_id: '1'.repeat(32), foreground: true, recent_input: true, project_id: 'p', conversation_id: 'c1', employee_id: '' });
  assert.equal(h.sync.presenceTick(), null, 'unchanged within 10 s');
  h.set({ now: 2000000 + 10000 });
  h.queue(json(200, { ok: true }));
  await h.sync.presenceTick();
  h.set({ now: 2000000 + 130000 });
  h.queue(json(200, { ok: true }));
  await h.sync.presenceTick();
  assert.equal(JSON.parse(JSON.stringify(h.calls.at(-1).init.body)).recent_input, false, 'no input for 120 s');
  h.set({ foreground: false });
  h.queue(json(200, { ok: true }));
  await h.sync.presenceTick();
  assert.deepEqual(JSON.parse(JSON.stringify(h.calls.at(-1).init.body)), { server_id: SERVER, client_id: '1'.repeat(32), foreground: false, recent_input: false, project_id: '', conversation_id: '', employee_id: '' });
  assert.equal(h.sync.presenceTick(), null, 'withdrawn only once');
  h.set({ foreground: true, viewing: { project_id: 'p', conversation_id: '/Users/me/secret', employee_id: '' } });
  h.queue(json(200, { ok: true }));
  await h.sync.presenceTick();
  assert.equal(JSON.parse(JSON.stringify(h.calls.at(-1).init.body)).conversation_id, '', 'non-reference values are never sent');
  assert.equal(h.pending(), 0);
});

test('local notification preferences default to the agreed switches', () => {
  assert.deepEqual({ ...S.DEFAULT_PREFS }, { system_enabled: true, action_required: true, task_problem: true, task_completed: false, transfer_result: true });
  const storage = new Map();
  const s = { getItem: k => storage.get(k) ?? null, setItem: (k, v) => storage.set(k, v) };
  assert.deepEqual({ ...S.readPrefs(s) }, { ...S.DEFAULT_PREFS });
  S.writePrefs(s, { task_completed: true, bogus: 1, system_enabled: 'yes' });
  assert.deepEqual({ ...S.readPrefs(s) }, { ...S.DEFAULT_PREFS, task_completed: true });
  assert.equal(S.category({ kind: 'loop_waiting' }), 'action_required');
  assert.equal(S.category({ status: 'interrupted' }), 'task_problem');
  assert.equal(S.category({ status: 'completed' }), 'task_completed');
});

// ---- Electron main process ----
const N = require('../desktop/notifications.cjs');
const notice = (over = {}) => ({ server_id: SERVER, id: c(42), status: 'failed', project_id: 'proj_1', conversation_id: 'conv_1', employee_id: '', ...over });

test('desktop accepts only status enums and opaque references; all visible text is built in main', () => {
  assert.ok(N.validNotice(notice()));
  assert.ok(N.validNotice(notice({ id: 'q:question_1', status: 'question_pending' })));
  assert.ok(N.validNotice(notice({ id: 'l:loop_1:task_9', status: 'loop_waiting' })));
  assert.ok(N.validNotice(notice({ id: 'c:prompt', status: 'credential_pending', project_id: '', conversation_id: '' })));
  for (const extra of ['title', 'body', 'url', 'path', 'icon', 'actions']) assert.equal(N.validNotice({ ...notice(), [extra]: 'x' }), null, extra);
  for (const bad of [notice({ status: 'cancelled' }), notice({ status: 'question_pending' }), notice({ id: 'p:x', status: 'question_pending' }), notice({ id: c(0) }), notice({ server_id: 'X' }),
    notice({ conversation_id: '/Users/me/file.txt' }), notice({ project_id: '', conversation_id: 'c' }), { ...notice(), employee_id: undefined }, null, []]) assert.equal(N.validNotice(bad), null, JSON.stringify(bad));
  const secret = notice({ project_id: 'proj_secret_name', conversation_id: 'conv_rm_rf' });
  for (const english of [false, true]) {
    const text = N.noticeText(secret, english), all = `${text.title}\n${text.body}`;
    assert.doesNotMatch(all, /secret|rm_rf|proj_|conv_/);
    assert.match(text.body, english ? /^Project #[0-9a-f]{4} · Conversation #[0-9a-f]{4}$/ : /^项目 #[0-9a-f]{4} · 会话 #[0-9a-f]{4}$/);
  }
  assert.equal(N.noticeText(notice(), false).title, '失败');
  assert.equal(N.noticeText(notice({ status: 'interrupted' }), false).title, '已中断');
  assert.equal(N.noticeText(notice({ id: 'p:r', status: 'permission_pending' }), false).title, '需要你授权');
  assert.equal(N.noticeText(notice({ id: 'c:r', status: 'credential_pending', project_id: '', conversation_id: '' }), false).body, '', 'no owner: location omitted');
  assert.match(N.noticeText(notice({ conversation_id: '', employee_id: 'bot_a' }), false).body, /^项目 #[0-9a-f]{4} · 单聊 #[0-9a-f]{4}$/);
  // The web has no notification list. Keep the OS vocabulary and sync enums aligned.
  assert.deepEqual(N.WORDS, {
    permission_pending: ['需要你授权','Needs your approval'], question_pending: ['需要你回答','Needs your answer'],
    credential_pending: ['需要凭据','Credentials needed'], loop_waiting: ['Loop 等待处理','Loop needs attention'],
    completed: ['已完成','Completed'], failed: ['失败','Failed'], interrupted: ['已中断','Interrupted']
  });
  assert.deepEqual(Object.keys(N.WORDS).sort(), [...S.ACTION_KINDS,'completed','failed','interrupted'].sort());
});

function desktopFixture({ origin = 'http://127.0.0.1:8099/', supported = true, showError = null } = {}) {
  const notes = [], sent = [], events = {}, failures = [];
  class Notification {
    static isSupported() { return supported; }
    constructor(options) { this.options = options; this.handlers = {}; this.closed = false; notes.push(this); }
    on(event, fn) { this.handlers[event] = fn; } close() { this.closed = true; this.handlers.close?.(); }
    show() { if (showError) throw new Error(showError); this.shown = true; }
  }
  const state = { visible: true, focused: true, minimized: false };
  const win = { isDestroyed: () => false, isVisible: () => state.visible, isFocused: () => state.focused, isMinimized: () => state.minimized,
    restore() { state.minimized = false; sent.push(['restore']); }, show() { state.visible = true; }, focus() { state.focused = true; },
    on: (event, fn) => { events[event] = fn; },
    webContents: { getURL: () => origin, on: (event, fn) => { events[`wc:${event}`] = fn; }, mainFrame: { send: (...args) => sent.push(args) } } };
  let saved = null;
  const d = new N.DesktopNotifications({ Notification, window: () => win, baseURL: 'http://127.0.0.1:8099', language: () => 'zh', downloads: () => saved !== false, saveDownloads: v => { saved = v; }, now: () => 5000000, onFailed: error => failures.push(error) });
  d.attach(win, { on: (event, fn) => { events[`pm:${event}`] = fn; } });
  return { d, notes, sent, events, state, failures, saved: () => saved };
}

test('a native toast that fails (Windows "failed") is reported once and the session falls back to in-app results', () => {
  const f = desktopFixture();
  assert.deepEqual(f.d.show(notice()), { submitted: true });
  assert.equal(typeof f.notes[0].handlers.failed, 'function', 'every toast listens for failed');
  f.notes[0].handlers.failed({}, 'Toast notification failed: no AppUserModelID');
  assert.deepEqual(f.failures, ['Toast notification failed: no AppUserModelID']);
  assert.deepEqual(f.d.close({ server_id: SERVER, id: c(42) }), { ok: true });
  assert.equal(f.notes[0].closed, false, 'the failed handle was already dropped');
  assert.deepEqual(f.d.state(), { foreground: true, recent_input: false, supported: false });
  assert.deepEqual(f.sent.filter(entry => entry[0] === 'botsteam:notification-window-changed').at(-1), ['botsteam:notification-window-changed', { foreground: true, recent_input: false, supported: false }], 'the renderer learns the system channel is unavailable');
  assert.deepEqual(f.d.show(notice({ id: c(43) })), { submitted: false }, 'later notices stay in the inbox only');
  assert.equal(f.notes.length, 1);
  f.notes[0].handlers.failed({}, 'again');
  assert.equal(f.failures.length, 1, 'reported once per session');
  // A background download whose toast fails after showing gets the in-app result instead.
  const g = desktopFixture(), fallbacks = [];
  g.state.focused = false;
  assert.equal(g.d.downloadDone({ state: 'completed', savePath: '/tmp/a', manager: 'Explorer', shell: {}, fallback: () => fallbacks.push('in-app') }), 'system');
  assert.deepEqual(fallbacks, []);
  g.notes[0].handlers.failed({}, 'blocked');
  assert.deepEqual(fallbacks, ['in-app']);
  assert.equal(g.d.downloadDone({ state: 'interrupted', manager: 'Explorer', shell: {}, fallback: () => fallbacks.push('again') }), 'in-app', 'no further toasts this session');
  assert.equal(g.notes.length, 1); assert.deepEqual(fallbacks, ['in-app'], 'the caller shows the returned in-app result itself');
  // show() throwing is the same failure, reported synchronously without a fallback callback.
  const h = desktopFixture({ showError: 'toast blocked' }), late = [];
  h.state.focused = false;
  assert.equal(h.d.downloadDone({ state: 'completed', manager: 'Explorer', shell: {}, fallback: () => late.push(1) }), 'in-app');
  assert.deepEqual(late, []); assert.deepEqual(h.failures, ['toast blocked']);
  const i = desktopFixture({ showError: 'toast blocked' });
  assert.deepEqual(i.d.show(notice()), { submitted: false });
  assert.deepEqual(i.d.show(notice()), { submitted: false }, 'still deduplicated');
});

test('desktop shows each (server,id) once, closes by reference and focuses the window on click', () => {
  const f = desktopFixture();
  assert.deepEqual(f.d.show(notice()), { submitted: true });
  assert.deepEqual(f.d.show(notice()), { submitted: false }, 'deduplicated');
  assert.deepEqual(f.d.show(notice({ server_id: OTHER })), { submitted: true }, 'another database is distinct');
  assert.equal(f.notes[0].options.title, '失败'); assert.equal(f.notes[0].options.silent, false);
  assert.throws(() => f.d.show({ ...notice(), body: 'reply text' }), /Invalid notification/);
  f.state.minimized = true; f.state.focused = false;
  f.notes[0].handlers.click();
  assert.deepEqual(f.sent, [['restore'], ['botsteam:notification-open', { server_id: SERVER, id: c(42) }]]);
  assert.deepEqual(f.d.close({ server_id: SERVER, id: c(42) }), { ok: true });
  assert.equal(f.notes[0].closed, true);
  assert.deepEqual(f.d.close({ server_id: SERVER, id: 'q:missing' }), { ok: true }, 'missing handle still succeeds');
  assert.throws(() => f.d.close({ server_id: SERVER, id: c(1), extra: 1 }), /Invalid notification/);
  const foreign = desktopFixture({ origin: 'https://example.com/' });
  foreign.d.show(notice()); foreign.notes[0].handlers.click();
  assert.equal(foreign.sent.filter(entry => entry[0] === 'botsteam:notification-open').length, 0, 'never sent to a foreign page');
  const unsupported = desktopFixture({ supported: false });
  assert.deepEqual(unsupported.d.show(notice()), { submitted: false }); assert.equal(unsupported.notes.length, 0);
});

test('desktop window state: focus, minimize, lock screen and recent input', () => {
  const f = desktopFixture();
  assert.deepEqual(f.d.state(), { foreground: true, recent_input: false, supported: true });
  f.events['wc:before-input-event']();
  assert.deepEqual(f.d.state(), { foreground: true, recent_input: true, supported: true });
  f.events['pm:lock-screen']();
  assert.equal(f.d.state().foreground, false, 'locked screen is not foreground');
  f.events['pm:unlock-screen'](); f.state.minimized = true;
  assert.equal(f.d.state().foreground, false);
  f.events.minimize();
  assert.ok(f.sent.some(entry => entry[0] === 'botsteam:notification-window-changed'), 'state changes are pushed');
  assert.deepEqual(f.d.setDownloads({ enabled: false }), { ok: true }); assert.equal(f.saved(), false);
  assert.throws(() => f.d.setDownloads({ enabled: 'no' })); assert.throws(() => f.d.setDownloads({ enabled: true, path: '/' }));
});

test('download results: foreground stays in-app, background notifies without file names, cancelled is silent', () => {
  assert.equal(N.downloadOutcome({ state: 'completed', foreground: true, enabled: true, supported: true }), 'in-app');
  assert.equal(N.downloadOutcome({ state: 'interrupted', foreground: false, enabled: true, supported: true }), 'system');
  assert.equal(N.downloadOutcome({ state: 'completed', foreground: false, enabled: false, supported: true }), 'in-app');
  assert.equal(N.downloadOutcome({ state: 'completed', foreground: false, enabled: true, supported: false }), 'in-app');
  assert.equal(N.downloadOutcome({ state: 'cancelled', foreground: false, enabled: true, supported: true }), 'none');
  const f = desktopFixture(), opened = [];
  assert.equal(f.d.downloadDone({ state: 'completed', savePath: '/Users/me/secret/app.apk', manager: 'Finder', shell: {} }), 'in-app');
  assert.equal(f.notes.length, 0);
  f.state.focused = false;
  assert.equal(f.d.downloadDone({ state: 'completed', savePath: '/Users/me/secret/app.apk', manager: 'Finder', shell: { showItemInFolder: p => opened.push(p) } }), 'system');
  assert.deepEqual(f.notes[0].options, { title: '下载完成', body: '点击在 Finder 中显示' });
  f.notes[0].handlers.click(); assert.deepEqual(opened, ['/Users/me/secret/app.apk'], 'only main uses the real save path');
  f.d.downloadDone({ state: 'interrupted', savePath: '/Users/me/secret/app.apk', manager: 'Finder', shell: {} });
  assert.equal(f.notes[1].options.title, '下载失败'); assert.doesNotMatch(JSON.stringify(f.notes[1].options), /app\.apk|secret/);
  assert.equal(f.d.downloadDone({ state: 'cancelled', manager: 'Finder', shell: {} }), 'none'); assert.equal(f.notes.length, 2);
  f.d.setDownloads({ enabled: false });
  assert.equal(f.d.downloadDone({ state: 'completed', manager: 'Finder', shell: {} }), 'in-app'); assert.equal(f.notes.length, 2);
});

test('Electron wiring: narrow IPC behind the trusted-sender check; web Notification stays denied', () => {
  const main = read('desktop/main.cjs'), preload = read('desktop/preload.cjs');
  const aumid = main.indexOf("if (process.platform === 'win32') app.setAppUserModelId('com.chi.botsteam');");
  assert.ok(aumid > 0 && aumid < main.indexOf('app.requestSingleInstanceLock()') && aumid < main.indexOf('app.whenReady()'), 'Windows toasts get an AppUserModelID before any window or notification');
  assert.match(main, /onFailed: error =>/);
  assert.match(main, /fallback: \(\) => \{ if \(!tracked\) report\(\); \}/);
  for (const channel of ['notification-show', 'notification-close', 'notification-window', 'notification-download-setting']) {
    assert.ok(main.includes(`ipc('botsteam:${channel}'`), `${channel} uses ipc(), which re-checks trustedAppSender`);
    assert.ok(preload.includes(`'botsteam:${channel}'`), channel);
  }
  assert.match(main, /function ipc\(channel, handler\) \{\s*ipcMain\.handle\(channel, \(event, value\) => \{\s*if \(!trustedAppSender\(event, win, baseURL\)\)/);
  assert.match(main, /installUIPermissions\(win, baseURL\)/);
  assert.doesNotMatch(read('desktop/ui-permissions.cjs'), /notifications/);
  // Preload exposes exactly four functions and no generic invoke.
  const exposed = {}, listeners = {};
  const electron = { contextBridge: { exposeInMainWorld: (k, v) => { exposed[k] = v; }, executeInMainWorld: ({ func, args }) => vm.runInNewContext(`(${func})(...args)`, { args, window: { dispatchEvent: e => listeners[e.type] = e.detail }, CustomEvent: class { constructor(type, init) { this.type = type; this.detail = init.detail; } } }) },
    ipcRenderer: { invoke: (...args) => args, on: (channel, fn) => { listeners[channel] = fn; }, sendSync() {} } };
  vm.runInNewContext(preload, { require: () => electron, process: { isMainFrame: true, platform: 'darwin' }, window: { addEventListener() {} }, document: { documentElement: { dataset: {} } } });
  assert.deepEqual(Object.keys(exposed.botsteamNotifications).sort(), ['close', 'setDownloadSetting', 'show', 'windowState']);
  assert.ok(Object.isFrozen(exposed.botsteamNotifications));
  assert.deepEqual(exposed.botsteamNotifications.show({ a: 1 }), ['botsteam:notification-show', { a: 1 }]);
  listeners['botsteam:notification-open']({}, { server_id: SERVER, id: c(1), title: 'x' });
  assert.deepEqual(JSON.parse(JSON.stringify(listeners['botsteam-notification-open'])), { server_id: SERVER, id: c(1) });
  listeners['botsteam:notification-window-changed']({}, { foreground: 'yes', recent_input: true, supported: true });
  assert.deepEqual(JSON.parse(JSON.stringify(listeners['botsteam-notification-window'])), { foreground: false, recent_input: true, supported: true });
  // Desktop packaging ships the module.
  assert.match(read('desktop/package.cjs'), /'notifications\.cjs'/);
});

test('web wiring: chat dots replace the inbox, settings and scripts load before app.js; plain web never asks for permission', () => {
  const html = read('web/index.html'), app = read('web/app.js'), settings = read('web/settings.js');
  for (const id of ['btn-sidebar-inbox', 'inbox-badge', 'notifications-modal', 'notifications-body', 'btn-notifications-read-all']) assert.ok(!html.includes(`id="${id}"`), id);
  assert.doesNotMatch(read('web/quick-jump.js'), /btn-sidebar-inbox/);
  for (const file of ['web/conversations.js','web/sidebar-recent.js','web/project-rail.js']) assert.match(read(file),/hasUnread/);
  assert.match(app,/BotsTeamProjectRail\.bots\(/); // the Bot list, dots included, is drawn by project-rail.js
  assert.match(app,/BotsTeamNotifications\?\.viewed/);
  for (const id of ['tab-btn-notifications', 'pane-notifications', 'notification-settings']) assert.ok(html.includes(`id="${id}"`), id);
  const at = name => html.indexOf(`src="${name}"`);
  assert.ok(at('notification-sync.js') > 0 && at('notification-sync.js') < at('notifications.js') && at('notifications.js') < at('app.js'));
  assert.ok(html.includes('href="notifications.css"'));
  assert.match(settings, /"remote-access","notifications","appearance"/);
  assert.match(app, /window\.BotsTeamNotifications\?\.init\(\{api:apiFetch/);
  for (const file of ['web/notifications.js', 'web/notification-sync.js']) assert.doesNotMatch(read(file), /Notification\.requestPermission|new Notification\(/, file);
});

test('handling an L1 here refreshes the inbox at once (approval, answer, credential)', () => {
  const refresh = 'window.BotsTeamNotifications?.sync()?.poll();';
  // From the accepted write up to its catch: the success path only.
  const success = (file, anchor) => {
    const source = read(file), at = source.indexOf(anchor); assert.ok(at > 0, `${file}: ${anchor}`);
    const end = source.indexOf('catch', at); assert.ok(end > at); return source.slice(at, end);
  };
  assert.ok(success('web/approvals.js', '/api/permissions/${encodeURIComponent(id)}/resolve').includes(refresh), 'approval');
  assert.ok(success('web/questions.js', 'data.status!=="answered"').includes(refresh), 'answer');
  assert.ok(success('web/credentials.js', 'this.resolved.add(id);').includes(refresh), 'credential');
  for (const file of ['web/approvals.js', 'web/questions.js', 'web/credentials.js']) assert.equal(read(file).split(refresh).length, 2, `${file}: one refresh call`);
});

test('opening a foreground chat reads only its own results and pending items, with no double receipt', async () => {
  const h = harness(), view = {project_id:'p', conversation_id:'c1'};
  h.queue(json(200,page({reset:true})), json(200,page({cursor:c(4),items:[result(1),result(2),result(3,'completed',view),result(4,'failed',{...view,project_id:'other'})],pending:[action('q:a',view),action('q:b')]})));
  await h.sync.poll(); await h.sync.poll();
  h.set({foreground:false,viewing:view}); await h.sync.readViewed();
  assert.equal(h.calls.length,2); assert.equal(h.sync.view().unread,6);
  h.set({foreground:true});
  let finish;
  h.queue(()=>new Promise(resolve=>{finish=resolve;}));
  const reading = h.sync.readViewed(); await h.sync.readViewed();
  assert.equal(h.calls.length,3);
  assert.deepEqual(JSON.parse(JSON.stringify(h.calls[2].init.body)),{server_id:SERVER,state:'read',result_ids:[c(1),c(3)],action_ids:['q:a']});
  h.set({viewing:{project_id:'p',conversation_id:'c2'}});
  h.queue(json(200,page({cursor:c(5),items:[result(5,'completed',view)],pending:[action('q:a',view),action('q:b')]})));
  await h.sync.poll(); finish(json(200,{})); await reading;
  assert.equal(h.sync.view().unread,4);assert.equal(h.sync.view().pendingCount,2);
  assert.deepEqual(Array.from(h.sync.view().results.filter(row=>row.unread),row=>row.id),[c(5),c(4),c(2)]);
  assert.deepEqual(h.closed.map(x=>x.id),[c(1),c(3),'q:a']);
});

test('DM receipts match project and Bot; failures do not lose unread state',async()=>{
  const h=harness(), view={project_id:'direct_A',conversation_id:'',employee_id:'A'};
  h.queue(json(200,page({reset:true})),json(200,page({cursor:c(3),items:[result(1,'completed',view),result(2,'failed',{...view,employee_id:'B'}),result(3,'failed',{...view,conversation_id:'different'})]})));
  await h.sync.poll();await h.sync.poll();h.set({viewing:view});
  h.queue(json(503,{}));await h.sync.readViewed();assert.equal(h.sync.view().unread,3);
  h.queue(json(200,{}));await h.sync.readViewed();assert.equal(h.sync.view().unread,2);
  assert.deepEqual(h.closed.map(x=>x.id),[c(1)]);
});

test('late poll cannot restore a cleared dot or mark a concurrent result read',async()=>{
  const h=harness(), view={project_id:'p',conversation_id:'c1'};
  h.queue(json(200,page({reset:true})),json(200,page({cursor:c(1),items:[result(1)],pending:[action('q:a',view)]})));
  await h.sync.poll();await h.sync.poll();h.set({viewing:view});
  let complete;
  h.queue(()=>new Promise(done=>{complete=done;}),json(200,{}));
  const late=h.sync.poll();await h.sync.readViewed();
  h.set({viewing:null});
  complete(json(200,page({cursor:c(2),items:[result(2,'completed',view)],pending:[action('q:a',view)]})));
  await late;
  assert.equal(h.sync.view().unread,1);assert.equal(h.sync.view().results[0].unread,true);
  assert.equal(h.sync.view().pending[0].unread,false);
});
