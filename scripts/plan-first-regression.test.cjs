'use strict';
// 「先出方案」(P1-2) and E5 phase timings: the idle-only composer switch (defaul
// off, hidden for Loops / direct chats, disabled with a reason for ACP), the
// draft inside the team block ("待你确认" rows with member, task, dependencies and
// acceptance), comments per row with older revisions folded as "已被替换", one
// POST per decision with an unknown-reply lock that only reads receipts, cancel,
// the approved panel turning into the real team block in place, and on-demand
// phase timings in the member detail. With the switch off nothing changes.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

class El {
  constructor(tag = 'div') {
    this.tagName = String(tag).toUpperCase(); this.children = []; this.parentNode = null; this.dataset = {}; this.style = {}; this.attributes = {}; this.listeners = {};
    this._text = ''; this.hidden = false; this.disabled = false; this.checked = false; this.value = ''; this.title = ''; this.type = ''; this.open = false; this._classes = new Set();
    const self = this;
    this.classList = { add: (...c) => c.forEach(x => self._classes.add(x)), remove: (...c) => c.forEach(x => self._classes.delete(x)), contains: c => self._classes.has(c),
      toggle: (c, on) => { const v = on === undefined ? !self._classes.has(c) : !!on; if (v) self._classes.add(c); else self._classes.delete(c); return v; } };
  }
  get className() { return [...this._classes].join(' '); }
  set className(v) { this._classes = new Set(String(v || '').split(/\s+/).filter(Boolean)); }
  set textContent(v) { this._text = String(v); for (const c of this.children) c.parentNode = null; this.children = []; }
  get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
  get parentElement() { return this.parentNode; }
  get firstElementChild() { return this.children[0] || null; }
  detach(c) { const i = this.children.indexOf(c); if (i >= 0) this.children.splice(i, 1); c.parentNode = null; }
  appendChild(c) { c.parentNode?.detach(c); c.parentNode = this; this.children.push(c); return c; }
  append(...cs) { cs.forEach(c => this.appendChild(c)); }
  prepend(c) { c.parentNode?.detach(c); c.parentNode = this; this.children.unshift(c); }
  insertBefore(c, ref) { c.parentNode?.detach(c); const i = ref ? this.children.indexOf(ref) : -1; c.parentNode = this; this.children.splice(i < 0 ? this.children.length : i, 0, c); return c; }
  replaceChildren(...cs) { this._text = ''; for (const c of this.children) c.parentNode = null; this.children = []; this.append(...cs); }
  remove() { this.parentNode?.detach(this); }
  setAttribute(k, v) { this.attributes[k] = String(v); } getAttribute(k) { return this.attributes[k] ?? null; } removeAttribute(k) { delete this.attributes[k]; }
  addEventListener(k, fn) { (this.listeners[k] ||= []).push(fn); }
  dispatch(k, extra = {}) { const ev = { preventDefault() {}, stopPropagation() {}, ...extra }; for (const fn of this.listeners[k] || []) fn(ev); return ev; }
  click() { if (!this.disabled) this.dispatch('click'); }
  getBoundingClientRect() { return { width: 900, height: 0, top: 0, bottom: 0, left: 0, right: 0 }; }
  get clientWidth() { return 900; }
  scrollIntoView() {} focus() {}
  querySelector() { return null; } querySelectorAll() { return []; }
}
const all = el => el.children.flatMap(c => [c, ...all(c)]);
const byClass = (el, cls) => all(el).filter(c => c._classes?.has(cls));
const buttons = el => all(el).filter(c => c.tagName === 'BUTTON');
const button = (el, text) => buttons(el).find(c => c.textContent === text);
const tick = async (n = 12) => { for (let i = 0; i < n; i++) await new Promise(resolve => setImmediate(resolve)); };
const response = (body, status = 200) => ({ ok: status < 400, status, json: async () => body });
const WEB = path.join(__dirname, '../web');

function context(files) {
  const document = { body: new El('body'), createElement: tag => new El(tag), createElementNS: (_, tag) => new El(tag), getElementById: () => null, querySelectorAll: () => [], querySelector: () => null };
  const ctx = { window: {}, document, navigator: {}, console, Date, setTimeout: () => 0, clearTimeout() {}, requestAnimationFrame: () => 0 };
  vm.createContext(ctx);
  for (const file of files) vm.runInContext(fs.readFileSync(path.join(WEB, file), 'utf8'), ctx, { filename: file });
  return ctx;
}
const DIGEST = 'd'.repeat(64);
const planBody = (tasks = null) => ({ plan_id: 'impl-v1', summary: '实现与检查', tasks: tasks || [
  { key: 'backend', assigned_employee_id: 'be', title: '实现接口', description: '完整任务说明：新增 /api/x', acceptance: '通过接口测试', owned_paths: ['internal/api'] },
  { key: 'frontend', assigned_employee_id: 'fe', title: '页面', description: '页面', acceptance: '', depends_on: ['backend'] },
  { key: 'review', assigned_employee_id: 'rv', title: '审查', read_only: true, depends_on: ['backend', 'frontend'], dependency_task_ids: ['task_old'], acceptance: '无阻断问题' }
] });
const draft = (extra = {}) => ({ root_task_id: 'root', project_id: 'A', conversation_id: 'c1', draft_id: 'draft_1', revision: 1, state: 'awaiting_confirmation', plan_digest: DIGEST, plan: planBody(), comments: [], source_revision: 0, history: [], allowed_actions: ['approve', 'revise', 'cancel'], ...extra });
const rootTask = (extra = {}) => ({ id: 'root', project_id: 'A', conversation_id: 'c1', mode: 'leader', status: 'pending', plan_first: true, plan_state: 'awaiting_confirmation', phase: 'awaiting_confirmation', ...extra });

function fixture({ storage = new Map(), plan = () => response(draft()), lang = 'zh' } = {}) {
  const ctx = context(['dom.js', 'activity.js', 'messages.js', 'pipeline.js', 'todos.js', 'team-block.js', 'plan-first.js', 'phase-timings.js', 'member-detail.js']);
  const requests = [], notices = [], h = { plan, decision: body => response({ request_id: body.request_id, root_task_id: 'root', revision: body.revision, action: body.action, state: { approve: 'approved', cancel: 'cancelled', revise: 'superseded' }[body.action], ...(body.action === 'revise' ? { next_revision: body.revision + 1 } : {}) }), receipt: () => response({ code: 'plan_decision_not_found', error: 'plan_decision_not_found' }, 404) };
  let confirmAnswer = true, renders = 0, refreshes = 0;
  const api = async (url, options = {}) => {
    const body = options.body ? JSON.parse(JSON.stringify(options.body)) : undefined;
    requests.push({ url, method: options.method || 'GET', body });
    if (/\/plan\/decision\/[^/]+$/.test(url)) return h.receipt(url);
    if (url.endsWith('/plan/decision')) return h.decision(body);
    if (url.endsWith('/plan')) return h.plan();
    return response({}, 404);
  };
  const store = { getItem: k => storage.has(k) ? storage.get(k) : null, setItem: (k, v) => storage.set(k, String(v)), removeItem: k => storage.delete(k) };
  const names = { be: '后端', fe: '前端', rv: '审查' };
  const ui = new ctx.window.BotsTeamPlanFirst.PlanFirst({ api, language: () => lang, name: id => names[id] || '', notice: (t, e) => notices.push([t, !!e]), refresh: () => { refreshes++; }, render: () => { renders++; }, storage: store, confirm: () => confirmAnswer });
  return { ctx, ui, api, requests, notices, h, storage,
    posts: () => requests.filter(r => r.method === 'POST'), setConfirm: v => { confirmAnswer = v; }, renders: () => renders, refreshes: () => refreshes };
}
async function show(f, task = rootTask()) { f.ui.node(task); await tick(); return f.ui.node(task); }

test('availability: the switch is offered only for an idle team turn; ACP, missing planning and attachments disable it with a reason', () => {
  const { BotsTeamPlanFirst: P } = context(['dom.js', 'plan-first.js']).window;
  const leader = { id: 'lead', provider_id: 'openai', tool_capabilities: null };
  const base = { team: true, loop: false, directoryless: false, running: false, leader, attachments: false };
  assert.deepEqual({ ...P.availability(base) }, { visible: true, reason: '' });
  for (const hidden of [{ team: false }, { loop: true }, { directoryless: true }, { running: true }]) assert.equal(P.availability({ ...base, ...hidden }).visible, false, JSON.stringify(hidden));
  assert.equal(P.availability({ ...base, leader: { ...leader, provider_id: 'antigravity-acp' } }).reason, 'plan_first_acp_unsupported');
  assert.match(P.reasonText('plan_first_acp_unsupported', false), /ACP/);
  assert.equal(P.availability({ ...base, leader: { ...leader, tool_capabilities: ['files', 'shell'] } }).reason, 'planning_capability');
  assert.equal(P.availability({ ...base, leader: { ...leader, tool_capabilities: ['planning'] } }).reason, '');
  assert.equal(P.availability({ ...base, attachments: true }).reason, 'attachments');
  assert.match(P.requestID(), /^[a-f0-9]{32}$/);
});

test('switch off = zero change: non plan-first turns get no panel and no request', async () => {
  const f = fixture();
  for (const task of [rootTask({ plan_first: false, plan_state: undefined }), rootTask({ plan_first: undefined, plan_state: undefined }), rootTask({ plan_state: '' }), rootTask({ parent_id: 'x' })]) assert.equal(f.ui.node(task), null);
  await tick(); assert.equal(f.requests.length, 0);
  // App wiring: plan_first is only added when the switch is on and available; default off, not persisted.
  const app = fs.readFileSync(path.join(WEB, 'app.js'), 'utf8');
  assert.match(app, /const planFirstOn = new Map\(\);/);
  assert.match(app, /\.\.\.\(sendPlanFirst \? \{plan_first: true\} : \{\}\)/);
  assert.match(app, /const planFirstWanted = !queueNext && currentView\.type === "project" && planFirstOn\.get\(draftKey\(\)\) === true/);
  assert.doesNotMatch(app, /localStorage[^\n]*planFirstOn|planFirstOn[^\n]*localStorage/, 'the switch is never persisted');
  assert.match(app, /if \(planFirst\?\.visible && planFirst\.reason\) \{ showNotice/, 'on but unavailable: nothing is sent, never silently as a normal turn');
  assert.match(app, /if \(sendPlanFirst && attachmentSnapshot\?\.ids\?\.length\)/);
  const html = fs.readFileSync(path.join(WEB, 'index.html'), 'utf8');
  assert.match(html, /id="btn-plan-first" role="switch" aria-checked="false" hidden/);
  assert.ok(html.indexOf('plan-first.js') < html.indexOf('src="app.js"'));
  // No pending list in the chat: the reminder reuses the inbox and points at the team block.
  const notifications = fs.readFileSync(path.join(WEB, 'notifications.js'), 'utf8');
  assert.match(notifications, /#chat-timeline \[data-plan-draft-id=/);
  assert.ok(!fs.existsSync(path.join(WEB, 'pending-inbox.js')));
  // Timeline wiring: the draft sits in the turn's plan slot; the first real batch adopts it in place.
  assert.match(app, /const planDraftNode = !task\.parent_id && task\.plan_first && entry\.latest && !single \? planFirstUI\?\.node\(task\) \|\| null : null;/);
  assert.match(app, /if \(!node && block\) node = planFirstUI\?\.adopt\(rootID\) \|\| null;/);
  assert.match(app, /if\(ev\.type==="plan_decision"&&!replay\)planFirstUI\?\.changed\(ev\.task_id\);/);
  assert.match(app, /\["plan_decision","team_plan",/);
});

test('drafting shows progress only; the draft then waits for confirmation with one row per proposed work', async () => {
  const f = fixture({ plan: () => response(draft({ state: 'drafting', plan: {}, allowed_actions: [] })) });
  let el = await show(f, rootTask({ plan_state: 'drafting', phase: '' }));
  assert.match(el.textContent, /协调员正在出方案…/); assert.match(el.textContent, /确认执行之前不会创建任何成员任务/);
  assert.equal(buttons(el).length, 0, 'nothing to decide while drafting');
  f.h.plan = () => response(draft());
  el = await show(f);
  assert.equal(f.requests.filter(r => r.url === '/api/tasks/root/plan').length, 2, 're-read when the state changed');
  assert.equal(el.dataset.planDraftId, 'draft_1', 'the inbox reminder locates this block');
  assert.match(byClass(el, 'plan-first-status')[0].textContent, /待你确认/);
  const rows = byClass(el, 'plan-first-row');
  assert.equal(rows.length, 3);
  assert.deepEqual(rows.map(r => r.dataset.planKey), ['backend', 'frontend', 'review']);
  assert.match(rows[0].textContent, /后端实现接口/); assert.match(rows[0].textContent, /依赖：无，可立即开始/); assert.match(rows[0].textContent, /验收：通过接口测试/);
  assert.match(rows[1].textContent, /依赖：后端 · 实现接口/); assert.match(rows[1].textContent, /验收：未写明/);
  assert.match(rows[2].textContent, /只读/); assert.match(rows[2].textContent, /依赖：后端 · 实现接口、前端 · 页面、已完成任务 task_old/);
  assert.deepEqual(buttons(byClass(el, 'plan-first-bar')[0]).map(b => b.textContent), ['批注修改', '取消', '确认执行']);
});

test('批注修改: comments per row (plus an overall note), one revise request, and the old revision folds as 已被替换', async () => {
  const f = fixture();
  let el = await show(f);
  button(el, '批注修改').click();
  el = f.ui.node(rootTask());
  const areas = all(el).filter(n => n.tagName === 'TEXTAREA');
  assert.equal(areas.length, 4, 'three rows and one overall note');
  const submit = button(el, '提交修改意见');
  assert.equal(submit.disabled, true, 'nothing to send yet');
  const row = areas.find(a => a.id.includes('frontend')); row.value = '页面先做骨架'; row.dispatch('input');
  const overall = areas.find(a => a._classes.has('plan-first-overall')); overall.value = '整体压缩到两天'; overall.dispatch('input');
  assert.equal(submit.disabled, false);
  submit.click(); submit.click(); await tick();
  const [post] = f.posts();
  assert.equal(f.posts().length, 1);
  assert.equal(post.url, '/api/tasks/root/plan/decision');
  assert.match(post.body.request_id, /^[a-f0-9]{32}$/);
  assert.deepEqual({ ...post.body, request_id: 'x' }, { request_id: 'x', draft_id: 'draft_1', revision: 1, plan_digest: DIGEST, action: 'revise', comments: [{ key: 'backend', text: '总体意见（针对整个方案）：整体压缩到两天' }, { key: 'frontend', text: '页面先做骨架' }] });
  assert.equal(f.refreshes(), 1);
  // The coordinator drafts revision 2; revision 1 stays visible, folded and marked replaced.
  f.h.plan = () => response(draft({ draft_id: 'draft_2', revision: 2, state: 'drafting', plan: {}, allowed_actions: [], history: [draft({ state: 'superseded', comments: [{ key: 'frontend', text: '页面先做骨架' }] })] }));
  el = await show(f, rootTask({ plan_state: 'drafting' }));
  assert.match(el.textContent, /协调员正在根据你的意见重出方案…/); assert.match(el.textContent, /已提交修改意见，协调员正在重出第 2 版方案/);
  const old = byClass(el, 'plan-first-old')[0];
  assert.equal(old.tagName, 'DETAILS'); assert.equal(old.open, false, 'folded');
  assert.match(old.textContent, /第 1 版 · 已被替换/); assert.match(old.textContent, /页面先做骨架/);
  assert.equal(el.dataset.planDraftId, undefined, 'nothing to confirm while redrafting');
  f.h.plan = () => response(draft({ draft_id: 'draft_2', revision: 2, history: [draft({ state: 'superseded' })] }));
  el = await show(f);
  assert.match(byClass(el, 'plan-first-status')[0].textContent, /待你确认 · 第 2 版/);
  assert.doesNotMatch(el.textContent, /正在重出|已提交修改意见/, 'the new revision to confirm clears the earlier "drafting revision 2" note');
  assert.ok(button(el, '确认执行') && button(el, '批注修改'), 'revision 2 can be decided');
  assert.equal(byClass(el, 'plan-first-old').length, 1);
});

test('comment limits: over 12000 characters blocks sending instead of truncating', async () => {
  const f = fixture();
  let el = await show(f); button(el, '批注修改').click(); el = f.ui.node(rootTask());
  const area = all(el).find(n => n.tagName === 'TEXTAREA' && n.id.includes('backend'));
  area.value = 'x'.repeat(12001); area.dispatch('input');
  const count = byClass(el, 'plan-first-count')[0];
  assert.equal(count.dataset.over, 'true'); assert.match(count.textContent, /12001\/12000/);
  assert.equal(button(el, '提交修改意见').disabled, true);
  await f.ui.decide(f.ui.panels.get('root'), 'revise'); assert.equal(f.posts().length, 0);
});

test('确认执行: one POST despite double clicks, then the same element becomes the real team block in place', async () => {
  const f = fixture();
  let finish; f.h.decision = body => new Promise(resolve => { finish = () => resolve(response({ request_id: body.request_id, root_task_id: 'root', revision: 1, action: 'approve', state: 'approved', receipt: { tasks: [] } })); });
  const el = await show(f);
  const approve = button(el, '确认执行');
  approve.click(); approve.click(); await tick();
  assert.equal(f.posts().length, 1); assert.equal(f.posts()[0].body.action, 'approve'); assert.equal(f.posts()[0].body.comments, undefined);
  assert.ok(f.storage.has('botsteam_plan_decision:root'), 'known before the reply: a reload still checks this receipt');
  const busy = f.ui.node(rootTask());
  assert.ok(buttons(busy).every(b => b.disabled), 'locked while the request is in flight');
  await f.ui.decide(f.ui.panels.get('root'), 'approve'); assert.equal(f.posts().length, 1, 're-entry sends nothing');
  finish(); await tick();
  assert.equal(f.storage.has('botsteam_plan_decision:root'), false);
  assert.match(f.ui.node(rootTask({ plan_state: 'approved' })).textContent, /已确认/);
  // The DAG arrived (team_plan): the panel element is handed to the team block, same node, same place.
  const slot = new El('div'); slot.appendChild(el);
  const adopted = f.ui.adopt('root');
  assert.equal(adopted, el); assert.equal(el._classes.has('plan-first-block'), false); assert.equal(el._classes.has('team-block'), true);
  const block = new f.ctx.window.BotsTeamTeamBlock.UI({ employee: id => ({ id }), name: emp => emp.id, avatar() {}, refresh() {}, runs: () => [] });
  const tasks = [{ id: 'c-be', parent_id: 'root', assigned_employee_id: 'be', status: 'running', title: '实现接口' }];
  block.update(adopted, { plan: { tasks: [{ key: 'backend', task_id: 'c-be', assigned_employee_id: 'be', title: '实现接口' }] }, tasksByID: new Map(tasks.map(t => [t.id, t])), rootID: 'root', latest: true, english: false });
  assert.equal(adopted.parentNode, slot, 'still in the same place');
  assert.ok(byClass(adopted, 'team-chat-message').length === 1, 'now a normal running team block');
  assert.equal(byClass(adopted, 'plan-first-row').length, 0);
  assert.equal(f.ui.node(rootTask({ plan_state: 'approved' })), null, 'the panel never comes back');
  assert.equal(f.ui.adopt('root'), null, 'only the first batch takes it over');
});

test('a lost or unknown reply locks the plan; checking reads the receipt only and never re-sends', async () => {
  const storage = new Map();
  const f = fixture({ storage });
  f.h.decision = () => response({ code: 'plan_status_unknown', error: 'plan_status_unknown' }, 500);
  let el = await show(f);
  button(el, '确认执行').click(); await tick();
  el = f.ui.node(rootTask());
  assert.match(el.textContent, /操作状态未知，请刷新核实/);
  assert.equal(button(el, '确认执行'), undefined); assert.equal(button(el, '取消'), undefined);
  const lock = JSON.parse(storage.get('botsteam_plan_decision:root'));
  assert.equal(lock.action, 'approve'); assert.match(lock.request_id, /^[a-f0-9]{32}$/);
  assert.match(f.notices.at(-1)[0], /不会自动重发/);
  f.h.receipt = url => response({ request_id: lock.request_id, root_task_id: 'root', revision: 1, action: 'approve', state: 'approved' });
  button(el, '刷新核实').click(); await tick();
  assert.equal(f.requests.at(-1).url, `/api/tasks/root/plan/decision/${lock.request_id}`); assert.equal(f.requests.at(-1).method, 'GET');
  assert.equal(f.posts().length, 1, 'never re-posted');
  assert.equal(storage.has('botsteam_plan_decision:root'), false);
});

test('only definite 4xx refusals unlock: any 5xx (even with a code), unknown codes, network errors and off-contract receipts stay unknown', async () => {
  const unknown = [
    ['500 plan_status_unknown', () => response({ code: 'plan_status_unknown' }, 500)],
    ['5xx with a refusal code', () => response({ code: 'plan_busy', error: 'plan_busy' }, 503)],
    ['5xx with a stale code', () => response({ code: 'plan_stale' }, 500)],
    ['502 without a body', () => ({ ok: false, status: 502, json: async () => { throw new Error('html'); } })],
    ['409 with an unknown code', () => response({ code: 'something_else' }, 409)],
    ['a refusal code with the wrong status', () => response({ code: 'invalid_plan_decision' }, 409)],
    ['404 plan_not_found', () => response({ code: 'plan_not_found' }, 404)],
    ['network error', async () => { throw new Error('reset'); }],
    ['200 for another revision', body => response({ request_id: body.request_id, root_task_id: 'root', revision: 2, action: 'approve', state: 'approved' })],
    ['200 in a state approve cannot produce', body => response({ request_id: body.request_id, root_task_id: 'root', revision: 1, action: 'approve', state: 'cancelled' })],
    ['200 for another action', body => response({ request_id: body.request_id, root_task_id: 'root', revision: 1, action: 'cancel', state: 'cancelled' })],
    ['200 without a state', body => response({ request_id: body.request_id, root_task_id: 'root', revision: 1, action: 'approve' })]
  ];
  for (const [name, reply] of unknown) {
    const f = fixture(); f.h.decision = reply;
    const el = await show(f); button(el, '确认执行').click(); await tick();
    assert.ok(f.storage.has('botsteam_plan_decision:root'), `${name}: locked`);
    assert.match(f.ui.node(rootTask()).textContent, /操作状态未知，请刷新核实/, name);
    assert.equal(f.posts().length, 1, name);
  }
  for (const [code, status] of [['invalid_plan_decision', 400], ['csrf_required', 403], ['plan_stale', 409], ['plan_revision_conflict', 409], ['plan_request_conflict', 409], ['plan_busy', 409], ['plan_first_readonly_unavailable', 409]]) {
    const f = fixture(); f.h.decision = () => response({ code, error: code }, status);
    const el = await show(f); button(el, '确认执行').click(); await tick();
    assert.equal(f.storage.has('botsteam_plan_decision:root'), false, `${code}: a definite refusal`);
    assert.doesNotMatch(f.ui.node(rootTask()).textContent, /操作状态未知/, code);
  }
  // A revise receipt must name the next revision.
  const f = fixture(); f.h.decision = body => response({ request_id: body.request_id, root_task_id: 'root', revision: 1, action: 'revise', state: 'superseded' });
  let el = await show(f); button(el, '批注修改').click(); el = f.ui.node(rootTask());
  const area = all(el).find(n => n.tagName === 'TEXTAREA'); area.value = '改'; area.dispatch('input');
  button(el, '提交修改意见').click(); await tick();
  assert.ok(f.storage.has('botsteam_plan_decision:root'), 'revise receipt without next_revision is not accepted');
});

test('a delayed decision POST: checking finds no receipt yet, so the lock stays and nothing claims it did not run; the real receipt then settles it', async () => {
  // Page 1 sends 确认执行; the server is still working on it when the page reloads.
  const first = fixture();
  let finish; first.h.decision = body => new Promise(resolve => { finish = () => resolve(response({ request_id: body.request_id, root_task_id: 'root', revision: 1, action: 'approve', state: 'approved' })); });
  let el = await show(first); button(el, '确认执行').click(); await tick();
  const saved = first.storage, lock = JSON.parse(saved.get('botsteam_plan_decision:root'));
  assert.equal(lock.draft_id, 'draft_1'); assert.equal(lock.revision, 1);
  const reload = fixture({ storage: saved });
  el = await show(reload);
  assert.ok(reload.requests[0].url.startsWith('/api/tasks/root/plan/decision/'), 'the reload asks for the receipt');
  assert.ok(saved.has('botsteam_plan_decision:root'), 'an automatic "no record" never lifts the lock');
  // The user checks while the POST is still in flight: 404, the plan still waits at revision 1.
  for (let i = 0; i < 2; i++) {
    button(reload.ui.node(rootTask()), '刷新核实').click(); await tick();
    assert.ok(saved.has('botsteam_plan_decision:root'), `check ${i + 1}: still locked`);
    assert.match(reload.ui.node(rootTask()).textContent, /操作状态未知/);
    assert.doesNotMatch(reload.notices.at(-1)[0], /没有执行|可以重新操作/); assert.match(reload.notices.at(-1)[0], /可能仍在处理中/);
    assert.ok(!button(reload.ui.node(rootTask()), '确认执行') && !button(reload.ui.node(rootTask()), '取消'));
  }
  assert.equal(reload.posts().length, 0, 'checking never sends');
  assert.ok(reload.requests.filter(r => r.url === '/api/tasks/root/plan').length >= 2, 'each check also reads the latest plan');
  // The server commits: the plan_decision event re-reads the plan, which shows revision 1 decided, so the receipt is read again.
  reload.h.receipt = () => response({ request_id: lock.request_id, root_task_id: 'root', revision: 1, action: 'approve', state: 'approved' });
  reload.h.plan = () => response(draft({ state: 'approved', allowed_actions: [] }));
  reload.ui.changed('root'); reload.ui.node(rootTask({ plan_state: 'approved' })); await tick();
  assert.equal(saved.has('botsteam_plan_decision:root'), false, 'converged on the real receipt');
  assert.match(reload.ui.node(rootTask({ plan_state: 'approved' })).textContent, /已确认/);
  assert.equal(reload.posts().length, 0);
  // Page 1's own reply arrives late: it settles too, and nothing locks again.
  finish(); await tick();
  assert.equal(first.posts().length, 1); assert.match(first.ui.node(rootTask({ plan_state: 'approved' })).textContent, /已确认/);
});

test('a lost decision converges only when the plan proves it can no longer run: decided elsewhere and still no receipt', async () => {
  const f = fixture();
  f.h.decision = async () => { throw new Error('reset'); };
  let el = await show(f); button(el, '取消').click(); await tick();
  assert.ok(f.storage.has('botsteam_plan_decision:root'));
  // The turn was stopped elsewhere: revision 1 is cancelled and our request has no receipt.
  f.h.plan = () => response(draft({ state: 'cancelled', allowed_actions: [] }));
  const before = f.requests.length;
  button(f.ui.node(rootTask()), '刷新核实').click(); await tick();
  const checks = f.requests.slice(before);
  assert.deepEqual(checks.map(r => [r.method, r.url.replace(/[a-f0-9]{32}$/, 'ID')]).slice(0, 3), [['GET', '/api/tasks/root/plan/decision/ID'], ['GET', '/api/tasks/root/plan'], ['GET', '/api/tasks/root/plan/decision/ID']], 'receipt, latest plan, receipt again');
  assert.equal(f.storage.has('botsteam_plan_decision:root'), false);
  assert.match(f.notices.at(-1)[0], /没有生效：方案已被其他操作处理/);
  assert.equal(f.posts().length, 1);
  // A newer revision likewise proves the locked one is closed.
  const g = fixture(); g.h.decision = () => response({ code: 'plan_status_unknown' }, 500);
  el = await show(g); button(el, '确认执行').click(); await tick();
  g.h.plan = () => response(draft({ draft_id: 'draft_2', revision: 2, history: [draft({ state: 'superseded' })] }));
  button(g.ui.node(rootTask()), '刷新核实').click(); await tick();
  assert.equal(g.storage.has('botsteam_plan_decision:root'), false);
  assert.match(g.ui.node(rootTask()).textContent, /待你确认 · 第 2 版/);
  // But a receipt that appears in between wins.
  const h = fixture(); h.h.decision = () => response({ code: 'plan_status_unknown' }, 500);
  el = await show(h); button(el, '确认执行').click(); await tick();
  const id = JSON.parse(h.storage.get('botsteam_plan_decision:root')).request_id;
  let reads = 0; h.h.receipt = () => ++reads === 1 ? response({ code: 'plan_decision_not_found' }, 404) : response({ request_id: id, root_task_id: 'root', revision: 1, action: 'approve', state: 'approved' });
  h.h.plan = () => response(draft({ state: 'approved', allowed_actions: [] }));
  button(h.ui.node(rootTask()), '刷新核实').click(); await tick();
  assert.equal(h.storage.has('botsteam_plan_decision:root'), false); assert.match(h.notices.at(-1)?.[0] || '', /^(?!.*没有生效)/);
  assert.match(h.ui.node(rootTask({ plan_state: 'approved' })).textContent, /已确认/);
});

test('abnormal, unknown, regressed or contradictory plan states keep a lost decision locked', async () => {
  const abnormal = [
    draft({ state: 'drafting', allowed_actions: [] }),
    draft({ state: 'unknown', allowed_actions: [] }),
    draft({ state: '', allowed_actions: [] }),
    draft({ draft_id: 'other_draft', revision: 1, state: 'approved', allowed_actions: [] }),
    draft({ draft_id: 'draft_0', revision: 0, state: 'approved', allowed_actions: [] }),
    draft({ draft_id: 'draft_2', revision: 2, state: 'unknown', allowed_actions: [] }),
    draft({ draft_id: 'draft_1', revision: 2, state: 'awaiting_confirmation', allowed_actions: [] }),
    draft({ draft_id: 'draft_2', revision: 2, state: 'awaiting_confirmation', history: [draft({ state: 'awaiting_confirmation' })] })
  ];
  for (const bad of abnormal) {
    const f = fixture();
    f.h.decision = async () => { throw new Error('reset'); };
    const el = await show(f);
    button(el, '确认执行').click(); await tick();
    assert.ok(f.storage.has('botsteam_plan_decision:root'));
    f.h.plan = () => response(bad);
    button(f.ui.node(rootTask()), '刷新核实').click(); await tick();
    assert.ok(f.storage.has('botsteam_plan_decision:root'), `must remain locked for ${JSON.stringify({ id: bad.draft_id, rev: bad.revision, state: bad.state })}`);
    assert.doesNotMatch(f.notices.at(-1)?.[0] || '', /没有生效/);
    assert.equal(f.posts().length, 1);
  }
});

test('取消 needs a confirmation, sends one cancel without comments and ends with no member tasks', async () => {
  const f = fixture();
  let el = await show(f);
  f.setConfirm(false); button(el, '取消').click(); await tick();
  assert.equal(f.posts().length, 0, 'declined');
  f.setConfirm(true); button(el, '取消').click(); await tick();
  assert.equal(f.posts().length, 1); assert.deepEqual(Object.keys(f.posts()[0].body).sort(), ['action', 'draft_id', 'plan_digest', 'request_id', 'revision']);
  f.h.plan = () => response(draft({ state: 'cancelled', allowed_actions: [] }));
  el = await show(f, rootTask({ status: 'cancelled', plan_state: 'cancelled' }));
  assert.match(byClass(el, 'plan-first-status')[0].textContent, /已取消 · 本轮已结束，没有创建成员任务/);
  assert.equal(byClass(el, 'plan-first-fold')[0].tagName, 'DETAILS', 'the cancelled plan folds');
  assert.ok(!button(el, '确认执行'));
});

test('a definite refusal explains itself, leaves no lock and re-reads the plan', async () => {
  const f = fixture();
  f.h.decision = () => response({ code: 'plan_stale', error: 'plan_stale' }, 409);
  const el = await show(f);
  button(el, '确认执行').click(); await tick();
  assert.equal(f.storage.has('botsteam_plan_decision:root'), false);
  assert.match(f.notices.at(-1)[0], /方案依据的成员、模型或依赖已变化/);
  const before = f.requests.filter(r => r.url === '/api/tasks/root/plan').length;
  f.ui.node(rootTask()); await tick();
  assert.equal(f.requests.filter(r => r.url === '/api/tasks/root/plan').length, before + 1);
  assert.ok(button(f.ui.node(rootTask()), '确认执行'), 'can decide again');
});

test('E5: phase timings show only recorded phases, on demand in the member detail, and only for plan-first turns', async () => {
  const f = fixture();
  const T = f.ctx.window.BotsTeamPhaseTimings;
  const timing = { task_id: 'm1', dependency_wait_ms: 1530, slot_wait_ms: null, cache_warm_wait_ms: 0, execution_ms: 12670, user_wait_ms: 3020, complete: true };
  assert.deepEqual([...T.phases(timing).map(p => p.key)], ['dependency_wait_ms', 'execution_ms', 'user_wait_ms']);
  const view = T.render(timing, false);
  assert.equal(view.total, 1530 + 12670 + 3020);
  assert.deepEqual([...byClass(view.el, 'phase-timings-row').map(r => r.textContent)], ['依赖等待1.5 秒', '执行13 秒', '等待审批或回答3.0 秒']);
  assert.equal(byClass(view.el, 'phase-timings-seg').length, 3);
  assert.equal(T.render({ task_id: 'm1', execution_ms: null, complete: false }, false), null, 'nothing recorded: nothing shown');
  assert.match(T.render({ ...timing, complete: false }, false).el.textContent, /记录不完整/);
  // Requests: none for an ordinary team turn; one root read for a plan-first one.
  const requests = []; let changed = 0;
  const pt = new T.PhaseTimings({ api: async url => { requests.push(url); return response({ root_task_id: 'root', items: [timing] }); }, onChange: () => { changed++; } });
  const member = { id: 'm1', parent_id: 'root', project_id: 'A', status: 'completed' };
  assert.equal(pt.item(member, { id: 'root', plan_first: false }), null); await tick(); assert.equal(requests.length, 0);
  assert.equal(pt.item(member, { id: 'root', plan_first: true, status: 'completed' }), null); await tick();
  assert.deepEqual(requests, ['/api/tasks/root/phase-timings?project_id=A']); assert.equal(changed, 1);
  assert.equal(pt.item(member, { id: 'root', plan_first: true, status: 'completed' }).execution_ms, 12670); await tick();
  assert.equal(requests.length, 1, 'cached while nothing changed');
  // Member detail: a folded "阶段耗时" section when there is data; nothing otherwise.
  const D = f.ctx.window.BotsTeamMemberDetail, ctx = extra => ({ task: { id: 'm1', parent_id: 'root', status: 'completed' }, english: false, trace: new El('div'), open: {}, renderMessage() {}, localPath: p => p, openDiff() {}, ...extra });
  const root = new El('div'); D.render(root, ctx({ phases: view }));
  const fold = byClass(root, 'member-fold-phases')[0];
  assert.ok(fold); assert.equal(fold.open, false, 'on demand'); assert.match(fold.textContent, /阶段耗时 · 17 秒/);
  const plain = new El('div'); D.render(plain, ctx({})); assert.equal(byClass(plain, 'member-fold-phases').length, 0);
  // Nothing is added to the main timeline: the team block and messages never read timings.
  for (const file of ['team-block.js', 'messages.js', 'app.js']) assert.doesNotMatch(fs.readFileSync(path.join(WEB, file), 'utf8'), /phase-timings\?|BotsTeamPhaseTimings\.render/, file);
});

test('English labels for the switch reasons, the panel and the timings', async () => {
  const f = fixture({ lang: 'en' });
  const el = await show(f);
  assert.match(byClass(el, 'plan-first-status')[0].textContent, /Waiting for your confirmation/);
  assert.deepEqual(buttons(byClass(el, 'plan-first-bar')[0]).map(b => b.textContent), ['Comment for changes', 'Cancel', 'Confirm and run']);
  const P = f.ctx.window.BotsTeamPlanFirst;
  for (const code of Object.keys(P.REASONS)) { assert.match(P.reasonText(code, false), /[\u4e00-\u9fff]/); assert.ok(P.reasonText(code, true).length > 10); }
  // Every plan_* error code the backend can return is explained.
  const go = ['internal/store/plan_drafts.go', 'internal/engine/plan_first.go', 'internal/api/plan_first.go'].map(p => fs.readFileSync(path.join(__dirname, '..', p), 'utf8')).join('\n');
  const codes = new Set([...go.matchAll(/(?:errors\.New\(|planError\(w, \d+, )"((?:plan|invalid_plan)_[a-z_]+)"/g)].map(m => m[1]).filter(c => !['plan_read_failed', 'plan_not_found'].includes(c)));
  assert.ok(codes.size >= 8, `found ${codes.size} codes`);
  for (const code of codes) assert.ok(P.REASONS[code], `missing explanation for ${code}`);
});
