'use strict';
// Run: node --test desktop/lifecycle.test.cjs
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { EventEmitter } = require('node:events');
const { gracefulQuit, GPU_FALLBACK_MARKER, gpuFallbackActive, renderCrashBreaker } = require('./lifecycle.cjs');

function fakeTimers() {
  const timers = new Map();
  let next = 1;
  return { timers,
    setTimer: (fn, ms) => { const id = next++; timers.set(id, { fn, ms }); return id; },
    clearTimer: id => { timers.delete(id); },
    fire(id) { const t = timers.get(id); timers.delete(id); t.fn(); } };
}
function breaker(overrides = {}) {
  const calls = { reload: 0, write: [], clear: 0, relaunch: 0, dialog: [] };
  const timers = fakeTimers();
  const b = renderCrashBreaker({
    writeMarker: info => { calls.write.push(info); return true; }, clearMarker: () => { calls.clear++; },
    reload: () => { calls.reload++; }, relaunch: () => { calls.relaunch++; }, showLoopDialog: info => { calls.dialog.push(info.cause); },
    setTimer: timers.setTimer, clearTimer: timers.clearTimer, ...overrides });
  return { b, calls, timers };
}
// Owned backend fake: exits on the first stop request.
function fakeBackend(log) {
  const child = new EventEmitter();
  Object.assign(child, { pid: 4242, exitCode: null, signalCode: null,
    kill(signal) { log.push(`kill:${signal}`); setImmediate(() => { child.signalCode = signal; child.emit('exit', null, signal); }); } });
  return child;
}

test('GPU fallback marker is read synchronously from userData', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'bt-gpu-'));
  const file = path.join(dir, GPU_FALLBACK_MARKER);
  assert.equal(gpuFallbackActive({ fs, file }), false);
  fs.writeFileSync(file, '{}');
  assert.equal(gpuFallbackActive({ fs, file }), true);
  fs.rmSync(dir, { recursive: true, force: true });
});

test('first crash loop writes the marker and relaunches once after the ordered backend stop', async () => {
  const log = [];
  const backend = fakeBackend(log);
  const app = { quit() { log.push('quit'); }, relaunch() { log.push('relaunch'); }, exit(code) { log.push(`exit:${code}`); } };
  const shutdown = gracefulQuit({ app, getBackend: () => backend, canQuit: () => { throw Error('crashed renderer must not be asked'); },
    prepare() { log.push('prepare'); }, graceMs: 1000, forceMs: 1000 });
  const { b, calls } = breaker({ relaunch: () => { calls.relaunch++; shutdown.quitAfterCrash({ relaunch: true }); } });
  for (let i = 1; i < 5; i++) assert.equal(b.crashed({ reason: 'crashed' }).action, 'reload');
  assert.equal(calls.reload, 4);
  assert.deepEqual(b.crashed({ reason: 'gpu-dead' }), { action: 'relaunch', crashes: 5 });
  assert.deepEqual(calls.write, [{ crashes: 5, reason: 'gpu-dead' }]);
  assert.equal(b.crashed({ reason: 'crashed' }).action, 'ignored');
  assert.equal(shutdown.quitAfterCrash({ relaunch: true }), false, 'single flight');
  const outcome = await shutdown.pending;
  assert.equal(outcome.status, 'exited');
  assert.deepEqual(log, ['prepare', 'kill:SIGTERM', 'relaunch', 'quit']);
  assert.equal(calls.relaunch, 1); assert.equal(calls.dialog.length, 0); assert.equal(shutdown.relaunched, true);
  shutdown.beforeQuit({ preventDefault() { throw Error('ready quit must proceed'); } });
});

test('a crash load resets on did-finish-load, so only consecutive crashes before load trip', () => {
  const { b, calls } = breaker();
  for (let i = 0; i < 4; i++) b.crashed({});
  b.finishedLoad();
  for (let i = 0; i < 4; i++) b.crashed({});
  assert.equal(b.tripped, false); assert.equal(calls.reload, 8); assert.equal(calls.relaunch, 0);
});

test('relaunch is skipped when backend exit is unconfirmed; failure exit is nonzero', async () => {
  const log = [];
  const child = new EventEmitter();
  Object.assign(child, { pid: 1, exitCode: null, signalCode: null, kill(signal) { log.push(`kill:${signal}`); } });
  const shutdown = gracefulQuit({ app: { quit() { log.push('quit'); }, relaunch() { log.push('relaunch'); }, exit(code) { log.push(`exit:${code}`); } },
    getBackend: () => child, prepare() {}, graceMs: 5, forceMs: 5 });
  shutdown.quitAfterCrash({ relaunch: true });
  assert.equal((await shutdown.pending).status, 'exit-unconfirmed');
  assert.deepEqual(log, ['kill:SIGTERM', 'kill:SIGKILL', 'exit:1']);
});

test('a second crash loop in GPU fallback shows the dialog and never relaunches or hard-exits', async () => {
  const { b, calls } = breaker({ fallbackActive: true });
  for (let i = 0; i < 4; i++) b.crashed({ reason: 'crashed' });
  assert.deepEqual(b.crashed({ reason: 'crashed' }), { action: 'dialog', cause: 'fallback-crashed', crashes: 5 });
  assert.deepEqual(calls.dialog, ['fallback-crashed']); assert.equal(calls.write.length, 0); assert.equal(calls.relaunch, 0);
  // The dialog's Quit choice uses the ordered crash quit without relaunch.
  const log = [];
  const shutdown = gracefulQuit({ app: { quit() { log.push('quit'); }, relaunch() { log.push('relaunch'); }, exit(code) { log.push(`exit:${code}`); } },
    getBackend: () => fakeBackend(log), prepare() { log.push('prepare'); }, graceMs: 1000, forceMs: 1000 });
  shutdown.quitAfterCrash();
  await shutdown.pending;
  assert.deepEqual(log, ['prepare', 'kill:SIGTERM', 'quit']);
});

test('a marker write failure shows the dialog instead of relaunching', () => {
  for (const writeMarker of [() => { throw Error('EACCES'); }, () => false]) {
    const { b, calls } = breaker({ writeMarker });
    for (let i = 0; i < 5; i++) b.crashed({});
    assert.deepEqual(calls.dialog, ['marker-failed']); assert.equal(calls.relaunch, 0); assert.equal(b.markerPresent, false);
  }
});

test('ten stable minutes after a finished load clear the marker; a crash restarts the clock', () => {
  const { b, calls, timers } = breaker({ fallbackActive: true });
  b.finishedLoad();
  assert.deepEqual([...timers.timers.values()].map(t => t.ms), [10 * 60 * 1000]);
  b.crashed({});
  assert.equal(timers.timers.size, 0, 'crash cancels the stability clock');
  b.finishedLoad();
  const [id] = timers.timers.keys();
  timers.fire(id);
  assert.equal(calls.clear, 1); assert.equal(b.markerPresent, false);
  b.finishedLoad();
  assert.equal(timers.timers.size, 0, 'nothing to clear without a marker');
});

test('no stability clock without a marker, and disarm stops all decisions', () => {
  const { b, calls, timers } = breaker();
  b.finishedLoad();
  assert.equal(timers.timers.size, 0);
  b.disarm();
  for (let i = 0; i < 6; i++) assert.equal(b.crashed({}).action, 'ignored');
  assert.equal(calls.reload + calls.relaunch + calls.dialog.length + calls.write.length, 0);
});

test('macOS DisplayLink startup preserves trials, respects opt-outs and skips software rendering', () => {
  const { enableDisplayLink } = require('./lifecycle.cjs');
  function run(flags) {
    const commandLine = {
      hasSwitch: key => key in flags, getSwitchValue: key => flags[key] ?? '',
      removeSwitch: key => delete flags[key], appendSwitch: (key, value) => { flags[key] = value; },
    };
    enableDisplayLink(commandLine);
    enableDisplayLink(commandLine);
    return flags['enable-features'];
  }
  assert.equal(run({}), 'CADisplayLinkInBrowser,CADisplayLinkInGpu');
  assert.equal(run({ 'enable-features': 'A,A,CADisplayLinkInGpu' }), 'A,CADisplayLinkInGpu,CADisplayLinkInBrowser');
  assert.equal(run({ 'enable-features': 'A,CADisplayLinkInGpu<Trial', 'disable-features': 'CADisplayLinkInBrowser' }), 'A,CADisplayLinkInGpu<Trial');
  for (const flags of [{ 'disable-gpu': '' }, { 'disable-gpu-compositing': '' }, { 'disable-hardware-acceleration': '' },
    { 'use-angle': 'swiftshader' }, { 'use-gl': 'swiftshader' }]) assert.equal(run(flags), undefined);
  const main = fs.readFileSync(path.join(__dirname, 'main.cjs'), 'utf8');
  assert.match(main, /if \(gpuFallback\) app.disableHardwareAcceleration\(\);\s*else if \(process.platform === 'darwin'\) enableDisplayLink\(app.commandLine\);[\s\S]*app.whenReady\(/);
});
