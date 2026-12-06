const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const { test } = require('node:test');

class Node {
  constructor(tag) { this.tag = tag; this.children = []; this.hidden = false; this.listeners = {}; }
  appendChild(n) { this.children.push(n); return n; }
  replaceChildren(...n) { this.children = n; }
  addEventListener(name, fn) { this.listeners[name] = fn; }
  flatten() { return [this, ...this.children.flatMap(c => c.flatten ? c.flatten() : [])]; }
}

function load() {
  const window = {};
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/acp-switch.js'), 'utf8'), { window, document: { createElement: tag => new Node(tag) } });
  return window.BotsTeamACPSwitch;
}

const acp = { id: 'bot', provider_id: 'antigravity-acp' };
const status = { active_account: 'a1', accounts: [
  { id: 'a1', signed_in: true, email: 'one@example.com' },
  { id: 'a2', signed_in: true, email: 'two@example.com' },
  { id: 'a3', signed_in: false, name: 'Google 3' },
  { id: 'local', signed_in: true, email: 'ide@example.com' }] };

test('offered only for an Antigravity quota or rate-limit stop, never another failure or provider', () => {
  const S = load();
  assert.equal(S.applies({ code: 'rate_limit' }, acp), true);
  assert.equal(S.applies({ code: 'quota' }, acp), true);
  for (const code of ['authentication', 'permission', 'account_suspended', 'network', 'unknown']) assert.equal(S.applies({ code }, acp), false, code);
  assert.equal(S.applies({ code: 'quota' }, { provider_id: 'cpa' }), false);
  assert.equal(S.applies(null, acp), false);
  // Only other signed-in isolated accounts with a known address; never the IDE login.
  assert.equal(JSON.stringify(S.candidates(status).map(a => a.id)), '["a2"]');
  assert.equal(S.candidates(null).length, 0);
});

test('the card shows no account and no failure reason', () => {
  const S = load(), ui = S.create({ english: () => true, employee: () => acp, api: async () => ({ ok: true, json: async () => status }), notice() {} });
  const row = ui.row(() => {});
  return row.update(true, { empId: 'bot', piFailure: { code: 'quota' } }).then(() => {
    const all = row.el.flatten();
    assert.equal(all.some(n => /@|quota|rate limit|额度|限流/i.test(n.textContent || '')), false, all.map(n => n.textContent).join('|'));
    assert.deepEqual(all.filter(n => n.tag === 'button').map(n => n.textContent), ['Switch account and continue']);
  });
});

test('nothing happens until the user clicks; a click selects the account, then continues once with no note', async () => {
  const S = load(), calls = [], continued = [];
  const ui = S.create({
    english: () => true, employee: () => acp, project: () => ({ name: 'p', root: '/r' }), notice: (m, e) => calls.push(['notice', m, e]),
    api: async (url, opts) => {
      calls.push([url, opts?.body]);
      if (url === '/api/antigravity') return { ok: true, json: async () => status };
      return { ok: true, json: async () => ({ ...status, active_account: opts.body.id }) };
    },
  });
  const row = ui.row(async note => { continued.push(note); });
  assert.equal(await row.update(true, { empId: 'bot', piFailure: { code: 'quota' } }), true);
  assert.deepEqual(calls, [['/api/antigravity', undefined]], 'showing the row never writes');
  const button = row.el.flatten().find(n => n.tag === 'button');
  assert.equal(button.textContent, 'Switch account and continue');
  await button.listeners.click({ stopPropagation() {} });
  assert.equal(JSON.stringify(calls[1]), JSON.stringify(['/api/antigravity/accounts/select', { id: 'a2' }]));
  assert.equal(continued.length, 1);
  assert.match(continued[0], /check the current project structure/);
  assert.doesNotMatch(continued[0], /@|quota|rate limit|account/i);
  // Not offered for other failures, and hidden on remote clients (local-only API).
  assert.equal(await row.update(true, { empId: 'bot', piFailure: { code: 'authentication' } }), false);
  const remote = S.create({ english: () => true, employee: () => acp, project: () => null, notice() {}, api: async () => ({ ok: false, json: async () => ({}) }) }).row(async () => {});
  assert.equal(await remote.update(true, { empId: 'bot', piFailure: { code: 'rate_limit' } }), false);
});

test('a failed switch never continues', async () => {
  const S = load(), continued = [], notices = [];
  const ui = S.create({ english: () => true, employee: () => acp, project: () => null, notice: m => notices.push(m),
    api: async url => url === '/api/antigravity' ? { ok: true, json: async () => status } : { ok: false, status: 409, json: async () => ({ error: 'busy' }) } });
  const row = ui.row(async n => continued.push(n));
  await row.update(true, { empId: 'bot', piFailure: { code: 'rate_limit' } });
  await row.el.flatten().find(n => n.tag === 'button').listeners.click({ stopPropagation() {} });
  assert.equal(continued.length, 0);
  assert.match(notices[0], /busy/);
});
