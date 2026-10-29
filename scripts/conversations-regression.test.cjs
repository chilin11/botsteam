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
