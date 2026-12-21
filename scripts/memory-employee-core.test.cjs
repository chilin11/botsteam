// Memory P0 front end, part 2: a Bot's core notes (随身要点), the one-line conclusion
// (summary) in the manager, and core notes / new representations in the chat memory bar.
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm'), assert = require('node:assert/strict'), {test} = require('node:test');
const web = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');
const tick = async (n = 6) => { for (let i = 0; i < n; i++) await new Promise(resolve => setImmediate(resolve)); };

class El {
  constructor(tag = 'div') { this.tagName = tag; this.children = []; this.listeners = {}; this.attributes = {}; this.dataset = {}; this.style = {}; this.className = ''; this.value = ''; this._text = ''; this.hidden = false; this.disabled = false; this.checked = false; this.parentElement = null; this.focused = 0; this.scrolled = 0; }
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
  async fire(k, e = {}) { for (const f of this.listeners[k] || []) await f({ preventDefault() {}, ...e }); }
  focus() { this.focused++; } scrollIntoView() { this.scrolled++; }
  all() { return [this, ...this.children.flatMap(c => c.all())]; }
  querySelectorAll(selector) { return this.all().slice(1).filter(n => n.tagName === selector); }
}
const all = node => node.all();
const buttons = node => all(node).filter(n => n.tagName === 'button');
const find = (node, text) => buttons(node).find(b => b.textContent === text);
const reply = (data, status = 200) => ({ ok: status < 400, status, json: async () => data });
function load(files) {
  const elements = new Map(), window = { dispatchEvent() {} };
  const document = { createElement: tag => new El(tag), getElementById: id => { if (!elements.has(id)) elements.set(id, new El('div')); return elements.get(id); } };
  const c = { window, document, URLSearchParams, CustomEvent: class { constructor(type, o) { this.type = type; this.detail = o.detail; } }, globalThis: {} };
  vm.createContext(c); for (const file of files) vm.runInContext(web(file), c);
  return { window, document };
}
const MANAGER = ['memory-labels.js', 'memory-writes.js', 'memory-project.js', 'memory-employee-core.js', 'knowledge.js'];

// A core-notes status as the server reports it for receiving project P and Bot bot_t.
const coreItem = (id, tier, extra = {}) => ({ id, revision: 2, project_id: 'P', employee_id: 'bot_t', scope: 'employee', source: 'bot', source_project_name: 'Website', title: `Title ${id}`, summary: '', pin_tier: tier, verification: 'recorded', delivery: tier, ...extra });
const status = (items, extra = {}) => ({ project_id: 'P', employee_id: 'bot_t', policy: { cross_project: 'ref_only', revision: 1, defaulted: false }, limits: { summary: 3, title: 5, total: 8 }, counts: { summary: items.filter(i => i.pin_tier === 'summary').length, title: items.filter(i => i.pin_tier === 'title').length, total: items.length }, budget_bytes: 900, last_boundary: null, items, ...extra });
const employeeMemory = (id, extra = {}) => ({ id, project_id: 'P', employee_id: 'bot_t', scope: 'employee', kind: 'lesson', verification: 'recorded', revision: 3, source: 'bot', source_project_name: 'Website', title: `Memory ${id}`, content: `Body of ${id}.`, summary: '', pin_tier: '', aliases: [], ...extra });

function managerFixture(handler, language = 'zh') {
  const f = load(MANAGER), requests = [];
  let resets = 0; f.window.BotsTeamMemoryBar = { reset: () => { resets++; } };
  const api = async (url, options = {}) => { const method = options.method || 'GET'; requests.push({ url, method, body: options.body && JSON.parse(JSON.stringify(options.body)) }); return handler(url, method, options.body); };
  let lang = language;
  const manager = new f.window.BotsTeamKnowledge(api, () => ({ id: 'P' }), () => [{ id: 'bot_t', name: '测试' }, { id: 'bot_u', name: '设计' }], () => lang);
  return { ...f, manager, requests, writes: () => requests.filter(r => r.method !== 'GET'), resets: () => resets, setLanguage: value => { lang = value; } };
}
const base = (core, list) => (url, method) => {
  if (url.startsWith('/api/memories?')) return reply(list());
  if (url.includes('/memory-employee-core')) return reply(core());
  if (url.includes('/memory-core')) return reply({ max_items: 8, budget_bytes: 2048, active_count: 0, last_boundary: null, items: [] });
  if (url.includes('/memory-policy')) return reply({ project_id: 'P', cross_project: 'ref_only', revision: 1, defaulted: false });
  return null;
};
async function selectBot(f, id = 'bot_t') { f.manager.bucket.value = id; await f.manager.bucket.fire('change'); await tick(); }

// ---------- 随身要点区块 ----------
test('A1: choosing a Bot swaps the handbook for that Bot’s core notes, and back', async () => {
  const f = managerFixture(base(() => status([]), () => []));
  await f.manager.refresh(); await tick();
  assert.equal(f.manager.handbook.root.hidden, false); assert.equal(f.manager.employeeCore.root.hidden, true);
  assert.equal(f.requests.some(r => r.url.includes('/memory-employee-core')), false, 'the core block is not loaded for the project view');
  await selectBot(f);
  assert.equal(f.manager.handbook.root.hidden, true); assert.equal(f.manager.employeeCore.root.hidden, false);
  assert.match(f.manager.employeeCore.root.textContent, /测试 的随身要点/);
  assert.match(f.manager.employeeCore.root.textContent, /跟随它进入所有项目/);
  assert.ok(f.requests.some(r => r.url === '/api/projects/P/memory-employee-core?employee_id=bot_t'));
  f.manager.bucket.value = 'project'; await f.manager.bucket.fire('change'); await tick();
  assert.equal(f.manager.handbook.root.hidden, false); assert.equal(f.manager.employeeCore.root.hidden, true);
  assert.equal(f.manager.employeeCore.capacity(), null, 'a hidden block forgets its quota');
});

test('A2–A4: tiers, quotas and byte budget come from the server; each slot shows trust, source and delivery', async () => {
  const items = [
    coreItem('s1', 'summary', { summary: 'Run the migrations twice.', effective_summary: 'Run the migrations twice.', summary_source: 'authored', verification: 'validated' }),
    coreItem('s2', 'summary', { effective_summary: 'First sentence of the text.', summary_source: 'content_excerpt', delivery: 'title', reason: 'byte_budget' }),
    coreItem('t1', 'title', { effective_summary: 'HIDDEN IN TITLE TIER', summary_source: 'content_excerpt', project_id: 'Q', source_project_name: 'Other', delivery: 'ref_only', reason: 'policy_ref_only' }),
    coreItem('t2', 'title', { project_id: 'R', source_project_name: '', delivery: 'blocked', reason: 'policy_off' }),
    coreItem('t3', 'title', { project_id: '', source_project_name: '', delivery: 'overflow', reason: 'slot_limit', freshness: { unverified_days: 95 } }),
    coreItem('t4', 'title', { delivery: 'pending', provided_revision: 1, source_project_name: 'no-workspace' })];
  let core = status(items);
  const f = managerFixture(base(() => core, () => []));
  await f.manager.refresh(); await selectBot(f);
  const root = f.manager.employeeCore.root, slots = all(root).filter(n => n.tagName === 'li'), slot = id => slots.find(s => s.textContent.startsWith(`Title ${id}`));
  assert.equal(slots.length, 3 + 5, 'empty slots fill each tier to the server limits'); assert.equal(slots.filter(s => s.classList.contains('is-empty')).length, 2);
  assert.match(root.textContent, /带结论 2 \/ 3/); assert.match(root.textContent, /仅标题 4 \/ 5/);
  assert.match(root.textContent, /尚无送达记录：下一次对话开始时才会计算占用/);
  const meter = all(root).find(n => n.getAttribute('role') === 'meter'); assert.equal(meter.getAttribute('aria-valuemax'), '900'); assert.ok(meter.classList.contains('is-employee'));
  assert.match(slot('s1').textContent, /Run the migrations twice\./); assert.match(slot('s1').textContent, /✓ 你已确认/); assert.match(slot('s1').textContent, /随身 · 带结论/); assert.match(slot('s1').textContent, /已提供：标题 \+ 一句话结论/);
  assert.equal(slot('s1').textContent.includes('自动摘取自正文'), false);
  assert.match(slot('s2').textContent, /First sentence of the text\.自动摘取自正文/, 'an excerpt is marked as automatic');
  assert.match(slot('s2').textContent, /预算不足，本次只提供标题/); assert.ok(slot('s2').classList.contains('is-degraded'));
  assert.equal(slot('t1').textContent.includes('HIDDEN IN TITLE TIER'), false, 'the title tier shows no conclusion');
  assert.match(slot('t1').textContent, /本项目只提示存在，不提供内容/); assert.match(slot('t1').textContent, /来源项目: Other/); assert.ok(slot('t1').classList.contains('is-muted'));
  assert.match(slot('t2').textContent, /本项目不提供（隐私设置：关闭）/); assert.match(slot('t2').textContent, /已删除或不可用的项目/);
  assert.match(slot('t3').textContent, /未能放入：超出 8 个格位/); assert.match(slot('t3').textContent, /不限项目/); assert.match(slot('t3').textContent, /⚠ 可能过时/);
  assert.match(slot('t4').textContent, /待下次对话送达（上次提供 r1）/); assert.match(slot('t4').textContent, /无目录私聊/);
  assert.match(root.textContent, /配额按 Bot 计算，不分项目/); assert.match(root.textContent, /900 字节预算不够/);
  assert.match(root.textContent, /本项目对其他项目经验：仅提示存在/);
  await find(root, '调整').fire('click'); assert.equal(f.manager.privacy.root.scrolled, 1);
  for (const raw of ['employee_core', 'pin_tier', 'summary_source', 'policy_ref_only', 'bot_t']) assert.equal(root.textContent.includes(raw), false, `${raw} is not shown`);
  core = status(items, { last_boundary: { task_id: 'T', run_id: 'R', round: 1, packed_bytes: 640 } }); await f.manager.employeeCore.load();
  assert.match(root.textContent, /上次送达占用 640 \/ 900 字节（按字节计，不是 Token）/);
  f.setLanguage('en'); await f.manager.refresh(); await tick();
  assert.match(f.manager.employeeCore.root.textContent, /Core notes of 测试/); assert.match(f.manager.employeeCore.root.textContent, /Over budget: only the title is provided this time/);
  assert.match(f.manager.employeeCore.root.textContent, /Auto-excerpted from the text/);
});

test('A5–A7: tier moves are CAS requests without confirm; confirming is separate; full tiers disable with a reason', async () => {
  const full = [coreItem('s1', 'summary'), coreItem('s2', 'summary'), coreItem('s3', 'summary'), coreItem('t1', 'title')];
  let core = status(full), list = [employeeMemory('free'), employeeMemory('t1', { pin_tier: 'title', revision: 2 }), employeeMemory('s1', { pin_tier: 'summary', verification: 'validated' })];
  const results = [];
  const f = managerFixture((url, method) => base(() => core, () => list)(url, method) || results.shift());
  await f.manager.refresh(); await selectBot(f);
  const card = id => f.manager.items.children.find(c => c.textContent.startsWith(`Memory ${id}`));
  assert.equal(find(card('free'), '设为随身 · 带结论').disabled, true); assert.equal(find(card('free'), '设为随身 · 仅标题').disabled, false);
  assert.match(card('free').textContent, /带结论档已满 3\/3，请先降级或取消一条/);
  assert.equal(find(card('t1'), '升为带结论').disabled, true); assert.equal(find(card('t1'), '取消随身').disabled, false);
  assert.match(card('t1').textContent, /随身 · 仅标题/); assert.ok(find(card('t1'), '✓ 确认'), 'a Bot record can be confirmed separately');
  assert.equal(find(card('s1'), '✓ 确认'), undefined, 'confirmed records have no confirm button');
  const slotUp = find(all(f.manager.employeeCore.root).find(n => n.tagName === 'li' && n.textContent.startsWith('Title t1')), '升为带结论');
  assert.equal(slotUp.disabled, true); assert.match(slotUp.title, /带结论档已满 3\/3/);
  // A downgrade: PATCH with pin_tier only, then list, block and chat cache refresh.
  results.push(reply({ code: 'replaced', change_type: 'metadata', id: 's1', revision: 4, pin_tier: 'title' }));
  const before = f.requests.length; await find(card('s1'), '降为仅标题').fire('click'); await tick();
  assert.deepEqual(f.writes()[0], { url: '/api/memories/s1/metadata', method: 'PATCH', body: { project_id: 'P', expected_revision: 3, pin_tier: 'title' } });
  assert.equal(f.resets(), 1); assert.match(f.manager.feedback.textContent, /已设为随身 · 仅标题（r4），从下一次对话起生效；可信度不变/);
  const after = f.requests.slice(before).filter(r => r.method === 'GET').map(r => r.url.split('?')[0]);
  assert.ok(after.includes('/api/memories') && after.includes('/api/projects/P/memory-employee-core'), 'list and block reload');
  // Confirm only: confirm:true with no tier; tier moves never carry confirm.
  results.push(reply({ code: 'replaced', change_type: 'metadata', id: 't1', revision: 3 }));
  await find(card('t1'), '✓ 确认').fire('click'); await tick();
  assert.deepEqual(f.writes()[1].body, { project_id: 'P', expected_revision: 2, confirm: true });
  assert.match(f.manager.feedback.textContent, /已确认（r3）/);
  assert.ok(f.writes().every(w => !('pin_tier' in w.body) || !('confirm' in w.body)), 'no request mixes a tier move with confirmation');
  // A bypassed limit: the server's 409 is readable, nothing is retried, and the block is offered.
  core = status([coreItem('s1', 'summary')]); await f.manager.employeeCore.load(); await f.manager.load(); await tick();
  results.push(reply({ code: 'conflict', reason: 'employee_core_limit', tier: 'summary', limit: 3, count: 3 }, 409));
  const writes = f.writes().length; await find(card('free'), '设为随身 · 带结论').fire('click'); await tick();
  assert.equal(f.writes().length, writes + 1, 'sent once');
  assert.deepEqual(f.writes().at(-1).body, { project_id: 'P', expected_revision: 3, pin_tier: 'summary' });
  assert.match(f.manager.feedback.textContent, /保存未生效：测试 的带结论档已满（3 条）。请先降级或取消一条。/);
  assert.equal(f.resets(), 2, 'a conflict keeps the chat cache');
  const open = find(f.manager.feedback, '查看随身要点'); assert.ok(open);
  const loads = f.requests.filter(r => r.url.includes('/memory-employee-core')).length; await open.fire('click'); await tick();
  assert.equal(f.manager.employeeCore.root.scrolled, 1); assert.equal(f.requests.filter(r => r.url.includes('/memory-employee-core')).length, loads + 1);
  assert.equal(f.writes().length, writes + 1, 'no automatic retry');
  // English copy for the same moves.
  f.setLanguage('en'); await f.manager.refresh(); await tick();
  assert.ok(find(card('free'), 'Set as core · with conclusion')); assert.ok(find(card('t1'), '✓ Confirm'));
});

test('A6: the block’s own tier and confirm actions, archive releasing a slot, and an unconfirmed network result', async () => {
  let core = status([coreItem('s1', 'summary'), coreItem('t1', 'title')]);
  const results = [], list = [employeeMemory('s1', { pin_tier: 'summary', revision: 2 })];
  const f = managerFixture((url, method) => base(() => core, () => list)(url, method) || results.shift());
  await f.manager.refresh(); await selectBot(f);
  const slot = id => all(f.manager.employeeCore.root).find(n => n.tagName === 'li' && n.textContent.startsWith(`Title ${id}`));
  results.push(reply({ code: 'replaced', change_type: 'metadata', id: 't1', revision: 3, pin_tier: '' }));
  await find(slot('t1'), '取消随身').fire('click'); await tick();
  assert.deepEqual(f.writes()[0].body, { project_id: 'P', expected_revision: 2, pin_tier: '' });
  assert.match(f.manager.employeeCore.status.textContent, /已取消随身（r3）：之后不再每次提供；已送达的内容不撤回/); assert.equal(f.resets(), 1);
  results.push(reply({ code: 'replaced', change_type: 'metadata', id: 't1', revision: 3 }));
  await find(slot('t1'), '✓ 确认').fire('click'); await tick();
  assert.deepEqual(f.writes()[1].body, { project_id: 'P', expected_revision: 2, confirm: true });
  results.push(Promise.reject(new Error('network down')));
  await find(slot('s1'), '降为仅标题').fire('click'); await tick();
  assert.match(f.manager.employeeCore.status.textContent, /结果未确认，请刷新核对；不会自动重试：network down/);
  assert.equal(find(slot('s1'), '降为仅标题').disabled, false, 'buttons come back after the block reloads');
  results.push(reply({ code: 'replaced', change_type: 'verification', id: 's1', revision: 3, verification: 'stale' }));
  await find(f.manager.items.children[0], '归档停用').fire('click'); await tick();
  assert.match(f.manager.feedback.textContent, /已归档：之后不再提供给 Bot，随身格位已释放；已有历史不会撤回。/);
});

test('A9: loading, failure with retry, empty state, and late replies after a Bot or language switch', async () => {
  const pending = []; let fail = false;
  const f = managerFixture((url, method) => {
    if (url.includes('/memory-employee-core')) return fail ? reply({ error: 'store down' }, 503) : new Promise(done => pending.push({ url, done }));
    return base(() => status([]), () => [])(url, method);
  });
  await f.manager.refresh(); f.manager.bucket.value = 'bot_t'; f.manager.bucket.fire('change'); await tick(2);
  assert.match(f.manager.employeeCore.root.textContent, /正在读取随身要点…/);
  f.manager.bucket.value = 'bot_u'; f.manager.bucket.fire('change'); await tick(2);
  pending.shift().done(reply(status([coreItem('late', 'summary')]))); await tick();
  assert.equal(f.manager.employeeCore.root.textContent.includes('Title late'), false, 'bot_t’s late reply never fills bot_u’s block');
  pending.shift().done(reply(status([], { employee_id: 'bot_u' }))); await tick();
  assert.match(f.manager.employeeCore.root.textContent, /设计 还没有随身要点。可在下方任一条记录上选择“设为随身”。/);
  // A language switch rebuilds the block; the old reply is dropped.
  f.manager.employeeCore.load(); await tick(2); const stale = f.manager.employeeCore; f.setLanguage('en'); f.manager.refresh(); await tick(2);
  pending.shift().done(reply(status([coreItem('old', 'title')], { employee_id: 'bot_u' }))); await tick();
  assert.equal(stale.data, null, 'the retired block ignored its reply');
  while (pending.length) pending.shift().done(reply(status([], { employee_id: 'bot_u' }))); await tick();
  fail = true; await f.manager.employeeCore.load();
  assert.match(f.manager.employeeCore.root.textContent, /Could not load core notes: store down/);
  fail = false; find(f.manager.employeeCore.root, 'Retry').fire('click'); await tick(2);
  assert.match(f.manager.employeeCore.root.textContent, /Loading core notes…/);
  // A reply naming another Bot is not trusted.
  pending.shift().done(reply(status([coreItem('x', 'summary')], { employee_id: 'bot_t' }))); await tick();
  assert.equal(f.manager.employeeCore.root.textContent.includes('Title x'), false); assert.match(f.manager.employeeCore.root.textContent, /Could not load core notes/);
});

// ---------- 一句话结论 ----------
test('B1: a card shows the authored conclusion, or offers to write one that opens the form on the conclusion', async () => {
  const list = [employeeMemory('with', { summary: 'Use the staging DB.', effective_summary: 'Use the staging DB.' }), employeeMemory('without', { effective_summary: 'Body of without.', summary_source: 'content_excerpt' }), employeeMemory('old', { verification: 'stale' })];
  const f = managerFixture(base(() => status([]), () => list));
  await f.manager.refresh(); await selectBot(f);
  const [withSummary, without, archived] = f.manager.items.children;
  assert.equal(withSummary.children[1].textContent, 'Use the staging DB.'); assert.ok(withSummary.children[1].classList.contains('knowledge-summary'));
  assert.equal(find(withSummary, '＋补写一句话结论'), undefined);
  assert.equal(without.textContent.includes('自动摘取'), false, 'the card never repeats an excerpt of the text right above it');
  assert.equal(find(archived, '＋补写一句话结论'), undefined, 'only active records');
  await find(without, '＋补写一句话结论').fire('click');
  assert.equal(f.manager.replacement.id, 'without'); assert.equal(f.manager.summary.focused, 1); assert.equal(f.manager.editor.open, true);
});

test('B2: the counter counts code points, blocks over 120 without cutting, and never uses maxLength', async () => {
  const f = managerFixture(base(() => status([]), () => []));
  await f.manager.refresh();
  assert.equal(f.manager.summary.maxLength, undefined, 'no silent truncation');
  const form = f.manager.summary.parentElement; assert.equal(form.parentElement.children.indexOf(form), 1, 'between title and text');
  f.manager.summary.value = '  ' + '😀'.repeat(120) + '  '; await f.manager.summary.fire('input');
  assert.equal(f.manager.summaryCount.textContent, '120/120'); assert.equal(f.manager.summaryCount.classList.contains('is-over'), false);
  f.manager.summary.value = '中'.repeat(121); await f.manager.summary.fire('input');
  assert.equal(f.manager.summaryCount.textContent, '121/120'); assert.ok(f.manager.summaryCount.classList.contains('is-over'));
  f.manager.title.value = 'T'; f.manager.content.value = 'C';
  await f.manager.create(); await tick();
  assert.equal(f.writes().length, 0, 'not sent'); assert.match(f.manager.feedback.textContent, /超过 120 字/); assert.equal(f.manager.summary.value, '中'.repeat(121), 'kept as typed');
  f.manager.summary.value = ''; await f.manager.summary.fire('input'); assert.match(f.manager.summaryNote.textContent, /留空时将用正文首句代替/);
});

test('B3–B5: a text change with the old conclusion needs a fix or a tick; legacy records only get advice; conclusion-only edits PATCH', async () => {
  const original = employeeMemory('m', { summary: 'Old conclusion.', content: 'Old body.' }), legacy = employeeMemory('l', { content: 'Legacy body.' });
  const results = [];
  const f = managerFixture((url, method) => base(() => status([]), () => [original, legacy])(url, method) || results.shift());
  await f.manager.refresh(); await selectBot(f);
  const card = id => f.manager.items.children.find(c => c.textContent.startsWith(`Memory ${id}`));
  await find(card('m'), '修正').fire('click');
  assert.equal(f.manager.summary.value, 'Old conclusion.'); assert.equal(f.manager.summaryStillLabel.hidden, true);
  f.manager.content.value = 'Old   body.  '; await f.manager.content.fire('input');
  assert.equal(f.manager.summaryStillLabel.hidden, true, 'whitespace-only edits are not text changes');
  f.manager.content.value = 'New body.'; await f.manager.content.fire('input');
  assert.equal(f.manager.summaryStillLabel.hidden, false); assert.match(f.manager.summaryNote.textContent, /正文已修改，结论还是旧的，请确认它仍然准确/);
  await f.manager.create(); await tick();
  assert.equal(f.writes().length, 0, 'blocked until fixed or ticked');
  f.manager.summaryStill.checked = true; await f.manager.summaryStill.fire('change');
  results.push(reply({ code: 'replaced', change_type: 'content', id: 'm2', revision: 1, pin_tier: 'summary', previous: { id: 'm', revision: 3 } }, 201));
  await f.manager.create(); await tick();
  const post = f.writes()[0]; assert.equal(post.method, 'POST');
  assert.deepEqual([post.body.summary, post.body.summary_confirmed, post.body.replaces_id, post.body.expected_revision, post.body.project_id], ['Old conclusion.', true, 'm', 3, 'P']);
  assert.equal('pin_tier' in post.body, false, 'the replacement inherits its tier on the server');
  assert.match(f.manager.feedback.textContent, /已替换为新版本 r1，随身位置保留/);
  // Editing the conclusion instead needs no tick.
  await find(card('m'), '修正').fire('click'); f.manager.content.value = 'Another body.'; f.manager.summary.value = 'New conclusion.'; await f.manager.summary.fire('input');
  assert.equal(f.manager.summaryStillLabel.hidden, true);
  results.push(reply({ code: 'replaced', change_type: 'content', id: 'm3', revision: 1 }, 201)); await f.manager.create(); await tick();
  assert.equal(f.writes()[1].body.summary, 'New conclusion.'); assert.equal('summary_confirmed' in f.writes()[1].body, false);
  // Legacy record: advice only.
  await find(card('l'), '修正').fire('click'); f.manager.content.value = 'Legacy body, corrected.'; await f.manager.content.fire('input');
  assert.match(f.manager.summaryNote.textContent, /顺手补写一句话结论（可选）/); assert.equal(f.manager.summaryStillLabel.hidden, true);
  results.push(reply({ code: 'replaced', change_type: 'content', id: 'l2', revision: 1 }, 201)); await f.manager.create(); await tick();
  assert.equal(f.writes()[2].method, 'POST'); assert.equal(f.writes()[2].body.summary, '');
  // Conclusion only: same-ID metadata PATCH.
  await find(card('m'), '修正').fire('click'); f.manager.summary.value = '  Sharper conclusion.  ';
  results.push(reply({ code: 'replaced', change_type: 'metadata', id: 'm', revision: 4 })); await f.manager.create(); await tick();
  assert.deepEqual(f.writes()[3], { url: '/api/memories/m/metadata', method: 'PATCH', body: { project_id: 'P', expected_revision: 3, summary: 'Sharper conclusion.', confirm: true } });
});

test('server 400 summary_sync_required shows the check and keeps input; rebasing on the latest never keeps an old tick', async () => {
  const original = employeeMemory('m', { summary: 'Old.', content: 'Old body.' });
  const results = [];
  const f = managerFixture((url, method) => {
    if (url.startsWith('/api/memories/m?')) return reply({ ...original, revision: 5, summary: 'Newer.', content: 'Newer body.' });
    return base(() => status([]), () => [original])(url, method) || results.shift();
  });
  await f.manager.refresh(); await selectBot(f);
  await find(f.manager.items.children[0], '修正').fire('click'); f.manager.content.value = 'Old body.\n'; f.manager.summary.value = 'Old.';
  results.push(reply({ code: 'invalid_input', reason: 'summary_sync_required', field: 'summary', error: 'raw english text' }, 400));
  await f.manager.create(); await tick();
  assert.match(f.manager.feedback.textContent, /保存未生效：正文已修改，结论还是旧的/); assert.equal(f.manager.feedback.textContent.includes('raw english text'), false);
  assert.equal(f.manager.summaryStillLabel.hidden, false); assert.equal(f.manager.content.value, 'Old body.\n');
  f.manager.summaryStill.checked = true; await f.manager.summaryStill.fire('change');
  f.manager.content.value = 'My new body.';
  results.push(reply({ code: 'conflict', reason: 'revision_mismatch', current_revision: 5 }, 409)); await f.manager.create(); await tick();
  assert.equal(f.writes().at(-1).body.summary_confirmed, true);
  await find(f.manager.conflict, '基于最新再改').fire('click'); await tick();
  assert.equal(f.manager.replacement.revision, 5); assert.equal(f.manager.summaryStill.checked, false, 'the old tick does not carry over');
  assert.equal(f.manager.summaryStillLabel.hidden, true, 'the conclusion differs from the latest one, so no drift'); assert.equal(f.manager.content.value, 'My new body.');
  for (const [reason, text] of [['summary_too_long', /超过 120 字/], ['summary_invalid', /单行的一句话/], ['possible_credential', /密钥或凭据/], ['invalid_pin_tier', /成员经验/]]) {
    const W = f.window.BotsTeamMemoryWrites, o = W.outcome({ ok: false, status: 400, data: { reason } }, false);
    assert.equal(o.code, 'invalid'); assert.match(o.message, text); assert.match(o.message, /你的输入已保留/);
  }
});

test('handbook and core slots show the server’s effective conclusion and mark automatic excerpts', async () => {
  const f = load(['memory-labels.js', 'memory-writes.js', 'memory-project.js']);
  const H = new f.window.BotsTeamMemoryProject.Handbook({ project: () => 'P', english: () => false, api: async () => reply({ max_items: 6, budget_bytes: 1500, active_count: 2, items: [
    { id: 'a', revision: 1, title: 'Build', summary: 'npm run build', effective_summary: 'npm run build', summary_source: 'authored', delivery: 'full' },
    { id: 'b', revision: 1, title: 'Paths', summary: '', effective_summary: 'Sources live in web/.', summary_source: 'content_excerpt', delivery: 'overflow', reason: 'byte_budget' }] }) });
  const root = new El(); H.mount(root); await H.load();
  const slots = all(root).filter(n => n.tagName === 'li');
  assert.equal(slots.length, 6, 'slot count from the server');
  assert.match(slots[0].textContent, /npm run build/); assert.equal(slots[0].textContent.includes('自动摘取'), false);
  assert.match(slots[1].textContent, /Sources live in web\/\.自动摘取自正文/); assert.match(slots[1].textContent, /未能放入：超出 1500 字节预算/);
  assert.doesNotMatch(root.textContent, /最多 8 条/);
});

// ---------- 聊天记忆栏 ----------
test('C1/C2: the bar counts core notes, orders handbook → core → references → new → archived → not included, and merges the highest disclosure', () => {
  const f = load(['memory-labels.js', 'memory-bar.js']), M = f.window.BotsTeamMemoryBar, entry = M.create();
  M.collect(entry, 'memory_boundary', JSON.stringify({ core: [{ id: 'h', revision: 1, representation: 'full' }], overflow: [{ id: 'ho', revision: 1, reason: 'slot_limit' }], employee_core: [{ id: 'e1', revision: 2, representation: 'summary' }, { id: 'e2', revision: 1, representation: 'ref_only' }], employee_overflow: [{ id: 'eo', revision: 1, reason: 'byte_budget' }], employee_budget_bytes: 1024, employee_max_items: 12, references: [{ id: 'r', revision: 1, representation: 'card' }] }));
  M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'r', revision: 1, representation: 'snippet' }, { id: 'legacy', revision: 1 }, { id: 'e1', revision: 2, representation: 'full' }, { id: 'odd', revision: 1, representation: 'deferred' }]));
  M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'r', revision: 1, representation: 'card' }]));
  M.collect(entry, 'memory_recorded', JSON.stringify({ id: 'n', revision: 1 })); M.collect(entry, 'memory_forgotten', JSON.stringify({ id: 'gone', revision: 2 }));
  const item = id => entry.items.find(i => i.id === id);
  assert.equal(item('r').representation, 'snippet', 'a later card does not lower a snippet');
  assert.equal(item('legacy').representation, 'full', 'old events without a representation were full text');
  assert.equal(item('odd').representation, 'ref_only', 'an unknown representation never claims full text');
  assert.equal(item('e1').representation, 'full'); assert.equal(item('e1').employee, true, 'a core note read in full stays a core note');
  assert.deepEqual({ ...M.counts(entry) }, { handbook: 1, employee: 2, references: 3, recorded: 1, forgotten: 1, overflow: 2 });
  assert.equal(M.summary(entry, false), '本轮记忆 · 已提供 项目手册 1、随身要点 2、参考 3 · 新记住 1 · 已归档 1 · 未能放入 2');
  assert.match(M.summary(entry, true), /Provided Project handbook 1, Core notes 2, references 3/);
  const later = M.create(); M.collect(later, 'memory_boundary', JSON.stringify({ employee_core: [{ id: 'eo', revision: 1, representation: 'title' }] }));
  assert.equal(M.merge([entry, later]).items.find(i => i.id === 'eo').overflow, undefined, 'a later boundary that delivered it clears “not included”');
});

test('C2: rows show conclusions on one line, honest delivery wording, per-tier budgets, and nothing for restricted rows', async () => {
  const f = load(['memory-labels.js', 'memory-bar.js']), M = f.window.BotsTeamMemoryBar;
  M.configure({ project: () => 'P', api: async (url, o) => reply({ items: o.body.refs.map(ref => ref.id === 'x' ? { ...ref, state: 'restricted', title: 'SECRET', effective_summary: 'SECRET SUMMARY' } : { ...ref, state: 'current', title: `T ${ref.id}`, scope: ref.id === 'h' ? 'project' : 'employee', kind: ref.id === 'h' ? 'core' : 'lesson', verification: 'validated', summary: ref.id === 'e' ? 'Authored one.' : '', effective_summary: ref.id === 'e' ? 'Authored one.' : ref.id === 'r' ? 'Excerpt <b>bold</b>' : '', summary_source: ref.id === 'e' ? 'authored' : 'content_excerpt' }) }) });
  const entry = M.create();
  M.collect(entry, 'memory_boundary', JSON.stringify({ core: [{ id: 'h', revision: 1, representation: 'full' }], overflow: [{ id: 'ho', revision: 1, reason: 'byte_budget' }], employee_core: [{ id: 'e', revision: 1, representation: 'summary' }, { id: 'x', revision: 1, representation: 'ref_only' }], employee_overflow: [{ id: 'eo', revision: 1, reason: 'byte_budget' }], employee_budget_bytes: 1024, employee_max_items: 12 }));
  M.collect(entry, 'memory_recalled', JSON.stringify([{ id: 'r', revision: 1, representation: 'snippet' }]));
  const bar = new El(); M.render(bar, entry, { taskID: 'T', english: false }); await buttons(bar)[0].fire('click'); await tick();
  const rows = all(bar).filter(n => n.tagName === 'li'), text = rows.map(r => r.textContent);
  assert.deepEqual(['T h', 'T e', '其他项目', 'T r', 'T ho', 'T eo'].map((start, i) => text[i].startsWith(start)), [true, true, true, true, true, true], 'handbook → core notes → references → not included');
  assert.match(text[0], /项目手册 · 已提供全文/);
  assert.match(text[1], /Authored one\./); assert.match(text[1], /随身要点 · 已提供：标题 \+ 一句话结论/);
  const line = all(rows[1]).find(n => n.classList.contains('memory-bar-summary')); assert.equal(line.getAttribute('title'), 'Authored one.');
  assert.equal(rows[1].children.indexOf(line), 1, 'right under the title');
  assert.match(text[2], /其他项目的经验（仅提示存在，不显示标题）/); assert.equal(/SECRET/.test(text[2]), false, 'restricted rows show neither title nor conclusion');
  assert.match(text[3], /Excerpt <b>bold<\/b>自动摘取自正文/); assert.match(text[3], /提供了结论和命中片段/); assert.doesNotMatch(text[3], /全文/, 'an L2 excerpt is never called full text');
  assert.equal(all(rows[3]).some(n => n.tagName === 'b'), false, 'no markup from text');
  assert.match(text[4], /项目手册 · 未能放入：超出 2048 字节预算/);
  assert.match(text[5], /随身要点 · 未能放入：超出 1024 字节预算/, 'the core-note budget is not shown as 2048');
});

test('C2: a cross-project core note resolved without a title (exposure 2) shows a placeholder and its conclusion only, in both languages', async () => {
  // The backend's real exposure-2 row: no title, kind or author; pin_tier summary with the conclusion.
  const row = (ref, extra = {}) => ({ ...ref, state: 'current', pin_tier: 'summary', scope: 'employee', verification: 'recorded', current_revision: ref.revision, current_verification: 'recorded', ...extra });
  const rows = { a: { summary: 'Check both migration paths.', effective_summary: 'Check both migration paths.', summary_source: 'authored' }, b: { summary: '', effective_summary: 'First sentence <i>of</i> the text.', summary_source: 'content_excerpt' }, c: { summary: '', effective_summary: '' }, d: { pin_tier: 'title', summary: 'No title, wrong tier.' } };
  for (const english of [false, true]) {
    const f = load(['memory-labels.js', 'memory-bar.js']), M = f.window.BotsTeamMemoryBar;
    M.configure({ project: () => 'P', api: async (url, o) => reply({ items: o.body.refs.map(ref => row(ref, rows[ref.id])) }) });
    const entry = M.create();
    M.collect(entry, 'memory_boundary', JSON.stringify({ employee_core: ['a', 'b', 'c', 'd'].map(id => ({ id, revision: 2, representation: 'summary' })) }));
    const bar = new El(); M.render(bar, entry, { taskID: 'T', english }); await buttons(bar)[0].fire('click'); await tick();
    const [a, b, c, d] = all(bar).filter(n => n.tagName === 'li'), placeholder = english ? 'Core note from another project (conclusion only)' : '其他项目的随身要点（仅提供一句话结论）';
    for (const item of [a, b]) {
      assert.ok(item.textContent.startsWith(placeholder), 'a clear placeholder instead of “no longer available”'); assert.ok(item.classList.contains('is-conclusion-only'));
      assert.match(item.textContent, english ? /Core notes · One-line conclusion only/ : /随身要点 · 仅提供一句话结论/);
      assert.doesNotMatch(item.textContent, english ? /title \+/i : /标题 \+/, 'never claims a title was provided');
      assert.ok(find(item, english ? 'View' : '查看'), 'the row keeps its actions');
    }
    assert.match(a.textContent, /Check both migration paths\./); assert.equal(all(a).find(n => n.classList.contains('memory-bar-summary')).getAttribute('title'), 'Check both migration paths.');
    assert.match(b.textContent, english ? /First sentence <i>of<\/i> the text\.Auto-excerpted from the text/ : /First sentence <i>of<\/i> the text\.自动摘取自正文/);
    assert.equal(all(b).some(n => n.tagName === 'i'), false, 'conclusion text never becomes markup');
    for (const item of [c, d]) { assert.match(item.textContent, english ? /This reference is no longer available/ : /该参考已不可用/, 'no title and no usable conclusion stays unavailable'); assert.equal(item.textContent.includes('wrong tier'), false); }
    assert.deepEqual({ ...M.sanitize(row({ id: 'z', revision: 1 }, rows.a)) }.title, '');
    assert.equal(M.sanitize({ id: 'z', revision: 1, state: 'restricted', pin_tier: 'summary', effective_summary: 'SECRET' }).effective_summary, undefined, 'restricted rows stay empty');
  }
});

test('wiring: the module loads between the project panels and the manager, and adds no HTML sinks', () => {
  const index = web('index.html'), at = name => index.indexOf(`src="${name}"`);
  assert.ok(at('memory-project.js') > 0 && at('memory-project.js') < at('memory-employee-core.js') && at('memory-employee-core.js') < at('knowledge.js'));
  for (const file of ['memory-employee-core.js', 'knowledge.js', 'memory-bar.js', 'memory-labels.js', 'memory-writes.js', 'memory-project.js']) assert.doesNotMatch(web(file), /\.(innerHTML|outerHTML)\s*\+?=|insertAdjacentHTML\s*\(/, file);
  // Older harnesses that load knowledge.js without the new module keep working.
  const f = load(['memory-labels.js', 'memory-writes.js', 'memory-project.js', 'knowledge.js']);
  const manager = new f.window.BotsTeamKnowledge(async () => reply([]), () => ({ id: 'P' }), () => [{ id: 'bot_t', name: '测试' }], () => 'zh');
  manager.build(); assert.equal(manager.employeeCore, null); assert.equal(manager.handbook.root.hidden, false);
  manager.bucket.value = 'bot_t'; manager.syncPanels(); assert.equal(manager.handbook.root.hidden, false, 'without the module the handbook stays');
});
