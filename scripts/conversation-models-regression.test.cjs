'use strict';
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const selection={provider_id:'chat',model_id:'chat-model',thinking_level:'high'};
function fixture(){
  let project={id:'A'},handler;
  const calls=[],notices=[],selected=[];
  const context={window:{},document:{createElement:()=>({})},localStorage:{getItem:()=>null,setItem(){}},setTimeout(){}};
  vm.createContext(context);
  for(const name of ['employee-targets.js','conversations.js','composer.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',name),'utf8'),context);
  const c=new context.window.BotsTeamConversations({project:()=>project,language:()=> 'en',onSelect:id=>selected.push(id),notice:message=>notices.push(message),rerender(){},api:async(url,options)=>{
    calls.push({url,options});return handler(url,options);
  }});
  c.scope='A';c.selected='a';c.list=[{id:'a',project_id:'A',model_revision:0},{id:'b',project_id:'A',model_revision:0}];
  handler=async(url,options)=>({ok:true,json:async()=>options?{...c.current(),model_revision:options.body.revision+1,model_overrides:options.body.selection?{leader:options.body.selection}:{}}:url.includes('archived=1')?[]:c.list});
  return {c,context,calls,notices,selected,setProject:p=>{project=p;},setHandler:fn=>{handler=fn;}};
}

test('model/reasoning overrides and reset affect only one conversation, not the global Bot',async()=>{
  const f=fixture(),global={id:'leader',provider_id:'default',model_id:'global',thinking_level:'medium',instructions:'keep',auto_compact:true,compact_threshold:81};
  await f.c.saveModel('leader',selection);
  assert.equal(f.calls[0].url,'/api/conversations/a/model');
  assert.equal(f.calls[0].options.body.revision,0);
  assert.equal(f.c.modelEmployee(global).model_id,'chat-model');
  assert.equal(f.c.modelEmployee(global).instructions,'keep');assert.equal(f.c.modelEmployee(global).compact_threshold,81);
  assert.equal(global.model_id,'global');assert.equal(global.thinking_level,'medium');
  f.c.select('b');assert.equal(f.c.modelEmployee(global).model_id,'global');
  f.c.select('a');assert.equal(f.c.modelEmployee(global).thinking_level,'high');
  await f.c.saveModel('leader',null);assert.equal(f.calls.at(-1).options.body.revision,1);assert.equal(f.calls.at(-1).options.body.selection,null);
  assert.equal(f.c.modelEmployee(global).model_id,'global');assert.ok(f.calls.every(call=>!call.url.includes('/employees')));
});

test('failed or unacknowledged model saves do not optimistically change the selected model or replay writes',async()=>{
  const f=fixture();f.setHandler(async(url,options)=>options?{ok:false,status:409,json:async()=>({error:'revision conflict'})}:{ok:true,json:async()=>url.includes('archived=1')?[]:f.c.list});
  await assert.rejects(f.c.saveModel('leader',selection),/revision conflict/);
  assert.equal(f.c.modelSelection('leader'),undefined);assert.equal(f.calls.filter(call=>call.options?.method==='POST').length,1);assert.equal(f.c.busy,false);
});

test('duplicate model saves are rejected and a late same-project response cannot navigate into the old conversation',async()=>{
  const f=fixture();let finish;
  f.setHandler(()=>new Promise(resolve=>{finish=resolve;}));
  const saving=f.c.saveModel('leader',selection);
  await assert.rejects(f.c.saveModel('leader',selection),/busy/);assert.equal(f.calls.length,1);
  f.c.select('b');finish({ok:true,json:async()=>({id:'a',project_id:'A',model_revision:1,model_overrides:{leader:selection}})});
  assert.equal(await saving,false);assert.equal(f.c.selected,'b');assert.equal(f.c.modelSelection('leader'),undefined);
  f.c.select('a');assert.equal(f.c.modelSelection('leader').model_id,'chat-model');
});

test('late cross-project model saves cannot overwrite the new project state',async()=>{
  const f=fixture();let finish;
  f.setHandler(()=>new Promise(resolve=>{finish=resolve;}));const saving=f.c.saveModel('leader',selection);
  f.setProject({id:'B'});f.c.reset();f.c.list=[{id:'b-thread',project_id:'B'}];f.c.selected='b-thread';
  finish({ok:true,json:async()=>({id:'a',project_id:'A',model_revision:1,model_overrides:{leader:selection}})});
  assert.equal(await saving,false);assert.equal(f.c.selected,'b-thread');assert.equal(f.c.modelSelection('leader'),undefined);assert.equal(f.calls.length,1);
});

test('choosing a model before the first message creates a conversation before saving its override',async()=>{
  const f=fixture();f.c.selected='';f.c.list=[];
  f.setHandler(async(url,options)=>({ok:true,json:async()=>url==='/api/conversations'?{id:'first',project_id:'A',model_revision:0}:{id:'first',project_id:'A',model_revision:1,model_overrides:{leader:options.body.selection}}}));
  assert.equal(await f.c.saveModel('leader',selection),true);assert.equal(f.c.selected,'first');assert.equal(f.calls[0].url,'/api/conversations');assert.equal(f.calls[1].url,'/api/conversations/first/model');
});

test('composer resolves the scoped model and a late save cannot close the new conversation popover',async()=>{
  const f=fixture(),global={id:'leader',provider_id:'global',model_id:'global',thinking_level:'high'};
  f.c.list[0].model_overrides={leader:selection};
  let finish;const calls=[],notices=[];
  f.context.window.BotsTeamModelCapabilities={supported:()=>['off','medium','high'],defaultThinking:()=> 'medium'};
  const composer=new f.context.window.BotsTeamComposer({employee:()=>global,conversations:()=>f.c,language:()=> 'en',saveModel:(...args)=>{calls.push(args);return new Promise(resolve=>{finish=resolve;});},notice:message=>notices.push(message)});
  assert.equal(composer.employee().model_id,'chat-model');assert.equal(global.model_id,'global');
  composer.scope='A:a';composer.kind='model';composer.refresh=()=>{};composer.el=()=>({querySelectorAll:()=>[]});let closed=0;composer.close=()=>{closed++;};
  const saving=composer.saveModel(composer.employee(),'chat',{id:'chat-model'},'high');
  composer.scope='A:b';composer.kind='reasoning';finish();await saving;
  assert.equal(calls[0][3],'high');assert.equal(closed,0);assert.equal(composer.kind,'reasoning');assert.equal(notices.length,0);
});

test('project composer callback writes the conversation API before any global profile branch',()=>{
  const app=fs.readFileSync(path.join(__dirname,'../web/app.js'),'utf8');
  const callback=app.slice(app.indexOf('saveModel: async (employee,provider,model,thinking)'));
  assert.match(callback,/if\(currentView\.type===\"project\"\)\{await conversationsUI\.saveModel\(employee\.id,[^\n]+return;\}/);
  assert.match(app,/const employee = composerControls\?\.employee\(\)/,'context capacity uses the same scoped employee');
});

test('a delayed model acknowledgement cannot roll back a newer revision loaded from another client',async()=>{
  const f=fixture();let finish;
  f.setHandler(()=>new Promise(resolve=>{finish=resolve;}));const saving=f.c.saveModel('leader',selection);
  f.c.list[0]={id:'a',project_id:'A',model_revision:2,model_overrides:{leader:{...selection,model_id:'newer-model'}}};
  finish({ok:true,json:async()=>({id:'a',project_id:'A',model_revision:1,model_overrides:{leader:selection}})});
  await saving;assert.equal(f.c.current().model_revision,2);assert.equal(f.c.modelSelection('leader').model_id,'newer-model');
});

test('composer popover scope includes the navigation generation for A-B-A isolation',()=>{
  const source=fs.readFileSync(path.join(__dirname,'../web/composer.js'),'utf8');
  assert.match(source,/conversation\?\.navigation\|\|0/);
});

test('a conversation override cannot revive a disabled Bot; the model chip opens that member in Settings',async()=>{
  const f=fixture(), global={id:'leader',enabled:false,provider_id:'saved',model_id:'old'};
  f.c.list[0].model_overrides={leader:selection}; const settings=[];
  const composer=new f.context.window.BotsTeamComposer({employee:()=>global,conversations:()=>f.c,openSettings:(...args)=>settings.push(args),saveModel:()=>assert.fail('must not write a model override')});
  composer.close=()=>{}; assert.equal(composer.employee().model_id,'chat-model'); composer.toggle('model');
  assert.deepEqual(settings,[['bots','leader']]); await composer.saveModel(composer.employee(),'chat',{id:'chat-model'},'high'); assert.equal(f.calls.length,0);
});
