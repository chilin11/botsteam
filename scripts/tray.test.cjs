'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { EventEmitter } = require('node:events');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { createTray, parseSnapshot, menuRows, cleanTitle, STALE_MS, MAX_BYTES } = require('../desktop/tray.cjs');

const root = path.join(__dirname, '..');
const read = file => fs.readFileSync(path.join(root, file), 'utf8');
const approval = (n, title = `会话${n}`) => ({ kind: 'permission_pending', id: `p:perm_${n}`, title });
const chat = (n, title = `任务${n}`) => ({ project_id: 'proj_1', channel: 'project', conversation_id: `conv_${n}`, employee_id: '', title });
const snap = (value = {}) => ({ generation: 0, known: true, pendingCount: 0, runningCount: 0, pending: [], running: [], ...value });
const busy = (value = {}) => snap({ pendingCount: 1, pending: [approval(1)], runningCount: 1, running: [chat(1)], ...value });

function fixture({ saved, language = 'zh' } = {}) {
  const trays = [], sent = [], log = [], saves = [], prefs = { language };
  class Tray {
    constructor(image) { this.image = image; this.title = ''; this.titles = []; this.menus = []; this.destroyed = 0; trays.push(this); }
    setToolTip(value) { this.toolTip = value; }
    setTitle(value) { this.title = value; this.titles.push(value); }
    setContextMenu(menu) { this.menus.push(menu); }
    get menu() { return this.menus.at(-1); }
    get labels() { return this.menu.items.map(item => item.type === 'separator' ? '—' : item.label); }
    click(label) { this.menu.items.find(item => item.label === label).click(); }
    destroy() { this.destroyed++; }
  }
  const Menu = { buildFromTemplate: items => Object.assign(new EventEmitter(), { items }) };
  const nativeImage = { createFromPath: file => ({ file, setTemplateImage(value) { this.template = value; } }) };
  const win = Object.assign(new EventEmitter(), { webContents: new EventEmitter(), minimized: false, destroyed: false,
    isDestroyed() { return this.destroyed; }, isMinimized() { return this.minimized; },
    restore() { this.minimized = false; log.push('restore'); }, show() { log.push('show'); }, focus() { log.push('focus'); } });
  const tray = createTray({ Tray, Menu, nativeImage, iconPath: '/app/trayTemplate.png', getWindow: () => win, send: value => sent.push(value),
    language: () => prefs.language, load: () => saved, save: value => saves.push(value) });
  tray.attach(win);
  return { tray, trays, sent, log, saves, prefs, win };
}

test('menu lists what needs the user, what is running, and only opens BotsTeam', () => {
  const f = fixture();
  f.tray.start();
  const [icon] = f.trays;
  assert.equal(icon.image.file, '/app/trayTemplate.png');
  assert.equal(icon.image.template, true, 'monochrome template image follows the menu bar colour');
  f.tray.update(snap({ pendingCount: 2, pending: [approval(1, '修复登录'), { kind: 'question_pending', id: 'q:ask_1', title: '发布说明' }], runningCount: 1, running: [chat(1, '重构支付模块')] }));
  assert.deepEqual(icon.labels, ['需要你处理 · 2', '等你授权 · 修复登录', '等你回答 · 发布说明', '运行中 · 1', '重构支付模块', '—', '打开 BotsTeam']);
  assert.deepEqual(icon.menu.items.filter(item => item.enabled === false).map(item => item.label), ['需要你处理 · 2', '运行中 · 1']);
  assert.equal(icon.title, '2');

  f.win.minimized = true;
  icon.click('等你授权 · 修复登录');
  assert.deepEqual(f.log, ['restore', 'show', 'focus']);
  icon.click('重构支付模块');
  icon.click('打开 BotsTeam');
  assert.deepEqual(f.sent, [{ kind: 'pending', id: 'p:perm_1' },
    { kind: 'conversation', project_id: 'proj_1', channel: 'project', conversation_id: 'conv_1', employee_id: '' }, { kind: 'home' }]);
  f.win.destroyed = true;
  icon.click('打开 BotsTeam');
  assert.equal(f.sent.length, 3, 'a destroyed window receives nothing');
  f.tray.stop();
});

test('running chats never put a number in the menu bar; idle and English states', () => {
  const f = fixture({ language: 'en' });
  f.tray.start();
  f.tray.update(snap({ runningCount: 3, running: [chat(1, 'A & B'), { project_id: 'direct_1', channel: 'direct', conversation_id: '', employee_id: 'bot_1', title: '' }] }));
  assert.equal(f.trays[0].title, '');
  assert.deepEqual(f.trays[0].labels, ['Running · 3', 'A && B', 'Untitled chat', '1 more…', '—', 'Open BotsTeam']);
  f.tray.update(snap());
  assert.deepEqual(f.trays[0].labels, ['No chats are running', '—', 'Open BotsTeam']);
  f.prefs.language = 'zh';
  f.tray.refresh();
  assert.deepEqual(f.trays[0].labels, ['目前没有运行中的会话', '—', '打开 BotsTeam']);
  f.tray.stop();
});

test('each group shows at most five items, then opens the filtered list', () => {
  const five = make => [1, 2, 3, 4, 5].map(n => make(n));
  const rows = menuRows(parseSnapshot(snap({ pendingCount: 7, pending: five(approval), runningCount: 6, running: five(chat) })), false);
  assert.deepEqual(rows.filter(row => row.open?.kind === 'filter'), [
    { label: '另有 2 个…', open: { kind: 'filter', filter: 'pending' } }, { label: '另有 1 个…', open: { kind: 'filter', filter: 'running' } }]);
  assert.equal(rows.filter(row => row.open?.kind === 'pending').length, 5);
  assert.equal(rows.filter(row => row.open?.kind === 'conversation').length, 5);
  assert.equal(parseSnapshot(snap({ pendingCount: 6, pending: [...five(approval), approval(6)] })), null);
});

test('titles lose control characters, line breaks and direction overrides, and stop at 28 characters', () => {
  assert.equal(cleanTitle('  修复\n登录\t\u0000页\u2028面\u202E\u200B  '), '修复 登录 页 面');
  assert.equal(cleanTitle('字'.repeat(28)), '字'.repeat(28));
  assert.equal(cleanTitle('字'.repeat(29)), `${'字'.repeat(27)}…`);
  assert.equal([...cleanTitle('😀'.repeat(40))].length, 28);
  assert.equal(cleanTitle('😀'.repeat(40)).isWellFormed(), true);
  assert.equal(cleanTitle('a\uD800b').isWellFormed(), true);
  assert.equal(parseSnapshot(busy({ pending: [approval(1, '甲\r\n乙')] })).pending[0].title, '甲 乙');
});

test('malformed snapshots are rejected and clear the old status', () => {
  const direct = { project_id: 'direct_1', channel: 'direct', conversation_id: '', employee_id: 'bot_1', title: '' };
  assert.ok(parseSnapshot(snap({ runningCount: 1, running: [direct] })));
  assert.ok(parseSnapshot(snap({ pendingCount: 2, pending: [{ kind: 'loop_waiting', id: 'l:loop_1:run_1', title: '' }, { kind: 'credential_pending', id: 'c:cred_1', title: '' }] })));
  const invalid = {
    'not an object': null, array: [], string: '{}',
    'extra field': snap({ url: 'https://example.com' }),
    'missing field': (({ running, ...rest }) => rest)(snap()),
    'custom prototype': Object.assign(Object.create({ x: 1 }), snap()),
    'text generation': snap({ generation: '0' }), 'negative generation': snap({ generation: -1 }),
    'known is not boolean': snap({ known: 1 }),
    'fractional count': snap({ pendingCount: 1.5 }), 'negative count': snap({ runningCount: -1 }), 'huge count': snap({ runningCount: 1e9 }),
    'more items than the count': snap({ pending: [approval(1)] }),
    'list is not an array': snap({ pending: { length: 0 } }), 'sparse list': snap({ pendingCount: 1, pending: new Array(1) }),
    'unknown kind': busy({ pending: [{ ...approval(1), kind: 'completed' }] }),
    'inherited kind': busy({ pending: [{ ...approval(1), kind: 'constructor' }] }),
    'id of another kind': busy({ pending: [{ ...approval(1), id: 'q:perm_1' }] }),
    'unsafe id': busy({ pending: [{ ...approval(1), id: 'p:../x y' }] }),
    'extra item field': busy({ pending: [{ ...approval(1), command: 'rm' }] }),
    'title is not text': busy({ running: [chat(1, 5)] }),
    'unknown channel': busy({ running: [{ ...chat(1), channel: 'loop' }] }),
    'project chat without id': busy({ running: [{ ...chat(1), conversation_id: '' }] }),
    'direct chat with conversation': busy({ running: [{ ...direct, conversation_id: 'conv_1' }] }),
    'path as reference': busy({ running: [{ ...chat(1), project_id: '/Users/me' }] }),
    'long reference': busy({ running: [{ ...chat(1), project_id: 'a'.repeat(193) }] }),
    'not JSON data': busy({ pending: [approval(1, 5n)] }),
    'UTF-8 size over the limit': busy({ pending: [approval(1, '字'.repeat(Math.ceil(MAX_BYTES / 3)))] }),
  };
  for (const [name, value] of Object.entries(invalid)) {
    const f = fixture();
    f.tray.start();
    f.tray.update(busy());
    assert.equal(f.trays[0].title, '1');
    assert.throws(() => f.tray.update(value), /Invalid tray snapshot/, name);
    assert.equal(f.trays[0].title, '', name);
    assert.equal(f.trays[0].labels[0], '状态未知 · 打开 BotsTeam 查看', name);
    f.tray.stop();
  }
});

test('status turns unknown after 10 seconds without a snapshot, and on known: false', t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const f = fixture();
  f.tray.start();
  const unknown = ['状态未知 · 打开 BotsTeam 查看', '—', '打开 BotsTeam'];
  assert.deepEqual(f.trays[0].labels, unknown, 'nothing is claimed before the first snapshot');
  f.tray.update(busy());
  t.mock.timers.tick(STALE_MS - 1);
  f.tray.update(busy());
  assert.equal(f.trays[0].menus.length, 2, 'an unchanged snapshot does not rebuild the menu');
  t.mock.timers.tick(STALE_MS - 1);
  assert.equal(f.trays[0].title, '1', 'each snapshot restarts the limit');
  t.mock.timers.tick(1);
  assert.equal(STALE_MS, 10000);
  assert.equal(f.trays[0].title, '');
  assert.deepEqual(f.trays[0].labels, unknown);
  f.tray.update(busy());
  f.tray.update(busy({ known: false }));
  assert.equal(f.trays[0].title, '');
  assert.deepEqual(f.trays[0].labels, unknown);
  f.tray.stop();
});

test('a new page load, crash or hang drops the status; snapshots from the earlier page are refused', () => {
  const f = fixture();
  f.tray.start();
  f.tray.update(busy());
  f.win.webContents.emit('did-navigate');
  assert.equal(f.trays[0].title, '');
  assert.deepEqual(f.tray.setting(), { enabled: true, generation: 1 });
  f.tray.update(busy({ generation: 1 }));
  assert.throws(() => f.tray.update(busy({ pendingCount: 9 })), /Stale tray snapshot/);
  assert.equal(f.trays[0].title, '1', 'a late snapshot does not disturb the current one');
  for (const fail of [() => f.win.webContents.emit('render-process-gone'), () => f.win.emit('unresponsive')]) {
    f.tray.update(busy({ generation: 1 }));
    assert.equal(f.trays[0].title, '1');
    fail();
    assert.equal(f.trays[0].title, '');
  }
  f.tray.stop();
});

test('an open menu is not replaced until it closes, but the number updates at once', async () => {
  const f = fixture();
  f.tray.start();
  f.tray.update(busy());
  const [icon] = f.trays, open = icon.menu;
  open.emit('menu-will-show');
  f.tray.update(snap());
  assert.equal(icon.title, '');
  assert.equal(icon.menu, open);
  open.emit('menu-will-close');
  assert.equal(icon.menu, open, 'the click that closed the menu still reaches it');
  await new Promise(setImmediate);
  assert.equal(icon.labels[0], '目前没有运行中的会话');
  f.tray.stop();
});

test('the setting defaults to on, is saved, and removes the icon at once', () => {
  const f = fixture();
  f.tray.start();
  f.tray.update(busy());
  assert.deepEqual(f.tray.setting(), { enabled: true, generation: 0 });
  for (const value of [true, 'off', {}, { enabled: 'no' }, { enabled: false, path: '/x' }]) assert.throws(() => f.tray.setting(value), /Invalid setting/);
  assert.deepEqual(f.saves, []);
  assert.deepEqual(f.tray.setting({ enabled: false }), { enabled: false, generation: 0 });
  assert.equal(f.trays[0].destroyed, 1);
  assert.deepEqual(f.tray.update(busy()), { enabled: false, generation: 0 }, 'a snapshot does not bring it back');
  assert.equal(f.trays.length, 1);
  f.tray.setting({ enabled: true });
  assert.deepEqual(f.saves, [false, true]);
  assert.equal(f.trays.length, 2);
  assert.equal(f.trays[1].labels[0], '状态未知 · 打开 BotsTeam 查看');
  f.tray.stop();

  const off = fixture({ saved: false });
  off.tray.start();
  assert.equal(off.trays.length, 0);
});

test('quitting or losing the window destroys the icon once, clears the timer and never recreates it', t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  for (const end of [f => f.tray.stop(), f => f.win.emit('closed')]) {
    const f = fixture();
    f.tray.start();
    f.tray.update(busy());
    const menus = f.trays[0].menus.length;
    end(f);
    end(f);
    f.tray.update(busy());
    t.mock.timers.tick(STALE_MS * 2);
    f.tray.refresh();
    f.tray.setting({ enabled: false });
    f.tray.setting({ enabled: true });
    f.tray.start();
    assert.equal(f.trays.length, 1);
    assert.equal(f.trays[0].destroyed, 1);
    assert.equal(f.trays[0].menus.length, menus);
  }
});

function runPreload(platform) {
  const exposed = {}, handlers = {}, events = [];
  const electron = {
    contextBridge: { exposeInMainWorld: (key, value) => { exposed[key] = value; },
      executeInMainWorld: ({ func, args = [] }) => vm.runInNewContext(`(${func})(...args)`, { args, window: { dispatchEvent: event => events.push(event) },
        CustomEvent: class { constructor(type, init) { this.type = type; this.detail = init.detail; } } }) },
    ipcRenderer: { invoke: (...args) => args, on: (channel, handler) => { handlers[channel] = handler; }, sendSync() {} },
  };
  vm.runInNewContext(read('desktop/preload.cjs'), { require: () => electron, process: { isMainFrame: true, platform },
    window: { addEventListener() {} }, document: { documentElement: { dataset: {} } } });
  return { exposed, handlers, events };
}

test('preload exposes one frozen narrow bridge on macOS and nothing elsewhere', () => {
  const { exposed, handlers, events } = runPreload('darwin'), json = value => JSON.parse(JSON.stringify(value));
  assert.deepEqual(Object.keys(exposed.botsteamTray).sort(), ['getSetting', 'setSetting', 'snapshot']);
  assert.ok(Object.isFrozen(exposed.botsteamTray));
  assert.deepEqual(json(exposed.botsteamTray.getSetting()), ['tray:setting']);
  assert.deepEqual(json(exposed.botsteamTray.setSetting(false)), ['tray:setting', { enabled: false }]);
  assert.deepEqual(json(exposed.botsteamTray.snapshot({ a: 1 })), ['tray:snapshot', { a: 1 }]);
  const targets = [{ kind: 'home' }, { kind: 'pending', id: 'p:perm_1' }, { kind: 'filter', filter: 'running' },
    { kind: 'conversation', project_id: 'proj_1', channel: 'project', conversation_id: 'conv_1', employee_id: '' }];
  for (const target of targets) handlers['tray:open']({}, { ...target, extra: 'dropped' });
  for (const bad of [null, {}, { kind: 'approve' }, { kind: 'constructor' }, { kind: 'pending' }, { kind: 'filter', filter: 1 }]) handlers['tray:open']({}, bad);
  assert.deepEqual(json(events), targets.map(detail => ({ type: 'botsteam-tray-open', detail })));
  for (const platform of ['win32', 'linux']) {
    const other = runPreload(platform);
    assert.equal(other.exposed.botsteamTray, undefined, platform);
    assert.equal(other.handlers['tray:open'], undefined, platform);
  }
});

test('desktop wiring: macOS only, trusted-sender IPC, removed on quit, shipped in the Mac package', () => {
  const main = read('desktop/main.cjs'), pack = read('desktop/package.cjs'), source = read('desktop/tray.cjs');
  assert.equal(main.match(/createTray\(/g).length, 1);
  assert.match(main, /if \(process\.platform === 'darwin'\) \{\s*tray = createTray\([\s\S]*?ipc\('tray:setting', tray\.setting\);\s*ipc\('tray:snapshot', tray\.update\);\s*\}/);
  assert.equal(main.match(/tray:(?:setting|snapshot)/g).length, 2);
  const throttle = main.indexOf("'IntensiveWakeUpThrottling'");
  assert.ok(throttle > 0 && throttle < main.indexOf('app.whenReady()'), 'a hidden window keeps syncing often enough for the 10s limit');
  assert.match(main, /prepare: \(\) => \{\s*quitting = true;\s*tray\?\.stop\(\);/);
  assert.match(main, /app\.on\('window-all-closed', \(\) => \{ if \(!shutdown\.started\) app\.quit\(\); \}\);/);
  assert.doesNotMatch(source, /BrowserWindow|loadURL|setInterval|fetch\(|require\(/);
  assert.match(pack, /'tray\.cjs'/);
  for (const [name, size] of [['trayTemplate.png', 18], ['trayTemplate@2x.png', 36]]) {
    assert.ok(pack.includes(`'${name}'`), name);
    const png = fs.readFileSync(path.join(root, 'resources/packaging', name));
    assert.equal(png.toString('latin1', 1, 4), 'PNG');
    assert.deepEqual([png.readUInt32BE(16), png.readUInt32BE(20)], [size, size]);
  }
});
