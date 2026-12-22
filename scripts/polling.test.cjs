const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const assert = require('node:assert/strict');
const { test } = require('node:test');
const root = path.resolve(__dirname, '..');
const read = file => fs.readFileSync(path.join(root, 'web', file), 'utf8');

function fixture() {
  const timers = [], listeners = {}, document = { hidden: false, addEventListener: (name, fn) => { listeners[name] = fn; } };
  const context = { window: {}, document, setInterval: (fn, ms) => timers.push({ fn, ms }) };
  vm.createContext(context); vm.runInContext(read('polling.js'), context);
  return { polling: context.window.BotsTeamPolling, timers, listeners, document };
}

test('polls keep their intervals, skip hidden ticks and catch up once when visible', () => {
  const f = fixture(), calls = [];
  f.polling.start([{ every: 3000, run: () => calls.push('status') }, { every: 1500, run: () => calls.push('permissions') }]);
  assert.deepEqual(f.timers.map(timer => timer.ms), [3000, 1500]);
  for (const timer of f.timers) timer.fn();
  assert.deepEqual(calls, ['status', 'permissions']);
  f.document.hidden = true; calls.length = 0;
  for (const timer of f.timers) timer.fn();
  f.listeners.visibilitychange();
  assert.deepEqual(calls, [], 'hidden ticks and hide events do nothing');
  f.document.hidden = false; f.listeners.visibilitychange();
  assert.deepEqual(calls, ['status', 'permissions'], 'returning to visible refreshes once');
});

test('app polls through the visibility-aware helper and asks for sudo prompts only with SSH workspaces', () => {
  const app = read('app.js'), html = read('index.html');
  assert.doesNotMatch(app, /setInterval\((pollStatus|\(\) => approvals\.poll)/);
  assert.match(app, /BotsTeamPolling\.start\(\[\{every: 3000, run: pollStatus\}, \{every: 1500, run: \(\) => approvals\.poll\(\)\}, \{every: 1500,/);
  assert.match(app, /\[currentProject, \.\.\.projects\]\.some\(window\.BotsTeamWorkspace\.isRemote\)\) credentialInbox\?\.refresh\(\)/);
  assert.ok(html.indexOf('src="polling.js"') > 0 && html.indexOf('src="polling.js"') < html.indexOf('src="app.js"'));
});
