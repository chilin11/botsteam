'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const source = fs.readFileSync(path.join(__dirname, '../web/computer-permissions.js'), 'utf8');
const missing = {supported:true, screen_recording:false, accessibility:false};
const allowed = {supported:true, screen_recording:true, accessibility:true};
const response = (body, status = 200) => ({ok:status === 200, status, json:async () => body});

// Memory-only system permission fixture: never talk to macOS or change project grants.
function fixture() {
  const elements = new Map(), requests = [], timers = new Map(); let timer = 0;
  const events = () => ({listeners:{}, addEventListener(name, fn) { this.listeners[name] = fn; }});
  const el = id => {
    if (!elements.has(id)) elements.set(id, {...events(), dataset:{}});
    return elements.get(id);
  };
  const document = {...events(), documentElement:{dataset:{remote:'false'}}, getElementById:el};
  const window = {...events(), BotsTeamWorkspace:{isRemote:p => p?.workspace?.kind === 'ssh'}};
  const f = {document, window, el, requests, reply:() => response(missing), lang:'en', project:null,
    fireTimers() { const copy = [...timers.values()]; timers.clear(); copy.forEach(fn => fn()); }};
  vm.runInNewContext(source, {window, document, setTimeout:fn => { timers.set(++timer, fn); return timer; }, clearTimeout:id => timers.delete(id)});
  f.ui = new window.BotsTeamComputerPermissions({language:() => f.lang, project:() => f.project, api:async (url, options) => {
    assert.equal(url, '/api/computer-use/permissions'); requests.push(JSON.parse(JSON.stringify(options))); return f.reply();
  }});
  f.ui.mount();
  f.click = id => el(id).listeners.click();
  f.status = kind => el(`computer-${kind}-status`).textContent;
  f.message = () => el('computer-permissions-feedback').textContent;
  return f;
}

test('mount is passive; settings entry and manual refresh read only, and grant states come from the response', async () => {
  const f = fixture(); assert.deepEqual(f.requests, []);
  let finish; f.reply = () => new Promise(resolve => finish = resolve);
  const opening = f.ui.show(); await f.click('computer-screen-request');
  assert.equal(f.status('screen'), 'Unknown'); assert.equal(f.el('computer-screen-request').disabled, true);
  finish(response({...missing, screen_recording:true})); await opening;
  assert.deepEqual(f.requests.map(o => o.method || 'GET'), ['GET']);
  assert.equal(f.status('screen'), 'Allowed'); assert.equal(f.status('accessibility'), 'Not allowed');
  await f.click('computer-screen-request'); assert.equal(f.requests.length, 1);
  f.reply = () => response(missing); await f.click('computer-permissions-refresh');
  assert.equal(f.status('screen'), 'Not allowed'); assert.equal(f.requests.length, 2);
  for (const kind of ['screen', 'accessibility']) {
    await f.click(`computer-${kind}-request`);
    assert.deepEqual(f.requests.at(-1), {method:'POST', body:{kind}});
    assert.equal(f.status(kind), 'Not allowed', 'opening System Settings is not granting permission');
  }
});

test('error, malformed and unsupported results never reuse earlier grants; only a successful read enables requests', async () => {
  const f = fixture(); f.reply = () => response(allowed); await f.ui.show();
  for (const invalid of [() => response(null, 503), () => { throw Error('offline'); }, () => response({supported:true, screen_recording:'true', accessibility:true})]) {
    f.reply = invalid; await f.click('computer-permissions-refresh'); assert.match(f.message(), /Could not read/);
    assert.equal(f.status('screen'), 'Unknown'); assert.equal(f.el('computer-accessibility-request').disabled, true);
    const count = f.requests.length; await f.click('computer-accessibility-request'); assert.equal(f.requests.length, count);
  }
  f.reply = () => response(missing); await f.click('computer-permissions-refresh');
  f.reply = () => response(null, 403); await f.click('computer-screen-request');
  assert.match(f.message(), /Could not confirm.*HTTP 403/); assert.equal(f.status('screen'), 'Unknown');
  f.reply = () => response({...allowed, supported:false}); await f.click('computer-permissions-refresh');
  assert.match(f.message(), /only on macOS/); assert.equal(f.el('computer-permissions-rows').hidden, true);
  f.lang = 'zh'; f.window.listeners['botsteam-language'](); assert.match(f.message(), /仅支持 macOS/);
  assert.equal(f.requests.filter(o => o.method === 'POST').length, 1);
});

test('remote, unconfirmed sessions and SSH workspaces expose no system actions or stale local response', async () => {
  const f = fixture();
  for (const remote of ['true', undefined]) {
    f.document.documentElement.dataset.remote = remote; await f.ui.show(); await f.click('computer-screen-request');
    assert.match(f.message(), /local computer/); assert.equal(f.el('computer-permissions-rows').hidden, true);
  }
  f.document.documentElement.dataset.remote = 'false'; f.project = {workspace:{kind:'ssh'}};
  await f.ui.contextChanged(); assert.match(f.message(), /SSH/); assert.deepEqual(f.requests, []);
  let finish; f.reply = () => new Promise(resolve => finish = resolve); f.project = null;
  const localRead = f.ui.contextChanged(); f.project = {workspace:{kind:'ssh'}}; await f.ui.contextChanged();
  finish(response(allowed)); await localRead; assert.match(f.message(), /SSH/); assert.equal(f.status('screen'), 'Unknown');
  assert.equal(f.el('computer-screen-request').disabled, true);
});

test('return from System Settings rechecks once without replaying a pending request; leaving the pane cancels focus refresh', async () => {
  const f = fixture(); await f.ui.show(); let finish;
  f.reply = () => new Promise(resolve => finish = resolve); const request = f.click('computer-accessibility-request');
  f.window.listeners.focus(); f.document.listeners.visibilitychange(); f.fireTimers();
  f.reply = () => response(allowed); finish(response(missing)); await request;
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(f.requests.map(o => o.method || 'GET'), ['GET','POST','GET']);
  assert.equal(f.status('accessibility'), 'Allowed');
  f.window.listeners.focus(); f.ui.hide(); f.fireTimers(); f.document.listeners.visibilitychange(); f.fireTimers();
  assert.equal(f.requests.length, 3); assert.equal(f.el('computer-permissions').hidden, true);
});
