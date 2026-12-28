'use strict';
// Run: node --test scripts/quota-reset.test.cjs
// The Loop quota wait: phase waiting_quota_reset and event loop_reset_wait in every view.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
const web = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');
class Element {
  constructor(tag) { this.tagName = tag; this.children = []; this.dataset = {}; this.style = {}; this.attrs = {}; this.className = ''; this.hidden = false; this.classList = { toggle() {} }; }
  set textContent(text) { this.text = String(text); this.children = []; }
  get textContent() { return (this.text || '') + this.children.map(child => child.textContent).join(' '); }
  append(...nodes) { this.children.push(...nodes); }
  appendChild(node) { this.children.push(node); return node; }
  insertBefore(node, before) { const at = this.children.indexOf(before); this.children.splice(at < 0 ? this.children.length : at, 0, node); }
  replaceChildren(...nodes) { this.children = nodes; }
  setAttribute(key, value) { this.attrs[key] = value; } removeAttribute() {} addEventListener() {} remove() {}
}
function load() {
  const window = {}, context = vm.createContext({ window, document: { createElement: tag => new Element(tag), addEventListener() {} }, sessionStorage: { getItem: () => null } });
  for (const file of ['dom.js', 'quota-reset.js', 'activity.js', 'messages.js', 'pipeline.js', 'team-block.js', 'turn-usage.js', 'i18n.js', 'loops.js']) vm.runInContext(web(file), context);
  return window;
}
const at = new Date(2030, 0, 2, 14, 32).getTime(), sameDay = new Date(2030, 0, 2, 9, 0).getTime(), dayBefore = new Date(2030, 0, 1, 23, 0).getTime();
const task = { id: 'loop', title: 'Loop', mode: 'direct', status: 'running', created_at: '2026-01-01T00:00:00Z' };
const ev = (id, type, run, data) => ({ id, type, run_id: run, task_id: 'loop', created_at: `2026-01-01T00:00:0${id}Z`, payload: typeof data === 'string' ? data : JSON.stringify(data) });
const wait = (code = 'quota') => ({ code, reset_seconds: 1200, resume_at: new Date(at).toISOString() });
const limited = code => [ev(1, 'run_starting', 'r1', ''), ev(2, 'loop_round', 'r1', { round: 2, max_rounds: 5 }), ev(3, 'text_delta', 'r1', 'Partial work'), ev(4, 'tool_execution_start', 'r1', { toolCallId: 'c', toolName: 'bash' }), ev(5, 'loop_reset_wait', 'r1', wait(code)), ev(6, 'task_phase', 'r1', { phase: 'waiting_quota_reset' })];

test('the wait label names the cause, an absolute resume time and that it can be stopped', () => {
  const Q = load().BotsTeamQuotaReset;
  assert.equal(Q.label(Q.parse(wait()), false, sameDay), '等待额度重置后继续 · 预计 14:32 恢复 · 可随时停止');
  assert.equal(Q.label(Q.parse(wait('rate_limit')), true, sameDay), 'Waiting for the rate limit to reset · resumes around 14:32 · stop anytime');
  assert.match(Q.label(Q.parse(wait()), false, dayBefore), /预计 1\/2 14:32 恢复/, 'another day shows its date');
  assert.equal(Q.label(null, false), '等待额度重置后继续 · 可随时停止');
  for (const bad of [null, {}, { ...wait(), code: '<b>' }, { ...wait(), reset_seconds: 0 }, { ...wait(), resume_at: 'soon' }]) assert.equal(Q.parse(bad), null);
});

test('chat status: one waiting line for the limited Run, replay-safe, gone after resume or stop', () => {
  for (const [code, zh, en] of [['quota', /^Loop 2\/5 · 等待额度重置后继续 · 预计 .*14:32 恢复 · 可随时停止$/, /^Loop 2\/5 · Waiting for quota reset · resumes around .*14:32 · stop anytime$/], ['rate_limit', /等待限流解除后继续/, /Waiting for the rate limit to reset/]]) {
    const window = load(), P = window.BotsTeamMessageProjection, p = new P();
    for (const event of limited(code)) { p.ingest(event); p.ingest(event); }
    const rows = p.project([task]).filter(row => row.kind === 'reply'); assert.equal(rows.length, 1); assert.equal(rows[0].activity.kind, 'waiting_quota_reset');
    const UI = Object.values(window).concat(Object.values(P)).find(value => typeof value === 'function' && value.prototype?.renderExpired);
    const ref = { card: new Element('article'), authorInfo: new Element('div'), typingCursor: new Element('span'), lastActivityLabel: new Element('span') }, ui = new UI();
    ui.update(ref, rows[0], false); assert.match(ref.presenceLabel.textContent, zh); assert.equal(ref.presence.dataset.busy, 'false');
    ui.update(ref, rows[0], true); assert.match(ref.presenceLabel.textContent, en); assert.doesNotMatch(ref.presenceLabel.textContent, /waiting_quota_reset|loop_reset_wait/);
    assert.equal(p.project([{ ...task, status: 'cancelled' }]).at(-1).activity, null, 'stopping ends the wait');
    p.ingest(ev(7, 'run_starting', 'r2', ''));
    const [first, second] = p.project([{ ...task, phase: 'waiting_quota_reset' }]).filter(row => row.kind === 'reply');
    assert.equal(first.activity, null); assert.equal(second.activity.kind, 'starting', 'the next Run wins over a stale task phase');
    ui.update(ref, first, false); assert.match(ref.presenceLabel.textContent, /已达限额，重置后已继续/);
  }
});

test('a snapshot phase without its event, the inspector, pipeline and team row are localized too', () => {
  const window = load(), p = new window.BotsTeamMessageProjection(), waiting = { ...task, phase: 'waiting_quota_reset' };
  assert.equal(p.project([waiting]).at(-1).activity.kind, 'waiting_quota_reset');
  const box = new Element('div'); new window.BotsTeamActivity.Projection().render(box, 'loop', 'r1', { live: true, status: 'running', phase: 'waiting_quota_reset', english: false }); assert.match(box.textContent, /等待额度重置后继续/);
  const view = english => window.BotsTeamPipeline.view({ tasks: [{ key: 'a', task_id: 'loop', title: 'T' }] }, new Map([['loop', waiting]]), id => id, english).nodes.get('a').label;
  assert.equal(view(false), '等待额度重置'); assert.equal(view(true), 'Waiting for quota reset');
  assert.match(web('i18n.js'), /phase_waiting_quota_reset: \["等待额度重置后继续", "Waiting for quota reset"\]/);
  assert.match(web('team-block.js'), /run\?\.phase === "waiting_quota_reset"/); assert.match(web('workbench.js'), /phase === "waiting_quota_reset"/);
  const html = web('index.html'); assert.ok(html.indexOf('src="quota-reset.js"') > html.indexOf('src="dom.js"') && html.indexOf('src="quota-reset.js"') < html.indexOf('src="messages.js"'));
});

test('Loop plans show the wait as a status with its time instead of a raw English error', () => {
  const window = load(), render = (patch, english) => { const node = new Element('article'); window.BotsTeamLoops.Manager.prototype.renderJob.call({ text: (zh, en) => english ? en : zh, o: { language: () => english ? 'en' : 'zh', employees: () => [] }, targetReady: () => true, fresh: true }, node, { id: 'l', title: 'Plan', goal: 'g', mode: 'interval', interval_seconds: 300, runs: 1, status: 'active', next_run_at: new Date(at).toISOString(), last_error: `Waiting for quota reset (1200s); next iteration at ${new Date(at).toISOString()}.`, ...patch }); return node.textContent; };
  const zh = render({}, false); assert.match(zh, /等待额度重置/); assert.match(zh, /预计 .*14:32 恢复 · 可随时停止/); assert.doesNotMatch(zh, /Waiting for|next iteration/);
  assert.match(render({}, true), /Waiting for quota reset · resumes around .*14:32 · stop anytime/);
  const running = render({ current_task_id: 't' }, false); assert.match(running, /正在执行/); assert.doesNotMatch(running, /等待额度|Waiting for/, 'the next iteration already started');
  assert.match(render({ last_error: 'Custom diagnostic' }, false), /Custom diagnostic/);
});
