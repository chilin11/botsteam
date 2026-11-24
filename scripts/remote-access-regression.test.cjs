const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
class Element {
  constructor() { this.children=[]; this.listeners={}; this.attrs={}; this.type=''; this.value=''; this.checked=false; this.disabled=false; this.classList={toggle(){}}; }
  append(...children){this.children.push(...children);}
  appendChild(child){this.children.push(child);return child;}
  replaceChildren(...children){this.children=children;}
  setAttribute(key,value){this.attrs[key]=value;}
  addEventListener(key,fn){this.listeners[key]=fn;}
  focus(){} select(){}
  get textContent(){return (this.text||'')+this.children.map(child=>child.textContent).join('');}
  set textContent(value){this.text=value;this.children=[];}
}
function fixture(remote=false) {
  const root=new Element(), requests=[], copied=[], timers=new Map(); let handler=async()=>({enabled:false,token:'bt_'+'a'.repeat(64),revision:1}), confirm=true;
  const context={window:{},document:{documentElement:{dataset:{remote:String(remote)}},createElement:()=>new Element(),getElementById:()=>root},navigator:{clipboard:{writeText:async text=>copied.push(text)}},confirm:()=>confirm,setTimeout:fn=>{const id=timers.size+1;timers.set(id,fn);return id;},clearTimeout:id=>timers.delete(id)};
  vm.createContext(context);vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/remote-access.js'),'utf8'),context);
  const controller=new context.window.BotsTeamRemoteAccess({language:()=> 'en',api:async(url,options)=>{requests.push({url,options});const data=await handler(url,options);return {ok:!data.error,json:async()=>data};}});
  return {controller,context,root,requests,copied,timers,setHandler:fn=>handler=fn,setConfirm:value=>confirm=value};
}
test('local Token is masked, revealable and copyable without browser storage',async()=>{
  const f=fixture();await f.controller.load();assert.equal(f.controller.token.type,'password');assert.equal(f.controller.token.value.length,67);
  f.controller.show.listeners.click();assert.equal(f.controller.token.type,'text');assert.equal(f.timers.size,1);
  await f.controller.copyToken();assert.deepEqual(f.copied,['bt_'+'a'.repeat(64)]);
  f.controller.hide();assert.equal(f.controller.token.type,'password');assert.equal(f.timers.size,0);
});
test('desktop native copy bypasses denied browser clipboard without revealing the Token',async()=>{
  const f=fixture(), native=[];
  f.context.navigator.clipboard.writeText=async()=>{throw new Error('Permission denied');};
  f.context.window.webkit={messageHandlers:{copyRemoteAccessToken:{postMessage:async value=>{native.push(value.token);return {ok:true};}}}};
  await f.controller.load();await f.controller.copyToken();
  assert.deepEqual(native,['bt_'+'a'.repeat(64)]);assert.equal(f.copied.length,0);
  assert.equal(f.controller.token.type,'password');assert.match(f.controller.status.textContent,/Token copied/);assert.equal(f.timers.size,0);
});
test('failed native copy still selects the Token and masks it after the timeout',async()=>{
  const f=fixture();
  f.context.window.webkit={messageHandlers:{copyRemoteAccessToken:{postMessage:async()=>({ok:false})}}};
  await f.controller.load();await f.controller.copyToken();
  assert.equal(f.controller.token.type,'text');assert.match(f.controller.status.textContent,/copy it manually/);assert.equal(f.copied.length,0);
  [...f.timers.values()][0]();assert.equal(f.controller.token.type,'password');
});
test('desktop listen address stays separate from its private loopback origin',()=>{
  const {desktopAddresses}=require('../desktop/remote-access.cjs');
  assert.deepEqual(desktopAddresses(),{address:'0.0.0.0:8099',baseURL:'http://127.0.0.1:8099'});
  for(const address of ['0.0.0.0:18099','127.0.0.1:18099']) assert.equal(desktopAddresses(address).baseURL,'http://127.0.0.1:18099');
  for(const address of ['0.0.0.0:0','0.0.0.0:65536','192.168.1.2:8099','example.com:8099']) assert.throws(()=>desktopAddresses(address),/BOTSTEAM_ADDR/);
});
test('native Token copy only writes a valid Token and exposes no clipboard reads',()=>{
  const {copyRemoteAccessToken}=require('../desktop/remote-access.cjs'), copied=[];
  const clipboard={writeText:text=>copied.push(text)};
  for(const value of [null,{}, {token:1},{token:'arbitrary text'},{token:'bt_'+'a'.repeat(65)}]) assert.throws(()=>copyRemoteAccessToken(value,clipboard),/Invalid/);
  assert.equal(copied.length,0);assert.deepEqual(copyRemoteAccessToken({token:'bt_'+'c'.repeat(64)},clipboard),{ok:true});
  assert.deepEqual(copied,['bt_'+'c'.repeat(64)]);
  const main=fs.readFileSync(path.join(__dirname,'../desktop/main.cjs'),'utf8');
  assert.match(main,/ipc\('botsteam:copy-remote-token', value => copyRemoteAccessToken\(value, clipboard\)\)/);
  assert.match(main,/trustedAppSender\(event, win, baseURL\)/);
});
test('remote shared settings cannot fetch or show the local Token',async()=>{
  const f=fixture(true);await f.controller.load();assert.equal(f.requests.length,0);assert.equal(f.controller.config,null);assert.match(f.root.textContent,/only in the computer/);
});
test('enable and reset require confirmation and fence against the loaded revision',async()=>{
  const f=fixture();await f.controller.load();f.controller.toggle.checked=true;f.setConfirm(false);await f.controller.mutate(false);assert.equal(f.requests.length,1);assert.equal(f.controller.toggle.checked,false);
  f.setConfirm(true);f.controller.toggle.checked=true;
  f.setHandler(async(_,options)=>({enabled:true,token:'bt_'+'a'.repeat(64),revision:options?2:1}));
  await f.controller.mutate(false);const update=f.requests.find(r=>r.options?.method==='PUT');assert.equal(update.options.body.enabled,true);assert.equal(update.options.body.revision,1);assert.equal(f.controller.config.enabled,true);
  f.setHandler(async()=>({enabled:true,token:'bt_'+'b'.repeat(64),revision:3}));await f.controller.mutate(true);
  const reset=f.requests.find(r=>r.options?.method==='POST');assert.equal(reset.options.body.revision,2);assert.equal(f.controller.token.type,'password');assert.equal(f.controller.token.value,'bt_'+'b'.repeat(64));
});
test('ambiguous failed mutation is read back once, never replayed',async()=>{
  const f=fixture();await f.controller.load();f.controller.toggle.checked=true;
  f.setHandler(async(_,options)=>{if(options)throw new Error('response lost');return {enabled:true,token:'bt_'+'a'.repeat(64),revision:2};});
  await f.controller.mutate(false);assert.equal(f.requests.filter(r=>r.options).length,1);assert.equal(f.requests.length,3);assert.equal(f.controller.toggle.checked,true);assert.match(f.controller.status.textContent,/response lost/);assert.equal(f.controller.busy,false);
});
test('login script never stores Token or sends it in a URL',()=>{
  const source=fs.readFileSync(path.join(__dirname,'../web/remote-login.js'),'utf8');
  assert.doesNotMatch(source,/localStorage|sessionStorage|URLSearchParams/);assert.match(source,/location\.protocol !== "https:"/);assert.match(source,/redirect: "error"/);assert.match(source,/JSON\.stringify\(\{token:/);
});
test('remote sign-in follows the device language for controls, policy and failed sign-in',async()=>{
  const source=fs.readFileSync(path.join(__dirname,'../web/remote-login.js'),'utf8');
  for(const [language,hidden,failure,lanHint] of [['en-US','Hide','invalid','scan the QR code'],['zh-CN','隐藏','无效','扫码配对']]) {
    const start=protocol=>{
      const nodes=new Map(), lookup=id=>{if(!nodes.has(id))nodes.set(id,new Element());return nodes.get(id);};
      const document={documentElement:{},querySelectorAll:()=>[],getElementById:lookup};
      lookup('remote-login-token').type='password';
      vm.runInNewContext(source,{document,navigator:{language},location:{protocol,hostname:'192.168.1.2',origin:protocol+'//192.168.1.2'},fetch:async()=>({ok:false,status:401}),AbortController,setTimeout,clearTimeout});
      return lookup;
    };
    const login=start('https:');login('remote-login-show').listeners.click();assert.equal(login('remote-login-show').textContent,hidden);
    await login('remote-login-form').listeners.submit({preventDefault(){}});assert.ok(login('remote-login-feedback').textContent.includes(failure));
    const lan=start('http:');assert.equal(lan('remote-login-submit').disabled,true);assert.ok(lan('remote-login-feedback').textContent.includes(lanHint));
  }
});
test('native Android reconnect preserves scoped drafts; explicit clear invalidates pending login',()=>{
  const base=path.join(__dirname,'../android/app/src/main/java/com/chi/botsteam/android');
  const source=fs.readFileSync(path.join(base,'MainActivity.java'),'utf8'), drafts=fs.readFileSync(path.join(base,'DraftStore.java'),'utf8');
  const connect=source.slice(source.indexOf('private void connect()'),source.indexOf('private void connectionFailed('));
  const screen=source.slice(source.indexOf('private void connectionScreen('),source.indexOf('private void closePendingLogin('));
  const clear=source.slice(source.indexOf('private void clearConnection()'),source.indexOf('private EditText input('));
  assert.doesNotMatch(source,/android\.webkit\.WebView|WebStorage/);
  assert.doesNotMatch(connect+screen,/drafts\.clear\(/);
  assert.match(clear,/invalidateSession\(\)/); assert.match(source,/private void invalidateSession\(\) \{ synchronized \(credentialGate\) \{ sessionEpoch\+\+; \} \}/); assert.match(clear,/closePendingLogin\(\)/);
  assert.match(clear,/connectButton\.setEnabled\(false\)/); assert.match(clear,/drafts\.clear\(\)/);
  assert.match(clear,/callOn\(credentialWorker/); assert.match(clear,/credentials\.clear\(\)/);
  assert.ok(connect.indexOf('epoch != sessionEpoch') < connect.indexOf('credentials.saveIfCurrent('));
  assert.match(connect,/credentials\.saveIfCurrent\(origin, token, credentialGate, \(\) -> !destroyed && epoch == sessionEpoch\)/);
  assert.match(source,/DraftStore\.key\(api\.origin\(\), s\(project, "id"\), direct \? "bot:" \+ botId/);
  assert.ok(drafts.includes('origin + "\\n" + project + "\\n" + conversation'));
  assert.match(drafts,/MessageDigest\.getInstance\("SHA-256"\)/);
});

test('phone connection details copy a saved address and Token together, never before enable/save',async()=>{
  const f=fixture();await f.controller.load();assert.equal(f.controller.copyConnectionButton.disabled,true);
  f.setHandler(async(_,options)=>({enabled:true,token:'bt_'+'a'.repeat(64),revision:options?2:1,public_url:'https://bots.example.com'}));
  await f.controller.load();assert.equal(f.controller.copyConnectionButton.disabled,false);
  await f.controller.copyConnection();assert.deepEqual(f.copied,['BOTSTEAM-CONNECT-1\nhttps://bots.example.com\nbt_'+'a'.repeat(64)]);
  f.controller.address.value='https://other.example.com';f.controller.address.listeners.input();
  assert.equal(f.controller.copyConnectionButton.disabled,true);assert.equal(f.controller.saveAddress.disabled,false);
  await f.controller.savePublicURL();const write=f.requests.find(r=>r.options?.body?.public_url);
  assert.deepEqual(JSON.parse(JSON.stringify(write.options.body)),{revision:1,public_url:'https://other.example.com'});
  assert.equal(write.options.body.token,undefined);assert.equal(write.options.body.enabled,undefined);
});

test('native phone-details copy validates URL and Token and exposes no arbitrary clipboard write/read',()=>{
  const {copyRemoteConnection}=require('../desktop/remote-access.cjs'),copied=[],token='bt_'+'b'.repeat(64),clipboard={writeText:text=>copied.push(text)};
  for(const url of ['http://bots.example.com','https://user:secret@bots.example.com','https://bots.example.com/api','https://bots.example.com?token=secret','https://bots.example.com#secret','https://bots.example.com\\@evil.example'])assert.throws(()=>copyRemoteConnection({url,token},clipboard));
  assert.throws(()=>copyRemoteConnection({url:'https://bots.example.com',token:'arbitrary'},clipboard));assert.equal(copied.length,0);
  assert.deepEqual(copyRemoteConnection({url:'https://BOTS.example.com:443/',token},clipboard),{ok:true});
  assert.deepEqual(copied,['BOTSTEAM-CONNECT-1\nhttps://bots.example.com\n'+token]);
  const main=fs.readFileSync(path.join(__dirname,'../desktop/main.cjs'),'utf8');
  assert.match(main,/ipc\('botsteam:copy-remote-connection', value => copyRemoteConnection\(value, clipboard\)\)/);
});

test('phone-details clipboard failure reveals only an explicit temporary copy area and hide clears it',async()=>{
  const f=fixture();f.setHandler(async()=>({enabled:true,token:'bt_'+'a'.repeat(64),revision:1,public_url:'https://bots.example.com'}));await f.controller.load();
  f.context.navigator.clipboard.writeText=async()=>{throw new Error('denied');};await f.controller.copyConnection();
  assert.equal(f.controller.bundle.hidden,false);assert.match(f.controller.bundle.value,/^BOTSTEAM-CONNECT-1\nhttps:/);
  f.controller.hide();assert.equal(f.controller.bundle.hidden,true);assert.equal(f.controller.bundle.value,'');
});
