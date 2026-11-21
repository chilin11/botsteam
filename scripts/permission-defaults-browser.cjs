'use strict';
// Actual settings UI against a memory-only API fixture; no production grants or model calls.
const fs=require('node:fs'),path=require('node:path'),os=require('node:os'),assert=require('node:assert/strict');
if(!process.versions.electron){const{spawnSync}=require('node:child_process'),env={...process.env};delete env.ELECTRON_RUN_AS_NODE;const r=spawnSync(require('electron'),[__filename],{env,stdio:'inherit',timeout:55000});if(r.error)console.error(r.error);process.exit(r.status===0?0:1);}
const{app,BrowserWindow}=require('electron'),http=require('node:http');
const root=path.resolve(__dirname,'../web'),output=fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR||os.tmpdir(),'permission-default-browser-')),home=path.join(output,'user-data');app.setPath('userData',home);
app.whenReady().then(async()=>{
 let win,server;
 try{
  const source=fs.readFileSync(path.join(root,'index.html'),'utf8');assert.equal(source.split('<script src="app.js"></script>').length,2);
  const html=source.replace('<script src="app.js"></script>','');let mode='ask';const overrides=new Map(),writes=[],unexpected=[],failures=[];
  const presets={ask:[],files:['file_write'],trusted:['file_write','shell','plugin_execute','mcp_execute','network','browser_read','browser_observe','browser_control']};
  server=http.createServer((req,res)=>{
   const url=new URL(req.url,'http://fixture');
   if(url.pathname==='/api/permission-default'||url.pathname==='/api/permission-policy'){
    const answer=body=>{res.setHeader('Content-Type','application/json');if(req.method==='POST')writes.push({path:url.pathname,body});
     if(url.pathname==='/api/permission-default'){if(req.method==='POST')mode=body.mode;res.end(JSON.stringify({mode,capabilities:presets[mode]}));return;}
     const id=body?.project_id||url.searchParams.get('project_id');if(req.method==='POST'){if(body.inherit_default)overrides.delete(id);else overrides.set(id,body.capabilities);}
     res.end(JSON.stringify({project_id:id,capabilities:overrides.has(id)?overrides.get(id):presets[mode],inherits_default:!overrides.has(id)}));
    };
    if(req.method==='POST'){let raw='';req.on('data',v=>raw+=v);req.on('end',()=>answer(JSON.parse(raw)));}else answer();return;
   }
   if(url.pathname==='/'){res.setHeader('Content-Type','text/html');res.end(html);return;}
   if(url.pathname==='/favicon.ico'){res.writeHead(204).end();return;}
   if(/^\/[a-zA-Z0-9_./-]+\.(js|css)$/.test(url.pathname)&&!url.pathname.includes('..')){res.setHeader('Content-Type',url.pathname.endsWith('.js')?'text/javascript':'text/css');res.end(fs.readFileSync(path.join(root,url.pathname.slice(1))));return;}
   unexpected.push(req.url);res.writeHead(404).end();
  });
  await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));
  win=new BrowserWindow({width:1200,height:900,show:false,webPreferences:{contextIsolation:true,nodeIntegration:false,backgroundThrottling:false}});
  win.webContents.on('console-message',event=>{if(event.level==='error')failures.push(event.message);});
  const js=async code=>{const value=await win.webContents.executeJavaScript(`(async()=>{try{return await (0,eval)(${JSON.stringify(code)})}catch(error){return {__failure:error.stack}}})()`);if(value?.__failure)throw Error(value.__failure);return value;};
  const wait=async condition=>{for(let i=0;i<80;i++){if(await js(condition))return;await new Promise(r=>setTimeout(r,25));}throw Error('Timed out: '+condition);};
  const boot=async()=>{
   await js(`window.project=null;window.language='zh';window.permissionConfirm=true;window.confirm=()=>permissionConfirm;
    window.api=(url,options={})=>fetch(url,{...options,headers:{'Content-Type':'application/json'},body:options.body===undefined?undefined:JSON.stringify(options.body)});
    window.policy=new BotsTeamPermissions({api,project:()=>project,language:()=>language});policy.init();
    window.settings=new BotsTeamSettings({api,language:()=>language,onPermissions:()=>policy.load(),onPermissionDefaults:()=>policy.refreshSaved()});
    BotsTeamChoices.init();settings.init();settings.selectTab('permissions');document.getElementById('bot-config-modal').classList.add('active');
    window.localize=()=>{document.querySelectorAll('[data-i18n]').forEach(el=>{const text=BotsTeamI18n[language][el.dataset.i18n];if(text)el.textContent=text;});BotsTeamLocalize.apply(document,language);BotsTeamChoices.refreshAll();policy.localize();};localize();BotsTeamTheme.ready();`);
   await wait('settings.permissionDefaults.loaded&&!settings.permissionDefaults.busy');
  };
  const base=`http://127.0.0.1:${server.address().port}`;await win.loadURL(base);await boot();
  assert.equal(await js(`document.getElementById('permission-preset').disabled`),true,'workspace controls disabled without a project');
  await js(`document.querySelector('#permission-default-mode-choices [data-value="trusted"]').click();permissionConfirm=false;document.getElementById('btn-save-permission-default').click();`);
  assert.equal(writes.length,0,'declined escalation did not write');
  await js(`permissionConfirm=true;document.getElementById('btn-save-permission-default').click();`);await wait(`!settings.permissionDefaults.busy&&settings.permissionDefaults.mode==='trusted'`);
  assert.equal(writes.length,1);assert.equal(mode,'trusted');assert.equal(overrides.size,0);
  await js(`project={id:'A',root_path:'/fixture/A'};policy.load();`);await wait(`policy.loaded&&!policy.busy`);
  assert.equal(await js('policy.inherited&&policy.saved.length===8'),true,'new conversation inherits default');
  await js(`document.getElementById('btn-revoke-permissions').click();`);await wait(`!policy.busy&&!policy.inherited`);assert.deepEqual(overrides.get('A'),[]);
  await js(`document.querySelector('#permission-default-mode-choices [data-value="files"]').click();document.getElementById('btn-save-permission-default').click();`);await wait(`!settings.permissionDefaults.busy&&settings.permissionDefaults.mode==='files'`);
  assert.deepEqual(overrides.get('A'),[],'changing defaults preserves explicit revocation');
  await js(`document.getElementById('btn-inherit-permissions').click();`);await wait(`!policy.busy&&policy.inherited&&policy.saved.length===1`);assert.equal(overrides.has('A'),false);
  await win.loadURL(base);await boot();assert.equal(await js(`document.getElementById('permission-default-mode').value`),'files','fresh UI reads server default, not browser state');
  await js(`project={id:'B',root_path:'/fixture/B'};policy.load();`);await wait('policy.loaded&&!policy.busy');assert.equal(await js(`policy.inherited&&policy.mode()==='files'`),true);
  const layouts=[];
  for(const [width,lang,theme]of [[1200,'zh','dark'],[390,'en','light']]){
   win.setContentSize(width,800);await js(`language='${lang}';localize();BotsTeamTheme.apply('${theme}');document.querySelector('.settings-content').scrollTop=0;`);await new Promise(r=>setTimeout(r,150));
   const fit=await js(`(()=>{const pane=document.getElementById('pane-permissions'),content=pane.parentElement;return {width:innerWidth,page:document.documentElement.scrollWidth,height:innerHeight,pageHeight:document.documentElement.scrollHeight,pane:pane.clientWidth,scroll:pane.scrollWidth,content:content.clientWidth,contentScroll:content.scrollWidth};})()`);
   assert.ok(fit.page<=width+1&&fit.scroll<=fit.pane+1&&fit.contentScroll<=fit.content+1&&fit.pageHeight<=fit.height+1,JSON.stringify(fit));
   fs.writeFileSync(path.join(output,`permissions-${width}.png`),(await win.webContents.capturePage()).toPNG());layouts.push(fit);
  }
  assert.equal(writes.length,4);assert.deepEqual(unexpected,[]);assert.deepEqual(failures,[]);
  fs.writeFileSync(path.join(output,'result.json'),JSON.stringify({writes,layouts,mode,overrides:[...overrides]},null,2));
  console.log('PASS: no-project default setting, declined consent, new-workspace inheritance, explicit revoke/default change/reset, fresh UI restoration, Chinese/English 1200/390px layout; memory-only API, no production grants. Evidence: '+output);
 }catch(error){console.error(error);process.exitCode=1;}
 finally{if(win)win.destroy();if(server)server.close();fs.rmSync(home,{recursive:true,force:true});app.exit(process.exitCode||0);}
});
