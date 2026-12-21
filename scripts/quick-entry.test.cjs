'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { createQuickEntry, presetsFor, PRESETS, DEFAULT_ACCELERATOR } = require('../desktop/quick-entry.cjs');

function fixture({ saved, taken = [], platform = 'darwin' } = {}) {
  const registered = new Map(), log = [], stored = { value: saved };
  const globalShortcut = {
    register(accelerator, handler) { if (taken.includes(accelerator)) return false; registered.set(accelerator, handler); return true; },
    unregister(accelerator) { registered.delete(accelerator); },
  };
  const win = { visible: true, minimized: false, focused: false, destroyed: false,
    isDestroyed() { return this.destroyed; }, isVisible() { return this.visible; }, isMinimized() { return this.minimized; }, isFocused() { return this.focused; },
    restore() { this.minimized = false; log.push('restore'); }, show() { this.visible = true; log.push('show'); }, focus() { this.focused = true; log.push('focus'); } };
  const entry = createQuickEntry({ globalShortcut, getWindow: () => win, hideApp: () => { win.focused = false; log.push('hide'); },
    send: (_target, name) => log.push('send:' + name), load: () => stored.value, save: value => { stored.value = value; }, platform });
  return { entry, registered, log, stored, win };
}

test('registers the default preset and summons the window with the composer focused', () => {
  const { entry, registered, log, win } = fixture();
  assert.deepEqual(entry.start(), { accelerator: DEFAULT_ACCELERATOR, registered: true, presets: [...PRESETS] });
  win.minimized = true;
  registered.get(DEFAULT_ACCELERATOR)();
  assert.deepEqual(log, ['restore', 'show', 'focus', 'send:focus-composer']);
  registered.get(DEFAULT_ACCELERATOR)();
  assert.equal(log.at(-1), 'hide', 'a second press while BotsTeam is in front hides it');
});

test('only fixed presets are accepted, switching unregisters the old one and persists the choice', () => {
  const { entry, registered, stored } = fixture();
  entry.start();
  assert.throws(() => entry.set('Control+Space'), /Unsupported/);
  assert.throws(() => entry.set('CommandOrControl+Q'), /Unsupported/);
  assert.equal(entry.set('Alt+Space').registered, true);
  assert.deepEqual([...registered.keys()], ['Alt+Space']);
  assert.equal(stored.value, 'Alt+Space');
  assert.deepEqual(entry.set('off'), { accelerator: 'off', registered: false, presets: [...PRESETS] });
  assert.equal(registered.size, 0);
});

test('a shortcut owned by another app is kept as the choice but reported inactive; unknown saved values fall back', () => {
  const taken = fixture({ saved: 'Alt+Space', taken: ['Alt+Space'] });
  assert.deepEqual(taken.entry.start(), { accelerator: 'Alt+Space', registered: false, presets: [...PRESETS] });
  const unknown = fixture({ saved: 'Control+Space' });
  assert.equal(unknown.entry.start().accelerator, DEFAULT_ACCELERATOR);
  unknown.entry.stop();
  assert.equal(unknown.registered.size, 0);
});

test('Windows never offers or registers Alt+Space, which would take every window system menu', () => {
  const windowsPresets = presetsFor('win32');
  assert.deepEqual(windowsPresets, ['off', 'Control+Alt+Space', 'CommandOrControl+Shift+Space']);
  assert.ok(windowsPresets.includes(DEFAULT_ACCELERATOR), 'the default summon shortcut is unchanged on Windows');
  for (const platform of ['darwin', 'linux']) assert.deepEqual(presetsFor(platform), [...PRESETS], platform);
  const fresh = fixture({ platform: 'win32' });
  assert.deepEqual(fresh.entry.start(), { accelerator: DEFAULT_ACCELERATOR, registered: true, presets: [...windowsPresets] });
  assert.throws(() => fresh.entry.set('Alt+Space'), /Unsupported/);
  assert.deepEqual([...fresh.registered.keys()], [DEFAULT_ACCELERATOR], 'a rejected preset leaves the active one registered');
  // A preference saved before this change falls back to the default without touching Alt+Space.
  const legacy = fixture({ platform: 'win32', saved: 'Alt+Space' });
  assert.deepEqual(legacy.entry.start(), { accelerator: DEFAULT_ACCELERATOR, registered: true, presets: [...windowsPresets] });
  assert.equal(legacy.registered.has('Alt+Space'), false);
  assert.equal(legacy.entry.set('off').accelerator, 'off');
  assert.equal(legacy.stored.value, 'off');
  const kept = fixture({ platform: 'win32', saved: 'CommandOrControl+Shift+Space' });
  assert.equal(kept.entry.start().accelerator, 'CommandOrControl+Shift+Space');
});

test('desktop wiring: preset-only IPC, preload command and bridge, settings row and focus command', () => {
  const root = path.join(__dirname, '..');
  const main = fs.readFileSync(path.join(root, 'desktop/main.cjs'), 'utf8');
  const preload = fs.readFileSync(path.join(root, 'desktop/preload.cjs'), 'utf8');
  const html = fs.readFileSync(path.join(root, 'web/index.html'), 'utf8');
  const commands = fs.readFileSync(path.join(root, 'web/app-commands.js'), 'utf8');
  assert.match(main, /ipc\('botsteam:quick-entry'/);
  assert.match(main, /quickEntry\?\.stop\(\)/);
  assert.match(main, /createQuickEntry\(\{[^}]*platform: process\.platform/);
  assert.match(preload, /'focus-composer'\]\)/);
  assert.match(preload, /quickEntry: \{ postMessage: value => ipcRenderer\.invoke\('botsteam:quick-entry', value\) \}/);
  assert.match(html, /id="quick-entry-settings" hidden/);
  assert.ok(html.indexOf('src="quick-entry.js"') > html.indexOf('src="dom.js"'));
  assert.match(commands, /"focus-composer":/);
});
