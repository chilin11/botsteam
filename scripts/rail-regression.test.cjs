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

test('current turn lists parallel members per stage and counts only running ones', () => {
  const tasks = [task('root', { status: 'pending' }),
    task('c-fe', { parent_id: 'root', assigned_employee_id: 'fe', status: 'running' }),
    task('c-be', { parent_id: 'root', assigned_employee_id: 'be', status: 'running' }),
    task('c-rv', { parent_id: 'root', assigned_employee_id: 'rv', status: 'pending', phase: 'waiting_dependency' })];
  const view = json(R.model(tasks, id => id === 'root' ? [plan] : [], id => names[id], true));
  assert.equal(view.running, 2); assert.equal(view.turns.length, 1);
  const [first, review] = view.turns[0].groups;
  assert.equal(first.label, 'Step 1 · 2 in parallel'); assert.deepEqual(first.rows.map(r => r.name), ['Frontend', 'Backend']);
  assert.equal(review.label, 'Review'); assert.equal(review.rows[0].label, 'Waiting for Frontend · Backend'); assert.equal(review.rows[0].title, 'Auto review of changes');
});

test('follow-up plans and single delegations stay in the same turn; older settled turns drop out', () => {
  const fix = { summary: 'Fix', tasks: [{ key: 'fix', task_id: 'c-fix', assigned_employee_id: 'fe', title: 'Fix review finding' }] };
  const tasks = [task('old', { status: 'completed', created_at: at(0) }), task('c-old', { parent_id: 'old', assigned_employee_id: 'db', status: 'completed', created_at: at(0) }),
    task('root', { status: 'pending', created_at: at(2) }),
    task('c-fe', { parent_id: 'root', assigned_employee_id: 'fe', status: 'completed', created_at: at(2) }),
    task('c-be', { parent_id: 'root', assigned_employee_id: 'be', status: 'completed', created_at: at(2) }),
    task('c-rv', { parent_id: 'root', assigned_employee_id: 'rv', status: 'completed', result_summary: 'CHANGES_REQUESTED\nweb/a.js:1', created_at: at(2) }),
    task('c-fix', { parent_id: 'root', assigned_employee_id: 'fe', status: 'running', created_at: at(3) }),
    task('c-one', { parent_id: 'root', assigned_employee_id: 'db', status: 'pending', created_at: at(3) })];
  const view = json(R.model(tasks, id => id === 'root' ? [plan, fix] : [], id => names[id], false));
  assert.equal(view.turns.length, 1); assert.equal(view.turns[0].id, 'root');
  const labels = view.turns[0].groups.map(g => g.label);
  assert.deepEqual(labels, ['第 1 步 · 2 个并行', '审查', '追加 1 · 第 1 步', '单独委派']);
  assert.equal(view.turns[0].groups[1].rows[0].state, 'changes');
  assert.equal(view.turns[0].settled, 3); assert.equal(view.turns[0].total, 5);
});

test('a live older turn is still shown next to the latest turn', () => {
  const tasks = [task('a', { created_at: at(1) }), task('a1', { parent_id: 'a', assigned_employee_id: 'fe', status: 'running', created_at: at(1) }),
    task('b', { created_at: at(5) }), task('b1', { parent_id: 'b', assigned_employee_id: 'be', status: 'completed', created_at: at(5) })];
  const view = json(R.model(tasks, () => [], id => names[id], true));
  assert.deepEqual(view.turns.map(t => t.id), ['a', 'b']);
});

test('loose tasks order by dependency depth and place review gates last', () => {
  const tasks = [
    task('root', { status: 'running', created_at: at(1) }),
    task('c-review', { parent_id: 'root', assigned_employee_id: 'rv', kind: 'review', status: 'pending', dependency_task_ids: ['c-dep'], created_at: at(1) }),
    task('c-dep', { parent_id: 'root', assigned_employee_id: 'be', status: 'pending', dependency_task_ids: ['c-base'], created_at: at(1) }),
    task('c-base', { parent_id: 'root', assigned_employee_id: 'fe', status: 'running', created_at: at(1) }),
  ];
  const view = json(R.model(tasks, () => [], id => names[id], true));
  assert.equal(view.turns.length, 1);
  const rows = view.turns[0].groups[0].rows;
  assert.deepEqual(rows.map(r => r.taskID), ['c-base', 'c-dep', 'c-review']);
  assert.equal(rows[2].title, 'Auto review of changes');
});
