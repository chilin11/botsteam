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
