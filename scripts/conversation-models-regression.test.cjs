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
  assert.match(callback,/data\.thinking_level!==thinking/,'direct chat model change must confirm thinking_level readback');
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

// Real context controller, composer actions and conversation writer; only DOM,
// native Pi/HTTP and focus are fixtures. No model or paid request is made.
function switchFixture(realCapabilities=false) {
  const f=fixture(), nodes=new Map(), notices=[], writes=[];
  const element=()=>({children:[],style:{},classList:{toggle(){}},value:'',
    addEventListener(event,fn){this[event]=fn;},setAttribute(){},removeAttribute(){},focus(){this.focused=true;},
    appendChild(n){this.children.push(n);},append(...nodes){this.children.push(...nodes);},replaceChildren(...nodes){this.children=nodes;},querySelectorAll(){return [];}});
  f.context.document.createElement=element;
  const el=f.context.document.getElementById=id=>{if(!nodes.has(id))nodes.set(id,element());return nodes.get(id);};
  vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/context.js'),'utf8'),f.context);
  const member={id:'leader',provider_id:'p',model_id:'old',thinking_level:'off'},dest={id:'next',contextWindow:64000};
  const tasks=[{id:'root/A',assigned_employee_id:'leader',created_at:'1',status:'completed'}];
  const state={switchReady:true,enabled:true,tasks}, snapshot={contextUsage:{tokens:40000,contextWindow:200000}};
  const ok=data=>({ok:true,json:async()=>data}); let compact=()=>ok({tokensBefore:40000,estimatedTokensAfter:5000}), composer;
  const context=new f.context.window.BotsTeamContext.Context({language:()=> 'en',notice:msg=>notices.push(msg),onContextChange:()=>composer?.refreshSwitchChoice(),
    state:()=>({...state,scope:f.c.selected,navigation:f.c.navigation,modelRevision:f.c.current()?.model_revision,employee:f.c.modelEmployee(member)}),
    api:async(url,options)=>{if(!options)return ok({contextUsage:{tokens:null}});writes.push(url);assert.equal(options.method,'POST');return compact();}});
  if(realCapabilities) vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/settings.js'),'utf8'),f.context);
  else f.context.window.BotsTeamModelCapabilities={supported:()=>['off'],defaultThinking:()=> 'off'};
  composer=new f.context.window.BotsTeamComposer({employee:()=>member,conversations:()=>f.c,context:()=>context,providers:()=>[{id:'p',models:[dest,{id:'old'}]},{id:'antigravity-acp',kind:'acp'}],model:()=>({id:member.model_id}),language:()=> 'en',conversationScoped:()=>true,notice:msg=>notices.push(msg),
    saveModel:(e,p,m,t)=>{writes.push('model:'+f.c.selected);return f.c.saveModel(e.id,{provider_id:p,model_id:m.id,thinking_level:t});},resetModel:e=>f.c.saveModel(e.id,null)});
  composer.scope='A:a';composer.kind='model';composer.refresh=()=>{};composer.renderModels=()=>{};
  context.refresh();context.ingest(tasks[0].id,snapshot);
  const choose=(p='p',m=dest)=>composer.chooseModel(composer.employee(),p,m);
  return {...f,member,tasks,state,snapshot,context,composer,notices,writes,ok,choose,buttons:()=>el('composer-popover-body').children.slice(1),setCompact:fn=>compact=fn};
}

test('new Gemini chats default to Off or require an explicit supported choice before writing', async()=>{
  const f=switchFixture(true); f.state.switchReady=false;
  const flash={id:'google/gemini-flash',defaultThinkingLevel:'high',supportedThinkingLevels:['off','high']};
  await f.choose('p',flash); assert.equal(f.c.modelSelection('leader').thinking_level,'off');
  f.composer.kind='reasoning'; await f.composer.saveModel(f.composer.employee(),'p',flash,'high');
  f.composer.kind='model'; await f.choose('p',flash); assert.equal(f.c.modelSelection('leader').thinking_level,'high');
  const pro={id:'gemini-pro',defaultThinkingLevel:'low',supportedThinkingLevels:['low','high']};
  const before=f.calls.length; f.composer.kind='model'; f.choose('p',pro);
  assert.equal(f.calls.length,before); const buttons=f.buttons(); assert.equal(buttons[1].children[0].textContent,'High');
  await buttons[1].click(); assert.equal(f.calls.length,before+1); assert.equal(f.c.modelSelection('leader').thinking_level,'high');
  assert.equal(f.c.modelSelection('leader').model_id,'gemini-pro'); assert.deepEqual(f.notices,[]);
});

test('choosing model and reasoning together uses one scoped write and keeps the history decision',async()=>{
  const f=switchFixture(true),dest=f.composer.options.providers()[0].models[0];
  f.composer.chooseReasoning(f.member,'p',dest,['low','high'],'next');
  const high=f.buttons()[1];await high.click();assert.deepEqual(f.writes,[]);
  const [keep]=f.buttons();assert.match(keep.children[0].textContent,/Keep full history/);
  await keep.click();assert.deepEqual(f.writes,['model:a']);
  assert.equal(f.c.modelSelection('leader').thinking_level,'high');assert.equal(f.c.modelSelection('leader').model_id,'next');
  f.composer.kind='model';f.composer.chooseReasoning(f.member,'p',dest,['low','high'],'next');
  f.composer.scope='other';await f.buttons()[1].click();assert.deepEqual(f.writes,['model:a']);
});

test('measured large Pi history: default focus keeps history; merely choosing or cancelling never sends a request',async()=>{
  const f=switchFixture();f.choose();let [keep,compact]=f.buttons();
  assert.match(keep.children[0].textContent,/Keep full history/);assert.equal(keep.focused,true);assert.match(compact.children[0].textContent,/Compact then switch/);
  assert.deepEqual(f.writes,[]);f.composer.close();await compact.click();assert.deepEqual(f.writes,[]);
  f.composer.kind='model';f.choose();[keep]=f.buttons();await keep.click();assert.deepEqual(f.writes,['model:a']);assert.equal(f.c.modelSelection('leader').model_id,'next');
});

test('explicit compaction awaits one scoped native acknowledgement before one model save',async()=>{
  const f=switchFixture();let finish;f.setCompact(()=>new Promise(resolve=>finish=resolve));f.choose();const [keep,compact]=f.buttons();
  const first=compact.click();await compact.click();await keep.click();assert.deepEqual(f.writes,['/api/tasks/root%2FA/compact']);assert.equal(f.c.modelSelection('leader'),undefined);
  finish(f.ok({tokensBefore:40000,estimatedTokensAfter:5000}));await first;assert.deepEqual(f.writes,['/api/tasks/root%2FA/compact','model:a']);assert.equal(f.c.modelSelection('leader').model_id,'next');
});

test('native failure keeps old selection; save failure after compaction is reported separately without retry',async()=>{
  const f=switchFixture();f.setCompact(()=>({ok:false,status:409,json:async()=>({error:'busy'})}));f.choose();await f.buttons()[1].click();
  assert.deepEqual(f.writes,['/api/tasks/root%2FA/compact']);assert.equal(f.composer.employee().model_id,'old');assert.match(f.notices.at(-1),/Compaction failed: busy/);
  const bad=switchFixture();bad.setCompact(()=>bad.ok({}));bad.choose();await bad.buttons()[1].click();assert.equal(bad.calls.length,0);assert.match(bad.notices.at(-1),/No compaction receipt/);
  const g=switchFixture();g.setHandler(async(url,options)=>options?{ok:false,status:409,json:async()=>({error:'revision conflict'})}:g.ok(url.includes('archived=1')?[]:g.c.list));g.choose();await g.buttons()[1].click();
  assert.deepEqual(g.writes,['/api/tasks/root%2FA/compact','model:a']);assert.equal(g.composer.employee().model_id,'old');assert.match(g.notices.at(-1),/compacted.*not confirmed.*revision conflict/);
});

test('scope and root must still match after compaction (including A–B–A, even before UI refresh)',async()=>{
  for(const change of [f=>f.c.select('b'), f=>{f.c.select('b');f.c.select('a');},f=>f.tasks.push({...f.tasks[0],id:'another',created_at:'2'}),f=>f.state.switchReady=false,f=>f.c.current().model_revision++]){
    const f=switchFixture();let finish;f.setCompact(()=>new Promise(resolve=>finish=resolve));f.choose();const saving=f.buttons()[1].click();change(f);finish(f.ok({tokensBefore:40000,estimatedTokensAfter:5000}));await saving;
    assert.deepEqual(f.writes,['/api/tasks/root%2FA/compact']);assert.equal(f.calls.length,0);
  }
});

test('only recent measured root occupancy in an idle supported scope can offer compaction',()=>{
  const f=switchFixture(),ctx=f.context,root=f.tasks[0];const read=tokens=>ctx.ingest(root.id,{tokens:{total:999999},contextUsage:{tokens,contextWindow:100000}});
  read(32767);assert.equal(ctx.switchOffer(100000),null);assert.ok(ctx.switchOffer(40000),'known smaller destination can be near capacity');read(32768);assert.ok(ctx.switchOffer(100000));
  read(null);ctx.compacted(root.id,{estimatedTokensAfter:80000});assert.equal(ctx.switchOffer(100000),null,'estimates and billed totals are not observations');
  read(40000);f.choose();const old=f.buttons()[1];root.status='pending';ctx.refresh();assert.equal(f.composer.switchChoice,null);old.click();assert.deepEqual(f.writes,[]);
  root.status='completed';for(const blocked of [{kind:'loop'},{phase:'waiting_cleanup'},{phase:'cleanup_unknown'}]){Object.assign(root,blocked);assert.equal(ctx.switchOffer(100000),null);for(const k of Object.keys(blocked))delete root[k];}
  f.tasks.push({...root,id:'new',created_at:'2'});assert.equal(ctx.switchOffer(100000),null,'no fallback to older root reading');f.tasks.pop();
  f.member.provider_id='antigravity-acp';assert.equal(ctx.switchOffer(100000),null);
});

test('ACP destination in a direct chat, same model and missing measurement never offer compaction',async()=>{
  const scoped=switchFixture(); scoped.member.role='leader'; await scoped.choose('antigravity-acp',{id:'acp'}); assert.deepEqual(scoped.writes,[]);
  const direct=switchFixture();direct.composer.options.conversations=()=>null;direct.composer.options.conversationScoped=()=>false;
  direct.member.role='leader';
  direct.composer.options.saveModel=()=>direct.writes.push('bot default');await direct.choose('antigravity-acp',{id:'acp'});assert.deepEqual(direct.writes,['bot default']);
  for(const [model,unknown] of [['old',false],['next',true]]){
    const f=switchFixture();if(unknown)f.context.ingest(f.tasks[0].id,{contextUsage:{tokens:null}});await f.choose('p',{id:model});assert.deepEqual(f.writes,['model:a']);assert.ok(!f.composer.switchChoice);
  }
});

test('reset to a different inherited model offers a choice; a changed default cannot be substituted after compacting',async()=>{
  for(const drift of [false,true]){
    const f=switchFixture();f.c.current().model_overrides={leader:{provider_id:'p',model_id:'next',thinking_level:'off'}};
    f.context.refresh();f.context.ingest(f.tasks[0].id,f.snapshot);let finish;f.setCompact(()=>new Promise(resolve=>finish=resolve));f.choose('',null);
    const saving=f.buttons()[1].click();if(drift)f.member.model_id='elsewhere';finish(f.ok({tokensBefore:40000}));await saving;
    assert.equal(f.calls.length,drift?0:1);assert.equal(f.composer.employee().model_id,drift?'next':'old');
  }
});
