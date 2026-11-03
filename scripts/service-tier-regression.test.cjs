const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');
const assert=require('node:assert/strict');
const {test}=require('node:test');
const root=path.resolve(__dirname,'..');
function fixture(){
 const elements=new Map();
 class Element{
  constructor(tag='div'){this.tagName=tag.toUpperCase();this.children=[];this.value='';this.dataset={};this.style={};this.attrs={};this.listeners={};this.disabled=false;this.classList={toggle(){}};}
  set id(value){this._id=value;elements.set(value,this);}get id(){return this._id;}
  appendChild(child){child.parentElement=this;this.children.push(child);return child;}
  append(...children){children.forEach(c=>this.appendChild(c));}
  after(child){this.parentElement?.appendChild(child);}
  replaceChildren(...children){this.children=[];this.append(...children);this._text='';}
  set textContent(text){this._text=text;this.children=[];}get textContent(){return (this._text||'')+this.children.map(c=>c.textContent).join('');}
  setAttribute(k,v){this.attrs[k]=v;}addEventListener(k,fn){this.listeners[k]=fn;}
  querySelectorAll(){return this.children.flatMap(c=>[c,...c.querySelectorAll()]);}
  focus(){}
 }
 const document={createElement:tag=>new Element(tag),createElementNS:(ns,tag)=>new Element(tag),getElementById:id=>elements.get(id)||null};
 const add=(id,tag='div')=>{const e=new Element(tag);e.id=id;return e;};
 const context={window:{},document,URL,localStorage:{getItem(){return null;},setItem(){}},confirm:()=>true};vm.createContext(context);
 for(const file of ['settings.js','composer.js'])vm.runInContext(fs.readFileSync(path.join(root,'web',file),'utf8'),context);
 return {context,document,add,Element,tier:context.window.BotsTeamServiceTier};
}
const tested={id:'gpt-5.4',botsteam:{serviceTier:{mode:'fast',verification:'user-tested'},thinkingLevel:'high',future:true},reasoning:true,compat:{supportsDeveloperRole:false}};
test('Fast is requestable for GPT model leaves and Provider prefixes, never an acceleration claim', () => {
 const {tier}=fixture();
 assert.equal(tier.capability({id:'gpt-5.4'},'openai-responses').state,'available');
 assert.equal(tier.capability({id:'gpt-5.4'},'openai-responses').supported,true);
 assert.equal(tier.capability(tested,'openai-responses').supported,true);
 assert.equal(tier.capability({id:'openai/gpt-4o'},'openai-responses').supported,true);
 assert.equal(tier.capability({id:'cpa/gpt-6.1-terra'},'openai-responses').supported,true);
 assert.equal(tier.capability({id:'azure/openai/gpt-4'},'openai-completions').supported,true);
 assert.equal(tier.capability({id:'gpt-5.4',botsteam:{serviceTier:{mode:'standard'}}},'openai-responses').supported,false);
 for(const model of [{...tested,id:'not-gpt-5.4'},{...tested,id:'claude-gpt-fast'},{...tested,id:'gpt-'},{...tested,id:'gpt-4o/claude'},{...tested,api:'anthropic-messages'}])assert.equal(tier.capability(model,'openai-responses').supported,false);
 assert.equal(tier.capability(tested,'openai-codex-responses').supported,false,'untested runtime protocol must not be guessed');
});
test('gateway wire override retains unrelated metadata without fabricating user-tested verification',()=>{
 const f=fixture();f.add('prov-api-select','select').value='openai-responses';
 f.add('prov-models-chips');
 const controller=new f.context.window.BotsTeamSettings({language:()=> 'en'});
 controller.catalog=[JSON.parse(JSON.stringify(tested))];controller.models=[JSON.parse(JSON.stringify(tested))];
 const parent=new f.Element();controller.renderModelFields(controller.catalog[0],parent);
 const select=parent.querySelectorAll().find(e=>e.dataset.modelField==='serviceTier');assert.ok(select);assert.equal(select.disabled,false);
 assert.match(parent.textContent,/gateway override/);select.value='priority';select.listeners.change();
 assert.equal(controller.models[0].botsteam.serviceTier.mode,'priority');assert.equal(controller.models[0].botsteam.serviceTier.verification,undefined);
 assert.equal(controller.models[0].botsteam.thinkingLevel,'high');assert.equal(controller.models[0].botsteam.future,true);assert.equal(controller.models[0].compat.supportsDeveloperRole,false);
});
test('Bot settings offer only off/on; legacy auto and unsupported models stay standard', () => {
 const f=fixture(),parent=new f.Element();parent.appendChild(f.add('cfg-model-context-tip'));
 let select=f.tier.renderBot({id:'claude-3-5-sonnet'},'anthropic-messages',true,'auto');
 assert.equal(select.value,'default');assert.equal(select.children.find(e=>e.value==='fast').disabled,true);
 assert.equal(select.children.find(e=>e.value==='default').disabled,false,'off must clear stale Fast on any model');
 select=f.tier.renderBot({id:'gpt-5.4'},'openai-responses',true,'auto');
 assert.equal(select.value,'default');assert.equal(select.children.find(e=>e.value==='fast').disabled,false);
 assert.deepEqual(Array.from(select.children,e=>e.value),['default','fast']);
 for(const value of ['',undefined,'default'])assert.equal(f.tier.renderBot(tested,'openai-responses',true,value).value,'default');
 select=f.tier.renderBot(tested,'openai-responses',true,'fast');assert.equal(select.value,'fast');
 select=f.tier.renderBot({id:'gpt-5.4',botsteam:{serviceTier:{mode:'standard'}}},'openai-responses',true,'fast');
 assert.equal(select.value,'default');assert.equal(select.children.find(e=>e.value==='fast').disabled,true);
 assert.match(f.document.getElementById('cfg-service-tier-hint').textContent,/cost extra.*provider may ignore or fall back.*subsequent Runs/);
 assert.doesNotMatch(select.textContent,/auto|inherit|unknown/i);
 assert.equal(f.tier.renderBot(tested,'openai-responses',false,'auto',true).disabled,true);
});
test('composer lightning directly saves off/on for the selected Bot without a popup or changing model/thinking',async()=>{
 const f=fixture(),employee={id:'bot_a',provider_id:'p',model_id:'gpt-5.4',thinking_level:'high',service_tier:'fast',instructions:'unchanged'},saved=[];
 const controller=new f.context.window.BotsTeamComposer({language:()=> 'en',employee:()=>employee,model:()=>tested,providers:()=>[{id:'p',api:'openai-responses'}],saveServiceTier:async(e,value)=>{saved.push({id:e.id,service_tier:value});e.service_tier=value;},notice:message=>assert.fail(message)});
 const button=controller.createFastButton();controller.refresh=()=>controller.refreshFast(employee,tested);controller.close=()=>{};controller.toggle=()=>assert.fail('Fast must not open the popover');controller.refresh();
 assert.equal(button.attrs['aria-pressed'],'true');assert.equal(button.attrs['aria-controls'],undefined);assert.equal(controller.renderFast,undefined);
 await button.listeners.click();assert.equal(button.attrs['aria-pressed'],'false');await button.listeners.click();assert.equal(button.attrs['aria-pressed'],'true');
 assert.deepEqual(saved,[{id:'bot_a',service_tier:'default'},{id:'bot_a',service_tier:'fast'}]);assert.equal(employee.thinking_level,'high');assert.equal(employee.model_id,'gpt-5.4');assert.equal(employee.instructions,'unchanged');
 assert.match(button.title,/click to turn off.*may cost extra.*provider/);assert.equal(button.textContent,'');
});
test('Run mode is Standard when off and Fast requested when on, with no tier counters or acceleration claim',()=>{
 const {tier}=fixture();let runs;
 const event=(run,type,data)=>{runs=tier.ingest(runs,{run_id:run,type,payload:JSON.stringify(data)});};
 event('r1','service_tier_config',{preference:'fast',wire:'fast',model_id:'gpt-5.4'});
 assert.equal(tier.runLabel(runs.r1,true),'Fast requested');assert.equal(tier.runLabel(runs.r1,false),'Fast 请求');
 for(const [call,phase,actual]of[[1,'confirmed','fast'],[2,'fallback','default'],[3,'unknown','']])event('r1',`service_tier_${phase}`,{call,phase,requested:'fast',actual});
 event('r1','service_tier_unknown',{call:129,phase:'unknown',requested:'fast'});
 assert.equal(tier.runLabel(runs.r1,true),'Fast requested','mixed evidence must not become provider-confirmed Fast');
 for(const [id,config]of[
  ['legacy-default',{preference:'default',model_id:'gpt-5.4'}],
  ['unset-off',{wire:'default',model_id:'gpt-5.4'}],
  ['off',{preference:'default',wire:'default',model_id:'gpt-5.4'}],
  ['auto-off',{preference:'auto',wire:'default',model_id:'gpt-5.4'}],
  ['unsupported',{preference:'default',model_id:'claude-sonnet'}],
  ['unsupported-protocol',{preference:'default',model_id:'gpt-5.4',capability:{eligible:false}}]
 ]){
  event(id,'service_tier_config',config);
  event(id,'service_tier_confirmed',{call:1,phase:'confirmed',requested:'default',actual:'fast'});
  assert.equal(tier.runLabel(runs[id],true),'Standard');assert.equal(tier.runLabel(runs[id],false),'普通');
 }
 event('priority','service_tier_config',{preference:'fast',wire:'priority',model_id:'gateway/gpt-custom'});
 assert.equal(tier.runLabel(runs.priority,true),'Fast requested');
 assert.equal(tier.runLabel({config:{preference:'fast',wire:'default',model_id:'gpt-5.4'}},true),'Standard','frozen wire takes precedence over a preference');
 assert.equal(tier.runLabel({config:{preference:'fast',model_id:'gpt-5.4'}},true),'Fast requested','legacy config remains readable');
 assert.equal(tier.runLabel(undefined,true),'');assert.equal(tier.runLabel({calls:{}},true),'','old Runs without a config are not relabeled');
 for(const run of Object.values(runs))assert.doesNotMatch(tier.runLabel(run,true),/\d|unknown|fallback|confirmed|auto/i);
});
test('historical Auto/empty without a frozen wire stays unlabeled, never rewritten as Standard',()=>{
 const {tier}=fixture();
 for(const preference of ['auto','',undefined])for(const wire of ['',undefined]){
  const config={preference,wire,model_id:'gpt-5.4'},run={config,calls:{1:{phase:'confirmed',requested:'fast',actual:'fast'}}},before=JSON.stringify(run);
  assert.equal(tier.runLabel(run,true),'');assert.equal(tier.runLabel(run,false),'');
  assert.equal(JSON.stringify(run),before,'label rendering cannot migrate preferences or evidence');
  assert.equal(tier.runLabel({config:{...config,wire:'default'}},true),'Standard','new off Runs have an explicit default wire');
  assert.equal(tier.runLabel({config:{...config,wire:'fast'}},true),'Fast requested','a frozen Fast request is readable even for old Auto');
 }
 assert.equal(tier.runLabel({config:{preference:'default',model_id:'gpt-5.4'}},false),'普通','legacy explicit default is not ambiguous');
 assert.equal(tier.runLabel({config:{preference:'fast',model_id:'gpt-5.4',capability:{eligible:true}}},true),'Fast requested');
});
test('real extension overrides inherited tiers without changing model/reasoning; HTTP success is not confirmation',async t=>{
 const ts=require('typescript');
 const source=ts.transpileModule(fs.readFileSync(path.join(root,'resources/extensions/control.ts'),'utf8'),{compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022}}).outputText;
 // File execution is covered by bundled Pi integration; this VM isolates provider hooks.
 const nativeFileTool=()=>({label:'file fixture',description:'file fixture',parameters:{},execute(){throw new Error('file execution is outside this provider-hook fixture');}});
 const requireNative=name=>{assert.equal(name,'@earendil-works/pi-coding-agent');return {createWriteTool:nativeFileTool,createEditTool:nativeFileTool};};
 for(const requested of ['fast','priority','default'])await t.test(requested,async()=>{
  const hooks=new Map(),posts=[];
  const context={exports:{},require:requireNative,process:{cwd:()=>root,env:{BOTSTEAM_BRIDGE_URL:'http://127.0.0.1/runtime',BOTSTEAM_RUN_TOKEN:'fixture',BOTSTEAM_SERVICE_TIER:requested,BOTSTEAM_SERVICE_TIER_PROVIDER:'p',BOTSTEAM_SERVICE_TIER_MODEL:'gpt-5.4',BOTSTEAM_CACHE_KEY:'stable-cache'}},AbortSignal,fetch:async(url,req)=>{posts.push({url,data:JSON.parse(req.body)});return {ok:true,status:200};}};vm.createContext(context);vm.runInContext(source,context);
  const pi={on(name,fn){const list=hooks.get(name)||[];list.push(fn);hooks.set(name,list);},registerTool(){}};await context.exports.default(pi);
  const original={model:'gpt-5.4',service_tier:'priority',prompt_cache_key:'old-run-key',reasoning:{effort:'high'},messages:[{role:'system',content:'system fixture'},{role:'user',content:'history fixture'}],tools:[{function:{name:'tool_fixture'}}]};let payload=original;
  for(const hook of hooks.get('before_provider_request'))payload=(await hook({payload},{model:{provider:'p',id:'gpt-5.4',api:'openai-responses'}}))||payload;
  assert.equal(payload.service_tier,requested);assert.equal(payload.prompt_cache_key,'stable-cache');assert.equal(original.service_tier,'priority');
  for(const key of ['model','reasoning','messages','tools'])assert.equal(payload[key],original[key],key+' changed');
  for(const hook of hooks.get('turn_end'))await hook({});assert.deepEqual(posts.map(p=>p.data.phase),['requested','unknown']);
  assert.deepEqual(Object.keys(posts[0].data).sort(),['call','phase','requested']);assert.ok(posts.every(p=>p.data.requested===requested));assert.ok(!JSON.stringify(posts).includes('system fixture'));assert.ok(!JSON.stringify(posts).includes('history fixture'));
 });
});

test('unlisted prefixed GPT toggles directly; unsupported models can only clear a stale Fast preference',async()=>{
 const f=fixture(),employee={id:'bot_a',provider_id:'p',model_id:'cpa/gpt-custom',service_tier:'auto',thinking_level:'xhigh'},saved=[],notices=[];
 const controller=new f.context.window.BotsTeamComposer({language:()=> 'en',employee:()=>employee,model:()=>undefined,providers:()=>[{id:'p',api:'openai-responses'}],saveServiceTier:async(emp,value)=>{saved.push([emp.id,value]);emp.service_tier=value;},notice:m=>notices.push(m)});
 const button=controller.createFastButton();controller.refresh=()=>controller.refreshFast(employee);controller.close=()=>{};controller.refresh();
 assert.equal(button.attrs['aria-pressed'],'false');
 for(const value of ['fast','default']){assert.equal(button.disabled,false);await button.listeners.click();assert.equal(employee.service_tier,value);}
 assert.deepEqual(saved,[['bot_a','fast'],['bot_a','default']]);assert.equal(employee.thinking_level,'xhigh');assert.deepEqual(notices,[]);
 employee.model_id='claude-sonnet';employee.service_tier='fast';controller.refresh();
 assert.equal(button.disabled,false);assert.equal(button.dataset.state,'unavailable');assert.match(button.title,/turn off the saved Fast/);
 await button.listeners.click();assert.equal(employee.service_tier,'default');assert.equal(button.disabled,true);
 await button.listeners.click();assert.equal(saved.length,3,'disabled unsupported models cannot enable Fast');
});

test('Fast save failures keep the preference, clear busy and allow an explicit retry',async()=>{
 const f=fixture(),employee={id:'a',provider_id:'p',model_id:'gpt-4o',service_tier:'default'},notices=[];let fail=true;
 const c=new f.context.window.BotsTeamComposer({language:()=> 'en',employee:()=>employee,providers:()=>[{id:'p',api:'openai-responses'}],saveServiceTier:async(emp,v)=>{if(fail)throw new Error('save failed');emp.service_tier=v;},notice:m=>notices.push(m)});
 const button=c.createFastButton();c.refresh=()=>c.refreshFast(employee);c.close=()=>{};c.refresh();
 await button.listeners.click();assert.equal(c.busy,false);assert.equal(employee.service_tier,'default');assert.equal(button.attrs['aria-pressed'],'false');assert.equal(button.disabled,false);assert.deepEqual(notices,['save failed']);
 fail=false;await button.listeners.click();assert.equal(employee.service_tier,'fast');assert.equal(button.attrs['aria-pressed'],'true');
});

test('composer coalesces rapid clicks and lights only after the saved state is confirmed',async()=>{
 const f=fixture(),employee={id:'a',provider_id:'p',model_id:'gpt-4o',service_tier:'default'};let release,writes=0;
 const c=new f.context.window.BotsTeamComposer({language:()=> 'en',employee:()=>employee,providers:()=>[{id:'p',api:'openai-responses'}],saveServiceTier:async(emp,value)=>{writes++;await new Promise(resolve=>{release=resolve;});emp.service_tier=value;},notice:m=>assert.fail(m)});
 const button=c.createFastButton();c.refresh=()=>c.refreshFast(employee);c.close=()=>{};c.refresh();
 const pending=button.listeners.click();await button.listeners.click();assert.equal(writes,1);assert.equal(button.disabled,true);assert.equal(button.attrs['aria-pressed'],'false');
 release();await pending;assert.equal(button.disabled,false);assert.equal(button.attrs['aria-pressed'],'true');
});

test('Fast control is icon-only, accessible and binary even for old auto/empty preferences',()=>{
 const f=fixture(),employee={id:'a',provider_id:'p',model_id:'cpa/gpt-custom',service_tier:'auto'};
 const c=new f.context.window.BotsTeamComposer({language:()=> 'en',providers:()=>[{id:'p',api:'openai-responses'}]});
 const button=c.createFastButton();
 assert.equal(button.textContent,'');assert.equal(button.children[0].tagName,'SVG');
 assert.equal(button.children[0].attrs['aria-hidden'],'true');assert.ok(button.children[0].children[0].attrs.d);
 for(const preference of ['fast','default','auto','',undefined]){
  employee.service_tier=preference;c.refreshFast(employee,{id:employee.model_id});
  assert.equal(button.dataset.state,preference==='fast'?'fast':'default');assert.equal(button.attrs['aria-pressed'],String(preference==='fast'));
  assert.match(button.attrs['aria-label'],preference==='fast'?/Fast mode: On/:/Fast mode: Off/);
  assert.match(button.title,/Actual acceleration depends on the provider/);assert.doesNotMatch(button.title,/auto|inherit|unknown/i);assert.equal(button.disabled,false);assert.equal(button.textContent,'');
 }
 c.busy=true;c.refreshFast(employee,{id:employee.model_id});assert.equal(button.disabled,true);
 c.busy=false;c.refreshFast(employee,{id:employee.model_id},true);assert.equal(button.disabled,true);
 c.refreshFast(employee,{id:'claude-sonnet'});assert.equal(button.dataset.state,'unavailable');assert.equal(button.disabled,true,'unsupported off state cannot be switched on');
 assert.equal(button.attrs['aria-pressed'],'false');assert.match(button.title,/unavailable/);
 employee.service_tier='fast';c.refreshFast(employee,{id:'claude-sonnet'});assert.equal(button.disabled,false,'a stale preference can still be turned off');assert.equal(button.attrs['aria-pressed'],'true');
});
