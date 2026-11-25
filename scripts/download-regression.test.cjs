const fs = require('node:fs'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');
const main = fs.readFileSync(path.join(__dirname, '../desktop/main.cjs'), 'utf8');

test('the desktop UI saves only explicit workspace files, generated images and selected team templates', () => {
  const source = main.match(/function downloadAllowed\(url, baseURL\) \{[\s\S]*?\n\}/);
  assert.ok(source, 'downloadAllowed is defined');
  const downloadAllowed = new Function(`${source[0]}; return downloadAllowed;`)();
  const base = 'http://127.0.0.1:8099/';
  assert.equal(downloadAllowed('http://127.0.0.1:8099/api/files/download?project_id=R&path=a.apk', base), true);
  const image = '/api/tasks/task_fixture/images/image_' + 'a'.repeat(32);
  assert.equal(downloadAllowed(base.slice(0,-1)+image+'?download=1', base), true);
  for (const url of [base.slice(0,-1)+image, base.slice(0,-1)+image+'?download=0', 'https://example.com'+image+'?download=1', base.slice(0,-1)+image+'/other?download=1', 'http://user:pass@127.0.0.1:8099'+image+'?download=1']) assert.equal(downloadAllowed(url, base), false, url);
  for (const url of ['http://127.0.0.1:8099/api/file?project_id=R&path=a', 'http://127.0.0.1:8099/x.zip', 'https://example.com/api/files/download', 'http://127.0.0.1:9999/api/files/download', 'not a url'])
    assert.equal(downloadAllowed(url, base), false, url);
  assert.equal(downloadAllowed(base+'api/team-templates/export?employee_id=bot_backend&employee_id=bot_frontend',base),true);
  for (const url of [base+'api/team-templates/export',base+'api/team-templates/export?employee_id=../secret',base+'api/team-templates/export?employee_id=bot_backend&path=secret','https://example.com/api/team-templates/export?employee_id=bot_backend','blob:'+base+'team']) assert.equal(downloadAllowed(url,base),false,url);
  const attachment = base+'api/attachments/att_'+'a'.repeat(48);
  assert.equal(downloadAllowed(attachment+'?project_id=A&download=1',base),true);
  for (const suffix of ['', '?download=1', '?project_id=A', '?project_id=A&download=0', '?project_id=A&download=1&path=secret', '?project_id=A&project_id=B&download=1', '?project_id=A&download=1&download=1']) assert.equal(downloadAllowed(attachment+suffix,base),false,suffix);
  assert.equal(downloadAllowed(attachment.replace('127.0.0.1:8099','example.com')+'?project_id=A&download=1',base),false);
  const handler = main.slice(main.indexOf("uiSession.on('will-download'"), main.indexOf("uiSession.webRequest"));
  assert.match(handler, /if \(!downloadAllowed\(item\.getURL\(\), baseURL\)\) \{ event\.preventDefault\(\); return; \}/);
  assert.doesNotMatch(handler, /setSavePath/, 'the user chooses where to save');
});

const vm = require('node:vm');
function statusFixture(desktop = true) {
  const listeners = {}, timers = []; let version = 0, text = '', error = false, scope = 'one', random = 0;
  const window = { addEventListener: (name, fn) => { listeners[name] = fn; }, crypto: { getRandomValues: bytes => bytes.fill(++random) } };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/download-status.js'), 'utf8'), { window, Uint8Array, Array, setTimeout: (fn, delay) => timers.push({fn, delay}) });
  const notice = (message, isError = false) => { text = message; error = isError; return ++version; };
  const controller = window.BotsTeamDownloadStatus.create({ notice, isCurrent: v => v === version, scope: () => scope, english: () => true, desktop: () => desktop });
  return { controller, notice, state: (id, state) => listeners['botsteam-download-state']({ detail: {id, state} }), run: delay => { const selected = timers.filter(t => t.delay === delay); for (const timer of selected) timers.splice(timers.indexOf(timer), 1); for (const timer of selected) timer.fn(); }, setScope: value => { scope = value; }, current: () => ({text, error}) };
}

test('tracked downloads show actual completion, cancellation or failure and do not revive stale notices', () => {
  const f = statusFixture();
  let id = f.controller.start('a.apk'); assert.match(f.current().text, /^Downloading/);
  f.state(id, 'completed'); assert.equal(f.current().text, 'Downloaded a.apk.');
  f.run(5000); assert.equal(f.current().text, ''); f.run(30000); assert.equal(f.current().text, '');
  id = f.controller.start('b.apk'); f.state(id, 'cancelled'); assert.equal(f.current().text, '');
  id = f.controller.start('c.apk'); f.state(id, 'interrupted'); assert.match(f.current().text, /Download failed/); assert.equal(f.current().error, true);
  id = f.controller.start('old.apk'); const next = f.controller.start('new.apk'); f.state(id, 'completed'); assert.match(f.current().text, /new.apk/);
  f.notice('Important error', true); f.state(next, 'completed'); f.run(30000); assert.equal(f.current().text, 'Important error');
  id = f.controller.start('other.apk'); f.setScope('two'); f.state(id, 'completed'); assert.equal(f.current().text, '');
});

test('unobservable browser downloads and missing desktop callbacks never claim completion or stay downloading forever', () => {
  const browser = statusFixture(false); assert.equal(browser.controller.start('a.apk'), ''); assert.match(browser.current().text, /Download requested/); browser.run(5000); assert.equal(browser.current().text, '');
  const f = statusFixture(); const id = f.controller.start('a.apk'); f.run(30000); assert.match(f.current().text, /Download requested/); f.run(5000); assert.equal(f.current().text, ''); f.state(id, 'completed'); assert.equal(f.current().text, 'Downloaded a.apk.');
});

test('desktop forwards only matching app downloads and retains save dialog and notifications', () => {
  const handler = main.slice(main.indexOf("uiSession.on('will-download'"), main.indexOf("uiSession.webRequest"));
  let callback, done, prevented = false; const sent = [], contents = {getURL: () => 'http://127.0.0.1:8099/', mainFrame: {send: (...args) => sent.push(args)}};
  const win = {webContents: contents, isDestroyed: () => false};
  const uiSession = {on: (_event, fn) => { callback = fn; }};
  const Notification = class { static isSupported() { return false; } };
  new Function('uiSession', 'downloadAllowed', 'win', 'baseURL', 'Notification', 'path', 'prefs', 'shell', handler)(uiSession, url => new URL(url).origin === 'http://127.0.0.1:8099', win, 'http://127.0.0.1:8099/', Notification, path, {}, {});
  const makeItem = url => ({getURL: () => url, once: (_event, fn) => {done = fn;}});
  const url = 'http://127.0.0.1:8099/api/files/download?bt_download_id=' + 'a'.repeat(32);
  callback({preventDefault: () => {prevented = true;}}, makeItem(url), contents); done(null, 'completed');
  assert.equal(sent.length, 1); assert.equal(sent[0][0], 'botsteam:download-state'); assert.equal(sent[0][1].state, 'completed');
  callback({}, makeItem(url), {}); done(null, 'completed'); assert.equal(sent.length, 1);
  callback({}, makeItem(url + '&bt_download_id=' + 'b'.repeat(32)), contents); done(null, 'completed'); assert.equal(sent.length, 1);
  callback({preventDefault: () => {prevented = true;}}, makeItem('https://example.com/a'), contents); assert.equal(prevented, true);
});

test('cancelling the download confirmation clears only its own preflight notice', async () => {
  const app = fs.readFileSync(path.join(__dirname, '../web/app.js'), 'utf8');
  const source = app.slice(app.indexOf('  async function downloadRemote('), app.indexOf('\n\n\n  // --- Modals', app.indexOf('  async function downloadRemote(')));
  assert.ok(source.includes('async function downloadRemote'));
  const create = new Function(`
    let currentLang='en', currentProject={id:'p'}, noticeVersion=0, text='', downloadBusy=false;
    const window={BotsTeamWorkspace:{isRemote:()=>false,has:()=>true}};
    const draftKey=()=> 'scope', showNotice=message=>{text=message;return ++noticeVersion};
    const apiFetch=async()=>({ok:true,json:async()=>({name:'fixture.apk',bytes:1})});
    const formatBytes=()=> '1 B', confirm=()=>false;
    ${source}
    return {run:downloadRemote, text:()=>text};
  `);
  const f = create(); await f.run('fixture.apk'); assert.equal(f.text(), '');
});
