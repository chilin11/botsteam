'use strict';
// Menu bar projection (web/tray-status.js) over the real notification sync, inbox module and
// desktop/tray.cjs validation. Only the backend, RecentRail and the native Tray are stand-ins.
const { test } = require('node:test'), assert = require('node:assert/strict'), fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
const { createTray, parseSnapshot, menuRows } = require('../desktop/tray.cjs');
const read = file => fs.readFileSync(path.join(__dirname, '..', file), 'utf8');
const E = 'e'.repeat(32), SERVER = 'a'.repeat(32);
const flush = async (n = 30) => { for (let i = 0; i < n; i++) await new Promise(resolve => setImmediate(resolve)); };
const plain = value => JSON.parse(JSON.stringify(value));

class Node {
  constructor(tag) { this.tagName = tag; this.children = []; this.dataset = {}; this.attributes = {}; this.listeners = {}; this.hidden = true; this._text = ''; this.classList = { add() {}, remove() {}, toggle() {}, contains: () => false }; }
  get textContent() { return this._text + this.children.map(child => child.textContent).join(''); }
  set textContent(value) { this._text = String(value); this.children = []; }
  append(...kids) { this.children.push(...kids); }
  replaceChildren(...kids) { this.children = kids; }
  setAttribute(key, value) { this.attributes[key] = value; }
  addEventListener(name, fn) { this.listeners[name] = fn; }
  focus() { this.focused = (this.focused || 0) + 1; }
  find(id) { return this.id === id ? this : this.children.map(child => child.find(id)).find(Boolean); }
}
const action = (id, kind, extra = {}) => ({ id, kind, source_id: id.slice(2), read: false, task_id: 't1', run_id: 'r1', project_id: 'p1', conversation_id: 'c1', employee_id: '', loop_id: '', ...extra });
const row = (id, extra = {}) => ({ project_id: 'p1', project_name: '项目一', channel: 'project', conversation_id: id, employee_id: '', title: `会话 ${id}`, status: 'running', statusKnown: true, ...extra });

async function fixture({ bridge = true, saved = true, pending = [], running = [], boot = true } = {}) {
  const f = { pending, running, runningKnown: true, offline: false, language: 'zh', trays: [], pushes: [], notices: [], navigated: [], opened: [], filters: [], timers: [], requests: [], runningCalls: [], rows: [], shown: false };
  const container = f.container = new Node('div'), handlers = {}, card = f.card = new Node('div');
  class Tray { constructor() { f.trays.push(this); } setToolTip() {} setTitle(title) { this.title = title; } setContextMenu(menu) { this.menu = menu; } destroy() { this.destroyed = true; } }
  const win = { handlers: {}, on() {}, webContents: { on(name, fn) { win.handlers[name] = fn; } }, isDestroyed: () => false, isMinimized: () => false, show() {}, focus() {} };
  const main = f.main = createTray({ Tray, nativeImage: { createFromPath: () => ({ setTemplateImage() {} }) }, Menu: { buildFromTemplate: rows => ({ rows, on() {} }) }, iconPath: '', getWindow: () => win, language: () => f.language, load: () => saved, save() { f.saves = (f.saves || 0) + 1; }, send: detail => handlers['botsteam-tray-open']({ detail }) });
  main.attach(win); main.start(); f.navigate = () => win.handlers['did-navigate']();
  const ipc = fn => async value => { await null; return plain(fn(value === undefined ? undefined : plain(value))); };
  const window = { addEventListener: (name, fn) => { const old = handlers[name]; handlers[name] = event => { old?.(event); fn(event); }; }, focus() { f.focused = true; } };
  if (bridge) window.botsteamTray = f.bridge = { getSetting: ipc(() => main.setting()), setSetting: ipc(enabled => { if (f.saveFails) throw Error('disk'); return main.setting({ enabled }); }), snapshot: ipc(value => { f.pushes.push(value); return main.update(value); }) };
  const document = { visibilityState: 'visible', hasFocus: () => true, addEventListener() {}, createElement: tag => new Node(tag), getElementById: id => id === 'tray-settings' ? container : container.find(id) || null, querySelector: selector => f.shown && selector.includes('approval-inbox') ? card : null };
  const context = { window, document, console, Notification: undefined, setInterval() {}, setTimeout: (fn, ms) => { f.timers.push({ fn, ms }); return f.timers.length; }, clearTimeout() {} };
  vm.createContext(context); for (const file of ['web/dom.js', 'web/notification-sync.js', 'web/notifications.js', 'web/tray-status.js']) vm.runInContext(read(file), context);
  const json = body => ({ ok: true, status: 200, json: async () => body });
  const api = async url => { f.requests.push(url); if (!url.startsWith('/api/notifications')) throw Error(`unexpected ${url}`); f.during?.(); if (f.offline) throw Error('offline'); if (url.includes('receipt') || url.includes('presence')) return json({ ok: true });
    return json({ version: 1, server_id: SERVER, cursor: `${E}:1`, retained_from: `${E}:1`, more: false, reset: false, gap: false, items: [], read_ids: [], ignored_ids: [], pending: f.pending, presence: {} }); };
  f.sync = window.BotsTeamNotifications.init({ api, language: () => f.language, notice: text => f.notices.push(text), showModal() {}, hideModal() {}, navigate: async target => { f.navigated.push(target.conversation_id); return true; }, projectName: id => ({ p1: '项目一' })[id] || '', employeeName: id => ({ be: '后端' })[id] || '', refreshActions: async () => {} });
  const rail = { running: async age => { f.runningCalls.push(age); await f.runningGate; return { rows: f.running, known: f.runningKnown, at: 1 }; }, snapshot: () => ({ rows: f.rows }), actionableSnapshot: () => null, open: async target => { f.opened.push(target); return 'open'; }, openFilter: async kind => { f.filters.push(kind); return true; } };
  f.boot = async () => { f.tray = window.BotsTeamTrayStatus.init({ language: () => f.language, rail: () => rail, employeeName: id => ({ be: '后端' })[id] || '', projectName: id => ({ p1: '项目一' })[id] || '' }); await f.tray?.ready; await flush(); return f.tray; };
  f.round = async () => { await f.sync.poll(); await flush(); };
  f.click = async label => { const item = f.trays.at(-1).menu.rows.find(entry => entry.label?.includes(label)); assert.ok(item?.click, label); item.click(); await flush(); };
  f.labels = () => f.trays.at(-1).menu.rows.map(entry => entry.label).filter(Boolean); f.event = (name, event = { detail: {} }) => handlers[name](event);
  f.toggle = async checked => { const input = container.find('tray-status-enabled'); input.checked = checked; input.listeners.change(); await flush(); };
  await flush(); if (boot) await f.boot(); f.done = () => main.stop(); return f;
}

test('each finished sync round pushes one snapshot the menu accepts, with no timer or extra poller', async t => {
  const f = await fixture({ pending: [action('p:P1', 'permission_pending'), action('q:Q1', 'question_pending', { conversation_id: '', employee_id: 'be' }), action('c:C1', 'credential_pending', { project_id: '', conversation_id: '', task_id: '' }), action('l:L1:t9', 'loop_waiting', { source_id: 'L1', conversation_id: 'gone' }), action('q:Q2', 'question_pending', { project_id: 'other', conversation_id: 'x' }), action('q:Q3', 'question_pending')], running: [row('c2'), row('', { channel: 'direct', employee_id: 'be', title: '后端' }), ...['c3', 'c4', 'c5', 'c6'].map(id => row(id))] });
  t.after(f.done); f.rows = [row('c1', { title: '修复登录' })]; const before = f.pushes.length; await f.round();
  assert.equal(f.pushes.length, before + 1); const value = f.pushes.at(-1); assert.ok(parseSnapshot(value)); assert.deepEqual([value.known, value.pendingCount, value.runningCount, value.pending.length, value.running.length], [true, 6, 6, 5, 5]);
  assert.deepEqual(value.pending.map(item => item.title), ['修复登录', '后端', '', '项目一', '会话']); assert.deepEqual(value.running[1], { project_id: 'p1', channel: 'direct', conversation_id: '', employee_id: 'be', title: '后端' });
  assert.equal(f.trays[0].title, '6'); assert.deepEqual(f.labels().slice(0, 3), ['需要你处理 · 6', '等你授权 · 修复登录', '等你回答 · 后端']); assert.ok(f.labels().includes('另有 1 个…'));
  assert.ok(f.runningCalls.every(age => age === 5000)); await f.round(); assert.equal(f.pushes.length, before + 2, 'unchanged content is still renewed before it goes stale');
  assert.doesNotMatch(read('web/tray-status.js'), /setInterval|setTimeout|\bfetch\(|\/api\//); assert.ok(f.requests.every(url => url.startsWith('/api/notifications')), 'no title lookups');
});
test('titles never come from the action itself, and long names are bounded', async t => {
  const f = await fixture({ pending: [action('p:P1', 'permission_pending', { conversation_id: 'c9' })], running: [row('c2', { title: '😀'.repeat(9000) })] }); t.after(f.done);
  // Fields the backend might add later are dropped by the sync before they can reach a title.
  Object.assign(f.pending[0], { command: 'rm -rf /Users/me/secret', question: '密码是什么', path: '/Users/me/secret' }); await f.round();
  const text = JSON.stringify(f.pushes.at(-1)); assert.doesNotMatch(text, /rm -rf|密码|secret|P1.*command/); assert.equal(f.pushes.at(-1).pending[0].title, '项目一'); assert.equal([...f.pushes.at(-1).running[0].title].length, 80); assert.ok(f.pushes.at(-1).running[0].title.isWellFormed());
});
test('a failed sync, an unreadable running list and a late answer never show old numbers', async t => {
  const f = await fixture({ pending: [action('p:P1', 'permission_pending')] }); t.after(f.done); assert.equal(f.trays[0].title, '1');
  f.offline = true; await f.round(); assert.deepEqual(f.pushes.at(-1), { generation: 0, known: false, pendingCount: 0, runningCount: 0, pending: [], running: [] }); assert.equal(f.trays[0].title, ''); assert.match(f.labels()[0], /状态未知/);
  f.offline = false; f.runningKnown = false; await f.round(); assert.equal(f.pushes.at(-1).known, false);
  f.runningKnown = true; let release; f.runningGate = new Promise(resolve => { release = resolve; }); await f.round(); const count = f.pushes.length; f.offline = true; await f.round(); assert.equal(f.pushes.at(-1).known, false); release(); await flush(); assert.equal(f.pushes.length, count + 1, 'the older round is dropped');
});
test('an earlier page generation is read again once and pushed again once', async t => {
  const f = await fixture(); t.after(f.done); f.navigate(); const count = f.pushes.length; await f.round(); assert.deepEqual(f.pushes.slice(count).map(value => value.generation), [0, 1]); await f.round(); assert.equal(f.pushes.length, count + 3);
  f.bridge.snapshot = async value => { f.pushes.push(value); throw Error('Invalid tray snapshot'); }; await f.round(); assert.equal(f.pushes.length, count + 4, 'a rejected snapshot is not repeated');
});
test('a pending item is verified against a fresh sync before anything opens', async t => {
  const f = await fixture({ pending: [action('p:P1', 'permission_pending')] }); t.after(f.done); f.shown = true;
  await f.click('等你授权'); assert.deepEqual(f.navigated, ['c1']); assert.deepEqual(f.notices, []);
  f.pending = []; await f.click('等你授权'); assert.deepEqual(f.navigated, ['c1']); assert.deepEqual(f.notices, ['此项已处理或已过期。']);
  f.pending = [action('p:P1', 'permission_pending')]; await f.round(); f.offline = true; await f.click('等你授权'); assert.deepEqual(f.navigated, ['c1'], 'a cached item alone is not proof'); assert.match(f.notices[1], /无法核实/);
  assert.ok(f.requests.every(url => !/permissions|questions|cancel|tasks/.test(url)), 'no menu action decides, answers or stops');
});
test('typing while a menu item is being verified never moves the focus to the approval card', async t => {
  const f = await fixture({ pending: [action('p:P1', 'permission_pending')] }); t.after(f.done); f.shown = true;
  await f.click('等你授权'); assert.equal(f.card.focused, 1);
  f.during = () => f.event('input', { isTrusted: true }); await f.click('等你授权'); assert.equal(f.navigated.length, 2); assert.equal(f.card.focused, 1, 'a "y" meant for a draft cannot approve');
});
test('running items, overflow and home reuse the existing guarded paths', async t => {
  const f = await fixture({ pending: Array.from({ length: 6 }, (_, i) => action(`q:Q${i}`, 'question_pending')), running: ['c1', 'c2', 'c3', 'c4', 'c5', 'c6'].map(id => row(id, id === 'c2' ? { loop_id: 'loop1' } : {})) }); t.after(f.done);
  await f.click('会话 c2'); assert.equal(f.opened[0].loop_id, 'loop1', 'the full row lets RecentRail verify a Loop chat'); assert.equal(f.opened[0].conversation_id, 'c2');
  const more = f.trays[0].menu.rows.filter(entry => entry.label?.startsWith('另有')); for (const entry of more) entry.click(); await flush(); assert.deepEqual(f.filters, ['actionable', 'running']);
  await f.click('打开 BotsTeam'); assert.equal(f.focused, true); assert.equal(f.opened.length, 1);
});
test('the switch: on by default, off stops pushes and removes the icon at once, on brings both back', async t => {
  const f = await fixture({ pending: [action('p:P1', 'permission_pending')] }); t.after(f.done); const input = () => f.container.find('tray-status-enabled');
  assert.equal(f.container.hidden, false); assert.equal(input().checked, true); assert.equal(input().type, 'checkbox'); assert.match(f.container.textContent, /在菜单栏显示状态/); assert.equal(input().attributes['aria-describedby'], 'tray-status-hint');
  let release; f.runningGate = new Promise(resolve => { release = resolve; }); await f.round(); const count = f.pushes.length; await f.toggle(false); assert.equal(f.trays[0].destroyed, true); assert.equal(f.saves, 1); release(); await flush(); await f.round(); assert.equal(f.pushes.length, count, 'not even the round in flight'); assert.equal(f.sync.observers.size, 0);
  await f.toggle(true); assert.equal(f.trays.length, 2); assert.equal(f.trays[1].title, '1', 'filled without waiting for the next round'); assert.equal(f.sync.observers.size, 1);
  f.saveFails = true; await f.toggle(false); assert.equal(input().checked, true); assert.match(f.container.textContent, /未能保存/); assert.equal(f.sync.observers.size, 1, 'the unchanged setting keeps working');
  f.language = 'en'; f.event('botsteam-language'); assert.match(f.container.textContent, /Show status in menu bar/);
});
test('a saved "off" and platforms without the bridge observe nothing', async t => {
  const off = await fixture({ saved: false }); t.after(off.done); await off.round(); assert.equal(off.pushes.length, 0); assert.equal(off.runningCalls.length, 0); assert.equal(off.container.find('tray-status-enabled').checked, false);
  const web = await fixture({ bridge: false }); t.after(web.done); await web.round(); assert.equal(web.tray, null); assert.equal(web.container.hidden, true); assert.equal(web.runningCalls.length, 0); assert.equal(web.sync.observers.size, 0);
  assert.ok(menuRows(null, false).length);
});
