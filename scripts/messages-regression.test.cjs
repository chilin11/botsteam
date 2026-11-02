const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict'),{test}=require('node:test');
const create=()=>{const c={window:{}};vm.createContext(c);vm.runInContext(fs.readFileSync(require('node:path').join(__dirname,'../web/messages.js'),'utf8'),c);return new c.window.BotsTeamMessageProjection();};
const task={id:'leader',title:'Goal',description:'Do work',mode:'leader',status:'running',created_at:'2026-01-01T00:00:00Z'};
const ev=(id,type,run_id,payload,time=id)=>({id,type,run_id,payload,task_id:task.id,created_at:`2026-01-01T00:00:${String(time).padStart(2,'0')}Z`});
test('streaming merges by run; replay does not duplicate and completion keeps the original position',()=>{const p=create();p.ingest(ev(1,'run_starting','run1',''));p.ingest(ev(2,'text_delta','run1','Hello '));p.ingest(ev(3,'text_delta','run1','world'));p.ingest(ev(3,'text_delta','run1','world'));let rows=p.project([task]);const before=rows.find(r=>r.kind==='reply');assert.equal(before.text,'Hello world');p.ingest(ev(4,'task_completed','run1',JSON.stringify({summary:'Done'})));rows=p.project([{...task,status:'completed',result_summary:'Done',updated_at:'2026-01-01T00:05:00Z'}]);const after=rows.find(r=>r.kind==='reply');assert.equal(after.id,before.id);assert.equal(after.time,before.time);assert.equal(after.text,'Done');});
test('Leader initial plan and final summary use distinct real run identities',()=>{const p=create();p.ingest(ev(1,'run_starting','run1',''));p.ingest(ev(2,'text_delta','run1','I will split the work.'));p.ingest(ev(3,'team_plan','',JSON.stringify({summary:'Build then review',tasks:[{title:'Page'}]})));p.ingest(ev(4,'run_starting','run2',''));p.ingest(ev(5,'text_delta','run2','Consolidated results'));p.ingest(ev(6,'task_completed','run2',JSON.stringify({summary:'Final'})));const rows=p.project([{...task,status:'completed',result_summary:'Final'}]);assert.deepEqual(Array.from(rows.filter(r=>r.kind==='reply'),r=>r.runID),['run1','run2']);assert.equal(rows.find(r=>r.runID==='run1').text,'I will split the work.');assert.equal(rows.filter(r=>r.kind==='plan').length,0);assert.equal(rows.find(r=>r.runID==='run1').plans.length,1);assert.equal(rows.find(r=>r.runID==='run2').plans.length,0);});
test('a plan renders inside its Leader Run even when that Run said nothing; plans without a Run stay standalone',()=>{
 const p=create();p.ingest(ev(1,'run_starting','run1',''));p.ingest(ev(2,'thinking_delta','run1',''));p.ingest(ev(3,'team_plan','',JSON.stringify({summary:'Split',tasks:[{title:'A'}]})));p.ingest(ev(4,'run_starting','run2',''));p.ingest(ev(5,'team_plan','',JSON.stringify({summary:'Follow-up',tasks:[{title:'B'}]})));p.ingest(ev(6,'text_delta','run2','Done'));
 const rows=p.project([{...task,status:'running'}]),run1=rows.find(r=>r.runID==='run1'),run2=rows.find(r=>r.runID==='run2');
 assert.ok(run1,'silent delegating Run stays as the pipeline host');assert.equal(run1.plans[0].plan.summary,'Split');assert.equal(run2.plans[0].plan.summary,'Follow-up');
 const legacy=create();legacy.ingest({...ev(1,'team_plan','',JSON.stringify({summary:'Old',tasks:[{title:'A'}]}))});assert.equal(legacy.project([{...task,status:'completed'}]).filter(r=>r.kind==='plan').length,1);
});
test('legacy records keep stable task IDs; tool bodies never become chat messages',()=>{const p=create();p.ingest(ev(1,'tool_execution_end','run1',JSON.stringify({content:'secret file body'})));const rows=p.project([{...task,status:'cancelled',result_summary:'Partial result'}]);assert.equal(rows.filter(r=>r.kind==='reply').length,1);assert.equal(JSON.stringify(rows).includes('secret file body'),false);const id=rows.at(-1).id;p.clear();assert.equal(p.project([task]).at(-1).id,id);});

test('response status uses observed events, expires typing and stops at terminal state',()=>{
 const p=create();p.ingest(ev(1,'run_starting','run1',''));let run=p.state(task.id).runs.get('run1');assert.equal(p.response(task,run).kind,'starting');
 p.ingest(ev(2,'run_ready','run1','{}'));assert.equal(p.response(task,run).kind,'responding');
 const textEvent=ev(3,'text_delta','run1','Hi');p.ingest(textEvent);const now=Date.parse(textEvent.created_at);assert.equal(p.response(task,run,true,now+100).kind,'typing');assert.equal(p.response(task,run,true,now+2000).kind,'responding');
 p.ingest(ev(4,'tool_execution_start','run1',JSON.stringify({toolCallId:'call',toolName:'read',args:{content:'never show'}})));assert.equal(p.response(task,run).kind,'tool');
 p.ingest(ev(5,'permission_requested','run1',JSON.stringify({id:'request'})));assert.equal(p.response(task,run).kind,'waiting_approval');
 p.ingest(ev(6,'permission_denied','run1',JSON.stringify({id:'request'})));p.ingest(ev(7,'tool_execution_end','run1',JSON.stringify({toolCallId:'call'})));assert.equal(p.response(task,run).kind,'responding');
 p.ingest(ev(8,'task_phase','run1',JSON.stringify({phase:'waiting_children'})));assert.equal(p.response(task,run).kind,'waiting_children');
 assert.equal(p.response({...task,status:'cancelled'},run),null);assert.equal(p.response(task,run,false),null);
});
test('member calls belong only to their actual root turn, including concurrent requests and replay',()=>{
 const p=create(),a={...task,project_id:'p',channel:'project'},b={...a,id:'second',created_at:'2026-01-01T00:00:01Z'},child={...a,id:'child',mode:'direct',parent_id:'leader',assigned_employee_id:'same-bot',created_at:'2026-01-01T00:00:02Z'},other={...child,id:'other',parent_id:'second'};
 const tasks=[a,b,child,other],groups=p.group(p.project(tasks),tasks);assert.equal(groups.length,2);assert.deepEqual(Array.from(groups[0].children,c=>c.id),['child']);assert.deepEqual(Array.from(groups[1].children,c=>c.id),['other']);
 const orphan={...child,id:'orphan',parent_id:'absent'},foreign={...child,id:'foreign',project_id:'other'};const detached=p.group(p.project([a,orphan,foreign]),[a,orphan,foreign]);assert.equal(detached.length,3);assert.equal(detached[0].children.length,0);
 const again=p.group(p.project(tasks),tasks);assert.deepEqual(Array.from(again,g=>g.id),Array.from(groups,g=>g.id));
});

test('a late active task snapshot cannot revive a settled response or typing',()=>{
 const p=create();p.ingest(ev(1,'run_starting','run1',''));p.ingest(ev(2,'text_delta','run1','Partial'));p.ingest(ev(3,'task_cancelled','run1',JSON.stringify({summary:'Stopped WIP'})));
 const reply=p.project([{...task,status:'running'}]).find(row=>row.kind==='reply');assert.equal(reply.status,'cancelled');assert.equal(reply.activity,null);assert.equal(reply.text,'Stopped WIP');
});

test('last activity comes only from observed tool events, keeps real time and ignores stats/replay',()=>{
 const p=create();p.ingest(ev(1,'run_starting','run1',''));p.ingest(ev(2,'tool_execution_start','run1',JSON.stringify({toolCallId:'c',toolName:'write',args:{content:'private file body'}})));
 p.ingest(ev(3,'tool_execution_end','run1',JSON.stringify({toolCallId:'c',toolName:'write',isError:false})));const run=p.state(task.id).runs.get('run1'),last=run.lastActivity;
 assert.equal(last.at,Date.parse('2026-01-01T00:00:03Z'));assert.equal(last.tool,'write');assert.equal(last.ended,true);assert.equal(last.error,false);assert.equal(JSON.stringify(last).includes('private'),false);
 p.ingest(ev(4,'context_usage','run1','{}'));p.ingest(ev(3,'tool_execution_end','run1',JSON.stringify({toolName:'bash',isError:true})));assert.equal(run.lastActivity,last);
 const invalid=ev(5,'tool_execution_start','run1',JSON.stringify({toolName:'read'}));invalid.created_at='not a timestamp';p.ingest(invalid);assert.equal(run.lastActivity,last);
 assert.equal(p.project([task]).find(row=>row.kind==='reply').lastActivity,last);
});

test('single delegated child is displayed directly without collapsing into team stack', () => {
  const doc = {
    createElement: tag => ({
      tagName: tag, className: tag, dataset: {}, children: [],
      append(...nodes) { this.children.push(...nodes); },
      appendChild(node) { this.children.push(node); return node; },
      replaceChildren(...nodes) { this.children = nodes; },
      insertBefore(node, ref) { const idx = this.children.indexOf(ref); if (idx === -1) this.children.push(node); else this.children.splice(idx, 0, node); return node; },
      remove() {},
      addEventListener() {}
    })
  };
  const c = { window: {}, document: doc }; vm.createContext(c);
  vm.runInContext(fs.readFileSync(require('node:path').join(__dirname, '../web/messages.js'), 'utf8'), c);
  const ui = new c.window.BotsTeamConversationUI();
  const rootTask = { id: 'r1', title: 'Plan', mode: 'leader', status: 'running', created_at: '2026-01-01T00:00:00Z' };
  const childTask = { id: 'c1', parent_id: 'r1', title: 'Single Worker', assigned_employee_id: 'fe', status: 'running', created_at: '2026-01-01T00:00:01Z' };
  const entries = [
    { id: 'user:r1', kind: 'user', task: rootTask, time: rootTask.created_at },
    { id: 'reply:r1:r', kind: 'reply', task: rootTask, time: rootTask.created_at, text: 'Planning' },
    { id: 'reply:c1:r', kind: 'reply', task: childTask, time: childTask.created_at, text: 'Executing single task' },
  ];
  const nodes = entries.map(e => ({ className: 'card', classList:{add(){}}, id: e.id, dataset: {}, children: [] }));
  const turns = ui.layout(entries, nodes, [rootTask, childTask], 'scope', true);
  assert.equal(turns.length, 1);
  const turn = turns[0];
  assert.equal(turn.children.some(ch => ch.className === 'team-call-group'), false);
  assert.equal(turn.children.some(ch => ch.id === 'reply:c1:r'), true);
});

test('two member replies stay inline beneath their pipeline, without a folded team activity group', () => {
  const doc={createElement:tag=>({tagName:tag,children:[],dataset:{},insertBefore(child,before){const index=this.children.indexOf(before);this.children.splice(index<0?this.children.length:index,0,child);},remove(){}})};
  const c={window:{},document:doc};vm.createContext(c);vm.runInContext(fs.readFileSync(require('node:path').join(__dirname,'../web/messages.js'),'utf8'),c);
  const ui=new c.window.BotsTeamConversationUI(),root={...task},one={...root,id:'one',parent_id:root.id},two={...one,id:'two'};
  const entries=[{id:'user',kind:'user',task:root},{id:'reply-one',kind:'reply',task:one},{id:'plan',kind:'plan',task:root},{id:'reply-two',kind:'reply',task:two}];
  const nodes=entries.map(entry=>({id:entry.id,classList:{add(){}}})),turn=ui.layout(entries,nodes,[root,one,two],'p',true)[0];
  assert.deepEqual(turn.children.map(node=>node.id),['user','plan','reply-one','reply-two']);
  assert.equal(turn.children.some(node=>node.tagName==='details'),false);
});

test('authoritative final reply survives bounded summaries, replay and stale snapshots without mixing runs',()=>{
 const final='BEGIN完整原文🙂\n'+'结果与限制。'.repeat(10000)+'\nEND_FINAL';
 const events=[ev(1,'run_starting','run1',''),ev(2,'text_delta','run1','Unverified preview'),ev(3,'task_completed','run1',JSON.stringify({summary:'Bounded handoff\n[bounded]',reply:final}))];
 for(const p of [create(),create()]){
  for(const event of events)p.ingest(event);p.ingest(events[2]);
  for(const status of ['completed','running']){const reply=p.project([{...task,status,result_summary:'Bounded handoff\n[bounded]'}]).find(row=>row.kind==='reply');assert.equal(reply.text,final);assert.equal(reply.status,'completed');}
  p.ingest(ev(4,'run_starting','run2',''));p.ingest(ev(5,'text_delta','run2','Next run only'));
  const rows=p.project([task]).filter(row=>row.kind==='reply');assert.equal(rows[0].text,final);assert.equal(rows[1].text,'Next run only');
 }
});

test('live reply retains both ends of text longer than the former 40000 character window',()=>{
 const p=create(),text='BEGIN '+ 'x'.repeat(45000)+' END';p.ingest(ev(1,'text_delta','run1',text));
 assert.equal(p.project([task]).find(row=>row.kind==='reply').text,text);
});
test('Leader thinking is kept per Run for the conversation, never mixed into its words',()=>{const p=create();p.ingest(ev(1,'run_starting','run1',''));p.ingest(ev(2,'thinking_delta','run1','**Plan**\nCheck build first'));let row=p.project([task]).find(r=>r.kind==='reply');assert.equal(row.thinking,'**Plan**\nCheck build first');assert.equal(row.lastStream,'thinking');assert.equal(row.text,'');p.ingest(ev(3,'text_delta','run1','I will check the build.'));row=p.project([task]).find(r=>r.kind==='reply');assert.equal(row.text,'I will check the build.');assert.equal(row.lastStream,'text');assert.doesNotMatch(row.text,/Plan/);});
test('member replies follow processing order: delivered first by delivery time, unfinished after in pipeline order',()=>{
  const p=create(),at=(id,task_id,type,run_id,payload,time)=>({id,task_id,type,run_id,payload,created_at:`2026-01-01T00:00:${String(time).padStart(2,'0')}Z`});
  const root={...task,status:'running'},kid=(id,extra={})=>({id,parent_id:root.id,title:id,mode:'direct',status:'running',created_at:'2026-01-01T00:00:03Z',...extra});
  const plan={summary:'x',tasks:[{key:'a',task_id:'A',title:'A'},{key:'b',task_id:'B',title:'B'},{key:'r',task_id:'R',title:'Review',kind:'review',depends_on:['a','b']}]};
  p.ingest(at(1,'leader','run_starting','L1','',1));p.ingest(at(2,'leader','text_delta','L1','Splitting the work.',2));p.ingest(at(3,'leader','team_plan','',JSON.stringify(plan),3));
  p.ingest(at(4,'B','run_starting','rb','',4));p.ingest(at(5,'A','run_starting','ra','',4));
  let rows=p.project([root,kid('A'),kid('B'),kid('R',{status:'pending'})]);
  assert.deepEqual(Array.from(rows,r=>r.kind==='reply'?r.task.id:r.kind),['user','leader','A','B','R'],'unfinished members keep pipeline order, not start order');
  p.ingest(at(6,'B','task_completed','rb',JSON.stringify({summary:'B done'}),10));p.ingest(at(7,'A','task_completed','ra',JSON.stringify({summary:'A done'}),20));
  p.ingest(at(8,'R','run_starting','rr','',21));p.ingest(at(9,'R','task_completed','rr',JSON.stringify({summary:'APPROVE'}),30));
  p.ingest(at(10,'leader','run_starting','L2','',30));p.ingest(at(11,'leader','text_delta','L2','All done.',31));
  rows=p.project([root,kid('A',{status:'completed'}),kid('B',{status:'completed'}),kid('R',{status:'completed'})]);
  assert.deepEqual(Array.from(rows,r=>r.kind==='reply'?`${r.task.id}:${r.runID}`:r.kind),['user','leader:L1','B:rb','A:ra','R:rr','leader:L2'],'delivered members by delivery time, Leader summary after them');
});
test('the pipeline sits where the Leader delegated: words after the plan in the same Run follow it',()=>{
  const p=create();p.ingest(ev(1,'run_starting','run1',''));p.ingest(ev(2,'text_delta','run1','Opening.'));p.ingest(ev(3,'team_plan','',JSON.stringify({summary:'s',tasks:[{title:'Page'}]})));p.ingest(ev(4,'text_delta','run1',' Then more.'));
  let row=p.project([task]).find(r=>r.kind==='reply');
  assert.equal(row.text,'Opening. Then more.');assert.equal(row.planAt,'Opening.'.length);assert.equal(row.plans.length,1);
  const q=create();q.ingest(ev(1,'run_starting','run1',''));q.ingest(ev(2,'text_delta','run1','Only before.'));q.ingest(ev(3,'team_plan','',JSON.stringify({summary:'s',tasks:[{title:'Page'}]})));
  row=q.project([task]).find(r=>r.kind==='reply');
  assert.equal(row.planAt,undefined,'no words after the plan: pipeline stays below the text');
});
