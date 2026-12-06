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
    // Team/project view is centered like single-Bot chat and re-centers when the workbench opens or closes.
    for (const open of [false, true, false]) {
      const team = await win.webContents.executeJavaScript(`(() => { document.querySelector('#files-drawer').classList.toggle('open', ${open}); const t=document.querySelector('#chat-timeline');t.dataset.view='project';
        const w=document.querySelector('.dispatcher-island-wrapper'), px=(el,side)=>parseFloat(getComputedStyle(el)['padding'+side]), tb=t.getBoundingClientRect(), cb=document.querySelector('.dispatcher-island').getBoundingClientRect();
        return {tl:px(t,'Left'),tr:px(t,'Right'),cl:px(w,'Left'),cr:px(w,'Right'),timelineCenter:(tb.left+tb.right)/2,composerCenter:(cb.left+cb.right)/2,composer:cb.width}; })()`);
      // Symmetric padding and a shared center always; with room to spare (workbench closed) the 800px column is centered, not floored.
      if (Math.abs(team.tl-team.tr)>1 || Math.abs(team.cl-team.cr)>1 || team.composer>801 || Math.abs(team.timelineCenter-team.composerCenter)>2 || (!open && (team.tl<=28 || Math.abs(team.tl-team.cl)>1))) throw new Error(`team layout not centered: ${JSON.stringify({open,...team})}`);
    }
    await win.webContents.executeJavaScript(`document.querySelector('#files-drawer').classList.remove('open')`);
    // Exercise the real footer markup, styles and composer with fixture state, not a live host.
    const js = code => win.webContents.executeJavaScript(code);
    win.webContents.session.webRequest.onBeforeRequest((req, done) => done({cancel:
      !req.url.startsWith('file:') || (req.url.endsWith('.js') && !/\/(composer|remote|employee-targets|model-capabilities)\.js$/.test(req.url))}));
    await win.loadFile(path.join(root, 'web/index.html'));
    await js(`document.documentElement.classList.remove('app-starting');
      window.fixtureProject={id:'remote',workspace:{kind:'ssh',canonical_root:'/srv/'+'long-name-'.repeat(14)}};
      const emp={id:'bot',enabled:true,model_id:'Gemini',thinking_level:'high'};
      window.fixtureComposer=new BotsTeamComposer({project:()=>fixtureProject,projects:()=>[fixtureProject],
        view:()=>({type:'project'}),target:()=>emp.id,employee:()=>emp,employeeName:()=>emp.id,language:()=>'en',
        providers:()=>[],model:()=>null,permissions:()=>({mode:()=>'ask',loaded:true})});
      fixtureComposer.init();document.getElementById('main-context').hidden=false;`);
    const assert = require('node:assert/strict');
    win.webContents.debugger.attach('1.3');
    const key=async (key,code)=>{for(const type of ['keyDown','keyUp']) await win.webContents.debugger.sendCommand('Input.dispatchKeyEvent',{type,key,code:key,windowsVirtualKeyCode:code,nativeVirtualKeyCode:code,text:type==='keyDown'&&key==='Enter'?'\r':''});};
    for (const width of [1280, 390]) {
      win.setContentSize(width, 800);
      for (let n=0; n<100 && await js('innerWidth')!==width; n++) await new Promise(resolve=>setTimeout(resolve,10));
      const layout=await js(`(() => { const el=id=>document.getElementById(id), box=id=>el(id).getBoundingClientRect();
        const bar=box('bot-workspace-bar'), island=box('attachment-drop-zone');
        return {width:innerWidth, aligned:bar.left===island.left && bar.right===island.right && bar.top>=island.bottom,
          fits:el('bot-workspace-bar').scrollWidth<=bar.width+1 && bar.right<=innerWidth && bar.bottom<=innerHeight,
          ssh:el('composer-workspace-label').textContent.startsWith('SSH · ') && el('btn-composer-workspace').title===fixtureProject.workspace.canonical_root,
          note:!!el('composer-note')}; })()`);
      assert.deepEqual(layout,{width,aligned:true,fits:true,ssh:true,note:false});
      for (const kind of ['workspace','permission']) {
        const trigger=`btn-composer-${kind}`;
        await js(`document.getElementById('${trigger}').focus()`);
        await key('Enter',13);
        const opened=await js(`(() => { const p=document.getElementById('composer-popover');return {hidden:p.hidden,top:p.getBoundingClientRect().top,focus:document.activeElement.id}; })()`);
        assert.ok(!opened.hidden && opened.top>=0, `${width}: ${kind}: ${JSON.stringify(opened)}`);
        await key('Escape',27);
        assert.ok(await js(`document.getElementById('composer-popover').hidden && document.activeElement.id==='${trigger}'`));
      }
    }
    assert.ok(await js(`fixtureProject={id:'bot'};fixtureComposer.refresh();document.getElementById('btn-composer-permission').hidden && document.getElementById('composer-workspace-label').textContent==='Add workspace'`));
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
