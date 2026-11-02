// SSH dialog regressions with a minimal fake DOM (no browser): credential
// survives the explicit official-Pi download decision, and workspace helpers
// never invent a local root for remote projects.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const path = require('path');
const vm = require('vm');

class El {
  constructor(tag) { this.tagName = tag.toUpperCase(); this.children = []; this.listeners = {}; this.dataset = {}; this.attrs = {}; this.value = ''; this.textContent = ''; this.className = ''; this.hidden = false; this.disabled = false; this.classList = { add: c => { this.className += ' ' + c; }, contains: c => this.className.split(/\s+/).includes(c) }; }
  append(...kids) { for (const k of kids) this.appendChild(k); }
  appendChild(k) { k.parent = this; this.children.push(k); return k; }
  replaceChildren(...kids) { this.children = []; this.append(...kids); }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return this.attrs[k] ?? null; }
  removeAttribute(k) { delete this.attrs[k]; }
  querySelector() { return null; }
  querySelectorAll(selector) { return walk(this).slice(1).filter(el => selector === 'input[type="password"]' ? el.tagName === 'INPUT' && el.type === 'password' : selector.split(', ').some(tag => el.tagName === tag.toUpperCase())); }
  closest() { return this.parent || new El('label'); }
  focus() {}
  showModal() {}
  remove() {}
  fire(type, event = {}) { for (const fn of this.listeners[type] || []) fn({ preventDefault() {}, ...event }); }
}
const walk = (el, out = []) => { out.push(el); for (const k of el.children) walk(k, out); return out; };
const text = el => walk(el).map(e => e.textContent).join(' ');
const tick = () => new Promise(r => setTimeout(r, 0));

function load() {
  const document = { body: new El('body'), activeElement: null, createElement: tag => new El(tag) };
  const window = { webkit: undefined };
  const context = { window, document, setTimeout, clearTimeout, console };
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/remote.js'), 'utf8'), context);
  return window;
}

test('passphrase is still sent after the official Pi download is confirmed', async () => {
  const window = load();
  const calls = [];
  const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });
  const api = async (url, options = {}) => {
    calls.push({ url, method: options.method || 'GET', body: options.body });
    if (url === '/api/ssh/pi-archives' && !options.method) return reply(200, { version: '1.4.0', assets: [{ platform: 'linux/amd64', cached: false, url: 'https://example.invalid/pi.tgz', bytes: 1048576, sha256: 'ab' }] });
    if (url === '/api/ssh/pi-archives') return reply(200, { cached: true });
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
  assert.match(text(remote.body), /Prepare & continue/);
  assert.ok(!calls.some(c => c.url === '/api/ssh/connections' && c.method === 'POST'), 'no connection before the explicit download decision');
  walk(remote.body).find(e => e.tagName === 'BUTTON' && e.textContent.startsWith('Prepare & continue')).fire('click');
  for (let i = 0; i < 8; i++) await tick();
  const download = calls.find(c => c.url === '/api/ssh/pi-archives' && c.method === 'POST');
  assert.equal(JSON.stringify(download.body), JSON.stringify({ platform: 'linux/amd64', confirm_download: true }));
  const connect = calls.find(c => c.url === '/api/ssh/connections' && c.method === 'POST');
  assert.ok(connect, 'connects after the download');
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

test('Pi preparation reuses a verified local cache without any download or extra decision', async () => {
  const window = load(), calls = []; let continued = 0;
  const remote = new window.BotsTeamRemote({ language: () => 'en', api: async (url, options) => {
    calls.push({ url, options }); return { ok: true, json: async () => ({ assets: [{ platform: 'linux/amd64', cached: true }] }) };
  } });
  remote.makeDialog('SSH'); await remote.ensurePi('linux/amd64', () => { continued++; });
  assert.equal(continued, 1); assert.equal(calls.length, 1); assert.equal(calls[0].options, undefined);
  remote.close(false);
});
