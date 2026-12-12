const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const { test } = require('node:test');

class Node {
  constructor(tag) { this.tag = tag; this.dataset = {}; this.children = []; }
  replaceChildren() { this.children = []; }
  appendChild(node) { this.children.push(node); }
  append(...nodes) { this.children.push(...nodes); }
  addEventListener(name, fn) { this[name] = fn; }
  flatten() { return [this, ...this.children.flatMap(c => c.flatten())]; }
}

test('ACP describes the automatic browser and exposes no browser toggle', () => {
  const ctx = { window: {}, document: { createElement: () => new Node() }, clearTimeout() {} };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/provider-antigravity.js'), 'utf8'), ctx);
  const box = new Node();
  const controller = {
    ...ctx.window.BotsTeamProviderAntigravity.methods,
    antigravityInfo: { supported: true, installed: true, signed_in: true, headless_browser_error: 'Chrome missing' },
    antigravityPanel: {}, el: () => box, text: (_zh, en) => en,
    json() { assert.fail('rendering must not provision anything'); },
  };
  controller.renderAntigravity();
  const nodes = box.flatten();
  assert.ok(nodes.some(n => n.textContent?.startsWith('Headless browsing is automatic only for Antigravity ACP models')));
  assert.ok(nodes.some(n => n.textContent === 'Chrome missing'));
  assert.ok(!nodes.some(n => n.type === 'button' && /headless/i.test(n.textContent)));
});

test('ACP shell receipts stop the spinner without inventing success', () => {
  const ctx = { window: {} };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/activity.js'), 'utf8'), ctx);
  const {merge, describe} = ctx.window.BotsTeamActivity;
  const make = (type, data) => ({type, task_id:'t', run_id:'r', payload:JSON.stringify({toolName:'bash', toolCallId:'c', ...data})});
  const start = merge(null, make('tool_execution_start', {args:{command:'printf ok'}}));
  assert.equal(describe(start, true).outcome, 'Running');
  for (const [receipt, label] of [[{exitCode:0},'Succeeded · exit 0'], [{exitCode:128},'Failed · exit 128'], [{outcomeUnconfirmed:true},'Outcome unconfirmed']]) {
    const end = merge(start, make('tool_execution_end', receipt));
    const view = describe(end, true, 'running');
    assert.equal(view.outcome, label);
    assert.equal(view.active, false);
    assert.equal(view.subject, 'printf ok');
    assert.equal(merge(end, make('tool_execution_start', {})), end);
  }
});

function accountPanel(json, extra = {}) {
  const ctx = { window: {}, document: { createElement: tag => new Node(tag) }, confirm: () => true, setTimeout() {}, clearTimeout() {} };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/provider-antigravity.js'), 'utf8'), ctx);
  const box = new Node();
  const info = { installed: true, supported: true, active_account: 'local', accounts: [{id:'local',name:'Local'}, {id:'work',name:'Work'}], ...extra };
  const c = { ...ctx.window.BotsTeamProviderAntigravity.methods, antigravityInfo: info, antigravityPanel: {},
    el: () => box, text: (_zh, en) => en, json, load() { return this.loadAntigravity(); } };
  c.renderAntigravity();
  return { c, box, info, byTag: tag => box.flatten().find(n => n.tag === tag), byText: text => box.flatten().find(n => n.textContent === text) };
}

test('ACP pool: one-click Google sign-in adds an account, rows switch and delete, no IDE row', async () => {
  const writes = [];
  let active = 'local';
  const {byText, info, box} = accountPanel((url, opts) => {
    if (opts?.method === 'POST') {
      writes.push([url, JSON.parse(JSON.stringify(opts.body))]);
      if (opts.body.id && url.endsWith('/select')) active = opts.body.id;
    }
    return { ...info, active_account: active };
  }, { accounts: [{id:'work', name:'Google 1', isolated:true, signed_in:true, email:'a@example.com'}], needs_account: true });
  // No shared IDE account, no name input, no select.
  assert.ok(!box.flatten().some(n => /Daily IDE sign-in|shared with IDE|not isolated/.test(n.textContent || '')));
  assert.ok(!box.flatten().some(n => (n.tag === 'input' && n.type !== 'checkbox') || n.tag === 'select'), 'no typed account name');
  assert.ok(byText('a@example.com'));
  // Needing an account hides sign-in/check for the shared login.
  assert.ok(!byText('Sign in with Google') && !byText('Check sign-in and models'));
  const add = byText('+ Add Google account');
  assert.equal(add.disabled, false);
  // Adding an account sits with the sign-in actions, directly after the pool and before the usage rules.
  const order = box.children.map(n => n.className);
  const pool = order.indexOf('antigravity-pool'), actions = order.indexOf('subscription-actions'), rules = order.indexOf('subscription-warning');
  assert.ok(pool >= 0 && actions === pool + 1 && rules > actions, order.join(','));
  assert.ok(box.children[actions].children.includes(add));
  await add.click();
  await byText('Switch').click();
  await byText('Delete').click();
  assert.deepEqual(writes, [['/api/antigravity/accounts/new', {}], ['/api/antigravity/accounts/select', {id:'work'}], ['/api/antigravity/accounts/delete', {id:'work'}]]);
});

test('ACP account selection is a next-run setting, not account maintenance', async () => {
  const writes = [];
  let active = 'a';
  const f = accountPanel((url, opts) => {
    if (opts?.method === 'POST') { writes.push(url); active = opts.body.id; }
    return {...f.info, active_account:active};
  }, {running:true, active_account:'a', signed_in:true, accounts:[{id:'a',name:'A'}, {id:'b',name:'B',signed_in:true}]});
  assert.equal(f.byText('Switch').disabled, false);
  for (const label of ['Delete', '+ Add Google account', 'Check sign-in and models', 'Sign out of this account', 'Sign in again to this account', 'Update', 'Remove runtime']) {
    assert.equal(f.byText(label).disabled, true, label);
  }
  assert.ok(f.byText('Running tasks keep their original account. Switching applies to new runs.'));
  await f.byText('Switch').click();
  assert.deepEqual(writes, ['/api/antigravity/accounts/select']);
  assert.equal(f.c.antigravityInfo.active_account, 'b');
  assert.ok(f.byText('Default account'));
  const maintenance = accountPanel(() => ({}), {...f.info, account_maintenance:true});
  assert.equal(maintenance.byText('Switch').disabled, true);
});

test('ACP pool shows each account\'s Google identity or sign-in state', () => {
  const {byText} = accountPanel(() => ({}), { active_account: 'work', accounts: [
    {id:'work', name:'Google 1', isolated:true, signed_in:true, email:'b@example.com'},
    {id:'a-x', name:'Google 2', isolated:true, signed_in:false},
    {id:'a-y', name:'Google 3', isolated:true}] });
  assert.ok(byText('b@example.com'));
  assert.ok(byText('Google 2') && byText('Not signed in'));
  assert.ok(byText('Not signed in or checked yet'));
  assert.ok(byText('Default account'));
});

for (const [action, label, extra] of [
  ['login', 'Sign in with Google', {}], ['refresh', 'Check sign-in and models', {}],
  ['logout', 'Sign out of this account', {signed_in:true}],
  ['login/cancel', 'Cancel sign-in', {login:{state:'running'}}], ['clear-suspension', 'Appeal succeeded — clear', {suspended:{}}],
]) test(`ACP ${action} is bound to the rendered account and is not replayed on conflict`, async () => {
  const posts = [];
  const {byText, info, c} = accountPanel((url, opts) => {
    if (opts) { posts.push([url, opts.headers['X-BotsTeam-ACP-Account']]); throw Error('selection changed'); }
    return {...info, active_account:'local'};
  }, {active_account:'work', ...extra});
  const oldButton = byText(label); await oldButton.click();
  assert.equal(c.antigravityInfo.active_account, 'local');
  await oldButton.click(); // delayed event from the detached work-account control
  assert.deepEqual(posts, [[`/api/antigravity/${action}`, 'work']]);
});

test('late ACP login and poll responses cannot restore a previous account or its URL', async () => {
  let finishPoll, finishLogin, firstRead = true;
  const {c, byText, box, info} = accountPanel((_url, opts) => {
    if (opts) return new Promise(resolve => { finishLogin = resolve; });
    if (firstRead) { firstRead = false; return new Promise(resolve => { finishPoll = resolve; }); }
    return {...info, active_account:'work'};
  });
  const poll = c.loadAntigravity(), login = byText('Sign in with Google').click();
  await c.loadAntigravity(); // e.g. another window switched before either response arrived
  const old = {...info, login:{state:'running', url:'https://old.invalid/'}};
  finishPoll(old); await poll; finishLogin(old); await login;
  assert.equal(c.antigravityInfo.active_account, 'work');
  assert.ok(!box.flatten().some(n => n.href === old.login.url));
});

test('official code form sends only to the selected account and flow, clears the code and never auto-submits', async () => {
  const posts = []; const {box,info,byText,byTag} = accountPanel((url, opts) => { if(opts) posts.push([url,opts.headers['X-BotsTeam-ACP-Account'],opts.body.flow,opts.body.code]); return info; }, {active_account:'work', login:{state:'running', phase:'code', flow:'try-1', url:'https://accounts.google.com/'}});
  assert.ok(byText('Cancel sign-in')); assert.ok(byText('Open Google sign-in page')); assert.equal(posts.length,0);
  const code = box.flatten().find(n => n.type==='password'); assert.equal(code.autocomplete,'off'); code.value='synthetic'; code.input();
  await byTag('form').submit({preventDefault(){}}); assert.equal(code.value,''); assert.deepEqual(posts,[['/api/antigravity/login/code','work','try-1','synthetic']]);
});

test('automatic account switching is an explicit, confirmed, default-off choice', async () => {
  let answer = false; const posts = [];
  const ctx = { window: {}, document: { createElement: tag => new Node(tag) }, confirm: () => answer, setTimeout() {}, clearTimeout() {} };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/provider-antigravity.js'), 'utf8'), ctx);
  const box = new Node();
  const info = { installed: true, supported: true, signed_in: true, active_account: 'work', auto_rotate: false,
    accounts: [{ id: 'work', name: 'G1', isolated: true, signed_in: true, email: 'a@example.com' }] };
  const c = { ...ctx.window.BotsTeamProviderAntigravity.methods, antigravityInfo: info, antigravityPanel: {}, el: () => box, text: (_zh, en) => en,
    json: async (url, opts) => { if (opts?.method === 'POST') posts.push([url, JSON.parse(JSON.stringify(opts.body))]); return info; }, load() { return this.loadAntigravity(); } };
  c.renderAntigravity();
  const nodes = () => box.flatten();
  const check = nodes().find(n => n.tag === 'input' && n.type === 'checkbox');
  assert.equal(check.checked, false);
  assert.ok(nodes().some(n => n.textContent === 'Move to the next account automatically on quota or rate limits (your risk)'));
  // Declining the risk confirmation leaves it off and sends nothing.
  check.checked = true; await check.change();
  assert.equal(check.checked, false); assert.equal(posts.length, 0);
  // Accepting sends exactly one explicit request.
  answer = true; check.checked = true; await check.change();
  assert.equal(JSON.stringify(posts), JSON.stringify([['/api/antigravity/rotation', { enabled: true }]]));
});

// Windows first release: the frozen GET /api/antigravity `capabilities` contract.
const windowsSSHReason = 'SSH ACP is only supported on macOS hosts';
const windowsCaps = (extra = {}) => ({ host_os: 'windows', local_acp: true, account_mode: 'local_default', local_account_consent: false,
  ssh_acp: false, ssh_reason: windowsSSHReason, browser_preferred: 'panel', headless_state: 'unavailable', headless_reason: 'Chrome or Edge not found', ...extra });
const texts = box => box.flatten().map(n => n.textContent || '').filter(Boolean);
const errors = box => box.flatten().filter(n => n.className === 'subscription-login-error').map(n => n.textContent);

test('Windows shows only the consented local default account and hides isolated-account management', async () => {
  const posts = [];
  const f = accountPanel((url, opts) => { if (opts) posts.push([url, JSON.parse(JSON.stringify(opts.body)), opts.headers]); return f.info; },
    { accounts: [{ id: 'local', name: 'Local' }], capabilities: windowsCaps() });
  const all = texts(f.box).join('\n');
  assert.ok(f.byText("This computer's default Google account"), 'the only local row is not filtered away');
  assert.match(all, /may share the same Google identity as the official Antigravity IDE or CLI/);
  for (const label of ['+ Add Google account', 'Switch', 'Delete', 'Sign out of this account', 'Sign in with Google', 'Check sign-in and models']) assert.ok(!f.byText(label), label);
  assert.doesNotMatch(all, /encrypted separately|never use the IDE sign-in|Move to the next account|Automatic account switching/);
  assert.doesNotMatch(all.replace(windowsSSHReason, ''), /\bMac\b|macOS|One Antigravity run at a time/);
  assert.match(all, /as your Windows user/);
  assert.ok(all.includes(`Antigravity is not available for SSH projects: ${windowsSSHReason}`));
  assert.ok(f.byText('Needs your consent to use the local account'));
  // Panel preferred: the missing fallback is explained, never a red main failure.
  assert.deepEqual(errors(f.box), []);
  assert.ok(texts(f.box).some(t => t.startsWith('Local Antigravity runs use the right-side Browser panel')));
  assert.ok(texts(f.box).some(t => t.includes('Chrome or Edge not found') && t.includes('does not matter while the panel is online')));
  const consent = f.box.flatten().find(n => n.tag === 'input' && n.type === 'checkbox');
  assert.equal(consent.checked, false);
  consent.checked = true; await consent.change();
  assert.equal(posts.length, 1);
  assert.equal(posts[0][0], '/api/antigravity/consent');
  assert.deepEqual(posts[0][1], { consented: true });
  assert.equal(posts[0][2]['X-BotsTeam-ACP-Account'], undefined);
});

test('Windows consent enables agy sign-in for the default account and can be withdrawn', async () => {
  const posts = [];
  const f = accountPanel((url, opts) => { if (opts) posts.push([url, JSON.parse(JSON.stringify(opts.body))]); return f.info; },
    { signed_in: true, account: 'me@example.com', accounts: [{ id: 'local', name: 'Local', email: 'me@example.com' }], capabilities: windowsCaps({ local_account_consent: true }) });
  assert.ok(f.byText('me@example.com'));
  assert.ok(f.byText('Sign in again to this account') && f.byText('Check sign-in and models'));
  for (const label of ['+ Add Google account', 'Switch', 'Delete', 'Sign out of this account']) assert.ok(!f.byText(label), label);
  const consent = f.box.flatten().find(n => n.tag === 'input' && n.type === 'checkbox');
  assert.equal(consent.checked, true);
  consent.checked = false; await consent.change();
  assert.deepEqual(posts, [['/api/antigravity/consent', { consented: false }]]);
});

test('declining the Windows consent confirmation sends nothing', async () => {
  const posts = [];
  const ctx = { window: {}, document: { createElement: tag => new Node(tag) }, confirm: () => false, setTimeout() {}, clearTimeout() {} };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/provider-antigravity.js'), 'utf8'), ctx);
  const box = new Node(), info = { installed: true, supported: true, accounts: [{ id: 'local' }], capabilities: windowsCaps() };
  const c = { ...ctx.window.BotsTeamProviderAntigravity.methods, antigravityInfo: info, antigravityPanel: {}, el: () => box, text: (_zh, en) => en,
    json: async (url, opts) => { if (opts) posts.push(url); return info; }, load() { return this.loadAntigravity(); } };
  c.renderAntigravity();
  const consent = box.flatten().find(n => n.tag === 'input' && n.type === 'checkbox');
  consent.checked = true; await consent.change();
  assert.equal(consent.checked, false); assert.deepEqual(posts, []);
});

test('panel offline and fallback dependencies missing: no browser, text tasks still work, no red failure', () => {
  const f = accountPanel(() => ({}), { signed_in: true, accounts: [{ id: 'local' }],
    capabilities: windowsCaps({ local_account_consent: true, browser_preferred: 'none', headless_reason: 'Node.js not found' }) });
  assert.ok(f.byText('No browser is available to Antigravity runs right now. Text tasks are not affected.'));
  assert.ok(f.byText('Headless browser: Node.js not found'));
  assert.deepEqual(errors(f.box), []);
  assert.ok(f.byText('Check sign-in and models'), 'ordinary sign-in and chat stay available');
  // When headless is the chosen path, its failure is real and shown as one.
  const h = accountPanel(() => ({}), { accounts: [{ id: 'local' }], capabilities: windowsCaps({ local_account_consent: true, browser_preferred: 'headless', headless_reason: 'Node.js not found' }) });
  assert.deepEqual(errors(h.box), ['Node.js not found']);
});

test('unavailable account mode never falls back to the IDE sign-in', () => {
  const f = accountPanel(() => ({}), { accounts: [{ id: 'local' }], capabilities: windowsCaps({ account_mode: 'unavailable', local_acp: false }) });
  for (const label of ['Sign in with Google', 'Check sign-in and models', '+ Add Google account']) assert.ok(!f.byText(label), label);
  assert.ok(f.byText('No account mode on this system'));
  assert.ok(errors(f.box).some(t => /will not fall back to the IDE sign-in/.test(t)));
  assert.ok(f.byText('Local Antigravity runs are not available on this computer yet.'));
  assert.ok(f.byText('Update') && f.byText('Remove runtime'));
  assert.ok(!f.box.flatten().some(n => n.tag === 'input'), 'no consent toggle when consent cannot help');
});

// Windows separate-profile contract (docs/design/antigravity-acp-windows-accounts.md §5.1, §6).
const winCaps = (extra = {}) => windowsCaps({ account_mode: 'isolated', account_isolation: 'separate_profile', local_account: 'consent',
  isolation_state: 'ready', isolation_reason_code: '', isolation_reason: '', ...extra });
const rowNames = box => box.flatten().filter(n => n.className === 'antigravity-pool-name').map(n => n.textContent);
function windowsPanel(extra, json = () => ({}), confirmAnswer = true) {
  const asks = [];
  const ctx = { window: {}, document: { createElement: tag => new Node(tag) }, confirm: text => { asks.push(text); return confirmAnswer; }, setTimeout() {}, clearTimeout() {} };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/provider-antigravity.js'), 'utf8'), ctx);
  const box = new Node();
  const info = { installed: true, supported: true, active_account: 'local', accounts: [{ id: 'local', name: 'Local', isolated: false }], capabilities: winCaps(), ...extra };
  const c = { ...ctx.window.BotsTeamProviderAntigravity.methods, antigravityInfo: info, antigravityPanel: {}, el: () => box, text: (_zh, en) => en,
    json: async (url, opts) => json(url, opts, c), load() { return this.loadAntigravity(); } };
  c.renderAntigravity();
  return { c, box, info, asks, byText: text => box.flatten().find(n => n.textContent === text), all: () => texts(box).join('\n') };
}

test('Windows (upgrade, consented): only the default account, selected and signed in, no prompts', () => {
  const f = windowsPanel({ signed_in: true, account: 'me@example.com', accounts: [{ id: 'local', isolated: false, signed_in: true, email: 'me@example.com' }],
    capabilities: winCaps({ local_account_consent: true }) });
  assert.deepEqual(rowNames(f.box), ['Default account on this computer']);
  assert.ok(f.byText('Shared with the official IDE/CLI') && f.byText('Default account') && f.byText('me@example.com'));
  assert.ok(f.byText('Signed in · me@example.com'));
  assert.ok(f.byText('Withdraw consent') && !f.byText('Switch') && !f.byText('Authorize…'));
  assert.ok(f.byText('Check sign-in and models') && f.byText('+ Add Google account'));
  assert.match(f.all(), /accessible only to your Windows user/);
  assert.match(f.all(), /antigravity\\accounts folder/);
  assert.match(f.all(), /Automatic account switching is off by default/);
  assert.doesNotMatch(f.all(), /Move to the next account|encrypted separately|Local Antigravity runs are not available/);
  assert.deepEqual(f.asks, []);
});

test('Windows (no consent): status, primary add, authorize; first add confirms and cancel sends nothing', async () => {
  const posts = [];
  const f = windowsPanel({ needs_account: true, capabilities: winCaps({ local_acp: false }) }, (url, opts, c) => { if (opts) posts.push([url, JSON.parse(JSON.stringify(opts.body))]); return c.antigravityInfo; }, false);
  assert.ok(f.byText('Add a Google account or authorize the default account'));
  const add = f.byText('+ Add Google account');
  assert.equal(add.className, 'grok-btn grok-btn-primary'); assert.equal(add.disabled, false);
  assert.ok(f.byText('Authorize…') && !f.byText('Sign in with Google') && !f.byText('Check sign-in and models'));
  assert.ok(!f.byText('Local Antigravity runs are not available on this computer yet.'));
  await add.click();
  assert.equal(f.asks.length, 1); assert.match(f.asks[0], /^Add a separate Google account on Windows/); assert.deepEqual(posts, []);
  await f.byText('Authorize…').click();
  assert.match(f.asks[1], /^Allow BotsTeam to use agy's default Google sign-in/); assert.deepEqual(posts, []);
});

test('Windows: confirmed first add opens sign-in; later adds and consent use the right requests', async () => {
  const posts = [];
  const f = windowsPanel({ needs_account: true }, (url, opts, c) => { if (opts) posts.push([url, JSON.parse(JSON.stringify(opts.body))]); return c.antigravityInfo; });
  await f.byText('+ Add Google account').click();
  assert.equal(f.asks.length, 1);
  assert.deepEqual(posts, [['/api/antigravity/accounts/new', {}]]);
  // With a separate account present the add is not confirmed again.
  const g = windowsPanel({ signed_in: true, active_account: 'a1', accounts: [{ id: 'a1', isolated: true, signed_in: true, email: 'a@example.com' }, { id: 'local', isolated: false, signed_in: true, email: 'me@example.com' }],
    capabilities: winCaps({ local_account_consent: true }) }, (url, opts, c) => { if (opts) posts.push([url, JSON.parse(JSON.stringify(opts.body))]); return c.antigravityInfo; });
  assert.deepEqual(rowNames(g.box), ['a@example.com', 'Default account on this computer']);
  assert.ok(g.byText('Switches only between separate accounts; the default account is never used.'));
  await g.byText('+ Add Google account').click();
  await g.byText('Switch').click();
  await g.byText('Withdraw consent').click();
  assert.deepEqual(g.asks, []);
  assert.deepEqual(posts.slice(1), [['/api/antigravity/accounts/new', {}], ['/api/antigravity/accounts/select', { id: 'local' }], ['/api/antigravity/consent', { consented: false }]]);
});

test('Windows isolation unverified: banner, re-check, separate accounts paused, default account unaffected', async () => {
  const posts = [];
  const f = windowsPanel({ signed_in: true, active_account: 'local', account: 'me@example.com', accounts: [{ id: 'a1', isolated: true, signed_in: true, email: 'a@example.com' }, { id: 'local', isolated: false, signed_in: true, email: 'me@example.com' }],
    capabilities: winCaps({ local_account_consent: true, isolation_state: 'unverified', isolation_reason_code: 'runtime_too_old', isolation_min_version: '1.5.25', isolation_reason: 'agy too old' }) },
  (url, opts, c) => { if (opts) { posts.push(url); c.antigravityInfo = { ...c.antigravityInfo, capabilities: { ...c.antigravityInfo.capabilities, isolation_state: 'checking' } }; } return c.antigravityInfo; });
  assert.ok(f.byText('Separate accounts are unavailable: Antigravity 1.5.25 or newer is required; click Update. The default account is unaffected.'));
  assert.ok(f.byText('This agy version has not passed the isolation check; paused'));
  const sw = f.byText('Switch'); assert.equal(sw.disabled, true);
  const add = f.byText('+ Add Google account'); assert.equal(add.disabled, true); assert.match(add.title, /1\.5\.25/);
  assert.equal(f.box.flatten().find(n => n.tag === 'input' && n.type === 'checkbox').disabled, true);
  assert.equal(f.byText('Check sign-in and models').disabled, false, 'default account keeps running');
  assert.ok(f.byText('Signed in · me@example.com'));
  await f.byText('Check again').click();
  assert.deepEqual(posts, ['/api/antigravity/isolation/check']);
  assert.ok(f.byText("Checking whether this agy version can store each account's sign-in separately…"));
  assert.ok(!f.byText('Check again'));
});

test('Windows: a paused active separate account; checking polls until the result; reason codes are localized', async () => {
  const f = windowsPanel({ active_account: 'a1', signed_in: true, accounts: [{ id: 'a1', isolated: true, signed_in: true, email: 'a@example.com' }, { id: 'local', isolated: false }],
    capabilities: winCaps({ isolation_state: 'unverified', isolation_reason_code: 'check_timeout' }) });
  assert.ok(f.byText('Separate accounts paused'));
  for (const label of ['Sign in again to this account', 'Check sign-in and models', 'Sign out of this account']) assert.equal(f.byText(label).disabled, true, label);
  assert.match(f.all(), /Separate accounts are unavailable: the check timed out\./);
  for (const [code, expected] of [['build_unverified', /not been verified/], ['image_mismatch', /installation record/], ['architecture_mismatch', /compatible Windows executable/]]) {
    const panel = windowsPanel({ capabilities: winCaps({ isolation_state: 'unverified', isolation_reason_code: code }) });
    assert.match(panel.all(), expected);
  }
  const retained = windowsPanel({ install: { state: 'failed', phase: 'isolation_protected' }, capabilities: winCaps() });
  assert.match(retained.all(), /current version was kept/);
  const failed = windowsPanel({ capabilities: winCaps({ isolation_state: 'unverified', isolation_reason_code: 'check_failed' }) });
  assert.match(failed.all(), /did not confirm that it stores sign-ins separately/);
  const other = windowsPanel({ capabilities: winCaps({ isolation_state: 'unverified', isolation_reason_code: 'new_code', isolation_reason: 'backend text' }) });
  assert.match(other.all(), /unavailable: backend text\./);
  // checking → poll → ready.
  let timer;
  const ctx = { window: {}, document: { createElement: tag => new Node(tag) }, confirm: () => true, setTimeout: fn => { timer = fn; return 1; }, clearTimeout() {} };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/provider-antigravity.js'), 'utf8'), ctx);
  const box = new Node(); let loads = 0;
  const base = { installed: true, supported: true, active_account: 'local', accounts: [{ id: 'local' }] };
  const c = { ...ctx.window.BotsTeamProviderAntigravity.methods, antigravityInfo: { ...base, capabilities: winCaps({ isolation_state: 'checking' }) }, antigravityPanel: {}, el: () => box, text: (_zh, en) => en,
    json: async () => ({ ...base, capabilities: winCaps() }), async load() { loads++; return this.loadAntigravity(); } };
  c.renderAntigravity(); c.pollAntigravity();
  assert.ok(timer, 'checking schedules a poll');
  await timer();
  assert.equal(c.antigravityInfo.capabilities.isolation_state, 'ready'); assert.equal(loads, 1);
  assert.ok(!texts(box).some(t => /Checking whether this agy version/.test(t)));
});

test('Windows: Run in progress keeps switching for new runs, locks consent and delete; maintenance locks switching', () => {
  const accounts = [{ id: 'a1', isolated: true, signed_in: true, email: 'a@example.com' }, { id: 'local', isolated: false, signed_in: true, email: 'me@example.com' }];
  const f = windowsPanel({ running: true, signed_in: true, active_account: 'a1', accounts, capabilities: winCaps({ local_account_consent: true }) });
  assert.equal(f.byText('Switch').disabled, false);
  assert.equal(f.byText('Withdraw consent').disabled, true);
  assert.equal(f.byText('Delete').disabled, true);
  assert.ok(f.byText('Running tasks keep their original account. Switching applies to new runs.'));
  const m = windowsPanel({ account_maintenance: true, signed_in: true, active_account: 'a1', accounts, capabilities: winCaps({ local_account_consent: true }) });
  assert.equal(m.byText('Switch').disabled, true);
});

test('account maintenance (running:false) disables every backend-exclusive action; an ordinary Run still allows switching', () => {
  const accounts = [{ id: 'a1', isolated: true, signed_in: true, email: 'a@example.com' }, { id: 'a2', isolated: true, signed_in: true, email: 'b@example.com' }, { id: 'local', isolated: false, signed_in: true, email: 'me@example.com' }];
  const locked = ['Switch', 'Delete', '+ Add Google account', 'Sign in again to this account', 'Check sign-in and models', 'Sign out of this account', 'Update', 'Remove runtime', 'Withdraw consent'];
  const m = windowsPanel({ running: false, account_maintenance: true, signed_in: true, active_account: 'a1', accounts, capabilities: winCaps({ local_account_consent: true }) });
  for (const label of locked) for (const n of m.box.flatten().filter(n => n.textContent === label)) assert.equal(n.disabled, true, label);
  assert.equal(m.box.flatten().find(n => n.tag === 'input' && n.type === 'checkbox').disabled, true, 'auto switching');
  // Unconsented local + maintenance: authorize and the primary add are locked too.
  const u = windowsPanel({ running: false, account_maintenance: true, needs_account: true, capabilities: winCaps() });
  for (const label of ['Authorize…', '+ Add Google account', 'Update', 'Remove runtime']) assert.equal(u.byText(label).disabled, true, label);
  // Isolation re-check is a maintenance action as well.
  const r = windowsPanel({ account_maintenance: true, capabilities: winCaps({ local_account_consent: true, isolation_state: 'unverified', isolation_reason_code: 'check_failed' }) });
  assert.equal(r.byText('Check again').disabled, true);
  // Ordinary Run: switching (both directions) stays available; the rest stays as before.
  const run = windowsPanel({ running: true, account_maintenance: false, signed_in: true, active_account: 'a1', accounts, capabilities: winCaps({ local_account_consent: true }) });
  assert.ok(run.box.flatten().filter(n => n.textContent === 'Switch').every(n => n.disabled === false));
  assert.equal(run.box.flatten().find(n => n.tag === 'input' && n.type === 'checkbox').disabled, false, 'rotation is not maintenance');
  // macOS pool and the legacy Windows local_default consent toggle honour maintenance too.
  const mac = accountPanel(() => ({}), { account_maintenance: true, signed_in: true, active_account: 'work', accounts: [{ id: 'work', email: 'a@example.com', signed_in: true }, { id: 'w2', email: 'b@example.com', signed_in: true }] });
  for (const label of ['Switch', 'Delete', '+ Add Google account', 'Check sign-in and models', 'Update']) assert.equal(mac.byText(label).disabled, true, label);
  assert.equal(mac.box.flatten().find(n => n.tag === 'input' && n.type === 'checkbox').disabled, true);
  const legacy = accountPanel(() => ({}), { account_maintenance: true, accounts: [{ id: 'local' }], capabilities: windowsCaps() });
  assert.equal(legacy.box.flatten().find(n => n.tag === 'input' && n.type === 'checkbox').disabled, true);
});

test('macOS keeps isolated accounts with capabilities present', () => {
  const f = accountPanel(() => ({}), { signed_in: true, active_account: 'work', accounts: [{ id: 'work', name: 'G1', email: 'a@example.com', signed_in: true }],
    capabilities: { host_os: 'darwin', local_acp: true, account_mode: 'isolated', account_isolation: 'encrypted_sandbox', isolation_state: 'ready', local_account: 'hidden', ssh_acp: true, browser_preferred: 'panel', headless_state: 'ready' } });
  const all = texts(f.box).join('\n');
  assert.ok(f.byText('+ Add Google account') && f.byText('Delete') && f.byText('Sign out of this account'));
  assert.match(all, /encrypted separately/); assert.match(all, /as your macOS user/); assert.match(all, /SSH chats and interactive assignments/);
  assert.doesNotMatch(all, /this Mac|One Antigravity run at a time/);
  assert.ok(!f.box.flatten().some(n => n.className?.includes('antigravity-consent')));
});
