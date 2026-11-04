const fs = require('node:fs'), vm = require('node:vm'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');
const c = { window: {}, document: {} }; vm.createContext(c);
vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/workflows.js'), 'utf8'), c);
const W = c.window.BotsTeamWorkflows;
const step = (key, ...deps) => ({ key, employee_id: 'bot_' + key, title: key, instructions: 'do ' + key, depends_on: deps });

test('bot1 → (bot2 ∥ bot3) → bot4 lays out as three stages with parallel middle', () => {
  const model = W.layout([step('b1'), step('b2', 'b1'), step('b3', 'b1'), step('b4', 'b2', 'b3')]);
  assert.equal(JSON.stringify(model.columns.map(column => column.map(item => item.step.key))), JSON.stringify([['b1'], ['b2', 'b3'], ['b4']]));
  const p2 = model.pos.get('b2'), p3 = model.pos.get('b3'), p4 = model.pos.get('b4');
  assert.equal(p2.x, p3.x); assert.ok(p3.y > p2.y); assert.ok(p4.x > p2.x);
  assert.ok(model.width >= p4.x + 1 && model.height >= p3.y + 1);
});

test('steps without dependencies start together; malformed cycles never loop', () => {
  assert.equal(W.layout([step('a'), step('b')]).columns.length, 1);
  assert.equal(W.layout([step('a', 'b'), step('b', 'a')]).columns.flat().length, 2);
  assert.equal(W.MAX_STEPS, 8);
});


test('a stale list response cannot overwrite a workflow saved in the meantime', async () => {
  const flow = rev => ({ id: 'wf_1', name: 'Flow', description: 'when', revision: rev, steps: [step('a')] });
  let releaseGet;
  const api = async (url, options = {}) => {
    if (!options.method) { await new Promise(r => { releaseGet = r; }); return { ok: true, status: 200, json: async () => [flow(1)] }; }
    return { ok: true, status: 200, json: async () => ({ ...flow(2), name: options.body.name }) };
  };
  const m = new W.Manager({ api, language: () => 'en', employees: () => [{ id: 'bot_a', role: 'frontend' }], name: e => e.id, avatar: () => {} });
  m.list = [flow(1)]; m.select(flow(1), true); m.loaded = true;
  const loading = m.load();
  m.draft.name = 'Flow'; m.draft.description = 'changed';
  await m.save();
  releaseGet(); await loading;
  assert.equal(m.draft.revision, 2); assert.equal(m.dirty, false);
});
