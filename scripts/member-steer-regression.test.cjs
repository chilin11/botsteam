'use strict';
// 定向补充 (P1-4): the "补充" button beside a running member's stop button, the
// "补充 → 某成员" chip above the input pinned to root / member task / member Run,
// per-conversation targets, the delivered-target cleanup (QA defect D) and the
// "ended, sending blocked" lock that never re-routes a draft (review #4).
const fs = require('node:fs'), vm = require('node:vm'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');

class Element {
  constructor(tag = 'div') { this.tagName = tag; this.children = []; this.dataset = {}; this.style = {}; this.attributes = {}; this.listeners = {}; this._text = ''; this.hidden = false; this.disabled = false; }
  set textContent(value) { this._text = String(value); for (const child of this.children) child.parentElement = null; this.children = []; }
  get textContent() { return this._text + this.children.map(child => child.textContent).join(''); }
  appendChild(child) { child.remove(); this.children.push(child); child.parentElement = this; return child; }
  append(...children) { children.forEach(child => this.appendChild(child)); }
  replaceChildren(...children) { for (const child of this.children) child.parentElement = null; this.children = []; this._text = ''; this.append(...children); }
  insertBefore(child, before) { child.remove(); const index = this.children.indexOf(before); this.children.splice(index < 0 ? this.children.length : index, 0, child); child.parentElement = this; return child; }
  remove() { if (this.parentElement) this.parentElement.children = this.parentElement.children.filter(child => child !== this); this.parentElement = null; }
  setAttribute(key, value) { this.attributes[key] = String(value); }
  getAttribute(key) { return this.attributes[key]; }
  addEventListener(key, fn) { this.listeners[key] = fn; }
}
const descendants = node => node.children.flatMap(child => [child, ...descendants(child)]);
const find = (node, cls) => descendants(node).filter(child => String(child.className).split(' ').includes(cls));

function load() {
  const c = { window: {}, document: { createElement: tag => new Element(tag), createElementNS: (_, tag) => new Element(tag) }, Date, setTimeout: () => 0, clearTimeout() {} };
  vm.createContext(c);
  for (const file of ['dom.js', 'activity.js', 'messages.js', 'pipeline.js', 'todos.js', 'team-block.js', 'member-steer.js']) vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'), c);
  return c.window;
}
const plan = { tasks: [{ key: 'fe', task_id: 'c-fe', assigned_employee_id: 'fe', title: 'Page' }, { key: 'be', task_id: 'c-be', assigned_employee_id: 'be', title: 'API' }, { key: 'rv', task_id: 'c-rv', assigned_employee_id: 'rv', title: 'Review', depends_on: ['fe'] }] };
const child = (id, emp, extra = {}) => ({ id, parent_id: 'root', assigned_employee_id: emp, status: 'pending', created_at: '2026-01-01T00:00:01Z', ...extra });
const names = { fe: '前端', be: '后端', rv: '审查' };

function teamUI(options = {}) {
  const W = load(), calls = { steer: [], stop: [] };
  let steerable = options.steerable || ((root, task) => task === 'c-fe'), steering = null;
  const block = new W.BotsTeamTeamBlock.UI({ employee: id => ({ id }), name: emp => names[emp.id] || emp.id, avatar() {}, refresh() {}, runs: () => [],
    interrupt: (root, emp) => calls.stop.push([root, emp]), interrupting: () => false,
    steer: (root, task, emp) => calls.steer.push([root, task, emp]), steerable: (root, task) => steerable(root, task), steering: task => task === steering });
  return { W, block, calls, setSteerable: fn => { steerable = fn; }, setSteering: id => { steering = id; } };
}
const render = (block, root, tasks) => block.update(root, { plan, tasksByID: new Map(tasks.map(t => [t.id, t])), rootID: 'root', latest: true, english: false });

test('the 补充 button sits beside the stop button of a running member only', () => {
  const { block, calls, setSteerable, setSteering } = teamUI(), root = block.create();
  const tasks = [child('c-fe', 'fe', { status: 'running' }), child('c-be', 'be', { status: 'running' }), child('c-rv', 'rv', { phase: 'waiting_dependency' })];
  render(block, root, tasks);
  const fe = root._messages.get('c-fe'), be = root._messages.get('c-be'), rv = root._messages.get('c-rv');
  assert.deepEqual(fe.steer.parentElement.children.map(n => n.className), ['team-chat-name', 'team-chat-status', 'team-chat-steer', 'team-chat-stop'], 'the steer button is right before stop');
  assert.equal(fe.steer.hidden, false); assert.equal(fe.steer.textContent, '↳ 补充');
  assert.equal(fe.steer.getAttribute('aria-label'), '补充给 前端（协调员同步收到副本）'); assert.equal(fe.steer.getAttribute('aria-pressed'), 'false');
  assert.equal(be.steer.hidden, true, 'the host decides which running members can take a targeted note');
  assert.equal(rv.steer.hidden, true, 'a waiting member has nothing to steer');
  fe.steer.listeners.click(); assert.deepEqual(calls.steer, [['root', 'c-fe', 'fe']]); assert.deepEqual(calls.stop, [], 'guiding never stops anyone');
  setSteering('c-fe'); render(block, root, tasks);
  assert.equal(fe.steer.getAttribute('aria-pressed'), 'true'); assert.equal(fe.steer.getAttribute('aria-label'), '取消补充给 前端，恢复整轮补充');
  // The member finishes or is being stopped: the entry disappears.
  render(block, root, [child('c-fe', 'fe', { status: 'running', control: { user_interrupted: true } }), ...tasks.slice(1)]);
  assert.equal(fe.steer.hidden, true, 'a stopping member has no steer entry');
  render(block, root, [child('c-fe', 'fe', { status: 'completed' }), ...tasks.slice(1)]);
  assert.equal(fe.steer.hidden, true, 'an ended member has no steer entry');
  setSteerable(() => false); render(block, root, tasks);
  assert.equal(fe.steer.hidden, true);
  fe.steer.listeners.click(); assert.equal(calls.steer.length, 1, 'a hidden entry does nothing');
});

function chip(scope = 'A:project:c1', lang = 'zh') {
  const W = load(), container = new Element('div'), notices = [], changes = [];
  let current = scope;
  const steer = new W.BotsTeamMemberSteer({ container, language: () => lang, scope: () => current, name: id => names[id] || '', changed: () => changes.push(1), notice: (text, error) => notices.push([text, !!error]), focus() {} });
  return { W, steer, container, notices, changes, setScope: v => { current = v; } };
}
const fe = (scope = 'A:project:c1', extra = {}) => ({ scope, rootID: 'root', taskID: 'c-fe', runID: 'fe-run-1', employeeID: 'fe', ...extra });

test('the chip says 补充 → 某成员 and pins root, member task and member Run; Esc or close cancels targeting', () => {
  const { steer, container, notices } = chip();
  assert.equal(container.hidden, true);
  assert.equal(steer.keydown({ key: 'Escape', preventDefault() {} }), false, 'Esc without a chip is left to others');
  assert.equal(steer.set(fe('A:project:c1', { runID: '' })), false, 'a member without a known Run cannot be targeted');
  assert.equal(steer.set(fe()), true);
  assert.equal(container.hidden, false); assert.match(container.textContent, /补充 → 前端/);
  const target = steer.get();
  assert.deepEqual({ ...target }, { scope: 'A:project:c1', rootID: 'root', taskID: 'c-fe', runID: 'fe-run-1', employeeID: 'fe', memberName: '前端', ended: false, reason: '' });
  assert.equal(find(container, 'steer-target-close')[0].getAttribute('aria-label'), '取消补充给 前端，恢复普通发送');
  let prevented = false, stopped = false;
  assert.equal(steer.keydown({ key: 'Escape', isComposing: true, preventDefault() {} }), false, 'IME composition keeps its Esc');
  assert.equal(steer.keydown({ key: 'Escape', preventDefault() { prevented = true; }, stopPropagation() { stopped = true; } }), true);
  assert.ok(prevented && stopped); assert.equal(container.hidden, true); assert.equal(steer.get(), null);
  assert.deepEqual(notices.at(-1), ['已取消定向补充，恢复为普通发送。', false]);
  steer.set(fe()); find(container, 'steer-target-close')[0].listeners.click();
  assert.equal(steer.get(), null);
});

test('defect D: a delivered note consumes its target, so the member finishing later reports nothing false', () => {
  const { steer, container, notices } = chip();
  steer.set(fe()); const used = steer.get();
  assert.equal(steer.sent(used), true);
  assert.equal(steer.get(), null); assert.equal(container.hidden, true);
  assert.equal(steer.sync(() => false, false), null);
  assert.equal(notices.length, 0, 'no "nothing was sent" after a confirmed delivery');
  // A newer choice made while the send was in flight is not consumed by the old reply.
  steer.set(fe()); const older = steer.get(); steer.set(fe('A:project:c1', { taskID: 'c-be', employeeID: 'be', runID: 'be-run' }));
  assert.equal(steer.sent(older), false); assert.equal(steer.get().taskID, 'c-be');
});

test('review #4: with a waiting draft an ended member or a new Run locks sending; only Esc / × / a new choice unlocks', () => {
  const { steer, container, notices } = chip();
  steer.set(fe());
  let liveRun = 'fe-run-1';
  const live = target => liveRun === target.runID;
  assert.equal(steer.sync(live, true).ended, false, 'the pinned Run is still running');
  liveRun = 'fe-run-2'; // the member restarted: the draft was written for the old Run
  const locked = steer.sync(live, true);
  assert.equal(locked.ended, true); assert.equal(steer.blocked(), true);
  assert.equal(container.hidden, false, 'the chip stays'); assert.match(container.textContent, /补充 → 前端 · 已结束，禁止发送/);
  assert.match(notices.at(-1)[0], /定向补充已锁定：草稿保留，不会发送。按 Esc 或点 × 取消定向后才能改发/); assert.equal(notices.at(-1)[1], true);
  assert.equal(steer.is('c-fe'), false, 'an ended target is not shown as the selected member');
  assert.equal(steer.sync(() => true, true).ended, true, 'a lock never lifts by itself');
  assert.equal(notices.length, 1, 'the lock is announced once');
  steer.set(fe('A:project:c1', { taskID: 'c-be', employeeID: 'be', runID: 'be-run' }));
  assert.equal(steer.blocked(), false, 'choosing a member again is an explicit new recipient');
  steer.sync(() => false, true); assert.equal(steer.blocked(), true);
  steer.keydown({ key: 'Escape', preventDefault() {} });
  assert.equal(steer.get(), null, 'Esc releases the draft for normal sending');
  // No draft waiting: the target is simply dropped with a truthful notice.
  steer.set(fe()); steer.sync(() => false, false);
  assert.equal(steer.get(), null); assert.deepEqual(notices.at(-1), ['前端 已结束，已取消对 TA 的定向补充。', false]);
  assert.ok(notices.every(([text]) => !/没有发送任何内容/.test(text)));
});

test('each conversation keeps its own target, including a locked one, across A → B → A', () => {
  const { steer, container, setScope } = chip();
  steer.set(fe());
  steer.sync(() => false, true); assert.equal(steer.blocked(), true);
  setScope('A:project:c2'); steer.render();
  assert.equal(container.hidden, true, 'B has no target'); assert.equal(steer.get(), null);
  steer.set(fe('A:project:c2', { taskID: 'c-be', employeeID: 'be', runID: 'be-run' }));
  assert.match(container.textContent, /补充 → 后端/);
  setScope('A:project:c1'); steer.render();
  assert.equal(steer.get().taskID, 'c-fe'); assert.equal(steer.blocked(), true, 'A is still locked on its ended member');
  assert.match(container.textContent, /补充 → 前端 · 已结束/);
  setScope('A:project:c2'); steer.render();
  assert.equal(steer.get().runID, 'be-run'); assert.equal(steer.blocked(), false);
});

test('with a persisted store: a pending send claims nothing, a restored target unlocks only on the same Run, and a receipt withdraws a stale lock notice', () => {
  const W = load(), container = new Element('div'), shown = [], dismissed = [], targets = new Map(), flights = new Set();
  const store = { target: k => targets.get(k) || null, setTarget: (k, t) => { const had = targets.has(k); if (t) targets.set(k, t); else targets.delete(k); return had; }, saveTarget() {}, sending: k => flights.has(k) };
  const steer = new W.BotsTeamMemberSteer({ container, language: () => 'zh', scope: () => 'A:project:c1', name: () => '', notice: (text, error) => { shown.push([text, !!error]); return shown.length; }, dismiss: token => dismissed.push(token), store });
  steer.set(fe()); const target = steer.get();
  assert.equal(target.memberName, '', 'no display name known yet'); assert.match(container.textContent, /补充 → fe/);
  flights.add('A:project:c1'); steer.render(); assert.match(container.textContent, /补充 → fe · 发送中…/);
  assert.equal(steer.sync(() => false, true).ended, false, 'the member ending while the request is pending is not a refusal');
  assert.deepEqual(shown, []);
  flights.delete('A:project:c1');
  steer.sync(() => false, true); assert.equal(target.ended, true); assert.equal(shown.length, 1);
  assert.equal(steer.sent(target, false), false, 'a kept (edited) draft keeps its target'); assert.deepEqual(dismissed, [1], 'but the delivery withdraws the stale lock notice');
  assert.equal(steer.get(), target);
  // A target read back after a reload: locked until the same Run is live.
  targets.set('A:project:c1', { scope: 'A:project:c1', rootID: 'root', taskID: 'c-fe', runID: 'fe-run-1', employeeID: 'fe', memberName: '前端', ended: true, reason: 'restored' });
  assert.equal(steer.blocked(), true); steer.render(); assert.match(container.textContent, /补充 → 前端 · 待确认仍在运行，暂不发送/);
  assert.equal(steer.sync(t => t.runID === 'fe-run-1', true).ended, false, 'the same Run is live: unlocked without a notice'); assert.equal(shown.length, 1);
  targets.get('A:project:c1').ended = true; targets.get('A:project:c1').reason = 'restored';
  assert.equal(steer.sync(() => false, true).reason, 'ended'); assert.match(shown.at(-1)[0], /已不在刷新前的那次运行中，定向补充保持锁定/);
  assert.equal(steer.sent(steer.get(), true), true); assert.equal(steer.get(), null); assert.deepEqual(dismissed, [1, 2]);
});

test('the persisted draft store keeps text, target and draftVersion together and only consumes the version it sent', () => {
  const storage = new Map(), local = { getItem: k => storage.get(k) || null, setItem: (k, v) => storage.set(k, v) }, c = { window: {}, setTimeout: () => 1, clearTimeout() {} };
  vm.createContext(c); vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/chat-state.js'), 'utf8'), c);
  const d = new c.window.BotsTeamChatState.Drafts(local), key = 'A:project:c1';
  d.set(key, 'note'); d.setTarget(key, { ...fe(key), memberName: '前端', ended: false, reason: '' });
  const v = d.begin(key); assert.equal(d.sending(key), true);
  d.set(key, 'note'); assert.equal(d.version(key), v, 'saving the same text is not a new draft');
  d.edit(key, 'note'); assert.ok(d.version(key) > v, 'a user edit is');
  assert.equal(d.settle(key, v, true), false); assert.equal(d.get(key), 'note'); assert.ok(d.target(key)); assert.equal(d.sending(key), false);
  const v2 = d.begin(key); assert.equal(d.settle(key, v2, true), true); assert.equal(d.get(key), undefined); assert.equal(d.target(key), null);
  d.set(key, 'kept'); d.setTarget(key, { ...fe(key), ended: true, reason: 'ended' }); d.set('B', 'plain'); d.flush();
  const back = new c.window.BotsTeamChatState.Drafts(local);
  assert.equal(back.get(key), 'kept'); assert.equal(back.target(key).reason, 'ended', 'an ended lock stays ended');
  d.setTarget(key, { ...fe(key), ended: false, reason: '' }); d.flush();
  assert.deepEqual({ ...new c.window.BotsTeamChatState.Drafts(local).target(key), scope: key }, { scope: key, rootID: 'root', taskID: 'c-fe', runID: 'fe-run-1', employeeID: 'fe', memberName: '', ended: true, reason: 'restored' }, 'an active target comes back locked as unproven');
  for (const raw of [JSON.stringify({ version: 1, drafts: [], targets: [[key, { rootID: 'r' }], [key, null], ['x', { rootID: 'r', taskID: 't', runID: 'u'.repeat(300) }]] })]) assert.equal(new c.window.BotsTeamChatState.Drafts({ getItem: () => raw }).target(key), null);
});

test('server refusals of a target are recognised; a changed root run is not', () => {
  const { MemberSteer } = { MemberSteer: load().BotsTeamMemberSteer };
  assert.equal(MemberSteer.targetGone('target member is no longer running or its run changed'), true);
  assert.equal(MemberSteer.targetGone('target does not belong to this turn'), true);
  assert.equal(MemberSteer.targetGone('the active run changed; refresh before steering'), false);
  assert.equal(MemberSteer.targetGone(''), false);
});
