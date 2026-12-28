'use strict';
// Sidebar 「最近」 (P1-3): a status dot and words per chat, the 「只看需要我」
// filter, "status unknown" for the whole column when status cannot be read
// (never a stale value), and clicks that open the chat or its waiting card.
const fs = require('node:fs'), vm = require('node:vm'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');

class El {
  constructor(tag = 'div') { this.tagName = String(tag).toUpperCase(); this.children = []; this.dataset = {}; this.attributes = {}; this.listeners = {}; this._text = ''; this.hidden = false; this.disabled = false; this.className = ''; this.focused = 0; }
  set textContent(v) { this._text = String(v); this.children = []; }
  get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
  appendChild(c) { c.parentNode = this; this.children.push(c); return c; }
  append(...cs) { cs.forEach(c => this.appendChild(c)); }
  replaceChildren(...cs) { this._text = ''; this.children = []; this.append(...cs); }
  contains(n) { return n === this || this.children.some(c => c.contains(n)); }
  setAttribute(k, v) { this.attributes[k] = String(v); } getAttribute(k) { return this.attributes[k] ?? null; }
  addEventListener(k, fn) { (this.listeners[k] ||= []).push(fn); }
  click() { if (this.disabled) return; for (const fn of this.listeners.click || []) fn({ preventDefault() {} }); this.onclick?.(); }
  focus() { this.focused++; doc.activeElement = this; } scrollIntoView() {}
  querySelectorAll(selector) { const cls = selector.replace(/^\./, ''); const out = []; const walk = n => { for (const c of n.children) { if (c.className.split(' ').includes(cls)) out.push(c); walk(c); } }; walk(this); return out; }
}
let doc;
const tick = async (n = 6) => { for (let i = 0; i < n; i++) await new Promise(resolve => setImmediate(resolve)); };
const rowsOf = list => list.querySelectorAll('.sidebar-recent-row');

function fixture({ status, plain, actionable, running, scoped, loopID, lang = 'zh', storage = {}, sidebar = '', brokenStorage = false } = {}) {
  const ids = new Map(); doc = { activeElement: null, createElement: tag => new El(tag), getElementById: id => { if (!ids.has(id)) ids.set(id, new El()); return ids.get(id); } };
  const store = new Map(Object.entries({ botsteam_sidebar_chat_tab: 'recent', ...storage }));
  const calls = [], notices = [], informs = [], opened = [], attended = [], focused = [], timers = [];
  let statusImpl = status, plainImpl = plain, actionableImpl = actionable, scopedImpl = scoped, sidebarProject = sidebar, statusEvents = 0, attendImpl = async () => false, canLeave = true, selectedImpl = () => false, busy = false;
  const ok = body => ({ ok: true, status: 200, json: async () => body }), fail = code => ({ ok: false, status: code, json: async () => ({ error: 'down' }) });
  const api = async url => {
    calls.push(url);
    if (url === '/api/conversations/recent?include_status=1&running=1') return running ? running() : fail(503);
    if (url === '/api/conversations/recent?include_status=1&actionable=1') return actionableImpl ? actionableImpl() : fail(400);
    if (url.startsWith('/api/conversations/recent?include_status=1&sidebar_project_id=')) return scopedImpl ? scopedImpl(decodeURIComponent(url.split('=').pop())) : fail(503);
    if (url === '/api/conversations/recent?include_status=1') return statusImpl ? statusImpl() : fail(503);
    if (url === '/api/conversations/recent') return plainImpl ? plainImpl() : fail(503);
    if (url.startsWith('/api/history/projects/')) return ok({ id: decodeURIComponent(url.split('/').pop()) });
    if (url.startsWith('/api/conversations/')) { const id = decodeURIComponent(url.split('/').pop().split('?')[0]); return ok({ id, loop_id:loopID, project_id: new URL(url, 'http://x').searchParams.get('project_id') }); }
    return fail(404);
  };
  // Timers are manual: the 2s status wait only fires when a test says so.
  const setTimeout = (fn, ms) => { timers.push({ fn, ms, live: true }); return timers.length; }, clearTimeout = id => { if (timers[id - 1]) timers[id - 1].live = false; };
  const localStorage = brokenStorage
    ? { getItem() { throw new Error('SecurityError'); }, setItem() { throw new Error('QuotaExceededError'); } }
    : { getItem: k => store.get(k) ?? null, setItem: (k, v) => store.set(k, String(v)) };
  const ctx = { window: {}, document: doc, localStorage, Date, JSON, Promise, setTimeout, clearTimeout };
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/sidebar-recent.js'), 'utf8'), ctx);
  const toggle = doc.getElementById('btn-sidebar-toggle'); toggle.setAttribute('aria-expanded', 'true');
  let project = { id: 'p0' };
  const rail = new ctx.window.BotsTeamRecentRail({ api, language: () => lang, query: () => '', navigation: () => 0, project: () => project, selected: r => selectedImpl(r), busy: () => busy, canLeave: () => canLeave,
    name: id => ({ fe: '前端' }[id] || ''), notice: (text, error) => notices.push(text), inform: text => informs.push(text), focusComposer: () => focused.push(1), activateProject: (p, v) => { opened.push([p.id, v.type, v.id]); project = p; return true; },
    conversations: () => ({ openHistory: c => { opened.push(c.id); return true; } }), attend: async r => { attended.push(r.notification_id); return attendImpl(r); }, sidebarProject: () => sidebarProject, onStatus: () => statusEvents++ });
  return { rail, list: doc.getElementById('sidebar-recent-list'), bar: doc.getElementById('sidebar-recent-filter'), calls, notices, informs, opened, attended, focused, timers, store,
    setStatus: fn => { statusImpl = fn; }, setPlain: fn => { plainImpl = fn; }, setActionable: fn => { actionableImpl = fn; }, setAttend: fn => { attendImpl = fn; }, setCanLeave: v => { canLeave = v; },
    setSelected: fn => { selectedImpl = fn; }, setBusy: v => { busy = v; }, setScoped: fn => { scopedImpl = fn; }, setSidebar: v => { sidebarProject = v; }, statusEvents: () => statusEvents, ok, fail };
}
const chat = (id, extra = {}) => ({ project_id: 'p1', channel: 'project', conversation_id: id, title: `会话 ${id}`, project_name: '项目一', ...extra });
const withStatus = (id, status, extra = {}) => chat(id, { status, task_id: `t-${id}`, ...extra });
const ROWS = () => [
  withStatus('a', 'running'), withStatus('b', 'needs_attention', { attention_type: 'permission', attention_id: 'perm1', attention_task_id: 'm1', notification_id: 'p:perm1' }),
  withStatus('c', 'failed'), withStatus('e', 'idle'), withStatus('f', 'needs_attention', { attention_type: 'question', notification_id: 'q:1' }),
  { project_id: 'direct_fe', channel: 'direct', employee_id: 'fe', title: 'x', project_name: '', status: 'running', task_id: 't-g' }];

test('running filter counts active project and direct chats and updates without stale results', async () => {
  const f=fixture({status:()=>({ok:true,json:async()=>ROWS()})}); await tick();
  const [needs,running]=f.bar.children;
  assert.equal(running.textContent,'运行中 · 2');
  needs.click(); running.click();
  assert.equal(needs.getAttribute('aria-pressed'),'false');
  assert.deepEqual(rowsOf(f.list).map(r=>r.dataset.status),['running','running']);
  f.setStatus(()=>f.ok([withStatus('a','idle')])); await f.rail.refresh(true);
  assert.equal(running.textContent,'运行中 · 0'); assert.equal(rowsOf(f.list).length,0);
  f.setStatus(()=>f.fail(503)); f.setPlain(()=>f.ok(ROWS())); await f.rail.refresh(true);
  assert.equal(running.textContent,'运行中'); assert.ok(rowsOf(f.list).every(row=>row.dataset.status==='unknown'));
  running.click(); assert.equal(running.getAttribute('aria-pressed'),'false');
});

test('every row carries a status dot and plain words; needs-attention says what is waiting', async () => {
  const f = fixture({ status: () => ({ ok: true, json: async () => ROWS() }) }); await tick();
  assert.equal(f.calls[0], '/api/conversations/recent?include_status=1');
  const rows = rowsOf(f.list);
  assert.deepEqual(rows.map(r => r.dataset.status), ['running', 'needs_attention', 'failed', 'idle', 'needs_attention', 'running']);
  assert.deepEqual(rows.map(r => r.querySelectorAll('.sidebar-recent-status')[0].textContent), ['运行中', '等你授权', '失败', '空闲', '等你回答', '运行中']);
  assert.ok(rows.every(r => r.querySelectorAll('.sidebar-recent-dot')[0].getAttribute('aria-hidden') === 'true'), 'the dot is decoration; the words carry the meaning');
  assert.equal(rows[1].getAttribute('aria-label'), '会话 b · 项目一 · 等你授权');
  assert.equal(rows[5].getAttribute('aria-label'), '前端 · 私聊 · 运行中');
  assert.equal(f.bar.hidden, false); assert.equal(f.bar.children[0].textContent, '只看需要我 · 3');
});

test('「只看需要我」 keeps only chats waiting for the user or failed, and is remembered', async () => {
  const f = fixture({ status: () => ({ ok: true, json: async () => ROWS() }) }); await tick();
  const filter = f.bar.children[0];
  assert.equal(filter.getAttribute('aria-pressed'), 'false');
  filter.click();
  assert.equal(filter.getAttribute('aria-pressed'), 'true'); assert.equal(f.store.get('botsteam_recent_needs_me'), '1');
  assert.deepEqual(rowsOf(f.list).map(r => r.dataset.status), ['needs_attention', 'failed', 'needs_attention']);
  // Three running chats and one waiting for approval: only that one is left.
  f.setStatus(() => ({ ok: true, json: async () => [withStatus('r1', 'running'), withStatus('r2', 'running'), withStatus('r3', 'running', { project_id: 'p2' }), withStatus('w', 'needs_attention', { attention_type: 'permission', notification_id: 'p:x' })] }));
  await f.rail.refresh(true);
  assert.deepEqual(rowsOf(f.list).map(r => r.querySelectorAll('.sidebar-item-name')[0].textContent), ['会话 w']);
  f.setStatus(() => ({ ok: true, json: async () => [withStatus('r1', 'running')] })); await f.rail.refresh(true);
  assert.match(f.list.textContent, /目前没有需要你处理的会话/);
  filter.click(); assert.equal(rowsOf(f.list).length, 1);
  const again = fixture({ status: () => ({ ok: true, json: async () => ROWS() }), storage: { botsteam_recent_needs_me: '1' } }); await tick();
  assert.equal(rowsOf(again.list).length, 3, 'the filter choice survives a reload');
});

test('unavailable or full localStorage never blocks the rail: defaults apply and choices last for the session', async () => {
  const f = fixture({ brokenStorage: true, status: () => ({ ok: true, json: async () => ROWS() }) }); await tick();
  assert.equal(f.list.hidden, true, 'an unreadable tab preference falls back to 项目');
  assert.equal(f.rail.needsMe, false);
  f.rail.select(1); await tick();
  assert.equal(f.list.hidden, false);
  assert.equal(rowsOf(f.list).length, 6);
  f.bar.children[0].click();
  assert.equal(f.bar.children[0].getAttribute('aria-pressed'), 'true', 'a failed write keeps the in-memory choice');
  assert.equal(rowsOf(f.list).length, 3);
});

test('unreadable status shows 状态未知 for the whole column, never an older value', async () => {
  const f = fixture({ status: () => ({ ok: true, json: async () => ROWS() }), plain: () => ({ ok: true, json: async () => ROWS().map(({ status, ...r }) => r) }) }); await tick();
  assert.equal(rowsOf(f.list)[0].dataset.status, 'running');
  f.setStatus(() => ({ ok: false, status: 503, json: async () => ({ error: 'notifications temporarily unavailable; retry later' }) }));
  await f.rail.refresh(true);
  assert.deepEqual(f.calls.slice(-2), ['/api/conversations/recent?include_status=1', '/api/conversations/recent']);
  const rows = rowsOf(f.list);
  assert.equal(rows.length, 6, 'the chats stay listed');
  assert.ok(rows.every(r => r.dataset.status === 'unknown' && r.querySelectorAll('.sidebar-recent-status')[0].textContent === '状态未知'));
  assert.equal(f.list.children[0].className.includes('sidebar-recent-row'), true, 'each row says it; no banner pushes the rows down');
  assert.equal(f.bar.children[0].title, '状态未知，暂时无法筛选');
  f.bar.children[0].click();
  assert.equal(rowsOf(f.list).length, 6, 'the filter cannot hide chats without a status');
  assert.match(f.list.textContent, /状态未知，无法筛选，已显示全部会话/);
  // Invalid per-row values are unknown too, not guessed.
  f.setStatus(() => ({ ok: true, json: async () => [withStatus('z', 'busy'), withStatus('y', 'needs_attention', { attention_type: 'other' })] }));
  f.bar.children[0].click(); await f.rail.refresh(true);
  assert.deepEqual(rowsOf(f.list).map(r => r.dataset.status), ['unknown', 'unknown']);
  // Both reads fail: the last rows remain, every status is unknown, and Retry is offered.
  f.setStatus(() => { throw new Error('offline'); }); f.setPlain(() => { throw new Error('offline'); });
  await f.rail.refresh(true);
  assert.match(f.list.textContent, /未能刷新 · 状态未知 · 重试/);
  assert.ok(rowsOf(f.list).every(r => r.dataset.status === 'unknown'));
});

test('clicks open the chat; a waiting row opens its card; unsaved edits are protected', async () => {
  const f = fixture({ status: () => ({ ok: true, json: async () => ROWS() }) }); await tick();
  f.setAttend(async () => true);
  rowsOf(f.list)[1].click(); await tick();
  assert.deepEqual(f.attended, ['p:perm1']); assert.deepEqual(f.opened, [], 'the inbox path opens the chat and locates the approval card');
  f.setAttend(async () => false);
  rowsOf(f.list)[1].click(); await tick();
  assert.deepEqual(f.opened, [['p1', 'project', 'p1'], 'b'], 'falls back to opening the chat');
  assert.match(f.notices.at(-1), /已打开会话；待处理项可能已被处理/);
  rowsOf(f.list)[0].click(); await tick();
  assert.deepEqual(f.opened.slice(-1), ['a'], 'a running row only opens the chat');
  f.setCanLeave(false); const count = f.opened.length;
  rowsOf(f.list)[3].click(); await tick();
  assert.equal(f.opened.length, count, 'canLeave still guards unsaved edits in the same project');
});

test('restore can point at running chats: Recent opens unfiltered and focuses a running row', async () => {
  const f = fixture({ status: () => ({ ok: true, json: async () => ROWS() }), storage: { botsteam_sidebar_chat_tab: 'projects', botsteam_recent_needs_me: '1' } });
  assert.equal(f.list.hidden, true);
  doc.getElementById('btn-sidebar-toggle').setAttribute('aria-expanded', 'false');
  let toggled = 0; doc.getElementById('btn-sidebar-toggle').addEventListener('click', () => toggled++);
  f.rail.reveal('running'); await tick();
  assert.equal(toggled, 1, 'a collapsed sidebar opens');
  assert.equal(f.list.hidden, false); assert.equal(f.bar.children[0].getAttribute('aria-pressed'), 'false');
  const running = rowsOf(f.list).find(r => r.dataset.status === 'running');
  assert.ok(running.focused > 0, 'the first running chat gets focus');
});

// ⌘⇧K and the quick-jump panel share these reads and open(), whether or not Recent is showing.
const PROJECTS_TAB = { botsteam_sidebar_chat_tab: 'projects' };
const ACTIONABLE = () => [withStatus('w1', 'needs_attention', { attention_type: 'permission', notification_id: 'p:1' }),
  withStatus('f1', 'failed'), withStatus('w2', 'needs_attention', { attention_type: 'question' }), withStatus('x', 'running'), withStatus('w3', 'needs_attention', { attention_type: 'credential' })];

test('shared reads work with the Recent tab hidden: one read in flight, 5s cache, actionable preferred', async () => {
  const f = fixture({ storage: PROJECTS_TAB, status: () => f.ok(ROWS()), actionable: () => f.ok(ACTIONABLE()) });
  await tick(); assert.deepEqual(f.calls, [], 'nothing is read for a hidden column');
  await f.rail.refresh(true); assert.deepEqual(f.calls, [], 'refresh still only serves the visible column');
  const [a, b] = await Promise.all([f.rail.recent(), f.rail.recent()]);
  assert.equal(a, b); assert.equal(a.rows.length, 6); assert.equal(a.known, true);
  await f.rail.recent(); assert.deepEqual(f.calls, ['/api/conversations/recent?include_status=1'], 'shared in flight, then cached for 5s');
  assert.equal(rowsOf(f.list).length, 0, 'the hidden column is not rendered');
  const acts = await f.rail.actionable();
  assert.deepEqual(acts.rows.map(r => r.conversation_id), ['w1', 'w2', 'w3'], 'needs_attention only; failed and running are not cycled');
  await f.rail.actionable(); assert.equal(f.calls.filter(u => u.endsWith('actionable=1')).length, 1);
  assert.equal(f.rail.actionableSnapshot(), acts);
});

test('old servers: actionable=1 ignored or rejected still yields the same filtered list', async () => {
  // Ignored: every recent row comes back; the client filter applies.
  const ignored = fixture({ storage: PROJECTS_TAB, actionable: () => ignored.ok(ROWS()) });
  assert.deepEqual((await ignored.rail.actionable()).rows.map(r => r.conversation_id), ['b', 'f']);
  // Rejected: fall back to the shared status read.
  const rejected = fixture({ storage: PROJECTS_TAB, status: () => rejected.ok(ROWS()) });
  const result = await rejected.rail.actionable();
  assert.deepEqual(rejected.calls, ['/api/conversations/recent?include_status=1&actionable=1', '/api/conversations/recent?include_status=1']);
  assert.deepEqual(result.rows.map(r => r.conversation_id), ['b', 'f']); assert.equal(result.known, true);
  // Status unreadable everywhere: unknown, and not cached.
  const down = fixture({ storage: PROJECTS_TAB, plain: () => down.ok(ROWS()) });
  assert.equal((await down.rail.actionable()).known, false);
  await down.rail.actionable(0); assert.equal(down.calls.filter(u => u.endsWith('actionable=1')).length, 2);
});

test('⌘⇧K cycles needs_attention with (i/N), skipping the current chat and never failed', async () => {
  const f = fixture({ storage: PROJECTS_TAB, actionable: () => f.ok(ACTIONABLE()) });
  let current = '';
  f.setSelected(r => r.conversation_id === current);
  f.setAttend(async r => { current = { 'p:1': 'w1' }[r.notification_id]; return true; });
  const order = [];
  for (let i = 0; i < 4; i++) {
    const before = f.opened.length;
    assert.equal(await f.rail.nextAttention(), true);
    order.push(f.informs.at(-1));
    if (f.opened.length > before) current = f.opened.at(-1);
  }
  assert.deepEqual(order, ['已跳到：会话 w1 · 等你授权（1/3）', '已跳到：会话 w2 · 等你回答（2/3）', '已跳到：会话 w3 · 等你提供凭据（3/3）', '已跳到：会话 w1 · 等你授权（1/3）']);
  assert.deepEqual(f.attended, ['p:1', 'p:1'], 'approval lands on its waiting card');
  assert.equal(f.focused.length, 2, 'plain opens (w2, w3 without notification) land in the composer');
  assert.ok(!f.opened.includes('f1'));
  assert.equal(f.calls.filter(u => u.endsWith('actionable=1')).length, 2, 'plain jumps reuse the 5s read; locating a waiting card reads statuses again');
});

test('⌘⇧K edges: nothing waiting, only the current chat, unknown, late status, busy, unsaved edits, double press', async () => {
  const none = fixture({ storage: PROJECTS_TAB, actionable: () => none.ok([withStatus('x', 'running'), withStatus('y', 'failed')]) });
  assert.equal(await none.rail.nextAttention(), false); assert.deepEqual(none.informs, ['目前没有需要你处理的会话']); assert.deepEqual(none.opened, []);

  const only = fixture({ storage: PROJECTS_TAB, actionable: () => only.ok([withStatus('d', 'needs_attention', { attention_type: 'permission', notification_id: 'p:d' })]) });
  only.setSelected(r => r.conversation_id === 'd');
  assert.equal(await only.rail.nextAttention(), false);
  assert.deepEqual(only.informs, ['只有当前会话在等你处理']); assert.deepEqual(only.opened, []); assert.deepEqual(only.attended, ['p:d'], 'the waiting card is brought into view');

  const unknown = fixture({ storage: PROJECTS_TAB, actionable: () => unknown.ok([]), lang: 'en' });
  unknown.setActionable(() => { throw new Error('offline'); });
  assert.equal(await unknown.rail.nextAttention(), false); assert.deepEqual(unknown.informs, ['Status unknown; can’t jump to chats that need you right now']);

  let release; const late = fixture({ storage: PROJECTS_TAB, actionable: () => new Promise(resolve => { release = resolve; }) });
  const pending = late.rail.nextAttention(); await tick();
  assert.equal(late.timers[0].ms, 2000); assert.equal(await late.rail.nextAttention(), false, 'a second press while jumping is dropped');
  late.timers[0].fn();
  assert.equal(await pending, false); assert.deepEqual(late.informs, ['状态未知，暂时无法跳转到待处理会话']); assert.deepEqual(late.opened, []);
  release(late.ok(ACTIONABLE())); await tick();
  assert.equal(late.rail.actionableSnapshot().rows.length, 3, 'the late read still fills the cache for the next press');
  assert.equal(late.timers.filter(t => t.live).length, 0, 'no timer is left behind');

  const busy = fixture({ storage: PROJECTS_TAB, actionable: () => busy.ok(ACTIONABLE()) }); busy.setBusy(true);
  assert.equal(await busy.rail.nextAttention(), false); assert.deepEqual(busy.informs, ['请等待当前操作完成。']); assert.deepEqual(busy.calls, []);

  const guarded = fixture({ storage: PROJECTS_TAB, actionable: () => guarded.ok([withStatus('d', 'needs_attention', { attention_type: 'question', project_id: 'p0' })]) });
  guarded.setCanLeave(false);
  assert.equal(await guarded.rail.nextAttention(), false); assert.deepEqual(guarded.opened, [], 'unsaved edits keep the chat in place'); assert.deepEqual(guarded.informs, []);
});

test('open() from the panel works with Recent hidden and reports what happened', async () => {
  const f = fixture({ storage: PROJECTS_TAB });
  assert.equal(await f.rail.open(withStatus('a', 'running', { statusKnown: true })), 'open');
  assert.deepEqual(f.opened, [['p1', 'project', 'p1'], 'a']);
  f.setAttend(async () => true);
  assert.equal(await f.rail.open(withStatus('b', 'needs_attention', { statusKnown: true, attention_type: 'permission', notification_id: 'p:b' })), 'attend');
  f.setBusy(true); assert.equal(await f.rail.open(withStatus('a', 'running')), false);
  assert.deepEqual({ ...f.rail.describe({ project_id: 'direct_fe', channel: 'direct', employee_id: 'fe', title: 'x', status: 'running', statusKnown: true }) }, { title: '前端', scope: '私聊', state: '运行中' });
  f.rail.showNeedsMe(true);
  assert.equal(f.list.hidden, false); assert.equal(f.store.get('botsteam_recent_needs_me'), '1');
});

// 「项目」 rail: the same coordinator reads with sidebar_project_id; Recent keeps the first 50.
const projectRow = (id, status, extra = {}) => ({ project_id: 'p1', channel: 'project', conversation_id: id, title: `会话 ${id}`, project_name: '项目一', status, task_id: `t-${id}`, ...extra });
const page = n => Array.from({ length: n }, (_, i) => projectRow(`r${i}`, 'idle', { project_id: 'p9' }));

test('the project rail reads its project scope through the shared read, refreshed within one 3 s poll', async () => {
  const f = fixture({ storage: PROJECTS_TAB, sidebar: 'p1', scoped: () => f.ok([...page(50), projectRow('old', 'needs_attention', { attention_type: 'permission', attention_id: 'x', notification_id: 'p:x' })]) });
  await f.rail.refresh(); assert.deepEqual(f.calls, ['/api/conversations/recent?include_status=1&sidebar_project_id=p1']);
  assert.equal(f.statusEvents(), 1, 'the rail is told to repaint');
  const start = Date.now(), real = Date.now;
  try {
    Date.now = () => start + 2400; await f.rail.refresh(); assert.equal(f.calls.length, 1, 'younger than 2.5 s is reused');
    Date.now = () => start + 2600; await f.rail.refresh(); assert.equal(f.calls.length, 2, 'the next 3 s poll always reads');
  } finally { Date.now = real; }
  doc.getElementById('btn-sidebar-toggle').setAttribute('aria-expanded', 'false'); f.rail.invalidate(); await f.rail.refresh(); assert.equal(f.calls.length, 2, 'a collapsed sidebar reads nothing (no background consumer)');
  // The 51st row (this project's older chat) is only for the project rail, never for Recent.
  const snap = f.rail.snapshot(); assert.equal(snap.rows.length, 51); assert.equal(snap.scope, 'p1');
  f.rail.select(1); assert.equal(rowsOf(f.list).length, 10); f.rail.limit = 100; f.rail.render(); assert.equal(rowsOf(f.list).length, 50);
  assert.ok(!rowsOf(f.list).some(r => r.dataset.recentKey.includes('"old"')));
  assert.equal(f.bar.children[0].textContent, '只看需要我', 'the filter count covers the recent rows only');
});

test('a late read for the previous project cannot overwrite the newer one', async () => {
  const releases = {}, f = fixture({ storage: PROJECTS_TAB, sidebar: 'p1', scoped: scope => new Promise(resolve => { releases[scope] = resolve; }) });
  const first = f.rail.refresh(true); f.setSidebar('p2'); const second = f.rail.refresh(true);
  assert.deepEqual(f.calls, ['/api/conversations/recent?include_status=1&sidebar_project_id=p1', '/api/conversations/recent?include_status=1&sidebar_project_id=p2'], 'a new scope does not wait for the old read');
  releases.p2(f.ok([projectRow('b', 'failed', { project_id: 'p2' })])); await second;
  releases.p1(f.ok([projectRow('a', 'running')])); await first; await tick();
  assert.equal(f.rail.snapshot().scope, 'p2'); assert.deepEqual(f.rail.snapshot().rows.map(r => r.conversation_id), ['b']);
  assert.equal(f.rail.conversationStatus('p2', { id: 'b', turn_count: 1 }).label, '失败');
});

test('conversationStatus matches project + channel + conversation and says 状态未知 instead of idle', async () => {
  const rows = [projectRow('wait', 'needs_attention', { attention_type: 'permission', attention_id: 'x', notification_id: 'p:x' }), projectRow('ask', 'needs_attention', { attention_type: 'question' }),
    projectRow('bad', 'failed'), projectRow('busy', 'running'), projectRow('odd', 'busy'), { project_id: 'p1', channel: 'direct', employee_id: 'fe', title: 'fe', status: 'failed' }];
  const f = fixture({ storage: PROJECTS_TAB, sidebar: 'p1', scoped: () => f.ok(rows), plain: () => f.ok(rows) });
  assert.equal(f.rail.conversationStatus('p1', { id: 'wait', turn_count: 1 }), null, 'nothing before the first read');
  await f.rail.refresh();
  const status = (id, extra = {}) => f.rail.conversationStatus('p1', { id, turn_count: 2, ...extra });
  assert.deepEqual(['wait', 'ask', 'bad', 'busy', 'odd'].map(id => status(id).label), ['等你授权', '等你回答', '失败', '运行中', '状态未知']);
  assert.equal(status('wait').state, 'needs_attention'); assert.equal(f.rail.conversationStatus('p2', { id: 'bad', turn_count: 1 }), null, 'another project is another key');
  assert.equal(status('fe'), null, 'a direct chat never matches a project conversation'); assert.equal(status('loop', { loop_id: 'L' }), null, 'Loop chats keep their own status');
  assert.equal(status('fresh', { turn_count: 0 }), null, 'a chat without turns is simply idle');
  assert.equal(status('missing'), null, 'fewer than one page of rows: every chat with a turn was listed, so it is idle');
  f.setScoped(() => f.ok([...page(50), ...rows])); await f.rail.refresh(true);
  assert.equal(status('bad').label, '失败', 'found beyond the first 50');
  f.setScoped(() => f.ok(page(50))); await f.rail.refresh(true);
  assert.equal(status('missing').state, 'unknown', 'an older server that ignored sidebar_project_id: outside the 50 is unknown, not idle');
  f.setScoped(() => { throw new Error('offline'); }); await f.rail.refresh(true);
  assert.deepEqual(['wait', 'busy'].map(id => status(id).label), ['状态未知', '状态未知'], 'unreadable status never keeps an older value');
});


test('global running list shares reads, paginates beyond 50 and retains unsaved-edit protection', async () => {
  const live = Array.from({length:53}, (_,i) => withStatus(`live-${i}`, 'running', {project_id:'p0'}));
  const f = fixture({storage:PROJECTS_TAB, running:()=>f.ok(live), status:()=>f.ok(ROWS())});
  const [snapshot, shown] = await Promise.all([f.rail.running(), f.rail.openFilter('running')]);
  assert.equal(shown, true); assert.equal(snapshot.rows.length, 53); assert.equal(snapshot.known, true);
  assert.equal(await f.rail.running(), snapshot);
  assert.deepEqual(f.calls, ['/api/conversations/recent?include_status=1&running=1']);
  assert.equal(f.rail.snapshot().rows, null);
  assert.equal(f.bar.children[1].getAttribute('aria-pressed'), 'true');
  for (let i=0;i<5;i++) f.list.querySelectorAll('.sidebar-recent-more')[0].click();
  assert.equal(rowsOf(f.list).length, 53);
  f.setCanLeave(false); rowsOf(f.list)[52].click(); await tick(); assert.deepEqual(f.opened, []);
  f.setCanLeave(true); rowsOf(f.list)[52].click(); await tick(); assert.equal(f.opened.at(-1), 'live-52');
  f.bar.children[1].click(); await tick(); assert.equal(rowsOf(f.list).length, ROWS().length);
});

test('global actionable view excludes failures and supersedes late running results', async () => {
  let finish;
  const f = fixture({storage:PROJECTS_TAB, running:()=>new Promise(resolve=>{finish=resolve;}), actionable:()=>f.ok([ROWS()[1]])});
  const late = f.rail.openFilter('running');
  assert.equal(await f.rail.openFilter('actionable'), true);
  finish(f.ok([ROWS()[0]])); assert.equal(await late, false);
  assert.deepEqual(rowsOf(f.list).map(r=>r.dataset.status), ['needs_attention']);
  assert.equal(f.store.get('botsteam_recent_needs_me'), undefined);
  f.setAttend(async()=>true); rowsOf(f.list)[0].click(); await tick(); assert.deepEqual(f.attended,['p:perm1']);
});

test('global reads never report a partial or unavailable list as current', async () => {
  const f = fixture({storage:PROJECTS_TAB, running:()=>f.ok(ROWS()), status:()=>f.ok(ROWS())});
  assert.equal((await f.rail.running()).known,false);
  assert.equal(await f.rail.openFilter('actionable'),false);
  assert.match(f.list.textContent,/状态未知/); assert.equal(rowsOf(f.list).length,0);
  assert.equal(await f.rail.openFilter('other'),false);
});

test('a running Loop opens only when the live conversation confirms the same Loop', async () => {
  const f = fixture({storage:PROJECTS_TAB, loopID:'loop-1'});
  assert.equal(await f.rail.open(withStatus('loop','running',{loop_id:'obsolete'})),false);
  assert.deepEqual(f.opened,[]);
  assert.equal(await f.rail.open(withStatus('loop','running',{loop_id:'loop-1'})),'open');
  assert.equal(f.opened.at(-1),'loop');
});
