'use strict';
// Approval countdown (server expires_at, Date-corrected), strict scopes and the
// "this run" choice, 409/unknown outcomes that re-read without resending, the
// other-chat link, and locating a card from a team row. Runs the actual app.js code.
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
const assert = require('node:assert/strict'), { test } = require('node:test');
const web = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');
const app = web('app.js');
const tick = async (n = 4) => { for (let i = 0; i < n; i++) await new Promise(resolve => setImmediate(resolve)); };

class El {
  constructor(document, tag = 'div') {
    this.ownerDocument = document; this.tagName = tag.toUpperCase(); this.children = []; this.parentNode = null; this.dataset = {}; this.attributes = {}; this.listeners = {};
    this._text = ''; this.hidden = false; this.disabled = false; this.className = ''; this.scrollHeight = 20; this.clientHeight = 20; this.title = '';
    const classes = () => new Set(this.className.split(' ').filter(Boolean));
    this.classList = { add: c => { const s = classes(); s.add(c); this.className = [...s].join(' '); }, remove: c => { const s = classes(); s.delete(c); this.className = [...s].join(' '); },
      contains: c => classes().has(c), toggle: (c, on) => { const s = classes(); if (on ?? !s.has(c)) s.add(c); else s.delete(c); this.className = [...s].join(' '); } };
  }
  set textContent(v) { this._text = String(v); this.children = []; }
  get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
  get parentElement() { return this.parentNode; }
  appendChild(c) { return this.insertBefore(c, null); }
  append(...cs) { cs.forEach(c => this.appendChild(c)); }
  insertBefore(c, before) { c.remove(); const i = before ? this.children.indexOf(before) : -1; this.children.splice(i < 0 ? this.children.length : i, 0, c); c.parentNode = this; return c; }
  remove() { if (this.parentNode) this.parentNode.children.splice(this.parentNode.children.indexOf(this), 1); this.parentNode = null; }
  replaceChildren(...cs) { for (const c of [...this.children]) c.remove(); this._text = ''; this.append(...cs); }
  contains(n) { return n === this || this.children.some(c => c.contains(n)); }
  setAttribute(k, v) { this.attributes[k] = String(v); } getAttribute(k) { return this.attributes[k] ?? null; }
  addEventListener(k, fn) { this.listeners[k] = fn; }
  click() { if (!this.disabled) return this.listeners.click?.({}); }
  focus() { this.ownerDocument.activeElement = this; } scrollIntoView() { this.scrolled = (this.scrolled || 0) + 1; }
  all() { return this.children.flatMap(c => [c, ...c.all()]); }
  querySelector(selector) { const cls = selector.replace(/^\./, ''); return this.all().find(c => c.classList.contains(cls)) || null; }
  byClass(cls) { return this.all().filter(c => c.classList.contains(cls)); }
}
const response = (data, { ok = true, status = 200, date } = {}) => ({ ok, status, headers: { get: k => (k === 'Date' ? date ?? null : null) }, json: async () => data });
const NOW = Date.parse('2026-12-18T10:00:00Z');
const request = (extra = {}) => ({ id: 'perm1', task_id: 'task', run_id: 'run', project_id: 'p', employee_id: 'fe', capability: 'shell', resource: 'npm test -- --watch=false', reason: 'Run the checks', status: 'pending', created_at: new Date(NOW - 30000).toISOString(), expires_at: new Date(NOW + 90000).toISOString(), ...extra });

function fixture({ requests = [request()], rows = [], tasks = [{ id: 'task', title: 'Fix login', channel: 'project', conversation_id: '' }] } = {}) {
  const document = { activeElement: null };
  document.createElement = tag => new El(document, tag);
  const banner = new El(document, 'section'), inbox = new El(document), tip = new El(document, 'span');
  tip.className = 'approval-tip'; banner.append(tip, inbox);
  document.getElementById = id => ({ 'approval-banner': banner, 'approval-inbox': inbox })[id] || null;
  let now = NOW, handler = async () => response(requests, { date: new Date(now).toUTCString() });
  const calls = [], opened = [], intervals = [];
  const clock = { now: () => now };
  const context = {
    window: {}, document, Date: class extends Date { constructor(...a) { if (a.length) super(...a); else super(now); } static now() { return now; } },
    currentProject: { id: 'p' }, currentLang: 'en', currentView: { type: 'project', id: 'p' }, currentConversationId: '',
    permissionPollSequence: 0, permissionSnapshot: [], pendingCapabilities: new Map(), approvalCards: new Map(), resolvingPermissions: new Set(), approvalTicker: null,
    lastLoadedTasks: tasks, employees: [{ id: 'fe', name: 'Frontend' }], employeeDisplayName: e => e.name, t: key => key, questionInbox: null, questionDialog: null, permissionsManager: null,
    scheduleTimelineRender() {}, confirm: () => true, loadedTask: id => tasks.find(t => t.id === id),
    recentRail: { snapshot: () => ({ rows, known: true }), current: r => r.conversation_id === '' && r.channel === 'project', open: r => { opened.push(r); return Promise.resolve('attend'); } },
    apiFetch: (url, options) => { calls.push({ url, options: options && JSON.parse(JSON.stringify(options)) }); return handler(url, options); },
    setInterval: (fn, ms) => { intervals.push({ fn, ms }); return intervals.length; }, clearInterval: () => {}, setTimeout: () => 0, clearTimeout: () => {},
  };
  context.window.BotsTeamWorkspace = { isRemote: () => false, root: () => '/project' };
  vm.createContext(context);
  vm.runInContext(web('prompts.js'), context);
  context.approvalClock = new context.window.BotsTeamPrompts.ClockSkew();
  const predicate = app.match(/  function taskInCurrentView\(task\) \{[^]*?\n  \}/)[0];
  const names = ['pollPermissions', 'capabilityLabel', 'renderApprovalElsewhere', 'tickApprovals', 'locateApproval', 'renderPermissions', 'resolvePermission'];
  vm.runInContext(predicate, context);
  for (const name of names) { const fn = app.match(new RegExp(`  (?:async )?function ${name}\\([^]*?\\n  \\}`))?.[0]; assert.ok(fn, name); vm.runInContext(fn, context); }
  const card = () => context.approvalCards.get('perm1');
  const posts = () => calls.filter(c => c.options?.method === 'POST');
  return { context, banner, inbox, calls, posts, opened, intervals, card, setNow: v => { now = v; }, setAPI: fn => { handler = fn; }, clock };
}
const labels = ref => Array.from(ref.buttons, b => b.textContent);

test('decision order and scopes: strict once keeps deny/once; run needs run_allowed; old servers get no new button', () => {
  const { context } = fixture(), P = context.window.BotsTeamPrompts;
  assert.deepEqual([...P.approvalChoices(request())], [false, true, 'project'], 'an older server without run_allowed');
  assert.deepEqual([...P.approvalChoices(request({ run_allowed: true }))], [false, true, 'run', 'project']);
  assert.deepEqual([...P.approvalChoices(request({ allowed_scopes: ['once'], run_allowed: true }))], [false, true], 'strict once wins over run_allowed');
  assert.deepEqual([...P.approvalChoices(request({ allowed_scopes: ['once'], capability: 'computer_control' }))], [false, true]);
  assert.deepEqual([...P.approvalChoices(request({ capability: 'computer_observe' }))], [false, true, 'run', 'project'], 'desktop capabilities keep their run scope');
  assert.deepEqual([...P.approvalChoices(request({ allowed_scopes: ['once', 'run'], run_allowed: true }))], [false, true, 'run'], 'a listed scope set is never widened');
  assert.deepEqual([...P.approvalChoices(request({ allowed_scopes: ['once', 'project'] }))], [false, true, 'project']);
});

test('the card puts member · task first, shows the full command and the run scope beside its button', async () => {
  const f = fixture({ requests: [request({ run_allowed: true })] });
  await f.context.pollPermissions();
  const ref = f.card();
  assert.deepEqual(labels(ref), ['Deny', 'Allow once', 'Allow for this run', 'Always allow for project']);
  assert.equal(ref.buttons[3].className, 'approval-btn-deny approval-btn-secondary', 'always-allow is secondary');
  assert.equal(ref.desc.children[0], ref.head); assert.equal(ref.head.children[0].textContent, 'Frontend · Fix login');
  assert.equal(ref.resource.textContent, 'npm test -- --watch=false'); assert.equal(ref.more.hidden, true, 'a short command needs no toggle');
  assert.equal(ref.scope.hidden, false); assert.match(ref.scope.textContent, /only this Bot’s current run/);
  ref.resource.scrollHeight = 200; f.context.renderPermissions();
  assert.equal(ref.more.hidden, false); assert.equal(ref.more.textContent, 'Show full text'); ref.more.click();
  assert.equal(ref.resource.classList.contains('is-expanded'), true); assert.equal(ref.more.textContent, 'Show less');
  f.context.currentLang = 'zh'; f.context.renderPermissions();
  assert.deepEqual(labels(ref), ['拒绝', '仅这一次', '本轮允许', '此项目始终允许']); assert.match(ref.scope.textContent, /仅当前 Bot 的此次运行/);
  ref.buttons[2].click(); await tick();
  assert.deepEqual(f.posts()[0], { url: '/api/permissions/perm1/resolve', options: { method: 'POST', body: { allow: true, scope: 'run' } } });
  const strict = fixture({ requests: [request({ allowed_scopes: ['once'], run_allowed: true })] });
  await strict.context.pollPermissions();
  assert.deepEqual(labels(strict.card()), ['Deny', 'Allow once']); assert.equal(strict.card().scope.parentNode, null, 'no run note without the run choice');
});

test('countdown follows server expires_at corrected by the Date header: 30 s amber, 10 s note, 0 s locks allow and re-reads', async () => {
  const f = fixture();
  // The server clock runs 40 s ahead of this computer.
  f.setAPI(async () => response([request()], { date: new Date(f.clock.now() + 40000).toUTCString() }));
  await f.context.pollPermissions();
  const ref = f.card();
  assert.ok(Math.abs(f.context.approvalClock.offset() - 40000) <= 1000, 'Date header offset');
  assert.match(ref.countdown.textContent, /^0:(49|50|51) left$/); assert.equal(ref.card.dataset.urgency, 'normal'); assert.equal(ref.note.hidden, true);
  f.setNow(NOW + 25000); f.context.tickApprovals();
  assert.equal(ref.card.dataset.urgency, 'soon'); assert.match(ref.countdown.textContent, /^0:2\d left$/); assert.equal(ref.note.hidden, true);
  f.setNow(NOW + 42000); f.context.tickApprovals();
  assert.equal(ref.card.dataset.urgency, 'final'); assert.equal(ref.note.hidden, false); assert.match(ref.note.textContent, /About to expire/);
  assert.ok(ref.buttons.every(b => !b.disabled));
  const gets = f.calls.length;
  f.setNow(NOW + 51000); f.context.tickApprovals(); await tick();
  assert.equal(ref.card.dataset.urgency, 'expired'); assert.equal(ref.countdown.textContent, 'Expired');
  assert.deepEqual(Array.from(ref.buttons, b => b.disabled), [false, true, true], 'allow buttons lock; deny stays available');
  assert.equal(f.calls.length, gets + 1, 'one re-read at zero'); f.context.tickApprovals(); await tick(); assert.equal(f.calls.length, gets + 1, 'not once per tick');
  ref.buttons[1].disabled = false; ref.buttons[1].click(); await tick();
  assert.equal(f.posts().length, 0, 'never approves an expired request, and never auto-approves');
  f.setAPI(async () => response([], { date: new Date(NOW + 91000).toUTCString() })); await f.context.pollPermissions();
  assert.equal(f.inbox.children.length, 0, 'only the server removes it'); assert.equal(f.banner.classList.contains('active'), false);
  assert.ok(f.intervals.length >= 1 && f.intervals.every(i => i.ms === 1000));
  assert.doesNotMatch(app.slice(app.indexOf('function tickApprovals('), app.indexOf('function locateApproval(')), /resolvePermission|permission_expired|\/resolve/, 'the ticker cannot decide or fabricate an expiry');
});

test('the clock estimate converges across samples and restarts after a clock jump; no expires_at shows no countdown', () => {
  const { context } = fixture(), P = context.window.BotsTeamPrompts, skew = new P.ClockSkew();
  assert.equal(skew.offset(), 0); assert.equal(skew.sample('garbage', 0, 1), false);
  skew.sample(new Date(NOW).toUTCString(), NOW - 100, NOW + 100); skew.sample(new Date(NOW + 2000).toUTCString(), NOW + 1700, NOW + 1800);
  assert.ok(Math.abs(skew.offset()) <= 800, `stays near zero: ${skew.offset()}`);
  skew.sample(new Date(NOW + 3600000).toUTCString(), NOW + 3000, NOW + 3100);
  assert.ok(Math.abs(skew.offset() - 3597000) <= 1000, 'an impossible interval restarts from the newest sample');
  assert.equal(P.secondsLeft({ expires_at: '0001-01-01T00:00:00Z' }), null); assert.equal(P.secondsLeft({}), null);
  assert.equal(P.countdownView(null, true).level, 'none');
  assert.deepEqual([31, 30, 11, 10, 1, 0].map(s => P.countdownView(s, false).level), ['normal', 'soon', 'soon', 'final', 'final', 'expired']);
  assert.equal(P.countdownView(65, false).text, '剩余 1:05');
});

test('409 or an unknown outcome re-reads, never resends, and stays locked until a fresh read still lists it', async () => {
  for (const failure of [async () => response({ error: 'request expired' }, { ok: false, status: 409 }), async () => { throw new Error('network down'); }]) {
    const f = fixture(); await f.context.pollPermissions(); const ref = f.card();
    let gets = 0, release; const pendingGET = new Promise(resolve => { release = resolve; });
    f.setAPI((url, options) => options?.method === 'POST' ? failure() : (++gets, pendingGET));
    ref.buttons[1].click(); await tick();
    assert.equal(f.posts().length, 1); assert.equal(gets, 1, 'the list is read again');
    assert.match(ref.error.textContent, /Nothing was resent/); assert.equal(ref.uncertain, true);
    assert.ok(ref.buttons.every(b => b.disabled), 'locked while the outcome is unknown');
    ref.buttons[1].disabled = false; ref.buttons[1].click(); await tick(); assert.equal(f.posts().length, 1, 'no replay while unconfirmed');
    release(response([request()], { date: new Date(NOW).toUTCString() })); await tick(8);
    assert.equal(ref.uncertain, false); assert.ok(ref.buttons.every(b => !b.disabled)); assert.match(ref.error.textContent, /Still waiting for approval/);
    f.context.renderPermissions(); assert.match(ref.error.textContent, /Still waiting/, 'a cached render does not clear it again');
  }
  const ok = fixture(); await ok.context.pollPermissions();
  ok.setAPI((url, options) => options?.method === 'POST' ? response({ ok: true }) : response([]));
  ok.card().buttons[0].click(); await tick(8);
  assert.deepEqual(ok.posts()[0].options.body, { allow: false, scope: 'once' }); assert.equal(ok.context.approvalCards.size, 0);
});

test('approvals in other chats: counted once per pending request, one link that only navigates', async () => {
  const row = { project_id: 'p2', channel: 'project', conversation_id: 'b', title: 'Other', status: 'needs_attention', attention_type: 'permission', attention_id: 'perm-b', attention_task_id: 'tb', notification_id: 'p:perm-b', statusKnown: true };
  const sameProject = { project_id: 'p', channel: 'project', conversation_id: 'c', title: 'Sibling', status: 'needs_attention', attention_type: 'permission', attention_id: 'perm-c', attention_task_id: 'tc', notification_id: 'p:perm-c', statusKnown: true };
  const requests = [request(), request({ id: 'perm-c', task_id: 'tc' }), request({ id: 'perm-c2', task_id: 'tc' }), request({ id: 'unloaded', task_id: 'not-loaded-yet' })];
  const f = fixture({ requests, rows: [row, sameProject, { ...row, conversation_id: '', attention_id: 'mine' }] });
  await f.context.pollPermissions();
  const link = f.banner.querySelector('.approval-elsewhere');
  assert.equal(link.hidden, false); assert.equal(link.textContent, '3 more waiting in other chats →', 'perm-b, perm-c, perm-c2; the current chat and an unloaded task are not counted');
  assert.equal(f.inbox.children.length, 1, 'only this chat’s card is decidable here');
  link.click(); assert.deepEqual(f.opened.map(r => r.notification_id), ['p:perm-b']); assert.equal(f.posts().length, 0);
  f.context.currentLang = 'zh'; f.context.renderApprovalElsewhere(); assert.equal(link.textContent, '另有 3 项在其他会话等你 →');
  // No approval here: the banner still says where approvals wait, without the local title.
  f.setAPI(async () => response(requests.slice(1))); await f.context.pollPermissions();
  assert.equal(f.inbox.children.length, 0); assert.equal(f.banner.classList.contains('active'), true); assert.equal(f.banner.classList.contains('is-elsewhere-only'), true);
  const empty = fixture({ rows: [{ ...row, statusKnown: false }] }); await empty.context.pollPermissions();
  assert.equal(empty.banner.querySelector('.approval-elsewhere').hidden, true, 'unknown status never counts');
  const known = fixture({ requests: [request(), request({ id: 'other-thread', task_id: 'tx' })], tasks: [{ id: 'task', channel: 'project', conversation_id: '' }, { id: 'tx', channel: 'project', conversation_id: 'thread-x', title: 'X' }] });
  await known.context.pollPermissions(); const other = known.banner.querySelector('.approval-elsewhere');
  assert.equal(other.textContent, '1 more waiting in other chats →'); other.click();
  assert.deepEqual(JSON.parse(JSON.stringify(known.opened[0])), { project_id: 'p', channel: 'project', conversation_id: 'thread-x', employee_id: '', title: 'X', statusKnown: false });
});

test('a team row locates its member’s approval card without deciding it', async () => {
  const f = fixture(); await f.context.pollPermissions();
  assert.equal(f.context.locateApproval('task'), true); const ref = f.card();
  assert.equal(ref.card.classList.contains('is-located'), true); assert.equal(ref.card.scrolled, 1); assert.equal(f.context.document.activeElement, ref.card, 'focus lands on the card, not on an allow button');
  assert.equal(f.context.locateApproval('other'), false); assert.equal(f.posts().length, 0);
  assert.match(app, /locateApproval, capabilityLabel,/, 'team block receives the locator');
});
