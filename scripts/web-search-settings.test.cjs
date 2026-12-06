'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs'), vm = require('node:vm');

class Element {
  constructor(tag) { this.tag = tag; this.children = []; this.events = {}; }
  append(...elements) { this.children.push(...elements); }
  appendChild(element) { this.append(element); }
  replaceChildren(...elements) { this.children = elements; }
  querySelector(selector) { return [...this.all()].find(el => `#${el.id}` === selector); }
  *all() { yield this; for (const child of this.children) yield* child.all(); }
  get textContent() { return (this.text || '') + this.children.map(child => child.textContent).join(''); }
  set textContent(value) { this.text = value; }
  setAttribute() {}
  focus() {}
  addEventListener(event, fn) { this.events[event] = fn; }
}
const ok = (provider, revision) => ({ok: true, json: async () => ({provider, revision, has_api_key: provider === 'brave'})});
function fixture() {
  const window = {}, container = new Element('div'), requests = [];
  vm.runInNewContext(fs.readFileSync(require.resolve('../web/web-search-settings.js'), 'utf8'), {window, document: {createElement: tag => new Element(tag)}, confirm: () => true});
  let handler = async () => ok('duckduckgo', 0);
  const controller = new window.BotsTeamWebSearch({language: () => 'en', api: (url, options) => { requests.push({url, options}); return handler(); }});
  controller.mount(container);
  const select = provider => { const select = container.querySelector('#web-search-provider'); select.value = provider; select.events.change(); };
  const key = value => { const input = container.querySelector('#web-search-key'); input.value = value; input.events.input(); };
  return {controller, container, requests, select, key, setHandler: fn => { handler = fn; }};
}
test('search provider requires an authoritative load, key, and explicit save', async () => {
  const f = fixture();
  await f.controller.save();
  assert.equal(f.requests.length, 0);
  await f.controller.load();
  f.select('brave');
  await f.controller.save();
  assert.equal(f.requests.length, 1, 'the key is required before selecting Brave');
  f.key('fixture-key');
  f.setHandler(async () => ok('brave', 1));
  await f.controller.save();
  assert.deepEqual(JSON.parse(JSON.stringify(f.requests[1])), {url: '/api/web-search/settings', options: {method: 'POST', body: {provider: 'brave', revision: 0, api_key: 'fixture-key'}}});
  assert.equal(f.container.querySelector('#web-search-key').value, '');
  assert.match(f.container.textContent, /Applies to the next search/);
  f.select('duckduckgo');
  assert.match(f.container.textContent, /clears the stored Brave API key/);
  f.setHandler(async () => ok('duckduckgo', 2));
  await f.controller.save();
  assert.equal(Object.hasOwn(f.requests[2].options.body, 'api_key'), false);
});

test('a search settings conflict clears the key draft without replaying its write', async () => {
  const f = fixture(); await f.controller.load(); f.select('brave'); f.key('fixture-key');
  f.setHandler(async () => ({ok: false, status: 409, json: async () => ({error: 'conflict'})}));
  await f.controller.save(); await f.controller.save();
  assert.equal(f.controller.config, null);
  assert.equal(f.container.querySelector('#web-search-key').value, '');
  assert.equal(f.requests.filter(r => r.options?.method === 'POST').length, 1);
  assert.match(f.container.textContent, /Reload before saving/);
});
