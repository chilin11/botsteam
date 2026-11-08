const fs = require('node:fs'), vm = require('node:vm'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');
const load = (doc) => { const c = { window: {}, document: doc }; vm.createContext(c); vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/pipeline.js'), 'utf8'), c); return c.window.BotsTeamPipeline; };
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

test('review verdict, idle skip and upstream failure come from persisted results', () => {
  const done = [{ id: 't-api', status: 'completed' }, { id: 't-page', status: 'completed' }];
  assert.equal(run([...done, { id: 't-review', status: 'completed', result_summary: 'CHANGES_REQUESTED\nweb/a.js:3 bug' }]).nodes.get('review_gate').state, 'changes');
  assert.equal(run([...done, { id: 't-review', status: 'completed', result_summary: '[Review skipped] nothing' }]).nodes.get('review_gate').state, 'skipped');
  assert.equal(run([{ id: 't-api', status: 'failed', result_summary: 'boom' }, { id: 't-page', status: 'completed' }, { id: 't-review', status: 'failed', result_summary: 'Not executed: dependency "API" failed' }]).nodes.get('review_gate').state, 'blocked');
  assert.equal(run([{ id: 't-api', status: 'pending', phase: 'workspace_queue' }]).nodes.get('api').label, 'Queued · workspace busy');
  assert.equal(run([{ id: 't-api', status: 'pending', phase: 'run_slot_queue' }]).nodes.get('api').label, 'Queued · waiting for a run slot');
  assert.equal(run([{ id: 't-api', status: 'running', phase: 'waiting_approval' }], false).nodes.get('api').label, '等待你的授权');
});

test('malformed cyclic plans render without looping', () => {
  const cyclic = { tasks: [{ key: 'a', depends_on: ['b'] }, { key: 'b', depends_on: ['a'] }] };
  assert.equal(P.stages(cyclic).flat().length, 2);
});

test('pipeline details default to collapsed and preserve explicit expansion on updates', () => {
  const doc = {
    createElement: tag => {
      const children = [];
      return {
        tagName: tag, className: '', attributes: {}, dataset: {}, style: {}, children, listeners: {},
        setAttribute(k, v) { this.attributes[k] = v; },
        append(...nodes) { children.push(...nodes); },
        appendChild(node) { children.push(node); return node; },
        replaceChildren(...nodes) { children.length = 0; children.push(...nodes); },
        addEventListener(k,fn) { this.listeners[k]=fn; }
      };
    }
  };
  const pipeline = load(doc);
  const ui = new pipeline.UI({ employee: id => ({ id }), name: id => id, avatar: () => {}, focus: () => {} });
  const root = ui.create();
  ui.update(root, plan, new Map(), true);
  assert.equal(root._expanded, false);
  const list = root.children.find(c => c.className === 'pipeline-stages');
  assert.equal(list.hidden, true);
  const toggle=root.children[0].children.find(child=>child.className==='pipeline-toggle');toggle.listeners.click();
  assert.equal(list.hidden,false);ui.update(root,plan,new Map(),false);assert.equal(root._expanded,true);
  assert.equal(root.children.find(c=>c.className==='pipeline-stages').hidden,false);
});

test('pipeline steps only inspect; no step-scoped stop controls are built', () => {
  const doc={createElement:tag=>({tagName:tag,children:[],dataset:{},style:{},attributes:{},listeners:{},setAttribute(k,v){this.attributes[k]=v;},append(...v){this.children.push(...v);},appendChild(v){this.children.push(v);return v;},replaceChildren(...v){this.children=v;},addEventListener(k,fn){this.listeners[k]=fn;}})};
  const Pipeline=load(doc),inspects=[];
  const ui=new Pipeline.UI({employee:id=>({id}),name:e=>e.id,avatar(){},focus:id=>inspects.push(id)});
  const root=ui.create();ui.update(root,plan,new Map([['t-api',{status:'running'}],['t-page',{status:'pending'}]]),true);
  const all=node=>[node,...node.children.flatMap(all)];
  assert.equal(all(root).some(node=>node.className==='pipeline-stop'||node.className==='pipeline-node-controls'),false);
  root._refs.nodes.get('page').button.listeners.click();assert.deepEqual(inspects,['t-page']);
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
