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
  querySelectorAll() { return []; }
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
  assert.match(text(remote.body), /Download & verify/);
  assert.ok(!calls.some(c => c.url === '/api/ssh/connections'), 'no connection before the explicit download decision');
  walk(remote.body).find(e => e.tagName === 'BUTTON' && e.textContent.startsWith('Download & verify')).fire('click');
  for (let i = 0; i < 8; i++) await tick();
  const download = calls.find(c => c.url === '/api/ssh/pi-archives' && c.method === 'POST');
  assert.equal(JSON.stringify(download.body), JSON.stringify({ platform: 'linux/amd64', confirm_download: true }));
  const connect = calls.find(c => c.url === '/api/ssh/connections');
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
