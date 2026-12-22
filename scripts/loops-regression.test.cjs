'use strict';
const fs = require('node:fs'), vm = require('node:vm'), path = require('node:path'), assert = require('node:assert/strict');
const { test } = require('node:test');
const source = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');
const tick = () => new Promise(resolve => setImmediate(resolve));
const response = (data, status = 200) => ({ok: status >= 200 && status < 300, status, json: async () => data});
const job = (patch = {}) => ({id:'loop-request-1', project_id:'A', conversation_id:'private-loop', title:'Demo loop', goal:'Goal', criteria:'Checks pass', employee_id:'bot', mode:'count', max_runs:1001, runs:0, status:'active', revision:1, ...patch});
function dom() {
  const elements = new Map();
  const document = {hidden:false, activeElement:null, listeners:{}, addEventListener(k, f) { this.listeners[k] = f; }};
  class Element {
    constructor(tag = 'div') { this.tagName = tag; this.children = []; this.dataset = {}; this.attributes = {}; this.listeners = {}; this.value = ''; this._text = ''; this.style = {setProperty(k,v) { this[k]=v; }}; this.hidden = this.disabled = this.required = this.checked = this.open = false; this.scrollHeight = this.clientHeight = 500; this.scrollTop = 0; this.classes = new Set(); this.classList = {add:k=>this.classes.add(k), remove:k=>this.classes.delete(k), contains:k=>this.classes.has(k), toggle:(k,on)=>on?this.classes.add(k):this.classes.delete(k)}; }
    set textContent(v) { this._text = v; this.children = []; } get textContent() { return this._text + this.children.map(c=>c.textContent).join(''); }
    get firstElementChild() { return this.children[0]; } get options() { return this.children; }
    appendChild(child) { child.remove(); this.children.push(child); child.parentElement=this; return child; }
    append(...children) { children.forEach(c=>this.appendChild(c)); }
    replaceChildren(...children) { this.children.forEach(c=>c.parentElement=null); this.children=[]; this._text=''; this.append(...children); }
    remove() { if(this.parentElement) this.parentElement.children=this.parentElement.children.filter(c=>c!==this); this.parentElement=null; }
    setAttribute(k,v) { this.attributes[k]=String(v); } getAttribute(k) { return this.attributes[k]; } removeAttribute(k) { delete this.attributes[k]; }
    addEventListener(k,f) { this.listeners[k]=f; } dispatchEvent(e) { return this.listeners[e.type]?.(e); }
    focus() { if(!this.disabled) document.activeElement=this; }
    contains(node) { return this===node || this.children.some(c=>c.contains(node)); }
    querySelectorAll(selector) { const descendants=this.children.flatMap(c=>[c,...c.querySelectorAll('*')]); return descendants.filter(c=>selector==='*' || selector.split(',').map(v=>v.trim()).includes(c.tagName) || selector===`[data-action="${c.dataset.action}"]`); }
    querySelector(s) { return this.querySelectorAll(s)[0] || null; }
  }
  document.createElement = tag => new Element(tag); document.createElementNS = (_,tag)=>new Element(tag); document.createTextNode = text=>{const e=new Element();e.textContent=text;return e;};
  document.getElementById = id => { if(!elements.has(id)) { const e=new Element();e.id=id;elements.set(id,e); } return elements.get(id); };
  for(const [,tag,id] of source('index.html').matchAll(/<(\w+)\b[^>]*\bid="([^"]+)"/g)) { const e=new Element(tag);e.id=id;elements.set(id,e); }
  const $ = document.getElementById;
  for(const mode of ['bot','workflow']) {const b=new Element('button');b.dataset.mode=mode;$('loop-task-mode').appendChild(b);}
  for(const [id,e] of elements) if(id.startsWith('loop-task-') && id!=='loop-task-form' && id!=='loop-task-modal') $('loop-task-form').appendChild(e);
  for(const id of ['btn-start-loop','btn-close-loop','btn-cancel-loop','btn-loop-refresh-workflows']) $('loop-task-form').appendChild($(id));
  document.querySelectorAll = selector => selector==='#loop-task-mode button' ? $('loop-task-mode').children : [];
  document.querySelector = () => null;
  return {document, $, Element};
}
function fixture(saved = new Map(), language = 'en') {
  const {document, $, Element} = dom(), calls = [], selections = [], notices = [], timers = new Set();
  let project = {id:'A', name:'Demo project', root_path:'/demo', leader_employee_id:'leader'}, handler = async()=>response([]), uuid = 0;
  const storage = {getItem:k=>saved.get(k)||null, setItem:(k,v)=>saved.set(k,v), removeItem:k=>saved.delete(k)};
  const context = {window:{}, document, console, TextEncoder, crypto:{randomUUID:()=>`request-${++uuid}`}, sessionStorage:storage, localStorage:storage, setTimeout(fn,delay){const t={fn,delay};timers.add(t);return t;}, clearTimeout:t=>timers.delete(t)};
  vm.createContext(context);
  for(const file of ['dom.js','turn-usage.js','employee-targets.js','workflows.js','loops.js','conversations.js','file-editor.js']) vm.runInContext(source(file),context);
  const api = async (url, options) => { calls.push({url, options}); return handler(url,options); };
  const employees = [{id:'bot',name:'Demo Bot',role:'frontend',enabled:true},{id:'leader',name:'Leader',role:'leader',enabled:true}];
  const c = new context.window.BotsTeamConversations({api, project:()=>project, language:()=>language, icon(){}, notice:m=>notices.push(m), onSelect:id=>selections.push(id), rerender(){}});
  const m = new context.window.BotsTeamLoops.Manager({api, project:()=>project, language:()=>language, employees:()=>employees, name:e=>e.name, avatar(){}, available:()=>!!project, viewConversation:j=>c.selectLoop(j), show:id=>$(id).classList.add('active'), hide:id=>{if(m.canClose(id)){$(id).classList.remove('active');m.closed(id);}}});
  const prepare = () => {m.scope=project.id; m.newPlan(); $('loop-task-goal').value='Goal';$('loop-task-bot').value='bot';};
  return {m,c,calls,selections,notices,$,context,document,Element,saved,timers,prepare,setLanguage:l=>{language=l;},setHandler:h=>handler=h,setProject:p=>{project=p;}, response, writes:()=>calls.filter(c=>c.options?.method==='POST')};
}
test('Loop cards translate only recognized historical pause reasons',()=>{
  const f=fixture(), card=new f.Element('article');
  const old='Project workspace or Leader changed; create a new Loop for the new target.';
  for(const lang of ['en','zh']) {
    f.setLanguage(lang); f.m.renderJob(card,job({status:'paused',last_error:old}));
    assert.match(card.textContent,lang==='en'?/workspace or coordinator changed/:/工作区或协调员已更换/);
    f.m.renderJob(card,job({status:'paused',last_error:'Custom Leader diagnostic'}));
    assert.match(card.textContent,/Custom Leader diagnostic/);
  }
});

test('one Bot creates only a Loop plan with positive count >100 and an idempotency key', async()=>{
  const f=fixture(); f.prepare(); await tick(); f.$('loop-task-rounds').value='1001'; f.$('loop-task-bot').value='team'; await f.m.submit(); assert.equal(f.writes().length,0,'Team is not a Bot');
  f.$('loop-task-bot').value='bot'; f.setHandler(async(u,o)=>o?response(job({id:'loop-'+o.body.request_id}),201):response([])); await f.m.submit();
  assert.equal(f.writes().length,1); const {url,options:{body}}=f.writes()[0];assert.equal(url,'/api/loops');assert.equal(body.assigned_employee_id,'bot');assert.equal(body.goal,'Goal');assert.equal(body.criteria,'');assert.equal(body.mode,'count');assert.equal(body.max_runs,1001);assert.equal(body.interval_seconds,0);assert.equal(body.request_id,'request-1');assert.equal(body.workflow_id,undefined);assert.equal(f.selections.length,0,'creation must not navigate');
  assert.equal(f.calls.some(c=>c.url==='/api/tasks'||c.url==='/api/conversations'),false);
});
test('a Bot needs only its per-run task; hidden optional drafts are neither validated nor sent',async()=>{
  const f=fixture();f.prepare();await tick();
  assert.equal(f.$('loop-task-goal-group').hidden,false);assert.equal(f.$('loop-task-goal').required,true);assert.equal(f.$('loop-task-goal').disabled,false);
  assert.equal(f.$('loop-task-advanced').open,false);assert.equal(f.$('loop-task-stop-early').checked,false);assert.equal(f.$('loop-task-criteria-group').hidden,true);assert.equal(f.$('loop-task-criteria').required,false);assert.equal(f.$('loop-task-criteria').disabled,true);
  assert.equal(f.$('loop-task-workflow-goal-group').hidden,true);assert.equal(f.$('loop-task-workflow-goal').required,false);assert.equal(f.$('loop-task-workflow-goal').disabled,true);
  f.$('loop-task-workflow-goal').value='Hidden workflow draft';f.$('loop-task-criteria').value='界'.repeat(4096);f.$('loop-task-goal').value=' \n ';await f.m.submit();
  assert.equal(f.writes().length,0);assert.match(f.$('loop-task-error').textContent,/task for each run/);
  f.$('loop-task-goal').value='  Check the inbox  ';const body=f.m.body();assert.equal(body.goal,'Check the inbox');assert.equal(body.criteria,'');assert.equal(body.title,'Check the inbox');
});
test('early stopping requires an explicit count-only opt-in and a nonempty byte-bounded condition',async()=>{
  for(const executor of ['bot','workflow']) {
    const f=fixture();f.prepare();await tick();
    if(executor==='workflow'){f.m.picker.setList([{id:'wf',name:'Demo workflow',steps:[]}]);f.m.picker.setMode('workflow');}
    f.$('loop-task-advanced').open=true;f.$('loop-task-stop-early').checked=true;f.$('loop-task-stop-early').dispatchEvent({type:'change'});
    assert.equal(f.$('loop-task-criteria-group').hidden,false);assert.equal(f.$('loop-task-criteria').disabled,false);assert.equal(f.$('loop-task-criteria').required,true);assert.match(f.$('loop-task-schedule-hint').textContent,/finish early when its stop condition is met/);
    for(const invalid of ['', ' \n ', '界'.repeat(1366)]){f.$('loop-task-criteria').value=invalid;assert.throws(()=>f.m.body(),/stop condition.*4096 bytes/);}
    f.$('loop-task-criteria').value='x'.repeat(4096);assert.equal(f.m.body().criteria.length,4096);
    f.$('loop-task-criteria').value='  Checks pass  ';assert.equal(f.m.body().criteria,'Checks pass');
    f.$('loop-task-stop-early').checked=false;f.$('loop-task-stop-early').dispatchEvent({type:'change'});assert.equal(f.m.body().criteria,'');assert.equal(f.$('loop-task-criteria').disabled,true);assert.equal(f.$('loop-task-criteria').required,false);assert.equal(f.$('loop-task-criteria-group').hidden,true);
    f.$('loop-task-stop-early').checked=true;f.$('loop-task-schedule').value='interval';f.$('loop-task-schedule').dispatchEvent({type:'change'});
    assert.equal(f.m.body().criteria,'');assert.equal(f.$('loop-task-stop-early-group').hidden,true);assert.equal(f.$('loop-task-stop-early').disabled,true);assert.equal(f.$('loop-task-criteria-group').hidden,true);assert.equal(f.$('loop-task-criteria').required,false);assert.equal(f.$('loop-task-criteria').disabled,true);assert.equal(f.$('loop-task-advanced').hidden,executor==='bot');
    f.$('loop-task-criteria').value='界'.repeat(4096);assert.equal(f.m.body().criteria,'','even an oversized interval draft stays local');
    f.$('loop-task-schedule').value='count';f.m.syncForm();assert.equal(f.$('loop-task-stop-early').checked,true);assert.equal(f.$('loop-task-criteria').value,'界'.repeat(4096),'switching schedules preserves drafts');
  }
});
test('interval uses only matching required fields, first interval semantics, and no run limit', async()=>{
  const f=fixture();f.prepare();await tick();f.$('loop-task-schedule').value='interval';f.$('loop-task-rounds').value='';f.$('loop-task-minutes').value='1';f.m.syncForm();
  assert.equal(f.$('loop-task-rounds').required,false);assert.equal(f.$('loop-task-rounds').disabled,true);assert.equal(f.$('loop-task-minutes').required,true);
  const body=f.m.body();assert.equal(body.max_runs,0);assert.equal(body.interval_seconds,60);assert.equal(body.criteria,'');assert.match(f.$('loop-task-schedule-hint').textContent,/first run waits one interval/i);assert.match(f.$('loop-task-schedule-hint').textContent,/Each success ends only that run/);assert.match(f.$('loop-task-schedule-hint').textContent,/until you stop it manually/);assert.match(f.$('loop-task-runtime').textContent,/Failure or a blocker still pauses/);
  for(const invalid of ['0','-1','0.5','Infinity','']) {f.$('loop-task-minutes').value=invalid;assert.throws(()=>f.m.body());}
  f.$('loop-task-schedule').value='count';for(const invalid of ['0','-1','1.5','Infinity','']) {f.$('loop-task-rounds').value=invalid;assert.throws(()=>f.m.body());}
});
test('workflow uses saved workflow_id, never posts a DAG or model-scheduled task', async()=>{
  const f=fixture();f.prepare();await tick();f.m.picker.setList([{id:'wf',name:'Demo workflow',steps:[]}]);f.m.picker.setMode('workflow');f.$('loop-task-workflow').value='wf';f.m.syncForm();
  const body=f.m.body();assert.equal(body.workflow_id,'wf');assert.equal(body.goal,'','never send the hidden Bot draft');assert.equal(body.criteria,'');assert.equal(body.assigned_employee_id,undefined);assert.equal(body.workflow,undefined);assert.equal(f.$('loop-task-bot').required,false);assert.equal(f.$('loop-task-workflow').required,true);assert.equal(f.$('loop-task-goal-group').hidden,true);assert.equal(f.$('loop-task-goal').required,false);assert.equal(f.$('loop-task-goal').disabled,true);assert.equal(f.$('loop-task-workflow-goal-group').hidden,false);assert.equal(f.$('loop-task-workflow-goal').required,false);assert.equal(f.$('loop-task-workflow-goal').disabled,false);assert.match(f.$('loop-task-workflow-hint').textContent,/entire frozen DAG once.*Go schedules/);
  f.m.picker.loadError='offline';f.m.syncForm();assert.equal(f.$('btn-start-loop').disabled,true);assert.throws(()=>f.m.body());
});
test('workflow count and interval plans POST without a goal or criteria; optional notes use a separate draft',async()=>{
  for(const mode of ['count','interval']) {
    const f=fixture();f.prepare();await tick();f.m.picker.setList([{id:'wf',name:'Demo workflow',steps:[]}]);f.m.picker.setMode('workflow');f.$('loop-task-schedule').value=mode;f.m.syncForm();
    f.$('loop-task-workflow-goal').value='  Workflow-only notes  ';assert.equal(f.m.body().goal,'Workflow-only notes');
    f.m.picker.setMode('bot');assert.equal(f.m.body().goal,'Goal');assert.equal(f.$('loop-task-workflow-goal').disabled,true);
    f.m.picker.setMode('workflow');assert.equal(f.$('loop-task-workflow-goal').value,'  Workflow-only notes  ');assert.equal(f.$('loop-task-goal').value,'Goal');
    f.$('loop-task-workflow-goal').value='';f.$('loop-task-goal').value='';f.$('loop-task-criteria').value='Hidden count draft';
    f.setHandler(async(u,o)=>o?response(job({id:'loop-'+o.body.request_id,workflow_id:'wf',goal:'Run Demo workflow',criteria:'',mode}),201):response([]));await f.m.submit();
    assert.equal(f.writes().length,1);const body=f.writes()[0].options.body;assert.equal(body.goal,'');assert.equal(body.criteria,'');assert.equal(body.workflow_id,'wf');assert.equal(body.assigned_employee_id,undefined);assert.equal(body.mode,mode);assert.equal(f.m.formOpen,false);
    assert.deepEqual(Object.keys(body).sort(),['project_id','title','goal','criteria','mode','max_runs','interval_seconds','workflow_id','request_id'].sort(),'no additional API fields');
  }
});
test('starting a new plan resets advanced options and both mode drafts',async()=>{
  const f=fixture();f.prepare();await tick();f.$('loop-task-stop-early').checked=true;f.$('loop-task-advanced').open=true;f.$('loop-task-workflow-goal').value='Notes';f.$('loop-task-criteria').value='Condition';f.$('loop-task-schedule').value='interval';f.m.syncForm();
  f.m.o.hide('loop-task-modal');await tick();f.m.newPlan();await tick();
  assert.equal(f.$('loop-task-advanced').open,false);assert.equal(f.$('loop-task-stop-early').checked,false);for(const id of ['loop-task-goal','loop-task-workflow-goal','loop-task-criteria'])assert.equal(f.$(id).value,'');
  assert.equal(f.$('loop-task-schedule').value,'count');assert.equal(f.$('loop-task-rounds').value,'3');assert.equal(f.$('loop-task-minutes').value,'5');assert.equal(f.$('loop-task-criteria').required,false);assert.equal(f.$('loop-task-criteria').disabled,true);assert.match(f.$('loop-task-schedule-hint').textContent,/By default, the plan runs all scheduled runs/);
});
test('lost creation acknowledgement only GETs derived ID; reopening and reload cannot bypass lock', async()=>{
  const f=fixture();f.prepare();await tick();f.setHandler(async(u,o)=>{if(o)throw Error('lost acknowledgement');return response([]);});await f.m.submit();await f.m.submit();
  assert.equal(f.writes().length,1);assert.equal(f.m.pending.get('A'),'loop-request-1');assert.equal(f.$('btn-start-loop').disabled,true);assert.match(f.$('loop-task-error').textContent,/uncertain.*may have succeeded/);
  f.m.o.hide('loop-task-modal');await tick();f.m.o.hide('loops-modal');f.m.open();f.m.newPlan();await f.m.submit();assert.equal(f.writes().length,1);assert.equal(f.m.formOpen,false);assert.equal(f.$('btn-create-loop').disabled,true);
  const reopened=fixture(f.saved);reopened.m.open();await tick();reopened.m.newPlan();assert.equal(reopened.m.formOpen,false,'session storage also preserves the lock');
  f.setHandler(async()=>response([job()]));await f.m.load();assert.equal(f.m.pending.size,0);assert.equal(f.$('btn-create-loop').disabled,false);
});
test('uncertain POST reconciles matching ID only, without automatically navigating', async()=>{
  const f=fixture();f.prepare();await tick();f.setHandler(async(u,o)=>{if(o)throw Error('lost');return response([job()]);});await f.m.submit();assert.equal(f.writes().length,1);assert.equal(f.m.pending.size,0);assert.equal(f.selections.length,0);assert.equal(f.m.formOpen,false);
});
test('definite rejection retains form and allows deliberate correction, no automatic retry',async()=>{
  const f=fixture();f.prepare();await tick();f.$('loop-task-stop-early').checked=true;f.$('loop-task-advanced').open=true;f.$('loop-task-criteria').value='Checks pass';f.$('loop-task-workflow-goal').value='Workflow draft';f.m.syncForm();f.setHandler(async()=>response({error:'Invalid bot'},422));await f.m.submit();assert.equal(f.m.pending.size,0);assert.equal(f.writes().length,1);assert.equal(f.m.formOpen,true);assert.equal(f.$('loop-task-goal').value,'Goal');assert.equal(f.$('loop-task-workflow-goal').value,'Workflow draft');assert.equal(f.$('loop-task-stop-early').checked,true);assert.equal(f.$('loop-task-criteria').value,'Checks pass');assert.equal(f.$('loop-task-criteria').required,true);assert.equal(f.$('loop-task-criteria').disabled,false);assert.equal(f.$('loop-task-advanced').open,true);assert.equal(f.writes()[0].options.body.criteria,'Checks pass');assert.match(f.$('loop-task-error').textContent,/Invalid bot/);
});
test('write is single flight, locks form, and cannot late-navigate across project generations',async()=>{
  const f=fixture();f.prepare();await tick();let resolve;f.setHandler((u,o)=>o?new Promise(r=>resolve=r):Promise.resolve(response([])));
  const save=f.m.submit();await f.m.submit();assert.equal(f.writes().length,1);assert.equal(f.$('loop-task-goal').disabled,true);assert.equal(f.m.canClose('loop-task-modal'),false);
  for(const id of ['loop-task-goal','loop-task-workflow-goal','loop-task-criteria','loop-task-stop-early','loop-task-rounds','loop-task-minutes','loop-task-bot','loop-task-workflow','loop-task-schedule']){assert.equal(f.$(id).disabled,true,id);assert.equal(f.$(id).required,false,id);}
  f.setProject({id:'B'});f.m.reset();f.setProject({id:'A'});f.m.open();resolve(response(job(),201));await save;assert.equal(f.selections.length,0);assert.equal(f.m.formOpen,false);assert.equal(f.$('loop-task-modal').classList.contains('active'),false);
});
test('stop/resume sends revision once; stale 409 refreshes without repeating an action',async()=>{
  const f=fixture();f.m.scope='A';f.m.visible=true;f.m.fresh=true;f.m.list=[job()];f.setHandler(async(u,o)=>o?response({error:'stale'},409):response([job({revision:4,status:'paused'})]));await f.m.control(job().id,false);
  assert.equal(f.writes().length,1);assert.equal(f.writes()[0].options.body.revision,1);assert.equal(f.writes()[0].options.body.active,false);assert.equal(f.m.list[0].revision,4);assert.match(f.m.message,/will not be retried/);
  f.setHandler(async(u,o)=>o?response(job({revision:5})):response([job({revision:5})]));await f.m.control(job().id,true);assert.equal(f.writes().length,2);assert.equal(f.writes()[1].options.body.revision,4);assert.equal(f.writes()[1].options.body.active,true);
});
test('resuming requires paused, no current run, and remaining count; interval has no run ceiling',()=>{
  const f=fixture(),can=f.context.window.BotsTeamLoops.resumable;
  assert.equal(can(job()),false);assert.equal(can(job({status:'paused',current_task_id:'busy'})),false);assert.equal(can(job({status:'paused',runs:1001})),false);assert.equal(can(job({status:'paused',runs:1000})),true);assert.equal(can(job({status:'paused',mode:'interval',max_runs:0,runs:999999})),true);
});
test('old background GET cannot roll back a write receipt; unchanged poll preserves action node',async()=>{
  const f=fixture();f.m.scope='A';f.m.visible=true;f.m.fresh=true;f.m.list=[job()];let resolveOld,reads=0;
  f.setHandler((u,o)=>o?Promise.resolve(response(job({revision:2,status:'paused'}))):++reads===1?new Promise(r=>resolveOld=r):Promise.resolve(response([job({revision:2,status:'paused'})])));
  const read=f.m.load();await f.m.control(job().id,false);resolveOld(response([job()]));await read;assert.equal(f.m.list[0].revision,2);
  const button=f.m.cards.get(job().id).node.querySelector('[data-action="resume"]');button.focus();await f.m.load();assert.equal(f.document.activeElement,button);assert.equal(f.m.cards.get(job().id).node.querySelector('[data-action="resume"]'),button);
});
test('polling is visibility-scoped, closes immediately, and ignores cross-project/hidden late responses',async()=>{
  const f=fixture();f.setHandler(async()=>response([job()]));f.m.open();await tick();assert.equal(f.timers.size,1);assert.equal([...f.timers][0].delay,3000);
  f.document.hidden=true;f.document.listeners.visibilitychange();assert.equal(f.timers.size,0);const before=f.calls.length;await f.m.load();assert.equal(f.calls.length,before);
  f.document.hidden=false;f.document.listeners.visibilitychange();await tick();assert.equal(f.timers.size,1);
  let resolve;f.setHandler(()=>new Promise(r=>resolve=r));const old=f.m.load();f.m.o.hide('loops-modal');resolve(response([job({revision:99})]));await old;assert.equal(f.m.list[0].revision,1);assert.equal(f.timers.size,0);
  f.m.visible=true;const cross=f.m.load();f.setProject({id:'B'});f.m.reset();resolve(response([job()]));await cross;assert.equal(f.m.list.length,0);assert.equal(f.timers.size,0);
});
test('render covers five statuses, zero next time, error and safely displays untrusted titles',()=>{
  const f=fixture();f.m.scope='A';f.m.fresh=true;f.m.list=[job({title:'<img onerror=bad>',next_run_at:'0001-01-01T00:00:00Z'}),job({id:'two',current_task_id:'t'}),job({id:'three',status:'paused',last_error:'Offline'}),job({id:'four',status:'completed'}),job({id:'five',status:'exhausted'})];f.m.render();
  const text=f.$('loops-list').textContent;for(const match of [/Waiting/,/Running/,/Paused/,/Completed/,/Runs exhausted/,/Offline/,/<img onerror=bad>/,/Run 0\/1001/])assert.match(text,match);assert.doesNotMatch(text,/0001/);assert.equal(f.$('loops-list').querySelector('img'),null);
});
test('cards distinguish full-count runs, legacy early stopping, and interval per-run conditions',()=>{
  const f=fixture();
  for(const criteria of ['', ' \n ', undefined]) {
    const node=new f.Element('article');f.m.renderJob(node,job({criteria}));const detail=node.querySelector('details');assert.equal(detail.querySelector('summary').textContent,'Task details');assert.equal(detail.querySelectorAll('p').length,1);assert.equal(detail.querySelector('h4'),null);assert.match(node.textContent,/By count · run all scheduled runs/);assert.doesNotMatch(node.textContent,/finish early|stop condition/i);
  }
  const legacy=new f.Element('article');f.m.renderJob(legacy,job());assert.match(legacy.textContent,/By count · can finish early/);assert.equal(legacy.querySelector('h4').textContent,'Stop condition');assert.equal(legacy.querySelector('details').querySelectorAll('p').length,2);
  const interval=new f.Element('article');f.m.renderJob(interval,job({mode:'interval',interval_seconds:60}));assert.match(interval.textContent,/Every 1 min · until stopped manually/);assert.equal(interval.querySelector('h4').textContent,'Per-run completion condition');assert.match(interval.querySelector('summary').textContent,/per-run completion condition/);assert.doesNotMatch(interval.textContent,/stop condition|finish early/i);
  f.setLanguage('zh');f.m.renderJob(legacy,job());assert.match(legacy.querySelector('summary').textContent,/任务说明与停止条件/);assert.equal(legacy.querySelector('h4').textContent,'停止条件');f.m.renderJob(interval,job({mode:'interval',interval_seconds:60}));assert.equal(interval.querySelector('h4').textContent,'本轮完成条件');assert.doesNotMatch(interval.textContent,/停止条件|提前结束/);
});
test('simplified form labels, hints and validation are complete in Chinese and English',async()=>{
  const labels={en:['Task for each run','Advanced settings (optional)','Additional instructions (optional)','Stop early when a condition is met','Stop condition'],zh:['每轮执行什么','高级设置（可选）','补充说明（可选）','满足条件后提前结束','停止条件']};
  for(const language of ['en','zh']) {
    const f=fixture(new Map(),language);f.prepare();await tick();['goal','advanced','workflow-goal','stop-early','criteria'].forEach((id,i)=>assert.equal(f.$(`loop-task-${id}-label`).textContent,labels[language][i]));
    assert.match(f.$('loop-task-schedule-hint').textContent,language==='en'?/By default, the plan runs all scheduled runs/:/默认跑满设定次数/);assert.match(f.$('loop-task-runtime').textContent,language==='en'?/Failure or a blocker still pauses/:/失败或遇阻仍会暂停/);
    f.$('loop-task-goal').value='';assert.throws(()=>f.m.body(),language==='en'?/task for each run/:/每轮执行的任务/);f.$('loop-task-goal').value='Task';f.$('loop-task-stop-early').checked=true;assert.throws(()=>f.m.body(),language==='en'?/stop condition/:/停止条件/);
    f.$('loop-task-schedule').value='interval';f.m.syncForm();assert.match(f.$('loop-task-schedule-hint').textContent,language==='en'?/until you stop it manually/:/直到你手动停止/);assert.equal(f.m.body().criteria,'');
  }
});
test('ordinary list/latest/observe exclude loop_id, explicit Loop survives polls without saving latest',async()=>{
  const f=fixture();f.setHandler(async url=>response(url.includes('archived=1')?[]:[{id:'private-loop',project_id:'A',loop_id:job().id},{id:'normal',project_id:'A',title:'Loop prefix is an ordinary title'}]));await f.c.load();assert.equal(f.c.selected,'normal');assert.equal(f.c.list.length,1);assert.equal(f.c.loopConversations.size,1);
  f.c.selectLoop(job());const count=f.selections.length;await f.c.load();assert.equal(f.c.selected,'private-loop');assert.equal(f.selections.length,count);assert.equal(f.saved.get('botsteam_conversation:A'),'normal');const reads=f.calls.length;f.c.observe(new Set(['private-loop']));assert.equal(f.calls.length,reads);
  f.c.select('normal');assert.equal(f.c.current().loop_id,undefined);f.c.selectLoop(job());f.c.leaveLoop();assert.equal(f.c.selected,'normal');
});
test('normal create exits Loop, late list cannot undo explicit selection, and project reset clears loop view',async()=>{
  const f=fixture();f.c.scope='A';f.c.list=[{id:'normal',project_id:'A'}];let releases=[];
  f.setHandler(()=>new Promise(r=>releases.push(r)));const stale=f.c.load();f.c.selectLoop(job());for(const resolve of releases)resolve(response([{id:'normal',project_id:'A'}]));await stale;assert.equal(f.c.selected,'private-loop');
  f.setHandler(async(u,o)=>response(o?{id:'new',project_id:'A'}:u.includes('archived=1')?[]:[{id:'new',project_id:'A'}]));await f.c.create();assert.equal(f.c.selected,'new');assert.equal(f.c.current().loop_id,undefined);
  f.c.selectLoop(job());f.setProject({id:'B'});f.c.reset();assert.equal(f.c.loopConversations.size,0);assert.equal(f.c.selected,'');assert.equal(f.c.selectLoop(job()),false);
});
test('markup has no fixed count cap; scripts are CSP-safe and styles include narrow/reduced-motion support',()=>{
  const html=source('index.html'),js=source('loops.js'),css=source('loops.css');const count=html.match(/<input[^>]+id="loop-task-rounds"[^>]*>/)[0];assert.doesNotMatch(count,/\bmax=/);assert.match(count,/min="1"/);assert.match(html,/src="loops.js"/);assert.doesNotMatch(js,/innerHTML|\/api\/tasks|setInterval/);assert.match(css,/max-width: 520px/);assert.match(css,/prefers-reduced-motion/);assert.doesNotMatch(css,/transition:\s*all/);
  const advanced=html.match(/<details\b[^>]*id="loop-task-advanced"[^>]*>([\s\S]*?)<\/details>/);assert.ok(advanced);assert.doesNotMatch(advanced[0].split('>')[0],/\bopen(?:\s|=|$)/);assert.match(advanced[1],/id="loop-task-workflow-goal"/);assert.match(advanced[1],/id="loop-task-criteria"/);
  const checkbox=html.match(/<input[^>]+id="loop-task-stop-early"[^>]*>/)[0];assert.match(checkbox,/type="checkbox"/);assert.doesNotMatch(checkbox,/\bchecked(?:\s|=|>)/);
  const criteria=html.match(/<textarea[^>]+id="loop-task-criteria"[^>]*>/)[0];assert.match(criteria,/\bdisabled\b/);assert.doesNotMatch(criteria,/\brequired\b/);assert.match(html,/每轮执行什么 \/ Task for each run/);assert.doesNotMatch(html,/目标 \/ Goal|Acceptance criteria/);
});

test('load error preserves prior rows, disables revision controls, and recovers to a real empty state',async()=>{
  const f=fixture();f.m.scope='A';f.m.visible=true;f.m.list=[job()];f.m.fresh=true;f.setHandler(async()=>{throw Error('offline');});await f.m.load();
  assert.equal(f.m.list.length,1);assert.equal(f.m.fresh,false);assert.match(f.$('loops-feedback').textContent,/offline/);assert.equal(f.m.cards.get(job().id).node.querySelector('[data-action="stop"]').disabled,true);
  f.setHandler(async()=>response([]));await f.m.load();assert.equal(f.m.list.length,0);assert.equal(f.m.fresh,true);assert.match(f.$('loops-list').textContent,/No Loop plans yet/);assert.equal(f.m.error,false);
});
test('late normal create cannot leave a newly selected Loop or survive an A-B-A navigation',async()=>{
  for(const crossProject of [false,true]){
    const f=fixture();f.c.scope='A';let resolve;f.setHandler(()=>new Promise(r=>resolve=r));const creating=f.c.create();
    if(crossProject){f.setProject({id:'B'});f.c.reset();f.setProject({id:'A'});f.c.reset();}
    f.c.selectLoop(job());resolve(response({id:'late-normal',project_id:'A'}));await creating;
    assert.equal(f.c.selected,'private-loop');assert.equal(f.calls.length,1);
  }
});
test('workflow list failures and cross-project responses cannot enable a stale choice',async()=>{
  const f=fixture();f.prepare();await tick();f.m.picker.setMode('workflow');f.setHandler(async()=>{throw Error('offline workflows');});f.m.picker.open();await tick();
  assert.match(f.$('loop-task-workflow-hint').textContent,/offline workflows/);assert.equal(f.$('btn-start-loop').disabled,true);
  let resolve;f.setHandler(()=>new Promise(r=>resolve=r));f.m.picker.open();f.setProject({id:'B'});f.m.reset();resolve(response([{id:'stale',name:'Stale workflow',steps:[]}]));await tick();assert.equal(f.m.picker.list.some(w=>w.id==='stale'),false);
});
test('app keeps Loop on the existing conversation projection, blocks sends, and restores the ordinary draft',async()=>{
  const f=fixture();f.context.navigator={language:'en'};f.context.fetch=async()=>{throw Error('Loop composer must never send');};
  f.context.window.BotsTeamWorkspace={root:p=>p?.root_path};
  const marker='  initSession();';assert.equal(source('app.js').split(marker).length,2);
  f.context.EventSource=class {addEventListener(){} close(){}};
  f.context.window.addEventListener=()=>{}; for(const file of ['i18n.js','roles.js','download-status.js','project-history.js','approvals.js'])vm.runInContext(source(file),f.context);
  vm.runInContext(source('app.js').replace(marker,`globalThis.loopAppTest={
    setup(c){conversationsUI=c;currentProject={id:'A',root_path:'/demo'};currentView={type:'project',id:'A'};currentConversationId='normal';
      renderConversationRail=()=>{};syncTargetPickerWithView=()=>{};filterAndRenderTimeline=()=>{};renderBotWorkspaces=()=>{};renderHeroTeam=()=>{};updateContextBarUI=()=>{};c.o.onSelect=selectConversation;},
    submit:submitCurrentTask, send:handleSendOrStop, inView:taskInCurrentView, current:()=>currentConversationId
  };`),f.context);
  const app=f.context.loopAppTest;app.setup(f.c);f.c.scope='A';f.c.list=[{id:'normal',project_id:'A'}];f.c.selected='normal';f.$('chat-input-text').value='Unsent normal draft';
  f.c.selectLoop(job());assert.equal(app.current(),'private-loop');assert.equal(f.$('chat-input-text').disabled,true);assert.equal(f.$('loop-conversation-banner').hidden,false);
  assert.equal(app.inView({channel:'project',conversation_id:'private-loop'}),true);assert.equal(app.inView({channel:'project',conversation_id:'normal'}),false);assert.equal(app.inView({channel:'direct',conversation_id:'private-loop',assigned_employee_id:'bot'}),false);
  f.$('chat-input-text').value='should never send';await app.submit();await app.send();
  f.c.select('normal');assert.equal(f.$('chat-input-text').value,'Unsent normal draft');assert.equal(f.$('chat-input-text').disabled,false);assert.equal(f.$('loop-conversation-banner').hidden,true);
});
test('a background Loop waiting for an answer or approval is marked on its card and the sidebar entry, never ordinary chats', async()=>{
  const f=fixture(), sync=f.context.window.BotsTeamLoops.syncAttention, loops=new Map([['private-loop',{}]]), button=f.$('btn-new-loop');
  f.setHandler(async()=>response([job({current_task_id:'t1'})]));f.m.open();await tick();await tick();
  assert.match(f.$('loops-list').textContent,/Running/);
  const tasks=[{id:'t1',conversation_id:'private-loop'},{id:'child',conversation_id:'private-loop'},{id:'n1',conversation_id:'normal'}];
  sync({loops,questions:[{id:'q',conversation_id:'normal'}],permissions:[{id:'p',status:'pending',task_id:'n1'}],tasks});
  assert.equal(button.classes.has('has-attention'),false,'ordinary chats keep their own inline prompts');
  sync({loops,questions:[],permissions:[{id:'p',status:'pending',task_id:'child'}],tasks,english:true});
  assert.equal(button.classes.has('has-attention'),true);assert.match(button.title,/1 Loop plan/);assert.match(f.$('loops-list').textContent,/Needs your input.*waiting for your answer or approval/);
  sync({loops,questions:[{id:'q2',conversation_id:'private-loop'}],permissions:[{id:'p',status:'resolved',task_id:'child'}],tasks});
  assert.equal(button.classes.has('has-attention'),true);
  sync({loops,questions:[],permissions:[],tasks});
  assert.equal(button.classes.has('has-attention'),false);assert.equal(button.title,'');assert.equal(button.attributes['aria-description'],undefined);assert.match(f.$('loops-list').textContent,/Running/);assert.doesNotMatch(f.$('loops-list').textContent,/Needs your input/);
  assert.equal(f.writes().length,0,'marking never answers or approves');
});
test('optional end time is sent as an instant after the first run; cards show it and Bot-created plans', async()=>{
  const f=fixture();f.prepare();await tick();f.$('loop-task-schedule').value='interval';f.$('loop-task-minutes').value='60';f.m.syncForm();
  assert.equal(f.m.body().ends_at,undefined,'no end time by default');
  const pad=n=>String(n).padStart(2,'0'), local=d=>`${d.getFullYear()}-${pad(d.getMonth()+1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
  f.$('loop-task-ends').value=local(new Date(Date.now()+30*60000));assert.throws(()=>f.m.body(),/after the first run/);
  const later=new Date(Date.now()+5*3600000);f.$('loop-task-ends').value=local(later);const body=f.m.body();
  assert.equal(Math.abs(Date.parse(body.ends_at)-later.getTime())<60000,true);
  const node=new f.Element('article'),end=new Date(Date.now()+3600000).toISOString();
  f.m.renderJob(node,job({mode:'interval',interval_seconds:3600,criteria:'',ends_at:end,created_by_task_id:'task_chat'}));
  assert.match(node.textContent,/until the end time/);assert.match(node.textContent,/End time/);assert.match(node.textContent,/A Bot, from a chat/);
  f.m.renderJob(node,job({status:'completed',ends_at:new Date(Date.now()-1000).toISOString()}));assert.match(node.textContent,/End time reached/);
  assert.equal(f.context.window.BotsTeamLoops.resumable(job({status:'paused',mode:'interval',ends_at:new Date(Date.now()-1000).toISOString()})),false);
});

test('optional usage limit is sent in tokens and shown with what was used', async()=>{
  const f=fixture();f.prepare();await tick();f.m.syncForm();const field=f.$('loop-task-usage');
  assert.equal('max_tokens' in f.m.body(),false,'no limit by default');
  for(const [value,want] of [['2.5',2500000],['0.01',10000],['0.29',290000]]) {field.value=value;assert.equal(f.m.body().max_tokens,want);}
  for(const bad of ['0','-1','abc','1e30']) {field.value=bad;assert.throws(()=>f.m.body(),/above 0/);}
  field.value='';field.validity={badInput:true};assert.throws(()=>f.m.body(),/above 0/);
  const node=new f.Element('article'), paused=job({status:'paused',max_tokens:2500000,tokens_used:2610000,last_error:'Usage limit reached. Resuming allows the same amount again.'});
  f.m.renderJob(node,paused);assert.match(node.textContent,/2\.61M of 2\.5M tokens used/);assert.match(node.textContent,/Resuming allows the same amount again/);
  f.setLanguage('zh');f.m.renderJob(node,paused);assert.match(node.textContent,/已用 2\.61M \/ 2\.5M Token/);assert.match(node.textContent,/恢复后可再用同样的额度/);
  assert.equal(f.context.window.BotsTeamLoops.resumable(paused),true);
  f.m.renderJob(node,job());assert.doesNotMatch(node.textContent,/Token|用量/);
});

test('sidebar lists only current plans of the selected project and opens their conversation; ended plans fold away in the panel',async()=>{
  const f=fixture(),jobs=[job({id:'loop-a',conversation_id:'loop-c-a',title:'Running plan',current_task_id:'t1'}),job({id:'loop-b',conversation_id:'loop-c-b',title:'Paused plan',status:'paused'}),job({id:'loop-c',conversation_id:'loop-c-c',title:'Ended plan',status:'exhausted'}),job({id:'loop-x',project_id:'B',conversation_id:'loop-c-x',title:'Other project'})];
  f.setHandler(async url=>url.startsWith('/api/loops')?response(jobs):response([]));
  await f.c.load();await tick();
  assert.deepEqual(f.c.loops.current('A').map(item=>item.id),['loop-a','loop-b'],'ended and other-project plans stay out of the sidebar');
  const rail=new f.Element();f.c.render(rail);
  const rows=rail.querySelectorAll('*').filter(node=>node.dataset.conversationId?.startsWith('loop-c-'));
  assert.deepEqual(rows.map(row=>row.dataset.conversationId),['loop-c-a','loop-c-b']);
  assert.match(rail.textContent,/Running plan.*Running.*Paused plan.*Paused/);
  rows[1].children[0].listeners.click();assert.equal(f.c.selected,'loop-c-b');assert.deepEqual(f.selections,['loop-c-b']);
  const reads=f.calls.length;await f.c.loops.load();assert.equal(f.calls.length,reads,'status polls are throttled');
  f.m.open();await tick();await tick();
  const [none,live,ended]=f.$('loops-list').children;
  assert.equal(none.hidden,true);assert.equal(live.children.length,2,'current plans stay in view');
  assert.equal(ended.hidden,false);assert.match(ended.children[0].textContent,/Ended 1/);assert.match(ended.textContent,/Ended plan/);assert.doesNotMatch(live.textContent,/Ended plan/);
});

test('disabled Bots keep their history and stop action but cannot create or resume plans or run a workflow',async()=>{
  const f=fixture(), [worker,leader]=f.m.o.employees(); Object.assign(worker,{enabled:false,provider_id:'p',model_id:'m'});
  f.prepare(); await tick(); assert.ok(!f.$('loop-task-bot').children.some(option=>option.value===worker.id)); assert.throws(()=>f.m.body(),/enabled Bot/);
  const flow={id:'w',name:'Frozen',steps:[{key:'s',employee_id:'bot',title:'Process'}]}; f.m.picker.setList([flow]); f.m.picker.setMode('workflow');
  assert.ok(!f.$('loop-task-workflow').children.some(option=>option.value===flow.id)); f.$('loop-task-workflow').value=flow.id; assert.throws(()=>f.m.body(),/available workflow/);
  const paused=job({status:'paused'}), card=new f.Element('article'); f.m.fresh=true; f.m.renderJob(card,paused);
  assert.match(card.textContent,/Demo Bot/); assert.equal(card.querySelector('[data-action="resume"]').disabled,true);
  f.m.list=[paused]; await f.m.control(paused.id,true); assert.equal(f.writes().length,0);
  f.m.renderJob(card,job()); assert.equal(card.querySelector('[data-action="view"]').disabled,false); assert.equal(card.querySelector('[data-action="stop"]').disabled,false);
  worker.enabled=true; leader.enabled=false; assert.equal(f.m.picker.usable(flow),false); f.m.picker.setMode('bot'); assert.equal(f.m.body().assigned_employee_id,worker.id);
});
