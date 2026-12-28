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

test('Persist keeps checkpoints in one reply, shows rest and hides control lines on replay',()=>{
 const p=create(), add=(id,type,body)=>p.ingest(ev(id,type,'same',typeof body==='string'?body:JSON.stringify(body)));
 add(1,'persist_round',{round:1,max_rounds:12});add(2,'text_delta','watching\n<!-- PERSIST: REST 60 -->');
 add(3,'task_phase',{phase:'resting'});
 assert.equal(p.project([task]).at(-1).activity.kind,'resting');
 add(4,'persist_round',{round:2,max_rounds:12});add(5,'text_delta','fixed\n<!-- PERSIST: COMPLETE -->');
 add(6,'task_completed',{summary:'fixed',reply:'fixed'});
 const reply=p.project([{...task,status:'completed'}]).at(-1);
 assert.equal(reply.persistRound.round,2);assert.equal(reply.activity,null);
 assert.deepEqual(Array.from(reply.speech,s=>s.text),['watching','fixed']);
});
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
  assert.equal(turn.children.some(ch => ch.id === 'reply:c1:r'), false, 'a member is a row in the team block, never a timeline card');
  assert.deepEqual(turn.children.map(ch => ch.id), ['user:r1', 'reply:r1:r'], 'the Leader is the only voice of the turn');
});

test('member replies never enter the group timeline; the turn keeps the user, the plan and the Leader', () => {
  const doc={createElement:tag=>({tagName:tag,children:[],dataset:{},insertBefore(child,before){const index=this.children.indexOf(before);this.children.splice(index<0?this.children.length:index,0,child);},remove(){}})};
  const c={window:{},document:doc};vm.createContext(c);vm.runInContext(fs.readFileSync(require('node:path').join(__dirname,'../web/messages.js'),'utf8'),c);
  const ui=new c.window.BotsTeamConversationUI(),root={...task},one={...root,id:'one',parent_id:root.id},two={...one,id:'two'};
  const entries=[{id:'user',kind:'user',task:root},{id:'reply-one',kind:'reply',task:one},{id:'plan',kind:'plan',task:root},{id:'reply-two',kind:'reply',task:two}];
  const nodes=entries.map(entry=>({id:entry.id,classList:{add(){}}})),turn=ui.layout(entries,nodes,[root,one,two],'p',true)[0];
  assert.deepEqual(turn.children.map(node=>node.id),['user','plan']);
  assert.equal(turn.children.some(node=>node.tagName==='details'),false);
});

test('chronological segments preserve task ownership, DOM identity and exactly one footer per root', () => {
  class Element {
    constructor() { this.children=[];this.dataset={};this.classList={add(){}}; }
    insertBefore(child,before) { child.remove();const index=this.children.indexOf(before);this.children.splice(index<0?this.children.length:index,0,child);child.parent=this; }
    remove() { if(this.parent)this.parent.children=this.parent.children.filter(child=>child!==this);this.parent=null; }
  }
  const c={window:{},document:{createElement:()=>new Element()}};vm.createContext(c);vm.runInContext(fs.readFileSync(require('node:path').join(__dirname,'../web/messages.js'),'utf8'),c);
  const ui=new c.window.BotsTeamConversationUI(),a={...task},b={...a,id:'second',created_at:'2026-01-01T00:00:03Z'},child={...a,id:'child',parent_id:a.id};
  const entries=[{id:'user:a',kind:'user',task:a},{id:'reply:a',kind:'reply',task:a},{id:'user:b',kind:'user',task:b},{id:'steer:a',kind:'steer',task:a},{id:'reply:child',kind:'reply',task:child}];
  const nodes=entries.map(entry=>Object.assign(new Element(),{id:entry.id})),footers=new Map(),calls=[];
  ui.footer=(group,latest)=>{calls.push([group.id,latest]);if(!footers.has(group.id))footers.set(group.id,Object.assign(new Element(),{id:`footer:${group.id}`}));return footers.get(group.id);};
  const tasks=[a,b,child],render=()=>Array.from(ui.layout(entries,nodes,tasks,'scope',true)),ids=turns=>turns.map(turn=>turn.children.map(node=>node.id));
  const first=render();
  assert.deepEqual(first.map(turn=>turn.dataset.conversationId),[a.id,b.id,a.id]);
  assert.deepEqual(ids(first),[['user:a','reply:a'],['user:b',`footer:${b.id}`],['steer:a',`footer:${a.id}`]],'member replies stay out; the footer still follows the root');
  assert.deepEqual(calls,[[b.id,false],[a.id,true]]);
  calls.length=0;const replay=render();assert.ok(replay.every((turn,index)=>turn===first[index]));assert.deepEqual(ids(replay),ids(first));assert.deepEqual(calls,[[b.id,false],[a.id,true]]);
  const d={...b,id:'third',created_at:'2026-01-01T00:00:09Z'};tasks.push(d);entries.push({id:'user:d',kind:'user',task:d},{id:'steer:a:2',kind:'steer',task:a});nodes.push(Object.assign(new Element(),{id:'user:d'}),Object.assign(new Element(),{id:'steer:a:2'}));
  calls.length=0;const extended=render();assert.ok(first.every((turn,index)=>turn===extended[index]));
  assert.deepEqual(ids(extended),[['user:a','reply:a'],['user:b',`footer:${b.id}`],['steer:a'],['user:d','footer:third'],['steer:a:2',`footer:${a.id}`]]);
  assert.equal(extended.flatMap(turn=>turn.children).filter(node=>node===footers.get(a.id)).length,1);
  assert.deepEqual(calls,[[b.id,false],['third',false],[a.id,true]]);
});

test('a late member reply after a newer turn keeps the older footer under its own Leader summary', () => {
  class Element {
    constructor() { this.children=[];this.dataset={};this.classList={add(){}}; }
    insertBefore(child,before) { child.remove();const index=this.children.indexOf(before);this.children.splice(index<0?this.children.length:index,0,child);child.parent=this; }
    remove() { if(this.parent)this.parent.children=this.parent.children.filter(child=>child!==this);this.parent=null; }
  }
  const c={window:{},document:{createElement:()=>new Element()}};vm.createContext(c);vm.runInContext(fs.readFileSync(require('node:path').join(__dirname,'../web/messages.js'),'utf8'),c);
  const ui=new c.window.BotsTeamConversationUI(),a={...task},b={...a,id:'second',created_at:'2026-01-01T00:00:03Z'},child={...a,id:'child',parent_id:a.id};
  const entries=[{id:'user:a',kind:'user',task:a},{id:'reply:a',kind:'reply',task:a},{id:'user:b',kind:'user',task:b},{id:'reply:b',kind:'reply',task:b},{id:'reply:child',kind:'reply',task:child}];
  const nodes=entries.map(entry=>Object.assign(new Element(),{id:entry.id})),footers=new Map();
  ui.footer=group=>{if(!footers.has(group.id))footers.set(group.id,Object.assign(new Element(),{id:`footer:${group.id}`}));return footers.get(group.id);};
  const turns=Array.from(ui.layout(entries,nodes,[a,b,child],'scope',true));
  assert.deepEqual(turns.map(turn=>turn.children.map(node=>node.id)),[['user:a','reply:a',`footer:${a.id}`],['user:b','reply:b',`footer:${b.id}`]]);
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
test('member replies appear in first-speech order and never move on completion or replay',()=>{
  const events=[],p=create(),add=(id,task_id,type,run_id,payload,time=id)=>{const e={id,task_id,type,run_id,payload,created_at:`2026-01-01T00:00:${String(time).padStart(2,'0')}Z`};events.push(e);p.ingest(e);};
  const root={...task},kid=id=>({id,parent_id:root.id,title:id,mode:'direct',status:'running',created_at:'2026-01-01T00:00:03Z'}),tasks=[root,kid('A'),kid('B')];
  const visible=projection=>Array.from(projection.project(tasks)).filter(row=>row.kind==='reply'&&row.text.trim()).map(row=>row.task.id);
  add(1,'leader','text_delta','L','Plan.');add(2,'A','run_starting','ra','');add(3,'B','run_starting','rb','');
  assert.deepEqual(visible(p),['leader'],'starting a Bot does not produce speech');
  add(4,'B','text_delta','rb','B speaks first.',5);add(5,'A','text_delta','ra','A speaks second.',5);
  assert.deepEqual(visible(p),['leader','B','A'],'same-time speech follows event order, not task or Run start order');
  add(6,'A','task_completed','ra',JSON.stringify({summary:'A final',reply:'A final'}),10);
  add(7,'B','task_completed','rb',JSON.stringify({summary:'B final',reply:'B final'}),20);
  assert.deepEqual(visible(p),['leader','B','A'],'finishing first does not move A above B');
  const replay=create();events.forEach(event=>replay.ingest(event));assert.deepEqual(visible(replay),visible(p));
});
test('the Leader dispatch message stacks until it yields; the pipeline follows it, and only later words in that Run follow the pipeline',()=>{
  const p=create(),plan=JSON.stringify({summary:'s',tasks:[{title:'Page'}]}),events=[];
  const add=event=>{events.push(event);p.ingest(event);};
  add(ev(1,'run_starting','run1',''));add(ev(2,'text_delta','run1','Opening.'));add(ev(3,'team_plan','',plan));add(ev(4,'text_delta','run1',' Then more.'));
  let row=p.project([task]).find(r=>r.kind==='reply');
  assert.equal(row.text,'Opening. Then more.');assert.equal(row.planAt,undefined,'closing words before the yield stay with the opening');assert.equal(row.plans.length,1);
  add(ev(5,'task_phase','run1',JSON.stringify({phase:'waiting_children'})));
  row=p.project([task]).find(r=>r.kind==='reply');assert.equal(row.planAt,undefined);
  // Speech after the Leader yielded, still in the same Run, follows the pipeline.
  add(ev(6,'text_delta','run1',' After members.'));
  row=p.project([task]).find(r=>r.kind==='reply');assert.equal(row.planAt,'Opening. Then more.'.length);
  const replay=create();events.forEach(event=>replay.ingest(event));
  assert.equal(replay.project([task]).find(r=>r.kind==='reply').planAt,row.planAt,'replay keeps the same split');
  const q=create();q.ingest(ev(1,'run_starting','run1',''));q.ingest(ev(2,'text_delta','run1','Only before.'));q.ingest(ev(3,'team_plan','',plan));
  row=q.project([task]).find(r=>r.kind==='reply');
  assert.equal(row.planAt,undefined,'no words after the plan: pipeline stays below the text');
  // A question to the user is also a yield.
  const u=create();u.ingest(ev(1,'run_starting','run1',''));u.ingest(ev(2,'text_delta','run1','Ask.'));u.ingest(ev(3,'team_plan','',plan));u.ingest(ev(4,'question_pending','run1',JSON.stringify({id:'q'})));u.ingest(ev(5,'question_answered','run1',JSON.stringify({id:'q'})));u.ingest(ev(6,'text_delta','run1','Answered.'));
  assert.equal(u.project([task]).find(r=>r.kind==='reply').planAt,'Ask.'.length);
});

test('transcript follows real assistant boundaries, not delta chunks, thinking, diagnostics or elapsed time',()=>{
 const p=create(),add=(id,type,payload,time=id)=>p.ingest(ev(id,type,'r',typeof payload==='object'?JSON.stringify(payload):payload,time));
 add(1,'assistant_message_start',{index:1});add(2,'text_delta','**Same ');add(3,'thinking_delta','private reasoning');add(4,'context_usage','{}');add(5,'text_delta','message**',50);
 let row=p.project([task]).find(r=>r.kind==='reply');assert.equal(row.text,'**Same message**');assert.equal(row.speech.length,1);assert.equal(row.speech[0].text,row.text);
 // Even an interruption cannot invent a new Pi message while its identity is open.
 add(6,'tool_execution_start',{toolCallId:'c',toolName:'read'});add(7,'text_delta',' still same');
 add(8,'assistant_message_end',{index:1});add(9,'assistant_message_start',{index:2});add(10,'text_delta','New reply');add(11,'assistant_message_end',{index:2});
 row=p.project([task]).find(r=>r.kind==='reply');assert.deepEqual(Array.from(row.speech,b=>b.text),['**Same message** still same','New reply']);assert.equal(row.speech[1].time,ev(10,'','','').created_at);
 assert.equal(row.speech[1].continuation,true);assert.equal(p.ingest(ev(10,'text_delta','r','DUPLICATE')),false);
 add(12,'task_completed',{reply:'New reply',summary:'bounded'});row=p.project([{...task,status:'completed',result_summary:'bounded'}]).find(r=>r.kind==='reply');
 assert.equal(row.text,'New reply');assert.deepEqual(Array.from(row.speech,b=>b.text),['**Same message** still same','New reply']);assert.equal(row.speech.filter(b=>b.text==='New reply').length,1);
});

test('legacy durable tool and answer interruptions split speech, but per-token deltas and thinking never do',()=>{
 const p=create(),events=[ev(1,'text_delta','r','Before'),ev(2,'text_delta','r',' tool'),ev(3,'tool_execution_start','r','{}'),ev(4,'tool_execution_end','r','{}'),ev(5,'text_delta','r','After tool'),ev(6,'question_pending','r','{}'),ev(7,'question_answered','r','{}'),ev(8,'text_delta','r','After answer'),ev(9,'thinking_delta','r','reason'),ev(10,'text_delta','r',' continued')];
 for(const event of events){p.ingest(event);p.ingest(event);}
 const row=p.project([task]).find(r=>r.kind==='reply');assert.equal(row.text,'Before toolAfter toolAfter answer continued');assert.deepEqual(Array.from(row.speech,b=>b.text),['Before tool','After tool','After answer continued']);
 const replay=create();for(const event of events)replay.ingest(event);assert.equal(JSON.stringify(replay.project([task]).find(r=>r.kind==='reply').speech),JSON.stringify(row.speech));
});

test('final without deltas retains earlier speech and raw plan offsets; Run resumption has a continuation marker',()=>{
 const p=create(),add=(id,type,run,payload)=>p.ingest(ev(id,type,run,typeof payload==='object'?JSON.stringify(payload):payload));
 add(1,'assistant_message_start','r1',{index:1});add(2,'text_delta','r1','Opening🙂.');add(3,'assistant_message_end','r1',{index:1});
 add(4,'team_plan','',{tasks:[{title:'Page'}]});add(5,'assistant_message_start','r1',{index:2});add(6,'assistant_message_end','r1',{index:2});add(7,'task_completed','r1',{reply:'**Final**\n\n[result](./result.md)',summary:'bounded'});
 const row=p.project([{...task,status:'completed'}]).find(r=>r.kind==='reply');assert.equal(row.text,'**Final**\n\n[result](./result.md)');assert.equal(row.planAt,'Opening🙂.'.length);
 assert.deepEqual(Array.from(row.speech,b=>b.text),['Opening🙂.','**Final**\n\n[result](./result.md)']);
 const range=p.constructor.speechRange;assert.equal(range(row.speech,0,row.planAt).map(b=>b.text).join(''),'Opening🙂.');assert.equal(range(row.speech,row.planAt).map(b=>b.text).join(''),row.text);
 add(8,'run_starting','r2','');add(9,'text_delta','r2','Resumed');const next=p.project([task]).find(r=>r.runID==='r2');assert.equal(next.speech[0].continuation,true);assert.equal(next.speech[0].time,ev(9,'','','').created_at);
});

test('legacy handoff and permission settlement are durable speech boundaries, not timing guesses',()=>{
 const p=create();for(const event of [ev(1,'text_delta','r','Before handoff'),ev(2,'task_phase','r',JSON.stringify({phase:'waiting_children'})),ev(3,'text_delta','r','After handoff'),ev(4,'permission_resolved','r','{}'),ev(5,'text_delta','r','After permission')])p.ingest(event);
 assert.deepEqual(Array.from(p.project([task]).find(r=>r.kind==='reply').speech,b=>b.text),['Before handoff','After handoff','After permission']);
});

test('Loop progress replays without duplicating speech or replacing the authoritative final reply',()=>{
 const events=[ev(1,'run_starting','r',''),ev(2,'loop_round','r',JSON.stringify({round:1,max_rounds:3})),ev(3,'assistant_message_start','r',JSON.stringify({index:1})),ev(4,'text_delta','r','Check failed'),ev(5,'assistant_message_end','r',JSON.stringify({index:1})),ev(6,'loop_round','r',JSON.stringify({round:2,max_rounds:3})),ev(7,'assistant_message_start','r',JSON.stringify({index:2})),ev(8,'text_delta','r','Fixed'),ev(9,'assistant_message_end','r',JSON.stringify({index:2})),ev(10,'task_completed','r',JSON.stringify({summary:'model reported',reply:'Fixed'}))];
 for(const p of [create(),create()]){for(const event of events){p.ingest(event);p.ingest(event);}const row=p.project([{...task,status:'completed'}]).find(r=>r.kind==='reply');assert.equal(row.loopRound.round,2);assert.equal(row.loopRound.max,3);assert.equal(row.text,'Fixed');assert.deepEqual(Array.from(row.speech,b=>b.text),['Check failed','Fixed']);}
});

test('Loop iteration projection accepts user-selected counts beyond three and an unbounded schedule',()=>{
 for(const max of [0,30]){const p=create();p.ingest(ev(1,'run_starting','r',''));p.ingest(ev(2,'loop_round','r',JSON.stringify({round:7,max_rounds:max})));p.ingest(ev(3,'text_delta','r','Evidence'));const row=p.project([task]).find(r=>r.kind==='reply');assert.equal(row.loopRound.round,7);assert.equal(row.loopRound.max,max);}
 const p=create();p.ingest(ev(1,'run_starting','r',''));p.ingest(ev(2,'loop_round','r',JSON.stringify({round:7,max_rounds:3})));assert.equal(p.project([task]).find(r=>r.kind==='reply').loopRound,undefined);
 const source=fs.readFileSync(require('node:path').join(__dirname,'../web/messages.js'),'utf8');assert.match(source,/loop\.max \? `\/\$\{loop\.max\}` : ""/);assert.doesNotMatch(source,/max_rounds<=3/);
});

const imageEvent=(id,run_id,imageID,time=id)=>ev(id,'image_generated',run_id,JSON.stringify({id:imageID,task_id:task.id,run_id,url:`/api/tasks/${task.id}/images/${imageID}`,file_name:`${imageID}.png`,mime_type:'image/png',provider_id:'CPA',model_id:'gpt-image-2.6-sunburst',width:1024,height:768}),time);
const IMAGE='image_'+'a'.repeat(32);
test('image placeholder follows only the observed open GenerateImages call, then the real image',()=>{
 const p=create(),reply=(t=task)=>p.project([t]).find(row=>row.kind==='reply');
 p.ingest(ev(1,'run_starting','run1',''));
 p.ingest(ev(2,'tool_execution_start','run1',JSON.stringify({toolCallId:'read-call',toolName:'read'})));
 assert.equal(reply().pendingImages.length,0,'other tools never create a placeholder');
 const start=ev(3,'tool_execution_start','run1',JSON.stringify({toolCallId:'img|fc_1',toolName:'GenerateImages',args:{prompt:'never shown'}}));
 p.ingest(start);p.ingest(start);
 let row=reply();assert.equal(row.pendingImages.length,1,'replay does not duplicate');assert.equal(row.pendingImages[0].id,'img|fc_1');
 assert.equal(JSON.stringify(row.pendingImages).includes('never shown'),false,'no prompt in placeholder data');
 assert.equal(reply({...task,status:'completed'}).pendingImages.length,0,'stale terminal task snapshot hides it');
 p.ingest(imageEvent(4,'run1',IMAGE));p.ingest(ev(5,'tool_execution_end','run1',JSON.stringify({toolCallId:'img|fc_1',toolName:'GenerateImages',isError:false})));
 row=reply();assert.equal(row.pendingImages.length,0);assert.equal(row.images.length,1);assert.equal(row.images[0].id,IMAGE);
 p.ingest(ev(6,'tool_execution_start','run1',JSON.stringify({toolCallId:'img2',toolName:'GenerateImages'})));
 p.ingest(ev(7,'tool_execution_end','run1',JSON.stringify({toolCallId:'img2',toolName:'GenerateImages',isError:true})));
 assert.equal(reply().pendingImages.length,0,'failed generation leaves no placeholder');
 p.ingest(ev(8,'tool_execution_start','run1',JSON.stringify({toolCallId:'img3',toolName:'GenerateImages'})));assert.equal(reply().pendingImages.length,1);
 p.ingest(ev(9,'task_cancelled','run1',JSON.stringify({summary:'Stopped'})));assert.equal(reply().pendingImages.length,0,'stop clears it');
 const older=create();older.ingest(ev(1,'run_starting','old',''));older.ingest(ev(2,'tool_execution_start','old',JSON.stringify({toolCallId:'x',toolName:'GenerateImages'})));older.ingest(ev(3,'text_delta','old','said'));older.ingest(ev(4,'run_starting','new',''));
 assert.equal(older.project([task]).find(r=>r.runID==='old').pendingImages.length,0,'only the latest Run shows a placeholder');
});
test('gallery renders a stable placeholder node and swaps it for the image card',()=>{
 class El{constructor(tag){this.tagName=tag;this.children=[];this.dataset={};this.attributes={};this.style={setProperty(){}};this.parent=null;this.hidden=false;this.textContent='';}
  set className(v){this._cls=v;}get className(){return this._cls||'';}
  append(...n){for(const x of n)this.appendChild(x);}appendChild(x){x.parent?.children.splice(x.parent.children.indexOf(x),1);x.parent=this;this.children.push(x);return x;}
  insertBefore(x,ref){x.parent?.children.splice(x.parent.children.indexOf(x),1);x.parent=this;const i=ref?this.children.indexOf(ref):-1;if(i<0)this.children.push(x);else this.children.splice(i,0,x);return x;}
  remove(){if(this.parent){this.parent.children.splice(this.parent.children.indexOf(this),1);this.parent=null;}}
  setAttribute(k,v){this.attributes[k]=v;}addEventListener(){}
  find(cls){if(this.className.split(' ').includes(cls))return this;for(const c of this.children){const f=c.find?.(cls);if(f)return f;}return null;}
  text(){return this.textContent+this.children.map(c=>c.text?.()||'').join('');}}
 const c={window:{},document:{createElement:tag=>new El(tag)}};vm.createContext(c);vm.runInContext(fs.readFileSync(require('node:path').join(__dirname,'../web/messages.js'),'utf8'),c);
 const ui=new c.window.BotsTeamConversationUI(),ref={card:new El('article'),authorInfo:new El('div'),typingCursor:{style:{}},lastActivityLabel:new El('span')};
 const base={kind:'reply',task,runID:'run1',images:[],activity:null};
 ui.update(ref,{...base,pendingImages:[{id:'img|fc_1',at:'t'}]},false);
 const gallery=ref.card.find('imagegen-gallery');assert.ok(gallery);assert.equal(gallery.hidden,false);
 const pending=gallery.children[0];assert.ok(pending.className.includes('imagegen-pending'));
 assert.equal(pending.find('imagegen-thumbnail').dataset.state,'generating');assert.match(pending.text(),/正在生成图片/);
 ui.update(ref,{...base,pendingImages:[{id:'img|fc_1',at:'t'}]},true);
 assert.equal(gallery.children[0],pending,'same node across renders');assert.match(pending.text(),/Generating image/);
 const image={id:IMAGE,task_id:task.id,run_id:'run1',url:`/api/tasks/${task.id}/images/${IMAGE}`,file_name:`${IMAGE}.png`,mime_type:'image/png',provider_id:'CPA',model_id:'gpt-image-2.6-sunburst',width:1024,height:768};
 ui.update(ref,{...base,images:[image],pendingImages:[]},true);
 assert.equal(gallery.children.length,1);assert.equal(gallery.children[0].className.includes('imagegen-pending'),false);assert.equal(gallery.children[0].find('imagegen-thumbnail').dataset.state,'loading');
 ui.update(ref,{...base,images:[],pendingImages:[]},true);assert.equal(gallery.hidden,true);
});

test('steer events replay by id and split the real run around the user message',()=>{
 const p=create(), events=[ev(1,'run_starting','r',''),ev(2,'text_delta','r','Before'),ev(3,'steer_queued','r',JSON.stringify({id:'s1',message:'Change direction'})),ev(4,'text_delta','r','After'),ev(5,'steer_delivered','r',JSON.stringify({id:'s1'}))];
 for(const event of events){p.ingest(event);p.ingest(event);}
 const rows=p.project([task]);assert.deepEqual(Array.from(rows,r=>r.kind==='reply'?r.text:r.kind==='steer'?`${r.text}:${r.status}`:r.kind),['user','Before','Change direction:delivered','After']);
 const replay=create();for(const event of events)replay.ingest(event);assert.equal(JSON.stringify(replay.project([task]).map(r=>[r.id,r.kind,r.text,r.status])),JSON.stringify(rows.map(r=>[r.id,r.kind,r.text,r.status])));
});
test('out-of-order status receipts never duplicate or regress a steer',()=>{
 const p=create();p.ingest(ev(7,'steer_failed','r',JSON.stringify({id:'s'})));p.ingest(ev(6,'steer_delivered','r',JSON.stringify({id:'s'})));p.ingest(ev(3,'steer_queued','r',JSON.stringify({id:'s',message:'Keep'})));p.ingest(ev(3,'steer_queued','r',JSON.stringify({id:'s',message:'Keep'})));
 const rows=p.project([task]).filter(r=>r.kind==='steer');assert.equal(rows.length,1);assert.equal(rows[0].text,'Keep');assert.equal(rows[0].status,'failed');
});
test('steer status arriving early does not discard older real assistant events',()=>{
 const p=create();p.ingest(ev(8,'steer_delivered','r',JSON.stringify({id:'s'})));p.ingest(ev(1,'run_starting','r',''));p.ingest(ev(2,'text_delta','r','Actual answer'));p.ingest(ev(3,'steer_queued','r',JSON.stringify({id:'s',message:'Guide'})));
 const rows=p.project([task]);assert.equal(rows.filter(r=>r.kind==='steer').length,1);assert.equal(rows.find(r=>r.kind==='steer').status,'delivered');assert.match(rows.filter(r=>r.kind==='reply').map(r=>r.text).join(''),/Actual answer/);
});
test('a late queued steer cannot duplicate the final assistant message',()=>{
 const p=create();for(const event of [ev(1,'run_starting','r',''),ev(2,'text_delta','r','I will check.'),ev(3,'tool_execution_start','r',JSON.stringify({toolCallId:'x'})),ev(4,'tool_execution_end','r',JSON.stringify({toolCallId:'x'})),ev(5,'text_delta','r','The result is '),ev(6,'steer_queued','r',JSON.stringify({id:'s',message:'Guide'})),ev(7,'text_delta','r','42.'),ev(8,'task_completed','r',JSON.stringify({reply:'The result is 42.'})),ev(9,'steer_failed','r',JSON.stringify({id:'s'}))])p.ingest(event);
 const rows=p.project([{...task,status:'completed'}]);assert.equal(rows.filter(r=>r.kind==='reply').map(r=>r.text).join(''),'I will check.The result is 42.');assert.equal(rows.find(r=>r.kind==='steer').status,'failed');
});

test('steer recipients replay independently and never regress or duplicate the user message',()=>{
 const p=create(), payload=(id,employee='frontend')=>JSON.stringify({id:'s',recipient_task_id:id,employee_id:employee});
 const events=[ev(8,'steer_recipient_delivered','childrun',payload('child')),ev(2,'steer_queued','leader',JSON.stringify({id:'s',message:'Guide all'})),ev(3,'steer_recipient_queued','childrun',payload('child')),ev(4,'steer_recipient_queued','other',payload('other','reviewer')),ev(9,'steer_recipient_failed','other',payload('other','reviewer')),ev(10,'steer_failed','leader',JSON.stringify({id:'s'}))];
 for(const event of events){p.ingest(event);p.ingest(event);}
 const rows=p.project([{...task,status:'cancelled'}]).filter(row=>row.kind==='steer');assert.equal(rows.length,1);assert.equal(rows[0].text,'Guide all');assert.equal(rows[0].status,'failed');
 assert.deepEqual(Array.from(rows[0].recipients,r=>[r.taskID,r.status]),[['child','delivered'],['other','failed']]);
});

test('actual native retry events show 429 attempt and clear on settlement',()=>{
 const p=create();p.ingest(ev(1,'run_starting','r',''));p.ingest(ev(2,'auto_retry_start','r',JSON.stringify({attempt:3,max_attempts:10,delay_ms:8000,category:'rate_limit'})));
 let run=p.state(task.id).runs.get('r'),state=p.response(task,run);assert.equal(state.kind,'retry');assert.equal(state.attempt,3);assert.equal(state.max,10);assert.equal(state.category,'rate_limit');
 p.ingest(ev(3,'auto_retry_end','r',JSON.stringify({attempt:3,success:true})));assert.notEqual(p.response(task,run).kind,'retry');
 p.ingest(ev(4,'auto_retry_start','r',JSON.stringify({attempt:11,max_attempts:10,delay_ms:8,category:'rate_limit'})));assert.notEqual(p.response(task,run).kind,'retry');
});
test('failed task renders its actual failure once even when reply is empty',()=>{
 const p=create();p.ingest(ev(1,'run_starting','r',''));p.ingest(ev(2,'text_delta','r','Working'));
 p.ingest(ev(3,'task_failed','r',JSON.stringify({summary:'Execution failed: provider rate limit (HTTP 429)',reply:''})));
 const row=p.project([{...task,status:'failed'}]).find(r=>r.kind==='reply');assert.equal(row.text,'Execution failed: provider rate limit (HTTP 429)');assert.equal(row.speech.map(s=>s.text).join(''),'WorkingExecution failed: provider rate limit (HTTP 429)');
});

test('failure is a separate complete speech block across steer and replay',()=>{
 const events=[ev(1,'text_delta','r','Working'),ev(2,'steer_queued','r',JSON.stringify({id:'s',message:'Guide'})),ev(3,'text_delta','r',' more'),ev(4,'task_failed','r',JSON.stringify({summary:'Execution failed: provider rate limit (HTTP 429)',reply:''}))];
 for(const p of [create(),create()]){for(const event of events){p.ingest(event);p.ingest(event);}const rows=Array.from(p.project([{...task,status:'failed'}]));const speech=rows.filter(r=>r.kind==='reply').flatMap(r=>Array.from(r.speech,b=>b.text));assert.deepEqual(speech,['Working',' more','Execution failed: provider rate limit (HTTP 429)']);}
});
test('quota-category retry remains visible only when an actual Pi event reports it',()=>{
 const p=create();p.ingest(ev(1,'auto_retry_start','r',JSON.stringify({attempt:1,max_attempts:10,delay_ms:2000,category:'quota'})));assert.equal(p.project([task]).find(r=>r.kind==='reply').activity.category,'quota');
 p.ingest(ev(2,'task_failed','r',JSON.stringify({summary:'quota'})));assert.equal(p.project([{...task,status:'failed'}]).find(r=>r.kind==='reply').activity,null);
});

test('speech rows rewrite marker text and body only when an input changed',()=>{
 let writes=0;
 class El{constructor(tag){this.tagName=tag;this.children=[];this._text='';this.classList={toggle(){}};}set textContent(v){writes++;this._text=String(v);this.children=[];}get textContent(){return this._text+this.children.map(c=>c.textContent).join('');}
  append(...xs){for(const x of xs)this.appendChild(x);}appendChild(x){if(x.parentElement)x.remove();this.children.push(x);x.parentElement=this;return x;}replaceChildren(...xs){this.children=[];this._text='';this.append(...xs);}
  insertBefore(x,before){if(x.parentElement)x.remove();const i=this.children.indexOf(before);this.children.splice(i<0?this.children.length:i,0,x);x.parentElement=this;return x;}remove(){if(this.parentElement)this.parentElement.children=this.parentElement.children.filter(c=>c!==this);this.parentElement=null;}}
 const c={window:{},document:{createElement:tag=>new El(tag)}};vm.createContext(c);vm.runInContext(fs.readFileSync(require('node:path').join(__dirname,'../web/messages.js'),'utf8'),c);
 const render=c.window.BotsTeamMessageProjection.renderSpeech,container=new El('div');
 const blocks=[{id:'a',text:'First',plain:true,time:'2026-01-01T08:09:10Z',continuation:true},{id:'b',text:'Second',plain:true,failure:null}];
 render(container,blocks,{english:true});const row=container.children[0];
 assert.equal(row._time.textContent,new Date(Date.parse(blocks[0].time)).toLocaleTimeString('en-GB',{hour12:false}),'cached Intl format matches toLocaleTimeString');
 assert.equal(row._marker.hidden,false);assert.equal(container.children[1]._marker.hidden,true);assert.equal(row._body.textContent,'First');
 writes=0;render(container,blocks.map(b=>({...b})),{english:true});assert.equal(writes,0,'an identical render writes no text');
 render(container,[{...blocks[0],text:'First!'},blocks[1]],{english:true});assert.equal(row._body.textContent,'First!');assert.equal(writes,1,'only the changed body is written');
 writes=0;render(container,[{...blocks[0],text:'First!'},{...blocks[1],failure:undefined}],{english:false});assert.equal(row._time.textContent,new Date(Date.parse(blocks[0].time)).toLocaleTimeString('zh-CN',{hour12:false}));
 assert.equal(row._time.dateTime,blocks[0].time);assert.equal(row._time.title,blocks[0].time);
});

test('unconfirmed shutdown keeps the captured reply with no settled delivery, in live history and replay',()=>{
 const preview='First work note.', partial='已完成检查', captured='已完成检查：报告末尾🙂', called='captured only secret tool text';
 const record={status:'interrupted',outcome:'completion_unconfirmed',captured_reply:captured,summary:'Internal threshold',pi_failure:{source:'transport',code:'stdout_record_too_large',detail:called}};
 const events=[
  ev(1,'run_starting','run1',''),ev(2,'assistant_message_start','run1','{"index":1}'),ev(3,'text_delta','run1',preview),
  ev(4,'assistant_message_end','run1','{"index":1}'),ev(5,'assistant_message_start','run1','{"index":2}'),ev(6,'text_delta','run1',partial),
  ev(7,'assistant_message_end','run1','{"index":2}'),ev(8,'task_interrupted','run1',JSON.stringify(record))
 ];
 for(const p of [create(),create()]){
  for(const event of events.slice(0,-1))p.ingest(event);
  assert.equal(p.project([task]).find(row=>row.kind==='reply').status,'running');
  p.ingest(events.at(-1));p.ingest(events.at(-1));
  for(const status of ['interrupted','running','completed']){
   const item=p.project([{...task,status,result_summary:'Internal threshold'}]).find(row=>row.kind==='reply');
   assert.equal(item.status,'interrupted');assert.equal(item.outcome,'completion_unconfirmed');
   assert.equal(item.activity,null);assert.equal(item.text,captured);
   assert.deepEqual(Array.from(item.speech,part=>part.text),[preview,captured]);
   assert.ok(item.speech.every(part=>!part.final));assert.equal(item.savedReply,undefined);
   assert.equal(item.finalText,undefined);assert.equal(item.forkEventID,0);
   assert.ok(!JSON.stringify(item).includes(called));
  }
 }
 const first=create();first.ingest(events.at(-1));const item=first.project([task]).find(r=>r.kind==='reply');
 assert.deepEqual(Array.from(item.speech,part=>part.text),[captured]);
 assert.equal(item.savedReply,undefined,'rehydrated terminal text is display-only');
});
test('only the exact transport outcome is unconfirmed; ordinary failure, interruption and remote cleanup stay distinct',()=>{
 const common={status:'interrupted',outcome:'completion_unconfirmed',captured_reply:'private unrelated data',summary:'Original status',pi_failure:{source:'transport',code:'stdout_record_too_large'}};
 for(const [type,id,extra] of [['task_interrupted','',{}],['task_failed','run1',{}],['task_interrupted','run1',{pi_failure:{source:'model',code:'stdout_record_too_large'}}],['task_interrupted','run1',{outcome:'unknown_kind'}],['task_interrupted','run1',{reply:'old final shape'}]]){
  const p=create();p.ingest(ev(1,type,id,JSON.stringify({...common,...extra})));
  const item=p.project([{...task,status:type.slice(5),result_summary:'Original status'}]).find(r=>r.kind==='reply');
  assert.equal(item.outcome,undefined);assert.ok(!JSON.stringify(item).includes(common.captured_reply));
 }
 const p=create();p.ingest(ev(1,'text_delta','run1','preserved stream'));p.ingest(ev(2,'remote_execution','run1','{"state":"unknown"}'));
 const item=p.project([task]).find(r=>r.kind==='reply');
 assert.equal(item.outcome,undefined);assert.equal(item.activity.kind,'cleanup_unknown');
 assert.equal(item.text,'preserved stream');assert.equal(item.savedReply,undefined);
});
test('a steer keeps earlier speech separate; only the last row carries the unconfirmed receipt',()=>{
 const p=create(),captured='Same closing message ✅';
 p.ingest(ev(1,'text_delta','run1','earlier'));
 p.ingest(ev(2,'steer_queued','run1',JSON.stringify({id:'steer',message:'check independently'})));
 p.ingest(ev(3,'assistant_message_start','run1','{"index":2}'));
 p.ingest(ev(4,'text_delta','run1',captured));
 p.ingest(ev(5,'assistant_message_end','run1','{"index":2}'));
 p.ingest(ev(6,'task_interrupted','run1',JSON.stringify({outcome:'completion_unconfirmed',captured_reply:captured,pi_failure:{source:'transport',code:'stdout_record_too_large'}})));
 const rows=Array.from(p.project([task]));
 assert.deepEqual(rows.map(row=>row.kind),['user','reply','steer','reply']);
 assert.deepEqual(rows.filter(row=>row.kind==='reply').map(row=>[row.text,row.outcome]),[['earlier',undefined],[captured,'completion_unconfirmed']]);
});

// permission_expired: the server timed a request out. History keeps it per (task, Run,
// request), through settlement and replay; the reply card says it did not run.
const expiredEvent=(id,run,request,extra={})=>ev(id,'permission_expired',run,JSON.stringify({id:request,task_id:task.id,run_id:run,project_id:'p',employee_id:'fe',capability:'shell',resource:'git push',status:'expired',...extra}));
test('expired approvals are projected once per task/Run/request, survive settlement and rebuild from history',()=>{
 const p=create(),history=[ev(1,'run_starting','run1',''),ev(2,'permission_pending','run1',JSON.stringify({id:'req1',status:'pending'})),expiredEvent(3,'run1','req1'),expiredEvent(4,'run1','req1'),ev(5,'text_delta','run1','Skipped that step.'),ev(6,'task_completed','run1',JSON.stringify({summary:'Done'}))];
 for(const event of history)p.ingest(event);p.ingest(history[2]);
 const settled={...task,status:'completed',result_summary:'Done'},reply=()=>p.project([settled]).find(r=>r.kind==='reply');
 assert.deepEqual(Array.from(reply().expired,item=>[item.runID,item.id,item.capability]),[['run1','req1','shell']],'replayed and duplicated events stay one record');
 assert.equal(p.state(task.id).runs.get('run1').approvals.size,0,'no longer waiting');
 const rebuilt=create();for(const event of history)rebuilt.ingest(event);assert.equal(rebuilt.project([settled]).find(r=>r.kind==='reply').expired.length,1,'a reload restores it from SSE history');
 // Same request ID in another Run is another record; a later silent Run keeps an earlier record visible.
 p.ingest(ev(7,'run_starting','run2',''));p.ingest(expiredEvent(8,'run2','req1'));p.ingest(ev(9,'run_starting','run3',''));
 const rows=p.project([{...task,status:'running'}]).filter(r=>r.kind==='reply');
 assert.deepEqual(JSON.parse(JSON.stringify(rows.map(r=>[r.runID,r.expired.length]))),[['run1',1],['run2',1],['run3',0]]);
 assert.equal(create().constructor.expired(Array.from(p.state(task.id).runs.values())).length,2);
});
test('duplicate starts cannot reset an open timer or resurrect a returned tool; nested calls do not inflate progress',()=>{
 const p=create(),send=(id,kind,toolCallId)=>p.ingest(ev(id,'tool_execution_'+kind,'r',JSON.stringify({toolName:'read',toolCallId})));
 send(1,'start','a');send(2,'start','b');send(3,'start','a');send(4,'start','a/1');
 const run=p.state('leader').runs.get('r'), wait=()=>p.constructor.observedWait(run,'tool');
 assert.deepEqual({...wait()},{since:Date.parse(ev(1).created_at),count:2,command:false});
 send(5,'end','b');send(6,'start','b');assert.equal(wait().count,1);assert.equal(wait().returned,1);
 send(7,'end','a/1');send(8,'end','a');assert.equal(run.tools.size,0);assert.equal(wait(),null);
});

test('observed tool age follows open call IDs across parallel finishes, approvals, delegation and terminal cleanup',()=>{
 const p=create(),start=(id,call,name)=>p.ingest(ev(id,'tool_execution_start','r',JSON.stringify({toolCallId:call,toolName:name,args:{command:'SECRET'}})));
 start(1,'build','bash');start(2,'read','read');
 const run=p.state('leader').runs.get('r'),wait=()=>p.constructor.observedWait(run,p.response(task,run)?.kind);
 assert.deepEqual({...wait()},{since:Date.parse(ev(1).created_at),command:true,count:2});
 p.ingest(ev(3,'permission_requested','r','{"id":"ask"}'));assert.equal(wait(),null);
 p.ingest(ev(4,'permission_granted','r','{"id":"ask"}'));
 p.ingest(ev(5,'tool_execution_end','r','{"toolCallId":"read"}'));
 assert.deepEqual({...wait()},{since:Date.parse(ev(1).created_at),command:true,count:1,returned:1});
 assert.equal(run.toolStarts.size,1);
 p.ingest(ev(6,'task_phase','r','{"phase":"waiting_children"}'));assert.equal(run.toolStarts.size,0);assert.equal(wait(),null);
 start(7,'web','web_fetch');assert.equal(wait().returned,undefined);
 p.ingest(ev(8,'task_failed','r','{}'));assert.equal(run.toolStarts.size,0);assert.equal(wait(),null);
});

test('new assistant boundaries do not reuse earlier thinking or typing',()=>{
 const p=create();p.ingest(ev(1,'assistant_message_start','r','{"index":1}'));p.ingest(ev(2,'thinking_delta','r','private'));
 const run=p.state('leader').runs.get('r');assert.equal(p.response(task,run).kind,'thinking');
 p.ingest(ev(3,'assistant_message_end','r','{"index":1}'));p.ingest(ev(4,'assistant_message_start','r','{"index":2}'));
 assert.equal(p.response(task,run).kind,'responding');assert.equal(run.lastStream,'');assert.equal(run.thinking,'private');
 p.ingest(ev(5,'text_delta','r','public'));p.ingest(ev(6,'assistant_message_end','r','{"index":2}'));
 assert.equal(p.response(task,run,true,Date.parse(ev(5).created_at)+50).kind,'responding');
});

test('mismatched or malformed expiry events never fabricate a record',()=>{
 for(const extra of [{task_id:'other'},{run_id:'elsewhere'},{status:'pending'},{capability:'Shell; rm'},{id:''}]){
  const p=create();p.ingest(ev(1,'run_starting','run1',''));p.ingest(expiredEvent(2,'run1','req',extra));
  assert.equal(p.project([task]).find(r=>r.kind==='reply').expired.length,0,JSON.stringify(extra));
 }
 const p=create();p.ingest(ev(1,'run_starting','run1',''));p.ingest(ev(2,'permission_denied','run1',JSON.stringify({id:'r',task_id:task.id,run_id:'run1',capability:'shell',status:'denied'})));
 assert.equal(p.project([task]).find(r=>r.kind==='reply').expired.length,0,'a user denial is not an expiry');
});
test('the reply card shows the expiry note and the existing continue entry only once the task has stopped',()=>{
 class El{constructor(tag){this.tagName=tag;this.children=[];this.dataset={};this.attributes={};this.listeners={};this.style={setProperty(){}};this.parentElement=null;this.hidden=false;this._t='';}
  set textContent(v){this._t=String(v);this.children=[];}get textContent(){return this._t+this.children.map(c=>c.textContent).join('');}
  append(...n){for(const x of n)this.appendChild(x);}appendChild(x){return this.insertBefore(x,null);}
  insertBefore(x,ref){if(x.parentElement)x.parentElement.children.splice(x.parentElement.children.indexOf(x),1);x.parentElement=this;const i=ref?this.children.indexOf(ref):-1;if(i<0)this.children.push(x);else this.children.splice(i,0,x);return x;}
  replaceChildren(...n){this.children=[];this._t='';this.append(...n);}setAttribute(k,v){this.attributes[k]=v;}addEventListener(k,f){this.listeners[k]=f;}}
 const c={window:{},document:{createElement:tag=>new El(tag)}};vm.createContext(c);vm.runInContext(fs.readFileSync(require('node:path').join(__dirname,'../web/messages.js'),'utf8'),c);
 const ui=new c.window.BotsTeamConversationUI(),continued=[];ui.capability=cap=>({shell:'Run a shell command'})[cap];ui.continueTask=id=>continued.push(id);
 const ref={card:new El('article'),authorInfo:new El('div'),typingCursor:{style:{}},lastActivityLabel:new El('span')};
 const record={id:'req1',runID:'run1',capability:'shell',eventID:3},entry=(status,extra={})=>({kind:'reply',task:{...task,status},runID:'run1',images:[],activity:null,latest:true,expired:[record],...extra});
 ui.update(ref,entry('running'),true);
 const box=ref.expiredBox;assert.ok(box);assert.equal(box.parentElement,ref.card);assert.equal(box.hidden,false);assert.equal(box.attributes.role,'note');
 assert.equal(box.children[0].textContent,'Approval expired · this request did not run · Run a shell command');
 assert.equal(ref.expiredContinue.hidden,true,'a running task cannot be continued yet');
 ui.update(ref,entry('failed'),false);assert.equal(box.children[0].textContent,'授权已过期 · 本次请求未执行 · Run a shell command');assert.equal(ref.expiredContinue.hidden,false);assert.equal(ref.expiredContinue.textContent,'继续任务');
 ref.expiredContinue.listeners.click();assert.deepEqual(continued,[task.id]);
 ui.update(ref,entry('completed',{task:{...task,status:'completed',parent_id:'root'}}),true);assert.equal(ref.expiredContinue.textContent,'Let it continue');
 ui.update(ref,entry('completed',{task:{...task,status:'completed',control:{replacement_task_id:'next'}}}),true);assert.equal(ref.expiredContinue.hidden,true,'already continued elsewhere');
 ui.update(ref,entry('completed',{latest:false}),true);assert.equal(ref.expiredContinue.hidden,true,'only the latest Run offers it');
 ui.canContinue=()=>false;ui.update(ref,entry('failed'),true);assert.equal(ref.expiredContinue.hidden,true,'Loop chats and unavailable Bots keep it hidden');
 ui.update(ref,entry('failed',{expired:[]}),true);assert.equal(box.hidden,true);
});
