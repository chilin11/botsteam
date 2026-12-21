const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm'),assert=require('node:assert/strict'),{test}=require('node:test');
const tick=()=>new Promise(resolve=>setImmediate(resolve));
const A='a'.repeat(32),B='b'.repeat(32);
function fixture(){
  let identity={project_id:'p',conversation_id:'A'},overlay=null,visible=true,api=async url=>({ok:true,json:async()=>({available:true,scope:url.includes('conversation_id=A')?A:B})});
  const sent=[],states=[],listeners={},frames=[];const slot={hidden:false,getBoundingClientRect:()=>({x:500,y:100,width:600,height:650})};
  const c={window:{webkit:{messageHandlers:{browserPanel:{postMessage:async value=>{sent.push(value);return {scope:value.scope,url:value.url||'about:blank',can_go_back:false,can_go_forward:false};}}}},addEventListener:(key,fn)=>{listeners[key]=fn;}},document:{body:{},querySelectorAll:selectors=>overlay&&(!overlay.selector||selectors.split(', ').includes(overlay.selector))?[overlay]:[]},URLSearchParams,requestAnimationFrame:fn=>{frames.push(fn);return frames.length;}};
  c.MutationObserver=c.window.MutationObserver=class {constructor(notify){this.notify=notify;}observe(_,options){this.filters=options.attributeFilter;}};
  vm.createContext(c);vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/browser.js'),'utf8'),c);
  const browser=new c.window.BotsTeamNativeBrowser({api:url=>api(url),context:()=>identity,slot:()=>slot,visible:()=>visible,onState:s=>states.push(s),text:(_,en)=>en});browser.init();
  return {browser,sent,states,slot,listeners,frames,setIdentity:value=>{identity=value;},setOverlay:value=>{overlay=value;},setVisible:value=>{visible=value;},setAPI:value=>{api=value;}};
}
test('native Browser UI uses resolved scope; background state never retargets the visible page',async()=>{
  const f=fixture();await f.browser.sync();await f.browser.action('navigate',{url:'http://localhost:3333/A'});assert.equal(f.sent.at(-1).scope,A);assert.equal(f.browser.state.url,'http://localhost:3333/A');
  f.listeners['botsteam-browser-state']({detail:{scope:B,url:'http://localhost:3333/B'}});assert.equal(f.browser.state.scope,A);assert.equal(f.browser.state.url,'http://localhost:3333/A');
  f.browser.present();assert.equal(f.sent.at(-1).op,'present');assert.equal(f.sent.at(-1).visible,true);assert.equal(f.sent.at(-1).rect.x,500);
  const calls=f.sent.length;f.browser.present();assert.equal(f.sent.length,calls,'duplicate rectangle is coalesced');
  f.setOverlay({getClientRects:()=>[{}]});f.browser.present();assert.equal(f.sent.at(-1).visible,false);f.setOverlay({getClientRects:()=>[]});f.browser.present();assert.equal(f.sent.at(-1).visible,true,'menu inside hidden settings must not hide Browser');
  f.setVisible(false);f.browser.present();assert.equal(f.sent.at(-1).visible,false);
});
test('returning to a question hides the native guest; deferring restores its presentation without reloading or navigating',async()=>{
  const f=fixture();await f.browser.sync();f.frames.shift()();const start=f.sent.length;
  assert.ok(f.browser.mutations.filters.includes('open'));
  for(const overlay of [{selector:'#question-dialog[open]',getClientRects:()=>[{}]},null]){
    f.setOverlay(overlay);f.browser.mutations.notify();f.frames.shift()();
  }
  assert.deepEqual(f.sent.slice(start).map(call=>[call.op,call.visible,call.scope]),[['present',false,A],['present',true,A]]);
});
test('switching context detaches A, retains its guest, and ignores a late A navigation',async()=>{
  const f=fixture();await f.browser.sync();let finish;f.setAPI(()=>new Promise(resolve=>{finish=resolve;}));
  f.setIdentity({project_id:'p',conversation_id:'slow'});const stale=f.browser.action('navigate',{url:'http://localhost:3333/should-not-run'});assert.equal(f.sent.at(-1).scope,A);assert.equal(f.sent.at(-1).visible,false);
  f.setIdentity({project_id:'p',conversation_id:'B'});f.setAPI(async()=>({ok:true,json:async()=>({available:true,scope:B})}));await f.browser.sync();
  finish({ok:true,json:async()=>({available:true,scope:A})});await stale;assert.equal(f.browser.scope,B);assert.equal(f.sent.some(call=>call.url?.includes('should-not-run')),false);assert.equal(f.sent.some(call=>call.op==='destroy'),false);
});
test('disconnected native host never falls back to privileged app iframe and can retry',async()=>{
  const f=fixture();f.setAPI(async()=>({ok:true,json:async()=>({available:false,scope:A})}));await assert.rejects(f.browser.action('navigate',{url:'http://localhost:3333'}),/not connected/);assert.equal(f.sent.length,0);
  f.setAPI(async()=>({ok:true,json:async()=>({available:true,scope:A})}));await f.browser.action('reload');assert.equal(f.sent.at(-1).scope,A);assert.equal(f.sent.at(-1).op,'reload');
});
test('quick-jump palette, chat search and any modal dialog hide the native guest; closing restores it',async()=>{
  const f=fixture();await f.browser.sync();f.frames.shift()();const start=f.sent.length;
  for(const selector of ['.jump-palette[open]','.history-search-dialog[open]','dialog[open]:modal']){
    assert.ok(f.browser.constructor.OVERLAYS.split(', ').includes(selector),selector);
    f.setOverlay({selector,getClientRects:()=>[{}]});f.browser.mutations.notify();f.frames.shift()();
    f.setOverlay(null);f.browser.mutations.notify();f.frames.shift()();
  }
  assert.deepEqual(f.sent.slice(start).map(call=>[call.op,call.visible]),[['present',false],['present',true],['present',false],['present',true],['present',false],['present',true]]);
  assert.equal(f.sent.some(call=>call.op==='pick_cancel'||call.op==='pick_start'),false,'no picking unless the user starts it');
});
