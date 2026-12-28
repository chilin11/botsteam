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
  removeAttribute(key) { delete this.attrs[key]; }
  focus() { this.focused = true; }
  addEventListener(key, callback) { const previous = this.listeners[key]; this.listeners[key] = previous ? (...args) => { previous(...args); return callback(...args); } : callback; }
  querySelectorAll() { return []; }
}
function fixture(efficiency = false) {
  const elements = new Map(), requests = [], storage = new Map(), timers = new Map(); let timerID = 0;
  const document = { documentElement: new Element(), createElement: tag => new Element(tag), getElementById(id) { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); } };
  let handler = async (url) => ({ ok: true, json: async () => url === '/api/providers' ? [] : { ok: true, models: [] } });
  const context = { window: {addEventListener(){}}, document, URL, localStorage: { getItem: key => storage.get(key), setItem: (key, value) => storage.set(key, value) }, confirm: () => true, getComputedStyle:()=>({}), requestAnimationFrame:()=>0, cancelAnimationFrame(){}, setTimeout: (fn) => { timers.set(++timerID, fn); return timerID; }, clearTimeout: id => timers.delete(id) };
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(root, 'web/theme.js'), 'utf8'), context);
  vm.runInContext(fs.readFileSync(path.join(root, 'web/provider-presets.js'), 'utf8'), context);
  vm.runInContext(fs.readFileSync(path.join(root, 'web/skills.js'), 'utf8'), context);
  vm.runInContext(fs.readFileSync(path.join(root, 'web/provider-wizard.js'), 'utf8'), context);
  if (efficiency) context.AbortController = AbortController;
  if (efficiency) for (const file of ['dom.js','turn-usage.js','cache-warming.js','efficiency.js']) {
    vm.runInContext(fs.readFileSync(path.join(root,'web',file),'utf8'), context);
  }
  vm.runInContext(fs.readFileSync(path.join(root, 'web/settings.js'), 'utf8'), context);
  const controller = new context.window.BotsTeamSettings({ api: (url, options) => { requests.push({ url, options }); return handler(url, options); }, language: () => 'en', onProviders() {}, onLanguage() {}, openKnowledge() {}, openPlugins() {} });
  controller.init();
  const flushTimers = async () => { const due = [...timers.values()]; timers.clear(); for (const fn of due) await fn(); };
  return { controller, document, requests, storage, elements, timers, flushTimers, wizard: context.window.BotsTeamProviderWizard, capabilities:context.window.BotsTeamModelCapabilities, setHandler: value => { handler = value; }, setConfirm:value=>{context.confirm=value;} };
}
const provider = { id: 'gateway', api: 'openai-responses', baseUrl: 'https://gateway.example/v1', apiKey: '••••••••', models: [{ id: 'model-a', name: 'Model A', contextWindow: 200000, reasoning: true, compat: { streamUsage: true } }] };
test('background provider initialization cannot scroll a selected Bot setting out of view', async () => {
  const {controller,document}=fixture();
  let resets=0;
  document.getElementById('pane-providers').parentElement={scrollTo(){resets++;}};
  controller.selectTab('bots');
  const before=resets;
  await controller.load();
  assert.equal(controller.loaded,true);
  assert.equal(resets,before);
  controller.selectTab('providers');
  const active=resets;
  controller.setProviderView('editor');
  assert.equal(resets,active+1);
});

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
  let persisted=provider;
  f.setHandler(async (url, options) => {
    if(url==='/api/providers/test')return response({ok:true, models:[{id:'model-a'},{id:'model-b'}]});
    if(url!=='/api/providers')return response({});
    if(!options)return response([persisted]);
    persisted={...provider,models:options.body.models};return response({ok:true,id:provider.id});
  });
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
  assert.equal(f.controller.unverifiedSave,false);
  assert.deepEqual(Array.from(f.controller.providers[0].models,m=>m.id),['model-a','model-b']);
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
test('an entered key cannot follow endpoint edits to a different origin or path during automatic discovery',async()=>{
  const f=fixture(),s=f.controller,el=id=>f.document.getElementById(id);
  s.applyPreset('openai');const url=el('prov-url-input'),key=el('prov-key-input');
  key.value='private-first';key.listeners.input();
  url.value='https://api.openai.com/v1/';url.listeners.input();assert.equal(key.value,'private-first');
  url.value='https://elsewhere.example/v1';url.listeners.input();url.listeners.change();await f.flushTimers();
  assert.equal(key.value,'');assert.equal(key.type,'password');assert.equal(f.requests.filter(r=>r.url==='/api/providers/test').length,0);
  assert.match(el('provider-next').textContent,/re-enter/i);
  key.value='private-second';key.listeners.input();await f.flushTimers();
  assert.equal(f.requests.filter(r=>r.url==='/api/providers/test').length,1);
  assert.equal(f.requests.find(r=>r.url==='/api/providers/test').options.body.apiKey,'private-second');
  url.value='https://elsewhere.example/other';url.listeners.input();assert.equal(key.value,'');
});

test('save never claims an effective configuration when its acknowledgement or readback is inconsistent',async()=>{
  for(const mode of ['missing','failed','wrong models','wrong endpoint','wrong id','missing id','verified']){
    const f=fixture(),s=f.controller,el=id=>f.document.getElementById(id);
    s.loaded=true;s.providers=[provider];s.edit(provider);s.dirty=true;
    f.setHandler(async(url,opts)=>{
      if(url!=='/api/providers')return response({});
      if(opts)return response({ok:true,id:mode==='missing id'?undefined:mode==='wrong id'?'other':provider.id});
      if(mode==='failed')throw Error('unavailable');
      return response(mode==='missing'?[]:[{...provider,...(mode==='wrong models'?{models:[]}:mode==='wrong endpoint'?{baseUrl:'https://other.example'}:{})}]);
    });
    await s.save();const feedback=el('prov-test-feedback');
    assert.equal(f.requests.filter(r=>r.url==='/api/providers'&&r.options).length,1);
    if(mode==='verified'){assert.match(feedback.textContent,/Saved/);assert.equal(s.dirty,false);}
    else {assert.match(feedback.className,/is-error/,mode);assert.doesNotMatch(el('provider-next').textContent,/Saved\./);assert.doesNotMatch(feedback.textContent,/Changes apply/);}
  }
});

test('a directory refresh alone is not a provider edit and old unselected models do not accumulate',async()=>{
  const f=fixture(),s=f.controller;s.edit(provider);let id='old';
  f.setHandler(async url=>response(url.endsWith('/test')?{models:[{id},{id:'model-a',name:'Not saved',thinkingLevelMap:{high:null}}]}:{}));
  await s.discover();assert.equal(s.dirty,false);id='new';await s.discover();
  assert.deepEqual(Array.from(s.catalog,m=>m.id),['model-a','new']);assert.equal(s.dirty,false);
  assert.equal(s.models[0].name,provider.models[0].name);assert.equal(s.models[0].thinkingLevelMap,undefined);
  const url=f.document.getElementById('prov-url-input');url.value='https://changed.example/v1';url.listeners.input();
  assert.deepEqual(Array.from(s.catalog,m=>m.id),['model-a']);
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

test('without catalog hints a new provider guesses nothing and asks the user to choose', async () => {
  const f = fixture(); f.controller.applyPreset('anthropic');
  f.setHandler(async () => ({ ok: true, json: async () => ({ models: [{ id: 'claude-a' }, { id: 'claude-b' }] }) }));
  await f.controller.discover(); assert.equal(f.controller.catalog.length, 2); assert.equal(f.controller.draft().models.length, 0);
  assert.match(f.document.getElementById('prov-test-feedback').textContent, /Select the models to use/);
});

const hintedCatalog = (url) => url === '/api/models/metadata'
  ? { defaults: {}, hints: {
      'gpt-new': { released: '2026-05-01', toolCall: true, reasoning: true, family: 'gpt', textOutput: true },
      'gpt-old': { released: '2025-01-01', toolCall: true, reasoning: true, family: 'gpt', textOutput: true },
      'gpt-new-preview': { released: '2026-05-01', toolCall: true, reasoning: true, family: 'gpt', textOutput: true },
      'mini-x': { released: '2026-03-01', toolCall: true, reasoning: false, family: 'gpt-mini', textOutput: true },
      'claude-z': { released: '2026-04-01', toolCall: true, reasoning: true, family: 'claude', textOutput: true },
      'retired': { released: '2026-06-01', toolCall: true, family: 'retired', textOutput: true, deprecated: true },
      'no-tools': { released: '2026-06-02', toolCall: false, family: 'plain', textOutput: true },
      'text-embedding-9': { released: '2026-06-03', toolCall: true, family: 'embed', textOutput: true },
      'painter': { released: '2026-06-04', toolCall: true, family: 'img', textOutput: false } } }
  : { models: ['gpt-new', 'gpt-old', 'gpt-new-preview', 'mini-x', 'claude-z', 'retired', 'no-tools', 'text-embedding-9', 'painter', 'unknown-model'].map(id => ({ id })) };

test('a new provider pre-selects the newest tool-calling chat model of up to three families', async () => {
  const f = fixture(); f.controller.applyPreset('openai');
  f.setHandler(async (url) => ({ ok: true, json: async () => hintedCatalog(url) }));
  await f.controller.discover();
  assert.equal(f.controller.draft().models.map(m => m.id).join(), 'gpt-new,claude-z,mini-x');
  assert.equal(f.controller.catalog.length, 10, 'everything else stays available to select by hand');
  assert.match(f.document.getElementById('prov-test-feedback').textContent, /List available · 10 models found; 3 recommended/);
  assert.match(f.document.getElementById('provider-next').textContent,/10 listed models · 3 selected.*does not test inference/);
});

test('provider list checks flag missing IDs, show reference prices without persisting them and reset on endpoint change', async () => {
  const f=fixture(), s=f.controller, get=id=>f.document.getElementById(id);
  s.edit(provider);
  f.setHandler(async url=>response(url.endsWith('/metadata')?{hints:{'model-b':{toolCall:true,price:{input:0,output:2.5}}}}:{models:[{id:'model-b'}]}));
  await s.discover();
  assert.match(get('provider-next').textContent,/1 selected models are not listed/);
  assert.match(get('prov-models-chips').textContent,/model-a.*Not returned in this list.*model-b.*Tools.*\$0 in.*\$2.5 out/);
  s.selectModel('model-b',true);
  assert.doesNotMatch(JSON.stringify(s.draft()),/price|toolCall/);
  get('prov-url-input').value='https://other.example/v1';get('prov-url-input').listeners.input();
  assert.doesNotMatch(get('prov-models-chips').textContent,/Not returned|\$2.5/);
  assert.match(get('provider-next').textContent,/not checked/);
});

test('efficiency uses settled conversation totals on demand; stale data and unknown usage cannot become zero', async () => {
  const f=fixture(true), s=f.controller, get=id=>f.document.getElementById(id);
  let scope='chat-a', finish;
  Object.assign(s.options,{employees:()=>[],roleDirty:()=>false,scheduler:()=>({limit:4,active:2,queued:1,interactive_reserve:1}),usageRoot:()=>scope,usageScope:()=>scope});
  const usage={complete:false,rounds:3,counted_rounds:2,tokens:{input:10,cache_read:70,cache_write:20,output:40,total:140}};
  f.setHandler(async url=>url.endsWith('cache-warming')?response({cache_warming:'off',revision:'one'}):url.includes('chat-a')?new Promise(r=>{finish=r;}):response(usage));
  s.selectTab('bots');assert.equal(f.requests.length,0);
  s.selectTab('efficiency');assert.equal(f.requests.length,2);
  assert.match(get('efficiency-slots').textContent,/2 \/ 4.*1 queued/);
  scope='chat-b';s.efficiency.checkScope();await new Promise(setImmediate);
  const old=f.requests.find(r=>r.url==='/api/tasks/chat-a/conversation-usage?summary=1');
  assert.equal(old.options.signal.aborted,true);
  finish(response({...usage,tokens:{...usage.tokens,output:900,total:1000}}));await new Promise(setImmediate);
  assert.match(get('efficiency-usage').textContent,/2 of 3 turns counted.*140 Tokens.*70%.*Partial/);
  f.setHandler(async()=>response({tokens:null}));await s.efficiency.usage();
  assert.match(get('efficiency-usage').textContent,/No settled/);
  s.selectTab('bots');assert.equal(get('efficiency-usage').textContent,'');
});

test('batch auto-compaction keeps drafts, excludes identical roles, and verifies both receipt and roster', async () => {
  const f=fixture(true), s=f.controller, get=id=>f.document.getElementById(id);
  let dirty=true, reloads=0, revision='a', current=90;
  Object.assign(s.options,{employees:()=>[75,current].map((compact_threshold,i)=>({id:`role${i}`,updated_at:revision,auto_compact:true,compact_threshold})),employeeName:e=>e.id,
    roleDirty:()=>dirty,usageScope:()=>'',usageRoot:()=>'',scheduler:()=>null,reloadEmployees:async()=>{reloads++;return true;}});
  f.setHandler(async()=>response({cache_warming:'off',revision:'one'}));
  s.selectTab('efficiency');assert(get('team-select').disabled);assert.match(get('team-feedback').textContent,/Save your draft/);
  dirty=false;s.efficiency.resetTeam();
  const select=()=>get('team-select').listeners.click();select();
  assert.equal(s.efficiency.selected.size,1);
  f.setHandler(async()=>({ok:false,status:409,json:async()=>({})}));await s.efficiency.save();
  assert.match(get('team-feedback').textContent,/Nothing saved/);assert(get('team-apply').disabled);
  await s.efficiency.reload();select();
  f.setHandler(async(_,init)=>response({...init.body,updated_at:'b'}));await s.efficiency.save();
  assert.match(get('team-feedback').textContent,/unconfirmed/);
  await s.efficiency.reload();select();
  f.setHandler(async(_,init)=>{revision='b';current=75;return response({...init.body,updated_at:'b'});});await s.efficiency.save();
  assert.deepEqual(JSON.parse(JSON.stringify(f.requests.at(-1).options.body)),{members:[{id:'role1',updated_at:'a'}],target:75});
  assert.match(get('team-feedback').textContent,/Verified 1/);assert.equal(reloads,4);
});

test('inference checks require explicit confirmation, send one selected model and never display upstream bodies',async()=>{
  const f=fixture(true),s=f.controller,el=id=>f.document.getElementById(id),result=el('prov-inference-result');
  s.providers=[provider];s.edit(provider);let answer=false,count=0;
  f.setConfirm(text=>{count++;assert.match(text,/charges.*Reply with OK\./);assert.match(text,/gateway.example.*Responses\nmodel-a/);assert.doesNotMatch(text,/private-key/);return answer;});
  const calls=()=>f.requests.filter(r=>r.url==='/api/providers/test-inference');
  el('prov-key-input').value='private-key';await s.checkInference('other');await s.checkInference('model-a');assert.equal(count,1);assert.equal(calls().length,0);
  answer=true;let finish;
  f.setHandler(()=>new Promise(r=>finish=r));
  const check=s.checkInference('model-a');await s.checkInference('model-a');assert.equal(calls().length,1);assert.equal(count,2);
  const body=calls()[0].options.body;assert.equal(body.model,'model-a');assert.equal(body.confirmed,true);assert.ok(!body.models&&!body.prompt);
  finish(response({ok:true,code:'confirmed',output:'PRIVATE'}));await check;
  assert.match(result.textContent,/model-a.*Received OK/);assert.doesNotMatch(result.textContent,/PRIVATE/);assert.equal(s.dirty,false);
  f.setHandler(async()=>response({ok:false,code:'http',httpStatus:429,error:'PRIVATE'}));await s.checkInference('model-a');
  assert.match(result.textContent,/429.*quota/);assert.doesNotMatch(result.textContent,/PRIVATE|Received OK/);
  f.setHandler(()=>new Promise(r=>finish=r));const stale=s.checkInference('model-a');el('prov-url-input').value='https://changed.example/v1';el('prov-url-input').listeners.input();
  assert.equal(calls().at(-1).options.signal.aborted,true);finish(response({ok:true,code:'confirmed'}));await stale;assert.equal(result.hidden,true);assert.equal(result.textContent,'');assert.equal(calls().length,3);
});

test('selected-only review combines multiple search terms, scopes bulk changes and keeps advanced fields folded',async()=>{
  const f=fixture(),s=f.controller,el=id=>f.document.getElementById(id);
  s.edit({...provider,models:[{id:'alpha',name:'Blue Code'},{id:'beta',name:'Blue Chat'}]});
  s.catalog.push({id:'alpha2',name:'Blue Code'});el('prov-model-selection-count').listeners.click();
  el('prov-model-search').listeners.input({target:{value:'code  ALPHA'}});
  assert.equal(el('prov-models-chips').children.length,1);assert.match(el('prov-models-chips').textContent,/Default 128,000 ctx/);
  assert.equal(el('model-editor').hidden,true);s.selectModels('none');assert.deepEqual(Array.from(s.models,m=>m.id),['beta']);
  el('prov-model-selection-count').listeners.click();assert.equal(el('prov-models-chips').children.length,2);
  assert.equal(f.requests.filter(r=>r.url.includes('inference')).length,0);
});

test('a second empty discovery cannot preselect absent models from an earlier endpoint',async()=>{
  const f=fixture(),s=f.controller;s.applyPreset('openai');f.setHandler(async url=>response(hintedCatalog(url)));await s.discover();s.selectModels('none');
  f.setHandler(async url=>response(url.endsWith('metadata')?hintedCatalog(url):{models:[]}));await s.discover();
  assert.equal(s.models.length,0);assert.match(f.document.getElementById('provider-next').textContent,/Empty list/);
});

test('an existing provider never gets new models selected automatically', async () => {
  const f = fixture(); f.controller.providers = [provider]; f.controller.edit(provider);
  f.setHandler(async (url) => ({ ok: true, json: async () => hintedCatalog(url) }));
  await f.controller.discover();
  assert.equal(f.controller.draft().models.map(m => m.id).join(), 'model-a');
  assert.match(f.document.getElementById('prov-test-feedback').textContent, /selection is unchanged/);
});

test('a pasted full endpoint URL is trimmed, its protocol detected and a known service recognised', () => {
  const f = fixture();
  const P = [{ id: 'openai', api: 'openai-responses', baseUrl: 'https://api.openai.com/v1' }, { id: 'deepseek', api: 'openai-completions', baseUrl: 'https://api.deepseek.com/v1' }];
  assert.equal(JSON.stringify(f.wizard.detectEndpoint('https://gw.example.com/v1/chat/completions', P)), JSON.stringify({ baseUrl: 'https://gw.example.com/v1', api: 'openai-completions', preset: null, trimmed: true }));
  assert.equal(f.wizard.detectEndpoint('https://gw.example.com/anthropic/v1/messages/', P).api, 'anthropic-messages');
  assert.equal(f.wizard.detectEndpoint('https://gw.example.com/v1/responses', P).api, 'openai-responses');
  const known = f.wizard.detectEndpoint('https://api.deepseek.com/v1/models', P);
  assert.equal(known.preset.id, 'deepseek'); assert.equal(known.api, 'openai-completions'); assert.equal(known.baseUrl, 'https://api.deepseek.com/v1');
  assert.equal(f.wizard.detectEndpoint('https://generativelanguage.googleapis.com/v1beta', []).api, 'google-generative-ai');
  assert.equal(f.wizard.detectEndpoint('https://user:pw@gw.example.com/v1', P), null, 'credentials in URLs are never accepted');
  assert.equal(f.wizard.detectEndpoint('https://gw.example.com/v1?key=x', P), null);
  assert.equal(f.wizard.hostName('https://api.my-gateway.io/v1'), 'my-gateway');
  assert.equal(f.wizard.hostName('http://localhost:8000/v1'), 'local-8000');
  // Bare hosts get a scheme (http only for loopback); Gemini operation URLs keep only the API root.
  const bare = f.wizard.detectEndpoint('api.deepseek.com/v1', P);
  assert.equal(bare.baseUrl, 'https://api.deepseek.com/v1'); assert.equal(bare.schemed, true); assert.equal(bare.preset.id, 'deepseek');
  assert.equal(f.wizard.detectEndpoint('localhost:11434/v1/chat/completions', []).baseUrl, 'http://localhost:11434/v1');
  assert.equal(f.wizard.detectEndpoint('openai', P), null, 'a word is not a host');
  assert.equal(f.wizard.detectEndpoint('https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-pro:streamGenerateContent', []).baseUrl, 'https://generativelanguage.googleapis.com/v1beta');
});

test('pasting into a custom endpoint fills protocol and a unique provider ID; a typed ID is kept', () => {
  const f = fixture(); f.controller.providers = [{ ...provider, id: 'deepseek' }];
  f.controller.openChooser(); f.controller.chooseService(null);
  const url = f.document.getElementById('prov-url-input'); url.value = 'https://api.deepseek.com/v1/chat/completions';
  f.controller.applyEndpoint();
  assert.equal(url.value, 'https://api.deepseek.com/v1');
  assert.equal(f.document.getElementById('prov-api-select').value, 'openai-completions');
  assert.equal(f.document.getElementById('prov-id-input').value, 'deepseek-2', 'never collides with a saved provider');
  f.document.getElementById('prov-id-input').value = 'mine'; f.document.getElementById('prov-id-input').listeners.input();
  url.value = 'https://other.example.com/v1/messages'; f.controller.applyEndpoint();
  assert.equal(f.document.getElementById('prov-id-input').value, 'mine');
  assert.equal(f.document.getElementById('prov-api-select').value, 'anthropic-messages');
});

test('models load by themselves once the key is entered, without locking the form or repeating', async () => {
  const f = fixture(); f.controller.openChooser();
  f.controller.chooseService({ id: 'openai', name: 'OpenAI', group: 'global', api: 'openai-responses', baseUrl: 'https://api.openai.com/v1' });
  f.setHandler(async (url) => ({ ok: true, json: async () => hintedCatalog(url) }));
  await f.flushTimers(); assert.equal(f.requests.filter(r => r.url === '/api/providers/test').length, 0, 'no request before a key exists');
  const key = f.document.getElementById('prov-key-input'); key.value = 'sk-live'; key.listeners.input();
  assert.equal(f.timers.size, 1, 'debounced');
  await f.flushTimers();
  assert.equal(f.requests.filter(r => r.url === '/api/providers/test').length, 1);
  assert.equal(f.controller.busy, false, 'the form stays editable');
  assert.equal(f.controller.draft().models.length, 3);
  key.listeners.input(); await f.flushTimers();
  assert.equal(f.requests.filter(r => r.url === '/api/providers/test').length, 1, 'unchanged input is not fetched again');
});

test('a late automatic result for input that has since changed is dropped', async () => {
  const f = fixture(); f.controller.openChooser();
  f.controller.chooseService({ id: 'openai', name: 'OpenAI', group: 'global', api: 'openai-responses', baseUrl: 'https://api.openai.com/v1' });
  let release; const gate = new Promise(resolve => { release = resolve; });
  f.setHandler(async (url) => { if (url === '/api/providers/test') await gate; return { ok: true, json: async () => hintedCatalog(url) }; });
  const key = f.document.getElementById('prov-key-input'); key.value = 'sk-old';
  const pending = f.controller.autoDiscover();
  key.value = 'sk-new'; release(); await pending;
  assert.equal(f.controller.catalog.length, 0); assert.equal(f.controller.draft().models.length, 0);
});

test('automatic fetch errors are explained in plain words', async () => {
  const f = fixture(); f.controller.openChooser();
  f.controller.chooseService({ id: 'openai', name: 'OpenAI', group: 'global', api: 'openai-responses', baseUrl: 'https://api.openai.com/v1' });
  f.setHandler(async () => ({ ok: false, json: async () => ({ error: 'Model discovery failed: model list endpoint /models returned HTTP 401; check the API key' }) }));
  f.document.getElementById('prov-key-input').value = 'sk-bad'; await f.controller.autoDiscover();
  const box = f.document.getElementById('prov-test-feedback');
  assert.match(box.textContent, /API key is invalid or lacks access/); assert.match(box.className, /is-error/);
});

test('the chooser lists services by group, searches aliases, and a local service connects keyless', async () => {
  const f = fixture(); f.controller.openChooser();
  assert.equal(f.document.getElementById('provider-chooser').hidden, false);
  const names = () => f.document.getElementById('provider-chooser-groups').textContent;
  assert.match(names(), /OpenAI/); assert.match(names(), /Custom endpoint/);
  const search = f.document.getElementById('prov-chooser-search'); search.value = 'doubao'; search.listeners.input();
  assert.match(names(), /Volcengine/); assert.doesNotMatch(names(), /api\.openai\.com/);
  f.setHandler(async (url) => ({ ok: true, json: async () => url === '/api/models/metadata' ? {} : { models: [{ id: 'llama' }] } }));
  f.controller.chooseService({ id: 'ollama', name: 'Ollama', group: 'local', api: 'openai-completions', baseUrl: 'http://localhost:11434/v1' });
  await Promise.resolve(); await new Promise(resolve => setImmediate(resolve));
  assert.equal(f.document.getElementById('provider-chooser').hidden, true);
  assert.equal(f.requests.filter(r => r.url === '/api/providers/test').length, 1, 'local services need no key');
});

test('duplicating a provider copies endpoint and models but never the key', () => {
  const f = fixture(); f.controller.providers = [provider]; f.controller.edit(provider);
  assert.equal(f.document.getElementById('btn-prov-duplicate').hidden, false);
  f.controller.duplicateProvider();
  const draft = f.controller.draft();
  assert.equal(draft.id, 'gateway-copy'); assert.equal(draft.baseUrl, provider.baseUrl); assert.equal(draft.api, provider.api);
  assert.equal(draft.models.map(m => m.id).join(), 'model-a'); assert.equal(draft.apiKey, '');
  assert.equal(f.controller.selected, null, 'saved as a new provider');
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
const skillMetadata = { id: 's1', project_id: 'proj-sample', employee_id: 'bot_operator', name: 'gui-automation', revision: 2, description: 'Desk observation and clicks', body: '' };
const response = (data, status = 200) => ({ ok: status >= 200 && status < 300, status, json: async () => data });
const nonJSON = status => ({ ok: status >= 200 && status < 300, status, json: async () => { throw new SyntaxError('Unexpected token < in secret proxy HTML'); } });
function deferred() { let resolve; const promise = new Promise(done => { resolve = done; }); return { promise, resolve }; }
function skillFixture() {
  const f = fixture();
  f.project = 'proj-sample';
  f.employees = [{ id: 'bot_operator', name: '桌面操作员' }, { id: 'bot_leader', name: 'Leader' }];
  f.controller.options.project = () => f.project ? { id: f.project } : null;
  f.controller.options.employees = () => f.employees;
  f.list = f.document.getElementById('settings-skills-list');
  f.form = f.document.getElementById('skill-editor-form');
  f.drawer = f.document.getElementById('skill-editor-drawer');
  f.feedback = f.document.getElementById('skill-save-feedback');
  f.button = new Element('button');
  f.form.querySelector = selector => selector === 'button[type="submit"]' ? f.button : null;
  f.field = key => f.document.getElementById({ name: 'skill-name-input', description: 'skill-desc-input', body: 'skill-body-input', employee_id: 'skill-employee-select' }[key]);
  f.fill = () => {
    f.field('name').value = ' gui-automation ';
    f.field('description').value = ' Desk observation and clicks ';
    f.field('body').value = ' \nStep 1: observe\n  Step 2: <act>\n ';
    f.field('employee_id').value = 'bot_leader';
    f.drawer.open = true;
  };
  f.submit = () => f.form.listeners.submit({ preventDefault() {} });
  f.setHandler(async () => response([skillMetadata]));
  return f;
}
const skillPreview = card => card.children.find(child => child.tagName === 'pre');
const skillToggle = card => card.children.find(child => child.tagName === 'button');
const createdSkill = () => response({ ...skillMetadata, employee_id: 'bot_leader', body: 'Step 1: observe\n  Step 2: <act>', active: true }, 201);

test('skills cards use metadata, lazy private instructions and static built-in instructions', async () => {
  const f = skillFixture(), body = 'Step 1: observe\nStep 2: <script>act</script>';
  f.setHandler(async url => response(url.startsWith('/api/skills?') ? [skillMetadata,
    { id: 'builtin_computer_use', name: 'computer-use', revision: 1, builtin: true, description: 'Computer Use desktop GUI automation', body: '# Computer Use' }
  ] : { ...skillMetadata, body }));
  await f.controller.loadSkills();
  assert.equal(f.requests.length, 1, 'metadata load must not eagerly fetch bodies');
  assert.equal(f.list.children.length, 2);
  const [card, builtin] = f.list.children;
  assert.match(card.textContent, /gui-automation/);
  assert.match(card.textContent, /桌面操作员/);
  assert.match(card.textContent, /Desk observation and clicks/);
  assert.equal(skillPreview(card).textContent, '');
  assert.equal(skillPreview(card).hidden, true);
  await skillToggle(card).listeners.click();
  assert.equal(f.requests[1].url, '/api/skills/s1?project_id=proj-sample&employee_id=bot_operator');
  assert.equal(skillPreview(card).textContent, body);
  assert.equal(skillPreview(card).children.length, 0, 'instructions are text, never HTML');
  assert.equal(skillPreview(card).hidden, false);
  await skillToggle(card).listeners.click();
  assert.equal(skillPreview(card).hidden, true);
  await skillToggle(card).listeners.click();
  assert.equal(skillPreview(card).hidden, false);
  assert.equal(f.requests.length, 2, 'successful private details are cached per card');
  assert.match(builtin.textContent, /computer-use/);
  assert.match(builtin.textContent, /Built-in/);
  assert.doesNotMatch(builtin.textContent, /r1 ·/);
  await skillToggle(builtin).listeners.click();
  assert.equal(skillPreview(builtin).hidden, false);
  assert.equal(skillPreview(builtin).textContent, '# Computer Use');
  assert.equal(f.requests.length, 2, 'built-in preview needs no extra request');
  assert.equal(f.field('employee_id').children.length, 3, 'All Bots plus each Bot');
  assert.equal(f.field('employee_id').children[0].value, '*');
});

test('same-project skills refresh renders only the newest response without duplicate cards', async () => {
  const f = skillFixture(), old = deferred(), latest = deferred();
  f.setHandler(() => f.requests.length === 1 ? old.promise : latest.promise);
  const first = f.controller.loadSkills(), second = f.controller.loadSkills();
  latest.resolve(response([{ ...skillMetadata, name: 'latest-skill' }])); await second;
  old.resolve(response([{ ...skillMetadata, name: 'stale-skill' }])); await first;
  assert.equal(f.list.children.length, 1);
  assert.match(f.list.textContent, /latest-skill/);
  assert.doesNotMatch(f.list.textContent, /stale-skill/);
});

test('A-B-A project loads reject both earlier projects and the earlier A generation', async () => {
  const f = skillFixture(), pending = [deferred(), deferred(), deferred()];
  f.setHandler(() => pending[f.requests.length - 1].promise);
  const firstA = f.controller.loadSkills();
  f.project = 'project-b'; const b = f.controller.loadSkills();
  f.project = 'proj-sample'; const lastA = f.controller.loadSkills();
  pending[2].resolve(response([{ ...skillMetadata, name: 'current-a' }])); await lastA;
  pending[1].resolve(response([{ ...skillMetadata, name: 'stale-b' }])); await b;
  pending[0].resolve(response([{ ...skillMetadata, name: 'stale-a' }])); await firstA;
  assert.equal(f.list.children.length, 1);
  assert.match(f.list.textContent, /current-a/);
  assert.doesNotMatch(f.list.textContent, /stale-/);
});

test('late skills list errors cannot overwrite a newer successful refresh', async () => {
  const f = skillFixture(), old = deferred();
  f.setHandler(() => f.requests.length === 1 ? old.promise : Promise.resolve(response([skillMetadata])));
  const first = f.controller.loadSkills(); await f.controller.loadSkills();
  old.resolve(nonJSON(502)); await first;
  assert.equal(f.list.children.length, 1);
  assert.doesNotMatch(f.list.textContent, /502|secret proxy/);
});

test('skills refresh preserves the selected Bot, and a removed owner never silently becomes the first Bot', async () => {
  const f = skillFixture(); await f.controller.loadSkills();
  f.field('employee_id').value = 'bot_leader';
  await f.controller.loadSkills(); await f.controller.loadSkills();
  assert.equal(f.field('employee_id').value, 'bot_leader');
  assert.equal(f.field('employee_id').children.length, 3);
  f.employees = [f.employees[0]];
  await f.controller.loadSkills(); await f.controller.loadSkills();
  assert.equal(f.field('employee_id').value, '');
});

test('private skill detail requests encode IDs and ignore duplicate clicks while loading', async () => {
  const f = skillFixture(), pending = deferred(), metadata = { ...skillMetadata, id: 'skill /?#', employee_id: 'bot &/?' };
  f.project = 'project &/?';
  f.setHandler(url => url.startsWith('/api/skills?') ? Promise.resolve(response([metadata])) : pending.promise);
  await f.controller.loadSkills();
  const toggle = skillToggle(f.list.children[0]), first = toggle.listeners.click();
  await toggle.listeners.click();
  assert.equal(toggle.disabled, true);
  assert.equal(f.requests.length, 2);
  assert.equal(f.requests[1].url, `/api/skills/${encodeURIComponent(metadata.id)}?project_id=${encodeURIComponent(f.project)}&employee_id=${encodeURIComponent(metadata.employee_id)}`);
  pending.resolve(response({ ...metadata, body: '' })); await first;
  assert.equal(toggle.disabled, false);
  assert.equal(skillPreview(f.list.children[0]).hidden, false, 'an empty valid body is still viewable');
  await toggle.listeners.click();
  assert.equal(f.requests.length, 2, 'an empty body is cached too');
});

for (const [label, failure] of [
  ['HTTP JSON', response({ error: 'Wrong owner' }, 404)], ['HTTP non-JSON', nonJSON(503)], ['successful non-JSON', nonJSON(200)],
  ['error object', response({ error: 'Not a skill' })], ['wrong skill ID', response({ ...skillMetadata, id: 'other', body: 'wrong' })],
  ['non-string body', response({ ...skillMetadata, body: 12 })], ['null', response(null)], ['array', response([])], ['string', response('not a skill')]
]) test(`private skill preview rejects ${label} and permits retry`, async () => {
  const f = skillFixture(); let attempts = 0;
  f.setHandler(async url => url.startsWith('/api/skills?') ? response([skillMetadata]) : ++attempts === 1 ? failure : response({ ...skillMetadata, body: 'retry instructions' }));
  await f.controller.loadSkills();
  const card = f.list.children[0], toggle = skillToggle(card), preview = skillPreview(card);
  await toggle.listeners.click();
  assert.equal(toggle.disabled, false);
  assert.equal(preview.hidden, false);
  assert.match(preview.textContent, /HTTP|Invalid skill detail/);
  assert.doesNotMatch(preview.textContent, /secret proxy/);
  assert.match(toggle.textContent, /Retry/);
  await toggle.listeners.click();
  assert.equal(preview.hidden, false);
  assert.equal(preview.textContent, 'retry instructions');
  assert.equal(attempts, 2);
});

for (const change of ['refresh', 'project', 'A-B-A']) test(`late private details do not render after ${change}`, async () => {
  const f = skillFixture(), pending = deferred();
  f.setHandler(url => url.startsWith('/api/skills?') ? Promise.resolve(response([skillMetadata])) : pending.promise);
  await f.controller.loadSkills();
  const oldPreview = skillPreview(f.list.children[0]), load = skillToggle(f.list.children[0]).listeners.click();
  if (change !== 'refresh') f.project = 'project-b';
  await f.controller.loadSkills();
  if (change === 'A-B-A') { f.project = 'proj-sample'; await f.controller.loadSkills(); }
  pending.resolve(response({ ...skillMetadata, body: 'STALE SECRET' })); await load;
  assert.equal(oldPreview.textContent, '');
  assert.equal(oldPreview.hidden, true);
  assert.doesNotMatch(f.list.textContent, /STALE SECRET/);
});

test('late private detail errors do not appear in a newer list generation', async () => {
  const f = skillFixture(), pending = deferred();
  f.setHandler(url => url.startsWith('/api/skills?') ? Promise.resolve(response([skillMetadata])) : pending.promise);
  await f.controller.loadSkills();
  const oldPreview = skillPreview(f.list.children[0]), load = skillToggle(f.list.children[0]).listeners.click();
  await f.controller.loadSkills(); pending.resolve(nonJSON(502)); await load;
  assert.equal(oldPreview.textContent, '');
  assert.doesNotMatch(f.list.textContent, /502/);
});

test('skill create has one submit handler, one in-flight request, a narrow payload and immediate close', async () => {
  const f = skillFixture(), pending = deferred(); f.fill();
  f.setHandler((url, options) => options?.method === 'POST' ? pending.promise : Promise.resolve(response([skillMetadata])));
  const first = f.submit(); await f.submit();
  assert.equal(f.button.disabled, true);
  assert.equal(f.requests.length, 1);
  assert.equal(f.requests[0].url, '/api/skills');
  assert.deepEqual(JSON.parse(JSON.stringify(f.requests[0].options.body)), { project_id: 'proj-sample', employee_id: 'bot_leader', name: 'gui-automation', description: 'Desk observation and clicks', body: 'Step 1: observe\n  Step 2: <act>' });
  pending.resolve(createdSkill()); await first;
  assert.equal(f.button.disabled, false);
  assert.equal(f.drawer.open, false);
  for (const key of ['name', 'description', 'body']) assert.equal(f.field(key).value, '');
  assert.match(f.feedback.textContent, /Skill saved/);
  assert.equal(f.requests.filter(request => request.options?.method === 'POST').length, 1);
  assert.equal(f.field('employee_id').value, 'bot_leader');
  f.drawer.open = true;
  await new Promise(done => setImmediate(done));
  assert.equal(f.drawer.open, true, 'no delayed close may stomp a reopened drawer');
  const app = fs.readFileSync(path.join(root, 'web/app.js'), 'utf8');
  assert.doesNotMatch(app, /getElementById\("skill-editor-form"\).*addEventListener\("submit"/);
  assert.match(app, /getElementById\("btn-cancel-skill"\)/, 'keep the existing cancel behavior');
});

for (const [label, failure, status] of [['non-JSON failure', nonJSON(502), 502], ['name conflict', response({ error: 'Skill already exists' }, 409), 409]]) test(`skill create ${label} retains the draft and displays HTTP status`, async () => {
  const f = skillFixture(); f.fill(); const before = JSON.stringify(f.controller.skillDraft());
  f.setHandler(async () => failure); await f.submit();
  assert.equal(JSON.stringify(f.controller.skillDraft()), before);
  assert.equal(f.drawer.open, true);
  assert.equal(f.button.disabled, false);
  assert.match(f.feedback.textContent, new RegExp(`HTTP ${status}`));
  assert.doesNotMatch(f.feedback.textContent, /secret proxy|Skill saved/);
  f.setHandler(async (url, options) => options?.method === 'POST' ? createdSkill() : response([]));
  await f.submit(); assert.equal(f.drawer.open, false, 'a failed save remains retryable');
});

for (const key of ['name', 'description', 'body', 'employee_id']) test(`late skill save success preserves a changed ${key}`, async () => {
  const f = skillFixture(), pending = deferred(); f.fill(); f.setHandler(() => pending.promise);
  const save = f.submit(), feedback = f.feedback.textContent;
  f.field(key).value = 'new draft value';
  const draft = JSON.stringify(f.controller.skillDraft());
  pending.resolve(createdSkill()); await save;
  assert.equal(JSON.stringify(f.controller.skillDraft()), draft);
  assert.equal(f.drawer.open, true);
  assert.equal(f.feedback.textContent, feedback);
  assert.equal(f.button.disabled, false);
  assert.equal(f.requests.length, 1, 'stale completion does not refresh or mutate the editor');
});

test('draft edit epochs invalidate a save even if the user restores the original text', async () => {
  const f = skillFixture(), pending = deferred(); f.fill(); f.setHandler(() => pending.promise);
  const before = JSON.stringify(f.controller.skillDraft()), save = f.submit();
  f.form.listeners.input(); f.form.listeners.change();
  pending.resolve(createdSkill()); await save;
  assert.equal(JSON.stringify(f.controller.skillDraft()), before);
  assert.equal(f.drawer.open, true);
  assert.doesNotMatch(f.feedback.textContent, /Skill saved/);
});

for (const change of ['project', 'A-B-A']) test(`late skill save completion is invalid after ${change}`, async () => {
  const f = skillFixture(), pending = deferred(); f.fill();
  f.setHandler((url, options) => options?.method === 'POST' ? pending.promise : Promise.resolve(response([])));
  const before = JSON.stringify(f.controller.skillDraft()), save = f.submit(), feedback = f.feedback.textContent;
  f.project = 'project-b'; await f.controller.loadSkills();
  if (change === 'A-B-A') { f.project = 'proj-sample'; await f.controller.loadSkills(); }
  pending.resolve(createdSkill()); await save;
  assert.equal(JSON.stringify(f.controller.skillDraft()), before);
  assert.equal(f.drawer.open, true);
  assert.equal(f.feedback.textContent, feedback);
  assert.equal(f.button.disabled, false);
});

test('late save errors leave edited draft feedback alone and missing querySelector is supported', async () => {
  const f = skillFixture(), pending = deferred(); f.fill(); delete f.form.querySelector;
  f.setHandler(() => pending.promise); const save = f.submit();
  f.field('body').value = 'new instructions'; f.feedback.textContent = 'New feedback';
  pending.resolve(nonJSON(503)); await save;
  assert.equal(f.field('body').value, 'new instructions');
  assert.equal(f.feedback.textContent, 'New feedback');
  assert.equal(f.controller.skillSaving, false);
});

test('ordinary same-project list refresh does not invalidate an unchanged pending skill draft', async () => {
  const f = skillFixture(), pending = deferred(); f.fill();
  f.setHandler((url, options) => options?.method === 'POST' ? pending.promise : Promise.resolve(response([skillMetadata])));
  const save = f.submit(); await f.controller.loadSkills();
  pending.resolve(createdSkill()); await save;
  assert.equal(f.drawer.open, false);
  assert.equal(f.field('name').value, '');
  assert.match(f.feedback.textContent, /Skill saved/);
});

test('late skill save success never overwrites newer feedback even with an unchanged draft', async () => {
  const f = skillFixture(), pending = deferred(); f.fill(); f.setHandler(() => pending.promise);
  const before = JSON.stringify(f.controller.skillDraft()), save = f.submit();
  f.feedback.textContent = 'New editor feedback'; pending.resolve(createdSkill()); await save;
  assert.equal(f.feedback.textContent, 'New editor feedback');
  assert.equal(JSON.stringify(f.controller.skillDraft()), before);
  assert.equal(f.drawer.open, true);
  assert.equal(f.button.disabled, false);
});

test('Delete is offered only for saved providers and the save bar marks unsaved drafts', () => {
  const f = fixture(), bar = new Element();
  f.document.querySelector = selector => selector === '#pane-providers .provider-save-bar' ? bar : null;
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
  f.controller.remoteAccess = { load: () => calls.push(['mobile']), hide() {}, leave() {} };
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

test('new skills default to all Bots; global scope and all Bots send empty owners', async () => {
  const f = skillFixture(); await f.controller.loadSkills();
  assert.equal(f.field('employee_id').value, '*', 'first load defaults to All Bots');
  f.fill(); f.field('employee_id').value = '*'; f.document.getElementById('skill-project-scope').value = 'global';
  f.setHandler(async (url, options) => options?.method === 'POST' ? createdSkill() : response([]));
  await f.submit();
  const sent = f.requests.find(r => r.options?.method === 'POST').options.body;
  assert.deepEqual(JSON.parse(JSON.stringify(sent)), { project_id: '', employee_id: '', name: 'gui-automation', description: 'Desk observation and clicks', body: 'Step 1: observe\n  Step 2: <act>' });
});

test('edit loads the current revision, saves with PUT + expected_revision, and enable/disable/delete use CAS', async () => {
  const f = skillFixture(), detail = { ...skillMetadata, project_id: '', employee_id: '', active: true, body: 'Old steps' };
  f.setHandler(async (url, options) => url.startsWith('/api/skills?') ? response([{ ...skillMetadata, project_id: '', employee_id: '', active: true }]) : !options ? response(detail) : response({ ...detail, name: 'gui-automation', body: 'New steps', revision: 3 }));
  await f.controller.loadSkills();
  const card = f.list.children[0], actions = card.children.find(child => child.className === 'skill-card-actions');
  assert.match(card.textContent, /All projects · All Bots · r2/);
  const [edit, active] = actions.children;
  await edit.listeners.click();
  assert.equal(f.field('body').value, 'Old steps');
  assert.equal(f.document.getElementById('skill-project-scope').value, 'global');
  assert.equal(f.field('employee_id').value, '*');
  assert.match(f.document.getElementById('skill-editor-title').textContent, /Edit skill/);
  f.field('body').value = 'New steps';
  await f.submit();
  const put = f.requests.find(r => r.options?.method === 'PUT');
  assert.equal(put.url, '/api/skills/s1');
  assert.equal(put.options.body.expected_revision, 2);
  assert.equal(put.options.body.active, true);
  assert.equal(put.options.body.project_id, '');
  assert.equal(f.controller.skillEditing, null, 'a saved edit returns the editor to new-skill mode');
  assert.equal(f.requests.filter(r => r.options?.method === 'PUT').length, 1);
  await active.listeners.click();
  assert.equal(f.requests.filter(r => r.options?.method === 'PUT').length, 1, 'a card from an older list generation cannot act');
  await new Promise(done => setImmediate(done));
  const fresh = f.list.children[0].children.find(child => child.className === 'skill-card-actions').children;
  await fresh[1].listeners.click();
  const toggle = f.requests.filter(r => r.options?.method === 'PUT').at(-1).options.body;
  assert.equal(toggle.active, false); assert.equal(toggle.expected_revision, 2); assert.equal(toggle.body, 'Old steps');
  await new Promise(done => setImmediate(done));
  await f.list.children[0].children.find(child => child.className === 'skill-card-actions').children[3].listeners.click();
  assert.ok(f.requests.some(r => r.options?.method === 'DELETE' && r.url === '/api/skills/s1?expected_revision=2'));
});

test('SKILL.md import parses frontmatter leniently and export round-trips', () => {
  const vmContext = { window: {}, document: {} }; vm.createContext(vmContext);
  vm.runInContext(fs.readFileSync(path.join(root, 'web/skills.js'), 'utf8'), vmContext);
  const { parseSkillMarkdown, formatSkillMarkdown } = vmContext.window.BotsTeamSkills;
  const parsed = parseSkillMarkdown('\uFEFF---\r\nname: pdf-tools\r\ndescription: >\r\n  Extract text: tables\r\n  and forms.\r\nlicense: MIT\r\n---\r\n\r\n# PDF\r\nSteps\r\n');
  assert.deepEqual({ ...parsed }, { name: 'pdf-tools', description: 'Extract text: tables and forms.', body: '# PDF\nSteps' });
  assert.equal(parseSkillMarkdown("---\nname: 'a-b'\ndescription: \"Use \\\"quoted\\\" when: x\"\n---\nBody").description, 'Use "quoted" when: x');
  assert.deepEqual({ ...parseSkillMarkdown('just a body') }, { name: '', description: '', body: 'just a body' });
  const skill = { name: 'deploy', description: 'Deploy: staging "safely"', body: 'Step 1\n---\nStep 2' };
  assert.deepEqual({ ...parseSkillMarkdown(formatSkillMarkdown(skill)) }, skill);
});

function roleLocaleFixture(fields = {}) {
  const elements = new Map(), posts = [], prompts = [], get = id => {
    if (!elements.has(id)) elements.set(id, new Element());
    return elements.get(id);
  };
  const picker = fs.readFileSync(path.join(root, 'web/index.html'), 'utf8').match(/<select id="cfg-role-preset"[^>]*>([\s\S]*?)<\/select>/)[1];
  get('cfg-role-preset').options = [...picker.matchAll(/<option value="([^"]+)"/g)].map(([,value]) => ({value}));
  const document = { getElementById: get, createElement: tag => new Element(tag), querySelector: () => null,
    querySelectorAll: selector => selector.startsWith('#role-capabilities-chips input') ? get('role-capabilities-chips').children.map(c => c.children[0]).filter(c => !selector.endsWith(':checked') || c.checked) : [] };
  const context = {window:{}, document, TextEncoder, TextDecoder, confirm: message => { prompts.push(message); return false; }};
  vm.createContext(context);
  for (const file of ['employee-targets', 'bot-fast', 'i18n', 'localize', 'settings', 'roles', 'team-templates']) vm.runInContext(fs.readFileSync(path.join(root, `web/${file}.js`), 'utf8'), context);
  const {BotsTeamRoles, BotsTeamI18n, BotsTeamLocalize, BotsTeamTemplates} = context.window;
  let language = 'en', roster = [{id:'bot_backend_senior', name:'高级后端工程师', role:'backend', task_level:'senior', model_id:'m', provider_id:'p', instructions:'raw', tool_capabilities:['files'], ...fields}];
  const t = key => BotsTeamI18n[language][key], employeeName = e => BotsTeamLocalize.presetName(e, language) || e.name;
  const roles = new BotsTeamRoles({language:()=>language, translate:t, employees:()=>roster, setEmployees:v=>{roster=v;},
    reloadEmployees:async()=>{}, providers:()=>[{id:'p'}], models:()=>[], resolveModel:()=>null, formatTokens:String, leader:()=>null, avatar(){},
    employeeName, roleName:r=>({backend:t('roleBackend'),leader:t('roleLeader')}[r] || r),
    api:async(url, init)=>{posts.push({url, init});
      const preset = fields.preset_copy && url.endsWith('/bot_backend_senior') && (init.body?.instructions ?? roster.find(e => e.id === 'bot_backend_senior')?.instructions) === fields.instructions;
      return response(preset ? {id:'bot_backend_senior', preset_copy:fields.preset_copy} : {id:'bot_copy'});} });
  roles.init(); roles.renderList();
  return {get, roles, posts, prompts, BotFast:context.window.BotsTeamBotFast, BotsTeamLocalize, BotsTeamTemplates, lang:value=>{language=value; roles.localize();}};
}

test('settings search is local, observes tab guards, ignores IME Enter and resets without closing the modal', () => {
  const {controller,document,requests}=fixture(), get=id=>document.getElementById(id);
  const input=get('settings-search'), menu=get('settings-matches'), target=get('cfg-auto-compact');
  target.tabIndex=0; target.closest=()=>null; target.getClientRects=()=>[{}]; target.scrollIntoView=()=>{target.reached=true;};
  const key=(key,more={})=>input.listeners.keydown({key,preventDefault(){},stopPropagation(){},...more});
  get('prov-key-input').value='PRIVATE_FIXTURE';
  input.value='PRIVATE_FIXTURE'; input.listeners.input();
  assert.equal(menu.children[0].attrs['aria-disabled'],'true');
  input.value='压缩'; input.listeners.input();
  assert.equal(input.attrs['aria-expanded'],'true'); assert.equal(menu.children.length,2);
  assert.match(menu.children[1].textContent,/Batch auto-compaction/);
  assert.match(menu.textContent,/Auto-compact/);
  key('Enter',{isComposing:true});assert.equal(controller.tab,'providers');
  controller.options.roleBusy=()=>true; key('Enter');assert.equal(controller.tab,'providers');
  controller.options.roleBusy=()=>false; key('Enter');assert.equal(controller.tab,'bots');
  assert(target.reached && target.focused && menu.hidden); assert.equal(input.value,'');
  input.value='font'; input.listeners.input();key('ArrowDown');
  assert.equal(input.attrs['aria-activedescendant'],'settings-match-1');
  let stopped=false;key('Escape',{stopPropagation(){stopped=true;}});
  assert(stopped && menu.hidden);assert.equal(input.attrs['aria-expanded'],'false');
  assert.equal(input.value,'');assert.equal(requests.length,0);
});

test('role context presets preview current capacity, preserve exact thresholds, and save only changed fields', async () => {
  const {roles,get,posts,lang}=roleLocaleFixture({auto_compact:true,compact_threshold:81,enabled:true});
  const [employee]=roles.o.employees();
  roles.o.resolveModel=(_,id)=>id==='m'?{id,contextWindow:200000}:null;
  roles.o.formatTokens=String;
  roles.o.api=async(url,init)=>{posts.push({url,init});return response({id:employee.id,...init.body});};
  roles.load(employee.id);
  const slider=get('cfg-compact-threshold'), toggle=get('cfg-auto-compact');
  assert.equal(get('cfg-threshold-val').textContent,'81%');assert.match(get('cfg-compact-estimate').textContent,/162000.*38000/);
  get('compact-early').listeners.click(); assert.equal(roles.hasChanges(),true);
  assert.match(get('cfg-compact-estimate').textContent,/120000.*80000/);
  toggle.checked=false;toggle.listeners.change();assert(slider.disabled && get('cfg-threshold-group').hidden);
  get('compact-late').listeners.click(); lang('zh');assert.match(get('cfg-compact-tip').textContent,/关闭.*60%/);
  await roles.save();assert.equal(JSON.stringify(posts[0].init.body),'{"auto_compact":false,"compact_threshold":60}');
  assert.equal(roles.hasChanges(),false);assert(slider.disabled);
  toggle.checked=true;toggle.listeners.change();assert.equal(slider.disabled,false);
  slider.value='82';slider.listeners.input();assert.equal(get('cfg-threshold-val').textContent,'82%');
  get('compact-default').listeners.click();assert.equal(get('compact-default').attrs['aria-pressed'],'true');
  get('cfg-model').value='unknown';get('cfg-model').listeners.input();assert.doesNotMatch(get('cfg-compact-estimate').textContent,/tokens|150000/);
});

test('role Gemini picker selects Off, preserves manual changes, and requires a choice if Off is unsupported', async () => {
  const {roles,get,posts,lang} = roleLocaleFixture({thinking_level:'high', enabled:true});
  const models = [{id:'gemini-flash',provider:'p',defaultThinkingLevel:'high',supportedThinkingLevels:['off','high']},
    {id:'google/gemini-pro',provider:'p',supportedThinkingLevels:['low','high']}];
  roles.o.models = () => models; roles.o.resolveModel = (_,id) => models.find(m=>m.id===id);
  roles.o.formatTokens = String;
  roles.load('bot_backend_senior');
  const pick = id => get('role-model-options').children.find(n=>n.children[1]?.textContent===id).listeners.click();
  pick('gemini-flash'); assert.equal(get('cfg-thinking').value,'off');
  get('cfg-thinking').value='high'; roles.refreshModels(); pick('gemini-flash'); lang('zh');
  assert.equal(get('cfg-thinking').value,'high');
  get('cfg-model').value='google/gemini-pro'; get('cfg-model').listeners.change(); roles.refreshModels();
  assert.equal(get('cfg-thinking').value,'');
  await roles.save(); assert.equal(posts.length,0);
  get('cfg-thinking').value='low'; await roles.save();
  assert.equal(posts[0].init.body.model_id,'google/gemini-pro'); assert.equal(posts[0].init.body.thinking_level,'low');
});

test('fallback model is this Bot\'s own provider-grouped model; Off, primary exclusion, localization and readback', async () => {
  const {get, roles, posts, lang} = roleLocaleFixture();
  const [source] = roles.o.employees(), coordinator = {...source, id:'bot_leader', role:'leader'};
  roles.o.providers = () => [{id:'p', models:[{id:'m'},{id:'m2', name:'Model Two'}]}, {id:'antigravity-acp', models:[{id:'gemini'}]}];
  roles.o.setEmployees([source, coordinator, {...source, id:'backup', name:'Backup'}]); roles.load(source.id);
  roles.o.api = async (url, init) => { posts.push({url,init}); return response({id:source.id, ...init.body}); };
  const select = get('cfg-fallback-model'), value = (p, m) => JSON.stringify([p, m]);
  const shown = () => select.children.map(o => o.tagName === 'optgroup' ? [o.label, o.children.map(c => [c.value, c.textContent])] : [o.value, o.textContent]);
  // Grouped by provider; the primary model itself and other Bots are never choices.
  assert.deepEqual(shown(), [['','Off'], ['p', [[value('p','m2'), 'Model Two · m2']]], ['antigravity-acp', [[value('antigravity-acp','gemini'), 'gemini']]]]);
  assert.equal(get('cfg-fallback-group').hidden, undefined);
  select.value = value('p','m2'); get('pane-bots').listeners.change();
  lang('zh'); assert.equal(select.value, value('p','m2')); assert.equal(select.children[0].textContent, '关闭');
  await roles.save();
  assert.deepEqual({...posts[0].init.body}, {fallback_provider_id:'p', fallback_model_id:'m2', fallback_fast_mode:false});
  assert.equal(roles.hasChanges(), false);
  get('cfg-name').value = 'New name'; await roles.save(); assert.deepEqual({...posts[1].init.body}, {name:'New name'});
  select.value = ''; await roles.save();
  assert.deepEqual({...posts[2].init.body}, {fallback_provider_id:'', fallback_model_id:'', fallback_fast_mode:false});
  // Readback must confirm the saved fallback.
  roles.o.api = async (url, init) => { posts.push({url,init}); return response({id:source.id, fallback_provider_id:'', fallback_model_id:''}); };
  select.value = value('p','m2'); await roles.save();
  assert.match(get('bot-save-feedback').textContent, /Fallback model not confirmed|备用模型未获确认/);
  // A saved but no longer listed model stays visible instead of being dropped.
  roles.o.setEmployees([{...source, fallback_provider_id:'gone', fallback_model_id:'old'}, coordinator]); roles.load(source.id);
  assert.equal(select.value, value('gone','old')); assert.match(select.children.at(-1).textContent, /gone \/ old/);
  // The Coordinator may have a fallback model too, but never an Antigravity one.
  roles.load('bot_leader');
  assert.deepEqual(shown().map(row => row[0]), ['', 'p']);
  assert.ok(get('cfg-provider').children.some(option => option.value === 'antigravity-acp'), 'ACP remains available as the coordinator default');
});

test('fallback Fast is a draft switch of this Bot for a GPT Responses fallback model only', async () => {
  const {get, roles, posts, BotFast, lang} = roleLocaleFixture();
  const [source] = roles.o.employees(), other = {...source, id:'b', name:'Second', model_id:'gpt-5', provider_id:'responses', fast_mode:true};
  const providers = [{id:'responses', api:'openai-responses', models:[{id:'gpt-5'},{id:'gpt-6'}]}, {id:'chat', api:'openai-completions', models:[{id:'gpt-5'}]}, {id:'p', models:[{id:'m2'}]}];
  roles.o.providers = () => providers;
  roles.o.setEmployees([source, other]);
  const manager = new BotFast({employees:roles.o.employees, language:roles.o.language, name:roles.o.employeeName, providers:()=>providers,
    api:(url, init)=>{posts.push({url,init}); return Promise.reject(new Error('unexpected Bot write'));}, onSaved(){}, notice:message=>assert.fail(message)});
  roles.o.botFast = () => manager;
  roles.o.api = async (url, init) => { posts.push({url,init}); return response({id:source.id, ...init.body}); };
  roles.load(source.id);
  const select = get('cfg-fallback-model'), button = get('cfg-fallback-fast'), value = (p, m) => JSON.stringify([p, m]);
  const choose = v => { select.value = v; select.listeners.change(); get('pane-bots').listeners.change(); };
  get('cfg-instructions').value = 'Unsaved source instructions';
  for (const v of ['', value('chat','gpt-5'), value('p','m2')]) {
    choose(v); assert.equal(button.disabled, true); assert.equal(button.hidden, v !== value('chat','gpt-5')); button.listeners.click();
    assert.equal(button.attrs['aria-pressed'], 'false');
  }
  choose(value('responses','gpt-6')); assert.equal(button.hidden, false); assert.equal(button.disabled, false); assert.equal(button.dataset.state, 'off');
  button.listeners.click(); assert.equal(button.dataset.state, 'on'); assert.equal(button.attrs['aria-pressed'], 'true');
  assert.match(button.attrs['aria-label'], /Fallback model GPT Fast mode: On/);
  lang('zh'); assert.match(button.attrs['aria-label'], /备用模型的 GPT 快速模式：已开启/);
  assert.equal(posts.length, 0, 'toggling never writes this or another Bot before Save');
  assert.equal(get('cfg-instructions').value, 'Unsaved source instructions'); assert.equal(roles.hasChanges(), true);
  await roles.save();
  assert.deepEqual({...posts[0].init.body}, {instructions:'Unsaved source instructions', fallback_provider_id:'responses', fallback_model_id:'gpt-6', fallback_fast_mode:true});
  assert.equal(other.fast_mode, true, 'the other Bot keeps its own Fast mode');
  // Switching to a model without Fast support clears the draft switch.
  choose(value('p','m2')); assert.equal(button.hidden, true); await roles.save();
  assert.deepEqual({...posts[1].init.body}, {fallback_provider_id:'p', fallback_model_id:'m2', fallback_fast_mode:false});
});

test('only the exact stored preset name and its own ID localize (including both legacy seed generations)', () => {
  const {BotsTeamLocalize:l} = roleLocaleFixture();
  const cases = [
    ['bot_leader','协调','Coordinator','Leader','Leader (团队主管)','协调员'], ['bot_architect','架构','Architect','系统架构师','架构师'],
    ['bot_designer','设计','Designer'], ['bot_tester','测试','Tester'], ['bot_researcher','调研','Researcher'],
    ['bot_backend_senior','后端','Backend','后端开发','高级后端','高级后端工程师','进阶后端'],
    ['bot_frontend','前端','Frontend','前端开发','高级前端','前端工程师','进阶前端'],
    ['bot_reviewer','审查','Reviewer','代码审查员','代码审查']
  ];
  for (const [id, zh, en, ...legacy] of cases) {
    for (const name of [zh,...legacy]) for (const [lang, expected] of [['zh',zh],['en',en]]) {
      const entry = Object.freeze({id,name}); assert.equal(l.presetName(entry,lang),expected);
      assert.equal(l.presetName({id:'bot_private',name},lang),'');
    }
    for (const custom of [en,`${zh} `,`${legacy[0]} / My Bot`]) assert.equal(l.presetName({id,name:custom},'zh'),'');
  }
  assert.equal(l.presetName({id:'bot_frontend_junior',name:'前端开发'},'en'),'');
  assert.equal(l.presetName({id:'constructor',name:'Leader'},'en'),'');
});

test('switching editor language refreshes the heading, list and tool labels, never the raw saved name or draft', async () => {
  const {get, roles, posts, lang, prompts} = roleLocaleFixture();
  const chips = get('role-capabilities-chips').children;
  assert.equal(get('cfg-name').value,'Backend'); assert.equal(roles.hasChanges(),false);
  const card = get('roles-cards-list').children[0];
  assert.match(card.attrs['aria-label'],/Backend\nResponsibility: Backend · Task level: Advanced\nTools & capabilities: 1\/6/);
  lang('zh'); assert.equal(roles.hasChanges(),false); assert.equal(get('cfg-name').value,'后端');
  get('cfg-instructions').value='  草稿 / draft\n'; get('cfg-level').value='junior'; chips[1].children[0].checked=true;
  get('role-model-search').value='unsaved query'; get('role-model-picker').open=true;
  lang('en'); assert.equal(get('role-display-heading').textContent,'Backend'); assert.match(get('role-display-badge').textContent,/Task level: Basic/);
  assert.equal(get('role-editing-label').textContent,'Backend'); assert.equal(get('role-model-search').value,'unsaved query');
  assert.equal(get('role-model-picker').open,true); assert.equal(chips[1].children[1].textContent,'Terminal & Shell'); assert.equal(roles.hasChanges(),true);
  assert.equal(posts.length,0); await roles.save(); const saved=posts[0].init.body;
  assert.ok(!('name' in saved)); assert.equal(roles.o.employees()[0].name,'高级后端工程师'); assert.equal(saved.instructions,'  草稿 / draft\n'); assert.equal(saved.task_level,'junior');
  assert.deepEqual(Array.from(saved.tool_capabilities),['files','shell']); assert.equal(roles.hasChanges(),false);
  lang('zh'); assert.match(get('bot-save-feedback').textContent,/已保存/); await roles.remove(); assert.match(prompts.at(-1),/「后端」/);
  get('cfg-name').value='My 名字 / Original'; lang('en'); assert.equal(get('role-display-heading').textContent,'My 名字 / Original');
  await roles.save(); assert.equal(posts[1].init.body.name,'My 名字 / Original');
  roles.duplicate(); assert.equal(roles.editingID,null); assert.equal(get('cfg-name').value,'My 名字 / Original (Copy)');
  lang('zh'); assert.match(get('role-display-badge').textContent,/未保存的草稿/); assert.equal(posts.length,2);
});

test('template preview, selection and validation relocalize without changing approvals, payload names or instructions', async () => {
  const {roles, lang, BotsTeamTemplates} = roleLocaleFixture(), view=roles.templates;
  view.renderSelection(); const selection=view.choices[0]; selection.input.checked=false;
  assert.equal(selection.caption.textContent,'Backend');
  assert.equal(BotsTeamTemplates.exportTemplate(roles.o.employees()).roles[0].name,'高级后端工程师');
  const role={name:'高级后端工程师',role:'backend',task_level:'mid',avatar:'🧰',instructions:'Leader / 原样\n<demo>',tool_capabilities:['files','shell']};
  const template={format:'botsteam.team',version:1,roles:[role]}, raw=JSON.stringify(template,null,2), calls=[];
  roles.o.api=async(url,init)=>{calls.push({url,init}); return response({template,defaults:{provider_id:'local',model_id:'m',thinking_level:'off',auto_compact:true,compact_threshold:75}});};
  const file=text=>({size:Buffer.byteLength(text),arrayBuffer:async()=>new TextEncoder().encode(text).buffer});
  view.file.files=[file(raw)]; await view.previewFile(); assert.equal(calls[0].init.body,raw); view.approval.checked=true;view.sync();
  const pending=view.pending; lang('zh'); assert.equal(view.approval.checked,true); assert.equal(view.confirm.disabled,false);
  assert.equal(selection.caption.textContent,'后端'); assert.equal(selection.input.checked,false); assert.equal(view.pending,pending);
  const card=view.preview.children[1]; assert.equal(card.children[0].textContent,role.name); assert.equal(card.children[3].textContent,role.instructions);
  assert.match(view.preview.textContent,/本机协调员/); assert.match(card.textContent,/协作职责：后端 · 任务级别：常规/); assert.match(card.textContent,/终端命令/);
  assert.match(view.status.textContent,/尚未创建成员/); assert.match(view.file.attrs['aria-label'],/选择模板/); assert.equal(calls.length,1);
  view.file.files=[file(JSON.stringify({...template,roles:[{...role,role:'leader'}]}))]; await view.previewFile();
  assert.equal(view.pending,null); assert.equal(view.confirm.disabled,true); assert.equal(calls.length,1); assert.match(view.status.textContent,/不能导入协调员/);
  lang('en'); assert.match(view.status.textContent,/Coordinator responsibility cannot be imported/);
  view.file.files=[file('{')]; await view.previewFile(); assert.match(view.status.textContent,/valid UTF-8 JSON/); lang('zh'); assert.match(view.status.textContent,/有效的 UTF-8 JSON/);
});

test('an explicitly typed English preset spelling is a custom name, not an untouched translated input', async () => {
  const {get,roles,lang,posts}=roleLocaleFixture(), input=get('cfg-name');
  input.value='Backend'; input.listeners.input(); lang('zh');
  assert.equal(input.value,'Backend'); assert.equal(roles.hasChanges(),true);
  await roles.save(); assert.equal(posts[0].init.body.name,'Backend');
});

const presetCopy = {
  instructions: {zh:'  内置正文\n第二段。\n', en:'  Default instructions\nSecond paragraph.\n'},
  summary: {zh:'负责后端服务。', en:'Builds backend services.'}
};
const presetFields = {instructions:presetCopy.instructions.zh, preset_copy:presetCopy};

test('preset instructions and summary follow the locale; saving other fields leaves the original alone', async () => {
  const {get,roles,lang,posts} = roleLocaleFixture(presetFields);
  const body=get('cfg-instructions'), summary=get('role-preset-summary'), hint=get('role-preset-instructions-hint');
  for (const locale of ['en','zh','en']) {
    lang(locale);
    assert.equal(body.value,presetCopy.instructions[locale]); assert.equal(summary.textContent,presetCopy.summary[locale]);
    assert.equal(summary.hidden,false); assert.equal(hint.hidden,false); assert.match(hint.textContent, locale==='en'?/Chinese original/:/中文原文/);
    assert.ok(!get('roles-cards-list').textContent.includes(summary.textContent)); assert.equal(roles.hasChanges(),false);
  }
  get('cfg-level').value='junior'; lang('zh'); lang('en');
  assert.equal(roles.hasChanges(),true); assert.equal(body.value,presetCopy.instructions.en);
  assert.equal(posts.length,0); await roles.save();
  assert.deepEqual({...posts[0].init.body},{task_level:'junior'}); assert.equal(roles.o.employees()[0].instructions,presetFields.instructions);
  assert.ok(!('preset_copy' in posts[0].init.body)); assert.equal(body.value,presetCopy.instructions.en); assert.equal(roles.hasChanges(),false);
});

test('explicitly typed instructions, including the displayed translation or an empty draft, never relocalize', async () => {
  for (const text of [presetCopy.instructions.en, '  My draft / 自定义\n<example>\n', '']) {
    const {get,roles,lang,posts} = roleLocaleFixture(presetFields), body=get('cfg-instructions');
    body.value=text; body.listeners.input(); lang('zh'); roles.renderList(); lang('en');
    assert.equal(body.value,text); assert.equal(roles.hasChanges(),true); assert.equal(get('role-preset-summary').hidden,true);
    assert.equal(get('role-preset-instructions-hint').textContent,'');
    await roles.save(); lang('zh'); assert.equal(posts[0].init.body.instructions,text); assert.equal(body.value,text);
    assert.equal(roles.o.employees()[0].preset_copy,undefined); assert.equal(roles.hasChanges(),false);
  }
});

test('duplicating or exporting an official preset never uses its translated instructions or metadata', async () => {
  const note = 'Return a query plan; exclude schema migrations.';
  const {get,roles,lang,posts,BotsTeamTemplates} = roleLocaleFixture({...presetFields,dispatch_focus:note}), body=get('cfg-instructions');
  const exported=BotsTeamTemplates.exportTemplate(roles.o.employees()).roles[0];
  assert.equal(exported.instructions,presetFields.instructions); assert.ok(!('preset_copy' in exported));
  assert.ok(!('dispatch_focus' in exported), 'v1 format is unchanged');
  roles.duplicate(); assert.equal(get('cfg-name').value,'Backend (Copy)');
  assert.equal(get('role-preset-summary').hidden,true); assert.equal(body.value,presetFields.instructions);
  lang('zh'); lang('en'); await roles.save(); assert.equal(body.value,presetFields.instructions);
  assert.equal(posts[0].url,'/api/employees'); assert.equal(posts[0].init.body.instructions,presetFields.instructions);
  assert.equal(posts[0].init.body.dispatch_focus,note, 'a local duplicate copies the stored note');
  assert.ok(!('preset_copy' in posts[0].init.body));
});

test('old service responses and custom instructions clear any previous preset display', async () => {
  const {get,roles,lang} = roleLocaleFixture(presetFields), body=get('cfg-instructions');
  roles.o.api=async()=>response({id:roles.editingID}); // POST omitted metadata and GET is unavailable
  await roles.save(); assert.equal(body.value,presetFields.instructions);
  for (const fields of [{instructions:presetFields.instructions}, {instructions:'custom\n', preset_copy:presetCopy}, {id:'bot_private', instructions:'raw draft'}]) {
    const {preset_copy, ...base}=roles.o.employees()[0]; roles.o.setEmployees([{...base, ...fields}]); roles.renderList();
    lang('zh'); lang('en'); assert.equal(body.value,fields.instructions); assert.equal(roles.hasChanges(),false);
    assert.equal(get('role-preset-summary').textContent,''); assert.equal(get('role-preset-instructions-hint').hidden,true);
  }
});

test('static accessible labels switch both ways without splitting dynamic bilingual-looking user names', () => {
  const {BotsTeamLocalize}=roleLocaleFixture();
  const button=title=>({title,getAttribute(k){return this[k];},setAttribute(k,v){this[k]=v;}});
  const add=button('添加角色 / Add role'), changed=button('成员 / Member'), titles=[add,changed];
  const pane={querySelectorAll:q=>q==='[title]'?titles:[]};
  BotsTeamLocalize.apply(pane,'en'); assert.equal(add.title,'Add role');
  const member=button('阿明 / Alex'); titles.push(member); changed.title='阿月 / Yue';
  BotsTeamLocalize.apply(pane,'zh'); assert.equal(add.title,'添加角色'); assert.equal(member.title,'阿明 / Alex'); assert.equal(changed.title,'阿月 / Yue');
  const html=fs.readFileSync(path.join(root,'web/index.html'),'utf8');
  assert.doesNotMatch(html.replace(/<[^>]*>/g,''),/\bLeader\b|团队主管/);
  assert.match(html,/id="role-capabilities-chips"[^>]*aria-labelledby="role-capabilities-label"[^>]*aria-describedby="role-capabilities-hint"/);
});

test('role availability changes only after save; configured, blank and legacy-placeholder models are distinct',async()=>{
  const {get,roles,posts}=roleLocaleFixture(), toggle=get('cfg-enabled');
  assert.equal(toggle.checked,true,'legacy API with a configured model');
  toggle.checked=false; roles.draftChanged(); roles.renderList(); assert.equal(roles.hasChanges(),true); assert.equal(posts.length,0);
  assert.doesNotMatch(get('roles-cards-list').textContent,/Disabled|not enabled/,'untouched saved roster');
  await roles.save(); assert.deepEqual({...posts[0].init.body},{enabled:false});
  assert.match(get('roles-cards-list').textContent,/Disabled/); roles.open(roles.editingID); assert.equal(toggle.checked,false);
  toggle.checked=true; await roles.save(); assert.equal(posts[1].init.body.enabled,true);
  roles.load(null); get('cfg-name').value='Offline'; get('cfg-provider').value=''; get('cfg-model').value=''; toggle.checked=true;
  await roles.save(); assert.equal(posts.length,2); assert.match(get('bot-save-feedback').textContent,/provider and model/);
  get('cfg-provider').value='default'; get('cfg-model').value='claude-sonnet-4'; await roles.save(); assert.equal(posts.length,2);
  get('cfg-provider').value=''; get('cfg-model').value=''; toggle.checked=false; await roles.save();
  assert.equal(posts[2].url,'/api/employees'); assert.deepEqual([posts[2].init.body.enabled,posts[2].init.body.provider_id,posts[2].init.body.model_id],[false,'','']);
  assert.equal(get('cfg-provider').value,'','loading a saved blank provider does not pick another provider');
});

test('a custom member called Leader keeps its name; editing instructions never writes model or inherited tools', async () => {
  const {get,roles,lang,posts}=roleLocaleFixture({id:'bot_private',name:'Leader',tool_capabilities:null,thinking_level:'high'});
  const button=get('btn-sync-leader-model');
  roles.o.leader=()=>({id:'bot_leader',name:'指挥猫'}); lang('zh');
  assert.equal(get('cfg-name').value,'Leader'); assert.equal(button.textContent,'使用「指挥猫」的模型');
  roles.o.leader=()=>({id:'bot_leader',name:'协调'}); lang('en');
  assert.equal(button.textContent,'Use model from Coordinator');
  get('cfg-instructions').value='My instructions'; await roles.save();
  assert.deepEqual({...posts[0].init.body},{instructions:'My instructions'});
  assert.equal(roles.o.employees()[0].name,'Leader'); assert.equal(roles.o.employees()[0].tool_capabilities,null);
});

test('a delegation note stays independent of localized presets and survives declined switches and refreshes', async () => {
  const {get,roles,lang,posts,prompts} = roleLocaleFixture(presetFields), input = get('cfg-dispatch-focus');
  const [preset] = roles.o.employees();
  roles.o.setEmployees([preset, {...preset, id:'bot_other', dispatch_focus:'Other note'}]);
  assert.equal(input.value, '', 'do not materialize fallback instructions or a preset summary');
  input.value = '输出接口测试报告；不负责部署。🧪'; input.listeners.input();
  assert.equal(roles.hasChanges(), true); lang('zh'); roles.renderList(); lang('en');
  assert.equal(roles.select('bot_other'), false); assert.match(prompts.at(-1), /Discard/); assert.equal(posts.length, 0);
  assert.equal(input.value, '输出接口测试报告；不负责部署。🧪');
  await roles.save(); assert.deepEqual({...posts[0].init.body}, {dispatch_focus:'输出接口测试报告；不负责部署。🧪'});
  assert.equal(get('cfg-instructions').value, presetCopy.instructions.en); assert.equal(roles.hasChanges(), false);
  assert.equal(roles.select('bot_other'), true); assert.equal(input.value, 'Other note');
  input.value = ''; await roles.save(); assert.deepEqual({...posts[1].init.body}, {dispatch_focus:''});
  assert.equal(input.value, ''); assert.equal(roles.hasChanges(), false);
});

test('saving another field from an older role draft does not write back its delegation note', async () => {
  const {get,roles,posts} = roleLocaleFixture({dispatch_focus:'Original'});
  get('cfg-level').value = 'junior';
  roles.o.setEmployees([{...roles.o.employees()[0], dispatch_focus:'Edited elsewhere'}]); roles.renderList();
  assert.equal(get('cfg-dispatch-focus').value, 'Original'); await roles.save();
  assert.deepEqual({...posts[0].init.body}, {task_level:'junior'});
  assert.equal(get('cfg-dispatch-focus').value, 'Edited elsewhere');
});

test('UTF-8 limit rejects a 481-byte draft intact, then saves exactly 480 bytes including a final emoji', async () => {
  const {get,roles,lang,posts} = roleLocaleFixture(), input = get('cfg-dispatch-focus');
  const exact = '界'.repeat(158) + 'ab🧪';
  input.value = 'x' + exact; input.listeners.input();
  assert.equal(get('cfg-dispatch-bytes').textContent, '481 / 480 B'); assert.equal(input.attrs['aria-invalid'], 'true');
  await roles.save(); assert.equal(posts.length, 0); assert.equal(input.focused, true); assert.equal(input.value, 'x' + exact);
  lang('zh'); assert.match(get('bot-save-feedback').textContent, /480 个 UTF-8 字节/);
  input.value = exact; input.listeners.input(); assert.equal(input.attrs['aria-invalid'], 'false');
  assert.equal(get('cfg-dispatch-bytes').textContent, '480 / 480 B');
  await roles.save(); assert.deepEqual({...posts[0].init.body}, {dispatch_focus:exact});
});

test('new and existing members can use free-form responsibilities without changing presets or tools', async () => {
  const {get,roles,lang,posts} = roleLocaleFixture(), select = get('cfg-role-preset'), input = get('cfg-role');
  const choose = value => { select.value = value; select.listeners.change(); };
  roles.load(null); assert.equal(select.value, 'backend'); assert.equal(input.hidden, true);
  get('cfg-name').value = 'Release editor'; get('cfg-enabled').checked = false;
  choose('custom'); assert.equal(input.hidden, false); assert.equal(input.value, '');
  await roles.save(); assert.equal(posts.length, 0); assert.equal(input.focused, true);
  input.value = '发布 / Release'; get('cfg-dispatch-focus').value = 'Draft release notes, not code.';
  lang('zh'); assert.equal(input.value, '发布 / Release'); await roles.save();
  assert.equal(posts[0].url, '/api/employees'); assert.equal(posts[0].init.body.role, '发布 / Release');
  assert.equal(posts[0].init.body.dispatch_focus, 'Draft release notes, not code.');
  assert.equal(input.value, '发布 / Release'); assert.equal(select.value, 'custom');
  input.value = 'custom'; await roles.save(); assert.deepEqual({...posts[1].init.body}, {role:'custom'});
  assert.equal(input.hidden, false); assert.equal(input.value, 'custom', 'the picker does not reserve a role name');
  choose('reviewer'); assert.equal(input.hidden, true); await roles.save();
  assert.deepEqual({...posts[2].init.body}, {role:'reviewer'}); assert.equal(select.value, 'reviewer');
});

test('fallback thinking level uses only the fallback model capabilities, supports legacy empty defaults, localizes and checks readback', async () => {
  const {get, roles, posts, lang} = roleLocaleFixture({
    thinking_level:'xhigh', enabled:true,
    fallback_provider_id:'p', fallback_model_id:'m2', fallback_thinking_level:''
  });
  const models = [
    {id:'m', provider:'p', supportedThinkingLevels:['off','high','xhigh'], defaultThinkingLevel:'xhigh'},
    {id:'m2', provider:'p', supportedThinkingLevels:['low','medium','high'], defaultThinkingLevel:'high'},
    {id:'m3', provider:'p', supportedThinkingLevels:['off','minimal','low']},
    {id:'acp-m', provider:'antigravity-acp', reasoning:false, supportedThinkingLevels:['off']}
  ];
  roles.o.providers = () => [{id:'p', models}, {id:'antigravity-acp', models:[models[3]]}];
  roles.o.models = () => models;
  roles.o.resolveModel = (p, id) => models.find(item => item.provider === p && item.id === id);
  roles.o.formatTokens = String;
  roles.o.api = async (url, init) => { posts.push({url, init}); return response({id:'bot_backend_senior', ...init.body}); };
  roles.load('bot_backend_senior');
  const fbModel = get('cfg-fallback-model'), fbThinking = get('cfg-fallback-thinking'), pair = (p, id) => JSON.stringify([p, id]);
  const options = () => fbThinking.children.map(o => [o.value, o.textContent, !!o.disabled]);

  // Legacy empty "" stays clean, shows the fallback model's own effective default (High), never primary's xhigh.
  assert.equal(fbThinking.hidden, false);
  assert.equal(fbThinking.value, '');
  assert.equal(roles.hasChanges(), false);
  assert.deepEqual(options(), [['', 'Model default (High)', false], ['low', 'Low', false], ['medium', 'Medium', false], ['high', 'High', false]]);
  lang('zh');
  assert.deepEqual(options()[0], ['', '模型默认（高）', false]);
  assert.equal(roles.hasChanges(), false);

  // Explicit choice saves and confirms fallback_thinking_level.
  fbThinking.value = 'medium'; fbThinking.listeners.change(); get('pane-bots').listeners.change();
  assert.equal(roles.hasChanges(), true);
  await roles.save();
  assert.deepEqual({...posts[0].init.body}, {fallback_provider_id:'p', fallback_model_id:'m2', fallback_fast_mode:false, fallback_thinking_level:'medium'});
  assert.equal(roles.hasChanges(), false);

  // Switching fallback model picks the new model's own default (first non-off = minimal when default & medium are absent).
  fbModel.value = pair('p', 'm3'); fbModel.listeners.change(); get('pane-bots').listeners.change();
  assert.equal(fbThinking.value, 'minimal');
  assert.deepEqual(options().map(o => o[0]), ['off', 'minimal', 'low']);
  await roles.save();
  assert.deepEqual({...posts[1].init.body}, {fallback_provider_id:'p', fallback_model_id:'m3', fallback_fast_mode:false, fallback_thinking_level:'minimal'});

  // Unconfirmed fallback_thinking_level readback fails clearly.
  roles.o.api = async (url, init) => { posts.push({url, init}); return response({id:'bot_backend_senior', ...init.body, fallback_thinking_level:'low'}); };
  fbThinking.value = 'off'; fbThinking.listeners.change(); get('pane-bots').listeners.change();
  await roles.save();
  assert.match(get('bot-save-feedback').textContent, /Fallback model not confirmed|备用模型未获确认/);

  // Turning fallback off clears fallback_thinking_level and hides the selector.
  roles.o.api = async (url, init) => { posts.push({url, init}); return response({id:'bot_backend_senior', ...init.body}); };
  fbModel.value = ''; fbModel.listeners.change(); get('pane-bots').listeners.change();
  assert.equal(fbThinking.hidden, true);
  await roles.save();
  assert.deepEqual({...posts[3].init.body}, {fallback_provider_id:'', fallback_model_id:'', fallback_fast_mode:false, fallback_thinking_level:''});

  // Older computer omitting fallback_thinking_level hides the dropdown and omits the field on save.
  const older = roleLocaleFixture({enabled:true});
  older.roles.o.providers = () => [{id:'p', models}];
  older.roles.o.models = () => models;
  older.roles.o.resolveModel = (p, id) => models.find(item => item.provider === p && item.id === id);
  older.roles.o.formatTokens = String;
  older.roles.o.api = async (url, init) => { older.posts.push({url, init}); return response({id:'bot_backend_senior', ...init.body}); };
  older.roles.load('bot_backend_senior');
  older.get('cfg-fallback-model').value = pair('p', 'm2'); older.get('cfg-fallback-model').listeners.change();
  assert.equal(older.get('cfg-fallback-thinking').hidden, true);
  await older.roles.save();
  assert.equal('fallback_thinking_level' in older.posts[0].init.body, false);
});

test('primary model change switches unsupported thinking level to the new model default and validates even when disabled', async () => {
  const {get, roles, posts} = roleLocaleFixture({thinking_level:'xhigh', enabled:false});
  const models = [
    {id:'m', provider:'p', supportedThinkingLevels:['off','high','xhigh'], defaultThinkingLevel:'xhigh'},
    {id:'m-small', provider:'p', supportedThinkingLevels:['off','low','medium'], defaultThinkingLevel:'medium'}
  ];
  roles.o.providers = () => [{id:'p', models}];
  roles.o.models = () => models;
  roles.o.resolveModel = (p, id) => models.find(item => item.provider === p && item.id === id);
  roles.o.formatTokens = String;
  roles.o.api = async (url, init) => { posts.push({url, init}); return response({id:'bot_backend_senior', ...init.body}); };
  roles.load('bot_backend_senior');

  // Switching primary model automatically adopts the new model's default instead of keeping unsupported xhigh.
  get('cfg-model').value = 'm-small'; get('cfg-model').listeners.change();
  assert.equal(get('cfg-thinking').value, 'medium');
  // Even if the user disables the Bot before saving, an unsupported thinking level is still rejected.
  get('cfg-enabled').checked = false;
  get('cfg-thinking').value = 'xhigh';
  await roles.save();
  assert.equal(posts.length, 0);
  // Valid level saves together with model_id even while disabled.
  get('cfg-thinking').value = 'low';
  await roles.save();
  assert.equal(posts.length, 1);
  assert.deepEqual({...posts[0].init.body}, {model_id:'m-small', thinking_level:'low', enabled:false});
});
