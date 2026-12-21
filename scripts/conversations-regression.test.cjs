const fs=require('node:fs'),vm=require('node:vm'),path=require('node:path'),assert=require('node:assert/strict');const{test}=require('node:test');
class Element{constructor(){this.children=[];this.listeners={};this.attributes={};this.dataset={};this.value='';}appendChild(e){this.children.push(e);}append(...e){this.children.push(...e);}setAttribute(k,v){this.attributes[k]=v;}addEventListener(k,f){this.listeners[k]=f;}focus(){}select(){}}
function fixture(){
  let project={id:'A'},handler=async()=>({ok:false,json:async()=>({error:'Save rejected'})});const calls=[],notices=[],selections=[];
  const context={window:{},document:{createElement:()=>new Element()},localStorage:{getItem:()=>null,setItem(){}},setTimeout(){}};vm.createContext(context);vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/conversations.js'),'utf8'),context);
  const c=new context.window.BotsTeamConversations({api:(u,o)=>{calls.push({u,o});return handler(u,o);},project:()=>project,language:()=> 'en',icon(){},notice:t=>notices.push(t),onSelect:id=>selections.push(id),rerender(){}});
  c.scope='A';c.list=[{id:'a',project_id:'A',title:'First'},{id:'b',project_id:'A',title:'Second'}];c.selected='a';
  return{c,calls,notices,selections,setHandler:fn=>{handler=fn;},setProject:p=>{project=p;}};
}
test('rename failure retains draft/editing; IME Enter never submits; empty names are rejected',async()=>{
  const f=fixture();f.c.editing='a';const input=f.c.row(f.c.list[0],false).children[0];input.value='New name';input.listeners.input();
  await input.listeners.keydown({key:'Enter',isComposing:true});assert.equal(f.calls.length,0);
  await input.listeners.keydown({key:'Enter',preventDefault(){}});assert.equal(f.c.editing,'a');assert.equal(f.c.row(f.c.list[0],false).children[0].value,'New name');assert.equal(f.c.list[0].title,'First');assert.match(f.notices[0],/rejected/);
  input.value=' ';await input.listeners.keydown({key:'Enter',preventDefault(){}});assert.equal(f.calls.length,1);assert.match(f.notices.at(-1),/cannot be empty/);
});
test('archive failure does not navigate away; successful archive selects the next actual thread',async()=>{
  const f=fixture();assert.equal(await f.c.archive('a',true),false);assert.equal(f.c.selected,'a');assert.equal(f.selections.length,0);
  f.setHandler(async(u,o)=>({ok:true,json:async()=>o?{ok:true}:u.includes('archived=1')?[]:[{id:'b',project_id:'A',title:'Second'}]}));
  assert.equal(await f.c.archive('a',true),true);assert.equal(f.c.selected,'b');assert.deepEqual(f.selections,['b']);
});
test('duplicate writes and late cross-project updates cannot overwrite the new selection',async()=>{
  const f=fixture();let finish;f.setHandler(()=>new Promise(resolve=>{finish=resolve;}));const saving=f.c.update('a',{title:'Changed'});assert.equal(await f.c.update('a',{title:'Duplicate'}),false);assert.equal(f.calls.length,1);
  f.setProject({id:'B'});f.c.reset();f.c.selected='b-thread';finish({ok:true,json:async()=>({ok:true})});assert.equal(await saving,false);assert.equal(f.c.selected,'b-thread');assert.equal(f.calls.length,1);
});

test('conversation deletion needs confirmation and retains selection on rejected or unknown outcomes',async()=>{
  const f=fixture();f.c.o.confirm=()=>false;assert.equal(await f.c.remove('a'),false);assert.equal(f.calls.length,0);
  f.c.o.confirm=()=>true;assert.equal(await f.c.remove('a'),false);assert.equal(f.c.selected,'a');assert.equal(f.selections.length,0);assert.equal(f.c.deleted.size,0);
  f.setHandler(async()=>({ok:true,json:async()=>{throw new Error('lost response');}}));assert.equal(await f.c.remove('a'),false);assert.equal(f.calls.length,2);assert.equal(f.c.selected,'a');assert.equal(f.c.busy,false);assert.equal(f.c.removing,null);assert.match(f.notices.at(-1),/unconfirmed/);
});

test('confirmed conversation delete is single-shot and stale lists cannot resurrect it',async()=>{
  const f=fixture(),removed=[];f.c.o.confirm=()=>true;f.c.o.onRemoved=(...args)=>removed.push(args);let release;
  f.setHandler((u,o)=>o?new Promise(resolve=>{release=resolve;}):Promise.resolve({ok:true,json:async()=>u.includes('archived=1')?[]:[{id:'a',project_id:'A'},{id:'b',project_id:'A'}]}));
  const pending=f.c.remove('a');assert.equal(f.c.selected,'a');assert.equal(await f.c.remove('a'),false);assert.equal(f.calls.length,1);assert.equal(f.calls[0].o.method,'DELETE');
  release({ok:true,json:async()=>({ok:true,id:'a',project_id:'A'})});assert.equal(await pending,true);assert.equal(f.c.selected,'b');assert.deepEqual(removed,[['a','A']]);assert.deepEqual(f.c.list.map(item=>item.id),['b']);assert.deepEqual(f.selections,['b']);
  const reads=f.calls.length;f.c.observe(new Set(['a']));assert.equal(f.calls.length,reads,'old events cannot trigger repeated reads of a deleted conversation');
});

test('active conversations cannot delete and cross-project completion never changes the new selection',async()=>{
  const f=fixture();f.c.o.confirm=()=>true;f.c.list[0].active_count=1;assert.equal(await f.c.remove('a'),false);assert.equal(f.calls.length,0);assert.equal(f.c.deleteButton(f.c.list[0]).disabled,true);
  f.c.list[0].active_count=0;let release;f.setHandler(()=>new Promise(resolve=>{release=resolve;}));const pending=f.c.remove('a');f.setProject({id:'B'});f.c.reset();f.c.selected='new-thread';release({ok:true,json:async()=>({ok:true,id:'a',project_id:'A'})});assert.equal(await pending,true);assert.equal(f.c.selected,'new-thread');assert.equal(f.calls.length,1);
});

test('deleting the last conversation selects an empty new conversation only after confirmation',async()=>{
  const f=fixture();f.c.list=f.c.list.slice(0,1);f.c.o.confirm=()=>true;
  f.setHandler(async(u,o)=>({ok:true,json:async()=>o?{ok:true,id:'a',project_id:'A'}:[]}));
  assert.equal(await f.c.remove('a'),true);assert.equal(f.c.selected,'');assert.deepEqual(f.selections,['']);assert.equal(f.c.list.length,0);
});

test('confirmed delete switches immediately even if the follow-up list read fails',async()=>{
  const f=fixture();f.c.o.confirm=()=>true;
  f.setHandler(async(u,o)=>o?{ok:true,json:async()=>({ok:true,id:'a',project_id:'A'})}:{ok:false,json:async()=>({error:'refresh failed'})});
  assert.equal(await f.c.remove('a'),true);assert.equal(f.c.selected,'b');assert.deepEqual(f.selections,['b']);assert.deepEqual(f.c.list.map(item=>item.id),['b']);assert.match(f.notices.at(-1),/refresh failed/);
});

test('unconfirmed cleanup has no running indicator and keeps archive/delete guards',()=>{
  const f=fixture(),item=f.c.list[0];item.active_count=1;
  const row=f.c.row(item,false,true);
  assert.match(row.className,/is-cleanup/);assert.doesNotMatch(row.className,/is-running/);
  assert.match(row.children[0].title,/Cleanup unconfirmed/);
  assert.equal(row.children[2].disabled,true);assert.match(row.children[2].title,/Cleanup unconfirmed/);
  assert.equal(row.children[3].disabled,true);assert.doesNotMatch(row.children[3].title,/Running/);
  assert.equal(f.calls.length,0);
  const running=f.c.row(item,true,true);assert.match(running.className,/is-running/);assert.doesNotMatch(running.className,/is-cleanup/);
});

test('active list and out-of-window lookup never await archives; failed/stale archives cannot change navigation',async()=>{
  const f=fixture(), archives=[], loaded=[],failed=[]; f.c.o.onLoaded=p=>loaded.push(p); f.c.o.onLoadFailure=p=>failed.push(p);
  const ok=value=>({ok:true,json:async()=>value}); const tick=()=>new Promise(resolve=>setImmediate(resolve));
  f.c.archived=[{id:'old-archive',project_id:'A',archived:true}];
  f.setHandler(async u=>u.includes('archived=1')?new Promise(resolve=>archives.push(resolve)):u.includes('/wanted?')?ok({id:'wanted',project_id:'A'}):ok([{id:'b',project_id:'A'}]));
  await f.c.load('wanted'); assert.equal(f.c.selected,'wanted'); assert.deepEqual(loaded,['A']);
  f.c.select('b'); archives.shift()({ok:false,status:500,json:async()=>({error:'bad archive'})});await tick();
  assert.equal(f.c.selected,'b');assert.equal(f.c.archived[0].id,'old-archive');assert.equal(f.c.archiveError,true);assert.deepEqual(failed,[]);
  const retry=f.c.loadArchive('A');archives.shift()(ok([{id:'restorable',project_id:'A',archived:true}]));await retry;assert.equal(f.c.archived[0].id,'restorable');assert.equal(f.c.archiveError,false);
  const stale=f.c.loadArchive('A');f.setProject({id:'B'});f.c.reset();f.setProject({id:'A'});f.c.reset();archives.shift()(ok([{id:'stale',project_id:'A'}]));await stale;assert.equal(f.c.archived.length,0);
});

test('foreground reorder follows real server activity, not history navigation or stale reads',async()=>{
  const f=fixture(); let paints=0;
  f.c.o.rerender=()=>paints++;
  const ordered=f.c.list.slice().reverse();
  f.setHandler(async()=>({ok:true,json:async()=>ordered}));
  await f.c.refreshOrder(); await f.c.refreshOrder();
  assert.deepEqual(f.c.list.map(c=>c.id),['b','a']); assert.equal(paints,1);
  assert.equal(f.c.selected,'a'); assert.deepEqual(f.selections,[]);
  f.c.openHistory({id:'a',project_id:'A'});
  assert.deepEqual(f.c.list.map(c=>c.id),['b','a']);
  f.c.openHistory({id:'outside',project_id:'A'}); await f.c.refreshOrder();
  assert.deepEqual(Array.from(f.c.list,c=>c.id),['b','a','outside']); assert.equal(f.c.selected,'outside');
  let release; f.setHandler(()=>new Promise(resolve=>{release=resolve;}));
  const stale=f.c.refreshOrder(); f.setProject({id:'C'}); f.c.reset();
  release({ok:true,json:async()=>ordered}); await stale; assert.equal(f.c.list.length,0);
});

test('foreground refresh updates metadata without reordering or repainting unchanged snapshots',async()=>{
  const f=fixture(); let paints=0;
  f.c.o.rerender=()=>paints++;
  const first=f.c.current(), second=f.c.list[1];
  f.c.list[0]={...first,model_revision:1,active_count:0};
  const override={provider_id:'provider',model_id:'new-model',thinking_level:'high'};
  let rows=[{...f.c.current(),title:'Renamed elsewhere',model_revision:2,model_overrides:{leader:override},active_count:1},{...second}];
  f.setHandler(async()=>({ok:true,json:async()=>JSON.parse(JSON.stringify(rows))}));
  await f.c.refreshOrder();
  assert.equal(f.c.current().title,'Renamed elsewhere');
  assert.equal(f.c.current().model_revision,2);
  assert.equal(f.c.modelSelection('leader').model_id,'new-model');
  assert.equal(f.c.current().active_count,1);
  assert.equal(f.c.list[1],second,'unchanged rows retain identity');
  await f.c.refreshOrder(); assert.equal(paints,1);
  rows=[rows[0],{...second,updated_at:'2026-12-09T10:00:00Z'}];
  await f.c.refreshOrder(); assert.equal(paints,1,'non-rail fields do not repaint');
  assert.equal(f.c.list[1],second,'kept row identity'); assert.equal(f.c.list[1].updated_at,'2026-12-09T10:00:00Z','kept row is not stale');
  rows=[{...rows[0],model_revision:3,model_overrides:{},active_count:0},rows[1]];
  await f.c.refreshOrder();
  assert.equal(f.c.modelSelection('leader'),undefined);
  assert.equal(f.c.current().active_count,0);
  assert.equal(f.c.selected,'a'); assert.deepEqual(f.selections,[]); assert.equal(paints,2);
});

test('late foreground snapshot cannot undo an acknowledged local model change',async()=>{
  const f=fixture();
  const previous={...f.c.current(),model_revision:1};
  f.c.list[0]=previous;
  const override={provider_id:'provider',model_id:'local-choice',thinking_level:'high'};
  let finishPoll;
  f.setHandler((url,options)=>options?.method==='POST'
    ? Promise.resolve({ok:true,json:async()=>({...previous,model_revision:2,model_overrides:{leader:override}})})
    : new Promise(resolve=>{finishPoll=resolve;}));
  const inFlight=f.c.refreshOrder();
  assert.equal(await f.c.saveModel('leader',override),true);
  finishPoll({ok:true,json:async()=>[previous,f.c.list[1]]}); await inFlight;
  assert.equal(f.c.current().model_revision,2);
  assert.equal(f.c.modelSelection('leader').model_id,'local-choice');
});

// 「项目」 rail status words come from the shared Recent read (o.status); waiting and failed
// chats stay visible beyond the first five; unknown is said, never idle.
class Rail{constructor(){this.children=[];this.listeners={};this.attributes={};this.dataset={};this.className='';this.title='';this.hidden=false;this._t='';}
  set textContent(v){this._t=String(v);this.children=[];}get textContent(){return this._t+this.children.map(c=>c.textContent).join('');}
  appendChild(e){this.children.push(e);return e;}append(...e){this.children.push(...e);}replaceChildren(...e){this.children=[...e];this._t='';}
  setAttribute(k,v){this.attributes[k]=v;}addEventListener(k,f){this.listeners[k]=f;}focus(){}select(){}
  all(){return this.children.flatMap(c=>[c,...(c.all?.()||[])]);}byClass(cls){return this.all().filter(c=>String(c.className).split(' ').includes(cls));}}
function railFixture(statuses){
  const context={window:{},document:{createElement:()=>new Rail()},localStorage:{getItem:()=>null,setItem(){}},setTimeout(){}};vm.createContext(context);vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/conversations.js'),'utf8'),context);
  const c=new context.window.BotsTeamConversations({api:async()=>({ok:true,json:async()=>[]}),project:()=>({id:'A'}),language:()=>'zh',icon(){},notice(){},onSelect(){},rerender(){},status:item=>statuses[item.id]||null});
  c.scope='A';c.list=Array.from({length:9},(_,i)=>({id:`c${i}`,project_id:'A',title:`Chat ${i}`,turn_count:1}));c.selected='c0';
  return c;
}
const label=(state,text)=>({state,label:text});
test('project rail shows waiting/failed/unknown words and pins them however far down',()=>{
  const statuses={c1:label('running','运行中'),c2:label('idle','空闲'),c7:label('needs_attention','等你授权'),c8:label('failed','失败')};
  const c=railFixture(statuses),container=new Rail();c.render(container);
  const rows=container.byClass('conversation-row');
  assert.deepEqual(rows.map(r=>r.dataset.conversationId),['c0','c1','c2','c3','c4','c7','c8'],'the 8th–9th chats stay visible; c5 and c6 fold');
  assert.deepEqual(container.byClass('conversation-status').map(n=>[n.className,n.textContent]),[['conversation-status is-attention','等你授权'],['conversation-status is-failed','失败']],'waiting and outcome statuses stay independent of the live badge');
  assert.equal(rows.find(r=>r.dataset.conversationId==='c7').dataset.status,'needs_attention');assert.match(rows.find(r=>r.dataset.conversationId==='c8').children[0].title,/Chat 8 · 失败/);
  assert.match(container.byClass('conversation-more')[0].textContent,/再显示 2 个对话/);
  // A status change rebuilds; an unchanged poll keeps the same DOM.
  const before=container.children[1];c.render(container);assert.equal(container.children[1],before,'unchanged status keeps the rail');
  statuses.c3=label('unknown','状态未知');c.render(container);assert.notEqual(container.children[1],before,'status is part of the rail signature');
  assert.equal(container.byClass('conversation-status').find(n=>n.textContent==='状态未知').className,'conversation-status is-unknown');
  statuses.c5=label('needs_attention','等你回答');statuses.c6=label('failed','失败');c.render(container);
  assert.equal(container.byClass('conversation-more').length,0,'nothing left to fold');
});
test('older running chats stay visible and counted, but not cleanup or waiting rows',()=>{
  const states={c8:label('running','运行中'),c7:label('needs_attention','等你授权'),c6:label('running','运行中')};
  const c=railFixture(states),container=new Rail();
  c.render(container,new Set(['c5','c7']),new Set(['c6']));
  assert.deepEqual(container.byClass('is-running').map(row=>row.dataset.conversationId),['c5','c8']);
  assert.equal(container.byClass('conversation-live-count')[0].textContent,'2 个运行中');
  assert.deepEqual(container.byClass('conversation-live').map(n=>n.textContent),['运行中','运行中']);
  assert.equal(container.byClass('conversation-status')[0].textContent,'等你授权');
  states.c8=label('idle','空闲');states.c6=label('idle','空闲');c.render(container);
  assert.equal(container.byClass('conversation-live-count').length,0);
  assert.equal(container.byClass('is-running').length,0);
});
test('status words never replace the active/cleanup delete guards',()=>{
  const c=railFixture({c0:label('failed','失败'),c1:label('failed','失败')});
  c.list[0].active_count=1;const row=c.row(c.list[0],false,true);
  assert.match(row.className,/is-cleanup/);assert.equal(row.children.at(-1).disabled,true,'delete stays blocked while unsettled');assert.equal(row.children.at(-2).disabled,true,'archive too');
  const settled=c.row(c.list[1],false,false);assert.equal(settled.children.at(-1).disabled,false,'a settled status alone does not block deletion');
  const plain=railFixture({}).row({id:'x',project_id:'A',title:'X'},false);assert.equal(plain.dataset.status,undefined,'no status source, no label');
});
