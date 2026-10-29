const fs=require('node:fs'),vm=require('node:vm'),path=require('node:path');
const assert=require('node:assert/strict');const {test}=require('node:test');
function fixture(initial={}){
  const storage=new Map(Object.entries(initial));let pending;
  const local={getItem:key=>storage.get(key)||null,setItem:(key,value)=>storage.set(key,value)};
  const context={window:{},setTimeout:callback=>{pending=callback;return 1;},clearTimeout:()=>{pending=null;}};
  vm.createContext(context);vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/chat-state.js'),'utf8'),context);
  return {...context.window.BotsTeamChatState,local,storage,tick:()=>pending?.()};
}
test('drafts survive reload, isolate scopes, delete empty/sent content and do not write each keystroke',()=>{
  const f=fixture(),d=new f.Drafts(f.local);d.set('A:bot:one','first');d.set('A:bot:one','edited');d.set('B:project:c','group');
  assert.equal(f.storage.size,0);f.tick();const restored=new f.Drafts(f.local);assert.equal(restored.get('A:bot:one'),'edited');assert.equal(restored.get('B:project:c'),'group');
  restored.set('A:bot:one','');restored.flush();assert.equal(new f.Drafts(f.local).has('A:bot:one'),false);assert.equal(new f.Drafts(f.local).get('B:project:c'),'group');
});
test('bad storage and quota failure never lose the full live text; persistence stays bounded',()=>{
  for(const raw of ['{','null','[]',JSON.stringify({version:1,drafts:[null,3,['safe','okay']]})]){
    const f=fixture({botsteam_chat_drafts:raw});assert.doesNotThrow(()=>new f.Drafts(f.local));
  }
  const f=fixture(),d=new f.Drafts(f.local);for(let i=0;i<80;i++)d.set('key'+i,'text'+i);d.set('huge','x'.repeat(200000));d.flush();
  const raw=f.storage.get('botsteam_chat_drafts');assert.ok(raw.length<=128*1024);assert.equal(JSON.parse(raw).drafts.length,50);assert.equal(d.get('huge').length,200000);
  f.local.setItem=()=>{throw new Error('QuotaExceeded');};d.set('key','keep me');assert.doesNotThrow(()=>d.flush());assert.equal(d.get('key'),'keep me');
});
test('last view stores only a valid Bot/project ID, never workspace paths or extra fields',()=>{
  const f=fixture();f.rememberView(f.local,{type:'bot',id:'frontend',root_path:'/secret',token:'never'});assert.equal(f.storage.get('botsteam_last_view'),JSON.stringify({type:'bot',id:'frontend'}));assert.equal(f.readView(f.local).id,'frontend');
  f.local.setItem('botsteam_last_view',JSON.stringify({type:'bad',id:'x'}));assert.equal(f.readView(f.local),null);
});
test('input auto-grows to 200px, scrolls only over the limit, and shrinks after send',()=>{
  const f=fixture(),input={style:{},scrollHeight:140};f.resizeInput(input);assert.equal(input.style.height,'140px');assert.equal(input.style.overflowY,'hidden');input.scrollHeight=450;f.resizeInput(input);assert.equal(input.style.height,'200px');assert.equal(input.style.overflowY,'auto');input.scrollHeight=20;f.resizeInput(input);assert.equal(input.style.height,'60px');
});
