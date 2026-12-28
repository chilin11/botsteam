// Team conversation: genuine replies plus a collapsible graph of real tasks.
const fs = require('node:fs'), vm = require('node:vm'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');

class Element {
  constructor(tag = 'div') { this.tagName = tag; this.children = []; this.dataset = {}; this.style = {}; this.attributes = {}; this.listeners = {}; this._text = ''; this.hidden = false; }
  set textContent(value) { this._text = String(value); for (const child of this.children) child.parentElement = null; this.children = []; }
  get textContent() { return this._text + this.children.map(child => child.textContent).join(''); }
  appendChild(child) { child.remove(); this.children.push(child); child.parentElement = this; return child; }
  append(...children) { children.forEach(child => this.appendChild(child)); }
  replaceChildren(...children) { for (const child of this.children) child.parentElement = null; this.children = []; this._text = ''; this.append(...children); }
  insertBefore(child, before) { child.remove(); const index = this.children.indexOf(before); this.children.splice(index < 0 ? this.children.length : index, 0, child); child.parentElement = this; return child; }
  remove() { if (this.parentElement) this.parentElement.children = this.parentElement.children.filter(child => child !== this); this.parentElement = null; }
  setAttribute(key, value) { this.attributes[key] = String(value); }
  getAttribute(key) { return this.attributes[key]; }
  addEventListener(key, fn) { this.listeners[key] = fn; }
}
const descendants = node => node.children.flatMap(child => [child, ...descendants(child)]);
const find = (node, cls) => descendants(node).filter(child => String(child.className).split(' ').includes(cls));

function load() {
  const timers = [];
  const c = { window: {}, document: { createElement: tag => new Element(tag), createElementNS: (_, tag) => new Element(tag) }, Date, setTimeout: (fn, ms) => { const t = { fn, ms }; timers.push(t); return t; }, clearTimeout: t => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); } };
  vm.createContext(c);
  for (const file of ['dom.js', 'activity.js', 'messages.js', 'pipeline.js', 'todos.js', 'team-block.js']) vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'), c);
  return { B: c.window.BotsTeamTeamBlock, Messages:c.window.BotsTeamMessageProjection, Activity:c.window.BotsTeamActivity.Projection, G: {layout: c.window.BotsTeamPipeline.diagram}, timers };
}
const { B } = load();
const names = { fe: 'Frontend', be: 'Backend', rv: 'Reviewer', db: 'DB expert' };
const nameOf = id => names[id] || id;
const json = v => JSON.parse(JSON.stringify(v));
const plan = { summary: 'API + page', tasks: [
  { key: 'fe', task_id: 'c-fe', assigned_employee_id: 'fe', title: 'Page' },
  { key: 'be', task_id: 'c-be', assigned_employee_id: 'be', title: 'API' },
  { key: 'review_gate', task_id: 'c-rv', assigned_employee_id: 'rv', title: 'Review', depends_on: ['fe', 'be'], kind: 'review' },
] };
const child = (id, emp, extra = {}) => ({ id, parent_id: 'root', assigned_employee_id: emp, status: 'pending', created_at: '2026-01-01T00:00:01Z', ...extra });
const byID = tasks => new Map(tasks.map(task => [task.id, task]));

test('one row per Bot, in dependency order, with the real waiting reason', () => {
  const tasks = byID([child('c-fe', 'fe', { status: 'running' }), child('c-be', 'be', { status: 'running' }), child('c-rv', 'rv', { phase: 'waiting_dependency' })]);
  const rows = json(B.model(plan, tasks, nameOf, true));
  assert.deepEqual(rows.map(row => row.name), ['Frontend', 'Backend', 'Reviewer']);
  assert.deepEqual(rows.map(row => row.state), ['running', 'running', 'waiting']);
  assert.equal(rows[2].label, 'Waiting for Frontend · Backend');
});

test('a Bot with several tasks in one plan is one row; its stop scope keeps every unfinished task, never settled ones', () => {
  const multi = { tasks: [
    { key: 'one', task_id: 'one', assigned_employee_id: 'fe' }, { key: 'two', task_id: 'two', assigned_employee_id: 'fe' },
    { key: 'three', task_id: 'three', assigned_employee_id: 'fe', depends_on: ['one'] }, { key: 'done', task_id: 'done', assigned_employee_id: 'fe' }] };
  const rows = json(B.model(multi, byID([child('one', 'fe', { status: 'running' }), child('two', 'fe', { status: 'running' }), child('three', 'fe'), child('done', 'fe', { status: 'completed' })]), nameOf, true));
  assert.equal(rows.length, 1); assert.equal(rows[0].count, 4); assert.deepEqual(rows[0].liveTaskIDs, ['one', 'two', 'three']); assert.equal(rows[0].taskID, 'one');
  assert.equal(B.rowContent(rows[0], {}, true).meta[0].text, '4 tasks', 'the trailing count says how many tasks the Bot holds');
});

test('the same Bot in another turn is another block and another stop scope', () => {
  const a = { tasks: [{ key: 'a', task_id: 'a1', assigned_employee_id: 'fe' }] }, b = { tasks: [{ key: 'b', task_id: 'b1', assigned_employee_id: 'fe' }] };
  const tasks = byID([child('a1', 'fe', { status: 'running', parent_id: 'a' }), child('b1', 'fe', { status: 'running', parent_id: 'b' })]);
  assert.deepEqual(json(B.model(a, tasks, nameOf)).map(row => row.liveTaskIDs), [['a1']]);
  assert.deepEqual(json(B.model(b, tasks, nameOf)).map(row => row.liveTaskIDs), [['b1']]);
});

test('children no plan names still appear in the turn instead of vanishing', () => {
  const fix = { tasks: [{ key: 'fix', task_id: 'c-fix', assigned_employee_id: 'fe' }] };
  const kids = [child('c-fe', 'fe'), child('c-fix', 'fe'), child('c-one', 'db', { status: 'running' })];
  const extra = B.extras([plan, fix], kids);
  assert.deepEqual(extra.map(task => task.id), ['c-one']);
  const rows = json(B.model(fix, byID(kids), nameOf, false, extra));
  assert.deepEqual(rows.map(row => row.name), ['Frontend', 'DB expert']); assert.equal(rows[1].state, 'running');
});
test('dispatch batches own only their tasks and chronological extras, with replay-safe deduplication',()=>{
  const entries=[{id:'p1',time:'2026-01-01T00:00:01Z',plan},{id:'p2',time:'2026-01-01T00:00:05Z',plan:{tasks:[plan.tasks[0],{key:'next',task_id:'next',assigned_employee_id:'fe'}]}}];
  const children=[child('early','db',{created_at:'2026-01-01T00:00:03Z'}),child('late','db',{created_at:'2026-01-01T00:00:06Z'})];
  const first=B.batch(entries[0],entries,children),later=B.batch(entries[1],entries,children);
  assert.deepEqual(json(first.plan.tasks),plan.tasks);assert.deepEqual(first.extra.map(task=>task.id),['early']);assert.equal(first.number,1);
  assert.deepEqual(json(later.plan.tasks).map(work=>work.task_id),['next']);assert.deepEqual(later.extra.map(task=>task.id),['late']);assert.equal(later.number,2);
  assert.equal(entries[1].plan.tasks.length,2,'persisted plans are untouched');
  assert.deepEqual(B.batch({id:'legacy',plan:{tasks:[]}},[],children).extra.map(task=>task.id),['early','late']);
});

test('remote cleanup quarantine is unfinished (stoppable) but never shown as running', () => {
  const rows = json(B.model(plan, byID([child('c-fe', 'fe', { status: 'running', phase: 'cleanup_unknown' })]), nameOf, true));
  assert.equal(rows[0].state, 'blocked'); assert.equal(rows[0].live, true); assert.match(rows[0].label, /cleanup unconfirmed/);
});

test('parallel labels count only open top-level calls; no private argument or unknown name enters the summary', () => {
  const run={tools:new Map([['x','read'],['y','read_batch'],['x/1','write'],['z','code_query'],['w','grep']]),lastActivity:{tool:'read',args:{path:'PRIVATE'}}};
  assert.equal(B.actionText(run,true),'Read ×2 · Search ×2');
  run.tools.set('shell','bash');run.tools.set('custom','PRIVATE');
  assert.equal(B.actionText(run,false),'命令 · 读取 ×2 +3');
  assert.equal(B.rowContent({state:'running',label:'Working',count:1,task:{}},{run},true).text,'Command · Read ×2 +3');
  run.phase='starting';assert.equal(B.actionText(run,true),'Starting');
});

test('running rows show the current action: category · short object, then thinking/writing', () => {
  const row = { state: 'running', label: 'Working', count: 1, task: {} };
  const run = (extra) => ({ tools: new Map(), ...extra });
  const edit = run({ tools: new Map([['c1', 'edit']]), lastActivity: { tool: 'edit', ended: false, args: { path: '/work/A/web/src/Orders.tsx' } } });
  assert.equal(B.rowContent(row, { run: edit, path: p => p.replace('/work/A/', '') }, true).text, 'Edit · web/src/Orders.tsx');
  const long = 'npm run build -- --filter web && node scripts/checks.cjs --strict\nsecond line';
  const shell = run({ tools: new Map([['c2', 'bash']]), lastActivity: { tool: 'bash', ended: false, args: { command: long } } });
  const text = B.rowContent(row, { run: shell }, true).text;
  assert.equal(text.split(' · ')[1], long.slice(0, 40), 'commands keep their first 40 characters only');
  assert.equal(B.rowContent(row, { run: run({}) }, false).text, '思考中');
  assert.equal(B.rowContent(row, { run: run({ lastStream: 'text' }) }, false).text, '撰写中');
  assert.equal(B.rowContent(row, { run: run({ retry: { attempt: 2, max: 5, category: 'rate_limit' } }) }, false).text, '服务商限流 · 重试 2/5');
  const todos = [{ status: 'completed' }, { status: 'completed' }, { status: 'in_progress' }];
  assert.equal(B.rowContent(row, { run: edit, todos }, false).text.endsWith('（2/3）'), true);
});

test('settled rows show one plain sentence and the handoff file count', () => {
  const done = { state: 'done', label: 'Done', count: 1, task: { status: 'completed', result_summary: '## Result\n**Added** `max_rows` check to [Orders.tsx](./web/Orders.tsx). More text.' } };
  assert.equal(B.rowContent(done, {}, true).text, 'Added max_rows check to Orders.tsx', 'markdown stripped; file names are not sentence ends');
  const handoff = { summary: '已加 max_rows 校验，超限返回 422。另外补了测试。', changed_files: ['a.go', 'b.go', 'a.go'] };
  const content = B.rowContent(done, { handoff }, false);
  assert.equal(content.text, '已加 max_rows 校验，超限返回 422'); assert.deepEqual(json(content.meta), [{ kind: 'files', text: '2 个文件' }]);
  assert.equal(B.rowContent(done, { handoff: { ...handoff, headline: 'Headline wins' } }, true).text, 'Headline wins');
  const long = B.firstSentence('x'.repeat(200)); assert.equal(long.length, 80); assert.ok(long.endsWith('…'));
});

test('review, escalation and failure rows carry their reason and tone', () => {
  const review = { state: 'changes', label: '需要修改', count: 1, task: { status: 'completed', result_summary: 'CHANGES_REQUESTED\nweb/a.js:3 未处理空列表。其余没问题。' } };
  const content = B.rowContent(review, { handoff: { unresolved_issues: '- one\n- two' } }, false);
  assert.equal(content.text, '需要修改 · web/a.js:3 未处理空列表'); assert.equal(content.tone, 'amber'); assert.equal(content.meta.at(-1).text, '2 条遗留');
  const approved = { state: 'approved', label: 'Approved', count: 1, task: { status: 'completed', result_summary: 'APPROVE\nNo defects.' } };
  assert.equal(B.rowContent(approved, {}, true).text, 'Approved · No defects');
  const failed = { state: 'failed', label: 'Failed', count: 1, task: { status: 'failed', result_summary: 'Provider returned 500. Retried twice.' } };
  assert.deepEqual(json(B.rowContent(failed, {}, true)), { text: 'Provider returned 500', full: 'Provider returned 500', tone: 'rose', meta: [] });
  const view = B.summary([{ ...failed, live: false }, { state: 'approval', live: true }, { state: 'done', live: false }], false);
  assert.equal(view.progress, '1 项失败 · 1 项等你'); assert.equal(view.tone, 'rose');
  const ok = B.summary([{ state: 'done', live: false }, { state: 'approved', live: false }], false, { start: 0, end: 192000 });
  assert.equal(ok.progress, '2 / 2 完成 · 3 分 12 秒'); assert.equal(ok.allOk, true);
});

function ui(extra = {}) {
  const { B: Block, timers } = load(), calls = { focus: [], locate: [], stop: [], cont: [], retry: [], handoff: [] };
  const block = new Block.UI({ employee: id => ({ id }), name: emp => nameOf(emp.id), avatar() {}, focus: id => calls.focus.push(id), locate:id=>calls.locate.push(id),
    interrupt: (root, emp) => { calls.stop.push([root, emp]); }, interrupting: () => false, continue: id => calls.cont.push(id), retry: id => calls.retry.push(id),
    handoff: (task, fetch) => { calls.handoff.push([task.id, fetch]); return extra.handoff?.(task); },
    runs: id => { if (extra.projection) return [...extra.projection.state(id).runs.values()];
      const run=extra.runs?.[id], reply=extra.replies?.[id]; return run || reply ? [{...run,savedReply:run?.savedReply ?? reply}] : []; }, refresh() {} });
  return { block, calls, timers };
}
const render = (block, root, tasks, extra = {}) => block.update(root, { plan, tasksByID: byID(tasks), rootID: 'root', latest: true, english: true, ...extra });

test('one shared conversation: pending members stay compact, speech promotes the same node, inspect and stop are separate', async () => {
  const runs={}, {block,calls}=ui({runs}),root=block.create(),tasks=[child('c-fe','fe',{status:'running'}),child('c-be','be'),child('c-rv','rv')];
  render(block,root,tasks);
  assert.equal(root._refs.messages.children.length,0);assert.equal(root._refs.pending.children.length,3);
  const first=root._messages.get('c-fe').li;
  runs['c-fe']={text:'I am updating the page.',time:'2026-01-01T00:00:02Z',tools:new Map(),lastStream:'text'};
  render(block,root,tasks);assert.equal(root._refs.messages.children[0],first);assert.equal(root._refs.pending.children.length,2);
  assert.equal(find(first,'team-chat-reply')[0].textContent,runs['c-fe'].text,'the first actual words appear immediately');
  find(first,'team-chat-name')[0].listeners.click();assert.deepEqual(calls.focus,['c-fe']);
  await find(first,'team-chat-stop')[0].listeners.click();assert.deepEqual(calls.stop,[['root','fe']]);assert.equal(calls.focus.length,1);
  assert.equal(find(root,'team-structure').length,1);assert.equal(find(root,'team-block-modes').length,0);
});

test('the full final reply stays available in place, with no 360-character cut and no duplicated summary',()=>{
  const full='Complete analysis.\n'+('Detailed finding.\n'.repeat(600))+'J4_BODY_LIMIT\nFINAL_DECISION',replies={'c-fe':full};
  const {block}=ui({replies}),root=block.create(),tasks=[child('c-fe','fe',{status:'completed',result_summary:'Clipped summary\n[bounded]'})];
  render(block,root,tasks);const item=root._messages.get('c-fe');
  assert.equal(item.reply.textContent,'Complete analysis.');assert.equal(item.source.hidden,true);assert.equal(item.expand.hidden,false);assert.equal(item.li.dataset.expanded,'false');
  item.expand.listeners.click();assert.equal(item.li.dataset.expanded,'true');assert.equal(item.expand.getAttribute('aria-expanded'),'true');
  render(block,root,tasks);assert.equal(root._messages.get('c-fe'),item);assert.equal(item.li.dataset.expanded,'true');
  assert.equal(find(root,'team-chat-reply').filter(node=>node.textContent===full).length,1);
  assert.doesNotMatch(item.reply.textContent,/Clipped summary|\[bounded\]/);
});

test('members keep first-speech order even when the later speaker completes first',()=>{
  const runs={'c-be':{text:'Backend speaking first.',segments:[{time:'2026-01-01T00:00:02Z',eventID:10}]}};
  const {block}=ui({runs}),root=block.create(),tasks=[child('c-fe','fe',{status:'running'}),child('c-be','be',{status:'running'}),child('c-rv','rv')];
  render(block,root,tasks);const backend=root._refs.messages.children[0];
  runs['c-fe']={text:'Frontend speaking second.',segments:[{time:'2026-01-01T00:00:03Z',eventID:20}]};render(block,root,tasks);
  assert.deepEqual(root._refs.messages.children.map(n=>n.dataset.taskId),['c-be','c-fe']);
  render(block,root,[{...tasks[0],status:'completed'},tasks[1],tasks[2]]);
  assert.equal(root._refs.messages.children[0],backend);assert.deepEqual(root._refs.messages.children.map(n=>n.dataset.taskId),['c-be','c-fe']);
});

test('a Bot can post several tasks but has only one stop for its unfinished work in this turn',async()=>{
  const first={tasks:[{key:'one',task_id:'one',assigned_employee_id:'fe'}]},later={tasks:[{key:'two',task_id:'two',assigned_employee_id:'fe'}]};
  const runs={one:{text:'First assignment done.'},two:{text:'Second assignment in progress.'}},{block,calls}=ui({runs}),root=block.create();
  block.update(root,{plans:[first,later],tasksByID:byID([child('one','fe',{status:'completed'}),child('two','fe',{status:'running'})]),rootID:'root',latest:true,english:true});
  assert.equal(root._refs.messages.children.length,2);const stops=find(root,'team-chat-stop').filter(n=>!n.hidden);assert.equal(stops.length,1);
  await stops[0].listeners.click();assert.deepEqual(calls.stop,[['root','fe']]);
});
test('separate batches keep a single visible stop per Bot and its whole-turn scope',async()=>{
  const {block,calls}=ui(),first=block.create(),later=block.create();
  const tasks=[child('one','fe',{status:'running'}),child('two','fe',{status:'pending'})],input={tasksByID:byID(tasks),rootID:'root',latest:true,english:true,stopTasks:tasks};
  block.update(first,{...input,plan:{tasks:[{key:'one',task_id:'one'}]}});block.update(later,{...input,plan:{tasks:[{key:'two',task_id:'two'}]}});
  assert.equal(first._messages.get('one').stop.hidden,false);assert.equal(later._messages.get('two').stop.hidden,true);
  const stop=first._messages.get('one').stop;assert.equal(stop.textContent,'■ Stop');await stop.listeners.click();assert.deepEqual(calls.stop,[['root','fe']]);
  tasks[0].status='completed';block.update(first,{...input,plan:{tasks:[{key:'one',task_id:'one'}]}});block.update(later,{...input,plan:{tasks:[{key:'two',task_id:'two'}]}});
  assert.equal(first._messages.get('one').stop.hidden,true);assert.equal(later._messages.get('two').stop.hidden,false);
  tasks[1].control={user_interrupted:true};block.update(later,{...input,english:false,plan:{tasks:[{key:'two',task_id:'two'}]}});
  assert.equal(later._messages.get('two').stop.textContent,'■ 停止中');assert.equal(later._messages.get('two').stop.disabled,true);
});

test('current work follows the live checklist, not tool payloads or an earlier answer, and counts direct waits only',()=>{
  const runs={'c-fe':{tools:new Map([['tool','bash']]),lastActivity:{tool:'bash',args:{command:'PRIVATE'}}}};
  const {block,calls}=ui({runs}),root=block.create(),tasks=[child('c-fe','fe',{status:'running'}),child('c-be','be',{status:'completed'}),child('c-rv','rv',{phase:'waiting_dependency',dependency_task_ids:['c-fe','c-fe','c-be']})];
  const list=[{status:'completed',content:'old'},{status:'in_progress',content:'Wire keyboard navigation'},{status:'cancelled',content:'Cancelled item'},{status:'pending',content:'Check focus'},{status:'pending',content:'Check layout'}];
  block.o.todos=id=>id==='c-fe'?list:undefined;
  render(block,root,tasks);
  const {remaining,links,attention}=root._refs,live=links.get('c-fe');
  assert.equal(remaining.textContent,'2 open · 1 working');assert.equal(links.size,2);
  assert.equal(live.what.textContent,'Wire keyboard navigation');assert.equal(live.next.textContent,'2 pending · Check focus');
  assert.equal(live.impact.textContent,'1 waiting on this');assert.equal(links.get('c-rv').who.textContent,'Reviewer · Waiting for Frontend');
  assert.doesNotMatch(attention.textContent,/PRIVATE|Cancelled item|old|Backend/);
  live.listeners.click();assert.deepEqual(calls.locate,['c-fe']);assert.deepEqual(calls.stop,[]);
  list[1].status='completed';list[3].status='in_progress';render(block,root,tasks);
  assert.equal(links.get('c-fe'),live);assert.equal(live.what.textContent,'Check focus');assert.equal(live.next.textContent,'1 pending · Check layout');
  tasks[0].phase='compacting';render(block,root,tasks);assert.equal(live.what.textContent,'Page');assert.equal(live.next.hidden,true);assert.equal(root._messages.get('c-fe').status.textContent,'Compacting context');
  tasks[0].phase='waiting_approval';block.o.capability=()=> 'Write files';render(block,root,tasks);
  assert.match(live.who.textContent,/Awaiting approval · Write files/);assert.equal(live.what.textContent,'Page');assert.equal(live.next.hidden,true);
  tasks[0].status='completed';render(block,root,tasks);
  assert.equal(links.has('c-fe'),false);assert.equal(remaining.textContent,'1 open · 0 working');
  assert.doesNotMatch(attention.textContent,/Frontend|Check focus/);live.listeners.click();assert.deepEqual(calls.locate,['c-fe']);
});

test('large live batches prioritize requests and failures, keep open state and ignore unissued and replaced work',()=>{
  const {block}=ui(),root=block.create();
  const tasks=Array.from({length:8},(_,i)=>child('t'+i,'fe',{title:'Item '+i,status:'running'}));
  tasks[0].status='failed';tasks[0].control={replacement_task_id:'t1'};tasks[6].status='failed';tasks[7].phase='waiting_input';
  const config={plan:{tasks:tasks.map(t=>({key:t.id,task_id:t.id,title:t.title,assigned_employee_id:'fe'})).concat([{key:'idea',title:'Never dispatched'}])}};
  render(block,root,tasks,config);const {attention,moreWork,links}=root._refs;
  assert.equal(links.size,7);assert.equal(attention.children[0],links.get('t7'));assert.equal(attention.children[1],links.get('t6'));
  assert.equal(attention.children.filter(b=>!b.hidden).length,4);assert.equal(moreWork.textContent,'Show 3 more');
  moreWork.listeners.click();render(block,root,tasks,config);assert.ok(attention.children.every(b=>!b.hidden));assert.equal(moreWork.getAttribute('aria-expanded'),'true');
  moreWork.listeners.click();for(const t of tasks.slice(1,6))t.phase='waiting_input';render(block,root,tasks,config);
  assert.equal(attention.children.filter(b=>!b.hidden && b.dataset.phase==='waiting_input').length,6);assert.equal(links.get('t6').hidden,false);
  for(const t of tasks)t.status='completed';render(block,root,tasks,config);assert.equal(moreWork.hidden,true);assert.equal(root._refs.remaining.hidden,true);assert.equal(attention.hidden,true);
});

test('an open question or approval on this Run takes precedence before the phase arrives and does not leak across Runs',()=>{
  const {Messages}=load(),projection=new Messages(),{block,calls}=ui({projection}),root=block.create();
  const member=child('c-fe','fe',{status:'running',run_id:'r'}),tasks=[member];
  const emit=(id,type)=>projection.ingest({id,type,task_id:'c-fe',run_id:'r',payload:JSON.stringify({id:'p'}),created_at:'2026-01-01T00:00:01Z'});
  const located=[];block.o.locateQuestion=id=>located.push(id);block.o.capability=()=> 'Write';
  emit(1,'question_pending');render(block,root,tasks);const link=root._refs.links.get('c-fe');
  assert.equal(link.dataset.phase,'waiting_input');assert.equal(root._structure.items.get('c-fe').button.dataset.state,'approval');
  assert.equal(root._messages.get('c-fe').authorize.hidden,true);link.listeners.click();assert.deepEqual(located,['c-fe']);
  emit(2,'question_answered');render(block,root,tasks);assert.equal(link.dataset.tone,'live');
  emit(3,'permission_pending');render(block,root,tasks);assert.equal(link.dataset.phase,'waiting_approval');
  member.run_id='r2';render(block,root,tasks);assert.equal(link.dataset.tone,'live');assert.equal(link.dataset.phase,'');assert.deepEqual(calls.stop,[]);
});

test('batch attention follows tasks, even with two concurrent tasks owned by the same Bot',()=>{
  const {block,calls}=ui(),root=block.create(),questions=[],approvals=[];
  block.o.locateQuestion=id=>questions.push(id);block.o.locateApproval=id=>approvals.push(id);
  const tasks=[child('c-fe','fe',{status:'running'}),child('c-be','fe',{status:'running',phase:'waiting_input'}),child('c-rv','rv')];
  const rows=render(block,root,tasks);assert.equal(rows.length,2);
  assert.equal(root._refs.progress.textContent,'1 waiting for you');
  const link=root._refs.attention.children[0];assert.match(link.textContent,/Frontend · Waiting for your choice/);
  link.listeners.click();assert.deepEqual(questions,['c-be']);assert.deepEqual(approvals,[]);
  tasks[1].phase='waiting_approval';render(block,root,tasks);
  assert.equal(root._refs.attention.children[0],link);link.listeners.click();assert.deepEqual(approvals,['c-be']);
  root._refs.links.get('c-rv').listeners.click();assert.deepEqual(calls.locate,['c-rv']);
  tasks[1].status='completed';render(block,root,tasks);link.listeners.click();assert.deepEqual(approvals,['c-be']);
  assert.equal(root._refs.progress.textContent,'1 / 3 done');
  tasks[0].status='completed';tasks[2].status='completed';render(block,root,tasks);
  assert.equal(root._refs.attention.hidden,true);assert.match(root._refs.label.textContent,/3 tasks · 2 members all done/);
  assert.deepEqual([calls.cont,calls.retry,calls.stop],[[],[],[]]);
});

test('recovery opens settings only from validated failure metadata and never replays the task',()=>{
  const runs={'c-fe':{failure:{source:'model',code:'authentication'}}},settings=[];
  const {block,calls}=ui({runs}),root=block.create();block.o.openSettings=(...args)=>settings.push(args);
  const task=child('c-fe','fe',{status:'failed',result_summary:'model_unavailable'});
  render(block,root,[task]);const button=root._messages.get(task.id).settings;
  assert.equal(button.hidden,false);button.listeners.click();
  runs['c-fe'].failure={source:'process',code:'model_unavailable'};render(block,root,[task]);button.listeners.click();
  for(const failure of [{code:'authentication',source:'invalid'},{source:'model',code:'rate_limit'},null]) {
    runs['c-fe'].failure=failure;render(block,root,[task]);assert(button.hidden);button.listeners.click();
  }
  runs['c-fe'].startup='model:not_configured';render(block,root,[{...task,control:{replacement_task_id:'next'}}]);assert(button.hidden);
  assert.deepEqual(settings,[['providers',''],['bots','fe']]);assert.deepEqual([calls.cont,calls.retry],[[],[]]);
});

test('failure decisions and approval context remain available without extra reply cards',()=>{
  const {block,calls}=ui(),root=block.create();block.o.capability=()=> 'Run a shell command';
  const tasks=[child('c-fe','fe',{status:'failed',result_summary:'Provider failed.'}),child('c-be','be',{status:'running',phase:'waiting_approval'}),child('c-rv','rv')];
  render(block,root,tasks);const failed=root._messages.get('c-fe'),approval=root._messages.get('c-be');
  assert.equal(failed.actions.hidden,false);failed.resume.listeners.click();failed.reassign.listeners.click();assert.deepEqual([calls.cont,calls.retry],[['c-fe'],['c-fe']]);
  assert.match(approval.status.textContent,/Awaiting approval · Run a shell command/);assert.equal(approval.stop.hidden,false);
  render(block,root,[{...tasks[0],control:{replacement_task_id:'new'}},tasks[1],tasks[2]]);assert.equal(failed.actions.hidden,true);
});

test('a waiting member offers 去授权 (locate only); an expired approval stays on the row with the continue entry',()=>{
  const located=[],{block,calls}=ui({projection:undefined}),root=block.create();
  block.o.capability=id=>id==='c-be'?'Run a shell command':'';block.o.locateApproval=id=>{located.push(id);return true;};block.o.capabilityLabel=cap=>({shell:'Run a shell command',file_write:'Write project files'})[cap];
  const expired=[{id:'r1',runID:'run1',capability:'shell',eventID:4},{id:'r2',runID:'run1',capability:'file_write',eventID:6}];
  block.o.runs=id=>id==='c-fe'?[{text:'',expired:new Map(expired.map(item=>[item.id,item]))}]:[];
  const tasks=[child('c-fe','fe',{status:'running'}),child('c-be','be',{status:'running',phase:'waiting_approval'}),child('c-rv','rv')];
  render(block,root,tasks);
  const waiting=root._messages.get('c-be'),member=root._messages.get('c-fe');
  assert.equal(waiting.authorize.hidden,false);assert.equal(waiting.authorize.textContent,'Review approval');waiting.authorize.listeners.click();assert.deepEqual(located,['c-be']);
  assert.equal(member.authorize.hidden,true,'no pending request, no button');assert.deepEqual(calls.cont,[],'locating never decides or continues');
  assert.equal(member.expired.hidden,false);assert.equal(member.expired.textContent,'Approval expired · this request did not run · Run a shell command, Write project files (2×)');
  assert.equal(member.actions.hidden,true,'a running member cannot be continued yet');
  render(block,root,[{...tasks[0],status:'completed'},tasks[1],tasks[2]]);
  assert.equal(member.expired.hidden,false,'settlement keeps the record');assert.equal(member.actions.hidden,false);assert.equal(member.resume.textContent,'Let it continue');
  member.resume.listeners.click();assert.deepEqual(calls.cont,['c-fe']);
  render(block,root,[{...tasks[0],status:'completed'},tasks[1],tasks[2]],{english:false});const zh=root._messages.get('c-fe');assert.equal(zh.resume.textContent,'让它继续');assert.match(zh.expired.textContent,/^授权已过期 · 本次请求未执行 · /);assert.equal(root._messages.get('c-be').authorize.textContent,'去授权');
  render(block,root,[{...tasks[0],status:'completed',control:{replacement_task_id:'next'}},tasks[1],tasks[2]]);assert.equal(root._messages.get('c-fe').actions.hidden,true);
  delete block.o.locateApproval;render(block,root,tasks);assert.equal(root._messages.get('c-be').authorize.hidden,true,'without a locator the row keeps only its status');
});

test('live deltas are throttled, but terminal speech is applied immediately without erasing earlier words',()=>{
  const runs={'c-fe':{text:'First words.',tools:new Map()}},replies={}, {block,timers}=ui({runs,replies}),root=block.create(),tasks=[child('c-fe','fe',{status:'running'})];
  render(block,root,tasks);const item=root._messages.get('c-fe');assert.equal(item.expand.hidden,true);
  runs['c-fe'].text+=' More actual words.';render(block,root,tasks);assert.equal(item.reply.textContent,'First words.');assert.equal(timers.length,1);
  // The shared conversation keeps each speech to its main-chat sentence, live too.
  timers.shift().fn();assert.equal(item.reply.textContent,'First words. …');assert.equal(item.expand.hidden,false);
  item.expand.listeners.click();assert.equal(item.reply.textContent,runs['c-fe'].text);item.expand.listeners.click();
  replies['c-fe']='Final complete reply. Details follow.';render(block,root,[{...tasks[0],status:'completed'}]);assert.deepEqual(find(item.reply,'transcript-speech-body').map(n=>n.textContent),['First words. …','Final complete reply.']);
});

test('older settled turns fold once and read only cached deliveries; the latest turn stays open',()=>{
  const {block,calls}=ui({handoff:task=>({changed_files:[task.id+'.go']})}),root=block.create();
  const tasks=[child('c-fe','fe',{status:'completed'}),child('c-be','be',{status:'completed'}),child('c-rv','rv',{status:'completed',result_summary:'APPROVE'})];
  render(block,root,tasks,{latest:false});assert.equal(root.dataset.collapsed,'true');assert.ok(calls.handoff.every(([,fetch])=>fetch===false));
  assert.match(find(root,'team-block-summary')[0].textContent,/3 tasks · 3 members all done · 3 files/);
  find(root,'team-block-summary')[0].listeners.click();render(block,root,tasks,{latest:false});assert.equal(root.dataset.collapsed,'false');
  find(root,'team-block-fold')[0].listeners.click();render(block,root,tasks,{latest:false});assert.equal(root.dataset.collapsed,'true');
  render(block,root,tasks);assert.equal(root.dataset.collapsed,'true','later updates cannot override an explicit fold');assert.equal(root._refs.fold.hidden,false);
  const latest=block.create();render(block,latest,tasks);assert.equal(latest.dataset.collapsed,'false');
});

test('legacy summary is explicitly labelled and never advertised as the full reply',()=>{
  const replies={}, {block}=ui({replies}),root=block.create(),tasks=[child('c-fe','fe',{status:'completed',result_summary:'x'.repeat(500)+'\n[bounded]'})];
  render(block,root,tasks);const item=root._messages.get('c-fe');assert.equal(item.source.hidden,false);assert.match(item.source.textContent,/not the full reply/);assert.equal(item.expand.textContent,'Expand summary');
  assert.doesNotMatch(item.reply.textContent,/\[bounded\]/);assert.ok(tasks[0].result_summary.endsWith('[bounded]'),'the persisted source is never rewritten');
  replies['c-fe']='Complete reply restored.';render(block,root,tasks);assert.equal(item.source.hidden,true);assert.equal(item.reply.textContent,replies['c-fe']);
});

test('a planned task whose snapshot has not arrived is not counted as done', () => {
  const rows = json(B.model(plan, byID([child('c-fe', 'fe', { status: 'completed' })]), nameOf, true));
  const view = B.summary(rows, true);
  assert.equal(view.settled, 1); assert.equal(view.allSettled, false); assert.equal(view.progress, '1 / 3 done');
});

test('the current command is redacted like the execution trace', () => {
  const row = { state: 'running', label: 'Working', count: 1, task: {} };
  const shell = { tools: new Map([['c', 'bash']]), lastActivity: { tool: 'bash', ended: false, args: { command: 'API_KEY=secret123 npm test' } } };
  const text = B.rowContent(row, { run: shell }, true).text;
  assert.doesNotMatch(text, /secret123/); assert.match(text, /API_KEY=\[redacted\]/);
});

test('settled rows prefer the full final reply and keep the whole sentence in the title', () => {
  const long = 'Implemented the orders endpoint with server-side pagination, validation of max_rows and a 422 response for oversize requests. Details follow.';
  const done = { state: 'done', label: 'Done', count: 1, task: { status: 'completed', result_summary: 'bounded copy.' } };
  const content = B.rowContent(done, { reply: long }, true);
  assert.equal(content.text.length, 80); assert.ok(content.text.endsWith('…'));
  assert.equal(content.full, long.split('. ')[0], 'title/aria carry the untruncated conclusion');
});

test('terminal-only replies sort by actual delivery and partial stream is not advertised as complete',()=>{
  const runs={'c-fe':{time:'2026-01-01T00:00:01Z',endedAt:'2026-01-01T00:00:05Z',savedReply:'Frontend delivery.'},'c-be':{text:'Earlier backend speech.',segments:[{time:'2026-01-01T00:00:03Z',eventID:3}]}};
  const {block}=ui({runs}),root=block.create();
  const tasks=[child('c-fe','fe',{status:'completed'}),child('c-be','be',{status:'running'})];
  render(block,root,tasks);assert.deepEqual(root._refs.messages.children.map(n=>n.dataset.taskId),['c-be','c-fe']);
  const backend=root._messages.get('c-be');assert.equal(backend.source.hidden,true);
  render(block,root,[tasks[0],{...tasks[1],status:'cancelled'}]);assert.equal(backend.source.hidden,false);assert.match(backend.source.textContent,/not a final reply/);assert.equal(backend.expand.textContent,'Read message');
});

test('legacy failure summaries are distinct from earlier speech and never labelled as full replies',()=>{
  const runs={'c-fe':{text:'Working on the page.',summary:'Execution failed: provider quota limit.',finalText:'Execution failed: provider quota limit.'}};
  const {block}=ui({runs}),root=block.create();render(block,root,[child('c-fe','fe',{status:'failed'})]);
  const item=root._messages.get('c-fe');assert.deepEqual(find(item.reply,'transcript-speech-body').map(n=>n.textContent),[runs['c-fe'].text,runs['c-fe'].summary]);assert.equal(item.source.hidden,false);assert.equal(item.actions.hidden,false);
});

test('structure graph has only real delegation/dependency edges, including unplanned tasks and plan-local keys',()=>{
  const rootTask={id:'root',assigned_employee_id:'leader',status:'pending',phase:'waiting_children',title:'Current request'};
  const later={tasks:[{key:'fe',task_id:'later-fe',assigned_employee_id:'fe'}, {key:'be',task_id:'later-be',assigned_employee_id:'be',depends_on:['fe']}]};
  const extra=child('extra','db',{dependency_task_ids:['c-rv']});
  const tasks=byID([rootTask,child('c-fe','fe',{status:'completed'}),child('c-be','be',{status:'running'}),child('c-rv','rv'),child('later-fe','fe'),child('later-be','be'),extra]);
  const nodes=B.taskNodes([plan,later],tasks,nameOf,true,[extra]),{G}=load();
  const graph=G.layout(nodes,rootTask,tasks,nameOf,true),links=json(graph.edges);
  assert.equal(graph.nodes.length,7,'Leader and every distinct task appear once');
  assert.deepEqual(links,[
    {from:'root',to:'c-fe',kind:'delegation'},{from:'root',to:'c-be',kind:'delegation'},
    {from:'c-fe',to:'c-rv',kind:'dependency'},{from:'c-be',to:'c-rv',kind:'dependency'},
    {from:'root',to:'later-fe',kind:'delegation'},{from:'later-fe',to:'later-be',kind:'dependency'},
    {from:'c-rv',to:'extra',kind:'dependency'}]);
  assert.equal(graph.nodes.find(node=>node.id==='root').label,'Waiting for team');
  assert.ok(graph.nodes.find(node=>node.id==='extra').x>graph.nodes.find(node=>node.id==='c-rv').x);
});

test('a repair batch shows prior review sources without duplicate speech, counts or stop actions',()=>{
  const {block,calls}=ui(),root=block.create(),rootTask={id:'root',assigned_employee_id:'leader',status:'pending',phase:'waiting_children'};
  const tasks=[rootTask,child('c-fe','fe',{status:'completed'}),child('c-rv','rv',{status:'completed',kind:'review',result_summary:'CHANGES_REQUESTED\nFix timeout.'}),child('fix','fe',{status:'running',dependency_task_ids:['c-fe','c-rv']})];
  const fixPlan={tasks:[{key:'fix',task_id:'fix',assigned_employee_id:'fe',title:'Fix review findings'}]};
  render(block,root,tasks,{plan:fixPlan});const graph=root._structure,source=graph.items.get('c-rv'),button=source.button;
  assert.deepEqual([...root._messages.keys()],['fix']);assert.equal(graph.items.size,3);assert.equal(graph.items.has('root'),false);assert.equal(graph.count.textContent,'1 task');
  assert.equal(source.kind.textContent,'PRIOR REVIEW');assert.equal(button.dataset.reference,'true');assert.match(button.getAttribute('aria-label'),/not counted/);
  const repair=[...graph.paths.values()].find(item=>item.edge.kind==='rework');assert.match(repair.title.textContent,/Review fixes/);assert.equal(repair.group.getAttribute('data-state'),'active');
  assert.match(graph.items.get('fix').button.getAttribute('aria-label'),/Review fixes from: Reviewer/);
  button.listeners.click();assert.deepEqual(calls.locate,['c-rv']);assert.deepEqual(calls.focus,[]);assert.deepEqual(calls.stop,[]);assert.equal(find(root,'team-chat-stop').filter(node=>!node.hidden).length,1);
  render(block,root,[...tasks.slice(0,3),{...tasks[3],status:'completed'}],{plan:fixPlan,english:false});
  assert.equal(graph.items.get('c-rv').button,button);assert.equal(source.kind.textContent,'前序审查');assert.equal(repair.group.getAttribute('data-state'),'idle');assert.equal(root._messages.size,1);
});

test('structure fold and node identity survive live updates and language changes; inspection never stops work',()=>{
  const {block,calls}=ui(),root=block.create(),tasks=[{id:'root',assigned_employee_id:'leader',status:'pending',phase:'waiting_children'},child('c-fe','fe',{status:'running'}),child('c-be','be'),child('c-rv','rv')];
  render(block,root,tasks);const graph=root._structure,button=graph.items.get('c-fe').button;
  assert.equal(graph.scroll.hidden,false,'the graph opens by default');assert.equal(graph.toggle.getAttribute('aria-expanded'),'true');
  button.listeners.click();assert.deepEqual(calls.focus,['c-fe']);assert.deepEqual(calls.stop,[]);
  graph.toggle.listeners.click();render(block,root,[tasks[0],{...tasks[1],status:'completed'},...tasks.slice(2)],{english:false});
  assert.equal(root._structure,graph);assert.equal(graph.scroll.hidden,true);assert.equal(graph.toggle.getAttribute('aria-expanded'),'false');
  assert.equal(graph.items.get('c-fe').button,button);assert.equal(button.dataset.state,'done');assert.match(graph.toggle.textContent,/任务结构图/);
  graph.toggle.listeners.click();assert.equal(graph.scroll.hidden,false);
  assert.equal(graph.items.get('c-rv').button.disabled,false);
  render(block,root,tasks.slice(0,2));assert.equal(graph.items.has('c-rv'),false,'planned but not loaded is not a real diagram node');
});

test('team conversation owns its structure diagram: no orphan structure module or HTML sink',()=>{
  const html=fs.readFileSync(path.join(__dirname,'../web/index.html'),'utf8');
  assert.ok(html.indexOf('src="pipeline.js"')<html.indexOf('src="team-block.js"'));
  assert.doesNotMatch(html,/team-structure\.js/);assert.equal(fs.existsSync(path.join(__dirname,'../web/team-structure.js')),false);
  assert.doesNotMatch(fs.readFileSync(path.join(__dirname,'../web/team-block.js'),'utf8'),/innerHTML|insertAdjacentHTML|fetch\(|ResizeObserver/);
});

test('routing sheet uses actual tasks only, reuses SVG edges, and preserves first-seen order',()=>{
  const {block}=ui(),root=block.create();
  const rootTask={id:'root',assigned_employee_id:'leader',status:'pending',phase:'waiting_children'};
  const tasks=[rootTask,child('c-fe','fe',{status:'running'}),child('c-be','be',{status:'pending'}),child('c-rv','rv')];
  render(block,root,tasks); const graph=root._structure,button=graph.items.get('c-fe').button,path=[...graph.paths.values()][0].path;
  const before=[button.style.left,button.style.top]; graph.scroll.scrollLeft=42; graph.scroll.scrollTop=13;
  const reversed={...plan,tasks:[plan.tasks[1],plan.tasks[0],plan.tasks[2],{key:'not-sent',title:'Imaginary task'}]};
  render(block,root,[rootTask,{...tasks[1],status:'completed'},...tasks.slice(2)],{plan:reversed});
  assert.equal(graph.items.get('c-fe').button,button);assert.equal([...graph.paths.values()][0].path,path);
  assert.deepEqual([button.style.left,button.style.top],before);assert.equal(graph.scroll.scrollLeft,42);assert.equal(graph.scroll.scrollTop,13);
  assert.equal(graph.items.size,4);assert.equal(graph.count.textContent,'3 tasks');assert.equal(graph.items.has('plan:0:not-sent'),false);
  button.listeners.focus();assert.equal(graph.el.dataset.highlight,'true');
  assert.equal([...graph.paths.values()].filter(item=>item.group.getAttribute('data-related')==='true').length,2);
  button.listeners.blur();assert.equal(graph.el.dataset.highlight,'false');
});

test('a hidden graph retains its overview, real stop button, and distinct task navigation',async()=>{
  const {block,calls}=ui(),root=block.create();render(block,root,[child('c-fe','fe',{status:'running'})]);
  const graph=root._structure;assert.equal(graph.scroll.hidden,false);assert.equal(graph.legend.hidden,false);graph.toggle.listeners.click();
  assert.equal(graph.scroll.hidden,true);assert.equal(graph.legend.hidden,true);assert.equal(graph.count.textContent,'1 task');
  assert.equal(graph.signal.textContent,'Frontend working','a folded graph still names who is working');
  const stop=root._messages.get('c-fe').stop;assert.equal(stop.hidden,false);await stop.listeners.click();
  assert.deepEqual(calls.stop,[['root','fe']]);assert.deepEqual(calls.focus,[]);
  graph.toggle.listeners.click();graph.items.get('c-fe').button.listeners.click();assert.deepEqual(calls.focus,['c-fe']);
  assert.equal(find(graph.el,'team-chat-stop').length,0,'no nested stop inside task navigation');
});

test('diagram renders untrusted labels as text and carries unabridged state/relation in its accessible name',()=>{
  const {block}=ui(),root=block.create();const task=child('c-fe','fe',{status:'running',phase:'waiting_approval',title:'<img onerror=alert(1)> '.repeat(25)});
  render(block,root,[task]);const item=root._structure.items.get(task.id);
  assert.equal(item.title.textContent,task.title);assert.ok(item.button.getAttribute('aria-label').includes(task.title));
  assert.match(item.button.getAttribute('aria-label'),/Awaiting approval/);assert.equal(item.mark.textContent,'!');
  const source=fs.readFileSync(path.join(__dirname,'../web/team-block.js'),'utf8');
  assert.doesNotMatch(source,/innerHTML|insertAdjacentHTML|fetch\(|ResizeObserver|requestAnimationFrame/);
});

test('unissued plan ideas do not create phantom participants or stop actions',()=>{
  const {block}=ui(),root=block.create(),unissued={tasks:[{key:'idea',title:'Not assigned'}]};
  render(block,root,[],{plan:unissued});
  assert.equal(root._structure.el.hidden,true);assert.equal(root._messages.size,0);assert.equal(find(root,'team-chat-stop').length,0);
});

test('keyboard reveal changes only the graph viewport and keeps a full focus target in view',()=>{
  const {block}=ui(),root=block.create();render(block,root,[child('c-fe','fe',{status:'running'})]);
  const graph=root._structure,button=graph.items.get('c-fe').button;
  Object.assign(graph.scroll,{clientWidth:300,clientHeight:200,scrollLeft:0,scrollTop:0});
  Object.assign(button,{offsetLeft:264,offsetTop:260,offsetWidth:196,offsetHeight:112});
  button.listeners.focus();assert.equal(graph.scroll.scrollLeft,170);assert.equal(graph.scroll.scrollTop,182);
  button.listeners.focus();assert.equal(graph.scroll.scrollLeft,170);assert.equal(graph.scroll.scrollTop,182);
});

test('route state changes in place; completion fades and hover never removes failure warnings',()=>{
  const {block}=ui(),root=block.create();
  let tasks=[{id:'root',assigned_employee_id:'leader',status:'running',phase:'waiting_children'},child('c-fe','fe',{status:'running'}),child('c-be','be',{status:'completed'}),child('c-rv','rv',{status:'pending',phase:'waiting_dependency'})];
  render(block,root,tasks);const graph=root._structure;
  const edge=(from,to)=>[...graph.paths.values()].find(item=>item.edge.from===from&&item.edge.to===to);
  const dispatched=edge('root','c-fe'),pending=edge('c-fe','c-rv'),quiet=edge('root','c-be');
  assert.equal(dispatched.group.getAttribute('data-state'),'active');assert.equal(pending.group.getAttribute('data-state'),'active');assert.equal(quiet.group.getAttribute('data-state'),'idle');
  assert.match(pending.title.textContent,/downstream has not started/);
  const path=dispatched.path,button=graph.items.get('c-fe').button;graph.scroll.scrollLeft=42;
  tasks=tasks.map(task=>task.id==='c-fe'?{...task,status:'completed'}:task);render(block,root,tasks);
  assert.equal(edge('root','c-fe').path,path);assert.equal(graph.items.get('c-fe').button,button);assert.equal(graph.scroll.scrollLeft,42);
  assert.equal(dispatched.group.getAttribute('data-state'),'idle');assert.equal(pending.group.getAttribute('data-state'),'idle');
  tasks=tasks.map(task=>task.id==='c-rv'?{...task,status:'running',phase:'waiting_approval'}:task);render(block,root,tasks);
  assert.equal(pending.group.getAttribute('data-state'),'attention');
  tasks=tasks.map(task=>task.id==='c-rv'?{...task,status:'failed',phase:'',result_summary:'execution failed'}:task);render(block,root,tasks);
  assert.equal(pending.group.getAttribute('data-state'),'failed');
  button.listeners.focus();assert.equal(pending.group.getAttribute('data-state'),'failed');
  assert.match(graph.items.get('c-rv').button.getAttribute('aria-label'),/Task failed/);
});

test('the working task and its live route carry the emphasis; spare width only widens lane gaps',()=>{
  const {block}=ui(),root=block.create();
  const tasks=[{id:'root',assigned_employee_id:'leader',status:'pending',phase:'waiting_children'},child('c-fe','fe',{status:'running'}),child('c-be','be',{status:'completed'}),child('c-rv','rv')];
  render(block,root,tasks);const graph=root._structure,to=id=>[...graph.paths.values()].find(item=>item.edge.to===id&&item.edge.from==='root');
  assert.equal(to('c-fe').group.getAttribute('data-state'),'active');assert.equal(to('c-be').group.getAttribute('data-state'),'idle');
  assert.equal(to('c-fe').flow.getAttribute('d'),to('c-fe').path.getAttribute('d'),'the flow layer rides the real route');
  assert.equal(graph.el.dataset.tone,'running');assert.equal(graph.signal.textContent,'Frontend working');
  assert.equal(graph.items.get('c-fe').button.dataset.state,'running');assert.equal(graph.items.get('root').button.dataset.out,'true');assert.equal(graph.items.get('c-rv').button.dataset.out,'false');
  assert.equal(graph.el.dataset.motion,undefined,'mounting never plays the reveal');
  graph.toggle.listeners.click();assert.equal(graph.el.dataset.motion,'');graph.toggle.listeners.click();assert.equal(graph.el.dataset.motion,'in');
  graph.svg.listeners.animationend();assert.equal(graph.el.dataset.motion,'');
  const button=graph.items.get('c-fe').button,left=button.style.left;graph.el.clientWidth=754;graph.reflow();
  assert.equal(graph.el.dataset.axis,'horizontal');assert.equal(graph.items.get('c-fe').button,button);assert.notEqual(button.style.left,left);
  assert.ok(parseFloat(graph.canvas.style.width)<=754);assert.equal(graph.items.get('root').button.style.width,'100px');
  // Narrow: lanes stack as rows, siblings sit side by side, and routes run top to bottom.
  graph.el.clientWidth=573;graph.reflow();assert.equal(graph.el.dataset.axis,'vertical');assert.equal(graph.items.get('c-fe').button,button);
  const box=id=>{const s=graph.items.get(id).button.style;return {x:parseFloat(s.left),y:parseFloat(s.top),w:parseFloat(s.width),h:parseFloat(s.height)};};
  const hub=box('root'),fe=box('c-fe'),be=box('c-be');assert.equal(fe.y,be.y,'siblings share a row');assert.ok(fe.y>hub.y+hub.h,'children sit below the coordinator');
  const d=to('c-fe').path.getAttribute('d');assert.ok(d.startsWith(`M${hub.x+hub.w/2},${hub.y+hub.h} C`),d);assert.ok(d.endsWith(`${fe.x+fe.w/2},${fe.y-6}`),d);
  assert.ok(parseFloat(graph.canvas.style.width)<=573);
  render(block,root,tasks.map(task=>task.id==='c-fe'?{...task,status:'completed'}:task));
  assert.equal(to('c-fe').group.getAttribute('data-state'),'idle');assert.equal(graph.el.dataset.tone,'quiet');assert.equal(graph.signal.textContent,'Task connections');
});

test('mounted batches never auto-fold on completion or a later dispatch; narrow reflow preserves task and edge DOM',()=>{
  const {block}=ui(),root=block.create(),task=child('c-fe','fe',{status:'running'});
  const input={plan:{tasks:[plan.tasks[0]]},batchID:'p1',batchNumber:1};
  render(block,root,[task],{...input,latest:true});const message=root._messages.get(task.id),graph=root._structure;
  render(block,root,[{...task,status:'completed'}],{...input,latest:false});
  assert.equal(root.dataset.collapsed,'false');assert.equal(root._messages.get(task.id),message);assert.equal(root._batchInfo.settled,true);
  const button=graph.items.get(task.id).button;graph.el.clientWidth=360;graph.reflow();
  assert.equal(graph.el.dataset.axis,'vertical');assert.equal(graph.items.get(task.id).button,button);assert.equal(graph.open,true);
  assert.equal(button.style.width,'320px','a lone stacked card takes the column up to its cap');
  const width=graph.canvas.style.width;graph.el.clientWidth=900;graph.reflow();assert.equal(graph.el.dataset.axis,'horizontal');assert.equal(graph.items.get(task.id).button,button);assert.notEqual(graph.canvas.style.width,width);
});

test('a failed member keeps the provider notice visible above an existing reply',()=>{
  const runs={'c-fe':{text:'Earlier text',failure:{source:'model',code:'unavailable',status:503,detail:'upstream_auth_unavailable'},lastRetry:{attempt:10,max:10,delay:21000}}};
  const {block}=ui({runs}),root=block.create();render(block,root,[child('c-fe','fe',{status:'failed'})]);
  const item=root._messages.get('c-fe');assert.equal(item.diagnostic.hidden,false);assert.match(item.diagnostic.textContent,/HTTP 503 · No upstream account/);assert.match(item.diagnostic.textContent,/10\/10 · Backoff 21s/);assert.equal(item.reply.textContent,'Earlier text');
});

test('legacy member speech uses only interrupted boundaries, survives replay/resumed runs and never promotes a stream to a conclusion',()=>{
  const {Messages,Activity}=load(),events=[];
  const add=(type,payload,run_id='r1')=>events.push({id:events.length+1,task_id:'c-fe',run_id,type,payload:typeof payload==='string'?payload:JSON.stringify(payload)});
  add('text_delta','开工🙂');add('thinking_delta','private');add('text_delta','。');add('team_plan',{tasks:[]},'');add('text_delta','完成排查。');
  add('tool_execution_start',{toolCallId:'t'});add('tool_execution_end',{toolCallId:'t'});add('text_delta','开始验证。');
  add('text_delta','最后一次运行中断。','r2');add('task_interrupted',{summary:'[WIP] unverified'},'r2');
  for(const twice of [false,true]) {
    const projection=new Messages(),activity=new Activity();for(const event of events){projection.ingest(event);activity.ingest(event);if(twice){projection.ingest(event);activity.ingest(event);}}
    const {block}=ui({projection}),root=block.create();render(block,root,[child('c-fe','fe',{status:'interrupted'})]);
    const item=root._messages.get('c-fe'),bodies=find(item.reply,'transcript-speech-body').map(n=>n.textContent);
    assert.deepEqual(bodies,['开工🙂。','完成排查。','开始验证。','最后一次运行中断。']);assert.match(item.source.textContent,/not a final reply/);assert.equal(item.expand.hidden,true);
    const trace=[...activity.tasks.get('c-fe').runs.values()].flatMap(r=>Array.from(r.entries).filter(e=>e.kind==='text').map(e=>e.text));assert.deepEqual(trace,bodies);
    const run=projection.state('c-fe').runs.get('r1');assert.equal(run.text,bodies.slice(0,3).join(''));assert.deepEqual(Array.from(run.segments,s=>s.start),[0,bodies[0].length,bodies[0].length+bodies[1].length]);
  }
});

test('a streamed final is not duplicated; a later headline changes only the collapsed result, not its full reply or milestones',()=>{
  const {Messages}=load(),projection=new Messages(),full='修复边界。验证细节见 [报告](./result.md)。';let handoff=null,id=0;
  const add=(type,payload)=>projection.ingest({task_id:'c-rv',run_id:'r',id:++id,type,payload:typeof payload==='string'?payload:JSON.stringify(payload)});
  const final='CHANGES_REQUESTED\n'+full;
  add('assistant_message_start',{index:1});add('text_delta','正在审查。');add('assistant_message_end',{index:1});add('assistant_message_start',{index:2});add('text_delta',final);add('assistant_message_end',{index:2});add('task_completed',{reply:final,summary:final});
  const {block}=ui({projection,handoff:()=>handoff}),root=block.create(),task=child('c-rv','rv',{kind:'review',status:'completed',result_summary:final});render(block,root,[task]);
  const item=root._messages.get('c-rv'),texts=()=>find(item.reply,'transcript-speech-body').map(n=>n.textContent),first=item.reply.children[0];
  assert.equal(item.status.textContent,'Changes requested');assert.deepEqual(texts(),['正在审查。','修复边界。']);
  handoff={headline:'空列表仍未处理。',summary:'do not use this as a conclusion'};render(block,root,[task]);assert.deepEqual(texts(),['正在审查。',handoff.headline]);
  item.expand.listeners.click();assert.deepEqual(texts(),['正在审查。',final]);assert.equal(first,item.reply.children[0]);
  item.expand.listeners.click();assert.deepEqual(texts(),['正在审查。',handoff.headline]);assert.equal(projection.state(task.id).runs.get('r').savedReply,final);
});

test('cumulative final reuses real sections rather than summarizing the opening; unstreamed final follows the last milestone',()=>{
  const {Messages}=load(),projection=new Messages();let id=0;
  const add=(type,payload)=>projection.ingest({task_id:'c-fe',run_id:'r',id:++id,type,payload:typeof payload==='string'?payload:JSON.stringify(payload)});
  add('text_delta','Starting🙂.');add('tool_execution_start',{toolCallId:'t'});add('text_delta','Fixed the issue. More detail.');
  const run=projection.state('c-fe').runs.get('r'),raw=run.text,segments=JSON.stringify(run.segments);
  const {block}=ui({projection}),root=block.create(),tasks=[child('c-fe','fe',{status:'completed',handoff:{headline:'Starting🙂.'}})];
  add('task_completed',{reply:raw});render(block,root,tasks);const item=root._messages.get('c-fe'),texts=()=>find(item.reply,'transcript-speech-body').map(n=>n.textContent);
  assert.deepEqual(texts(),['Starting🙂.','Fixed the issue.']);item.expand.listeners.click();assert.equal(texts().join(''),raw);
  assert.deepEqual(Array.from(Messages.memberSpeech(run,'Independent final.'),b=>b.text),['Starting🙂.','Fixed the issue. More detail.','Independent final.']);assert.equal(run.text,raw);assert.equal(JSON.stringify(run.segments),segments);
});

test('read-only shards render a clear badge in the delegation diagram without affecting normal tasks',()=>{
  const roPlan={summary:'Parallel audit',tasks:[
    {key:'acp',task_id:'t-acp',assigned_employee_id:'be',title:'Audit ACP',read_only:true},
    {key:'eng',task_id:'t-eng',assigned_employee_id:'be',title:'Audit engine',read_only:true},
    {key:'scan',task_id:'t-scan',assigned_employee_id:'be',title:'Run static scan'},
  ]};
  const tasks=[child('t-acp','be',{status:'running',title:'Audit ACP',read_only:true}),child('t-eng','be',{status:'running',title:'Audit engine',read_only:true}),child('t-scan','be',{status:'running',title:'Run static scan'})];
  const {block}=ui(),root=block.create();
  block.update(root,{plan:roPlan,tasksByID:byID(tasks),rootID:'root',latest:true,english:true});
  const acpNode=root._structure.items.get('t-acp'),scanNode=root._structure.items.get('t-scan');
  assert.equal(acpNode.kind.hidden,false);assert.equal(acpNode.kind.textContent,'READ-ONLY');assert.match(acpNode.button.title,/Read-only task/);
  assert.equal(scanNode.kind.hidden,true);
  block.update(root,{plan:roPlan,tasksByID:byID(tasks),rootID:'root',latest:true,english:false});
  assert.equal(acpNode.kind.textContent,'只读');assert.match(acpNode.button.title,/只读任务/);
});

test('the shared conversation shows only the main-chat sentence of a report, live and failed; the full report is one click away',()=>{
  const report='以下是调研结论。\n\n'+'Fish Audio 免费档细节与验证步骤。\n'.repeat(400)+'FINAL_RECOMMENDATION';
  const runs={'c-fe':{text:'开始调研。'+report,segments:[{id:'s1',time:'2026-01-01T00:00:02Z',eventID:2,start:0,end:5},{id:'s2',time:'2026-01-01T00:00:09Z',eventID:9,start:5,end:5+report.length}],tools:new Map(),lastStream:'text'}};
  const {block}=ui({runs}),root=block.create();
  const bodies=item=>find(item.reply,'transcript-speech-body').map(n=>n.textContent);
  for (const status of ['running','failed']) {
    render(block,root,[child('c-fe','fe',{status})]);
    const item=root._messages.get('c-fe'),shown=bodies(item).join('\n');
    assert.doesNotMatch(shown,/FINAL_RECOMMENDATION/,`${status}: the whole report is not dumped into the main chat`);
    assert.match(shown,/开始调研。/);assert.match(shown,/以下是调研结论。 …/);assert.ok(shown.length<80,`${status}: main chat stays short (${shown.length})`);assert.equal(item.expand.hidden,false);assert.equal(item.expand.textContent,'Read message');
    item.expand.listeners.click();assert.match(bodies(item).join('\n'),/FINAL_RECOMMENDATION/);
    item.expand.listeners.click();assert.doesNotMatch(bodies(item).join('\n'),/FINAL_RECOMMENDATION/);
  }
});

test('complex horizontal DAG skip edges use clear inner gaps or bottom bypass instead of the top header boundary',()=>{
  const pathYs = d => {
    const ys = [];
    const tokens = String(d).match(/[MLHVQCZ]|-?\d+(?:\.\d+)?/g) || [];
    let cmd = '', i = 0;
    while (i < tokens.length) {
      if (/^[A-Z]$/.test(tokens[i])) { cmd = tokens[i++]; continue; }
      if (cmd === 'H') { i++; }
      else if (cmd === 'V') { ys.push(Number(tokens[i++])); }
      else if (cmd === 'M' || cmd === 'L') { i++; ys.push(Number(tokens[i++])); }
      else if (cmd === 'Q') { i++; ys.push(Number(tokens[i++])); i++; ys.push(Number(tokens[i++])); }
      else if (cmd === 'C') { i++; ys.push(Number(tokens[i++])); i++; ys.push(Number(tokens[i++])); i++; ys.push(Number(tokens[i++])); }
      else i++;
    }
    return ys;
  };
  const rootTask = {id:'root',assigned_employee_id:'leader',status:'pending',phase:'waiting_children'};

  // 1) PS5 Batch 2 topology: cpp -> [qml, build] -> review, plus skip edge cpp -> review.
  //    The skip edge must pass straight through the open middle gap between qml and build,
  //    never shooting up into the top lane headers, and the 3 incoming arrows must spread out.
  {
    const {block} = ui(), root = block.create();
    const batch2 = {tasks:[
      {key:'cpp',task_id:'cpp',assigned_employee_id:'be',title:'C++ wiring'},
      {key:'qml',task_id:'qml',assigned_employee_id:'fe',title:'QML wiring',depends_on:['cpp']},
      {key:'build',task_id:'build',assigned_employee_id:'be',title:'Build & CI',depends_on:['cpp']},
      {key:'review',task_id:'rv',assigned_employee_id:'rv',title:'Review',kind:'review',depends_on:['cpp','qml','build']},
    ]};
    const tasks = [rootTask, child('cpp','be',{status:'completed'}), child('qml','fe',{status:'running',dependency_task_ids:['cpp']}), child('build','be',{status:'running',dependency_task_ids:['cpp']}), child('rv','rv',{kind:'review',dependency_task_ids:['cpp','qml','build']})];
    block.update(root,{plan:batch2,tasksByID:byID(tasks),rootID:'root',latest:true,english:true});
    const graph = root._structure;
    const skip = [...graph.paths.values()].find(p => p.edge.from === 'cpp' && p.edge.to === 'rv');
    const qmlBox = graph.items.get('qml').button.style, buildBox = graph.items.get('build').button.style;
    const qmlBottom = parseFloat(qmlBox.top) + parseFloat(qmlBox.height), buildTop = parseFloat(buildBox.top);
    const ys = pathYs(skip.path.getAttribute('d'));
    assert.ok(ys.every(y => y > qmlBottom && y < buildTop), `expected skip edge between qml (${qmlBottom}) and build (${buildTop}), got d=${skip.path.getAttribute('d')}`);
    assert.match(skip.path.getAttribute('d'), /^M[\d.]+,[\d.]+ H[\d.]+$/, 'unobstructed centered skip edge should stay straight');
    // Three incoming arrows to rv should land at distinct Y coordinates (no overlapping arrowheads).
    const tips = [...graph.paths.values()].filter(p => p.edge.to === 'rv').map(p => p.arrow.getAttribute('d'));
    assert.equal(new Set(tips).size, 3, 'incoming arrowheads should spread across distinct ports');
  }

  // 2) Single-row chain with skip edge (research -> design -> arch, plus research -> arch):
  //    Must route cleanly below the cards in the bottom channel and expand canvas height,
  //    never colliding with top lane headings (y <= 46).
  {
    const {block} = ui(), root = block.create();
    const chain = {tasks:[
      {key:'r',task_id:'r',assigned_employee_id:'be',title:'Research'},
      {key:'d',task_id:'d',assigned_employee_id:'fe',title:'Design',depends_on:['r']},
      {key:'a',task_id:'a',assigned_employee_id:'db',title:'Architecture',depends_on:['r','d']},
    ]};
    const tasks = [rootTask, child('r','be',{status:'completed'}), child('d','fe',{status:'completed',dependency_task_ids:['r']}), child('a','db',{status:'running',dependency_task_ids:['r','d']})];
    block.update(root,{plan:chain,tasksByID:byID(tasks),rootID:'root',latest:true,english:true});
    const graph = root._structure;
    const skip = [...graph.paths.values()].find(p => p.edge.from === 'r' && p.edge.to === 'a');
    const dBox = graph.items.get('d').button.style, dBottom = parseFloat(dBox.top) + parseFloat(dBox.height);
    const ys = pathYs(skip.path.getAttribute('d'));
    assert.ok(Math.min(...ys) >= 50, `skip edge must never touch top header area: d=${skip.path.getAttribute('d')}`);
    assert.ok(Math.max(...ys) > dBottom, `1-row skip edge should route below blocking card (${dBottom}): d=${skip.path.getAttribute('d')}`);
    assert.ok(parseFloat(graph.canvas.style.height) >= Math.max(...ys) + 16, 'canvas height must expand to keep bottom channel padded');
  }

  // 3) Three-row middle column (a -> [m0, m1, m2] -> z, plus a -> z):
  //    a -> z is blocked straight-through by m1, so it must route through an inner row gap
  //    (between m0/m1 or m1/m2) rather than jumping to the top boundary.
  {
    const {block} = ui(), root = block.create();
    const three = {tasks:[
      {key:'a',task_id:'a',assigned_employee_id:'be',title:'Start'},
      {key:'m0',task_id:'m0',assigned_employee_id:'fe',title:'Mid 0',depends_on:['a']},
      {key:'m1',task_id:'m1',assigned_employee_id:'be',title:'Mid 1',depends_on:['a']},
      {key:'m2',task_id:'m2',assigned_employee_id:'db',title:'Mid 2',depends_on:['a']},
      {key:'z',task_id:'z',assigned_employee_id:'rv',title:'Finish',kind:'review',depends_on:['a','m0','m1','m2']},
    ]};
    const tasks = [rootTask, child('a','be',{status:'completed'}), child('m0','fe',{dependency_task_ids:['a']}), child('m1','be',{dependency_task_ids:['a']}), child('m2','db',{dependency_task_ids:['a']}), child('z','rv',{kind:'review',dependency_task_ids:['a','m0','m1','m2']})];
    block.update(root,{plan:three,tasksByID:byID(tasks),rootID:'root',latest:true,english:true});
    const graph = root._structure;
    const skip = [...graph.paths.values()].find(p => p.edge.from === 'a' && p.edge.to === 'z');
    const m0Bottom = parseFloat(graph.items.get('m0').button.style.top) + parseFloat(graph.items.get('m0').button.style.height);
    const m2Top = parseFloat(graph.items.get('m2').button.style.top);
    const ys = pathYs(skip.path.getAttribute('d'));
    assert.ok(ys.every(y => y > m0Bottom && y < m2Top), `3-row skip edge should stay inside an inner row gap (${m0Bottom}..${m2Top}), got d=${skip.path.getAttribute('d')}`);
  }
});

test('pipeline nodes display real deduplicated step counts, live activity and todo progress in place',t=>{
  t.mock.timers.enable({apis:['Date'],now:Date.parse('2026-01-01T00:00:06Z')});
  const {Messages} = load(), projection = new Messages();
  const todos = { 'c-be': [{content:'Wire service',status:'completed'},{content:'Edit dx12fg.cpp',status:'in_progress'},{content:'Syntax check',status:'pending'}] };
  const {block} = ui({ projection, todos: id => todos[id] });
  // Pass todos hook through block.o (as app.js wires it).
  block.o.todos = id => todos[id];
  const root = block.create();
  const rootTask = {id:'root',assigned_employee_id:'leader',status:'pending',phase:'waiting_children'};
  const tasks = [rootTask, child('c-fe','fe',{status:'pending'}), child('c-be','be',{status:'running'}), child('c-rv','rv',{kind:'review'})];
  const emit = (id, taskID, type, payload) => {
    const ev = {id, task_id: taskID, run_id: 'r1', type, payload: JSON.stringify(payload), created_at: '2026-01-01T00:00:05Z'};
    projection.ingest(ev);
    projection.ingest(ev); // duplicate replay must not double-count steps
  };

  emit(1, 'c-be', 'run_starting', {});
  emit(2, 'c-be', 'tool_execution_start', {toolCallId:'tc1', toolName:'read', args:{path:'gui/src/dx12fg.cpp'}});
  emit(3, 'c-be', 'tool_execution_end', {toolCallId:'tc1', toolName:'read'});
  emit(4, 'c-be', 'tool_execution_start', {toolCallId:'tc2', toolName:'edit', args:{path:'gui/src/dx12fg.cpp'}});

  render(block, root, tasks, {english: true});
  const graph = root._structure;
  const be = graph.items.get('c-be'), fe = graph.items.get('c-fe'), hub = graph.items.get('root');
  // Progress is the published checklist; tool steps stay in the description as activity.
  assert.equal(be.strip.hidden, false);
  assert.equal(be.steps.textContent, '1/3');
  // Untitled cells: units say what each number is.
  assert.equal(be.strip.textContent.includes('Progress') || be.strip.textContent.includes('Speed'), false);
  assert.equal(be.stepsUnit.textContent, 'steps'); assert.equal(be.stepsUnit.hidden, false);
  assert.equal(be.speedCell.hidden, true, 'unknown speed is hidden, never "—"'); assert.equal(be.tokenCell.hidden, true);
  assert.doesNotMatch(be.strip.textContent, /—/);
  assert.equal(be.status.textContent, 'Working', 'the card states the task state, never the file or command in hand');
  assert.doesNotMatch(be.button.title, /dx12fg|Current:/);
  assert.match(be.button.title, /Checklist 1\/3 · 2 steps run/);
  assert.equal(fe.strip.hidden, true, 'a queued node with nothing known shows no strip, not a row of dashes');
  assert.equal(fe.button.dataset.telemetry, 'false');
  assert.equal(hub.strip.hidden, true, 'coordinator hub never shows a telemetry strip');
  assert.equal(hub.clock.hidden, true);

  // Step 3 arrives while still running: updates in place without touching DOM identity or SVG paths.
  const prevButton = be.button, prevStatus = be.status, prevPath = [...graph.paths.values()][0].path;
  emit(5, 'c-be', 'tool_execution_end', {toolCallId:'tc2', toolName:'edit'});
  emit(6, 'c-be', 'tool_execution_start', {toolCallId:'tc3', toolName:'bash', args:{command:'go test ./...'}});
  render(block, root, tasks, {english: false});
  assert.equal(graph.items.get('c-be').button, prevButton);
  assert.equal(graph.items.get('c-be').status, prevStatus);
  assert.equal([...graph.paths.values()][0].path, prevPath);
  assert.equal(be.steps.textContent, '1/3');
  assert.match(be.button.title, /已执行 3 步/);
  assert.equal(be.status.textContent, '执行中');
  assert.equal(be.stepsUnit.textContent, '步');
  t.mock.timers.tick(15000);render(block,root,tasks,{english:false});
  assert.equal(be.status.textContent,'命令 · 0:16');
  assert.doesNotMatch(be.button.title,/go test|dx12fg/);
  assert.equal(be.button.dataset.quiet,'false');

  // Once settled, total step count remains visible while status returns to Done / 已完成.
  emit(7, 'c-be', 'tool_execution_end', {toolCallId:'tc3', toolName:'bash'});
  emit(8, 'c-be', 'task_completed', {reply:'Done.'});
  delete todos['c-be'];
  render(block, root, tasks.map(t => t.id === 'c-be' ? {...t, status:'completed'} : t), {english: false});
  assert.equal(be.steps.textContent, '完成', 'without a checklist, progress is only known once the task is done');
  assert.match(be.button.title, /已执行 3 步/, 'tool steps remain activity detail, not progress');
  assert.equal(be.status.textContent, '已完成');
});

test('pipeline command deck renders stage columns, header progress rail, in-card micro-meters, and GPU-safe CSS', () => {
  const {Messages} = load(), projection = new Messages();
  const todos = { 'c-be': [{content:'A',status:'completed'},{content:'B',status:'in_progress'}] };
  const {block} = ui({ projection });
  block.o.todos = id => todos[id];
  const root = block.create();
  const rootTask = {id:'root',assigned_employee_id:'leader',status:'pending',phase:'waiting_children'};
  const tasks = [
    rootTask,
    child('c-fe','fe',{status:'completed'}),
    child('c-be','be',{status:'running'}),
    child('c-rv','rv',{kind:'review',status:'pending',phase:'waiting_dependency'}),
  ];
  projection.ingest({id:1,task_id:'c-be',run_id:'r1',type:'tool_execution_start',payload:JSON.stringify({toolCallId:'tc1',toolName:'read',args:{path:'a.go'}})});
  render(block, root, tasks, {english: true});
  const graph = root._structure;

  // Stage column backdrops exist in horizontal mode and track real lane states.
  assert.equal(graph.cols.length, 3);
  assert.equal(graph.cols[0].dataset.laneState, 'coordinator');
  assert.equal(graph.cols[1].dataset.laneState, 'running');
  assert.equal(graph.cols[2].dataset.laneState, 'idle');
  assert.equal(graph.lanes[1].dataset.laneState, 'running');

  // Header progress rail reflects 1/3 done + 1/3 running (pure scaleX transform).
  assert.equal(graph.progressTrack.dataset.tone, 'running');
  assert.equal(graph.progressDone.style.transform, `scaleX(${1 / 3})`);
  assert.equal(graph.progressLive.style.transform, `scaleX(${1 / 3})`);

  // In-card micro-meters: ratio for todos, done for completed, hidden for queued & coordinator.
  assert.equal(graph.items.get('c-be').meter.hidden, false);
  assert.equal(graph.items.get('c-be').meter.dataset.mode, 'ratio');
  assert.equal(graph.items.get('c-be').meterBar.style.transform, 'scaleX(0.5)');
  assert.equal(graph.items.get('c-fe').meter.hidden, false);
  assert.equal(graph.items.get('c-fe').meter.dataset.mode, 'done');
  assert.equal(graph.items.get('c-rv').meter.hidden, true);
  assert.equal(graph.items.get('root').meter.hidden, true);

  // Header HUD: settled/total is known; time, speed and tokens stay hidden without Run data.
  assert.equal(graph.stat.progress.chip.hidden, false);
  assert.equal(graph.stat.progress.value.textContent, '1/3 steps');
  assert.equal(graph.stat.speed.chip.hidden, true);
  assert.equal(graph.stat.tokens.chip.hidden, true);

  // Narrow vertical mode cleans up horizontal column backdrops cleanly.
  graph.el.clientWidth = 420;
  graph.reflow();
  assert.equal(graph.el.dataset.axis, 'vertical');
  assert.equal(graph.cols.length, 0);

  // GPU budget guard on team-block.css: never introduce CSS filter or backdrop-filter in the diagram.
  const css = fs.readFileSync(path.join(__dirname, '../web/team-block.css'), 'utf8');
  assert.doesNotMatch(css, /\bbackdrop-filter\s*:/, 'diagram must not use backdrop-filter (GPU readback)');
  assert.doesNotMatch(css, /(?:^|[;{\s])filter\s*:/, 'diagram must not use CSS filter (per-frame rasterization)');
  // Telemetry strip must wrap to two rows when steps + speed + tokens are all shown, never clipping token usage.
  assert.match(css, /\.team-structure-strip\s*\{[^}]*flex-wrap:\s*wrap/, 'strip allows two-row telemetry');
  assert.match(css, /\.team-structure-cell\s*\{[^}]*flex:\s*0 0 auto/, 'telemetry cells never shrink or clip tokens');
  assert.match(css, /\.team-structure-strip:not\(:has\(\.team-structure-cell\[hidden\]\)\)\s+\.team-structure-cell\[data-cell="progress"\]\s*\{[^}]*flex:\s*1 0 100%/, 'progress occupies row 1 when all three cells are shown');
  assert.match(css, /\.team-structure-strip:not\(:has\(\.team-structure-cell\[hidden\]\)\)\s+\.team-structure-cell\[data-cell="speed"\]\s*\{[^}]*border-left:\s*0/, 'row 2 speed cell has no orphan left divider');
});

test('pipeline cards show observed run time, output speed and run-scoped tokens; unknown is never 0', () => {
  const {Messages} = load(), projection = new Messages();
  const {block} = ui({ projection });
  const root = block.create();
  const rootTask = {id:'root',assigned_employee_id:'leader',status:'pending',phase:'waiting_children'};
  const tasks = [rootTask, child('c-fe','fe',{status:'completed'}), child('c-be','be',{status:'completed'}), child('c-rv','rv',{kind:'review',status:'pending'})];
  let id = 0;
  const emit = (taskID, run, type, payload, at) => projection.ingest({id:++id, task_id:taskID, run_id:run, type, payload:JSON.stringify(payload), created_at:at});
  emit('c-fe','f1','run_starting',{},'2026-01-01T00:00:00Z');
  emit('c-fe','f1','model_observation',{call:1,run_speed:{output_tokens:400,duration_ms:10000,measured_calls:1}},'2026-01-01T00:00:20Z');
  emit('c-fe','f1','model_observation',{call:2,run_speed:{output_tokens:900,duration_ms:20000,measured_calls:2}},'2026-01-01T00:00:40Z');
  emit('c-fe','f1','context_usage',{usage_scope:'run',usage_final:true,tokens:{input:2000,output:900,cacheRead:15000,cacheWrite:300}},'2026-01-01T00:02:05Z');
  emit('c-fe','f1','task_completed',{reply:'Done.'},'2026-01-01T00:02:05Z');
  // An unknown-scope snapshot must not become zero tokens.
  emit('c-be','b1','run_starting',{},'2026-01-01T00:01:00Z');
  emit('c-be','b1','context_usage',{usage_scope:'unknown',tokens:{input:1,output:1,cacheRead:1,cacheWrite:1}},'2026-01-01T00:01:30Z');
  emit('c-be','b1','task_completed',{reply:'Done.'},'2026-01-01T00:03:00Z');
  render(block, root, tasks, {english: true});
  const graph = root._structure, fe = graph.items.get('c-fe'), be = graph.items.get('c-be'), rv = graph.items.get('c-rv');
  assert.equal(fe.clock.hidden, false); assert.equal(fe.clock.textContent, '2:05'); assert.equal(fe.clock.dataset.live, 'false');
  assert.equal(fe.speed.textContent, '45'); assert.equal(fe.speedCell.dataset.known, 'true');
  assert.equal(fe.tokens.textContent, '18K', 'cards round tokens from 10K on; the header and tooltip keep 18.2K');
  assert.match(fe.button.title, /Run time 2m 5s · .*Output 45 tok\/s · Tokens 18\.2K \(in 2K · out 900 · cache 15\.3K\)/);
  assert.equal(be.tokenCell.hidden, true); assert.equal(be.tokenCell.dataset.known, 'false'); assert.equal(be.speedCell.hidden, true);
  assert.equal(fe.tokenCell.hidden, false); assert.match(fe.strip.textContent, /45tok\/s/); assert.match(fe.strip.textContent, /18Ktok/);
  assert.equal(rv.clock.hidden, true, 'no Run yet: no clock');
  // Batch wall time spans 00:00 to 03:00 (overlap counted once), not 2:05 + 2:00.
  assert.equal(graph.stat.time.value.textContent, '3:00');
  assert.equal(graph.stat.speed.value.textContent, '45 tok/s');
  assert.equal(graph.stat.tokens.value.textContent, '18.2K tokens');
  assert.match(graph.stat.tokens.chip.title, /live or incomplete/, 'a member without known usage marks the total incomplete');

  // The reviewer's wait for earlier steps is not its run time: the clock starts when its own Run starts.
  emit('c-rv','r1','task_phase',{phase:'waiting_dependency'},'2026-01-01T00:00:01Z');
  render(block, root, tasks.map(t => t.id === 'c-rv' ? {...t, status:'running', phase:'waiting_dependency'} : t), {english: true});
  assert.equal(rv.clock.hidden, true, 'waiting for dependencies shows no run clock');
  assert.equal(graph.stat.time.value.textContent, '3:00', 'a waiting step does not stretch the batch time');
  emit('c-rv','r1','task_phase',{phase:'running'},'2026-01-01T00:03:10Z');
  emit('c-rv','r1','run_starting',{},'2026-01-01T00:03:10Z');
  emit('c-rv','r1','task_completed',{reply:'APPROVE'},'2026-01-01T00:04:10Z');
  render(block, root, tasks.map(t => t.id === 'c-rv' ? {...t, status:'completed'} : t), {english: true});
  assert.equal(rv.clock.hidden, false); assert.equal(rv.clock.textContent, '1:00', 'only the reviewer’s own run counts');
});

test('pipeline metrics tick only for a live Run and flag a silent Run as a stall', () => {
  const P = load().B && (() => { const c = { window: {}, document: { createElement: () => ({}) } }; vm.createContext(c); vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/dom.js'), 'utf8'), c); vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/pipeline.js'), 'utf8'), c); return c.window.BotsTeamPipeline; })();
  const t0 = Date.parse('2026-01-01T00:00:00Z');
  const live = P.metrics([{time:'2026-01-01T00:00:00Z', lastAt:'2026-01-01T00:00:10Z', toolCalls:new Set(['a'])}], {status:'running'}, t0 + 95000);
  assert.equal(live.live, true); assert.equal(live.elapsed, 95000); assert.equal(P.clock(live.elapsed), '1:35'); assert.equal(live.tokens, null); assert.equal(live.speed, null);
  const stale = P.metrics([{time:'2026-01-01T00:00:00Z', lastAt:'2026-01-01T00:00:10Z'}, {time:'2026-01-01T00:01:00Z', terminal:true, endedAt:'2026-01-01T00:01:30Z'}], {status:'completed'}, t0 + 999999);
  assert.equal(stale.live, false); assert.equal(stale.elapsed, 40000, 'an earlier unfinished Run ends at its last event');
  assert.equal(P.clock(3723000), '1:02:03'); assert.equal(P.tokenCount(999), '999'); assert.equal(P.tokenCount(18240), '18.2K'); assert.equal(P.tokenCount(1250000), '1.25M'); assert.equal(P.tokenCount(999999), '1M');
  const B = load().B, node = {id:'x', state:'running', label:'Working'};
  const silent = B.nodeProgress(node, [{time:'2026-01-01T00:00:00Z', lastAt:'2026-01-01T00:00:10Z', tools:new Map(), lastStream:'text'}], [], null, true, {status:'running'}, t0 + 80000);
  assert.equal(silent.quiet, true); assert.equal(silent.status, 'No output for 1:10');
  const tool = B.nodeProgress(node, [{time:'2026-01-01T00:00:00Z', lastAt:'2026-01-01T00:00:10Z', tools:new Map([['t','bash']]), lastActivity:{at:t0 + 10000, tool:'bash', ended:false, args:{command:'go test ./...'}}}], [], null, true, {status:'running'}, t0 + 52000);
  assert.equal(tool.quiet, false); assert.equal(tool.status, 'Working', 'a long tool is not silence, and its command is not shown');
});
