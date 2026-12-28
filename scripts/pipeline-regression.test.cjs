const fs = require('node:fs'), vm = require('node:vm'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');
const load = () => { const c = { window: {} }; vm.createContext(c); for (const file of ['dom.js', 'pipeline.js']) vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'), c); return c.window.BotsTeamPipeline; };
const P = load();
const plan = { summary: 'API + page', tasks: [
  { key: 'api', task_id: 't-api', assigned_employee_id: 'backend', title: 'API', acceptance: 'go test' },
  { key: 'page', task_id: 't-page', assigned_employee_id: 'frontend', title: 'Page', acceptance: 'renders' },
  { key: 'review_gate', task_id: 't-review', assigned_employee_id: 'reviewer', title: 'Review', depends_on: ['api', 'page'], kind: 'review' },
] };
const names = { backend: 'Backend', frontend: 'Frontend', reviewer: 'Reviewer' };
const run = (tasks, english = true) => P.view(plan, new Map(tasks.map(t => [t.id, t])), id => names[id], english);

test('independent writers share the first stage; the review gate is its own later stage', () => {
  const model = run([]);
  assert.equal(JSON.stringify(model.columns.map(column => column.map(work => work.key))), JSON.stringify([['api', 'page'], ['review_gate']]));
  assert.deepEqual(Array.from(model.labels), ['Step 1', 'Review']);
  assert.equal(model.total, 3); assert.equal(model.settled, 0);
});

test('reviewer waits only for unfinished upstream members and names them', () => {
  const model = run([{ id: 't-api', status: 'completed' }, { id: 't-page', status: 'running' }, { id: 't-review', status: 'pending', phase: 'waiting_dependency' }]);
  assert.equal(model.nodes.get('review_gate').state, 'waiting'); assert.equal(model.nodes.get('review_gate').label, 'Waiting for Frontend');
  assert.equal(model.nodes.get('page').state, 'running'); assert.equal(model.settled, 1);
});

test('persisted dependencies across batches use same-turn sources only and never replace explicit queue phases',()=>{
  const task={id:'review',parent_id:'root',project_id:'p',conversation_id:'chat',status:'pending',phase:'waiting_dependency',dependency_task_ids:['old','old','other','outside','unknown','review']};
  const prior={...task,id:'old',assigned_employee_id:'backend',status:'running',phase:''};
  const byID=new Map([task,prior,{...prior,id:'other',conversation_id:'elsewhere',assigned_employee_id:'PRIVATE'},{...prior,id:'outside',parent_id:'other-root',assigned_employee_id:'FOREIGN'}].map(t=>[t.id,t]));
  const state=()=>P.nodeState({task_id:'review'},task,{tasks:[]},byID,id=>names[id]||id,true);
  assert.equal(state().label,'Waiting for Backend');assert.deepEqual(Array.from(state().waitingOn),['old']);
  task.phase='run_slot_queue';assert.equal(state().label,'Queued · waiting for a run slot');assert.equal(state().waitingOn,undefined);
  task.phase='waiting_dependency';prior.status='completed';assert.equal(state().label,'Waiting for dependencies');
  task.phase='waiting_children';task.status='running';assert.equal(state().label,'Waiting for child tasks');
  task.phase='dispatch_paused';assert.equal(state().label,'Dispatch paused');
});

test('review verdict, idle skip and upstream failure come from persisted results', () => {
  const done = [{ id: 't-api', status: 'completed' }, { id: 't-page', status: 'completed' }];
  assert.equal(run([...done, { id: 't-review', status: 'completed', result_summary: 'CHANGES_REQUESTED\nweb/a.js:3 bug' }]).nodes.get('review_gate').state, 'changes');
  assert.equal(run([...done, { id: 't-review', status: 'completed', result_summary: '[Review skipped] nothing' }]).nodes.get('review_gate').state, 'skipped');
  assert.equal(run([{ id: 't-api', status: 'failed', result_summary: 'boom' }, { id: 't-page', status: 'completed' }, { id: 't-review', status: 'failed', result_summary: 'Not executed: dependency "API" failed' }]).nodes.get('review_gate').state, 'blocked');
  assert.equal(run([{ id: 't-api', status: 'pending', phase: 'workspace_queue' }]).nodes.get('api').label, 'Queued · workspace busy');
  assert.equal(run([{ id: 't-api', status: 'pending', phase: 'run_slot_queue' }]).nodes.get('api').label, 'Queued · waiting for a run slot');
  assert.equal(run([{ id: 't-api', status: 'running', phase: 'waiting_approval' }], false).nodes.get('api').label, '等待你的授权');
});

test('a verdict must occupy the first line, not be a word in commentary', () => {
  const state = result_summary => run([{id:'t-review', status:'completed', result_summary}]).nodes.get('review_gate').state;
  for (const text of ['NOT APPROVED', 'Cannot APPROVE', 'DISAPPROVE', 'No CHANGES_REQUESTED', 'APPROVE / CHANGES_REQUESTED', 'Notes\nAPPROVE']) assert.equal(state(text), 'done', text);
  assert.equal(state('**APPROVE**\r\nVerified'), 'approved');
  assert.equal(state('changes_requested\nFix'), 'changes');
  assert.equal(run([{id:'t-api',status:'running',phase:'waiting_question'}]).nodes.get('api').state, 'approval');
});

test('malformed cyclic plans render without looping', () => {
  const cyclic = { tasks: [{ key: 'a', depends_on: ['b'] }, { key: 'b', depends_on: ['a'] }] };
  assert.equal(P.stages(cyclic).flat().length, 2);
});

test('a settled capability blocker is not shown as completed or an infrastructure failure',()=>{
  const model=run([{id:'t-page',status:'failed',result_summary:'ESCALATION_REQUIRED: unresolved ordering; focused check failed'}],false);
  assert.equal(model.nodes.get('page').state,'changes');assert.equal(model.nodes.get('page').label,'能力瓶颈 · 待升级');
});

test('stage labels name where a member task sits in the pipeline', () => {
  assert.equal(P.stageLabel(plan, 't-api', true), 'Step 1');
  assert.equal(P.stageLabel(plan, 't-review', false), '审查');
  assert.equal(P.stageLabel(plan, 'unknown', true), '');
});

const graphTask = (id, extra={}) => ({id, title:id, assigned_employee_id:id, parent_id:'root', status:'pending', ...extra});
const graphNode = (id, dependencies=[]) => ({id,work:{task_id:id},state:'queued',label:'Queued',dependencies});
test('diagram excludes unresolved plan entries and never invents a delegation without a real parent',()=>{
  const root=graphTask('root'),tasks=new Map([root,graphTask('a'),graphTask('orphan',{parent_id:'unknown'})].map(task=>[task.id,task]));
  const view=P.diagram([graphNode('a'),graphNode('missing'),graphNode('orphan'),{id:'placeholder',work:{}},graphNode('a')],root,tasks,id=>id,true);
  assert.deepEqual(Array.from(view.nodes,node=>node.id),['root','a','orphan']);assert.equal(view.total,2);
  assert.deepEqual(JSON.parse(JSON.stringify(view.edges)),[{from:'root',to:'a',kind:'delegation'}]);
  assert.equal(P.diagram([graphNode('missing')],root,tasks,id=>id).nodes.length,0);
});
test('diagram uses nested task ownership, durable dependency IDs, and safe cycle routing',()=>{
  const root=graphTask('root'),tasks=new Map([root,graphTask('a'),graphTask('b',{parent_id:'a'}),graphTask('c',{dependency_task_ids:['b','missing','c','b']})].map(task=>[task.id,task]));
  const nodes=['a','b','c'].map(id=>graphNode(id)),view=P.diagram(nodes,root,tasks,id=>id);
  assert.deepEqual(JSON.parse(JSON.stringify(view.edges)),[{from:'root',to:'a',kind:'delegation'},{from:'a',to:'b',kind:'delegation'},{from:'b',to:'c',kind:'dependency'}]);
  assert.ok(view.nodes.find(n=>n.id==='c').x>view.nodes.find(n=>n.id==='b').x);
  const cyclic=P.diagram([graphNode('a',['b']),graphNode('b',['a'])],root,tasks,id=>id);
  assert.equal(cyclic.nodes.length,3);assert.ok(cyclic.nodes.every(n=>Number.isFinite(n.x)&&Number.isFinite(n.y)));
});
test('diagram geometry is independent of statuses and task snapshot order',()=>{
  const root=graphTask('root'),tasks=new Map([root,graphTask('a'),graphTask('b')].map(task=>[task.id,task]));
  const order=new Map([['a',0],['b',1]]),before=P.diagram([graphNode('a'),graphNode('b')],root,tasks,id=>id,true,order);
  tasks.get('a').status='completed';
  const after=P.diagram([{...graphNode('b'),state:'running'}, {...graphNode('a'),state:'done'}],root,tasks,id=>id,true,order);
  const positions=v=>JSON.stringify(v.nodes.map(n=>[n.id,n.x,n.y]));assert.equal(positions(before),positions(after));assert.equal(after.running,1);
});
test('the coordinator is a narrow hub and the usual four lanes fit a 760px chat column',()=>{
  const root=graphTask('root'),tasks=new Map([root,graphTask('a'),graphTask('b',{dependency_task_ids:['a']}),graphTask('c',{dependency_task_ids:['b'],kind:'review'})].map(task=>[task.id,task]));
  const view=P.diagram(['a','b','c'].map(id=>graphNode(id)),root,tasks,id=>id,true),hub=view.nodes.find(node=>node.coordinator),card=view.nodes.find(node=>node.id==='a');
  assert.equal(hub.w,P.DIAGRAM.hub);assert.equal(card.w,P.DIAGRAM.width);assert.ok(hub.w<card.w);assert.equal(card.x,hub.x+hub.w+P.DIAGRAM.gapX);
  assert.deepEqual(Array.from(view.lanes,lane=>[lane.label,lane.w]),[['COORDINATE',hub.w],['EXECUTE',card.w],['FOLLOW-ON',card.w],['REVIEW',card.w]]);
  assert.ok(view.width<=754,'chat card 760 - padding - border');assert.equal(card.employeeID,'a','nodes carry the real assignee for their avatar');
  assert.equal(view.width,view.nodes.at(-1).x+card.w+P.DIAGRAM.pad);
});
test('settled batch coordination stays quiet during later Leader work, but missing task snapshots cannot end a batch',()=>{
  const root=graphTask('root',{status:'running'}),done=graphTask('a',{status:'completed'}),tasks=new Map([root,done].map(task=>[task.id,task]));
  const layout=nodes=>P.diagram(nodes,root,tasks,id=>id,true).nodes.find(node=>node.id==='root');
  assert.equal(layout([graphNode('a')]).state,'done');assert.equal(layout([graphNode('a')]).label,'Batch ended');
  assert.equal(layout([graphNode('a'),graphNode('missing')]).state,'running');
  assert.equal(root.status,'running','batch display never mutates the real Leader task');
});

test('route states reflect actual task activity without lighting completed siblings or coordinator fan-out',()=>{
  const delegation={kind:'delegation'},dependency={kind:'dependency'},state=(value,label)=>({state:value,label});
  const route=(edge,from,to)=>P.routeState(edge,state(from),state(to),true).state;
  assert.equal(route(delegation,'running','queued'),'idle','coordinator activity is not child activity');
  assert.equal(route(delegation,'running','done'),'idle','completed child stays quiet');
  assert.equal(route(delegation,'queued','running'),'active');
  assert.equal(route(dependency,'running','waiting'),'active');
  assert.match(P.routeState(dependency,state('running'),state('waiting'),true).label,/downstream has not started/);
  assert.equal(route(dependency,'done','waiting'),'idle');
  assert.equal(route(dependency,'done','running'),'active');
  assert.equal(route(dependency,'running','done'),'idle','terminal destination wins over historical source activity');
  for(const finished of ['done','approved','skipped','stopped','stopping'])assert.equal(route(dependency,'failed',finished),'idle');
  for(const waiting of ['approval','blocked','changes'])assert.equal(route(delegation,'running',waiting),'attention');
  assert.equal(route(dependency,'failed','waiting'),'failed');
  assert.equal(route(dependency,'stopped','waiting'),'attention');
  assert.equal(route(dependency,'approval','waiting'),'attention');
  assert.equal(route(dependency,'done','failed'),'failed');
  assert.equal(P.routeState(delegation,null,null).state,'idle');
});

test('cross-batch review fixes retain their real sources instead of falling back to Leader delegation',()=>{
  const root=graphTask('root',{status:'running'}),author=graphTask('author',{status:'completed'});
  const review=graphTask('review',{status:'completed',kind:'review',result_summary:'CHANGES_REQUESTED\nFix the timeout.'});
  const fix=graphTask('fix',{status:'running',dependency_task_ids:['author','review']});
  const tasks=new Map([root,author,review,fix].map(task=>[task.id,task]));
  const view=P.diagram([{...graphNode('fix'),state:'running'}],root,tasks,id=>id,true);
  assert.deepEqual(JSON.parse(JSON.stringify(view.edges)),[{from:'author',to:'fix',kind:'dependency'},{from:'review',to:'fix',kind:'rework'}]);
  assert.deepEqual(Array.from(view.nodes,node=>node.id),['author','review','fix']);
  assert.equal(view.nodes.find(node=>node.id==='review').reference,true);assert.equal(view.nodes.find(node=>node.id==='review').state,'changes');
  assert.equal(view.total,1);assert.equal(view.running,1);assert.equal(view.attention,0,'prior review findings are not a blocked current task');
  assert.equal(view.lanes[0].label,'PRIOR TASKS');
  assert.ok(view.nodes.find(node=>node.id==='review').x<view.nodes.find(node=>node.id==='fix').x);
  const edge=view.edges.find(edge=>edge.kind==='rework');
  assert.equal(P.routeState(edge,view.nodes.find(node=>node.id==='review'),{state:'running'},true).state,'active','an expected review-fix link must not look blocked');
  assert.equal(P.routeState(edge,{state:'changes'},{state:'done'},true).state,'idle');
  assert.equal(tasks.size,4);assert.equal(fix.parent_id,'root','the real scheduler and task ancestry are unchanged');
});

test('prior sources are scope-fenced, not recursive, and cannot invent Leader links for unresolved dependencies',()=>{
  const root=graphTask('root',{project_id:'p',conversation_id:'c',channel:'project'});
  const prior=graphTask('prior',{project_id:'p',conversation_id:'c',channel:'project',dependency_task_ids:['ancestor']});
  const other=graphTask('other',{project_id:'elsewhere',conversation_id:'c',channel:'project'});
  const fix=graphTask('fix',{...root,id:'fix',parent_id:'root',dependency_task_ids:['prior','other','missing']});
  const independent=graphTask('new',{...root,id:'new',parent_id:'root',dependency_task_ids:[]});
  const tasks=new Map([root,prior,other,fix,independent,graphTask('ancestor')].map(task=>[task.id,task]));
  const view=P.diagram([graphNode('fix'),graphNode('new')],root,tasks,id=>id,true);
  assert.deepEqual(JSON.parse(JSON.stringify(view.edges)),[{from:'prior',to:'fix',kind:'dependency'},{from:'root',to:'new',kind:'delegation'}]);
  assert.equal(view.total,2);assert.equal(view.nodes.some(node=>['other','missing','ancestor'].includes(node.id)),false);
  const unresolved=P.diagram([graphNode('fix',['missing'])],root,new Map([root,{...fix,dependency_task_ids:['missing']}].map(task=>[task.id,task])),id=>id);
  assert.equal(unresolved.edges.length,0,'an unresolved dependency is never rewritten as a Leader delegation');
});
