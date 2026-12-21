const fs=require('node:fs'),vm=require('node:vm'),path=require('node:path');
const assert=require('node:assert/strict');const {test}=require('node:test');
function fixture(initial={},computed){
  const storage=new Map(Object.entries(initial));let pending;
  const local={getItem:key=>storage.get(key)||null,setItem:(key,value)=>storage.set(key,value)};
  const context={window:{getComputedStyle:computed?()=>computed:undefined},setTimeout:callback=>{pending=callback;return 1;},clearTimeout:()=>{pending=null;}};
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
test('input auto-grows to its fallback cap, remains scrollable on viewport clamp, and shrinks after send',()=>{
  const f=fixture(),input={style:{},scrollHeight:140};f.resizeInput(input);assert.equal(input.style.height,'140px');assert.equal(input.style.overflowY,'auto');input.scrollHeight=450;f.resizeInput(input);assert.equal(input.style.height,'200px');assert.equal(input.style.overflowY,'auto');input.scrollHeight=20;f.resizeInput(input);assert.equal(input.style.height,'60px');
});
test('computed CSS controls compact and short-window input bounds without losing long drafts',()=>{
  const f=fixture({}, {minHeight:'32px',maxHeight:'90px'}), input={style:{},scrollHeight:20};
  f.resizeInput(input);assert.equal(input.style.height,'32px');input.scrollHeight=140;f.resizeInput(input);assert.equal(input.style.height,'90px');assert.equal(input.style.overflowY,'auto');
});
function historyInput(value='') {return {value,selectionStart:value.length,selectionEnd:value.length,setSelectionRange(a,b){this.selectionStart=a;this.selectionEnd=b;}};}
function historyKey(h,input,key='ArrowUp',scope='A:project:c',extra={}) {let prevented=false;const used=h.keydown({key,preventDefault(){prevented=true;},...extra},input,scope);assert.equal(used,prevented);return used;}
test('accepted input history is scoped, durable, bounded and deduplicates adjacent sends',()=>{
  const f=fixture(),h=new f.InputHistory(f.local);h.record('A:project:c','first');h.record('A:project:c','first');h.record('A:project:c','second');h.record('B:bot:one','private');
  const restored=new f.InputHistory(f.local),input=historyInput();assert.equal(historyKey(restored,input),true);assert.equal(input.value,'second');historyKey(restored,input);assert.equal(input.value,'first');historyKey(restored,input);assert.equal(input.value,'first');
  assert.equal(historyKey(restored,input,'ArrowUp','C:project:c'),false);assert.equal(input.value,'first');
  for(let i=0;i<80;i++)h.record('A:project:c','item'+i);assert.equal(h.buckets.get('A:project:c').length,50);
  for(let i=0;i<30;i++)h.record('scope'+i,'雪'.repeat(16000));assert.ok(h.buckets.size<=20);assert.ok(f.storage.get('botsteam_input_history').length<=128*1024);
  h.record('A:project:c','again');h.record('A:bot:one','bot');h.forget('A:project:c');assert.equal(h.buckets.has('A:project:c'),false);h.forget('A:',true);assert.equal(h.buckets.has('A:bot:one'),false);
});
test('history restores the unsent draft and does not hijack editing, IME, modifiers or selected text',()=>{
  const f=fixture(),h=new f.InputHistory(f.local),input=historyInput('my\ndraft');h.record('A:project:c','old\ntext');
  assert.equal(historyKey(h,input),false);assert.equal(historyKey(h,input,'ArrowUp',undefined,{altKey:true}),true);assert.equal(input.value,'old\ntext');
  input.selectionStart=input.selectionEnd=input.value.length;historyKey(h,input,'ArrowDown');assert.equal(input.value,'my\ndraft');
  for(const extra of [{isComposing:true},{keyCode:229},{ctrlKey:true},{metaKey:true},{shiftKey:true},{defaultPrevented:true}]) assert.equal(historyKey(h,historyInput(),'ArrowUp',undefined,extra),false);
  const empty=historyInput();historyKey(h,empty);empty.selectionStart=1;empty.selectionEnd=2;assert.equal(historyKey(h,empty),false);
  empty.value='edited';empty.selectionStart=empty.selectionEnd=0;assert.equal(historyKey(h,empty),false);assert.equal(empty.value,'edited');
});
test('invalid input history and unavailable persistence never block sending',()=>{
  for(const raw of ['{','null','[]','x'.repeat(140000),JSON.stringify({version:1,buckets:[null,['A',[null,'valid']]]})]) {
    const f=fixture({botsteam_input_history:raw});assert.doesNotThrow(()=>new f.InputHistory(f.local));
  }
  const f=fixture(),h=new f.InputHistory(f.local);f.local.setItem=()=>{throw Error('quota');};assert.doesNotThrow(()=>h.record('A','keep'));assert.equal(h.buckets.get('A')[0],'keep');
});
// A targeted draft is one record {text, target + lock, version}: kept or dropped whole.
const steerTarget=(key,extra={})=>({scope:key,rootID:'root',taskID:'c-fe',runID:'fe-run',employeeID:'fe',memberName:'前端',ended:false,reason:'',...extra});
const orphaned=d=>[...d.keys()].filter(key=>key.startsWith('T:')&&!d.target(key));
test('at the size limit a targeted draft is never restored without its target, in either order',()=>{
  for(const bigFirst of [true,false]){
    const f=fixture(),d=new f.Drafts(f.local),key='T:project:one';
    if(bigFirst)d.set('B:project:big','x'.repeat(130950));
    d.set(key,'short targeted note');d.setTarget(key,steerTarget(key));
    if(!bigFirst)d.set('B:project:big','x'.repeat(130950));
    d.flush();
    const raw=f.storage.get('botsteam_chat_drafts');assert.ok(raw.length<=128*1024,'the whole stored value fits the reader limit');
    const back=new f.Drafts(f.local);
    assert.deepEqual(orphaned(back),[],`no text without its target (${bigFirst?'big draft older':'big draft newer'})`);
    if(bigFirst){assert.equal(back.get(key),'short targeted note');assert.equal(back.target(key).runID,'fe-run');assert.equal(back.target(key).reason,'restored');assert.ok(back.version(key)>0);assert.equal(back.has('B:project:big'),false,'the older record is dropped whole');}
    else{assert.equal(back.get('B:project:big').length,130950);assert.equal(back.has(key),false);assert.equal(back.target(key),null,'the older targeted record is dropped whole');}
    assert.equal(d.get('B:project:big').length,130950,'live drafts stay in memory');assert.ok(d.target(key));
  }
});
test('more than 50 targeted drafts: only whole recent records come back, each with its target and lock',()=>{
  const f=fixture(),d=new f.Drafts(f.local);
  for(let i=0;i<60;i++){const key=`T:project:c${i}`;d.set(key,`note ${i}`);d.setTarget(key,steerTarget(key,{runID:`run-${i}`,...(i%2?{ended:true,reason:'ended'}:{})}));}
  d.set('P:project:plain','plain draft');d.flush();
  const saved=JSON.parse(f.storage.get('botsteam_chat_drafts'));assert.ok(saved.drafts.length<=50&&saved.targets.length<=50&&saved.versions.length<=50);
  const back=new f.Drafts(f.local);
  assert.deepEqual(orphaned(back),[]);
  assert.equal(back.get('P:project:plain'),'plain draft','the newest record is kept');
  for(let i=11;i<60;i++){const key=`T:project:c${i}`;assert.equal(back.get(key),`note ${i}`);assert.equal(back.target(key).runID,`run-${i}`);assert.equal(back.target(key).reason,i%2?'ended':'restored');}
  for(let i=0;i<11;i++){assert.equal(back.has(`T:project:c${i}`),false);assert.equal(back.target(`T:project:c${i}`),null);}
  // A record whose target cannot be read is not resurrected as a plain draft.
  const g=fixture({botsteam_chat_drafts:JSON.stringify({version:1,drafts:[['T:project:x','orphan'],['P:project:y','plain']],targets:[['T:project:x',{rootID:'r'}]]})}),broken=new g.Drafts(g.local);
  assert.equal(broken.has('T:project:x'),false);assert.equal(broken.get('P:project:y'),'plain');
});
