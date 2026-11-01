const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
class Element {
  constructor() { this.children=[]; this.listeners={}; this.attrs={}; this.type=''; this.value=''; this.checked=false; this.disabled=false; this.classList={toggle(){}}; }
  append(...children){this.children.push(...children);}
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
  return {controller,root,requests,copied,timers,setHandler:fn=>handler=fn,setConfirm:value=>confirm=value};
}
test('local Token is masked, revealable and copyable without browser storage',async()=>{
  const f=fixture();await f.controller.load();assert.equal(f.controller.token.type,'password');assert.equal(f.controller.token.value.length,67);
  f.controller.show.listeners.click();assert.equal(f.controller.token.type,'text');assert.equal(f.timers.size,1);
  await f.controller.copyToken();assert.deepEqual(f.copied,['bt_'+'a'.repeat(64)]);
  f.controller.hide();assert.equal(f.controller.token.type,'password');assert.equal(f.timers.size,0);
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
test('Android reconnect preserves origin-isolated drafts; only explicit clear erases them',()=>{
  const source=fs.readFileSync(path.join(__dirname,'../android/app/src/main/java/com/chi/botsteam/android/MainActivity.java'),'utf8');
  const connect=source.slice(source.indexOf('private void connect()'),source.indexOf('private void clearConnection()'));
  const clear=source.slice(source.indexOf('private void clearConnection()'),source.indexOf('private void setBusy('));
  assert.doesNotMatch(connect,/deleteAllData/);assert.match(clear,/WebStorage\.getInstance\(\)\.deleteAllData\(\)/);
});
