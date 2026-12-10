'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const {conversationExport} = require('../desktop/conversation-export.cjs');

const web = name => fs.readFileSync(path.join(__dirname, '../web', name), 'utf8');
class Source {
  constructor(url) { this.url=url; this.events={}; this.closes=0; }
  addEventListener(name, cb) { this.events[name]=cb; }
  message(value) { this.onmessage?.({data:JSON.stringify(value)}); }
  ready(through) { this.events.stream_ready?.({data:JSON.stringify({after_id:through})}); }
  close() { this.closes++; }
}
const task = (id, n, extra={}) => ({
  id, project_id:'p1', conversation_id:'c1', channel:'project',
  assigned_employee_id:'bot_a', status:'completed',
  created_at:new Date(1700000000000+n*1000).toISOString(),
  description:'Turn '+n, ...extra,
});
const event = (id, type, task, payload, extra={}) => ({
  id, type, task_id:task, run_id:'run_'+task,
  created_at:new Date(1700000000000+id*1000).toISOString(),
  payload:typeof payload==='string'?payload:JSON.stringify(payload), ...extra,
});
const scope = {project:'p1', conversation:'c1', navigation:8, title:'Roadmap'};
const ok = value => ({ok:true, json:async()=>value});
const step = async () => new Promise(resolve=>setImmediate(resolve));
function fixture(tasks = []) {
  const calls=[], sources=[], copied=[], notices=[], saved=[];
  let current=scope;
  const window = {}, navigator={clipboard:{writeText:async text=>copied.push(text)}};
  const context = vm.createContext({window,navigator,Blob,URL,URLSearchParams,TextEncoder,TextDecoder,
    setTimeout,clearTimeout,AbortController,DOMException});
  vm.runInContext(web('messages.js'),context);
  vm.runInContext(web('conversation-export.js'),context);
  const source = url=>{const es=new Source(url); sources.push(es); return es;};
  const options={api:async(url,opts)=>{calls.push([url,opts]);return ok(tasks);}, source, en:true, language:()=> 'en',
    scope:()=>current, botName:()=> 'Alex', notice:(...args)=>{notices.push(args);return notices.length;}};
  return {
    ...window.BotsTeamConversationExport, window, navigator, calls, sources, copied, saved, notices, options,
    setScope(value) {current=value;}, source,
    native(result={ok:true}) {
      window.webkit={messageHandlers:{saveConversationExport:{postMessage:async file=>{saved.push(file);return result;}}}};
    },
  };
}

test('complete durable replay crosses more than 200 events and closes at stream_ready, not current visible window', async()=>{
  // Simulate several server replay pages; the controller must not return until
  // the authoritative final marker, even when the first page has results.
  const roots = Array.from({length:155},(_,i)=>task('r'+i,i*3, i===0 ? {
    description:'FORK_PRIVATE_CONTEXT\n\nUser continued:\nFIRST_USER_MARKDOWN **bold**',
    attachments:[{name:'notes.md',id:'ATTACH_ID_RAW',workspace_path:'/hidden/project'}],
  } : {}));
  const f=fixture([...roots, task('foreign',1,{project_id:'other',description:'CROSS_PROJECT_SECRET'}),
    task('otherchat',2,{conversation_id:'c2',description:'OTHER_CHAT_SECRET'}),
    task('private_member',3,{parent_id:'r0',description:'PRIVATE_MEMBER_GOAL'})]);
  let done=false; const promise=f.collect(scope,f.options).then(rows=>{done=true;return rows;});
  await step();
  assert.equal(f.calls[0][0],'/api/tasks?project_id=p1&conversation_id=c1');
  assert.equal(f.sources[0].url,'/api/events?project_id=p1&conversation_id=c1&after_id=0');
  const src=f.sources[0];
  let n=0;
  for (let i=0;i<roots.length;i++) {
    src.message(event(++n,'text_delta',roots[i].id,'Assistant case '+i));
    src.message(event(++n,'tool_execution_end',roots[i].id,{args:{cmd:'PRIVATE_SHELL_COMMAND'},result:'RAW_TOOL_OUTPUT'}));
    src.message(event(++n,'task_completed',roots[i].id,{reply:'Assistant case '+i, private:'INTERNAL_TRACE'}));
    if (n=== 201) { await step(); assert.equal(done,false); }
  }
  src.message(event(++n,'thinking_delta','r154','SILENT_PRIVATE_THOUGHT'));
  src.message(event(++n,'text_delta','private_member','PRIVATE_MEMBER_DELIVERY'));
  src.message(event(++n,'text_delta','r154','CROSS_SCOPE_EVENT',{project_id:'other'}));
  src.ready(n);
  src.message(event(++n,'text_delta','r154','POST_BOUNDARY_EVENT'));
  const rows=await promise;
  assert.equal(src.closes,1);
  assert.equal(rows.length,310);
  const result=f.render(rows,{title:scope.title,en:true});
  assert.match(result.plain,/FIRST_USER_MARKDOWN \*\*bold\*\*/);
  assert.match(result.plain,/Attachment names: notes\.md/);
  assert.match(result.plain,/Assistant case 154/);
  assert.doesNotMatch(result.markdown,/FORK_PRIVATE|CROSS_(?:PROJECT|SCOPE)|OTHER_CHAT|PRIVATE_MEMBER|ATTACH_ID_RAW|hidden\/project|PRIVATE_SHELL|RAW_TOOL|INTERNAL_TRACE|PRIVATE_THOUGHT|POST_BOUNDARY/);
});

test('direct chat is scoped by employee even though its existing server stream is project-wide',async()=>{
  const f=fixture([
    task('mine',0,{channel:'direct',conversation_id:''}),
    task('other',1,{channel:'direct',conversation_id:'',assigned_employee_id:'bot_x'}),
    task('project',2),
  ]);
  const pending=f.collect({project:'p1',employee:'bot_a'},f.options);
  await step();
  const src=f.sources[0]; assert.equal(src.url,'/api/events?project_id=p1&after_id=0');
  src.message(event(1,'text_delta','mine','My reply'));
  src.message(event(2,'text_delta','other','NOT_MY_CHAT'));
  src.message(event(3,'text_delta','project','NOT_DIRECT'));
  src.ready(3);
  const result=f.render(await pending,{title:'Direct',en:true});
  assert.match(result.plain,/My reply/);
  assert.doesNotMatch(result.plain,/NOT_MY_CHAT|NOT_DIRECT/);
});

test('typed visible unconfirmed text is preserved without calling it settled or including transport metadata',async()=>{
  const f=fixture([
    task('part',0,{status:'interrupted',result_summary:'PRIVATE_SERVER_SUMMARY'}),
    task('generic',25,{status:'interrupted',result_summary:'UNSAFE_GENERIC_SUMMARY'}),
  ]);
  const pending=f.collect(scope,f.options);
  await step();
  const src=f.sources[0];
  src.message(event(1,'assistant_message_start','part',{index:1}));
  src.message(event(2,'text_delta','part','Visible beginning'));
  src.message(event(3,'steer_queued','part',{id:'steer1',message:'Useful user follow-up'}));
  src.message(event(4,'assistant_message_start','part',{index:2}));
  src.message(event(5,'task_interrupted','part',{
    outcome:'completion_unconfirmed',status:'interrupted',captured_reply:'Visible stopped response',
    pi_failure:{source:'transport',code:'stdout_record_too_large',detail:'RAW_PROCESS_PAYLOAD'},
    summary:'RAW_SUMMARY',
  }));
  src.message(event(6,'task_interrupted','generic',{
    outcome:'completion_unconfirmed',status:'completed',captured_reply:'BAD_CAPTURED_OUTCOME',
    summary:'BAD_GENERIC_SUMMARY',pi_failure:{source:'transport',code:'stdout_record_too_large'},
  }));
  src.ready(6);
  const output=f.render(await pending,{title:'Typed outcome',en:true});
  assert.match(output.markdown,/Result unconfirmed[\s\S]*Visible stopped response/);
  assert.match(output.markdown,/Visible beginning[\s\S]+You · Steer[\s\S]+Useful user follow-up/);
  assert.doesNotMatch(output.markdown,/RAW_|PRIVATE_SERVER|BAD_CAPTURED|BAD_GENERIC|UNSAFE_GENERIC|stdout_record_too_large/);
});

test('short copy is plaintext; UTF-8 long export is Markdown and cannot change the clipboard',async()=>{
  const short=fixture([task('short',0)]);
  const s=new short.Controller(short.options);
  const first=s.run(); await step();
  short.sources[0].message(event(1,'task_completed','short',{reply:'A **real** reply'}));
  short.sources[0].ready(1);
  await first;
  assert.deepEqual(short.copied,['You:\nTurn 0\n\nAlex:\nA **real** reply']);
  assert.equal(short.saved.length,0);

  const long=fixture([task('long',0,{description:'界'.repeat(11000)})]);
  long.native();
  const l=new long.Controller(long.options);
  const saving=l.run(); await step(); long.sources[0].ready(0); await saving;
  assert.deepEqual(long.copied,[]);
  assert.equal(long.saved.length,1);
  assert.match(long.saved[0].name,/^botsteam-Roadmap-\d{4}-\d{2}-\d{2}\.md$/);
  assert.ok(long.saved[0].text.includes('界'.repeat(11000)));
  assert.match(long.saved[0].text,/## You/);
  assert.match(long.notices.at(-1)[0],/Saved a local Markdown file/);
  const escaped=long.render([{who:'You',text:'x'}],{title:'../../CON\\\\image\u202e',en:true,now:new Date('2026-12-09Z')});
  assert.equal(escaped.filename, 'botsteam-CON-image-2026-12-09.md');
});

test('native cancellation, incomplete replay and navigation never create an unintended file/clipboard copy',async()=>{
  const cancelled=fixture([task('long',0,{description:'A'.repeat(33000)})]);
  cancelled.native({cancelled:true});
  const control=new cancelled.Controller(cancelled.options);
  const save=control.run(); await step(); cancelled.sources[0].ready(0); await save;
  assert.equal(cancelled.saved.length,1);
  assert.deepEqual(cancelled.copied,[]);
  assert.doesNotMatch(cancelled.notices.at(-1)[0],/^Saved/);
  const f=fixture([task('some',0)]);
  const c=new f.Controller(f.options);
  let run=c.run(); await step();
  const broken=f.sources[0]; broken.message(event(1,'text_delta','some','Already read, but not complete'));
  broken.onerror(); await run;
  assert.equal(broken.closes,1); assert.equal(f.copied.length,0);
  assert.match(f.notices.at(-1)[0],/complete conversation/);
  run=c.run(); await step(); f.setScope({...scope,conversation:'c2',navigation:9});
  c.sync(); await run; assert.equal(f.sources[1].closes,1); assert.equal(f.copied.length,0);
});

test('desktop exporter only writes the Markdown target confirmed by its Save dialog',async()=>{
  const shown=[], writes=[];
  let result={canceled:false,filePath:path.resolve('synthetic-selected-folder','user-choice.md')}, conflict=false;
  const save=conversationExport({
    dialog:{showSaveDialog:async(...args)=>{shown.push(args);return result;}},
    window:()=>({tag:'owner'}), downloads:()=>path.resolve('synthetic-downloads'),
    write:async(...args)=>{ if(conflict){const error=new Error('/private/dir');error.code='EACCES';throw error;}writes.push(args);},
  });
  const value={name:'botsteam-会话-2026-12-09.md',language:'zh',text:'# User approved text',path:'/not-used.md'};
  await assert.rejects(save({...value,name:'../private.md'}),/Invalid/);
  await assert.rejects(save({...value,name:'botsteam-foo-2026-12-09.exe'}),/Invalid/);
  await assert.rejects(save({...value,text:'A'.repeat(32*1024*1024+1)}),/Invalid/);
  assert.equal(shown.length,0);
  assert.deepEqual(await save(value),{ok:true});
  assert.equal(path.basename(shown[0][1].defaultPath),value.name);
  // Replacing was confirmed by the OS dialog; never report a confirmed choice as a conflict.
  assert.deepEqual(writes,[[result.filePath,value.text,{encoding:'utf8',flag:'w',mode:0o600}]]);
  conflict=true; await assert.rejects(save(value),err=>err.message==='Unable to write the selected Markdown file'&&!err.message.includes('/private'));
  result={canceled:true}; assert.deepEqual(await save(value),{cancelled:true});
  assert.equal(writes.length,1);
});
