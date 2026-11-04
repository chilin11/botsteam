'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const { CredentialBridge } = require('../desktop/credential-bridge.cjs');
class El {
  constructor(tag) { this.tagName = tag.toUpperCase(); this.children = []; this.listeners = {}; this.value = ''; this.disabled = false; this.textContent = ''; }
  append(...items) { for (const e of items) { e.parent = this; this.children.push(e); } }
  setAttribute() {} addEventListener(type, fn) { this.listeners[type] = fn; }
  querySelectorAll() { return this.children.flatMap(e => [e, ...e.querySelectorAll()]).filter(e => ['INPUT', 'BUTTON'].includes(e.tagName)); }
  focus() {} showModal() {} remove() { if (this.parent) this.parent.children = this.parent.children.filter(e => e !== this); }
}
function fixture(api) {
  const window = {}, document = { body: new El('body'), activeElement: null, createElement: tag => new El(tag) };
  vm.runInNewContext(fs.readFileSync(require.resolve('../web/credentials.js'), 'utf8'), { window, document });
  return new window.BotsTeamCredentials({ api, language: () => 'en', notice() {} });
}
const prompt = { id: 'prompt', scope: { host: 'fixture.test', port: 22, user: 'alice' }, command: '<do not render as HTML>', rejected: false };
test('dedicated input is masked, stable while pending, cleared immediately and never automatically resubmitted', async () => {
  let pending = [prompt], release, posts = 0;
  const ui = fixture(async (url, options) => {
    if (!options) return { ok: true, json: async () => pending };
    posts++; assert.equal(options.body.secret, 'fixture-password');
    return new Promise((_, reject) => { release = reject; });
  });
  await ui.refresh(); assert.equal(ui.input.type, 'password');
  ui.input.value = 'fixture-password'; const input = ui.input;
  await ui.refresh(); assert.equal(ui.input, input); assert.equal(ui.input.value, 'fixture-password');
  const sending = ui.answer(false); assert.equal(input.value, ''); await ui.answer(false); assert.equal(posts, 1);
  release(Error('lost acknowledgement')); await sending; await ui.refresh(); assert.equal(posts, 1);
  assert.equal(ui.current.id, prompt.id); assert.equal(ui.input.value, '');
  pending = []; await ui.refresh(); assert.equal(ui.current, null); assert.equal(input.value, '');
});
test('cancel is a separate one-shot action, not a chat answer', async () => {
  let sent;
  const ui = fixture(async (url, options) => { if (options) sent = { url, ...options }; return { ok: true, json: async () => [] }; });
  ui.show(prompt); ui.input.value = 'unsent-password'; await ui.answer(true);
  assert.equal(sent.url, '/api/ssh/credentials/requests/prompt');
  assert.equal(sent.body.secret, ''); assert.equal(sent.body.cancel, true); assert.equal(ui.current, null);
});
test('desktop credential bridge neither caches secret replies nor replays a lost result', async () => {
  let polls = 0, gets = 0, posts = 0, controller;
  const command = { id: 'a'.repeat(48), action: 'get', scope: {} };
  const bridge = { async request(url, body) {
    if (url.endsWith('/poll')) { polls++; if (polls === 1) return { status: 200, json: async () => command }; controller.stop(); return { status: 204 }; }
    posts++; assert.equal(body.secret, 'fixture-secret'); throw Error('lost response');
  } };
  controller = new CredentialBridge({ bridge, vault: { get() { gets++; return 'fixture-secret'; } } });
  await controller.start(); assert.equal(gets, 1); assert.equal(posts, 1); assert.equal(controller.completed, undefined); assert.equal(command.secret, '');
});

test('a late pending snapshot cannot reopen an acknowledged prompt', async () => {
  const ui = fixture(async (_url, options) => ({ ok: true, json: async () => options ? [] : [prompt] }));
  await ui.refresh(); ui.input.value = 'fixture-password'; await ui.answer(false);
  await ui.refresh(); assert.equal(ui.current, null);
});
