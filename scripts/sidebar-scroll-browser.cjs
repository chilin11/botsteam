'use strict';
// Real sidebar HTML/CSS with inert fixture rows; no backend, daily data or model calls.
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const assert = require('node:assert/strict');
if (!process.versions.electron) {
  const {spawnSync} = require('node:child_process');
  const env = {...process.env}; delete env.ELECTRON_RUN_AS_NODE;
  const result = spawnSync(require('electron'), [__filename], {env, stdio: 'inherit', timeout: 55000});
  if (result.error) console.error(result.error);
  process.exit(result.status === 0 ? 0 : 1);
}
const {app, BrowserWindow} = require('electron');
const http = require('node:http');
const root = path.resolve(__dirname, '..');
const output = fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'sidebar-scroll-'));
const home = path.join(output, 'user-data');
app.setPath('userData', home);
// Deterministic wheel handling on slow CI VMs: no smooth-scroll animation to wait out.
app.commandLine.appendSwitch('disable-smooth-scrolling');
app.whenReady().then(async () => {
  let server, win;
  try {
    let html = fs.readFileSync(path.join(root, 'web/index.html'), 'utf8');
    html = html.replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, '').replace('class="app-starting"', '');
    const failures = [];
    server = http.createServer((req, res) => {
      if (req.url === '/') { res.setHeader('Content-Type', 'text/html'); res.end(html); return; }
      if (/^\/[a-z-]+\.css$/.test(req.url)) {
        res.setHeader('Content-Type', 'text/css');
        res.end(fs.readFileSync(path.join(root, 'web', req.url.slice(1)))); return;
      }
      failures.push(req.url); res.writeHead(404).end();
    });
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    win = new BrowserWindow({width: 1280, height: 960, show: false, webPreferences: {nodeIntegration: false, contextIsolation: true, backgroundThrottling: false}});
    win.webContents.on('console-message', event => { if (event.level === 'error') failures.push(event.message); });
    await win.loadURL(`http://127.0.0.1:${server.address().port}`);
    win.webContents.debugger.attach('1.3');
    const js = source => win.webContents.executeJavaScript(source);
    const settle = () => new Promise(resolve => setTimeout(resolve, 120));
    // A slow runner may deliver the wheel a few frames later; wait for the effect, bounded.
    const until = async (source, ms = 3000) => { const end = Date.now() + ms; while (Date.now() < end) { if (await js(source)) return true; await new Promise(resolve => setTimeout(resolve, 50)); } return false; };
    const reports = [];
    for (const [width, height, bots, theme] of [[1280, 960, 7, 'dark'], [1100, 600, 7, 'light'], [860, 580, 20, 'light'], [390, 720, 20, 'dark']]) {
      win.setContentSize(width, height); await settle();
      await js(`(() => {
        document.documentElement.dataset.desktopPlatform='darwin';
        document.documentElement.dataset.theme=${JSON.stringify(theme)};
        document.body.classList.add('sidebar-open');
        window.projects=document.getElementById('sidebar-project-list');
        window.bots=document.getElementById('sidebar-bot-list');
        const node=(tag,cls,text)=>{const el=document.createElement(tag);el.className=cls;if(text)el.textContent=text;return el;};
        projects.replaceChildren();bots.replaceChildren();
        for(let i=0;i<40;i++){
          const row=node('div','sidebar-project-row'),button=node('button','sidebar-item');
          button.append(node('span','sidebar-item-name','Workspace '+i));row.append(button);projects.append(row);
          if(i===0){const rail=node('div','sidebar-conversations');for(let j=0;j<18;j++){const thread=node('div','conversation-row');thread.append(node('button','conversation-main','Conversation '+j));rail.append(thread);}projects.append(rail);}
        }
        for(let i=0;i<${bots};i++){
          const button=node('button','sidebar-item sidebar-bot-item'),info=node('div','sidebar-bot-info');
          info.append(node('div','sidebar-bot-name','Bot '+i),node('div','sidebar-bot-sub','provider/model'));button.append(info);bots.append(button);
        }
        projects.scrollTop=0;bots.scrollTop=0;
        window.snapshot=()=>({projectTop:projects.scrollTop,botTop:bots.scrollTop,
          projectHeader:document.querySelector('.sidebar-project-section .sidebar-section-header').getBoundingClientRect().top,
          botHeader:document.querySelector('.sidebar-team-section .sidebar-section-header').getBoundingClientRect().top,
          botY:bots.getBoundingClientRect().top,toolsY:document.querySelector('.sidebar-bottom-bar').getBoundingClientRect().top,
          outer:document.getElementById('app-sidebar').scrollTop,page:document.scrollingElement.scrollTop});
      })()`);
      await settle(); // Let the narrow sidebar's native entry animation finish before measuring.
      const before = await js('snapshot()');
      const point = await js('({x:projects.getBoundingClientRect().x+60,y:projects.getBoundingClientRect().y+projects.clientHeight/2})');
      await win.webContents.debugger.sendCommand('Input.dispatchMouseEvent', {type: 'mouseWheel', ...point, deltaX: 0, deltaY: 360});
      await until('projects.scrollTop > 0'); await settle();
      const after = await js('snapshot()');
      assert.ok(after.projectTop > 0, 'native wheel must scroll workspaces: '+JSON.stringify({before, after}));
      for (const field of ['projectHeader', 'botHeader', 'botY', 'toolsY', 'botTop', 'outer', 'page']) assert.equal(after[field], before[field], field+' moved with workspaces');
      await js('projects.scrollTop=projects.scrollHeight'); await settle();
      await win.webContents.debugger.sendCommand('Input.dispatchMouseEvent', {type: 'mouseWheel', ...point, deltaX: 0, deltaY: 360});
      await settle();
      const atEnd = await js('snapshot()');
      for (const field of ['projectHeader', 'botHeader', 'botY', 'toolsY', 'botTop', 'outer', 'page']) assert.equal(atEnd[field], before[field], field+' moved at workspace scroll boundary');
      const fit = await js(`(() => {
        const sidebar=document.getElementById('app-sidebar'),tools=document.querySelector('.sidebar-bottom-bar');
        const last=projects.lastElementChild;const r=last.getBoundingClientRect(),p=projects.getBoundingClientRect();
        return {height:innerHeight,width:innerWidth,pageHeight:document.documentElement.scrollHeight,pageWidth:document.documentElement.scrollWidth,
          sidebarHeight:sidebar.clientHeight,sidebarScrollHeight:sidebar.scrollHeight,toolsBottom:tools.getBoundingClientRect().bottom,
          projectsHeight:projects.clientHeight,lastVisible:r.bottom<=p.bottom+1&&r.top>=p.top-1};
      })()`);
      assert.ok(fit.projectsHeight >= 40, 'workspace retains usable space: '+JSON.stringify(fit));
      assert.equal(fit.lastVisible, true, 'last workspace is reachable');
      assert.ok(fit.toolsBottom <= height && fit.sidebarScrollHeight <= fit.sidebarHeight+1, JSON.stringify(fit));
      assert.ok(fit.pageHeight <= height+1 && fit.pageWidth <= width+1, JSON.stringify(fit));
      const projectTop = await js('projects.scrollTop');
      await js('bots.lastElementChild.focus()'); await settle();
      const botFocus = await js(`(() => {const b=bots.getBoundingClientRect(),last=bots.lastElementChild.getBoundingClientRect();return {visible:last.bottom<=b.bottom+1&&last.top>=b.top-1,top:bots.scrollTop,outer:document.getElementById('app-sidebar').scrollTop,projects:projects.scrollTop};})()`);
      assert.equal(botFocus.visible, true, 'last Bot stays keyboard-accessible');
      assert.equal(botFocus.outer, 0); assert.equal(botFocus.projects, projectTop);
      if (height < 800) assert.ok(botFocus.top > 0, 'short windows/custom Bots need their own scroller');
      fs.writeFileSync(path.join(output, `sidebar-${width}x${height}.png`), (await win.webContents.capturePage()).toPNG());
      const noticeLayout = await js(`(() => {
        const byId=id=>document.getElementById(id), notice=byId('workspace-notice'),
          header=byId('workspace-context-bar'), toggle=byId('btn-sidebar-toggle'), composer=byId('attachment-drop-zone');
        const titleBar=()=>[header.getBoundingClientRect().top,header.getBoundingClientRect().height,toggle.getBoundingClientRect().top];
        const before=titleBar();
        byId('workspace-notice-text').textContent='Could not refresh questions. Existing choices were kept.';
        notice.classList.add('is-error'); notice.hidden=false;
        const box=notice.getBoundingClientRect(), input=composer.getBoundingClientRect();
        const result={before, after:titleBar(), shown:box.height>0, aboveInput:box.bottom<=input.top && input.top-box.bottom<=12,
          belowHeader:box.top>=header.getBoundingClientRect().bottom,
          fits:box.left>=0 && box.right<=innerWidth && document.documentElement.scrollHeight<=innerHeight+1};
        notice.hidden=true;
        return result;
      })()`);
      assert.deepEqual(noticeLayout.after, noticeLayout.before, 'showing a workspace notice must not move the title bar or sidebar toggle');
      assert.ok(noticeLayout.shown && noticeLayout.aboveInput && noticeLayout.belowHeader && noticeLayout.fits, JSON.stringify(noticeLayout));
      reports.push({width, height, bots, theme, before, after, fit, botFocus});
    }
    assert.deepEqual(failures, []);
    fs.writeFileSync(path.join(output, 'result.json'), JSON.stringify(reports, null, 2));
    console.log('PASS: native workspace wheel/boundary, fixed Bots/headers/tools, keyboard Bot access, viewport fit and stationary title bar with notices at '+reports.map(r=>`${r.width}x${r.height}`).join(', ')+'. Evidence: '+output);
  } catch (error) { console.error(error); process.exitCode = 1; }
  finally {
    if (win) win.destroy();
    if (server) server.close();
    fs.rmSync(home, {recursive: true, force: true});
    app.exit(process.exitCode || 0);
  }
});
