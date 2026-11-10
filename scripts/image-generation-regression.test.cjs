const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const {test} = require('node:test');
class Element {
  constructor(tag) {
    this.tagName = tag; this.children = []; this.value = ''; this.dataset = {}; this.attrs = {}; this.listeners = {};
    this.classList = {toggle(){}};
  }
  append(...children) { this.children.push(...children); }
  appendChild(child) { this.children.push(child); return child; }
  replaceChildren(...children) { this.children = children; this._text = ''; }
  set textContent(value) { this._text = value; this.children = []; }
  get textContent() { return (this._text || '') + this.children.map(child => child.textContent).join(''); }
  setAttribute(key, value) { this.attrs[key] = value; }
  addEventListener(key, callback) { this.listeners[key] = callback; }
  focus() { this.focused = true; }
}
const caps = {thinking_parameter:'complexity', thinking_levels:['low','medium','high'], thinking_default:'high'};
const geminiCaps = {thinking_parameter:'thinkingLevel', thinking_levels:['minimal','high'], thinking_default:'minimal'};
const emptyCaps = {thinking_levels:[]};
const saved = {provider_id:'gateway', model_id:'gpt-image-2.6-sunburst', protocol:'openai-images', revision:1, capabilities:caps};
const providers = [{id:'gateway', api:'openai-responses', apiKey:'private-provider-key', baseUrl:'https://private.example', models:[{id:'chat-model', thinkingLevelMap:{xhigh:'xhigh'}}]}, {id:'google', api:'google-generative-ai', models:[]}];
const catalog = [{id:'gpt-image-2.6-sunburst', name:'Sunburst', image_candidate:true, capabilities:caps}, {id:'custom-image', name:'Custom image', image_candidate:true, capabilities:emptyCaps}];
function fixture(initial = saved) {
  const root = new Element('main'), requests = [];
  const context = {window:{}, document:{createElement:tag=>new Element(tag), getElementById:()=>null}, confirm:()=>true};
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/image-generation.js'), 'utf8'), context);
  let language = 'en', configuration = structuredClone(initial);
  let handler = async (url, options) => {
    if (url === '/api/providers') return providers;
    if (url === '/api/image-generation/models') return {models:options.body.protocol === 'google-generative-ai' ? [{id:'gemini-3.1-flash-image', capabilities:geminiCaps}] : catalog};
    if (url === '/api/image-generation' && options) {
      configuration = {...options.body, revision:options.body.revision+1, capabilities:options.body.model_id === saved.model_id ? caps : emptyCaps};
    }
    return configuration;
  };
  const controller = new context.window.BotsTeamImageGeneration({language:()=>language, openProviders(){}, api:async(url,options)=>{
    requests.push({url,options});
    const data = await handler(url,options);
    return data?.ok === false ? data : {ok:true,json:async()=>data};
  }});
  controller.mount(root);
  return {controller, root, requests, setHandler:value=>handler=value, setLanguage:value=>language=value};
}
const select = (c,id) => c.suggestions.children.find(el=>el.dataset.modelId===id).listeners.click();
const level = (c,id) => c.thinkingChoices.children.find(el=>el.dataset.level===id).listeners.click();
const tick = () => new Promise(resolve=>setImmediate(resolve));
test('image models are selectable from the provider catalog without a manual ID or chat model opt-in', async()=>{
  const f = fixture(), c = f.controller; await c.load();
  assert.equal(c.model.tagName,'output');
  assert.ok(c.suggestions.children.some(el=>el.dataset.modelId==='custom-image'));
  assert.equal(c.draft.model_id,saved.model_id); assert.equal(c.dirty,false);
  const request=f.requests.find(r=>r.url==='/api/image-generation/models');
  assert.deepEqual(JSON.parse(JSON.stringify(request.options.body)),{provider_id:'gateway',protocol:'openai-images'});
  assert.equal(JSON.stringify(c.providers).includes('private-provider-key'),false);
  assert.equal(JSON.stringify(c.providers).includes('private.example'),false);
  assert.equal(f.requests.some(r=>r.url==='/api/providers' && r.options),false);
  assert.deepEqual(Array.from(c.thinkingChoices.children,el=>el.dataset.level),['','low','medium','high']);
  assert.equal(c.draft.thinking_level,'','chat xhigh never becomes an image default');
});
test('image thinking saves independently and the save payload contains no provider or capability metadata',async()=>{
  const f=fixture(),c=f.controller;await c.load();level(c,'medium');assert.equal(c.dirty,true);
  await c.save();
  const posted=f.requests.find(r=>r.url==='/api/image-generation' && r.options).options.body;
  assert.deepEqual(JSON.parse(JSON.stringify(posted)),{provider_id:'gateway',model_id:saved.model_id,protocol:'openai-images',thinking_level:'medium',revision:1});
  assert.equal(c.saved.thinking_level,'medium');assert.equal(c.dirty,false);
});
test('model and protocol changes clear incompatible image levels without inventing capabilities',async()=>{
  const f=fixture(),c=f.controller;await c.load();level(c,'high');select(c,'custom-image');
  assert.equal(c.draft.thinking_level,'');assert.equal(c.thinkingChoices.children.length,1);
  assert.match(c.thinkingHint.textContent,/not confirmed/);
  select(c,saved.model_id);assert.equal(c.draft.thinking_level,'');
  level(c,'low');c.provider.value='google';c.provider.listeners.change();await tick();
  assert.equal(c.draft.protocol,'google-generative-ai');assert.equal(c.draft.model_id,'');assert.equal(c.draft.thinking_level,'');
  select(c,'gemini-3.1-flash-image');assert.deepEqual(Array.from(c.thinkingChoices.children,e=>e.dataset.level),['','minimal','high']);
  level(c,'high');c.protocolButtons[0].listeners.click();
  assert.equal(c.draft.model_id,'');assert.equal(c.draft.thinking_level,'');
});
test('catalog failures, malformed responses and settings read failures keep selections and drafts',async()=>{
  const f=fixture(),c=f.controller;await c.load();level(c,'medium');
  f.setHandler(async()=>({ok:false,status:502}));await c.fetchCatalog(true);
  assert.equal(c.draft.thinking_level,'medium');assert.equal(c.draft.model_id,saved.model_id);
  assert.match(c.catalogStatus.textContent,/failed/);assert.ok(c.suggestions.children.length);
  f.setHandler(async()=>({models:{not:'a catalog'}}));await c.fetchCatalog(true);
  assert.equal(c.draft.thinking_level,'medium');assert.equal(c.catalogError,true);
  await c.load();assert.equal(c.draft.thinking_level,'medium');assert.equal(c.saved.model_id,saved.model_id);
});
test('late catalog responses cannot cross provider selections or a hidden settings pane',async()=>{
  const f=fixture(),c=f.controller;await c.load();let finish;
  f.setHandler((url,options)=>options.body.provider_id==='gateway' ? new Promise(resolve=>finish=resolve) : {models:[{id:'gemini-3.1-flash-image',capabilities:geminiCaps}]});
  const pending=c.fetchCatalog(true);c.provider.value='google';c.provider.listeners.change();await tick();
  finish({models:[{id:'late-private-alias',capabilities:caps}]});await pending;
  assert.equal(c.draft.provider_id,'google');assert.equal(c.suggestions.children.some(el=>el.dataset.modelId==='late-private-alias'),false);
  f.setHandler(()=>new Promise(resolve=>finish=resolve));const hidden=c.fetchCatalog(true);c.hide();
  finish({models:[{id:'hidden-late-image',capabilities:caps}]});await hidden;
  assert.equal(c.draft.model_id,saved.model_id);assert.equal(c.discovering,false);
  assert.equal(c.modelChoices().some(m=>m.id==='hidden-late-image'),false);
});
test('conflicts preserve the image draft without automatic resubmission',async()=>{
  const f=fixture(),c=f.controller;await c.load();level(c,'high');
  f.setHandler(async()=>({ok:false,status:409}));await c.save();await c.save();
  assert.equal(c.draft.thinking_level,'high');assert.equal(c.conflict,true);assert.equal(c.saveButton.disabled,true);
  assert.equal(f.requests.filter(r=>r.url==='/api/image-generation' && r.options).length,1);
});
test('disabling clears image thinking and does not generate an image',async()=>{
  const f=fixture(),c=f.controller;await c.load();level(c,'low');await c.save(true);
  const body=f.requests.find(r=>r.url==='/api/image-generation' && r.options).options.body;
  assert.equal(body.provider_id,'');assert.equal(body.model_id,'');assert.equal(body.thinking_level,'');
  assert.equal(f.requests.some(r=>/runtime|generations|edits/.test(r.url)),false);
});
test('disabling during catalog discovery invalidates late results and clears the loading state',async()=>{
  const f=fixture(),c=f.controller;await c.load();let finish;
  f.setHandler((url,options)=>url==='/api/image-generation/models' ? new Promise(resolve=>finish=resolve) : {...options.body,revision:2,capabilities:emptyCaps});
  const pending=c.fetchCatalog(true);assert.equal(c.discovering,true);await c.save(true);
  assert.equal(c.discovering,false);assert.equal(c.draft.provider_id,'');
  finish({models:[{id:'late-disabled-image',capabilities:caps}]});await pending;
  assert.equal(c.discovering,false);assert.equal(c.draft.model_id,'');
  assert.equal(c.modelChoices().some(model=>model.id==='late-disabled-image'),false);
});
test('large catalogs are bounded, searchable, text-only and localized without changing the draft',async()=>{
  const f=fixture(),c=f.controller;await c.load();
  f.setHandler(async()=>({models:Array.from({length:80},(_,i)=>({id:`image-${i}`,name:i===0?'<script>never execute</script>':`Image ${i}`,capabilities:emptyCaps}))}));
  await c.fetchCatalog(true);assert.equal(c.suggestions.children.length,24);
  c.more.listeners.click();assert.equal(c.suggestions.children.length,48);
  c.search.value='image-79';c.search.listeners.input();assert.equal(c.suggestions.children.length,1);
  assert.equal(c.draft.model_id,saved.model_id);assert.equal(c.dirty,false);
  f.setLanguage('zh');c.localize();assert.match(c.thinkingHint.textContent,/不继承/);assert.match(c.model.textContent,/已选/);
});
