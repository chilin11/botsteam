const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const {test} = require('node:test');
class Element {
  constructor(tag='div') { this.tagName=tag;this.children=[];this.dataset={};this.listeners={};this.attributes={};this._text='';this.open=false;const classes=new Set();this.classList={add:x=>classes.add(x),remove:x=>classes.delete(x),contains:x=>classes.has(x),toggle:(x,on)=>on?classes.add(x):classes.delete(x)}; }
  set textContent(value) {this._text=String(value);for(const c of this.children)c.parentNode=null;this.children=[];}
  get textContent() {return this._text+this.children.map(c=>c.textContent).join('');}
  appendChild(child) {return this.insertBefore(child,null);}
  insertBefore(child,before) {child.parentNode?.children.splice(child.parentNode.children.indexOf(child),1);const i=before?this.children.indexOf(before):-1;this.children.splice(i<0?this.children.length:i,0,child);child.parentNode=this;return child;}
  remove() {if(this.parentNode){this.parentNode.children.splice(this.parentNode.children.indexOf(this),1);this.parentNode=null;}}
  append(...children) {children.forEach(c=>this.appendChild(c));}
  replaceChildren(...children) {this._text='';for(const c of this.children)c.parentNode=null;this.children=[];this.append(...children);}
  addEventListener(key,fn) {this.listeners[key]=fn;}
  setAttribute(key,value) {this.attributes[key]=value;}
}
const descendants=el=>el.children.flatMap(c=>[c,...descendants(c)]);
const tick=()=>new Promise(resolve=>setImmediate(resolve));
function fixture() {
  const requests=[],opens=[];let project={id:'A',root_path:'/work/A'},language='en';
  let api=async url=>({ok:true,json:async()=>({task_id:'root',project_id:'A',members:[
    {task_id:'c1',employee_id:'fe',status:'completed',changed_files:['src/a.js','/work/A/src/b.js','../escape'],observed:true,shell:false},
    {task_id:'c2',employee_id:'be',status:'failed',changed_files:['src/a.js'],observed:true,shell:true},
    {task_id:'c3',employee_id:'old',status:'completed',changed_files:['legacy.txt'],observed:false,shell:false}]})});
  const context={window:{},document:{createElement:tag=>new Element(tag),getElementById:()=>new Element()}};vm.createContext(context);
  for(const file of ['dom.js','remote.js','file-actions.js','workbench.js','turn-changes.js','messages.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),context);
  const names={fe:'Frontend',be:'Backend',old:'Legacy'};
  const ui=new context.window.BotsTeamTurnChanges({api:url=>{requests.push(url);return api(url);},project:()=>project,language:()=>language,open:p=>opens.push(p),name:id=>names[id]});
  return {ui,requests,opens,Footer:context.window.BotsTeamTurnChanges.footer,Projection:context.window.BotsTeamMessageProjection,setProject:p=>{project=p;},setLanguage:l=>{language=l;},setAPI:fn=>{api=fn;}};
}
const group=(statuses,id='root')=>({id,children:statuses.map((status,i)=>({id:`c${i+1}`,status,updated_at:`t${i}`}))});

test('turn summary waits for settled members and is collapsed by default until expanded',async()=>{
  const f=fixture();
  assert.equal(f.ui.card(group(['completed','running'])),null);assert.equal(f.ui.card({id:'solo',children:[]},true),null);
  const older=f.ui.card(group(['completed'],'older'),false);assert.equal(older.open,false);assert.equal(f.requests.length,0,'historical turns are not fetched until expanded');
  const card=f.ui.card(group(['completed','failed','completed']),true);
  assert.equal(card.open,false,'leader file changed is collapsed by default to avoid clutter');
  card.open=true;card.listeners.toggle();await tick();
  assert.deepEqual(f.requests,['/api/tasks/root/changes']);
  assert.match(card.textContent,/3 files · 3 members/);
  const rows=descendants(card).filter(el=>el.className==='turn-changes-row');
  assert.deepEqual(rows.map(row=>row.children[0].textContent),['src/a.js','src/b.js','legacy.txt'],'paths are normalized, deduplicated and traversal is dropped');
  assert.match(rows[0].textContent,/Frontend, Backend · edited by several · includes unfinished work/);assert.equal(rows[0].dataset.incomplete,'true');
  assert.match(card.textContent,/Legacy are legacy member reports/);assert.match(card.textContent,/Backend ran or attempted shell commands/);assert.match(card.textContent,/not the current Git state/);
  rows[1].listeners.click();assert.deepEqual(f.opens,['src/b.js']);
});

test('re-render, language switch and reopen reuse the same request; member change refetches',async()=>{
  const f=fixture(),g=group(['completed','failed','completed']);
  const card=f.ui.card(g,true);card.open=true;card.listeners.toggle();await tick();assert.equal(f.ui.card(g,true),card);
  f.setLanguage('zh');f.ui.card(g,true);assert.match(card.textContent,/本轮改动/);assert.match(card.textContent,/3 个文件 · 3 位成员/);
  card.open=false;card.listeners.toggle();card.open=true;card.listeners.toggle();await tick();assert.equal(f.requests.length,1);
  f.ui.card({id:'root',children:[...g.children].reverse()},true);await tick();assert.equal(f.requests.length,1,'member order from replay must not refetch');
  const changed=group(['completed','failed','completed']);changed.children[1].updated_at='retried';f.ui.card(changed,true);await tick();assert.equal(f.requests.length,2);
});

test('failed reads can be retried and late responses never fill another project',async()=>{
  const f=fixture();f.setAPI(async()=>({ok:false,status:500,json:async()=>({error:'db busy'})}));
  const card=f.ui.card(group(['completed']),true);card.open=true;card.listeners.toggle();await tick();assert.match(card.textContent,/db busy/);
  f.setAPI(async()=>({ok:true,json:async()=>({task_id:'root',project_id:'A',members:[]})}));
  descendants(card).find(el=>el.tagName==='button').listeners.click();await tick();assert.match(card.textContent,/No file changes recorded/);assert.equal(f.requests.length,2);
  let finish;f.setAPI(()=>new Promise(resolve=>{finish=resolve;}));const late=f.ui.card(group(['completed'],'late'),true);late.open=true;late.listeners.toggle();
  f.setProject({id:'B',root_path:'/work/B'});f.ui.reset();
  finish({ok:true,json:async()=>({task_id:'late',project_id:'A',members:[{task_id:'c1',employee_id:'fe',status:'completed',changed_files:['secret.txt'],observed:true}]})});await tick();await tick();
  assert.doesNotMatch(late.textContent,/secret\.txt/);
  f.setAPI(async()=>({ok:true,json:async()=>({task_id:'root',project_id:'A',members:[]})}));const wrong=f.ui.card(group(['completed']),true);wrong.open=true;wrong.listeners.toggle();await tick();assert.match(wrong.textContent,/different task or project/);
});

test('direct turn lists literal files written by every Run, with no extra summary request',()=>{
  const f=fixture(), p=new f.Projection(), task={id:'solo',project_id:'A',status:'completed',assigned_employee_id:'fe',created_at:'2025-01-01T00:00:00Z'};
  let id=0;const ev=(run,type,data)=>p.ingest({id:++id,task_id:task.id,run_id:run,type,payload:JSON.stringify(data),created_at:task.created_at});
  const file=path=>({toolName:'edit',toolCallId:path,args:{path},isError:false});
  ev('initial','tool_execution_start',file('missing-end.txt'));
  ev('initial','tool_execution_end',file('/work/A/docs/a#b%25.md'));
  ev('initial','tool_execution_end',{...file('failed.txt'),isError:true});
  ev('initial','tool_execution_end',{...file('unconfirmed.txt'),outcomeUnconfirmed:true});
  ev('resume','run_starting',{});
  ev('resume','tool_execution_end',{...file('fallback.txt'),changedPaths:['one.txt','two.txt','one.txt']});
  ev('resume','task_completed',{reply:'finished'});
  const g=p.group(p.project([task]),[task])[0];
  const card=f.ui.card(g), rows=descendants(card).filter(el=>el.className==='turn-changes-row');
  assert.equal(card.open,false);assert.match(card.textContent,/3 files/);
  assert.deepEqual(rows.map(row=>row.children[0].textContent),['docs/a#b%25.md','one.txt','two.txt']);
  rows[0].listeners.click();assert.deepEqual(f.opens,['docs/a#b%25.md']);
  card.open=true;card.listeners.toggle();assert.deepEqual(f.requests,[]);
  assert.equal(f.ui.card(g),card);assert.equal(descendants(card).filter(el=>el.className==='turn-changes-row')[0],rows[0],'rerender should preserve the focused row');
});

test('team changes combine coordinator writes and member deliveries without duplicating the file',async()=>{
  const f=fixture(), root={id:'root',project_id:'A',status:'completed',assigned_employee_id:'fe'};
  const g={...group(['completed','failed','completed']),root,entries:[{kind:'user',task:root,changedFiles:['src/a.js','leader-only.js']}]};
  const card=f.ui.card(g);card.open=true;card.listeners.toggle();await tick();
  const rows=descendants(card).filter(el=>el.className==='turn-changes-row');
  assert.deepEqual(rows.map(row=>row.children[0].textContent),['src/a.js','leader-only.js','src/b.js','legacy.txt']);
  assert.match(rows[0].textContent,/View diff/);
});

test('footer and single-Bot chats render turn change cards directly without any pending-review badge',()=>{
  const f=fixture(),p=new f.Projection(),task={id:'solo',project_id:'A',status:'completed',assigned_employee_id:'fe',created_at:'2025-01-01T00:00:00Z'};
  p.ingest({id:0.5,task_id:'solo',run_id:'r',type:'run_starting',payload:'{}',created_at:task.created_at});
  p.ingest({id:1,task_id:'solo',run_id:'r',type:'tool_execution_end',payload:JSON.stringify({toolName:'write',toolCallId:'w',args:{path:'a.txt'},isError:false}),created_at:task.created_at});
  p.ingest({id:2,task_id:'solo',run_id:'r',type:'task_completed',payload:'{}',created_at:task.created_at});
  const g=p.group(p.project([task]),[task])[0],card=f.ui.single(g);
  assert.equal(card,f.ui.card(g));
  assert.equal(card.children[0].children.some(el=>el.className==='turn-review-pending'),false);
  assert.equal(f.ui.single(group(['running'],'busy')),null);
  const footer=f.Footer(g,[card]);
  assert.equal(footer.children[0].children.some(el=>el.className==='turn-review-pending'),false);
  assert.equal(f.Footer(group(['running'],'none'),[null]),null);
});

test('app wiring: turn footer and single-Bot layout wire turn changes without review badge helpers',()=>{
  const app=fs.readFileSync(path.join(__dirname,'../web/app.js'),'utf8');
  assert.match(app,/conversationUI\.footer = \(group,latest\) => window\.BotsTeamTurnChanges\.footer\(group,\[[^\n]*\]\);/);
  assert.match(app,/turnChangesUI\?\.single\(group\)/);
  assert.match(app,/onStatus:\(\)=>\{renderConversationRail\(\);approvals\.renderElsewhere\(\);\}/);
  assert.doesNotMatch(app,/reviewBadge|turnNeedsReview|reviewStatusChanged|reviewRows/);
});
