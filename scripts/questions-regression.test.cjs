const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const {test} = require('node:test');
const web = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');
const source = web('questions.js'), app = web('app.js');
const tick = () => new Promise(resolve => setImmediate(resolve));
const plain = value => JSON.parse(JSON.stringify(value));
const response = (data, ok = true) => ({ok, json: async () => data});
const deferred = () => {let resolve, reject;const promise=new Promise((a,b)=>{resolve=a;reject=b;});return {promise,resolve,reject};};

// A deliberately small DOM, matching the existing todos/messages VM tests. Moves
// and removals blur a focused descendant, so focus assertions are meaningful.
class Element {
  constructor(document, tag = 'div') {
    this.ownerDocument=document;this.tagName=tag;this.children=[];this.parentNode=null;this.listeners={};this.attributes={};this.className='';this.hidden=false;this.disabled=false;this.value='';this._text='';this.scrollTop=0;this.selectionStart=0;this.selectionEnd=0;this.selectionDirection='none';
    this.dataset={};
    const classes=new Set();this.classList={add:x=>classes.add(x),remove:x=>classes.delete(x),contains:x=>classes.has(x),toggle:(x,on)=>on?classes.add(x):classes.delete(x)};
  }
  set textContent(value) {this.replaceChildren();this._text=String(value);}
  get textContent() {return this._text+this.children.map(child=>child.textContent).join('');}
  contains(child) {return child===this||this.children.some(node=>node.contains(child));}
  appendChild(child) {return this.insertBefore(child,null);}
  append(...children) {children.forEach(child=>this.appendChild(child));}
  insertBefore(child,before) {if(child===before)return child;child.remove();const index=before?this.children.indexOf(before):this.children.length;assert.ok(index>=0);this.children.splice(index,0,child);child.parentNode=this;return child;}
  remove() {if(!this.parentNode)return;if(this.contains(this.ownerDocument.activeElement))this.ownerDocument.activeElement=this.ownerDocument.body;this.parentNode.children.splice(this.parentNode.children.indexOf(this),1);this.parentNode=null;}
  replaceChildren(...children) {for(const child of [...this.children])child.remove();this._text='';this.append(...children);}
  addEventListener(key,fn) {this.listeners[key]=fn;}
  setAttribute(key,value) {this.attributes[key]=String(value);}
  focus() {if(!this.disabled)this.ownerDocument.activeElement=this;}
  setSelectionRange(start,end,direction='none') {this.selectionStart=start;this.selectionEnd=end;this.selectionDirection=direction;}
  click() {if(!this.disabled)return this.listeners.click?.();}
}
const question = (overrides={}) => ({id:'q',task_id:'task',run_id:'run',project_id:'p',employee_id:'frontend',channel:'project',conversation_id:'',status:'pending',question:'Choose <img src=x onerror=alert(1)>',options:[{label:'Keep <script> literal',description:'First choice'},{label:'Change it'}],...overrides});
const event = (type,q=question(),extra={}) => ({type,task_id:q.task_id,run_id:q.run_id,payload:JSON.stringify(q),...extra});

function fixture() {
  const document={};document.body=new Element(document,'body');document.activeElement=document.body;
  document.createElement=tag=>new Element(document,tag);
  const container=new Element(document,'section');container.hidden=true;document.body.appendChild(container);
  const composer=new Element(document,'textarea'),edits=[];composer.dispatchEvent=event=>edits.push(event.type);document.body.appendChild(composer);
  document.getElementById=id=>{const found={'question-stack':container,'chat-input-text':composer}[id];assert.ok(found,id);return found;};
  let handler=async()=>response([]);const calls=[],notices=[];
  const context={window:{},document,Event,currentProject:{id:'p'},currentView:{type:'project',id:'p'},currentConversationId:'',currentLang:'en',employees:[{id:'frontend',name:'Frontend'}],employeeDisplayName:employee=>employee.name,showNotice:(text,error)=>notices.push({text,error}),apiFetch:(url,options)=>{calls.push({url,options:options&&plain(options)});return handler(url,options);}};
  vm.createContext(context);vm.runInContext(web('dom.js'),context);vm.runInContext(source,context);
  // Execute the actual app visibility predicate and Inbox constructor wiring,
  // rather than duplicating the project/conversation/Bot policy in this test.
  const predicate=app.match(/  function taskInCurrentView\(task\) \{[^]*?\n  \}/)?.[0];
  const wiring=app.match(/^    if\(window\.BotsTeamQuestions\)questionInbox=.*$/m)?.[0];
  assert.ok(predicate);assert.ok(wiring);
  vm.runInContext(`var questionInbox, questionDialog;\n${predicate}\n${wiring}`,context);
  return {inbox:context.questionInbox,container,composer,edits,document,context,calls,notices,setAPI:fn=>{handler=fn;},snapshot:async data=>{handler=async()=>response(data);await context.questionInbox.refresh();}};
}
const ids = f => [...f.inbox.items.keys()];
const posts = f => f.calls.filter(call=>call.options?.method==='POST');

test('actual app wiring filters project, conversation and Bot direct scope, including directoryless projects',async()=>{
  const f=fixture();const all=[question(),question({id:'thread',conversation_id:'thread-A'}),question({id:'direct',channel:'direct'}),question({id:'other-bot',channel:'direct',employee_id:'backend'})];
  await f.snapshot(all);assert.equal(f.container.children.length,1);assert.match(f.container.textContent,/Frontend/);
  f.context.currentConversationId='thread-A';f.inbox.render();assert.equal(f.container.children.length,1);assert.equal(f.container.children[0],f.inbox.rows.get('thread').card);
  f.context.currentView={type:'bot',id:'frontend'};f.inbox.render();assert.equal(f.container.children[0],f.inbox.rows.get('direct').card);
  await f.inbox.answer(all[0],{choice_index:0});assert.equal(posts(f).length,0,'hidden rows cannot submit through retained listeners');
  f.context.currentView={type:'bot',id:'backend'};f.inbox.render();assert.equal(f.container.children[0],f.inbox.rows.get('other-bot').card);
  f.context.currentProject={id:'direct_frontend'};f.context.currentView={type:'bot',id:'frontend'};f.inbox.render();assert.equal(f.container.hidden,true);assert.deepEqual(ids(f),[]);
  f.inbox.event(event('question_pending',all[0]));assert.equal(f.container.hidden,true,'old-project SSE is ignored');
  await f.snapshot([question({project_id:'direct_frontend',channel:'direct'})]);assert.equal(f.container.hidden,false);assert.match(f.calls.at(-1).url,/project_id=direct_frontend/);
});

test('team link reveals only the exact visible pending question, without selecting an answer',async()=>{
  const f=fixture();await f.snapshot([question(),question({id:'other',task_id:'elsewhere',conversation_id:'elsewhere'})]);
  const card=f.inbox.rows.get('q').card;let reveals=0,scrolls=0;
  card.getClientRects=()=>reveals?[{}]:[];card.scrollIntoView=()=>scrolls++;
  assert.equal(f.inbox.locate('elsewhere',()=>reveals++),false);
  assert.equal(f.inbox.locate('task',()=>reveals++),true);
  assert.equal(reveals,1);assert.equal(scrolls,1);assert.equal(f.document.activeElement,card);
  await f.snapshot([]);assert.equal(f.inbox.locate('task',()=>reveals++),false);
  assert.equal(reveals,1);assert.deepEqual(posts(f),[]);
});

test('choice and duplicate clicks send exactly one observed task/Run POST, never a new chat or permission',async()=>{
  const f=fixture(),q=question(),pending=deferred();await f.snapshot([q]);f.setAPI(()=>pending.promise);
  const ref=f.inbox.rows.get(q.id),sending=ref.buttons[1].click();ref.buttons[0].click();await f.inbox.answer(q,{cancelled:true});
  assert.equal(posts(f).length,1);assert.deepEqual(posts(f)[0],{url:'/api/questions/q/answer',options:{method:'POST',body:{task_id:'task',run_id:'run',choice_index:1}}});
  assert.equal(ref.card.attributes['aria-busy'],'true');assert.ok(ref.buttons.every(button=>button.disabled));
  pending.resolve(response({...q,status:'answered'}));await sending;assert.equal(f.container.hidden,true);assert.equal(f.inbox.items.size,0);assert.match(f.notices.at(-1).text,/same task/);
  assert.doesNotMatch(source,/innerHTML|insertAdjacentHTML|\/api\/tasks|\/api\/permissions/);assert.match(ref.card.textContent,/<img src=x/,'untrusted text stays literal');
});

test('custom text, keyboard shortcut/IME, whitespace and cancel have distinct answer payloads',async()=>{
  for(const action of ['custom-click','custom-key','cancel']){
    const f=fixture(),q=question();await f.snapshot([q]);f.setAPI(async()=>response({...q,status:'answered'}));const ref=f.inbox.rows.get(q.id);
    if(action==='cancel')await ref.buttons[q.options.length+1].click();
    else{
      ref.buttons[q.options.length].click();assert.equal(ref.custom,true);assert.equal(f.document.activeElement,ref.input);
      ref.input.value='   ';ref.input.listeners.input();assert.equal(ref.send.disabled,true);ref.send.click();assert.equal(posts(f).length,0);
      ref.input.value='  my answer\nsecond line  ';ref.input.listeners.input();assert.equal(ref.send.disabled,false);
      const key={key:'Enter',ctrlKey:true,preventDefault(){this.prevented=true;},stopPropagation(){this.stopped=true;}};
      ref.input.listeners.keydown({...key,isComposing:true});ref.input.listeners.keydown({...key,ctrlKey:false});assert.equal(posts(f).length,0,'IME and plain Enter do not submit');
      if(action==='custom-click')ref.send.click();else {ref.input.listeners.keydown(key);assert.equal(key.prevented,true);assert.equal(key.stopped,true);}
    }
    await tick();assert.equal(posts(f).length,1);assert.deepEqual(posts(f)[0].options.body,{task_id:'task',run_id:'run',...(action==='cancel'?{cancelled:true}:{text:'my answer\nsecond line'})});assert.equal(f.container.hidden,true);
  }
});

test('newer GET wins; stale GET cannot overwrite a pending or answered SSE mutation',async()=>{
  const f=fixture(),old=deferred();f.setAPI(()=>old.promise);const loading=f.inbox.refresh();
  const live=question({id:'live'});f.inbox.event(event('question_pending',live));old.resolve(response([question()]));await loading;assert.deepEqual(ids(f),['live']);
  const stale=deferred();f.setAPI(()=>stale.promise);const refreshing=f.inbox.refresh();f.inbox.event(event('question_answered',{...live,status:'answered'}));stale.resolve(response([live]));await refreshing;assert.equal(f.container.hidden,true);
  const first=deferred(),second=deferred();let count=0;f.setAPI(()=>++count===1?first.promise:second.promise);const a=f.inbox.refresh(),b=f.inbox.refresh();second.resolve(response([question({id:'new'})]));await b;first.resolve(response([question({id:'old'})]));await a;assert.deepEqual(ids(f),['new']);
});

test('terminal SSE invalidates even an unseen stale snapshot, and an old Run cannot remove the retry',async()=>{
  for(const type of ['task_completed','task_failed','task_cancelled','task_interrupted']){
    const f=fixture(),q=question(),slow=deferred();f.setAPI(()=>slow.promise);const loading=f.inbox.refresh();f.inbox.event(event(type,q));slow.resolve(response([q]));await loading;assert.equal(f.container.hidden,true,type);
    await f.snapshot([q]);assert.equal(f.container.hidden,true,'a terminal Run cannot reappear through a later snapshot');
    const retry=question({id:'retry',run_id:'retry-run'});await f.snapshot([retry]);f.inbox.event(event(type,q));assert.deepEqual(ids(f),['retry']);
    f.inbox.event(event('run_starting',question({run_id:'third-run'})));assert.equal(f.container.hidden,true,'a live retry start retires the previous question');
  }
});

test('replay never resurrects choices; stream-ready GET recovers pending questions and tombstones settled ones',async()=>{
  const f=fixture(),pending=question(),answered=question({id:'answered'}),cancelled=question({id:'cancelled'});
  for(const q of [pending,answered,cancelled])f.inbox.event(event('question_pending',q),true);
  assert.equal(f.container.hidden,true);
  f.inbox.event(event('question_answered',{...answered,status:'answered'}),true);f.inbox.event(event('question_cancelled',{...cancelled,status:'cancelled'}),true);
  await f.snapshot([pending,answered,cancelled]);assert.deepEqual(ids(f),['q']);
  f.inbox.event(event('run_starting',question({run_id:'historical'})),true);assert.deepEqual(ids(f),['q'],'replayed old starts do not hide the current choice');
  await f.snapshot([pending,question({id:'missed-live-event',run_id:'new-run'})]);assert.deepEqual(ids(f),['q','missed-live-event'],'GET also recovers events missed during reconnect');
});

test('malformed, wrong-project and wrong-identity data cannot replace existing choices',async()=>{
  const f=fixture(),q=question();await f.snapshot([q]);const ref=f.inbox.rows.get(q.id);
  for(const bad of [null,{},[question({project_id:'other'})],[question({options:[{label:'only one'}]})],[question({status:'answered'})]]){await f.snapshot(bad);assert.deepEqual(ids(f),['q']);assert.equal(f.inbox.rows.get(q.id),ref);}
  assert.equal(f.notices.length,1,'a failing polling loop notices once');
  for(const bad of [{payload:'not json'}, {task_id:'wrong'}, {run_id:'wrong'}, {payload:JSON.stringify(question({project_id:'other'}))}])f.inbox.event(event('question_cancelled',q,bad));
  assert.deepEqual(ids(f),['q']);await f.snapshot([q]);f.setAPI(async()=>response({},false));await f.inbox.refresh();assert.equal(f.notices.length,2,'successful GET resets the failure notice');
});

test('a lost POST response reconciles with GET and never automatically resends',async()=>{
  for(const recovered of ['gone','still-pending','get-failed']){
    const f=fixture(),q=question();await f.snapshot([q]);const ref=f.inbox.rows.get(q.id);ref.buttons[q.options.length].click();ref.input.value='retain this draft';
    f.setAPI(async(_url,options)=>{if(options)throw new Error('response lost');if(recovered==='get-failed')throw new Error('offline');return response(recovered==='gone'?[]:[q]);});
    await ref.buttons[0].click();assert.equal(posts(f).length,1);assert.equal(f.calls.length,3,'one initial GET, one POST, one reconciliation GET');
    if(recovered==='gone')assert.equal(f.container.hidden,true);
    else{
      assert.equal(f.inbox.rows.get(q.id),ref);assert.equal(ref.input.value,'retain this draft');assert.equal(ref.custom,true);assert.equal(ref.busy,false);
      assert.equal(ref.buttons[0].disabled,recovered==='get-failed');assert.equal(ref.refresh.disabled,false);
      if(recovered==='get-failed'){
        await f.inbox.answer(q,{choice_index:1});assert.equal(posts(f).length,1,'unconfirmed submission stays locked until a successful GET');assert.match(ref.error.textContent,/refresh before/);
        f.setAPI(async()=>response([q]));await ref.refresh.click();assert.equal(ref.buttons[0].disabled,false);assert.equal(ref.input.disabled,false);
      }
      assert.match(ref.error.textContent,/still pending/);
    }
  }
});

test('SSE answer/cancellation while POST is in flight survives a lost response without reconciliation or resurrection',async()=>{
  for(const type of ['question_answered','question_cancelled']){
    const f=fixture(),q=question(),slow=deferred();await f.snapshot([q]);f.setAPI(()=>slow.promise);const sending=f.inbox.rows.get(q.id).buttons[0].click();
    f.inbox.event(event(type,{...q,status:type==='question_answered'?'answered':'cancelled'}));slow.reject(new Error('response lost'));await sending;
    assert.equal(f.container.hidden,true);assert.equal(f.calls.length,2);f.inbox.event(event('question_pending',q));assert.equal(f.container.hidden,true);
  }
});

test('unchanged snapshots, unrelated events and view filtering preserve custom draft and input focus',async()=>{
  const f=fixture(),q=question();await f.snapshot([q]);const ref=f.inbox.rows.get(q.id);ref.buttons[q.options.length].click();ref.input.value='draft without an input event';ref.input.setSelectionRange(2,8,'backward');f.container.scrollTop=30;
  await f.snapshot([question()]);f.inbox.render();f.inbox.event(event('text_delta',q));assert.equal(f.inbox.rows.get(q.id),ref);assert.equal(f.document.activeElement,ref.input);assert.equal(ref.input.selectionStart,2);assert.equal(f.container.scrollTop,30);
  const second=question({id:'second'});await f.snapshot([second,q]);await f.snapshot([q,second]);assert.ok(f.document.activeElement===ref.input,'snapshot reorder does not lose focus');
  f.context.currentConversationId='hidden';f.inbox.render();assert.equal(f.container.hidden,true);f.context.currentConversationId='';f.inbox.render();assert.equal(f.inbox.rows.get(q.id),ref);assert.equal(ref.input.value,'draft without an input event');assert.equal(ref.custom,true);
});

test('language changes retain draft, selection and focused control, including submitting/error states',async()=>{
  const f=fixture(),q=question();await f.snapshot([q]);let ref=f.inbox.rows.get(q.id);ref.buttons[q.options.length].click();ref.input.value='keep selection';ref.input.setSelectionRange(1,6,'backward');
  f.context.currentLang='zh';f.inbox.render();ref=f.inbox.rows.get(q.id);assert.equal(ref.input.value,'keep selection');assert.equal(f.document.activeElement,ref.input);assert.deepEqual([ref.input.selectionStart,ref.input.selectionEnd,ref.input.selectionDirection],[1,6,'backward']);assert.equal(ref.send.textContent,'发送回答');
  ref.buttons[0].focus();f.context.currentLang='en';f.inbox.render();ref=f.inbox.rows.get(q.id);assert.equal(f.document.activeElement,ref.buttons[0]);
  const slow=deferred();f.setAPI((_url,options)=>options?slow.promise:Promise.resolve(response([q])));const sending=ref.buttons[0].click();f.context.currentLang='zh';f.inbox.render();ref=f.inbox.rows.get(q.id);assert.equal(ref.busy,true);assert.equal(ref.input.value,'keep selection');assert.ok(ref.buttons.every(button=>button.disabled));ref.buttons[0].click();assert.equal(posts(f).length,1);
  slow.reject(new Error('lost'));await sending;assert.equal(ref.busy,false);assert.equal(ref.buttons[0].disabled,false);assert.match(ref.error.textContent,/仍待回答/);f.context.currentLang='en';f.inbox.render();assert.match(f.inbox.rows.get(q.id).error.textContent,/still pending/);
});

test('wrong-identity POST cannot settle a question and is reconciled instead',async()=>{
  const f=fixture(),q=question();await f.snapshot([q]);f.setAPI(async(_url,options)=>response(options?{...q,run_id:'different',status:'answered'}:[q]));await f.inbox.rows.get(q.id).buttons[0].click();assert.deepEqual(ids(f),['q']);assert.equal(f.calls.length,3);assert.match(f.inbox.rows.get(q.id).error.textContent,/still pending/);
});

test('empty-project reset rejects late GET/POST, including leave-and-return to the same project',async()=>{
  const f=fixture(),q=question(),slowGET=deferred();await f.snapshot([q]);f.setAPI(()=>slowGET.promise);const loading=f.inbox.refresh();f.context.currentProject=null;f.inbox.reset();assert.equal(f.container.hidden,true);assert.equal(f.container.children.length,0);assert.equal(f.inbox.rows.size,0);await f.inbox.refresh();assert.equal(f.calls.length,2,'empty scopes do not fetch');slowGET.resolve(response([q]));await loading;assert.deepEqual(ids(f),[]);
  f.context.currentProject={id:'p'};await f.snapshot([q]);const slowPOST=deferred();f.setAPI(()=>slowPOST.promise);const sending=f.inbox.rows.get(q.id).buttons[0].click();f.context.currentProject={id:'other'};f.inbox.render();f.context.currentProject={id:'p'};await f.snapshot([q]);const current=f.inbox.rows.get(q.id);slowPOST.resolve(response({...q,status:'answered'}));await sending;assert.deepEqual(ids(f),['q']);assert.equal(f.inbox.rows.get(q.id),current);assert.equal(f.notices.length,0,'an old scope cannot announce success in a new visit');
});

test('app stream-ready recovery, question scheduling, language and empty workspace hooks stay connected',()=>{
  const html=web('index.html');
  assert.ok(html.indexOf('src="questions.js"')<html.indexOf('src="app.js"'));assert.match(html,/<dialog class="question-dialog"[^]*?<section class="question-stack"/);assert.doesNotMatch(html,/pending-inbox/);
  assert.match(app,/changed:\(\)=>\{questionDialog\?\.refresh\(\);window\.BotsTeamLoops\?\.syncAttention\(\{loops:conversationsUI\?\.loopConversations,questions:/);assert.match(app,/new window\.BotsTeamPrompts\.QuestionDialog/);
  assert.match(app,/ready:catchUp=>[^\n]*questionInbox\?\.refresh\(\)/);assert.match(app,/questionInbox\?\.event\(ev,replay\)/);
  assert.match(app,/const changesTasks = [^\n]*ev\.type\.startsWith\("question_"\)/);assert.match(app,/ev\.type\.startsWith\("question_"\)[^\n]*scheduleTimelineRender\(\)/);
  assert.match(app,/function updateWorkspaceUI\(\)[^]*?questionInbox\?\.render\(\)/);assert.match(app,/function activateProject\([^]*?questionInbox\?\.reset\(\)/);
  // approvals.render owns the inbox render; language changes and timeline renders reach it through that single call.
  assert.match(web('approvals.js'),/\n    render\([^)]*\) \{\n[^\n]*\n\s*this\.o\.questionInbox\(\)\?\.render\(\);/);
  for(const name of ['applyI18n','filterAndRenderTimeline']){const body=app.slice(app.indexOf(`function ${name}(`));const end=body.indexOf('\n  }\n');assert.match(body.slice(0,end),/approvals\.render\(\)/,name);assert.doesNotMatch(body.slice(0,end),/questionInbox\?\.render\(\)/,`${name} does not render the inbox twice`);}
});

test('waiting-input is distinct from capability approvals in message/activity/Pipeline projections',()=>{
  const document={createElement:tag=>new Element(document,tag)};document.body=new Element(document);document.activeElement=document.body;
  const context={window:{},document};vm.createContext(context);for(const file of ['dom.js','messages.js','activity.js','pipeline.js'])vm.runInContext(web(file),context);
  const projection=new context.window.BotsTeamMessageProjection(),q=question();projection.ingest(event('question_pending',q,{id:1}));
  const task={id:'task',status:'running',project_id:'p',created_at:'2026-01-01T00:00:00Z'},reply=()=>projection.project([task]).find(entry=>entry.kind==='reply');assert.equal(reply().activity.kind,'waiting_input');
  projection.ingest(event('question_answered',{...q,status:'answered'},{id:2}));assert.notEqual(reply().activity.kind,'waiting_input');projection.ingest(event('question_pending',q,{id:3}));projection.ingest(event('task_completed',q,{id:4}));assert.equal(reply().activity,null);
  const activity=new context.window.BotsTeamActivity.Projection(),container=new Element(document);activity.render(container,'task','run',{live:true,status:'running',phase:'waiting_input',english:true});assert.match(container.textContent,/Waiting for your choice/);assert.doesNotMatch(container.textContent,/approval/);
  const plan={tasks:[{key:'one',task_id:'task',title:'Question',assigned_employee_id:'frontend'}]},tasks=new Map([['task',{...task,phase:'waiting_input'}]]);const view=context.window.BotsTeamPipeline.view(plan,tasks,id=>id,true);assert.equal(view.nodes.get('one').label,'Waiting for your choice');
});

test('actual SSE wiring suppresses replay, refreshes on stream_ready and ignores superseded sources',async()=>{
  const f=fixture(),sources=[],scheduled={tasks:0,timeline:0},q=question();
  Object.assign(f.context,{timelineLoad:null,timelineReplayed(){},eventSource:null,taskStreams:{},streamState:'',statusReachable:false,messageProjection:null,activityProjection:null,lastLoadedTasks:[],taskCards:{},workbench:null,renderConnectionStatus(){},loadTasks(){},approvals:{poll(){}},scheduleWorkspaceRefresh(){},scheduleTaskRefresh(){scheduled.tasks++;},scheduleTimelineRender(){scheduled.timeline++;},EventSource:class{constructor(url){this.url=url;this.listeners={};sources.push(this);}addEventListener(type,fn){this.listeners[type]=fn;}close(){this.closed=true;}}});
  vm.runInContext(web('project-history.js'),f.context);
  Object.assign(f.context,{clearTimeout,setTimeout,currentView:{type:'project'},conversationsUI:null,currentConversationId:'',syncMemberStream(){}});
  for(const name of ['startSSE','handleStreamEvent']){
    const fn=app.match(new RegExp(`  function ${name}\\([^]*?\\n  \\}`))?.[0];assert.ok(fn);vm.runInContext(fn,f.context);
  }
  const lookup=app.match(/^  function loadedTask\(.*$/m)?.[0];assert.ok(lookup);vm.runInContext(`var loadedTaskIndex={tasks:null,length:0,ids:new Map()};\n${lookup}`,f.context);
  vm.runInContext(app.slice(app.indexOf('  const streams = new window.BotsTeamProjectHistory.Streams('),app.indexOf('  function startSSE(')),f.context);
  f.setAPI(async()=>response([q]));f.context.startSSE();const first=sources[0];assert.match(first.url,/project_id=p/);
  first.onmessage({data:JSON.stringify(event('question_pending',q,{id:1}))});assert.equal(f.container.hidden,true);assert.equal(f.calls.length,0);
  first.listeners.stream_ready();await tick();assert.deepEqual(ids(f),['q']);assert.equal(f.calls.length,1,'stream-ready GET restores the replayed pending question');
  const live=question({id:'live'});first.onmessage({data:JSON.stringify(event('question_pending',live,{id:2}))});assert.deepEqual(ids(f),['q','live']);assert.equal(scheduled.tasks,1,'only live events queue task refreshes; replay reconciles at stream_ready');assert.equal(scheduled.timeline,2);
  first.onmessage({data:JSON.stringify(event('question_answered',{...q,status:'answered'},{id:3}))});assert.deepEqual(ids(f),['live']);
  first.onerror();first.onmessage({data:JSON.stringify(event('question_pending',question({id:'replayed'}),{id:4}))});assert.deepEqual(ids(f),['live']);
  f.context.startSSE();assert.equal(first.closed,true);first.onmessage({data:JSON.stringify(event('question_pending',question({id:'obsolete-source'}),{id:5}))});assert.deepEqual(ids(f),['live']);
  f.context.currentProject=null;sources[1].listeners.stream_ready();await tick();assert.equal(f.calls.length,1,'a stale ready signal cannot fetch for an empty project');
});

const descendants=element=>element.children.flatMap(child=>[child,...descendants(child)]);
const questionRows=element=>descendants(element).filter(child=>child.className.split(' ').includes('activity-question'));
function auditFixture(){
  const f=fixture();vm.runInContext(web('activity.js'),f.context);
  const projection=new f.context.window.BotsTeamActivity.Projection(),trace=new Element(f.document);
  const render=(task='task',run='run',options={})=>projection.render(trace,task,run,{english:true,status:'running',...options});
  const emit=ev=>{projection.ingest(ev);f.inbox.event(ev);};
  return {...f,projection,trace,render,emit};
}

test('durable audit survives Inbox removal; POST responses and drafts never become transcript truth',async()=>{
  const f=auditFixture(),q=question();await f.snapshot([q]);f.render();assert.equal(questionRows(f.trace).length,0,'GET only restores actionable choices');
  const pending=event('question_pending',q,{id:1});f.emit(pending);f.render();const row=questionRows(f.trace)[0];
  assert.equal(row.children[0].attributes['aria-expanded'],'false');assert.match(row.textContent,/Waiting for your choice/);assert.doesNotMatch(row.textContent,/Choose <img/);
  row.children[0].click();assert.match(row.textContent,/Choose <img src=x onerror=alert\(1\)>/);assert.equal(descendants(row).some(el=>['img','script'].includes(el.tagName)),false);
  f.setAPI(async()=>response({...q,status:'answered',answer:{choice_index:1,label:'POST-ONLY LABEL'}}));
  await f.inbox.rows.get(q.id).buttons[1].click();assert.equal(f.container.hidden,true);f.render();assert.match(row.textContent,/Waiting for your choice/);assert.doesNotMatch(row.textContent,/POST-ONLY LABEL/);
  const answered=event('question_answered',{...q,status:'answered',answer:{choice_index:1,label:'Server-owned chosen label <b>literal</b>'}},{id:2});
  f.emit(answered);f.render();assert.equal(questionRows(f.trace).length,1);assert.equal(questionRows(f.trace)[0],row);assert.match(row.textContent,/Answered · option.*Choose <img.*Selected option.*Server-owned chosen label <b>literal<\/b>/s);assert.doesNotMatch(row.textContent,/Change it|POST-ONLY LABEL/,'only the durable server label is the answer');
  f.emit(event('task_completed',q,{id:3,payload:'{}'}));f.render();assert.match(row.textContent,/Server-owned chosen label/,'terminal task state does not discard the audit');
  assert.equal(f.projection.ingest(pending),false);assert.equal(f.projection.ingest(answered),false);
  f.emit({...answered,id:4});f.emit({...pending,id:5});f.render();assert.equal(questionRows(f.trace).length,1);assert.match(row.textContent,/Answered · option/,'late pending replay cannot downgrade a settled question');
  f.projection.clear();f.emit(pending);f.emit(answered);const restored=new Element(f.document);f.projection.render(restored,'task','run',{english:true,status:'completed'});assert.equal(questionRows(restored).length,1);assert.match(restored.textContent,/Server-owned chosen label/,'existing disclosure survives projection rebuild');
  const fresh=new f.context.window.BotsTeamActivity.Projection();fresh.ingest(pending);fresh.ingest(answered);const folded=new Element(f.document);fresh.render(folded,'task','run',{english:true});assert.equal(questionRows(folded)[0].children[0].attributes['aria-expanded'],'false');assert.doesNotMatch(folded.textContent,/Server-owned chosen label/,'fresh history starts folded like tools');
});

test('audit distinguishes custom answers, user cancellation and Run cancellation, with literal redacted text',()=>{
  for(const [type,answer,expected]of[
    ['question_answered',{text:'Use <img src=x>\napi_key=private-answer'},/Answered · custom.*Custom answer.*Use <img src=x>\napi_key=\[redacted\]/s],
    ['question_answered',{cancelled:true},/Cancelled by you/],
    ['question_cancelled',undefined,/Question cancelled/]
  ]){
    const f=auditFixture(),q=question({question:'Original password=private-question'});
    f.emit(event('question_pending',q,{id:1}));f.emit(event(type,{...q,status:type==='question_cancelled'?'cancelled':'answered',answer},{id:2}));f.render();
    const row=questionRows(f.trace)[0];assert.equal(row.children[0].attributes['aria-expanded'],'false');row.children[0].click();
    assert.match(row.textContent,/Original password=\[redacted\]/);assert.match(row.textContent,expected);assert.doesNotMatch(row.textContent,/private-answer|private-question/);
    assert.equal(descendants(row).some(el=>['textarea','input','img','a'].includes(el.tagName)),false,'audit is read-only text, not another answer form');
    f.render('task','run',{english:false});assert.equal(questionRows(f.trace)[0].children[0].attributes['aria-expanded'],'true');assert.match(row.textContent,answer?.text?/自定义回答/:answer?.cancelled?/你已取消本项/:/提问已取消/);
  }
});

test('question audit is isolated by task and Run, rejects mismatched identity, and clears on project reset',()=>{
  const f=auditFixture(),a=question({question:'Run A original'}),b=question({run_id:'run-B',question:'Run B original'}),other=question({task_id:'other',question:'Other task original'});
  for(const [id,q]of[[1,a],[2,b],[1,other]])f.emit(event('question_answered',{...q,status:'answered',answer:{text:q.question+' answer'}},{id}));
  f.render();let row=questionRows(f.trace)[0];row.children[0].click();assert.match(row.textContent,/Run A original answer/);assert.doesNotMatch(row.textContent,/Run B|Other task/);
  f.render('task','run-B');row=questionRows(f.trace)[0];assert.equal(row.children[0].attributes['aria-expanded'],'false','same question ID cannot reuse another Run disclosure');row.children[0].click();assert.match(row.textContent,/Run B original answer/);assert.doesNotMatch(row.textContent,/Run A|Other task/);
  f.render('other','run');row=questionRows(f.trace)[0];assert.equal(row.children[0].attributes['aria-expanded'],'false');row.children[0].click();assert.match(row.textContent,/Other task original answer/);assert.doesNotMatch(row.textContent,/Run A|Run B/);
  for(const bad of [{task_id:'wrong'},{run_id:'wrong'},{payload:'not JSON'},{payload:JSON.stringify({...a,project_id:'foreign'})}])assert.equal(f.projection.ingest(event('question_pending',a,{id:10,...bad})),false);
  f.render();assert.match(f.trace.textContent,/Run A original answer/);assert.doesNotMatch(f.trace.textContent,/foreign/);
  const grouped=new Element(f.document);f.projection.renderTask(grouped,'task',{english:true,status:'completed'});assert.equal(grouped.children.length,2);assert.deepEqual(grouped.children.map(el=>el.dataset.runId),['run','run-B']);assert.equal(questionRows(grouped).length,2);
  f.projection.clear();const nextProject=new Element(f.document);f.projection.renderTask(nextProject,'task',{english:true,status:'completed'});assert.equal(questionRows(nextProject).length,0);assert.doesNotMatch(nextProject.textContent,/Run A|Run B|Other task/);
});

test('settlement-only history recovers audit; tool result JSON and malformed answers cannot fabricate it',()=>{
  const f=auditFixture(),q=question(),answered=event('question_answered',{...q,status:'answered',answer:{text:'Durable recovered answer'}},{id:2});
  f.projection.ingest({id:1,type:'tool_execution_end',task_id:'task',run_id:'run',payload:JSON.stringify({toolName:'ask_user',toolCallId:'call',summary:JSON.stringify({...q,status:'answered',answer:{text:'TOOL-ONLY ANSWER'}})})});
  f.render();assert.equal(questionRows(f.trace).length,0);f.trace.children[0].children[0].click();assert.doesNotMatch(f.trace.textContent,/TOOL-ONLY ANSWER/);
  f.emit(answered);f.render();assert.equal(questionRows(f.trace).length,1);questionRows(f.trace)[0].children[0].click();assert.match(f.trace.textContent,/Choose <img.*Durable recovered answer/s);assert.doesNotMatch(f.trace.textContent,/TOOL-ONLY ANSWER/);
  for(const [index,answer]of[{},'bad',{choice_index:0},{choice_index:0,label:'choice',text:'mixed'},{text:'   '}].entries()){
    const malformed=event('question_answered',question({id:'bad-'+index,status:'answered',answer}),{id:3+index});assert.equal(f.projection.ingest(malformed),false);
  }
  f.render();assert.equal(questionRows(f.trace).length,1);assert.equal(f.calls.length,0,'rendering audit performs no fetch or mutation');
});

test('an empty, hidden inbox skips the scroll read/write but still reports the change',async()=>{
  const f=fixture();let changes=0,reads=0,writes=0,top=0;const changed=f.inbox.options.changed;f.inbox.options.changed=()=>{changes++;changed?.();};
  Object.defineProperty(f.container,'scrollTop',{configurable:true,get:()=>{reads++;return top;},set:value=>{writes++;top=value;}});
  f.inbox.syncScope();changes=0;f.inbox.render();assert.equal(reads+writes,0);assert.equal(changes,1);assert.equal(f.container.hidden,true);
  await f.snapshot([question()]);assert.equal(f.container.children.length,1);assert.equal(f.container.hidden,false);assert.ok(reads>0&&writes>0,'a shown inbox keeps its scroll position');
  await f.snapshot([]);assert.equal(f.container.children.length,0);assert.equal(f.container.hidden,true,'answered/withdrawn questions still collapse the inbox');
  reads=writes=0;const before=changes;f.inbox.render();assert.equal(reads+writes,0);assert.equal(changes,before+1);
});

test('app wiring: questions dock beside approvals (non-modal) and re-check when approvals appear or clear',()=>{
  const wiring=app.match(/^    if\(window\.BotsTeamPrompts\)questionDialog=.*$/m)?.[0];assert.ok(wiring);
  assert.match(wiring,/approvals:\(\)=>approvals\.cards\.size>0/);assert.match(wiring,/dock:\(\)=>\{const parent=document\.querySelector\("\.composer-inbox"\),before=document\.getElementById\("approval-banner"\)/);
  const source=web('approvals.js'),render=source.slice(source.indexOf('\n    render('),source.indexOf('\n    async resolve('));
  assert.match(render,/if\(hadCards!==this\.cards\.size>0\)this\.o\.questionDialog\(\)\?\.refresh\(\);/);
  const html=web('index.html');assert.ok(html.indexOf('class="composer-inbox"')<html.indexOf('id="approval-banner"'),'the docked stack goes before the approvals, inside the composer inbox');
  assert.match(web('style.css'),/\.composer-inbox > \.question-stack\.is-docked \{[^}]*flex: 0 3 auto/,'questions yield space to the approval card first');
});

const typeAnswer=(f,q,text)=>{const ref=f.inbox.rows.get(q.id);ref.buttons[q.options.length].click();ref.input.value=text;ref.input.listeners.input();return ref;};
const cancelButton=(f,q)=>f.inbox.rows.get(q.id).buttons[q.options.length+1];

test('cancelling a question returns typed text to the composer once, after any existing draft, and never sends it',async()=>{
  for(const [draft,expected] of [['','my half answer'],['existing draft\n','existing draft\nmy half answer']])for(const order of ['response','sse-first']){
    const f=fixture(),q=question(),slow=deferred();await f.snapshot([q]);typeAnswer(f,q,'  my half answer ');f.composer.value=draft;
    f.setAPI(()=>slow.promise);const cancelling=cancelButton(f,q).click();
    assert.equal(f.composer.value,draft,'nothing moves until the cancellation is confirmed');
    if(order==='sse-first'){f.inbox.event(event('question_answered',{...q,status:'answered',answer:{cancelled:true}}));assert.equal(f.composer.value,expected);}
    slow.resolve(response({...q,status:'answered'}));await cancelling;
    assert.equal(f.composer.value,expected,order);assert.deepEqual(f.edits,['input'],'one input event lets the app save the draft');
    assert.equal(posts(f).length,1);assert.deepEqual(posts(f)[0].options.body,{task_id:'task',run_id:'run',cancelled:true});
  }
  const empty=fixture(),q=question();await empty.snapshot([q]);typeAnswer(empty,q,'   ');empty.composer.value='draft ';empty.setAPI(async()=>response({...q,status:'answered'}));await cancelButton(empty,q).click();
  assert.equal(empty.composer.value,'draft ','nothing typed, nothing changed');assert.deepEqual(empty.edits,[]);
});

test('a submitted answer never comes back as a draft, whichever way its card is removed',async()=>{
  for(const action of ['text','choice'])for(const settled of ['response','sse','lost']){
    const f=fixture(),q=question();await f.snapshot([q]);const ref=typeAnswer(f,q,'typed text');
    f.setAPI(async(_url,options)=>{if(!options)return response([]);if(settled==='lost')throw new Error('response lost');if(settled==='sse')f.inbox.event(event('question_answered',{...q,status:'answered'}));return response({...q,status:'answered'});});
    (action==='text'?ref.send:ref.buttons[0]).click();await tick();await tick();
    assert.equal(f.container.hidden,true,settled);assert.equal(f.composer.value,'',`${action}/${settled}`);
  }
});

test('an unconfirmed cancel keeps the text in the card; it moves only when the question is really gone',async()=>{
  const f=fixture(),q=question();await f.snapshot([q]);const ref=typeAnswer(f,q,'keep me');
  f.setAPI(async()=>{throw new Error('offline');});await cancelButton(f,q).click();
  assert.equal(ref.input.value,'keep me');assert.equal(f.composer.value,'');
  await f.snapshot([q]);assert.equal(ref.input.value,'keep me');assert.equal(f.composer.value,'','still pending: the card keeps its draft');
  await f.snapshot([]);assert.equal(f.composer.value,'keep me');
});

test('a run that ends under a half-typed answer returns the text, also after an answer that failed',async()=>{
  const f=fixture(),q=question();await f.snapshot([q]);const ref=typeAnswer(f,q,'half typed');
  f.setAPI(async(_url,options)=>options?response({},false):response([q]));await ref.buttons[0].click();assert.equal(f.composer.value,'');
  f.inbox.event(event('task_cancelled',q,{payload:'{}'}));assert.equal(f.container.hidden,true);assert.equal(f.composer.value,'half typed');
});

test('returned text waits for its own chat and an unlocked composer',async()=>{
  const f=fixture(),q=question({conversation_id:'A'}),slow=deferred();f.context.currentConversationId='A';await f.snapshot([q]);typeAnswer(f,q,'for chat A');
  f.setAPI(()=>slow.promise);const cancelling=cancelButton(f,q).click();
  f.context.currentConversationId='B';f.composer.value='draft B';f.inbox.render();slow.resolve(response({...q,status:'answered'}));await cancelling;
  assert.equal(f.composer.value,'draft B','another chat never receives it');
  f.context.currentConversationId='A';f.composer.value='draft A';f.composer.disabled=true;f.inbox.render();assert.equal(f.composer.value,'draft A');
  f.composer.disabled=false;f.inbox.render();f.inbox.render();assert.equal(f.composer.value,'draft A\nfor chat A');assert.deepEqual(f.edits,['input']);
});
