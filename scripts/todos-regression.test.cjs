const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const {test} = require('node:test');

class Element {
  constructor(tag='div') { this.tagName=tag;this.children=[];this.listeners={};this.attributes={};this._text='';this.hidden=false;this.className='';const classes=new Set();this.classList={toggle:(x,on)=>on?classes.add(x):classes.delete(x),contains:x=>classes.has(x)}; }
  set textContent(value) {this._text=String(value);this.children=[];}
  get textContent() {return this._text+this.children.map(c=>c.textContent).join('');}
  appendChild(child) {this.children.push(child);return child;}
  append(...children) {children.forEach(c=>this.appendChild(c));}
  replaceChildren(...children) {this._text='';this.children=[];this.append(...children);}
  addEventListener(key,fn) {this.listeners[key]=fn;}
  setAttribute(key,value) {this.attributes[key]=value;}
  querySelector(selector) { return all(this).find(c=>selector.startsWith('.') && c.className.split(' ').includes(selector.slice(1))) || null; }
  focus(options) { this.focusOptions=options; if (this.ownerDocument) this.ownerDocument.activeElement=this; }
}
const all=el=>el.children.flatMap(c=>[c,...all(c)]);
const find=(el,cls)=>all(el).filter(c=>c.className.split(' ').includes(cls));
const source=fs.readFileSync(path.join(__dirname,'../web/todos.js'),'utf8');
function load() {
  const document={activeElement:null,createElement:tag=>{const el=new Element(tag);el.ownerDocument=document;return el;}};
  const context={window:{},document};vm.createContext(context);
  vm.runInContext(source,context);return context.window.BotsTeamTodos;
}
const T=load();
const names={bot_leader:'Leader',bot_frontend:'Frontend',bot_backend:'Backend'};
const todo=(content,status)=>({content,status});

test('todo_update payloads are parsed strictly; malformed history is ignored',()=>{
  assert.deepEqual(JSON.parse(JSON.stringify(T.parse('{"todos":[{"content":"a","status":"pending","priority":"high"}]}'))),[{content:'a',status:'pending'}]);
  assert.deepEqual(JSON.parse(JSON.stringify(T.parse('{"todos":[]}'))),[]);
  for(const bad of ['nope','{}','{"todos":[{"content":"a","status":"done"}]}','{"todos":[{"content":1,"status":"pending"}]}',JSON.stringify({todos:Array(51).fill({content:'x',status:'pending'})})])assert.equal(T.parse(bad),null,bad);
});

test('dock shows only the newest turn: root first, then its members; older turns never leak',()=>{
  const tasks=[
    {id:'old',created_at:'2026-10-28T10:00:00Z',assigned_employee_id:'bot_leader'},
    {id:'root',created_at:'2026-10-28T11:00:00Z',assigned_employee_id:'bot_leader'},
    {id:'fe',parent_id:'root',created_at:'2026-10-28T11:01:00Z',assigned_employee_id:'bot_frontend'},
    {id:'be',parent_id:'root',created_at:'2026-10-28T11:00:30Z',assigned_employee_id:'bot_backend'}];
  const lists=new Map([['old',[todo('stale','pending')]],['fe',[todo('ui','in_progress')]],['root',[todo('plan','completed')]],['be',[todo('api','completed')]]]);
  const sel=T.select(tasks,lists);
  assert.equal(sel.rootID,'root');
  assert.deepEqual(sel.groups.map(g=>g.task.id),['root','be','fe']);
  assert.equal(T.select(tasks,new Map([['old',[todo('stale','pending')]]])),null,'a newer turn without a checklist hides the old one');
  assert.equal(T.select([],lists),null);
});

test('a follow-up queued behind the active turn does not hide that turn\'s live checklist',()=>{
  // Real case: Leader waiting on members, a member running with todos, the user queues the next turn.
  const active={id:'root',status:'pending',phase:'waiting_children',run_id:'run_leader',created_at:'2026-12-03T20:21:09Z',assigned_employee_id:'bot_leader'};
  const member={id:'qa',parent_id:'root',status:'running',phase:'running',run_id:'run_qa',created_at:'2026-12-03T20:41:16Z',assigned_employee_id:'bot_frontend'};
  const lists=new Map([['qa',[todo('verify','in_progress')]]]);
  for(const next of [{status:'pending'},{status:'pending',phase:'queued'}]){
    const queued={id:'next',created_at:'2026-12-03T20:36:34Z',assigned_employee_id:'bot_leader',...next};
    const sel=T.select([active,queued,member],lists);
    assert.equal(sel?.rootID,'root',JSON.stringify(next));
    assert.deepEqual(sel.groups.map(g=>g.task.id),['qa']);
  }
  const started={id:'next',status:'running',phase:'running',run_id:'run_next',created_at:'2026-12-03T20:36:34Z',assigned_employee_id:'bot_leader'};
  assert.equal(T.select([active,started,member],lists),null,'once the next turn really starts it owns the dock');
});

test('live dock clears on a settled turn without deleting history or hiding active children',()=>{
  const root={id:'root',status:'running',created_at:'2026-10-28T11:00:00Z'},child={id:'child',parent_id:'root',status:'running'};
  const lists=new Map([['root',[todo('plan','completed')]],['child',[todo('work','in_progress')]]]);
  assert.equal(T.select([root,child],lists).groups.length,2);
  for(const state of ['completed','failed','cancelled','interrupted']){
    assert.ok(T.select([{...root,status:state},child],lists),'an active child keeps the dock visible');
    assert.equal(T.select([{...root,status:state},{...child,status:'completed'}],lists),null,state);
  }
  assert.equal(lists.size,2,'settling the turn never deletes persisted checklist data');
  assert.ok(T.select([{...root,status:'running'},{...child,status:'completed'}],lists),'new run in the same task may show new live work');
});
test('each settled member leaves the dock immediately while other Bots keep their lists and expansion',()=>{
  const tasks=[{id:'root',status:'running',assigned_employee_id:'bot_leader'},
    {id:'done',parent_id:'root',status:'running',assigned_employee_id:'bot_frontend'},
    {id:'live',parent_id:'root',status:'running',assigned_employee_id:'bot_backend'}];
  const lists=new Map(tasks.map(task=>[task.id,[todo(task.id,'in_progress')]]));
  const el=new Element('section'),dock=new T.TodoDock(el,{language:()=>'en',name:id=>names[id]});
  dock.render(T.select(tasks,lists));find(el,'todo-dock-header')[2].listeners.click();
  const active=find(el,'todo-dock-header')[2];
  for(const status of ['completed','failed','cancelled','interrupted']){
    const selection=T.select(tasks.map(task=>task.id==='done'?{...task,status}:task),lists);
    assert.deepEqual(selection.groups.map(group=>group.task.id),['root','live'],status);
    dock.render(selection);assert.equal(find(el,'todo-dock-header').length,2);assert.equal(find(el,'todo-dock-header')[1],active);
    assert.equal(active.attributes['aria-expanded'],'true');assert.equal(lists.get('done')[0].content,'done','history remains intact');
  }
  assert.equal(T.select([{...tasks[0]}, {...tasks[1],status:'completed'}],new Map([['done',lists.get('done')]])),null,'finished member-only lists cannot keep an empty live dock open');
});

test('collapsed header names the owning Bot without progress; expanding preserves each item status as text',()=>{
  const el=new Element('section');const dock=new T.TodoDock(el,{language:()=>'zh',name:id=>names[id]});
  const sel={rootID:'r',groups:[{task:{id:'r',assigned_employee_id:'bot_leader'},todos:[todo('读需求','completed'),todo('<img src=x onerror=alert(1)>','in_progress'),todo('跑测试','pending'),todo('旧方案','cancelled')]}]};
  dock.render(sel);
  assert.equal(el.hidden,false);
  const header=find(el,'todo-dock-header')[0];
  assert.equal(find(el,'todo-dock-owner')[0].textContent,names.bot_leader,'a single checklist still says whose it is');
  assert.equal(find(el,'todo-dock-label')[0].textContent,'工作清单');
  assert.equal(find(el,'todo-dock-current')[0].textContent,'<img src=x onerror=alert(1)>','model text stays literal text');
  assert.equal(header.attributes['aria-expanded'],'false');
  assert.equal(find(el,'todo-dock-list')[0].hidden,true);
  header.listeners.click();
  assert.equal(find(el,'todo-dock-list')[0].hidden,false);
  assert.equal(find(el,'todo-dock-current').length,0,'expanded view does not repeat the current step in the header');
  const rows=find(el,'todo-dock-row');
  assert.deepEqual(rows.map(r=>r.className),['todo-dock-row is-completed','todo-dock-row is-in_progress','todo-dock-row is-pending','todo-dock-row is-cancelled']);
  assert.deepEqual(find(el,'todo-dock-group').map(g=>g.textContent),[names.bot_leader],'expanded rows sit under their Bot without completion counts');
  assert.doesNotMatch(source,/innerHTML|insertAdjacentHTML/);
});

test('each Bot has its own stable neutral header and independent expansion; new turns reset',()=>{
  const el=new Element('section');const dock=new T.TodoDock(el,{language:()=>'en',name:id=>names[id]});
  const groups=[{task:{id:'r',assigned_employee_id:'bot_leader'},todos:[todo('plan','completed')]},{task:{id:'c',assigned_employee_id:'bot_frontend'},todos:[todo('page','in_progress')]}];
  dock.render({rootID:'r',groups:[groups[0]]});find(el,'todo-dock-header')[0].listeners.click();
  dock.render({rootID:'r',groups});const headers=find(el,'todo-dock-header');
  assert.deepEqual(find(el,'todo-dock-owner').map(n=>n.textContent),['Leader','Frontend']);
  assert.deepEqual(find(el,'todo-dock-label').map(n=>n.textContent),['Checklist','Checklist']);
  assert.equal(headers[0].attributes['aria-expanded'],'true','Leader keeps its open checklist when a member arrives');
  assert.equal(headers[1].attributes['aria-expanded'],'false');
  assert.notEqual(headers[0].attributes['aria-controls'],headers[1].attributes['aria-controls']);
  headers[1].listeners.click();
  assert.deepEqual(find(el,'todo-dock-list').map(n=>n.hidden),[false,false]);
  dock.render({rootID:'r',groups:JSON.parse(JSON.stringify(groups))});
  assert.equal(find(el,'todo-dock-header')[0],headers[0]);
  dock.render({rootID:'next',groups:[{task:{id:'next',assigned_employee_id:'bot_leader'},todos:[todo('a','completed'),todo('b','cancelled')]}]});
  assert.equal(find(el,'todo-dock-list')[0].hidden,true);
  assert.equal(find(el,'todo-dock-label')[0].textContent,'Checklist');
  dock.render(null);assert.equal(el.hidden,true);
});

test('updates keep an expanded checklist scroll position and header focus',()=>{
  const el=new Element('section');const dock=new T.TodoDock(el,{language:()=>'en',name:id=>names[id]});
  const selection={rootID:'r',groups:[{task:{id:'r',assigned_employee_id:'bot_leader'},todos:[todo('step','in_progress')]}]};
  dock.render(selection);find(el,'todo-dock-header')[0].listeners.click();
  const header=find(el,'todo-dock-header')[0], list=find(el,'todo-dock-list')[0];
  header.focus();list.scrollTop=72;
  dock.render({rootID:'r',groups:[{...selection.groups[0],todos:[todo('step','completed'),todo('next','in_progress')]}]});
  const nextHeader=find(el,'todo-dock-header')[0];
  assert.equal(find(el,'todo-dock-list')[0].scrollTop,72);
  assert.equal(nextHeader.ownerDocument.activeElement,nextHeader);
  assert.equal(nextHeader.attributes['aria-expanded'],'true');
  assert.equal(nextHeader.focusOptions?.preventScroll,true,'restoring header focus must not pull the outer scroll region back to the top');
  dock.render(null);
  dock.render({rootID:'r',groups:[{...selection.groups[0],todos:[todo('step','completed')]}]});
  assert.equal(find(el,'todo-dock-header')[0].attributes['aria-expanded'],'true','temporary empty view must not collapse the same turn');
});

test('app wires todo_update events into the stream and the dock above the composer',()=>{
  const app=fs.readFileSync(path.join(__dirname,'../web/app.js'),'utf8');
  const html=fs.readFileSync(path.join(__dirname,'../web/index.html'),'utf8');
  assert.match(app,/ev\.type === "todo_update"\) \{ const todos = window\.BotsTeamTodos\?\.parse\(ev\.payload\); if \(todos\) stream\.todos = todos; \}/);
  assert.match(app,/renderTimeline\(filtered\);\n\s+renderTodoDock\(filtered\);/);
  assert.match(app,/"team_plan","todo_update","tool_execution_start"/);
  assert.ok(html.indexOf('id="todo-dock"')<html.indexOf('id="chat-input-text"'),'dock sits above the composer');
  assert.ok(html.indexOf('src="todos.js"')<html.indexOf('src="app.js"'));
  const ext=fs.readFileSync(path.join(__dirname,'../resources/extensions/control.ts'),'utf8');
  assert.match(ext,/todo_write: \{ description: "Keep this run's visible working checklist/);
});

test('one outer scroll region keeps every Bot checklist accessible and preserves position across replacements',()=>{
  const el=new Element('section'),replace=el.replaceChildren.bind(el);el.replaceChildren=(...children)=>{el.scrollTop=0;replace(...children);};
  const dock=new T.TodoDock(el,{language:()=>'zh',name:id=>names[id]});
  const groups=[{task:{id:'r',assigned_employee_id:'bot_leader'},todos:[todo('plan','in_progress')]},{task:{id:'c',assigned_employee_id:'bot_frontend'},todos:Array.from({length:7},(_,i)=>todo(`row ${i}`,'pending'))}];
  dock.render({rootID:'r',groups:[groups[0]]});find(el,'todo-dock-header')[0].listeners.click();el.scrollTop=40;
  dock.render({rootID:'r',groups:[{...groups[0],todos:[todo('plan','completed'),todo('next','in_progress')]}]});assert.equal(el.scrollTop,40);
  dock.render({rootID:'r',groups});find(el,'todo-dock-header')[1].listeners.click();el.scrollTop=180;
  dock.render({rootID:'r',groups:[...groups,{task:{id:'be',assigned_employee_id:'bot_backend'},todos:[todo('backend','pending')]}]});
  assert.equal(el.scrollTop,180);assert.equal(el.attributes.tabindex,'0');assert.equal(find(el,'todo-dock-row').length,9);
  const css=fs.readFileSync(path.join(__dirname,'../web/style.css'),'utf8');
  assert.match(css,/\.composer-inbox > \.todo-dock:not\(\[hidden\]\)\s*\{[^}]*overflow: auto;/);
  assert.match(css,/\.composer-inbox > \.todo-dock \.todo-dock-list:not\(\[hidden\]\)\s*\{[^}]*max-height: none;[^}]*overflow: visible;/);
});

test('checklist completion and cancellation never become a progress estimate or progress bar',()=>{
  for (const language of ['en','zh']) for (const statuses of [['pending'],['completed','in_progress','pending'],['completed','completed'],['cancelled','cancelled']]) {
    const el=new Element('section'),styleWrites=[];el.style={setProperty:(...args)=>styleWrites.push(args)};
    const dock=new T.TodoDock(el,{language:()=>language,name:id=>names[id]});
    dock.render({rootID:'r',groups:[{task:{id:'r',assigned_employee_id:'bot_leader'},todos:statuses.map((status,index)=>todo(`item ${index}`,status))}]});
    assert.equal(find(el,'todo-dock-label')[0].textContent,language==='en'?'Checklist':'工作清单');
    assert.equal(find(el,'todo-dock-symbol')[0].textContent,'≡');
    assert.doesNotMatch(find(el,'todo-dock-header')[0].textContent,/\d+\s*\/\s*\d+|\d+\s*%/);
    find(el,'todo-dock-header')[0].listeners.click();
    assert.deepEqual(find(el,'todo-dock-group').map(group=>group.textContent),['Leader']);
    assert.deepEqual(find(el,'todo-dock-row-symbol').map(mark=>mark.attributes['aria-label']),statuses.map(status=>dock.statusLabel(status)));
    assert.equal(styleWrites.length,0,'item counts never drive a visual progress value');
  }
  const css=fs.readFileSync(path.join(__dirname,'../web/style.css'),'utf8');
  assert.doesNotMatch(source,/--todo-progress/);
  assert.doesNotMatch(css,/--todo-progress|\.todo-dock::before/);
});
