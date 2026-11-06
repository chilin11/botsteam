const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const os=require('node:os');
const path=require('node:path');
const {fileTarget,fileMenuTemplate,fileLinkMenu,fileAction}=require('../desktop/file-actions.cjs');

test('file targets carry only a project id, a project-relative path and reveal|open',()=>{
  assert.deepEqual(fileTarget({project_id:'proj_a',path:'docs/a b.md',action:'open',extra:'/etc/passwd'}),{project_id:'proj_a',path:'docs/a b.md',action:'open'});
  for(const value of [{project_id:'proj_a',path:'/etc/passwd',action:'open'},{project_id:'proj_a',path:'../x',action:'open'},{project_id:'proj_a',path:'a//b',action:'open'},{project_id:'proj_a',path:'a\\b',action:'open'},{project_id:'proj_a',path:'a\nb',action:'open'},{project_id:'proj_a',path:'x'.repeat(4097),action:'open'},{project_id:'proj_a',path:'a.md',action:'delete'},{project_id:'../x',path:'a.md',action:'open'},{path:'a.md',action:'open'},undefined])
    assert.throws(()=>fileTarget(value));
});

test('menu labels are localized, say remote files are downloaded first, and return one explicit choice',async()=>{
  const labels=(language,remote,platform='darwin')=>fileMenuTemplate({language,remote,platform},()=>{}).filter(i=>i.label).map(i=>i.label);
  assert.deepEqual(labels('zh',false),['在侧边面板预览','在 Finder 中显示','用默认应用打开','复制完整路径','复制相对路径']);
  assert.deepEqual(labels('en',false),['Preview in side panel','Show in Finder','Open with default app','Copy full path','Copy relative path']);
  assert.deepEqual(labels('zh',true).slice(1,3),['下载到本机并在 Finder 中显示','下载到本机并用默认应用打开']);
  assert.match(labels('en',true)[1],/^Download to this computer and show in finder$/i);
  assert.equal(labels('en',false,'win32')[1],'Show in File Explorer');
  let template,popup;
  const Menu={buildFromTemplate:value=>{template=value;return{popup:value=>{popup=value;}};}};
  const chosen=fileLinkMenu({Menu,window:{},language:'en',remote:false});
  template.find(i=>i.label==='Copy relative path').click();popup.callback();template[0].click();
  assert.deepEqual(await chosen,{action:'copy-relative'});
  const cancelled=fileLinkMenu({Menu,window:{},language:'zh'});popup.callback();template[0].click();
  assert.deepEqual(await cancelled,{action:'cancel'});
});

test('file actions go through the host bridge and act only on the backend-confirmed regular file',async()=>{
  const dir=fs.mkdtempSync(path.join(os.tmpdir(),'file-actions-')),file=path.join(dir,'report.pdf');fs.writeFileSync(file,'x');
  const requests=[],revealed=[],opened=[];
  let reply={status:200,data:{path:file,remote:true,bytes:1}};
  const bridge={request:async(url,body,timeout)=>{requests.push({url,body,timeout});return{ok:reply.status<300,status:reply.status,json:async()=>reply.data};}};
  const shell={showItemInFolder:p=>revealed.push(p),openPath:async p=>{opened.push(p);return '';}};
  assert.deepEqual(await fileAction({bridge,shell,value:{project_id:'p',path:'out/report.pdf',action:'reveal',remote:true}}),{ok:true,remote:true,bytes:1,name:'report.pdf'});
  assert.deepEqual(requests[0],{url:'/api/browser-host/file-target',body:{project_id:'p',path:'out/report.pdf',action:'reveal'},timeout:30*60*1000});
  assert.deepEqual(revealed,[file]);
  await fileAction({bridge,shell,value:{project_id:'p',path:'out/report.pdf',action:'open'}});
  assert.deepEqual(opened,[file]);assert.equal(requests[1].timeout,15000);
  reply={status:403,data:{error:'executable or script files can only be shown in Finder'}};
  await assert.rejects(fileAction({bridge,shell,value:{project_id:'p',path:'run.sh',action:'open'}}),/only be shown in Finder/);
  for(const data of [{path:'relative.pdf'},{path:dir},{path:path.join(dir,'missing.pdf')},null]){
    reply={status:200,data};await assert.rejects(fileAction({bridge,shell,value:{project_id:'p',path:'a.pdf',action:'open'}}));
  }
  reply={status:200,data:{path:file}};
  await assert.rejects(fileAction({bridge,shell:{openPath:async()=>'no app'},value:{project_id:'p',path:'a.pdf',action:'open'}}),/No default app/);
  const count=requests.length;await assert.rejects(fileAction({bridge,shell,value:{project_id:'p',path:'/etc/passwd',action:'open'}}));
  assert.equal(requests.length,count,'invalid targets never reach the backend');
  assert.deepEqual(opened,[file]);assert.deepEqual(revealed,[file]);
  fs.rmSync(dir,{recursive:true,force:true});
});

test('file IPC stays behind the trusted main-frame guard and is packaged',()=>{
  const root=path.resolve(__dirname,'..'),read=name=>fs.readFileSync(path.join(root,name),'utf8');
  const main=read('desktop/main.cjs'),preload=read('desktop/preload.cjs'),pack=read('desktop/package.cjs');
  for(const channel of ['file-link-menu','file-action'])assert.ok(main.includes(`ipc('botsteam:${channel}'`)&&preload.includes(`'botsteam:${channel}'`),channel);
  assert.match(main,/if \(!trustedAppSender\(event, win, baseURL\)\) throw/);assert.match(pack,/'file-actions\.cjs'/);
});
