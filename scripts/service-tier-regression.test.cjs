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
 const document={createElement:tag=>new Element(tag),getElementById:id=>elements.get(id)||null};
 const add=(id,tag='div')=>{const e=new Element(tag);e.id=id;return e;};
 const context={window:{},document,URL,localStorage:{getItem(){return null;},setItem(){}},confirm:()=>true};vm.createContext(context);
 for(const file of ['settings.js','composer.js'])vm.runInContext(fs.readFileSync(path.join(root,'web',file),'utf8'),context);
 return {context,document,add,Element,tier:context.window.BotsTeamServiceTier};
}
const tested={id:'gpt-5.4',botsteam:{serviceTier:{mode:'fast',verification:'user-tested'},thinkingLevel:'high',future:true},reasoning:true,compat:{supportsDeveloperRole:false}};
test('Fast eligibility requires exact GPT family, supported protocol AND explicit tested capability',()=>{
 const {tier}=fixture();
 assert.equal(tier.capability({id:'gpt-5.4'},'openai-responses').state,'unverified');
 assert.equal(tier.capability(tested,'openai-responses').supported,true);
 for(const model of [{...tested,id:'not-gpt-5.4'},{...tested,id:'claude-gpt-fast'},{...tested,api:'anthropic-messages'}])assert.equal(tier.capability(model,'openai-responses').supported,false);
 assert.equal(tier.capability(tested,'openai-codex-responses').supported,false,'untested runtime protocol must not be guessed');
 assert.equal(tier.capability({...tested,botsteam:{serviceTier:{mode:'fast'}}},'openai-responses').supported,false);
});
test('per-model editor retains unrelated metadata and labels declarations as user-tested, never official verification',()=>{
 const f=fixture();f.add('prov-api-select','select').value='openai-responses';
 f.add('prov-models-chips');
 const controller=new f.context.window.BotsTeamSettings({language:()=> 'en'});
 controller.catalog=[JSON.parse(JSON.stringify(tested))];controller.models=[JSON.parse(JSON.stringify(tested))];
 const parent=new f.Element();controller.renderModelFields(controller.catalog[0],parent);
 const select=parent.querySelectorAll().find(e=>e.dataset.modelField==='serviceTier');assert.ok(select);assert.equal(select.disabled,false);
 assert.match(parent.textContent,/user declaration/);select.value='priority';select.listeners.change();
 assert.equal(controller.models[0].botsteam.serviceTier.mode,'priority');assert.equal(controller.models[0].botsteam.serviceTier.verification,'user-tested');
 assert.equal(controller.models[0].botsteam.thinkingLevel,'high');assert.equal(controller.models[0].botsteam.future,true);assert.equal(controller.models[0].compat.supportsDeveloperRole,false);
});
test('Bot settings preserve explicit off and disable unsupported Fast without auto-enabling it',()=>{
 const f=fixture(),parent=new f.Element();parent.appendChild(f.add('cfg-model-context-tip'));
 let select=f.tier.renderBot({id:'gpt-5.4'},'openai-responses',true,'auto');
 assert.equal(select.value,'auto');assert.equal(select.children.find(e=>e.value==='fast').disabled,true);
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
 const context={exports:{},process:{env:{BOTSTEAM_BRIDGE_URL:'http://127.0.0.1/runtime',BOTSTEAM_RUN_TOKEN:'fixture',BOTSTEAM_SERVICE_TIER:'fast',BOTSTEAM_SERVICE_TIER_PROVIDER:'p',BOTSTEAM_SERVICE_TIER_MODEL:'gpt-5.4',BOTSTEAM_CACHE_KEY:'stable-cache'}},AbortSignal,fetch:async(url,req)=>{posts.push({url,data:JSON.parse(req.body)});return {ok:true,status:200};}};vm.createContext(context);vm.runInContext(source,context);
 const pi={on(name,fn){const list=hooks.get(name)||[];list.push(fn);hooks.set(name,list);},registerTool(){}};await context.exports.default(pi);
 const original={model:'gpt-5.4',prompt_cache_key:'old-run-key',reasoning:{effort:'high'},messages:[{role:'system',content:'system fixture'},{role:'user',content:'history fixture'}],tools:[{function:{name:'tool_fixture'}}]};let payload=original;
 for(const hook of hooks.get('before_provider_request'))payload=(await hook({payload},{model:{provider:'p',id:'gpt-5.4',api:'openai-responses'}}))||payload;
 assert.equal(payload.service_tier,'fast');assert.equal(payload.prompt_cache_key,'stable-cache');
 for(const key of ['model','reasoning','messages','tools'])assert.equal(payload[key],original[key],key+' changed');
 for(const hook of hooks.get('turn_end'))await hook({});assert.deepEqual(posts.map(p=>p.data.phase),['requested','unknown']);
 assert.deepEqual(Object.keys(posts[0].data).sort(),['call','phase','requested']);assert.ok(!JSON.stringify(posts).includes('system fixture'));assert.ok(!JSON.stringify(posts).includes('history fixture'));
});
