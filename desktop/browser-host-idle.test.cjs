'use strict';
// Run: node --test desktop/browser-host-idle.test.cjs
// Idle release of hidden Browser pages (upstream PI-Desktop #2805) and the vendored
// CDP changes it ships with: no Runtime.enable on attach (#2796) and screenshots
// bounded by devicePixelRatio at the source (#2730). A fake `electron` module is
// injected so this runs under plain Node.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { EventEmitter } = require('node:events');

const log = [];
class FakeWebContents extends EventEmitter {
  constructor() {
    super(); this.url = ''; this.title = ''; this.muted = false; this.destroyed = false; this.loading = false; this.audibleNow = false;
    this.debugger = { isAttached: () => false }; this.navigationHistory = { canGoBack: () => false, canGoForward: () => false };
  }
  setAudioMuted(value) { log.push(['mute', value]); this.muted = value; }
  loadURL(url) { log.push(['load', url, this.muted]); this.url = url; return this.pendingLoad || Promise.resolve(); }
  getURL() { if (this.destroyed) throw new Error('destroyed'); return this.url; } getTitle() { return this.title; }
  isLoading() { return this.loading; } isCurrentlyAudible() { return this.audibleNow; }
  isDestroyed() { return this.destroyed; } close() { this.destroyed = true; log.push(['close', this.url]); }
  isFocused() { return false; } setWindowOpenHandler() {}
}
class FakeView { constructor() { this.webContents = new FakeWebContents(); } setBounds(b) { this.bounds = b; } }
class FakeWindow {
  constructor() { this.children = new Set(); this.contentView = { addChildView: v => this.children.add(v), removeChildView: v => this.children.delete(v) }; this.webContents = new FakeWebContents(); }
  loadURL() { return Promise.resolve(); } isDestroyed() { return false; } destroy() {} getContentSize() { return [1200, 800]; } isFocused() { return false; }
}
const images = [];
const fakeImage = (width, height) => ({ isEmpty: () => false, getSize: () => ({ width, height }),
  resize: size => { images.push(['resize', size.width, size.height]); return fakeImage(size.width, size.height); }, toJPEG: () => Buffer.from('jpeg') });
const fakeElectron = {
  app: { getPath() { throw new Error('tests pass audioFile explicitly'); } },
  BrowserWindow: FakeWindow, WebContentsView: FakeView,
  nativeImage: { createFromBuffer: buffer => { const [w, h] = buffer.toString().split('x').map(Number); return fakeImage(w, h); } },
  session: { fromPartition: () => ({ setPermissionRequestHandler() {}, setPermissionCheckHandler() {}, setDevicePermissionHandler() {}, on() {}, webRequest: { onBeforeRequest() {} } }) },
};
require.cache[require.resolve('electron')] = { id: 'electron', filename: 'electron', loaded: true, exports: fakeElectron };
const { BrowserHost, IDLE_RELEASE_MS } = require('./browser-host.cjs');
const { BrowserCdp, layoutDevicePixelRatio, isAllowedCdpMethod } = require('./vendor/pi-browser-cdp/browser-cdp.cjs');

const A = 'a'.repeat(32), B = 'b'.repeat(32), C = 'c'.repeat(32);
const MIN = 60 * 1000;
const audioFile = () => path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'bt-idle-')), 'browser-audio.json');
function fixture(options = {}) {
  let clock = 1_000_000;
  const timers = { intervals: [], cleared: [], setInterval(fn, ms) { const t = { fn, ms, unrefed: false, unref() { this.unrefed = true; return this; } }; this.intervals.push(t); return t; }, clearInterval(t) { this.cleared.push(t); } };
  const win = new FakeWindow(), states = [];
  const host = new BrowserHost({ window: win, baseURL: 'http://127.0.0.1:8080', audioFile: audioFile(), onState: s => states.push(s), timers, now: () => clock, ...options });
  return { host, win, timers, states, advance: ms => { clock += ms; }, now: () => clock };
}
// A hidden page that has been to a real URL and then sat unused.
async function visited(f, scope, url = `http://localhost:3000/${scope.slice(0, 1)}`) {
  await f.host.command({ scope, action: 'navigate', url });
  const page = f.host.pages.get(scope); page.view.webContents.title = `Title ${scope.slice(0, 1)}`;
  return page;
}
const present = (f, scope) => f.host.panel({ op: 'present', scope, visible: true, rect: { x: 10, y: 10, width: 600, height: 400 } });

test('the idle sweep uses an injected, unref’d timer, defaults to 30 minutes and stops on close', () => {
  assert.equal(IDLE_RELEASE_MS, 30 * MIN);
  const f = fixture({ idleMs: undefined });
  assert.equal(f.host.idleMs, 30 * MIN, 'default threshold');
  assert.equal(f.timers.intervals.length, 1); const [timer] = f.timers.intervals;
  assert.equal(timer.unrefed, true, 'never keeps the process alive'); assert.ok(timer.ms >= 1000 && timer.ms <= 60000);
  f.host.close(); assert.deepEqual(f.timers.cleared, [timer]);
  const off = fixture({ idleMs: 0 }); assert.equal(off.timers.intervals.length, 0, 'idleMs <= 0 disables release');
  assert.deepEqual(off.host.releaseIdle(), []);
});

test('a hidden, unselected, quiet page is released after the threshold; its URL and title remain visible', async () => {
  const f = fixture({ idleMs: 30 * MIN });
  const page = await visited(f, A), wc = page.view.webContents;
  f.advance(29 * MIN); f.timers.intervals[0].fn();
  assert.equal(f.host.pages.has(A), true, 'not yet idle long enough');
  f.advance(MIN); f.timers.intervals[0].fn();
  assert.equal(f.host.pages.has(A), false); assert.equal(wc.destroyed, true, 'renderer closed');
  assert.equal(f.win.children.has(page.view), false);
  const resting = await f.host.panel({ op: 'state', scope: A });
  assert.equal(f.host.pages.size, 0, 'reading state does not reopen it');
  assert.deepEqual([resting.url, resting.title, resting.can_go_back], ['http://localhost:3000/a', 'Title a', false]);
  // about:blank or denied URLs are not remembered; the tab simply reopens blank.
  await f.host.command({ scope: B, action: 'state' }); f.advance(31 * MIN);
  assert.deepEqual(f.host.releaseIdle(), [B]); assert.equal(f.host.released.has(B), false);
});

test('visible, selected, loading, audible, queued and running pages are never released', async () => {
  const f = fixture({ idleMs: 30 * MIN });
  const D = 'd'.repeat(32), E = 'e'.repeat(32), F = 'f'.repeat(32);
  for (const scope of [A, C, D, E, F]) await visited(f, scope);
  await present(f, A); // visible (and selected)
  f.host.pages.get(C).view.webContents.loading = true; // loading
  f.host.pages.get(D).view.webContents.emit('audio-state-changed', { audible: true }); // playing sound
  // A running command (E) and a command queued behind it (F).
  let release; f.host.pages.get(E).view.webContents.pendingLoad = new Promise(done => { release = done; });
  const running = f.host.command({ scope: E, action: 'navigate', url: 'http://localhost:3000/slow' });
  const queued = f.host.command({ scope: F, action: 'state' });
  await new Promise(setImmediate);
  f.advance(60 * MIN);
  assert.deepEqual(f.host.releaseIdle(), [], 'every page is exempt');
  assert.equal(f.host.activeScope, E); assert.equal(f.host.pending.get(F), 1);
  release(); await running; await queued;
  assert.equal(f.host.pending.size, 0, 'pending counts settle');
  assert.deepEqual(f.host.releaseIdle(), [], 'a command just finished: the idle clock restarted');
  f.advance(30 * MIN);
  assert.deepEqual(f.host.releaseIdle().sort(), [E, F].sort());
  // Loading ends and sound stops; A is hidden behind an overlay but is still the selected tab.
  f.host.pages.get(C).view.webContents.loading = false; f.host.pages.get(D).view.webContents.emit('audio-state-changed', { audible: false });
  await f.host.panel({ op: 'present', scope: A, visible: false }); f.advance(30 * MIN);
  assert.deepEqual(f.host.releaseIdle().sort(), [C, D].sort(), 'A is still the selected tab');
  assert.equal(f.host.visibleScope, null); assert.equal(f.host.selectedScope, A);
  await present(f, B); await f.host.panel({ op: 'present', scope: B, visible: false }); f.advance(30 * MIN);
  assert.deepEqual(f.host.releaseIdle(), [A], 'once another tab is selected, A can be released');
});

test('a released tab reopens transparently with its mute applied before it loads, for the user or an Agent', async () => {
  const f = fixture({ idleMs: 30 * MIN });
  const page = await visited(f, A, 'http://localhost:3000/song');
  await f.host.panel({ op: 'set_muted', scope: A, muted: true, expected_revision: 0 });
  const revision = f.host.audioState(A).revision;
  f.advance(31 * MIN); f.host.releaseIdle();
  assert.equal(page.view.webContents.destroyed, true);
  // The resting tab still reports its mute, and can be unmuted/muted without a page.
  const resting = await f.host.panel({ op: 'state', scope: A });
  assert.deepEqual([resting.muted, resting.audible, resting.url], [true, false, 'http://localhost:3000/song']);
  assert.ok(resting.revision >= revision, 'revision stays monotonic');
  // The user clicks the tab: rebuilt, muted first, then back at the saved URL.
  log.length = 0;
  const shown = await present(f, A);
  assert.deepEqual(log, [['mute', true], ['load', 'http://localhost:3000/song', true]]);
  assert.equal(shown.muted, true); assert.equal(f.host.released.has(A), false, 'used once');
  // An Agent command on another released tab reopens it the same way.
  const other = await visited(f, B, 'http://localhost:3000/docs');
  f.host.panel({ op: 'present', scope: A, visible: false }); await present(f, C); f.advance(31 * MIN); f.host.releaseIdle();
  assert.equal(other.view.webContents.destroyed, true);
  log.length = 0;
  const state = await f.host.command({ scope: B, action: 'state' });
  assert.deepEqual(log, [['mute', false], ['load', 'http://localhost:3000/docs', false]]);
  assert.equal(state.url, 'http://localhost:3000/docs');
  // A navigate does not reload the old URL first.
  f.advance(31 * MIN); f.host.releaseIdle(); assert.equal(f.host.pages.has(B), false);
  log.length = 0;
  await f.host.command({ scope: B, action: 'navigate', url: 'http://localhost:3000/next' });
  assert.deepEqual(log.filter(entry => entry[0] === 'load'), [['load', 'about:blank', false], ['load', 'http://localhost:3000/next', false]]);
  assert.equal(f.host.released.has(B), false);
});

test('remembered tabs are bounded and closing the host releases nothing further', async () => {
  const f = fixture({ idleMs: MIN });
  for (let i = 0; i < 70; i++) f.host.released.set(i.toString(16).padStart(32, '0'), { url: 'http://localhost:3000/', title: '' });
  await visited(f, A); f.advance(2 * MIN); f.host.releaseIdle();
  assert.equal(f.host.released.size, 64); assert.equal(f.host.released.has(A), true, 'newest kept, oldest dropped');
  await visited(f, B); f.advance(2 * MIN); f.host.close();
  assert.deepEqual(f.host.releaseIdle(), []);
});

// ---------- vendored CDP: attach and screenshot ----------
function fakeGuest(metrics, extra = {}) {
  const calls = [], listeners = [];
  const wc = { id: 9, isDestroyed: () => false, getURL: () => 'http://localhost:3000/', getTitle: () => 'T', capturePage: () => Promise.resolve(),
    debugger: { attached: false, isAttached() { return this.attached; }, attach() { this.attached = true; },
      on: (_name, fn) => listeners.push(fn), off() {},
      sendCommand(method, params) {
        calls.push({ method, params });
        if (method === 'Page.getLayoutMetrics') return Promise.resolve(metrics);
        if (method === 'Page.captureScreenshot') return Promise.resolve({ data: 'image' });
        if (method === 'Runtime.evaluate') return Promise.resolve({ result: { value: 42 } });
        return Promise.resolve({});
      } }, ...extra };
  return { wc, calls, emit: (method, params) => listeners.forEach(fn => fn({}, method, params)) };
}
const viewport = (cssWidth, cssHeight, ratio, page = {}) => ({ cssVisualViewport: { clientWidth: cssWidth, clientHeight: cssHeight, pageX: 0, pageY: 0, ...page }, visualViewport: { clientWidth: cssWidth * ratio, clientHeight: cssHeight * ratio } });

test('attach no longer enables the Runtime domain; console, evaluation and explicit Runtime.enable still work', async () => {
  const cdp = new BrowserCdp(), guest = fakeGuest({});
  await cdp.attach(guest.wc);
  const methods = guest.calls.map(call => call.method);
  assert.equal(methods.includes('Runtime.enable'), false, 'no Runtime.enable (anti-debugging timing, duplicate console)');
  assert.deepEqual(methods, ['Console.enable', 'Page.enable', 'DOM.enable', 'Accessibility.enable']);
  guest.emit('Console.messageAdded', { message: { level: 'log', text: 'fixture loaded' } });
  assert.deepEqual(cdp.console().map(m => [m.type, m.text]), [['log', 'fixture loaded']], 'recorded once');
  assert.equal(await cdp.evaluate(guest.wc, '6*7'), 42, 'Runtime.evaluate works without the domain');
  assert.equal(isAllowedCdpMethod('Runtime.enable'), true);
  await cdp.send(guest.wc, 'Runtime.enable'); assert.equal(guest.calls.at(-1).method, 'Runtime.enable', 'explicit opt-in still allowed');
});

test('screenshots are bounded at the source by devicePixelRatio (viewport and full page)', async () => {
  const shot = async (metrics, fullPage) => { const cdp = new BrowserCdp(), guest = fakeGuest(metrics); const result = await cdp.screenshot(guest.wc, { fullPage }); return { result, capture: guest.calls.find(c => c.method === 'Page.captureScreenshot').params }; };
  // Retina viewport 1200x800 CSS = 2400x1600 device pixels: clip to the viewport and scale to 1280 wide.
  let { result, capture } = await shot(viewport(1200, 800, 2, { pageX: 5, pageY: 300 }), false);
  assert.deepEqual([capture.clip.x, capture.clip.y, capture.clip.width, capture.clip.height], [5, 300, 1200, 800]);
  assert.ok(Math.abs(capture.clip.width * capture.clip.scale * 2 - 1280) < 1e-6); assert.ok(capture.clip.height * capture.clip.scale * 2 <= 2048);
  assert.equal(capture.captureBeyondViewport, undefined); assert.equal(result.scaled, true);
  // The same viewport at DPR 1 fits: the plain capture path is unchanged.
  ({ result, capture } = await shot(viewport(1200, 800, 1), false));
  assert.equal(capture.clip, undefined); assert.equal(result.scaled, false);
  // Full page 1280x4000 CSS at DPR 2: both dimensions end within 1280x2048 device pixels.
  ({ result, capture } = await shot({ ...viewport(1280, 800, 2), cssContentSize: { width: 1280, height: 4000 } }, true));
  assert.equal(capture.captureBeyondViewport, true);
  assert.ok(capture.clip.width * capture.clip.scale * 2 <= 1280 + 1e-6); assert.ok(Math.abs(capture.clip.height * capture.clip.scale * 2 - 2048) < 1e-6);
  assert.equal(result.scaled, true);
  // A small full page needs no scaling.
  ({ result, capture } = await shot({ ...viewport(600, 400, 1), cssContentSize: { width: 600, height: 900 } }, true));
  assert.equal(capture.clip.scale, 1); assert.equal(result.scaled, false);
});

test('devicePixelRatio comes from browser layout metrics, clamped, never from page script', () => {
  assert.equal(layoutDevicePixelRatio(viewport(1000, 800, 2)), 2);
  assert.equal(layoutDevicePixelRatio(viewport(1000, 800, 1.5)), 1.5);
  assert.equal(layoutDevicePixelRatio({}), 1, 'unknown metrics fall back to 1 (the host still bounds the image)');
  assert.equal(layoutDevicePixelRatio({ cssVisualViewport: { clientWidth: 0 }, visualViewport: { clientWidth: 100 } }), 1);
  assert.equal(layoutDevicePixelRatio(viewport(100, 100, 50)), 8); assert.equal(layoutDevicePixelRatio(viewport(1000, 100, 0.01)), 0.25);
  const source = fs.readFileSync(path.join(__dirname, 'vendor/pi-browser-cdp/browser-cdp.ts'), 'utf8');
  assert.doesNotMatch(source, /sendCommand\("Runtime\.enable"\)/); assert.match(source, /LGPL|layoutDevicePixelRatio/);
  // The committed module is the transpiled source (npm run desktop:vendor), not hand-edited.
  const ts = require('typescript');
  const built = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, removeComments: false } }).outputText;
  assert.equal(fs.readFileSync(path.join(__dirname, 'vendor/pi-browser-cdp/browser-cdp.cjs'), 'utf8'), '// PI-Desktop browser-cdp: LGPL-3.0; copyright PI-Desktop contributors. See LICENSE and NOTICE.\n' + built);
});

test('host screenshots trust the source scaling and keep nativeImage as the safety valve', async () => {
  const f = fixture({ idleMs: 0 });
  const page = f.host.page(A);
  const calls = [];
  page.cdp = { withFocus: (_wc, run) => run(), screenshot: async (_wc, input) => { calls.push(input); return page.next; }, send: async method => { calls.push(method); return {}; } };
  page.next = { data: Buffer.from('1280x800').toString('base64'), scaled: true };
  let shot = await f.host.screenshot(page, true);
  assert.deepEqual([shot.width, shot.height, shot.resized], [1280, 800, true]);
  assert.deepEqual(calls, [{ fullPage: true }], 'no extra Page.getLayoutMetrics round trip');
  images.length = 0; page.next = { data: Buffer.from('2560x1600').toString('base64'), scaled: false };
  shot = await f.host.screenshot(page, false);
  assert.deepEqual(images, [['resize', 1280, 800]], 'an oversized image (e.g. unknown DPR) is still shrunk');
  assert.deepEqual([shot.width, shot.height, shot.resized], [1280, 800, true]);
  page.next = { data: Buffer.from('800x600').toString('base64'), scaled: false };
  assert.equal((await f.host.screenshot(page, false)).resized, false);
});
