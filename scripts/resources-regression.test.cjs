const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm'), assert = require('node:assert/strict'), { test } = require('node:test');
const source = fs.readFileSync(path.join(__dirname, '..', 'web/resources.js'), 'utf8');

function load() {
  const window = {}, timers = [];
  const document = { hidden: false, addEventListener() {}, querySelector: () => null, querySelectorAll: () => [] };
  vm.runInNewContext(source, { window, document, setTimeout: (fn, ms) => { timers.push({ fn, ms }); return timers.length; }, clearTimeout() {} });
  return { api: window.BotsTeamResources, timers, document };
}

test('aggregates concurrent Runs per Bot and keeps CPU unknown until every Run has a rate', () => {
  const { api } = load();
  const out = api.aggregate([
    { employee_id: 'a', rss_bytes: 100 * 1048576, cpu_percent: 12.4, processes: 2 },
    { employee_id: 'a', rss_bytes: 50 * 1048576, cpu_percent: 3, processes: 1 },
    { employee_id: 'b', rss_bytes: 2 * 1073741824, cpu_percent: null, processes: 1 },
    { employee_id: '', rss_bytes: 1 },
  ]);
  assert.equal(out.size, 2);
  assert.deepEqual({ ...out.get('a') }, { rss: 150 * 1048576, cpu: 15.4, cpuKnown: true, processes: 3, runs: 2 });
  assert.equal(out.get('b').cpuKnown, false);
  assert.equal(api.formatBytes(150 * 1048576), '150M');
  assert.equal(api.formatBytes(2 * 1073741824), '2.0G');
});

test('labels are plain text and nothing is fetched while no Bot runs', async () => {
  const { api, timers } = load();
  let fetched = 0;
  api.start(async () => { fetched++; return { ok: true, json: async () => ({ runs: [] }) }; }, () => false);
  await timers.shift().fn();
  assert.equal(fetched, 0, 'idle sidebar does not poll the server');
  assert.equal(timers[0].ms, 3000);
  assert.doesNotMatch(source, /innerHTML|insertAdjacentHTML/);
});

test('a running Bot row shows CPU and memory after a poll', async () => {
  const { api, timers, document } = load();
  const label = { textContent: '运行中', title: '', classList: { add(name) { this.added = name; } } };
  const row = { dataset: { botId: 'a' }, querySelector: () => label };
  document.querySelector = () => row;
  document.querySelectorAll = () => [row];
  api.start(async url => { assert.equal(url, '/api/resources'); return { ok: true, json: async () => ({ runs: [{ employee_id: 'a', rss_bytes: 312 * 1048576, cpu_percent: 12.2, processes: 3 }] }) }; }, () => false);
  await timers.shift().fn();
  assert.equal(label.textContent, '12% · 312M');
  assert.match(label.title, /3 个进程/);
  assert.equal(label.classList.added, 'is-resource');
});
