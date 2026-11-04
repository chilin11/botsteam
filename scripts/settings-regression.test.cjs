const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const { test } = require('node:test');
const root = path.resolve(__dirname, '..');
class Element {
  constructor(tag = 'div') { this.tagName = tag; this.children = []; this.value = ''; this.style = {}; this.dataset = {}; this.attrs = {}; this.listeners = {}; this.disabled = false; const classes = new Set(); this.classList = { add:key=>classes.add(key), remove:key=>classes.delete(key), toggle: (key, on) => on ? classes.add(key) : classes.delete(key), contains: key => classes.has(key) }; }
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
  const document = { documentElement: new Element(), createElement: tag => new Element(tag), getElementById(id) { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); } };
  let handler = async (url) => ({ ok: true, json: async () => url === '/api/providers' ? [] : { ok: true, models: [] } });
  const context = { window: {addEventListener(){}}, document, URL, localStorage: { getItem: key => storage.get(key), setItem: (key, value) => storage.set(key, value) }, confirm: () => true, getComputedStyle:()=>({}), requestAnimationFrame:()=>0, cancelAnimationFrame(){} };
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(root, 'web/theme.js'), 'utf8'), context);
  vm.runInContext(fs.readFileSync(path.join(root, 'web/provider-presets.js'), 'utf8'), context);
  vm.runInContext(fs.readFileSync(path.join(root, 'web/settings.js'), 'utf8'), context);
  const controller = new context.window.BotsTeamSettings({ api: (url, options) => { requests.push({ url, options }); return handler(url, options); }, language: () => 'en', onProviders() {}, onLanguage() {}, openKnowledge() {}, openPlugins() {} });
  controller.init();
  return { controller, document, requests, storage, elements, capabilities:context.window.BotsTeamModelCapabilities, setHandler: value => { handler = value; } };
}
const provider = { id: 'gateway', api: 'openai-responses', baseUrl: 'https://gateway.example/v1', apiKey: '••••••••', models: [{ id: 'model-a', name: 'Model A', contextWindow: 200000, reasoning: true, compat: { streamUsage: true } }] };
test('editing a saved provider never puts its masked key into the input or storage', () => {
  const f = fixture(); f.controller.providers = [provider]; f.controller.edit(provider);
  assert.equal(f.document.getElementById('prov-key-input').value, '');
  assert.equal(f.document.getElementById('prov-id-input').disabled, true);
  assert.equal(f.controller.draft().api, 'openai-responses');
  assert.equal(f.storage.size, 0, 'theme bootstrap reads saved preferences without rewriting storage');
  assert.match(f.document.getElementById('prov-key-input').placeholder, /leave blank/);
});
test('switching providers refreshes the visible protocol and never changes another provider', async () => {
  const f = fixture(), a = {...provider}, b = {id:'anthropic-b', api:'anthropic-messages', baseUrl:'https://other.example/v1', apiKey:'••••••••', authHeader:true, models:[{id:'claude-b'}]};
  const refreshed = []; f.controller.setChoice = (id, value) => { f.document.getElementById(id).value = value; refreshed.push([id,value]); };
  f.controller.providers = [a,b]; f.controller.loaded = true;
  f.controller.edit(a); assert.equal(f.controller.draft().api,'openai-responses');
  f.controller.edit(b); assert.equal(f.controller.draft().api,'anthropic-messages'); assert.equal(f.controller.draft().authHeader,true);
  assert.ok(refreshed.some(([id,v]) => id === 'prov-api-select' && v === 'anthropic-messages'));
  f.document.getElementById('prov-api-select').value='openai-completions'; f.document.getElementById('prov-key-input').value='replacement';
  f.setHandler(async (url, options) => ({ok:true,json:async()=> url === '/api/providers' && !options ? [a,b] : {ok:true}}));
  await f.controller.save(); const sent=f.requests.find(r=>r.options?.method==='POST' && r.url==='/api/providers').options.body;
  assert.equal(sent.id,'anthropic-b'); assert.equal(sent.api,'openai-completions'); assert.equal(a.api,'openai-responses');
  f.controller.edit(a); assert.equal(f.controller.draft().api,'openai-responses');
});
test('manual model addition de-duplicates and existing model metadata survives discovery and save', async () => {
  const f = fixture(); f.controller.providers = [provider]; f.controller.loaded = true; f.controller.edit(provider);
  f.document.getElementById('prov-model-add-input').value = 'model-a'; f.controller.addModel();
  assert.equal(f.controller.models.length, 1);
  f.setHandler(async (url, options) => ({ ok: true, json: async () => url === '/api/providers/test' ? { ok: true, models: [{ id: 'model-a' }, { id: 'model-b' }] } : url === '/api/providers' && !options ? [provider] : { ok: true } }));
  await f.controller.discover();
  assert.equal(f.controller.models.length, 1, 'newly discovered models must stay unselected');
  assert.equal(f.controller.catalog.length, 2);
  f.controller.selectModel('model-b', true);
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
  assert.equal(f.requests.filter(request=>request.url!=='/api/models/metadata').length, 0);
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

test('fetching a new provider catalog never opts models in automatically', async () => {
  const f = fixture(); f.controller.applyPreset('anthropic');
  f.setHandler(async () => ({ ok: true, json: async () => ({ models: [{ id: 'claude-a' }, { id: 'claude-b' }] }) }));
  await f.controller.discover(); assert.equal(f.controller.catalog.length, 2); assert.equal(f.controller.draft().models.length, 0);
  assert.match(f.document.getElementById('prov-test-feedback').textContent, /unselected/);
});

test('all, none, invert and individual selection operate only on current filtered results', () => {
  const f = fixture(); f.controller.edit({ ...provider, models: [{ id: 'a-one' }, { id: 'a-two' }, { id: 'b-one' }] });
  f.controller.selectModels('none'); assert.equal(f.controller.models.length, 0);
  f.controller.modelQuery = 'a-'; f.controller.selectModels('all'); assert.deepEqual(Array.from(f.controller.models, m => m.id), ['a-one', 'a-two']);
  f.controller.selectModels('invert'); assert.equal(f.controller.models.length, 0);
  f.controller.selectModel('b-one', true); f.controller.selectModels('invert'); assert.equal(f.controller.models.length, 3);
  f.controller.selectModels('none'); assert.deepEqual(Array.from(f.controller.models, m => m.id), ['b-one']);
});

test('model context, output and thinking preferences are independent and survive selection changes', () => {
  const f = fixture(); f.controller.edit({ ...provider, models: [{ id: 'one', reasoning: true, contextWindow: 128000 }, { id: 'two', contextWindow: 32000 }] });
  f.controller.updateModel('one', { contextWindow: 256000, maxTokens: 12000, botsteam: { thinkingLevel: 'high' }, thinkingLevelMap: { max: null } });
  const one = f.controller.draft().models[0], two = f.controller.draft().models[1];
  assert.equal(one.contextWindow, 256000); assert.equal(one.botsteam.thinkingLevel, 'high'); assert.equal(two.contextWindow, 32000); assert.equal(two.botsteam, undefined);
  f.controller.selectModel('one', false); f.controller.selectModel('one', true);
  assert.equal(f.controller.draft().models.find(m => m.id === 'one').maxTokens, 12000);
});

test('invalid token limits and unsupported default thinking are rejected before saving', async () => {
  const f = fixture(); f.controller.edit(provider); f.controller.updateModel('model-a', { contextWindow: 1000, maxTokens: 2000 });
  await f.controller.save(); assert.equal(f.requests.filter(request=>request.url!=='/api/models/metadata').length, 0); assert.match(f.document.getElementById('prov-test-feedback').textContent, /cannot exceed/);
  f.controller.updateModel('model-a', { maxTokens: 500, reasoning: false, botsteam: { thinkingLevel: 'high' } });
  await f.controller.save(); assert.equal(f.requests.filter(request=>request.url!=='/api/models/metadata').length, 0); assert.match(f.document.getElementById('prov-test-feedback').textContent, /not supported/);
});

test('provider preset catalog includes grouped native Google, Anthropic, coding and local options', () => {
  const f = fixture(); const groups = f.document.getElementById('prov-preset-select').children.filter(item => item.tagName === 'optgroup');
  assert.equal(groups.length, 5); assert.ok(groups.flatMap(g => g.children).length >= 30);
  f.controller.applyPreset('anthropic'); assert.equal(f.controller.draft().baseUrl, 'https://api.anthropic.com');
  f.controller.applyPreset('google'); assert.equal(f.controller.draft().api, 'google-generative-ai');
  f.controller.applyPreset('ollama'); assert.equal(f.controller.draft().apiKey, 'ollama');
});

test('Anthropic gateway auth is explicit and preserved in the saved draft', () => {
  const f = fixture(); f.controller.edit({ ...provider, api: 'anthropic-messages', authHeader: true });
  assert.equal(f.document.getElementById('prov-auth-group').hidden, false); assert.equal(f.controller.draft().authHeader, true);
  f.document.getElementById('prov-auth-select').value = 'default'; assert.equal(f.controller.draft().authHeader, false);
});

test('large model catalogs render in bounded batches without changing selections', () => {
  const f = fixture(); f.controller.catalog = Array.from({ length: 500 }, (_, i) => ({ id: `model-${i}` })); f.controller.renderModels();
  assert.equal(f.document.getElementById('prov-models-chips').children.length, 61); assert.equal(f.controller.models.length, 0);
});

test('selected-model edits never mutate saved provider metadata before save', () => {
  const f = fixture(); f.controller.edit(provider); f.controller.updateModel('model-a', { contextWindow: 99999 });
  assert.equal(provider.models[0].contextWindow, 200000); assert.equal(f.controller.draft().models[0].compat.streamUsage, true);
});

const descendants = element => [element, ...element.children.flatMap(descendants)];
test('custom model fields show verified Pi defaults without silently persisting overrides', () => {
  const f=fixture();f.controller.edit({...provider,models:[{id:'gateway-alias'}]});
  const fields=descendants(f.document.getElementById('model-fields-body'));
  assert.equal(Number(fields.find(el=>el.dataset.modelField==='contextWindow').value),128000);
  assert.equal(Number(fields.find(el=>el.dataset.modelField==='maxTokens').value),16384);
  assert.equal(f.controller.draft().models[0].contextWindow,undefined);
  assert.equal(f.controller.draft().models[0].maxTokens,undefined);
  assert.match(f.document.getElementById('model-fields-body').textContent,/not a published limit/);
  assert.equal(f.controller.dirty,false);
});
test('one compact editor retains explicit metadata and token/reasoning quick choices update only that model', () => {
  const f=fixture();f.controller.edit({...provider,models:[{...provider.models[0],maxTokens:16384},{id:'second'}]});
  const fields=descendants(f.document.getElementById('model-fields-body'));
  assert.equal(Number(fields.find(el=>el.dataset.modelField==='contextWindow').value),200000);
  fields.find(el=>el.dataset.tokenValue==='256000').listeners.click();
  fields.find(el=>el.dataset.modelField==='defaultThinking'&&el.value==='high').listeners.change();
  const [first,second]=f.controller.draft().models;
  assert.equal(first.contextWindow,256000);assert.equal(first.botsteam.thinkingLevel,'high');
  assert.equal(first.compat.streamUsage,true);assert.equal(second.contextWindow,undefined);
  assert.equal(f.document.getElementById('prov-models-chips').children.length,2);
});
test('default reasoning respects declared capability exclusions and never infers aliases', () => {
  const f=fixture();assert.equal(f.capabilities.defaultThinking({id:'gpt-unverified'}),'medium');
  assert.equal(f.capabilities.defaultThinking({id:'gpt-unverified',reasoning:false}),'off');
  assert.equal(f.capabilities.defaultThinking({reasoning:true}),'medium');
  const restricted={reasoning:true,thinkingLevelMap:{medium:null}};
  assert.ok(f.capabilities.supported(restricted).includes(f.capabilities.defaultThinking(restricted)));
  assert.notEqual(f.capabilities.defaultThinking(restricted),'medium');
});

test('larger decimal presets, default-on reasoning and automatic capacities remain distinct from overrides',async()=>{
  const f=fixture();f.controller.edit({...provider,models:[{id:'one',botsteam:{capacityDefaults:{contextWindow:1000000,maxTokens:128000,source:'pi-native'}}}]});
  let fields=descendants(f.document.getElementById('model-fields-body'));
  assert.equal(Number(fields.find(el=>el.dataset.modelField==='contextWindow').value),1000000);
  assert.equal(Number(fields.find(el=>el.dataset.modelField==='maxTokens').value),128000);
  assert.equal(fields.find(el=>el.dataset.modelField==='reasoning').checked,true);
  for(const value of ['128000','256000','500000','1000000','32000','64000'])assert.ok(fields.some(el=>el.dataset.tokenValue===value));
  fields.find(el=>el.dataset.tokenValue==='256000').listeners.click();
  assert.equal(f.controller.draft().models[0].contextWindow,256000);
  fields.find(el=>el.dataset.tokenAuto==='contextWindow').listeners.click();
  assert.equal(f.controller.draft().models[0].contextWindow,undefined);
  assert.equal(f.controller.draft().models[0].botsteam.capacityDefaults.contextWindow,1000000);
});
test('provider metadata refresh fills automatic defaults without changing manual overrides or exclusions',async()=>{
  const f=fixture();f.controller.edit({...provider,models:[{id:'one',contextWindow:256000,reasoning:false,compat:{keep:true}}]});
  f.setHandler(async url=>({ok:true,json:async()=>url==='/api/providers/test'?{models:[{id:'one',contextWindow:1000000,maxTokens:128000,reasoning:true}]}:{defaults:{one:{contextWindow:999999,maxTokens:64000}}}}));
  await f.controller.discover();const model=f.controller.draft().models[0];
  assert.equal(model.contextWindow,256000);assert.equal(model.reasoning,false);assert.equal(model.compat.keep,true);
  assert.equal(model.botsteam.capacityDefaults.contextWindow,999999);assert.equal(model.botsteam.capacityDefaults.maxTokens,64000);
});

test('catalog refresh replaces automatic fields, preserves per-field overrides and never enables entries',async()=>{
  const f=fixture();f.setHandler(async()=>({ok:true,json:async()=>({defaults:{one:{contextWindow:1050000,maxTokens:128000,source:'models.dev'}}})}));
  f.controller.edit({...provider,models:[{id:'one',contextWindow:500000,reasoning:false,botsteam:{thinkingLevel:'off',capacityDefaults:{contextWindow:272000,maxTokens:8192,source:'pi-native'}}}]});
  await f.controller.fillCatalogDefaults();const saved=f.controller.draft().models[0];
  assert.equal(saved.contextWindow,500000);assert.equal(saved.maxTokens,undefined);assert.equal(saved.reasoning,false);assert.equal(saved.botsteam.thinkingLevel,'off');assert.equal(saved.botsteam.capacityDefaults.contextWindow,1050000);assert.equal(saved.botsteam.capacityDefaults.maxTokens,128000);
  assert.equal(f.controller.models.length,1);
  const req=f.requests.find(r=>r.url==='/api/models/metadata');assert.equal(req.options.body.providerId,'gateway');assert.equal(req.options.body.baseUrl,provider.baseUrl);assert.equal(req.options.body.apiKey,undefined);
});
test('late catalog metadata for a previous endpoint is ignored',async()=>{
  const f=fixture();let resolve;f.setHandler(()=>new Promise(done=>{resolve=done;}));f.controller.edit({...provider,models:[{id:'one'}]});
  f.document.getElementById('prov-url-input').value='https://different.example/v1';resolve({ok:true,json:async()=>({defaults:{one:{contextWindow:1000000,source:'models.dev'}}})});
  await new Promise(done=>setImmediate(done));assert.equal(f.controller.draft().models[0].botsteam,undefined);
});
test('skills panel renders rich cards with collapsible body and supports authoring drawer', async () => {
  const f = fixture();
  f.controller.options.project = () => ({ id: 'proj-sample' });
  f.controller.options.employees = () => [
    { id: 'bot_operator', name: '桌面操作员', role: 'operator' },
    { id: 'bot_leader', name: 'Leader', role: 'leader' }
  ];
  f.setHandler(async url => {
    if (url.startsWith('/api/skills')) {
      return {
        ok: true,
        json: async () => [
          { id: 's1', project_id: 'proj-sample', employee_id: 'bot_operator', name: 'gui-automation', revision: 2, description: 'Desk observation and clicks', body: 'Step 1: observe\nStep 2: act' }
          ,{ id: 'builtin_computer_use', project_id: '', employee_id: '', name: 'computer-use', revision: 1, builtin: true, description: 'Computer Use desktop GUI automation', body: '# Computer Use' }
        ]
      };
    }
    return { ok: true, json: async () => [] };
  });
  await f.controller.loadSkills();
  const list = f.document.getElementById('settings-skills-list');
  assert.equal(list.children.length, 2);
  const builtin = list.children[1];
  assert.match(builtin.textContent, /computer-use/);
  assert.match(builtin.textContent, /Built-in|内置/);
  assert.doesNotMatch(builtin.textContent, /r1 ·/, 'built-in skills are not owned by one member');
  const card = list.children[0];
  assert.match(card.textContent, /gui-automation/);
  assert.match(card.textContent, /桌面操作员/);
  assert.match(card.textContent, /Desk observation and clicks/);
  assert.match(card.textContent, /Step 1: observe/);
  const empSelect = f.document.getElementById('skill-employee-select');
  assert.equal(empSelect.children.length, 2);
  assert.equal(empSelect.children[0].value, 'bot_operator');
});

test('Delete is offered only for saved providers and the save bar marks unsaved drafts', () => {
  const f = fixture(), bar = new Element();
  f.document.querySelector = selector => selector === '#pane-providers .settings-save-bar' ? bar : null;
  f.controller.edit(null, true);
  assert.equal(f.document.getElementById('btn-prov-delete').hidden, true, 'nothing to delete before the first save');
  assert.equal(bar.classList.contains('is-dirty'), false);
  f.controller.dirty = true;
  assert.equal(bar.classList.contains('is-dirty'), true);
  f.controller.providers = [provider]; f.controller.edit(provider, true);
  assert.equal(f.document.getElementById('btn-prov-delete').hidden, false);
  assert.equal(bar.classList.contains('is-dirty'), false);
});

test('Remote SSH has its own managed settings tab and closes UI without closing connections', () => {
  const f = fixture(), calls = [];
  f.controller.remoteSSH = { mountManager: el => calls.push(['mount', el]), hideManager: () => calls.push(['hide']) };
  f.controller.remoteAccess = { load: () => calls.push(['mobile']), hide() {} };
  f.controller.selectTab('remote-ssh');
  assert.equal(f.controller.tab, 'remote-ssh');
  assert.equal(f.document.getElementById('pane-remote-ssh').style.display, 'block');
  assert.equal(f.document.getElementById('pane-remote-access').style.display, 'none');
  assert.equal(calls[0][1], f.document.getElementById('remote-ssh-settings'));
  f.controller.selectTab('remote-access');
  assert.deepEqual(calls.slice(1), [['hide'], ['mobile']]);
  f.controller.hide(); assert.equal(calls.at(-1)[0], 'hide');
  const html = fs.readFileSync(path.join(root, 'web/index.html'), 'utf8');
  assert.match(html, /id="tab-btn-remote-ssh"[^>]*aria-controls="pane-remote-ssh"/);
  assert.match(html, /id="remote-ssh-settings"/);
});
