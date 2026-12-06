const {test} = require('node:test');
const assert = require('node:assert/strict');
const {readFileSync} = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function fixture() {
  const rows = [], window = {}, document = {createElement: () => ({dataset:{}}), querySelectorAll: () => rows};
  for (const file of ['localize.js', 'project-live.js']) {
    vm.runInNewContext(readFileSync(path.join(__dirname, '../web', file), 'utf8'), {window, document});
  }
  const live = window.BotsTeamProjectLive;
  function mount(id) {
    const info = {appendChild(node) { this.label = node; }};
    const row = {dataset:{projectId:id}, classList:{toggle() {}}, querySelector: s => s === '.project-item-info' ? info : info.label};
    rows.push(row); live.mount(row); return info.label;
  }
  return {live, mount};
}

test('a single status payload labels selected and background projects with their own Bots and phases', () => {
  const {live, mount} = fixture(), first = mount('a'), idle = mount('idle');
  const status = {live_project_ids:['a','b'], live_project_activity:{
    a:[{state:'waiting', name:'Coordinator'}, {state:'running', employee_id:'bot_frontend', name:'前端'}, {state:'running', name:'<Build & test>'}],
    b:[{state:'queued', name:'Ava'}, {state:'waiting_approval', name:'Bo'}], idle:[{state:'running', name:'stale'}]
  }};
  live.update(status, () => true);
  assert.equal(first.textContent, 'Running: Frontend, <Build & test> · Waiting: Coordinator');
  assert.equal(first.title, first.textContent); assert.equal(first.dataset.state, 'running');
  assert.equal(idle.hidden, true);
  const background = mount('b');
  assert.equal(background.textContent, 'Needs approval: Bo · Queued: Ava');
  live.update(status, () => false);
  assert.equal(first.textContent, '运行中：前端、<Build & test> · 等待中：Coordinator');
  assert.equal(background.textContent, '等待批准：Bo · 排队中：Ava');
  live.update({live_project_ids:['b'],live_project_activity:{b:[{state:'compacting'}]}});
  assert.equal(background.textContent, '压缩上下文'); assert.equal(first.hidden, true); assert.equal(first.title, '');
});

test('legacy IDs, incomplete status and missing owners never imply a specific runner', () => {
  const {live, mount} = fixture(), label = mount('other');
  live.update(['other'], () => true); assert.equal(label.textContent, 'Status unknown');
  live.update({live_project_ids:['other'], live_project_activity:{other:[{state:'future_phase'}]}});
  assert.equal(label.textContent, 'Status unknown');
  live.update({live_project_ids:['other'], live_project_activity:{other:[{state:'running'}]}});
  assert.equal(label.textContent, 'Running: Unknown bot');
  live.update(null); assert.equal(label.hidden, true); assert.equal(live.has('other'), false);
});

test('team rows reflect work outside the visible project, with running ahead of queued', () => {
  const {live} = fixture(), entry = state => ({employee_id:'bot',name:'Ava',state});
  live.update({live_project_ids:['a','b'],live_project_activity:{a:[entry('queued')],b:[entry('running')]}},()=>true);
  assert.equal(live.employee('bot').text,'Running'); assert.equal(live.employee('other').state,'idle');
  live.update({live_project_ids:['a'],live_project_activity:{a:[entry('waiting_approval')]}});
  assert.equal(live.employee('bot').text,'Needs approval'); live.update(['b']); assert.equal(live.employee('bot'),null);
});
