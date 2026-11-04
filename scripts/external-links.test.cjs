const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const {externalURL,webLinkMenu,openWebExternal}=require('../desktop/external-links.cjs');

test('default browser accepts only bounded HTTP(S) without embedded credentials',async()=>{
  const opened=[],shell={openExternal:async url=>opened.push(url)};
  assert.equal(externalURL('https://example.com/report#result'),'https://example.com/report#result');
  for(const url of [undefined,'','file:///tmp/test','javascript:alert(1)','data:text/html,bad','vscode://file/test','ssh://host','https://user:fixture@example.com','https://example.com/\nnext','https://example.com/'+ 'x'.repeat(8200)]){
    assert.throws(()=>externalURL(url));await assert.rejects(openWebExternal(shell,url));
  }
  assert.deepEqual(opened,[]);
  assert.deepEqual(await openWebExternal(shell,'https://example.com/report'),{ok:true});
  assert.deepEqual(opened,['https://example.com/report']);
  await assert.rejects(openWebExternal({openExternal:async()=>{throw new Error('private host error');}},'https://example.com'),/Could not open the default browser/);
});

test('native link menu returns a one-shot explicit choice and never opens anything itself',async()=>{
  let template,popup;
  const Menu={buildFromTemplate:value=>{template=value;return{popup:value=>{popup=value;}};}};
  const chosen=webLinkMenu({Menu,window:{id:'fixture'},url:'https://example.com',language:'en'});
  assert.equal(template[0].label,'Open in default browser');template[0].click();popup.callback();
  assert.deepEqual(await chosen,{action:'open'});
  const cancelled=webLinkMenu({Menu,window:{},url:'https://example.com',language:'zh'});
  assert.equal(template[0].label,'用默认浏览器打开');popup.callback();template[0].click();
  assert.deepEqual(await cancelled,{action:'cancel'});
});

test('external link IPC stays behind the existing trusted main-frame guard and is packaged',()=>{
  const root=path.resolve(__dirname,'..'),main=fs.readFileSync(path.join(root,'desktop/main.cjs'),'utf8'),preload=fs.readFileSync(path.join(root,'desktop/preload.cjs'),'utf8'),pack=fs.readFileSync(path.join(root,'desktop/package.cjs'),'utf8');
  assert.match(main,/if \(!trustedAppSender\(event, win, baseURL\)\) throw/);
  for(const channel of ['web-link-menu','open-web-external'])assert.ok(main.includes(`ipc('botsteam:${channel}'`));
  assert.match(preload,/if \(process\.isMainFrame\)/);assert.match(pack,/'external-links\.cjs'/);
});
