const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const { test } = require('node:test');
const root = path.resolve(__dirname, '..');
class Element {
  constructor(tag = 'div') { this.tagName = tag; this.children = []; this.value = ''; this.style = {}; this.dataset = {}; this.attrs = {}; this.listeners = {}; this.disabled = false; const classes = new Set(); this.classList = { toggle: (key, on) => on ? classes.add(key) : classes.delete(key), contains: key => classes.has(key) }; }
  appendChild(child) { this.children.push(child); return child; }
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.children = children; this._text = ''; }
  set textContent(value) { this._text = value; this.children = []; }
  get textContent() { return (this._text || '') + this.children.map(child => child.textContent).join(''); }
  setAttribute(key, value) { this.attrs[key] = value; }
  addEventListener(key, callback) { this.listeners[key] = callback; }
  querySelectorAll() { return []; }
}
function fixture() {
  const elements = new Map(), requests = [], storage = new Map();
  const document = { documentElement: { dataset: {} }, createElement: tag => new Element(tag), getElementById(id) { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); } };
  let handler = async (url) => ({ ok: true, json: async () => url === '/api/providers' ? [] : { ok: true, models: [] } });
  const context = { window: {}, document, URL, localStorage: { getItem: key => storage.get(key), setItem: (key, value) => storage.set(key, value) }, confirm: () => true };
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(root, 'web/settings.js'), 'utf8'), context);
  const controller = new context.window.BotsTeamSettings({ api: (url, options) => { requests.push({ url, options }); return handler(url, options); }, language: () => 'en', onProviders() {}, onLanguage() {}, openKnowledge() {}, openPlugins() {} });
  controller.init();
  return { controller, document, requests, storage, elements, setHandler: value => { handler = value; } };
}
const provider = { id: 'gateway', api: 'openai-responses', baseUrl: 'https://gateway.example/v1', apiKey: '••••••••', models: [{ id: 'model-a', name: 'Model A', contextWindow: 200000, reasoning: true, compat: { streamUsage: true } }] };
test('editing a saved provider never puts its masked key into the input or storage', () => {
  const f = fixture(); f.controller.providers = [provider]; f.controller.edit(provider);
  assert.equal(f.document.getElementById('prov-key-input').value, '');
  assert.equal(f.document.getElementById('prov-id-input').disabled, true);
  assert.equal(f.controller.draft().api, 'openai-responses');
  assert.equal(f.storage.size, 1); assert.equal(f.storage.get('botsteam_theme'), 'dark');
  assert.match(f.document.getElementById('prov-key-input').placeholder, /leave blank/);
});
test('manual model addition de-duplicates and existing model metadata survives discovery and save', async () => {
  const f = fixture(); f.controller.providers = [provider]; f.controller.loaded = true; f.controller.edit(provider);
  f.document.getElementById('prov-model-add-input').value = 'model-a'; f.controller.addModel();
  assert.equal(f.controller.models.length, 1);
  f.setHandler(async (url, options) => ({ ok: true, json: async () => url === '/api/providers/test' ? { ok: true, models: [{ id: 'model-a' }, { id: 'model-b' }] } : url === '/api/providers' && !options ? [provider] : { ok: true } }));
  await f.controller.discover();
  assert.equal(f.controller.models.length, 2);
  assert.equal(f.controller.models[0].contextWindow, 200000);
  await f.controller.save();
  const saved = f.requests.find(request => request.url === '/api/providers' && request.options?.method === 'POST');
  assert.equal(saved.options.body.apiKey, '');
  assert.equal(saved.options.body.models[0].compat.streamUsage, true);
  assert.equal(f.controller.dirty, false);
});
test('discovery HTTP errors remain errors, no invented models or success status', async () => {
  const f = fixture(); f.controller.edit(provider);
  f.setHandler(async () => ({ ok: false, json: async () => ({ error: 'HTTP 401' }) }));
  await f.controller.discover();
  assert.match(f.document.getElementById('prov-test-feedback').textContent, /401/);
  assert.match(f.document.getElementById('prov-test-feedback').className, /is-error/);
  assert.equal(f.controller.models.length, 1);
  assert.equal(f.controller.busy, false);
});
test('changing a saved endpoint requires a fresh key before network access', async () => {
  const f = fixture(); f.controller.providers = [provider]; f.controller.edit(provider);
  f.document.getElementById('prov-url-input').value = 'https://other.example/v1';
  await f.controller.discover(); await f.controller.save();
  assert.equal(f.requests.length, 0);
  assert.match(f.document.getElementById('prov-test-feedback').textContent, /Re-enter/);
});
test('new provider creation cannot overwrite an existing ID; presets do not invent model IDs', async () => {
  const f = fixture(); f.controller.providers = [provider];
  f.controller.applyPreset('anthropic');
  assert.equal(f.controller.draft().api, 'anthropic-messages');
  assert.equal(f.controller.models.length, 0);
  f.document.getElementById('prov-id-input').value = 'gateway';
  await f.controller.save();
  assert.equal(f.requests.length, 0);
  assert.match(f.document.getElementById('prov-test-feedback').textContent, /already exists/);
});
test('slow initial provider load never erases an unsaved draft', async () => {
  const f = fixture(); let finish;
  f.setHandler(() => new Promise(resolve => { finish = resolve; }));
  const load = f.controller.load();
  f.document.getElementById('prov-id-input').value = 'my-draft'; f.controller.dirty = true;
  finish({ ok: true, json: async () => [provider] }); await load;
  assert.equal(f.document.getElementById('prov-id-input').value, 'my-draft');
});
test('navigation selects one pane and theme changes apply immediately', () => {
  const f = fixture(); f.controller.selectTab('appearance');
  for (const tab of ['providers', 'bots', 'skills', 'appearance']) assert.equal(f.document.getElementById(`pane-${tab}`).style.display, tab === 'appearance' ? 'block' : 'none');
  f.controller.setTheme('light'); assert.equal(f.document.documentElement.dataset.theme, 'light');
  assert.equal(f.storage.get('botsteam_theme'), 'light');
});
test('all settings IDs are present in real HTML and demo generation is absent', () => {
  const html = fs.readFileSync(path.join(root, 'web/index.html'), 'utf8');
  const source = fs.readFileSync(path.join(root, 'web/settings.js'), 'utf8');
  const ids = new Set([...html.matchAll(/id="([^"]+)"/g)].map(match => match[1]));
  for (const [, id] of source.matchAll(/this\.el\("([^"]+)"\)/g)) assert.ok(ids.has(id), `missing ${id}`);
  for (const tab of ['providers', 'bots', 'skills', 'appearance']) { assert.ok(ids.has(`pane-${tab}`)); assert.ok(ids.has(`tab-btn-${tab}`)); }
  assert.equal(html.includes('btn-generate-test-image'), false);
});
