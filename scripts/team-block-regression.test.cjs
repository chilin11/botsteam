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
  for (const file of ['activity.js', 'messages.js', 'pipeline.js', 'todos.js', 'team-structure.js', 'team-block.js']) vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'), c);
  return { B: c.window.BotsTeamTeamBlock, G: {layout: c.window.BotsTeamPipeline.diagram}, timers };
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
    handoff: (task, fetch) => { calls.handoff.push([task.id, fetch]); return extra.handoff?.(task); }, run: id => extra.runs?.[id] || null, reply: id => extra.replies?.[id], refresh() {} });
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
  assert.equal(item.reply.textContent,full);assert.equal(item.source.hidden,true);assert.equal(item.expand.hidden,false);assert.equal(item.li.dataset.expanded,'false');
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

test('failure decisions and approval context remain available without extra reply cards',()=>{
  const {block,calls}=ui(),root=block.create();block.o.capability=()=> 'Run a shell command';
  const tasks=[child('c-fe','fe',{status:'failed',result_summary:'Provider failed.'}),child('c-be','be',{status:'running',phase:'waiting_approval'}),child('c-rv','rv')];
  render(block,root,tasks);const failed=root._messages.get('c-fe'),approval=root._messages.get('c-be');
  assert.equal(failed.actions.hidden,false);failed.resume.listeners.click();failed.reassign.listeners.click();assert.deepEqual([calls.cont,calls.retry],[['c-fe'],['c-fe']]);
  assert.match(approval.status.textContent,/Awaiting approval · Run a shell command/);assert.equal(approval.stop.hidden,false);
  render(block,root,[{...tasks[0],control:{replacement_task_id:'new'}},tasks[1],tasks[2]]);assert.equal(failed.actions.hidden,true);
});

test('live reply updates are throttled, keep expansion, and apply the final reply immediately',()=>{
  const runs={'c-fe':{text:'First words.',tools:new Map()}},replies={}, {block,timers}=ui({runs,replies}),root=block.create(),tasks=[child('c-fe','fe',{status:'running'})];
  render(block,root,tasks);const item=root._messages.get('c-fe');item.expand.listeners.click();
  runs['c-fe'].text='More actual words.';render(block,root,tasks);assert.equal(item.reply.textContent,'First words.');assert.equal(timers.length,1);
  timers.shift().fn();assert.equal(item.reply.textContent,'More actual words.');assert.equal(item.li.dataset.expanded,'true');
  replies['c-fe']='Final complete reply.';render(block,root,[{...tasks[0],status:'completed'}]);assert.equal(item.reply.textContent,'Final complete reply.');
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

test('failure diagnostics are visible instead of stale speech and never labelled as full replies',()=>{
  const runs={'c-fe':{text:'Working on the page.',summary:'Execution failed: provider quota limit.',finalText:'Execution failed: provider quota limit.'}};
  const {block}=ui({runs}),root=block.create();render(block,root,[child('c-fe','fe',{status:'failed'})]);
  const item=root._messages.get('c-fe');assert.equal(item.reply.textContent,runs['c-fe'].summary);assert.equal(item.source.hidden,false);assert.equal(item.actions.hidden,false);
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

test('structure module loads before team conversation and contains no external library or HTML sink',()=>{
  const html=fs.readFileSync(path.join(__dirname,'../web/index.html'),'utf8');
  assert.ok(html.indexOf('src="team-structure.js"')>html.indexOf('src="pipeline.js"'));
  assert.ok(html.indexOf('src="team-structure.js"')<html.indexOf('src="team-block.js"'));
  assert.doesNotMatch(fs.readFileSync(path.join(__dirname,'../web/team-structure.js'),'utf8'),/innerHTML|insertAdjacentHTML|fetch\(|ResizeObserver/);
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
  const {block}=ui({runs,replies:{'c-fe':'Old successful run'}}),root=block.create();render(block,root,[child('c-fe','fe',{status:'failed'})]);
  const item=root._messages.get('c-fe');assert.equal(item.diagnostic.hidden,false);assert.match(item.diagnostic.textContent,/HTTP 503 · No upstream account/);assert.match(item.diagnostic.textContent,/10\/10 · Backoff 21s/);assert.equal(item.reply.textContent,'Earlier text');
});
