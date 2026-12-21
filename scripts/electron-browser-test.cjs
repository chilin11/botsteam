'use strict';
// No Go, paid model, daily database or OS input is used. Optional
// BOTSTEAM_CLIPBOARD_TEST=1 writes fixed test text to the real system clipboard.
// Run under Node it drives two Electron processes: desktop/test-main.cjs, then this
// file again as the element-picker check against a real Chromium guest.
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

if (process.versions.electron) pickerE2E();
else runAll();

function runElectron(entry, extraEnv) {
  const scratch = process.env.PI_SCRATCH_DIR || os.tmpdir();
  // Canonicalize only our new fixture root; macOS /var is a system symlink.
  // Production migration must continue to reject symlinked source paths.
  const home = fs.realpathSync(fs.mkdtempSync(path.join(scratch, 'botsteam-electron-test-')));
  const env = { ...process.env, ...extraEnv, BOTSTEAM_DATA_HOME: home };
  delete env.ELECTRON_RUN_AS_NODE;
  return new Promise(resolve => {
    const child = spawn(require('electron'), [entry], { env, stdio: 'inherit' });
    const timer = setTimeout(() => { child.kill('SIGKILL'); }, 90000);
    child.on('error', error => { console.error(error.message); });
    child.on('exit', code => {
      clearTimeout(timer);
      fs.rmSync(home, { recursive: true, force: true });
      resolve(code === 0);
    });
  });
}

async function runAll() {
  const main = await runElectron(path.resolve(__dirname, '../desktop/test-main.cjs'), {});
  const picker = main && await runElectron(__filename, { BOTSTEAM_PICKER_E2E: '1' });
  process.exitCode = main && picker ? 0 : 1;
}

// Element picker on a real isolated guest: native Overlay picking, a fixed
// isolated-world sample with sensitive content excluded, no page-side effects,
// and a clean return to idle after every exit.
function pickerE2E() {
  const { app, BrowserWindow } = require('electron');
  const assert = require('node:assert/strict');
  const http = require('node:http');
  if (!process.env.BOTSTEAM_DATA_HOME) throw new Error('Tests require an isolated data home');
  app.setPath('userData', process.env.BOTSTEAM_DATA_HOME);
  app.setPath('sessionData', process.env.BOTSTEAM_DATA_HOME);
  const { BrowserHost } = require('../desktop/browser-host.cjs');
  const A = 'c'.repeat(32);
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const PAGE = `<!doctype html><meta charset="utf-8"><title>picker</title>
<style>body{margin:0;font:14px sans-serif} main{padding:16px} .card{border:1px solid #ccc;padding:8px;margin:8px 0;width:420px}
button.primary{display:inline-flex;color:#fff;background:#2563eb;border-radius:6px;padding:8px 16px} iframe{width:240px;height:60px;border:0}</style>
<main><form class="settings" onsubmit="event.preventDefault();window.submitted=(window.submitted||0)+1">
<label>Name <input id="name" value="SECRET-VALUE"></label> <input id="pw" type="password" value="HUNTER2">
<button class="primary" type="submit" onclick="window.clicked=(window.clicked||0)+1">保存设置</button></form>
<div class="card" id="card"><h2>Card title</h2><p>Visible text <span style="display:none">HIDDEN-TEXT</span></p><textarea>TEXTAREA-SECRET</textarea>
<p>Bearer abcdefghijklmnopqrstuvwxyz0123456789</p></div>
<a id="link" href="/next">Go next</a><div id="edit" contenteditable="true">editable</div>
<iframe id="same" src="/frame"></iframe></main>`;
  const FRAME = '<!doctype html><meta charset="utf-8"><body style="margin:0"><p id="inner" style="margin:0;padding:10px">Inner frame text</p></body>';
  let server, host, win;
  const picks = [], states = [];
  const fail = error => { console.error(error?.stack || error); finish(1); };
  async function finish(code) {
    try { host?.close(); } catch { /* closing */ }
    try { server?.close(); } catch { /* closing */ }
    app.exit(code);
  }
  app.whenReady().then(async () => {
    server = http.createServer((req, res) => {
      res.setHeader('content-type', 'text/html; charset=utf-8');
      res.end(req.url.startsWith('/frame') ? FRAME : req.url.startsWith('/next') ? '<p>next</p>' : PAGE);
    });
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    const base = `http://127.0.0.1:${server.address().port}`;
    win = new BrowserWindow({ width: 1100, height: 800, show: true, webPreferences: { sandbox: true, contextIsolation: true } });
    await win.loadURL('about:blank');
    app.focus?.({ steal: true }); win.focus();
    await sleep(300);
    if (!win.isFocused()) {
      // Some CI/terminal sessions cannot give the window OS focus; the focus gate
      // itself is covered by desktop/browser-picker.test.cjs.
      console.log('picker e2e: window could not take OS focus here; isFocused() is stubbed for this run');
      win.isFocused = () => true;
    }
    host = new BrowserHost({ window: win, baseURL: 'http://127.0.0.1:9', isolated: true, audioFile: null, idleMs: 0,
      onState: state => states.push(JSON.stringify(state)), onPick: result => picks.push(result) });
    await host.panel({ op: 'present', scope: A, visible: true, rect: { x: 0, y: 0, width: 1000, height: 700 } });
    await host.panel({ op: 'navigate', scope: A, url: `${base}/settings?token=abc#frag` });
    const wc = host.pages.get(A).view.webContents;
    // Test-harness reads only; not part of any product path.
    const rect = id => wc.executeJavaScript(`(() => { const el = document.getElementById(${JSON.stringify(id)}) || document.querySelector(${JSON.stringify(id)}); const r = el.getBoundingClientRect(); return { x: Math.round(r.x + r.width / 2), y: Math.round(r.y + r.height / 2) }; })()`);
    const frameRect = async () => { const r = await rect('same'); return { x: r.x - 100, y: r.y - 10 }; };
    let seq = 0;
    const pick = async target => {
      const request_id = (++seq).toString(16).padStart(32, '0'), before = picks.length;
      assert.deepEqual(await host.panel({ op: 'pick_start', scope: A, request_id }), { ok: true, request_id });
      assert.equal(host.picker.state, 'inspecting');
      const { x, y } = typeof target === 'string' ? await rect(target) : await target();
      wc.sendInputEvent({ type: 'mouseMove', x, y });
      await sleep(120);
      wc.sendInputEvent({ type: 'mouseDown', x, y, button: 'left', clickCount: 1 });
      wc.sendInputEvent({ type: 'mouseUp', x, y, button: 'left', clickCount: 1 });
      for (let i = 0; i < 100 && picks.length === before; i++) await sleep(30);
      assert.equal(picks.length, before + 1, `one result for ${target}`);
      for (let i = 0; i < 100 && host.picker.state !== 'idle'; i++) await sleep(30);
      assert.equal(host.picker.state, 'idle');
      return picks.at(-1);
    };

    const button = await pick('button.primary');
    assert.equal(button.status, 'picked', JSON.stringify(button));
    assert.equal(button.sample.tag, 'button');
    assert.match(button.sample.selector, /form\.settings > button\.primary$/);
    assert.equal(button.sample.text, '保存设置');
    assert.equal(button.sample.page_url, `${base}/settings`);
    assert.equal(button.sample.styles.display, 'inline-flex');
    assert.ok(Buffer.byteLength(JSON.stringify(button.sample)) <= 2048);
    assert.deepEqual(await wc.executeJavaScript('[window.clicked || 0, window.submitted || 0]'), [0, 0], 'the pick click never reaches the page');

    const card = await pick('card');
    assert.equal(card.status, 'picked');
    assert.match(card.sample.text, /Card title Visible text/);
    assert.doesNotMatch(JSON.stringify(card), /HIDDEN-TEXT|TEXTAREA-SECRET|SECRET-VALUE|HUNTER2|abcdefghijklmnopqrstuvwxyz0123456789|token=abc|frag/);

    const link = await pick('link');
    assert.equal(link.status, 'picked'); assert.equal(link.sample.role, 'link');
    await sleep(200);
    assert.equal(wc.getURL(), `${base}/settings?token=abc#frag`, 'picking a link does not navigate');

    for (const id of ['name', 'pw', 'edit']) {
      const refused = await pick(id);
      assert.deepEqual([refused.status, refused.reason, 'sample' in refused], ['error', 'sensitive', false], id);
    }

    const framed = await pick(frameRect);
    assert.equal(framed.status, 'picked', JSON.stringify(framed));
    assert.equal(framed.sample.tag, 'iframe'); assert.equal(framed.sample.frame, 'embedded');
    assert.doesNotMatch(JSON.stringify(framed), /Inner frame text/);

    // Esc inside the page and navigation both end picking without a sample.
    const esc = '9'.repeat(32);
    await host.panel({ op: 'pick_start', scope: A, request_id: esc });
    wc.focus(); wc.sendInputEvent({ type: 'keyDown', keyCode: 'Escape' });
    for (let i = 0; i < 100 && picks.at(-1)?.request_id !== esc; i++) await sleep(30);
    assert.deepEqual([picks.at(-1).request_id, picks.at(-1).status], [esc, 'cancelled']);
    for (let i = 0; i < 100 && host.picker.state !== 'idle'; i++) await sleep(30);
    const nav = '8'.repeat(32);
    await host.panel({ op: 'pick_start', scope: A, request_id: nav });
    await host.panel({ op: 'navigate', scope: A, url: `${base}/next` });
    assert.deepEqual([picks.at(-1).request_id, picks.at(-1).status, picks.at(-1).reason], [nav, 'cancelled', 'navigated']);
    for (let i = 0; i < 100 && host.picker.state !== 'idle'; i++) await sleep(30);
    assert.equal(host.picker.state, 'idle');

    // The shared CDP session stays attached for Bot commands, and they still work.
    assert.equal(wc.debugger.isAttached(), true);
    const snap = await host.command({ scope: A, action: 'snapshot' });
    assert.ok(snap.snapshot_id);
    assert.ok(states.every(state => !/button\.primary|"sample"/.test(state)), 'samples never travel with onState');
    console.log(`picker e2e: ${picks.length} picks verified on a real guest`);
    await finish(0);
  }).catch(fail);
}
