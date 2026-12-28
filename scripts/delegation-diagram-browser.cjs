// Opt-in, offline Chromium check. No app server, real DB, API, or model calls.
// PI_SCRATCH_DIR=/absolute/temp node scripts/delegation-diagram-browser.cjs
const fs = require('node:fs'), path = require('node:path'), assert = require('node:assert/strict');
const {pathToFileURL} = require('node:url');
const scratch = process.env.PI_SCRATCH_DIR;
if (!scratch || !path.isAbsolute(scratch)) throw new Error('Set PI_SCRATCH_DIR to an absolute scratch directory');
const output = path.join(scratch, 'botsteam-memory-scroll', 'delegation-diagram');
fs.mkdirSync(output, {recursive:true});
if (!process.versions.electron) {
  const result = require('node:child_process').spawnSync(require('electron'), [__filename], {stdio:'inherit', env:{...process.env, ELECTRON_RUN_AS_NODE:''}});
  process.exit(result.status ?? 1);
}
const {app, BrowserWindow, session} = require('electron');
app.setPath('userData', path.join(output, 'isolated-user-data'));
app.setPath('sessionData', path.join(output, 'isolated-session'));
app.commandLine.appendSwitch('disable-background-networking');
const web = path.resolve(__dirname, '../web');
const asset = file => pathToFileURL(path.join(web,file)).href;
const html = `<!doctype html><html lang="zh-CN" data-theme="dark"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline' file:; script-src 'unsafe-inline' file:; img-src data: file:; font-src file:; connect-src 'none'">
<link rel="stylesheet" href="${asset('style.css')}"><link rel="stylesheet" href="${asset('team-block.css')}"><link rel="stylesheet" href="${asset('long-conversation.css')}">
<link rel="stylesheet" href="${asset('transcript.css')}">
<style>body{margin:0;padding:34px 24px;background:var(--bg-canvas);color:var(--text-main);font:14px/1.6 var(--font-sans)}main{max-width:760px;margin:auto}.fixture-kicker{font-size:10px;letter-spacing:.15em;color:var(--text-dim);margin-bottom:7px}h1{font-size:19px;font-weight:550;margin:0 0 5px}.fixture-description{font-size:12px;color:var(--text-muted);margin-bottom:24px}.team-chat-avatar{align-items:center;justify-content:center;border:1px solid var(--border-medium);border-radius:8px;font-size:10px;color:var(--text-muted)}@media(max-width:480px){body{padding:22px 14px}.fixture-description{margin-bottom:16px}}</style></head><body><main><div class="fixture-kicker">BOTSTEAM / OFFLINE DESIGN FIXTURE</div><h1>让协作路径清晰可见</h1><div class="fixture-description">任务结构与团队发言共用一个对话；图中仅展示已派任务。</div><div id="mount"></div></main>
${['vendor/marked.umd.js','markdown-dom.js','file-actions.js','workbench.js','messages.js'].map(file=>`<script src="${asset(file)}"></script>`).join('')}
<script src="${asset('appearance.js')}"></script><script src="${asset('activity.js')}"></script><script src="${asset('dom.js')}"></script><script src="${asset('pipeline.js')}"></script><script src="${asset('team-block.js')}"></script>
<script>
window.calls={focus:[],stop:[]};
window.names={leader:'Leader',designer:'Designer',backend:'Backend',reviewer:'Reviewer'};
window.tasks=[
{id:'root',assigned_employee_id:'leader',title:'优化团队协作体验',status:'pending',phase:'waiting_children'},
{id:'design',parent_id:'root',assigned_employee_id:'designer',title:'设计精致的委派结构图与交互',status:'running'},
{id:'api',parent_id:'root',assigned_employee_id:'backend',title:'完成数据接口与事件订阅',status:'completed',result_summary:'已完成接口与事件订阅，定向测试通过。'},
{id:'review',parent_id:'root',assigned_employee_id:'reviewer',kind:'review',title:'核验键盘操作、状态一致性与窄屏布局',status:'pending',phase:'waiting_dependency',dependency_task_ids:['design','api']}];
window.plan={tasks:tasks.slice(1).map(task=>({key:task.id,task_id:task.id,assigned_employee_id:task.assigned_employee_id,title:task.title,kind:task.kind,depends_on:task.dependency_task_ids||[]})).concat([{key:'unassigned',title:'Never dispatched — must not appear in diagram'}])};
const ago=ms=>new Date(Date.now()-ms).toISOString();
window.runs={design:{text:'线路层级已经确定，正在检查深浅色、键盘焦点与窄屏滚动。',tools:new Map(),lastStream:'text',time:ago(134000),lastAt:ago(2000),toolCalls:new Set(['a','b','c','d','e','f','g']),usage:{input:5200,output:3100,cacheRead:41000,cacheWrite:1800,final:false},speed:{output:3100,duration:62000,calls:6,partial:false}},
 api:{text:'',tools:new Map(),time:ago(260000),endedAt:ago(71000),lastAt:ago(71000),terminal:true,toolCalls:new Set(['a','b','c','d','e','f','g','h','i','j','k']),usage:{input:9100,output:7400,cacheRead:126000,cacheWrite:4100,final:true},speed:{output:7400,duration:88000,calls:14,partial:false}}};
window.todos={design:[{content:'整理交互',status:'completed'},{content:'标注依赖',status:'completed'},{content:'核对明暗主题下的键盘焦点',status:'in_progress'},{content:'检查窄屏下的任务连线',status:'pending'},{content:'验证缩放',status:'pending'}]};
window.roles={leader:'leader',designer:'frontend',backend:'backend_senior',reviewer:'reviewer'};
window.block=new BotsTeamTeamBlock.UI({employee:id=>({id,role:roles[id]}),name:emp=>names[emp.id]||emp.id,avatar:(el,emp,size)=>{el.replaceChildren();BotsTeamAppearance.mountAvatar(el,roles[emp.id]||'architect',size)},runs:id=>runs[id]?[runs[id]]:[],todos:id=>todos[id],focus:id=>calls.focus.push(id),interrupt:(root,emp)=>calls.stop.push([root,emp]),interrupting:()=>false});
window.root=block.create();document.getElementById('mount').append(root);
window.draw=(english=false)=>block.update(root,{plan,tasksByID:new Map(tasks.map(task=>[task.id,task])),rootID:'root',latest:true,english});draw();
window.graph=root._structure;
</script></body></html>`;
const fixture = path.join(output,'fixture.html'); fs.writeFileSync(fixture,html);
const delay = ms => new Promise(resolve=>setTimeout(resolve,ms));
app.whenReady().then(async()=>{
  const isolated = session.fromPartition('delegation-design-offline');
  const blocked = [];
  isolated.webRequest.onBeforeRequest((details,callback)=>{const allowed = /^(file|data):/.test(details.url);if(!allowed)blocked.push(details.url);callback({cancel:!allowed});});
  const window = new BrowserWindow({show:false,width:1040,height:860,webPreferences:{session:isolated,contextIsolation:true,nodeIntegration:false,sandbox:true,backgroundThrottling:false}});
  const errors=[];window.webContents.on('console-message',(_event,...args)=>{const info=args[0];if(typeof info==='object'&&info.level==='error')errors.push(info.message);});
  const js = code=>window.webContents.executeJavaScript(code,true);
  window.webContents.debugger.attach('1.3');
  const key = async key=>{window.webContents.focus();const code=key==='Enter'?13:9,data={key,code:key,windowsVirtualKeyCode:code,nativeVirtualKeyCode:code};for(const type of ['keyDown','keyUp'])await window.webContents.debugger.sendCommand('Input.dispatchKeyEvent',{type,...data,...(type==='keyDown'&&key==='Enter'?{text:'\r',unmodifiedText:'\r'}:{})});await delay(60);};
  const screenshot = async name=>{await delay(180);fs.writeFileSync(path.join(output,name+'.png'),(await window.webContents.capturePage()).toPNG());};
  const visual = ()=>js(`(()=>{
    const canvas=document.createElement('canvas'),ctx=canvas.getContext('2d');
    const luminance=color=>{ctx.fillStyle=color;ctx.fillRect(0,0,1,1);const rgb=[...ctx.getImageData(0,0,1,1).data].slice(0,3).map(v=>{v/=255;return v<=.04045?v/12.92:((v+.055)/1.055)**2.4});return rgb[0]*.2126+rgb[1]*.7152+rgb[2]*.0722};
    const contrasts=[],overflows=[];for(const item of graph.items.values()){
      const bounds=item.button.getBoundingClientRect(),bg=luminance(getComputedStyle(item.button).backgroundColor);
      for(const part of [item.name,item.title,item.status]){const fg=luminance(getComputedStyle(part).color);contrasts.push((Math.max(bg,fg)+.05)/(Math.min(bg,fg)+.05));const rect=part.getBoundingClientRect();if(rect.bottom>bounds.bottom||rect.right>bounds.right)overflows.push(item.button.dataset.taskId);}
      for(const part of [item.clock,item.strip,...item.strip.children].filter(part=>part.checkVisibility())){const rect=part.getBoundingClientRect();if(rect.bottom>bounds.bottom+.5||rect.right>bounds.right+.5||rect.left<bounds.left-.5||part.scrollWidth>part.clientWidth+1)overflows.push(item.button.dataset.taskId+':telemetry');}
    }
    return {minTextContrast:Math.min(...contrasts),overflows,dashed:getComputedStyle(graph.svg.querySelector('.is-delegation .team-structure-edge')).strokeDasharray,solid:getComputedStyle(graph.svg.querySelector('.is-dependency .team-structure-edge')).strokeDasharray};
  })()`);
  const results={};
  const routes = ()=>js(`[...graph.paths.values()].map(item=>({from:item.edge.from,to:item.edge.to,state:item.group.getAttribute('data-state'),color:getComputedStyle(item.group).stroke,width:getComputedStyle(item.group).strokeWidth,animation:getComputedStyle(item.path).animationName,flow:getComputedStyle(item.flow).animationName,flowShown:getComputedStyle(item.flow).display!=='none',reason:item.title.textContent}))`);
  const route = (rows,from,to)=>rows.find(row=>row.from===from&&row.to===to);
  try {
    await window.loadFile(fixture);await delay(150);assert.equal(await js('graph.scroll.hidden'),false,'the graph opens by default');assert.equal(await js('graph.el.dataset.motion'),undefined);
    results.initial=await js(`({nodes:graph.items.size,edges:graph.paths.size,count:graph.count.textContent,bodyWidth:document.body.scrollWidth,viewport:innerWidth,diagram:graph.el.getBoundingClientRect().toJSON(),stopCount:[...root.querySelectorAll('.team-chat-stop')].filter(n=>!n.hidden).length})`);
    assert.equal(results.initial.nodes,4);assert.equal(results.initial.edges,4);assert.equal(results.initial.count,'3 项');assert.equal(results.initial.stopCount,2);
    assert.ok(results.initial.bodyWidth<=results.initial.viewport);
    results.darkVisual=await visual();assert.ok(results.darkVisual.minTextContrast>=4.5);assert.deepEqual(results.darkVisual.overflows,[]);
    assert.equal(results.darkVisual.dashed,'none');assert.equal(results.darkVisual.solid,'none');await screenshot('dark-desktop');
    await js(`window.workRow=root._refs.links.get('design');workRow.focus();window.located=[];block.o.locate=id=>located.push(id);tasks[3].phase='waiting_input';draw();`);
    assert.deepEqual(await js(`[document.activeElement===workRow,workRow.what.textContent,workRow.next.textContent,workRow.impact.hidden,root._refs.attention.firstElementChild===root._refs.links.get('review')]`),[true,'核对明暗主题下的键盘焦点','待办 2 项 · 检查窄屏下的任务连线',true,true]);
    await key('Enter');assert.deepEqual(await js('located'),['design']);assert.deepEqual(await js('calls.stop'),[]);
    await js(`document.activeElement.blur();tasks[3].phase='waiting_dependency';draw();`);
    assert.equal(await js(`workRow.impact.textContent`),'1 项在等');
    results.darkRoutes=await routes();assert.equal(route(results.darkRoutes,'root','design').state,'active');assert.equal(route(results.darkRoutes,'root','api').state,'idle');assert.notEqual(route(results.darkRoutes,'root','design').color,route(results.darkRoutes,'root','api').color);
    assert.equal(route(results.darkRoutes,'design','review').state,'active');assert.match(route(results.darkRoutes,'design','review').reason,/下游尚未启动/);
    // Only live routes move; the working node is the one wearing the travelling border.
    for(const row of results.darkRoutes){assert.equal(row.flowShown,row.state==='active');assert.equal(row.flow,row.state==='active'?'team-structure-flow':'none');}
    results.emphasis=await js(`({signal:graph.signal.textContent,tone:graph.el.dataset.tone,rings:[...graph.items].filter(([,item])=>getComputedStyle(item.button.querySelector('.team-structure-ring')).display!=='none').map(([id])=>id),fits:graph.scroll.scrollWidth<=graph.scroll.clientWidth,hub:graph.items.get('root').button.getBoundingClientRect().width})`);
    assert.equal(results.emphasis.signal,'Designer 执行中');assert.equal(results.emphasis.tone,'running');assert.deepEqual(results.emphasis.rings,['design']);assert.equal(results.emphasis.fits,true);assert.equal(results.emphasis.hub,100);
    // GPU budget: no per-frame filters, glow only on live routes, the spinning ring covers the card without a 280% layer, and loops pause off screen.
    results.gpu=await js(`(()=>{const items=[...graph.paths.values()],btn=graph.items.get('design').button,ring=getComputedStyle(btn.querySelector('.team-structure-ring'),'::before'),r=btn.getBoundingClientRect();return {filters:items.map(item=>getComputedStyle(item.group).filter),halo:items.map(item=>[item.group.getAttribute('data-state'),getComputedStyle(item.halo).display!=='none']),ring:parseFloat(ring.width),diagonal:Math.hypot(r.width,r.height),cardWidth:r.width,timing:getComputedStyle(items.find(item=>item.group.getAttribute('data-state')==='active').flow).animationTimingFunction}})()`);
    assert.ok(results.gpu.filters.every(value=>value==='none'));for(const [state,shown] of results.gpu.halo)assert.equal(shown,state==='active');
    assert.ok(results.gpu.ring>=results.gpu.diagonal&&results.gpu.ring<results.gpu.cardWidth*1.6,JSON.stringify(results.gpu));assert.match(results.gpu.timing,/^steps\(45/);
    await js(`window.gpuSpacer=document.createElement('div');gpuSpacer.style.height='4000px';document.body.append(gpuSpacer);scrollTo(0,document.body.scrollHeight);`);await delay(250);
    results.gpu.offscreen=await js(`({flag:graph.el.dataset.offscreen,flow:getComputedStyle([...graph.paths.values()].find(item=>item.group.getAttribute('data-state')==='active').flow).animationPlayState,ring:getComputedStyle(graph.items.get('design').button.querySelector('.team-structure-ring'),'::before').animationPlayState,scan:getComputedStyle(graph.el,'::after').animationPlayState})`);
    assert.deepEqual(results.gpu.offscreen,{flag:'true',flow:'paused',ring:'paused',scan:'paused'});
    await js(`gpuSpacer.remove();scrollTo(0,0);`);await delay(250);assert.equal(await js('graph.el.dataset.offscreen'),'false');assert.equal(await js(`getComputedStyle(graph.items.get('design').button.querySelector('.team-structure-ring'),'::before').animationPlayState`),'running');
    await js(`document.documentElement.dataset.theme='light';`);results.lightVisual=await visual();assert.ok(results.lightVisual.minTextContrast>=4.5);assert.deepEqual(results.lightVisual.overflows,[]);await screenshot('light-desktop');
    results.lightRoutes=await routes();assert.notEqual(route(results.lightRoutes,'root','design').color,route(results.lightRoutes,'root','api').color);assert.ok(results.lightRoutes.every(row=>row.animation==='none'));
    // Real keyboard events, not invoking the listeners directly.
    await js(`graph.toggle.focus()`);await key('Enter');assert.equal(await js('graph.scroll.hidden'),true);
    await key('Enter');assert.equal(await js('graph.scroll.hidden'),false);
    await key('Tab');assert.equal(await js('document.activeElement===graph.scroll'),true);
    await key('Tab');assert.equal(await js("document.activeElement===graph.items.get('root').button"),true);
    await key('Tab');assert.equal(await js("document.activeElement===graph.items.get('design').button"),true);
    await key('Enter');assert.deepEqual(await js('calls.focus'),['design']);assert.deepEqual(await js('calls.stop'),[]);
    await js(`window.oldButton=graph.items.get('design').button;window.oldEdges=[...graph.paths.values()].map(v=>v.path);window.oldPosition=[oldButton.style.left,oldButton.style.top];window.oldStatus=graph.items.get('design').status;`);
    for(let i=0;i<10;i++)await js(`runs.design.text+=' More streamed text.';draw();`);
    await js(`tasks[1].status='completed';draw();`);
    results.stability=await js(`({identity:oldButton===graph.items.get('design').button,focus:document.activeElement===oldButton,statusIdentity:oldStatus===graph.items.get('design').status,edges:oldEdges.every((p,i)=>p===[...graph.paths.values()][i].path),position:JSON.stringify(oldPosition)===JSON.stringify([oldButton.style.left,oldButton.style.top]),status:oldButton.dataset.state})`);
    for(const property of ['identity','focus','statusIdentity','edges','position'])assert.equal(results.stability[property],true,property);
    assert.equal(results.stability.status,'done');
    await js(`document.activeElement.blur();`);await delay(360);results.completedRoutes=await routes(); // focus highlight fades back to the idle colourassert.equal(route(results.completedRoutes,'root','design').state,'idle');assert.equal(route(results.completedRoutes,'design','review').state,'idle');assert.equal(route(results.completedRoutes,'root','design').color,route(results.completedRoutes,'root','api').color);
    await js(`tasks[1].status='running';tasks[1].phase='waiting_approval';draw();document.activeElement.blur();`);await screenshot('light-attention');
    results.attentionRoutes=await routes();assert.equal(route(results.attentionRoutes,'root','design').state,'attention');assert.equal(route(results.attentionRoutes,'design','review').state,'attention');assert.notEqual(route(results.attentionRoutes,'root','design').color,route(results.lightRoutes,'root','design').color);
    await js(`tasks[1].status='failed';tasks[1].phase='';draw();`);await delay(180);results.failedRoutes=await routes();assert.equal(route(results.failedRoutes,'root','design').state,'failed');assert.equal(route(results.failedRoutes,'design','review').state,'failed');
    await js(`graph.items.get('design').button.focus();`);await delay(180);results.focusedFailureRoutes=await routes();assert.equal(route(results.focusedFailureRoutes,'root','design').color,route(results.failedRoutes,'root','design').color);await screenshot('light-failed');
    await js(`document.activeElement.blur();tasks[1].status='running';tasks[1].phase='waiting_approval';draw();`);
    await js(`tasks[1].phase='';runs.design.text='线路层级已经确定，正在检查深浅色、键盘焦点与窄屏滚动。';draw();`);
    window.setContentSize(390,844);await delay(150);await js('graph.reflow()');
    results.narrow=await js(`({bodyWidth:document.body.scrollWidth,viewport:innerWidth,scrollWidth:graph.scroll.scrollWidth,clientWidth:graph.scroll.clientWidth,rows:['root','design','api','review'].map(id=>graph.items.get(id).button.getBoundingClientRect().top),reviewPath:[...graph.paths.values()].find(item=>item.edge.from==='design'&&item.edge.to==='review').path.getAttribute('d'),stopVisible:[...root.querySelectorAll('.team-chat-stop')].filter(n=>!n.hidden).every(n=>{const r=n.getBoundingClientRect();return r.width>=60&&r.height>=32&&r.right<=innerWidth&&n.textContent==='■ 停止'})})`);
    assert.ok(results.narrow.bodyWidth<=results.narrow.viewport);assert.ok(results.narrow.scrollWidth<=results.narrow.clientWidth);{const [hub,design,api,review]=results.narrow.rows;assert.equal(design,api,'siblings share a row');assert.ok(hub<design&&design<review,'lanes flow top to bottom');assert.match(results.narrow.reviewPath,/^M[\d.]+,[\d.]+ C/,'adjacent lanes curve straight down');}assert.equal(results.narrow.stopVisible,true);assert.equal(await js('graph.el.dataset.axis'),'vertical');
    await js(`scrollTo(0,0)`);
    assert.ok(await js(`[...root.querySelectorAll('.team-attention-link')].every(row=>row.scrollWidth<=row.clientWidth+1&&row.getBoundingClientRect().right<=innerWidth)`));
    await screenshot('light-narrow');
    await js(`graph.toggle.focus()`);await key('Tab');await key('Tab');await key('Tab');
    results.narrowKeyboard=await js(`({focus:document.activeElement.dataset.taskId,scrollLeft:graph.scroll.scrollLeft,outline:getComputedStyle(document.activeElement).outlineStyle})`);
    assert.equal(results.narrowKeyboard.focus,'design');assert.equal(results.narrowKeyboard.scrollLeft,0);assert.equal(results.narrowKeyboard.outline,'solid');
    await screenshot('light-narrow-focus');
    await js(`graph.scroll.scrollTop=20;window.keptScroll=[graph.scroll.scrollLeft,graph.scroll.scrollTop];draw();`);
    assert.equal(await js(`JSON.stringify(keptScroll)===JSON.stringify([graph.scroll.scrollLeft,graph.scroll.scrollTop])`),true);
    await js(`graph.toggle.focus()`);await key('Enter');await screenshot('light-narrow-collapsed');
    assert.equal(await js(`root.querySelector('.team-chat-stop:not([hidden])').getBoundingClientRect().width>=32`),true);
    await js(`root.querySelector('.team-chat-stop:not([hidden])').focus()`);await key('Enter');assert.deepEqual(await js('calls.stop'),[['root','designer']]);
    await window.webContents.debugger.sendCommand('Emulation.setEmulatedMedia',{features:[{name:'prefers-reduced-motion',value:'reduce'}]});
    results.reducedMotion=await js(`({matches:matchMedia('(prefers-reduced-motion: reduce)').matches,node:getComputedStyle(graph.items.get('design').button).transitionDuration,route:getComputedStyle([...graph.paths.values()][0].group).transitionDuration,chevron:getComputedStyle(graph.toggle.querySelector('.team-structure-chevron')).transitionDuration,animation:getComputedStyle(root.querySelector('.team-chat-status'),'::before').animationName,ring:getComputedStyle(graph.items.get('design').button.querySelector('.team-structure-ring'),'::before').animationName,flows:[...graph.paths.values()].filter(item=>getComputedStyle(item.flow).display!=='none').length})`);
    assert.equal(results.reducedMotion.matches,true);assert.equal(results.reducedMotion.node,'0s');assert.equal(results.reducedMotion.route,'0s');assert.equal(results.reducedMotion.chevron,'0s');assert.equal(results.reducedMotion.animation,'none');assert.equal(results.reducedMotion.ring,'none');assert.equal(results.reducedMotion.flows,0);
    // English, dynamic task arrival and a tall graph do not break the narrow page.
    await js(`document.activeElement.blur();graph.open=true;plan.tasks=plan.tasks.filter(work=>work.task_id);window.arrivalButton=graph.items.get('design').button;for(let i=0;i<6;i++){const id='extra-'+i;tasks.push({id,parent_id:'root',assigned_employee_id:'backend',title:'Follow-up task '+i,status:'pending'});plan.tasks.push({key:id,task_id:id,assigned_employee_id:'backend',title:'Follow-up task '+i});}draw(true);`);
    results.arrival=await js(`({nodes:graph.items.size,count:graph.count.textContent,identity:arrivalButton===graph.items.get('design').button,bodyWidth:document.body.scrollWidth,viewport:innerWidth,verticalOverflow:graph.scroll.scrollHeight>graph.scroll.clientHeight})`);
    assert.equal(results.arrival.nodes,10);assert.equal(results.arrival.count,'9 tasks');assert.equal(results.arrival.identity,true);assert.ok(results.arrival.bodyWidth<=results.arrival.viewport);assert.equal(results.arrival.verticalOverflow,false);
    await screenshot('light-narrow-english-many-tasks');
    await js(`root._refs.moreWork.focus()`);await key('Enter');
    assert.equal(await js(`root.querySelectorAll('.team-attention-link:not([hidden])').length`),8);
    await key('Enter');assert.equal(await js(`root.querySelectorAll('.team-attention-link:not([hidden])').length`),4);
    await js(`window.msg=new BotsTeamMessageProjection();window.trace=new BotsTeamActivity.Projection();window.side=document.createElement('aside');side.className='member-transcript';document.body.append(side);
      window.report='报告已生成。所有路径已核对。\\n\\n[测试包](./out/check.zip)';window.fileCalls=[];
      block.o.markdownOptions=()=>({root:'/fixture',download:path=>fileCalls.push(path)});
      block.o.runs=id=>[...msg.state(id).runs.values()];window.seq=0;window.add=(type,payload)=>{const event={task_id:'design',run_id:'r',id:++seq,created_at:new Date(1700000000000+seq*1000).toISOString(),type,payload:typeof payload==='string'?payload:JSON.stringify(payload)};msg.ingest(event);trace.ingest(event)};
      window.show=()=>{draw();trace.renderTask(side,'design',{status:tasks[1].status});};
      add('assistant_message_start',{index:1});add('text_delta','我先逐项');add('text_delta','核对。');add('assistant_message_end',{index:1});
      add('tool_execution_start',{toolName:'read',toolCallId:'read1'});add('tool_execution_end',{toolName:'read',toolCallId:'read1'});
      add('assistant_message_start',{index:2});add('text_delta','已找到缺失的校验。');add('assistant_message_end',{index:2});show();
      window.bubble=()=>root.querySelector('.team-chat-message[data-task-id="design"]');window.parts=el=>[...el.querySelectorAll('.transcript-speech-body')].filter(n=>n.checkVisibility()).map(n=>n.innerText.trim());void 0;`);
    await delay(550); const milestones=['我先逐项核对。','已找到缺失的校验。'];
    assert.deepEqual(await js('parts(bubble())'),milestones);assert.deepEqual(await js('parts(side)'),milestones);
    await js(`add('assistant_message_start',{index:3});add('assistant_message_end',{index:3});add('task_completed',{reply:report,summary:'短记录'});tasks[1].status='completed';show();bubble().scrollIntoView();`);
    results.memberSpeech=await js('parts(bubble())');assert.deepEqual(results.memberSpeech,[...milestones,'报告已生成。']);assert.deepEqual(await js('parts(side)'),milestones);
    assert.equal(await js('bubble().querySelector("[data-artifact-path]")'),null);await screenshot('member-compact');
    await js(`bubble().querySelector('.team-chat-expand').focus()`);await key('Enter');
    assert.match(await js('parts(bubble()).at(-1)'),/所有路径已核对。/);await js(`bubble().querySelector('[data-artifact-path="out/check.zip"]').click()`);assert.deepEqual(await js('fileCalls'),['out/check.zip']);
    await screenshot('member-expanded');await js(`bubble().querySelector('.team-chat-expand').click()`);assert.deepEqual(await js('parts(bubble())'),results.memberSpeech);
    window.webContents.debugger.detach();
    results.blockedRequests=blocked;results.consoleErrors=errors;assert.deepEqual(errors,[]);assert.deepEqual(blocked,[]);
    fs.writeFileSync(path.join(output,'results.json'),JSON.stringify(results,null,2)+'\n');console.log(JSON.stringify({ok:true,output,...results},null,2));
    window.destroy();app.quit();
  } catch(error) { console.error(error);try{await screenshot('failure');fs.writeFileSync(path.join(output,'failure.json'),JSON.stringify({results,error:String(error)},null,2));}catch{}window.destroy();app.exit(1); }
});
