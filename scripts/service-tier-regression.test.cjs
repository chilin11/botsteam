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
test('Bot settings preserve explicit off and disable unsupported Fast without auto-enabling it', () => {
 const f=fixture(),parent=new f.Element();parent.appendChild(f.add('cfg-model-context-tip'));
 let select=f.tier.renderBot({id:'claude-3-5-sonnet'},'anthropic-messages',true,'auto');
 assert.equal(select.value,'auto');assert.equal(select.children.find(e=>e.value==='fast').disabled,true);
 select=f.tier.renderBot({id:'gpt-5.4'},'openai-responses',true,'auto');
 assert.equal(select.value,'auto');assert.equal(select.children.find(e=>e.value==='fast').disabled,false);
 select=f.tier.renderBot(tested,'openai-responses',true,'default');assert.equal(select.value,'default');assert.equal(select.children.find(e=>e.value==='fast').disabled,false);
 assert.match(f.document.getElementById('cfg-service-tier-hint').textContent,/cost extra.*unknown.*subsequent Runs/);
});
test('composer Fast saves only the selected Bot preference; off is default, not auto/model/thinking change',async()=>{
 const f=fixture();f.add('composer-popover-body');
 const employee={id:'bot_a',provider_id:'p',model_id:'gpt-5.4',thinking_level:'high',service_tier:'fast',instructions:'unchanged'};const saved=[];
 const controller=new f.context.window.BotsTeamComposer({language:()=> 'en',employee:()=>employee,model:()=>tested,providers:()=>[{id:'p',api:'openai-responses'}],saveServiceTier:async(e,value)=>{saved.push({id:e.id,service_tier:value});},notice:message=>assert.fail(message)});
 controller.refresh=()=>{};controller.close=()=>{};controller.renderFast();
 const body=f.document.getElementById('composer-popover-body'),off=body.children.find(e=>e.dataset.serviceTier==='default');await off.listeners.click();
 assert.deepEqual(saved,[{id:'bot_a',service_tier:'default'}]);assert.equal(employee.thinking_level,'high');assert.equal(employee.model_id,'gpt-5.4');assert.equal(employee.instructions,'unchanged');
 assert.match(body.textContent,/cost extra.*unknown.*subsequent Runs/);
});
test('Run projection never promotes mixed/fallback/unknown calls into an all-Fast badge',()=>{
 const {tier}=fixture();let runs;
 const event=(run,type,data)=>{runs=tier.ingest(runs,{run_id:run,type,payload:JSON.stringify(data)});};
 event('r1','service_tier_config',{preference:'fast',wire:'fast',model_id:'gpt-5.4'});
 for(const [call,phase,actual]of[[1,'confirmed','fast'],[2,'fallback','default'],[3,'unknown','']])event('r1',`service_tier_${phase}`,{call,phase,requested:'fast',actual});
 event('r2','service_tier_config',{preference:'auto',model_id:'gpt-5.4'});
 assert.match(tier.runLabel(runs.r1,true),/Fast 1 \/ standard 0 \/ fallback 1 \/ unknown 1/);
 assert.match(tier.runLabel(runs.r2,true),/requested auto.*Fast 0.*unknown 1/);
 event('r1','service_tier_unknown',{call:129,phase:'unknown',requested:'fast'});assert.match(tier.runLabel(runs.r1,true),/unknown 2/);
});
test('real extension changes only service_tier and existing cache key; HTTP success alone stays unknown',async()=>{
 const ts=require('typescript'),hooks=new Map(),posts=[];
 const source=ts.transpileModule(fs.readFileSync(path.join(root,'resources/extensions/control.ts'),'utf8'),{compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022}}).outputText;
 // File execution is covered by bundled Pi integration; this VM isolates provider hooks.
 const nativeFileTool=()=>({label:'file fixture',description:'file fixture',parameters:{},execute(){throw new Error('file execution is outside this provider-hook fixture');}});
 const requireNative=name=>{assert.equal(name,'@earendil-works/pi-coding-agent');return {createWriteTool:nativeFileTool,createEditTool:nativeFileTool};};
 const context={exports:{},require:requireNative,process:{cwd:()=>root,env:{BOTSTEAM_BRIDGE_URL:'http://127.0.0.1/runtime',BOTSTEAM_RUN_TOKEN:'fixture',BOTSTEAM_SERVICE_TIER:'fast',BOTSTEAM_SERVICE_TIER_PROVIDER:'p',BOTSTEAM_SERVICE_TIER_MODEL:'gpt-5.4',BOTSTEAM_CACHE_KEY:'stable-cache'}},AbortSignal,fetch:async(url,req)=>{posts.push({url,data:JSON.parse(req.body)});return {ok:true,status:200};}};vm.createContext(context);vm.runInContext(source,context);
 const pi={on(name,fn){const list=hooks.get(name)||[];list.push(fn);hooks.set(name,list);},registerTool(){}};await context.exports.default(pi);
 const original={model:'gpt-5.4',prompt_cache_key:'old-run-key',reasoning:{effort:'high'},messages:[{role:'system',content:'system fixture'},{role:'user',content:'history fixture'}],tools:[{function:{name:'tool_fixture'}}]};let payload=original;
 for(const hook of hooks.get('before_provider_request'))payload=(await hook({payload},{model:{provider:'p',id:'gpt-5.4',api:'openai-responses'}}))||payload;
 assert.equal(payload.service_tier,'fast');assert.equal(payload.prompt_cache_key,'stable-cache');
 for(const key of ['model','reasoning','messages','tools'])assert.equal(payload[key],original[key],key+' changed');
 for(const hook of hooks.get('turn_end'))await hook({});assert.deepEqual(posts.map(p=>p.data.phase),['requested','unknown']);
 assert.deepEqual(Object.keys(posts[0].data).sort(),['call','phase','requested']);assert.ok(!JSON.stringify(posts).includes('system fixture'));assert.ok(!JSON.stringify(posts).includes('history fixture'));
});

test('unlisted prefixed GPT can turn Fast on/off/auto; unsupported model can clear a stale preference',async()=>{
 const f=fixture(),body=f.add('composer-popover-body');
 const employee={id:'bot_a',provider_id:'p',model_id:'cpa/gpt-custom',service_tier:'auto',thinking_level:'xhigh'};
 const saved=[],notices=[];
 const controller=new f.context.window.BotsTeamComposer({language:()=> 'en',employee:()=>employee,model:()=>undefined,providers:()=>[{id:'p',api:'openai-responses'}],saveServiceTier:async(emp,value)=>{saved.push([emp.id,value]);emp.service_tier=value;},notice:m=>notices.push(m)});
 controller.refresh=()=>{};controller.close=()=>{};
 for(const value of ['fast','default','auto']){
   controller.renderFast();const choice=body.children.find(e=>e.dataset.serviceTier===value);
   assert.equal(choice.disabled,false);await choice.listeners.click();assert.equal(employee.service_tier,value);
 }
 assert.deepEqual(saved,[['bot_a','fast'],['bot_a','default'],['bot_a','auto']]);
 assert.equal(employee.thinking_level,'xhigh');
 assert.match(body.textContent,/unverified/);assert.deepEqual(notices,[]);
 employee.model_id='claude-sonnet';employee.service_tier='fast';controller.renderFast();
 assert.equal(body.children.find(e=>e.dataset.serviceTier==='fast').disabled,true);
 const reset=body.children.find(e=>e.dataset.serviceTier==='auto');assert.equal(reset.disabled,false);
 await reset.listeners.click();assert.equal(employee.service_tier,'auto');
});

test('Fast save failures keep the preference, clear busy and allow retry',async()=>{
 const f=fixture(),body=f.add('composer-popover-body');
 const employee={id:'a',provider_id:'p',model_id:'gpt-4o',service_tier:'default'},notices=[];
 let fail=true;
 const c=new f.context.window.BotsTeamComposer({language:()=> 'en',employee:()=>employee,model:()=>({id:employee.model_id}),providers:()=>[{id:'p',api:'openai-responses'}],saveServiceTier:async(emp,v)=>{if(fail)throw new Error('save failed');emp.service_tier=v;},notice:m=>notices.push(m)});
 c.refresh=()=>{};c.close=()=>{};c.kind='fast';c.renderFast();
 await body.children.find(e=>e.dataset.serviceTier==='fast').listeners.click();
 assert.equal(c.busy,false);assert.equal(employee.service_tier,'default');assert.deepEqual(notices,['save failed']);
 fail=false;await body.children.find(e=>e.dataset.serviceTier==='fast').listeners.click();
 assert.equal(employee.service_tier,'fast');
});

test('Fast control is an icon-only lightning with accessible per-Bot on/off/auto state',()=>{
 const f=fixture(),employee={id:'a',provider_id:'p',model_id:'cpa/gpt-custom',service_tier:'auto'};
 const c=new f.context.window.BotsTeamComposer({language:()=> 'en',providers:()=>[{id:'p',api:'openai-responses'}]});
 const button=c.createFastButton();
 assert.equal(button.textContent,'');assert.equal(button.children[0].tagName,'SVG');
 assert.equal(button.children[0].attrs['aria-hidden'],'true');assert.ok(button.children[0].children[0].attrs.d);
 for(const state of ['fast','default','auto']){
  employee.service_tier=state;c.refreshFast(employee,{id:employee.model_id});
  assert.equal(button.dataset.state,state);assert.equal(button.attrs['aria-pressed'],String(state==='fast'));
  assert.match(button.attrs['aria-label'],/^GPT Fast/);assert.match(button.title,/support unverified/);assert.equal(button.disabled,false);assert.equal(button.textContent,'');
 }
 c.busy=true;c.refreshFast(employee,{id:employee.model_id});assert.equal(button.disabled,true);
 c.busy=false;c.refreshFast(employee,{id:'claude-sonnet'});assert.equal(button.dataset.state,'unavailable');assert.equal(button.disabled,false,'keep the explanation and Auto reset accessible');
 assert.equal(button.attrs['aria-pressed'],'false');assert.match(button.attrs['aria-label'],/Unavailable/);
});
