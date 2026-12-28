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
    // Compare measured positions, not just the formatted text: changes and partial markers vary by turn.
    await win.webContents.insertCSS(fs.readFileSync(path.join(root, 'web/team-block.css'), 'utf8'));
    for (const file of ['dom.js','turn-usage.js','turn-changes.js']) await win.webContents.executeJavaScript(fs.readFileSync(path.join(root,'web',file),'utf8'));
    await win.webContents.executeJavaScript(`(async () => {
      const host = document.querySelector('#chat-timeline');
      for (const lang of ['zh', 'en']) {
        host.replaceChildren();
        const usage = new BotsTeamTurnUsage({language:()=>lang,scope:()=>lang,project:()=>({id:'p'}),name:id=>id,api:async url=>{
          const id = url.split('/')[3], i = Number(id.at(-1));
          const tokens = {total:[237,35278001,299450,1336][i],input:[14,0,99,0][i],cache_read:[86,100,1,0][i],cache_write:0};
          const speed = {output_tokens:[7,112,1220,80][i],duration_ms:1000,measured_calls:1,partial:i===2};
          return {ok:true,json:async()=>({ready:true,task_id:id,project_id:'p',tokens,speed,complete:i!==2,status:i===2?'interrupted':'completed',bots:[{employee_id:'bot',known_runs:1,runs:1,tokens,speed}]})};
        }});
        for (const team of [false,true]) for (let i=0;i<4;i++) {
          const id=lang+team+i, group={id,root:{id,status:'completed'},children:[]}, card=usage.card(group);
          if (!team) { host.append(card); continue; }
          const changes=document.createElement('details'), head=document.createElement('summary'), title=document.createElement('span');
          changes.className='turn-changes'; title.textContent=i===1?'Changes · 12 files':'Changes'; head.append(title); changes.append(head);
          host.append(BotsTeamTurnChanges.footer(group,[changes,card]));
        }
        await new Promise(resolve=>requestAnimationFrame(resolve));
        for (const width of [680,460,310,265,180]) {
          host.style.cssText='width:'+width+'px; padding:0; overflow:visible';
          const metrics=[...host.querySelectorAll('.turn-usage-meta')];
          if (metrics.length!==8) throw Error('missing turn summaries');
          for (const kind of ['tokens','cache','speed']) {
            const xs=metrics.map(row=>row.querySelector('.is-'+kind+' .usage-value')).filter(Boolean).map(el=>el.getBoundingClientRect().left);
            if (xs.length!==(kind==='cache'?6:8) || Math.max(...xs)-Math.min(...xs)>1) throw Error('misaligned '+[lang,width,kind,xs]);
          }
          for (const metric of host.querySelectorAll('.usage-metric')) {
            const rect=metric.getBoundingClientRect(), bounds=host.getBoundingClientRect();
            if (rect.right>bounds.right+1 || rect.left<bounds.left-1 || metric.scrollWidth>metric.clientWidth+1) throw Error('overflow '+[lang,width,metric.textContent]);
          }
        }
      }
    })()`);
    // Exercise the real footer markup, styles and composer with fixture state, not a live host.
    const js = code => win.webContents.executeJavaScript(code);
    win.webContents.session.webRequest.onBeforeRequest((req, done) => done({cancel:
      !req.url.startsWith('file:') || (req.url.endsWith('.js') && !/\/(composer|context|remote|employee-targets|settings)\.js$/.test(req.url))}));
    await win.loadFile(path.join(root, 'web/index.html'));
    await js(`document.documentElement.classList.remove('app-starting');
      window.fixtureProject={id:'remote',workspace:{kind:'ssh',canonical_root:'/srv/'+'long-name-'.repeat(14)}};
      const emp={id:'bot',enabled:true,provider_id:'local',model_id:'base',thinking_level:'high'};
      const models=[{id:'base',contextWindow:128000},{id:'code-plus',contextWindow:200000,supportedThinkingLevels:['low','high']},{id:'text',reasoning:false}];
      window.saves=[];window.modeWrites=[];
      const permissions={mode:()=>'ask',loaded:true,applyMode:async mode=>{modeWrites.push(mode);return false;}};
      window.fixtureComposer=new BotsTeamComposer({project:()=>fixtureProject,projects:()=>[fixtureProject],
        view:()=>({type:'project'}),target:()=>emp.id,employee:()=>emp,employeeName:()=>emp.id,language:()=>'en',
        providers:()=>[{id:'local',models},{kind:'acp',id:'antigravity-acp',models:[{id:'acp-only'}]}],model:()=>models[0],permissions:()=>permissions,
        conversationScoped:()=>true,saveModel:async(e,p,m,t)=>saves.push([e.id,p,m.id,t])});
      fixtureComposer.init();window.contextVisits=[];
      window.meter=new BotsTeamContext.Context({language:()=>innerWidth>600?'zh':'en',api:async()=>({ok:false}),openSettings:(...args)=>contextVisits.push(args),
        state:()=>({enabled:true,scope:'fixture',employee:{...emp,auto_compact:true,compact_threshold:75},model:models[0],tasks:[{id:'task',assigned_employee_id:'bot',status:'completed'}]})});
      meter.refresh();meter.ingest('task',{contextUsage:{tokens:87040,contextWindow:128000}});`);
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
      await js(`meter.refresh();document.getElementById('main-context-ring').focus()`);
      await key('Enter',13);
      assert.equal(await js('document.activeElement.id'),'btn-context-policy');
      assert.ok(await js(`(()=>{const p=document.getElementById('main-context-popover'),b=p.getBoundingClientRect();return getComputedStyle(p).visibility==='visible'&&b.left>=0&&b.top>=0&&b.right<=innerWidth&&p.scrollWidth<=p.clientWidth+1&&document.getElementById('main-context-left').textContent==='41.0K'})()`));
      await key('Escape',27);
      assert.equal(await js('document.activeElement.id'),'main-context-ring');
      await key('Enter',13);await key('Enter',13);
      assert.deepEqual(await js('contextVisits.splice(0)'),[['bots','bot']]);
      for (const kind of ['workspace','permission']) {
        const trigger=`btn-composer-${kind}`;
        await js(`document.getElementById('${trigger}').focus()`);
        await key('Enter',13);
        const opened=await js(`(() => { const p=document.getElementById('composer-popover');return {hidden:p.hidden,top:p.getBoundingClientRect().top,focus:document.activeElement.id}; })()`);
        assert.ok(!opened.hidden && opened.top>=0, `${width}: ${kind}: ${JSON.stringify(opened)}`);
        if(kind==='permission') {
          assert.equal(await js(`document.activeElement.dataset.permissionMode`),'ask');
          await key('ArrowDown',40);await js('fixtureComposer.refresh()');
          assert.equal(await js(`document.activeElement.dataset.permissionMode`),'files');
          assert.deepEqual(await js('modeWrites'),[]);
        }
        await key('Escape',27);
        assert.ok(await js(`document.getElementById('composer-popover').hidden && document.activeElement.id==='${trigger}'`));
      }
      await js(`saves.length=0;document.getElementById('btn-composer-model').click()`);
      assert.equal(await js(`document.querySelectorAll('.composer-model-row').length`),3);
      assert.ok(await js(`document.querySelectorAll('.composer-level-pick').length===2 && document.getElementById('composer-popover-body').scrollWidth<=document.getElementById('composer-popover-body').clientWidth+1`));
      await js(`document.activeElement.value='plus local';document.activeElement.dispatchEvent(new Event('input'));document.activeElement.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',isComposing:true,bubbles:true}));`);
      assert.deepEqual(await js('saves'),[]);
      await key('ArrowDown',40); assert.equal(await js('document.activeElement.dataset.modelId'),'code-plus');
      await key('ArrowRight',39);assert.equal(await js('document.activeElement.className'),'composer-level-pick');
      await key('Enter',13);assert.deepEqual(await js('saves'),[]);
      await js(`document.querySelector('#composer-popover-body button:last-child').click()`);
      assert.equal(await js(`document.querySelector('.composer-search').value`),'plus local');
      await key('Enter',13);await key('ArrowDown',40);await key('Enter',13);
      assert.deepEqual(await js('saves'),[['bot','local','code-plus','high']]);
      assert.equal(await js(`document.activeElement.id`),'btn-composer-model');
      await key('Enter',13);
      await js(`document.activeElement.value='text';document.activeElement.dispatchEvent(new Event('input'));`);
      await key('Enter',13);
      assert.deepEqual(await js('saves.at(-1)'),['bot','local','text','off']);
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
