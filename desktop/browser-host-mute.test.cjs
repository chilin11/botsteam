'use strict';
// Run: node --test desktop/browser-host-mute.test.cjs
// A fake `electron` module is injected so this runs under plain Node.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const v8 = require('node:v8');
const { EventEmitter } = require('node:events');

const log = [];
class FakeWebContents extends EventEmitter {
  constructor() { super(); this.url = ''; this.muted = false; this.destroyed = false; this.debugger = { isAttached: () => false }; this.navigationHistory = { canGoBack: () => false, canGoForward: () => false }; }
  setAudioMuted(value) { if (this.failMute) throw new Error('mute failed'); log.push(['mute', value]); this.muted = value; }
  loadURL(url) { log.push(['load', url, this.muted]); this.url = url; return Promise.resolve(); }
  getURL() { return this.url; } getTitle() { return ''; }
  isDestroyed() { return this.destroyed; } close() { this.destroyed = true; }
  setWindowOpenHandler() {}
}
class FakeView { constructor() { this.webContents = new FakeWebContents(); } setBounds(b) { this.bounds = b; } getBounds() { return this.bounds; } }
const contentView = () => ({ addChildView() {}, removeChildView() {} });
class FakeWindow { constructor() { this.contentView = contentView(); } loadURL() { return Promise.resolve(); } isDestroyed() { return false; } destroy() {} getContentSize() { return [1200, 800]; } }
const fakeElectron = {
  app: { getPath() { throw new Error('tests pass audioFile explicitly'); } },
  BrowserWindow: FakeWindow, WebContentsView: FakeView, nativeImage: {},
  session: { fromPartition: () => ({ setPermissionRequestHandler() {}, setPermissionCheckHandler() {}, setDevicePermissionHandler() {}, on() {}, webRequest: { onBeforeRequest() {} } }) },
};
require.cache[require.resolve('electron')] = { id: 'electron', filename: 'electron', loaded: true, exports: fakeElectron };
const { BrowserHost, AudioPreferences } = require('./browser-host.cjs');

const A = 'a'.repeat(32), B = 'b'.repeat(32);
const tmpFile = () => path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'bt-audio-')), 'Desktop', 'browser-audio.json');
function host(audioFile, states = []) {
  return new BrowserHost({ window: new FakeWindow(), baseURL: 'http://127.0.0.1:8080', audioFile, onState: s => states.push(s) });
}

test('a muted tab is muted before its first load; A does not affect B; reading hidden state creates no page', async () => {
  const file = tmpFile(), h = host(file);
  const hidden = await h.panel({ op: 'state', scope: A });
  assert.equal(h.pages.size, 0, 'state for an absent tab must not create a page');
  assert.deepEqual({ muted: hidden.muted, audible: hidden.audible, revision: hidden.revision, epoch: typeof hidden.host_epoch }, { muted: false, audible: false, revision: 0, epoch: 'string' });
  const muted = await h.panel({ op: 'set_muted', scope: A, muted: true, expected_revision: 0 });
  assert.equal(muted.muted, true); assert.ok(muted.revision > 0);
  assert.deepEqual(JSON.parse(fs.readFileSync(file, 'utf8')).muted[A] > 0, true);
  log.length = 0;
  h.page(A); h.page(B);
  assert.deepEqual(log, [['mute', true], ['load', 'about:blank', true], ['mute', false], ['load', 'about:blank', false]]);
  assert.equal((await h.panel({ op: 'state', scope: B })).muted, false);
});

test('mute survives navigation, LRU rebuild and restart, with monotonic revisions', async () => {
  const file = tmpFile(), states = [], h = host(file, states);
  const page = h.page(A), wc = page.view.webContents;
  const first = await h.panel({ op: 'set_muted', scope: A, muted: true, expected_revision: 0 });
  assert.equal(wc.muted, true);
  assert.equal(states.at(-1).muted, true);
  await h.panel({ op: 'navigate', scope: A, url: 'http://localhost:3000/' }).catch(() => {});
  assert.equal(wc.muted, true, 'navigation never unmutes');
  wc.emit('audio-state-changed', { audible: true });
  const audible = states.at(-1);
  assert.equal(audible.audible, true); assert.ok(audible.revision > first.revision);
  // LRU eviction and rebuild restore the preference before the first load.
  h.destroyPage(page); log.length = 0; h.page(A);
  assert.deepEqual(log.slice(0, 2), [['mute', true], ['load', 'about:blank', true]]);
  assert.ok((await h.panel({ op: 'state', scope: A })).revision > audible.revision, 'revision stays monotonic across rebuilds');
  // Restart: a new host reads the file before any page exists.
  const restarted = host(file); log.length = 0; restarted.page(A);
  assert.deepEqual(log[0], ['mute', true]);
  assert.notEqual(restarted.hostEpoch, h.hostEpoch);
});

test('set_muted is compare-and-set and failures restore the previous value', async () => {
  const file = tmpFile(), h = host(file);
  const wc = h.page(A).view.webContents;
  const muted = await h.panel({ op: 'set_muted', scope: A, muted: true, expected_revision: 0 });
  await assert.rejects(h.panel({ op: 'set_muted', scope: A, muted: false, expected_revision: muted.revision - 1 }), /changed; refresh/);
  await assert.rejects(h.panel({ op: 'set_muted', scope: A, muted: false, expected_revision: muted.revision + 5 }), /changed; refresh/);
  await assert.rejects(h.panel({ op: 'set_muted', scope: A, muted: 'yes', expected_revision: muted.revision }), /boolean/);
  // An audible push between read and write is not a conflict for a set.
  wc.emit('audio-state-changed', { audible: true });
  // Persist failure: live view is restored, preference unchanged.
  const original = h.audioPrefs.fs;
  h.audioPrefs.fs = { ...fs, writeFileSync() { throw new Error('disk full'); } };
  await assert.rejects(h.panel({ op: 'set_muted', scope: A, muted: false, expected_revision: muted.revision }), /disk full/);
  assert.equal(wc.muted, true); assert.equal(h.audioPrefs.isMuted(A), true);
  h.audioPrefs.fs = original;
  // Apply failure: nothing persisted.
  wc.failMute = true;
  await assert.rejects(h.panel({ op: 'set_muted', scope: A, muted: false, expected_revision: muted.revision }), /mute failed/);
  assert.equal(h.audioPrefs.isMuted(A), true); assert.ok(JSON.parse(fs.readFileSync(file, 'utf8')).muted[A]);
  wc.failMute = false;
  const unmuted = await h.panel({ op: 'set_muted', scope: A, muted: false, expected_revision: muted.revision });
  assert.equal(unmuted.muted, false); assert.equal(wc.muted, false);
  assert.equal(JSON.parse(fs.readFileSync(file, 'utf8')).muted[A], undefined);
  // Setting the current value is idempotent and does not bump the revision.
  assert.equal((await h.panel({ op: 'set_muted', scope: A, muted: false, expected_revision: unmuted.revision })).revision, unmuted.revision);
});

test('pushed states carry audio fields over IPC but the Go JSON state stays unchanged', async () => {
  const states = [], h = host(tmpFile(), states);
  h.page(A).view.webContents.emit('audio-state-changed', { audible: true });
  const pushed = states.at(-1);
  assert.deepEqual(Object.keys(JSON.parse(JSON.stringify(pushed))).sort(), ['can_go_back', 'can_go_forward', 'scope', 'title', 'url']);
  const cloned = v8.deserialize(v8.serialize(pushed));
  assert.equal(cloned.audible, true); assert.equal(cloned.muted, false); assert.equal(cloned.host_epoch, h.hostEpoch); assert.equal(typeof cloned.revision, 'number');
});

test('evicting an audible background page publishes a newer non-audible state once', () => {
  const states = [], h = host(tmpFile(), states);
  const page = h.page(A), wc = page.view.webContents;
  wc.url = 'http://localhost:3000/song';
  wc.emit('audio-state-changed', { audible: true });
  const audible = states.at(-1);
  assert.equal(audible.audible, true);
  h.destroyPage(page);
  const evicted = states.at(-1);
  assert.equal(states.length, 2, 'exactly one eviction push');
  assert.equal(evicted.scope, A); assert.equal(evicted.audible, false); assert.ok(evicted.revision > audible.revision);
  assert.equal(evicted.host_epoch, h.hostEpoch); assert.equal(evicted.url, 'http://localhost:3000/song');
  assert.deepEqual(Object.keys(JSON.parse(JSON.stringify(evicted))).sort(), ['can_go_back', 'can_go_forward', 'scope', 'title', 'url'], 'Go still receives only base fields');
  assert.equal(v8.deserialize(v8.serialize(evicted)).audible, false);
  // Late events from the destroyed view cannot mark the scope audible again.
  wc.destroyed = false; wc.emit('audio-state-changed', { audible: true });
  assert.equal(states.length, 2); assert.equal(h.audioState(A).audible, false);
  // A silent page, or a closing host, publishes nothing on destroy.
  const silent = h.page(B); h.destroyPage(silent); assert.equal(states.length, 2);
  const loud = h.page(A); loud.view.webContents.emit('audio-state-changed', { audible: true });
  const count = states.length; h.close(); assert.equal(states.length, count);
});

test('idle release keeps the tab mute: a playing tab is kept; a released tab reopens muted before it loads', async () => {
  let now = 0;
  const h = new BrowserHost({ window: new FakeWindow(), baseURL: 'http://127.0.0.1:8080', audioFile: tmpFile(), idleMs: 1000, now: () => now,
    timers: { setInterval: () => ({ unref() {} }), clearInterval() {} } });
  const wc = h.page(A).view.webContents; wc.url = 'http://localhost:3000/song';
  const muted = await h.panel({ op: 'set_muted', scope: A, muted: true, expected_revision: 0 });
  wc.emit('audio-state-changed', { audible: true }); now = 5000;
  assert.deepEqual(h.releaseIdle(), [], 'a tab that is playing (even muted) is never released');
  wc.emit('audio-state-changed', { audible: false });
  assert.deepEqual(h.releaseIdle(), [A]); assert.equal(wc.destroyed, true);
  const resting = await h.panel({ op: 'state', scope: A });
  assert.deepEqual([resting.muted, resting.audible, resting.url], [true, false, 'http://localhost:3000/song']);
  assert.ok(resting.revision > muted.revision, 'revision stays monotonic');
  // Unmuting a released tab needs no page and is applied when it reopens.
  const unmuted = await h.panel({ op: 'set_muted', scope: A, muted: false, expected_revision: resting.revision });
  assert.equal(unmuted.url, 'http://localhost:3000/song'); assert.equal(h.pages.size, 0);
  log.length = 0; await h.command({ scope: A, action: 'state' });
  assert.deepEqual(log.slice(0, 2), [['mute', false], ['load', 'http://localhost:3000/song', false]]);
});

test('audio preferences ignore invalid entries and stay bounded', () => {
  const file = tmpFile();
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, JSON.stringify({ v: 1, muted: { [A]: 1, 'not-a-scope': 2, [B]: 'x' } }));
  const prefs = new AudioPreferences(file);
  assert.equal(prefs.isMuted(A), true); assert.equal(prefs.muted.size, 1);
  for (let i = 0; i < 600; i++) prefs.muted.set(i.toString(16).padStart(32, '0'), i + 10);
  prefs.set(B, true);
  assert.equal(prefs.muted.size, 512); assert.equal(prefs.isMuted(B), true); assert.equal(prefs.isMuted(A), false, 'oldest entry dropped');
});
