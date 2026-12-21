// Opt-in actual web/index.html + app.js acceptance, synthetic HTTP/SSE only.
// PI_SCRATCH_DIR=/absolute/temp node scripts/long-conversation-browser.cjs
const fs = require('node:fs'), path = require('node:path'), http = require('node:http'), assert = require('node:assert/strict');
const scratch = process.env.PI_SCRATCH_DIR;
if (!scratch || !path.isAbsolute(scratch)) throw new Error('Set PI_SCRATCH_DIR');
if (!process.versions.electron) { const p = require('node:child_process').spawnSync(require('electron'), [__filename], {stdio:'inherit',env:{...process.env,ELECTRON_RUN_AS_NODE:''}});process.exit(p.status ?? 1); }
const {app, BrowserWindow, session} = require('electron'), fixture = require('./long-conversation-fixture.cjs')();
const output = path.join(scratch,'long-conversation-acceptance');fs.mkdirSync(output,{recursive:true});
app.setPath('userData',path.join(output,'user-data'));app.setPath('sessionData',path.join(output,'session'));
app.commandLine.appendSwitch('disable-background-networking');
const root = path.resolve(__dirname,'../web'), clients = new Set(), writes = [], blocked = [], errors = [], results = {};
let permissionGETFailure = false;
const liveQuestions = []; // questions added mid-run through synthetic SSE
let endpointVisits = 0;
const json = (res, value, status=200) => {res.writeHead(status,{'Content-Type':'application/json'});res.end(JSON.stringify(value));};
const server = http.createServer((req,res)=>{
  const url=new URL(req.url,'http://fixture'), route=url.pathname;
  if (route==='/fixture-review' && req.method==='GET') { endpointVisits++;res.writeHead(200,{'Content-Type':'text/plain'}).end('Fixture only. No authorization is performed.');return; }
  if (route==='/api/events') {
    res.writeHead(200,{'Content-Type':'text/event-stream','Cache-Control':'no-cache'});res.flushHeaders();clients.add(res);req.on('close',()=>clients.delete(res));
    setTimeout(()=>{if(res.destroyed)return;for(const event of fixture.events)res.write(`data: ${JSON.stringify(event)}\n\n`);res.write('event: stream_ready\ndata: {}\n\n');},80);return;
  }
  if (req.method==='POST') {
    let body='';req.on('data',chunk=>body+=chunk);req.on('end',()=>{
      if(route==='/api/session')return json(res,{csrf:'isolated-fixture',remote:false});
      writes.push({route,body:JSON.parse(body||'{}')});
      if(route==='/api/questions/question-fixture/answer'){fixture.question.status='answered';return json(res,fixture.question);}
      if(route==='/api/permissions/approval-fixture/resolve'){fixture.permissions[0].status='denied';permissionGETFailure=true;return json(res,{ok:true});}
      if(route==='/api/tasks/recovery-root/retry')return json(res,{id:'recovery-next'},201);
      json(res,{error:'Unexpected fixture mutation'},405);
    });return;
  }
  if(route.startsWith('/api/')) {
    if(route==='/api/session')return json(res,{csrf:'isolated-fixture'});
    if(route==='/api/projects')return json(res,[fixture.project]);
    if(route==='/api/employees')return json(res,process.env.BOTSTEAM_RECOVERY_ONLY ? fixture.employees.map(e=>({...e,provider_id:'fixture'})) : fixture.employees);
    if(route==='/api/tasks')return json(res,fixture.tasks);
    if(route==='/api/permissions')return permissionGETFailure?json(res,[],500):json(res,fixture.permissions);
    if(route==='/api/files')return json(res,['src/main.go','src/app.js','docs/含 空格/说明.md',...Array.from({length:2000},(_,i)=>`pkg/m${i%40}/file_${i}.ts`)]);
    if(route==='/api/questions')return json(res,[...(fixture.question.status==='pending'?[fixture.question]:[]),...liveQuestions]);
    if(route==='/api/status')return json(res,{live_runs:1,live_project_ids:[fixture.project.id]});
    // 本轮审阅 of a settled earlier turn: per-file review_version, one exit-0 command (not a test verdict).
    const turnReview=/^\/api\/tasks\/(old-root-6)\/(review|review\/file|evidence)$/.exec(route);
    if(turnReview){
      const [,id,kind]=turnReview,author=[{task_id:'old-child-6',employee_id:'author',status:'completed',source:'tool_event'}];
      const file=p=>({path:p,status:'modified',baseline:'turn_snapshot',additions:2,deletions:1,stats_known:true,truncated:false,binary:false,multiple_authors:false,has_running:false,has_unfinished:false,authors:author,review_version:`v1:${p}`});
      if(kind==='review')return json(res,{task_id:id,project_id:fixture.project.id,status:'completed',running:false,baseline:'turn_snapshot',incomplete:false,shell_untracked:false,files:[file('src/main.go'),file('src/app.js')]});
      if(kind==='evidence')return json(res,{task_id:id,project_id:fixture.project.id,scope:'process_status_only_not_test_verdict',truncated:false,needs_reverify:false,observed_commands:[{task_id:'old-child-6',employee_id:'author',command:'npm test',status:'completed',exit_code:0}],review_gates:[],browser_checks:[],self_reported:[]});
      const p=url.searchParams.get('path');return json(res,{task_id:id,project_id:fixture.project.id,path:p,status:'modified',baseline:'turn_snapshot',diff:'@@ -1,2 +1,3 @@\n a\n-b\n+B\n+c',additions:2,deletions:1,drifted:false,operations:[],omitted_earlier:false});
    }
    if(/\/tasks\/[^/]+$/.test(route))return json(res,{...fixture.tasks.find(task=>route.endsWith('/'+task.id)),handoff:null});
    return json(res,[]);
  }
  const file=path.resolve(root,route==='/'?'index.html':'.'+route);
  if(!file.startsWith(root+path.sep)||!fs.existsSync(file)||!fs.statSync(file).isFile()){res.writeHead(404);res.end();return;}
  let content=fs.readFileSync(file);
  if(route==='/app.js') {
    const source=content.toString(), marker='  initSession();';assert.equal(source.split(marker).length,2);
    content=source.replace(marker,`  window.__longTest={review:id=>turnReviewUI?.open(id,currentProject.id),closeReview:()=>turnReviewUI?.close(),long:()=>longConversation,scroll:()=>timelineScroll,questions:()=>questionInbox,event:handleStreamEvent,render:tasks=>{lastLoadedTasks=tasks;filterAndRenderTimeline();},tasks:()=>lastLoadedTasks,select:selectConversation,focus:focusTask};\n${marker}`);
  }
  res.writeHead(200,{'Content-Type':file.endsWith('.js')?'text/javascript':file.endsWith('.css')?'text/css':file.endsWith('.html')?'text/html':'application/octet-stream'});res.end(content);
});
const delay = ms=>new Promise(resolve=>setTimeout(resolve,ms));
app.whenReady().then(async()=>{
  await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));const origin=`http://127.0.0.1:${server.address().port}`;
  const speech=fixture.events.find(e=>e.type==='text_delta' && e.task_id===fixture.question.task_id);
  speech.payload=`[Review test endpoint](${origin}/fixture-review)\n\n${speech.payload}`;
  const isolated=session.fromPartition('long-conversation-isolated');
  isolated.webRequest.onBeforeRequest((details,done)=>{const allow=details.url.startsWith(origin+'/')||details.url.startsWith('data:');if(!allow)blocked.push(details.url);done({cancel:!allow});});
  const win=new BrowserWindow({show:false,width:1440,height:960,webPreferences:{session:isolated,contextIsolation:true,nodeIntegration:false,sandbox:true,backgroundThrottling:false}});
  win.webContents.on('console-message',event=>{if(event.level==='error' && !(permissionGETFailure && event.message.startsWith('Failed to load resource:') && event.message.includes('status of 500')))errors.push(event.message);});
  const js=code=>win.webContents.executeJavaScript(code,true);
  win.webContents.debugger.attach('1.3');
  const nativeKey=async(key,shift=false)=>{const code={Tab:9,Escape:27,Enter:13}[key];for(const type of ['keyDown','keyUp'])await win.webContents.debugger.sendCommand('Input.dispatchKeyEvent',{type,key,code:key,windowsVirtualKeyCode:code,nativeVirtualKeyCode:code,modifiers:shift?8:0});await delay(60);};
  const wait=async(code,label)=>{for(let i=0;i<80;i++){if(await js(code))return;await delay(50);}throw new Error('Timeout: '+label+'; '+JSON.stringify(await js(`({text:document.body.innerText.slice(-1000),batches:window.__longTest?.long()?.list().length})`)));};
  const shot=async name=>{await delay(120);fs.writeFileSync(path.join(output,name+'.png'),(await win.webContents.capturePage()).toPNG());};
  const check=(condition,message)=>assert.ok(condition,message);
  try {
    await win.loadURL(origin);await js(`localStorage.setItem('botsteam_theme','light');localStorage.setItem('botsteam_lang','zh');`);await win.reload();
    await wait(`window.__longTest?.long()?.list().length===14 && document.querySelector('.composer-inbox > #question-stack.is-docked .question-card') && document.querySelector('.approval-card') && !document.getElementById('question-dialog').open`,'loaded actual App; question docked beside the approval');
    if (process.env.BOTSTEAM_RECOVERY_ONLY) {
      await nativeKey('Escape');
      const failure={id:'recovery-root',project_id:fixture.project.id,conversation_id:'',channel:'project',mode:'leader',assigned_employee_id:fixture.employees[0].id,title:'Recovery fixture',description:'Recovery fixture',status:'failed',result_summary:'Model request failed',created_at:'2099-01-01T00:00:00Z'};
      const selector='#chat-timeline .task-recovery-actions:not([hidden]) .continue-task-button:not([hidden])';
      await js(`__longTest.render([${JSON.stringify(failure)}])`);
      await wait(`document.querySelector('${selector}')?.getClientRects().length > 0`,'visible recovery in Chromium');
      const point=await js(`(()=>{const b=document.querySelector('${selector}');b.scrollIntoView({block:'center'});const r=b.getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2};})()`);
      for(const type of ['mousePressed','mouseReleased'])await win.webContents.debugger.sendCommand('Input.dispatchMouseEvent',{type,...point,button:'left',clickCount:1});
      await wait(`!document.querySelector('${selector}')`,'read back snapshot');
      assert.equal(writes.filter(w=>w.route==='/api/tasks/recovery-root/retry').length,1);assert.deepEqual(errors,[]);console.log('PASS: visible recovery, native click, one retry and snapshot read-back');return;
    }
    await delay(250);
    results.initial=await js(`(()=>{const all=__longTest.long().list();return {batches:all.length,collapsed:all.filter(b=>b.dataset.collapsed==='true').length,graphsOpen:all.every(b=>b._structure.open),live:all.filter(b=>b._batchInfo.active).length,inline:document.querySelectorAll('.task-inline-todo').length,todo:!document.getElementById('todo-dock').hidden,composer:document.querySelector('.dispatcher-island-wrapper').getBoundingClientRect().height,timeline:document.getElementById('chat-timeline').clientHeight,theme:getComputedStyle(document.body).backgroundColor,stops:[...document.querySelectorAll('.team-chat-stop')].filter(b=>!b.hidden).length,scope:document.getElementById('approval-inbox').textContent.includes('OTHER_CHAT'),pending:!!document.querySelector('.pending-inbox-entry')};})()`);
    assert.equal(results.initial.batches,14);check(results.initial.collapsed>=10,'earlier settled batches compact');assert.equal(results.initial.graphsOpen,true);assert.equal(results.initial.inline,0);assert.equal(results.initial.todo,true);assert.equal(results.initial.stops,1);assert.equal(results.initial.scope,false);assert.equal(results.initial.pending,false);check(results.initial.timeline>250,'original Todo and approvals leave transcript room');
    // "@" references in the real composer: files of this workspace and turns of this chat, inserted
    // as visible text; Enter with the menu open only chooses (no send), Escape keeps what was typed.
    const typeComposer=text=>js(`(()=>{const i=document.getElementById('chat-input-text');i.focus();i.value=${JSON.stringify(text)};i.setSelectionRange(i.value.length,i.value.length);i.dispatchEvent(new Event('input',{bubbles:true}));})()`);
    await wait(`!document.getElementById('chat-input-text').disabled`,'composer ready');
    await typeComposer('看 @main');await wait(`!document.getElementById('mention-menu').hidden`,'mention menu opens');
    results.mention=await js(`({options:[...document.querySelectorAll('#mention-menu .mention-option')].map(o=>o.querySelector('.mention-label').textContent),notes:document.getElementById('mention-menu').textContent})`);
    assert.equal(results.mention.options[0],'src/main.go');await shot('mention-menu');
    await typeComposer('看 @');await delay(50);check(await js(`[...document.querySelectorAll('#mention-menu .mention-option.is-turn')].length>0`),'turns of this chat are offered');
    await typeComposer('看 @main');await delay(50);const postsBefore=writes.length;await nativeKey('Enter');
    results.mentionInsert=await js(`({value:document.getElementById('chat-input-text').value,menu:document.getElementById('mention-menu').hidden})`);
    assert.deepEqual(results.mentionInsert,{value:'看 @src/main.go ',menu:true});assert.equal(writes.length,postsBefore,'Enter with the menu open did not send');
    await typeComposer('@说明');await delay(50);await nativeKey('Enter');assert.equal(await js(`document.getElementById('chat-input-text').value`),'@"docs/含 空格/说明.md" ');
    await typeComposer('留着 @zz');await delay(50);await nativeKey('Escape');
    assert.deepEqual(await js(`({value:document.getElementById('chat-input-text').value,menu:document.getElementById('mention-menu').hidden})`),{value:'留着 @zz',menu:true},'Escape keeps the typed text');
    await typeComposer('');await delay(50);
    // A pending approval in this chat: the question docks inline above the composer
    // (non-modal), so the approval stays one click away and nothing covers the transcript.
    results.question=await js(`(()=>{const stack=document.getElementById('question-stack'),banner=document.getElementById('approval-banner'),once=[...document.querySelectorAll('.approval-card[data-request-id="approval-fixture"] button')].find(b=>b.dataset.choice==='true');once.scrollIntoView({block:'nearest'});const r=e=>e.getBoundingClientRect(),q=r(stack),a=r(banner),o=r(once);return {open:document.getElementById('question-dialog').open,docked:stack.classList.contains('is-docked')&&stack.parentElement===document.querySelector('.composer-inbox'),beforeApprovals:!!(stack.compareDocumentPosition(banner)&Node.DOCUMENT_POSITION_FOLLOWING),questions:document.querySelectorAll('.question-card').length,approvalsInStack:stack.querySelectorAll('.approval-card').length,overlap:!(q.bottom<=a.top||a.bottom<=q.top),onceReachable:once===document.elementFromPoint(o.x+o.width/2,o.y+o.height/2),returnHidden:document.getElementById('btn-return-question').hidden,fullCommand:document.querySelector('.approval-resource').textContent.endsWith('COMMAND_END'),elsewhere:document.querySelector('.approval-elsewhere')?.hidden===false}})()`);
    assert.equal(results.question.open,false,'no modal over a pending approval');assert.equal(results.question.docked,true);assert.equal(results.question.beforeApprovals,true);assert.equal(results.question.questions,1);assert.equal(results.question.approvalsInStack,0);
    assert.equal(results.question.overlap,false,'question and approval do not overlap');assert.equal(results.question.onceReachable,true,'approval is one click away');assert.equal(results.question.returnHidden,true);assert.equal(results.question.fullCommand,true);assert.equal(results.question.elsewhere,true,'the other chat’s approval is a link, not a card');await shot('question-desktop');
    await js(`document.querySelector('.question-actions button').click();window.answerInput=document.querySelector('.question-input');answerInput.value='custom draft';answerInput.setSelectionRange(2,6);answerInput.focus();__longTest.render(__longTest.tasks());`);
    check(await js(`document.activeElement===answerInput && answerInput.value==='custom draft' && answerInput.selectionStart===2`),'question refresh preserves draft/selection/focus');
    await nativeKey('Escape');check(await js(`!document.querySelector('#question-dialog').open && document.querySelector('.question-input')===answerInput && answerInput.value==='custom draft'`),'native Escape neither opens a modal nor drops the inline draft');
    // Long process speech folds to its first sentence (plain text); open it to reach the real link.
    await js(`(()=>{const batch=__longTest.long().list().find(b=>b._batchInfo.taskIDs.includes('member-5'));__longTest.long().revealTask('member-5');const item=batch._messages.get('member-5');if(item.li.dataset.expanded!=='true')item.expand.click();})()`);
    await js(`window.reviewLink=document.querySelector('#chat-timeline .team-chat-reply a[href$="/fixture-review"]');reviewLink.scrollIntoView({block:'center'});reviewLink.focus();getSelection().selectAllChildren(reviewLink);`);
    await js(`__longTest.questions().refresh()`);check(await js(`getSelection().toString()==='Review test endpoint' && document.activeElement===reviewLink && !document.querySelector('#question-dialog').open`),'original reply selection and focus survive pending snapshot');
    assert.equal(endpointVisits,0,'no automatic navigation');
    // A running member's reply may re-render on its throttle tick: measure the link as it is now.
    const point=await js(`(()=>{window.reviewLink=document.querySelector('#chat-timeline .team-chat-reply a[href$="/fixture-review"]')||reviewLink;const r=reviewLink.getBoundingClientRect(),x=r.x+r.width/2,y=r.y+r.height/2;return {x,y,hit:reviewLink.contains(document.elementFromPoint(x,y))};})()`);
    check(point.hit,'the original reply link is reachable, not covered by a backdrop');
    for(const type of ['mousePressed','mouseReleased'])await win.webContents.debugger.sendCommand('Input.dispatchMouseEvent',{type,x:point.x,y:point.y,button:'left',clickCount:1});
    await wait(`document.querySelector('#preview-frame').contentDocument?.body?.innerText.includes('No authorization is performed.')`,'inert fixture opened via original link');
    assert.equal(endpointVisits,1);assert.equal(writes.length,0);assert.equal(fixture.question.status,'pending');assert.equal(fixture.permissions[0].status,'pending');
    results.inspection={endpointVisits,businessPosts:writes.length,question:fixture.question.status,approval:fixture.permissions[0].status};
    check(await js(`document.querySelector('.question-input')===answerInput && answerInput.value==='custom draft' && !answerInput.parentElement.hidden && !document.getElementById('question-dialog').open`),'inline form and draft stay in place');
    assert.equal(writes.length,0,'reading elsewhere does not submit');
    const inline=`(()=>{const once=[...document.querySelectorAll('.approval-card[data-request-id="approval-fixture"] button')].find(b=>b.dataset.choice==='true');once.scrollIntoView({block:'nearest'});const o=once.getBoundingClientRect(),input=document.getElementById('chat-input-text').getBoundingClientRect();return {overflow:document.body.scrollWidth>innerWidth,once:once===document.elementFromPoint(o.x+o.width/2,o.y+o.height/2)&&o.right<=innerWidth,input:input.bottom<=innerHeight&&input.height>10}})()`;
    // The preview opened above is an overlay in narrow windows; dismiss it to reach the composer, as a user would.
    win.setContentSize(640,650);await delay(120);await js(`(()=>{const b=document.getElementById('workbench-backdrop');if(b&&!b.hidden)b.click();})()`);await delay(80);results.short=await js(inline);assert.equal(results.short.overflow,false);check(results.short.once&&results.short.input,'short window: approval reachable, composer visible');await shot('question-short');
    win.setContentSize(390,844);await delay(100);results.narrowInline=await js(inline);check(!results.narrowInline.overflow&&results.narrowInline.once&&results.narrowInline.input,'narrow window: approval reachable, composer visible');await shot('question-narrow');
    await js(`document.querySelector('.question-option').click()`);await wait(`!document.querySelector('#question-stack .question-card')`,'answer settles the inline question');assert.deepEqual(writes,[{route:'/api/questions/question-fixture/answer',body:{task_id:fixture.question.task_id,run_id:fixture.question.run_id,choice_index:0}}]);check(await js(`document.getElementById('btn-return-question').hidden && !document.getElementById('question-dialog').open`),'no stale return after answer');
    win.setContentSize(1440,932);await delay(100);await shot('desktop');
    await js(`window.liveBatch=__longTest.long().list().find(b=>b._batchInfo.taskIDs.includes('member-5'));window.reviewBatch=__longTest.long().list().find(b=>b._batchInfo.taskIDs.includes('member-4'));`);
    results.source=await js(`({rework:[...liveBatch._structure.paths.values()].some(p=>p.edge.from==='member-4'&&p.edge.to==='member-5'&&p.edge.kind==='rework'),references:liveBatch._structure.items.get('member-4').button.dataset.reference,messages:liveBatch._messages.size})`);
    assert.equal(results.source.rework,true);assert.equal(results.source.references,'true');assert.equal(results.source.messages,1);
    await js(`liveBatch._structure.items.get('member-4').button.click()`);await delay(100);
    check(await js(`reviewBatch.dataset.collapsed==='false' && document.activeElement===reviewBatch._messages.get('member-4').name`),'reference locates original speech');
    await js(`window.fullBatch=__longTest.long().list().find(b=>b._batchInfo.taskIDs.includes('member-0'));__longTest.long().revealTask('member-0');fullBatch._messages.get('member-0').expand.click();`);
    check(await js(`fullBatch._messages.get('member-0').reply.textContent.includes('FULL_END_0')`),'unabridged final reply');
    await js(`window.reading=fullBatch._messages.get('member-0').reply.firstElementChild;__longTest.scroll().reveal(reading);window.readingY=reading.getBoundingClientRect().top;window.readingNode=reading;`);
    for(let n=0;n<10;n++)await js(`__longTest.event(${JSON.stringify({id:fixture.events.length+1+n,task_id:'member-5',run_id:'member-run-5',type:'text_delta',payload:'新流式输出。\n',created_at:fixture.at(250+n)})});`);
    await delay(700);results.reading=await js(`({drift:Math.abs(reading.getBoundingClientRect().top-readingY),identity:reading===readingNode,expanded:fullBatch._messages.get('member-0').li.dataset.expanded,bottom:__longTest.scroll().state.bottom})`);
    check(results.reading.drift<=1,'streaming reading anchor');assert.equal(results.reading.identity,true);assert.equal(results.reading.expanded,'true');assert.equal(results.reading.bottom,false);
    await js(`__longTest.long().revealTask('member-5');window.todo=document.getElementById('todo-dock');todo.querySelector('.todo-dock-header').click();`);
    check(await js(`todo.closest('.composer-inbox') && todo.querySelector('.todo-dock-list').hidden===false && !document.querySelector('.task-inline-todo')`),'original independent Todo above composer, no inline copy');await shot('todo-desktop');
    await js(`document.querySelector('.approval-btn-deny').click()`);await delay(180);assert.equal(writes.length,2);assert.equal(writes[1].body.allow,false);
    await js(`__longTest.render(__longTest.tasks())`);check(await js(`!document.querySelector('.approval-card[data-request-id="approval-fixture"]')`),'POST success plus GET failure cannot resurrect handled approval');
    // Without a pending approval a new question is modal again: Tab stays inside, Escape
    // defers to the return button, return reopens it, and it fits short/narrow windows.
    const modalQuestion={...fixture.question,id:'question-modal',question:'没有审批时的问题',status:'pending'};liveQuestions.push(modalQuestion);
    await js(`document.activeElement?.blur();__longTest.event(${JSON.stringify({id:fixture.events.length+60,task_id:modalQuestion.task_id,run_id:modalQuestion.run_id,type:'question_pending',payload:JSON.stringify(modalQuestion),created_at:fixture.at(240)})})`);
    await wait(`document.getElementById('question-dialog').open && document.querySelector('#question-dialog #question-stack .question-card')`,'modal question without approvals');
    await nativeKey('Tab',true);check(await js(`document.getElementById('question-dialog').contains(document.activeElement)`),'native question Tab containment');
    await nativeKey('Escape');check(await js(`!document.querySelector('#question-dialog').open && document.activeElement.id==='btn-return-question'`),'native Escape defers without cancelling');
    await js(`document.querySelector('#btn-return-question').click()`);check(await js(`document.querySelector('#question-dialog').matches(':modal')`),'return reopens the modal');
    win.setContentSize(640,650);await delay(120);check(await js(`document.body.scrollWidth<=innerWidth && document.getElementById('question-dialog').getBoundingClientRect().height<innerHeight`),'short question panel fits');
    win.setContentSize(390,844);await delay(100);check(await js(`document.body.scrollWidth<=innerWidth && document.getElementById('question-dialog').getBoundingClientRect().height<innerHeight`),'narrow question fits');await shot('question-modal-narrow');win.setContentSize(1440,932);await delay(100);
    liveQuestions.length=0;await js(`__longTest.event(${JSON.stringify({id:fixture.events.length+61,task_id:modalQuestion.task_id,run_id:modalQuestion.run_id,type:'question_cancelled',payload:JSON.stringify({...modalQuestion,status:'cancelled'}),created_at:fixture.at(241)})})`);
    await wait(`!document.getElementById('question-dialog').open`,'cancelled question closes the modal');assert.equal(writes.length,2,'the modal phase posts nothing');
    fixture.tasks.find(task=>task.id==='member-5').status='completed';await js(`__longTest.render(${JSON.stringify(fixture.tasks)});`);await delay(100);check(await js(`todo.hidden`),'ended member leaves original live dock');
    await js(`window.draftInput=document.getElementById('chat-input-text');draftInput.value='长草稿\\n'.repeat(30);draftInput.dispatchEvent(new Event('input',{bubbles:true}));`);win.setContentSize(640,650);await delay(80);
    results.draft=await js(`({height:draftInput.clientHeight,scroll:draftInput.scrollHeight,overflow:getComputedStyle(draftInput).overflowY})`);check(results.draft.height<=90 && results.draft.scroll>results.draft.height && results.draft.overflow==='auto','short-window long draft remains scrollable');
    await js(`draftInput.value='';draftInput.dispatchEvent(new Event('input',{bubbles:true}));`);win.setContentSize(1440,932);await delay(80);
    await js(`__longTest.focus('member-5');`);await delay(180);
    await js(`document.querySelector('.member-fold-trace').open=true;window.historyBox=document.querySelector('.member-history-group');window.historyRow=historyBox.querySelector('.member-history-body').firstElementChild;historyBox.open=true;window.workbench.memberScroll.reveal(historyBox.querySelector('summary'));`);await delay(80);
    results.member=await js(`({groups:document.querySelectorAll('.member-history-group').length,records:historyBox.querySelector('summary').textContent,batch:document.querySelector('.member-inspector-context').textContent,sticky:getComputedStyle(document.querySelector('.member-inspector-hero')).position})`);
    assert.equal(results.member.groups,1);check(results.member.batch.includes('所属批次'),'evidenced batch identity');assert.equal(results.member.sticky,'sticky');check(await js(`document.getElementById('files-drawer').contains(document.querySelector('.member-inspector-hero'))`),'Bot details stay in right workbench');
    await js(`__longTest.event(${JSON.stringify({id:fixture.events.length+80,task_id:'member-5',run_id:'member-run-5',type:'tool_execution_start',payload:JSON.stringify({toolCallId:'new-unfinished',toolName:'read',args:{path:'src/new.js'}}),created_at:fixture.at(280)})});`);await delay(80);
    check(await js(`historyBox===document.querySelector('.member-history-group')&&historyBox.open&&historyBox.querySelector('.member-history-body').firstElementChild===historyRow`),'expanded history and original row survive new work');
    await shot('member-history');
    await shot('member-desktop');
    win.setContentSize(390,844);await delay(220);
    results.narrow=await js(`({overflow:document.body.scrollWidth>innerWidth,overlay:document.getElementById('files-drawer').getAttribute('aria-modal'),inert:document.querySelector('.chat-workspace').inert,backdrop:document.getElementById('workbench-backdrop').hidden})`);
    assert.equal(results.narrow.overflow,false);assert.equal(results.narrow.overlay,'true');assert.equal(results.narrow.inert,true);assert.equal(results.narrow.backdrop,false);await shot('member-narrow');
    await nativeKey('Tab',true);check(await js(`document.getElementById('files-drawer').contains(document.activeElement)`),'overlay contains native Tab');await nativeKey('Escape');check(await js(`!document.getElementById('files-drawer').classList.contains('open')`),'overlay native Escape closes once');
    await js(`__longTest.long().revealTask('member-5');liveBatch._structure.open=true;liveBatch._structure.setOpen();liveBatch._structure.reflow();`);await delay(180);
    results.graphNarrow=await js(`({axis:liveBatch._structure.el.dataset.axis,innerScroll:liveBatch._structure.scroll.scrollHeight>liveBatch._structure.scroll.clientHeight+1,overflow:document.body.scrollWidth>innerWidth,inert:document.querySelector('.chat-workspace').inert})`);
    assert.equal(results.graphNarrow.axis,'vertical');assert.equal(results.graphNarrow.innerScroll,false);assert.equal(results.graphNarrow.overflow,false);assert.equal(results.graphNarrow.inert,false);await shot('chat-narrow');
    await js(`__longTest.long().openDirectory()`);check(await js(`__longTest.long().dialog.open`),'directory opens explicitly');await shot('directory-narrow');await js(`__longTest.long().closeDirectory()`);
    // 本轮审阅 footer in Chromium: send back action, 已看 N/M over all files,
    // an exit-0 command is not a pass, and ticks persist per file version.
    check(await js(`__longTest.review('old-root-6')`),'turn review opens');await wait(`document.querySelector('.turn-review-summary')?.textContent.includes('检查：1 项来自工具记录')`,'review footer summary');
    results.reviewFooter=await js(`(()=>{const bar=document.querySelector('.turn-review-bar'),actions=[...bar.querySelectorAll('.turn-review-bar-actions > button')];return {actions:actions.map(b=>b.textContent),summary:bar.querySelector('.turn-review-summary').textContent,undoInHeader:!!document.querySelector('.turn-review-head .turn-review-restore-turn')}})()`);
    assert.deepEqual(results.reviewFooter.actions,['发回团队修改']);assert.equal(results.reviewFooter.summary,'已看 0/2 · 检查：1 项来自工具记录');assert.doesNotMatch(results.reviewFooter.summary,/通过/);assert.equal(results.reviewFooter.undoInHeader,true,'the whole-turn undo stays in the header');
    await js(`[...document.querySelectorAll('.turn-review-entry .turn-review-viewed')].forEach(box=>box.click())`);await delay(80);
    assert.ok(await js(`document.querySelector('.turn-review-summary').textContent.startsWith('已看 2/2')`),'ticking files updates viewed count');
    await shot('turn-review-footer');
    win.setContentSize(390,844);await delay(200);
    results.reviewNarrow=await js(`(()=>{const bar=document.querySelector('.turn-review-bar'),r=bar.getBoundingClientRect(),buttons=[...bar.querySelectorAll('.turn-review-bar-actions > button')].map(b=>b.getBoundingClientRect());return {overflow:document.body.scrollWidth>innerWidth,count:buttons.length,inside:buttons.every(b=>b.left>=r.left-1&&b.right<=r.right+1&&b.width>40)}})()`);
    assert.equal(results.reviewNarrow.overflow,false);check(results.reviewNarrow.count===1&&results.reviewNarrow.inside,'narrow footer keeps the send action inside the pane');await shot('turn-review-footer-narrow');
    win.setContentSize(1440,932);await delay(120);
    await js(`__longTest.closeReview()`);await delay(50);check(await js(`__longTest.review('old-root-6')`),'reopens');await wait(`document.querySelector('.turn-review-summary')?.textContent.startsWith('已看 2/2')`,'viewed marks come back for the same versions');
    await js(`__longTest.closeReview()`);
    await js(`__longTest.select('other')`);await delay(120);check(await js(`__longTest.scroll().state.bottom`),'scope change returns to latest');check(await js(`document.getElementById('approval-inbox').textContent.includes('OTHER_CHAT')`),'pending source re-filters to selected chat');
    check(errors.length===0,'console errors: '+errors.join('; '));check(blocked.length===0,'no external network');results.errors=errors;results.blocked=blocked;results.writes=writes;results.passed=true;
    fs.rmSync(path.join(output,'failure.json'),{force:true});fs.writeFileSync(path.join(output,'results.json'),JSON.stringify(results,null,2));console.log(JSON.stringify(results,null,2));
  } catch(error) {await shot('failure');const layout=await js(`[...document.querySelectorAll('.dispatcher-island-wrapper,.dispatcher-island,.composer-inbox,#chat-input-text,.dispatcher-bottom-bar,.composer-workspace-footer,.composer-note')].map(el=>({cls:el.className,height:el.getBoundingClientRect().height,css:getComputedStyle(el).cssText,min:getComputedStyle(el).minHeight,max:getComputedStyle(el).maxHeight,inline:el.getAttribute('style'),ready:document.body.className}))`);fs.writeFileSync(path.join(output,'failure.json'),JSON.stringify({message:error.message,results,errors,blocked,layout},null,2));console.error(error);process.exitCode=1;}
  finally {win.destroy();for(const client of clients)client.end();server.closeAllConnections();server.close();app.exit(process.exitCode||0);}
}).catch(error=>{console.error(error);app.exit(1);});
