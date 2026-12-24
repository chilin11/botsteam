// Antigravity subscription quota card and pool tags (web/provider-antigravity.js).
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const { test } = require('node:test');

class Node {
  constructor(tag) { this.tag = tag; this.dataset = {}; this.children = []; this.style = {}; this.attrs = {}; }
  replaceChildren() { this.children = []; }
  appendChild(node) { this.children.push(node); }
  append(...nodes) { this.children.push(...nodes); }
  setAttribute(name, value) { this.attrs[name] = value; }
  addEventListener(name, fn) { this[name] = fn; }
  flatten() { return [this, ...this.children.flatMap(c => c.flatten())]; }
}

const HOUR = 3600e3, iso = ms => new Date(Date.now() + ms).toISOString();
const okQuota = (extra = {}) => ({
  status: 'ok', version: '1.5.22', checked_at: iso(-3 * 60e3), last_attempt_at: iso(-3 * 60e3),
  groups: [
    { name: 'Gemini Models', buckets: [
      { id: 'g5', window: '5h', window_mins: 300, remaining_percent: 82.6, resets_at: iso(2 * HOUR + 10 * 60e3) },
      { id: 'gw', window: 'weekly', window_mins: 10080, remaining_percent: 43, resets_at: iso(3 * 24 * HOUR) }] },
    { name: 'Claude and GPT models', buckets: [
      { id: 'c5', window: '5h', window_mins: 300, remaining_percent: 0, disabled: true },
      { id: 'cw', window: 'weekly', window_mins: 10080, remaining_percent: 0, resets_at: iso(26 * HOUR) }] }],
  ...extra,
});

function panel(extra = {}, json = () => assert.fail('rendering must not query quota')) {
  const ctx = { window: {}, document: { createElement: tag => new Node(tag) }, confirm: () => true, setTimeout() {}, clearTimeout() {} };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/provider-antigravity.js'), 'utf8'), ctx);
  const box = new Node();
  const info = { installed: true, supported: true, signed_in: true, version: '1.5.22', active_account: 'work',
    accounts: [{ id: 'work', name: 'Work', email: 'w@example.com', signed_in: true }], ...extra };
  const calls = [];
  const c = { ...ctx.window.BotsTeamProviderAntigravity.methods, antigravityInfo: info, antigravityPanel: { busy: '' },
    el: () => box, text: (_zh, en) => en,
    json: async (url, opts) => { calls.push([url, opts]); return json(url, opts, c); },
    load() { return this.loadAntigravity(); } };
  c.renderAntigravity();
  const all = () => box.flatten();
  return { c, box, calls, all,
    card: () => all().find(n => (n.className || '').split(' ')[0] === 'antigravity-quota'),
    texts: () => all().map(n => n.textContent).filter(Boolean),
    byText: text => all().find(n => n.textContent === text),
    refresh: () => all().find(n => (n.className || '').includes('antigravity-quota-refresh')) };
}

test('normal groups: bars, remaining percent, relative reset and paused 5h window with weekly recovery', () => {
  const f = panel({ quota: okQuota(), models: [{ id: 'gemini' }] });
  const order = f.box.children.map(n => n.className.split(' ')[0]);
  const pool = order.indexOf('antigravity-pool'), quota = order.indexOf('antigravity-quota'), models = order.indexOf('subscription-models');
  assert.ok(pool >= 0 && quota > pool && models > quota, order.join(','));
  assert.equal(order[pool + 1], 'subscription-actions', 'actions still follow the pool');
  const fills = f.all().filter(n => n.className === 'antigravity-quota-fill');
  assert.deepEqual(fills.map(n => n.style.width), ['82%', '43%', '0%', '0%']);
  assert.deepEqual(fills.map(n => n.dataset.level), ['high', 'medium', 'empty', 'low']);
  assert.ok(f.byText('82% left') && f.byText('43% left') && f.byText('Paused'));
  assert.ok(f.byText('Resets in 2 h 10 min'));
  assert.ok(f.texts().some(t => t.startsWith('Resets in 3 d')));
  const paused = f.all().find(n => n.className === 'antigravity-quota-meta is-paused');
  assert.match(paused.textContent, /^Weekly quota used up \(5-hour window paused\) · resumes with the weekly reset in 1 d 2 h/);
  assert.ok(f.texts().some(t => t === 'Updated 3 min ago'));
  assert.equal(f.refresh().textContent, 'Refresh quota');
  assert.equal(f.refresh().disabled, false);
  assert.equal(f.calls.length, 0, 'showing the cache never probes');
});

test('enterprise single group without resets_at shows no countdown; disabled without weekly time shows no recovery', () => {
  const f = panel({ quota: okQuota({ groups: [
    { name: 'All Models', buckets: [{ id: 'all', name: 'All Models', remaining_percent: 76 }] },
    { name: 'Other', buckets: [{ id: 'x5', window: '5h', remaining_percent: 0, disabled: true }] }] }) });
  assert.ok(f.byText('76% left'));
  assert.ok(!f.texts().some(t => /^Resets in/.test(t)), 'no countdown without resets_at');
  assert.equal(f.all().find(n => n.className === 'antigravity-quota-meta is-paused').textContent, 'Weekly quota used up (5-hour window paused)');
  assert.equal(f.all().find(n => n.className === 'antigravity-pool-quota').textContent, 'All models 76% ｜ Other 5h paused');
});

test('pool rows show compact cached tags only for accounts with a successful cache', () => {
  const f = panel({ quota: okQuota(), accounts: [
    { id: 'work', name: 'Work', email: 'w@example.com', signed_in: true, quota: okQuota() },
    { id: 'p2', name: 'Two', email: 't@example.com', signed_in: true },
    { id: 'p3', name: 'Three', email: 'x@example.com', signed_in: true, quota: { status: 'error', reason_code: 'probe_failed', checked_at: '0001-01-01T00:00:00Z', last_attempt_at: iso(0) } },
    { id: 'p4', name: 'Four', email: 'y@example.com', signed_in: true, quota: okQuota({ last_error: { status: 'error', reason_code: 'timeout', message: 'x' } }) }] });
  const tags = f.all().filter(n => (n.className || '').startsWith('antigravity-pool-quota'));
  assert.deepEqual(tags.map(n => n.textContent), ['Gemini 5h 82% · wk 43% ｜ Claude/GPT 5h paused · wk 0%', 'Gemini 5h 82% · wk 43% ｜ Claude/GPT 5h paused · wk 0%']);
  assert.deepEqual(tags.map(n => n.className), ['antigravity-pool-quota', 'antigravity-pool-quota is-stale']);
  const rows = f.all().filter(n => n.className?.startsWith('antigravity-pool-row'));
  assert.equal(rows.length, 4);
  for (const row of rows.slice(1, 3)) assert.ok(!row.flatten().some(n => n.className?.startsWith('antigravity-pool-quota')), 'no placeholder');
  assert.ok(f.byText('Switch') && f.byText('Switch').disabled === false, 'quota never blocks switching');
});

test('intro states that tokens are not read and quota comes from the official agy CLI', () => {
  const f = panel();
  assert.ok(f.texts().some(t => t.includes('BotsTeam does not read or parse account tokens; quota is reported locally by the official agy CLI.')));
  assert.ok(!f.texts().some(t => /does not read account tokens or check quotas/.test(t)));
  assert.ok(f.texts().some(t => t.startsWith('No quota data yet')));
  assert.ok(f.byText('Not checked yet'));
});

test('refresh posts once with the account header, applies the result and ignores repeated clicks; Run does not lock it', async () => {
  let release;
  const f = panel({ running: true }, (url, opts) => new Promise(resolve => { release = () => resolve({ account_id: 'work', quota: okQuota() }); }));
  assert.equal(f.refresh().disabled, false, 'a Run in progress still allows refreshing');
  const pending = f.refresh().click();
  assert.equal(f.refresh().textContent, 'Refreshing…');
  assert.equal(f.refresh().disabled, true);
  f.c.antigravityRefreshQuota(f.c.antigravityPanel, 'work');
  assert.equal(f.calls.length, 1, 'no duplicate request');
  assert.equal(f.calls[0][0], '/api/antigravity/quota');
  assert.equal(f.calls[0][1].method, 'POST');
  assert.deepEqual({ ...f.calls[0][1].headers }, { 'X-BotsTeam-ACP-Account': 'work' });
  assert.deepEqual({ ...f.calls[0][1].body }, { force: true });
  release(); await pending;
  assert.equal(f.c.antigravityInfo.quota.status, 'ok');
  assert.equal(f.c.antigravityInfo.accounts[0].quota.status, 'ok');
  assert.ok(f.byText('82% left'));
  assert.equal(f.refresh().disabled, false);
  assert.equal(f.calls.length, 1);
});

test('manual ACP retry is scoped to a failed CLI check, never repeated automatically', async () => {
  const stale = okQuota({ last_error: { reason_code: 'timeout' } });
  const f = panel({ running: true, quota: stale, acp_quota_retry: true }, () => ({ account_id: 'work', quota: okQuota({last_via_acp: true}) }));
  assert.equal(f.calls.length, 0);
  const pending = f.byText('Check via ACP').click();
  assert.equal(f.refresh().textContent, 'Checking via ACP…');
  assert.ok(f.byText('82% left'));
  assert.equal(f.byText('Check via ACP').disabled, true);
  await pending;
  assert.equal(f.calls.length, 1);
  assert.equal(f.calls[0][1].headers['X-BotsTeam-ACP-Account'], 'work');
  assert.deepEqual({...f.calls[0][1].body}, {force:true, via_acp:true});
  assert.equal(f.byText('Check via ACP'), undefined);
  for (const info of [{}, {active_account:'local', acp_quota_retry:true}, {acp_quota_retry:true, quota:okQuota()}, {acp_quota_retry:true, quota:{...stale,last_via_acp:true}}]) {
    assert.equal(panel({quota:stale,...info}).byText('Check via ACP'), undefined);
  }
});

test('loading and polling the status never posts a quota refresh', async () => {
  const f = panel({ running: true }, url => ({ installed: true, supported: true, active_account: 'work', running: true, quota: okQuota() }));
  await f.c.loadAntigravity();
  await f.c.loadAntigravity();
  assert.deepEqual(f.calls.map(c => [c[0], c[1]?.method]), [['/api/antigravity', undefined], ['/api/antigravity', undefined]]);
});

test('sign-in and account maintenance disable refresh', () => {
  for (const extra of [{ login: { state: 'running' } }, { account_maintenance: true }]) {
    const f = panel({ quota: okQuota(), ...extra });
    assert.equal(f.refresh().disabled, true, JSON.stringify(extra));
    assert.ok(f.refresh().title);
  }
});

test('failed refresh with old cache keeps greyed data with a retry', async () => {
  const f = panel({ quota: okQuota() }, (url, opts, c) => {
    if (opts?.method === 'POST') throw new Error('busy');
    return c.antigravityInfo;
  });
  await f.refresh().click();
  assert.equal(f.card().className, 'antigravity-quota is-stale');
  assert.ok(f.texts().some(t => /^Last data · refresh failed · Updated/.test(t)));
  const note = f.all().find(n => n.className === 'antigravity-quota-note is-stale');
  assert.equal(note.children[0].textContent, 'Last data · refresh failed: busy');
  assert.ok(f.byText('82% left'), 'old data stays');
  const retry = f.byText('Retry');
  assert.equal(retry.disabled, false);
});

test('backend last_error on a cached ok snapshot is shown as stale with a localized reason', () => {
  const f = panel({ quota: okQuota({ last_error: { status: 'error', reason_code: 'probe_failed', message: 'Antigravity could not report subscription quota.' } }) });
  assert.equal(f.card().className, 'antigravity-quota is-stale');
  assert.ok(f.texts().includes('Last data · refresh failed: Antigravity did not report the subscription quota. Try again later.'));
  assert.ok(f.byText('Retry'));
});

test('runtime_too_old after an ok cache keeps the cache and asks to update', async () => {
  const f = panel({ quota: okQuota() }, () => ({ account_id: 'work', quota: { status: 'unsupported', reason_code: 'runtime_too_old', last_attempt_at: iso(0), checked_at: iso(0) } }));
  await f.refresh().click();
  assert.equal(f.c.antigravityInfo.quota.status, 'ok', 'cache not overwritten');
  assert.equal(f.card().className, 'antigravity-quota is-stale');
  assert.ok(f.texts().some(t => t.startsWith('Checking subscription quota needs Antigravity 1.5.22 or newer')));
});

test('old runtime version: upgrade prompt and refresh disabled without posting', () => {
  const f = panel({ version: '1.5.21' });
  assert.ok(f.texts().includes('Checking subscription quota needs Antigravity 1.5.22 or newer (now 1.5.21); click Update.'));
  assert.equal(f.refresh().disabled, true);
  assert.ok(!f.byText('Retry'));
  assert.ok(!f.texts().some(t => t.startsWith('No quota data yet')));
});

test('error states without a cache: not_signed_in hint, probe_failed with retry, response for another account dropped', async () => {
  const signedOut = panel({ quota: { status: 'unavailable', reason_code: 'not_signed_in', checked_at: '0001-01-01T00:00:00Z', last_attempt_at: iso(-60e3) } });
  assert.ok(signedOut.texts().includes('Sign in to this Google account first, then check its quota.'));
  assert.ok(signedOut.texts().some(t => /^Last tried 1 min ago/.test(t)));
  const failed = panel({ quota: { status: 'error', reason_code: 'probe_failed', last_attempt_at: iso(0) } });
  const note = failed.all().find(n => n.className === 'antigravity-quota-note subscription-login-error');
  assert.equal(note.children[0].textContent, 'Antigravity did not report the subscription quota. Try again later.');
  assert.ok(failed.byText('Retry'));
  const switched = panel({}, () => ({ account_id: 'other', quota: okQuota() }));
  await switched.refresh().click();
  assert.equal(switched.c.antigravityInfo.quota, undefined);
});

// Review task_147a085b7f3dad28 #2: a refresh failure kept in the panel must not outlive a later
// account/runtime action whose reloaded status is authoritative.
for (const [name, failWith, buttonText, after, expect] of [
  ['check sign-in and models', 'error', 'Check sign-in and models',
    s => ({ ...s, quota: okQuota({ checked_at: iso(-1000), last_attempt_at: iso(-1000) }) }),
    f => { assert.equal(f.card().className, 'antigravity-quota'); assert.ok(f.texts().includes('Updated just now')); assert.ok(f.byText('82% left')); }],
  ['update agy after runtime_too_old', 'too_old', 'Update',
    s => ({ ...s, version: '1.5.23' }),
    f => { assert.equal(f.card().className, 'antigravity-quota'); assert.ok(!f.texts().some(t => /needs Antigravity 1\.5\.22/.test(t))); assert.equal(f.refresh().disabled, false); }],
  ['sign out', 'error', 'Sign out of this account',
    s => ({ ...s, signed_in: false, quota: undefined, accounts: [{ id: 'work', name: 'Work', signed_in: false }] }),
    f => { assert.equal(f.card().className, 'antigravity-quota'); assert.ok(f.byText('Not checked yet')); assert.ok(f.texts().some(t => t.startsWith('No quota data yet'))); }],
]) test(`a failed quota refresh does not stick after ${name}`, async () => {
  let state;
  const posts = [];
  const f = panel({ quota: okQuota() }, (url, opts, c) => {
    if (opts?.method !== 'POST') return state;
    posts.push(url);
    if (url === '/api/antigravity/quota') {
      if (failWith === 'error') throw new Error('quota probe broke');
      return { account_id: 'work', quota: { status: 'unsupported', reason_code: 'runtime_too_old', last_attempt_at: iso(0), checked_at: iso(0) } };
    }
    state = after(state);
    return {};
  });
  state = f.c.antigravityInfo;
  await f.refresh().click();
  assert.ok(f.c.antigravityPanel.quotaFailure, 'the failure is shown first');
  assert.equal(f.card().className, 'antigravity-quota is-stale');
  await f.byText(buttonText).click();
  assert.equal(posts.length, 2, posts.join());
  assert.equal(f.c.antigravityPanel.quotaFailure, null);
  assert.ok(!f.texts().some(t => /refresh failed|quota probe broke/.test(t)), f.texts().join('\n'));
  assert.ok(!f.byText('Retry'));
  expect(f);
});

test('quota text is rendered as text, never markup', () => {
  const evil = '<img src=x onerror=alert(1)>';
  const f = panel({ quota: okQuota({ groups: [{ name: evil, buckets: [{ id: evil, name: evil, remaining_percent: 50, description: evil }] }] }) });
  const src = fs.readFileSync(path.join(__dirname, '../web/provider-antigravity.js'), 'utf8');
  assert.ok(!/innerHTML|insertAdjacentHTML|outerHTML/.test(src), 'DOM built with textContent only');
  assert.ok(f.byText(evil), 'shown literally');
  assert.ok(f.all().some(n => n.tag === 'span' && n.textContent === `${evil} 50%`));
});

test('quota styles use theme tokens for light and dark themes', () => {
  const css = fs.readFileSync(path.join(__dirname, '../web/provider-wizard.css'), 'utf8');
  const rules = css.split('\n').filter(line => line.startsWith('.antigravity-quota') || line.startsWith('.antigravity-pool-quota'));
  assert.ok(rules.length >= 10);
  for (const rule of rules) assert.ok(!/#[0-9a-f]{3,8}\b|rgb\(/i.test(rule), rule);
});

test('a legacy isolated profile shows the official CLI alternative without offering a probe', () => {
  const f = panel({ native_quota: false, quota: okQuota() });
  assert.ok(f.card());
  assert.equal(f.refresh(), undefined);
  assert.ok(f.texts().some(t => t.includes('Use agy usage in the official Antigravity CLI with the same account.')));
  assert.deepEqual(f.calls, []);
});

test('a legacy profile kept after upgrade offers a new official login, not its cached quota', () => {
  const f = panel({ native_quota: false, native_quota_new_accounts: true, quota: okQuota() });
  assert.equal(f.refresh(), undefined);
  assert.ok(f.texts().some(t => t.includes('You can use the same Google account.')));
  assert.ok(!f.card().flatten().some(n => n.textContent?.includes('82% left')));
  assert.deepEqual(f.calls, []);
});

test('fixed failure reasons have their own text and keep Retry', async () => {
  for (const [reason_code, text] of [['network', /could not reach Google/], ['no_metered_quota', /no metered quota/], ['unexpected_output', /does not recognize the quota format/]]) {
    const f = panel({ quota: { status: 'error', reason_code, message: 'fallback', last_attempt_at: iso(0) } });
    assert.ok(f.texts().some(t => text.test(t)), reason_code);
    assert.ok(f.byText('Retry'), reason_code);
  }
});

test('Windows exposes the verified compatible installer version without changing a profile on render', () => {
  const f = panel({ compatible_runtime: '1.5.25', version: '1.5.27' });
  assert.ok(f.byText('Install compatible build 1.5.25'));
  assert.deepEqual(f.calls, []);
});

test('explicit sign-out clears both quota views instead of keeping an earlier identity', async () => {
  const f = panel({ quota: okQuota() }, () => ({ account_id: 'work', quota: { status: 'unavailable', reason_code: 'not_signed_in' } }));
  await f.refresh().click();
  assert.equal(f.c.antigravityInfo.quota.reason_code, 'not_signed_in');
  assert.equal(f.c.antigravityInfo.accounts[0].quota.reason_code, 'not_signed_in');
  assert.ok(!f.byText('82% left'));
});

test('non-ok refresh with cached quota updates acp_quota_retry and disabled weekly bucket uses generic paused text', async () => {
  const f = panel({ quota: okQuota(), acp_quota_retry: true }, () => ({
    account_id: 'work', acp_quota_retry: false, quota: { status: 'error', reason_code: 'native_profile_required', message: 'relink' },
  }));
  await f.refresh().click();
  assert.equal(f.c.antigravityInfo.acp_quota_retry, false);
  assert.equal(f.byText('Check via ACP'), undefined);

  const wk = panel({ quota: okQuota({ groups: [{ name: 'All Models', buckets: [{ id: 'w', window: 'weekly', remaining_percent: 0, disabled: true }] }] }) });
  assert.equal(wk.all().find(n => n.className === 'antigravity-quota-meta is-paused').textContent, 'Quota window paused');
});
