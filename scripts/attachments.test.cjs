const {test} = require('node:test');
const assert = require('node:assert/strict'), fs = require('node:fs'), vm = require('node:vm'), path = require('node:path');
class Element {
  constructor(tag) { this.tagName = tag; this.children = []; this.listeners = {}; this.attributes = {}; }
  append(...nodes) { this.children.push(...nodes); } replaceChildren(...nodes) { this.children = nodes; }
  addEventListener(name, fn) { this.listeners[name] = fn; } setAttribute(name, value) { this.attributes[name] = value; }
  showModal() { this.open = true; } close() { this.open = false; this.listeners.close?.(); } remove() {} focus() {}
}
const ok = data => ({ok:true, status:200, json:async()=>data});
function fixture(api) {
  const elements = new Map(), notices = [], calls = [];
  const document = {body:new Element('body'), createElement:tag=>new Element(tag), getElementById:id=>{ if (!elements.has(id)) elements.set(id, new Element('div')); return elements.get(id); }};
  const context = {window:{}, document, URLSearchParams}; vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/attachments.js'),'utf8'), context);
  let scope = {key:'A:conv', project_id:'A', conversation_id:'conv', channel:'project', employee_id:'bot_a'}, disabled = false, running = false, language = 'en';
  const attachments = new context.window.BotsTeamAttachments.Attachments({scope:()=>scope, disabled:()=>disabled, running:()=>running, language:()=>language, notice:text=>notices.push(text), api:async(...args)=>{calls.push(args); return api(...args);}});
  return {attachments, elements, notices, calls, context, scope:value=>scope=value, disabled:value=>disabled=value, running:value=>running=value, language:value=>language=value};
}
const file = (name='note.txt', size=12) => ({name,size});
const meta = (id='att_1', kind='text') => ({id,kind,name:'note.txt',size:12,mime_type:'text/plain'});
test('attachment upload carries raw body and original scope; late response cannot enter another conversation', async()=>{
  let resolve; const f=fixture(()=>new Promise(done=>resolve=done)), original=file();
  const adding=f.attachments.add([original]);
  assert.equal(f.calls.length,1); assert.equal(f.calls[0][1].body,original); assert.equal(f.calls[0][1].headers['Content-Type'],'application/octet-stream');
  assert.match(f.calls[0][0],/project_id=A&conversation_id=conv&channel=project&employee_id=bot_a/);
  assert.equal(f.attachments.capture(),null);
  f.scope({key:'B:other',project_id:'B',conversation_id:'other',channel:'project',employee_id:'bot_b'});
  resolve(ok(meta())); await adding;
  assert.equal(f.attachments.has(),false); assert.equal(f.elements.get('chat-attachment-drafts').hidden,true);
  f.scope({key:'A:conv',project_id:'A',conversation_id:'conv',channel:'project',employee_id:'bot_a'});
  assert.deepEqual(Array.from(f.attachments.capture().ids),['att_1']);
});
test('failed writes are not replayed, cannot send, and keep drafts until explicitly removed',async()=>{
  const f=fixture(async()=>{throw new Error('offline');}); await f.attachments.add([file()]);
  assert.equal(f.calls.length,1);assert.equal(f.attachments.allowSend('hello'),false);assert.equal(f.attachments.has(),true);
  assert.equal(f.attachments.group()[0].error,'offline');await f.attachments.remove(f.attachments.group()[0]);
  assert.equal(f.calls.length,1);assert.equal(f.attachments.has(),false);
});
test('running guide and compact refuse to drop ready attachments; sent receipt clears only captured scope',async()=>{
  let id=0;const f=fixture(async()=>ok(meta(`att_${++id}`)));
  await f.attachments.add([file()]);const snapshot=f.attachments.capture();
  assert.equal(f.attachments.allowSend('hello',true),false);assert.equal(f.attachments.allowSend('/compact keep goals'),false);assert.equal(f.attachments.allowSend('/my-skill'),true);
  f.scope({key:'B:conv',project_id:'B',conversation_id:'conv',channel:'project',employee_id:'bot_a'});await f.attachments.add([file()]);
  f.attachments.sent(snapshot);assert.deepEqual(Array.from(f.attachments.capture().ids),['att_2']);
  f.scope({key:'A:conv',project_id:'A',conversation_id:'conv',channel:'project',employee_id:'bot_a'});assert.equal(f.attachments.has(),false);
});
test('size/count limits reject before request; delete conflicts preserve the attachment',async()=>{
  const f=fixture(async(_url,opts)=>opts.method==='DELETE'?{ok:false,status:409,json:async()=>({error:'already sent'})}:ok(meta()));
  await f.attachments.add([file('large.bin',100*1024*1024+1)]);assert.equal(f.calls.length,0);
  await f.attachments.remove(f.attachments.group()[0]);await f.attachments.add([file()]);await f.attachments.remove(f.attachments.group()[0]);
  assert.equal(f.attachments.has(),true);assert.equal(f.attachments.group()[0].error,'already sent');
  await f.attachments.add([file(),file(),file(),file()]);assert.equal(f.calls.length,2);assert.match(f.notices.at(-1),/At most 4/);
});
test('history image renders safe URLs and literal names, with preview and download',()=>{
  const f=fixture(), container=new Element('div'), item={...meta('att_safe','image'),name:'<img onerror=bad()>.png'};
  f.context.window.BotsTeamAttachments.renderMessage(container,{project_id:'A',attachments:[item]},true);
  const card=container.children[0].children[0], thumbnail=card.children[0], link=card.children[1];
  assert.equal(thumbnail.children[0].src,'/api/attachments/att_safe?project_id=A');assert.equal(link.href,'/api/attachments/att_safe?project_id=A&download=1');
  assert.match(link.textContent, /^<img onerror=bad\(\)>/);assert.equal(link.children.length,0);
  const opened=[];f.context.window.BotsTeamImageLightbox={open:options=>opened.push(options)};
  thumbnail.onclick();assert.equal(opened.length,1);assert.equal(opened[0].opener,thumbnail);assert.equal(opened[0].english,true);
  assert.deepEqual(JSON.parse(JSON.stringify(opened[0].items)),[{src:'/api/attachments/att_safe?project_id=A',name:'<img onerror=bad()>.png',downloadURL:'/api/attachments/att_safe?project_id=A&download=1',downloadName:'<img onerror=bad()>.png'}]);
});
test('a message opens one viewer group of its own images only, starting at the clicked one',()=>{
  const f=fixture(), container=new Element('div'), opened=[];f.context.window.BotsTeamImageLightbox={open:options=>opened.push(options)};
  f.context.window.BotsTeamAttachments.renderMessage(container,{project_id:'A',attachments:[meta('att_1','image'),meta('att_text','text'),meta('att_2','image')]},false);
  const list=container.children[0];list.children[2].children[0].onclick();
  assert.deepEqual(opened[0].items.map(item=>item.src),['/api/attachments/att_1?project_id=A','/api/attachments/att_2?project_id=A']);assert.equal(opened[0].index,1);assert.equal(opened[0].english,false);
});
test('unchanged drafts preserve DOM and running status refreshes its hint',async()=>{
  const f=fixture(async()=>ok(meta()));await f.attachments.add([file()]);
  const card=f.elements.get('chat-attachment-drafts').children[0];f.attachments.refresh();assert.equal(f.elements.get('chat-attachment-drafts').children[0],card);
  f.running(true);f.attachments.refresh();assert.match(f.elements.get('chat-attachment-hint').textContent,/next turn/);
});

test('local pasted file removal and focus-scoped Escape never call the upload/delete API',async()=>{
  const f=fixture(async()=>{throw new Error('unexpected API');});
  assert.equal(f.attachments.holdPaste(file('pasted-local.txt',33*1024)),true);
  const first=f.attachments.group()[0]; assert.equal(first.status,'local');
  await f.attachments.remove(first);
  assert.equal(f.calls.length,0); assert.equal(f.attachments.has(),false);
  f.attachments.holdPaste(file('pasted-escape.txt',33*1024));
  const list=f.elements.get('chat-attachment-drafts'), remove=list.children[0].children[1];
  let prevented=false;
  remove.listeners.keydown({key:'Escape',preventDefault(){prevented=true;}});
  assert.equal(prevented,true);
  assert.equal(f.calls.length,0);assert.equal(f.attachments.has(),false);
});

test('if a pasted draft upload settles after navigation, do not upload a second chip or return another chat IDs',async()=>{
  let resolve;
  const f=fixture(()=>new Promise(ok=>resolve=ok));
  const orig={key:'A:conv', project_id:'A', conversation_id:'conv', channel:'project', employee_id:'bot_a'};
  f.attachments.holdPaste(file('pasted-a.txt',33*1024));
  f.attachments.holdPaste(file('pasted-b.txt',34*1024));
  let current=true;
  const p=f.attachments.prepareForSend(()=>current);
  assert.equal(f.calls.length,1);
  f.scope({key:'B:other',project_id:'B',conversation_id:'other',channel:'project',employee_id:'bot_b'}); current=false;
  resolve(ok(meta('att_a')));
  assert.equal(await p,null);
  assert.equal(f.calls.length,1);
  assert.equal(f.attachments.has(),false);
  f.scope(orig);
  assert.deepEqual(Array.from(f.attachments.group(),item=>item.status),['ready','local']);
});

test('a failed pasted-draft upload stays a local draft and the next explicit send retries it',async()=>{
  let fail=true;
  const f=fixture(async()=>{ if(fail) throw new Error('offline'); return ok(meta('att_retry')); });
  f.attachments.holdPaste(file('pasted-retry.txt',33*1024));
  assert.equal(await f.attachments.prepareForSend(()=>true),null);
  const item=f.attachments.group()[0];
  assert.equal(item.status,'local'); assert.equal(item.error,'offline'); assert.ok(item.file);
  assert.match(f.notices.at(-1),/pasted draft was kept/);
  assert.equal(f.attachments.allowSend('hello'),true);
  fail=false;
  assert.deepEqual(Array.from((await f.attachments.prepareForSend(()=>true)).ids),['att_retry']);
  assert.equal(f.calls.length,2); assert.equal(item.error,'');
});
