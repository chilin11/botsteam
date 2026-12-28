const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const assert = require('node:assert/strict');
const {test} = require('node:test');
const descendants = el => el.children.flatMap(c => [c, ...descendants(c)]);
class Element {
  constructor(tag='div') { this.tagName=tag; this.children=[]; this._text=''; this.attributes={}; this.dataset={}; this.listeners={}; const set=new Set(); this.classList={add:x=>set.add(x),toggle:(x,on)=>on?set.add(x):set.delete(x),contains:x=>set.has(x)}; }
  set textContent(value) {this._text=String(value);this.children=[];}
  get textContent() {return this._text+this.children.map(c=>c.textContent).join('');}
  appendChild(child) {child.parent=this;this.children.push(child);return child;}
  append(...children) {children.forEach(c=>this.appendChild(c));}
  replaceChildren(...children) {this.children=[];this._text='';this.append(...children);}
  setAttribute(key,value) {this.attributes[key]=value;}
  addEventListener(key,fn) {this.listeners[key]=fn;}
  querySelectorAll(selector) {return descendants(this).filter(el=>selector==='input:checked'?el.tagName==='input'&&el.checked:el.tagName===selector);}
  remove() {this.parent.children=this.parent.children.filter(c=>c!==this);}
  after(child) {const list=this.parent.children;list.splice(list.indexOf(this)+1,0,child);child.parent=this.parent;}
  insertBefore(child,before) { if(child.parent)child.parent.children=child.parent.children.filter(node=>node!==child);const index=this.children.indexOf(before);this.children.splice(index<0?this.children.length:index,0,child);child.parent=this;return child; }
}
const response = (data,ok=true)=>({ok,json:async()=>data});
function fixture() {
  const elements=new Map(), requests=[], notices=[];let project={id:'A',root_path:'/work/A'}, language='en',confirm=true,api=async()=>response({capabilities:[],url:'/preview/A/token/index.html'});
  const document={createElement:tag=>new Element(tag),getElementById:id=>{if(!elements.has(id)) elements.set(id,new Element());return elements.get(id);}};
  const context={window:{},document,confirm:()=>confirm,setTimeout,clearTimeout};vm.createContext(context);
  for(const file of ['dom.js','i18n.js','vendor/marked.umd.js','remote.js','memory-labels.js','memory-bar.js','activity.js','markdown-dom.js','chat-scroll.js','member-history.js','file-actions.js','workbench.js','messages.js','permissions.js']) vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),context);
  const options={project:()=>project,language:()=>language,api:(url,options)=>{requests.push({url,options});return api(url,options);},notice:(...args)=>notices.push(args),openFile:async p=>notices.push(['source',p]),refreshFiles:()=>{}};
  return {document,context,options,requests,notices,el:id=>document.getElementById(id),setProject:p=>{project=p;},setLanguage:l=>{language=l;},setAPI:fn=>{api=fn;},setConfirm:v=>{confirm=v;},workbench:()=>new context.window.BotsTeamWorkbench(options),permissions:()=>{const p=new context.window.BotsTeamPermissions(options);p.init();return p;}};
}

test('project file links reject traversal, protocols, query and foreign roots',()=>{
  const f=fixture(),local=f.context.window.BotsTeamMessages.localPath;
  for(const raw of ['../x','%2e%2e/x','https://x/a','javascript:alert(1)','/work/AB/x','a?token=x','a\\b','a%00b']) assert.equal(local(raw,'/work/A'),null,raw);
  assert.equal(local('/work/A/assets/a.svg','/work/A'),'assets/a.svg');assert.equal(local('./index.html#top'),'index.html');
});
test('file:// links to files inside the project root resolve like absolute paths',()=>{
  const f=fixture(),local=f.context.window.BotsTeamMessages.localPath;
  assert.equal(local('file:///work/A/out/a%20b.apk','/work/A'),'out/a b.apk');
  assert.equal(local('FILE://localhost/work/A/out/app.apk','/work/A'),'out/app.apk');
  assert.equal(local('file:///C:/Users/me/proj/dist/app.apk','C:\\Users\\me\\proj'),'dist/app.apk');
  for(const raw of ['file:///etc/passwd','file://host/work/A/a.apk','file:///work/AB/a.apk','file:///work/A/../x.apk']) assert.equal(local(raw,'/work/A'),null,raw);
});
test('chat links to indexed extensionless files with Windows and POSIX separators',()=>{
  const {context}=fixture(), {render}=context.window.BotsTeamMessages;
  const files=new Set(['src/Makefile','outside/Makefile']);
  const links=(root,raw)=>{
    const el=new Element();
    render(el,raw,{root,files,open(){}});
    return descendants(el).filter(child=>child.className?.includes('message-file-link')).map(child=>child.dataset.artifactPath);
  };
  const tests=[['C:\\work','src\\Makefile',true],['C:\\work','C:\\work\\src\\Makefile:12:2',true],
    ['C:\\work','src/Makefile',true],['\\\\nas\\work','\\\\nas\\work\\src\\Makefile',true],
    ['/work','src/Makefile',true],['/work','src\\Makefile',false],['C:\\work','..\\outside\\Makefile',false],
    ['C:\\work','D:\\work\\src\\Makefile',false],['C:\\work','src\\Unknown',false]];
  for(const [root,raw,valid] of tests){
    const expected=valid?['src/Makefile']:[];
    assert.deepEqual(links(root,'`'+raw+'`'),expected,raw);
    // A literal UNC prefix belongs in a code span: in plain Markdown, two
    // leading backslashes are an escape for one backslash.
    if(!raw.startsWith('\\\\')) assert.deepEqual(links(root,raw),expected,raw);
  }
});
test('safe Markdown keeps file buttons and native web links; left-click remains in-app and right-click is explicit', () => {
  const f = fixture(), container = new Element(), opens = [], webUrls = [], menus = [];
  f.context.window.BotsTeamMessages.render(container, '<img src=x onerror=alert(1)>\n[page](./index.html)\n[missing](gone.html)\n[external](https://x)\n```html\n<script>bad()</script>\n```',
    { root: '/work/A', files: new Set(['index.html']), open: p => opens.push(p), openUrl: u => webUrls.push(u), openUrlMenu:u=>menus.push(u) });
  assert.equal(descendants(container).some(el => ['img', 'script'].includes(el.tagName)), false);
  const buttons = descendants(container).filter(el => el.tagName === 'button' && /message-file-link/.test(el.className)),links=descendants(container).filter(el=>el.tagName==='a');
  assert.equal(buttons.length, 2);assert.equal(links.length,1);buttons[0].listeners.click();assert.deepEqual(opens, ['index.html']);assert.match(buttons[1].className, /is-missing/);
  let prevented=0;links[0].listeners.click({preventDefault(){prevented++;}});assert.deepEqual(webUrls,['https://x']);assert.equal(prevented,1);assert.equal(links[0].href,'https://x');
  assert.deepEqual(menus,[]);links[0].listeners.contextmenu({preventDefault(){prevented++;}});assert.deepEqual(menus,['https://x']);assert.equal(webUrls.length,1,'right click never opens the workbench');assert.equal(prevented,2);
});
test('preview project switch rejects a late capability URL',async()=>{
  const f=fixture(),w=f.workbench();w.reset(f.options.project());let finish;f.setAPI(()=>new Promise(resolve=>{finish=resolve;}));
  const pending=w.previewFile('index.html');f.setProject({id:'B',root_path:'/work/B'});w.reset(f.options.project());finish(response({url:'/preview/A/token/index.html'}));await pending;
  assert.equal(w.previewPath,'');assert.equal(f.el('preview-frame').src,'about:blank');
});
test('deleted preview clears address and missing artifacts never invent a preview',async()=>{
  const f=fixture(),w=f.workbench();w.reset(f.options.project());await w.previewFile('index.html');w.setFiles([]);
  assert.equal(w.previewPath,'');assert.equal(f.el('preview-path').textContent,'');const count=f.requests.length;await w.openArtifact('missing.html');assert.equal(f.requests.length,count);assert.match(f.notices[0][0],/File not found/);
});
test('tool activity merges matching start/end and retains actual failure',()=>{
  const f=fixture(),w=f.workbench();const data={toolName:'write',toolCallId:'call-1',args:{path:'index.html'}};
  w.event({id:1,run_id:'r',type:'tool_execution_start',payload:JSON.stringify(data)},'Frontend');w.event({id:2,run_id:'r',type:'tool_execution_end',payload:JSON.stringify({...data,isError:true,summary:'denied'})},'Frontend');
  const calls=w.activity.tasks.get(undefined).runs.get('r').calls;assert.equal(calls.size,1);const entry=[...calls.values()][0];assert.equal(entry.error,true);assert.equal(entry.ended,true);assert.equal(entry.args.path,'index.html');
  const view=f.context.window.BotsTeamActivity.describe(entry,true,entry.status);assert.match(view.outcome,/Failed/);assert.equal(f.el('workbench-tool-list').children.length,0,'no hidden tools pane is built');
});
test('permission editor cannot save before authoritative load or after a failed load',async()=>{
  const f=fixture(),p=f.permissions();let finish;f.setAPI(()=>new Promise(resolve=>{finish=resolve;}));const pending=p.load();
  assert.equal(f.el('btn-save-permission-policy').disabled,true);await p.save([]);assert.equal(f.requests.length,1);
  finish(response({error:'cannot load'},false));await pending;assert.equal(p.loaded,false);assert.equal(f.el('permission-preset').disabled,true);await p.save([]);assert.equal(f.requests.length,1);
});
test('permission stale load and stale save do not overwrite the next project',async()=>{
  const f=fixture(),p=f.permissions();let finish;f.setAPI(()=>new Promise(resolve=>{finish=resolve;}));const old=p.load();f.setProject({id:'B',root_path:'/work/B'});f.setAPI(async()=>response({capabilities:['file_write']}));await p.load();finish(response({capabilities:['shell']}));await old;
  assert.equal(p.projectID,'B');assert.deepEqual([...p.saved],['file_write']);
  f.setAPI(()=>new Promise(resolve=>{finish=resolve;}));const save=p.save([]);f.setProject({id:'C',root_path:'/work/C'});f.setAPI(async()=>response({capabilities:['network']}));await p.load();finish(response({capabilities:[]}));await save;assert.deepEqual([...p.saved],['network']);assert.equal(p.busy,false);
});
test('permission language changes keep unsaved grants; failed save keeps draft',async()=>{
  const f=fixture(),p=f.permissions();await p.load();const box=f.el('permission-capability-list').querySelectorAll('input')[1];box.checked=true;f.el('permission-capability-list').listeners.change();f.setLanguage('zh');p.localize();assert.deepEqual([...p.values()],['shell']);
  f.setAPI(async()=>response({error:'save failed'},false));await p.save();assert.deepEqual([...p.values()],['shell']);assert.match(f.el('permission-policy-feedback').textContent,/save failed/);
});
test('explicit permission confirmation can be declined; revoke persists an empty grant',async()=>{
  const f=fixture(),p=f.permissions();await p.load();f.el('permission-capability-list').querySelectorAll('input')[0].checked=true;f.setConfirm(false);await p.save();assert.equal(f.requests.length,1);
  f.setConfirm(true);await p.save([]);assert.equal(f.requests[1].options.method,'POST');assert.deepEqual([...f.requests[1].options.body.capabilities],[]);
});

test('readable execution excludes file bodies, merges replay and isolates Leader runs',()=>{
  const f=fixture(),A=f.context.window.BotsTeamActivity,p=new A.Projection(),container=new Element();
  const event=(id,type,run,payload)=>({id,type,run_id:run,task_id:'leader',payload:typeof payload==='string'?payload:JSON.stringify(payload)});
  p.ingest(event(1,'text_delta','initial','Inspecting files.'));
  const start=event(2,'tool_execution_start','initial',{toolName:'read',toolCallId:'one',args:{path:'src/app.js',offset:'2',limit:'10'}});p.ingest(start);p.ingest(start);
  p.ingest(event(3,'tool_execution_end','initial',{toolName:'read',toolCallId:'one',summary:'PRIVATE FILE BODY'}));
  p.ingest(event(4,'text_delta','final','Consolidated results.'));p.ingest(event(5,'thinking_delta','final','**Checking scope**\nFull reasoning body'));
  p.render(container,'leader','initial',{english:true,status:'settled'});
  assert.match(container.textContent,/Read.*src\/app.js/);assert.match(container.textContent,/Completed/);assert.doesNotMatch(container.textContent,/PRIVATE|tool_execution|Consolidated|reasoning/,'targets stay visible; private file bodies and unrelated runs do not');
  const heading=descendants(container).find(el=>el.className==='activity-heading');assert.equal(heading.attributes['aria-expanded'],'false');heading.listeners.click();
  assert.equal(container.textContent.split('src/app.js').length,3,'opening adds the full identifying path in the details');assert.doesNotMatch(container.textContent,/PRIVATE FILE BODY/,'file bodies are never shown');
  p.render(container,'leader','final',{english:true,status:'completed'});assert.match(container.textContent,/Consolidated.*Thought.*Full reasoning body/s);assert.doesNotMatch(container.textContent,/src\/app.js|Checking scope/);
});
test('unfinished tools never look successful; commands redact obvious credentials',()=>{
  const f=fixture(),A=f.context.window.BotsTeamActivity,call=A.merge(null,{id:1,run_id:'r',type:'tool_execution_start',payload:JSON.stringify({toolName:'bash',args:{command:'API_KEY=fixture-secret curl -H "Authorization: Bearer private-token" --token abc https://localhost'}})});
  const view=A.describe(call,true,'cancelled');assert.match(view.outcome,/unconfirmed/);assert.equal(view.active,false);assert.doesNotMatch(view.detail,/fixture-secret|private-token|--token abc/);
});
test('persistent approval refresh updates saved footer policy without discarding a dirty draft',async()=>{
  const f=fixture(),p=f.permissions();await p.load();f.el('permission-capability-list').querySelectorAll('input')[1].checked=true;f.el('permission-capability-list').listeners.change();
  f.setAPI(async()=>response({capabilities:['file_write']}));await p.refreshSaved();assert.deepEqual([...p.saved],['file_write']);assert.deepEqual([...p.values()],['shell']);assert.equal(p.dirty,true);
});

test('confirmed scheduler handoff is not a failed delegation or a completed child',()=>{
  const f=fixture(),A=f.context.window.BotsTeamActivity,p=new A.Projection(),w=f.workbench(),container=new Element();
  const event=(id,type,payload)=>({id,type,run_id:'initial',task_id:'leader',payload:JSON.stringify(payload)});
  const events=[event(1,'tool_execution_start',{toolName:'delegate_task',toolCallId:'one',args:{title:'Child'}}),event(2,'tool_execution_end',{toolName:'delegate_task',toolCallId:'one',isError:true,summary:'Unexpected end of JSON input'}),event(3,'task_phase',{phase:'waiting_children'})];
  for(const e of events){p.ingest(e);w.event(e,'Leader');}p.render(container,'leader','initial',{english:true,status:'settled'});
  assert.match(container.textContent,/Handed off.*waiting for child tasks/);assert.doesNotMatch(container.textContent,/Failed|Completed|Unexpected end/);
  const tool=[...w.activity.tasks.get('leader').runs.get('initial').calls.values()][0];assert.equal(tool.error,false);assert.match(A.describe(tool,true,'settled').outcome,/Handed off/);
});

test('neither replay nor live preview events navigate without an explicit user action',()=>{
  const f=fixture(),w=f.workbench(),paths=[];w.previewFile=p=>paths.push(p);
  const event={type:'workspace_preview',payload:JSON.stringify({path:'index.html'})};w.event(event,'Frontend',true);w.event(event,'Frontend',false);assert.deepEqual(paths,[]);
});

test('member inspector tab displays subtask brief, acceptance, tool activities and deliverables', async () => {
  const f = fixture();
  const taskData = {
    id: 'sub-1', assigned_employee_id: 'fe', status: 'running',
    title: 'Build UI Component', description: 'Implement responsive navbar\n[file.js](./src/file.js)',
    acceptance: 'Passes test and matches mock', result_summary: 'Navbar implemented successfully.'
  };
  const empData = { id: 'fe', name: 'Frontend Bot', role: 'frontend' };
  let interrupted = null;
  const deliveryCalled = [];
  const customOptions = {
    ...f.options,
    task: id => id === 'sub-1' ? taskData : null,
    employee: id => id === 'fe' ? empData : null,
    planWork: () => ({member_level:'junior',assessment:{work_class:'routine',selection_reason:'Clear reversible UI under an existing contract <img onerror=bad>'}}),
    interrupt: id => { interrupted = id; },
    delivery: () => ({ show: (el, t) => deliveryCalled.push(t.id) }),
  };
  const w = new f.context.window.BotsTeamWorkbench(customOptions);
  w.init();
  assert.equal(f.el('workbench-tab-member').textContent, 'Member');

  w.event({ id: 10, run_id: 'r1', task_id: 'sub-1', type: 'tool_execution_start', payload: JSON.stringify({ toolName: 'read', toolCallId: 'c1', args: { path: 'src/file.js' } }) }, 'Frontend Bot');

  await w.inspectMember('sub-1');
  assert.equal(w.tab, 'member');
  assert.equal(f.el('workbench-pane-member').hidden, false);
  const container = f.el('workbench-member-container');
  assert.match(container.textContent, /Frontend Bot/);
  assert.match(container.textContent, /Build UI Component/);
  assert.match(container.textContent, /Passes test and matches mock/);
  assert.match(container.textContent,/Coordinator’s assignment rationale: Routine work · Task level: Basic/);
  assert.match(container.textContent,/Clear reversible UI under an existing contract <img onerror=bad>/);
  assert.equal(descendants(container).some(el=>el.tagName==='img'),false,'selection reason is plain text, never injected HTML');
  assert.match(container.textContent, /Navbar implemented successfully/);
  assert.match(container.textContent, /Execution stream/);
  assert.equal(descendants(container).filter(el=>el.tagName==='details'||el.tagName==='summary').length,0,'the IDE stream is never folded');
  assert.match(container.textContent, /Read/);
  assert.match(container.textContent, /src\/file\.js/, 'the real target stays visible while tool details are collapsed');
  descendants(container).find(el=>el.className==='activity-heading').listeners.click();
  assert.match(container.textContent, /src\/file\.js/);
  assert.deepEqual(deliveryCalled, ['sub-1']);

  assert.equal(descendants(container).some(el => el.tagName === 'button' && /^(Stop|停止)/.test(el.textContent)), false, 'the workbench never duplicates the chat/composer stop');
  assert.equal(interrupted, null);

  let inspectTarget = null;
  w.inspectMember = id => { inspectTarget = id; };
  w.focusTask('sub-1');
  assert.equal(inspectTarget, 'sub-1');
});

test('full browser toolbar navigates URLs, dev ports and supports back/reload/home', async () => {
  const f = fixture();
  const w = f.workbench();
  w.init();
  assert.equal(f.el('workbench-tab-preview').textContent, 'Browser');

  await w.navigate('http://localhost:3000');
  assert.equal(w.previewPath, 'http://localhost:3000');
  assert.equal(f.el('browser-url-input').value, 'http://localhost:3000');
  assert.equal(f.el('preview-frame').src, 'http://localhost:3000');
  assert.equal(f.el('preview-frame').hidden, false);
  assert.equal(f.el('preview-empty').hidden, true);

  await w.navigate('https://example.com/docs');
  assert.equal(w.previewPath, 'https://example.com/docs');
  assert.equal(f.el('browser-url-input').value, 'https://example.com/docs');
  assert.equal(f.el('preview-frame').src, 'https://example.com/docs');

  await w.navigate('localhost:8080/dashboard');
  assert.equal(w.previewPath, 'http://localhost:8080/dashboard');
  assert.equal(f.el('browser-url-input').value, 'http://localhost:8080/dashboard');

  f.el('browser-url-input').value = 'http://localhost:5173';
  f.el('browser-address-form').listeners.submit({ preventDefault() {} });
  assert.equal(w.previewPath, 'http://localhost:5173');

  let previewed = null;
  w.previewFile = p => { previewed = p; w.previewPath = p; };
  w.setFiles(['index.html']);
  w.home();
  assert.equal(previewed, 'index.html');
});

test('clicking web service markdown link in message opens workbench browser to target URL', async () => {
  const f = fixture();
  const w = f.workbench();
  w.init();
  const container = new Element();
  const text = '服务已在运行，直接打开：[模型工作台](http://127.0.0.1:3000) 或 http://localhost:8080';
  f.context.window.BotsTeamMessages.render(container, text, {
    root: '/work/proj',
    openUrl: url => w.navigate(url),
    open: p => w.openArtifact(p)
  });

  const buttons = descendants(container).filter(el => ['button','a'].includes(el.tagName));
  assert.equal(buttons.length, 2);
  assert.equal(buttons[0].textContent, '模型工作台');
  assert.equal(buttons[0].dataset.webUrl, 'http://127.0.0.1:3000');
  assert.equal(buttons[1].textContent, 'http://localhost:8080');

  buttons[0].listeners.click();
  assert.equal(w.previewPath, 'http://127.0.0.1:3000');
  assert.equal(f.el('preview-frame').src, 'http://127.0.0.1:3000');
  assert.equal(f.el('browser-url-input').value, 'http://127.0.0.1:3000');
  assert.equal(f.el('preview-frame').hidden, false);

  buttons[1].listeners.click();
  assert.equal(w.previewPath, 'http://localhost:8080');
  assert.equal(f.el('preview-frame').src, 'http://localhost:8080');
});

test('task completion and file metadata never auto-navigate the fallback Browser either', async () => {
  const f = fixture();
  const w = f.workbench();
  w.init();
  w.reset({ id: 'proj-demo', root_path: '/work/proj' });

  await w.previewFile('index.html');
  assert.equal(w.previewPath, 'index.html');

  const ev = {
    id: 101,
    task_id: 'task-fullstack',
    type: 'task_completed',
    payload: JSON.stringify({ summary: '服务已在运行，直接打开：[模型工作台](http://127.0.0.1:3000)' })
  };
  w.event(ev, 'Fullstack');

  assert.equal(w.previewPath,'index.html');assert.equal(f.el('preview-frame').src.startsWith('/preview/'),true);
  const before=f.requests.length;w.setFiles(['index.html','package.json']);assert.equal(f.requests.length,before);assert.equal(w.previewPath,'index.html');
  await w.navigate('http://127.0.0.1:3000');w.setFiles(['index.html']);assert.equal(w.previewPath,'http://127.0.0.1:3000','explicit user-selected pages are preserved');
});

test('native scoped Browser never auto-navigates from background completion, preview or file events',()=>{
  const f=fixture(),w=f.workbench(),navigations=[];w.nativeBrowser={};w.navigate=url=>navigations.push(url);w.previewFile=path=>navigations.push(path);
  w.event({type:'task_completed',task_id:'other-chat-B',payload:JSON.stringify({summary:'Ready at http://localhost:9999/private-B'})},'Bot B');
  w.event({type:'workspace_preview',task_id:'other-chat-B',payload:JSON.stringify({path:'private-B.html'})},'Bot B');
  w.setFiles(['index.html','private-B.html']);
  assert.deepEqual(navigations,[]);assert.equal(w.files.has('index.html'),true,'file metadata still refreshes');
  w.navigate('http://localhost:3000/user-chosen');assert.deepEqual(navigations,['http://localhost:3000/user-chosen']);
});

test('the side-chat tab is temporary: never saved, leaves the browser like any other tab, and gives the previous tab back',()=>{
  const f=fixture(),saved=[],nav=new Element('nav'),panes=new Element();let picks=0;
  const create=f.document.createElement,byId=f.document.getElementById,made=[];f.document.createElement=tag=>{const el=create(tag);made.push(el);return el;};f.document.getElementById=id=>made.findLast(el=>el.id===id)||byId(id);
  for(const tab of ['preview','files','member']){nav.append(f.el(`workbench-tab-${tab}`));panes.append(f.el(`workbench-pane-${tab}`));}
  f.options.layout={tab:'preview',opened:true,setOpen(){},selectTab(tab){this.tab=tab;saved.push(tab);}};
  const w=f.workbench();w.nativeBrowser={cancelPick(){picks++;},sync:async()=>{}};const content=new Element('section'),side=()=>nav.children[3];
  w.select('side');assert.equal(w.tab,'preview','no side chat, no tab');assert.deepEqual(saved,['preview']);
  w.setSidePane(content,true);const pane=panes.children[3];assert.equal(w.tab,'side');assert.equal(picks,1);assert.deepEqual(saved,['preview']);assert.equal(side().textContent,'Side chat');
  assert.deepEqual([pane.attributes.role,pane.attributes['aria-labelledby'],side().attributes['aria-controls']],['tabpanel',side().id,pane.id]);assert.equal(pane.children[0],content);assert.deepEqual([pane.hidden,f.el('workbench-pane-preview').hidden,side().attributes['aria-selected']],[false,true,'true']);
  side().listeners.click();w.setSidePane(content);assert.equal(nav.children.length,4,'one tab');
  w.reset(f.options.project());assert.equal(w.tab,'preview');assert.equal(w.setSidePane(null),true,'a project switch is not the reader leaving the tab');assert.equal(nav.children.length,3);assert.equal(panes.children.length,3);
  w.select('files');w.setSidePane(content,true);assert.equal(w.setSidePane(null),true);assert.equal(w.tab,'files');
  w.setSidePane(content,true);w.select('member');assert.equal(w.setSidePane(null),false);assert.equal(w.tab,'member');assert.equal(w.setSidePane(null),false);assert.deepEqual(saved,['preview','files','member']);
});

test('member transcript keeps speech/tool order, collapses tool details and keeps a row open across live updates', () => {
  const f=fixture(),projection=new f.context.window.BotsTeamActivity.Projection(),container=new Element();
  const add=(id,type,run,payload)=>projection.ingest({id,type,run_id:run,task_id:'worker',payload:typeof payload==='string'?payload:JSON.stringify(payload)});
  add(0,'task_phase','',{phase:'waiting_dependency'});
  add(1,'text_delta','r1','Implementing only the assigned file.');
  add(2,'tool_execution_start','r1',{toolName:'bash',toolCallId:'check',args:{command:'node --check src/app.js'}});
  add(3,'tool_execution_end','r1',{toolName:'bash',toolCallId:'check',summary:'syntax ok'});
  add(4,'text_delta','r1','Done.');add(5,'text_delta','r2','One follow-up fix.');
  projection.renderTask(container,'worker',{english:true,status:'completed'});
  assert.doesNotMatch(container.textContent,/No execution activity/);
  assert.match(container.textContent,/Implementing.*Bash.*Done.*One follow-up/s);
  assert.match(container.textContent,/node --check src\/app.js/,'collapsed command identifies the real operation');assert.doesNotMatch(container.textContent,/syntax ok/,'output stays collapsed by default');
  assert.equal(descendants(container).filter(el=>['summary','details'].includes(el.tagName)).length,0);
  const first=container.children[0],row=first.children[1];
  row.children[0].listeners.click();assert.match(container.textContent,/Bash.*node --check src\/app.js.*syntax ok/s);
  add(6,'text_delta','r2',' Still streaming.');projection.renderTask(container,'worker',{english:true,status:'running'});
  assert.equal(container.children[0],first);assert.equal(first.children[1],row);
  assert.equal(container.textContent.split('node --check').length,3,'an opened row retains its command header and expanded details after live updates');
  assert.match(container.textContent,/Still streaming\.Waiting for the model…$/,'the newest live Run shows that the model is still working');
  add(7,'thinking_delta','r2','**Planning fix**\nCompare the two callers before editing');projection.renderTask(container,'worker',{english:true,status:'running'});
  assert.match(container.textContent,/Thinking.*Compare the two callers/s);assert.doesNotMatch(container.textContent,/Waiting for the model|Planning fix/,'a live thinking row replaces the generic indicator and stays collapsed');
});

test('long continuous execution text keeps its beginning and latest tail while redacting beyond 4000 characters',()=>{
  const f=fixture(),p=new f.context.window.BotsTeamActivity.Projection(),out=new Element();
  const add=(id,text)=>{p.ingest({id,type:'text_delta',task_id:'worker',run_id:'run',payload:text});p.render(out,'worker','run',{english:true});};
  const beginning='BEGIN '+ 'x'.repeat(4100);add(1,beginning);const row=out.children[0];
  add(2,' LATEST_VISIBLE_TEXT');assert.equal(out.textContent,beginning+' LATEST_VISIBLE_TEXT');assert.equal(out.children[0],row);
  add(3,' y'.repeat(5000)+' password=fixture-secret END');
  assert.ok(out.textContent.startsWith('BEGIN '));assert.ok(out.textContent.endsWith('password=[redacted] END'));assert.doesNotMatch(out.textContent,/fixture-secret/);
  p.ingest({id:3,type:'text_delta',task_id:'worker',run_id:'run',payload:'duplicate'});p.render(out,'worker','run',{english:true});assert.doesNotMatch(out.textContent,/duplicate/);
});

test('shared activity is ingested only by its owner; Workbench has no competing tool map',()=>{
  const f=fixture(),p=new f.context.window.BotsTeamActivity.Projection();f.options.activity=()=>p;const w=f.workbench();
  const event={id:1,type:'tool_execution_start',task_id:'worker',run_id:'r',payload:JSON.stringify({toolName:'read',toolCallId:'c',args:{path:'real.txt'}})};
  p.ingest(event);w.event(event,'Bot');assert.equal(w.activity,null);assert.equal(w.tools,undefined);assert.equal(p.tasks.get('worker').runs.get('r').version,1);
  w.reset(f.options.project());assert.equal(p.tasks.size,1,'only the shared projection owner clears it');
});

test('session checkpoint failure is a visible non-secret Run-scoped diagnostic',()=>{
  const f=fixture(),p=new f.context.window.BotsTeamActivity.Projection(),out=new Element();
  p.ingest({id:1,type:'session_warning',task_id:'worker',run_id:'r',payload:JSON.stringify({code:'session_checkpoint_unavailable',error:'PRIVATE PATH'})});
  p.renderTask(out,'worker',{english:true});assert.match(out.textContent,/checkpoint could not be saved/);assert.doesNotMatch(out.textContent,/PRIVATE PATH|Run tool/);
});

test('bold Markdown renders for any text, including the letter n',()=>{
  const f=fixture(),out=new Element();f.context.window.BotsTeamMessages.render(out,'**Inspecting release** and **Linux amd64 构建**',{english:true});
  const bold=descendants(out).filter(el=>el.tagName==='strong').map(el=>el.textContent);
  assert.deepEqual(bold,['Inspecting release','Linux amd64 构建']);assert.doesNotMatch(out.textContent,/\*\*/);
});

test('collapsed writes identify actual paths and only observed numeric changes, never bodies or diffs',()=>{
  const f=fixture(),A=f.context.window.BotsTeamActivity,p=new A.Projection(),out=new Element();
  const add=(id,type,payload)=>p.ingest({id,type,task_id:'worker',run_id:'r',payload:JSON.stringify(payload)});
  const path='src/'+ 'deep-directory/'.repeat(8)+'recognizable-file.ts';
  add(1,'tool_execution_start',{toolName:'edit',toolCallId:'edit',args:{path,oldText:'PRIVATE BEFORE',newText:'PRIVATE AFTER',changes:{added:999,removed:999}}});
  p.render(out,'worker','r',{english:true});assert.match(out.textContent,/recognizable-file.ts.*\+\? -\?.*Running/);assert.doesNotMatch(out.textContent,/PRIVATE|999|\+0/);
  const subject=descendants(out).find(el=>el.tagName==='code');assert.equal(subject.textContent,path,'the supplied path is not replaced by a generic file label');assert.equal(subject.title,path,'full path remains available on hover');
  const row=out.children[0];assert.equal(row.children[0].attributes['aria-expanded'],'false');row.children[0].listeners.click();
  add(2,'tool_execution_end',{toolName:'edit',toolCallId:'edit',changes:{added:7,removed:2},summary:'PRIVATE BODY',result:{details:{diff:'PRIVATE DIFF',patch:'PRIVATE PATCH'}}});
  p.render(out,'worker','r',{english:true});assert.match(row.children[0].textContent,/recognizable-file.ts.*\+7-2.*Completed/);assert.equal(row.children[0].attributes['aria-expanded'],'true');
  assert.doesNotMatch(out.textContent,/PRIVATE|999/);assert.match(out.textContent,/src\/deep-directory/,'opened path is not abbreviated');
  for(const value of [undefined,{added:0},{added:-1,removed:2},{added:'7',removed:2},{added:1.5,removed:2}]){
    const legacy=A.merge(null,{type:'tool_execution_end',payload:JSON.stringify({toolName:'write',changes:value,result:{details:{diff:'+PRIVATE'}}})});
    const el=new Element();A.renderTool(el,legacy,{english:true});assert.match(el.textContent,/\+\? -\?/);assert.doesNotMatch(el.textContent,/\+0|PRIVATE/);
  }
  const el=new Element();A.renderTool(el,A.merge(null,{type:'tool_execution_end',payload:JSON.stringify({toolName:'write',args:{path:'empty.txt'},changes:{added:0,removed:0}})}),{english:false});assert.match(el.textContent,/写入.*empty.txt.*\+0-0.*已完成/);
});

test('Shell details keep real errors and one incomplete-record note without noisy header badges',()=>{
  const f=fixture(),A=f.context.window.BotsTeamActivity,out=new Element();
  const start={id:1,task_id:'worker',run_id:'run',type:'tool_execution_start',payload:JSON.stringify({toolName:'bash',toolCallId:'shell',args:{command:'API_KEY=private-command node --check src/real.js'}})};
  let call=A.merge(null,start);A.renderTool(out,call,{english:true,status:'running'});assert.match(out.textContent,/node --check src\/real.js.*Running/);assert.doesNotMatch(out.textContent,/private-command|Output/);
  out.children[0].listeners.click();
  call=A.merge(call,{...start,type:'tool_execution_end',payload:JSON.stringify({toolName:'bash',exitCode:7,outputTruncated:true,summary:'{"errors":["actual failure"],"password":"private-output"}'})});
  A.renderTool(out,call,{english:true});assert.equal(out.children[0].attributes['aria-expanded'],'true');assert.match(out.textContent,/Failed · exit 7.*Output.*actual failure.*Only part of the output is available/s);assert.doesNotMatch(out.textContent,/private-command|private-output|[Tt]runcated|not a complete log|\[bounded\]/);
  const unknown=A.merge(null,{type:'tool_execution_end',payload:JSON.stringify({toolName:'powershell',args:{command:'Write-Output ok'},summary:'ok'})});
  assert.equal(A.describe(unknown,true).outcome,'Succeeded');assert.equal(A.describe(unknown,false).outcome,'成功');
  A.renderTool(out,unknown,{english:true});assert.doesNotMatch(out.textContent,/exit unknown|exit 0|退出码未知/);
  const failedUnknown=A.merge(null,{type:'tool_execution_end',payload:JSON.stringify({toolName:'bash',isError:true,summary:'permission denied'})});
  assert.equal(A.describe(failedUnknown,true).outcome,'Failed');assert.equal(A.describe(failedUnknown,false).outcome,'失败');assert.match(A.describe(failedUnknown,true).output,/permission denied/);
  const long=A.merge(null,{type:'tool_execution_end',payload:JSON.stringify({toolName:'bash',args:{command:'echo '+ 'x'.repeat(1500)},summary:'z'.repeat(5000)})});
  const view=A.describe(long,false);assert.equal(view.commandTruncated,true);assert.equal(view.outputLabel,'输出');assert.match(view.previewNote,/仅保留了部分命令和输出/);assert.ok(view.output.length<=2048);assert.ok(view.output.endsWith('…'));assert.doesNotMatch(view.output,/\[bounded\]/);
  const row=new Element();A.renderTool(row,long,{english:true});assert.doesNotMatch(row.textContent,/Truncated|Only part|\[bounded\]|not a complete log/);assert.match(row.textContent,/Succeeded/);
  assert.ok(descendants(row).find(el=>el.className==='activity-subject').textContent.length>220,'header ellipsis is visual, not another destructive JS slice');
  row.children[0].listeners.click();assert.match(row.textContent,/Only part of the command and output is available/);assert.equal(descendants(row).filter(el=>el.className.includes('activity-preview-limit')).length,1,'one note covers command and output together');
  A.renderTool(row,long,{english:false});assert.match(row.textContent,/仅保留了部分命令和输出/);assert.doesNotMatch(row.textContent,/Only part|[Tt]runcated|\[bounded\]/);
  const old=A.merge(null,{type:'tool_execution_end',payload:JSON.stringify({toolName:'bash',args:{command:'echo old\n[bounded]'},summary:'older output\n[bounded]'})});
  A.renderTool(row,old,{english:true});assert.match(row.textContent,/echo old….*older output….*Only part of the command and output/s);assert.doesNotMatch(row.textContent,/\[bounded\]/);
  const short=A.merge(null,{type:'tool_execution_end',payload:JSON.stringify({toolName:'bash',args:{command:'printf ok'},summary:'ok',exitCode:0})});
  A.renderTool(row,short,{english:true});assert.match(row.textContent,/Succeeded · exit 0.*Outputok/s);assert.doesNotMatch(row.textContent,/Only part|preview|complete log|[Tt]runcated/);
  const upstream=A.merge(null,{type:'tool_execution_end',payload:JSON.stringify({toolName:'bash',args:{command:'build'},result:{structuredContent:{truncated:true},content:[{type:'text',text:'upstream preview'}]}})});
  A.renderTool(row,upstream,{english:true});assert.match(row.textContent,/Only part of the output/);assert.equal(descendants(row).filter(el=>el.className.includes('activity-preview-limit')).length,1);
});

test('tool expansion survives end updates, replay, language changes and inspector remount, isolated by task and Run',()=>{
  const f=fixture(),A=f.context.window.BotsTeamActivity,p=new A.Projection(),out=new Element();
  const event=(id,type,task='worker',run='r1')=>({id,type,task_id:task,run_id:run,payload:JSON.stringify({toolName:'bash',toolCallId:'same-id',args:{command:'node check.js'},exitCode:type==='tool_execution_end'?0:undefined,summary:type==='tool_execution_end'?'real output':undefined})});
  const first=event(1,'tool_execution_start');p.ingest(first);p.render(out,'worker','r1',{english:true});out.children[0].children[0].listeners.click();
  const end=event(2,'tool_execution_end');p.ingest(end);p.render(out,'worker','r1',{english:false});assert.match(out.textContent,/成功 · exit 0.*real output/s);
  assert.equal(p.ingest(first),false);assert.equal(p.ingest(end),false);
  const remount=new Element();p.render(remount,'worker','r1',{english:true});assert.equal(remount.children[0].children[0].attributes['aria-expanded'],'true');assert.match(remount.textContent,/real output/);
  remount.children[0].children[0].listeners.click();p.ingest(event(3,'tool_execution_end'));p.render(remount,'worker','r1',{english:true});assert.equal(remount.children[0].children[0].attributes['aria-expanded'],'false');assert.doesNotMatch(remount.textContent,/real output/);
  p.ingest(event(4,'tool_execution_end','worker','r2'));p.render(remount,'worker','r2',{english:true});assert.equal(remount.children[0].children[0].attributes['aria-expanded'],'false');
  p.render(remount,'worker','r1',{english:true});remount.children[0].children[0].listeners.click();
  p.ingest(event(1,'tool_execution_end','other','r1'));p.render(remount,'other','r1',{english:true});assert.equal(remount.children[0].children[0].attributes['aria-expanded'],'false','identical Run/call IDs in a different task never reuse an open row');
  p.clear();p.ingest(first);p.ingest(end);const replayed=new Element();p.render(replayed,'worker','r1',{english:true});assert.equal(replayed.children[0].children[0].attributes['aria-expanded'],'true','rebuilding the event projection retains the same task/Run disclosure choice');assert.match(replayed.textContent,/real output/);
  const replay=new A.Projection();replay.ingest(first);replay.ingest(end);const fresh=new Element();replay.render(fresh,'worker','r1',{english:true});assert.equal(fresh.children[0].children[0].attributes['aria-expanded'],'false');assert.match(fresh.textContent,/node check.js.*Succeeded · exit 0/);assert.doesNotMatch(fresh.textContent,/real output/);
});

test('member execution refreshes durable question audit in place without a competing projection or answer form',async()=>{
  const f=fixture(),projection=new f.context.window.BotsTeamActivity.Projection(),timers=[];
  f.context.setTimeout=fn=>{timers.push(fn);return timers.length;};f.context.clearTimeout=()=>{};
  const task={id:'worker',project_id:'A',assigned_employee_id:'frontend',title:'Choose layout',status:'running',phase:'waiting_input'};
  Object.assign(f.options,{activity:()=>projection,task:id=>id===task.id?task:null,employee:()=>({id:'frontend',name:'Frontend Bot',role:'frontend'})});
  const w=f.workbench();w.init();w.reset(f.options.project());await w.inspectMember(task.id);
  const container=f.el('workbench-member-container'),rows=()=>descendants(container).filter(el=>el.className.split(' ').includes('activity-question'));
  const q={id:'q',task_id:task.id,run_id:'r',project_id:'A',question:'Original layout question',status:'pending'};
  const emit=(id,type,data)=>{const ev={id,type,task_id:data.task_id,run_id:data.run_id,payload:JSON.stringify(data)};projection.ingest(ev);w.event(ev,'Frontend Bot');};
  const flush=async()=>{for(const fn of timers.splice(0))fn();await new Promise(resolve=>setImmediate(resolve));};
  emit(1,'question_pending',q);assert.equal(timers.length,1,'question SSE schedules the currently open inspector');await flush();
  assert.equal(rows().length,1);assert.equal(w.activity,null);assert.equal(projection.tasks.get(task.id).runs.get('r').version,1,'shared projection is ingested only once');
  const row=rows()[0];assert.equal(row.children[0].attributes['aria-expanded'],'false');row.children[0].listeners.click();assert.match(row.textContent,/Original layout question.*Waiting for your choice/);
  emit(2,'question_answered',{...q,status:'answered',answer:{choice_index:0,label:'Server-selected layout'}});await flush();
  assert.equal(rows().length,1);assert.equal(rows()[0],row);assert.equal(row.children[0].attributes['aria-expanded'],'true');assert.match(row.textContent,/Selected option.*Server-selected layout/);
  emit(3,'question_cancelled',{...q,id:'cancelled-question',question:'Later question',status:'cancelled'});await flush();assert.equal(rows().length,2);assert.match(rows()[1].textContent,/Question cancelled/);
  emit(1,'question_answered',{...q,task_id:'other',question:'PRIVATE OTHER TASK',status:'answered',answer:{text:'OTHER TASK ANSWER'}});assert.equal(timers.length,0);assert.doesNotMatch(container.textContent,/PRIVATE OTHER|OTHER TASK ANSWER/);
  assert.equal(descendants(row).some(el=>['input','textarea'].includes(el.tagName)),false,'transcript is read-only; only disclosure buttons are interactive');
  projection.clear();f.setProject({id:'B',root_path:'/work/B'});w.reset(f.options.project());assert.doesNotMatch(container.textContent,/Original layout question|Server-selected layout/,'project reset discards the previous inspector transcript');
});

test('GFM tables, nested/ordered lists, quotes and rules render as DOM; raw HTML stays literal text',()=>{
  const f=fixture(),out=new Element();
  const text=['**Measured**','| | Before | After |','|---|:-:|---:|','| fps | `107.4` | **115** |','','- Parent','  - Child with [file](./a.ts)','3. third','4. fourth','','> quoted *em* ~~old~~','','---','- [x] done','line one','line two <img src=x onerror=alert(1)>','见 http://localhost:8080，然后继续'].join('\n');
  f.context.window.BotsTeamMessages.render(out,text,{root:'/work/A',files:new Set(['a.ts']),english:true});
  const all=descendants(out),tags=all.map(el=>el.tagName);
  assert.equal(tags.some(t=>['img','script','input'].includes(t)),false);
  assert.ok(all.filter(el=>el.tagName==='a').every(el=>/^https?:\/\//.test(el.href)),'only parsed HTTP(S) text becomes a native link');
  const table=all.find(el=>el.tagName==='table');assert.ok(table);
  assert.deepEqual(descendants(table).filter(el=>el.tagName==='th').map(el=>el.textContent),['','Before','After']);
  const cells=descendants(table).filter(el=>el.tagName==='td');assert.equal(cells[1].dataset.align,'center');assert.equal(cells[2].dataset.align,'right');
  assert.equal(descendants(cells[1]).some(el=>el.tagName==='code'),true);assert.equal(descendants(cells[2]).some(el=>el.tagName==='strong'),true);
  const nested=all.find(el=>el.tagName==='li'&&el.children.some(c=>c.tagName==='ul'));assert.ok(nested,'child list nests inside its parent item');
  assert.equal(descendants(nested).find(el=>el.tagName==='button').dataset.artifactPath,'a.ts');
  const ol=all.find(el=>el.tagName==='ol');assert.equal(ol.attributes.start,'3');
  const quote=all.find(el=>el.tagName==='blockquote');assert.ok(descendants(quote).some(el=>el.tagName==='em'));assert.ok(descendants(quote).some(el=>el.tagName==='del'));
  assert.ok(tags.includes('hr'));assert.ok(all.some(el=>el.className==='message-task-box is-checked'));
  assert.match(out.textContent,/<img src=x onerror=alert\(1\)>/);assert.ok(tags.includes('br'));assert.doesNotMatch(out.textContent,/\*\*|~~|\|---/);
  const web=all.find(el=>el.dataset.webUrl);assert.equal(web.dataset.webUrl,'http://localhost:8080');assert.match(out.textContent,/，然后继续/);
});

test('remote SSH project maps localhost through the Go forward and never falls back to this machine', async () => {
  const f=fixture(),w=f.workbench(),native=[];w.nativeBrowser={action:async(op,fields)=>{native.push([op,fields.url]);return null;}};
  f.context.URL=URL; // browsers provide URL; the VM fixture does not by default
  f.setProject({id:'R',name:'Remote',workspace:{kind:'ssh',authority_id:'auth',canonical_root:'/srv/app'}});
  f.setAPI(async(url,options)=>url==='/api/browser/forward'?response({url:options.body.url.replace(':3000',':43127'),remote_port:3000,local_port:43127}):response({}));
  await w.navigate('http://localhost:3000/app?x=1');
  const forward=f.requests.find(r=>r.url==='/api/browser/forward');
  assert.equal(forward.options.method,'POST');assert.deepEqual(JSON.parse(JSON.stringify(forward.options.body)),{project_id:'R',url:'http://localhost:3000/app?x=1'});
  assert.deepEqual(native,[['navigate','http://localhost:43127/app?x=1']]);

  native.length=0;f.requests.length=0;
  f.setAPI(async()=>response({error:'SSH host for this project is not connected'},false));
  await w.navigate('localhost:5173');
  assert.deepEqual(native,[],'a failed forward must not navigate the Mac localhost');
  assert.match(f.notices.at(-1)[0],/Remote port forward failed: SSH host/);

  native.length=0;f.requests.length=0;
  await w.navigate('https://example.com/docs');
  assert.equal(f.requests.some(r=>r.url==='/api/browser/forward'),false);assert.deepEqual(native,[['navigate','https://example.com/docs']]);

  native.length=0;f.requests.length=0;f.setProject({id:'L',root_path:'/work/L'});
  await w.navigate('http://localhost:3000');
  assert.equal(f.requests.some(r=>r.url==='/api/browser/forward'),false,'local projects keep the Mac localhost');assert.deepEqual(native,[['navigate','http://localhost:3000']]);
});

test('Read shows its real target while folded, preserves requested zero offsets and never shows file bodies',()=>{
  const f=fixture(),A=f.context.window.BotsTeamActivity,out=new Element();
  const event={task_id:'worker',run_id:'r',type:'tool_execution_end',payload:JSON.stringify({toolName:'read',toolCallId:'read',args:{path:'src/app.js',offset:0,limit:10},summary:'PRIVATE BODY',result:{content:[{type:'text',text:'PRIVATE BODY'}]}})};
  const call=A.merge(null,event);A.renderTool(out,call,{english:true});
  assert.match(out.children[0].textContent,/Read.*src\/app.js/);assert.doesNotMatch(out.textContent,/Read file|PRIVATE|\+\?/);
  assert.ok(descendants(out).some(el=>el.className.includes('activity-outcome-quiet')),'success is accessible without a repeated visible Completed badge');
  out.children[0].listeners.click();assert.match(out.textContent,/Requested range.*offset 0 · limit 10/);assert.doesNotMatch(out.textContent,/PRIVATE/);
  const missing=A.merge(null,{...event,payload:JSON.stringify({toolName:'read',summary:'invented-path.ts'})});A.renderTool(out,missing,{english:true});assert.match(out.textContent,/Unknown file/);assert.doesNotMatch(out.textContent,/invented-path/);
  const longPath='long-directory/'.repeat(40)+'recognizable-file.ts',long=new Element();A.renderTool(long,A.merge(null,{...event,payload:JSON.stringify({toolName:'read',args:{path:longPath}})}),{english:true});
  const subject=descendants(long).find(el=>el.tagName==='code');assert.ok(subject.textContent.length<=220);assert.match(subject.textContent,/recognizable-file\.ts$/);assert.equal(subject.title,longPath);
});

test('search, directory and generic tool rows show observed arguments instead of anonymous labels',()=>{
  const f=fixture(),A=f.context.window.BotsTeamActivity;
  for(const [name,args,want]of [['grep',{pattern:'needle',path:'src',glob:'*.ts'},'needle'],['find',{pattern:'*.go',path:'internal'},'*.go'],['ls',{path:'src/components'},'src/components'],['mcp.inspect',{title:'selected target'},'selected target']]){
    const out=new Element(),call=A.merge(null,{type:'tool_execution_end',payload:JSON.stringify({toolName:name,args})});A.renderTool(out,call,{english:true});
    assert.ok(out.children[0].textContent.includes(want));assert.doesNotMatch(out.textContent,/Run tool/);
    if(name==='grep'){out.children[0].listeners.click();assert.match(out.textContent,/needle.*src.*\*\.ts/);}
  }
  const call=A.merge(null,{type:'tool_execution_start',payload:JSON.stringify({toolName:'grep',args:{pattern:'api_key=private-pattern needle'}})}),out=new Element();A.renderTool(out,call,{english:true});assert.doesNotMatch(out.textContent,/private-pattern/);assert.match(out.textContent,/\[redacted\]/);
  assert.equal(A.describe(call,true,'cancelled').quietOutcome,false,'stopped/unconfirmed is never hidden as success');
  assert.equal(A.describe({...call,ended:true,error:true},true).quietOutcome,false,'errors remain visible');
});

test('right pane prose uses safe Markdown with guarded project links; raw shell logs remain literal',async()=>{
  const f=fixture(),task={id:'worker',project_id:'A',title:'Task',assigned_employee_id:'bot',status:'completed',description:'## Brief\n**Goal** and [file](./src/app.js)',acceptance:'- **Verified**\n- [web](https://example.com/accept)',result_summary:'> **Delivered**\n\n[result](./result.md)'};
  f.options.task=()=>task;const w=f.workbench();w.init();w.reset(f.options.project());w.setFiles(['src/app.js','result.md']);
  const add=(id,type,payload)=>w.event({id,type,task_id:task.id,run_id:'r',payload:typeof payload==='object'?JSON.stringify(payload):payload,created_at:`2026-01-01T00:00:0${id}Z`});
  add(1,'assistant_message_start',{index:1});add(2,'text_delta','## Actual speech\n**Ready** [file](./src/app.js) [web](https://example.com/report)\n<img src=x onerror=bad>');add(3,'assistant_message_end',{index:1});
  add(4,'tool_execution_end',{toolName:'bash',toolCallId:'shell',args:{command:'echo raw'},summary:'**RAW SHELL** <img onerror=bad>',exitCode:0});
  add(5,'assistant_message_start',{index:2});add(6,'text_delta','**Next**');add(7,'assistant_message_end',{index:2});await w.inspectMember(task.id);
  const out=f.el('workbench-member-container'),all=descendants(out),trace=all.find(el=>el.className==='member-transcript');
  assert.ok(descendants(trace).some(el=>el.tagName==='h4'&&el.textContent==='Actual speech'));assert.ok(descendants(trace).some(el=>el.tagName==='strong'&&el.textContent==='Ready'));
  assert.ok(all.some(el=>el.tagName==='strong'&&el.textContent==='Verified'));assert.ok(all.some(el=>el.tagName==='blockquote'&&el.textContent==='Delivered'));
  assert.equal(all.some(el=>['img','script'].includes(el.tagName)),false);
  const actions=[];w.openArtifact=path=>actions.push(['file',path]);w.navigate=url=>actions.push(['web',url]);
  const links=descendants(trace).filter(el=>['button','a'].includes(el.tagName)&&(el.dataset.artifactPath||el.dataset.webUrl));links[0].listeners.click();links[1].listeners.click();assert.deepEqual(actions,[['file','src/app.js'],['web','https://example.com/report']]);
  f.setProject({id:'B',root_path:'/work/B'});links[0].listeners.click();links[1].listeners.click();assert.equal(actions.length,2,'detached links cannot act on another project');
  const shell=descendants(trace).find(el=>el.className==='activity-row');shell.children[0].listeners.click();const pre=descendants(shell).find(el=>el.tagName==='pre');assert.equal(pre.textContent,'**RAW SHELL** <img onerror=bad>');assert.equal(descendants(pre).length,0);
});

test('activity preserves actual message identity across diagnostics and tool settlement; distinct messages do not glue',()=>{
  const f=fixture(),p=new f.context.window.BotsTeamActivity.Projection(),out=new Element();let id=0;
  const add=(type,payload)=>p.ingest({id:++id,type,run_id:'r',task_id:'worker',payload:typeof payload==='object'?JSON.stringify(payload):payload});
  add('assistant_message_start',{index:1});add('text_delta','**One');add('tool_execution_end',{toolName:'read',toolCallId:'read',args:{path:'real.ts'},summary:'PRIVATE FILE BODY'});add('text_delta',' message**');add('assistant_message_end',{index:1});add('assistant_message_start',{index:2});add('text_delta','Next message');add('assistant_message_end',{index:2});
  const speech=p.tasks.get('worker').runs.get('r').entries.filter(e=>e.kind==='text');assert.deepEqual(Array.from(speech,e=>e.text),['**One message**','Next message']);
  p.render(out,'worker','r',{english:true});assert.ok(descendants(out).some(el=>el.tagName==='strong'&&el.textContent==='One message'));assert.doesNotMatch(out.textContent,/PRIVATE/);
});

test('legacy activity thinking and diagnostic events do not split continuous speech',()=>{
 const f=fixture(),p=new f.context.window.BotsTeamActivity.Projection(),out=new Element();
 for(const [id,type,payload] of [[1,'text_delta','**Same'],[2,'thinking_delta','reason'],[3,'context_usage','{}'],[4,'text_delta',' speech**']])p.ingest({id,type,run_id:'r',task_id:'worker',payload});
 assert.deepEqual(Array.from(p.tasks.get('worker').runs.get('r').entries.filter(e=>e.kind==='text'),e=>e.text),['**Same speech**']);
 p.render(out,'worker','r',{english:true,status:'running',live:true});assert.match(out.textContent,/Waiting for the model/);assert.doesNotMatch(out.textContent,/Thinking/);
});

test('default browser menu only opens after selection and ignores a stale project or chat',async()=>{
  const f=fixture(),w=f.workbench(),opened=[];f.context.URL=URL;let choice={action:'cancel'},release;
  f.context.window.webkit={messageHandlers:{webLinkMenu:{postMessage:async()=>choice},openWebExternal:{postMessage:async({url})=>opened.push(url)}}};
  await w.openLinkMenu('https://example.com/report');assert.deepEqual(opened,[]);assert.equal(f.requests.length,0);
  choice={action:'open'};await w.openLinkMenu('https://example.com/report');assert.deepEqual(opened,['https://example.com/report']);
  f.context.window.webkit.messageHandlers.webLinkMenu.postMessage=()=>new Promise(resolve=>{release=resolve;});
  const pending=w.openLinkMenu('https://example.com/late');f.setProject({id:'B',root_path:'/work/B'});release({action:'open'});await pending;assert.equal(opened.length,1);
  assert.equal(w.previewPath,'','external opening never navigates the right panel');
});

test('external SSH localhost uses the existing forward, never a wrong-machine fallback',async()=>{
  const f=fixture(),w=f.workbench(),opened=[];f.context.URL=URL;
  f.setProject({id:'remote',workspace:{kind:'ssh',canonical_root:'/srv/app'}});
  f.context.window.webkit={messageHandlers:{webLinkMenu:{postMessage:async()=>({action:'open'})},openWebExternal:{postMessage:async({url})=>opened.push(url)}}};
  f.setAPI(async()=>response({url:'http://127.0.0.1:4545/report'}));
  await w.openLinkMenu('http://localhost:3000/report');assert.equal(f.requests[0].url,'/api/browser/forward');assert.equal(f.requests[0].options.body.project_id,'remote');assert.deepEqual(opened,['http://127.0.0.1:4545/report']);
  f.setAPI(async()=>response({error:'forward unavailable'},false));await w.openLinkMenu('http://localhost:3000/report');assert.equal(opened.length,1);assert.match(f.notices.at(-1)[0],/forward unavailable/);
});

test('expanded tool details use labelled parameters and results without exposing file bodies',()=>{
  const f=fixture(),A=f.context.window.BotsTeamActivity,row=new Element();
  const call=A.merge(null,{type:'tool_execution_end',payload:JSON.stringify({toolName:'bash',toolCallId:'bash',args:{command:'echo ok\npwd'},summary:'ok\n/work/A',exitCode:0})});
  row._open=true;A.renderTool(row,call,{english:true,status:'completed'});
  const fields=descendants(row).filter(el=>el.tagName==='dt');assert.deepEqual(fields.map(el=>el.textContent),['Command']);assert.match(row.textContent,/echo ok\npwd/);assert.match(row.textContent,/exit 0/);assert.ok(descendants(row).some(el=>el.className==='activity-output'));
  assert.equal(descendants(row).filter(el=>el.className==='activity-result-status').length,0,'expanded output does not repeat the header status');
  assert.equal((row.textContent.match(/Succeeded · exit 0/g)||[]).length,1);
  const read=A.merge(null,{type:'tool_execution_end',payload:JSON.stringify({toolName:'read',toolCallId:'read',args:{path:'src/app.js',offset:0,limit:20},summary:'PRIVATE FILE BODY'})});
  A.renderTool(row,read,{english:true,status:'completed'});assert.match(row.textContent,/Requested range.*offset 0 · limit 20/);assert.doesNotMatch(row.textContent,/PRIVATE FILE BODY/);
  assert.equal(descendants(row).some(el=>el.className==='activity-result'),false,'file tools do not add an empty result card');
});

test('a stale Markdown web link cannot open an external menu in another scope',()=>{
  const f=fixture(),w=f.workbench(),out=new Element(),menus=[];f.context.window.workbench=w;
  f.context.window.BotsTeamMessages.render(out,'[report](https://example.com/report)',{openUrlMenu:url=>menus.push(url)});
  const link=descendants(out).find(el=>el.tagName==='a');link.listeners.contextmenu({preventDefault(){}});assert.equal(menus.length,1);
  f.setProject({id:'B',root_path:'/work/B'});link.listeners.contextmenu({preventDefault(){}});assert.equal(menus.length,1);
});

test('dense inspector removes only duplicate briefs and empty live delivery sections',async()=>{
  const f=fixture(),task={id:'short',project_id:'A',assigned_employee_id:'fe',status:'running',title:'能不能build 安卓apk',description:'能不能build 安卓apk'};
  const w=new f.context.window.BotsTeamWorkbench({...f.options,task:()=>task,employee:()=>({id:'fe',name:'Frontend',role:'frontend'})});w.init();
  await w.inspectMember(task.id);const root=f.el('workbench-member-container');
  assert.equal(root.textContent.split(task.title).length,2,'the exact request appears once');
  assert.doesNotMatch(root.textContent,/Task Brief & Acceptance|Deliverables & Output/);
  task.acceptance='The APK must exist';await w.renderMember(task.id);assert.match(root.textContent,/The APK must exist/);
  delete task.acceptance;task.description='Use the existing Android build configuration';await w.renderMember(task.id);assert.match(root.textContent,/Use the existing Android build configuration/);
  task.status='completed';task.result_summary='Build remains blocked';await w.renderMember(task.id);assert.match(root.textContent,/Deliverables & Output.*Build remains blocked/);
});

test('SSH build artifact paths render one explicit download per message without text reads or trusting the file listing', async () => {
  const f=fixture(),root='/home/chi/workspace/skislope',relative='app/build/outputs/apk/debug/app-debug.apk',downloads=[];
  f.setProject({id:'R',workspace:{kind:'ssh',canonical_root:root}});f.options.download=p=>downloads.push(p);
  const w=f.workbench();w.reset(f.options.project());w.setFiles([]);
  const container=new Element();
  f.context.window.BotsTeamMessages.render(container,`已生成：\n\n\`${root}/${relative}\`\n\n[APK](${root}/${relative})\n\n路径 ${root}/${relative}。`,w.messageOptions(false));
  const buttons=descendants(container).filter(el=>el.className?.includes('message-download-link'));
  // The same artifact mentioned three times gets one download control, not three.
  assert.equal(buttons.length,1);assert.equal(downloads.length,0,'rendering never downloads automatically');
  for(const b of buttons){assert.match(b.attributes['aria-label'],/下载/);assert.doesNotMatch(b.textContent,/↓ 下载/,'a labelled link does not repeat the action');assert.match(b.title,/SSH/);b.listeners.click();}
  assert.deepEqual(downloads,[relative]);assert.equal(f.requests.length,0);
  await w.openArtifact(root+'/'+relative);assert.equal(downloads.at(-1),relative);assert.ok(!f.notices.some(n=>n[0]==='source'),'APK never opened as text');
  const rejected=new Element();f.context.window.BotsTeamMessages.render(rejected,'`/outside/app.apk` [escape](../app.apk) `javascript:app.apk`',w.messageOptions());
  assert.equal(descendants(rejected).filter(el=>el.className?.includes('message-download-link')).length,0);
  f.setProject({id:'other',root_path:'/other'});buttons[0].listeners.click();assert.equal(downloads.length,2,'stale project download is ignored');
});

for (const fallback of [false, true]) test(`SSH code block artifacts keep literal code and offer scoped downloads (${fallback ? 'fallback' : 'marked'})`, () => {
  const f=fixture(),root='/home/chi/workspace/skislope',relative='app/build/outputs/apk/debug/app-debug.apk',full=root+'/'+relative,downloads=[];
  let chat='one';
  f.setProject({id:'R',workspace:{kind:'ssh',canonical_root:root}});f.options.download=p=>downloads.push(p);f.options.browserContext=()=>({conversation_id:chat});
  if(fallback){f.context.marked=undefined;f.context.window.marked=undefined;}
  const w=f.workbench();w.reset(f.options.project());w.setFiles([]);
  const render=(text,english=false)=>{const el=new Element();f.context.window.BotsTeamMessages.render(el,text,w.messageOptions(english));return el;};
  const buttons=el=>descendants(el).filter(child=>child.className?.includes('message-download-link'));
  const formats=[`\`\`\`\n${full}\n\`\`\``,`\`\`\`text\n${full}\n\`\`\``,`\`\`\`sh\n${relative}\n\`\`\``];
  if(!fallback)formats.push(`    ${full}`,`~~~text\n${full}\n~~~`);
  for(const text of formats){
    const el=render(text),links=buttons(el),pre=descendants(el).find(child=>child.tagName==='pre');
    assert.equal(links.length,1,text);assert.equal(links[0].textContent,'↓ 下载');assert.equal(links[0].dataset.artifactPath,relative);
    assert.equal(pre.textContent.trim(),text.includes(full)?full:relative,'download labels never alter the code');
    assert.equal(descendants(pre).some(child=>child.tagName==='button'),false);
    links[0].listeners.click();assert.equal(downloads.at(-1),relative);
  }
  const before=downloads.length,multi=render(`\`\`\`text\n${full}\n./${relative}\nrelease/app.aab\n\`\`\``,true);
  assert.deepEqual(buttons(multi).map(button=>button.dataset.artifactPath),[relative,'release/app.aab'],'equivalent paths are offered once per block');
  assert.match(buttons(multi)[0].textContent,/Download/);assert.equal(downloads.length,before,'rendering never downloads automatically');
  const unsafe=['/outside/app.apk',root+'-other/app.apk','../app.apk','%2e%2e/app.apk','javascript:app.apk','https://example.com/app.apk',
    `scp chi@192.168.1.201:${full} .`,`cp source.apk ${relative}`,'echo app.apk','const file = "app.apk";','<script>app.apk</script>'];
  for(const line of unsafe){
    const el=render(`\`\`\`sh\n${line}\n\`\`\``);
    assert.equal(buttons(el).length,0,line);assert.equal(descendants(el).find(child=>child.tagName==='pre').textContent.trim(),line);
  }
  const stale=buttons(multi)[0];chat='two';stale.listeners.click();assert.equal(downloads.length,before,'old chat buttons cannot download');
  chat='one';f.setProject({id:'other',workspace:{kind:'ssh',canonical_root:root}});stale.listeners.click();assert.equal(downloads.length,before,'old project buttons cannot download');
  f.setProject({id:'local',root_path:root});w.reset(f.options.project());const local=buttons(render(`\`\`\`\n${full}\n\`\`\``));assert.equal(local.length,1);assert.doesNotMatch(local[0].title,/SSH/);
  assert.equal(f.requests.length,0,'rendering and mocked clicks never read binary files as text');
});

test('download buttons await the real callback and display pending and failed status without duplicating a code path', async () => {
  const f=fixture(),container=new Element();let resolve,count=0;
  f.setProject({id:'R',workspace:{kind:'ssh',canonical_root:'/srv/app'}});
  f.options.download=()=>{count++;return new Promise(done=>{resolve=done;});};
  const w=f.workbench();w.reset(f.options.project());
  f.context.window.BotsTeamMessages.render(container,'```text\n/srv/app/out/app.apk\n```',w.messageOptions(false));
  const button=descendants(container).find(el=>el.className?.includes('message-download-link'));
  assert.equal(container.textContent.split('/srv/app/out/app.apk').length,2,'the path is shown only in the code block');
  const pending=button.listeners.click();assert.equal(button.disabled,true);assert.match(button.textContent,/检查中/);
  button.listeners.click();assert.equal(count,1,'double click never starts another check');
  resolve({error:'SSH 未连接，请重新连接。'});await pending;
  assert.equal(button.disabled,false);assert.equal(button.textContent,'↓ 下载');
  const status=descendants(container).find(el=>el.className==='message-download-status');
  assert.equal(status.hidden,false);assert.match(status.textContent,/SSH 未连接/);
  const retry=button.listeners.click();resolve({status:'started'});await retry;
  assert.equal(status.hidden,true,'retry clears the prior failure');assert.equal(count,2);
});

test('local artifacts offer device downloads and SSH callbacks remain scoped to the current chat', () => {
  const f=fixture(),downloads=[],container=new Element();let chat='one';f.options.download=p=>downloads.push(p);f.options.browserContext=()=>({conversation_id:chat});
  const w=f.workbench();w.reset(f.options.project());f.context.window.BotsTeamMessages.render(container,'`/work/A/app.apk`',w.messageOptions());
  assert.equal(descendants(container).filter(el=>el.className?.includes('message-download-link')).length,1);
  f.setProject({id:'R',workspace:{kind:'ssh',canonical_root:'/srv/app'}});w.reset(f.options.project());f.context.window.BotsTeamMessages.render(container,'[APK](/srv/app/app.apk)',w.messageOptions());
  const button=descendants(container).find(el=>el.className?.includes('message-download-link'));chat='two';button.listeners.click();assert.deepEqual(downloads,[]);
});
test('code spans and plain-text paths link only exact project files and expose the file menu',()=>{
  const f=fixture(),container=new Element(),opens=[],menus=[];
  const files=new Set(['src/app.js','docs/guide.md','README.md','build/app.apk']);
  f.context.window.BotsTeamMessages.render(container,'Edited `src/app.js:12`, `notes` and `src/other.js`. See docs/guide.md, /work/A/README.md。 Not lib/missing.js or foo.bar, nor docs/guide.mdx.',
    {root:'/work/A',files,open:p=>opens.push(p),fileMenu:p=>menus.push(p)});
  const buttons=descendants(container).filter(el=>el.tagName==='button');
  assert.deepEqual(buttons.map(b=>b.dataset.artifactPath),['src/app.js','docs/guide.md','README.md']);
  assert.equal(buttons[0].children[0].tagName,'code');assert.equal(buttons[0].textContent,'src/app.js:12');
  assert.equal(buttons[2].textContent,'/work/A/README.md');
  assert.ok(descendants(container).some(el=>el.tagName==='code'&&el.textContent==='src/other.js'),'unknown code spans stay code');
  assert.match(container.textContent,/Not lib\/missing\.js or foo\.bar, nor docs\/guide\.mdx\./);
  buttons[1].listeners.click();let prevented=0;buttons[0].listeners.contextmenu({preventDefault(){prevented++;}});
  assert.deepEqual(opens,['docs/guide.md']);assert.deepEqual(menus,['src/app.js']);assert.equal(prevented,1);
  const unknown=new Element();f.context.window.BotsTeamMessages.render(unknown,'`src/app.js` docs/guide.md',{root:'/work/A',files:null,open:()=>{}});
  assert.equal(descendants(unknown).filter(el=>el.tagName==='button').length,0,'without a loaded file list nothing is guessed');
  const md=new Element();f.context.window.BotsTeamMessages.render(md,'[guide](docs/guide.md) [gone](gone.md)',{root:'/work/A',files,open:()=>{},fileMenu:p=>menus.push(p)});
  const [linked,missing]=descendants(md).filter(el=>el.tagName==='button');linked.listeners.contextmenu({preventDefault(){}});
  assert.equal(missing.listeners.contextmenu,undefined,'missing files get no OS actions');assert.deepEqual(menus,['src/app.js','docs/guide.md']);
});
test('file menu previews, copies, and asks the desktop host to reveal or open only project-relative paths',async()=>{
  const plain=v=>JSON.parse(JSON.stringify(v)),f=fixture(),w=f.workbench(),choices=[],actions=[],copied=[];
  f.context.window.webkit={messageHandlers:{fileLinkMenu:{postMessage:async value=>{actions.push(['menu',value]);return {action:choices.shift()};}},fileAction:{postMessage:async value=>{actions.push(['action',value]);if(value.action==='open'&&value.path==='run.sh')throw new Error("Error invoking remote method 'botsteam:file-action': Error: executable or script files can only be shown in Finder");return {ok:true,name:value.path.split('/').at(-1)};}}}};
  f.context.navigator={clipboard:{writeText:async text=>copied.push(text)}};
  w.reset(f.options.project());w.setFiles(['docs/guide.md','run.sh','index.html']);
  choices.push('reveal','open','copy-full','copy-relative','cancel');
  for(let i=0;i<5;i++)await w.openFileMenu('/work/A/docs/guide.md');
  assert.deepEqual(plain(actions.filter(a=>a[0]==='action').map(a=>a[1])),[{project_id:'A',path:'docs/guide.md',action:'reveal',remote:false},{project_id:'A',path:'docs/guide.md',action:'open',remote:false}]);
  assert.deepEqual(plain(actions[0][1]),{remote:false,language:'en'});
  assert.deepEqual(copied,['/work/A/docs/guide.md','docs/guide.md']);
  choices.push('open');await w.openFileMenu('run.sh');assert.match(f.notices.at(-1)[0],/can only be shown in the file manager, not opened/);assert.equal(f.notices.at(-1)[1],true);
  for(const [platform,name] of [['darwin','Finder'],['win32','File Explorer']]){f.context.document.documentElement={dataset:{desktopPlatform:platform}};assert.equal(w.fileActionError(new Error('executable or script files can only be shown in the file manager')),`Executables and scripts can only be shown in ${name}, not opened.`);}
  delete f.context.document.documentElement;
  const before=actions.length;await w.openFileMenu('../etc/passwd');await w.openFileMenu('https://x/a');assert.equal(actions.length,before,'invalid targets never reach the host');
  choices.push('preview');await w.openFileMenu('index.html');assert.ok(f.requests.some(r=>r.url.includes('/api/preview?project_id=A&path=index.html')));
  f.setProject({id:'remote',workspace:{kind:'ssh',canonical_root:'/srv/app'}});w.reset(f.options.project());
  choices.push('reveal');await w.openFileMenu('/srv/app/out/report.pdf');
  assert.deepEqual(plain(actions.at(-1)),['action',{project_id:'remote',path:'out/report.pdf',action:'reveal',remote:true}]);assert.deepEqual(plain(actions.at(-2)[1]),{remote:true,language:'en'});
  assert.match(f.notices.at(-2)[0],/Downloading out\/report\.pdf from the SSH host/);assert.match(f.notices.at(-1)[0],/Downloaded to this computer: report\.pdf/);
  let release;f.context.window.webkit.messageHandlers.fileLinkMenu.postMessage=()=>new Promise(r=>{release=r;});
  const late=w.openFileMenu('out/report.pdf');f.setProject({id:'B',root_path:'/work/B'});release({action:'open'});await late;
  assert.equal(actions.at(-1)[1].path,'out/report.pdf');assert.equal(actions.filter(a=>a[0]==='action').length,4,'a menu answered after a project switch does nothing');
});
test('code copy preserves literal source, awaits clipboard, retries failures and works without the lexer', async()=>{
  for (const fallback of [false,true]) {
    const f=fixture(),container=new Element(),writes=[];let resolve;
    if(fallback) f.context.marked=undefined;
    f.context.navigator={clipboard:{writeText:text=>{writes.push(text);return new Promise(done=>{resolve=done;});}}};
    const source='<script>literal & 雪</script>\n  indented';
    f.context.window.BotsTeamMessages.render(container,'```html\n'+source+'\n```',{english:true});
    const button=descendants(container).find(el=>el.className==='message-code-copy'),code=descendants(container).find(el=>el.tagName==='pre').children[0];
    assert.ok(button);const pending=button.listeners.click();assert.equal(button.disabled,true);assert.equal(button.textContent,'Copy code');
    await button.listeners.click();assert.equal(writes.length,1);assert.equal(writes[0],code.textContent);assert.equal(writes[0].trimEnd(),source);
    resolve();await pending;assert.equal(button.textContent,'Copied');assert.equal(button.disabled,false);
    f.context.navigator.clipboard.writeText=async()=>{throw new Error('denied');};await button.listeners.click();assert.equal(button.textContent,'Copy failed · retry');assert.equal(button.disabled,false);
    f.context.navigator.clipboard.writeText=async text=>{writes.push(text);};await button.listeners.click();assert.equal(button.textContent,'Copied');
  }
});

test('streaming Markdown reuses stable blocks but refreshes code copy and scope-bound actions', async()=>{
  const f=fixture(),container=new Element(),copied=[],create=f.document.createElement;
  const equal=(a,b)=>!!b&&['tagName','className','_text','href','rel','type'].every(key=>a[key]===b[key])&&JSON.stringify(a.attributes)===JSON.stringify(b.attributes)&&JSON.stringify(a.dataset)===JSON.stringify(b.dataset)&&a.children.length===b.children.length&&a.children.every((child,i)=>equal(child,b.children[i]));
  f.document.createElement=tag=>{const el=create(tag);el.isEqualNode=other=>equal(el,other);return el;};
  f.context.navigator={clipboard:{writeText:async value=>copied.push(value)}};
  const render=(code,tail,version='A:chat')=>f.context.window.BotsTeamMessages.render(container,`Intro stable\n\n\`\`\`js\n${code}\n\`\`\`\n\n${tail}`,{english:true,version});
  render('const value = 1;','Tail');
  const intro=container.children[0],toolbar=container.children[1],pre=container.children[2];
  render('const value = 1;','Tail grows');
  assert.equal(container.children[0],intro);assert.equal(container.children[1],toolbar);assert.equal(container.children[2],pre);
  render('const value = 2;','Tail grows');
  assert.equal(container.children[0],intro);assert.notEqual(container.children[1],toolbar);assert.notEqual(container.children[2],pre);
  await descendants(container).find(el=>el.className==='message-code-copy').listeners.click();assert.equal(copied.at(-1),'const value = 2;');
  render('const value = 2;','Tail grows','A:other-chat');assert.notEqual(container.children[0],intro);
});

test('a growing reply builds only the changed blocks and still matches a full render', ()=>{
  const f=fixture(),create=f.document.createElement;let built=0;
  f.document.createElement=tag=>{built++;return create(tag);};
  const options={english:true,version:'A:chat',root:'/w',download:async()=>({})};
  const render=(target,text)=>{built=0;f.context.window.BotsTeamMessages.render(target,text,options);return built;};
  const full=text=>{const fresh=new Element();render(fresh,text);return fresh;};
  const shape=el=>[el.tagName,el.className,el._text,el.children.map(shape)];
  const head=Array.from({length:40},(_,i)=>`Paragraph ${i} with **bold** text`).join('\n\n')+'\n\nGet dist/app.apk now\n\n',live=new Element();
  const first=render(live,head+'tail'),kept=live.children[0];
  assert.ok(render(live,head+'tail grows')<first/10,'finished blocks must not be built again');
  assert.equal(live.children[0],kept);
  // A repeated artifact below a reused block stays a plain link, as in one pass.
  render(live,head+'tail grows\n\nagain dist/app.apk');
  assert.deepEqual(shape(live),shape(full(head+'tail grows\n\nagain dist/app.apk')));
  // A late reference definition turns earlier text into a link.
  render(live,'See [docs]\n\nnext');const late='See [docs]\n\nnext\n\n[docs]: https://example.com/x\n';
  render(live,late);assert.deepEqual(shape(live),shape(full(late)));
  // Shorter text, and nodes another owner replaced, are rendered in full again.
  render(live,'Paragraph\n\ntwo');live.replaceChildren(create('p'));render(live,'Paragraph\n\ntwo\n\nthree');
  assert.deepEqual(shape(live),shape(full('Paragraph\n\ntwo\n\nthree')));
  render(live,'Paragraph');assert.equal(live.children.length,1);
});

test('stopped main chats keep a continuous inspector across new tasks without mixing members or conversations', async () => {
  for(const [channel,mode] of [['project','leader'],['project','direct'],['direct','direct']]) {
    const f=fixture(),old={id:'old',project_id:'A',conversation_id:'chat',channel,mode,assigned_employee_id:'main',title:'First request',description:'First request',status:'running',created_at:'2026-01-01T00:00:00Z'};
    const next={...old,id:'next',title:'New request',description:'New request',created_at:'2026-01-01T00:01:00Z'},child={...old,id:'child',parent_id:'old',assigned_employee_id:'worker'};
    const tasks=[old,child,{...old,id:'foreign',project_id:'B'},{...old,id:'other',conversation_id:'other',assigned_employee_id:'other'}];
    Object.assign(f.options,{tasks:()=>tasks,task:id=>tasks.find(task=>task.id===id)});
    const w=f.workbench();w.reset(f.options.project());w.tab='member';
    const event=(id,task_id,type,payload)=>w.event({id,task_id,run_id:task_id+'-run',type,payload:typeof payload==='string'?payload:JSON.stringify(payload)});
    event(1,'old','text_delta','Before stopping.');event(2,'old','tool_execution_start',{toolName:'read',toolCallId:'read',args:{path:'before.js'}});
    event(3,'child','text_delta','Private member work.');event(4,'foreign','text_delta','Foreign project work.');event(5,'other','text_delta','Other chat work.');
    await w.inspectMember('old');const trace=w.memberView.trace;
    old.status='cancelled';event(6,'old','task_cancelled',{});tasks.push(next);event(7,'next','text_delta','After stopping, same main chat.');
    await w.renderMember(w.inspectedTaskID);
    assert.equal(w.memberView.trace,trace,'new tasks retain the main inspector DOM');assert.equal(w.inspectedTaskID,'next','the existing main inspector follows the latest root');
    assert.match(trace.textContent,/Before stopping\..*After stopping, same main chat\./s);assert.doesNotMatch(trace.textContent,/Private member|Foreign project|Other chat/);
    const before=descendants(trace).find(node=>node.className==='activity-heading');before.listeners.click();
    await w.inspectMember('next');assert.equal(w.memberView.trace,trace);assert.equal(descendants(trace).find(node=>node.className==='activity-heading').attributes['aria-expanded'],'true');
    event(8,'next','text_delta',' Continued live.');await new Promise(resolve=>setTimeout(resolve,70));assert.match(trace.textContent,/Continued live\./);
    await w.inspectMember('child');assert.doesNotMatch(w.memberView.trace.textContent,/Before stopping|After stopping/);assert.match(w.memberView.trace.textContent,/Private member work\./);
    clearTimeout(w._memberUpdateTimer);
  }
});

test('a team member opens as conclusion, files, verification and open items; brief, reply and execution are folds',async()=>{
  const f=fixture();for(const file of ['pipeline.js','team-block.js','member-detail.js','delivery.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),f.context);
  const task={id:'m1',parent_id:'root',project_id:'A',assigned_employee_id:'fe',status:'failed',title:'Orders page',description:'Build the page',acceptance:'Renders 422',result_summary:'## Report\nFull member reply text.',created_at:'2026-01-01T00:00:00Z',updated_at:'2026-01-01T00:03:12Z'};
  f.setAPI(async url=>url==='/api/tasks/m1'?response({id:'m1',project_id:'A',handoff:{summary:'Added **max_rows** check.',changed_files:['/work/A/web/Orders.tsx','web/Orders.tsx','web/api.go'],test_evidence:'Engine observed 2 writes.',unresolved_issues:'- pagination'}}):response({}));
  const delivery=new f.context.window.BotsTeamDelivery({...f.options,open(){}}),cont=[],retry=[];
  f.options.openTurn=(...args)=>f.notices.push(['turn',...args]);
  const w=new f.context.window.BotsTeamWorkbench({...f.options,task:()=>task,reply:()=>task.result_summary,employee:()=>({id:'fe',name:'Frontend',role:'frontend'}),delivery:()=>delivery,continue:id=>cont.push(id),retry:id=>retry.push(id)});w.init();
  const settle=async()=>{for(let i=0;i<6;i++)await new Promise(resolve=>setImmediate(resolve));};
  await w.inspectMember('m1');await settle();
  const view=()=>f.el('workbench-member-container').children[0],text=view().textContent,at=label=>text.indexOf(label);
  const order=['Let it continue','Conclusion','Changed files · 2','Verification','Open items','Task brief','Full reply','Execution · 0 steps'];
  assert.ok(order.every(label=>at(label)>=0),text);
  assert.deepEqual([...order].sort((a,b)=>at(a)-at(b)),order,'decision under the header, then handoff sections, then folds');
  assert.match(text,/From tool records/);assert.match(text,/3m 12s/);assert.match(text,/Reassign…/);
  const diff=descendants(view()).filter(el=>el.className?.split(/\s+/).includes('member-handoff-diff'));assert.equal(diff.length,2,'changed files are de-duplicated');
  diff[0].listeners.click();assert.deepEqual(f.notices.at(-1),['turn','web/Orders.tsx','m1','A']);
  const folds=()=>descendants(view()).filter(el=>el.tagName==='details');
  assert.deepEqual(folds().map(el=>[el.className,!!el.open]),[['member-fold member-fold-brief',false],['member-fold member-fold-reply',true],['member-fold member-fold-trace',true]],'a settled member opens the full reply and still leads to its actual execution');
  folds()[1].open=true;folds()[1].listeners.toggle();
  task.result_summary='## Report\nFull member reply text, revised.';await w.renderMember('m1');await settle();
  assert.equal(folds()[1].open,true,'a fold the user opened stays open across re-renders');
  descendants(view()).find(el=>el.tagName==='button'&&el.textContent==='Let it continue').listeners.click();assert.deepEqual(cont,['m1']);
  const traceFold=()=>folds().find(el=>el.className==='member-fold member-fold-trace');traceFold().open=false;traceFold().listeners.toggle();
  task.status='running';task.updated_at='2026-01-01T00:04:00Z';await w.renderMember('m1');
  assert.equal(traceFold().open,false,'same-task status changes retain the reader\'s own execution disclosure');
});

test('assignment brief shows completed upstream findings once and opens the real source',async()=>{
  const f=fixture();vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/member-detail.js'),'utf8'),f.context);
  const scope={project_id:'A',parent_id:'root',channel:'project',conversation_id:'chat'},dep={...scope,id:'decision',assigned_employee_id:'architect',status:'completed',title:'Select identity',result_summary:'Use stable item IDs.'};
  const task={...scope,id:'client',assigned_employee_id:'frontend',status:'pending',title:'Client',description:'Use the contract for row selection.',dependency_task_ids:['decision','decision','foreign','failed','pending','missing']};
  const tasks=new Map([task,dep,{...dep,id:'foreign',conversation_id:'different',result_summary:'Other chat secret'},{...dep,id:'failed',status:'failed',result_summary:'Rejected result'},{...dep,id:'pending',status:'pending',result_summary:'Not settled'}].map(row=>[row.id,row]));
  const w=new f.context.window.BotsTeamWorkbench({...f.options,task:id=>tasks.get(id),employee:id=>({id,name:id,role:id})});w.init();await w.inspectMember('client');
  const box=()=>descendants(f.el('workbench-member-container')).find(el=>el.className==='member-fold member-fold-brief');
  assert.match(box().textContent,/Use the contract.*Upstream findings.*architect.*Select identity.*Use stable item IDs\./s);
  assert.equal(box().textContent.split('Use stable item IDs.').length,2);assert.doesNotMatch(box().textContent,/Other chat secret|Rejected result|Not settled/);
  const sourceButton=descendants(box()).find(el=>el.tagName==='button'&&el.textContent.includes('Select identity'));
  f.setProject({id:'B'});await sourceButton.listeners.click();assert.equal(w.inspectedTaskID,'client','stale source action stays fenced');
  f.setProject({id:'A'});await sourceButton.listeners.click();assert.equal(w.inspectedTaskID,'decision');
});

test('member detail shows one short conclusion, not another copy of the bounded summary',()=>{
  const f=fixture();for(const file of ['pipeline.js','team-block.js','member-detail.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),f.context);
  const D=f.context.window.BotsTeamMemberDetail,ctx={task:{id:'m1',result_summary:''},english:true,renderMessage:(el,text)=>{el.textContent=text;},localPath:p=>p,openDiff(){}};
  const render=handoff=>{const box=f.context.document.createElement('div');D.renderHandoff(box,handoff,'',ctx);return descendants(box).filter(el=>el.className==='member-handoff-headline').map(el=>el.textContent);};
  assert.deepEqual(render({headline:'Added the max_rows check.',summary:'Added the **max_rows** check.\n\nDetails follow.'}),['Added the max_rows check.']);
  assert.deepEqual(render({headline:'No defects in the delivered changes.',summary:'APPROVE\nNo defects in the delivered changes.'}),['No defects in the delivered changes.']);
  assert.deepEqual(render({headline:'Orders page returns 422 on oversize input.',summary:'## Report\nSee files.'}),['Orders page returns 422 on oversize input.']);
  ctx.task.result_summary='I will inspect the inputs.\n[bounded]';assert.deepEqual(render({summary:ctx.task.result_summary}),['No member conclusion was saved.']);
});

test('member detail never advertises a bounded legacy summary as a full reply',()=>{
  const f=fixture();vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/member-detail.js'),'utf8'),f.context);
  const root=f.context.document.createElement('div'),summary='Saved text\n[bounded]';
  f.context.window.BotsTeamMemberDetail.render(root,{task:{status:'completed',result_summary:summary},english:true,renderMessage:(el,text)=>{el.textContent=text;},open:{},trace:f.context.document.createElement('div')});
  assert.match(root.textContent,/Saved summary · not the full reply/);assert.doesNotMatch(root.textContent,/Full reply|\[bounded\]/);
  assert.equal(descendants(root).find(el=>el.className==='member-fold member-fold-reply').open,true);
});

for (const fallback of [false,true]) test(`explicit SSH scp artifact commands offer a scoped download without changing or executing code (${fallback?'fallback':'marked'})`,async()=>{
  const f=fixture(),root='/home/chi/workspace/skislope',relative='app/build/outputs/apk/debug/app-debug.apk',full=root+'/'+relative,downloads=[];let chat='one';
  f.setProject({id:'R',workspace:{kind:'ssh',canonical_root:root,authority_id:'ssh-current'}});f.options.download=(...args)=>downloads.push(args);f.options.browserContext=()=>({conversation_id:chat});
  if(fallback){f.context.marked=undefined;f.context.window.marked=undefined;}
  const w=f.workbench(),command=`scp chi@192.168.1.201:${full} .`,container=new Element();
  f.context.window.BotsTeamMessages.render(container,`下载 APK：\n\n\`\`\`bash\n${command}\n\`\`\`\n\nAPK 约 66 MB。`,w.messageOptions(false));
  const buttons=descendants(container).filter(el=>el.className?.includes('message-download-link'));
  assert.equal(buttons.length,1);assert.equal(buttons[0].textContent,'↓ 下载');assert.equal(buttons[0].dataset.artifactPath,relative);
  assert.equal(descendants(container).find(el=>el.tagName==='code').textContent,command+(fallback?'\n':''));assert.deepEqual(downloads,[]);assert.equal(f.requests.length,0);
  await buttons[0].listeners.click();assert.equal(downloads.length,1);assert.equal(downloads[0][0],relative);
  assert.deepEqual(JSON.parse(JSON.stringify(downloads[0][1])),{user:'chi',host:'192.168.1.201',port:22});
  chat='two';await buttons[0].listeners.click();assert.equal(downloads.length,1,'old chat buttons cannot download');
  const parse=f.context.window.BotsTeamMessages.scpSource;
  assert.equal(parse(`scp -P 2222 chi@[2001:db8::1]:${full} ./`).port,2222);
  for(const bad of [`scp chi@host:${full} .; echo ok`,`scp chi@host:${full} . && whoami`,`scp chi@host:${full} /tmp/`, `scp -r chi@host:${full} .`,`scp chi@host:/tmp/$(id).apk .`,`scp chi@host:/tmp/*.apk .`,`scp chi@host:/tmp/a%20b.apk .`,`scp -P 0 chi@host:${full} .`])assert.equal(parse(bad),null,bad);
  for(const bad of [`scp chi@host:/outside/app.apk .`,`scp chi@host:${root}/../app.apk .`]){
    const rejected=new Element();f.context.window.BotsTeamMessages.render(rejected,`\`\`\`sh\n${bad}\n\`\`\``,w.messageOptions());assert.equal(descendants(rejected).filter(el=>el.className?.includes('message-download-link')).length,0);
  }
});

test('memory activity is one collapsed bar with resolved titles, no raw IDs or bodies, and opens user management',async()=>{
  const f=fixture(),events=[],requests=[];f.context.CustomEvent=class {constructor(type,options){this.type=type;this.detail=options.detail;}};f.context.window.dispatchEvent=event=>events.push(event);
  f.context.window.BotsTeamMemoryBar.reset();
  f.context.window.BotsTeamMemoryBar.configure({project:()=>'project-A',api:async(url,options)=>{requests.push({url,body:JSON.parse(JSON.stringify(options.body))});return {ok:true,status:200,json:async()=>({items:[{id:'memory-id',revision:2,state:'current',title:'Build steps',scope:'project',kind:'lesson',verification:'recorded',current_revision:2}]})};}});
  const projection=new f.context.window.BotsTeamActivity.Projection(),box=new Element();
  const event={id:1,task_id:'task',run_id:'run',type:'memory_recalled',payload:JSON.stringify([{id:'memory-id',revision:2,content:'PRIVATE_BODY'}])};
  projection.ingest(event);projection.ingest(event);projection.ingest({id:2,task_id:'task',run_id:'run',type:'memory_recalled',payload:JSON.stringify([{id:'memory-id',revision:2}])});
  projection.render(box,'task','run',{english:true,status:'completed'});
  assert.match(box.textContent,/Memory this turn · Provided references 1/);assert.equal(box.textContent.includes('memory-id'),false);assert.equal(box.textContent.includes('PRIVATE_BODY'),false);
  assert.equal(/adopted/i.test(box.textContent.replace('Provided is not adopted','')),false);
  assert.equal(requests.length,0,'collapsed bars do not resolve titles');
  descendants(box).find(node=>node.tagName==='button').listeners.click();
  assert.match(box.textContent,/Loading title/);
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(requests.length,1);assert.deepEqual(requests[0].body,{project_id:'project-A',task_id:'task',refs:[{id:'memory-id',revision:2}]});
  assert.match(box.textContent,/Build steps/);assert.match(box.textContent,/Team knowledge/);assert.match(box.textContent,/● Bot record \(unverified\)/);assert.match(box.textContent,/Full text provided/);
  assert.equal(box.textContent.includes('memory-id'),false);assert.equal(box.textContent.includes('lesson'),false);
  descendants(box).find(node=>node.tagName==='button'&&node.textContent==='View').listeners.click();
  assert.equal(events.length,1);assert.equal(events[0].detail.id,'memory-id');assert.equal(events[0].detail.revision,2);
  assert.equal(projection.memory('task'),projection.memory('task'),'turn-level view is memoized');
});

test('local artifact links bypass truncated file lists and never open APKs as text', async()=>{
  const f=fixture(),downloads=[];f.options.download=p=>downloads.push(p);
  const w=f.workbench();w.reset(f.options.project());w.setFiles([]);
  await w.openArtifact('/work/A/dist/app.apk');await w.openProjectFile('dist/app.apk');
  assert.deepEqual(downloads,['dist/app.apk','dist/app.apk']);assert.deepEqual(f.requests,[]);assert.deepEqual(f.notices,[]);
  const rejected=new Element();f.context.window.BotsTeamMessages.render(rejected,'[outside](/outside/app.apk) [escape](../app.apk) `javascript:app.apk`',w.messageOptions());
  assert.equal(descendants(rejected).filter(el=>el.className?.includes('message-download-link')).length,0);
});

test('desktop-local artifacts reveal via the restricted bridge with truthful captions, errors and stale guards', async()=>{
  const f=fixture(),calls=[];let finish,chat='one';f.options.browserContext=()=>({conversation_id:chat});
  f.document.documentElement={dataset:{desktopPlatform:'darwin'}};
  f.context.window.webkit={messageHandlers:{fileAction:{postMessage:value=>{calls.push(value);return Promise.resolve({ok:true});}}}};
  const w=f.workbench();w.reset(f.options.project());w.setFiles([]);f.options.download=p=>w.revealFile(p);
  const el=new Element();f.context.window.BotsTeamMessages.render(el,'[下载 APK](dist/app.apk)',w.messageOptions(false));
  const button=descendants(el).find(child=>child.className?.includes('message-download-link'));
  assert.match(button.attributes['aria-label'],/在 Finder 中显示/);assert.match(button.title,/在 Finder 中显示/);assert.match(button.textContent,/^下载 APK ?↗$/);assert.doesNotMatch(button.title,/SSH/);await button.listeners.click();
  assert.deepEqual(JSON.parse(JSON.stringify(calls)),[{project_id:'A',path:'dist/app.apk',action:'reveal',remote:false}]);
  assert.deepEqual(f.requests,[]);assert.equal((await w.revealFile('../escape.apk')).error,'Cannot reveal this local file.');
  f.context.window.webkit.messageHandlers.fileAction.postMessage=async()=>{throw new Error('project file not found');};
  const result=await button.listeners.click();const status=descendants(el).find(child=>child.className==='message-download-status');assert.equal(result,undefined);assert.equal(status.hidden,false);assert.match(status.textContent,/File not found/);
  f.context.window.webkit.messageHandlers.fileAction.postMessage=()=>new Promise(done=>{finish=done;});
  const pending=w.revealFile('dist/app.apk'),before=f.notices.length;chat='two';finish({ok:true});assert.equal(await pending,undefined);assert.equal(f.notices.length,before);
  const count=calls.length;await button.listeners.click();assert.equal(calls.length,count,'old conversation link cannot reveal');
});

test('Windows workspace roots accept native paths; POSIX roots keep rejecting backslashes',()=>{
  const f=fixture(),local=f.context.window.BotsTeamMessages.localPath;
  vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/turn-changes.js'),'utf8'),f.context);
  const receipt=f.context.window.BotsTeamTurnChanges.receiptPath;
  for(const root of ['C:\\Users\\me\\proj','C:\\Users\\me\\proj\\','c:/users/me/proj']){
    assert.equal(local('C:\\Users\\me\\proj\\src\\app.ts',root),'src/app.ts',root);
    assert.equal(local('c:/users/ME/proj/src/app.ts',root),'src/app.ts',root);
    assert.equal(local('src\\app.ts',root),'src/app.ts',root);
    assert.equal(receipt('C:\\Users\\me\\proj\\src\\app.ts',root),'src/app.ts',root);
    assert.equal(receipt('src\\app.ts',root),'src/app.ts',root);
    for(const raw of ['D:\\other\\x.ts','C:\\Users\\me\\projX\\a.ts','..\\x','src\\..\\..\\x','\\\\server\\share\\x']) {
      assert.equal(local(raw,root),null,`${root} ${raw}`); assert.equal(receipt(raw,root),null,`${root} ${raw}`);
    }
  }
  assert.equal(local('\\\\nas\\team\\proj\\docs\\a.md','\\\\nas\\team\\proj'),'docs/a.md');
  // macOS/Linux semantics are unchanged.
  assert.equal(local('a\\b','/work/A'),null); assert.equal(receipt('a\\b','/work/A'),null);
  assert.equal(receipt('/work/A/src/a.ts','/work/A'),'src/a.ts'); assert.equal(receipt('/WORK/A/src/a.ts','/work/A'),null);
  assert.equal(local('/WORK/A/x','/work/A'),null);
});
