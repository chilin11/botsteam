'use strict';
// Bounded task window: whole root turns keyed by absolute ordinals, gaps between loaded
// ranges, reads still needed for active work outside the tail, legacy arrays, banners.
const fs = require('node:fs'), vm = require('node:vm'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');

class El {
  constructor(tag) { this.tagName = tag; this.children = []; this.attributes = {}; this.dataset = {}; this.listeners = {}; this.hidden = false; this.disabled = false; this._text = ''; }
  set textContent(v) { this._text = String(v); this.children = []; } get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
  append(...c) { this.children.push(...c); } setAttribute(k, v) { this.attributes[k] = String(v); }
  addEventListener(k, fn) { this.listeners[k] = fn; } click() { if (!this.disabled) this.listeners.click?.(); }
}
const context = { window: {}, document: { createElement: tag => new El(tag) }, URLSearchParams, Date };
vm.createContext(context);
vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/task-window.js'), 'utf8'), context);
const { Store, Window, Banner, url, compare, NEAR } = context.window.BotsTeamTaskWindow;

// Root i (1-based) at minute i; each root has one child a few seconds later.
const at = (i, s = 0) => new Date(Date.UTC(2026, 0, 1, 0, i, s)).toISOString();
const root = (i, extra = {}) => ({ id: `r${i}`, parent_id: '', project_id: 'A', conversation_id: 'c', status: 'completed', mode: 'direct', created_at: at(i), ...extra });
const child = (i, extra = {}) => ({ id: `r${i}-m`, parent_id: `r${i}`, project_id: 'A', conversation_id: 'c', status: 'completed', created_at: at(i, 30), ...extra });
function page(first, last, total, { active = [], cleanup = [], team = false, mutate = t => t } = {}) {
  const tasks = [];
  for (let i = first; i <= last; i++) tasks.push(mutate(root(i)), mutate(child(i)));
  return { tasks, page: { first_root_id: `r${first}`, last_root_id: `r${last}`, root_count: last - first + 1, first_ordinal: first, has_before: first > 1, has_after: last < total },
    scope: { latest_root_id: `r${total}`, total_roots: total, has_team_history: team, active_task_ids: active, cleanup_task_ids: cleanup } };
}
const key = JSON.stringify(['A', 'project', 'c']);
const ids = list => Array.from(list, t => t.id);
const eq = (actual, expected, message) => assert.deepEqual(JSON.parse(JSON.stringify(actual)), expected, message);

test('urls page a conversation, a direct chat and every anchor kind', () => {
  assert.equal(url(key), '/api/tasks?project_id=A&conversation_id=c&tail_roots=20');
  assert.equal(url(JSON.stringify(['direct_fe', 'bot', 'fe']), { before: 'r9' }), '/api/tasks?project_id=direct_fe&conversation_id=&direct_employee_id=fe&tail_roots=20&before_root_id=r9');
  assert.equal(url(JSON.stringify(['A', 'project', '']), { after: 'r3', count: 5 }), '/api/tasks?project_id=A&conversation_id=&tail_roots=5&after_root_id=r3');
  assert.equal(url(key, { around: 'r4-m', count: 11 }), '/api/tasks?project_id=A&conversation_id=c&tail_roots=11&around_task_id=r4-m');
  assert.match(url(key, { count: 500 }), /tail_roots=100$/, 'never above the server limit');
});

test('a tail page keeps absolute turn numbers, complete subtrees and the unloaded count', () => {
  const win = new Window(key), result = win.apply(page(131, 150, 150));
  eq(result.roots.length, 20); assert.equal(result.legacy, false); assert.equal(result.reset, false);
  assert.equal(win.list().length, 40); assert.equal(win.ordinal('r131'), 131); assert.equal(win.ordinal('r131-m'), 131, 'a member task numbers as its turn');
  assert.equal(win.before(), 130); assert.equal(win.firstRoot(), 'r131'); eq(win.gaps(), []);
  assert.equal(win.summary.latest, 'r150'); assert.equal(win.summary.total, 150);
  // Loading earlier prepends a contiguous range; the tail keeps its numbers.
  win.apply(page(111, 130, 150));
  assert.equal(win.before(), 110); assert.equal(win.ordinal('r150'), 150); assert.equal(win.list()[0].id, 'r111');
  assert.equal(win.segments().length, 1);
});

test('an anchored read far from the tail leaves an explicit gap that can be filled forward', () => {
  const win = new Window(key);
  win.apply(page(181, 200, 200)); win.apply(page(95, 105, 200));
  eq(win.gaps(), [{ after: 'r105', before: 'r181', count: 75 }]);
  assert.equal(win.before(), 94);
  eq(win.plan('r100'), { after: 'r105', count: 5 }, 'far from the latest: 5 turns before the target and 10 after');
  win.apply(page(106, 110, 200));
  assert.equal(win.plan('r100'), null); eq(win.gaps().map(g => g.count), [70]);
  win.apply(page(111, 180, 200)); eq(win.gaps(), []);
  // Within 60 turns of the latest the stretch up to the tail is filled without a gap.
  const near = new Window(key); near.apply(page(131, 150, 150)); near.apply(page(100, 110, 150));
  assert.equal(150 - 105 < NEAR, true);
  eq(near.plan('r105'), { after: 'r110', count: 20 });
  assert.equal(near.plan('r140'), null, 'inside the tail nothing more is read');
  assert.equal(near.plan('r1'), null, 'a turn that was never read has no plan');
});

test('rereading a turn replaces its whole subtree; rewritten history starts over', () => {
  const win = new Window(key); win.apply(page(1, 3, 3));
  const next = page(2, 3, 3, { mutate: t => t.id === 'r3-m' ? { ...t, status: 'running' } : t });
  next.tasks = next.tasks.filter(t => t.id !== 'r2-m').concat([{ ...child(2), id: 'r2-n' }]);
  win.apply(next);
  eq(ids(win.list()), ['r1', 'r1-m', 'r2', 'r2-n', 'r3', 'r3-m']);
  assert.equal(win.tasks.get('r3-m').status, 'running');
  // Turn 2 is now a different root: the old window no longer matches the server.
  const rewritten = page(2, 3, 3); rewritten.tasks[0] = { ...root(2), id: 'x2' }; rewritten.tasks[1] = { ...child(2), id: 'x2-m', parent_id: 'x2' }; rewritten.page.first_root_id = 'x2';
  assert.equal(win.apply(rewritten).reset, true);
  eq(ids(win.list()), ['x2', 'x2-m', 'r3', 'r3-m']);
  // Turns past a shrunken conversation are dropped.
  win.apply({ tasks: [root(1)], page: { first_ordinal: 1, root_count: 1 }, scope: { latest_root_id: 'r1', total_roots: 1, active_task_ids: [], cleanup_task_ids: [] } });
  eq(ids(win.list()), ['r1']); eq(win.segments().map(s => [s.start, s.end]), [[1, 1]]);
});

test('active, cleanup-pending and stale unsettled work outside the tail is read again', () => {
  const win = new Window(key);
  win.apply(page(10, 12, 30, { mutate: t => t.id === 'r11-m' ? { ...t, status: 'running' } : t.id === 'r12-m' ? { ...t, phase: 'cleanup_unknown' } : t }));
  const tail = win.apply(page(21, 30, 30, { active: ['r30', 'r5-m', 'r11-m'], cleanup: ['r12-m'] }));
  const unsettled = t => t.phase === 'cleanup_unknown';
  eq(win.needs(tail.roots, unsettled), ['r5-m', 'r11', 'r12'], 'unknown task by ID, known ones by their turn; the tail is fresh');
  // r11-m ended (no longer active): its turn is still re-read so it cannot stay "running".
  const later = win.apply(page(21, 30, 30, { active: [] }));
  eq(win.needs(later.roots, unsettled), ['r11', 'r12']);
  win.apply(page(11, 12, 30)); const settled = win.apply(page(21, 30, 30));
  eq(win.needs(settled.roots, unsettled), []);
});

test('an older server array is the complete scope; invalid pages are rejected', () => {
  const win = new Window(key), list = [root(2), child(2), root(1), child(1, { status: 'running' })];
  const result = win.apply(list);
  assert.equal(result.legacy, true); assert.equal(win.before(), 0); eq(win.gaps(), []);
  assert.equal(win.ordinal('r2'), 2); assert.equal(win.summary.latest, 'r2'); eq(win.needs(['r1']), []);
  assert.equal(win.summary.team, false); win.apply([root(1, { mode: 'leader' })]); assert.equal(win.summary.team, true);
  assert.throws(() => new Window(key).apply({ tasks: [] }), /Invalid task page/);
  assert.throws(() => new Window(key).apply({ tasks: [], page: { first_ordinal: -1 }, scope: { total_roots: 0 } }), /Invalid task page/);
  // A paged read after a legacy one starts a fresh window.
  assert.equal(win.apply(page(1, 1, 1)).reset, true); assert.equal(win.legacy, false);
});

test('server order: milliseconds, then sub-millisecond digits, then ID', () => {
  const t = (id, created_at) => ({ id, created_at });
  const sorted = [t('c', '2026-01-01T00:00:05Z'), t('b', '2026-01-01T00:00:04.9Z'), t('a', '2026-01-01T00:00:05.000001Z'), t('d', '2026-01-01T00:00:05Z')].sort(compare);
  eq(sorted.map(x => x.id), ['b', 'c', 'd', 'a']);
});

test('the store keeps a few scopes, unions a project and drops removed chats', () => {
  const store = new Store({ keep: 2 }), other = JSON.stringify(['A', 'project', 'd']), b = JSON.stringify(['B', 'project', 'c']);
  store.ensure(key).apply(page(1, 1, 1)); store.ensure(other).apply({ ...page(1, 1, 1, { mutate: t => ({ ...t, id: `d-${t.id}`, parent_id: t.parent_id && `d-${t.parent_id}` }) }) });
  eq(ids(store.tasks('A', other)), ['d-r1', 'd-r1-m', 'r1', 'r1-m'], 'current scope first');
  store.ensure(b); assert.equal(store.get(key), null, 'least recently used scope is evicted');
  store.drop(([project, type, id]) => project === 'A' && id === 'd'); assert.equal(store.get(other), null);
  store.reset(); assert.equal(store.windows.size, 0);
});

test('banners: earlier count, unknown count, loading, failure and gap copy in both languages', () => {
  let loads = 0; const earlier = new Banner('earlier', () => loads++);
  let el = earlier.update({ count: 130 });
  assert.equal(el.className, 'history-gap-banner task-window-banner is-earlier');
  assert.equal(el.textContent, '更早还有 130 轮加载更早'); el.children[1].click(); assert.equal(loads, 1);
  assert.equal(earlier.update({ count: 0 }).textContent, '更早还有记录加载更早');
  el = earlier.update({ count: 130, status: 'loading' }); assert.equal(el.children[0].textContent, '正在加载更早的 20 轮…'); assert.equal(el.children[1].disabled, true); el.children[1].click(); assert.equal(loads, 1);
  el = earlier.update({ count: 7, status: 'loading', english: true }); assert.equal(el.children[0].textContent, 'Loading 7 earlier turns…');
  el = earlier.update({ count: 130, status: 'error' }); assert.equal(el.textContent, '加载失败重试'); assert.equal(el.dataset.status, 'error');
  const gap = new Banner('gap'); assert.equal(gap.update({ count: 25 }).textContent, '中间还有 25 轮未加载加载此段');
  assert.equal(gap.update({ count: 25, english: true }).textContent, '25 turns not loadedLoad this stretch');
});
