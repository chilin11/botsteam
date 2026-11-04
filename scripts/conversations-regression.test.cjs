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
