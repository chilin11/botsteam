'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { EventEmitter } = require('node:events');
const { watchUnresponsive } = require('./unresponsive.cjs');

function fixture(t) {
  const logDir = fs.mkdtempSync(path.join(os.tmpdir(), 'bt-hang-'));
  t.after(() => fs.rmSync(logDir, { recursive: true, force: true }));
  const file = path.join(logDir, 'renderer-hang.log');
  const baseURL = 'http://localhost:8000';
  const calls = [], dialogs = [], timers = new Map();
  const win = Object.assign(new EventEmitter(), {
    isVisible: () => true, isFocused: () => false, isMinimized: () => false, isDestroyed: () => false,
    webContents: Object.assign(new EventEmitter(), {
      isDestroyed: () => false, getURL: () => baseURL + '/private', executeJavaScript: async () => true,
      forcefullyCrashRenderer: () => calls.push('replace'), reload: () => calls.push('reload'),
    }),
  });
  const state = { allowed: true, language: 'zh', response: 0 };
  const watcher = watchUnresponsive({ win, baseURL, logDir, metrics: () => [{ title: 'private' }],
    allowed: () => state.allowed, language: () => state.language,
    dialog: { showMessageBox: async (parent, options) => {
      dialogs.push(options);
      return { response: await state.response };
    } },
    setTimer(fn, ms) { timers.set(fn, ms); return fn; }, clearTimer(fn) { timers.delete(fn); },
  });
  function fire(ms = 5000) {
    const fn = [...timers.keys()].find(key => timers.get(key) === ms);
    assert.ok(fn, `missing ${ms} timer`);
    timers.delete(fn);
    return fn();
  }
  return { win, file, state, watcher, calls, dialogs, timers, fire };
}

test('transient or cancelled incidents never log, prompt or reload', t => {
  for (const event of ['responsive', 'closed', 'did-finish-load', 'gone', 'quit']) {
    const { win, file, dialogs, calls, timers, watcher } = fixture(t);
    win.emit('unresponsive'); win.emit('unresponsive');
    assert.equal(timers.size, 1);
    if (event === 'gone') assert.equal(watcher.rendererGone({ reason: 'crashed' }), false);
    else if (event === 'did-finish-load') win.webContents.emit(event);
    else if (event === 'quit') watcher.cancel();
    else win.emit(event);
    assert.equal(timers.size + calls.length + dialogs.length, 0);
    assert.equal(fs.existsSync(file), false);
  }
});

test('default waits, warns about drafts, retries slowly and bounds diagnostics to 64 KiB', async t => {
  const { win, file, calls, dialogs, fire, timers } = fixture(t);
  fs.writeFileSync(file, 'x'.repeat(65535));
  win.emit('unresponsive');
  await fire();
  const [options] = dialogs;
  assert.deepEqual(options.buttons, ['继续等待', '重新加载界面']);
  assert.equal(options.defaultId, 0); assert.equal(options.cancelId, 0);
  assert.match(options.detail, /检测到.*草稿/);
  const log = fs.readFileSync(file, 'utf8');
  assert.ok(log.length < 65536); assert.doesNotMatch(log, /private/);
  const entry = JSON.parse(log);
  assert.ok(Date.parse(entry.time)); assert.equal(entry.reason, 'unresponsive');
  assert.equal(entry.processes, 1); assert.ok(entry.mainRSS > 0); assert.equal(entry.visible, true);
  await fire(60000);
  assert.equal(dialogs.length, 2); assert.deepEqual(calls, []);
  win.emit('responsive'); assert.equal(timers.size, 0);
});

test('timeout is conservative, confirmation replaces only UI and consumes one expected exit', async t => {
  const { win, calls, state, dialogs, watcher, fire, timers } = fixture(t);
  state.language = 'en'; state.response = 1;
  win.webContents.executeJavaScript = () => new Promise(() => {});
  win.emit('unresponsive');
  const pending = fire();
  fire(500); await pending;
  assert.match(dialogs[0].detail, /unknown.*drafts/);
  assert.deepEqual(calls, ['replace', 'reload']); assert.equal(timers.size, 0);
  assert.equal(watcher.rendererGone({ reason: 'killed' }), true);
  assert.equal(watcher.rendererGone({ reason: 'crashed' }), false);
});

test('responsive during probe cancels before dialog even when probe later returns', async t => {
  const { win, calls, dialogs, fire } = fixture(t);
  win.emit('unresponsive');
  const pending = fire(); win.emit('responsive'); await pending;
  assert.deepEqual(dialogs, []); assert.deepEqual(calls, []);
});

test('stale dialog consent is ignored on recovery, later hang, shutdown, destruction or crash', async t => {
  for (const event of ['responsive', 'new', 'quit', 'destroy', 'crash']) {
    const { win, calls, state, dialogs, watcher, fire, timers } = fixture(t);
    let answer;
    state.response = new Promise(resolve => { answer = resolve; });
    win.webContents.executeJavaScript = async () => false;
    win.emit('unresponsive');
    const pending = fire();
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(dialogs.length, 1);
    assert.match(dialogs[0].detail, /^未保存的草稿/);
    if (event === 'quit') state.allowed = false;
    else if (event === 'destroy') win.isDestroyed = () => true;
    else if (event === 'crash') assert.equal(watcher.rendererGone({ reason: 'crashed' }), false);
    else {
      win.emit('responsive'); assert.equal(dialogs[0].signal.aborted, true);
      if (event === 'new') win.emit('unresponsive');
    }
    assert.equal(timers.size, 0);
    answer(1); await pending;
    assert.deepEqual(calls, []);
    assert.equal(timers.size, event === 'new' ? 1 : 0);
  }
});

test('failed probe and missing hook warn conservatively; dialog error cannot authorize reload', async t => {
  const { win, state, dialogs, fire, calls } = fixture(t);
  win.webContents.executeJavaScript = async () => { throw Error('private'); };
  state.response = { then(_resolve, reject) { reject(new Error('dialog failed')); } };
  win.emit('unresponsive'); await fire();
  assert.match(dialogs[0].detail, /无法确认保存状态/);
  win.webContents.executeJavaScript = async () => null;
  state.response = 0;
  await fire(60000);
  assert.match(dialogs[1].detail, /无法确认保存状态/);
  assert.deepEqual(calls, []);
});

test('intentional replacement tolerates synchronous gone, never swallows OOM or later crashes', async t => {
  for (const event of ['crashed', 'oom', 'did-finish-load']) {
    const { win, watcher, state, fire, calls } = fixture(t);
    state.response = 1;
    let consumed;
    win.webContents.forcefullyCrashRenderer = () => {
      if (event === 'did-finish-load') win.webContents.emit(event);
      else consumed = watcher.rendererGone({ reason: event });
    };
    win.emit('unresponsive'); await fire();
    if (event !== 'did-finish-load') assert.equal(consumed, event === 'crashed');
    assert.deepEqual(calls, ['reload']);
    assert.equal(watcher.rendererGone({ reason: 'crashed' }), false);
  }
});
