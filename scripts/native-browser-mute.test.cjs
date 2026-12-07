'use strict';
// web/browser.js: per-tab mute control, late-push filtering and lightbox overlay hiding.
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm'), assert = require('node:assert/strict'), { test } = require('node:test');
const A = 'a'.repeat(32), B = 'b'.repeat(32);
class El {
  constructor() { this.attributes = {}; this.dataset = {}; this.listeners = {}; this.hidden = true; this.disabled = false; this.textContent = ''; this.classes = new Set();
    this.classList = { toggle: (name, on) => { if (on) this.classes.add(name); else this.classes.delete(name); } }; }
  setAttribute(k, v) { this.attributes[k] = String(v); } removeAttribute(k) { delete this.attributes[k]; }
  addEventListener(name, fn) { this.listeners[name] = fn; } replaceChildren() {}
}
function fixture() {
  const sent = [], listeners = {}, frames = [], els = { 'btn-browser-mute': new El(), 'browser-mute-status': new El(), 'workbench-tab-preview': new El() };
  let identity = { project_id: 'p', conversation_id: 'A' }, visible = true, overlays = [], fail = null;
  const host = { epoch: 'e1', revision: { [A]: 0, [B]: 0 }, muted: { [A]: false, [B]: false } };
  const state = scope => ({ scope, url: 'about:blank', muted: host.muted[scope], audible: false, revision: host.revision[scope], host_epoch: host.epoch });
  const postMessage = async value => {
    sent.push(value);
    if (value.op === 'set_muted') {
      if (fail) throw new Error(fail);
      host.muted[value.scope] = value.muted; host.revision[value.scope]++;
    }
    return state(value.scope);
  };
  const c = { window: { webkit: { messageHandlers: { browserPanel: { postMessage } } }, addEventListener: (k, fn) => { listeners[k] = fn; } },
    document: { body: {}, getElementById: id => els[id] || null, querySelectorAll: selectors => overlays.filter(o => selectors.split(', ').includes(o.selector)) },
    URLSearchParams, setTimeout, clearTimeout, requestAnimationFrame: fn => { frames.push(fn); return frames.length; } };
  vm.createContext(c); vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/browser.js'), 'utf8'), c);
  const api = async url => ({ ok: true, json: async () => ({ available: true, scope: url.includes('conversation_id=A') ? A : B }) });
  const browser = new c.window.BotsTeamNativeBrowser({ api, context: () => identity, slot: () => ({ hidden: false, getBoundingClientRect: () => ({ x: 0, y: 0, width: 600, height: 600 }) }),
    visible: () => visible, onState() {}, text: (zh, en) => en });
  browser.init();
  return { browser, sent, els, host, state, push: detail => listeners['botsteam-browser-state']({ detail }),
    setIdentity: v => { identity = v; }, setVisible: v => { visible = v; }, setOverlays: v => { overlays = v; }, fail: v => { fail = v; } };
}

test('mute is a set with expected_revision and the button reflects the host state', async () => {
  const f = fixture(), button = f.els['btn-browser-mute'];
  assert.equal(button.hidden, true, 'hidden before a browser scope exists');
  await f.browser.sync();
  assert.equal(button.hidden, false); assert.equal(button.disabled, false); assert.equal(button.attributes['aria-pressed'], 'false');
  assert.deepEqual(f.sent.map(m => m.op), ['state'], 'the button state is read before any page load');
  await f.browser.toggleMute();
  assert.deepEqual({ ...f.sent.at(-1) }, { op: 'set_muted', scope: A, muted: true, expected_revision: 0 });
  assert.equal(button.attributes['aria-pressed'], 'true'); assert.equal(button.dataset.state, 'muted'); assert.match(button.title, /muted/);
  await f.browser.toggleMute();
  assert.deepEqual({ ...f.sent.at(-1) }, { op: 'set_muted', scope: A, muted: false, expected_revision: 1 });
  assert.equal(button.attributes['aria-pressed'], 'false');
});

test('late pushes are dropped by scope + host_epoch + revision; a new host epoch is accepted', async () => {
  const f = fixture(), button = f.els['btn-browser-mute'];
  await f.browser.sync(); await f.browser.toggleMute();
  f.push({ ...f.state(A), muted: false, revision: 0 });
  assert.equal(button.attributes['aria-pressed'], 'true', 'an older revision cannot undo the mute');
  f.push({ ...f.state(B), muted: true, revision: 99 });
  assert.equal(f.browser.revision, 1, 'another scope never updates this tab');
  f.push({ ...f.state(A), audible: true, revision: 2 });
  assert.equal(button.dataset.state, 'muted'); assert.equal(f.browser.audio.audible, true);
  f.push({ ...f.state(A), muted: false, revision: 0, host_epoch: 'restarted' });
  assert.equal(button.attributes['aria-pressed'], 'false');
});

test('A muted does not affect B; switching back restores A from the host', async () => {
  const f = fixture(), button = f.els['btn-browser-mute'];
  await f.browser.sync(); await f.browser.toggleMute();
  f.setIdentity({ project_id: 'p', conversation_id: 'B' }); await f.browser.sync();
  assert.equal(f.browser.scope, B); assert.equal(button.attributes['aria-pressed'], 'false');
  f.setIdentity({ project_id: 'p', conversation_id: 'A' }); await f.browser.sync();
  assert.equal(button.attributes['aria-pressed'], 'true');
});

test('a failed switch keeps the old icon, reports it and is not retried', async () => {
  const f = fixture(), button = f.els['btn-browser-mute'], status = f.els['browser-mute-status'];
  await f.browser.sync(); f.fail('disk full');
  await f.browser.toggleMute();
  assert.equal(f.sent.filter(m => m.op === 'set_muted').length, 1);
  assert.equal(button.attributes['aria-pressed'], 'false'); assert.equal(button.disabled, false);
  assert.equal(status.hidden, false); assert.match(status.textContent, /Couldn't change mute: disk full/);
});

test('background audio marks the Browser tab; open lightbox hides the native view', async () => {
  const f = fixture(), tab = f.els['workbench-tab-preview'];
  await f.browser.sync();
  f.push({ ...f.state(A), audible: true, revision: 1 });
  assert.equal(tab.classes.has('is-audible'), false, 'not marked while the Browser tab is in front');
  f.setVisible(false); f.browser.present();
  assert.equal(tab.classes.has('is-audible'), true); assert.match(tab.attributes['aria-description'], /playing audio/);
  f.setVisible(true);
  f.setOverlays([{ selector: 'dialog.image-lightbox[open]', getClientRects: () => [{}] }]); f.browser.present();
  assert.equal(f.sent.at(-1).op, 'present'); assert.equal(f.sent.at(-1).visible, false);
  f.setOverlays([]); f.browser.present(); assert.equal(f.sent.at(-1).visible, true, 'closing the lightbox restores the view');
});
