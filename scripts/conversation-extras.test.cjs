'use strict';
// Compaction bars, single-chat Fork, project relink banner, background command jobs,
// MCP run-limit display and the project_path_changed stream hook.
const { test } = require('node:test');
const assert = require('node:assert/strict'), fs = require('node:fs'), vm = require('node:vm'), path = require('node:path');
const tick = () => new Promise(resolve => setImmediate(resolve));

function dom() {
  const document = { activeElement: null, listeners: {} };
  class Element {
    constructor(tag) { this.tagName = String(tag).toUpperCase(); this.children = []; this.parentNode = null; this.listeners = {}; this.attributes = {}; this.dataset = {}; this.style = {}; this._text = ''; this.hidden = false; this.disabled = false; this.className = ''; this.classes = new Set();
      this.classList = { add: c => this.classes.add(c), remove: c => this.classes.delete(c), toggle: (c, on) => { if (on) this.classes.add(c); else this.classes.delete(c); }, contains: c => this.classes.has(c) }; }
    get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
    set textContent(v) { for (const c of this.children) c.parentNode = null; this.children = []; this._text = String(v); }
    get parentElement() { return this.parentNode; }
    get isConnected() { let n = this; while (n.parentNode) n = n.parentNode; return n === document.body; }
    append(...nodes) { for (const n of nodes) this.appendChild(typeof n === 'string' ? Object.assign(new Element('#text'), { _text: n }) : n); }
    appendChild(n) { return this.insertBefore(n, null); }
    prepend(n) { this.insertBefore(n, this.children[0] || null); }
    insertBefore(n, ref) { if (n.parentNode) n.parentNode.children.splice(n.parentNode.children.indexOf(n), 1); const i = ref ? this.children.indexOf(ref) : -1; this.children.splice(i < 0 ? this.children.length : i, 0, n); n.parentNode = this; return n; }
    insertAdjacentElement(where, n) { const p = this.parentNode; p.insertBefore(n, p.children[p.children.indexOf(this) + 1] || null); return n; }
    replaceChildren(...nodes) { for (const c of this.children) c.parentNode = null; this.children = []; this._text = ''; this.append(...nodes); }
    remove() { if (this.parentNode) { this.parentNode.children.splice(this.parentNode.children.indexOf(this), 1); this.parentNode = null; } }
    setAttribute(k, v) { this.attributes[k] = String(v); } getAttribute(k) { return this.attributes[k] ?? null; } removeAttribute(k) { delete this.attributes[k]; }
    addEventListener(name, fn) { (this.listeners[name] ||= []).push(fn); }
    click() { for (const fn of this.listeners.click || []) fn({ preventDefault() {} }); }
    focus() { document.activeElement = this; }
    querySelector(sel) { return this.all().find(el => el.className.split(' ').includes(sel.replace(/^\./, ''))) || null; }
    querySelectorAll() { return []; }
    all() { return this.children.flatMap(c => [c, ...c.all()]); }
    find(cls) { return this.all().find(el => el.className.split(' ').includes(cls)) || null; }
    findAll(cls) { return this.all().filter(el => el.className.split(' ').includes(cls)); }
  }
  document.body = new Element('body');
  document.createElement = tag => new Element(tag);
  document.createTextNode = text => Object.assign(new Element('#text'), { _text: text });
  const ids = new Map();
  document.getElementById = id => { if (!ids.has(id)) { const el = new Element('div'); el.id = id; ids.set(id, el); document.body.appendChild(el); } return ids.get(id); };
  return { document, Element };
}
function load(files, extra = {}) {
  const { document, Element } = dom(), events = [];
  const window = { listeners: {}, addEventListener(name, fn) { (this.listeners[name] ||= []).push(fn); }, dispatchEvent(event) { events.push(event); for (const fn of this.listeners[event.type] || []) fn(event); },
    BotsTeamWorkspace: { root: p => p?.root_path || '', isRemote: p => !!p?.remote } };
  const context = { window, document, setTimeout, clearTimeout, URLSearchParams, CustomEvent: class { constructor(type, init) { this.type = type; this.detail = init?.detail; } }, ...extra };
  vm.createContext(context);
  for (const file of files) vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'), context);
  return { window, document, Element, context, events };
}
const json = (status, data) => ({ ok: status >= 200 && status < 300, status, json: async () => data });

// --- Compaction summary ---
const task = { id: 'task_1', project_id: 'p', status: 'completed', created_at: '2026-12-06T10:00:00Z', mode: 'direct', channel: 'project', conversation_id: 'c1' };
const ev = (id, type, run_id, payload) => ({ id, task_id: 'task_1', run_id, type, payload: typeof payload === 'string' ? payload : JSON.stringify(payload), created_at: '2026-12-06T10:00:0' + (id % 10) + 'Z' });
const summary = (id, extra = {}) => ({ v: 1, compaction_id: id, state: 'completed', trigger: 'threshold', engine: 'pi', summary_md: 'Kept **facts**', retention_notes: null, tokens_before: 48200, estimated_tokens_after: 6100, truncated: false, error_code: null, ...extra });

test('compaction_summary events render collapsed bars at message boundaries, expand once, and stay out of streaming text', () => {
  const f = load(['messages.js', 'compaction-summary.js']), C = f.window.BotsTeamCompactionSummary;
  assert.equal(C.parse('{"v":1,"compaction_id":"x","state":"weird"}'), null);
  assert.equal(C.parse({ ...summary('x'), tokens_before: -5 }).before, null, 'unknown is not zero');
  const p = new f.window.BotsTeamMessageProjection();
  p.ingest(ev(1, 'run_starting', 'r1', ''));
  p.ingest(ev(2, 'compaction_summary', 'r1', summary('pre')));       // before the reply spoke
  p.ingest(ev(3, 'text_delta', 'r1', 'Answer'));
  p.ingest(ev(4, 'compaction_summary', '', summary('manual', { trigger: 'manual', summary_md: null }))); // manual/idle: after
  p.ingest(ev(5, 'compaction_summary', 'r1', summary('bad', { state: 'failed', summary_md: null, error_code: 'legacy_compaction_unavailable' })));
  assert.equal(p.ingest(ev(5, 'compaction_summary', 'r1', summary('bad'))), false, 'replay is deduplicated');
  const reply = p.project([task]).find(e => e.kind === 'reply');
  assert.deepEqual(JSON.parse(JSON.stringify(reply.compactions.map(c => [c.data.id, c.position]))), [['pre', 'before'], ['manual', 'after'], ['bad', 'after']]);
  const card = new f.Element('article'), body = new f.Element('div'), actions = new f.Element('div'); body.appendChild(new f.Element('p')); card.append(body, actions);
  const ref = { card, sumContent: body.children[0], actions };
  C.render(ref, { ...reply, status: 'running', latest: true }, false);
  assert.equal(ref.compactionBefore.children.length, 1, 'a pre-reply compaction shows above the words');
  assert.equal(ref.compactionAfter, undefined, 'nothing is inserted after text that is still streaming');
  C.render(ref, reply, false);
  assert.equal(card.children.indexOf(ref.compactionBefore), 0); assert.equal(card.children.indexOf(ref.compactionAfter), 2);
  const [pre] = ref.compactionBefore.children, [manual, bad] = ref.compactionAfter.children;
  const heading = pre.children[0];
  assert.equal(heading.tagName, 'BUTTON'); assert.equal(heading.getAttribute('aria-expanded'), 'false');
  assert.match(heading.textContent, /自动 · 已压缩上下文 · 48\.2k → ~6\.1k tokens · \d\d:\d\d▸/);
  assert.equal(manual.children[0].tagName, 'DIV'); assert.match(manual.textContent, /已压缩 · 摘要不可用/);
  assert.equal(bad.classes.size, 0); assert.match(bad.className, /is-error/); assert.match(bad.textContent, /压缩未完成：旧记录没有可用结果/);
  heading.click();
  const open = ref.compactionBefore.children[0];
  assert.equal(open.children[0].getAttribute('aria-expanded'), 'true');
  assert.match(open.textContent, /Kept \*\*facts\*\*/); assert.match(open.textContent, /复制摘要/); assert.match(open.textContent, /模型此后只看到这份摘要/);
  // Expansion is session state: a re-render (e.g. returning to the chat) keeps it.
  ref._compactionStamp = ''; C.render(ref, reply, true);
  assert.equal(ref.compactionBefore.children[0].children[0].getAttribute('aria-expanded'), 'true');
  assert.match(ref.compactionBefore.textContent, /Auto-compacted context/);
});

// --- Fork ---
function forkFixture({ view = 'bot', project = { id: 'p', root_path: '/w' }, responses = [] } = {}) {
  const f = load(['history-navigation.js', 'fork-reply.js']), calls = [], nav = [];
  f.document.getElementById('chat-timeline').dataset.view = view;
  const options = { language: () => 'zh', project: () => project, canLeave: () => true,
    api: async (url, init) => { calls.push([url, init]); const next = responses.shift(); if (typeof next === 'function') return next(url); return next || json(200, {}); },
    activateProject: (p, v) => { nav.push(['activate', p.id, v.type]); return true; },
    conversations: () => ({ current: () => null, openHistory: item => { nav.push(['open', item.id]); return true; } }) };
  f.window.BotsTeamForkReply.attach(options);
  const card = new f.Element('article'), meta = new f.Element('div'), copy = new f.Element('button'); copy.className = 'copy-reply-button'; meta.appendChild(copy); card.appendChild(meta); f.document.body.appendChild(card);
  const ref = { card, copyBtn: copy };
  const entry = { kind: 'reply', task: { ...task }, text: 'Done.', forkEventID: 42, time: '2026-12-06T14:03:00Z', status: 'completed' };
  return { ...f, calls, nav, ref, entry, Fork: f.window.BotsTeamForkReply };
}

test('Fork appears only on finished replies of a single-Bot chat and never in team views', () => {
  const f = forkFixture();
  f.Fork.decorate(f.ref, f.entry);
  const button = f.ref.forkButton;
  assert.ok(button); assert.equal(button.hidden, false); assert.equal(button.parentNode, f.ref.copyBtn.parentNode);
  assert.match(button.title, /不复制项目文件/);
  for (const change of [{ task: { ...task, status: 'running' } }, { task: { ...task, parent_id: 'x' } }, { task: { ...task, mode: 'team' } }, { text: ' ' }, { forkEventID: 0 }]) {
    f.Fork.decorate(f.ref, { ...f.entry, ...change }); assert.equal(button.hidden, true, JSON.stringify(change));
  }
  f.document.getElementById('chat-timeline').dataset.view = 'project';
  f.Fork.decorate(f.ref, f.entry); assert.equal(button.hidden, true, 'team/project view never offers Fork');
  f.document.getElementById('chat-timeline').dataset.view = 'bot'; f.ref.copyBtn.hidden = true;
  f.Fork.decorate(f.ref, f.entry); assert.equal(button.hidden, true, 'same visibility as the copy button');
  const team = forkFixture({ view: 'project' }); team.Fork.decorate(team.ref, team.entry); assert.equal(team.ref.forkButton, undefined);
  const dirless = forkFixture({ project: { id: 'direct_bot' } }); dirless.Fork.decorate(dirless.ref, dirless.entry);
  assert.equal(dirless.ref.forkButton.disabled, true); assert.match(dirless.ref.forkButton.title, /无工作目录/);
});

test('Fork posts the reply anchor with an idempotent request ID, reports failures in place and opens the branch', async () => {
  const result = { conversation_id: 'conv_new', project_id: 'p', employee_id: 'bot_a', source: { task_id: 'task_1', event_id: 42, conversation_id: 'c1' } };
  const f = forkFixture({ responses: [json(409, { code: 'conversation_busy', error: 'busy' }), json(201, result), json(200, { id: 'p' }), json(200, { id: 'conv_new', project_id: 'p' })] });
  f.Fork.decorate(f.ref, f.entry);
  await f.Fork.fork(f.ref);
  const [url, init] = f.calls[0];
  assert.equal(url, '/api/tasks/task_1/fork'); assert.equal(init.method, 'POST'); assert.equal(init.body.assistant_end_event_id, 42); assert.match(init.body.request_id, /^fork-[a-z0-9-]+$/);
  assert.match(f.ref.forkError.textContent, /分叉失败：原对话仍有排队、运行或维护中的工作.*原对话未改变。重试/);
  assert.equal(f.nav.length, 0, 'a failure never navigates');
  f.ref.forkError.find('text-btn').click(); await tick(); await tick(); await tick();
  assert.equal(f.calls[1][1].body.request_id, init.body.request_id, 'a manual retry reuses the same request ID');
  assert.deepEqual(f.nav, [['activate', 'p', 'project'], ['open', 'conv_new']]);
  assert.equal(f.ref.forkError.hidden, true);
  assert.match(f.document.getElementById('workspace-notice-text').textContent, /分叉自「.*」 · 12-06 \d\d:03 查看原处/);
  assert.equal(f.ref.forkButton.getAttribute('aria-busy'), 'false');
});

// --- Relink ---
function relinkFixture({ project = { id: 'p1', name: 'Alpha', root_path: '/gone', root_missing: true, binding_revision: 3 }, responses = [], picker = { path: '/new' } } = {}) {
  const f = load(['workspace-missing.js']), calls = [], reloads = [], notices = [];
  f.window.webkit = { messageHandlers: { chooseProjectDirectory: { postMessage: async () => picker } } };
  const state = { project, busy: false };
  const ui = f.window.BotsTeamWorkspaceMissing.create({ project: () => state.project, directoryless: () => false, english: () => false,
    notice: (text, error) => { notices.push([text, !!error]); f.document.getElementById('workspace-notice-text').textContent = text; },
    refresh() {}, busy: () => state.busy, recheck() { reloads.push('recheck'); },
    api: async (url, init) => { calls.push([url, init]); return responses.shift(); }, reload: async id => { reloads.push(id); } });
  const banner = () => f.document.getElementById('workspace-notice-text');
  const action = label => banner().findAll('workspace-notice-action').find(b => b.textContent.includes(label));
  return { ...f, ui, calls, reloads, notices, state, banner, action };
}

test('relocating a missing folder confirms in place, PATCHes with the binding revision and refreshes', async () => {
  const f = relinkFixture({ responses: [json(200, { project: { id: 'p1', root_path: '/new' }, binding_revision: 4 })] });
  f.ui.sync();
  assert.match(f.banner().textContent, /工作目录不存在：\/gone/); assert.ok(f.action('重新定位文件夹')); assert.ok(f.action('重新检测'));
  f.action('重新检测').click(); assert.deepEqual(f.reloads, ['recheck']);
  f.action('重新定位文件夹').click(); await tick();
  assert.match(f.banner().textContent, /把项目「Alpha」的工作目录改为 \/new？历史对话保留/);
  f.action('确认关联').click(); await tick(); await tick();
  assert.deepEqual(JSON.parse(JSON.stringify(f.calls[0])), ['/api/projects/p1/path', { method: 'PATCH', body: { path: '/new', expected_binding_revision: 3 } }]);
  assert.deepEqual(f.reloads, ['recheck', 'p1']); assert.equal(f.notices.at(-1)[0], '已重新定位到 /new');
  assert.equal(f.window.BotsTeamWorkspaceMissing.knownRevision('p1'), 4);
  // A cancelled picker changes nothing; a running task disables relocation.
  const g = relinkFixture({ picker: { cancelled: true } }); g.ui.sync(); g.action('重新定位文件夹').click(); await tick();
  assert.match(g.banner().textContent, /工作目录不存在/); assert.equal(g.calls.length, 0);
  g.state.busy = true; g.ui.sync(); assert.equal(g.action('重新定位文件夹').disabled, true); assert.match(g.action('重新定位文件夹').title, /任务运行中/);
});

test('relink errors keep the project unchanged and offer the right next step', async () => {
  const cases = [
    [json(409, { code: 'path_in_use', target_project_id: 'p2', target_project_name: 'Beta' }), /该文件夹已是项目「Beta」的工作目录.*本项目未改变/],
    [json(409, { code: 'stale_binding' }), /已在别处更新/],
    [json(409, { code: 'project_busy' }), /正在进行，结束后再重新定位/],
    [json(400, { code: 'invalid_path' }), /所选路径不可用/],
    [json(403, { code: 'inaccessible' }), /无法访问所选文件夹/],
    [json(500, { code: 'relink_failed', error: 'boom' }), /重新定位失败：boom。项目未改变/],
  ];
  for (const [response, pattern] of cases) {
    const f = relinkFixture({ responses: [response] });
    f.ui.sync(); f.action('重新定位文件夹').click(); await tick(); f.action('确认关联').click(); await tick(); await tick();
    assert.match(f.banner().textContent, pattern); assert.equal(f.notices.at(-1)[1], true, 'errors use the alert style');
    assert.equal(f.calls.length, 1, 'never retried automatically');
    const code = (await response.json()).code;
    if (code === 'path_in_use') { f.action('切换到「Beta」').click(); assert.deepEqual(f.reloads, ['p2']); }
    if (code === 'stale_binding') assert.deepEqual(f.reloads, ['p1'], 'a stale binding re-reads the project');
    if (code === 'project_busy') assert.ok(f.action('重试'));
  }
});

test('SSH projects type a remote path, and a newer project_path_changed refreshes once', async () => {
  const f = relinkFixture({ project: { id: 'p1', name: 'Remote', root_path: '/srv/gone', root_missing: true, remote: true, binding_revision: 1 } });
  f.ui.sync(); f.action('重新定位文件夹').click(); await tick();
  const input = f.banner().find('workspace-relink-path'); assert.ok(input, 'remote projects never open a local picker');
  input.value = '/srv/new'; f.action('下一步').click();
  assert.match(f.banner().textContent, /改为 \/srv\/new/);
  const fire = detail => f.window.dispatchEvent({ type: 'botsteam-project-path-changed', detail });
  fire({ project_id: 'p1', binding_revision: 1 }); assert.deepEqual(f.reloads, [], 'an already-known revision is ignored');
  fire({ project_id: 'other', binding_revision: 9 }); assert.deepEqual(f.reloads, []);
  fire({ project_id: 'p1', binding_revision: 2 }); assert.deepEqual(f.reloads, ['p1']);
  fire({ project_id: 'p0', binding_revision: 5, absorbed_project_id: 'p1' }); assert.deepEqual(f.reloads, ['p1', 'p0'], 'an absorbed placeholder moves to the surviving project');
});

test('the project stream sends the known binding revision and forwards project_path_changed without moving the cursor', () => {
  const sources = [];
  class EventSource { constructor(url) { this.url = url; this.listeners = {}; sources.push(this); } addEventListener(name, fn) { this.listeners[name] = fn; } close() {} }
  const f = load(['workspace-missing.js', 'project-history.js'], { EventSource });
  const ui = f.window.BotsTeamWorkspaceMissing.create({ project: () => ({ id: 'p1', binding_revision: 7 }), directoryless: () => false, english: () => false, notice() {}, refresh() {} });
  ui.sync();
  const got = [], streams = new f.window.BotsTeamProjectHistory.Streams({ project: () => 'p1', event: () => false, connect() {}, ready() {}, disconnected() {}, update() {} });
  f.window.addEventListener('botsteam-project-path-changed', e => got.push(e.detail));
  streams.select('p1', 'c1');
  assert.match(sources[0].url, /project_id=p1&conversation_id=c1&project_updates=1&after_id=0&binding_revision=7$/);
  sources[0].listeners.project_path_changed({ data: JSON.stringify({ project_id: 'p1', binding_revision: 8 }) });
  sources[0].listeners.project_path_changed({ data: JSON.stringify({ project_id: 'elsewhere', binding_revision: 9 }) });
  assert.deepEqual(JSON.parse(JSON.stringify(got)), [{ project_id: 'p1', binding_revision: 8 }]);
  assert.equal(streams.cursors.size, 0, 'the notification never advances a history cursor');
});

// --- Background command jobs ---
test('a background Bash receipt shows its job state and Stop, never success, and offers no notifyOnExit switch', async () => {
  const f = load(['command-jobs.js']), calls = [];
  const J = f.window.BotsTeamCommandJobs;
  J.attach({ api: async (url, init) => { calls.push([url, init]); return json(200, { job_id: 'job_1', state: 'stopped', background: true, revision: 3, output: 'tail', truncated: true }); } });
  const call = { name: 'bash', ended: true, taskID: 'task_1', summary: JSON.stringify({ job_id: 'job_1', state: 'running', background: true, notifyOnExit: false, revision: 1 }) };
  assert.equal(J.receipt({ ...call, summary: JSON.stringify({ job_id: 'job_1', state: 'exited', background: false }) }), null, 'foreground commands keep the ordinary row');
  assert.equal(J.receipt({ ...call, summary: 'plain stdout {"job_id":"x"}' }), null);
  const view = { outcome: '成功', active: false, error: false };
  J.adjust(view, call, false);
  assert.deepEqual({ ...view }, { outcome: '已转入后台 · 运行中', active: true, error: false, quietOutcome: false });
  const next = new f.Element('div'); let rerenders = 0;
  J.decorate(next, call, { english: false }, () => rerenders++);
  const box = next.find('command-job');
  assert.equal(box.dataset.state, 'running'); assert.doesNotMatch(box.textContent, /通知|notify/i);
  const stop = box.find('text-btn'); assert.equal(stop.textContent, '停止');
  stop.click(); await tick(); await tick();
  assert.deepEqual(JSON.parse(JSON.stringify(calls[0])), ['/api/tasks/task_1/command-jobs/job_1/stop', { method: 'POST', body: {} }]);
  assert.ok(rerenders >= 2);
  const after = new f.Element('div'); J.decorate(after, call, { english: true }, () => {});
  assert.match(after.textContent, /^Stopped.*tail.*kept only part of the output/s);
  const exited = { outcome: '', active: true, error: false };
  J.jobs.get('job_1').state = 'exited'; J.jobs.get('job_1').exitCode = 2; J.adjust(exited, call, false);
  assert.equal(exited.outcome, '✗ 退出码 2'); assert.equal(exited.error, true);
});

// --- MCP run limit ---
test('MCP settings show servers skipped by the 32-server Run limit', () => {
  const f = load(['dom.js', 'mcp.js']);
  const mcp = new f.window.BotsTeamMCP({ language: () => 'zh', project: () => ({ id: 'p' }), api: async () => json(200, {}) });
  mcp.apply({ revision: 1, servers: [], selected_ids: ['a'], skipped: [{ id: 'zz', reason: 'run_server_limit' }, { bad: 1 }] }, 'project');
  const notice = mcp.skippedNotice();
  assert.match(notice.textContent, /已超出单次任务 32 个服务的上限，以下 1 个服务不会在任务中启动：zz/);
  mcp.apply({ revision: 1, servers: [], selected_ids: ['a'], skipped: [] }, 'project');
  assert.equal(mcp.skippedNotice(), null);
});

test('index loads the new modules before app.js and app.js stays within its ratchet', () => {
  const html = fs.readFileSync(path.join(__dirname, '../web/index.html'), 'utf8'), app = fs.readFileSync(path.join(__dirname, '../web/app.js'), 'utf8');
  for (const name of ['compaction-summary.js', 'fork-reply.js', 'command-jobs.js']) assert.ok(html.indexOf(name) > 0 && html.indexOf(name) < html.indexOf('src="app.js"'), name);
  assert.match(html, /conversation-extras\.css/);
  assert.match(app, /"compaction_summary"\]\.includes\(ev\.type\)/, 'a live compaction re-renders the timeline');
  assert.match(app, /reload: async id =>/);
  assert.ok(app.split('\n').length <= 2485);
});
