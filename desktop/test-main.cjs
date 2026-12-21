'use strict';
const { app, BrowserWindow, ipcMain, nativeImage, Menu, clipboard } = require('electron');
const assert = require('node:assert/strict');
const http = require('node:http');
const path = require('node:path');
const fs = require('node:fs');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { DatabaseSync } = require('node:sqlite');
const { exportLegacyUI, importUIState, IMPORT_FILE, COMPLETE_FILE } = require('./legacy-ui.cjs');
const { gracefulQuit } = require('./lifecycle.cjs');
const { randomBytes } = require('node:crypto');
if (!process.env.BOTSTEAM_DATA_HOME) throw new Error('Tests require an isolated data home');
app.setPath('userData', process.env.BOTSTEAM_DATA_HOME);
app.setPath('sessionData', process.env.BOTSTEAM_DATA_HOME);
const { BrowserHost, guestURLAllowed, guestSubresourceAllowed, guestFrameAllowed, trustedAppSender } = require('./browser-host.cjs');
const { HostBridge } = require('./bridge.cjs');
const { copyRemoteAccessToken, copyRemoteConnection } = require('./remote-access.cjs');
const { webLinkMenu, openWebExternal } = require('./external-links.cjs');
const { fileLinkMenu, fileAction } = require('./file-actions.cjs');
const { installUIPermissions } = require('./ui-permissions.cjs');
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
const listen = server => new Promise(resolve => server.listen(0, '127.0.0.1', () => resolve(`http://127.0.0.1:${server.address().port}`)));
let host, bridge, win, attacker, api, fixture;
app.whenReady().then(async () => {
  const token = randomBytes(32).toString('hex');
  let apiRequests = 0, authenticated = 0, queued = [], replies = [], states = [], nativeCalls = 0, rejectedStates = 0;
  // Mirrors Go's browserhost.State decoded with DisallowUnknownFields.
  const GO_STATE_FIELDS = ['can_go_back', 'can_go_forward', 'scope', 'title', 'url'];
  api = http.createServer(async (req, res) => {
    if (req.url.startsWith('/api/browser-host/')) {
      if (req.headers.authorization !== `Bearer ${token}`) { res.writeHead(401); res.end(); return; }
      assert(!req.url.includes(token));
      authenticated++;
      if (req.url === '/api/browser-host/poll?ready=1') { res.writeHead(204); res.end(); return; }
      if (req.url.endsWith('/poll')) {
        if (queued.length) { res.setHeader('Content-Type', 'application/json'); res.end(JSON.stringify(queued.shift())); }
        else { res.writeHead(204); res.end(); }
      } else {
        let raw = ''; for await (const chunk of req) raw += chunk;
        assert(!raw.includes(token));
        const body = JSON.parse(raw);
        if (req.url.endsWith('/result')) replies.push(body);
        else if (Object.keys(body).some(key => !GO_STATE_FIELDS.includes(key))) { rejectedStates++; res.writeHead(400); res.end(); return; }
        else states.push(body);
        res.writeHead(204); res.end();
      }
      return;
    }
    if (req.url.startsWith('/api/')) { apiRequests++; res.end('PRIVATE API'); return; }
    res.setHeader('Content-Type', 'text/html');
    res.end('<!doctype html><title>App fixture</title><input id="app-input"><script>window.states=[];addEventListener("botsteam-browser-state",e=>states.push(e.detail))</script>');
  });
  const baseURL = await listen(api);
  fixture = http.createServer((req, res) => {
    if (req.url === '/fail') { req.socket.destroy(); return; }
    // Near-silent tone (about -66 dBFS): above Chromium's audible threshold, inaudible in practice.
    if (req.url.startsWith('/audio')) {
      res.setHeader('Content-Type', 'text/html');
      res.end('<!doctype html><title>Audio</title><script>const ctx=new AudioContext(),o=ctx.createOscillator(),g=ctx.createGain();g.gain.value=0.0005;o.connect(g).connect(ctx.destination);o.start();</script>');
      return;
    }
    if (req.url === '/redirect-api') { res.writeHead(302, { Location: baseURL + '/api/private' }); res.end(); return; }
    // React-style value tracker: a script .value assignment is ignored, real editing input is not.
    if (req.url === '/form') {
      res.setHeader('Content-Type', 'text/html');
      res.end(`<!doctype html><title>Form</title>
        <form onsubmit="event.preventDefault();window.submitted=document.getElementById('q').value"><label>Query<input id="q"></label></form>
        <label>Secret<input type="password" value="hunter2-secret"></label><label>Agree<input type="checkbox" checked></label>
        <label>Color<select id="color"><option value="r">Red</option><option value="b">Blue</option></select></label>
        <div id="notes" contenteditable="true" role="textbox" aria-label="Notes">old notes</div>
        <script>const q=document.getElementById('q'),native=Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value');let tracked='';
        Object.defineProperty(q,'value',{configurable:true,get(){return native.get.call(this)},set(v){tracked=String(v);native.set.call(this,v)}});
        window.state='';q.addEventListener('input',()=>{const v=native.get.call(q);if(v!==tracked){tracked=v;window.state=v}});
        window.keys=[];addEventListener('keydown',e=>keys.push((e.ctrlKey?'C-':'')+e.key));</script>`);
      return;
    }
    res.setHeader('Content-Type', 'text/html');
    setTimeout(() => res.end(`<!doctype html><title>Fixture ${req.url}</title>
      <label>Name<input id="name"></label><button onclick="window.clicks=(window.clicks||0)+1">Increment</button>
      <main style="height:4000px">Local Chromium fixture</main><script>window.marker=${JSON.stringify(req.url)};console.log('fixture loaded')</script>`), 60);
  });
  const fixtureURL = await listen(fixture);
  win = new BrowserWindow({ show: false, width: 1200, height: 820, webPreferences: {
    preload: path.join(__dirname, 'preload.cjs'), sandbox: true, contextIsolation: true, nodeIntegration: false,
    partition: 'test-app-ui',
  } });
  win.webContents.session.setPermissionRequestHandler((_wc, _permission, callback) => callback(false));
  win.webContents.session.setPermissionCheckHandler(() => false);
  host = new BrowserHost({ window: win, baseURL, isolated: true, onState: state => {
    bridge?.state(state);
    if (!win.isDestroyed()) win.webContents.mainFrame.send('botsteam:browser-state', state);
  } });
  bridge = new HostBridge({ baseURL, token, host });
  queued.push({ id: 'must-not-consume-on-readiness' });
  const readyAt = Date.now();
  assert.equal((await bridge.request('/api/browser-host/poll?ready=1', undefined, 1500)).status, 204);
  assert(Date.now() - readyAt < 1000); assert.equal(queued.length, 1); queued.length = 0;
  const foreignBridge = new HostBridge({ baseURL, token: 'wrong-token', host });
  const deniedReady = await foreignBridge.request('/api/browser-host/poll?ready=1', undefined, 1500);
  assert.equal(deniedReady.status, 401); await deniedReady.body?.cancel();
  const copiedTokens = [];
  for (const channel of ['botsteam:choose-directory', 'botsteam:set-language', 'botsteam:browser-panel', 'botsteam:copy-remote-token', 'botsteam:copy-remote-connection']) {
    ipcMain.handle(channel, (event, input) => {
      if (!trustedAppSender(event, win, baseURL)) throw new Error('IPC denied');
      if (channel === 'botsteam:browser-panel') return host.panel(input);
      if (channel === 'botsteam:copy-remote-token') return copyRemoteAccessToken(input, { writeText: text => copiedTokens.push(text) });
      if (channel === 'botsteam:copy-remote-connection') return copyRemoteConnection(input, { writeText: text => copiedTokens.push(text) });
      nativeCalls++; return { ok: true };
    });
  }
  await win.loadURL(baseURL);
  // Exercise the real settings controller/preload/IPC despite denied browser
  // clipboard permissions. The native sink is fake: no system clipboard I/O.
  await win.webContents.executeJavaScript(fs.readFileSync(path.join(__dirname, '../web/dom.js'), 'utf8'));
  await win.webContents.executeJavaScript(fs.readFileSync(path.join(__dirname, '../web/remote-access.js'), 'utf8'));
  const tokenCopied = await win.webContents.executeJavaScript(`(async () => {
    const root = document.createElement('div'); root.id = 'remote-access-settings'; document.body.append(root);
    const controller = new window.BotsTeamRemoteAccess({ language: () => 'en', api: async () => ({ ok: true,
      json: async () => ({ enabled: true, token: 'bt_' + 'a'.repeat(64), revision: 1, public_url: 'https://bots.example.com' }) }) });
    await controller.load(); await controller.copyToken(); const message = controller.status.textContent;
    await controller.copyConnection();
    return { message, phoneMessage: controller.status.textContent, masked: controller.token.type === 'password' };
  })()`);
  assert.equal(tokenCopied.masked, true); assert.match(tokenCopied.message, /Token copied/);
  assert.match(tokenCopied.phoneMessage, /Connection details copied/);
  assert.deepEqual(copiedTokens, ['bt_' + 'a'.repeat(64), 'BOTSTEAM-CONNECT-1\nhttps://bots.example.com\nbt_' + 'a'.repeat(64)]);
  // Real preload/IPC + native Menu construction; never launch the OS browser.
  const externalOpens = [], linkMenuLabels = [];
  let linkMenuAction = 'cancel';
  const menuDriver = { buildFromTemplate(template) {
    const menu = Menu.buildFromTemplate(template); linkMenuLabels.push(menu.items[0].label);
    return { popup({ callback }) { if (linkMenuAction === 'open') menu.items[0].click(); callback(); } };
  } };
  for (const channel of ['botsteam:web-link-menu', 'botsteam:open-web-external']) {
    ipcMain.handle(channel, (event, value) => {
      if (!trustedAppSender(event, win, baseURL)) throw new Error('IPC denied');
      return channel === 'botsteam:web-link-menu'
        ? webLinkMenu({ Menu: menuDriver, window: win, url: value?.url, language: value?.language })
        : openWebExternal({ openExternal: async url => externalOpens.push(url) }, value?.url);
    });
  }
  await win.webContents.executeJavaScript(fs.readFileSync(path.join(__dirname, '../web/file-actions.js'), 'utf8'));
  await win.webContents.executeJavaScript(fs.readFileSync(path.join(__dirname, '../web/workbench.js'), 'utf8'));
  installUIPermissions(win, baseURL); // Same permission policy as the production window.
  if (process.env.BOTSTEAM_CLIPBOARD_TEST === '1') {
    win.show(); win.focus();
    for (let i = 0; i < 100 && !await win.webContents.executeJavaScript('document.hasFocus()'); i++) await sleep(20);
    assert.equal(await win.webContents.executeJavaScript('document.hasFocus()'), true);
    win.webContents.session.setPermissionRequestHandler((_wc, _permission, callback) => callback(false));
    win.webContents.session.setPermissionCheckHandler(() => false);
    const denied = await win.webContents.executeJavaScript(`navigator.clipboard.writeText('permission regression').then(()=>'',e=>e.message)`, true);
    assert.match(denied, /denied/i, 'old blanket denial reproduces failure even with focus');
    installUIPermissions(win, baseURL);
    const source = '<script>literal & 雪</script>\n  indented';
    for (const lexer of [true, false]) {
      if (lexer) await win.webContents.executeJavaScript(fs.readFileSync(path.join(__dirname, '../web/vendor/marked.umd.js'), 'utf8'));
      else await win.webContents.executeJavaScript('window.marked = undefined');
      clipboard.writeText('clipboard regression sentinel'); // Never read existing clipboard contents.
      const copied = await win.webContents.executeJavaScript(`(async () => {
        const root = document.createElement('div'); document.body.append(root);
        window.BotsTeamMessages.render(root, ${JSON.stringify('```html\n' + source + '\n```')}, {english:true});
        const button = root.querySelector('.message-code-copy'), code = root.querySelector('pre code').textContent;
        button.click();
        for (let i = 0; i < 100 && button.disabled; i++) await new Promise(resolve => setTimeout(resolve, 10));
        const label = button.textContent; root.remove(); return {label, code};
      })()`, true);
      assert.equal(copied.label, 'Copied', 'code block copy must work with production permissions');
      assert.equal(clipboard.readText(), copied.code);
      assert.equal(copied.code.trimEnd(), source);
    }
    assert.equal(await win.webContents.executeJavaScript(`navigator.clipboard.readText().then(()=>false,()=>true)`, true), true, 'clipboard reads remain denied');
    console.log('Code copy: old policy denied with focus; fixed policy preserves real clipboard Unicode/HTML/indentation, lexer + fallback; reads denied.');
  }
  await win.webContents.executeJavaScript('window.marked = undefined');
  await win.webContents.executeJavaScript(`(() => {
    window.BotsTeamWorkspace = { isRemote: () => false };
    window.linkNavigations = []; window.linkNotices = [];
    const owner = Object.create(window.BotsTeamWorkbench.prototype);
    owner.sequence = 0; owner.options = { project: () => ({id:'fixture'}), browserContext: () => ({conversation_id:'chat'}), language: () => 'en', notice: value => linkNotices.push(value) };
    window.workbench = owner;
    const root = document.createElement('div'); root.id = 'link-test'; document.body.append(root);
    window.BotsTeamMessages.render(root, '[Docs](https://example.invalid/docs)', {openUrl: url => linkNavigations.push(url)});
    root.querySelector('a').click();
  })()`);
  assert.deepEqual(await win.webContents.executeJavaScript('linkNavigations'), ['https://example.invalid/docs']);
  await win.webContents.executeJavaScript(`workbench.openLinkMenu('https://example.invalid/docs')`);
  assert.equal(externalOpens.length, 0);
  linkMenuAction = 'open';
  await win.webContents.executeJavaScript(`document.querySelector('#link-test a').dispatchEvent(new MouseEvent('contextmenu', {bubbles:true,cancelable:true}))`);
  for (let i = 0; i < 50 && !externalOpens.length; i++) await sleep(10);
  assert.deepEqual(externalOpens, ['https://example.invalid/docs']);
  assert.deepEqual(linkMenuLabels, ['Open in default browser', 'Open in default browser']);
  assert.equal(await win.webContents.executeJavaScript(`window.webkit.messageHandlers.openWebExternal.postMessage({url:'file:///etc/passwd'}).then(()=>false,()=>true)`), true);
  assert.equal(externalOpens.length, 1); assert.equal(await win.webContents.executeJavaScript('linkNotices.length'), 0);
  await win.webContents.executeJavaScript(`document.querySelector('#link-test').remove(); delete window.workbench;`);
  // File menu/action IPC: real Menu construction and trusted-sender guard; the
  // backend and OS shell are fakes, so nothing is revealed or opened for real.
  const fileRequests = [], fileShell = [], fileMenuLabels = [];
  const fileFixture = path.join(process.env.BOTSTEAM_DATA_HOME, 'file-action-fixture.txt'); fs.writeFileSync(fileFixture, 'x');
  const fileArtifact = path.join(process.env.BOTSTEAM_DATA_HOME, 'app.apk'); fs.writeFileSync(fileArtifact, Buffer.from([0x50, 0x4b, 0, 0xff]));
  const fileMenuDriver = { buildFromTemplate(template) {
    const menu = Menu.buildFromTemplate(template); fileMenuLabels.push(menu.items.filter(i => i.label).map(i => i.label));
    return { popup({ callback }) { menu.items[2].click(); callback(); } };
  } };
  const fakeBridge = { request: async (url, body) => { fileRequests.push({ url, body }); return { ok: true, status: 200, json: async () => ({ path: body.path === 'dist/app.apk' ? fileArtifact : fileFixture, remote: false, bytes: body.path === 'dist/app.apk' ? 4 : 1 }) }; } };
  for (const channel of ['botsteam:file-link-menu', 'botsteam:file-action']) {
    ipcMain.handle(channel, (event, value) => {
      if (!trustedAppSender(event, win, baseURL)) throw new Error('IPC denied');
      return channel === 'botsteam:file-link-menu'
        ? fileLinkMenu({ Menu: fileMenuDriver, window: win, language: value?.language, remote: value?.remote === true })
        : fileAction({ bridge: fakeBridge, shell: { showItemInFolder: p => fileShell.push(['reveal', p]), openPath: async p => { fileShell.push(['open', p]); return ''; } }, value });
    });
  }
  assert.deepEqual(await win.webContents.executeJavaScript(`window.webkit.messageHandlers.fileLinkMenu.postMessage({language:'zh',remote:true})`), { action: 'reveal' });
  if (process.platform === 'darwin') assert.deepEqual(fileMenuLabels[0], ['在侧边面板预览', '下载到本机并在 Finder 中显示', '下载到本机并用默认应用打开', '复制完整路径', '复制相对路径']);
  assert.equal((await win.webContents.executeJavaScript(`window.webkit.messageHandlers.fileAction.postMessage({project_id:'fixture',path:'docs/a.md',action:'reveal'})`)).ok, true);
  assert.equal(await win.webContents.executeJavaScript(`window.webkit.messageHandlers.fileAction.postMessage({project_id:'fixture',path:'/etc/passwd',action:'open'}).then(()=>false,()=>true)`), true);
  assert.deepEqual(fileRequests, [{ url: '/api/browser-host/file-target', body: { project_id: 'fixture', path: 'docs/a.md', action: 'reveal' } }]);
  assert.deepEqual(fileShell, [['reveal', fileFixture]]);
  // Real Chromium buttons -> preload IPC -> main-process fileAction, with only
  // the backend and OS shell faked. Do not reveal anything in the real Finder.
  for (const lexer of [true, false]) {
    if (lexer) await win.webContents.executeJavaScript(fs.readFileSync(path.join(__dirname, '../web/vendor/marked.umd.js'), 'utf8'));
    else await win.webContents.executeJavaScript('window.marked = undefined');
    const localResult = await win.webContents.executeJavaScript(`(async () => {
      window.BotsTeamWorkspace = {isRemote: () => false, root: p => p?.root_path || '', has: p => !!p?.root_path};
      const project = {id:'fixture',root_path:'/fixture'}, notices = [];
      const owner = new window.BotsTeamWorkbench({project:()=>project,language:()=> 'en',browserContext:()=>({conversation_id:'download'}),notice:(message,error)=>notices.push({message,error}),openFile:()=>{throw new Error('APK opened as text');},download:path=>owner.revealFile(path)});
      owner.filesLoaded = true; window.workbench = owner;
      const root = document.createElement('div'); document.body.append(root);
      window.BotsTeamMessages.render(root, '[Download APK](dist/app.apk)\\n\\n'+'\`\`\`text\\ndist/app.apk\\n\`\`\`', owner.messageOptions());
      const buttons = [...root.querySelectorAll('.message-download-link')];
      for (const button of buttons) {
        button.click();
        for(let i=0; i<100 && button.disabled; i++) await new Promise(resolve=>setTimeout(resolve,10));
        if(button.disabled) throw new Error('Reveal did not settle');
      }
      const result = {count:buttons.length,labels:buttons.map(button=>button.getAttribute('aria-label')),titles:buttons.map(button=>button.title),code:root.querySelector('pre code').textContent.trim(),errors: [...root.querySelectorAll('.message-download-status')].filter(el=>!el.hidden).map(el=>el.textContent),notices};
      root.remove(); delete window.workbench; return result;
    })()`);
    // Link + code block name the same artifact: one control per message, not two.
    assert.equal(localResult.count, 1); assert.equal(localResult.code, 'dist/app.apk'); assert.deepEqual(localResult.errors, []);
    const expectedReveal = process.platform === 'darwin' ? 'Show in Finder' : process.platform === 'win32' ? 'Show in File Explorer' : 'Show in folder';
    // Keep the Markdown author's label, but require an explicit local reveal action.
    assert.deepEqual(localResult.labels, [`Download APK · ${expectedReveal}`]);
    assert.deepEqual(localResult.titles, [`${expectedReveal}: dist/app.apk`], 'local action must not claim an SSH download');
    assert.equal(localResult.notices.length, 1); assert(localResult.notices.every(row=>!row.error));
  }
  assert.equal(fileRequests.length, 3); assert(fileRequests.slice(1).every(row=>row.url === '/api/browser-host/file-target' && row.body.action === 'reveal' && row.body.path === 'dist/app.apk'));
  assert.deepEqual(fileShell.slice(1), Array.from({length:2}, ()=>['reveal',fileArtifact]));
  console.log('Local artifacts: Chromium Markdown/code buttons -> trusted preload IPC -> fileAction reveal; no text reads, errors or real OS action (lexer + fallback).');
  // Actual Electron main-process SQLite + Chromium localStorage migration. All
  // source/target files are synthetic and under the launcher's disposable home.
  const migrationHome = path.join(process.env.BOTSTEAM_DATA_HOME, 'migration');
  const webkitRoot = path.join(migrationHome, 'WK/Default');
  const client = path.join(webkitRoot, 'topHash/clientHash');
  const importHome = path.join(migrationHome, 'Desktop');
  fs.mkdirSync(path.join(client, 'LocalStorage'), { recursive: true }); fs.mkdirSync(importHome);
  const latin1 = text => { const length = Buffer.alloc(5); length.writeUInt32LE(text.length); length[4] = 1; return Buffer.concat([length, Buffer.from(text, 'latin1')]); };
  const port = Buffer.alloc(3); port[0] = 1; port.writeUInt16LE(Number(new URL(baseURL).port), 1);
  const encoded = Buffer.concat([latin1('http'), latin1('127.0.0.1'), port]);
  fs.writeFileSync(path.join(client, 'origin'), Buffer.concat([encoded, encoded]));
  const sqlitePath = path.join(client, 'LocalStorage/localstorage.sqlite3');
  const sqlite = new DatabaseSync(sqlitePath);
  sqlite.exec('CREATE TABLE ItemTable(key TEXT UNIQUE, value BLOB)');
  sqlite.prepare('INSERT INTO ItemTable(key,value) VALUES (?,?)').run('botsteam_draft', Buffer.from('测试迁移😀 </script> " \\u2028', 'utf16le'));
  sqlite.close();
  const readOnly = new DatabaseSync(sqlitePath, { readOnly: true });
  assert.throws(() => readOnly.exec('CREATE TABLE forbidden(a)'), /readonly|read.only/i); readOnly.close();
  const migrationArgs = { desktopHome: importHome, baseURL, isolated: false, platform: 'darwin', webkitRoot, tempRoot: migrationHome };
  assert.equal(exportLegacyUI(migrationArgs).status, 'exported');
  assert.equal(await importUIState({ desktopHome: importHome, webContents: win.webContents, baseURL }), true);
  assert.equal(await win.webContents.executeJavaScript('localStorage.getItem("botsteam_draft")'), '测试迁移😀 </script> " \\u2028');
  assert(fs.existsSync(path.join(importHome, COMPLETE_FILE))); assert(!fs.existsSync(path.join(importHome, IMPORT_FILE)));
  const reloaded = once(win.webContents, 'did-finish-load'); win.webContents.reload(); await reloaded;
  await win.webContents.executeJavaScript('localStorage.setItem("botsteam_draft", "new Chromium draft")');
  assert.equal(exportLegacyUI(migrationArgs).status, 'completed');
  assert.equal(await importUIState({ desktopHome: importHome, webContents: win.webContents, baseURL }), false);
  assert.equal(await win.webContents.executeJavaScript('localStorage.getItem("botsteam_draft")'), 'new Chromium draft');
  const A = 'a'.repeat(32), B = 'b'.repeat(32);
  const cmd = async (scope, action, extra = {}) => {
    try { return await host.command({ scope, action, ...extra }); }
    catch (error) { throw new Error(`Browser fixture ${scope[0]}/${action}: ${error.message}`, { cause: error }); }
  };
  const evalPage = async (scope, expression) => (await cmd(scope, 'evaluate', { expression })).value;
  await cmd(A, 'navigate', { url: fixtureURL + '/a' });
  await host.panel({ op: 'present', scope: A, visible: true, rect: { x: 500, y: 100, width: 9999, height: 9999 } });
  assert(host.pages.get(A).view.getBounds().width <= 700);
  const beforeFocus = BrowserWindow.getFocusedWindow();
  await cmd(B, 'navigate', { url: fixtureURL + '/b' });
  assert.equal(host.pages.get(B).cdp.isAttached(host.pages.get(B).view.webContents), false);
  const guest = host.pages.get(B).view.webContents;
  await guest.executeJavaScript(`window.hiddenFrames = 0;
    requestAnimationFrame(function tick() {
      window.hiddenFrames++; requestAnimationFrame(tick);
    }); true;`);
  const assertGuestSleeps = async label => {
    const observe = () => guest.executeJavaScript('({ state: document.visibilityState, frames: window.hiddenFrames })');
    const first = await observe();
    await sleep(180);
    const last = await observe();
    assert.equal(last.state, 'hidden', label);
    assert.equal(last.frames, first.frames, label);
  };
  assert((await cmd(B, 'console')).messages.some(message => message.text.includes('fixture loaded')), 'first console must attach and read existing page logs');
  assert.equal(host.visibleScope, A);
  assert.equal(BrowserWindow.getFocusedWindow(), beforeFocus);
  let snapshot = await cmd(B, 'snapshot');
  assert.match(snapshot.tree, /- e\d+ RootWebArea/);
  await assertGuestSleeps('console and snapshot must not keep a hidden guest rendering');
  let uid = snapshot.tree.match(/- (e\d+) textbox "Name"/)[1];
  await assert.rejects(cmd(B, 'fill', { uid, snapshot_id: 'old', text: 'no' }), /Stale snapshot/);
  await cmd(B, 'fill', { uid, snapshot_id: snapshot.snapshot_id, text: 'hello Chromium' });
  assert.equal(await evalPage(B, 'document.querySelector("input").value'), 'hello Chromium');
  await evalPage(B, 'document.querySelector("input").setSelectionRange(14,14)');
  await cmd(B, 'cdp', { method: 'Input.insertText', params: { text: '!' } });
  assert.equal(await evalPage(B, 'document.querySelector("input").value'), 'hello Chromium!');
  snapshot = await cmd(B, 'snapshot');
  uid = snapshot.tree.match(/- (e\d+) textbox "Name"/)[1];
  await cmd(B, 'fill', { uid, snapshot_id: snapshot.snapshot_id, text: '' });
  assert.equal(await evalPage(B, 'document.querySelector("input").value'), '');
  snapshot = await cmd(B, 'snapshot');
  uid = snapshot.tree.match(/- (e\d+) button "Increment"/)[1];
  await cmd(B, 'click', { uid, snapshot_id: snapshot.snapshot_id });
  assert.equal(await evalPage(B, 'window.clicks'), 1);
  assert.equal(await evalPage(A, 'window.marker'), '/a');
  assert.equal(host.visibleScope, A);
  assert.equal(BrowserWindow.getFocusedWindow(), beforeFocus);
  assert.equal(host.pages.get(B).parent, host.backing);
  assert.equal(host.backing.isVisible(), false);
  const image = await cmd(B, 'screenshot', { fullPage: true });
  assert.equal(image.mime_type, 'image/jpeg');
  assert(image.width <= 1280 && image.height <= 2048);
  assert.equal(image.resized, true);
  assert(image.image_base64.length <= 1.4 * 1024 * 1024);
  assert.equal(Buffer.from(image.image_base64, 'base64').readUInt16BE(0), 0xffd8);
  assert(!nativeImage.createFromBuffer(Buffer.from(image.image_base64, 'base64')).isEmpty());
  assert.equal(host.backing.isVisible(), false); assert.equal(host.visibleScope, A);
  assert.equal(BrowserWindow.getFocusedWindow(), beforeFocus);
  await assertGuestSleeps('after trusted input and screenshot');
  assert.equal(await evalPage(B, 'new Promise(resolve => requestAnimationFrame(() => resolve(document.visibilityState)))'), 'visible');
  await assert.rejects(evalPage(B, 'throw new Error("fixture evaluation failure")'), /fixture evaluation failure/);
  await assertGuestSleeps('after asynchronous evaluation and a failing command');
  for (const expression of ['Promise.resolve("x".repeat(70000))', '"汉😀\\\"\\n".repeat(20000)']) {
    const long = await cmd(B, 'evaluate', { expression });
    assert.equal(long.value.truncated, true); assert(Buffer.byteLength(JSON.stringify(long), 'utf8') <= 65536);
    const rawLong = await cmd(B, 'cdp', { method: 'Runtime.evaluate', params: { expression } });
    assert.equal(rawLong.value.truncated, true); assert(Buffer.byteLength(JSON.stringify(rawLong), 'utf8') <= 65536);
  }
  await evalPage(B, 'Array.from({length:120},(_,i)=>console.log("log",i));true');
  assert.equal((await cmd(B, 'console', { limit: 200 })).messages.length, 100);
  assert.equal((await cmd(B, 'console')).messages.length, 50);
  await cmd(B, 'navigate', { url: fixtureURL + '/form' });
  const fresh = async () => (snapshot = await cmd(B, 'snapshot'));
  const uidOf = pattern => snapshot.tree.match(pattern)[1];
  await fresh();
  assert.doesNotMatch(snapshot.tree, /hunter2/, 'password values stay masked in snapshots');
  assert.match(snapshot.tree, /checkbox "Agree" checked/);
  await cmd(B, 'fill', { uid: uidOf(/- (e\d+) textbox "Query"/), snapshot_id: snapshot.snapshot_id, text: 'react ok' });
  assert.equal(await evalPage(B, 'window.state'), 'react ok', 'fill must reach framework-tracked inputs');
  await cmd(B, 'press', { key: 'Enter' });
  assert.equal(await evalPage(B, 'window.submitted'), 'react ok');
  await fresh();
  assert.match(snapshot.tree, /textbox "Query" value="react ok" focused/);
  await cmd(B, 'fill', { uid: uidOf(/- (e\d+) textbox "Query"/), snapshot_id: snapshot.snapshot_id, text: '' });
  assert.equal(await evalPage(B, 'window.state'), '');
  await fresh();
  const color = uidOf(/- (e\d+) combobox "Color"/);
  await assert.rejects(cmd(B, 'fill', { uid: color, snapshot_id: snapshot.snapshot_id, text: 'Green' }), /no <select> option/);
  await cmd(B, 'fill', { uid: color, snapshot_id: snapshot.snapshot_id, text: 'Blue' });
  assert.equal(await evalPage(B, 'document.getElementById("color").value'), 'b');
  await fresh();
  await assert.rejects(cmd(B, 'fill', { uid: uidOf(/- (e\d+) checkbox "Agree"/), snapshot_id: snapshot.snapshot_id, text: 'x' }), /use click/);
  await cmd(B, 'fill', { uid: uidOf(/- (e\d+) textbox "Notes"/), snapshot_id: snapshot.snapshot_id, text: 'new notes' });
  assert.equal(await evalPage(B, 'document.getElementById("notes").textContent'), 'new notes');
  await fresh();
  await assert.rejects(cmd(B, 'press', { key: 'Tab', uid: uidOf(/- (e\d+) textbox "Query"/), snapshot_id: 'old' }), /Stale snapshot/);
  await cmd(B, 'press', { key: 'Control+k', uid: uidOf(/- (e\d+) textbox "Query"/), snapshot_id: snapshot.snapshot_id });
  assert.equal(await evalPage(B, 'document.activeElement.id + " " + keys.at(-1)'), 'q C-k');
  await assert.rejects(cmd(B, 'press', { key: 'Hyper+x' }), /unsupported key/);
  await cmd(B, 'navigate', { url: fixtureURL + '/b' });
  uid = (await fresh()).tree.match(/- (e\d+) button "Increment"/)[1];
  snapshot = await cmd(B, 'snapshot');
  await cmd(B, 'reload');
  await assert.rejects(cmd(B, 'click', { uid, snapshot_id: snapshot.snapshot_id }), /Stale snapshot/);
  await cmd(B, 'navigate', { url: fixtureURL + '/b2' });
  await cmd(B, 'back'); assert.equal(new URL((await cmd(B, 'state')).url).pathname, '/b');
  await cmd(B, 'forward'); assert.equal(new URL((await cmd(B, 'state')).url).pathname, '/b2');
  for (const method of ['Target.getTargets', 'Network.getCookies', 'Browser.close', 'Page.bringToFront']) {
    await assert.rejects(cmd(B, 'cdp', { method }), /not allowed/);
  }
  assert((await cmd(B, 'cdp', { method: 'DOM.getDocument' })).value.root);
  await assert.rejects(cmd(B, 'navigate', { url: baseURL }), /denied/);
  await assert.rejects(cmd(B, 'navigate', { url: baseURL + '/api/private' }), /denied/);
  assert.equal(await evalPage(B, `fetch(${JSON.stringify(baseURL + '/api/private')}).then(()=>"LEAK",()=>"denied")`), 'denied');
  await assert.rejects(cmd(B, 'navigate', { url: fixtureURL + '/redirect-api' }));
  assert.equal(apiRequests, 0);
  await assert.rejects(cmd(B, 'navigate', { url: fixtureURL + '/fail' }));
  await cmd(B, 'navigate', { url: fixtureURL + '/b' });
  assert.equal(await evalPage(B, 'typeof window.webkit'), 'undefined');
  assert.equal(await evalPage(B, 'typeof require'), 'undefined');
  assert.equal(await evalPage(B, 'window.open("https://example.invalid") === null'), true);
  assert.equal(await evalPage(B, 'Notification.requestPermission()'), 'denied');
  assert.equal(guestURLAllowed(baseURL.replace('127.0.0.1', 'localhost') + '/api/private', baseURL), false);
  assert.equal(guestURLAllowed(baseURL + '/preview/checked-capability/index.html', baseURL), true);
  for (const url of ['file:///etc/passwd', 'javascript:alert(1)', 'data:text/html,hi']) assert.equal(guestURLAllowed(url, baseURL), false);
  // The built-in PDF viewer may load only as a sub-frame/sub-resource, never as a top-level page.
  const pdfViewer = 'chrome-extension://mhjfbmdgcfjbbpaeojofohoefgiehjai/index.html';
  assert.equal(guestURLAllowed(pdfViewer, baseURL), false);
  assert.equal(guestFrameAllowed(pdfViewer, baseURL, true), false);
  assert.equal(guestFrameAllowed(pdfViewer, baseURL, false), true);
  assert.equal(guestSubresourceAllowed('chrome://resources/css/text_defaults_md.css', baseURL), true);
  for (const url of ['chrome-extension://aaaabbbbccccddddeeeeffffgggghhhh/x.js', 'chrome://settings/', 'file:///etc/passwd', baseURL + '/api/private']) {
    assert.equal(guestSubresourceAllowed(url, baseURL), false);
    assert.equal(guestFrameAllowed(url, baseURL, false), false);
  }
  // A hostile window intentionally gets the same preload: main validates the
  // actual sender/frame/origin, not possession of the JavaScript facade.
  attacker = new BrowserWindow({ show: false, webPreferences: {
    preload: path.join(__dirname, 'preload.cjs'), sandbox: true, contextIsolation: true, nodeIntegration: false,
  } });
  await attacker.loadURL(fixtureURL + '/attacker');
  for (const name of ['chooseProjectDirectory', 'browserPanel', 'copyRemoteAccessToken', 'copyRemoteConnection', 'webLinkMenu', 'openWebExternal', 'fileLinkMenu', 'fileAction']) {
    const denied = await attacker.webContents.executeJavaScript(`window.webkit.messageHandlers.${name}.postMessage({op:'state',scope:'${A}'}).then(()=>false,()=>true)`);
    assert.equal(denied, true);
  }
  assert.equal(nativeCalls, 0);
  assert.equal(fileRequests.length, 3); assert.equal(fileShell.length, 3);
  assert.equal(copiedTokens.length, 2);
  assert.equal(trustedAppSender({ sender: win.webContents, senderFrame: { url: baseURL } }, win, baseURL), false);
  assert.equal(await win.webContents.executeJavaScript(`window.webkit.messageHandlers.browserPanel.postMessage({op:'state',scope:'${A}'}).then(s=>s.scope)`), A);
  await evalPage(B, `document.title = ${JSON.stringify('</script> " dangerous \\ title')}`);
  await sleep(150);
  assert((await win.webContents.executeJavaScript('window.states')).some(s => s.scope === B && s.title.includes('</script>')));
  await host.panel({ op: 'present', scope: A, visible: false });
  assert(host.pages.has(A)); assert.equal(host.visibleScope, null);
  assert.equal(await evalPage(A, 'window.marker'), '/a');
  await host.panel({ op: 'present', scope: A, visible: true, rect: { x: 400, y: 80, width: 600, height: 600 } });
  const pending = cmd(B, 'evaluate', { expression: 'new Promise(resolve=>setTimeout(()=>resolve(7),250))' });
  await sleep(20);
  const presentedAt = Date.now();
  await host.panel({ op: 'present', scope: A, visible: false });
  assert(Date.now() - presentedAt < 100); // Presentation is not blocked by CDP.
  assert.equal(host.visibleScope, null);
  await host.panel({ op: 'present', scope: A, visible: true, rect: { x: 400, y: 80, width: 600, height: 600 } });
  assert.equal((await pending).value, 7);
  assert.equal(host.visibleScope, A);
  // Transport: authenticate, send one result, and deduplicate a repeated side effect.
  queued.push({ id: 'once', scope: B, action: 'evaluate', expression: 'window.once=(window.once||0)+1' });
  queued.push({ id: 'once', scope: B, action: 'evaluate', expression: 'window.once=(window.once||0)+1' });
  const loop = bridge.start();
  for (let i = 0; i < 100 && replies.length < 2; i++) await sleep(20);
  assert.equal(replies.length, 2); assert.equal(replies[0].result.value, 1); assert.equal(replies[1].result.value, 1);
  assert.equal(await evalPage(B, 'window.once'), 1);
  assert(authenticated > 0); assert(states.length > 0);
  bridge.stop(); await loop;
  await assert.rejects(cmd(B, 'evaluate', { expression: 'new Promise(resolve=>setTimeout(()=>resolve(1),10000))', deadline_ms: Date.now() + 50 }), /deadline exceeded/);
  assert.equal(host.pages.has(B), false); // No pending input can resume after timeout.
  await cmd(B, 'navigate', { url: fixtureURL + '/b' });
  for (let i = 1; i <= 9; i++) await cmd(i.toString(16).padStart(32, '0'), 'state');
  assert.equal(host.pages.size, 8); assert(host.pages.has(A));
  assert.equal(host.visibleScope, A); assert.equal(BrowserWindow.getFocusedWindow(), beforeFocus);

  // Real Electron audio: per-tab mute over the app IPC, audio-state-changed pushes,
  // mute applied before the first load, LRU eviction clearing audible, restart restore,
  // and the same pushed object reaching both the UI (structured clone) and Go (JSON).
  const C = 'c'.repeat(32), D = 'd'.repeat(32);
  // The transport bridge above was stopped (its state timer stays latched); host.onState
  // reads the module-level bridge, so a fresh one carries real pushes to the Go fixture.
  bridge = new HostBridge({ baseURL, token, host });
  const firstNavigationMuted = new Map();
  const onCreated = (_event, contents) => contents.once('did-start-navigation', () => firstNavigationMuted.set(contents.id, contents.isAudioMuted()));
  app.on('web-contents-created', onCreated);
  const panel = value => win.webContents.executeJavaScript(`window.webkit.messageHandlers.browserPanel.postMessage(${JSON.stringify(value)})`);
  const uiStates = scope => win.webContents.executeJavaScript(`window.states.filter(s => s.scope === ${JSON.stringify(scope)}).map(s => ({ ...s, hasToJSON: 'toJSON' in s }))`);
  const waitFor = async (check, label, ms = 10000) => {
    for (const end = Date.now() + ms; Date.now() < end; await sleep(50)) { const value = await check(); if (value) return value; }
    throw new Error(`Timed out waiting for ${label}`);
  };
  const hiddenC = await panel({ op: 'state', scope: C });
  assert.equal(host.pages.has(C), false, 'reading a hidden tab state creates no page');
  assert.equal(hiddenC.muted, false); assert.equal(hiddenC.audible, false); assert.equal(hiddenC.host_epoch, host.hostEpoch);
  const mutedC = await panel({ op: 'set_muted', scope: C, muted: true, expected_revision: hiddenC.revision });
  assert.equal(mutedC.muted, true); assert(mutedC.revision > hiddenC.revision);
  await assert.rejects(panel({ op: 'set_muted', scope: C, muted: false, expected_revision: mutedC.revision + 1 }), /changed; refresh/);
  assert.equal(JSON.parse(fs.readFileSync(path.join(process.env.BOTSTEAM_DATA_HOME, 'browser-audio.json'), 'utf8')).muted[C] > 0, true);
  const navigated = await panel({ op: 'navigate', scope: C, url: fixtureURL + '/audio' });
  const wcC = host.pages.get(C).view.webContents;
  assert.equal(navigated.muted, true);
  assert.equal(firstNavigationMuted.get(wcC.id), true, 'muted before the first navigation of a new view');
  assert.equal(wcC.isAudioMuted(), true);
  const audible = await waitFor(async () => (await uiStates(C)).find(s => s.audible === true), 'a real audio-state-changed push');
  assert.equal(audible.muted, true); assert.equal(audible.host_epoch, host.hostEpoch); assert.equal(audible.hasToJSON, false);
  assert.equal(wcC.isCurrentlyAudible(), true);
  await panel({ op: 'navigate', scope: C, url: fixtureURL + '/audio?again' });
  assert.equal(wcC.isAudioMuted(), true, 'navigation never unmutes');
  await panel({ op: 'navigate', scope: D, url: fixtureURL + '/d' });
  assert.equal(host.pages.get(D).view.webContents.isAudioMuted(), false, 'muting C does not mute D');
  assert.equal(firstNavigationMuted.get(host.pages.get(D).view.webContents.id), false);
  await waitFor(async () => (await uiStates(C)).at(-1)?.audible === true, 'C audible after reload');
  const lastAudible = (await uiStates(C)).at(-1);
  for (let n = 0x100; host.pages.has(C) && n < 0x120; n++) host.page(n.toString(16).padStart(32, '0'));
  assert.equal(host.pages.has(C), false, 'background audible C is evicted');
  const evicted = await waitFor(async () => (await uiStates(C)).find(s => s.revision > lastAudible.revision && s.audible === false), 'non-audible push after eviction');
  assert.equal(evicted.muted, true); assert.equal(evicted.host_epoch, host.hostEpoch);
  bridge.state({ ...evicted, toJSON: undefined }); // guard: a plain spread copy would be rejected by Go
  await sleep(250);
  assert.equal(rejectedStates, 1, 'Go-compatible decoder rejects UI-only fields');
  host.changed(host.pages.get(D));
  await waitFor(() => states.some(s => s.scope === C) && states.some(s => s.scope === D), 'Go state posts for C and D');
  for (const s of states.filter(s => s.scope === C || s.scope === D)) assert.deepEqual(Object.keys(s).sort(), GO_STATE_FIELDS);
  assert.equal(rejectedStates, 1, 'every real host push was accepted by the Go-style decoder');
  // Restart: a new host reads the saved preference and mutes before its first load.
  const restarted = new BrowserHost({ window: win, baseURL, isolated: true, onState: () => {} });
  assert.notEqual(restarted.hostEpoch, host.hostEpoch);
  const restoredC = restarted.page(C); await restoredC.ready;
  assert.equal(restoredC.view.webContents.isAudioMuted(), true); assert.equal(firstNavigationMuted.get(restoredC.view.webContents.id), true);
  restarted.close();
  app.off('web-contents-created', onCreated);

  // Real Electron: the unified image lightbox hides the native Chromium view through
  // web/browser.js's overlay list, Esc closes it, focus returns and the view comes back.
  await win.webContents.insertCSS(fs.readFileSync(path.join(__dirname, '../web/image-lightbox.css'), 'utf8'));
  for (const file of ['browser.js', 'image-lightbox.js']) await win.webContents.executeJavaScript(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'));
  await win.webContents.executeJavaScript(`(async () => {
    window.requestAnimationFrame = fn => setTimeout(fn, 16); // this hidden test window paints no frames
    const slot = document.createElement('div'); slot.style.cssText = 'position:fixed;left:100px;top:80px;width:400px;height:300px';
    const opener = document.createElement('button'); opener.id = 'lightbox-opener'; opener.textContent = 'thumbnail';
    document.body.append(slot, opener);
    const browser = new window.BotsTeamNativeBrowser({ api: async () => ({ ok: true, json: async () => ({ available: true, scope: ${JSON.stringify(A)} }) }),
      context: () => ({ project_id: 'p' }), slot: () => slot, visible: () => true, onState() {}, text: (zh, en) => en });
    browser.init(); await browser.sync(); browser.present(); opener.focus(); window.lightboxBrowser = browser;
  })()`);
  const slotBounds = { x: 100, y: 80, width: 400, height: 300 };
  await waitFor(() => host.visibleScope === A && host.pages.get(A).parent === win, 'native view presented in the app window');
  assert.deepEqual(host.pages.get(A).view.getBounds(), slotBounds);
  const opened = await win.webContents.executeJavaScript(`(() => {
    window.BotsTeamImageLightbox.open({ items: [{ src: '/api/attachments/att_x?project_id=p', name: 'x.png', downloadURL: '/api/attachments/att_x?project_id=p&download=1' }], opener: document.getElementById('lightbox-opener'), english: true });
    const dialog = document.querySelector('dialog.image-lightbox[open]');
    return { open: !!dialog, rects: dialog ? dialog.getClientRects().length : 0, focusInside: !!document.activeElement?.closest('dialog.image-lightbox') };
  })()`);
  assert.deepEqual(opened, { open: true, rects: 1, focusInside: true });
  await waitFor(() => host.visibleScope === null && host.pages.get(A).parent === host.backing, 'open lightbox detaches the native view');
  assert(!win.contentView.children.includes(host.pages.get(A).view), 'the native view no longer paints over the app window');
  win.webContents.sendInputEvent({ type: 'keyDown', keyCode: 'Escape' }); win.webContents.sendInputEvent({ type: 'keyUp', keyCode: 'Escape' });
  await waitFor(async () => (await win.webContents.executeJavaScript(`!document.querySelector('dialog.image-lightbox') && document.activeElement?.id === 'lightbox-opener'`)), 'Esc closes the lightbox and returns focus to the thumbnail', 3000);
  await waitFor(() => host.visibleScope === A && host.pages.get(A).parent === win, 'closing restores the native view');
  assert.deepEqual(host.pages.get(A).view.getBounds(), slotBounds);
  // Detach this test page's controller so pagehide at quit sends nothing to a closed host.
  await win.webContents.executeJavaScript(`(async () => { const b = window.lightboxBrowser; b.mutations.disconnect(); await b.send({ op: 'present', scope: b.scope, visible: false }); b.scope = ''; return true; })()`);
  console.log(JSON.stringify({ ok: true, electron: process.versions.electron, chromium: process.versions.chrome,
    tests: ['navigation/load-error', 'real AX snapshot/UID click/fill', 'stale snapshots', 'bounded JPEG', 'evaluate/console limits',
      'background A/B and focus', 'detach retains page', 'App API/redirect network denial', 'guest sandbox', 'cross-origin IPC denial', 'native Token copy with browser permissions denied (fake clipboard)', 'web links: left panel/cancel/explicit default browser + native Menu/IPC (fake OS launcher)',
      'safe state events', 'CDP allowlist', 'Bearer poll/result/state + dedup', '8-page LRU', 'tab mute IPC/real audio-state-changed/pre-load mute/LRU audible clear/restart/IPC clone vs Go JSON', 'image lightbox hides native view, Esc restores focus and view', 'WK UTF16 migration / Electron SQLite readOnly'] }, null, 2));
}).then(() => finish(0)).catch(error => { console.error(error.stack); finish(1); });
async function finish(code) {
  bridge?.stop(); host?.close();
  if (attacker && !attacker.isDestroyed()) attacker.destroy();
  api?.closeAllConnections(); api?.close(); fixture?.closeAllConnections(); fixture?.close();
  if (code !== 0) { if (win && !win.isDestroyed()) win.destroy(); app.exit(code); return; }
  try {
    const marker = path.join(process.env.BOTSTEAM_DATA_HOME, 'owned-backend-cleaned');
    const cleanup = `setTimeout(()=>{require('node:fs').writeFileSync(${JSON.stringify(marker)},'cleaned');process.exit(0)},150)`;
    const script = (process.platform === 'win32' ? `process.stdin.resume();process.stdin.on('end',()=>${cleanup});` : `process.on('SIGTERM',()=>${cleanup});`) + `setInterval(()=>{},1000);console.log('ready')`;
    const child = spawn(process.execPath, ['-e', script], { env: { ...process.env, ELECTRON_RUN_AS_NODE: '1' }, windowsHide: true, stdio: [process.platform === 'win32' ? 'pipe' : 'ignore', 'pipe', 'ignore'] });
    await once(child.stdout, 'data');
    let prepared = 0;
    const shutdown = gracefulQuit({ app, getBackend: () => child, prepare: () => { prepared++; win.hide(); },
      requestStop: process.platform === 'win32' ? owned => owned.stdin.end() : undefined, graceMs: 2000, forceMs: 500 });
    app.on('before-quit', event => shutdown.beforeQuit(event));
    app.on('will-quit', () => {
      try {
        assert.equal(child.exitCode, 0); assert.equal(prepared, 1); assert(fs.existsSync(marker));
        console.log('Electron before-quit: owned child cleanup and exit confirmed before final quit (reentry guarded).');
      } catch (error) { console.error(error.message); app.exit(1); }
    });
    app.quit(); app.quit();
  } catch (error) { console.error(error.message); app.exit(1); }
}
