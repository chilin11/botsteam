// Team block: one row per Bot per plan (design: docs/design/team-turn-interaction.md).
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
  const c = { window: {}, document: { createElement: tag => new Element(tag) }, Date, setTimeout: (fn, ms) => { const t = { fn, ms }; timers.push(t); return t; }, clearTimeout: t => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); } };
  vm.createContext(c);
  for (const file of ['activity.js', 'pipeline.js', 'team-block.js']) vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'), c);
  return { B: c.window.BotsTeamTeamBlock, timers };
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
  const { B: Block, timers } = load(), calls = { focus: [], stop: [], cont: [], retry: [], handoff: [] };
  const block = new Block.UI({ employee: id => ({ id }), name: emp => nameOf(emp.id), avatar() {}, focus: id => calls.focus.push(id),
    interrupt: (root, emp) => { calls.stop.push([root, emp]); }, interrupting: () => false, continue: id => calls.cont.push(id), retry: id => calls.retry.push(id),
    handoff: (task, fetch) => { calls.handoff.push([task.id, fetch]); return extra.handoff?.(task); }, run: id => extra.runs?.[id] || null, refresh() {} });
  return { block, calls, timers };
}
const render = (block, root, tasks, extra = {}) => block.update(root, { plan, tasksByID: byID(tasks), rootID: 'root', latest: true, english: true, ...extra });

test('rows are stable: a state change rewrites only its own row; stop is per Bot with a readable label', async () => {
  const { block, calls } = ui(), root = block.create();
  render(block, root, [child('c-fe', 'fe', { status: 'running' }), child('c-be', 'be'), child('c-rv', 'rv')]);
  const rows = find(root, 'team-row'), beText = find(rows[1], 'team-row-text')[0];
  assert.equal(rows.length, 3); assert.deepEqual(rows.map(row => row.dataset.state), ['running', 'queued', 'waiting']);
  const stops = rows.map(row => find(row, 'team-row-stop')[0]);
  assert.deepEqual(stops.map(stop => stop.hidden), [false, false, false]);
  assert.equal(stops[0].getAttribute('aria-label'), 'Stop Frontend');
  render(block, root, [child('c-fe', 'fe', { status: 'completed', result_summary: 'Page done.' }), child('c-be', 'be'), child('c-rv', 'rv')]);
  const again = find(root, 'team-row');
  assert.ok(again.every((row, i) => row === rows[i]), 'no row is rebuilt or reordered');
  assert.equal(find(again[1], 'team-row-text')[0], beText); assert.equal(again[0].dataset.state, 'done');
  assert.equal(stops[0].hidden, true, 'a settled Bot has no stop');
  assert.ok(find(root, 'team-row-actions').every(actions => actions.hidden), 'only a failed row grows');
  await stops[1].listeners.click({ stopPropagation() {} });
  assert.deepEqual(calls.stop, [['root', 'be']]);
  find(again[2], 'team-row-main')[0].listeners.click(); assert.deepEqual(calls.focus, ['c-rv']);
  assert.match(find(again[2], 'team-row-main')[0].getAttribute('aria-label'), /^Reviewer · Waiting · /);
});

test('a failed row offers continue and reassign; a continued task does not', () => {
  const { block, calls } = ui(), root = block.create();
  render(block, root, [child('c-fe', 'fe', { status: 'failed', result_summary: 'Timed out.' }), child('c-be', 'be', { status: 'completed' })]);
  const actions = find(root, 'team-row-actions');
  assert.equal(actions[0].hidden, false); assert.equal(actions[1].hidden, true);
  assert.match(actions[0].textContent, /Let it continue.*Reassign…/);
  find(actions[0], 'team-row-resume')[0].listeners.click(); find(actions[0], 'team-row-reassign')[0].listeners.click();
  assert.deepEqual([calls.cont, calls.retry], [['c-fe'], ['c-fe']]);
  render(block, root, [child('c-fe', 'fe', { status: 'failed', result_summary: 'Timed out.', control: { replacement_task_id: 'next' } }), child('c-be', 'be', { status: 'completed' })]);
  assert.equal(find(root, 'team-row-actions')[0].hidden, true);
});

test('an approval row names the capability it waits for and keeps its stop', () => {
  const { block } = ui(), root = block.create();
  block.o.capability = id => id === 'c-be' ? 'Run a shell command' : '';
  render(block, root, [child('c-fe', 'fe', { status: 'running' }), child('c-be', 'be', { status: 'running', phase: 'waiting_approval' }), child('c-rv', 'rv')]);
  const row = find(root, 'team-row')[1], text = find(row, 'team-row-text')[0];
  assert.equal(row.dataset.state, 'approval'); assert.equal(text.textContent, 'Awaiting approval · Run a shell command'); assert.equal(text.dataset.tone, 'amber');
  assert.equal(find(row, 'team-row-stop')[0].hidden, false);
  block.o.capability = () => '';
  render(block, root, [child('c-fe', 'fe', { status: 'running' }), child('c-be', 'be', { status: 'running', phase: 'waiting_approval' }), child('c-rv', 'rv')]);
  assert.equal(text.textContent, 'Awaiting approval', 'without a loaded request the label stays generic');
});

test('older settled turns fold to one line without requesting deliveries; manual expansion is kept', () => {
  const { block, calls } = ui({ handoff: task => ({ changed_files: [`${task.id}.go`] }) }), root = block.create();
  const settled = [child('c-fe', 'fe', { status: 'completed' }), child('c-be', 'be', { status: 'completed' }), child('c-rv', 'rv', { status: 'completed', result_summary: 'APPROVE' })];
  render(block, root, settled, { latest: false });
  assert.equal(root.dataset.collapsed, 'true'); assert.equal(find(root, 'team-block-body')[0].hidden, true);
  assert.match(find(root, 'team-block-summary')[0].textContent, /Team\s+3 members all done · 3 files/);
  assert.ok(calls.handoff.every(([, fetch]) => fetch === false), 'collapsed blocks only read the cache');
  find(root, 'team-block-summary')[0].listeners.click();
  render(block, root, settled, { latest: false });
  assert.equal(root.dataset.collapsed, 'false'); assert.equal(find(root, 'team-block-fold')[0].hidden, false);
  find(root, 'team-block-fold')[0].listeners.click(); render(block, root, settled, { latest: false });
  assert.equal(root.dataset.collapsed, 'true');
  render(block, root, settled, { latest: true });
  assert.equal(root.dataset.collapsed, 'false', 'the latest turn is always open'); assert.equal(find(root, 'team-block-fold')[0].hidden, true);
});

test('the live action text of one row changes at most every 500ms', () => {
  const runs = { 'c-fe': { tools: new Map([['a', 'read']]), lastActivity: { tool: 'read', ended: false, args: { path: 'a.js' } } } };
  const { block, timers } = ui({ runs }), root = block.create(), tasks = [child('c-fe', 'fe', { status: 'running' })];
  render(block, root, tasks); const text = () => find(root, 'team-row-text')[0].textContent;
  assert.equal(text(), 'Read · a.js');
  runs['c-fe'] = { tools: new Map([['b', 'read']]), lastActivity: { tool: 'read', ended: false, args: { path: 'b.js' } } };
  render(block, root, tasks); assert.equal(text(), 'Read · a.js', 'throttled'); assert.equal(timers.length, 1);
  timers.shift().fn(); assert.equal(text(), 'Read · b.js');
  assert.match(find(root, 'team-row-main')[0].getAttribute('aria-label'), /Read · b\.js$/, 'the accessible name follows the throttled text');
});

test('one turn with several plans is still one row per Bot with one stop scope', () => {
  const first = { tasks: [{ key: 'fe', task_id: 'p1-fe', assigned_employee_id: 'fe' }, { key: 'be', task_id: 'p1-be', assigned_employee_id: 'be' }] };
  const later = { tasks: [{ key: 'fe', task_id: 'p2-fe', assigned_employee_id: 'fe' }, { key: 'rv', task_id: 'p2-rv', assigned_employee_id: 'rv', depends_on: ['fe'] }] };
  const direct = child('d-fe', 'fe', { status: 'running', dependency_task_ids: [] }), waits = child('d-db', 'db', { dependency_task_ids: ['p2-fe'] });
  const tasks = byID([child('p1-fe', 'fe', { status: 'completed' }), child('p1-be', 'be', { status: 'completed' }), child('p2-fe', 'fe', { status: 'running' }), child('p2-rv', 'rv'), direct, waits]);
  const rows = json(B.model([first, later], tasks, nameOf, true, [direct, waits]));
  assert.deepEqual(rows.map(row => row.name), ['Frontend', 'Backend', 'Reviewer', 'DB expert'], 'repeated keys across plans do not collide');
  assert.equal(rows[0].count, 3); assert.deepEqual(rows[0].liveTaskIDs, ['p2-fe', 'd-fe']);
  assert.equal(rows[2].label, 'Waiting for Frontend', 'each plan keeps its own dependency keys');
  assert.equal(rows[3].label, 'Waiting for Frontend', 'an unplanned child keeps its real dependency');
  const { block } = ui(), root = block.create();
  block.update(root, { plans: [first, later], tasksByID: tasks, extra: [direct, waits], rootID: 'root', latest: true, english: true });
  assert.equal(find(root, 'team-row').length, 4); assert.equal(find(root, 'team-row-stop').filter(stop => !stop.hidden).length, 3);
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
