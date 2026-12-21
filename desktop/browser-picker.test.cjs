'use strict';
// Run: node --test desktop/browser-picker.test.cjs
// Element picker state machine, cleanup and sample sanitizing. A fake `electron`
// module and a scripted CDP debugger are injected so this runs under plain Node.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const v8 = require('node:v8');
const { EventEmitter } = require('node:events');

let nextID = 1;
class FakeDebugger extends EventEmitter {
  constructor(wc) { super(); this.wc = wc; this.attached = false; this.calls = []; this.replies = {}; this.detaches = 0; }
  isAttached() { return this.attached; }
  attach() { this.attached = true; }
  detach() { this.attached = false; this.detaches++; this.emit('detach', {}, 'target closed'); }
  sendCommand(method, params = {}) {
    this.calls.push([method, params]);
    if (!this.attached) return Promise.reject(new Error('not attached'));
    const reply = this.replies[method];
    if (typeof reply === 'function') return Promise.resolve().then(() => reply(params));
    return Promise.resolve(reply === undefined ? {} : reply);
  }
  methods() { return this.calls.map(call => call[0]); }
}
class FakeWebContents extends EventEmitter {
  constructor() {
    super(); this.id = nextID++; this.url = ''; this.destroyed = false; this.debugger = new FakeDebugger(this);
    this.navigationHistory = { canGoBack: () => false, canGoForward: () => false };
  }
  setAudioMuted() {} setWindowOpenHandler() {}
  loadURL(url) { this.url = url; return Promise.resolve(); }
  getURL() { return this.url; } getTitle() { return ''; }
  isDestroyed() { return this.destroyed; } isFocused() { return false; } focus() {}
  close() { this.destroyed = true; this.emit('destroyed'); }
}
class FakeView { constructor() { this.webContents = new FakeWebContents(); } setBounds(b) { this.bounds = b; } }
class FakeWindow extends EventEmitter {
  constructor() { super(); this.focused = true; this.contentView = { addChildView() {}, removeChildView() {} }; this.webContents = new FakeWebContents(); }
  loadURL() { return Promise.resolve(); } isDestroyed() { return false; } destroy() {} getContentSize() { return [1200, 800]; } isFocused() { return this.focused; }
}
const fakeElectron = {
  app: { getPath() { throw new Error('tests pass audioFile explicitly'); } },
  BrowserWindow: FakeWindow, WebContentsView: FakeView, nativeImage: {},
  session: { fromPartition: () => ({ setPermissionRequestHandler() {}, setPermissionCheckHandler() {}, setDevicePermissionHandler() {}, on() {}, webRequest: { onBeforeRequest() {} } }) },
};
require.cache[require.resolve('electron')] = { id: 'electron', filename: 'electron', loaded: true, exports: fakeElectron };
const { BrowserHost } = require('./browser-host.cjs');
const { sanitizeSample, pageURLOf, validSelector, SAMPLE_FUNCTION, LIMITS, STYLE_KEYS } = require('./browser-picker.cjs');
const { isAllowedCdpMethod } = require('./vendor/pi-browser-cdp/browser-cdp.cjs');

const A = 'a'.repeat(32), B = 'b'.repeat(32), R1 = '1'.repeat(32), R2 = '2'.repeat(32);
const tick = () => new Promise(resolve => setImmediate(resolve));
const settle = async (n = 6) => { for (let i = 0; i < n; i++) await tick(); };
const RAW = { tag: 'button', role: 'button', selector: 'main > form.settings > button.primary', text: '  保存   设置 ', styles: { display: 'inline-flex', color: 'rgb(255, 255, 255)', 'background-color': 'rgb(37, 99, 235)', 'font-size': '14px' },
  rect: { x: 840.4, y: 612, width: 120, height: 36 }, viewport: { width: 1280, height: 800 }, frame: '', shadow: false, outerHTML: '<button>secret</button>', value: 'hunter2' };

function setup({ timeoutMs = 30000, lingerMs = 0, timers = null } = {}) {
  const states = [], picks = [], win = new FakeWindow();
  const h = new BrowserHost({ window: win, baseURL: 'http://127.0.0.1:8080', audioFile: null, onState: s => states.push(s), onPick: p => picks.push(p), idleMs: 0,
    picker: { timeoutMs, lingerMs, timers } });
  return { h, win, states, picks };
}
async function visible(f, scope = A, url = 'http://localhost:3000/settings?token=abc#frag') {
  f.h.present({ scope, visible: true, rect: { x: 400, y: 80, width: 600, height: 600 } });
  const page = f.h.pages.get(scope), wc = page.view.webContents;
  await page.ready; wc.url = url;
  wc.debugger.replies = {
    'Page.getFrameTree': { frameTree: { frame: { id: 'MAIN' } } },
    'Page.createIsolatedWorld': { executionContextId: 7 },
    'DOM.resolveNode': { object: { objectId: 'obj-1' } },
    'Runtime.callFunctionOn': { result: { value: RAW } },
  };
  return { page, wc, dbg: wc.debugger };
}
const listeners = (wc, win) => ['before-input-event', 'did-start-navigation', 'did-navigate-in-page', 'render-process-gone', 'destroyed'].map(name => wc.listenerCount(name))
  .concat([wc.debugger.listenerCount('detach'), win.listenerCount('blur'), win.webContents.listenerCount('did-start-navigation')]);

test('pick_start arms the native Overlay only for the visible, focused http(s) tab', async () => {
  const f = setup();
  await assert.rejects(f.h.panel({ op: 'pick_start', scope: A, request_id: R1 }), /pick:not_visible/, 'no page');
  const { wc, dbg } = await visible(f);
  await assert.rejects(f.h.panel({ op: 'pick_start', scope: A, request_id: 'x' }), /pick:invalid/);
  f.win.focused = false;
  await assert.rejects(f.h.panel({ op: 'pick_start', scope: A, request_id: R1 }), /pick:not_focused/);
  f.win.focused = true; wc.url = 'about:blank';
  await assert.rejects(f.h.panel({ op: 'pick_start', scope: A, request_id: R1 }), /pick:no_page/);
  wc.url = 'http://127.0.0.1:8080/api/projects';
  await assert.rejects(f.h.panel({ op: 'pick_start', scope: A, request_id: R1 }), /pick:no_page/, 'the app origin itself is never a pick target');
  wc.url = 'http://localhost:3000/';
  f.h.present({ scope: A, visible: false });
  await assert.rejects(f.h.panel({ op: 'pick_start', scope: A, request_id: R1 }), /pick:not_visible/, 'hidden tab');
  f.h.present({ scope: A, visible: true, rect: { x: 400, y: 80, width: 600, height: 600 } });
  f.h.pending.set(A, 1);
  await assert.rejects(f.h.panel({ op: 'pick_start', scope: A, request_id: R1 }), /pick:busy/, 'a model command on the page');
  f.h.pending.delete(A);
  assert.equal(f.picks.length, 0, 'rejected starts emit nothing');
  const started = await f.h.panel({ op: 'pick_start', scope: A, request_id: R1 });
  assert.deepEqual(started, { ok: true, request_id: R1 });
  assert.equal(f.h.picker.state, 'inspecting');
  const inspect = dbg.calls.find(call => call[0] === 'Overlay.setInspectMode');
  assert.equal(inspect[1].mode, 'searchForNode');
  assert.ok(dbg.methods().indexOf('Overlay.enable') < dbg.methods().indexOf('Overlay.setInspectMode'));
  assert.ok(!dbg.methods().includes('Runtime.enable'), 'no Runtime domain and no page script');
  assert.deepEqual(await f.h.panel({ op: 'pick_start', scope: A, request_id: R1 }), { ok: true, request_id: R1 }, 'repeat start is idempotent');
});

test('a picked node is sampled once in an isolated world and only reaches onPick', async () => {
  const f = setup();
  const { dbg, wc } = await visible(f);
  await f.h.panel({ op: 'pick_start', scope: A, request_id: R1 });
  const baseline = dbg.calls.length;
  dbg.emit('message', {}, 'Overlay.inspectNodeRequested', { backendNodeId: 42 });
  dbg.emit('message', {}, 'Overlay.inspectNodeRequested', { backendNodeId: 43 });
  await settle();
  assert.equal(f.picks.length, 1, 'exactly one terminal result');
  const pick = f.picks[0];
  assert.deepEqual({ scope: pick.scope, request_id: pick.request_id, status: pick.status, epoch: pick.host_epoch }, { scope: A, request_id: R1, status: 'picked', epoch: f.h.hostEpoch });
  assert.deepEqual(pick.sample, { tag: 'button', selector: 'main > form.settings > button.primary', role: 'button', text: '保存 设置',
    styles: { display: 'inline-flex', color: 'rgb(255, 255, 255)', 'background-color': 'rgb(37, 99, 235)', 'font-size': '14px' },
    page_url: 'http://localhost:3000/settings', rect: { x: 840, y: 612, width: 120, height: 36 }, viewport: { width: 1280, height: 800 } });
  assert.doesNotMatch(JSON.stringify(pick), /token=abc|frag|hunter2|outerHTML/);
  const sampling = dbg.calls.slice(baseline);
  const call = name => sampling.filter(c => c[0] === name);
  assert.equal(call('Runtime.callFunctionOn').length, 1, 'single fixed read');
  const fn = call('Runtime.callFunctionOn')[0][1];
  assert.equal(fn.functionDeclaration, SAMPLE_FUNCTION); assert.equal(fn.returnByValue, true); assert.equal(fn.objectGroup, 'botsteam-element-picker');
  assert.deepEqual(call('Page.createIsolatedWorld')[0][1], { frameId: 'MAIN', worldName: 'botsteam-element-picker', grantUniveralAccess: false });
  assert.equal(call('DOM.resolveNode')[0][1].executionContextId, 7);
  assert.equal(call('DOM.resolveNode')[0][1].backendNodeId, 42);
  // Cleanup: inspect off, highlight gone, Overlay off, objects released; shared CDP kept.
  for (const name of ['Overlay.hideHighlight', 'Overlay.disable', 'Runtime.releaseObjectGroup']) assert.ok(dbg.methods().includes(name), name);
  assert.equal(dbg.detaches, 0); assert.equal(wc.debugger.attached, true);
  assert.equal(f.h.picker.state, 'idle');
  assert.ok(f.states.every(s => !('sample' in s) && !JSON.stringify(s).includes('button.primary')), 'samples never go through onState / bridge.state');
  assert.ok(f.picks.every(p => v8.deserialize(v8.serialize(p))), 'structured-clonable');
});

test('Esc, Overlay cancel, cancel op and timeout end picking cleanly with listeners removed', async () => {
  let fire = null;
  const timers = { setTimeout: fn => { fire = fn; return { unref() {} }; }, clearTimeout: () => { fire = null; } };
  const f = setup({ timers });
  const { wc, dbg } = await visible(f);
  const base = listeners(wc, f.win);
  const run = async (request_id, end) => {
    await f.h.panel({ op: 'pick_start', scope: A, request_id });
    assert.notDeepEqual(listeners(wc, f.win), base);
    await end();
    await settle();
    assert.equal(f.h.picker.state, 'idle');
    assert.deepEqual(listeners(wc, f.win), base, 'all per-session listeners removed');
    assert.ok(dbg.methods().lastIndexOf('Overlay.disable') > dbg.methods().lastIndexOf('Overlay.enable'));
    return f.picks.at(-1);
  };
  let prevented = false;
  const esc = await run(R1, () => wc.emit('before-input-event', { preventDefault: () => { prevented = true; } }, { type: 'keyDown', key: 'Escape' }));
  assert.equal(prevented, true, 'page never sees the Esc');
  assert.deepEqual([esc.status, esc.reason], ['cancelled', 'cancelled']);
  const native = await run(R2, () => dbg.emit('message', {}, 'Overlay.inspectModeCanceled', {}));
  assert.deepEqual([native.status, native.reason], ['cancelled', 'cancelled']);
  const R3 = '3'.repeat(32), R4 = '4'.repeat(32);
  const cancel = await run(R3, () => f.h.panel({ op: 'pick_cancel', scope: A, request_id: R3 }));
  assert.deepEqual([cancel.status, cancel.reason, cancel.request_id], ['cancelled', 'cancelled', R3]);
  assert.deepEqual(await f.h.panel({ op: 'pick_cancel', scope: A, request_id: R3 }), { ok: true, request_id: R3 }, 'cancel is idempotent');
  const timeout = await run(R4, () => fire());
  assert.deepEqual([timeout.status, timeout.reason], ['cancelled', 'timeout']);
  assert.equal(f.picks.length, 4);
  assert.equal(dbg.detaches, 0, 'never detaches the shared CDP session');
});

test('navigation, hide, tab switch, blur, app reload, renderer exit, detach, destroy and close all cancel', async () => {
  const cases = [
    ['navigated', (f, { wc }) => wc.emit('did-start-navigation', {}, 'http://localhost:3000/next', false, true)],
    ['navigated', (f, { wc }) => wc.emit('did-navigate-in-page', {}, 'http://localhost:3000/#x', true)],
    ['panel_hidden', f => f.h.panel({ op: 'present', scope: A, visible: false })],
    ['panel_hidden', f => f.h.present({ scope: B, visible: true, rect: { x: 400, y: 80, width: 600, height: 600 } })],
    ['blurred', f => f.win.emit('blur')],
    ['app_reloaded', f => f.win.webContents.emit('did-start-navigation', {}, 'http://127.0.0.1:8080/', false, true)],
    ['renderer_gone', (f, { wc }) => wc.emit('render-process-gone', {}, { reason: 'crashed' })],
    ['detached', (f, { dbg }) => dbg.detach()],
    ['closed', (f, { page }) => f.h.destroyPage(page)],
    ['closed', f => f.h.close()],
    ['navigated', f => f.h.panel({ op: 'reload', scope: A }).catch(() => {})],
  ];
  for (const [reason, trigger] of cases) {
    const f = setup(), ctx = await visible(f), base = listeners(ctx.wc, f.win);
    await f.h.panel({ op: 'pick_start', scope: A, request_id: R1 });
    await trigger(f, ctx);
    await settle();
    assert.deepEqual([f.picks.length, f.picks[0]?.status, f.picks[0]?.reason], [1, 'cancelled', reason], `${reason} via ${trigger}`);
    assert.equal(f.h.picker.state, 'idle');
    assert.deepEqual(listeners(ctx.wc, f.win), base, `${reason}: listeners removed`);
    const live = !ctx.wc.isDestroyed() && ctx.dbg.attached;
    if (live) assert.ok(ctx.dbg.methods().includes('Overlay.disable'), `${reason}: Overlay off`);
  }
});

test('a Bot command on the picked page cancels first and runs only after cleanup; picking never starts under a command', async () => {
  const f = setup();
  const { dbg } = await visible(f);
  await f.h.panel({ op: 'pick_start', scope: A, request_id: R1 });
  let release;
  dbg.replies['Overlay.disable'] = () => new Promise(resolve => { release = resolve; });
  const command = f.h.command({ scope: A, action: 'snapshot' });
  await settle();
  assert.deepEqual([f.picks[0].status, f.picks[0].reason], ['cancelled', 'model_command']);
  assert.ok(!dbg.methods().includes('Accessibility.getFullAXTree'), 'command waits for Overlay cleanup');
  release({});
  await command.catch(() => {});
  assert.ok(dbg.methods().indexOf('Overlay.disable') < dbg.methods().indexOf('Accessibility.getFullAXTree'));
  // While a command is queued or running, pick_start is refused.
  dbg.replies['Accessibility.getFullAXTree'] = () => new Promise(() => {});
  const stuck = f.h.command({ scope: A, action: 'snapshot', deadline_ms: Date.now() + 200 });
  await assert.rejects(f.h.panel({ op: 'pick_start', scope: A, request_id: R2 }), /pick:busy/);
  await assert.rejects(stuck, /deadline/);
});

test('a state read never cancels an active pick', async () => {
  const f = setup();
  await visible(f);
  await f.h.panel({ op: 'pick_start', scope: A, request_id: R1 });
  await f.h.panel({ op: 'state', scope: A });
  assert.equal(f.h.picker.state, 'inspecting'); assert.equal(f.picks.length, 0);
  await f.h.panel({ op: 'pick_cancel', scope: A, request_id: R1 });
});

test('late or stale results never surface after cancel, and a cancelled sample emits nothing more', async () => {
  const f = setup();
  const { dbg } = await visible(f);
  await f.h.panel({ op: 'pick_start', scope: A, request_id: R1 });
  let finishSample;
  dbg.replies['Runtime.callFunctionOn'] = () => new Promise(resolve => { finishSample = resolve; });
  dbg.emit('message', {}, 'Overlay.inspectNodeRequested', { backendNodeId: 9 });
  await settle();
  assert.equal(f.h.picker.state, 'sampling');
  await f.h.panel({ op: 'pick_cancel', scope: A, request_id: R1 });
  finishSample({ result: { value: RAW } });
  await settle();
  assert.deepEqual(f.picks.map(p => p.status), ['cancelled']);
  assert.ok(dbg.methods().includes('Runtime.releaseObjectGroup'));
  // The page refuses a sensitive node: an error result, no sample.
  dbg.replies['Runtime.callFunctionOn'] = { result: { value: { error: 'sensitive' } } };
  await f.h.panel({ op: 'pick_start', scope: A, request_id: R2 });
  dbg.emit('message', {}, 'Overlay.inspectNodeRequested', { backendNodeId: 10 });
  await settle();
  assert.deepEqual([f.picks[1].status, f.picks[1].reason, 'sample' in f.picks[1]], ['error', 'sensitive', false]);
});

test('pick ops stay out of Bot actions, raw CDP and the method allowlist', async () => {
  const f = setup();
  await visible(f);
  for (const action of ['pick_start', 'pick_cancel']) await assert.rejects(f.h.command({ scope: A, action }), /Unknown browser action/);
  for (const method of ['Overlay.setInspectMode', 'Overlay.enable', 'Page.createIsolatedWorld']) {
    if (!isAllowedCdpMethod(method)) await assert.rejects(f.h.command({ scope: A, action: 'cdp', method }), /not allowed/);
  }
  assert.doesNotMatch(SAMPLE_FUNCTION, /\$\{/, 'fixed source, no interpolation');
  assert.doesNotMatch(SAMPLE_FUNCTION, /\.value\b|outerHTML|innerHTML|cookie|localStorage|location\.(search|hash|href)/);
  const source = fs.readFileSync(path.join(__dirname, 'browser-picker.cjs'), 'utf8');
  assert.doesNotMatch(source, /console\.(log|info|warn|error|debug)/, 'samples are never logged');
});

test('sanitizeSample enforces the allowlist, byte limits and redaction', () => {
  const url = 'https://user:pw@example.com/a/b?q=1#h';
  assert.equal(pageURLOf(url), 'https://example.com/a/b');
  assert.equal(pageURLOf('file:///etc/passwd'), '');
  assert.equal(pageURLOf('https://example.com/reset/eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghij'), 'https://example.com/reset/[redacted]');
  for (const error of ['sensitive', 'hidden', 'frame']) assert.throws(() => sanitizeSample({ error }, url), new RegExp(`pick:${error}`));
  assert.throws(() => sanitizeSample({ error: 'weird' }, url), /pick:unreadable/);
  assert.throws(() => sanitizeSample({ ...RAW, tag: 'input' }, url), /pick:sensitive/);
  assert.throws(() => sanitizeSample({ ...RAW, selector: 'div#session-token' }, url), /pick:unreadable/);
  assert.throws(() => sanitizeSample({ ...RAW, selector: 'a > b > c > d > e > f' }, url), /pick:unreadable/);
  assert.throws(() => sanitizeSample({ ...RAW, selector: 'div[data-x="1"]' }, url), /pick:unreadable/);
  assert.throws(() => sanitizeSample(RAW, 'about:blank'), /pick:unreadable/);
  assert.equal(validSelector('main > section:nth-of-type(2) > div.card.primary'), true);
  assert.equal(validSelector('div.c12345'), false);
  const big = sanitizeSample({ ...RAW, tag: 'x-' + 'a'.repeat(29), role: 'r'.repeat(48), text: '字'.repeat(4000) + ' Bearer abc.def.ghi sk-live-ABCDEFGHIJKLMNOPQRSTUV',
    styles: Object.fromEntries(STYLE_KEYS.map(key => [key, 'a'.repeat(64)])), selector: ['main', 'section.a-b', 'div.card', 'ul.list', 'li:nth-of-type(12)'].join(' > '),
    frame: 'embedded', shadow: true, extra: 'x'.repeat(5000) }, 'https://example.com/' + 'p'.repeat(900));
  assert.ok(Buffer.byteLength(JSON.stringify(big)) <= LIMITS.sample, 'whole sample ≤ 2048 bytes');
  assert.ok(Buffer.byteLength(big.text || '') <= LIMITS.text);
  assert.ok(Buffer.byteLength(big.page_url) <= LIMITS.url);
  assert.equal(big.extra, undefined); assert.equal(big.frame, 'embedded'); assert.equal(big.shadow, true);
  const secret = sanitizeSample({ ...RAW, text: 'Token: Bearer abcdefghijkl and ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ012345 key AKIAABCDEFGHIJKLMNOP' }, url);
  assert.doesNotMatch(secret.text, /abcdefghijkl|ghp_|AKIA/);
  const styled = sanitizeSample({ ...RAW, styles: { color: 'red', 'background-image': 'url(https://x/y)', display: 'url(x)', 'font-size': '1px; position: fixed' } }, url);
  assert.deepEqual(styled.styles, { color: 'red' });
});

test('the picked node stays highlighted briefly; hiding the panel cuts that short and the next pick waits for cleanup', async () => {
  const pending = [];
  const timers = { setTimeout: (fn, ms) => { const t = { fn, ms, unref() {} }; pending.push(t); return t; }, clearTimeout: t => { const i = pending.indexOf(t); if (i >= 0) pending.splice(i, 1); } };
  const f = setup({ lingerMs: 600, timers });
  const { dbg } = await visible(f);
  await f.h.panel({ op: 'pick_start', scope: A, request_id: R1 });
  dbg.emit('message', {}, 'Overlay.inspectNodeRequested', { backendNodeId: 42 });
  await settle();
  assert.equal(f.picks[0].status, 'picked', 'the chip does not wait for the highlight');
  assert.ok(dbg.methods().includes('Overlay.highlightNode'));
  assert.ok(!dbg.methods().includes('Overlay.disable'));
  assert.equal(f.h.picker.state, 'cancelling');
  assert.deepEqual(pending.map(t => t.ms), [600]);
  const next = f.h.panel({ op: 'pick_start', scope: A, request_id: R2 }).then(() => 'armed', error => error.message);
  await settle();
  assert.equal(dbg.calls.filter(c => c[0] === 'Overlay.enable').length, 1, 'a new pick waits for the previous cleanup');
  f.h.present({ scope: A, visible: false });
  await settle();
  assert.ok(dbg.methods().includes('Overlay.disable'), 'hide interrupts the highlight');
  assert.equal(await next, 'pick:cancelled');
  assert.deepEqual([f.picks[1].request_id, f.picks[1].status, f.picks[1].reason], [R2, 'cancelled', 'panel_hidden']);
  await settle();
  assert.equal(f.h.picker.state, 'idle');
});
