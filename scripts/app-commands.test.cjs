'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.resolve(__dirname, '..');
const source = fs.readFileSync(path.join(root, 'web/app-commands.js'), 'utf8');

function harness({ platform = 'MacIntel', modal = false } = {}) {
  const clicks = [];
  const button = (id, extra = {}) => ({ id, isConnected: true, disabled: false, hiddenAncestor: false, ...extra,
    closest(selector) { assert.equal(selector, '[hidden]'); return this.hiddenAncestor ? {} : null; },
    click() { clicks.push(this.id); } });
  const elements = {
    'btn-new-project': button('btn-new-project'), 'btn-sidebar-settings': button('btn-sidebar-settings'),
    'btn-history-search': button('btn-history-search'), 'btn-sidebar-toggle': button('btn-sidebar-toggle'),
    'btn-context-files': button('btn-context-files'), 'btn-stop-current': button('btn-stop-current', { hiddenAncestor: true }),
  };
  const selectors = { '.conversation-new': button('conversation-new'), '#btn-send-stop.btn-stop': button('btn-send-stop'),
    'dialog[open], .grok-modal-overlay.active': null };
  const state = { modal };
  const listeners = {};
  const document = { readyState: 'complete', getElementById: id => elements[id] || null,
    querySelector: s => (s === 'dialog[open], .grok-modal-overlay.active' ? (state.modal ? {} : null) : selectors[s] || null) };
  const window = { navigator: { platform }, addEventListener: (type, fn) => { (listeners[type] ||= []).push(fn); } };
  vm.runInNewContext(source, { window, document, Date });
  const fire = (type, event) => { for (const fn of listeners[type] || []) fn(event); return event; };
  const key = (key, mods = {}) => {
    const event = { key, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, isComposing: false, repeat: false,
      defaultPrevented: false, ...mods, preventDefault() { this.defaultPrevented = true; } };
    return fire('keydown', event);
  };
  return { api: window.BotsTeamAppCommands, clicks, elements, selectors, state, key, fire };
}

test('PI-Desktop default shortcuts press the existing controls', () => {
  const h = harness();
  const expected = { n: 'conversation-new', o: 'btn-new-project', ',': 'btn-sidebar-settings', k: 'btn-history-search',
    b: 'btn-sidebar-toggle', j: 'btn-context-files', '.': 'btn-send-stop' };
  for (const [key, id] of Object.entries(expected)) {
    h.clicks.length = 0;
    const event = h.key(key, { metaKey: true });
    assert.deepEqual(h.clicks, [id], key);
    assert.equal(event.defaultPrevented, true, key);
  }
  // Uppercase (caps lock) still maps; the visible single-chat stop wins over the team button.
  h.clicks.length = 0; h.key('N', { metaKey: true }); assert.deepEqual(h.clicks, ['conversation-new']);
  h.elements['btn-stop-current'].hiddenAncestor = false;
  h.clicks.length = 0; h.key('.', { metaKey: true }); assert.deepEqual(h.clicks, ['btn-stop-current']);
});

test('modifiers, IME and platform conventions leave native keys alone', () => {
  const mac = harness();
  for (const mods of [{}, { ctrlKey: true }, { metaKey: true, shiftKey: true }, { metaKey: true, altKey: true },
    { metaKey: true, isComposing: true }, { metaKey: true, repeat: true }, { metaKey: true, ctrlKey: true }]) {
    const event = mac.key('n', mods);
    assert.equal(event.defaultPrevented, false, JSON.stringify(mods));
  }
  assert.deepEqual(mac.clicks, []);
  const win = harness({ platform: 'Win32' });
  assert.equal(win.key('n', { metaKey: true }).defaultPrevented, false);
  win.key('n', { ctrlKey: true });
  assert.deepEqual(win.clicks, ['conversation-new']);
});

test('unavailable controls and open modals do not claim the key, except stop', () => {
  const h = harness();
  h.selectors['.conversation-new'].disabled = true;
  assert.equal(h.key('n', { metaKey: true }).defaultPrevented, false);
  h.elements['btn-context-files'].isConnected = false;
  assert.equal(h.key('j', { metaKey: true }).defaultPrevented, false);
  h.state.modal = true;
  for (const key of ['o', ',', 'k', 'b']) assert.equal(h.key(key, { metaKey: true }).defaultPrevented, false, key);
  assert.deepEqual(h.clicks, []);
  h.key('.', { metaKey: true });
  assert.deepEqual(h.clicks, ['btn-send-stop']);
});

test('collapsed sidebar controls still work; hidden ancestors do not', () => {
  const h = harness();
  h.key('k', { metaKey: true });
  assert.deepEqual(h.clicks, ['btn-history-search']);
  h.elements['btn-history-search'].hiddenAncestor = true;
  assert.equal(h.key('k', { metaKey: true }).defaultPrevented, false);
});

test('menu commands run once and a same-press menu echo is dropped', () => {
  const h = harness();
  h.fire('botsteam-command', { detail: 'toggle-sidebar' });
  assert.deepEqual(h.clicks, ['btn-sidebar-toggle']);
  h.key('b', { metaKey: true });
  h.fire('botsteam-command', { detail: 'toggle-sidebar' });
  assert.deepEqual(h.clicks, ['btn-sidebar-toggle', 'btn-sidebar-toggle']);
  h.fire('botsteam-command', { detail: 'rm -rf' });
  h.fire('botsteam-command', { detail: 'settings' });
  assert.deepEqual(h.clicks.slice(2), ['btn-sidebar-settings']);
});

test('desktop menu and preload forward only the known commands', () => {
  const main = fs.readFileSync(path.join(root, 'desktop/main.cjs'), 'utf8');
  const preload = fs.readFileSync(path.join(root, 'desktop/preload.cjs'), 'utf8');
  const html = fs.readFileSync(path.join(root, 'web/index.html'), 'utf8');
  const h = harness();
  assert.match(main, /registerAccelerator: false/);
  assert.match(main, /mainFrame\.send\('botsteam:command', name\)/);
  for (const name of h.api.commands) {
    assert.ok(main.includes(`command('${name}'`), `menu ${name}`);
    assert.ok(preload.includes(`'${name}'`), `preload ${name}`);
  }
  assert.ok(html.indexOf('src="app-commands.js"') > 0 && html.indexOf('src="app-commands.js"') < html.indexOf('src="app.js"'));
});
