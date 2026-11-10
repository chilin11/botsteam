// SSH dialog regressions: credentials are used only for explicit SSH login;
// model calls stay local, and remote projects never fall back to local paths.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const path = require('path');
const vm = require('vm');

class El {
  constructor(tag) { this.tagName = tag.toUpperCase(); this.children = []; this.listeners = {}; this.dataset = {}; this.attrs = {}; this.value = ''; this.textContent = ''; this.className = ''; this.hidden = false; this.disabled = false; this.classList = { add: c => { this.className += ' ' + c; }, contains: c => this.className.split(/\s+/).includes(c) }; }
  append(...kids) { for (const k of kids) this.appendChild(k); }
  appendChild(k) { k.parent = this; this.children.push(k); return k; }
  replaceChildren(...kids) { for (const child of this.children) child.parent = null; this.children = []; this.append(...kids); }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return this.attrs[k] ?? null; }
  removeAttribute(k) { delete this.attrs[k]; }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  querySelectorAll(selector) { return walk(this).slice(1).filter(el => selector === 'input[type="password"]' ? el.tagName === 'INPUT' && el.type === 'password' : selector.split(', ').some(tag => el.tagName === tag.toUpperCase())); }
  closest(selector) { for (let el = this; el; el = el.parent) if (selector.startsWith('.') ? el.classList.contains(selector.slice(1)) : el.tagName === selector.toUpperCase()) return el; return null; }
  focus() {}
  showModal() {}
  get isConnected() { return this.tagName === 'BODY' || !!this.parent?.isConnected; }
  remove() { if (this.parent) { this.parent.children = this.parent.children.filter(child => child !== this); this.parent = null; } }
  fire(type, event = {}) { for (const fn of this.listeners[type] || []) fn({ preventDefault() {}, ...event }); }
}
const walk = (el, out = []) => { out.push(el); for (const k of el.children) walk(k, out); return out; };
const text = el => walk(el).map(e => e.textContent).join(' ');
const tick = () => new Promise(r => setTimeout(r, 0));

function load(timers = {}) {
  const document = { body: new El('body'), activeElement: null, createElement: tag => new El(tag) };
  const window = { webkit: undefined };
  const context = { window, document, setTimeout: timers.setTimeout || setTimeout, clearTimeout: timers.clearTimeout || clearTimeout, console };
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/remote.js'), 'utf8'), context);
  return window;
}

test('new host connects with its passphrase without downloading a remote Pi', async () => {
  const window = load();
  const calls = [];
  const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });
  const api = async (url, options = {}) => {
    calls.push({ url, method: options.method || 'GET', body: options.body });
    if (url === '/api/ssh/profiles') return reply(200, { id: 'prof', revision: 1, config: options.body.config });
    if (url === '/api/ssh/connections' && !options.method) return reply(200, []);
    if (url === '/api/ssh/connections') return reply(200, { id: 'conn', stage: 'error', reason: 'stop here' });
    return reply(404, { error: 'unexpected ' + url });
  };
  const remote = new window.BotsTeamRemote({ api, language: () => 'en', notice() {}, onOpen() {} });
  remote.makeDialog('SSH');
  remote.form(null);
  const inputs = walk(remote.body).filter(e => e.tagName === 'INPUT' || e.tagName === 'SELECT');
  const field = name => inputs.find(e => e.name === name);
  field('hostname').value = 'host.example'; field('user').value = 'me';
  field('identity_file').value = '/keys/id'; field('credential').value = 'secret-passphrase';
  walk(remote.body).find(e => e.tagName === 'FORM').fire('submit');
  for (let i = 0; i < 5; i++) await tick();
  assert.equal(field('credential').value, '', 'password field is cleared immediately');
  assert.ok(!calls.some(c => c.url.includes('pi-archives')), 'no remote Pi download step');
  const connect = calls.find(c => c.url === '/api/ssh/connections' && c.method === 'POST');
  assert.ok(connect, 'connects directly after saving the explicit host');
  assert.equal(connect.body.credential, 'secret-passphrase');
  assert.ok(!JSON.stringify(calls.find(c => c.url === '/api/ssh/profiles').body).includes('secret-passphrase'), 'profile never carries the secret');
  remote.close(false);
});

test('workspace helpers use the remote canonical root and never a local root_path', () => {
  const { BotsTeamWorkspace: ws } = load();
  const remote = { name: 'api · me@host', root_path: '', workspace: { kind: 'ssh', authority_id: 'ssh-1', canonical_root: '/srv/api' } };
  const local = { name: 'web', root_path: '/Users/me/web' };
  assert.equal(ws.isRemote(remote), true);
  assert.equal(ws.root(remote), '/srv/api');
  assert.equal(ws.label(remote), 'SSH · api · me@host');
  assert.equal(ws.isRemote(local), false);
  assert.equal(ws.root(local), '/Users/me/web');
  assert.equal(ws.label(local), 'web');
  assert.equal(ws.has({ name: 'x' }), false);
});

test('remote workspace picker can create a folder, then browses into it', async () => {
  const window = load();
  const calls = [];
  const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });
  const listing = p => ({ path: p, parent: p === '/home/me' ? '/home' : '/home/me', entries: p === '/home/me' ? [{ name: 'old', directory: true, path: '/home/me/old' }] : [] });
  const api = async (url, options = {}) => {
    calls.push({ url, method: options.method || 'GET', body: options.body });
    if (url === '/api/ssh/connections/conn/directories') return reply(200, listing(options.body.path || '/home/me'));
    if (url === '/api/ssh/connections/conn/directories/create') return options.body.name === 'taken' ? reply(502, { error: 'a file or folder with that name already exists' }) : reply(200, listing(options.body.path + '/' + options.body.name));
    return reply(404, { error: 'unexpected ' + url });
  };
  const remote = new window.BotsTeamRemote({ api, language: () => 'en', notice() {}, onOpen() {} });
  remote.makeDialog('SSH');
  await remote.directories({ id: 'conn', stage: 'ready' }, '/home/me');
  const mkdirForm = () => walk(remote.body).find(e => e.tagName === 'FORM' && e.className.includes('ssh-mkdir-form'));
  const folder = () => walk(mkdirForm()).find(e => e.tagName === 'INPUT' && e.name === 'folder');
  folder().value = '   ';
  mkdirForm().fire('submit');
  for (let i = 0; i < 4; i++) await tick();
  assert.ok(!calls.some(c => c.url.endsWith('/create')), 'blank names are not sent');
  folder().value = 'taken';
  mkdirForm().fire('submit');
  for (let i = 0; i < 6; i++) await tick();
  assert.match(remote.error.textContent, /already exists/);
  folder().value = ' my-app ';
  mkdirForm().fire('submit');
  for (let i = 0; i < 8; i++) await tick();
  const create = calls.filter(c => c.url.endsWith('/create')).at(-1);
  assert.equal(JSON.stringify(create.body), JSON.stringify({ path: '/home/me', name: 'my-app' }));
  assert.equal(calls.at(-1).url, '/api/ssh/connections/conn/directories');
  assert.equal(calls.at(-1).body.path, '/home/me/my-app');
  assert.match(text(remote.body), /Open remote directory “my-app”/);
  remote.close(false);
});

test('live host is reused for many folders; stale and duplicate opens cannot navigate, closing never disconnects', async () => {
  const window = load(), calls = [], opened = [], settings = [];
  const ready = { id: 'live', profile_id: 'host', profile_label: 'Build host', stage: 'ready', epoch: 2 };
  const profile = { id: 'host', revision: 3, config: { label: 'Build host', hostname: 'example.invalid', user: 'dev' } };
  let release, delayOpen = false, connections = [ready];
  const reply = data => ({ ok: true, json: async () => data });
  const remote = new window.BotsTeamRemote({ language: () => 'en', onOpen: (project, target) => opened.push({ project, target }), api: async (url, options = {}) => {
    calls.push({ url, ...options });
    if (url === '/api/ssh/connections') return reply(connections);
    if (url === '/api/ssh/profiles') return reply([profile]);
    if (url === '/api/ssh/executions') return reply([]);
    if (url === '/api/ssh/connections/live') return reply(ready);
    if (url.endsWith('/directories')) return reply({ path: options.body.path || '/srv', entries: [] });
    if (url === '/api/projects/open-remote') {
      const result = reply({ id: options.body.path, workspace: { kind: 'ssh', canonical_root: options.body.path } });
      return delayOpen ? new Promise(resolve => { release = () => resolve(result); }) : result;
    }
    throw new Error('unexpected request: ' + url);
  } });
  const button = label => walk(remote.body).find(el => el.tagName === 'BUTTON' && el.textContent.startsWith(label));
  for (const path of ['/srv/first', '/srv/second']) {
    await remote.picker({ type: 'bot', id: 'frontend' }, () => {}, tab => settings.push(tab));
    assert.match(text(remote.body), /Build host/);
    await remote.action(() => remote.browse(ready));
    await remote.action(() => remote.directories(ready, path));
    button('Open remote directory').fire('click');
    for (let i = 0; i < 4; i++) await tick();
    assert.equal(remote.dialog, null);
  }
  assert.deepEqual(opened.map(row => row.project.id), ['/srv/first', '/srv/second']);
  assert.ok(opened.every(row => row.target.id === 'frontend'));
  delayOpen = true;
  await remote.picker(null, () => {}, tab => settings.push(tab));
  await remote.action(() => remote.browse(ready));
  const open = button('Open remote directory'); open.fire('click'); open.fire('click');
  await tick();
  assert.equal(calls.filter(call => call.url === '/api/projects/open-remote').length, 3);
  remote.close();
  await remote.picker({ type: 'bot', id: 'other' }, () => {}, tab => settings.push(tab));
  release(); for (let i = 0; i < 4; i++) await tick();
  assert.equal(opened.length, 2, 'late response cannot navigate into a new picker target');
  assert.ok(remote.dialog, 'old completion cannot close the new picker');
  remote.close(); connections = [];
  await remote.picker(null, () => {}, tab => settings.push(tab));
  assert.match(text(remote.body), /Not connected/);
  button('Connect in Settings').fire('click'); await tick();
  assert.deepEqual(settings, ['remote-ssh']);
  assert.ok(!calls.some(call => call.url.endsWith('/disconnect') || (call.url === '/api/ssh/connections' && call.method === 'POST')));
  const container = new El('div'); await remote.mountManager(container);
  assert.match(text(container), /Build host/); assert.match(text(container), /Save|Connect/);
  remote.manageProfile(profile);
  const password = walk(remote.body).find(el => el.name === 'credential'); password.value = 'temporary';
  remote.hideManager(); assert.equal(password.value, ''); assert.equal(remote.dialog, null); assert.equal(remote.timer, null);
});

test('SSH paths follow the login user, keep advanced fields closed and preserve custom mappings', () => {
  const window = load(), remote = new window.BotsTeamRemote({ language: () => 'en' });
  remote.makeDialog('SSH'); remote.form(null);
  const field = name => walk(remote.body).find(el => el.name === name);
  field('user').value = 'chi'; field('user').fire('input');
  assert.equal(field('install_path').value, '/home/chi/.botsteam-remote');
  assert.equal(field('sftp_path').value, '/home/chi/.botsteam-remote');
  assert.equal(walk(remote.body).find(el => el.tagName === 'DETAILS').open, false);
  field('user').value = 'other'; field('user').fire('input');
  assert.equal(field('install_path').value, '/home/other/.botsteam-remote');
  field('user').value = 'root'; field('user').fire('input');
  assert.equal(field('install_path').value, '/root/.botsteam-remote');
  field('install_path').value = '/srv/private'; field('install_path').fire('input');
  field('sftp_path').value = '/mapped/private'; field('sftp_path').fire('input');
  field('user').value = 'chi'; field('user').fire('input');
  assert.equal(field('install_path').value, '/srv/private'); assert.equal(field('sftp_path').value, '/mapped/private');
  remote.close(false);
});

test('helper-only installation has no Pi download, Pi checksum or Provider disclosure step', () => {
  const window = load(), remote = new window.BotsTeamRemote({ language: () => 'en', api: async () => { throw new Error('no request before approval'); } });
  remote.makeDialog('SSH');
  remote.renderStatus({id:'conn', stage:'awaiting_install', install:{platform:'linux/amd64', native_path:'/home/dev/.botsteam-remote/release-a', helper_sha256:'abc'}});
  assert.match(text(remote.body), /only the small helper/);
  assert.match(text(remote.body), /no remote Pi download or installation/);
  assert.doesNotMatch(text(remote.body), /Pi SHA256|undefined|Approve disclosure|Prepare & continue/);
  remote.close(false);
});

const response = data => ({ ok: true, json: async () => data });
const field = (remote, name) => walk(remote.body).find(el => el.name === name);
const button = (remote, label) => walk(remote.body).find(el => el.tagName === 'BUTTON' && el.textContent.startsWith(label));
const flush = async () => { for (let i = 0; i < 8; i++) await tick(); };
const savedHost = (config = {}) => ({ id: 'host', revision: 7, config: { label: 'Build host', hostname: 'build.example', user: 'builder', port: 2222, os: 'linux', arch: 'arm64', shell: 'posix', auth_method: 'key', identity_file: '/keys/build', install_path: '/srv/private', sftp_path: '/mapped/private', ...config } });
function clock() {
  let id = 0; const tasks = new Map();
  return { tasks, setTimeout(fn) { tasks.set(++id, fn); return id; }, clearTimeout(key) { tasks.delete(key); }, async run() { const [key, fn] = tasks.entries().next().value; tasks.delete(key); await fn(); } };
}

test('ready details keep model credentials local, never query Provider disclosure, and retain explicit cleanup consent', async () => {
  const window = load(), calls = [], profile = savedHost();
  const ready = { id: 'live', profile_id: profile.id, stage: 'ready', authority_id: 'authority', epoch: 3 };
  let unknown = [{ run_id: 'run-1', state: 'unknown', authority_id: 'authority', epoch: 4, workspace: { canonical_root: '/srv/app' } }];
  const remote = new window.BotsTeamRemote({ language: () => 'en', api: async (url, options = {}) => {
    calls.push({ url, ...options });
    if (url === '/api/ssh/connections/live') return response(ready);
    if (url === '/api/ssh/connections') return response([ready]);
    if (url === '/api/ssh/profiles') return response([profile]);
    if (url === '/api/ssh/executions') return response(unknown);
    if (url.endsWith('/acknowledge-cleanup')) { unknown = []; return response({}); }
    throw new Error('unexpected ' + url);
  } });
  const manager = new El('div'); await remote.mountManager(manager);
  assert.match(text(manager), /Model calls stay in this App/);
  assert.doesNotMatch(text(manager), /Provider disclosure/);
  assert.doesNotMatch(text(manager), /Choose folder/);
  await remote.manageConnection(ready); await flush();
  assert.match(text(remote.body), /Provider keys are not sent to the SSH host/);
  assert.match(text(remote.body), /Only project file operations and commands run remotely/);
  assert.match(text(remote.body), /SSH connected\. No folder is needed now/);
  assert.ok(button(remote, 'Done'));
  assert.doesNotMatch(text(remote.body), /Choose remote workspace/);
  assert.ok(!calls.some(c => /providers|provider-consent|directories/.test(c.url)), 'details never auto-navigate or query Provider APIs');
  const acknowledge = button(remote, 'Acknowledge manual cleanup');
  assert.ok(acknowledge.disabled); acknowledge.fire('click'); await tick();
  assert.ok(!calls.some(c => c.url.endsWith('/acknowledge-cleanup')));
  const check = walk(remote.body).find(el => el.type === 'checkbox'); check.checked = true; check.fire('change');
  acknowledge.fire('click'); await flush();
  assert.equal(JSON.stringify(calls.find(c => c.url.endsWith('/acknowledge-cleanup')).body), JSON.stringify({ epoch: 4, verified_externally: true }));
  remote.close(false);
});

test('saved host connects without a folder; a later project picker reuses it and preserves the Bot target', async () => {
  const window = load(), calls = [], opened = [], profile = savedHost();
  const ready = { id: 'live', profile_id: profile.id, stage: 'ready', authority_id: 'authority', epoch: 2 };
  let connected = false;
  const remote = new window.BotsTeamRemote({ language: () => 'en', onOpen: (project, target) => opened.push({ project, target }), api: async (url, options = {}) => {
    calls.push({ url, ...options });
    if (url === '/api/ssh/profiles') { assert.ok(!options.method, 'reconnect must not re-save'); return response([profile]); }
    if (url === '/api/ssh/connections') { if (options.method) { connected = true; return response(ready); } return response(connected ? [ready] : []); }
    if (url === '/api/ssh/connections/live') return response(ready);
    if (url === '/api/ssh/executions') return response([]);
    if (url.endsWith('/directories')) return response({ path: '/home/builder', entries: [] });
    if (url === '/api/projects/open-remote') return response({ id: 'project', workspace: { kind: 'ssh', canonical_root: options.body.path } });
    throw new Error('unexpected ' + url);
  } });
  await remote.open({ type: 'bot', id: 'worker' });
  button(remote, 'Connect…').fire('click'); await flush();
  assert.equal(walk(remote.body).filter(el => el.tagName === 'INPUT' || el.tagName === 'SELECT').length, 1);
  assert.match(text(remote.body), /Saved local identity file: \/keys\/build/);
  assert.equal(field(remote, 'credential').required, false);
  assert.ok(button(remote, 'Edit host settings'));
  assert.equal(field(remote, 'credential').disabled, true);
  button(remote, 'Use different credentials').fire('click');
  assert.equal(field(remote, 'credential').disabled, false);
  field(remote, 'credential').value = 'optional-passphrase';
  const form = walk(remote.body).find(el => el.tagName === 'FORM'); form.fire('submit'); form.fire('submit'); await flush();
  const connects = calls.filter(c => c.url === '/api/ssh/connections' && c.method === 'POST');
  assert.equal(connects.length, 1);
  assert.equal(JSON.stringify(connects[0].body), JSON.stringify({ profile_id: 'host', profile_revision: 7, credential: 'optional-passphrase' }));
  assert.equal(calls.filter(c => /directories|open-remote/.test(c.url)).length, 0, 'connecting never browses or opens a folder');
  assert.match(text(remote.body), /SSH connected\. No folder is needed now/);
  assert.doesNotMatch(text(remote.body), /Choose remote workspace|Open remote directory/);
  button(remote, 'Done').fire('click'); await flush();
  assert.equal(remote.dialog, null); assert.equal(opened.length, 0);
  assert.ok(!calls.some(c => c.url.endsWith('/disconnect')), 'finishing connection setup keeps SSH alive');
  await remote.picker({ type: 'bot', id: 'worker' }, () => {}, () => {});
  assert.equal(calls.filter(c => c.url.endsWith('/directories')).length, 0, 'the project picker waits for an explicit folder decision');
  button(remote, 'Choose folder →').fire('click'); await flush();
  assert.match(text(remote.body), /Open remote directory “builder”/);
  button(remote, 'Open remote directory').fire('click'); await flush();
  assert.equal(calls.filter(c => c.url === '/api/ssh/connections' && c.method === 'POST').length, 1, 'creating a project reuses the live connection');
  assert.equal(opened.length, 1); assert.equal(opened[0].target.id, 'worker'); assert.equal(remote.dialog, null);
  assert.equal(profile.config.install_path, '/srv/private'); assert.equal(profile.config.sftp_path, '/mapped/private');
  assert.ok(!calls.some(c => /disconnect|provider-consent|\/providers/.test(c.url)));
});

test('saved host Edit exposes full settings separately and clearing/closing UI never disconnects', async () => {
  const window = load(), calls = [], profile = savedHost();
  const remote = new window.BotsTeamRemote({ language: () => 'en', api: async (url, options = {}) => { calls.push({ url, ...options }); return response([]); } });
  remote.reconnect(profile);
  const secret = field(remote, 'credential'); secret.value = 'not retained';
  button(remote, 'Edit host settings').fire('click'); await flush();
  assert.equal(secret.value, ''); assert.equal(field(remote, 'identity_file').value, '/keys/build');
  assert.equal(field(remote, 'install_path').value, '/srv/private'); assert.equal(field(remote, 'sftp_path').value, '/mapped/private');
  assert.equal(walk(remote.body).find(el => el.tagName === 'DETAILS').open, false);
  field(remote, 'credential').value = 'clear on close'; const password = field(remote, 'credential');
  remote.close(false);
  assert.equal(password.value, ''); assert.equal(remote.timer, null); assert.equal(remote.clearSecret, null); assert.equal(calls.length, 0);
});

test('compact SSH address parsing is strict, supports bracketed IPv6 and derives paths without overwriting custom mappings', async () => {
  const window = load(), calls = [];
  const remote = new window.BotsTeamRemote({ language: () => 'en', api: async (url, options) => { calls.push({ url, ...options }); return response({ id: 'new', revision: 1, config: options.body.config }); } });
  for (const [address, user, hostname, port] of [['builder@build.example', 'builder', 'build.example', 22], ['root@[2001:db8::1]:2222', 'root', '2001:db8::1', 2222], ['dev@[::ffff:192.0.2.1]:65535', 'dev', '::ffff:192.0.2.1', 65535], ['dev@[fe80::1%eth0]', 'dev', 'fe80::1%eth0', 22]]) {
    assert.equal(JSON.stringify(remote.parseAddress(address)), JSON.stringify({ user, hostname, port }));
  }
  remote.makeDialog('SSH'); remote.form(null);
  const advanced = walk(remote.body).find(el => el.tagName === 'DETAILS');
  assert.ok(!walk(advanced).includes(field(remote, 'address')));
  assert.ok(walk(advanced).includes(field(remote, 'label')) && walk(advanced).includes(field(remote, 'hostname')));
  for (const invalid of ['host', 'dev@host:0', 'dev@host:65536', 'dev@host:2e3', 'dev@host:2.5', 'dev@host:', 'dev@host:22/path', 'dev@host;whoami', 'dev@@host', 'dev@bad host', 'dev@-host', 'dev@host..example', 'dev@999.1.1.1', 'dev@2001:db8::1', 'dev@[host]:22', 'dev@[2001:::1]', 'dev@[1:2:3:4:5:6:7:8::]', 'dev@[1:2:3]']) {
    field(remote, 'address').value = invalid; field(remote, 'address').fire('input');
    walk(remote.body).find(el => el.tagName === 'FORM').fire('submit'); await tick();
    assert.match(remote.error.textContent, /Enter user@host:port/, invalid);
    assert.equal(calls.length, 0, invalid);
  }
  field(remote, 'address').value = 'maker@[2001:db8::1]:2200'; field(remote, 'address').fire('input');
  assert.equal(field(remote, 'install_path').value, '/home/maker/.botsteam-remote');
  field(remote, 'identity_file').value = '/keys/new';
  walk(remote.body).find(el => el.tagName === 'FORM').fire('submit', { submitter: { value: 'save' } }); await flush();
  assert.equal(calls.length, 1); assert.equal(calls[0].body.config.hostname, '2001:db8::1'); assert.equal(calls[0].body.config.port, 2200);
  assert.equal(calls[0].body.config.user, 'maker'); assert.equal(calls[0].body.config.install_path, '/home/maker/.botsteam-remote');
  remote.form(savedHost()); field(remote, 'address').value = 'different@other.example'; field(remote, 'address').fire('input');
  assert.equal(field(remote, 'install_path').value, '/srv/private'); assert.equal(field(remote, 'sftp_path').value, '/mapped/private');
  remote.close(false);
});

test('legacy HOME install paths require one explicit form-only update; no automatic profile or filesystem mutation', async () => {
  const window = load(), calls = [];
  const remote = new window.BotsTeamRemote({ language: () => 'en', api: async (url, options) => { calls.push({ url, ...options }); return response({}); } });
  for (const [home, os, user, sftp] of [['/home/builder', 'linux', 'builder', '/home/builder'], ['/Users/maker', 'darwin', 'maker', '/mapped/maker'], ['/root', 'linux', 'root', '/root']]) {
    const profile = savedHost({ os, user, install_path: home, sftp_path: sftp });
    remote.makeDialog('SSH'); remote.form(profile);
    assert.equal(field(remote, 'install_path').value, home); assert.match(text(remote.body), /makes all of HOME private/);
    const warning = walk(remote.body).find(el => el.classList.contains('ssh-warning'));
    assert.equal(walk(warning).filter(el => el.tagName === 'BUTTON').length, 1, 'one corrective form action');
    walk(remote.body).find(el => el.tagName === 'FORM').fire('submit'); await tick();
    assert.equal(calls.length, 0, 'unsafe base is never saved or connected');
    button(remote, 'Update form only').fire('click'); await flush();
    assert.equal(field(remote, 'install_path').value, home + '/.botsteam-remote');
    assert.equal(field(remote, 'sftp_path').value, sftp + '/.botsteam-remote');
    assert.equal(profile.config.install_path, home); assert.equal(profile.config.sftp_path, sftp); assert.equal(calls.length, 0);
  }
  remote.reconnect(savedHost({ install_path: '/home/builder', sftp_path: '/home/builder' }));
  assert.ok(button(remote, 'Connect').disabled); assert.ok(button(remote, 'Edit runtime directory'));
  walk(remote.body).find(el => el.tagName === 'FORM').fire('submit'); await tick(); assert.equal(calls.length, 0);
  remote.close(false);
});

test('folder picker recognizes an entire HOME from the live release parent or profiles and edits only with consent', async () => {
  const window = load(), calls = []; let profile = savedHost({ install_path: '/home/builder', sftp_path: '/home/builder' });
  const ready = { id: 'live', profile_id: 'host', stage: 'ready', install: { native_path: '/home/builder/release-abc' } };
  const remote = new window.BotsTeamRemote({ language: () => 'en', api: async (url, options = {}) => {
    calls.push({ url, ...options });
    if (url === '/api/ssh/profiles') { if (options.method) { profile = { id: 'host', revision: 8, config: options.body.config }; return response(profile); } return response([profile]); }
    if (url === '/api/ssh/connections') return response([ready]);
    if (url === '/api/ssh/executions') return response([]);
    throw new Error('must not access private HOME: ' + url);
  } });
  remote.makeDialog('SSH'); remote.connection = ready;
  for (const status of [ready, { ...ready, install: undefined }]) {
    await remote.directories(status, '');
    assert.match(text(remote.body), /Use \/home\/builder\/\.botsteam-remote/);
    assert.equal(remote.error.textContent, ''); assert.ok(button(remote, 'Edit runtime directory'));
  }
  button(remote, 'Edit runtime directory').fire('click'); await flush();
  assert.equal(walk(remote.body).find(el => el.tagName === 'DETAILS').open, true);
  button(remote, 'Update form only').fire('click'); await flush();
  assert.ok(!calls.some(c => c.method), 'correction has not yet saved or touched remote files');
  walk(remote.body).find(el => el.tagName === 'FORM').fire('submit', { submitter: { value: 'connect' } }); await flush();
  assert.equal(profile.config.install_path, '/home/builder/.botsteam-remote');
  assert.equal(remote.connection.id, 'live'); assert.equal(remote.connection.stage, 'ready');
  assert.ok(!calls.some(c => /directories|disconnect|open-remote/.test(c.url) || c.url === '/api/ssh/connections' && c.method), 'saving a correction never reconnects or navigates an existing ready connection');
  await remote.directories(ready, '');
  assert.match(text(remote.body), /entire account home/, 'live old runtime still blocks until user reconnects');
  assert.equal(calls.filter(c => c.method).length, 1, 'only the explicit profile save mutates anything');
  remote.close(false);
});

test('live HOME warnings remain actionable when profile reads fail and stale profile responses cannot replace a new dialog', async () => {
  const window = load(), calls = [], profile = savedHost({ install_path: '/home/builder', sftp_path: '/home/builder' });
  let fail = true, release;
  const remote = new window.BotsTeamRemote({ language: () => 'en', api: async url => {
    calls.push(url);
    if (fail) throw new Error('profiles offline');
    return new Promise(resolve => { release = () => resolve(response([profile])); });
  } });
  const ready = { id: 'live', profile_id: 'host', stage: 'ready', install: { native_path: '/home/builder/release-abc' } };
  remote.makeDialog('SSH'); await remote.directories(ready, '');
  assert.match(text(remote.body), /Edit runtime directory/); assert.equal(remote.error.textContent, '');
  fail = false; button(remote, 'Edit runtime directory').fire('click'); await tick();
  remote.close(false); remote.makeDialog('New dialog'); remote.body.appendChild(new El('aside'));
  release(); await flush();
  assert.equal(remote.body.children[0].tagName, 'ASIDE'); assert.equal(calls.length, 2);
  remote.close(false);
});

test('trust and installation each re-fetch and keep polling until ready without opening folders', async () => {
  const timers = clock(), window = load(timers), calls = [], profile = savedHost();
  const challenge = { attempt_id: 'attempt', challenge_id: 'challenge', fingerprint: 'SHA256:exact-key', algorithm: 'ssh-ed25519', target: 'build.example:2222' };
  const plan = { manifest_hash: 'manifest', platform: 'linux/arm64', native_path: '/srv/private/release-abc' };
  let status = { id: 'live', profile_id: 'host', stage: 'awaiting_host_key', challenge }, afterPoll = null;
  const remote = new window.BotsTeamRemote({ language: () => 'en', onOpen() {}, api: async (url, options = {}) => {
    calls.push({ url, ...options });
    if (url === '/api/ssh/connections') return response(status);
    if (url.endsWith('/trust')) { afterPoll = { ...status, stage: 'awaiting_install', install: plan }; return response(status); }
    if (url.endsWith('/install')) { afterPoll = { ...status, stage: 'ready' }; return response(status); }
    if (url === '/api/ssh/connections/live') return response(status);
    if (url === '/api/ssh/profiles') return response([profile]);
    if (url === '/api/ssh/executions') return response([]);
    if (url.endsWith('/directories')) return response({ path: '/home/builder', entries: [] });
    throw new Error('unexpected ' + url);
  } });
  remote.makeDialog('SSH'); await remote.action(() => remote.connect(profile, 'passphrase'));
  assert.equal(walk(remote.body).filter(el => el.type === 'checkbox').length, 0, 'trust uses a single explicitly worded button');
  assert.equal(timers.tasks.size, 1);
  const trust = button(remote, 'I verified the full fingerprint'); trust.fire('click'); trust.fire('click'); await flush();
  assert.equal(calls.filter(c => c.url.endsWith('/trust')).length, 1);
  assert.equal(JSON.stringify(calls.find(c => c.url.endsWith('/trust')).body), JSON.stringify({ attempt_id: 'attempt', challenge_id: 'challenge', fingerprint: 'SHA256:exact-key', accept: true }));
  assert.equal(calls.at(-1).url, '/api/ssh/connections/live', 'approval immediately fetches current state');
  assert.equal(timers.tasks.size, 1, 'unchanged asynchronous trust status cannot strand polling');
  status = afterPoll; await timers.run();
  assert.match(text(remote.body), /Approve this install plan/);
  assert.ok(!calls.some(c => c.url.endsWith('/install')), 'install remains a separate approval');
  const install = button(remote, 'Approve this install plan'); install.fire('click'); install.fire('click'); await flush();
  assert.equal(calls.filter(c => c.url.endsWith('/install')).length, 1);
  assert.equal(JSON.stringify(calls.find(c => c.url.endsWith('/install')).body), JSON.stringify({ manifest_hash: 'manifest', platform: 'linux/arm64' }));
  assert.equal(calls.at(-1).url, '/api/ssh/connections/live'); assert.equal(timers.tasks.size, 1);
  status = afterPoll; await timers.run(); await flush();
  assert.match(text(remote.body), /SSH connected\. No folder is needed now/); assert.ok(button(remote, 'Done'));
  assert.equal(calls.filter(c => /directories|open-remote/.test(c.url)).length, 0); assert.equal(timers.tasks.size, 0);
  trust.fire('click'); install.fire('click'); await tick();
  assert.equal(calls.filter(c => c.url.endsWith('/trust') || c.url.endsWith('/install')).length, 2, 'detached approvals cannot be replayed');
  remote.close(false);
});

test('an in-flight poll cannot undo approval progress, and closing pending approvals cannot navigate a replacement dialog', async () => {
  const timers = clock(), window = load(timers), calls = [], profile = savedHost();
  const trust = { id: 'live', profile_id: 'host', stage: 'awaiting_host_key', challenge: { attempt_id: 'a', challenge_id: 'c', fingerprint: 'SHA256:exact' } };
  const installing = { ...trust, stage: 'installing' }; let reads = 0, releasePoll, releaseTrust, delayedTrust = false;
  const remote = new window.BotsTeamRemote({ language: () => 'en', api: async (url, options = {}) => {
    calls.push({ url, ...options });
    if (url === '/api/ssh/connections') return response(trust);
    if (url.endsWith('/trust')) return delayedTrust ? new Promise(resolve => { releaseTrust = () => resolve(response({ ...trust, stage: 'ready' })); }) : response({});
    if (url === '/api/ssh/connections/live') { if (++reads === 1) return new Promise(resolve => { releasePoll = () => resolve(response(trust)); }); return response(installing); }
    throw new Error('unexpected ' + url);
  } });
  remote.makeDialog('SSH'); await remote.action(() => remote.connect(profile, ''));
  const pendingPoll = timers.run(); await tick();
  button(remote, 'I verified the full fingerprint').fire('click'); await flush();
  assert.equal(remote.connection.stage, 'installing'); assert.equal(timers.tasks.size, 1);
  releasePoll(); await pendingPoll; assert.equal(remote.connection.stage, 'installing'); assert.equal(timers.tasks.size, 1);
  delayedTrust = true; remote.watch(trust);
  button(remote, 'I verified the full fingerprint').fire('click'); await tick();
  remote.close(false); assert.equal(timers.tasks.size, 0); assert.equal(remote.clearSecret, null);
  remote.makeDialog('Replacement'); remote.body.appendChild(new El('aside'));
  releaseTrust(); await flush();
  assert.equal(remote.body.children[0].tagName, 'ASIDE'); assert.equal(reads, 2);
  assert.ok(!calls.some(c => /directories|disconnect/.test(c.url)));
  remote.close(false);
});

test('closing during SSH authentication clears credentials and prevents stale navigation', async () => {
  const window = load(), calls = [], profile = savedHost(); let release;
  const remote = new window.BotsTeamRemote({ language: () => 'en', api: async (url, options = {}) => {
    calls.push({url,...options}); assert.equal(url, '/api/ssh/connections'); assert.equal(options.method,'POST');
    return new Promise(resolve => { release = () => resolve(response({id:'late',stage:'ready'})); });
  } });
  remote.reconnect(profile); const secret = field(remote,'credential'); secret.value='discard-me';
  walk(remote.body).find(el => el.tagName === 'FORM').fire('submit'); await flush();
  assert.equal(secret.value,''); assert.equal(remote.clearSecret,null);
  remote.close(false); assert.equal(remote.timer,null);
  remote.makeDialog('Replacement'); release(); await flush();
  assert.equal(calls.length,1); assert.equal(remote.body.children.length,0); assert.equal(remote.clearSecret,null);
  remote.close(false);
});

test('new compact host setup finishes without a folder; stale ready responses cannot replace a new target', async () => {
  for (const stale of [false, true]) {
    const window = load(), calls = [], opened = []; let profile, release;
    const ready = { id: 'new-connection', profile_id: 'new-host', stage: 'ready', install: { native_path: '/home/runner/.botsteam-remote/release-abc' } };
    const remote = new window.BotsTeamRemote({ language: () => 'en', onOpen: (...args) => opened.push(args), api: async (url, options = {}) => {
      calls.push({ url, ...options });
      if (url === '/api/ssh/profiles') { if (options.method) { profile = { id: 'new-host', revision: 1, config: options.body.config }; return response(profile); } return response([profile]); }
      if (url === '/api/ssh/connections') {
        if (!options.method) return response([]);
        return stale ? new Promise(resolve => { release = () => resolve(response(ready)); }) : response(ready);
      }
      if (url === '/api/ssh/pi-archives') return response({ assets: [{ platform: 'linux/amd64', cached: true }] });
      if (url === '/api/ssh/executions') return response([]);
      if (url.endsWith('/directories')) return response({ path: '/home/runner', entries: [] });
      throw new Error('unexpected ' + url);
    } });
    remote.target = { type: 'bot', id: 'original' }; remote.makeDialog('SSH'); remote.form(null);
    field(remote, 'address').value = 'runner@build.example'; field(remote, 'address').fire('input');
    field(remote, 'identity_file').value = '/keys/runner'; field(remote, 'credential').value = 'temporary';
    walk(remote.body).find(el => el.tagName === 'FORM').fire('submit'); await flush();
    assert.equal(profile.config.label, 'runner@build.example:22');
    assert.equal(profile.config.install_path, '/home/runner/.botsteam-remote'); assert.equal(remote.clearSecret, null);
    if (stale) {
      remote.close(false); remote.target = { type: 'bot', id: 'replacement' }; remote.makeDialog('Replacement'); remote.body.appendChild(new El('aside'));
      release(); await flush();
      assert.equal(remote.body.children[0].tagName, 'ASIDE'); assert.equal(remote.target.id, 'replacement'); assert.equal(remote.clearSecret, null);
    } else {
      assert.match(text(remote.body), /SSH connected\. No folder is needed now/); assert.ok(button(remote, 'Done')); assert.equal(remote.target.id, 'original');
    }
    assert.equal(calls.filter(c => /directories|open-remote/.test(c.url)).length, 0, 'host setup never browses or opens a folder');
    assert.equal(opened.length, 0, 'ready never opens a project without a folder decision');
    remote.close(false);
  }
});

test('backend private_install_base_is_account_home failures expose an explicit runtime edit, never a bypass or automatic save', async () => {
  const window = load(), calls = [], profile = savedHost({ install_path: '/home/builder', sftp_path: '/home/builder' });
  const remote = new window.BotsTeamRemote({ language: () => 'en', api: async (url, options = {}) => { calls.push({ url, ...options }); assert.equal(url, '/api/ssh/profiles'); assert.ok(!options.method); return response([profile]); } });
  remote.makeDialog('SSH');
  remote.watch({ id: 'failed', profile_id: 'host', stage: 'error', reason: 'private_install_base_is_account_home: use .botsteam-remote' });
  assert.equal(calls.length, 0); assert.ok(button(remote, 'Edit runtime directory'));
  button(remote, 'Edit runtime directory').fire('click'); await flush();
  assert.match(text(remote.body), /makes all of HOME private/); assert.ok(button(remote, 'Update form only'));
  assert.equal(field(remote, 'install_path').value, '/home/builder'); assert.equal(calls.length, 1);
  assert.equal(walk(remote.body).find(el => el.tagName === 'DETAILS').open, true);
  remote.close(false);
});

test('ready reconnect checks only matching cleanup receipts once; missing proof stays actionable', async () => {
  const window = load(), calls = [], ready = {id:'live',stage:'ready',epoch:3,authority_id:'host'};
  const rows = [{run_id:'old-good',epoch:'1:nonce',state:'unknown',authority_id:'host'}, {run_id:'old-missing',epoch:'2:nonce',state:'unknown',authority_id:'host'}, {run_id:'other-host',state:'unknown',authority_id:'other'}];
  const remote = new window.BotsTeamRemote({language:()=> 'en',api:async(url,options={})=>{
    calls.push({url,...options});
    if(url==='/api/ssh/executions')return {ok:true,json:async()=>rows};
    return url.includes('old-good')?{ok:true,json:async()=>({status:'engine_verified_receipt'})}:{ok:false,status:409,json:async()=>({error:'missing receipt'})};
  }});
  remote.makeDialog('SSH'); remote.renderStatus(ready);
  for(let i=0;i<8;i++)await tick();
  assert.equal(calls.filter(c=>c.method==='POST').length,2);
  assert.match(text(remote.body),/1 old Run\(s\) reconciled/);
  assert.match(text(remote.body),/old-missing/); assert.doesNotMatch(text(remote.body),/other-host/);
  assert.ok(!calls.some(c=>/acknowledge|shell|\/connections$|\/directories/.test(c.url)));
  remote.renderStatus(ready); for(let i=0;i<8;i++)await tick();
  assert.equal(calls.filter(c=>c.method==='POST').length,2,'rerender never repeats automatic requests');
  const manual=walk(remote.body).find(el=>el.tagName==='BUTTON'&&el.textContent==='Acknowledge manual cleanup');
  assert.ok(manual.disabled,'manual clearance is never selected automatically');
  remote.close(false);
});

test('closing reconnect view stops follow-up checks and ignores the late response', async () => {
  const window=load(),calls=[];let finish;
  const ready={id:'live',stage:'ready',epoch:3,authority_id:'host'};
  const remote=new window.BotsTeamRemote({language:()=> 'en',api:async(url,options={})=>{
    calls.push({url,...options});
    if(url==='/api/ssh/executions')return {ok:true,json:async()=>['a','b'].map(run_id=>({run_id,state:'unknown',epoch:'old',authority_id:'host'}))};
    return new Promise(resolve=>{finish=()=>resolve({ok:true,json:async()=>({status:'engine_verified_receipt'})});});
  }});
  remote.makeDialog('SSH');remote.renderStatus(ready);for(let i=0;i<4;i++)await tick();
  remote.close(false);finish();for(let i=0;i<4;i++)await tick();
  assert.equal(calls.filter(c=>c.method==='POST').length,1);assert.equal(remote.dialog,null);
});

test('reconnect defaults to the vault and ignores residual input unless explicitly overridden', async () => {
  for (const auth_method of ['key','password']) {
    const window=load(), calls=[], profile=savedHost({auth_method});
    const remote=new window.BotsTeamRemote({language:()=> 'en',api:async(url,options={})=>{calls.push({url,...options});return response({id:'attempt',stage:'error',reason:'fixture'});}});
    remote.reconnect(profile); const input=field(remote,'credential');
    assert.equal(input.disabled,true); assert.equal(input.closest('label').hidden,true);
    input.value='residual-login-password'; walk(remote.body).find(el=>el.tagName==='FORM').fire('submit'); await flush();
    assert.equal(calls[0].body.credential,''); assert.equal(input.value,'');
    remote.reconnect(profile); button(remote,'Use different credentials').fire('click');
    field(remote,'credential').value='intentional-credential'; walk(remote.body).find(el=>el.tagName==='FORM').fire('submit'); await flush();
    assert.equal(calls[1].body.credential,'intentional-credential');
    remote.reconnect(profile); button(remote,'Use different credentials').fire('click');field(remote,'credential').value='discard';button(remote,'Use saved credentials').fire('click');
    assert.equal(field(remote,'credential').value,'');assert.equal(field(remote,'credential').disabled,true);remote.close(false);
  }
});

test('helper packaging omits UI commit metadata but still verifies actual helper bytes', () => {
  const build=fs.readFileSync(path.join(__dirname,'../cmd/remote-assets/main.go'),'utf8');
  assert.match(build,/"-trimpath", "-buildvcs=false"/);
  assert.match(build,/sha256\.Sum256\(b\)/);
  const install=fs.readFileSync(path.join(__dirname,'../internal/remotessh/install.go'),'utf8');
  assert.match(install,/releaseReusable\(ctx, sf, remote/);assert.match(install,/stale installation consent/);
});
