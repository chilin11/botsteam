'use strict';
// Actual settings DOM/modules, isolated local storage, no backend or model credentials.
const fs = require('node:fs'), path = require('node:path'), os = require('node:os');
const assert = require('node:assert/strict');
if (!process.versions.electron) {
  const {spawnSync} = require('node:child_process'); const env = {...process.env}; delete env.ELECTRON_RUN_AS_NODE;
  const result = spawnSync(require('electron'), [__filename], {env, stdio: 'inherit', timeout: 55000});
  if (result.error) console.error(result.error);
  process.exit(result.status === 0 ? 0 : 1);
}
const {app, BrowserWindow} = require('electron'), http = require('node:http');
const root = path.resolve(__dirname, '../web');
const output = fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'appearance-browser-'));
const home = path.join(output, 'user-data'); app.setPath('userData', home);
app.whenReady().then(async () => {
  let win, server;
  try {
    const modules = new Set(['theme.js', 'typography.js', 'appearance.js', 'choices.js', 'provider-presets.js', 'settings.js', 'localize.js', 'i18n.js']);
    const html = fs.readFileSync(path.join(root, 'index.html'), 'utf8').replace(/<script src="([^"]+)"><\/script>/g, (tag, name) => modules.has(name) ? tag : '');
    const failures = [], requests = [];
    server = http.createServer((req, res) => {
      if (req.url === '/') {res.setHeader('Content-Type', 'text/html'); res.end(html); return;}
      if (req.url === '/favicon.ico') {res.writeHead(204).end(); return;}
      if (!/^\/[a-z0-9-]+\.(css|js)$/.test(req.url)) {requests.push(req.url); res.writeHead(404).end(); return;}
      res.setHeader('Content-Type', req.url.endsWith('.js') ? 'text/javascript' : 'text/css');
      res.end(fs.readFileSync(path.join(root, req.url.slice(1))));
    });
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    win = new BrowserWindow({width: 1200, height: 1000, show: false, webPreferences: {contextIsolation: true, nodeIntegration: false, backgroundThrottling: false}});
    win.webContents.on('console-message', event => {if (event.level === 'error') failures.push(event.message);});
    const js = async source => {
      const result = await win.webContents.executeJavaScript(`(async()=>{try{return await (0,eval)(${JSON.stringify(source)})}catch(error){return {__failure:error.stack}}})()`);
      if (result?.__failure) throw Error(result.__failure);
      return result;
    };
    const settle = () => new Promise(resolve => setTimeout(resolve, 120));
    const boot = async () => {
      await js(`window.language=localStorage.getItem('botsteam_lang')||'zh';
        window.localize=()=>{document.querySelectorAll('[data-i18n]').forEach(el=>{const value=BotsTeamI18n[language][el.dataset.i18n];if(value)el.textContent=value;});BotsTeamLocalize.apply(document,language);BotsTeamChoices.refreshAll();};
        window.settings=new BotsTeamSettings({language:()=>language,onLanguage:value=>{language=value;localStorage.setItem('botsteam_lang',value);localize();},api:()=>{throw Error('Appearance must not call an API');}});
        BotsTeamChoices.init();settings.init();settings.selectTab('appearance');document.getElementById('bot-config-modal').classList.add('active');localize();BotsTeamTheme.ready();`);
      await settle();
    };
    await win.loadURL(`http://127.0.0.1:${server.address().port}`); await boot();
    win.webContents.debugger.attach('1.3');
    await js(`document.querySelector('#appearance-theme-choices [data-value="light"]').click();document.querySelector('#appearance-font-family-choices [data-value="serif"]').click();
      document.getElementById('appearance-chat-size').value='18';document.getElementById('appearance-chat-size').dispatchEvent(new Event('input',{bubbles:true}));
      document.getElementById('appearance-code-size').value='16';document.getElementById('appearance-code-size').dispatchEvent(new Event('input',{bubbles:true}));`);
    const reading = await js(`(() => {
      const preview=document.querySelector('.appearance-preview .chat-summary-content'),code=preview.querySelector('code');
      const actual=preview.closest('.chat-card').cloneNode(true);document.getElementById('chat-timeline').replaceChildren(actual);
      const member=document.createElement('p');member.className='member-inspector-body';member.textContent='Member';actual.append(member);
      const editor=document.createElement('textarea');editor.className='code-textarea';actual.append(editor);
      return {chat:getComputedStyle(preview).fontSize,actual:getComputedStyle(actual.querySelector('.chat-summary-content')).fontSize,code:getComputedStyle(code).fontSize,
        composer:getComputedStyle(document.getElementById('chat-input-text')).fontSize,member:getComputedStyle(member).fontSize,editor:getComputedStyle(editor).fontSize,
        family:getComputedStyle(preview).fontFamily,codeFamily:getComputedStyle(code).fontFamily,theme:document.documentElement.dataset.theme,saved:JSON.parse(localStorage.getItem('botsteam_typography'))};
    })()`);
    assert.equal(reading.chat, '18px'); assert.equal(reading.actual, '18px'); assert.equal(reading.code, '16px');
    assert.equal(reading.composer, '19px'); assert.equal(reading.member, '17px'); assert.equal(reading.editor, '16px');
    assert.match(reading.family, /Georgia/); assert.doesNotMatch(reading.codeFamily, /Georgia/); assert.equal(reading.theme, 'light');
    assert.equal(win.webContents.getZoomFactor(), 1);
    await win.loadURL(`http://127.0.0.1:${server.address().port}`);
    const firstPaint = await js(`({offset:getComputedStyle(document.documentElement).getPropertyValue('--chat-font-offset').trim(),family:getComputedStyle(document.body).fontFamily,theme:document.documentElement.dataset.theme})`);
    assert.equal(firstPaint.offset, '5px'); assert.match(firstPaint.family, /Georgia/); assert.equal(firstPaint.theme, 'light');
    await boot();
    assert.equal(await js(`document.getElementById('appearance-chat-size').value`), '18');
    await js(`document.getElementById('appearance-chat-size').focus()`);
    await win.webContents.debugger.sendCommand('Emulation.setFocusEmulationEnabled', {enabled: true});
    await win.webContents.debugger.sendCommand('Input.dispatchKeyEvent', {type:'rawKeyDown',key:'ArrowRight',code:'ArrowRight',windowsVirtualKeyCode:39});
    await win.webContents.debugger.sendCommand('Input.dispatchKeyEvent', {type:'keyUp',key:'ArrowRight',code:'ArrowRight',windowsVirtualKeyCode:39}); await settle();
    assert.equal(await js(`BotsTeamTypography.preference().chatSize`), 19, 'native keyboard range updates');
    await js(`document.querySelector('#appearance-language-choices [data-value="en"]').click()`);
    assert.equal(await js(`document.getElementById('appearance-preview-title').textContent`), 'Live preview');
    const layouts = [];
    for (const [width, height, theme] of [[1200, 1000, 'dark'], [700, 700, 'light'], [390, 720, 'dark']]) {
      win.setContentSize(width, height); await settle();
      await js(`document.querySelector('#appearance-theme-choices [data-value="${theme}"]').click();document.querySelector('#appearance-font-family-choices [data-value="system"]').click();document.getElementById('appearance-chat-size').value='22';document.getElementById('appearance-chat-size').dispatchEvent(new Event('input'));document.getElementById('appearance-code-size').value='20';document.getElementById('appearance-code-size').dispatchEvent(new Event('input'));document.querySelector('.settings-content').scrollTop=0;`);
      await settle();
      const fit = await js(`(() => {const pane=document.getElementById('pane-appearance'),content=pane.parentElement;return {width:innerWidth,page:document.documentElement.scrollWidth,height:innerHeight,pageHeight:document.documentElement.scrollHeight,pane:pane.clientWidth,scroll:pane.scrollWidth,content:content.clientWidth,contentScroll:content.scrollWidth};})()`);
      assert.ok(fit.page <= width+1 && fit.pageHeight <= height+1, JSON.stringify(fit));
      assert.ok(fit.scroll <= fit.pane+1 && fit.contentScroll <= fit.content+1, JSON.stringify(fit));
      fs.writeFileSync(path.join(output, `appearance-${width}.png`), (await win.webContents.capturePage()).toPNG());
      await js(`document.getElementById('btn-appearance-reset').scrollIntoView({block:'nearest'})`); await settle();
      const resetFit = await js(`(() => {const r=document.getElementById('btn-appearance-reset').getBoundingClientRect(),p=document.querySelector('.settings-content').getBoundingClientRect(),c=document.querySelector('.settings-content');return {visible:r.top>=p.top-1&&r.bottom<=p.bottom+1,button:r.toJSON(),content:p.toJSON(),scrollTop:c.scrollTop,scrollHeight:c.scrollHeight};})()`);
      assert.equal(resetFit.visible, true, 'reset remains reachable: '+JSON.stringify({width,height,...resetFit}));
      layouts.push(fit);
    }
    await js(`document.querySelector('#appearance-theme-choices [data-value="system"]').click()`);
    await win.webContents.debugger.sendCommand('Emulation.setEmulatedMedia', {features: [{name: 'prefers-color-scheme', value: 'light'}]}); await settle();
    assert.equal(await js('document.documentElement.dataset.theme'), 'light');
    await win.webContents.debugger.sendCommand('Emulation.setEmulatedMedia', {features: [{name: 'prefers-color-scheme', value: 'dark'}]}); await settle();
    assert.equal(await js('document.documentElement.dataset.theme'), 'dark');
    await js(`document.getElementById('btn-appearance-reset').click()`);
    const reset = await js(`({prefs:BotsTeamTypography.preference(),theme:BotsTeamTheme.preference(),language:localStorage.getItem('botsteam_lang'),selected:document.querySelector('#appearance-font-family-choices [aria-checked="true"]').dataset.value})`);
    assert.equal(reset.prefs.chatSize, 13); assert.equal(reset.prefs.codeSize, 12); assert.equal(reset.selected, 'system'); assert.equal(reset.theme, 'dark'); assert.equal(reset.language, 'en');
    assert.equal(win.webContents.getZoomFactor(), 1); assert.deepEqual(failures, []); assert.deepEqual(requests, []);
    fs.writeFileSync(path.join(output, 'result.json'), JSON.stringify({reading, firstPaint, layouts, reset}, null, 2));
    console.log('PASS: real theme/font choices, native keyboard slider, independent chat/code sizes, pre-mount reload restoration, system theme tracking, reset/language preservation and max-size viewport fit at 1200/700/390px; API requests 0. Evidence: '+output);
  } catch (error) {console.error(error); process.exitCode = 1;}
  finally {if (win) win.destroy(); if (server) server.close(); fs.rmSync(home, {recursive:true, force:true}); app.exit(process.exitCode || 0);}
});
