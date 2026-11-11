// Called only by the opt-in isolated Chromium regression; no production API.
const assert = require('node:assert/strict');
exports.verify = async ({js, tasks, settle, key}) => {
  await js(`window.followStudy={writes:[],frames:[],track:false};const nativeScroll=t.scrollTo.bind(t);t.scrollTo=options=>{followStudy.writes.push({before:t.scrollTop,max:t.scrollHeight-t.clientHeight});nativeScroll(options);};void 0;`);
  const render = 'scrollTest.render(' + JSON.stringify(tasks) + ')';
  for(let i=0;i<12;i++){await js(render);await new Promise(resolve=>setTimeout(resolve,25));}
  const unchanged = await js('followStudy.writes.length');
  assert.equal(unchanged,0,'identical snapshots must not write scroll or retrigger initial observer work');
  const active = {id:'scroll-study',project_id:'A',conversation_id:'one',assigned_employee_id:'bot',channel:'project',mode:'leader',status:'running',title:'Scroll study',description:'Follow actual streamed Markdown',result_summary:'',run_id:'scroll-study-run',created_at:'2099-01-01T00:00:00Z'};
  await js('scrollTest.render(' + JSON.stringify([...tasks,active]) + ')');
  await settle();
  await js(`followStudy.writes=[];followStudy.track=true;function followSample(){if(!followStudy.track)return;followStudy.frames.push({top:t.scrollTop,gap:t.scrollHeight-t.clientHeight-t.scrollTop});requestAnimationFrame(followSample);}requestAnimationFrame(followSample);`);
  const chunks=['Intro remains stable.\n\n','Growing paragraph. '.repeat(20),'\n\n```js\n','let count = 1;\n','count += 2;\n','```\n\n',...Array.from({length:12},(_,i)=>'- Step '+i+': '+'detail '.repeat(18)+'\n')];
  for(let i=0;i<chunks.length;i++){
    await js('scrollTest.event(' + JSON.stringify({id:1000+i,task_id:active.id,run_id:active.run_id,type:'text_delta',payload:chunks[i],created_at:'2099-01-01T00:00:01Z'}) + ')');
    await new Promise(resolve=>setTimeout(resolve,30));
  }
  await settle();
  const streamed = await js(`(()=>{followStudy.track=false;return {frames:followStudy.frames.length,offBottom:followStudy.frames.filter(frame=>frame.gap>2).length,writes:followStudy.writes.length,visible:t.textContent.includes('Intro remains stable.'),gap:t.scrollHeight-t.clientHeight-t.scrollTop};})()`);
  assert.equal(streamed.visible,true);assert.ok(streamed.frames>10);assert.equal(streamed.offBottom,0);assert.ok(Math.abs(streamed.gap)<2);
  const markdown = await js(`(async()=>{
    const root=document.createElement('div');root.style.position='fixed';root.style.left='-10000px';document.body.append(root);let sink='';
    const original=navigator.clipboard;
    Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:async value=>{sink=value;}}});
    const render=(code,tail)=>BotsTeamMessages.render(root,'Intro stable.\\n\\n\x60\x60\x60js\\n'+code+'\\n\x60\x60\x60\\n\\n'+tail,{english:true,version:'study'});
    render('const value = 1;','Tail');const intro=root.children[0],pre=root.querySelector('pre'),copy=root.querySelector('.message-code-copy');
    render('const value = 1;','Tail expands');const stable=root.children[0]===intro&&root.querySelector('pre')===pre&&root.querySelector('.message-code-copy')===copy;
    render('const value = 2;','Tail expands');root.querySelector('.message-code-copy').click();await new Promise(resolve=>setTimeout(resolve,0));
    const latest=sink;root.remove();Object.defineProperty(navigator,'clipboard',{configurable:true,value:original});return {stable,latest};
  })()`);
  assert.equal(markdown.stable,true);assert.equal(markdown.latest,'const value = 2;');
  await js(`(()=>{window.historyP=t.querySelector('.message-markdown p');const range=document.createRange();range.selectNodeContents(historyP);getSelection().removeAllRanges();getSelection().addRange(range);window.historySelection=getSelection().toString();})()`);await settle();
  assert.equal(await js('scrollTest.controller().state.bottom'),false,'selecting main-chat historical text pauses follow');
  await js('scrollTest.event(' + JSON.stringify({id:1100,task_id:active.id,run_id:active.run_id,type:'text_delta',payload:'\n\nA later streamed tail.',created_at:'2099-01-01T00:00:02Z'}) + ')');await settle();
  assert.equal(await js(`historyP===t.querySelector('.message-markdown p') && getSelection().toString()===historySelection`),true,'main-chat stable history preserves the real selection while the tail grows');
  await js(`getSelection().removeAllRanges();document.getElementById('btn-new-messages').click();`);await settle();
  // Let the real 1650ms presence expiry render finish before inserting a
  // synthetic disclosure; that render legitimately removes foreign DOM.
  await new Promise(resolve=>setTimeout(resolve,1800));
  await js(`(()=>{const wrap=document.createElement('div'),title=document.createElement('button'),body=document.createElement('div');title.textContent='Expand study';title.setAttribute('aria-expanded','false');body.style.height='0px';title.addEventListener('click',()=>{body.style.height='600px';title.setAttribute('aria-expanded','true');});wrap.append(title,body);t.lastElementChild.append(wrap);window.studyTitle=title;})()`);
  await settle();
  const before = await js('studyTitle.getBoundingClientRect().top');
  await js('studyTitle.click()');await settle();
  const disclosure = await js('({title:studyTitle.getBoundingClientRect().top,gap:t.scrollHeight-t.clientHeight-t.scrollTop,jump:!document.getElementById("btn-new-messages").hidden})');
  assert.ok(Math.abs(disclosure.title-before)<2,'manual disclosure must hold its title, not follow expanded content');
  assert.ok(disclosure.gap>400);assert.equal(disclosure.jump,true);
  await new Promise(resolve=>setTimeout(resolve,1700));
  await js(`const late=document.createElement('div');late.style.height='180px';studyTitle.before(late);`);await settle();
  const lateLayout = await js(`({before:${before},title:studyTitle.getBoundingClientRect().top,viewport:t.getBoundingClientRect().toJSON(),top:t.scrollTop,anchor:scrollTest.controller().anchor?{offset:scrollTest.controller().anchor.offset,node:scrollTest.controller().anchor.node.tagName}:null})`);
  assert.ok(Math.abs(lateLayout.title-before)<2,'layout arriving after 1500ms must retain the visible reading title: '+JSON.stringify(lateLayout));
  await js('document.getElementById("btn-new-messages").click()');await settle();
  assert.ok(Math.abs(await js('t.scrollHeight-t.clientHeight-t.scrollTop'))<2);
  await js(`(async()=>{
    window.memberStudy={task:{id:'member-study',parent_id:'leader',project_id:'A',assigned_employee_id:'bot',status:'running',title:'Member reading study',description:'Historical brief.',acceptance:'Keep readable nodes stable'},todos:[{content:'First check',status:'pending'}],reply:Array.from({length:24},(_,i)=>'Historical paragraph '+i+'. '+'Readable text. '.repeat(20)).join('\\n\\n')};
    const s=memberStudy;s.w=new BotsTeamWorkbench({project:()=>({id:'A'}),language:()=> 'en',task:()=>s.task,employee:()=>({id:'bot',name:'Study Bot',role:'frontend'}),todos:()=>s.todos,reply:()=>s.reply});
    s.w.projectID='A';s.w.localize();await s.w.inspectMember(s.task.id);s.root=s.w.memberView.root;s.trace=s.w.memberView.trace;s.fold=s.root.querySelector('.member-fold-reply');s.summary=s.fold.querySelector('summary');s.summary.focus();
  })()`);
  await key('Enter',13);await settle();
  assert.equal(await js('memberStudy.fold.open'),true,'native Enter opens the disclosure');
  await js(`(()=>{const s=memberStudy;s.p=s.fold.querySelector('p');const range=document.createRange();range.selectNodeContents(s.p);const selection=getSelection();selection.removeAllRanges();selection.addRange(range);s.selected=selection.toString();s.y=s.p.getBoundingClientRect().top;})()`);await settle();
  assert.equal(await js('memberStudy.w.memberScroll.state.bottom'),false);
  const mainTop = await js('t.scrollTop');
  await js(`(async()=>{const s=memberStudy;s.task.status='completed';s.todos=[{content:'First check',status:'completed'},{content:'Second check',status:'pending'}];s.reply+='\\n\\nNew final tail.';await s.w.renderMember(s.task.id);})()`);await settle();
  const member = await js(`(()=>{const s=memberStudy;return {root:s.root===s.w.memberView.root,trace:s.trace===s.w.memberView.trace,summary:s.summary===s.root.querySelector('.member-fold-reply summary'),paragraph:s.p===s.root.querySelector('.member-fold-reply p'),focus:document.activeElement===s.summary,selection:getSelection().toString()===s.selected,open:s.fold.open,shift:Math.abs(s.p.getBoundingClientRect().top-s.y),jump:!document.getElementById('btn-member-latest').hidden,following:s.w.memberScroll.state.bottom};})()`);
  for (const property of ['root','trace','summary','paragraph','focus','selection','open','jump']) assert.equal(member[property],true,'member '+property);
  assert.equal(member.following,false);assert.ok(member.shift<2,'selected historical paragraph stays visible after status/todo/reply update: '+JSON.stringify(member));
  await js(`getSelection().removeAllRanges();document.getElementById('btn-member-latest').focus();`);await key('Enter',13);await settle();
  assert.equal(await js('memberStudy.w.memberScroll.state.bottom'),true,'right-pane latest is keyboard operable');
  assert.ok(Math.abs(await js(`(()=>{const p=document.getElementById('workbench-pane-member');return p.scrollHeight-p.clientHeight-p.scrollTop;})()`))<2);
  assert.equal(await js('t.scrollTop'),mainTop,'member navigation does not change the main viewport');
  await js(`memberStudy.w.memberScroll.destroy();document.getElementById('files-drawer').classList.remove('open');`);
  return {unchangedWrites:unchanged,streamed,markdown,disclosureHeld:true,lateLayoutHeld:true,member};
};
