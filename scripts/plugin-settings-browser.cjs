'use strict';
// Isolated Chromium check of the actual settings DOM and scripts. No daily DB,
// model credentials, plugin execution or OS input; API data is a fixed fixture.
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
if (!process.versions.electron) {
  const { spawnSync } = require('node:child_process');
  const env = { ...process.env }; delete env.ELECTRON_RUN_AS_NODE;
  const result = spawnSync(require('electron'), [__filename], { env, stdio: 'inherit', timeout: 60000 });
  if (result.error) console.error(result.error);
  process.exit(result.status === 0 ? 0 : 1);
}
const { app, BrowserWindow } = require('electron');
const http = require('node:http');
const assert = require('node:assert/strict');
const root = path.resolve(__dirname, '..');
const scratch = process.env.PI_SCRATCH_DIR || os.tmpdir();
const home = fs.mkdtempSync(path.join(scratch, 'plugin-browser-'));
app.setPath('userData', home);
app.whenReady().then(async () => {
  let server, win;
  try {
    const index = JSON.parse(fs.readFileSync(path.join(root, 'resources/plugins/bundled.json'), 'utf8'));
    const plugins = index.packages.map(p => ({ ...JSON.parse(fs.readFileSync(path.join(root, 'resources/plugins', p.id, 'plugin.json'), 'utf8')), enabled: false, bundled: p.kind, digest: '0123456789abcdef'.repeat(4) }));
    const updates = [];
    server = http.createServer((req, res) => {
      if (req.url.startsWith('/api/')) {
        res.setHeader('Content-Type', 'application/json');
        const match = req.url.match(/^\/api\/plugins\/([^/]+)\/enable$/);
        if (match) { let body = ''; req.on('data', x => body += x); req.on('end', () => { const p = plugins.find(p => p.id === match[1]); p.enabled = JSON.parse(body).enabled; updates.push(p.id); res.end('{"ok":true}'); }); return; }
        res.end(JSON.stringify(plugins)); return;
      }
      let name = new URL(req.url, 'http://fixture').pathname;
      if (name === '/') name = '/index.html';
      if (!/^\/[a-zA-Z0-9_./-]+$/.test(name) || name.includes('..')) { res.writeHead(404).end(); return; }
      try {
        let body = fs.readFileSync(path.join(root, 'web', name));
        if (name === '/app.js') {
          const source = body.toString();
          const marker = '  initSession();';
          assert.equal(source.split(marker).length, 2);
          body = source.replace(marker, '  window.__pluginTest={load:loadPluginsList,lang:value=>{currentLang=value;}};');
        }
        res.setHeader('Content-Type', name.endsWith('.js') ? 'text/javascript' : name.endsWith('.css') ? 'text/css' : 'text/html');
        res.end(body);
      } catch { res.writeHead(404).end(); }
    });
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    win = new BrowserWindow({ width: 1100, height: 850, show: false, webPreferences: { nodeIntegration: false, contextIsolation: true } });
    const failures = [];
    win.webContents.on('console-message', event => { if (event.level === 'error') failures.push(event.message); });
    await win.loadURL(`http://127.0.0.1:${server.address().port}`);
    const js = source => win.webContents.executeJavaScript(source);
    await js(`document.getElementById('bot-config-modal').classList.add('active');document.querySelectorAll('.settings-tab-pane').forEach(p=>p.style.display='none');document.getElementById('pane-plugins').style.display='block';window.__pluginTest.lang('en');window.__pluginTest.load();`);
    let result = await js(`({rows:document.querySelectorAll('#plugins-table-body tr').length,text:document.getElementById('plugins-table-body').textContent})`);
    assert.equal(result.rows, 5); assert.match(result.text, /Official/); assert.match(result.text, /calc/); assert.match(result.text, /api.osv.dev/);
    await js(`document.querySelector('#plugins-table-body tr button').click();`);
    for (let i = 0; i < 40 && !updates.length; i++) await new Promise(r => setTimeout(r, 25));
    assert.equal(updates.length, 1); assert.equal(plugins[0].enabled, true);
    await js(`window.__pluginTest.lang('zh');window.__pluginTest.load();`);
    result = await js(`document.getElementById('plugins-table-body').textContent`); assert.match(result, /官方随包/); assert.match(result, /调用需授权/);
    for (const width of [1100, 700]) {
      win.setSize(width, 850); await new Promise(r => setTimeout(r, 80));
      const size = await js(`({scroll:document.documentElement.scrollWidth,width:innerWidth})`); assert.ok(size.scroll <= size.width + 1, JSON.stringify(size));
      fs.writeFileSync(path.join(scratch, `plugin-settings-${width}.png`), (await win.webContents.capturePage()).toPNG());
    }
    assert.equal(failures.length, 0, failures.join('\n'));
    console.log('PASS: real Chromium settings renders 5 bundled plugins, switches language, enables only on click, and fits 1100/700px; isolated API fixture, no real plugin execution.');
  } catch (error) { console.error(error); process.exitCode = 1; }
  finally { if (win) win.destroy(); if (server) server.close(); fs.rmSync(home, { recursive: true, force: true }); app.exit(process.exitCode || 0); }
});
