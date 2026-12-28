const fs = require('node:fs'), vm = require('node:vm'), path = require('node:path'), assert = require('node:assert/strict');
const {test} = require('node:test');
class Element {
  constructor(tag) { this.tagName=tag; this.children=[]; this.listeners={}; this.value=''; this.open=false; this.disabled=false; }
  append(...nodes) { this.children.push(...nodes); }
  replaceChildren(...nodes) { this.children=nodes; }
  setAttribute() {} addEventListener(event, fn) { this.listeners[event]=fn; }
  focus() {} remove() {} showModal() { this.open=true; } close() { this.open=false; this.listeners.close?.(); }
}
function fixture() {
  const document={createElement:tag=>new Element(tag),body:new Element('body'),querySelector:()=>null,addEventListener(){},getElementById:()=>null};
  const context={window:{confirm:()=>true},document,AbortController,URLSearchParams,setTimeout,clearTimeout,localStorage:{getItem:()=>null,setItem(){}}};vm.createContext(context);
  for(const file of ['dom.js','localize.js','history-search.js','history-navigation.js','conversations.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),context);
  return context;
}
const response = data => ({ok:true,status:200,json:async()=>data});
test('IME composition waits for committed text and submit does not restart an in-flight query',async()=>{
  const c=fixture(),calls=[];let finish;
  const search=new c.window.BotsTeamHistorySearch({language:()=> 'zh',project:()=>null,api:url=>{calls.push(url);return new Promise(resolve=>finish=resolve);}});
  search.open();const input=search.input, submit=()=>search.dialog.children[1].listeners.submit({preventDefault(){}});
  input.listeners.compositionstart();input.value='zhong';input.listeners.input();submit();assert.equal(calls.length,0);
  input.value='中文.*[x]';input.listeners.compositionend();submit();submit();assert.equal(calls.length,1);
  const snippet='<img>中文.*[X] & 中文.*[x]';
  finish(response({hits:[{task_id:'a',snippet}],next_before:0}));await new Promise(resolve=>setImmediate(resolve));
  const parts=search.results.children[0].children[2].children;
  assert.equal(parts.map(p=>p.textContent??p).join(''),snippet);
  assert.deepEqual(parts.filter(p=>p.tagName==='mark').map(p=>p.textContent),['中文.*[X]','中文.*[x]']);
  search.dialog.close();
});
test('history pages deduplicate and stop exactly at the displayed limit',async()=>{
  const c=fixture();let page=0;
  const search=new c.window.BotsTeamHistorySearch({language:()=> 'en',project:()=>null,api:async()=>response({hits:Array.from({length:120},(_,i)=>({task_id:String(page*100+i),snippet:'hit'})),next_before:10-++page})});
  search.open();search.input.value='hit';await search.search();await search.search(true);
  assert.equal(search.results.children.length,200);assert.equal(search.hits.at(-1).task_id,'199');assert.ok(search.more.hidden);
  search.dialog.close();
});
test('search localizes preset authors without rewriting titles, snippets or custom names',()=>{
  const c=fixture(), search=new c.window.BotsTeamHistorySearch({language:()=> 'en'});
  const hit={employee_id:'bot_backend_senior',employee_name:'高级后端',source:'reply',conversation_title:'高级后端',snippet:'Leader 的原话'};
  const row=search.row(hit);assert.equal(row.children[0].textContent,'高级后端');assert.equal(row.children[1].textContent,'Backend · Final reply');assert.equal(row.children[2].textContent,'Leader 的原话');
  assert.equal(search.row({...hit,employee_id:'custom'}).children[1].textContent,'高级后端 · Final reply');
});
test('history search ignores stale results, scopes requests, and treats snippets as literal text', async()=>{
  const c=fixture(),calls=[];let oldResolve;
  const search=new c.window.BotsTeamHistorySearch({language:()=> 'en',project:()=>({id:'A'}),api:url=>{calls.push(url);return calls.length===1?new Promise(resolve=>oldResolve=resolve):Promise.resolve(response({hits:[{task_id:'new',snippet:'<img onerror=alert(1)>',source:'reply'}],next_before:0}));}});
  search.open();search.input.value='old';const old=search.search();search.reset();search.input.value='new';await search.search();
  oldResolve(response({hits:[{task_id:'old',snippet:'stale'}],next_before:0}));await old;
  assert.deepEqual(Array.from(search.hits,h=>h.task_id),['new']);assert.match(calls[1],/project_id=A/);
  assert.equal(search.results.children[0].children[2].textContent,'<img onerror=alert(1)>');assert.equal(search.results.children[0].children[2].children.length,0);
  search.dialog.close();assert.equal(search.hits.length,0);
});
test('sparse pages remain searchable and transient errors retry the same cursor',async()=>{
  const c=fixture(),calls=[];let n=0;
  const search=new c.window.BotsTeamHistorySearch({language:()=> 'en',project:()=>null,api:async url=>{calls.push(url);if(++n===2)throw new Error('offline');return response({hits:[],next_before:n===1?40:0});}});
  search.open();search.input.value='rare';await search.search();assert.equal(search.more.hidden,false);assert.match(search.status.textContent,/batch/);
  await search.search(true);assert.equal(search.before,40);assert.match(search.status.textContent,/offline/);
  await search.search(true);assert.equal(calls[1],calls[2]);assert.equal(search.more.hidden,true);assert.match(search.status.textContent,/No matching/);
  search.dialog.close();
});
function navigationFixture() {
  const c=fixture(),calls=[],actions=[];let nav=0,project={id:'old'},allow=true,alive=true;
  const hit={task_id:'task',project_id:'A',conversation_id:'conv'};
  const task={id:'task',project_id:'A',conversation_id:'conv',channel:'project'};
  let api=async(url,init)=>{calls.push({url,init});return response(url.startsWith('/api/tasks/')?task:url.startsWith('/api/history/projects/')?{id:'A'}:{id:'conv',project_id:'A'});};
  const o={api:(...args)=>api(...args),language:()=> 'en',navigation:()=>nav,busy:()=>false,canLeave:()=>allow,project:()=>project,
    activateProject:(p,v)=>{actions.push(['activate',v]);project=p;nav++;return true;},conversations:()=>({openHistory:item=>{actions.push(['select',item.id]);nav++;return true;}}),loadTasks:async()=>{},focusTask:id=>actions.push(['focus',id])};
  return {c,hit,o,calls,actions,open:()=>c.window.BotsTeamHistoryNavigation(o)(hit,()=>alive),disallow:()=>allow=false,close:()=>alive=false,setAPI:fn=>api=fn,changeNav:()=>nav++};
}
test('history navigation opens exact conversation and task without creating or sending anything',async()=>{
  const f=navigationFixture();assert.equal(await f.open(),true);assert.deepEqual(f.actions.map(a=>a[0]),['activate','select','focus']);assert.equal(f.actions[1][1],'conv');assert.equal(f.actions[2][1],'task');assert.ok(f.calls.every(c=>!c.init));
});
test('unsaved-file cancellation and late reads cannot navigate',async()=>{
  const f=navigationFixture();f.disallow();assert.equal(await f.open(),false);assert.equal(f.actions.length,0);
  const late=navigationFixture();let finish;late.setAPI(()=>new Promise(resolve=>finish=resolve));const opening=late.open();late.close();finish(response({id:'task',project_id:'A',conversation_id:'conv'}));assert.equal(await opening,false);assert.equal(late.actions.length,0);
});
test('archived history asks explicitly and cancellation never writes',async()=>{
  const f=navigationFixture();f.c.window.confirm=()=>false;f.setAPI(async url=>{f.calls.push({url});return response(url.startsWith('/api/tasks/')?{id:'task',project_id:'A',conversation_id:'conv'}:url.startsWith('/api/history/projects/')?{id:'A'}:{id:'conv',project_id:'A',archived:true});});
  assert.equal(await f.open(),false);assert.equal(f.actions.length,0);assert.equal(f.calls.length,3);
});
test('search can select an old conversation outside sidebar window and marks timeline loaded',async()=>{
  const c=fixture(),selected=[],loaded=[];
  const conversations=new c.window.BotsTeamConversations({project:()=>({id:'A'}),language:()=> 'en',onSelect:id=>selected.push(id),onLoaded:id=>loaded.push(id),notice:assert.fail,api:async url=>response(url.includes('/conv-old?')?{id:'conv-old',project_id:'A'}:[])});
  assert.equal(conversations.openHistory({id:'conv-old',project_id:'A'}),true);assert.deepEqual(selected,['conv-old']);assert.deepEqual(loaded,['A']);
  await conversations.load();assert.equal(conversations.selected,'conv-old');assert.equal(conversations.list.length,1);
  assert.equal(conversations.openHistory({id:'x',project_id:'B'}),false);assert.equal(conversations.openHistory({id:'x',project_id:'A',archived:true}),false);
});
test('Escape closes search once, stops propagation, and respects IME',()=>{
  const c=fixture(),search=new c.window.BotsTeamHistorySearch({language:()=> 'en',project:()=>null});search.open();
  let prevented=0,stopped=0;const event={key:'Escape',preventDefault(){prevented++;},stopPropagation(){stopped++;}};
  search.dialog.listeners.keydown({...event,isComposing:true});assert.equal(search.dialog.open,true);
  search.dialog.listeners.keydown(event);assert.equal(search.dialog.open,false);assert.equal(prevented,1);assert.equal(stopped,1);
});
test('root search locates its original message instead of opening latest-turn inspector',async()=>{
  const f=navigationFixture();let located=0,scrolled=0;
  const target={dataset:{taskId:'task',messageId:'assistant:task'},classList:{contains:()=>true,add(){},remove(){}},scrollIntoView(){scrolled++;}};
  f.c.document.getElementById=()=>({querySelectorAll:()=>[target]});f.hit.source='reply';f.o.ready=()=>true;f.o.locate=node=>{assert.equal(node,target);located++;};
  assert.equal(await f.open(),true);assert.equal(located,1);assert.equal(scrolled,1);assert.equal(f.actions.some(a=>a[0]==='focus'),false);
});

test('open(query) searches right away; a second open with new words searches again in the same dialog',async()=>{
  const c=fixture(),calls=[];
  const search=new c.window.BotsTeamHistorySearch({language:()=> 'zh',project:()=>({id:'A'}),api:async url=>{calls.push(url);return response({hits:[],next_before:0});}});
  search.open('  release  ');await new Promise(resolve=>setImmediate(resolve));
  assert.equal(search.input.value,'release');assert.equal(calls.length,1);assert.match(calls[0],/q=release/);
  const dialog=search.dialog;search.open('hotfix');await new Promise(resolve=>setImmediate(resolve));
  assert.equal(search.dialog,dialog,'no second dialog');assert.equal(search.input.value,'hotfix');assert.match(calls[1],/q=hotfix/);
  search.open('');search.open('hotfix');assert.equal(calls.length,2,'empty or unchanged words do not search again');
  search.dialog.close();search.open();assert.equal(search.input.value,'');assert.equal(calls.length,2,'opening without words waits for input');
  search.dialog.close();
});
test('⌘⇧F belongs to the app commands; the button hint names it for the keyboard in use',()=>{
  const c=fixture(),keys=[];c.document.addEventListener=type=>keys.push(type);
  const attrs={},button={addEventListener(){},setAttribute:(k,v)=>{attrs[k]=v;}};
  c.navigator={platform:'MacIntel'};let lang='zh';
  const search=new c.window.BotsTeamHistorySearch({language:()=>lang});search.init(button);
  assert.deepEqual(keys,[],'no second keydown owner for ⌘⇧F');
  assert.equal(button.title,'搜索聊天记录 · ⌘⇧F');assert.equal(attrs['aria-keyshortcuts'],'Meta+Shift+F');
  lang='en';search.localize();assert.equal(button.title,'Search chat history · ⌘⇧F');
  c.navigator={platform:'Win32'};search.localize();assert.equal(button.title,'Search chat history · Ctrl+Shift+F');assert.equal(attrs['aria-keyshortcuts'],'Control+Shift+F');
  const commands=fs.readFileSync(path.join(__dirname,'../web/app-commands.js'),'utf8');
  assert.match(commands,/SHIFT_KEYS = \{f:"search"/);
});
