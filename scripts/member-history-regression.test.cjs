const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const {test} = require('node:test');
const descendants = el => el.children.flatMap(child => [child, ...descendants(child)]);
const has = (el, cls) => el.className.split(/\s+/).includes(cls);
const find = (el, cls) => descendants(el).find(child => has(child, cls));
class Element {
  constructor(tag, document) {
    this.tagName = tag.toUpperCase(); this.ownerDocument = document; this.nodeType = 1;
    this.children = []; this.dataset = {}; this.attrs = new Map(); this.events = new Map(); this._text = '';
    this.scrollTop = 0; this.scrollHeight = 4000; this.clientHeight = 400;
    this.classList = {add: cls => this.classList.toggle(cls, true), contains: cls => has(this, cls), toggle: (cls, on) => {
      const set = new Set(this.className.split(/\s+/).filter(Boolean)); if (on) set.add(cls); else set.delete(cls); this.className = [...set].join(' ');
    }};
  }
  set className(value) { this.attrs.set('class', value); }
  get className() { return this.attrs.get('class') || ''; }
  get attributes() { return [...this.attrs].map(([name, value]) => ({name, value})); }
  get parentElement() { return this.parent || null; }
  get isConnected() { return this === this.ownerDocument.root || !!this.parent?.isConnected; }
  set textContent(value) { this._text = String(value); this.replaceChildren(); }
  get textContent() { return this._text + this.children.map(child => child.textContent).join(''); }
  appendChild(child) { return this.insertBefore(child, null); }
  append(...children) { for (const child of children) this.appendChild(child); }
  insertBefore(child, before) {
    if (child === before) return child;
    if (child.parent) child.parent.children.splice(child.parent.children.indexOf(child), 1);
    const index = before ? this.children.indexOf(before) : -1;
    this.children.splice(index < 0 ? this.children.length : index, 0, child); child.parent = this; return child;
  }
  replaceChildren(...children) { for (const child of this.children) child.parent = null; this.children = []; this.append(...children); }
  remove() { if (this.parent) this.parent.children.splice(this.parent.children.indexOf(this), 1); this.parent = null; }
  setAttribute(name, value) { this.attrs.set(name, String(value)); }
  getAttribute(name) { return this.attrs.get(name) ?? null; }
  addEventListener(name, fn) { if (!this.events.has(name)) this.events.set(name, []); this.events.get(name).push(fn); }
  removeEventListener(name, fn) { this.events.set(name, (this.events.get(name) || []).filter(item => item !== fn)); }
  emit(name, event = {}) { for (const fn of this.events.get(name) || []) fn(event); }
  contains(child) { return child === this || this.children.some(item => item.contains(child)); }
  getBoundingClientRect() { return {top:0, bottom:20, height:20}; }
  querySelectorAll(selector) {
    return descendants(this).filter(el => selector.split(',').some(part => {
      const value = part.trim(); return value.startsWith('.') ? has(el, value.slice(1)) : el.tagName.toLowerCase() === value;
    }));
  }
  isEqualNode(other) {
    return this.tagName === other.tagName && this.className === other.className && this.textContent === other.textContent && JSON.stringify(this.attributes) === JSON.stringify(other.attributes) && this.children.length === other.children.length && this.children.every((child, i) => child.isEqualNode(other.children[i]));
  }
  scrollTo({top}) { this.scrollTop = top; }
  focus() { this.ownerDocument.activeElement = this; }
}
function fixture(task = {}) {
  const elements = new Map(), document = {createElement: tag => new Element(tag, document)};
  document.root = document.createElement('main');
  document.getElementById = id => {
    if (!elements.has(id)) { const el = document.createElement('div'); elements.set(id, el); document.root.appendChild(el); }
    return elements.get(id);
  };
  const window = {addEventListener() {}, removeEventListener() {}};
  const context = {window, document, setTimeout, clearTimeout}; vm.createContext(context);
  for (const file of ['dom.js', 'remote.js', 'activity.js', 'chat-scroll.js', 'member-history.js', 'file-actions.js', 'member-detail.js', 'workbench.js']) vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'), context);
  const current = {id:'worker', project_id:'A', parent_id:'root', conversation_id:'chat', title:'Real task title', description:'Full task instructions', assigned_employee_id:'fe', status:'running', ...task};
  const parent = {id:'root', project_id:'A', conversation_id:'chat', title:'Real root objective'};
  const tasks = [parent, current], projection = new window.BotsTeamActivity.Projection(); let language = 'en';
  const options = {project:() => ({id:'A', root_path:'/work/A'}), language:() => language, task:id => tasks.find(item => item.id === id), tasks:() => tasks,
    activity:() => projection, employee:() => ({id:'fe', name:'Frontend', role:'frontend'}), reply:() => '# Complete reply\nAll original reply text.',
    todos:() => [{content:'Verified item', status:'completed'}, {content:'Historical cancellation', status:'cancelled'}, {content:'Real pending item', status:'pending'}],
    interrupt() { throw new Error('No duplicate stop is allowed'); }, continue() {}, retry() {}, recoverRemote() {}, openFile() {}};
  const scroller = document.getElementById('workbench-pane-member'), container = document.getElementById('workbench-member-container'); scroller.appendChild(container);
  const workbench = new window.BotsTeamWorkbench(options); workbench.projectID = 'A';
  let id = 0;
  const emit = (type, payload, run = 'run-1', taskID = current.id) => projection.ingest({id:++id, type, payload:typeof payload === 'string' ? payload : JSON.stringify(payload), run_id:run, task_id:taskID});
  const tool = (number, run = 'run-1', taskID = current.id) => emit('tool_execution_end', {toolName:'bash', toolCallId:`call-${number}`, args:{command:`check-${number}`}, exitCode:0, summary:`original output ${number}`}, run, taskID);
  return {window, document, options, tasks, current, parent, projection, workbench, container, scroller, emit, tool, setLanguage:value => {language = value;}};
}

test('exploration is live, reversible, and replayed from the same scoped call IDs', () => {
  const f = fixture(), log = [], root = f.document.createElement('section');
  const send = (type, data, run_id = 'r') => {const event = {id:log.length+1, task_id:'worker', run_id, type, payload:typeof data === 'string' ? data : JSON.stringify(data)}; log.push(event); f.projection.ingest(event);};
  const call = (name, id, extra = {}, stage = 'end') => send(`tool_execution_${stage}`, {toolName:name,toolCallId:id,args:{path:`src/${id}`},...extra});
  const render = (phase = '') => f.projection.render(root,'worker','r',{english:true,status:'running',phase});
  call('grep','a'); call('read','b'); call('read','c',{},'start'); render();
  const group = root.children[0], summary = group.children[0], rows = group.children[1].children;
  assert.equal(group.tagName,'DETAILS'); assert.equal(group.open,false); assert.equal(summary.textContent,'1 search · 2 reads · Running');
  group.open = true; const liveRow = rows[2]; liveRow.children[0].emit('click');
  assert.match(liveRow.textContent,/src\/c/); render('waiting_input'); assert.ok(root.children.includes(liveRow));
  call('read','c',{isError:true}); render(); assert.equal(root.children[0],group); assert.equal(group.open,true); assert.match(liveRow.textContent,/Failed/);
  call('read','d'); send('permission_pending',{}); call('ls','e'); call('read','f');
  call('bash','g',{args:{command:'cat README.md'}}); call('read','h'); call('read','i',{outcomeUnconfirmed:true});
  call('read','j'); send('text_delta','A finding.'); call('read','k'); call('edit','l'); call('read','m');
  send('question_pending',{id:'q',project_id:'A',task_id:'worker',run_id:'r',question:'Proceed?',status:'pending'}); call('find','n');
  send('task_completed',{}); render();
  const labels = el => el.children.map(row => row._call?.args.path || row._call?.name || row.children[0]?.textContent || row.textContent);
  const expected = labels(root); assert.deepEqual(expected.slice(0,11),['1 search · 1 read','src/c','src/d','1 read · 1 listing','bash','src/h','src/i','src/j','A finding.','src/k','src/l']);
  assert.equal(root.children.at(-1)._call.name,'find');
  const replay = new f.window.BotsTeamActivity.Projection(), other = f.document.createElement('div');
  for(const event of log) replay.ingest(event); replay.render(other,'worker','r',{english:true});
  assert.deepEqual(labels(other),expected); assert.equal(other.children[0].open,false);
});

test('batch and code exploration folds only confirmed results; warnings and incomplete rows remain visible', () => {
  const f=fixture(),root=f.document.createElement('section');
  const call=(toolCallId,toolName,extra={},kind='end')=>f.emit('tool_execution_'+kind,{toolCallId,toolName,...extra});
  const render=()=>f.projection.render(root,'worker','run-1',{english:true,status:'running'});
  call('a','grep');call('b','read_batch',{batchItems:4,batchComplete:4});call('c','code_query');call('d','code_context');
  call('e','read_batch',{args:{path:'readme'}},'start');render();
  const box=root.children[0];assert.equal(box.children[0].textContent,'1 search · 1 batch read · 2 code queries');
  assert.equal(root.children.length,2);root.children[1].children[0].emit('click');
  call('e','read_batch',{batchItems:1,batchComplete:1});render();
  assert.equal(box.open,true);assert.equal(box.children[1].children.length,5);
  call('f','read',{readConflict:true});call('g','read_batch',{batchItems:3,batchComplete:2});call('h','read_batch');
  call('i','code_query',{resultIncomplete:true});call('j','read_batch',{batchItems:2,batchComplete:2,readConflict:true});
  call('k','read_batch',{batchItems:2,batchComplete:2,toolItems:[{path:'x',status:'error'}]});call('l','ls');render();
  assert.deepEqual(root.children.slice(1).map(r=>r._call.id.split(':')[1]),['f','g','h','i','j','k','l']);
  assert.match(root.children[1].textContent,/Teammate/);
});

test('failed-call navigation opens folded history, cycles only this task across Runs and respects corrected replay',async()=>{
  const f=fixture(),end=(id,run,extra={})=>f.emit('tool_execution_end',{toolName:'bash',toolCallId:id,...extra},run);
  end('same','first',{exitCode:1});for(let i=0;i<65;i++)f.tool(i,'first');
  end('same','second',{isError:true});end('unknown','second',{outcomeUnconfirmed:true});
  await f.workbench.inspectMember('worker');const older=find(f.container,'member-history-group'),link=find(f.container,'member-failure-link');
  assert.equal(link.textContent,'Failed calls · 2');assert.equal(!!older.open,false);
  link.emit('click');assert.equal(f.document.activeElement._call.id,'second:same');assert.equal(link.textContent,'Failed calls · 2/2');
  assert.equal(f.workbench.memberScroll.state.bottom,false);
  f.current.status='completed';f.setLanguage('zh');await f.workbench.renderMember('worker');
  assert.equal(find(f.container,'member-failure-link'),link);link.emit('click');
  assert.equal(older.open,true);assert.equal(f.document.activeElement._call.id,'first:same');assert.equal(link.textContent,'调用失败 · 1/2');
  link.emit('click');assert.equal(f.document.activeElement._call.id,'second:same');
  f.projection.clear();end('same','second',{exitCode:0});await f.workbench.renderMember('worker');
  assert.equal(find(f.container,'member-failure-link'),undefined);assert.equal(find(f.container,'is-located'),undefined);
  assert.doesNotMatch(f.workbench.memberView.trace.textContent,/失败/);
});

test('main inspector limits the failure link to the selected turn even when older turns share the stream',async()=>{
  const f=fixture({id:'latest',parent_id:'',created_at:'2026-01-02'});
  f.tasks.push({...f.current,id:'older',created_at:'2026-01-01'});
  f.emit('tool_execution_end',{toolName:'read',toolCallId:'x',isError:true},'r','older');
  await f.workbench.inspectMember('latest');assert.equal(find(f.container,'member-failure-link'),undefined);
  await f.workbench.inspectMember('older');const link=find(f.container,'member-failure-link');
  assert.equal(link.textContent,'Failed calls · 1');link.emit('click');assert.equal(f.document.activeElement._call.taskID,'older');
});

test('read groups respect frozen history prefix, run boundaries and truthful repeated-path counts', async () => {
  const f = fixture();
  const read = (i,run) => f.emit('tool_execution_end',{toolName:'read',toolCallId:String(i),args:{path:'same.go'}},run);
  for(let i=0;i<62;i++)read(i,'r1');
  await f.workbench.inspectMember(f.current.id);
  const trace=f.workbench.memberView.trace, older=find(trace,'member-history-body'), prefix=older.children[0];
  assert.equal(prefix.children[0].textContent,'38 reads');
  const r1=trace._runViews.get('r1'); assert.equal(r1.children[1].children[0].textContent,'24 reads');
  read(62,'r1'); read(0,'r2'); await f.workbench.renderMember(f.current.id);
  assert.equal(older.children[0],prefix); assert.equal(prefix.children[1].children.length,38);
  assert.equal(r1.children[1].children[0].textContent,'25 reads'); assert.equal(trace._runViews.get('r2').children[0]._call.args.path,'same.go');
});

test('member history freezes a 620-record Run prefix and preserves opened row, focus owner and selection nodes through live/terminal updates', async () => {
  const f = fixture(); f.options.planWork = () => ({batch:{id:'plan-event-7', number:3, title:'Real dispatch'}});
  for (let i = 0; i < 620; i++) f.tool(i);
  await f.workbench.inspectMember(f.current.id);
  const trace = f.workbench.memberView.trace, group = find(trace, 'member-history-group'), summary = group.children[0], body = group.children[1];
  assert.equal(!!group.open, false); assert.equal(body.querySelectorAll('.activity-tool').length, 596); assert.match(summary.textContent, /596 records · Run run-1/);
  assert.equal(trace._runViews.get('run-1').children.length, 3, 'history, recent command group and live indicator');
  assert.equal(find(f.container, 'member-fold-trace').open, true, 'a fresh running task opens its execution');
  assert.match(find(f.container, 'member-inspector-context').textContent, /Batch · 3 · Real dispatch/);
  assert.equal(find(f.container, 'member-inspector-title').textContent, 'Real task title');
  assert.equal(find(f.container, 'member-fold-todos').children[0].textContent, 'Checklist');
  assert.match(f.container.textContent, /Historical cancellation/); assert.doesNotMatch(f.container.textContent, /\b1\/2\b/);
  group.open = true;
  const commands = body.children[0]; commands.open = true;
  const row = find(body, 'activity-tool'); row.children[0].emit('click');
  const heading = row.children[0], output = find(row, 'activity-output'), parameter = find(row, 'activity-parameter-value');
  heading.focus(); const selectionNodes = [output, parameter];
  f.emit('text_delta', 'New live speech.'); await f.workbench.renderMember(f.current.id);
  f.tool('foreign', 'run-1', 'another-task');
  f.current.status = 'completed'; f.emit('task_completed', {}); await f.workbench.renderMember(f.current.id);
  assert.equal(f.workbench.memberView.trace, trace); assert.equal(find(trace, 'member-history-group'), group); assert.equal(group.open, true);
  assert.equal(group.children[0], summary); assert.equal(body.querySelectorAll('.activity-tool').length, 596, 'terminal and streaming updates do not rebucket');
  assert.equal(body.children[0], commands); assert.equal(commands.open,true); assert.equal(find(body,'activity-tool'),row); assert.equal(row.children[0], heading); assert.equal(f.document.activeElement, heading);
  assert.equal(find(row, 'activity-output'), output); assert.equal(find(row, 'activity-parameter-value'), parameter);
  assert.ok(selectionNodes.every(node => node.isConnected)); assert.equal(output.textContent, 'original output 0');
  assert.equal(find(f.container, 'member-fold-trace').open, true, 'completion never collapses the open execution');
  assert.equal(find(f.container, 'member-fold-reply').open, true, 'terminal full reply remains open by default');
  assert.match(f.container.textContent, /All original reply text\./); assert.doesNotMatch(trace.textContent, /foreign/);
  const rows = descendants(trace).filter(el => has(el, 'activity-tool')); assert.equal(rows.length, 620); assert.equal(new Set(rows).size, 620);
  f.workbench.select('preview'); f.workbench.select('member');
  assert.equal(find(f.workbench.memberView.trace, 'member-history-group'), group); assert.equal(group.open, true);
  f.setLanguage('zh'); await f.workbench.renderMember(f.current.id);
  assert.equal(find(trace, 'member-history-group'), group); assert.match(summary.textContent, /较早执行 · 596 条记录/); assert.equal(find(f.container, 'member-fold-todos').children[0].textContent, '工作清单');
});

test('member history only initializes once, never folds an initially short live trace as it grows', async () => {
  const f = fixture(); f.tool(0); await f.workbench.inspectMember(f.current.id);
  const trace = f.workbench.memberView.trace;
  for (let i = 1; i < 100; i++) f.tool(i);
  await f.workbench.renderMember(f.current.id);
  assert.equal(find(trace, 'member-history-group'), undefined);
  f.emit('thinking_delta', 'Reasoning paragraph'); await f.workbench.renderMember(f.current.id);
  const thought = find(trace, 'activity-thinking'); assert.equal(thought.children[0].getAttribute('aria-expanded'), 'false');
  thought.children[0].emit('click'); const body = find(thought, 'activity-thinking-body');
  f.emit('thinking_delta', '\nAppended reasoning'); await f.workbench.renderMember(f.current.id);
  await new Promise(resolve => setTimeout(resolve, 120)); // live thinking renders are coalesced to one per 100 ms
  assert.equal(find(thought, 'activity-thinking-body'), body, 'an opened Thought keeps its body node during streaming');
  assert.match(body.textContent, /Reasoning paragraph.*Appended reasoning/s);
});

test('member history uses real Run boundaries, preserves chronology and never buckets later Runs', async () => {
  const f = fixture();
  for (let i = 0; i < 40; i++) f.tool(i, 'older'); f.emit('task_completed', {}, 'older');
  for (let i = 40; i < 80; i++) f.tool(i, 'latest');
  await f.workbench.inspectMember(f.current.id);
  const trace = f.workbench.memberView.trace, older = trace._runViews.get('older'), latest = trace._runViews.get('latest');
  assert.equal(find(older, 'member-history-body').querySelectorAll('.activity-tool').length, 40); assert.equal(find(latest, 'member-history-body').querySelectorAll('.activity-tool').length, 16);
  const group = find(older, 'member-history-group'); group.open = true;
  f.tool(80, 'third'); await f.workbench.renderMember(f.current.id);
  assert.equal(find(older, 'member-history-group'), group); assert.equal(group.open, true); assert.equal(find(trace._runViews.get('third'), 'member-history-group'), undefined);
  const tools = descendants(trace).filter(el => has(el, 'activity-tool')).map(row => row._call.args.command);
  assert.deepEqual(tools, Array.from({length:81}, (_, i) => `check-${i}`));
});

test('member history mainScope keeps old roots complete and open when another root arrives', async () => {
  const f = fixture({id:'main-old', parent_id:'', channel:'project', status:'completed', created_at:'2026-01-01T00:00:00Z'});
  f.tasks.splice(0, 1);
  for (let i = 0; i < 80; i++) f.tool(i, 'first'); f.emit('task_completed', {}, 'first');
  const next = {...f.current, id:'main-next', title:'Next real request', status:'running', created_at:'2026-01-01T00:01:00Z'}; f.tasks.push(next); f.tool(80, 'second', next.id);
  await f.workbench.inspectMember(next.id);
  const trace = f.workbench.memberView.trace, group = find(trace, 'member-history-group'); group.open = true;
  const third = {...next, id:'main-third', created_at:'2026-01-01T00:02:00Z'}; f.tasks.push(third); f.tool(81, 'third', third.id);
  await f.workbench.renderMember(f.workbench.inspectedTaskID);
  assert.equal(f.workbench.memberView.trace, trace); assert.equal(group.open, true); assert.equal(find(trace, 'member-history-group'), group);
  assert.equal(descendants(trace).filter(el => has(el, 'activity-tool')).length, 82);
  assert.equal(f.workbench.inspectedTaskID, third.id, 'inspecting the newest turn follows later turns');
  const child = {...f.current, id:'child', parent_id:'main-old', status:'running'}; f.tasks.push(child); f.emit('text_delta', 'Only this member.', 'child-run', child.id);
  await f.workbench.inspectMember(child.id); assert.match(f.workbench.memberView.trace.textContent, /Only this member/); assert.doesNotMatch(f.workbench.memberView.trace.textContent, /check-/);
});

test('clicking an older coordinator turn pins and opens that turn; another Bot root never joins or takes over', async () => {
  const f = fixture({id:'main-old', parent_id:'', channel:'project', status:'completed', title:'Old team turn', created_at:'2026-01-01T00:00:00Z'});
  f.tasks.splice(0, 1);
  for (let i = 0; i < 80; i++) f.tool(i, 'first'); f.emit('task_completed', {}, 'first');
  const latest = {...f.current, id:'main-new', title:'Newest team turn', created_at:'2026-01-01T00:02:00Z'}; f.tasks.push(latest); f.tool(80, 'second', latest.id);
  const member = {...f.current, id:'member-continue', assigned_employee_id:'other-bot', title:'Continue: page', status:'completed', created_at:'2026-01-01T00:01:00Z'};
  const queued = {...f.current, id:'queued', status:'pending', created_at:'2026-01-01T00:03:00Z'}; f.tasks.push(member, queued); f.tool(99, 'member-run', member.id);
  await f.workbench.inspectMember('main-old');
  assert.equal(f.workbench.inspectedTaskID, 'main-old'); assert.equal(find(f.container, 'member-inspector-title').textContent, 'Old team turn');
  const trace = f.workbench.memberView.trace;
  assert.equal(find(trace._turnViews.get('main-old').body, 'member-history-group'), undefined, 'the clicked turn is not folded as earlier history');
  assert.equal(trace._turnViews.has('member-continue'), false, "another Bot's root is not part of this Bot's main chat");
  f.tool(81, 'second', latest.id); await f.workbench.renderMember(f.workbench.inspectedTaskID);
  assert.equal(f.workbench.inspectedTaskID, 'main-old', 'a pinned turn stays pinned while newer turns stream');
  await f.workbench.inspectMember('main-new'); assert.equal(f.workbench.inspectedTaskID, 'main-new', 'a queued root does not take over the header');
});

test('a member the user continued opens its newest continuation', async () => {
  const f = fixture({status:'failed', control:{revision:1, replacement_task_id:'cont'}});
  const cont = {...f.current, id:'cont', title:'Continue: Real task title', status:'running', control:{revision:0, retry_of:'worker'}}; f.tasks.push(cont);
  f.emit('text_delta', 'Continuation work.', 'cont-run', cont.id);
  await f.workbench.inspectMember('worker');
  assert.equal(f.workbench.inspectedTaskID, 'cont'); assert.match(f.workbench.memberView.trace.textContent, /Continuation work/);
});

test('member history keeps pending questions outside the old prefix and uses truthful parent scope when batch is unavailable', async () => {
  const f = fixture();
  for (let i = 0; i < 5; i++) f.tool(i);
  f.emit('question_pending', {id:'q', project_id:'A', task_id:f.current.id, run_id:'run-1', question:'Real pending question', status:'pending'});
  for (let i = 5; i < 70; i++) f.tool(i);
  await f.workbench.inspectMember(f.current.id);
  const trace = f.workbench.memberView.trace, body = find(trace, 'member-history-body'), question = find(trace, 'activity-question');
  assert.equal(body.querySelectorAll('.activity-tool').length, 5); assert.equal(body.contains(question), false);
  assert.equal(find(f.container, 'member-inspector-context').textContent, 'Round · Real root objective');
  f.parent.project_id = 'B'; f.parent.title = 'Foreign private root'; await f.workbench.renderMember(f.current.id);
  assert.equal(find(f.container, 'member-inspector-context').textContent, 'Round · root'); assert.doesNotMatch(f.container.textContent, /Foreign private root/);
});

test('member history latest steps only resumes the inspector and recovery remains without duplicated stop', async () => {
  const f = fixture(); f.tool(0); await f.workbench.inspectMember(f.current.id);
  const main = f.document.createElement('div'), jump = f.document.createElement('button'); f.document.root.append(main, jump);
  const mainScroll = new f.window.BotsTeamChatScroll.FollowController(main, {jump}); mainScroll.begin('main'); mainScroll.end(true); mainScroll.release(); main.scrollTop = 117;
  f.workbench.memberScroll.release(); f.scroller.scrollTop = 240;
  f.document.getElementById('btn-member-latest').emit('click');
  assert.equal(f.workbench.memberScroll.state.bottom, true); assert.equal(f.scroller.scrollTop, 3600); assert.equal(main.scrollTop, 117); assert.equal(mainScroll.state.bottom, false);
  assert.equal(descendants(f.container).some(el => /^(Stop|停止)/.test(el.textContent) && el.tagName === 'BUTTON'), false);
  f.current.status = 'failed'; await f.workbench.renderMember(f.current.id);
  assert.match(f.container.textContent, /Let it continue.*Reassign/s);
  f.current.phase = 'cleanup_unknown'; await f.workbench.renderMember(f.current.id);
  assert.match(f.container.textContent, /Check remote cleanup/); assert.doesNotMatch(f.container.textContent, /Let it continue|Reassign/);
  mainScroll.destroy(); f.workbench.memberScroll.destroy();
});

test('member history static contract keeps native scroller, bounded sticky identity, and theme variables', () => {
  const css = fs.readFileSync(path.join(__dirname, '../web/member-history.css'), 'utf8');
  assert.match(css, /position: sticky/); assert.match(css, /-webkit-line-clamp: 3/); assert.match(css, /max-height: 600px/); assert.match(css, /var\(--bg-surface\)/);
  assert.doesNotMatch(css, /overflow(?:-y)?:\s*(?:auto|scroll)|#fff\b|background(?:-color)?:\s*white\b/);
});

test('direct activity folds policy-approved changes, commands and numbered batch children, not failures or approvals', () => {
  const f = fixture({parent_id:'',mode:'direct'}), root = f.document.createElement('section');
  const call = (toolName,toolCallId,extra={},stage='end') => f.emit('tool_execution_'+stage,{toolName,toolCallId,...extra});
  const render = () => f.projection.render(root,'worker','run-1',{english:false,status:'running'});
  call('edit','a'); f.emit('permission_allowed_policy',{}); call('write','b');
  f.tool(1); f.tool(2); call('codemode','batch',{},'start'); call('edit','batch/1'); call('bash','batch/2'); render();
  assert.deepEqual(root.children.slice(0,3).map(el=>el.children[0].textContent),['修改 1 次 · 写入 1 次','命令 2 次','修改 1 次 · 命令 1 次 · 进行中']);
  const box = root.children[2]; box.open = true;
  call('codemode','batch'); call('edit','other/3'); call('edit','bad',{isError:true});
  call('edit','pending',{},'start'); f.emit('permission_pending',{}); call('edit','pending'); call('edit','last'); render();
  assert.equal(root.children[2],box); assert.equal(box.open,true); assert.equal(box.children[0].textContent,'修改 1 次 · 命令 1 次');
  assert.equal(box.querySelectorAll('.activity-tool').length,3);
  assert.deepEqual(root.children.slice(3,7).map(el=>el._call.id),['other/3','bad','pending','last'].map(id=>'run-1:'+id));
});
