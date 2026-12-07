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
    // setContentSize is asynchronous: a slow runner can still lay out the previous size after a fixed delay,
    // which made `before` measure the 390x720 sidebar and `after` the 1280x960 one. Wait for the real viewport.
    const resize = async (width, height) => {
      win.setContentSize(width, height);
      if (!await until(`innerWidth===${width}&&innerHeight===${height}`, 10000)) throw new Error(`viewport never reached ${width}x${height}: `+JSON.stringify(await js('[innerWidth,innerHeight]')));
      await settle();
    };
    // Finite sidebar animations (e.g. the narrow sidebar's 180ms surface-enter) must end before measuring positions;
    // unrelated page animations such as the welcome hero's 14s breathe are ignored.
    const animationsDone = () => js(`Promise.race([Promise.all(document.getAnimations().filter(a=>{const e=a.effect,t=e&&e.target;
      return t&&t.closest&&t.closest('#app-sidebar')&&e.getComputedTiming().endTime!==Infinity;}).map(a=>a.finished.catch(()=>{}))),
      new Promise(resolve=>setTimeout(resolve,3000))])`).then(settle);
    await js(fs.readFileSync(path.join(root, 'web/sidebar-recent.js'), 'utf8'));
    const recent = await js(`(async () => {
      const projects = document.querySelector('#tab-sidebar-projects'), tab = document.querySelector('#tab-sidebar-recent'), list = document.querySelector('#sidebar-recent-list');
      const chats = Array.from({length:11}, (_,i) => ({project_id:'p',channel:'project',conversation_id:'c'+i,title:'Chat '+i,project_name:'Project'}));
      chats.push({project_id:'p',channel:'direct',employee_id:'member',title:'Member',project_name:'Project'});
      let clicks = [], errors = [], unreadable = false, block, release, query = '';
      const rail = new BotsTeamRecentRail({api:async path => { if (block && path.startsWith('/api/history/projects/')) await block;
        return {ok:!unreadable,status:503,json:async()=>path.endsWith('/recent')?chats:path.includes('/history/')?{id:'p'}:{id:'c0',project_id:'p'}}; },
        language:()=> 'en', query:()=>query, navigation:()=>0, project:()=>({id:'p'}), selected:()=>false, busy:()=>false, canLeave:()=>true,
        name:()=> 'Member', notice:x=>errors.push(x), activateProject:(p,v)=>{clicks.push([p.id,v.type,v.id]);return true;}, conversations:()=>({openHistory:c=>{clicks.push(c.id);return true;}})});
      const flush = () => new Promise(resolve=>setTimeout(resolve,0));
      projects.dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowRight'})); await flush();
      const initial = [list.querySelectorAll('.sidebar-recent-row').length,tab.getAttribute('aria-selected'), getComputedStyle(document.querySelector('#sidebar-project-list')).display];
      list.querySelector('.sidebar-recent-more').click(); const expanded = list.querySelectorAll('.sidebar-recent-row').length;
      list.firstElementChild.click(); await flush(); list.lastElementChild.click(); await flush();
      block = new Promise(resolve=>release=resolve); list.firstElementChild.click(); projects.click(); release(); await flush();
      tab.click(); await flush(); query = 'member'; rail.render(); const filtered = list.querySelectorAll('.sidebar-recent-row').length;
      unreadable = true; await rail.refresh(true); const kept = !!list.querySelector('.sidebar-recent-row') && /Retry/.test(list.textContent);
      projects.click(); return {initial,expanded,clicks,errors,filtered,kept};
    })()`);
    assert.deepEqual(recent, {initial:[10,'true','none'],expanded:12,clicks:[['p','project','p'],'c0',['p','bot','member']],errors:[],filtered:1,kept:true});
    await js(fs.readFileSync(path.join(root, 'web/send-mode.js'), 'utf8'));
    await resize(390, 720);
    const modes = await js(`(() => {
      const $=id=>document.getElementById(id), wrap=$('send-mode-wrap'), toggle=$('send-mode'), send=$('btn-send-stop'), menu=$('send-mode-menu');
      const [steer,next]=menu.children, visible=e=>getComputedStyle(e).display!=='none';
      const idle = visible(send) && !document.getElementById('btn-stop-current') && !visible(wrap), input=$('chat-input-text'); let changes=0;
      input.disabled=false;
      const ui = new BotsTeamSendModeMenu(wrap,()=>{ changes++; ui.sync('run-a',false); input.focus(); });
      wrap.hidden=false; ui.sync('run-a',false); toggle.click();
      const rect=menu.getBoundingClientRect(), anchor=toggle.getBoundingClientRect();
      const fit=rect.left>=0 && rect.right<=innerWidth && rect.top>=0 && rect.bottom<anchor.top;
      const key=(node,key)=>node.dispatchEvent(new KeyboardEvent('keydown',{key,bubbles:true,cancelable:true}));
      key(steer,'ArrowDown'); const arrow=document.activeElement===next; next.click();
      const selected=toggle.value==='next' && next.getAttribute('aria-checked')==='true' && menu.hidden && document.activeElement===input;
      toggle.click(); key(next,'Escape'); const escape=menu.hidden && document.activeElement===toggle;
      ui.sync('run-acp',true); toggle.click(); const acp=steer.disabled && document.activeElement===next; steer.click();
      wrap.hidden=true; ui.sync('',false); return {idle,fit,arrow,selected,escape,acp,changes,closed:menu.hidden};
    })()`);
    assert.deepEqual(modes,{idle:true,fit:true,arrow:true,selected:true,escape:true,acp:true,changes:1,closed:true});
    const reports = [];
    for (const [width, height, bots, theme] of [[1280, 960, 7, 'dark'], [1100, 600, 7, 'light'], [860, 580, 20, 'light'], [390, 720, 20, 'dark']]) {
      await resize(width, height);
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
      await animationsDone(); // Let the narrow sidebar's native entry animation finish before measuring.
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
