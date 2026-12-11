'use strict';
// Real index.html + notification modules in Electron against a fixture backend
// that serves the frozen /api/notifications contract. Checks rendering, the
// badge, mark-all request body and the settings pane; saves screenshots.
const fs = require('node:fs'), path = require('node:path'), os = require('node:os');
const assert = require('node:assert/strict');
if (!process.versions.electron) {
  const { spawnSync } = require('node:child_process'); const env = { ...process.env }; delete env.ELECTRON_RUN_AS_NODE;
  const result = spawnSync(require('electron'), [__filename], { env, stdio: 'inherit', timeout: 55000 });
  if (result.error) console.error(result.error);
  process.exit(result.status === 0 ? 0 : 1);
}
const { app, BrowserWindow } = require('electron'), http = require('node:http');
const root = path.resolve(__dirname, '../web');
const output = fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'notifications-browser-'));
app.setPath('userData', path.join(output, 'user-data'));
const SERVER = 'a'.repeat(32), E = 'e'.repeat(32);
app.whenReady().then(async () => {
  let win, server;
  try {
    const modules = new Set(['theme.js', 'typography.js', 'dom.js', 'appearance.js', 'choices.js', 'provider-presets.js', 'settings.js', 'localize.js', 'i18n.js', 'notification-sync.js', 'notifications.js']);
    const html = fs.readFileSync(path.join(root, 'index.html'), 'utf8').replace(/<script src="([^"]+)"><\/script>/g, (tag, name) => modules.has(name) ? tag : '');
    const receipts = [], failures = [];
    const inbox = { version: 1, server_id: SERVER, cursor: `${E}:7`, retained_from: `${E}:1`, more: false, reset: true, gap: false, items: [], read_ids: [], ignored_ids: [],
      pending: [
        { id: 'p:perm1', kind: 'permission_pending', source_id: 'perm1', read: false, task_id: 't1', run_id: 'r1', project_id: 'proj_a', conversation_id: 'conv_a', employee_id: 'bot_x', loop_id: '' },
        { id: 'q:q1', kind: 'question_pending', source_id: 'q1', read: true, task_id: 't2', run_id: 'r2', project_id: 'proj_a', conversation_id: 'conv_b', employee_id: '', loop_id: '' }],
      presence: { desktop_active: true, viewing: [] } };
    let round = 0;
    server = http.createServer((req, res) => {
      const send = (status, body) => { res.writeHead(status, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(body)); };
      if (req.url === '/') { res.setHeader('Content-Type', 'text/html'); res.end(html); return; }
      if (req.url.startsWith('/api/notifications/receipt')) { let body = ''; req.on('data', c => body += c); req.on('end', () => { receipts.push(JSON.parse(body)); send(200, { ok: true }); }); return; }
      if (req.url.startsWith('/api/notifications/presence')) { send(200, { ok: true, ttl_seconds: 30 }); return; }
      if (req.url.startsWith('/api/notifications')) {
        round++;
        if (round === 1) { send(200, inbox); return; }
        send(200, { ...inbox, reset: false, items: [
          { id: `${E}:5`, status: 'failed', created_at: '2026-12-11T08:00:00Z', task_id: 't5', project_id: 'proj_a', conversation_id: 'conv_a', employee_id: 'bot_x' },
          { id: `${E}:6`, status: 'interrupted', created_at: '2026-12-11T08:05:00Z', task_id: 't6', project_id: 'proj_a', conversation_id: 'conv_c', employee_id: 'bot_x' },
          { id: `${E}:7`, status: 'completed', created_at: '2026-12-11T08:10:00Z', task_id: 't7', project_id: 'direct_bot_x', conversation_id: '', employee_id: 'bot_x' }], read_ids: [`${E}:7`] });
        return;
      }
      if (req.url.startsWith('/api/conversations/')) { send(200, { id: 'conv', title: req.url.includes('conv_a') ? 'Fix login flow' : 'Release notes', archived: req.url.includes('conv_c') }); return; }
      if (req.url === '/favicon.ico') { res.writeHead(204).end(); return; }
      if (!/^\/[a-z0-9-]+\.(css|js)$/.test(req.url)) { res.writeHead(404).end(); return; }
      res.setHeader('Content-Type', req.url.endsWith('.js') ? 'text/javascript' : 'text/css');
      res.end(fs.readFileSync(path.join(root, req.url.slice(1))));
    });
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    win = new BrowserWindow({ width: 1200, height: 900, show: false, webPreferences: { contextIsolation: true, nodeIntegration: false, backgroundThrottling: false } });
    win.webContents.on('console-message', event => { if (event.level === 'error') failures.push(event.message); });
    await win.loadURL(`http://127.0.0.1:${server.address().port}/`);
    const run = source => win.webContents.executeJavaScript(source);
    await run(`(() => {
      window.BotsTeamAppearance.initStatic(document); window.BotsTeamLocalize?.apply(document, 'zh');
      const api = (url, init = {}) => fetch(url, {...init, headers: {'Content-Type': 'application/json'}, body: init.body ? JSON.stringify(init.body) : undefined});
      const modal = id => { document.getElementById(id).classList.add('active'); }, hide = id => document.getElementById(id).classList.remove('active');
      window.notices = [];
      window.BotsTeamNotifications.init({api, language: () => 'zh', notice: (m, e) => notices.push([m, e]), showModal: modal, hideModal: hide,
        projectName: id => ({proj_a: 'botsteam'})[id] || '', employeeName: id => id === 'bot_x' ? '前端' : '', viewing: () => null});
      return true;
    })()`);
    const wait = async (expr, label) => { for (let i = 0; i < 60; i++) { if (await run(expr)) return; await new Promise(r => setTimeout(r, 100)); } throw new Error(`timeout: ${label}`); };
    await wait(`!document.getElementById('inbox-badge').hidden`, 'baseline badge');
    assert.equal(await run(`document.getElementById('inbox-badge').textContent`), '1', 'unread L1 counts; read L1 does not');
    await run(`document.getElementById('btn-sidebar-inbox').click()`);
    await wait(`document.querySelectorAll('.notification-row').length === 3`, 'results after next poll');
    await new Promise(r => setTimeout(r, 300));
    const state = await run(`({badge: document.getElementById('inbox-badge').textContent, urgent: document.getElementById('inbox-badge').classList.contains('is-urgent'),
      cards: [...document.querySelectorAll('.notification-card')].map(c => c.textContent), rows: [...document.querySelectorAll('.notification-row')].map(r => [r.className, r.querySelector('.notification-status').textContent, r.querySelector('.notification-where').textContent])})`);
    assert.equal(state.badge, '3'); assert.equal(state.urgent, true);
    assert.match(state.cards[0], /需要你授权/); assert.match(state.cards[1], /已读 · 仍待处理/);
    assert.deepEqual(state.rows.map(r => r[1]), ['已完成', '已中断', '失败']);
    assert.equal(state.rows[0][2], '单聊 · 前端'); assert.match(state.rows[2][2], /^botsteam · Fix login flow$/); assert.match(state.rows[1][2], /已归档/);
    await win.webContents.capturePage().then(image => fs.writeFileSync(path.join(output, 'inbox.png'), image.toPNG()));
    await run(`document.getElementById('btn-notifications-read-all').click()`);
    await wait(`document.getElementById('inbox-badge').hidden`, 'mark all');
    assert.deepEqual(receipts.at(-1), { server_id: SERVER, through_cursor: `${E}:7`, action_ids: ['p:perm1'], state: 'read' });
    await run(`document.getElementById('notifications-modal').classList.remove('active'); document.getElementById('bot-config-modal').classList.add('active');
      document.querySelectorAll('.settings-tab-pane').forEach(p => p.style.display = 'none'); document.getElementById('pane-notifications').style.display = 'block';
      window.BotsTeamNotifications.renderSettings(document.getElementById('notification-settings'));`);
    const prefs = await run(`[...document.querySelectorAll('#notification-settings input')].map(i => [i.id, i.checked, i.disabled])`);
    assert.deepEqual(prefs, [['notification-pref-system_enabled', true, true], ['notification-pref-action_required', true, true], ['notification-pref-task_problem', true, true], ['notification-pref-task_completed', false, true], ['notification-pref-transfer_result', true, true]], 'web: defaults shown, switches inert without the desktop bridge');
    assert.match(await run(`document.querySelector('.notification-platform').textContent`), /网页版不弹系统通知/);
    await new Promise(r => setTimeout(r, 400));
    await win.webContents.capturePage().then(image => fs.writeFileSync(path.join(output, 'settings.png'), image.toPNG()));
    assert.deepEqual(failures, []);
    console.log(`notifications browser check passed; screenshots in ${output}`);
  } catch (error) { console.error(error); process.exitCode = 1; }
  finally { win?.destroy(); server?.close(); app.quit(); }
});
