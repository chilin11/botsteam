'use strict';
// Chromium layout regression; uses no backend or user data.
const fs = require('node:fs');
const path = require('node:path');
const root = path.resolve(__dirname, '..');
if (process.versions.electron) {
  const {app, BrowserWindow} = require('electron');
  app.setPath('userData', process.env.BOTSTEAM_LAYOUT_TEST_HOME);
  const css = fs.readFileSync(path.join(root, 'web/style.css'), 'utf8');
  app.whenReady().then(async () => {
    const win = new BrowserWindow({width:1600, height:900, show:false, webPreferences:{backgroundThrottling:false}});
    const html = `<!doctype html><html><head><style>${css}</style></head><body class="grok-app"><div class="app-viewport"><aside class="app-sidebar"></aside><main class="chat-workspace"><div class="chat-body"><div class="chat-column"><div class="chat-scroll-container" id="chat-timeline" data-view="bot"><div class="chat-user-message"><span class="chat-user-bubble">User message</span></div><div class="chat-card" data-side="left">Bot answer</div><details class="turn-usage"><summary class="turn-usage-head">Usage</summary><div class="turn-usage-body">Token details</div></details></div><div class="dispatcher-island-wrapper"><div class="dispatcher-island">Composer</div></div></div><aside class="team-rail" hidden></aside></div></main><aside class="files-drawer" id="files-drawer"></aside></div></body></html>`;
    await win.loadURL('data:text/html;charset=utf-8,' + encodeURIComponent(html));
    for (const width of [1600, 1100, 444]) {
      win.setContentSize(width, 900);
      // macOS resize is asynchronous; don't accidentally test the previous width.
      for (let n=0; n<100 && await win.webContents.executeJavaScript('innerWidth') !== width; n++) await new Promise(resolve => setTimeout(resolve, 10));
      for (const open of [false, true, false]) {
        const m = await win.webContents.executeJavaScript(`(() => {
          document.querySelector('#files-drawer').classList.toggle('open', ${open});
          document.querySelector('.turn-usage').open = ${open};
          const rect = s => { const b=document.querySelector(s).getBoundingClientRect(); return {left:b.left,right:b.right,width:b.width}; };
          return {viewport:innerWidth, timeline:rect('#chat-timeline'), user:rect('.chat-user-message'), reply:rect('.chat-card'), usage:rect('.turn-usage'), composer:rect('.dispatcher-island'), scroll:document.documentElement.scrollWidth};
        })()`);
        if (m.viewport !== width || m.composer.width > 801 || Math.abs((m.composer.left+m.composer.right-m.timeline.left-m.timeline.right)/2)>2 || Math.abs(m.reply.left-m.composer.left)>2 || Math.abs(m.user.right-m.composer.right)>2 || m.scroll>width+1) throw new Error(JSON.stringify({width,open,...m}));
        // The current footer is compact while collapsed, full-width when expanded.
        if (Math.abs(m.usage.left-m.composer.left)>2 || m.usage.width>m.composer.width+2 || (open && Math.abs(m.usage.right-m.composer.right)>2) || (!open && m.usage.width>=m.composer.width)) throw new Error(`usage layout: ${JSON.stringify({width,open,...m})}`);
      }
    }
    win.setContentSize(1600,900);
    for (let n=0; n<100 && await win.webContents.executeJavaScript('innerWidth') !== 1600; n++) await new Promise(resolve => setTimeout(resolve,10));
    const team = await win.webContents.executeJavaScript(`(() => { const t=document.querySelector('#chat-timeline');t.dataset.view='project';return {timeline:getComputedStyle(t).paddingLeft,composer:getComputedStyle(document.querySelector('.dispatcher-island-wrapper')).paddingLeft}; })()`);
    if (team.timeline !== '28px' || team.composer !== '24px') throw new Error(`team layout changed: ${JSON.stringify(team)}`);
    win.close(); app.quit();
  }).catch(error => {console.error(error); app.exit(1);});
} else {
  const {test} = require('node:test');
  const assert = require('node:assert/strict');
  const os = require('node:os');
  const {spawnSync} = require('node:child_process');
  test('single Bot chat stays centered and aligned as the workbench and viewport change', {skip: !!process.env.CI || (process.platform === 'linux' && !process.env.DISPLAY && !process.env.WAYLAND_DISPLAY)}, () => {
    const home = fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'botsteam-single-layout-'));
    try {
      const env = {...process.env, BOTSTEAM_LAYOUT_TEST_HOME:home}; delete env.ELECTRON_RUN_AS_NODE;
      const result = spawnSync(require('electron'), [__filename], {cwd:root, env, encoding:'utf8', timeout:30000});
      assert.equal(result.status, 0, result.stderr || String(result.error));
    } finally { fs.rmSync(home, {recursive:true, force:true}); }
  });
}
