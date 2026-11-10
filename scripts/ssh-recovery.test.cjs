// SSH recovery: offline summaries get [Reconnect SSH] [Continue]; every
// outcome routes to an existing dialog and nothing is approved here.
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm'), assert = require('node:assert/strict'), { test } = require('node:test');
class Element {
  constructor(tag) { this.tagName = tag; this.children = []; this.listeners = {}; this.attributes = {}; this.hidden = false; this.disabled = false; this.textContent = ''; this.className = ''; }
  append(...c) { this.children.push(...c); }
  appendChild(c) { this.children.push(c); return c; }
  setAttribute(k, v) { this.attributes[k] = v; }
  removeAttribute(k) { delete this.attributes[k]; }
  addEventListener(k, fn) { this.listeners[k] = fn; }
}
function load() {
  const c = { window: {}, document: { createElement: tag => new Element(tag) } };
  vm.createContext(c);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/ssh-recovery.js'), 'utf8'), c);
  return c.window.BotsTeamSSHRecovery;
}
function harness(reply) {
  const calls = { api: [], notice: [], settings: [], profile: [], connection: [], ready: 0 };
  const ui = load().create({
    api: async (url, options) => { calls.api.push(JSON.parse(JSON.stringify([url, options.body]))); return { ok: reply.status === 200, status: reply.status, json: async () => reply.body }; },
    english: () => false, projectID: () => 'proj_1',
    notice: (text, error) => calls.notice.push([text, !!error]),
    openSettings: tab => calls.settings.push(tab),
    remote: () => ({ reconnectProfile: id => calls.profile.push(id), manageConnection: s => calls.connection.push(s.id) }),
    onReady: () => { calls.ready++; },
  });
  return { ui, calls };
}
const click = button => button.listeners.click({ stopPropagation() {} });

test('only SSH offline summaries are recognised', () => {
  const r = load();
  assert.equal(r.isOffline('SSH not connected: remote connection offline. Reconnect the SSH host, then continue; this request did not finish.'), true);
  assert.equal(r.isOffline('[WIP] The remote connection was lost during this Run. ...'), true);
  assert.equal(r.isOffline('Execution failed: model error'), false);
  assert.equal(r.isOffline('I could not find "SSH not connected" in the logs'), false);
  assert.equal(r.isOffline(''), false);
});

test('ready reconnect tells the user to continue and refreshes', async () => {
  const { ui, calls } = harness({ status: 200, body: { status: 'ready' } });
  const button = ui.button();
  assert.equal(button.textContent, '重新连接 SSH');
  await click(button);
  assert.deepEqual(calls.api, [['/api/ssh/reconnect', { project_id: 'proj_1' }]]);
  assert.equal(calls.ready, 1);
  assert.match(calls.notice[0][0], /已重新连接/);
  assert.equal(calls.notice[0][1], false);
  assert.equal(button.disabled, false);
  assert.equal(button.textContent, '重新连接 SSH');
});

test('missing password opens the password dialog for that host', async () => {
  const { ui, calls } = harness({ status: 409, body: { status: 'needs_credential', profile_id: 'ssh_9', error: 'x' } });
  await click(ui.button());
  assert.deepEqual(calls.settings, ['remote-ssh']);
  assert.deepEqual(calls.profile, ['ssh_9']);
  assert.equal(calls.ready, 0);
});

test('host key or helper decisions open the connection, never approve', async () => {
  const { ui, calls } = harness({ status: 409, body: { status: 'needs_decision', connection_id: 'conn_2', stage: 'awaiting_host_key' } });
  await click(ui.button());
  assert.deepEqual(calls.settings, ['remote-ssh']);
  assert.deepEqual(calls.connection, ['conn_2']);
  assert.equal(calls.api.length, 1, 'no trust/install request is sent');
});

test('offline failure is reported, and the row toggles with continue', async () => {
  const { ui, calls } = harness({ status: 502, body: { status: 'offline', error: 'dial tcp: refused' } });
  let continued = 0;
  const row = ui.row(() => { continued++; });
  assert.equal(row.el.hidden, true);
  row.update(true);
  assert.equal(row.el.hidden, false);
  const [reconnect, cont] = row.el.children;
  assert.equal(cont.textContent, '继续');
  await click(reconnect);
  assert.match(calls.notice[0][0], /仍无法连接.*refused/);
  assert.equal(calls.notice[0][1], true);
  click(cont);
  assert.equal(continued, 1);
  row.update(false);
  assert.equal(row.el.hidden, true);
});

test('send errors get reconnect when offline, recovery settings for quarantine', async () => {
  const { ui, calls } = harness({ status: 200, body: { status: 'ready' } });
  const box = new Element('span');
  ui.sendError('remote connection offline: ssh: handshake failed', box);
  assert.equal(box.children.length, 1);
  assert.equal(box.children[0].textContent, '重新连接 SSH');
  const quarantine = new Element('span');
  ui.sendError('project has quarantined remote Runs', quarantine);
  assert.equal(quarantine.children[0].textContent, '检查 SSH 与执行恢复…');
  quarantine.children[0].listeners.click();
  assert.deepEqual(calls.settings, ['remote-ssh']);
  const other = new Element('span');
  ui.sendError('model quota exceeded', other);
  assert.equal(other.children.length, 0);
});
