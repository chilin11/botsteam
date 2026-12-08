'use strict';
// Windows input focus regressions in the Electron host (plain Node, fake electron).
// 1) Renderer confirm()/alert() leave the page blurred on Windows, so the preload
//    routes them to a window-owned message box (desktop/native-dialog.cjs).
// 2) A focused browser-panel guest that is hidden/closed hands keyboard focus back
//    to the app page instead of leaving the window with no focused page.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const vm = require('node:vm');
const { EventEmitter } = require('node:events');

class FakeWebContents extends EventEmitter {
  constructor(id) { super(); this.id = id; this.url = ''; this.destroyed = false; this.focused = false; this.debugger = { isAttached: () => false }; this.navigationHistory = { canGoBack: () => false, canGoForward: () => false }; }
  setAudioMuted() {} loadURL(url) { this.url = url; return Promise.resolve(); }
  getURL() { return this.url; } getTitle() { return ''; }
  isDestroyed() { return this.destroyed; } close() { this.destroyed = true; }
  setWindowOpenHandler() {}
  isFocused() { return this.focused; }
  focus() { focusLog.push(this.id); for (const wc of allContents) wc.focused = wc === this; }
}
const focusLog = [], allContents = [];
class FakeView { constructor() { this.webContents = new FakeWebContents('guest'); allContents.push(this.webContents); } setBounds(b) { this.bounds = b; } getBounds() { return this.bounds; } }
class FakeWindow {
  constructor(focused = true) { this.focused = focused; this.webContents = new FakeWebContents('app'); allContents.push(this.webContents); this.contentView = { addChildView() {}, removeChildView() {} }; }
  loadURL() { return Promise.resolve(); } isDestroyed() { return false; } destroy() {} getContentSize() { return [1200, 800]; } isFocused() { return this.focused; }
}
const fakeElectron = {
  app: { getPath() { throw new Error('tests pass audioFile explicitly'); } },
  BrowserWindow: FakeWindow, WebContentsView: FakeView, nativeImage: {},
  session: { fromPartition: () => ({ setPermissionRequestHandler() {}, setPermissionCheckHandler() {}, setDevicePermissionHandler() {}, on() {}, webRequest: { onBeforeRequest() {} } }) },
};
require.cache[require.resolve('electron')] = { id: 'electron', filename: 'electron', loaded: true, exports: fakeElectron };
const { BrowserHost } = require('../desktop/browser-host.cjs');
const { dialogOptions, installNativeDialogs, MAX_MESSAGE } = require('../desktop/native-dialog.cjs');

const A = 'a'.repeat(32), B = 'b'.repeat(32);
const audioFile = () => path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'bt-focus-')), 'Desktop', 'browser-audio.json');
const rect = { x: 600, y: 0, width: 500, height: 700 };

test('hiding or closing a focused browser guest returns keyboard focus to the app page', () => {
  const win = new FakeWindow(), host = new BrowserHost({ window: win, baseURL: 'http://127.0.0.1:8080', audioFile: audioFile(), onState() {} });
  host.present({ scope: A, visible: true, rect });
  const guest = host.pages.get(A).view.webContents;
  guest.focus(); focusLog.length = 0;
  host.present({ scope: A, visible: false }); // e.g. a settings modal or menu opened over the panel
  assert.deepEqual(focusLog, ['app']); assert.equal(win.webContents.focused, true);
  // An unfocused guest never steals or moves focus when hidden.
  host.present({ scope: A, visible: true, rect }); focusLog.length = 0;
  host.present({ scope: A, visible: false });
  assert.deepEqual(focusLog, []);
  // Switching to another session's page while the old guest is focused.
  host.present({ scope: A, visible: true, rect }); guest.focus(); focusLog.length = 0;
  host.present({ scope: B, visible: true, rect });
  assert.deepEqual(focusLog, ['app']);
  // Closing a focused guest.
  const other = host.pages.get(B); other.view.webContents.focus(); focusLog.length = 0;
  host.destroyPage(other);
  assert.deepEqual(focusLog, ['app']);
});

test('a background window is never focused by hiding its guest', () => {
  const win = new FakeWindow(false), host = new BrowserHost({ window: win, baseURL: 'http://127.0.0.1:8080', audioFile: audioFile(), onState() {} });
  host.present({ scope: A, visible: true, rect });
  host.pages.get(A).view.webContents.focus(); focusLog.length = 0;
  host.present({ scope: A, visible: false });
  assert.deepEqual(focusLog, []);
});

test('native dialog options: localized confirm/alert, bounded text, unknown kinds rejected', () => {
  assert.deepEqual(dialogOptions({ kind: 'confirm', message: '删除？' }, 'zh'), { type: 'question', title: 'BotsTeam', message: '删除？', buttons: ['确定', '取消'], defaultId: 0, cancelId: 1, noLink: true });
  assert.deepEqual(dialogOptions({ kind: 'alert', message: 'Done' }, 'en').buttons, ['OK']);
  assert.equal(dialogOptions({ kind: 'prompt', message: 'x' }, 'en'), null);
  assert.equal(dialogOptions(null, 'en'), null);
  assert.equal(dialogOptions({ kind: 'confirm', message: { toString() { return 'x'; } } }, 'en').message, '');
  assert.equal(dialogOptions({ kind: 'confirm', message: 'x'.repeat(MAX_MESSAGE + 10) }, 'en').message.length, MAX_MESSAGE + 1);
});

function nativeDialogs({ trusted = true, focused = true, response = 0, reject = false } = {}) {
  const ipcMain = new EventEmitter(), shown = [], win = new FakeWindow(focused);
  let finish;
  const dialog = { showMessageBox(owner, options) { shown.push([owner, options]); return new Promise((resolve, fail) => { finish = () => reject ? fail(new Error('closed')) : resolve({ response }); }); } };
  installNativeDialogs({ ipcMain, dialog, window: () => win, trusted: () => trusted, language: () => 'zh' });
  const ask = value => { const event = {}; ipcMain.emit('botsteam:native-dialog', event, value); return event; };
  return { win, shown, ask, finish: () => finish() };
}
const settle = () => new Promise(resolve => setImmediate(resolve));

test('confirm/alert: window-owned box, synchronous answer, focus handed back to the page', async () => {
  for (const [response, expected] of [[0, true], [1, false]]) {
    const d = nativeDialogs({ response }), event = d.ask({ kind: 'confirm', message: 'Discard?' });
    assert.equal(d.shown.length, 1); assert.equal(d.shown[0][0], d.win, 'owned by the app window');
    assert.equal('returnValue' in event, false, 'the renderer waits until the box closes');
    focusLog.length = 0; d.finish(); await settle();
    assert.equal(event.returnValue, expected);
    assert.deepEqual(focusLog, ['app']);
  }
  const alert = nativeDialogs({ response: 0 }), event = alert.ask({ kind: 'alert', message: 'Saved' });
  alert.finish(); await settle();
  assert.equal(event.returnValue, true); assert.deepEqual(alert.shown[0][1].buttons, ['确定']);
});

test('untrusted, re-entrant, malformed or failed dialogs answer Cancel; background windows keep focus', async () => {
  const untrusted = nativeDialogs({ trusted: false });
  assert.equal(untrusted.ask({ kind: 'confirm', message: 'x' }).returnValue, false); assert.equal(untrusted.shown.length, 0);
  const d = nativeDialogs();
  assert.equal(d.ask({ kind: 'bogus' }).returnValue, false);
  const first = d.ask({ kind: 'confirm', message: 'one' });
  assert.equal(d.ask({ kind: 'confirm', message: 'two' }).returnValue, false, 'never stacks a second box');
  d.finish(); await settle(); assert.equal(first.returnValue, true);
  const failed = nativeDialogs({ reject: true }), event = failed.ask({ kind: 'confirm', message: 'x' });
  failed.finish(); await settle(); assert.equal(event.returnValue, false);
  const background = nativeDialogs({ focused: false }), quiet = background.ask({ kind: 'confirm', message: 'x' });
  focusLog.length = 0; background.finish(); await settle();
  assert.equal(quiet.returnValue, true); assert.deepEqual(focusLog, []);
});

function runPreload(platform) {
  const sent = [], exposed = {}, mainWorld = { confirm: () => 'native', alert: () => 'native' };
  const electron = {
    contextBridge: {
      exposeInMainWorld(key, value) { exposed[key] = value; mainWorld[key] = value; },
      executeInMainWorld({ func, args = [] }) { return vm.runInNewContext(`(${func.toString()})(...args)`, { window: mainWorld, args, String }); },
    },
    ipcRenderer: { invoke() {}, on() {}, sendSync(channel, value) { sent.push([channel, value]); return value.kind === 'confirm' ? value.message === 'yes?' : undefined; } },
  };
  const source = fs.readFileSync(path.join(__dirname, '../desktop/preload.cjs'), 'utf8');
  vm.runInNewContext(source, { require: name => { assert.equal(name, 'electron'); return electron; }, process: { isMainFrame: true, platform }, window: { addEventListener() {} }, document: { documentElement: { dataset: {} } } });
  return { sent, exposed, mainWorld };
}

test('Windows preload routes the page\'s confirm/alert through the main process; other systems keep native dialogs', () => {
  const win = runPreload('win32');
  assert.equal(win.mainWorld.confirm('yes?'), true);
  assert.equal(win.mainWorld.confirm('no?'), false);
  assert.equal(win.mainWorld.alert(42), undefined);
  assert.equal(win.mainWorld.confirm(), false);
  assert.equal(JSON.stringify(win.sent), JSON.stringify([['botsteam:native-dialog', { kind: 'confirm', message: 'yes?' }], ['botsteam:native-dialog', { kind: 'confirm', message: 'no?' }],
    ['botsteam:native-dialog', { kind: 'alert', message: '42' }], ['botsteam:native-dialog', { kind: 'confirm', message: '' }]]));
  assert.ok(Object.isFrozen(win.exposed.botsteamNativeDialog));
  for (const platform of ['darwin', 'linux']) {
    const other = runPreload(platform);
    assert.equal(other.mainWorld.confirm('x'), 'native'); assert.equal(other.exposed.botsteamNativeDialog, undefined); assert.deepEqual(other.sent, []);
  }
});
