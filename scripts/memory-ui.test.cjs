// Memory P0 front end: chat "memory this turn" bar, honest write results and 409
// handling, project handbook, cross-project privacy, and one label vocabulary.
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm'), assert = require('node:assert/strict'), {test} = require('node:test');
const web = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');
const tick = async (n = 4) => { for (let i = 0; i < n; i++) await new Promise(resolve => setImmediate(resolve)); };

class El {
  constructor(tag = 'div') { this.tagName = tag; this.children = []; this.listeners = {}; this.attributes = {}; this.dataset = {}; this.style = {}; this.className = ''; this.value = ''; this._text = ''; this.hidden = false; this.disabled = false; this.parentElement = null; }
  get classList() { const self = this, list = () => self.className.split(/\s+/).filter(Boolean); return { add: (...v) => { self.className = [...new Set([...list(), ...v])].join(' '); }, remove: (...v) => { self.className = list().filter(c => !v.includes(c)).join(' '); }, contains: v => list().includes(v), toggle: (v, on) => { const has = list().includes(v); if (on ?? !has) self.classList.add(v); else self.classList.remove(v); } }; }
  get options() { return this.children; }
  set textContent(v) { this._text = String(v); for (const c of this.children) c.parentElement = null; this.children = []; }
  get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
  appendChild(c) { c.parentElement?.children.splice(c.parentElement.children.indexOf(c), 1); this.children.push(c); c.parentElement = this; return c; }
  append(...c) { c.forEach(x => this.appendChild(x)); }
  insertBefore(c, before) { c.parentElement?.children.splice(c.parentElement.children.indexOf(c), 1); const i = before ? this.children.indexOf(before) : -1; this.children.splice(i < 0 ? this.children.length : i, 0, c); c.parentElement = this; return c; }
  replaceChildren(...c) { for (const x of this.children) x.parentElement = null; this.children = []; this._text = ''; this.append(...c); }
  remove() { this.parentElement?.children.splice(this.parentElement.children.indexOf(this), 1); this.parentElement = null; }
  setAttribute(k, v) { this.attributes[k] = String(v); } getAttribute(k) { return this.attributes[k]; } removeAttribute(k) { delete this.attributes[k]; }
  addEventListener(k, f) { (this.listeners[k] ||= []).push(f); }
  async fire(k, e = {}) { for (const f of this.listeners[k] || []) await f({preventDefault() {}, ...e}); }
  focus() {} scrollIntoView() {}
  all() { return [this, ...this.children.flatMap(c => c.all())]; }
  querySelectorAll(selector) { return this.all().slice(1).filter(n => n.tagName === selector); }
}
const all = node => node.all();
const buttons = node => all(node).filter(n => n.tagName === 'button');
const find = (node, text) => buttons(node).find(b => b.textContent === text);
function load(files, extra = {}) {
  const events = [], elements = new Map();
  const window = { dispatchEvent: e => events.push(e) };
  const document = { createElement: tag => new El(tag), getElementById: id => { if (!elements.has(id)) elements.set(id, new El('div')); return elements.get(id); } };
  const c = { window, document, URLSearchParams, CustomEvent: class { constructor(type, o) { this.type = type; this.detail = o.detail; } }, globalThis: {}, ...extra };
  vm.createContext(c); for (const file of files) vm.runInContext(web(file), c);
  return { window, document, events, context: c };
}
const reply = (data, status = 200) => ({ ok: status < 400, status, json: async () => data });
const boundary = payload => ({ type: 'memory_boundary', payload: JSON.stringify(payload) });

// ---------- P0-1: memory bar ----------
test('bar aggregates boundary, recall, recorded and archived events into one honest summary', () => {
  const f = load(['memory-labels.js', 'memory-bar.js']), M = f.window.BotsTeamMemoryBar, entry = M.create();
  assert.equal(M.collect(entry, 'memory_boundary', JSON.stringify({ round: 1, packed_bytes: 900, core: [{ id: 'h1', revision: 1, representation: 'full' }, { id: 'h2', revision: 2, representation: 'card' }, { id: 'h3', revision: 1, representation: 'ref_only' }], references: [{ id: 'x1', revision: 3, representation: 'ref_only' }], overflow: [{ id: 'h4', revision: 1, reason: 'byte_budget' }] })), true);
  assert.equal(M.collect(entry, 'memory_recalled', JSON.stringify([{ kind: 'memory', id: 'h1', revision: 1 }, { kind: 'memory', id: 'r1', revision: 1, content: 'PRIVATE' }])), true);
  assert.equal(M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'r1', revision: 1 }])), false, 'duplicates do not change the bar');
  M.collect(entry, 'memory_recorded', JSON.stringify({ kind: 'memory', id: 'n1', revision: 1 }));
  M.collect(entry, 'memory_forgotten', JSON.stringify({ kind: 'memory', id: 'old', revision: 4 }));
  for (const bad of ['not json', '[]', JSON.stringify([{ id: '', revision: 1 }, { id: 'z', revision: 0 }, { id: 'y'.repeat(129), revision: 1 }])]) assert.equal(M.collect(entry, 'memory_recalled', bad), false);
  assert.equal(M.collect(entry, 'tool_execution_end', '{}'), false);
  assert.deepEqual({ ...M.counts(entry) }, { handbook: 3, employee: 0, references: 2, recorded: 1, forgotten: 1, overflow: 1 });
  assert.equal(entry.items.find(i => i.id === 'h1').representation, 'full');
  assert.equal(entry.items.find(i => i.id === 'h2').representation, 'card');
  assert.equal(JSON.stringify(entry).includes('PRIVATE'), false, 'no bodies are kept');
  assert.equal(M.summary(entry, false), '本轮记忆 · 已提供 项目手册 3、参考 2 · 新记住 1 · 已归档 1 · 未能放入 1');
  assert.equal(M.summary(entry, true), 'Memory this turn · Provided Project handbook 3, references 2 · newly recorded 1 · archived 1 · not included 1');
  for (const english of [true, false]) assert.doesNotMatch(M.summary(entry, english), /采用|adopt/i, 'provided, never adopted');
  const capped = M.create(); M.collect(capped, 'memory_recalled', JSON.stringify(Array.from({ length: 200 }, (_, i) => ({ id: `m${i}`, revision: 1 }))));
  assert.equal(capped.items.length, 128);
  const merged = M.merge([entry, capped]); assert.equal(merged.items.length, 128, 'merging keeps the bound');
  const later = M.create(); M.collect(later, 'memory_boundary', JSON.stringify({ core: [{ id: 'h4', revision: 1, representation: 'card' }] }));
  assert.equal(M.merge([entry, later]).items.find(i => i.id === 'h4').overflow, undefined, 'a later round that included it clears “not included”');
});

function barFixture(handler) {
  const f = load(['memory-labels.js', 'memory-bar.js']), M = f.window.BotsTeamMemoryBar, requests = [];
  M.configure({ project: () => 'P', employeeName: id => id === 'bot_fe' ? 'Frontend' : '', api: async (url, options) => { const body = JSON.parse(JSON.stringify(options.body)); requests.push({ url, body }); return handler(url, body, requests.length); } });
  return { ...f, M, requests };
}
const resolved = rows => reply({ items: rows });

test('expanding resolves titles in one deduplicated batch, with skeletons, version notes and safe placeholders', async () => {
  let release;
  const f = barFixture(url => url === '/api/memories/resolve' ? new Promise(done => { release = () => done(resolved([
    { id: 'cur', revision: 1, state: 'current', title: 'Build command', scope: 'project', kind: 'core', verification: 'validated', current_revision: 1 },
    { id: 'chg', revision: 1, state: 'changed', title: 'Old title', scope: 'employee', kind: 'lesson', verification: 'recorded', current_revision: 3, current_verification: 'recorded', author_employee_id: 'bot_fe' },
    { id: 'arc', revision: 2, state: 'archived', title: 'Retired rule', scope: 'project', kind: 'rule', verification: 'recorded', current_revision: 2 },
    { id: 'res', revision: 1, state: 'restricted', title: 'SECRET TITLE' },
    { id: 'gone', revision: 5, state: 'unavailable', title: 'SHOULD NOT SHOW' }])); }) : reply({}));
  const entry = f.M.create();
  f.M.collect(entry, 'memory_boundary', JSON.stringify({ core: [{ id: 'cur', revision: 1, representation: 'full' }], references: [{ id: 'res', revision: 1, representation: 'ref_only' }, { id: 'chg', revision: 1, representation: 'card' }] }));
  f.M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'arc', revision: 2 }, { id: 'gone', revision: 5 }]));
  const a = new El(), b = new El();
  f.M.render(a, entry, { taskID: 'T', english: false }); f.M.render(b, entry, { taskID: 'T', english: false });
  assert.equal(f.requests.length, 0, 'collapsed: no resolution');
  const header = buttons(a)[0]; assert.equal(header.getAttribute('aria-expanded'), 'false');
  await header.fire('click'); await buttons(b)[0].fire('click');
  assert.equal(buttons(a)[0].getAttribute('aria-expanded'), 'true', 'disclosure state is exposed for scroll anchoring');
  await tick();
  assert.equal(f.requests.length, 1, 'two bars of the same turn share one request');
  assert.deepEqual(f.requests[0].body.refs.map(r => r.id).sort(), ['arc', 'chg', 'cur', 'gone', 'res']);
  assert.equal(f.requests[0].body.task_id, 'T'); assert.equal(f.requests[0].body.project_id, 'P');
  assert.match(a.textContent, /正在读取标题…/); assert.ok(all(a).some(n => n.getAttribute('aria-busy') === 'true'));
  release(); await tick();
  const rows = all(a).filter(n => n.tagName === 'li'), row = id => rows[['cur', 'res', 'chg', 'arc', 'gone'].indexOf(id)];
  assert.match(a.textContent, /Build command/); assert.match(row('cur').textContent, /项目手册 · 已提供全文/); assert.match(row('cur').textContent, /✓ 你已确认/);
  assert.match(row('chg').textContent, /当时提供 r1，现为 r3/); assert.match(row('chg').textContent, /成员经验 · Frontend/); assert.match(row('chg').textContent, /仅提供一句话结论/);
  assert.match(row('arc').textContent, /当时提供 r2，现已归档/); assert.ok(row('arc').classList.contains('is-archived')); assert.match(row('arc').textContent, /▢ 已归档/);
  assert.match(row('res').textContent, /其他项目的经验（仅提示存在，不显示标题）/);
  assert.match(row('gone').textContent, /该参考已不可用/);
  for (const secret of ['SECRET TITLE', 'SHOULD NOT SHOW', 'cur', 'mem_', 'lesson', 'employee']) assert.equal(a.textContent.includes(secret), false, `${secret} is not shown`);
  assert.deepEqual(buttons(row('cur')).map(b => b.textContent), ['查看', '有用', '不适用于这里', '这条错了', '已过时']);
  assert.deepEqual(buttons(row('chg')).map(b => b.textContent), ['查看'], 'changed: view only, no feedback on an old revision');
  assert.deepEqual(buttons(row('arc')).map(b => b.textContent), ['查看']);
  assert.deepEqual(buttons(row('res')).map(b => b.textContent), [], 'restricted: no actions');
  assert.deepEqual(buttons(row('gone')).map(b => b.textContent), []);
  await find(row('cur'), '查看').fire('click');
  assert.deepEqual({ ...f.events.at(-1).detail }, { id: 'cur', revision: 1 });
  f.M.render(a, entry, { taskID: 'T', english: false }); await tick();
  assert.equal(f.requests.length, 1, 'cached results are reused');
});

test('long lists stay collapsed and resolve at most 64 references per request', async () => {
  const f = barFixture((url, body) => resolved(body.refs.map(ref => ({ ...ref, state: 'current', title: `T ${ref.id}`, scope: 'project', kind: 'lesson', verification: 'recorded' }))));
  const entry = f.M.create();
  f.M.collect(entry, 'memory_recalled', JSON.stringify(Array.from({ length: 100 }, (_, i) => ({ id: `m${i}`, revision: 1 }))));
  const bar = new El(); f.M.render(bar, entry, { taskID: 'T', english: true });
  await buttons(bar)[0].fire('click'); await tick();
  assert.equal(all(bar).filter(n => n.tagName === 'li').length, 8);
  assert.equal(f.requests.length, 1); assert.equal(f.requests[0].body.refs.length, 8, 'only visible rows are resolved');
  const more = find(bar, 'Show 92 more'); assert.equal(more.getAttribute('aria-expanded'), 'false');
  await more.fire('click'); await tick();
  assert.equal(all(bar).filter(n => n.tagName === 'li').length, 100);
  assert.deepEqual(f.requests.slice(1).map(r => r.body.refs.length), [64, 28], 'batches of at most 64, without re-requesting resolved rows');
  assert.equal(find(bar, 'Show fewer').getAttribute('aria-expanded'), 'true');
});

test('resolution failure offers a retry instead of retrying forever', async () => {
  let fail = true;
  const f = barFixture(() => fail ? reply({ error: 'unavailable' }, 503) : resolved([{ id: 'a', revision: 1, state: 'current', title: 'Alpha', scope: 'global', kind: 'preference', verification: 'validated' }]));
  const entry = f.M.create(); f.M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'a', revision: 1 }]));
  const bar = new El(); f.M.render(bar, entry, { taskID: 'T', english: true });
  await buttons(bar)[0].fire('click'); await tick();
  assert.match(bar.textContent, /Could not load this memory's title/);
  for (let i = 0; i < 3; i++) { f.M.render(bar, entry, { taskID: 'T', english: true }); await tick(); }
  assert.equal(f.requests.length, 1, 'no automatic retry loop');
  fail = false; await find(bar, 'Retry').fire('click'); await tick();
  assert.equal(f.requests.length, 2); assert.match(bar.textContent, /Alpha/); assert.match(bar.textContent, /My global preferences/); assert.match(bar.textContent, /Preference/);
});

test('feedback is idempotent per request_id, never double-sent, and guides correction or archive review', async () => {
  const responses = [];
  const f = barFixture((url, body) => url === '/api/memories/resolve' ? resolved([{ id: 'm', revision: 2, state: 'current', title: 'Deploy rule', scope: 'project', kind: 'rule', verification: 'recorded' }]) : responses.shift()(body));
  const entry = f.M.create(); f.M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'm', revision: 2 }]));
  const bar = new El(); f.M.render(bar, entry, { taskID: 'T', english: false });
  await buttons(bar)[0].fire('click'); await tick();
  let release; responses.push(() => new Promise(done => { release = () => done(reply({ ok: true, id: 'm', revision: 2, type: 'helpful', applied: true, helpful_count: 3, next_action: 'none' })); }));
  const helpful = find(bar, '有用'); helpful.fire('click'); await tick(1); await find(bar, '有用').fire('click');
  const posts = () => f.requests.filter(r => r.url.endsWith('/feedback'));
  assert.equal(posts().length, 1, 'double click sends once'); assert.equal(find(bar, '有用').disabled, true); assert.match(bar.textContent, /正在提交…/);
  const body = posts()[0].body; assert.equal(posts()[0].url, '/api/memories/m/feedback');
  assert.deepEqual({ project: body.project_id, task: body.task_id, revision: body.revision, type: body.type }, { project: 'P', task: 'T', revision: 2, type: 'helpful' });
  assert.match(body.request_id, /^[A-Za-z0-9_.:-]{1,128}$/);
  release(); await tick();
  assert.match(bar.textContent, /已记为有用（共 3 次）/);
  responses.push(() => reply({}, 503)); await find(bar, '不适用于这里').fire('click'); await tick();
  assert.match(bar.textContent, /反馈结果未确认，可以重试（不会重复计数）/); assert.equal(find(bar, '不适用于这里').disabled, false);
  responses.push(() => reply({ ok: true, type: 'not_applicable', applied: false, next_action: 'none' })); await find(bar, '不适用于这里').fire('click'); await tick();
  const notApplicable = posts().filter(p => p.body.type === 'not_applicable');
  assert.equal(notApplicable[0].body.request_id, notApplicable[1].body.request_id, 'a retry reuses the same request_id');
  assert.match(bar.textContent, /此前已记录过这条反馈，未重复计数/);
  responses.push(() => reply({ ok: true, type: 'incorrect', applied: true, next_action: 'correct' })); await find(bar, '这条错了').fire('click'); await tick();
  assert.match(bar.textContent, /已记录“这条错了”，记忆尚未修改/);
  await find(bar, '去修正').fire('click'); assert.deepEqual({ ...f.events.at(-1).detail }, { id: 'm', revision: 2, intent: 'correct' });
  responses.push(() => reply({ ok: true, type: 'outdated', applied: true, next_action: 'review_archive' })); await find(bar, '已过时').fire('click'); await tick();
  await find(bar, '去审校归档').fire('click'); assert.equal(f.events.at(-1).detail.intent, 'archive');
});

test('409 and 404 feedback outcomes stay visible after the row re-resolves to changed, archived or unavailable', async () => {
  const states = { m: { state: 'current' }, a: { state: 'current' }, g: { state: 'current' } }, responses = { m: reply({ code: 'conflict', reason: 'revision_mismatch', current_revision: 5 }, 409), a: reply({ code: 'conflict', reason: 'inactive', current_revision: 2 }, 409), g: reply({ error: 'memory not found' }, 404) };
  const f = barFixture((url, body) => url === '/api/memories/resolve' ? resolved(body.refs.map(ref => ({ ...ref, title: `Rule ${ref.id}`, scope: 'project', kind: 'rule', verification: 'recorded', ...states[ref.id] }))) : responses[url.split('/')[3]]);
  const entry = f.M.create(); f.M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'm', revision: 2 }, { id: 'a', revision: 2 }, { id: 'g', revision: 1 }]));
  const bar = new El(), rows = () => all(bar).filter(n => n.tagName === 'li');
  f.M.render(bar, entry, { taskID: 'T', english: true }); await buttons(bar)[0].fire('click'); await tick();
  // The backend's truth after each failure: m has a newer version, a was archived, g is gone.
  states.m = { state: 'changed', current_revision: 5, current_verification: 'recorded' }; states.a = { state: 'archived', current_revision: 2 };
  await find(rows()[0], 'Useful').fire('click'); await tick();
  await find(rows()[1], 'Not for this').fire('click'); await tick();
  await find(rows()[2], 'This is wrong').fire('click'); await tick();
  const [m, a, g] = rows();
  assert.match(m.textContent, /Provided r2; now r5/, 'the 409 re-resolved the row to changed');
  assert.match(m.textContent, /This memory changed to r5; feedback was not sent\. View the latest version first\./);
  assert.deepEqual(buttons(m).map(b => b.textContent), ['View'], 'no feedback buttons on a changed row');
  assert.ok(a.classList.contains('is-archived')); assert.match(a.textContent, /This memory is archived; feedback was not sent\./);
  assert.match(g.textContent, /This reference is no longer available/); assert.match(g.textContent, /This reference is no longer available; feedback was not sent\./);
  assert.equal(g.textContent.includes('Rule g'), false, 'an unavailable row still hides its title');
  const resolves = f.requests.filter(r => r.url === '/api/memories/resolve').length, sent = f.requests.length - resolves;
  assert.equal(sent, 3, 'each feedback was sent exactly once');
  f.M.render(bar, entry, { taskID: 'T', english: true }); await tick();
  assert.equal(f.requests.length - f.requests.filter(r => r.url === '/api/memories/resolve').length, 3, 'nothing is resent on re-render');
});

test('reset() drops cached titles so the next render re-checks permission and state', async () => {
  let state = 'current';
  const f = barFixture((url, body) => resolved(body.refs.map(ref => ({ ...ref, state, title: 'Cross-project title', scope: 'employee', kind: 'lesson', verification: 'recorded' }))));
  const entry = f.M.create(); f.M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'x', revision: 1 }]));
  const bar = new El(); f.M.render(bar, entry, { taskID: 'T', english: true }); await buttons(bar)[0].fire('click'); await tick();
  assert.match(bar.textContent, /Cross-project title/);
  state = 'restricted'; f.M.render(bar, entry, { taskID: 'T', english: true }); await tick();
  assert.match(bar.textContent, /Cross-project title/, 'within the TTL the cache is reused');
  f.M.reset(); f.M.render(bar, entry, { taskID: 'T', english: true }); await tick();
  assert.equal(f.requests.length, 2); assert.equal(bar.textContent.includes('Cross-project title'), false, 'after reset a downgraded policy hides the title at once');
});

test('tightening the policy clears expanded chat and member bars at once; a late old resolve never refills a title', async () => {
  const f = load(['dom.js', 'memory-labels.js', 'memory-writes.js', 'memory-project.js', 'memory-bar.js', 'activity.js']), M = f.window.BotsTeamMemoryBar, pending = [], puts = [];
  const row = (ref, state, title) => ({ ...ref, state, title, scope: 'employee', kind: 'lesson', verification: 'recorded' });
  M.configure({ project: () => 'P', api: (url, o) => new Promise(done => pending.push({ refs: o.body.refs, answer: (state, title) => done(resolved(o.body.refs.map(ref => row(ref, state, title)))) })) });
  const settle = async (state, title) => { await tick(); pending.shift().answer(state, title); await tick(); };
  const Privacy = new f.window.BotsTeamMemoryProject.Privacy({ project: () => 'P', english: () => true, api: async (url, o = {}) => o.method === 'PUT' ? puts.shift() : reply({ project_id: 'P', cross_project: 'ref_only', revision: 2, defaulted: false }) });
  Privacy.mount(new El()); await Privacy.load();
  // Chat reply bar and a member activity bar for the same turn, both expanded.
  const entry = M.create(); M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'x', revision: 1 }]));
  const chat = new El(); M.render(chat, entry, { taskID: 'T', english: true }); await buttons(chat)[0].fire('click');
  const P = new f.window.BotsTeamActivity.Projection(), trace = new El(), view = () => P.render(trace, 'T', 'r1', { english: true, status: 'completed' });
  P.ingest({ id: 1, task_id: 'T', run_id: 'r1', type: 'memory_recalled', payload: JSON.stringify([{ id: 'x', revision: 1 }]) }); view();
  const member = all(trace).find(n => n.classList.contains('memory-bar')); await buttons(member)[0].fire('click'); await tick();
  assert.equal(pending.length, 1, 'both bars share one in-flight resolve');
  // The old-policy reply is delayed; the user switches to off before it lands.
  puts.push(reply({ project_id: 'P', cross_project: 'off', revision: 3, defaulted: false }));
  Privacy.inputs.get('off').checked = true; await Privacy.inputs.get('off').fire('change'); await tick();
  assert.equal(pending.length, 2, 'expanded bars re-resolve at once, without waiting for an outer render or the TTL');
  for (const bar of [chat, member]) assert.match(bar.textContent, /Loading title…/);
  await settle('current', 'Old cross-project title');
  for (const bar of [chat, member]) { assert.equal(bar.textContent.includes('Old cross-project title'), false, 'the stale reply is dropped'); assert.match(bar.textContent, /Loading title…/); }
  await settle('restricted', 'SECRET');
  for (const bar of [chat, member]) { assert.match(bar.textContent, /other project/i); assert.equal(/SECRET|Old cross-project/.test(bar.textContent), false, 'the new request kept its callbacks'); }
  const stamp = trace._activityStamp; M.reset(); view();
  assert.notEqual(trace._activityStamp, stamp, 'the activity signature follows the memory cache epoch');
  await settle('restricted', 'SECRET');
  // A 409 whose reload succeeds also means the policy changed elsewhere: drop titles again.
  puts.push(reply({ code: 'conflict', reason: 'revision_mismatch' }, 409));
  Privacy.inputs.get('summary').checked = true; await Privacy.inputs.get('summary').fire('change'); await tick();
  assert.equal(pending.length, 1, 'the reloaded policy re-resolves the expanded bars'); assert.match(chat.textContent, /Loading title…/);
  await settle('restricted', 'SECRET');
  // Collapsed or detached bars are not re-resolved.
  await buttons(chat)[0].fire('click'); trace.replaceChildren(); member.isConnected = false; M.reset(); await tick();
  assert.equal(pending.length, 0);
});

test('chat replies get one bar below the reply, hidden when nothing was provided, without DOM churn', () => {
  const f = load(['memory-labels.js', 'memory-bar.js']), M = f.window.BotsTeamMemoryBar;
  const card = new El('article'), summary = new El(), recovery = new El(), actions = new El();
  card.append(summary, recovery, actions);
  const ref = { card, recoveryActions: recovery, actions };
  M.attach(ref, null, { taskID: 'T' }); assert.equal(ref.memoryBar, undefined);
  const entry = M.create(); M.collect(entry, 'memory_recorded', JSON.stringify({ id: 'n', revision: 1 }));
  M.attach(ref, entry, { taskID: 'T', english: false });
  assert.equal(card.children.indexOf(ref.memoryBar), 1, 'after the reply, before the card actions');
  assert.match(ref.memoryBar.textContent, /本轮记忆 · 新记住 1/);
  const header = ref.memoryBar.children[0]; M.attach(ref, entry, { taskID: 'T', english: false });
  assert.equal(ref.memoryBar.children[0], header, 'unchanged bar is not rebuilt every frame');
  M.attach(ref, M.create(), { taskID: 'T' }); assert.equal(ref.memoryBar.hidden, true);
});

test('activity projection keeps one memory entry per Run and a memoized turn-level view for the reply card', () => {
  const f = load(['dom.js', 'memory-labels.js', 'memory-bar.js', 'activity.js']), P = new f.window.BotsTeamActivity.Projection();
  P.ingest({ id: 1, task_id: 'T', run_id: 'r1', ...boundary({ round: 1, packed_bytes: 10, core: [{ id: 'h', revision: 1, representation: 'full' }], references: [], overflow: [] }) });
  P.ingest({ id: 2, task_id: 'T', run_id: 'r1', type: 'memory_recalled', payload: JSON.stringify([{ id: 'h', revision: 1 }, { id: 'r', revision: 1 }]) });
  P.ingest({ id: 3, task_id: 'T', run_id: '', type: 'memory_recorded', payload: JSON.stringify({ kind: 'memory', id: 'n', revision: 1 }) });
  P.ingest({ id: 3, task_id: 'T', run_id: '', type: 'memory_recorded', payload: JSON.stringify({ kind: 'memory', id: 'n', revision: 1 }) });
  assert.equal(P.tasks.get('T').runs.get('r1').entries.filter(e => e.kind === 'memory').length, 1);
  const view = P.memory('T'); assert.deepEqual({ ...f.window.BotsTeamMemoryBar.counts(view) }, { handbook: 1, employee: 0, references: 1, recorded: 1, forgotten: 0, overflow: 0 });
  assert.equal(P.memory('T'), view, 'memoized while nothing changed');
  P.ingest({ id: 4, task_id: 'T', run_id: 'r2', type: 'memory_recalled', payload: JSON.stringify([{ id: 'z', revision: 1 }]) });
  assert.notEqual(P.memory('T'), view); assert.equal(P.memory('missing'), null);
  P.clear(); assert.equal(P.memory('T'), null);
});

// ---------- P0-2: honest write results ----------
test('write outcomes distinguish all five server codes and every conflict reason', () => {
  const W = load(['memory-writes.js']).window.BotsTeamMemoryWrites, name = id => id === 'bot_t' ? '测试' : '';
  const o = (status, data, en = false) => W.outcome({ ok: status < 400, status, data }, en, name);
  assert.equal(o(201, { code: 'created', revision: 1 }).message, '已创建新记录（r1）。');
  assert.match(o(201, { code: 'replaced', change_type: 'content', revision: 1 }).message, /已替换为新版本（r1），原记录已归档/);
  assert.equal(o(200, { code: 'replaced', change_type: 'metadata', revision: 4 }).message, '已更新为 r4（正文不变）。');
  assert.equal(o(200, { code: 'unchanged' }).message, '与当前版本完全相同，没有做任何修改。');
  assert.match(o(200, { code: 'duplicate_archived' }).message, /没有新建，也没有重新启用/);
  assert.equal(o(200, {}).code, 'error', 'a 200 without a result code is never shown as success');
  const conflict = o(409, { code: 'conflict', reason: 'revision_mismatch', current_revision: 4, editor: { type: 'bot', employee_id: 'bot_t' } });
  assert.equal(conflict.code, 'conflict'); assert.equal(conflict.message, '保存未生效：这条记录已在 r4 被Bot「测试」修改。你的输入已保留。');
  assert.match(o(409, { reason: 'revision_mismatch', current_revision: 2, editor: { type: 'user' } }).message, /被你（在别处）修改/);
  assert.match(o(409, { reason: 'revision_mismatch' }).message, /已被他人修改/, 'no editor is invented');
  assert.match(o(409, { reason: 'core_limit', limit: 8 }).message, /项目手册已满（8 条）/);
  assert.equal(o(409, { reason: 'core_limit' }).message, '保存未生效：项目手册已满。请先移出一条，或改写现有条目。你的输入已保留。', 'no limit is invented when the server omits it');
  assert.match(o(409, { reason: 'duplicate_target' }).message, /原记录保持不变/);
  assert.match(o(409, { reason: 'inactive' }).message, /已归档或停用/);
  assert.match(o(409, { reason: 'core_limit', limit: 8 }, true).message, /handbook is full \(8 items\)\. Remove one or rewrite an existing item first\. Your input is kept\./);
  assert.match(o(400, { error: 'invalid kind' }).message, /操作失败：invalid kind/);
});

test('an unchanged text is a same-ID metadata update with only the changed fields; text changes replace', () => {
  const W = load(['memory-writes.js']).window.BotsTeamMemoryWrites;
  const original = { id: 'm/1', project_id: 'P', revision: 3, title: 'T', content: 'C', kind: 'lesson', aliases: ['a', 'b'] };
  const form = over => ({ title: 'T', content: 'C', evidence: '', aliases: 'a\nb', kind: 'lesson', confirm: false, ...over });
  assert.deepEqual(JSON.parse(JSON.stringify(W.plan(original, form({ kind: 'rule' })))), { kind: 'metadata', url: '/api/memories/m%2F1/metadata', body: { project_id: 'P', expected_revision: 3, kind: 'rule' } });
  assert.deepEqual(JSON.parse(JSON.stringify(W.plan(original, form({ aliases: '' })).body)), { project_id: 'P', expected_revision: 3, aliases: [] }, 'empty aliases clear explicitly');
  assert.deepEqual(JSON.parse(JSON.stringify(W.plan(original, form({ aliases: ' b \n a ' })).body)).aliases, ['b', 'a']);
  assert.deepEqual(JSON.parse(JSON.stringify(W.plan(original, form({ title: 'New', evidence: 'checked', confirm: true })).body)), { project_id: 'P', expected_revision: 3, title: 'New', evidence: 'checked', confirm: true });
  assert.equal(W.plan(original, form({ content: 'C2' })).kind, 'content');
  assert.equal(W.plan(null, form()).kind, 'content');
});

function managerFixture(handler, language = 'zh', project = () => ({ id: 'P' })) {
  const f = load(['memory-labels.js', 'memory-writes.js', 'memory-project.js', 'knowledge.js']), requests = [];
  const api = async (url, options = {}) => { requests.push({ url, method: options.method || 'GET', body: options.body && JSON.parse(JSON.stringify(options.body)) }); return handler(url, options.method || 'GET', options.body); };
  const manager = new f.window.BotsTeamKnowledge(api, project, () => [{ id: 'bot_t', name: '测试' }], () => language);
  return { ...f, manager, requests, writes: () => requests.filter(r => r.method !== 'GET') };
}
const memory = { id: 'm1', project_id: 'P', scope: 'project', kind: 'lesson', verification: 'recorded', revision: 3, source: 'bot', title: 'Build', content: 'npm run build', aliases: ['构建'] };
const defaults = (url, method) => url.startsWith('/api/memories?') ? reply([memory]) : url.includes('/memory-core') ? reply({ max_items: 8, budget_bytes: 2048, active_count: 0, last_boundary: null, items: [] }) : url.includes('/memory-policy') ? reply({ project_id: 'P', cross_project: 'ref_only', revision: 0, defaulted: true }) : null;

test('memory manager: metadata-only edits PATCH with the observed revision; unchanged, duplicate and core-limit results are explicit', async () => {
  const results = [];
  const f = managerFixture((url, method) => defaults(url, method) || results.shift());
  await f.manager.refresh(); await tick();
  await find(f.manager.items.children[0], '修正').fire('click');
  f.manager.setKind('rule');
  results.push(reply({ ...memory, revision: 4, kind: 'rule', code: 'replaced', changed: true, change_type: 'metadata' }));
  await f.manager.create(); await tick();
  const patch = f.writes()[0];
  assert.equal(patch.method, 'PATCH'); assert.equal(patch.url, '/api/memories/m1/metadata');
  assert.deepEqual(patch.body, { project_id: 'P', expected_revision: 3, kind: 'rule', confirm: true });
  assert.equal(f.manager.feedback.textContent, '已更新为 r4（正文不变）。');
  assert.equal(f.manager.replacement, null);
  f.manager.title.value = 'Same'; f.manager.content.value = 'Same body';
  results.push(reply({ ...memory, code: 'duplicate_archived', verification: 'stale' }));
  await f.manager.create(); await tick();
  assert.match(f.manager.feedback.textContent, /与一条已归档的记录相同/); assert.equal(f.manager.content.value, 'Same body', 'a duplicate keeps the input for rewriting');
  assert.equal(f.writes().at(-1).method, 'POST'); assert.equal(f.writes().at(-1).body.confirm, true, 'a text save keeps “✓ confirmed by you” even if the server routes it to a metadata update');
  results.push(reply({ ...memory, code: 'unchanged' }));
  await f.manager.create(); await tick();
  assert.equal(f.manager.feedback.textContent, '与当前版本完全相同，没有做任何修改。');
  f.manager.title.value = 'Nine'; f.manager.content.value = 'ninth'; f.manager.core.checked = true; await f.manager.core.fire('change');
  results.push(reply({ code: 'conflict', reason: 'core_limit', error: 'memory conflict: core_limit' }, 409));
  await f.manager.create(); await tick();
  assert.match(f.manager.feedback.textContent, /项目手册已满/); assert.equal(f.manager.content.value, 'ninth');
  assert.deepEqual(buttons(f.manager.conflict).map(b => b.textContent), ['查看项目手册', '放弃']);
  const posts = f.writes().filter(w => w.method === 'POST'); assert.equal(posts.at(-1).body.kind, 'core');
  await find(f.manager.conflict, '放弃').fire('click'); assert.equal(f.manager.content.value, ''); assert.equal(f.manager.conflict.hidden, true);
});

test('pinning to and removing from the handbook are CAS metadata updates with honest results', async () => {
  const results = [];
  const f = managerFixture((url, method) => defaults(url, method) || results.shift(), 'en');
  await f.manager.refresh(); await tick();
  results.push(reply({ code: 'conflict', reason: 'core_limit' }, 409));
  await find(f.manager.items.children[0], 'Confirm and add to handbook').fire('click'); await tick();
  assert.deepEqual(f.writes()[0].body, { project_id: 'P', expected_revision: 3, kind: 'core', confirm: true });
  assert.match(f.manager.feedback.textContent, /handbook is full/);
  assert.equal(find(f.manager.items.children[0], 'Confirm and add to handbook').disabled, false, 'buttons come back after a conflict');
  const core = { ...memory, kind: 'core', verification: 'validated', revision: 7 };
  f.manager.items.replaceChildren(f.manager.card(core, f.manager.generation));
  results.push(reply({ ...core, kind: 'lesson', revision: 8, code: 'replaced', change_type: 'metadata' }));
  await find(f.manager.items.children[0], 'Remove from handbook').fire('click'); await tick();
  assert.deepEqual(f.writes()[1].body, { project_id: 'P', expected_revision: 7, kind: 'lesson' }, 'removal never needs or sends confirm');
});

test('confirmed review, pin and save changes drop the chat bar cache; conflicts and no-ops keep it', async () => {
  const results = [];
  const f = managerFixture((url, method) => defaults(url, method) || results.shift(), 'en');
  let resets = 0; f.window.BotsTeamMemoryBar = { reset: () => { resets++; } };
  await f.manager.refresh(); await tick();
  results.push(reply({ code: 'conflict', reason: 'core_limit' }, 409));
  await find(f.manager.items.children[0], 'Confirm and add to handbook').fire('click'); await tick();
  assert.equal(resets, 0, 'a rejected pin changes nothing');
  results.push(reply({ ...memory, kind: 'core', verification: 'validated', revision: 4, code: 'replaced', change_type: 'metadata' }));
  await find(f.manager.items.children[0], 'Confirm and add to handbook').fire('click'); await tick();
  assert.equal(resets, 1, 'pin');
  results.push(reply({ ...memory, verification: 'stale', revision: 4, code: 'replaced', change_type: 'verification' }));
  await find(f.manager.items.children[0], 'Archive').fire('click'); await tick();
  assert.equal(resets, 2, 'archive (“review for archiving” from the chat bar)'); assert.match(f.manager.feedback.textContent, /Archived: no longer provided to Bots/);
  await find(f.manager.items.children[0], 'Correct').fire('click'); f.manager.content.value = 'npm run build -- --prod';
  results.push(reply({ ...memory, id: 'm2', revision: 1, code: 'replaced', change_type: 'content' }));
  await f.manager.create(); await tick();
  assert.equal(resets, 3, 'correction (“correct it” from the chat bar)'); assert.equal(f.writes().at(-1).body.confirm, true);
  f.manager.title.value = 'T'; f.manager.content.value = 'same';
  results.push(reply({ ...memory, code: 'unchanged' })); await f.manager.create(); await tick();
  assert.equal(resets, 3, 'an unchanged save keeps the cache');
});

test('app wiring: only the latest reply gets the bar and live memory_* events schedule a render', () => {
  // Behaviour is exercised end to end in web-regression ("live memory_* events re-render the reply card…").
  const app = web('app.js');
  assert.match(app, /window\.BotsTeamMemoryBar\?\.attach\(ref,entry\.latest\?activityProjection\?\.memory\(task\.id\):null,/);
  assert.doesNotMatch(app, /if\(entry\.latest\)window\.BotsTeamMemoryBar/);
  assert.match(app, /ev\.type\.startsWith\("memory_"\)\|\|terminal\)scheduleTimelineRender\(\)/);
});

test('a late “edit on top of latest” reply never retargets another record, project or discarded edit', async () => {
  const other = { ...memory, id: 'm2', revision: 6, title: 'Deploy', content: 'make deploy', aliases: [] };
  let project = { id: 'P' }, pending = [];
  const f = managerFixture((url, method) => {
    if (url.startsWith('/api/memories?')) return reply([memory, other]);
    if (url.startsWith('/api/memories/m1?')) return new Promise(done => pending.push(() => done(reply({ ...memory, revision: 5, title: 'Build (latest)' })))); // delayed latest()
    if (method === 'POST' && url === '/api/memories') return reply({ code: 'conflict', reason: 'revision_mismatch', current_revision: 5 }, 409);
    return defaults(url, method) || reply({ error: 'unexpected' }, 500);
  }, 'zh', () => project);
  const conflictOnA = async () => {
    await f.manager.refresh(); await tick();
    await find(f.manager.items.children[0], '修正').fire('click'); f.manager.content.value = 'my draft for A';
    await f.manager.create(); await tick();
    assert.equal(f.manager.conflict.hidden, false); find(f.manager.conflict, '基于最新再改').fire('click'); await tick(1);
    assert.equal(pending.length, 1, 'latest() is in flight');
  };
  // 1. Meanwhile the user starts correcting B.
  await conflictOnA();
  await find(f.manager.items.children[1], '修正').fire('click'); f.manager.content.value = 'my draft for B';
  pending.shift()(); await tick();
  assert.equal(f.manager.replacement.id, 'm2'); assert.equal(f.manager.replacement.revision, 6);
  assert.equal(f.manager.content.value, 'my draft for B'); assert.match(f.manager.replaceLabel.textContent, /Deploy \(r6\)/);
  const saved = f.writes().length; await f.manager.create(); await tick();
  assert.deepEqual([f.writes()[saved].body.replaces_id, f.writes()[saved].body.expected_revision], ['m2', 6], 'the next save still targets B');
  // 2. Meanwhile the project switches (app.js resets the manager).
  f.manager.clearForm(); await conflictOnA();
  project = { id: 'Q' }; f.manager.reset(); await f.manager.refresh(); await tick();
  pending.shift()(); await tick();
  assert.equal(f.manager.replacement, null, 'A is not re-selected in project Q'); assert.equal(f.manager.replaceLabel.textContent, '');
  // 3. Meanwhile the edit is discarded.
  project = { id: 'P' }; await conflictOnA();
  await find(f.manager.conflict, '放弃').fire('click'); f.manager.content.value = 'a brand new record';
  pending.shift()(); await tick();
  assert.equal(f.manager.replacement, null); assert.equal(f.manager.content.value, 'a brand new record');
  // Control: without interference the rebase applies and keeps the draft.
  f.manager.clearForm(); await conflictOnA();
  pending.shift()(); await tick();
  assert.equal(f.manager.replacement.id, 'm1'); assert.equal(f.manager.replacement.revision, 5); assert.equal(f.manager.content.value, 'my draft for A');
});

test('a save that returns after another edit began neither shows its conflict nor clears the new draft', async () => {
  const other = { ...memory, id: 'm2', revision: 6, title: 'Deploy', content: 'make deploy' };
  let release;
  const f = managerFixture((url, method) => url.startsWith('/api/memories?') ? reply([memory, other]) : method === 'POST' ? new Promise(done => { release = done; }) : defaults(url, method));
  await f.manager.refresh(); await tick();
  await find(f.manager.items.children[0], '修正').fire('click'); f.manager.content.value = 'A draft';
  const saving = f.manager.create(); await tick(1);
  await find(f.manager.items.children[1], '修正').fire('click'); f.manager.content.value = 'B draft';
  release(reply({ code: 'conflict', reason: 'revision_mismatch', current_revision: 4 }, 409)); await saving;
  assert.equal(f.manager.conflict.hidden, true, 'A’s conflict actions are not attached to B’s form');
  assert.equal(f.manager.replacement.id, 'm2'); assert.equal(f.manager.content.value, 'B draft');
});

test('memory detail only calls the source project deleted when the server confirmed it', async () => {
  const learned = { ...memory, id: 'e1', scope: 'employee', employee_id: 'bot_t', project_id: 'OLD' };
  let detail = learned, list = [learned];
  const f = managerFixture((url, method) => url.startsWith('/api/memories?') ? reply(list) : url.startsWith('/api/memories/e1?') ? reply(detail) : defaults(url, method));
  await f.manager.refresh(); await tick();
  assert.match(f.manager.items.textContent, /来源项目: 已删除或不可用的项目/, 'the list endpoint resolves names, so a missing one is confirmed');
  await f.manager.showReference('e1', 3); await tick();
  assert.doesNotMatch(f.manager.items.textContent, /已删除或不可用/, 'a detail reply without the name is not “deleted”');
  assert.match(f.manager.items.textContent, /npm run build/);
  detail = { ...learned, source_project_name: 'Website' }; await f.manager.showReference('e1', 3); await tick();
  assert.match(f.manager.items.textContent, /来源项目: Website/);
  detail = { ...learned, source_project_name: 'no-workspace' }; await f.manager.showReference('e1', 3); await tick();
  assert.match(f.manager.items.textContent, /来源项目: 无目录私聊/);
  detail = { ...learned, source_project_name: null }; await f.manager.showReference('e1', 3); await tick();
  assert.match(f.manager.items.textContent, /来源项目: 已删除或不可用的项目/, 'an explicit empty value is a confirmation');
});

// ---------- P0-3: handbook ----------
test('handbook shows 8 slots, byte usage (not tokens) and each item\'s real delivery state', async () => {
  const f = load(['memory-labels.js', 'memory-writes.js', 'memory-project.js']), requests = [];
  let core = { project_id: 'P', max_items: 8, budget_bytes: 2048, active_count: 6, last_boundary: { task_id: 'T', run_id: 'R', round: 1, packed_bytes: 1860 }, items: [
    { id: 'a', revision: 3, title: 'Build', delivery: 'full', provided_revision: 3 }, { id: 'b', revision: 2, title: 'Deploy', delivery: 'card', provided_revision: 2 },
    { id: 'c', revision: 1, title: 'Paths', delivery: 'ref_only', provided_revision: 1 }, { id: 'd', revision: 4, title: 'Tests', delivery: 'pending', provided_revision: 2 },
    { id: 'e', revision: 1, title: 'Long', delivery: 'overflow', reason: 'byte_budget' }, { id: 'f', revision: 1, title: 'Legacy', delivery: 'unknown' }] };
  const H = new f.window.BotsTeamMemoryProject.Handbook({ project: () => 'P', english: () => false, api: async (url, o = {}) => { requests.push({ url, method: o.method, body: o.body && JSON.parse(JSON.stringify(o.body)) }); return url.includes('/memory-core') ? reply(core) : reply({ code: 'replaced', change_type: 'metadata', revision: 2 }); } });
  const root = new El(); H.mount(root); await H.load();
  assert.equal(requests[0].url, '/api/projects/P/memory-core');
  const slots = all(root).filter(n => n.tagName === 'li');
  assert.equal(slots.length, 8); assert.equal(slots.filter(s => s.classList.contains('is-empty')).length, 2);
  assert.match(root.textContent, /上次送达占用 1860 \/ 2048 字节（按字节计，不是 Token）/); assert.match(root.textContent, /已用格位 6 \/ 8/);
  const meter = all(root).find(n => n.getAttribute('role') === 'meter'); assert.equal(meter.getAttribute('aria-valuenow'), '1860'); assert.equal(meter.getAttribute('aria-valuemax'), '2048');
  const text = id => slots[['a', 'b', 'c', 'd', 'e', 'f'].indexOf(id)].textContent;
  assert.match(text('a'), /已提供全文/); assert.match(text('b'), /仅提供一句话结论/); assert.match(text('c'), /仅提示存在/);
  assert.match(text('d'), /待下次对话送达（上次提供 r2）/); assert.match(text('e'), /未能放入：超出 2048 字节预算/); assert.match(text('f'), /尚无可靠送达记录/);
  assert.match(root.textContent, /有条目超出 2048 字节预算/);
  assert.doesNotMatch(root.textContent, /token(?!）)/i);
  await find(slots[0], '移出手册').fire('click'); await tick();
  assert.deepEqual(requests.find(r => r.method === 'PATCH').body, { project_id: 'P', expected_revision: 3, kind: 'lesson' });
  core = { ...core, active_count: 9, last_boundary: null, items: Array.from({ length: 9 }, (_, i) => ({ id: `x${i}`, revision: 1, title: `Fact ${i}`, delivery: i === 8 ? 'overflow' : 'unknown', ...(i === 8 ? { reason: 'slot_limit' } : {}) })) };
  await H.load();
  assert.match(root.textContent, /已超过 8 条：多出的 1 条不会送达/); assert.match(root.textContent, /未能放入：超出 8 个格位/);
  assert.match(root.textContent, /尚无送达记录/);
  core = { ...core, active_count: 8, items: core.items.slice(0, 8) }; await H.load();
  assert.match(root.textContent, /手册已满：新增前请先移出一条，或改写现有条目/);
});

test('handbook load failures offer a retry and ignore late responses after a project switch', async () => {
  const f = load(['memory-labels.js', 'memory-writes.js', 'memory-project.js']); let project = 'A', release;
  const H = new f.window.BotsTeamMemoryProject.Handbook({ project: () => project, english: () => true, api: async url => url.includes('/A/') ? new Promise(done => { release = done; }) : reply({ error: 'down' }, 503) });
  const root = new El(); H.mount(root);
  const late = H.load(); project = 'B'; await H.load();
  assert.match(root.textContent, /Could not load the handbook: down/); assert.ok(find(root, 'Retry'));
  release(reply({ max_items: 8, budget_bytes: 2048, active_count: 1, items: [{ id: 'a', revision: 1, title: 'A secret', delivery: 'full' }] })); await late;
  assert.equal(root.textContent.includes('A secret'), false);
});

// ---------- P0-4: privacy ----------
test('cross-project privacy offers three honest modes with CAS saving and 409 reload', async () => {
  const f = load(['memory-labels.js', 'memory-writes.js', 'memory-project.js']), requests = [], responses = [];
  let policy = { project_id: 'P', cross_project: 'ref_only', revision: 0, defaulted: true };
  const P = new f.window.BotsTeamMemoryProject.Privacy({ project: () => 'P', english: () => false, api: async (url, o = {}) => { requests.push({ url, method: o.method, body: o.body && JSON.parse(JSON.stringify(o.body)) }); return o.method === 'PUT' ? responses.shift() : reply(policy); } });
  const root = new El(); P.mount(root); await P.load();
  const radios = all(root).filter(n => n.tagName === 'input');
  assert.deepEqual(radios.map(r => r.value), ['off', 'ref_only', 'summary']); assert.deepEqual(radios.map(r => r.checked), [false, true, false]);
  assert.match(root.textContent, /仅提示存在（默认）/);
  assert.match(root.textContent, /Bot 主动检索时仍能读取它自己在其他项目的经验原文——这只限制自动注入，不是严格隔离/);
  assert.match(root.textContent, /需要严格隔离时选这个/); assert.match(root.textContent, /一句话结论（最多 120 字）/);
  assert.match(root.textContent, /只对之后新开始的运行生效；已经进入聊天历史、模型上下文或正在进行的运行中的内容不会被撤回/);
  responses.push(reply({ project_id: 'P', cross_project: 'off', revision: 1, defaulted: false }));
  radios[0].checked = true; await radios[0].fire('change'); await tick();
  assert.deepEqual(requests.find(r => r.method === 'PUT'), { url: '/api/projects/P/memory-policy', method: 'PUT', body: { cross_project: 'off', expected_revision: 0 } });
  assert.match(root.textContent, /已保存为「关闭」，只对之后新开始的运行生效/); assert.equal(radios[0].checked, true);
  policy = { project_id: 'P', cross_project: 'ref_only', revision: 2, defaulted: false };
  responses.push(reply({ code: 'conflict', reason: 'revision_mismatch' }, 409));
  radios[2].checked = true; await radios[2].fire('change'); await tick();
  assert.equal(requests.filter(r => r.method === 'PUT').at(-1).body.expected_revision, 1);
  assert.match(root.textContent, /设置已在别处被修改，已重新读取当前值；你的选择未保存/);
  assert.deepEqual(radios.map(r => r.checked), [false, true, false], 'the reloaded value is shown, not the unsaved choice');
  assert.equal(requests.filter(r => r.method === 'PUT').length, 2, 'no automatic retry');
  responses.push(reply({ error: 'invalid memory policy' }, 400));
  radios[2].checked = true; await radios[2].fire('change'); await tick();
  assert.match(root.textContent, /保存失败，设置未改变/); assert.deepEqual(radios.map(r => r.checked), [false, true, false]);
});

function privacyFixture(api, project = () => 'P') {
  const f = load(['memory-labels.js', 'memory-writes.js', 'memory-project.js']); let resets = 0;
  f.window.BotsTeamMemoryBar = { reset: () => { resets++; } };
  const P = new f.window.BotsTeamMemoryProject.Privacy({ project, english: () => false, api });
  const root = new El(); P.mount(root);
  return { P, root, radios: () => all(root).filter(n => n.tagName === 'input'), resets: () => resets };
}
test('a confirmed save drops chat titles even when a concurrent reload or project switch owns the form', async () => {
  let project = 'P', release; const server = { P: { cross_project: 'ref_only', revision: 3 }, Q: { cross_project: 'ref_only', revision: 1 } };
  const policy = id => reply({ project_id: id, ...server[id], defaulted: false });
  const f = privacyFixture(async (url, o = {}) => o.method === 'PUT' ? new Promise(done => { release = done; }) : policy(url.split('/')[3]), () => project);
  await f.P.load();
  f.radios()[0].checked = true; f.radios()[0].fire('change'); await tick(1);
  assert.ok(f.radios().every(r => r.disabled), 'locked while saving');
  await f.P.load(); // e.g. the memory view refreshed while the PUT was in flight
  release(reply({ project_id: 'P', cross_project: 'off', revision: 4, defaulted: false })); await tick();
  assert.equal(f.P.busy, false); assert.ok(f.radios().every(r => !r.disabled), 'the newer load owns the view and the radios stay usable');
  assert.deepEqual(f.radios().map(r => r.checked), [false, true, false], 'a stale save response does not overwrite the reloaded value');
  assert.equal(f.resets(), 1, 'form ownership moved, but the confirmed off still invalidates the chat cache');
  server.P = { cross_project: 'off', revision: 4 }; await f.P.load();
  assert.deepEqual(f.radios().map(r => r.checked), [true, false, false]); assert.equal(f.resets(), 1, 'a GET of the already-known revision does not reset again');
  f.radios()[2].checked = true; f.radios()[2].fire('change'); await tick(1);
  project = 'Q'; await f.P.load();
  release(reply({ project_id: 'P', cross_project: 'summary', revision: 5, defaulted: false })); await tick();
  assert.equal(f.P.busy, false); assert.ok(f.radios().every(r => !r.disabled)); assert.equal(f.P.policy.project_id, 'Q');
  assert.deepEqual(f.radios().map(r => r.checked), [false, true, false], 'P’s late reply never lands in Q’s form');
  assert.equal(f.resets(), 2, 'P’s confirmed change still drops P’s cached titles');
  // A plain GET that reveals a change made elsewhere invalidates too, even when it arrives late.
  server.Q = { cross_project: 'off', revision: 2 }; await f.P.load(); assert.equal(f.resets(), 3);
  let late; const api = f.P.o.api; f.P.o.api = async (url, o) => url.includes('/Q/') && !late ? new Promise(done => { late = done; }) : api(url, o);
  const stale = f.P.load(); await tick(1); f.P.o.api = api; await f.P.load(); // the newer load owns the form
  server.Q = { cross_project: 'summary', revision: 3 }; late(policy('Q')); await stale;
  assert.equal(f.resets(), 4, 'the late GET proves the server changed'); assert.deepEqual(f.radios().map(r => r.checked), [true, false, false], 'but it does not overwrite the newer form');
});

test('a concurrent reload cannot keep old titles in an expanded bar after a confirmed tightening', async () => {
  const f = load(['memory-labels.js', 'memory-writes.js', 'memory-project.js', 'memory-bar.js']), M = f.window.BotsTeamMemoryBar, pending = [];
  M.configure({ project: () => 'P', api: (url, o) => new Promise(done => pending.push(state => done(resolved(o.body.refs.map(ref => ({ ...ref, state, title: 'Old cross-project title', scope: 'employee', kind: 'lesson', verification: 'recorded' }))))) ) });
  let put; const P = new f.window.BotsTeamMemoryProject.Privacy({ project: () => 'P', english: () => true, api: async (url, o = {}) => o.method === 'PUT' ? new Promise(done => { put = done; }) : reply({ project_id: 'P', cross_project: 'summary', revision: 1, defaulted: false }) });
  P.mount(new El()); await P.load();
  const entry = M.create(); M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'x', revision: 1 }]));
  const bar = new El(); M.render(bar, entry, { taskID: 'T', english: true }); await buttons(bar)[0].fire('click'); await tick();
  assert.equal(pending.length, 1, 'old-policy resolve in flight');
  P.inputs.get('off').checked = true; P.inputs.get('off').fire('change'); await tick(1);
  await P.load(); // the view refreshed while the PUT was in flight
  put(reply({ project_id: 'P', cross_project: 'off', revision: 2, defaulted: false })); await tick();
  assert.equal(pending.length, 2, 'the expanded bar re-resolved at once'); assert.match(bar.textContent, /Loading title…/);
  pending.shift()('current'); await tick();
  assert.equal(bar.textContent.includes('Old cross-project title'), false, 'the old resolve never refills the title');
  pending.shift()('restricted'); await tick();
  assert.match(bar.textContent, /Experience from another project/); assert.equal(P.policy.cross_project, 'summary', 'the concurrent reload still owns the form');
});

test('a rebuilt privacy panel still notices a policy changed while it was gone', async () => {
  const f = load(['memory-labels.js', 'memory-writes.js', 'memory-project.js']); let resets = 0, server = { cross_project: 'summary', revision: 1 };
  f.window.BotsTeamMemoryBar = { reset: () => { resets++; } }; // stands for the module-level title cache, which outlives the panel
  const panel = () => { const P = new f.window.BotsTeamMemoryProject.Privacy({ project: () => 'P', english: () => false, api: async () => reply({ project_id: 'P', ...server, defaulted: false }) }); P.mount(new El()); return P; };
  await panel().load(); assert.equal(resets, 0, 'first sight is the baseline');
  server = { cross_project: 'off', revision: 2 }; // another client tightens P while the user is in another project
  const rebuilt = panel(); await rebuilt.load(); // project/language switch rebuilt the panel
  assert.equal(resets, 1, 'the new instance compares against the module-level baseline'); assert.equal(rebuilt.policy.cross_project, 'off');
  await panel().load(); assert.equal(resets, 1, 'an unchanged policy does not reset again');
});

test('late resolves never re-register a hidden or released bar; activity clear paths release bars at once', async () => {
  const f = load(['dom.js', 'memory-labels.js', 'memory-bar.js', 'activity.js']), M = f.window.BotsTeamMemoryBar, pending = [];
  M.configure({ project: () => 'P', api: (url, o) => new Promise(done => pending.push(() => done(resolved(o.body.refs.map(ref => ({ ...ref, state: 'current', title: 'Late title', scope: 'project', kind: 'lesson', verification: 'recorded' })))))) });
  const entry = M.create(); M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'x', revision: 1 }]));
  // Chat bar hidden while its resolve is still in flight.
  const ref = { card: new El('article') }; M.attach(ref, entry, { taskID: 'T' }); await buttons(ref.memoryBar)[0].fire('click'); await tick();
  assert.equal(M.mountedCount(), 1); assert.equal(pending.length, 1);
  M.attach(ref, M.create(), { taskID: 'T' }); const hiddenText = ref.memoryBar.textContent;
  pending.shift()(); await tick();
  assert.equal(M.mountedCount(), 0, 'the late callback does not re-register the hidden bar'); assert.equal(ref.memoryBar.textContent, hiddenText, 'nor redraw it');
  M.reset(); await tick(); assert.equal(pending.length, 0, 'a reset does not re-resolve a hidden bar');
  M.attach(ref, entry, { taskID: 'T' }); assert.equal(M.mountedCount(), 1, 'showing it again registers it again'); await tick(); pending.shift()(); await tick();
  assert.match(ref.memoryBar.textContent, /Late title/);
  // A bar collapsed while resolving is not redrawn or re-registered either.
  M.reset(); await tick(); await buttons(ref.memoryBar)[0].fire('click'); const header = ref.memoryBar.children[0];
  pending.shift()(); await tick(); assert.equal(M.mountedCount(), 0); assert.equal(ref.memoryBar.children[0], header, 'no pointless redraw');
  // Activity: each wholesale clear releases the bars it drops, with no later render.
  M.reset(); const P = new f.window.BotsTeamActivity.Projection(), ingest = (task, run, id) => P.ingest({ id, task_id: task, run_id: run, type: 'memory_recalled', payload: JSON.stringify([{ id: 'x', revision: 1 }]) });
  const expand = async root => { for (const bar of all(root).filter(n => n.classList.contains('memory-bar'))) await buttons(bar)[0].fire('click'); await tick(); while (pending.length) pending.shift()(); await tick(); };
  const trace = new El(), opts = { english: true, status: 'completed' };
  ingest('T', 'r1', 1); P.render(trace, 'T', 'r1', opts); await expand(trace); assert.equal(M.mountedCount(), 1);
  P.clear(); P.ingest({ id: 2, task_id: 'T', run_id: 'r1', type: 'task_completed', payload: '{}' }); P.render(trace, 'T', 'r1', opts);
  assert.equal(M.mountedCount(), 0, 'empty run view'); assert.equal(all(trace).filter(n => n.classList.contains('memory-bar')).length, 0, 'old memory bar removed even with identical render options');
  const task = new El(); ingest('A', 'r1', 3); ingest('A', 'r2', 4); P.renderTask(task, 'A', opts); await expand(task); assert.equal(M.mountedCount(), 2);
  ingest('B', 'r1', 5); P.renderTask(task, 'B', opts); assert.equal(M.mountedCount(), 0, 'task switch');
  await expand(task); assert.equal(M.mountedCount(), 1);
  P.tasks.get('B').runs.get('r1').entries.length = 0; ingest('B', 'r9', 6); P.renderTask(task, 'B', opts); assert.equal(M.mountedCount(), 0, 'a Run view removed');
  const chat = new El(); ingest('C', 'r1', 7); P.renderConversation(chat, [{ id: 'C', title: 'c', status: 'completed' }], opts); await expand(chat); assert.equal(M.mountedCount(), 1);
  P.renderConversation(chat, [], opts); assert.equal(M.mountedCount(), 0, 'a conversation turn removed');
});

test('expanded bars that left the page are released without waiting for a reset', async () => {
  const f = load(['dom.js', 'memory-labels.js', 'memory-bar.js', 'activity.js']), M = f.window.BotsTeamMemoryBar;
  M.configure({ project: () => 'P', api: async (url, o) => resolved(o.body.refs.map(ref => ({ ...ref, state: 'restricted' }))) });
  const entry = M.create(); M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'x', revision: 1 }]));
  const open = async () => { const bar = new El(); M.render(bar, entry, { taskID: 'T' }); await buttons(bar)[0].fire('click'); await tick(); return bar; };
  const bars = []; for (let i = 0; i < 5; i++) bars.push(await open());
  assert.equal(M.mountedCount(), 5);
  for (const bar of bars.slice(0, 4)) bar.isConnected = false; // e.g. the user switched conversations
  await open(); assert.equal(M.mountedCount(), 2, 'the next expand sweeps detached bars');
  const card = new El('article'), ref = { card }; M.attach(ref, entry, { taskID: 'T' }); await buttons(ref.memoryBar)[0].fire('click'); await tick();
  assert.equal(M.mountedCount(), 3);
  M.attach(ref, M.create(), { taskID: 'T' }); assert.equal(M.mountedCount(), 2, 'hiding a reply’s bar unregisters it');
  bars[4].isConnected = false; M.render(bars[4], entry, { taskID: 'T' }); await tick(); assert.equal(M.mountedCount(), 1, 'a re-render of a detached bar sweeps it too');
  // Member activity rows dropped by the projection are unregistered at once.
  const P = new f.window.BotsTeamActivity.Projection(), trace = new El(), view = () => P.render(trace, 'T', 'r1', { english: true, status: 'completed' });
  P.ingest({ id: 1, task_id: 'T', run_id: 'r1', type: 'memory_recalled', payload: JSON.stringify([{ id: 'x', revision: 1 }]) }); view();
  await buttons(all(trace).find(n => n.classList.contains('memory-bar')))[0].fire('click'); await tick();
  assert.equal(M.mountedCount(), 2);
  P.clear(); for (const [id, type] of [[2, 'tool_execution_start'], [3, 'tool_execution_end']]) P.ingest({ id, task_id: 'T', run_id: 'r1', type, payload: JSON.stringify({ toolCallId: 'c', toolName: 'read' }) }); view();
  assert.equal(M.mountedCount(), 1, 'the activity row left the projection and its bar was released');
});

test('privacy 409 recovery only claims a reload that succeeded; malformed success is not trusted; confirmed saves reset the chat cache', async () => {
  const gets = [], puts = [];
  const f = privacyFixture(async (url, o = {}) => o.method === 'PUT' ? puts.shift() : gets.shift());
  gets.push(reply({ project_id: 'P', cross_project: 'ref_only', revision: 1, defaulted: false })); await f.P.load();
  puts.push(reply({ code: 'conflict', reason: 'revision_mismatch' }, 409)); gets.push(reply({ error: 'store down' }, 503));
  f.radios()[0].checked = true; await f.radios()[0].fire('change'); await tick();
  assert.equal(f.P.busy, false); assert.doesNotMatch(f.root.textContent, /已重新读取当前值/); assert.match(f.root.textContent, /隐私设置读取失败，未做任何更改：store down/);
  gets.push(reply({ project_id: 'P', cross_project: 'ref_only', revision: 2, defaulted: false })); await f.P.load();
  puts.push(reply({ project_id: 'P', cross_project: 'off' })); gets.push(reply({ project_id: 'P', cross_project: 'off', revision: 3, defaulted: false }));
  f.radios()[0].checked = true; await f.radios()[0].fire('change'); await tick();
  assert.match(f.root.textContent, /服务器没有返回可确认的结果，已重新读取当前值/); assert.equal(f.P.policy.revision, 3, 'the authoritative value comes from a fresh GET, not the malformed reply');
  puts.push(reply({ project_id: 'P', cross_project: 'summary', revision: 4, defaulted: false })); const before = f.resets();
  f.radios()[2].checked = true; await f.radios()[2].fire('change'); await tick();
  assert.match(f.root.textContent, /已保存为「允许摘要」/); assert.equal(f.resets(), before + 1, 'a confirmed policy change drops cached chat titles');
  assert.ok(f.radios().every(r => !r.disabled));
});

test('privacy fails closed in the UI when the setting cannot be read', async () => {
  const f = load(['memory-labels.js', 'memory-writes.js', 'memory-project.js']);
  const P = new f.window.BotsTeamMemoryProject.Privacy({ project: () => 'P', english: () => true, api: async () => reply({ cross_project: 'everything', revision: 0 }) });
  const root = new El(); P.mount(root); await P.load();
  assert.ok(all(root).filter(n => n.tagName === 'input').every(r => r.disabled && !r.checked));
  assert.match(root.textContent, /Could not load the setting; nothing was changed/);
  assert.match(root.textContent, /This limits automatic injection only; it is not strict isolation/);
});

// ---------- P0-5: one vocabulary ----------
test('labels share one vocabulary and never expose raw field names', () => {
  const L = load(['memory-labels.js']).window.BotsTeamMemoryLabels;
  const trust = (m, en) => Array.from(L.trust(m, en), b => b.text);
  assert.deepEqual(trust({ verification: 'validated' }), ['✓ 你已确认']);
  assert.deepEqual(trust({ verification: 'recorded', freshness: { unverified_days: 90 } }), ['● Bot 记录（未验证）', '⚠ 可能过时']);
  assert.deepEqual(trust({ verification: 'stale' }), ['▢ 已归档']); assert.deepEqual(trust({ verification: 'recorded', state: 'archived' }), ['▢ 已归档']);
  assert.deepEqual(trust({ verification: 'validated' }, true), ['✓ Confirmed by you']); assert.deepEqual(trust({ verification: 'recorded' }, true), ['● Bot record (unverified)']);
  assert.equal(L.scope({ scope: 'project', kind: 'core', verification: 'validated' }), '项目手册');
  assert.equal(L.scope({ scope: 'project', kind: 'core', verification: 'recorded' }), '团队知识', 'unconfirmed core is not presented as handbook');
  assert.equal(L.scope({ scope: 'project', kind: 'lesson' }), '团队知识');
  assert.equal(L.scope({ scope: 'employee' }, false, '前端'), '成员经验 · 前端'); assert.equal(L.scope({ scope: 'global' }, true), 'My global preferences');
  assert.equal(L.kind('lesson', true), 'Lesson'); assert.equal(L.kind('lesson'), '经验'); assert.equal(L.kind('core'), ''); assert.equal(L.kind('我的分类'), '我的分类');
  assert.equal(L.delivery('overflow', false, 'slot_limit', { max: 8 }), '未能放入：超出 8 个格位'); assert.equal(L.delivery('overflow', true, 'byte_budget', { budget: 1024 }), 'Not included: over the 1024-byte budget');
  assert.equal(L.delivery('overflow', false, 'slot_limit'), '未能放入：超出格位上限', 'no fixed slot count without the server value');
  for (const file of ['memory-labels.js', 'memory-writes.js']) assert.doesNotMatch(web(file), /2048|8 个格位|8 条|8 slots|8 items/, `${file} carries no hard-coded budget or slot count`); assert.equal(L.delivery('bogus', true), 'No reliable delivery record yet');
  const settings = web('knowledge.js');
  assert.doesNotMatch(settings, /无需你确认或管理|never need to approve or manage/);
  assert.doesNotMatch(settings, /已采用/);
  const index = web('index.html'), order = ['memory-labels.js', 'memory-writes.js', 'memory-project.js', 'memory-employee-core.js', 'memory-bar.js', 'knowledge.js', 'activity.js', 'app.js'].map(name => index.indexOf(`src="${name}"`));
  assert.ok(order.every((at, i) => at > 0 && (i === 0 || at > order[i - 1])), 'memory modules load before their users'); assert.match(index, /href="memory\.css"/);
});
