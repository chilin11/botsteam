const fs = require('node:fs'), vm = require('node:vm'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');
const c = { window: {} }; vm.createContext(c);
for (const file of ['pipeline.js', 'team-rail.js']) vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'), c);
const R = c.window.BotsTeamRail;
const names = { leader: 'Leader', fe: 'Frontend', be: 'Backend', rv: 'Reviewer', db: 'DB expert' };
const at = s => `2026-01-01T00:00:${String(s).padStart(2, '0')}Z`;
const task = (id, extra) => ({ id, status: 'pending', created_at: at(1), assigned_employee_id: 'leader', ...extra });
const plan = { summary: 'API + page', tasks: [
  { key: 'fe', task_id: 'c-fe', assigned_employee_id: 'fe', title: 'Page' },
  { key: 'be', task_id: 'c-be', assigned_employee_id: 'be', title: 'API' },
  { key: 'review_gate', task_id: 'c-rv', assigned_employee_id: 'rv', title: 'Review', depends_on: ['fe', 'be'], kind: 'review' },
] };
const json = v => JSON.parse(JSON.stringify(v));

test('member rail lists Bots, not pipeline stages, with actual waiting status', () => {
  const tasks = [task('root'), task('c-fe', { parent_id: 'root', assigned_employee_id: 'fe', status: 'running' }), task('c-be', { parent_id: 'root', assigned_employee_id: 'be', status: 'running' }), task('c-rv', { parent_id: 'root', assigned_employee_id: 'rv', phase: 'waiting_dependency' })];
  const view = json(R.model(tasks, id => id === 'root' ? [plan] : [], id => names[id], true));
  assert.equal(view.running, 2); assert.equal(view.turns.length, 1); assert.equal(view.turns[0].groups.length, 1);
  const rows=view.turns[0].groups[0].rows;
  assert.deepEqual(rows.map(r=>r.name),['Frontend','Backend','Reviewer']);
  assert.match(rows[2].label,/Waiting for Frontend · Backend/);
});

test('follow-up plans and single assignments merge into one Bot row in the same turn', () => {
  const fix = { tasks: [{ key: 'fix', task_id: 'c-fix', assigned_employee_id: 'fe', title: 'Fix' }] };
  const tasks = [task('old', { status: 'completed', created_at: at(0) }), task('c-old', { parent_id: 'old', assigned_employee_id: 'db', status: 'completed', created_at: at(0) }), task('root', {created_at:at(2)}),
    task('c-fe', {parent_id:'root',assigned_employee_id:'fe',status:'completed'}),task('c-fix',{parent_id:'root',assigned_employee_id:'fe',status:'running'}),task('c-one',{parent_id:'root',assigned_employee_id:'db'})];
  const view=json(R.model(tasks,id=>id==='root'?[plan,fix]:[],id=>names[id],false));
  assert.equal(view.turns.length,1); const rows=view.turns[0].groups[0].rows;
  assert.equal(rows.length,2); assert.deepEqual(rows[0].taskIDs,['c-fe','c-fix']);assert.deepEqual(rows[0].liveTaskIDs,['c-fix']);assert.equal(rows[0].taskID,'c-fix');assert.equal(rows[0].title,'本轮 2 项任务');
});

test('the same Bot in another live turn is not merged into the current stop scope', () => {
  const tasks=[task('a',{created_at:at(1)}),task('a1',{parent_id:'a',assigned_employee_id:'fe',status:'running'}),task('b',{created_at:at(5)}),task('b1',{parent_id:'b',assigned_employee_id:'fe',status:'running'})];
  const view=json(R.model(tasks,()=>[],id=>names[id],true));
  assert.deepEqual(view.turns.map(t=>t.id),['b','a']);assert.deepEqual(view.turns[0].groups[0].rows[0].liveTaskIDs,['b1']);assert.deepEqual(view.turns[1].groups[0].rows[0].liveTaskIDs,['a1']);
});

test('one Bot with simultaneous and queued steps counts once and retains all unfinished targets',()=>{
  const tasks=[task('root'),task('one',{parent_id:'root',assigned_employee_id:'fe',status:'running'}),task('two',{parent_id:'root',assigned_employee_id:'fe',status:'running'}),task('three',{parent_id:'root',assigned_employee_id:'fe',dependency_task_ids:['one']}),task('done',{parent_id:'root',assigned_employee_id:'fe',status:'completed'})];
  const view=json(R.model(tasks,()=>[],id=>names[id],true)),rows=view.turns[0].groups[0].rows;
  assert.equal(view.running,1);assert.equal(rows.length,1);assert.deepEqual(rows[0].liveTaskIDs,['one','two','three']);assert.equal(rows[0].taskIDs.length,4);assert.match(rows[0].label,/3 unfinished/);
});

test('the Leader is listed first in its turn, also when it did the work itself, without its own stop', () => {
  const tasks = [task('root', { mode: 'leader', status: 'running', phase: 'waiting_children' }), task('c-fe', { parent_id: 'root', assigned_employee_id: 'fe', status: 'running' })];
  const view = json(R.model(tasks, () => [], id => names[id], true));
  assert.equal(view.turns[0].lead.name, 'Leader'); assert.equal(view.turns[0].lead.taskID, 'root'); assert.equal(view.turns[0].lead.label, 'Waiting for members');
  assert.deepEqual(view.turns[0].groups[0].rows.map(r => r.name), ['Frontend'], 'members are unchanged');
  const solo = json(R.model([task('solo', { mode: 'leader', status: 'running' })], () => [], id => names[id], true));
  assert.equal(solo.turns.length, 1); assert.equal(solo.turns[0].lead.label, 'Working'); assert.equal(solo.turns[0].total, 0);
  const direct = json(R.model([task('chat', { mode: 'direct' })], () => [], id => names[id], true));
  assert.equal(direct.turns.length, 0, 'a direct chat is not a team turn');
});

test('remote cleanup quarantine is unfinished but never counted as a running Bot', () => {
  const tasks=[task('root',{mode:'leader',phase:'waiting_cleanup'}),task('c-fe',{parent_id:'root',assigned_employee_id:'fe',status:'running',phase:'cleanup_unknown'})];
  const view=json(R.model(tasks,()=>[plan],id=>names[id],true));
  assert.equal(view.running,0);assert.equal(view.turns[0].settled,0);
  assert.equal(view.turns[0].lead.label,'Waiting for remote cleanup');
  const row=view.turns[0].groups[0].rows[0];assert.equal(row.state,'blocked');assert.match(row.label,/Interrupted · cleanup unconfirmed/);assert.equal(row.live,true);
});
