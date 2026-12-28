const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const assert = require('node:assert/strict');
const { test } = require('node:test');
const root = path.resolve(__dirname, '..');

class Element {
  constructor(tag = 'div') {
    this.tagName = tag; this.children = []; this.value = ''; this._text = ''; this.style = {}; this.dataset = {};
    this.listeners = {}; this.attributes = {};
    this.scrollHeight = 500; this.scrollTop = 0; this.clientHeight = 500;
    const classes = new Set();
    this.classList = { add: v => classes.add(v), remove: v => classes.delete(v), contains: v => classes.has(v), toggle: (v, on) => on ? classes.add(v) : classes.delete(v) };
  }
  set textContent(text) { this._text = text; this.children = []; }
  get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
  get firstElementChild() { return this.children[0]; }
  get lastChild() { return this.children.at(-1); }
  get options() { return this.children; }
  appendChild(child) { if(child.parentElement)child.parentElement.children=child.parentElement.children.filter(node=>node!==child);this.children.push(child);child.parentElement=this;return child; }
  append(...children) { for(const child of children)this.appendChild(child); }
  replaceChildren(...children) { for(const child of this.children)child.parentElement=null;this.children=[];this._text='';this.append(...children); }
  addEventListener(name, callback) { this.listeners[name] = callback; }
  insertBefore(child, before) { if(child.parentElement)child.parentElement.children=child.parentElement.children.filter(node=>node!==child);const index=this.children.indexOf(before);this.children.splice(index<0?this.children.length:index,0,child);child.parentElement=this;return child; }
  remove() { if(this.parentElement)this.parentElement.children=this.parentElement.children.filter(child=>child!==this); }
  setAttribute(name, value) { this.attributes[name] = value; }
  getAttribute(name) { return this.attributes[name]; }
  removeAttribute(name) { delete this.attributes[name]; }
  focus() {}
  getBoundingClientRect() { return {top:0,bottom:this.clientHeight,height:this.clientHeight}; }
  querySelectorAll() { return []; }
  querySelector() { return null; }
  dispatchEvent(event) { this.listeners[event.type]?.(event); return true; }
}

function fixture(initialStorage = {}, markdown = false, scroll = false, windows = false) {
  const elements = new Map(); const writes = []; const taskWrites = []; const cancelWrites = []; const sources = []; const moves = []; let accept = true; let fileResponse, listResponse, saveResponse, taskResponse, fetchResponse, moveResponse;
  const timers = new Set();
  const storage = new Map([['botsteam_lang','en'], ...Object.entries(initialStorage)]);
  const document = { getElementById(id) { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); }, createElement: tag => new Element(tag), createElementNS: (_namespace, tag) => new Element(tag), querySelectorAll: () => [], querySelector: () => null };
  document.getElementById('chat-timeline').appendChild(new Element());
  const frames = [], observers = [];
  if (scroll) {
    const timeline = document.getElementById('chat-timeline'); let top = 0;
    timeline.clientHeight = 100; timeline.extraHeight = 0;
    Object.defineProperty(timeline, 'scrollHeight', {get: () => Math.max(100, timeline.children.length * 300 + timeline.extraHeight)});
    Object.defineProperty(timeline, 'scrollTop', {get: () => (top = Math.min(top, Math.max(0, timeline.scrollHeight - timeline.clientHeight))), set: value => {top = Math.max(0, Math.min(value, timeline.scrollHeight - timeline.clientHeight));}});
  }
  const pending = () => new Promise(() => {});
  const context = { console, document, TextEncoder, URL, URLSearchParams, navigator: { language: 'en' }, localStorage: { getItem: key => storage.get(key) || null, setItem: (key,value) => storage.set(key,value) }, setTimeout(callback,delay) {const timer={callback,delay};timers.add(timer);return timer;}, clearTimeout(timer) {timers.delete(timer);}, alert() {}, confirm: () => accept, EventSource: class { constructor(url) {this.url=url;this.listeners={};sources.push(this);} addEventListener(name,fn) {this.listeners[name]=fn;} close() {this.closed=true;} }, FormData: class {}, Event: class { constructor(type) { this.type = type; } }, fetch: async (url, options = {}) => {
    if (fetchResponse) return fetchResponse(url, options);
    if (url === '/api/direct') { const {employee_id}=JSON.parse(options.body); return {ok:true,json:async()=>({id:'direct_'+employee_id,root_path:'',default_employee_id:employee_id})}; }
    if (url === '/api/direct/attach') { const body=JSON.parse(options.body);moves.push(body);return moveResponse?moveResponse(body):{ok:true,json:async()=>({...body,conversation_id:'moved-'+body.employee_id})}; }
    if (url.startsWith('/api/file?')) return fileResponse ? fileResponse(url) : { ok: true, json: async () => ({ content: 'original common content', version: 'sha-common' }) };
    if (url.startsWith('/api/files?')) return listResponse ? listResponse(url) : pending();
    if (url === '/api/tasks' && options.method === 'POST') { taskWrites.push(JSON.parse(options.body)); return taskResponse ? taskResponse(url, options) : { ok: true, json: async () => ({ id: 'submitted' }) }; }
    if (url === '/api/team/stop') { taskWrites.push({url, ...JSON.parse(options.body)}); return {ok:true,json:async()=>({ok:true,stopped_count:1})}; }
    if (url === '/api/direct/stop') { taskWrites.push({url,...JSON.parse(options.body)});return {ok:true,json:async()=>({ok:true,task_ids:['stopped']})}; }
    if (/^\/api\/tasks\/[^/]+\/cancel$/.test(url)) { taskWrites.push({url});cancelWrites.push({url,body:JSON.parse(options.body)});return {ok:true,json:async()=>({ok:true})}; }
    if (url === '/api/file') { writes.push(JSON.parse(options.body)); return saveResponse ? saveResponse(url, options) : { ok: true, json: async () => ({ version: 'sha-edited' }) }; }
    return pending();
  } };
  let source = fs.readFileSync(path.join(root, 'web/app.js'), 'utf8');
  const marker = '  initSession();'; assert.equal(source.split(marker).length, 2, 'test entry point must be uniquely anchored');
  source = source.replace(marker, `  const seedTasks = tasks => { lastLoadedTasks = tasks; cancelTaskRead(); if(timelineLoad) {Object.assign(timelineLoad,{status:'ready',tasks:true,events:true,conversations:true});clearTimeout(timelineLoad.timer);} }; globalThis.harness = { switchProject, switchView, cancelTaskRead, filterAndRenderTimeline: (tasks) => { if(tasks) seedTasks(tasks); filterAndRenderTimeline(tasks); }, openFile, saveCurrentFile, renderTimeline: tasks => {seedTasks(tasks); renderTimeline(tasks); }, handleStreamEvent,
    apiFetch, startSSE, pollStatus, focusTask, copyReply, setClipboard: fn => {navigator.clipboard={writeText:fn};}, flushDrafts: () => composerDrafts.flush?.(),
    setWorkbench: value => {workbench=value;}, connection: () => streamState, simulateStartup: () => {viewSwitchSequence=0;},
    setupFileActions: postMessage => {window.webkit={messageHandlers:{fileAction:{postMessage}}};workbench=new window.BotsTeamWorkbench({project:()=>currentProject,language:()=>currentLang,notice:showNotice,browserContext});},
    hasUnsavedChanges, handleBeforeUnload, retryTimelineLoad, refreshRemoteTimeline, timelineLoadState:()=>timelineLoad?.status, setupConversations: () => { conversationsUI = new window.BotsTeamConversations({api:conversationHistoryAPI,project:()=>currentProject,language:()=>currentLang,icon:()=>{},onSelect:selectConversation,onLoaded:timelineConversationsLoaded,onLoadFailure:timelineConversationsFailed,notice:showNotice,rerender:renderConversationRail});conversationsUI.reset();return conversationsUI; },
    renderFileList, downloadRemote, markdownOptions, loadPluginsList, renderPluginsTable, loadFiles, loadTasks, loadProjects, updateWorkspaceUI, handleComposerKeydown, handleSendOrStop, saveComposerDraft, submitCurrentTask, submitSteer, currentSteerRoot, updateSendStopButton, stopCurrentTasks, openLoopTask,
    openRetry, continueTask,
    filterSidebar: query => {sidebarSearchQuery=query; renderSidebarBots();},
    renderTargetPicker, renderSidebarBots, selectConversation, employeeDisplayName, projectDisplayName, updateModelContextTip: (...args) => roleEditor().updateModelContextTip(...args), updateContextUI, changeBotWorkspace, openBotSettings, renderBotSwitcher: (...args) => roleEditor().renderList(...args), loadBotConfigIntoForm: id => roleEditor().load(id), saveBotConfiguration: () => roleEditor().save(), loadEmployees, employees: () => employees, renderHeroTeam, contextMeter: mainContextUI,
    setLanguageForTest: value => { currentLang = value; }, setProviders: value => { configuredProviders = value; },
    project: () => currentProject, view: () => currentView, setCurrentProject: p => { currentProject = p; },
    setProjects: p => { projects = p; }, setEmployees: e => { employees = e; }, setMCP: m => { mcpManager = m; }, setSettingsManager: m => { settingsManager = m; }, refs: () => taskCards, activeTasks: () => activeTaskIDs, setupTimelineScroll,
    installMemberSteer: () => { memberSteer = new window.BotsTeamMemberSteer({container:document.getElementById("chat-steer-target"),language:()=>currentLang,scope:()=>draftKey(),name:id=>id,changed:()=>{updateSendStopButton();scheduleTimelineRender();},notice:showNotice,dismiss:version=>{if(noticeVersion===version)showNotice("");},focus:()=>{},store:composerDrafts}); return memberSteer; },
    installTurnEvidence: () => { turnEvidenceUI = new window.BotsTeamTurnEvidence({api:apiFetch,project:()=>currentProject,scope:()=>draftKey(),language:()=>currentLang,name:id=>id,inspect:()=>{},restorePending:id=>!!turnRestoreUI?.pending?.(id)}); return turnEvidenceUI; },
    installPlanFirst: api => { planFirstUI = new window.BotsTeamPlanFirst.PlanFirst({api,language:()=>currentLang,name:id=>id,notice:showNotice,confirm:()=>true,render:()=>{},refresh:()=>{},storage:null}); return planFirstUI; },
    installReviewComments: () => { reviewComments = new window.BotsTeamReviewComments.ReviewComments({language:()=>currentLang,scope:()=>draftKey(),change:updateSendStopButton,notice:showNotice}); return reviewComments; }, sendTurnReview,
    sideChatTarget, sideChatBlocked, setSessionWorkspace: value => { sessionWorkspace = value; }, turnNumber, loadEarlierTurns, ensureTaskLoaded, conversationTarget, isSingleBotChat, lastTasks: () => lastLoadedTasks,
    installTurnRestore: () => { turnRestoreUI = new window.BotsTeamTurnRestore({api:apiFetch,language:()=>currentLang,project:()=>currentProject,notice:showNotice,turnNumber}); turnRestoreUI.on(()=>scheduleTimelineRender()); return turnRestoreUI; } };`);
  context.window={addEventListener(){}};
  if (scroll) { context.window.requestAnimationFrame = fn => frames.push(fn); context.ResizeObserver = class { constructor(fn) {this.fn=fn;observers.push(this);} observe() {} disconnect() {} }; }
  vm.createContext(context);for(const file of ['dom.js','project-rail.js','project-history.js',...(windows?['task-window.js']:[]),...(markdown?['vendor/marked.umd.js','markdown-dom.js','file-actions.js','workbench.js']:[]),'employee-targets.js','file-editor.js','remote.js','chat-state.js','chat-scroll.js','conversations.js','messages.js','memory-labels.js','memory-bar.js','activity.js','pipeline.js','todos.js','team-block.js','member-steer.js','turn-evidence.js','turn-restore.js','context.js','localize.js','ssh-recovery.js','i18n.js','roles.js','plugins.js','download-status.js','review-comments.js','approvals.js','composer.js','runtime-capabilities.js','message-selection.js','side-chat.js'])vm.runInContext(fs.readFileSync(path.join(root,'web',file),'utf8'),context);vm.runInContext(source, context);
  if (scroll) context.harness.setupTimelineScroll();
  context.harness.setEmployees(['bot_leader','bot','frontend','bot_frontend'].map((id,i)=>({id,name:id,role:i?'frontend':'leader',provider_id:'p',model_id:'m',enabled:true})));
  context.harness.setProjects([{ id: 'A' }, { id: 'B' }]); context.harness.switchProject('A');
  context.harness.cancelTaskRead(); // Bootstrap A uses no backend; tests install their own snapshot source.
  return { ...context.harness, window: context.window, document, writes, taskWrites, cancelWrites, storage, sources, moves, streamReady: () => sources.at(-1)?.listeners.stream_ready?.(), setMoveResponse: fn => {moveResponse=fn;}, setFetch: fn => {fetchResponse=fn;}, setConfirm: value => { accept = value; }, setFileResponse: value => { fileResponse = value; },
    setURLExtractor: fn => {context.window.BotsTeamMessages={...context.window.BotsTeamMessages,extractWebUrl:fn};},
    setListResponse: value => { listResponse = value; }, setSaveResponse: value => { saveResponse = value; }, setTaskResponse: value => { taskResponse = value; }, flushTimers: async delay => { for(const timer of [...timers].filter(timer=>timer.delay===delay)){timers.delete(timer);await timer.callback();} }, flushFrames: () => { for(const frame of frames.splice(0)) frame(); }, resizeTimeline: () => { for(const observer of observers) observer.fn(); } };
}

const task = status => ({ id: 'task', assigned_employee_id: 'bot', status, title: 'Goal', description: 'original goal', result_summary: status === 'completed' ? 'final answer' : '' });

const scrollTasks = (conversation, count = 4, extra = {}) => Array.from({length:count}, (_, i) => ({...task('completed'), id:`${conversation}-${i}`, project_id:'A', conversation_id:conversation, ...extra}));
const scrollTo = (timeline, top) => { timeline.dispatchEvent({type:'wheel',deltaY:top-timeline.scrollTop}); timeline.scrollTop = top; timeline.dispatchEvent({type:'scroll'}); timeline.dispatchEvent({type:'scrollend'}); };
const assertBottom = (timeline, message) => assert.equal(timeline.scrollTop, timeline.scrollHeight - timeline.clientHeight, message);

test('returning to a conversation restores where it was read; a followed chat opens at the latest', () => {
  const f=fixture({},false,true), timeline=f.document.getElementById('chat-timeline');
  const tasks=[...scrollTasks('one'),...scrollTasks('two')];
  f.selectConversation('one'); f.filterAndRenderTimeline(tasks); assertBottom(timeline);
  f.selectConversation('two'); assertBottom(timeline, 'a chat never read before opens at the latest'); scrollTo(timeline, 250);
  f.selectConversation('one'); assertBottom(timeline, 'a chat left while following opens at the latest');
  f.selectConversation('two'); assert.equal(timeline.scrollTop, 250, 'the reading position comes back');
  assert.equal(f.document.getElementById('btn-new-messages').hidden, false, 'a restored reader can jump to the latest');
  f.selectConversation('one'); assertBottom(timeline);
  f.filterAndRenderTimeline([...tasks,...scrollTasks('one',1,{id:'new-one'})]); assertBottom(timeline, 'a followed chat keeps following new output');
  f.selectConversation('two'); assert.equal(timeline.scrollTop, 250);
  f.document.getElementById('btn-new-messages').dispatchEvent({type:'click'}); assertBottom(timeline);
  f.selectConversation('one'); f.selectConversation('two'); assertBottom(timeline, 'returning to the latest is remembered too');
});

test('project and directoryless bot switches restore each chat through empty and delayed snapshots', async () => {
  const f=fixture({},false,true), timeline=f.document.getElementById('chat-timeline');
  f.selectConversation('one'); f.filterAndRenderTimeline(scrollTasks('one')); scrollTo(timeline, 500);
  f.switchProject('B'); f.streamReady(); f.filterAndRenderTimeline(scrollTasks('one',4,{project_id:'B'})); assertBottom(timeline, 'another project opens at its own latest');
  let complete; f.setFetch(url => url.startsWith('/api/tasks?') ? new Promise(resolve => {complete=resolve;}) : new Promise(()=>{}));
  f.switchProject('A'); f.streamReady(); f.selectConversation('one');
  const loading=f.loadTasks(); assert.equal(timeline.scrollTop <= 500, true); complete({ok:true,json:async()=>scrollTasks('one')}); await loading;
  assert.equal(timeline.scrollTop, 500, 'the delayed snapshot restores the earlier reading position');
  f.setFetch(async (url,options) => url==='/api/direct' ? {ok:true,json:async()=>({id:'direct_'+JSON.parse(options.body).employee_id,root_path:''})} : new Promise(()=>{}));
  await f.switchView({type:'bot',id:'bot'}); f.streamReady(); f.filterAndRenderTimeline(scrollTasks('direct',4,{channel:'direct',assigned_employee_id:'bot'})); assertBottom(timeline);
  scrollTo(timeline, 350);
  f.switchProject('A'); f.streamReady(); f.selectConversation('one'); f.filterAndRenderTimeline(scrollTasks('one')); assert.equal(timeline.scrollTop, 500);
  await f.switchView({type:'bot',id:'bot'}); f.streamReady(); f.filterAndRenderTimeline(scrollTasks('direct',4,{channel:'direct',assigned_employee_id:'bot'})); assert.equal(timeline.scrollTop, 350);
});

test('replay, queued SSE frames and late layout respect a newer user scroll', () => {
  const f=fixture({},false,true), timeline=f.document.getElementById('chat-timeline');
  f.selectConversation('one'); f.filterAndRenderTimeline(scrollTasks('one'));
  f.handleStreamEvent({id:1,task_id:'one-0',type:'text_delta',payload:'replay'},true);
  scrollTo(timeline, 230); f.flushFrames(); assert.equal(timeline.scrollTop,230);
  timeline.extraHeight=400; f.resizeTimeline(); assert.equal(timeline.scrollTop,230);
  f.document.getElementById('btn-new-messages').dispatchEvent({type:'click'}); assertBottom(timeline);
  timeline.extraHeight+=300; f.resizeTimeline(); assertBottom(timeline);
  f.handleStreamEvent({id:2,task_id:'one-0',type:'text_delta',payload:'live'});
  timeline.dispatchEvent({type:'wheel',deltaY:-100}); scrollTo(timeline, 300);
  f.flushFrames(); f.resizeTimeline(); assert.equal(timeline.scrollTop,300);
  f.document.getElementById('btn-new-messages').dispatchEvent({type:'click'});
  const almostBottom=timeline.scrollTop-25; timeline.dispatchEvent({type:'wheel',deltaY:-25}); scrollTo(timeline,almostBottom);
  timeline.extraHeight+=100; f.resizeTimeline(); assert.equal(timeline.scrollTop,almostBottom,'even a small intentional upward scroll stops following');
});

test('user intent cancels a pending restore and an old frame cannot pull the new scope down', () => {
  const f=fixture({},false,true), timeline=f.document.getElementById('chat-timeline');
  f.selectConversation('one'); f.filterAndRenderTimeline(scrollTasks('one')); scrollTo(timeline, 500);
  f.handleStreamEvent({id:1,task_id:'one-0',type:'text_delta',payload:'old'});
  f.switchProject('B'); f.switchProject('A'); f.selectConversation('one');
  timeline.dispatchEvent({type:'wheel',deltaY:-100});
  const current=timeline.scrollTop; f.filterAndRenderTimeline(scrollTasks('one')); f.flushFrames(); f.resizeTimeline();
  assert.equal(timeline.scrollTop,current);
});

test('late project snapshot renders the currently selected conversation without undoing its user scroll', async () => {
  const f=fixture({},false,true), timeline=f.document.getElementById('chat-timeline'), all=[...scrollTasks('one'),...scrollTasks('two')];
  f.selectConversation('one'); f.filterAndRenderTimeline(all);
  let complete; f.setFetch(url => url.startsWith('/api/tasks?') ? new Promise(resolve => {complete=resolve;}) : new Promise(()=>{}));
  const loading=f.loadTasks(); f.selectConversation('two'); scrollTo(timeline, 120);
  complete({ok:true,json:async()=>all}); await loading;
  assert.equal(timeline.scrollTop,120);
});

test('layout scroll events cannot rewrite bottom intent before project teardown or after restoration', () => {
  const f=fixture({},false,true), timeline=f.document.getElementById('chat-timeline');
  f.selectConversation('one'); f.filterAndRenderTimeline(scrollTasks('one')); assertBottom(timeline);
  // Workbench/approval resets can reflow the old DOM before the next render.
  f.setWorkbench({reset() {timeline.scrollTop=40;},syncBrowserContext() {}});
  f.switchProject('B'); f.switchProject('A'); f.selectConversation('one'); f.filterAndRenderTimeline(scrollTasks('one'));
  assertBottom(timeline);
  // A layout-induced scroll (no user input) keeps a following chat at the bottom.
  timeline.scrollTop=120; timeline.dispatchEvent({type:'scroll'}); assertBottom(timeline);
  // A pointer-held scroll (scrollbar drag, selection autoscroll) is never pulled back.
  timeline.dispatchEvent({type:'pointerdown'});
  timeline.scrollTop=120; timeline.dispatchEvent({type:'scroll'}); f.resizeTimeline(); f.flushFrames();
  assert.equal(timeline.scrollTop,120);
  f.filterAndRenderTimeline(scrollTasks('one')); assert.equal(timeline.scrollTop,120);
  timeline.extraHeight=(timeline.extraHeight||0)+200; f.resizeTimeline(); assert.equal(timeline.scrollTop,120);
});

test('project switch clears editor; old content is never saved to new project', async () => {
  const f = fixture(); await f.openFile('README.md'); f.document.getElementById('code-content').value = 'edit for A';
  f.switchProject('B'); await f.saveCurrentFile(); assert.equal(f.writes.length, 0); assert.equal(f.document.getElementById('code-content').value, '');
});

test('cancelled project switch keeps edits bound to original project', async () => {
  const f = fixture(); await f.openFile('README.md'); f.document.getElementById('code-content').value = 'edit for A'; f.setConfirm(false);
  f.switchProject('B'); await f.saveCurrentFile(); assert.equal(f.writes.length, 1); assert.equal(f.writes[0].project_id, 'A'); assert.equal(f.writes[0].content, 'edit for A');
});

test('late open-file response cannot populate another project editor', async () => {
  const f = fixture(); let complete; f.setFileResponse(() => new Promise(resolve => { complete = resolve; }));
  const opening = f.openFile('README.md'); f.switchProject('B'); complete({ ok: true, json: async () => ({ content: 'private A', version: 'sha-A' }) }); await opening;
  assert.equal(f.document.getElementById('code-content').value, ''); await f.saveCurrentFile(); assert.equal(f.writes.length, 0);
});

test('terminal list refresh preserves existing card and full streamed output', () => {
  const f = fixture(); f.renderTimeline([task('running')]); const original = f.refs().task.card;
  f.handleStreamEvent({ id: 1, task_id: 'task', type: 'text_delta', payload: 'full streamed output' });
  f.handleStreamEvent({ id: 2, task_id: 'task', type: 'task_completed', payload: JSON.stringify({ summary: 'final answer' }) });
  f.renderTimeline([task('completed')]); assert.equal(f.refs().task.card, original);
  f.refs().task.detailsHeader.listeners.click();
  assert.match(f.refs().task.detailsBody.textContent, /full streamed output/); assert.equal(f.refs().task.sumTextNode.textContent, 'final answer');
  assert.equal(f.refs().task.card.classList.contains('is-running'), false);
});

test('SSE before task list is retained and duplicate event IDs do not repeat output', () => {
  const f = fixture(); const event = { id: 1, task_id: 'task', type: 'text_delta', payload: 'early stream' };
  f.handleStreamEvent(event); f.handleStreamEvent(event); f.renderTimeline([task('completed')]);
  f.refs().task.detailsHeader.listeners.click();
  assert.equal(f.refs().task.detailsBody.textContent.split('early stream').length, 2);
});

test('historical text replay does not revive completed animation or summary', () => {
  const f = fixture(); f.renderTimeline([task('completed')]); f.handleStreamEvent({ id: 1, task_id: 'task', type: 'text_delta', payload: 'old preview' });
  assert.equal(f.refs().task.card.classList.contains('is-running'), false); assert.equal(f.refs().task.sumTextNode.textContent, 'final answer');
});

test('all literal DOM IDs exist and CSS block delimiters remain balanced', () => {
  const html = fs.readFileSync(path.join(root, 'web/index.html'), 'utf8'); const js = ['app.js', 'file-editor.js'].map(file => fs.readFileSync(path.join(root, 'web', file), 'utf8')).join('\n');
  const ids = new Set([...html.matchAll(/id="([^"]+)"/g)].map(m => m[1]));
  // Controls built by settings.js at render time (dynamically created controls).
  for (const [, id] of fs.readFileSync(path.join(root, 'web/settings.js'), 'utf8').matchAll(/\.id\s*=\s*"([^"]+)"/g)) ids.add(id);
  for (const [, id] of js.matchAll(/getElementById\("([^"]+)"\)/g)) assert.ok(ids.has(id), `missing element ${id}`);
  const css = fs.readFileSync(path.join(root, 'web/style.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, ''); let depth = 0;
  for (const ch of css) { if (ch === '{') depth++; if (ch === '}') depth--; assert.ok(depth >= 0); } assert.equal(depth, 0);
});

function knowledgeFixture(language = 'en') {
  const elements = new Map(); const requests = [];
  const create = tag => {
    const node = new Element(tag); node.listeners = {};
    node.addEventListener = (name, callback) => { node.listeners[name] = callback; };
    node.querySelectorAll = selector => descendants(node).filter(child => child.tagName === selector);
    return node;
  };
  const document = { createElement: create, getElementById(id) { if (!elements.has(id)) elements.set(id, create('div')); return elements.get(id); } };
  const context = { window: {}, document, URLSearchParams };
  vm.createContext(context); for (const file of ['memory-labels.js', 'memory-writes.js', 'memory-project.js', 'knowledge.js']) vm.runInContext(fs.readFileSync(path.join(root, 'web', file), 'utf8'), context);
  let memories = [], responder;
  const manager = new context.window.BotsTeamKnowledge(async (url, options) => {
    requests.push({ url, options }); return responder ? responder(url, options) : { ok: true, json: async () => url.startsWith('/api/skills') ? [] : memories };
  }, () => ({ id: 'project' }), () => [], () => language);
  return { manager, document, requests, setMemories: value => { memories = value; }, setResponse: fn => { responder = fn; } };
}

function descendants(node) { return node.children.flatMap(child => [child, ...descendants(child)]); }

test('memory UI explains the four layers honestly, uses human labels and never demands review, in both languages', async () => {
  for (const language of ['en', 'zh']) {
    const f = knowledgeFixture(language);
    f.setMemories([{ id: 'recorded-1', project_id: 'project', scope: 'project', kind: 'lesson', verification: 'recorded', revision: 1, source: 'bot', source_task_id: 'source-task', conversation_id: 'conv-thread-1', access_count: 3, title: '<img src=x onerror=alert(1)>', content: 'unverified reference only', evidence: 'model report only' }]);
    await f.manager.refresh();
    const view = f.document.getElementById('memories-list-view');
    assert.doesNotMatch(view.textContent, /never need to approve or manage memory|无需你确认或管理|management below is optional|下方管理为可选功能/, 'no discouraging copy');
    assert.match(view.textContent, language === 'en' ? /handbook is always provided; team knowledge is looked up/ : /手册每次都带上；团队知识按需查；成员经验跟着 Bot 走；全局偏好对所有 Bot 生效/);
    assert.match(view.textContent, language === 'en' ? /not that it was adopted or succeeded/ : /不代表采用或成功/);
    assert.ok(f.manager.status.children.some(option => option.value === 'recorded'));
    assert.equal(f.requests.filter(request => request.options?.method && request.options.method !== 'GET').length, 0, 'opening memory must never require review');
    const card = f.manager.items.children[0];
    assert.match(card.textContent, language === 'en' ? /● Bot record \(unverified\)/ : /● Bot 记录（未验证）/);
    assert.match(card.textContent, language === 'en' ? /Team knowledge/ : /团队知识/);
    assert.match(card.textContent, language === 'en' ? /Lesson/ : /经验/);
    assert.match(card.textContent, /model report only/);
    assert.match(card.textContent, language === 'en' ? /Provided 3 times \(not adoption\)/ : /已提供 3 次（不代表采用）/);
    for (const raw of ['source-task', 'conv-thread-1', 'recorded-1', 'lesson', 'project ·']) assert.equal(card.textContent.includes(raw), false, `raw field ${raw} is not shown`);
    assert.match(card.textContent, /<img src=x/); assert.equal(descendants(card).some(node => node.tagName === 'img'), false, 'reference text must not become DOM markup');
    const buttons = descendants(card).filter(node => node.tagName === 'button').map(node => node.textContent);
    assert.ok(buttons.includes(language === 'en' ? 'Archive' : '归档停用'));
    assert.ok(buttons.includes(language === 'en' ? 'Confirm and add to handbook' : '确认并放入项目手册'));
    assert.equal(buttons.some(text => /^(Confirm|Reject|确认属实|拒绝)$/.test(text)), false, 'no mandatory review actions');
  }
});

test('legacy candidate UI is not recalled or promoted and offers only optional revocation/history', () => {
  const f = knowledgeFixture(); f.manager.build();
  const card = f.manager.card({ id: 'legacy', project_id: 'project', scope: 'project', kind: 'lesson', verification: 'candidate', revision: 1, source: 'bot', title: 'Legacy', content: 'old data' }, f.manager.generation);
  assert.match(card.textContent, /Legacy candidate \(no longer provided\)/);
  const buttons = descendants(card).filter(node => node.tagName === 'button').map(node => node.textContent);
  assert.deepEqual(buttons, ['Archive', 'View revision']);
  assert.equal(f.requests.length, 0);
});

test('memory correction submits observed revision and aliases; conflict retains draft, shows the editor and never retries', async () => {
  const f = knowledgeFixture();
  const memory = { id: 'memory-cas', project_id: 'project', scope: 'project', kind: 'lesson', verification: 'recorded', revision: 3, source: 'bot', title: 'Clipboard', content: 'original', aliases: ['复制失败', '<img src=x>'], retrieval: {method:'keyword',fields:['aliases'],matched_terms:['复制','失败']} };
  f.setMemories([memory]); await f.manager.refresh();
  const card = f.manager.items.children[0];
  assert.match(card.textContent, /Keyword match: aliases/); assert.match(card.textContent, /复制/);
  assert.equal(descendants(card).some(node => node.tagName === 'img'), false);
  descendants(card).find(node => node.tagName === 'button' && node.textContent === 'Correct').listeners.click();
  assert.equal(f.manager.aliases.value, '复制失败\n<img src=x>');
  f.manager.content.value = 'my unsaved correction'; f.manager.aliases.value = '  复制按钮失败 \n clipboard \n';
  let resolve;
  f.setResponse(() => new Promise(done => {resolve=done;}));
  const pending = f.manager.create(); await f.manager.create();
  const posts = () => f.requests.filter(request => request.options?.method === 'POST');
  assert.equal(posts().length, 1, 'pending submission is single-flight');
  const body = posts()[0].options.body;
  assert.equal(body.expected_revision, 3); assert.equal(body.replaces_id, memory.id);
  assert.deepEqual(Array.from(body.aliases), ['复制按钮失败','clipboard']);
  resolve({ok:false,status:409,json:async()=>({error:'memory conflict: revision_mismatch',code:'conflict',reason:'revision_mismatch',current_revision:4,editor:{type:'bot',employee_id:'bot-x'}})}); await pending;
  assert.equal(f.manager.content.value, 'my unsaved correction'); assert.equal(f.manager.replacement.revision, 3);
  assert.equal(f.manager.save.disabled, false); assert.match(f.manager.feedback.textContent, /Not saved: this record was changed \(now r4\) by a Bot\. Your input is kept\./);
  assert.equal(f.manager.conflict.hidden, false);
  const conflictButtons = descendants(f.manager.conflict).filter(node => node.tagName === 'button');
  assert.deepEqual(conflictButtons.map(node => node.textContent), ['View latest', 'Edit on top of latest', 'Discard']);
  assert.equal(posts().length, 1, 'conflict must not blindly retry');
  const latest = { ...memory, revision: 4, content: 'changed by bot' };
  f.setResponse(async url => ({ ok: true, json: async () => url.startsWith('/api/memories/memory-cas?') ? latest : { code: 'replaced', change_type: 'content', id: 'memory-new', revision: 1 } }));
  await conflictButtons[0].listeners.click();
  assert.match(f.manager.conflict.textContent, /r4[\s\S]*changed by bot/); assert.equal(f.manager.content.value, 'my unsaved correction', 'viewing latest keeps the draft');
  await conflictButtons[1].listeners.click();
  assert.equal(f.manager.replacement.revision, 4); assert.equal(f.manager.content.value, 'my unsaved correction'); assert.equal(f.manager.conflict.hidden, true);
  await f.manager.create();
  assert.equal(posts().at(-1).options.body.expected_revision, 4, 'the retry is explicit and based on the latest revision');
  assert.match(f.manager.feedback.textContent, /Replaced with a new version \(r1\); the old record is archived/);
});

test('active team: empty shows single stop button; typing switches to steer icon and mode dropdown', async () => {
  const f=fixture(), input=f.document.getElementById('chat-input-text'), btn=f.document.getElementById('btn-send-stop'), label=f.document.getElementById('action-btn-label');
  f.filterAndRenderTimeline([{...task('running'),project_id:'A',phase:'waiting_children',created_at:'2026-01-01T00:00:00Z'}]);
  assert.equal(btn.disabled,false);assert.equal(btn.dataset.action,'stop');assert.equal(btn.className,'grok-action-btn btn-stop');assert.equal(label.textContent,'Stop turn');
  assert.equal(f.document.getElementById('send-mode-wrap').hidden,true,'dropdown stays hidden while input is empty');
  assert.equal(f.document.getElementById('dispatcher-hint-text').textContent,'Enter to guide');assert.equal(input.placeholder,'Add a note…');
  assert.equal(f.document.getElementById('dispatcher-hint-text').hidden,true,'normal modes use icons, not a duplicated visible hint');
  f.handleComposerKeydown({key:'Enter',preventDefault(){}});assert.equal(f.taskWrites.length,0,'empty Enter never stops');
  input.value='guide';f.updateSendStopButton();assert.equal(btn.disabled,false);assert.equal(btn.dataset.action,'steer');assert.equal(btn.className,'grok-action-btn btn-send');assert.equal(label.textContent,'Steer current task');
  assert.equal(f.document.getElementById('send-mode-wrap').hidden,false);assert.equal(f.document.getElementById('send-mode').value,'steer');
  const calls=[];f.setFetch(async(url,options)=>{calls.push({url,body:JSON.parse(options.body)});return {ok:true,json:async()=>({id:'s',status:'queued'})};});
  f.handleComposerKeydown({key:'Enter',preventDefault(){}});for(let i=0;i<5;i++)await new Promise(resolve=>setImmediate(resolve));
  assert.equal(calls[0].url,'/api/tasks/task/steer');assert.equal(calls[0].body.message,'guide');assert.equal(calls[0].body.expected_run_id,'');assert.equal(input.value,'');
  assert.equal(btn.dataset.action,'stop');assert.equal(f.document.getElementById('send-mode-wrap').hidden,true);
  input.value='another guide';f.updateSendStopButton();await f.handleSendOrStop();assert.equal(calls.at(-1).url,'/api/tasks/task/steer');
  assert.equal(input.value,'');await f.handleSendOrStop();assert.equal(calls.at(-1).url,'/api/team/stop');
  input.value='keep this draft';await f.stopCurrentTasks();assert.equal(calls.at(-1).url,'/api/team/stop');assert.equal(input.value,'keep this draft');
});

test('sidebar views filter bot-specific ongoing conversations while project view shows full stream', async () => {
  const f = fixture();
  f.setEmployees([
    { id: 'bot_frontend', name: '前端工程师', role: 'frontend', avatar: '🎨' },
    { id: 'bot_backend', name: '后端工程师', role: 'backend', avatar: '🛠️' }
  ]);
  const taskA = { id: 't1', assigned_employee_id: 'bot_frontend', status: 'completed', title: 'UI Task', description: 'Design button', result_summary: 'CSS ready' };
  const taskB = { id: 't2', assigned_employee_id: 'bot_backend', status: 'completed', title: 'API Task', description: 'Build REST endpoint', result_summary: 'API ready' };
  const all = [taskA,taskB,{...taskA,id:'dm1',channel:'direct'},{...taskB,id:'dm2',channel:'direct'}];

  // Project view displays all tasks
  f.switchView({ type: 'project', id: 'A' });
  f.filterAndRenderTimeline(all);
  const timeline = f.document.getElementById('chat-timeline');
  assert.deepEqual([...new Set(timeline.children.map(node=>node.dataset.conversationId).filter(Boolean))].sort(),['t1','t2']); // chronological segments retain both real task owners
  assert.equal(descendants(timeline).filter(node=>node.className==='chat-user-message').length,2);
  assert.equal(descendants(timeline).filter(node=>node.dataset.messageId).length,2);

  // Bot Direct view filters only for that bot's persistent dialog
  await f.switchView({ type: 'bot', id: 'bot_frontend' });
  f.filterAndRenderTimeline(all);
  assert.equal(timeline.children.length, 3); // hero + user message + member reply
  assert.match(timeline.children[1].textContent, /Design button/);

  await f.switchView({ type: 'bot', id: 'bot_backend' });
  f.filterAndRenderTimeline(all);
  assert.equal(timeline.children.length, 3);
  assert.match(timeline.children[1].textContent, /Build REST endpoint/);
});

test('3D robot avatars render dimensional chassis and role-specific features', async () => {
  const f = fixture();
  f.setEmployees([
    { id: 'bot_leader', name: 'Leader', role: 'leader' },
    { id: 'bot_architect', name: 'Architect', role: 'architect' },
    { id: 'bot_backend_senior', name: 'Backend Senior', role: 'backend' },
    { id: 'bot_reviewer', name: 'Reviewer', role: 'reviewer' }
  ]);
  await f.switchView({ type: 'bot', id: 'bot_leader' });
  f.filterSidebar('coordinator');
  const botItem = f.document.getElementById('sidebar-bot-list').children[0];
  assert.ok(botItem);
  assert.match(botItem.textContent, /Coordinator/);
  assert.doesNotMatch(botItem.textContent, /主管|Leader/);
});

test('settings modal contains providers, bots, and skills tabs with all controls', () => {
  const f = fixture();
  assert.ok(f.document.getElementById('tab-btn-providers'));
  assert.ok(f.document.getElementById('tab-btn-bots'));
  assert.ok(f.document.getElementById('tab-btn-skills'));
  assert.ok(f.document.getElementById('pane-providers'));
  assert.ok(f.document.getElementById('pane-bots'));
  assert.ok(f.document.getElementById('pane-skills'));
  assert.ok(f.document.getElementById('prov-id-input'));
  assert.ok(f.document.getElementById('btn-prov-test'));
  assert.ok(f.document.getElementById('btn-prov-save'));
  assert.ok(f.document.getElementById('btn-quick-attach'));
});

test('cancelled sidebar project click does not change selected project or view', async () => {
  const f = fixture(); await f.openFile('README.md'); f.document.getElementById('code-content').value = 'unsaved A';
  f.setConfirm(false);
  const row = f.document.getElementById('sidebar-project-list').children.find(item => item.children.some(child => child.dataset.projectId === 'B'));
  const button = row.children.find(item => item.dataset.projectId === 'B');
  assert.equal(row.children[1].tagName, 'button', 'delete is a sibling action, never a nested button');
  assert.equal(button.children.some(child => child.tagName === 'button'), false);
  button.listeners.click(); assert.equal(f.project().id, 'A'); assert.equal(f.view().id, 'A');
});

test('project switches preserve independent composer drafts and clear old task caches', () => {
  const f = fixture(); const input = f.document.getElementById('chat-input-text');
  input.value = 'draft A'; f.filterAndRenderTimeline([task('completed')]); f.switchProject('B');
  assert.equal(input.value, ''); f.switchView({ type: 'project', id: 'B' });
  const timeline=f.document.getElementById('chat-timeline');assert.equal(timeline.children.length,2);assert.equal(timeline.children[1].className,'workbench-empty timeline-load-state');assert.match(timeline.textContent,/Loading conversation/);
  input.value = 'draft B'; f.switchProject('A'); assert.equal(input.value, 'draft A');
  f.switchProject('B'); assert.equal(input.value, 'draft B');
});

test('file list consumes real API string paths and opens a keyboard-accessible file button', async () => {
  const f = fixture(); f.renderFileList(['src/hello.js', 'README.md']);
  const button = f.document.getElementById('file-list').children[0];
  assert.equal(button.tagName, 'button'); assert.equal(button.type, 'button'); assert.equal(button.textContent, 'src/hello.js');
  await button.listeners.click(); assert.equal(f.document.getElementById('editor-current-path').textContent, 'src/hello.js');
});

test('late file-list response is ignored after switching projects', async () => {
  const f = fixture(); let finish;
  f.setListResponse(() => new Promise(resolve => { finish = resolve; }));
  const loading = f.loadFiles(); const finishA = finish; f.switchProject('B');
  finishA({ ok: true, json: async () => ['private-A.txt'] }); await loading;
  assert.equal(f.document.getElementById('file-list').textContent.includes('private-A.txt'), false);
});

test('opening another file asks before discarding unsaved edits', async () => {
  const f = fixture(); await f.openFile('first.txt'); f.document.getElementById('code-content').value = 'unsaved first'; f.setConfirm(false);
  await f.openFile('second.txt'); assert.equal(f.document.getElementById('editor-current-path').textContent, 'first.txt');
  assert.equal(f.document.getElementById('code-content').value, 'unsaved first');
});

test('late save response cannot overwrite another project file version', async () => {
  const f = fixture(); await f.openFile('README.md'); f.document.getElementById('code-content').value = 'save A';
  let finish; f.setSaveResponse(() => new Promise(resolve => { finish = resolve; })); const saving = f.saveCurrentFile();
  f.switchProject('B'); await f.openFile('README.md'); finish({ ok: true, json: async () => ({ version: 'late-A-version' }) }); await saving;
  f.setSaveResponse(null); await f.saveCurrentFile(); assert.equal(f.writes[1].expected_version, 'sha-common');
});

test('failed file save retains text and reports the error', async () => {
  const f = fixture(); await f.openFile('README.md'); f.document.getElementById('code-content').value = 'keep my edits';
  f.setSaveResponse(async () => ({ ok: false, status: 409, json: async () => ({ error: 'version conflict' }) }));
  await f.saveCurrentFile(); assert.equal(f.document.getElementById('code-content').value, 'keep my edits');
  assert.match(f.document.getElementById('workspace-notice-text').textContent, /version conflict/);
});

test('no project disables file and composer actions while exposing folder onboarding', () => {
  const f = fixture(); f.setCurrentProject(null); f.updateWorkspaceUI();
  for (const id of ['chat-input-text', 'btn-send-stop', 'btn-context-files', 'dispatch-target-select']) assert.equal(f.document.getElementById(id).disabled, true);
  assert.equal(f.document.getElementById('btn-welcome-project').hidden, false);
});

test('IME confirmation and Shift+Enter never submit a message', () => {
  const f = fixture(); f.document.getElementById('chat-input-text').value = '中文输入';
  for (const properties of [{ isComposing: true }, { keyCode: 229 }, { shiftKey: true }]) {
    f.handleComposerKeydown({ key: 'Enter', preventDefault() { assert.fail('composition/newline was intercepted'); }, ...properties });
  }
  assert.equal(f.taskWrites.length, 0);
});

test('failed task submission keeps the draft and reports a recoverable error', async () => {
  const f = fixture(); f.document.getElementById('chat-input-text').value = 'keep this draft';
  f.setTaskResponse(async () => ({ ok: false, status: 400, json: async () => ({ error: 'configure a model first' }) }));
  await f.submitCurrentTask(); assert.equal(f.document.getElementById('chat-input-text').value, 'keep this draft');
  assert.match(f.document.getElementById('workspace-notice-text').textContent, /configure a model first/);
});

test('pending task submission prevents duplicates and does not clear a new project draft', async () => {
  const f = fixture(); const input = f.document.getElementById('chat-input-text'); input.value = 'A request';
  let finish; f.setTaskResponse(() => new Promise(resolve => { finish = resolve; }));
  const sending = f.submitCurrentTask(); await f.submitCurrentTask(); assert.equal(f.taskWrites.length, 1);
  f.switchProject('B'); input.value = 'B draft'; finish({ ok: true }); await sending;
  assert.equal(input.value, 'B draft'); f.switchProject('A'); assert.equal(input.value, '');
});

test('team collaboration and direct coordinator chat have distinct localized labels', () => {
  const f = fixture(); f.setEmployees([{ id: 'bot_leader', name: 'Leader (团队主管)', role: 'leader', enabled:true }]);
  for (const lang of ['zh', 'en']) {
    f.setLanguageForTest(lang); f.renderTargetPicker();
    const select = f.document.getElementById('dispatch-target-select');
    assert.equal(select.children[0].value, 'team');
    assert.doesNotMatch(select.children[0].textContent, /Leader|Coordinator|协调员/);
    assert.match(select.children[1].children[0].textContent, lang === 'zh' ? /^协调.*直聊/ : /^Coordinator.*Direct/);
    assert.match(select.children[1].label, lang === 'zh' ? /成员直聊/ : /Direct conversation/);
  }
});

test('preset employee names translate but user-custom names are preserved', () => {
  const f = fixture(); f.setLanguageForTest('en');
  assert.equal(f.employeeDisplayName({ id: 'bot_backend_senior', name: '高级后端', role: 'backend' }), 'Backend');
  assert.equal(f.employeeDisplayName({ id: 'bot_backend_senior', name: '进阶后端', role: 'backend' }), 'Backend');
  assert.equal(f.employeeDisplayName({ id: 'bot_frontend', name: '前端工程师', role: 'frontend' }), 'Frontend');
  assert.equal(f.employeeDisplayName({ id: 'bot_designer', name: '设计', role: 'designer' }), 'Designer');
  assert.equal(f.employeeDisplayName({ id: 'bot_reviewer', name: '代码审查', role: 'reviewer' }), 'Reviewer');
  f.setLanguageForTest('zh');
  assert.equal(f.employeeDisplayName({ id: 'bot_tester', name: '测试', role: 'qa' }), '测试');
  assert.equal(f.employeeDisplayName({ id: 'bot_leader', name: 'Leader (团队主管)', role: 'leader' }), '协调');
  f.setLanguageForTest('en');
  assert.equal(f.employeeDisplayName({ id: 'bot_leader', name: 'My custom captain', role: 'leader' }), 'My custom captain');
  assert.equal(f.projectDisplayName({id:'proj_botsteam',name:'botsteam (当前工作区)',root_path:'/Users/test/project'}),'project');
});

test('choosing a model applies only that model default and retains per-model token metadata', () => {
  const f = fixture(); f.setProviders([{id:'local',models:[{id:'one',contextWindow:262144,maxTokens:8192,defaultThinkingLevel:'high',supportedThinkingLevels:['off','high']},{id:'two',contextWindow:32768,defaultThinkingLevel:'off',supportedThinkingLevels:['off']}]}]);
  f.document.getElementById('cfg-provider').value='local';f.document.getElementById('cfg-model').value='one';f.updateModelContextTip(true);
  assert.equal(f.document.getElementById('cfg-thinking').value,'high');assert.match(f.document.getElementById('cfg-model-context-tip').textContent,/262\.1k/);
  f.document.getElementById('cfg-model').value='two';f.updateModelContextTip(true);assert.equal(f.document.getElementById('cfg-thinking').value,'off');
});

test('unknown context usage is not rendered as an invented 200k model window', () => {
  const f = fixture();f.renderTimeline([task('running')]);f.updateContextUI('task',{});
  assert.equal(f.refs().task.ctxLabel.textContent.includes('200k'),false);assert.equal(f.refs().task.ctxPct.textContent,'—');
});

test('stop is one project stop request, never per-task cancels or a new Pivot task', async () => {
  const f = fixture(); f.renderTimeline([task('running')]);
  await f.stopCurrentTasks();
  assert.equal(f.taskWrites.length, 1); assert.equal(f.taskWrites[0].url, '/api/team/stop'); assert.equal(f.taskWrites[0].project_id,'A');
  assert.equal(JSON.stringify(f.taskWrites).includes('pivot'),false);
});

test('context is an accessible circular meter; cancellation hides it but preserves labelled WIP', () => {
  const f = fixture(); f.renderTimeline([task('running')]);
  f.updateContextUI('task',{contextUsage:{tokens:2200,contextWindow:128000,percent:1.72}});
  const ref = f.refs().task;
  assert.equal(ref.ctxBar.className,'context-ring'); assert.equal(ref.ctxBar.getAttribute('role'),'meter');
  assert.match(ref.ctxBar.style.background,/conic-gradient/); assert.equal(ref.ctxBar.getAttribute('aria-valuenow'),'2');
  assert.match(ref.ctxBar.title,/2.2k/);
  f.handleStreamEvent({id:3,task_id:'task',type:'task_cancelled',payload:JSON.stringify({summary:'[WIP] long internal cancellation'})});
  assert.equal(ref.ctxBox.hidden,true); assert.match(ref.sumTextNode.textContent,/Stopped · incomplete \/ unverified/);assert.match(ref.sumTextNode.textContent,/long internal cancellation/);
});

test('legacy conversation keeps replies at their created positions instead of moving completed cards', () => {
  const f = fixture();
  f.renderTimeline([
    {...task('completed'),id:'leader',created_at:'2026-01-01T00:00:01Z',updated_at:'2026-01-01T00:00:04Z'},
    {...task('completed'),id:'worker',parent_id:'leader',created_at:'2026-01-01T00:00:02Z',updated_at:'2026-01-01T00:00:03Z'}
  ]);
  const turn=f.document.getElementById('chat-timeline').children[1],rows=turn.children;
  assert.equal(rows.length,2);assert.equal(rows[0].className,'chat-user-message');assert.equal(rows[1].dataset.taskId,'leader');
  const block=descendants(rows[1]).find(node=>node.className==='team-block');
  assert.ok(block,'a legacy child without a persisted plan still joins the team conversation');assert.equal(descendants(block).filter(node=>node.className==='team-chat-message').length,1);
});

test('legacy stop-only Pivot remains in storage but is omitted from the conversation', () => {
  const f=fixture();f.renderTimeline([{...task('completed'),title:'[Pivot] User requested task stop.'}]);
  assert.equal(f.document.getElementById('chat-timeline').children.length,1);
});

test('late context stats cannot revive a cancelled ring', () => {
  const f = fixture(); f.renderTimeline([task('cancelled')]);
  f.updateContextUI('task', {contextUsage:{tokens:1024,contextWindow:4096,percent:25}});
  assert.equal(f.refs().task.ctxBox.hidden, true);
  assert.match(f.refs().task.sumTextNode.textContent, /Stopped · incomplete \/ unverified/);
});

test('persisted team plan renders once as a shared conversation; waiting members become genuine replies in place', () => {
  const f = fixture(); f.setEmployees([{id:'bot_frontend',name:'Frontend Fixture'},{id:'bot_reviewer',name:'Reviewer Fixture'}]);
  const plan = {summary:'Build and review', tasks:[{key:'page',task_id:'child-page',assigned_employee_id:'bot_frontend',title:'Real page',acceptance:'Read actual file'},{key:'review_gate',task_id:'child-review',assigned_employee_id:'bot_reviewer',title:'Review',acceptance:'Report findings',depends_on:['page'],kind:'review'}]};
  const event = {id:9,task_id:'task',type:'team_plan',payload:JSON.stringify(plan),created_at:'2026-01-01T00:00:01Z'};
  const child = (id, status, extra={}) => ({...task(status), id, parent_id:'task', channel:'project', ...extra});
  f.handleStreamEvent(event); f.handleStreamEvent(event);
  const root = {...task('running'), channel:'project'};
  f.renderTimeline([root, child('child-page','running'), child('child-review','pending',{assigned_employee_id:'bot_reviewer'})]);
  const cards = descendants(f.document.getElementById('chat-timeline')).filter(node => node.className==='team-block');
  assert.equal(cards.length,1); const board = cards[0];
  assert.match(board.textContent,/Team/); assert.match(board.textContent,/Frontend Fixture/); assert.match(board.textContent,/Waiting for Frontend Fixture/); assert.match(board.textContent,/0 \/ 2 done/);
  const rows = descendants(board).filter(node => node.className==='team-chat-message');
  assert.equal(rows.length,2); assert.equal(rows[0].dataset.state,'running'); assert.equal(rows[1].dataset.state,'waiting');
  assert.equal(descendants(f.document.getElementById('chat-timeline')).some(node=>node.dataset?.taskId==='child-page'&&String(node.className).startsWith('chat-card ')),false,'members speak in the team conversation, not duplicated timeline cards');
  f.renderTimeline([root, child('child-page','completed'), child('child-review','completed',{assigned_employee_id:'bot_reviewer',result_summary:'APPROVE\nNo defects.'})]);
  const again = descendants(f.document.getElementById('chat-timeline')).filter(node => node.className==='team-block');
  assert.equal(again[0], board); assert.deepEqual(descendants(board).filter(node => node.className==='team-chat-message'),rows); assert.equal(rows[0].dataset.state,'done'); assert.equal(rows[1].dataset.state,'approved');
  assert.match(board.textContent,/2 \/ 2 done/); assert.match(rows[1].textContent,/Approved/); assert.match(rows[1].textContent,/No defects/);
});

test('member todo events refresh the existing team overview and latest list without adding chat replies',()=>{
  const f=fixture();f.setEmployees([{id:'bot_frontend',name:'Frontend Fixture'},{id:'bot_reviewer',name:'Reviewer Fixture'}]);
  const root={...task('running'),channel:'project'},member={...root,id:'child',assigned_employee_id:'bot_frontend',parent_id:'task',title:'Keyboard support'},review={...member,id:'review',assigned_employee_id:'bot_reviewer',phase:'waiting_dependency',status:'pending',dependency_task_ids:['child'],title:'Check changes'};
  const tasks=[root,member,review];
  f.filterAndRenderTimeline(tasks);
  const board=()=>descendants(f.document.getElementById('chat-timeline')).find(node=>node.className==='team-block');
  const initial=board(),live=initial._refs.links.get('child');
  assert.equal(live.what.textContent,'Keyboard support');assert.equal(live.impact.textContent,'1 waiting on this');
  const send=(id,content)=>f.handleStreamEvent({id,task_id:'child',run_id:'r',type:'todo_update',payload:JSON.stringify({todos:[{content,status:'in_progress'},{content:'Run tests',status:'pending'}]}),created_at:'2026-01-01T00:00:04Z'});
  send(31,'Check Enter');send(32,'Check Escape');send(31,'Stale');
  assert.equal(board(),initial);assert.equal(initial._refs.links.get('child'),live);
  assert.equal(live.what.textContent,'Check Escape');assert.equal(live.next.textContent,'1 pending · Run tests');
  assert.equal(initial._refs.messages.children.length,0);assert.doesNotMatch(initial._refs.attention.textContent,/Stale|Check Enter/);
});

test('later dispatches get distinct pipelines at their own Leader messages; earlier graphs and replies stay unchanged', () => {
  const f = fixture(); f.setEmployees([{id:'bot_frontend',name:'Frontend Fixture'},{id:'bot_backend',name:'Backend Fixture'}]);
  const first = {summary:'First', tasks:[{key:'page',task_id:'c1',assigned_employee_id:'bot_frontend',title:'Page'},{key:'api',task_id:'c2',assigned_employee_id:'bot_backend',title:'API'}]};
  const later = {summary:'Fix', tasks:[{key:'page',task_id:'c3',assigned_employee_id:'bot_frontend',title:'Fix page'}]};
  const at = n => new Date(Date.UTC(2026,0,1,0,0,n)).toISOString();
  const event = (id, run_id, type, payload) => ({id,task_id:'task',run_id,type,payload:typeof payload === 'string' ? payload : JSON.stringify(payload),created_at:at(id)});
  f.handleStreamEvent(event(1,'run1','run_starting',{}));
  f.handleStreamEvent(event(2,'run1','text_delta','First dispatch.'));
  f.handleStreamEvent(event(3,'','team_plan',first));
  const child = (id, status, extra={}) => ({...task(status), id, parent_id:'task', channel:'project', assigned_employee_id:'bot_frontend', created_at:at(4), ...extra});
  const root = {...task('running'), channel:'project', created_at:at(0)}, members = [child('c1','completed'), child('c2','completed',{assigned_employee_id:'bot_backend'})];
  f.renderTimeline([root, ...members]);
  const blocks = () => descendants(f.document.getElementById('chat-timeline')).filter(node => node.className==='team-block');
  const original = blocks()[0], graph = original._structure, button = graph.items.get('c1').button;
  assert.equal(graph.scroll.hidden,false,'graphs open by default');
  f.handleStreamEvent(event(6,'run2','run_starting',{}));
  f.handleStreamEvent(event(7,'run2','text_delta','Follow-up dispatch.'));
  const dispatch = event(8,'','team_plan',later); f.handleStreamEvent(dispatch);
  const current = [...members,child('c3','running',{created_at:at(9)})];
  f.renderTimeline([root, ...current]);
  const boards = blocks(); assert.equal(boards.length,2); assert.equal(boards[0],original);
  assert.deepEqual(boards.map(board=>[...board._messages.keys()]),[['c1','c2'],['c3']]);
  assert.equal(boards[0]._structure,graph); assert.equal(graph.items.get('c1').button,button); assert.equal(graph.items.has('c3'),false); assert.equal(graph.scroll.hidden,false,'an earlier graph stays open when a later batch arrives');assert.equal(boards[1]._structure.scroll.hidden,false,'the later batch opens its own graph too');
  assert.equal(graph.items.get('task').button.dataset.state,'done'); assert.equal(graph.items.get('task').status.textContent,'Batch ended');
  assert.equal(boards[0]._refs.title.textContent,'Team conversation · Batch 1'); assert.equal(boards[1]._refs.title.textContent,'Team conversation · Batch 2');
  const host = board => { let node=board; while(node&&!String(node.className).startsWith('chat-card '))node=node.parentElement; return node; };
  assert.equal(host(boards[0]).dataset.messageId,'reply:task:run1'); assert.equal(host(boards[1]).dataset.messageId,'reply:task:run2');
  const stops=descendants(f.document.getElementById('chat-timeline')).filter(node=>node.className==='team-chat-stop'&&!node.hidden);
  assert.equal(stops.length,1); assert.equal(stops[0].textContent,'■ Stop');
  f.handleStreamEvent(dispatch,true); f.renderTimeline([root,...current]); assert.deepEqual(blocks(),boards,'replay reuses both batch nodes');
  const settled = [{...root,status:'completed'}, ...current.map(member => ({...member, status:'completed'}))];
  f.renderTimeline(settled); assert.ok(blocks().every(board=>board.dataset.collapsed==='false'),'latest turn stays open');
  f.renderTimeline([...settled, {...task('running'), id:'next', channel:'project', created_at:at(60)}]);
  assert.ok(blocks().every(board=>board.dataset.collapsed==='false'),'a new turn must not auto-fold already mounted batches');
});

test('Bot defaults to no workspace, ignoring legacy implicit bindings and the selected project', async () => {
  const f=fixture({botsteam_bot_workspaces:JSON.stringify({frontend:'B'})});await f.switchView({type:'bot',id:'frontend'});
  assert.equal(f.project().id,'direct_frontend');assert.equal(f.project().root_path,'');assert.equal(f.document.getElementById('chat-input-text').disabled,false);
  assert.equal(f.document.getElementById('btn-context-files').disabled,true);assert.equal(f.storage.get('botsteam_project'),'A');
  f.switchProject('B');await f.switchView({type:'bot',id:'backend'});assert.equal(f.project().id,'direct_backend');
});

test('adding a workspace moves the current chat and draft into a project conversation with the same Bot', async () => {
  const f=fixture(),input=f.document.getElementById('chat-input-text');input.value='group A';await f.switchView({type:'bot',id:'frontend'});input.value='unsent direct message';
  assert.equal(await f.changeBotWorkspace('B'),true);assert.equal(f.project().id,'B');assert.equal(f.view().type,'project');assert.equal(input.value,'unsent direct message');
  assert.deepEqual(f.moves,[{employee_id:'frontend',project_id:'B'}]);assert.equal(f.document.getElementById('dispatch-target-select').value,'frontend');
  await f.submitCurrentTask();assert.equal(f.taskWrites[0].channel,'project');assert.equal(f.taskWrites[0].conversation_id,'moved-frontend');assert.equal(f.taskWrites[0].assigned_employee_id,'frontend');assert.equal(f.taskWrites[0].mode,'direct');
  f.switchProject('A');assert.equal(input.value,'group A');await f.switchView({type:'bot',id:'frontend'});assert.equal(input.value,'');assert.equal(f.project().root_path,'');
});

test('Bot drafts remain separate and a failed workspace move keeps the original draft and view', async () => {
  const f=fixture(),input=f.document.getElementById('chat-input-text');await f.switchView({type:'bot',id:'frontend'});input.value='frontend';
  await f.switchView({type:'bot',id:'backend'});assert.equal(input.value,'');input.value='backend';await f.switchView({type:'bot',id:'frontend'});assert.equal(input.value,'frontend');
  f.setMoveResponse(()=>({ok:false,status:409,json:async()=>({error:'Stop this chat first'})}));assert.equal(await f.changeBotWorkspace('B'),false);
  assert.equal(input.value,'frontend');assert.equal(f.project().id,'direct_frontend');assert.equal(f.view().type,'bot');
});

test('running Bot cannot move its workspace; leaving unsaved project edits can be cancelled', async () => {
  const f=fixture();await f.openFile('README.md');f.document.getElementById('code-content').value='unsaved A';f.setConfirm(false);
  assert.equal(await f.switchView({type:'bot',id:'frontend'}),false);assert.equal(f.project().id,'A');
  f.setConfirm(true);await f.switchView({type:'bot',id:'frontend'});f.filterAndRenderTimeline([{...task('running'),channel:'direct',assigned_employee_id:'frontend'}]);
  assert.equal(await f.changeBotWorkspace('B'),false);assert.equal(f.moves.length,0);assert.equal(f.project().id,'direct_frontend');
});

test('directoryless Bot single chat sends its private scope, direct channel and exact Bot', async () => {
  const f=fixture();await f.switchView({type:'bot',id:'bot_leader'});f.document.getElementById('chat-input-text').value='direct goal';await f.submitCurrentTask();
  assert.equal(f.taskWrites[0].project_id,'direct_bot_leader');assert.equal(f.taskWrites[0].channel,'direct');assert.equal(f.taskWrites[0].mode,'direct');assert.equal(f.taskWrites[0].assigned_employee_id,'bot_leader');
});

test('sidebar shows escaped model names as small secondary text instead of repeating roles', () => {
  const f=fixture();f.setEmployees([{id:'bot',name:'Custom Bot',role:'frontend',provider_id:'provider',model_id:'<img src=x onerror=alert(1)>'}]);f.renderSidebarBots();
  f.filterSidebar('custom');
  const list=f.document.getElementById('sidebar-bot-list'),sub=descendants(list).find(node=>node.className==='sidebar-bot-sub');
  assert.equal(sub.textContent,'<img src=x onerror=alert(1)>');assert.equal(sub.children.length,0);assert.match(sub.title,/provider/);
  const name=descendants(list).find(node=>node.className==='sidebar-item-name sidebar-bot-name');
  assert.equal(name.title,'Custom Bot','a truncated sidebar name retains its full text on hover');
});

test('sidebar shows running Bots only; idle chat stays reachable through an explicit search', async () => {
  const f=fixture({botsteam_sidebar_all_bots:'1'}),list=()=>f.document.getElementById('sidebar-bot-list');
  const ids=()=>descendants(list()).filter(n=>n.dataset?.botId&&n.tagName==='button').map(n=>n.dataset.botId);
  f.renderSidebarBots(); assert.deepEqual(ids(),[]); assert.match(list().textContent,/Status unknown/);
  const states={frontend:'running',bot:'waiting_approval'};
  f.window.BotsTeamProjectLive={employee:id=>states[id]?{state:states[id],text:states[id]}:{state:'idle',text:''}};
  await f.switchView({type:'bot',id:'bot_leader'});f.renderSidebarBots();
  assert.deepEqual(ids(),['frontend'],'selected idle and waiting Bots are not running');
  f.filterSidebar('bot_leader'); assert.deepEqual(ids(),['bot_leader']);
  f.filterSidebar(''); assert.deepEqual(ids(),['frontend']);
});

test('sidebar skips unread lookups for hidden Bots and reuses rows when refining a matching query', () => {
  const f=fixture(), list=f.document.getElementById('sidebar-bot-list'), reads=[];
  f.setEmployees([{id:'busy',name:'Builder',model_id:'fast'},{id:'idle',name:'Writer'}]);
  f.window.BotsTeamProjectLive={employee:id=>({state:id==='busy'?'running':'idle'})};
  f.window.BotsTeamNotifications={hasUnread:(_p,_c,id)=>{reads.push(id);return false;}};
  f.renderSidebarBots();assert.deepEqual(reads,['busy']);
  f.filterSidebar('buil');const row=list.children[0];assert.equal(row.dataset.botId,'busy');
  f.filterSidebar('builder fast');assert.equal(list.children[0],row);
});

test('sidebar team skips identical status-poll rebuilds and rebuilds when activity changes', () => {
  const f=fixture(),list=f.document.getElementById('sidebar-bot-list');
  const states={frontend:'running'};
  f.window.BotsTeamProjectLive={employee:id=>states[id]?{state:states[id],text:states[id]}:{state:'idle',text:''}};
  f.renderSidebarBots();
  const first=[...list.children],row=first[0];
  assert.equal(row.dataset.botId,'frontend');
  assert.equal(descendants(row).some(n=>/sidebar-(item|bot)-dot/.test(n.className||'')),false,'no hidden dot element');
  f.renderSidebarBots();
  assert.equal(list.children.length,first.length);assert.ok(list.children.every((n,i)=>n===first[i]),'an identical poll keeps the same nodes');
  states.frontend='waiting_approval';f.renderSidebarBots();
  assert.notEqual(list.children[0],row,'changed activity rebuilds the row');
  assert.match(list.textContent,/No Bots running/);
  const rebuilt=list.children[0];f.setLanguageForTest('zh');f.renderSidebarBots();
  assert.notEqual(list.children[0],rebuilt,'language change rebuilds');
});

test('late Bot scope response cannot replace a subsequently selected project', async () => {
  const f=fixture();let finish;f.setFetch(()=>new Promise(resolve=>{finish=resolve;}));const switching=f.switchView({type:'bot',id:'frontend'});const complete=finish;
  f.switchProject('B');complete({ok:true,json:async()=>({id:'direct_frontend',root_path:''})});assert.equal(await switching,false);assert.equal(f.project().id,'B');
});

test('late send success cannot clear another Bot draft in the same workspace', async () => {
  const f=fixture();let finish;f.setTaskResponse(()=>new Promise(resolve=>{finish=resolve;}));await f.switchView({type:'bot',id:'frontend'});f.document.getElementById('chat-input-text').value='same words';const pending=f.submitCurrentTask();
  await f.switchView({type:'bot',id:'backend'});f.document.getElementById('chat-input-text').value='same words';finish({ok:true,json:async()=>({id:'new'})});await pending;assert.equal(f.document.getElementById('chat-input-text').value,'same words');
});

test('direct stop ignores team and other Bots tasks in the same workspace', async () => {
  const f=fixture();await f.switchView({type:'bot',id:'frontend'});const all=[{...task('running'),id:'team',assigned_employee_id:'frontend',channel:'project'},{...task('running'),id:'mine',assigned_employee_id:'frontend',channel:'direct'},{...task('running'),id:'other',assigned_employee_id:'backend',channel:'direct'}];
  f.filterAndRenderTimeline(all);assert.deepEqual([...f.activeTasks()],['mine']);await f.stopCurrentTasks();assert.deepEqual(f.taskWrites,[{url:'/api/direct/stop',project_id:'direct_frontend',assigned_employee_id:'frontend'}]);assert.equal(f.cancelWrites.length,0);
});

test('lost Continue response reconciles by GET and a double tap never repeats the POST', async () => {
  const f=fixture(), old={...task('failed'),project_id:'A',control:{revision:3}}, writes=[], reads=[];
  f.renderTimeline([old]); const ref=f.refs().task; let reject;
  f.setFetch(async(url,options)=>{if(options.method==='POST'){writes.push([url,JSON.parse(options.body)]);return new Promise((_,no)=>{reject=no;});}
    reads.push(url);return {ok:true,json:async()=>[{...old,control:{revision:4,replacement_task_id:'next'}}]};});
  const first=f.continueTask(ref);await f.continueTask(ref);reject(new Error('response lost'));await first;
  assert.equal(writes.length,1);assert.equal(writes[0][0],'/api/tasks/task/retry');assert.equal(writes[0][1].revision,3);
  assert.ok(reads.some(url=>url.startsWith('/api/tasks?')));assert.equal(f.refs().task.recoveryActions.hidden,true);
});

test('latest failed turn surfaces provider settings only for structured diagnostics', () => {
  const f=fixture();f.renderTimeline([task('running')]);
  f.handleStreamEvent({id:1,task_id:'task',run_id:'r',type:'task_failed',payload:JSON.stringify({summary:'request failed',pi_failure:{source:'model',code:'authentication',status:401}})});
  f.renderTimeline([{...task('failed'),run_id:'r'}]);
  const ref=f.refs().task;
  assert.equal(ref.settingsBtn.hidden,false);assert.equal(ref.settingsFix.tab,'providers');
  assert.equal(ref.settingsBtn.parentElement,ref.recoveryActions);
  f.renderTimeline([{...task('failed'),run_id:'r',control:{replacement_task_id:'new'}}]);
  assert.equal(f.refs().task.settingsBtn.hidden,true);
  const textOnly=fixture();textOnly.renderTimeline([{...task('failed'),result_summary:'authentication error HTTP 401'}]);
  assert.equal(textOnly.refs().task.settingsBtn.hidden,true);
});

test('latest failed or stopped main turn has visible recovery outside hidden details', () => {
  const f=fixture();
  for (const [status,control,phase,visible] of [['failed',{},'',true],['cancelled',{user_interrupted:true},'',true],['failed',{replacement_task_id:'new'},'',false],['running',{},'cleanup_unknown',false],['completed',{user_interrupted:true},'',false]]) {
    f.renderTimeline([{...task(status),control,phase}]); const ref=f.refs().task;
    assert.equal(ref.recoveryActions.hidden,!visible,status);
    if (visible) { assert.equal(ref.recoveryActions.parentElement,ref.card); assert.equal(ref.card.hidden,false); }
  }
  f.renderTimeline([{...task('failed'),created_at:'2026-01-01'}, {...task('running'),id:'next',created_at:'2026-01-02'}]);
  assert.equal(f.refs().task.recoveryActions.hidden,true,'an older failure is not the current recovery target');
});

test('team reply hides all process/actions; interrupt still preserves observed task/run and recovery', async () => {
  const f=fixture(),child={...task('running'),parent_id:'parent',channel:'project',run_id:'observed-run',result_summary:'I am implementing the page.'};f.renderTimeline([child]);const ref=f.refs().task;
  assert.equal(ref.details.hidden,true);assert.equal(ref.actions.hidden,true);
  assert.equal(ref.sumTextNode.parentElement,ref.sumContent);
  f.renderTimeline([child]);assert.equal(f.refs().task,ref);assert.equal(ref.details.hidden,true);
  await ref.interruptBtn.listeners.click();assert.equal(f.cancelWrites[0].url,'/api/tasks/task/cancel');assert.equal(f.cancelWrites[0].body.expected_run_id,'observed-run');
  f.renderTimeline([{...child,status:'cancelled',control:{user_interrupted:true}}]);assert.equal(ref.interruptBtn.hidden,true);assert.equal(ref.details.hidden,true);
});

test('long member speech remains complete inline, never folded into execution details', () => {
  const f=fixture(),child={...task('completed'),parent_id:'parent',result_summary:'Short delivery'};f.renderTimeline([child]);const ref=f.refs().task;
  const full='Actual member delivery. '.repeat(40)+'[result.txt](./result.txt)';f.renderTimeline([{...child,result_summary:full}]);
  assert.equal(ref.memberPreview,undefined);assert.equal(ref.sumTextNode.parentElement,ref.sumContent);assert.equal(ref.sumTextNode.textContent,full);
  assert.equal(ref.details.hidden,true);assert.equal(ref.actions.hidden,true);
  f.renderTimeline([child]);assert.equal(ref.sumTextNode.parentElement,ref.sumContent);assert.equal(ref.sumTextNode.textContent,'Short delivery');
});

test('one Bot stop cancels all its unfinished steps in this turn, never another Bot/turn or settled work', async () => {
  const f = fixture(); f.setEmployees([{id:'bot_frontend',name:'Frontend Fixture'},{id:'bot_backend',name:'Backend Fixture'}]);
  const child = (id, emp, extra={}) => ({...task('running'), id, parent_id:'task', project_id:'A', channel:'project', assigned_employee_id:emp, run_id:`run-${id}`, ...extra});
  f.renderTimeline([task('running'), child('fe','bot_frontend'), child('fe-next','bot_frontend',{status:'pending',run_id:''}),child('fe-done','bot_frontend',{status:'completed'}), child('be','bot_backend'), {...task('running'),id:'another-turn',title:'Another round'},child('other-fe','bot_frontend',{parent_id:'another-turn'})]);
  const timeline = f.document.getElementById('chat-timeline'), blocks = descendants(timeline).filter(node => node.className === 'team-block');
  const turn = blocks.find(block => /Backend Fixture/.test(block.textContent)), other = blocks.find(block => block !== turn);
  assert.equal(blocks.length, 2); assert.match(turn.textContent, /Frontend Fixture/); assert.match(other.textContent, /Frontend Fixture/);
  const stops = descendants(turn).filter(node => node.className === 'team-chat-stop' && !node.hidden);
  assert.equal(stops.length, 2,'one stop per Bot in this turn, not one per task');assert.equal(stops[0].getAttribute('aria-label'),'Stop Frontend Fixture in this turn');
  assert.equal(descendants(turn).filter(node => node.className === 'team-chat-message' && ['fe','fe-next','fe-done'].includes(node.dataset.taskId)).length,3,'separate assignments retain their own message identity');
  await stops[0].listeners.click({stopPropagation(){}});
  assert.deepEqual(f.cancelWrites.map(write=>write.url).sort(),['/api/tasks/fe-next/cancel','/api/tasks/fe/cancel']);
  assert.equal(f.cancelWrites.find(write=>write.url==='/api/tasks/fe/cancel').body.expected_run_id,'run-fe');assert.equal(f.cancelWrites.find(write=>write.url==='/api/tasks/fe-next/cancel').body.expected_run_id,'');
  assert.equal(f.taskWrites.some(write => write.url === '/api/team/stop'), false);
  await f.switchView({type:'bot', id:'bot_frontend'}); f.filterAndRenderTimeline([task('running'), child('fe','bot_frontend')]);
  assert.equal(descendants(timeline).some(node => node.className === 'team-block'), false, 'single chats have no team block');
});

test('session renewal coalesces concurrent reads and never replays writes',async()=>{
  const f=fixture(),calls=[];let renewed=false;
  f.setFetch(async(url,options)=>{calls.push({url,options});if(url==='/api/session'){renewed=true;return {ok:true,json:async()=>({csrf:'fresh'})};}return {ok:renewed,status:renewed?200:401,json:async()=>({})};});
  await Promise.all([f.apiFetch('/api/a'),f.apiFetch('/api/b')]);assert.equal(calls.filter(c=>c.url==='/api/session').length,1);assert.equal(calls.length,5);
  calls.length=0;f.setFetch(async(url,options)=>{calls.push({url,options});return {ok:false,status:401};});const denied=await f.apiFetch('/api/tasks',{method:'POST',body:{title:'once'}});assert.equal(denied.status,401);assert.equal(calls.filter(c=>c.url==='/api/tasks').length,1);assert.equal(calls[0].options.headers['X-Botsteam-CSRF'],'fresh');
});

test('stream checkpoint separates replay actions, resumes cursor and ignores old connections',()=>{
  const f=fixture(),events=[];f.setWorkbench({event:(ev,name,replay)=>events.push({ev,replay})});f.startSSE();const first=f.sources.at(-1);
  const emit=(source,id)=>source.onmessage({data:JSON.stringify({id,task_id:'t',type:'workspace_preview',payload:'{}'})});
  emit(first,10);assert.equal(events.at(-1).replay,true);first.listeners.stream_ready();assert.equal(f.connection(),'connected');emit(first,11);assert.equal(events.at(-1).replay,false);
  first.onerror();assert.equal(f.connection(),'reconnecting');emit(first,12);assert.equal(events.at(-1).replay,true);f.startSSE();assert.match(f.sources.at(-1).url,/after_id=12$/);assert.equal(first.closed,true);
  const count=events.length;emit(first,13);assert.equal(events.length,count);first.listeners.stream_ready();assert.equal(f.connection(),'connecting');
});

test('status poll restores a closed stream after session/project switch race',async()=>{
  const f=fixture();f.startSSE();const old=f.sources.at(-1);old.readyState=2;
  f.setFetch(async()=>({ok:true,status:200,json:async()=>({active_runs:0})}));await f.pollStatus();assert.equal(old.closed,true);assert.notEqual(f.sources.at(-1),old);
});

test('stale per-tab CSRF refreshes credentials without replaying the failed write',async()=>{
  const f=fixture(),calls=[];let allow=false;
  f.setFetch(async(url,options)=>{calls.push({url,options});if(url==='/api/session'){allow=true;return {ok:true,json:async()=>({csrf:'new-tab-token'})};}return {ok:allow,status:allow?200:403};});
  assert.equal((await f.apiFetch('/api/tasks',{method:'POST',body:{title:'first'}})).status,403);assert.equal(calls.filter(c=>c.url==='/api/tasks').length,1);
  assert.equal((await f.apiFetch('/api/tasks',{method:'POST',body:{title:'retry'}})).status,200);assert.equal(calls.at(-1).options.headers['X-Botsteam-CSRF'],'new-tab-token');
});

test('roles panel renders dual-pane cards and default capability checkboxes, preserving legacy roles', () => {
  const f = fixture();
  f.setEmployees([
    { id: 'bot_leader', name: 'Leader', role: 'leader', task_level: 'senior' },
    { id: 'bot_frontend', name: '前端工程师', role: 'frontend', task_level: 'senior' },
    { id: 'bot_custom', name: 'Legacy Operator', role: 'operator', task_level: 'senior' }
  ]);
  f.renderBotSwitcher(true);
  const cardsList = f.document.getElementById('roles-cards-list');
  assert.equal(cardsList.children.length, 3);
  assert.match(cardsList.textContent, /Coordinator/);

  const html = fs.readFileSync(path.join(__dirname, '../web/index.html'), 'utf8');
  assert.doesNotMatch(html, /<option value="operator"/, 'operator is no longer an offered role');

  cardsList.children[1].listeners.click();
  assert.equal(f.document.getElementById('role-display-heading').textContent, 'Frontend');
  const chips = f.document.getElementById('role-capabilities-chips');
  const computer = chips.children.find(chip => /Computer Use/.test(chip.textContent));
  assert.ok(computer && computer.children[0].type === 'checkbox' && computer.children[0].checked, 'legacy null capabilities default Computer Use on and remain editable');

  cardsList.children[2].listeners.click();
  assert.equal(f.document.getElementById('cfg-role').value, 'operator', 'legacy roles are preserved, not blanked');

  const subtitle = f.document.getElementById('context-view-subtitle');
  assert.equal(subtitle.textContent, '');
});

test('diff viewer: deleted files are reviewable, errors stay text and late responses never overwrite', async () => {
  const f = fixture(); const tick = () => new Promise(resolve => setImmediate(resolve)); const diffs = new Map();
  f.setFetch(url => {
    if (url.startsWith('/api/file?')) return url.includes('gone.js') ? { ok: false, status: 404, json: async () => ({ error: 'not found' }) } : { ok: true, json: async () => ({ content: 'body', version: 'v' }) };
    if (url.startsWith('/api/diff?')) { const name = new URLSearchParams(url.split('?')[1]).get('path'); return new Promise(resolve => diffs.set(name, resolve)); }
    return new Promise(() => {});
  });
  const viewer = f.document.getElementById('diff-viewer'), save = f.document.getElementById('btn-save-file');
  await f.openFile('gone.js', 'diff'); await tick();
  assert.equal(f.document.getElementById('editor-current-path').textContent, 'gone.js', 'a file deleted this turn still opens in diff mode');
  assert.equal(save.disabled, true); assert.equal(f.document.getElementById('btn-editor-mode-source').disabled, true);
  diffs.get('gone.js')({ ok: true, json: async () => ({ path: 'gone.js', status: 'deleted', baseline: 'git_head', diff: '@@ -1,2 +0,0 @@\n-x\n-y\n', additions: 0, deletions: 2 }) }); await tick();
  assert.match(viewer.textContent, /Deleted/); assert.equal(viewer.textContent.includes('−x'), true);

  await f.openFile('a.js', 'diff'); await tick(); const lateA = diffs.get('a.js');
  await f.openFile('b.js', 'diff'); await tick();
  diffs.get('b.js')({ ok: false, status: 403, json: async () => ({ error: '<img src=x onerror=alert(1)>/child' }) }); await tick();
  assert.equal(viewer.innerHTML, undefined, 'diff viewer never assigns innerHTML');
  assert.equal(viewer.children[0].textContent, '<img src=x onerror=alert(1)>/child');
  lateA({ ok: true, json: async () => ({ status: 'modified', diff: '@@ -1,1 +1,1 @@\n-old A\n+new A\n', additions: 1, deletions: 1 }) }); await tick();
  assert.doesNotMatch(viewer.textContent, /new A/, 'a late diff for another file must not replace the current one');
});

test('empty moved conversation retains its Bot after reloading local preferences', () => {
  const f=fixture({botsteam_conversation_targets:JSON.stringify({'new-empty-thread':'frontend'})});f.selectConversation('new-empty-thread');
  assert.equal(f.document.getElementById('dispatch-target-select').value,'frontend');
});

test('switching a running direct Leader chat to Team hands the next message to a Leader-mode root instead of steering it', async () => {
  const f=fixture({botsteam_conversation_targets:JSON.stringify({c1:'team'})});
  f.setEmployees([{id:'bot_leader',role:'leader',model_id:'m',enabled:true},{id:'frontend',role:'frontend',model_id:'m',enabled:true}]);
  f.setCurrentProject({id:'A',leader_employee_id:'bot_leader'});f.selectConversation('c1');
  const running={...task('running'),id:'direct-root',project_id:'A',conversation_id:'c1',channel:'project',mode:'direct',assigned_employee_id:'bot_leader',created_at:'2026-01-01T00:00:00Z'};
  f.filterAndRenderTimeline([running]);f.updateSendStopButton();
  assert.equal(f.document.getElementById('dispatch-target-select').value,'team');
  assert.equal(f.document.getElementById('dispatcher-hint-text').textContent,'Enter to hand over to Team');
  const calls=[];let stopped=false;
  f.setFetch(async(url,options={})=>{calls.push({url,body:options.body?JSON.parse(options.body):null});
    if(url==='/api/team/stop'){stopped=true;return {ok:true,json:async()=>({ok:true,stopped_count:1})};}
    if(url.startsWith('/api/tasks?'))return {ok:true,json:async()=>[{...running,status:stopped?'cancelled':'running'}]};
    if(url==='/api/tasks')return {ok:true,json:async()=>({id:'team-root',project_id:'A',conversation_id:'c1'})};
    return new Promise(()=>{});});
  const input=f.document.getElementById('chat-input-text');
  f.setConfirm(false);input.value='delegate to frontend';f.handleComposerKeydown({key:'Enter',preventDefault(){}});for(let i=0;i<10;i++)await new Promise(resolve=>setImmediate(resolve));
  assert.equal(calls.length,0,'declining keeps the direct run untouched and never steers it');assert.equal(input.value,'delegate to frontend');
  f.setConfirm(true);f.handleComposerKeydown({key:'Enter',preventDefault(){}});for(let i=0;i<20;i++)await new Promise(resolve=>setImmediate(resolve));
  assert.equal(calls.some(call=>/\/steer$/.test(call.url)),false,'the frozen direct run is not steered');
  assert.deepEqual(calls[0],{url:'/api/team/stop',body:{project_id:'A',conversation_id:'c1'}});
  const submit=calls.find(call=>call.url==='/api/tasks');
  assert.ok(submit,'the message is resent as a new root');
  assert.equal(submit.body.mode,'leader');assert.equal(submit.body.assigned_employee_id,'bot_leader');assert.equal(submit.body.conversation_id,'c1');assert.equal(submit.body.description,'delegate to frontend');
});

test('Bot view Enter steers instead of queuing; empty Enter does nothing', async () => {
  const f=fixture();await f.switchView({type:'bot',id:'frontend'});f.filterAndRenderTimeline([{...task('running'),project_id:'direct_frontend',channel:'direct',assigned_employee_id:'frontend'}]);
  const input=f.document.getElementById('chat-input-text'),calls=[];
  f.handleComposerKeydown({key:'Enter',preventDefault(){}});assert.equal(f.cancelWrites.length,0);assert.equal(f.taskWrites.length,0);
  f.setFetch(async(url,options)=>{calls.push({url,body:JSON.parse(options.body)});return {ok:true,json:async()=>({id:'s',status:'queued'})};});
  input.value='next request';f.saveComposerDraft();assert.equal(f.document.getElementById('btn-send-stop').dataset.action,'steer');assert.equal(f.document.getElementById('send-mode-wrap').hidden,false);assert.equal(f.document.getElementById('action-btn-label').textContent,'Steer current task');
  f.handleComposerKeydown({key:'Enter',preventDefault(){}});for(let i=0;i<5;i++)await new Promise(resolve=>setImmediate(resolve));assert.equal(f.cancelWrites.length,0);assert.equal(calls[0].url,'/api/tasks/task/steer');assert.equal(calls[0].body.message,'next request');
  assert.equal(input.value,'');assert.equal(f.document.getElementById('btn-send-stop').dataset.action,'stop');assert.equal(f.document.getElementById('send-mode-wrap').hidden,true);
});

test('project-bound single Bot keeps direct layout and stops only this conversation', async () => {
  const f=fixture({botsteam_conversation_targets:JSON.stringify({solo:'frontend'})});f.selectConversation('solo');
  f.filterAndRenderTimeline([{...task('running'),id:'own',mode:'direct',conversation_id:'solo',assigned_employee_id:'frontend'},{...task('running'),id:'other',mode:'leader',conversation_id:'another'}]);
  assert.equal(f.document.getElementById('chat-timeline').dataset.view,'bot');assert.equal(f.refs().own.card.dataset.side,'left');
  assert.deepEqual([...f.activeTasks()],['own']);await f.stopCurrentTasks();assert.deepEqual(f.taskWrites,[{url:'/api/direct/stop',project_id:'A',assigned_employee_id:'frontend',conversation_id:'solo'}],f.document.getElementById('workspace-notice-text').textContent);assert.equal(f.cancelWrites.length,0);
});

test('successful direct and team stops do not create a top notice', async () => {
  for (const single of [true, false]) {
    const f = fixture();
    if (single) await f.switchView({type:'bot', id:'frontend'});
    const notice = f.document.getElementById('workspace-notice');
    const text = f.document.getElementById('workspace-notice-text');
    notice.hidden = true; text.textContent = '';
    await f.stopCurrentTasks();
    assert.equal(f.taskWrites[0].url, single ? '/api/direct/stop' : '/api/team/stop');
    assert.equal(notice.hidden, true); assert.equal(text.textContent, '');
  }
});

test('a completed team turn does not prevent the selected single Bot from being the main chat',async()=>{
 const f=fixture({botsteam_conversation_targets:JSON.stringify({solo:'frontend'})});f.selectConversation('solo');
 f.filterAndRenderTimeline([{...task('completed'),project_id:'A',id:'old-team',mode:'leader',conversation_id:'solo'},{...task('running'),project_id:'A',id:'own',mode:'direct',conversation_id:'solo',assigned_employee_id:'frontend'}]);
 assert.equal(f.document.getElementById('chat-timeline').dataset.view,'bot');
 assert.equal(f.document.getElementById('btn-send-stop').dataset.action,'stop');
 f.document.getElementById('chat-input-text').value='note'; f.updateSendStopButton();
 assert.equal(f.document.getElementById('send-mode-wrap').hidden,false);
 // The backend rejects a Direct stop once Team/Loop roots exist in the conversation.
 await f.stopCurrentTasks();assert.deepEqual(f.taskWrites,[{url:'/api/team/stop',project_id:'A',conversation_id:'solo'}]);
});

test('Leader picked alone after a team turn still stops through the conversation scope',async()=>{
 const f=fixture({botsteam_conversation_targets:JSON.stringify({solo:'bot_leader'})});f.selectConversation('solo');
 f.filterAndRenderTimeline([{...task('cancelled'),id:'old-team',mode:'leader',assigned_employee_id:'bot_leader',conversation_id:'solo'},{...task('running'),id:'own',mode:'direct',conversation_id:'solo',assigned_employee_id:'bot_leader'}]);
 assert.deepEqual([...f.activeTasks()],['own']);
 await f.stopCurrentTasks();assert.deepEqual(f.taskWrites,[{url:'/api/team/stop',project_id:'A',conversation_id:'solo'}]);
});

test('composer drafts persist per scope and successful sends remove only the submitted draft', async () => {
  const f=fixture(),input=f.document.getElementById('chat-input-text');input.value='group draft';f.saveComposerDraft();
  await f.switchView({type:'bot',id:'frontend'});input.value='private draft';f.saveComposerDraft();
  await f.submitCurrentTask();f.switchProject('A');assert.equal(input.value,'group draft');
  f.flushDrafts();const reloaded=fixture(Object.fromEntries(f.storage));assert.equal(reloaded.document.getElementById('chat-input-text').value,'group draft');
  await reloaded.switchView({type:'bot',id:'frontend'});assert.equal(reloaded.document.getElementById('chat-input-text').value,'');
});

test('copy reply uses the original Markdown, only after completion, and reports clipboard failure', async () => {
  const f=fixture(),copied=[];f.setClipboard(async text=>copied.push(text));const text='**Original Markdown**\n\n- one\n- two';
  f.renderTimeline([{...task('completed'),result_summary:text}]);const ref=f.refs().task;assert.equal(ref.copyBtn.hidden,false);await f.copyReply(ref);assert.deepEqual(copied,[text]);assert.equal(ref.copyBtn.textContent,'Copied');
  f.setClipboard(async()=>{throw new Error('denied');});await f.copyReply(ref);assert.match(f.document.getElementById('workspace-notice-text').textContent,/Could not copy/);
  f.renderTimeline([task('running')]);assert.equal(ref.copyBtn.hidden,true);await f.copyReply(ref);assert.deepEqual(copied,[text]);
});

test('startup restore never steals a newer pending Bot navigation', async () => {
  const f=fixture({botsteam_last_view:JSON.stringify({type:'bot',id:'frontend'})});f.setCurrentProject(null);f.simulateStartup();let restore,manual;
  f.setFetch((url,options)=>url==='/api/projects'?Promise.resolve({ok:true,json:async()=>[{id:'A'},{id:'B'}]}):url==='/api/direct'?new Promise(resolve=>{if(JSON.parse(options.body).employee_id==='frontend')restore=resolve;else manual=resolve;}):new Promise(()=>{}));
  const loading=f.loadProjects();await new Promise(resolve=>setImmediate(resolve));assert.equal(typeof restore,'function');const changing=f.switchView({type:'bot',id:'backend'});
  restore({ok:true,json:async()=>({id:'direct_frontend',root_path:''})});await loading;assert.equal(f.project(),null);
  manual({ok:true,json:async()=>({id:'direct_backend',root_path:''})});assert.equal(await changing,true);assert.equal(f.project().id,'direct_backend');
});

test('saving a new role refreshes heading and actions; a failed roster reload keeps the last valid roster', async () => {
  const f = fixture();
  const leader = { id: 'bot_leader', name: 'Leader', role: 'leader', task_level: 'senior', provider_id: 'p', model_id: 'm' };
  const saved = { id: 'bot_designer', name: 'Designer', role: 'backend', task_level: 'mid', provider_id: 'p', model_id: 'm', tool_capabilities: null };
  f.setProviders([{ id: 'p', models: [{ id: 'm' }] }]);
  f.setEmployees([leader]);
  f.renderBotSwitcher(true);
  f.loadBotConfigIntoForm(null);
  assert.match(f.document.getElementById('role-display-badge').textContent, /Unsaved draft/);
  f.document.getElementById('cfg-name').value = 'Designer';
  f.document.getElementById('cfg-provider').value = 'p';
  f.document.getElementById('cfg-model').value = 'm';
  const posts = [];
  f.setFetch(async (url, options = {}) => {
    if (url === '/api/employees' && options.method === 'POST') { posts.push(JSON.parse(options.body)); return { ok: true, json: async () => ({ id: 'bot_designer' }) }; }
    if (url.startsWith('/api/employees?')) return { ok: true, json: async () => [leader, saved] };
    return new Promise(() => {});
  });
  await f.saveBotConfiguration();
  assert.equal(posts.length, 1);
  assert.equal(f.document.getElementById('role-display-heading').textContent, 'Designer');
  assert.doesNotMatch(f.document.getElementById('role-display-badge').textContent, /Unsaved/);
  assert.equal(f.document.getElementById('btn-delete-bot').style.display, 'inline-flex');
  assert.match(f.document.getElementById('bot-save-feedback').textContent, /Saved/);
  assert.ok(f.document.getElementById('roles-cards-list').children.every(card => card.disabled === false), 'role cards re-enabled after saving');

  f.setFetch(async url => url.startsWith('/api/employees?') ? { ok: false, status: 500, json: async () => ({ error: 'database locked' }) } : new Promise(() => {}));
  await f.loadEmployees();
  assert.deepEqual(f.employees().map(employee => employee.id), ['bot_leader', 'bot_designer'], 'an API error object never replaces the roster');
});

test('welcome lineup puts the bots first: picking one only changes the handler, Bot view shows that Bot instead', () => {
  const f = fixture();
  f.setEmployees([{ id: 'bot_frontend', name: 'Frontend', role: 'frontend', enabled:true }, { id: 'bot_leader', name: 'Leader', role: 'leader', enabled:true }]);
  f.renderTargetPicker();
  f.renderHeroTeam();
  const host = f.document.getElementById('hero-team');
  assert.equal(host.hidden, false);
  const buttons = host.children[1].children;
  assert.deepEqual(buttons.map(b => b.dataset.target), ['team', 'bot_leader', 'bot_frontend'], 'team first, then Leader, then members');
  assert.equal(buttons[0].attributes['aria-pressed'], 'true');
  let changes = 0; f.document.getElementById('dispatch-target-select').addEventListener('change', () => { changes++; });
  buttons[2].listeners.click();
  assert.equal(f.document.getElementById('dispatch-target-select').value, 'bot_frontend');
  assert.equal(changes, 1, 'uses the same target change path as the composer');
  assert.equal(f.view().type, 'project', 'choosing a handler never leaves the project conversation');
  f.renderHeroTeam();
  assert.equal(host.children[1].children.find(b => b.dataset.target === 'bot_frontend').attributes['aria-pressed'], 'true');
});

test('full authoritative terminal reply remains inline and copyable after snapshot refresh and history replay',async()=>{
  const child={...task('running'),parent_id:'parent',channel:'project'},full='BEGIN完整原文🙂\n'+'结果与限制。'.repeat(10000)+'\nEND_FINAL',summary='Bounded handoff\n[bounded]';
  const events=[{id:1,task_id:'task',run_id:'r',type:'text_delta',payload:'Not the final answer'}, {id:2,task_id:'task',run_id:'r',type:'task_completed',payload:JSON.stringify({summary,reply:full})}];
  for(const replay of [false,true]){
    const f=fixture();f.handleStreamEvent({task_id:'task',run_id:'r',type:'run_starting',payload:'bot'},replay);f.renderTimeline([child]);const card=f.refs().task.card;
    for(const event of events)f.handleStreamEvent(event,replay);
    f.renderTimeline([{...child,status:'completed',result_summary:summary}]);
    const ref=f.refs().task;assert.equal(ref.card,card);assert.equal(ref.sumTextNode.textContent,full);assert.equal(ref.details.hidden,true);
    let copied;f.setClipboard(async text=>{copied=text;});await f.copyReply(ref);assert.equal(copied,full);
  }
});

test('App workspace refresh updates file metadata without reloading native Browser on live or replay events',async()=>{
  const f=fixture(),navigations=[];let lists=0,updates=0;
  f.setListResponse(async()=>{lists++;return {ok:true,json:async()=>['index.html',`generated-${lists}.txt`]};}); // each refresh changes the list; identical lists are covered below
  const w={nativeBrowser:{},previewPath:'http://localhost:3000/current-B',event(){},setFiles(){updates++;},reload:()=>navigations.push('reload'),previewFile:path=>navigations.push(path),navigate:url=>navigations.push(url)};
  f.setWorkbench(w);f.filterAndRenderTimeline([{...task('running'),id:'current-B'},{...task('running'),id:'background-A',conversation_id:'other-chat'}]);
  let id=0;
  for(const replay of [false,true]){
    for(const toolName of ['write','edit','bash'])f.handleStreamEvent({id:++id,task_id:'background-A',type:'tool_execution_end',payload:JSON.stringify({toolName})},replay);
    f.handleStreamEvent({id:++id,task_id:'background-A',type:'task_completed',payload:JSON.stringify({summary:'Done'})},replay);
    await f.flushTimers(150);
  }
  w.previewPath='index.html';f.handleStreamEvent({id:++id,task_id:'current-B',type:'tool_execution_end',payload:JSON.stringify({toolName:'edit'})});await f.flushTimers(150);
  assert.equal(lists,3);assert.equal(updates,3);assert.deepEqual(navigations,[]);
});

test('identical file refreshes skip the link version bump, reply re-render and list rebuild; changes, resets and empty lists still render',async()=>{
  const f=fixture();let files=['a.txt','b.txt'],updates=0;
  f.setListResponse(async()=>({ok:true,json:async()=>files}));
  f.setWorkbench({filesLoaded:true,files:new Set(),event(){},setFiles(){updates++;}});
  const list=f.document.getElementById('file-list');
  await f.loadFiles();const version=f.markdownOptions().version,first=list.children[0];
  assert.equal(updates,1);assert.equal(list.children.length,2);
  await f.loadFiles();await f.loadFiles();
  assert.equal(updates,1,'unchanged list does not reach workbench.setFiles');assert.equal(f.markdownOptions().version,version,'message links keep their render version');assert.equal(list.children[0],first,'list nodes are kept');
  files=['a.txt','b.txt','c.txt'];await f.loadFiles();
  assert.equal(updates,2);assert.notEqual(f.markdownOptions().version,version);assert.equal(list.children.length,3);
  list.replaceChildren();await f.loadFiles();assert.equal(updates,3,'a cleared list (project switch) renders the same files again');assert.equal(list.children.length,3);
  files=[];await f.loadFiles();await f.loadFiles();assert.equal(updates,5,'empty and error lists always render');assert.equal(list.children[0].className,'empty-state');
  files=['a.txt','b.txt','c.txt'];await f.loadFiles();assert.equal(updates,6,'leaving the empty state re-renders');
});

test('stream events resolve the current task object through replaced arrays, in-place replacement and appends',()=>{
  const f=fixture(),phase=(id,value,n)=>f.handleStreamEvent({id:n,task_id:id,type:'task_phase',payload:JSON.stringify({phase:value})});
  const a={...task('running'),id:'a'},tasks=[a];f.filterAndRenderTimeline(tasks);
  phase('a','one',1);assert.equal(a.phase,'one');
  const a2={...task('running'),id:'a'};tasks[0]=a2;phase('a','two',2);assert.equal(a2.phase,'two');assert.equal(a.phase,'one');
  const b={...task('running'),id:'b'};tasks.push(b);phase('b','three',3);assert.equal(b.phase,'three');
  const fresh=[{...task('running'),id:'b'},{...task('running'),id:'a'}];f.filterAndRenderTimeline(fresh);
  phase('a','four',4);phase('b','five',5);assert.equal(fresh[1].phase,'four');assert.equal(fresh[0].phase,'five');assert.equal(a2.phase,'two');assert.equal(b.phase,'three');
  phase('missing','six',6);assert.equal(fresh.some(t=>t.phase==='six'),false);
});

test('one timeline render refreshes the send button once, not once per reply',()=>{
  const f=fixture(),btn=f.document.getElementById('btn-send-stop');let writes=0,value='';
  Object.defineProperty(btn,'className',{get:()=>value,set:v=>{writes++;value=v;}});
  const tasks=Array.from({length:6},(_,i)=>({...task('completed'),id:`t${i}`,created_at:`2026-01-01T00:00:0${i}Z`}));
  writes=0;f.filterAndRenderTimeline(tasks);assert.equal(writes,1);
  writes=0;f.filterAndRenderTimeline(tasks);assert.equal(writes,1);
  writes=0;f.handleStreamEvent({id:1,task_id:'t0',type:'task_completed',payload:JSON.stringify({summary:'Done again'})});assert.ok(writes>=1,'SSE terminal state still refreshes the button directly');
});

test('member cards read /stats only when their details are opened',async()=>{
  const f=fixture(),urls=[];
  f.setFetch(async url=>{urls.push(url);return url.endsWith('/stats')?{ok:true,json:async()=>({contextUsage:{tokens:10,contextWindow:100}})}:new Promise(()=>{});});
  const root={...task('running'),id:'root',mode:'leader',assigned_employee_id:'bot_leader'},child={...task('running'),id:'child',parent_id:'root',assigned_employee_id:'frontend'};
  f.filterAndRenderTimeline([root,child]);
  const stats=()=>urls.filter(url=>url.endsWith('/stats'));
  assert.deepEqual(stats(),[]);
  const ref=f.refs().child;assert.ok(ref,'child card exists');
  ref.detailsHeader.listeners.click();await new Promise(resolve=>setImmediate(resolve));
  assert.deepEqual(stats(),['/api/tasks/child/stats']);assert.ok(ref.lastStats);
  ref.detailsHeader.listeners.click();ref.detailsHeader.listeners.click();await new Promise(resolve=>setImmediate(resolve));
  assert.equal(stats().length,1,'known stats are not read again');
  f.refs().root.detailsHeader.listeners.click();await new Promise(resolve=>setImmediate(resolve));assert.equal(stats().length,1,'root context comes from the main meter, not this card');
});

test('project switches reload MCP settings only when shown or holding a discarded draft',()=>{
  const f=fixture();let loads=0;const mcp={projectID:'A',dirty:false,loaded:true,busy:false,canLeave:()=>true,load(){loads++;this.dirty=false;this.loaded=true;}};
  const modal=f.document.getElementById('bot-config-modal');
  f.setMCP(mcp);f.setSettingsManager({tab:'mcp'});
  f.switchProject('B');assert.equal(loads,0,'closed settings do not read /api/mcp');assert.equal(mcp.loaded,false,'next open reloads');
  modal.classList.add('active');f.switchProject('A');assert.equal(loads,1,'visible MCP tab reloads');
  modal.classList.remove('active');mcp.dirty=true;f.switchProject('B');assert.equal(loads,2,'a discarded draft is still reset');assert.equal(mcp.dirty,false);
  f.setSettingsManager({tab:'providers'});modal.classList.add('active');f.switchProject('A');assert.equal(loads,2,'another settings tab does not read /api/mcp');
});

test('startup does not wait for provider settings and the first provider callback does not re-read models or members',()=>{
  const app=fs.readFileSync(path.join(root,'web/app.js'),'utf8');
  const at=app.indexOf('async function startApp'),start=app.slice(at,app.indexOf('await loadProjects();',at));
  assert.match(start,/const roster = \[loadEmployees\(\), loadAvailableModels\(\)\]; Promise\.allSettled\(\[loadProviders\(\)\]\); startupProviderLoad = settingsManager\?\.sequence; await Promise\.allSettled\(roster\);/);
  assert.doesNotMatch(start,/await[^;]*loadProviders/);
  assert.match(app,/onProviders: providers => \{\s*const reload = settingsManager\.sequence !== startupProviderLoad;[\s\S]{0,200}if \(reload\) loadAvailableModels\(\);[\s\S]{0,120}if \(reload\) loadEmployees\(\);/);
});

test('failed or invalid task snapshot stays visible and reports a safe recoverable error',async()=>{
  const f=fixture();f.filterAndRenderTimeline([task('running')]);const card=f.refs().task.card;
  for(const ok of [false,true]){
    f.setFetch(async()=>({ok,status:ok?200:500,json:async()=>({error:'PRIVATE SERVER DETAILS'})}));await f.loadTasks();
    assert.equal(f.refs().task.card,card);assert.match(f.document.getElementById('workspace-notice-text').textContent,/previous snapshot was kept/);assert.doesNotMatch(f.document.getElementById('workspace-notice-text').textContent,/PRIVATE/);
  }
  f.setFetch(async()=>({ok:true,json:async()=>[{...task('completed')}]}));await f.loadTasks();assert.equal(f.refs().task.sumTextNode.textContent,'final answer');
});

test('the team block is part of the Leader message that created it, below its words, not pinned to the turn top', () => {
  const f = fixture(); f.setEmployees([{id:'bot',name:'Lead',role:'leader'},{id:'bot_frontend',name:'Frontend Fixture'}]);
  const plan = {summary:'Build', tasks:[{key:'page',task_id:'child-page',assigned_employee_id:'bot_frontend',title:'Real page',acceptance:'Read actual file'}]};
  const at = n => `2026-01-01T00:00:0${n}Z`, root = {...task('running'), mode:'leader', channel:'project', created_at:at(0)};
  f.handleStreamEvent({id:1,task_id:'task',run_id:'run1',type:'run_starting',payload:'{}',created_at:at(1)});
  f.handleStreamEvent({id:2,task_id:'task',run_id:'run1',type:'text_delta',payload:'I will split the work.',created_at:at(2)});
  f.handleStreamEvent({id:3,task_id:'task',type:'team_plan',payload:JSON.stringify(plan),created_at:at(3)});
  f.renderTimeline([root, {...task('running'), id:'child-page', parent_id:'task', channel:'project', assigned_employee_id:'bot_frontend', created_at:at(4)}]);
  const timeline = f.document.getElementById('chat-timeline'), boards = descendants(timeline).filter(node => node.className==='team-block');
  assert.equal(boards.length, 1);
  const turn = timeline.children.find(node => node.className==='conversation-turn');
  assert.equal(turn.children.includes(boards[0]), false, 'not a top-level turn item');
  let card = boards[0]; while (card && !String(card.className).startsWith('chat-card ')) card = card.parentElement;
  assert.ok(card, 'hosted inside a chat card'); assert.equal(card.dataset.taskId, 'task');
  const slot = card.children.find(node => node.className==='chat-card-pipelines'), body = card.children.find(node => node.className==='chat-summary-box');
  assert.ok(card.children.indexOf(slot) > card.children.indexOf(body), 'pipeline follows the Leader words');
  assert.equal(turn.children.findIndex(node => node.dataset?.taskId==='child-page'), -1, 'the member is a row in the block, not a reply after the Leader');
});

test('Leader words retain their team block; members never show cards, stage tags or placeholders', () => {
  const f = fixture(); f.setEmployees([{id:'bot',name:'Lead',role:'leader'},{id:'bot_frontend',name:'Frontend Fixture'}]);
  const plan = {summary:'Build', tasks:[{key:'page',task_id:'child-page',assigned_employee_id:'bot_frontend',title:'Real page',acceptance:'Read actual file'}]};
  const at = n => `2026-01-01T00:00:0${n}Z`, root = {...task('running'), mode:'leader', channel:'project', created_at:at(0)};
  f.handleStreamEvent({id:1,task_id:'task',run_id:'run1',type:'run_starting',payload:'{}',created_at:at(1)});
  f.handleStreamEvent({id:2,task_id:'task',run_id:'run1',type:'text_delta',payload:'I will split the work.',created_at:at(2)});
  f.handleStreamEvent({id:3,task_id:'task',type:'team_plan',payload:JSON.stringify(plan),created_at:at(3)});
  f.handleStreamEvent({id:4,task_id:'child-page',run_id:'runc',type:'text_delta',payload:'Member starts.',created_at:at(4)});
  f.handleStreamEvent({id:5,task_id:'task',run_id:'run1',type:'text_delta',payload:' Waiting for the page.',created_at:at(5)});
  f.handleStreamEvent({id:6,task_id:'task',run_id:'run1',type:'task_phase',payload:JSON.stringify({phase:'waiting_children'}),created_at:at(6)});
  const tasks = [root, {...task('running'), id:'child-page', parent_id:'task', channel:'project', assigned_employee_id:'bot_frontend', created_at:at(3)}];
  f.renderTimeline(tasks);
  const timeline = f.document.getElementById('chat-timeline'), board = descendants(timeline).find(node => node.className==='team-block');
  let card = board; while (card && !String(card.className).startsWith('chat-card ')) card = card.parentElement;
  const body = card.children.find(node => node.className==='chat-summary-box'), slot = card.children.find(node => node.className==='chat-card-pipelines');
  let tail = card.children.find(node => node.className==='chat-summary-box chat-plan-tail');
  assert.ok(!tail || tail.hidden, 'the dispatch message is not split by its own pipeline');
  assert.ok(card.children.indexOf(body) < card.children.indexOf(slot), 'the whole dispatch message, then the pipeline');
  assert.match(body.textContent, /I will split the work\..*Waiting for the page\./s);
  // Words after the Leader yielded (same Run) follow the pipeline, in speaking order.
  f.handleStreamEvent({id:7,task_id:'task',run_id:'run1',type:'text_delta',payload:'Page reviewed.',created_at:at(7)});
  f.renderTimeline(tasks);
  tail = card.children.find(node => node.className==='chat-summary-box chat-plan-tail');
  assert.ok(tail && !tail.hidden && card.children.indexOf(slot) < card.children.indexOf(tail), 'dispatch message, pipeline, then later words');
  assert.match(tail.textContent, /Page reviewed\./); assert.doesNotMatch(tail.textContent, /Waiting for the page/);
  assert.match(body.textContent, /Waiting for the page\./); assert.doesNotMatch(body.textContent, /Page reviewed/);
  assert.equal(descendants(timeline).some(node => node.dataset?.taskId==='child-page' && String(node.className).startsWith('chat-card ')),false,'no member card in the timeline');
  assert.equal(descendants(timeline).some(node=>node.className==='chat-step-tag'),false);
  assert.equal(descendants(board).filter(node=>node.className==='team-chat-message').length,1);
});

function mainContextFixture() {
  const f=fixture(); f.setEmployees([{id:'bot',role:'leader',provider_id:'fixture',model_id:'model'}]);
  f.setProjects([{id:'A',leader_employee_id:'bot'},{id:'B',leader_employee_id:'bot'}]);
  f.setCurrentProject({id:'A',leader_employee_id:'bot'});
  f.document.getElementById('dispatch-target-select').value='team';
  f.renderTimeline([{...task('completed'),project_id:'A',created_at:'2026-01-01T00:00:01Z'}]); f.updateSendStopButton();
  return f;
}

test('persistent main-chat context uses native contextUsage only and ignores members', () => {
  const f=mainContextFixture(), ring=f.document.getElementById('main-context-ring');
  f.contextMeter().ingest('task',{tokens:{total:999999}});
  assert.equal(f.document.getElementById('main-context-percent').textContent,'—');
  assert.equal(ring.getAttribute('aria-valuenow'),undefined);
  f.contextMeter().ingest('task',{contextUsage:{tokens:25000,contextWindow:100000,percent:25}});
  assert.equal(f.document.getElementById('main-context').hidden,false);
  assert.equal(f.document.getElementById('main-context-percent').textContent,'25%');
  assert.equal(f.document.getElementById('main-context-tokens').textContent,'25.0K / 100.0K');
  f.contextMeter().ingest('child',{contextUsage:{tokens:90000,contextWindow:100000}});
  assert.equal(ring.getAttribute('aria-valuenow'),'25');
  f.contextMeter().ingest('task',{contextUsage:{tokens:0,contextWindow:100000}});
  assert.equal(f.document.getElementById('main-context-percent').textContent,'0%');
});

test('/compact is a local command with optional retention instructions, never a new task', async () => {
  const f=mainContextFixture(), calls=[];
  f.setFetch(async(url,options)=>{calls.push({url,options});return {ok:true,json:async()=>options?.method==='POST'?{tokensBefore:20000,estimatedTokensAfter:4000}:{contextUsage:{tokens:4000,contextWindow:100000}}};});
  const input=f.document.getElementById('chat-input-text'); input.value='/compact 保留接口和未完成任务';f.saveComposerDraft();
  await f.submitCurrentTask();
  const compact=calls.filter(call=>call.options?.method==='POST'); assert.equal(compact.length,1);
  assert.equal(compact[0].url,'/api/tasks/task/compact'); assert.equal(JSON.parse(compact[0].options.body).instructions,'保留接口和未完成任务');
  assert.equal(f.taskWrites.length,0);assert.equal(input.value,'');
  assert.equal(f.document.getElementById('main-context-percent').textContent,'4%');
  assert.match(f.document.getElementById('main-context-feedback').textContent,/Compacted/);
});

test('busy compaction preserves command and failed requests are not resent', async () => {
  const f=mainContextFixture(),input=f.document.getElementById('chat-input-text');
  f.renderTimeline([{...task('running'),project_id:'A'}]);input.value='/compact';await f.submitCurrentTask();
  assert.equal(input.value,'/compact');assert.equal(f.taskWrites.length,0);
  assert.match(f.document.getElementById('workspace-notice-text').textContent,/busy/);
  f.renderTimeline([{...task('completed'),project_id:'A'}]); let posts=0;
  f.setFetch(async(url,options)=>{if(options?.method==='POST')posts++;return {ok:false,status:409,json:async()=>({error:'Session is still settling'})};});
  await f.submitCurrentTask();assert.equal(posts,1);assert.equal(input.value,'/compact');
  assert.equal(f.document.getElementById('btn-context-compact').disabled,false);
});

test('slash completion respects IME and Enter executes only the completed command', () => {
  const f=mainContextFixture(),input=f.document.getElementById('chat-input-text');input.value='/';f.saveComposerDraft();
  assert.equal(f.document.getElementById('slash-commands').hidden,false);let prevented=0;
  f.handleComposerKeydown({key:'Enter',isComposing:true,preventDefault:()=>prevented++});assert.equal(input.value,'/');assert.equal(prevented,0);
  f.handleComposerKeydown({key:'Tab',preventDefault:()=>prevented++});assert.equal(input.value,'/compact ');assert.equal(prevented,1);
  assert.equal(f.document.getElementById('slash-commands').hidden,true);assert.equal(f.taskWrites.length,0);
});

test('late context reads cannot overwrite SSE or another conversation', async () => {
  const f=mainContextFixture();let resolve;
  f.setFetch(()=>new Promise(done=>{resolve=done;}));const load=f.contextMeter().load('task');
  f.contextMeter().ingest('task',{contextUsage:{tokens:4500,contextWindow:10000}});
  resolve({ok:true,json:async()=>({contextUsage:{tokens:1000,contextWindow:10000}})});await load;
  assert.equal(f.document.getElementById('main-context-percent').textContent,'45%');
  const late=f.contextMeter().load('task');f.selectConversation('other');
  resolve({ok:true,json:async()=>({contextUsage:{tokens:9000,contextWindow:10000}})});await late;
  assert.equal(f.document.getElementById('main-context-percent').textContent,'—');
});

test('switching conversation while compacting preserves the new draft and hides old feedback', async () => {
  const f=mainContextFixture(),input=f.document.getElementById('chat-input-text');let resolve;
  f.setFetch((url,options)=>options?.method==='POST'?new Promise(done=>{resolve=done;}):Promise.resolve({ok:false,status:404}));
  input.value='/compact';const send=f.submitCurrentTask();assert.equal(f.document.getElementById('btn-send-stop').disabled,true);
  f.selectConversation('other');input.value='new conversation draft';f.saveComposerDraft();
  resolve({ok:true,json:async()=>({tokensBefore:20000,estimatedTokensAfter:4000})});await send;
  assert.equal(input.value,'new conversation draft');assert.equal(f.document.getElementById('main-context-feedback').textContent,'');
});

test('a project-specific Leader owns the meter and absolute paths still send as normal messages', async () => {
  const f=mainContextFixture();f.setEmployees([{id:'other-leader',role:'leader'},{id:'bot',role:'leader',provider_id:'fixture',model_id:'model'}]);f.updateSendStopButton();
  f.contextMeter().ingest('task',{contextUsage:{tokens:5000,contextWindow:100000}});
  assert.equal(f.document.getElementById('main-context-percent').textContent,'5%');
  const input=f.document.getElementById('chat-input-text');input.value='/tmp/project 查看这个路径';await f.submitCurrentTask();
  assert.equal(f.taskWrites.length,1);assert.equal(f.taskWrites[0].description,'/tmp/project 查看这个路径');
});

test('Pi post-compaction estimates are labelled approximate until native usage becomes known', () => {
  const f=mainContextFixture();f.contextMeter().ingest('task',{contextUsage:{tokens:50100,contextWindow:100000}});
  f.handleStreamEvent({id:100,task_id:'task',type:'context_compacted',payload:JSON.stringify({tokensBefore:50100,estimatedTokensAfter:37565})});
  f.contextMeter().ingest('task',{contextUsage:{tokens:null,contextWindow:100000,percent:null}});
  assert.equal(f.document.getElementById('main-context-percent').textContent,'~38%');
  assert.equal(f.document.getElementById('main-context-tokens').textContent,'~37.6K / 100.0K');
  assert.match(f.document.getElementById('main-context-label').textContent,/est\./);
  f.contextMeter().ingest('task',{contextUsage:{tokens:36000,contextWindow:100000}});
  assert.equal(f.document.getElementById('main-context-percent').textContent,'36%');
  assert.equal(f.document.getElementById('main-context-tokens').textContent,'36.0K / 100.0K');
});

test('SSH files offer download: preflight errors stay in the app, confirmed downloads use the download endpoint', async () => {
  const f = fixture(), clicked = [];
  Element.prototype.click = function () { clicked.push(this.href); };
  try {
    f.document.body = new Element('body');
    f.setCurrentProject({id:'R', workspace:{kind:'ssh'}});
    f.renderFileList(['build/app.apk']);
    const row = f.document.getElementById('file-list').children[0];
    assert.equal(row.className, 'file-row');
    const [open, download] = row.children;
    assert.equal(open.dataset.filePath, 'build/app.apk'); assert.match(download.className, /file-download/);
    assert.equal(f.document.getElementById('btn-download-project').hidden, false);
    const calls = [];
    f.setFetch(async url => { calls.push(url); return url.includes('path=secret') ? {ok:false,status:403,json:async()=>({error:'path outside workspace'})} : {ok:true,status:200,json:async()=>({name:'app.apk',files:1,bytes:2048})}; });
    await download.listeners.click();
    assert.match(calls[0], /^\/api\/files\/download\?project_id=R&path=build%2Fapp\.apk&check=1$/);
    assert.deepEqual(clicked, ['/api/files/download?project_id=R&path=build%2Fapp.apk']);
    assert.equal(f.document.body.children.length, 0, 'temporary link removed');
    await f.downloadRemote('secret');
    assert.equal(clicked.length, 1, 'a refused preflight never starts a download');
    f.setConfirm(false); await f.downloadRemote('', true);
    assert.match(calls.at(-1), /folder=1&check=1$/); assert.equal(clicked.length, 1, 'declining keeps nothing');
    f.setCurrentProject({id:'L'}); f.renderFileList(['a.txt']);
    assert.equal(f.document.getElementById('file-list').children[0].className, 'file-item');
    assert.equal(f.document.getElementById('btn-download-project').hidden, true);
  } finally { delete Element.prototype.click; }
});

test('message download callback stays pending through SSH reconnect and resumes the file preflight once', async () => {
  const f=fixture(),clicked=[],calls=[];let reconnect;
  Element.prototype.click=function(){clicked.push(this.href);};
  try{
    f.document.body=new Element('body');f.setCurrentProject({id:'R',workspace:{kind:'ssh'}});
    f.setFetch(async(url,options)=>{
      calls.push({url,method:options.method});
      if(url==='/api/ssh/reconnect')return new Promise(resolve=>{reconnect=resolve;});
      const ready=calls.some(call=>call.url==='/api/ssh/reconnect');
      return ready?{ok:true,status:200,json:async()=>({name:'app.apk',files:1,bytes:2048})}:{ok:false,status:503,json:async()=>({error:'remote connection offline'})};
    });
    const pending=f.markdownOptions().download('build/app.apk');
    assert.equal(typeof pending?.then,'function','the Markdown callback must return the download promise');
    await new Promise(resolve=>setImmediate(resolve));assert.equal(clicked.length,0);
    assert.match(f.document.getElementById('workspace-notice-text').textContent,/Connecting to SSH/);
    reconnect({ok:true,status:200,json:async()=>({status:'ready'})});await pending;
    assert.equal(calls.filter(call=>call.url==='/api/ssh/reconnect').length,1);
    assert.equal(calls.filter(call=>call.url.includes('check=1')).length,2);
    assert.deepEqual(clicked,['/api/files/download?project_id=R&path=build%2Fapp.apk']);
  }finally{delete Element.prototype.click;}
});

test('offline downloads return an inline error and an explicit SSH recovery action without approving a decision', async () => {
  const f=fixture(),calls=[];f.setCurrentProject({id:'R',workspace:{kind:'ssh'}});
  f.setFetch(async(url,options)=>{calls.push(url);return url==='/api/ssh/reconnect'?{ok:false,status:409,json:async()=>({status:'needs_decision'})}:{ok:false,status:503,json:async()=>({error:'remote connection offline'})};});
  const result=await f.downloadRemote('build/app.apk');
  assert.match(result.error,/SSH.*not connected/);
  const notice=f.document.getElementById('workspace-notice');assert.equal(notice.hidden,false);assert.equal(notice.attributes.role,'alert');
  assert.equal(f.document.getElementById('workspace-notice-text').children[0].textContent,'Reconnect SSH');
  assert.equal(calls.length,2,'only one reconnect; no trust/install approval and no actual download');
});

test('download preserves a credential-storage failure and never continues in a different chat', async () => {
  const f=fixture();let resolve;const calls=[];f.setCurrentProject({id:'R',workspace:{kind:'ssh'}});
  f.setFetch(async url=>{calls.push(url);return url==='/api/ssh/reconnect'?{ok:false,status:502,json:async()=>({status:'offline',error:'remote connection offline: secure desktop credential storage unavailable'})}:{ok:false,status:503,json:async()=>({error:'remote connection offline'})};});
  assert.match((await f.downloadRemote('app.apk')).error,/Safe Storage.*Keychain/);
  f.setFetch(async url=>{calls.push(url);return url==='/api/ssh/reconnect'?new Promise(done=>{resolve=done;}):{ok:false,status:503,json:async()=>({error:'remote connection offline'})};});
  const pending=f.downloadRemote('app.apk');await new Promise(done=>setImmediate(done));
  f.selectConversation('other');resolve({ok:true,status:200,json:async()=>({status:'ready'})});await pending;
  assert.equal(calls.length,4,'a late reconnect never starts another check or a download in the new chat');
});

test('live memory_* events re-render the reply card, and only the latest reply of a task keeps the memory bar',()=>{
  const f=fixture(),root={...task('running'),mode:'direct',channel:'project',created_at:'2026-01-01T00:00:00Z'};
  const bars=()=>descendants(f.document.getElementById('chat-timeline')).filter(el=>String(el.className).includes('chat-memory-bar'));
  const send=(id,type,payload,run='r1')=>f.handleStreamEvent({id,type,task_id:'task',run_id:run,payload:typeof payload==='object'?JSON.stringify(payload):payload,created_at:`2026-01-01T00:00:${String(id).padStart(2,'0')}Z`});
  f.filterAndRenderTimeline([root]);
  send(1,'run_starting','');send(2,'text_delta','First answer');
  assert.equal(bars().length,0,'no bar before any memory event');
  send(3,'memory_boundary',{round:1,packed_bytes:40,core:[{id:'h',revision:1,representation:'full'}],references:[],overflow:[]});
  assert.equal(bars().length,1,'a live memory event renders without waiting for an unrelated event');
  assert.match(bars()[0].textContent,/Memory this turn · Provided Project handbook 1/);
  send(4,'memory_recorded',{kind:'memory',id:'n',revision:1},'');
  assert.match(bars()[0].textContent,/newly recorded 1/);
  send(5,'run_starting','','r2');send(6,'text_delta','Continued answer','r2');
  const visible=bars().filter(el=>!el.hidden);
  assert.equal(visible.length,1,'an older reply card hides its bar once it is no longer the latest');
  assert.equal(visible[0].parentElement,f.refs().task.card,'the visible bar belongs to the latest reply');
});

test('segmented Leader transcript preserves same-message streaming, real continuation times, final and copy through replay',async()=>{
  for(const replay of [false,true]){
    const f=fixture({},true),root={...task('running'),mode:'leader',channel:'project',created_at:'2026-01-01T00:00:00Z'};f.setEmployees([{id:'bot',name:'Leader',role:'leader'}]);f.renderTimeline([root]);
    const add=(id,type,payload)=>{const event={id,type,task_id:'task',run_id:'r1',payload:typeof payload==='object'?JSON.stringify(payload):payload,created_at:`2026-01-01T00:00:${String(id).padStart(2,'0')}Z`};f.handleStreamEvent(event,replay);f.handleStreamEvent(event,replay);};
    add(1,'assistant_message_start',{index:1});add(2,'text_delta','**Opening');const first=f.refs().task.sumTextNode.children[0];add(3,'text_delta',' speech**');
    assert.equal(f.refs().task.sumTextNode.children[0],first,'same speech section survives chunk updates');assert.equal(f.refs().task.sumTextNode.children.length,1);
    add(4,'assistant_message_end',{index:1});add(5,'team_plan',{summary:'Build',tasks:[{title:'Page'}]});add(6,'tool_execution_start',{toolName:'ask_user',toolCallId:'q'});add(7,'question_answered',{});add(8,'tool_execution_end',{toolName:'ask_user',toolCallId:'q'});
    add(9,'assistant_message_start',{index:2});add(10,'text_delta','## Final\n');add(11,'text_delta','**Exact** [file](./result.md)');add(12,'assistant_message_end',{index:2});
    const final='## Final\n**Exact** [file](./result.md)';add(13,'task_completed',{summary:'bounded',reply:final});f.renderTimeline([{...root,status:'completed',result_summary:'bounded'}]);
    const ref=f.refs().task;assert.equal(ref.sumTextNode.textContent,'Opening speech');assert.ok(ref.planTail&&!ref.planTail.hidden);assert.equal(ref.planTailBody.textContent.split('Exact').length,2,'authoritative final is visible only once');
    const marker=descendants(ref.planTailBody).find(el=>el.className==='transcript-continuation');assert.ok(marker&&!marker.hidden);const time=descendants(marker).find(el=>el.tagName==='time');assert.equal(time.dateTime,'2026-01-01T00:00:10Z');
    assert.ok(descendants(ref.planTailBody).some(el=>el.tagName==='strong'&&el.textContent==='Exact'));assert.ok(descendants(ref.planTailBody).some(el=>el.dataset.artifactPath==='result.md'));
    let copied;f.setClipboard(async value=>{copied=value;});await f.copyReply(ref);assert.equal(copied,final,'copy has no injected continuation markers or old speech');
    f.handleStreamEvent({id:14,type:'run_starting',task_id:'task',run_id:'r2',payload:'',created_at:'2026-01-01T00:00:14Z'},replay);
    f.handleStreamEvent({id:15,type:'text_delta',task_id:'task',run_id:'r2',payload:'Resumed reply',created_at:'2026-01-01T00:00:15Z'},replay);f.renderTimeline([root]);
    const resumed=f.refs().task.sumTextNode.children[0];assert.equal(resumed._marker.hidden,false);assert.equal(resumed._time.dateTime,'2026-01-01T00:00:15Z');
  }
});

test('background task completions never navigate even when Markdown URL extraction is present',()=>{
  const f=fixture({},true),navigations=[];f.setWorkbench({navigate:url=>navigations.push(url),event(){}});f.renderTimeline([task('running')]);
  f.setURLExtractor(()=> 'https://example.com/private');
  f.handleStreamEvent({id:1,task_id:'task',type:'task_completed',payload:JSON.stringify({summary:'[web](https://example.com/private)'})});assert.deepEqual(navigations,[]);
});

// Loop's single-Bot payload and uncertain-write guards moved to loops-regression.test.cjs:
// plans now use /api/loops, not /api/conversations + /api/tasks.
test('Loop entry is a short manager bridge, not an inline task submitter', () => {
 const source=fs.readFileSync(path.join(root,'web/app.js'),'utf8');
 assert.match(source,/function openLoopTask\(\) \{ getLoops\(\)\?\.open\(\); \}/);
 assert.doesNotMatch(source,/function submitLoopTask|loopUncertain|max_rounds:rounds/);
 assert.match(source,/isLoopConversation\(\).*return;/);
});

test('empty project refresh after navigation never restores a stale startup Bot view', async () => {
  const f = fixture({botsteam_last_view:JSON.stringify({type:'bot',id:'bot'})}), calls=[];
  f.setCurrentProject(null);
  f.setFetch(async (url, options={}) => { calls.push({url,method:options.method}); return {ok:true,json:async()=>url==='/api/direct'?{id:'direct_bot',root_path:''}:[]}; });
  await f.loadProjects();
  assert.equal(f.project(), null);
  assert.equal(calls.some(call => call.url==='/api/direct'), false, 'deleting the last project must keep its empty state');
});

test('cleanup-unknown SSE clears working presentation without inventing a failed terminal task', async () => {
  const f=fixture(),t={...task('running'),project_id:'A',run_id:'run-1'};f.renderTimeline([t]);
  const ref=f.refs().task;assert.equal(ref.card.classList.contains('is-running'),true);
  f.handleStreamEvent({id:901,task_id:'task',run_id:'run-1',type:'remote_execution',payload:JSON.stringify({state:'unknown',cleanup:'unconfirmed'})});
  assert.equal(ref.card.classList.contains('is-running'),false);assert.match(ref.badge.textContent,/cleanup unconfirmed/);assert.equal(ref.status,'running','durable terminal state is not fabricated');
  f.renderTimeline([{...t,phase:'cleanup_unknown'}]);assert.equal(f.refs().task.card,ref.card);assert.equal(ref.card.classList.contains('is-running'),false);assert.match(ref.presenceLabel.textContent,/cleanup unconfirmed/);
  assert.doesNotMatch(ref.presenceLabel.textContent,/Replying|Working|Waiting for response/);
  f.setFetch(async()=>({ok:true,json:async()=>({active_runs:1,live_runs:0,live_jobs:0,cleanup_pending_runs:1})}));await f.pollStatus();
  f.sources.at(-1).listeners.stream_ready();
  assert.equal(f.document.getElementById('active-runs-label').textContent,'1 cleanup unconfirmed');
});

test('plugin settings surface failed loads and failed consent writes without flipping the toggle', async () => {
  const f=fixture();f.setFetch(async()=>({ok:false,status:500,json:async()=>({error:'plugin state write failed'})}));
  await f.loadPluginsList();assert.match(f.document.getElementById('workspace-notice-text').textContent,/plugin state write failed/);
  const plugin={id:'fixture',name:'Fixture',description:'Test plugin',enabled:false,digest:'abc'};
  f.renderPluginsTable([plugin]);const tbody=f.document.getElementById('plugins-table-body'),row=tbody.children[0],button=row.children[3].children[0];
  const label=button.textContent;await button.listeners.click();assert.equal(button.textContent,label);assert.equal(plugin.enabled,false);assert.equal(button.disabled,false);
  assert.match(f.document.getElementById('workspace-notice-text').textContent,/plugin state write failed/);
  f.renderPluginsTable([{...plugin,error:'plugin.json must be a regular file'}]);
  assert.match(tbody.children[0].children[1].textContent,/plugin.json must be a regular file/);assert.equal(tbody.children[0].children[3].children[0].disabled,true);
});

test('plugin settings show origin, grants and tools, and update a bundled package only on a confirmed click', async () => {
  const f=fixture();const requests=[];
  const installed={id:'devkit',name:'Dev Toolkit',version:'1.0.0',description:'Exact utilities',capabilities:['file_read','network'],tools:[{name:'calc',description:'c'},{name:'hash',description:'h'}],enabled:true,digest:'abcdef0123456789',bundled:'official',update_available:true,bundled_version:'1.1.0'};
  f.setFetch(async(url,options)=>{requests.push({url,method:options?.method});return {ok:true,json:async()=>[{...installed,version:'1.1.0',update_available:false,bundled_version:undefined}]};});
  f.renderPluginsTable([installed,{id:'mine',name:'Mine',version:'0.1.0',description:'Local',capabilities:[],tools:[{name:'run',description:'r'}],enabled:false,digest:'ff'}]);
  const tbody=f.document.getElementById('plugins-table-body'),row=tbody.children[0],other=tbody.children[1];
  assert.match(row.children[0].textContent,/Dev Toolkit/);assert.match(row.children[0].textContent,/devkit · v1\.0\.0 · Bundled ID \(local copy differs\)/);
  assert.match(row.children[1].textContent,/Each call needs: Run a plugin, Read files, Access network/);assert.match(row.children[1].textContent,/Tools: calc, hash/);
  assert.match(other.children[0].textContent,/mine · v0\.1\.0 · Third-party/);assert.match(other.children[1].textContent,/Each call needs: Run a plugin$|Each call needs: Run a pluginTools/);
  assert.equal(other.children[3].children.length,1,'no update action for a package the app does not ship');
  const update=row.children[3].children[1];assert.equal(update.textContent,'Use bundled v1.1.0');
  f.setConfirm(false);await update.listeners.click();assert.deepEqual(requests,[],'a declined confirmation sends nothing');
  f.setConfirm(true);await update.listeners.click();
  assert.deepEqual(requests,[{url:'/api/plugins/devkit/update',method:'POST'}]);
  const updated=tbody.children[0];assert.equal(tbody.children.length,1);assert.match(updated.children[0].textContent,/v1\.1\.0/);assert.equal(updated.children[3].children.length,1,'update action disappears once current');
  f.renderPluginsTable([{...installed,bundled_version:'1.0.0'}]);
  assert.equal(tbody.children[0].children[3].children[1].textContent,'Restore bundled copy','same version but different bytes is a restore, not an update');
  f.setFetch(async()=>({ok:false,status:400,json:async()=>({error:'bundled package changed since startup'})}));
  const restore=tbody.children[0].children[3].children[1];await restore.listeners.click();
  assert.match(f.document.getElementById('workspace-notice-text').textContent,/bundled package changed since startup/);assert.equal(restore.disabled,false);
});
test('a slow file open rechecks edits made after the request and keeps them when discard is declined',async()=>{
  const f=fixture();await f.openFile('a.txt');let release;f.setFileResponse(()=>new Promise(resolve=>{release=resolve;}));
  const opening=f.openFile('b.txt');f.document.getElementById('code-content').value='new edits while B loads';f.setConfirm(false);
  release({ok:true,json:async()=>({content:'B text',version:'B'})});await opening;
  assert.equal(f.document.getElementById('editor-current-path').textContent,'a.txt');assert.equal(f.document.getElementById('code-content').value,'new edits while B loads');
  await f.saveCurrentFile();assert.equal(f.writes[0].path,'a.txt');assert.equal(f.writes[0].content,'new edits while B loads');
});
test('accepting discard after a slow read opens the requested file, but an in-flight save cannot be navigated away from',async()=>{
  const f=fixture();await f.openFile('a.txt');let release;f.setFileResponse(()=>new Promise(resolve=>{release=resolve;}));const opening=f.openFile('b.txt');
  f.document.getElementById('code-content').value='new edit';release({ok:true,json:async()=>({content:'B',version:'B'})});await opening;assert.equal(f.document.getElementById('code-content').value,'B');
  f.document.getElementById('code-content').value='save B';let finish;f.setSaveResponse(()=>new Promise(resolve=>{finish=resolve;}));const saving=f.saveCurrentFile();
  await f.openFile('c.txt');assert.equal(f.document.getElementById('editor-current-path').textContent,'b.txt');finish({ok:true,json:async()=>({version:'saved'})});await saving;
});
test('first model/reasoning configuration adopts the latest draft into its new conversation',async()=>{
  for(const thinking of ['medium','high']) {
    const f=fixture(),c=f.setupConversations(),input=f.document.getElementById('chat-input-text');input.value='original coding goal';let release;
    f.setFetch((url,options)=>url==='/api/conversations'?new Promise(resolve=>{release=resolve;}):url.endsWith('/model')?Promise.resolve({ok:true,json:async()=>({id:'first',project_id:'A',model_revision:1,model_overrides:{bot:{provider_id:'p',model_id:'m',thinking_level:thinking}}})}):new Promise(()=>{}));
    const saving=c.saveModel('bot',{provider_id:'p',model_id:'m',thinking_level:thinking});input.value='latest goal typed during creation';
    release({ok:true,json:async()=>({id:'first',project_id:'A',model_revision:0})});assert.equal(await saving,true);assert.equal(input.value,'latest goal typed during creation');assert.equal(c.selected,'first');
    f.flushDrafts();const drafts=JSON.parse(f.storage.get('botsteam_chat_drafts')).drafts;assert.equal(drafts.find(([key])=>key==='A:project:first')[1],input.value);assert.equal(drafts.some(([key])=>key==='A:project:'),false);
  }
});
test('late first-send acknowledgement never reselects a conversation after explicit navigation, including A-B-A',async()=>{
  for(const aba of [false,true]) {
    const f=fixture(),c=f.setupConversations(),input=f.document.getElementById('chat-input-text');c.list=[{id:'B',project_id:'A'},{id:'C',project_id:'A'}];let release,reads=0;
    f.setFetch((url,options)=>url==='/api/tasks'&&options?.method==='POST'?new Promise(resolve=>{release=resolve;}):url.startsWith('/api/conversations?')?(reads++,Promise.resolve({ok:true,json:async()=>url.includes('archived=1')?[]:[{id:'first',project_id:'A'},...c.list]})):new Promise(()=>{}));
    input.value='first goal';const sending=f.submitCurrentTask();c.select('B');if(aba){c.select('C');c.select('B');}input.value='draft for B';f.saveComposerDraft();
    release({ok:true,json:async()=>({id:'newtask',project_id:'A',conversation_id:'first',assigned_employee_id:'bot',status:'pending'})});await sending;await Promise.resolve();
    assert.equal(c.selected,'B');assert.equal(input.value,'draft for B');assert.equal(reads,0);f.flushDrafts();assert.equal(JSON.parse(f.storage.get('botsteam_chat_drafts')).drafts.find(([key])=>key==='A:project:B')[1],'draft for B');
  }
});
test('beforeunload protects dirty and saving files but leaves a clean editor alone',async()=>{
  const f=fixture();await f.openFile('a.txt');const input=f.document.getElementById('code-content');let prevented=0;
  const event=()=>({preventDefault(){prevented++;}});f.handleBeforeUnload(event());assert.equal(prevented,0);input.value='unsaved code';
  const dirty=event();f.handleBeforeUnload(dirty);assert.equal(prevented,1);assert.equal(dirty.returnValue,'');let release;f.setSaveResponse(()=>new Promise(resolve=>{release=resolve;}));const saving=f.saveCurrentFile();
  const busy=event();f.handleBeforeUnload(busy);assert.equal(prevented,2);release({ok:true,json:async()=>({version:'saved'})});await saving;f.handleBeforeUnload(event());assert.equal(prevented,2);
});
test('single-chat stop is one request for running and queued turns and cleanup failure preserves the draft',async()=>{
  const f=fixture();await f.switchView({type:'bot',id:'frontend'});f.filterAndRenderTimeline([{...task('running'),id:'a',mode:'direct',channel:'direct',assigned_employee_id:'frontend'},{...task('pending'),id:'b',mode:'direct',channel:'direct',assigned_employee_id:'frontend'}]);
  const input=f.document.getElementById('chat-input-text');input.value='keep draft';let release;const requests=[];
  f.setFetch((url,options)=>{if(url==='/api/direct/stop'){requests.push(JSON.parse(options.body));return new Promise(resolve=>{release=resolve;});}return new Promise(()=>{});});
  const stopping=f.stopCurrentTasks();await f.stopCurrentTasks();assert.equal(requests.length,1);assert.equal(f.cancelWrites.length,0);
  release({ok:false,status:409,json:async()=>({ok:false,task_ids:['a','b'],error:'cleanup unknown'})});await stopping;
  assert.equal(requests.length,1);assert.equal(input.value,'keep draft');assert.match(f.document.getElementById('workspace-notice-text').textContent,/Stop requested; cleanup is incomplete: cleanup unknown/);
});
test('first-send automatic selection moves newly typed follow-up draft, not the already submitted input',async()=>{
  const f=fixture(),c=f.setupConversations(),input=f.document.getElementById('chat-input-text');let release;
  f.setFetch((url,options)=>url==='/api/tasks'&&options?.method==='POST'?new Promise(resolve=>{release=resolve;}):url.startsWith('/api/conversations?')?Promise.resolve({ok:true,json:async()=>url.includes('archived=1')?[]:[{id:'first',project_id:'A'}]}):new Promise(()=>{}));
  input.value='sent input';const sending=f.submitCurrentTask();input.value='new unsent follow-up';f.saveComposerDraft();release({ok:true,json:async()=>({id:'newtask',project_id:'A',conversation_id:'first',assigned_employee_id:'bot',status:'pending'})});await sending;
  for(let i=0;i<12;i++)await Promise.resolve();assert.equal(c.selected,'first');assert.equal(input.value,'new unsent follow-up');f.flushDrafts();const drafts=JSON.parse(f.storage.get('botsteam_chat_drafts')).drafts;assert.equal(drafts.find(([key])=>key==='A:project:first')[1],'new unsent follow-up');assert.equal(drafts.some(([key])=>key==='A:project:'),false);
});

test('steer targets the active root instead of a newer queued follow-up and keeps failures',async()=>{
 const f=fixture(),input=f.document.getElementById('chat-input-text'),base={...task('running'),project_id:'A',channel:'project',conversation_id:'one',mode:'leader'};
 f.selectConversation('one');f.filterAndRenderTimeline([{...base,id:'old',created_at:'2026-01-01T00:00:01Z',run_id:'old-run'},{...base,id:'new',status:'pending',created_at:'2026-01-01T00:00:02Z',run_id:''},{...base,id:'child',parent_id:'old',created_at:'2026-01-01T00:00:09Z'},{...base,id:'foreign',conversation_id:'two',created_at:'2026-01-01T00:00:10Z'},{...base,id:'loop',loop_id:'l',created_at:'2026-01-01T00:00:11Z'}]);
 const calls=[];f.setFetch(async(url,options)=>{calls.push({url,body:JSON.parse(options.body)});return {ok:false,status:409,json:async()=>({error:'stale run'})};});input.value='keep';await f.submitSteer();
 assert.equal(calls.length,1);assert.equal(calls[0].url,'/api/tasks/old/steer');assert.equal(calls[0].body.expected_run_id,'old-run');assert.equal(input.value,'keep');
});
test('late steer acknowledgement cannot clear another conversation or its newer draft, including ABA',async()=>{
 const f=fixture(),input=f.document.getElementById('chat-input-text');f.selectConversation('one');f.filterAndRenderTimeline([{...task('running'),project_id:'A',channel:'project',conversation_id:'one',mode:'leader',created_at:'2026-01-01T00:00:01Z'}]);
 let release;f.setFetch(()=>new Promise(resolve=>{release=resolve;}));input.value='same draft';const pending=f.submitSteer();f.selectConversation('two');input.value='other';f.saveComposerDraft();f.selectConversation('one');input.value='same draft';f.saveComposerDraft();release({ok:true,json:async()=>({id:'s',status:'queued'})});await pending;
 assert.equal(input.value,'same draft');f.selectConversation('two');assert.equal(input.value,'other');f.selectConversation('one');assert.equal(input.value,'same draft');
});
test('persisted steer events render in the visible timeline and update without duplication',()=>{
 const f=fixture(),root={...task('running'),project_id:'A',channel:'project',mode:'leader',created_at:'2026-01-01T00:00:00Z'};f.filterAndRenderTimeline([root]);
 const event=(id,type,payload)=>({id,task_id:'task',run_id:'r',type,payload:JSON.stringify(payload),created_at:`2026-01-01T00:00:0${id}Z`});
 f.handleStreamEvent(event(1,'steer_queued',{id:'s',message:'<unsafe>'}));f.filterAndRenderTimeline([root]);let text=f.document.getElementById('chat-timeline').textContent;assert.match(text,/<unsafe>/);assert.match(text,/Queued · not yet delivered/);
 f.handleStreamEvent(event(2,'steer_delivered',{id:'s'}));f.handleStreamEvent(event(2,'steer_delivered',{id:'s'}));f.filterAndRenderTimeline([root]);text=f.document.getElementById('chat-timeline').textContent;assert.equal(text.split('<unsafe>').length,2);assert.match(text,/Delivered to Bot context/);
});
test('running single Bot: typed text steers and empty main button stops; empty Enter never stops',async()=>{
 const f=fixture();f.selectConversation('solo');const root={...task('running'),project_id:'A',channel:'project',conversation_id:'solo',mode:'direct',run_id:'run',created_at:'2026-01-01T00:00:00Z'};f.filterAndRenderTimeline([root]);
 const input=f.document.getElementById('chat-input-text'),calls=[];f.setFetch(async(url,options)=>{calls.push({url,body:JSON.parse(options.body)});return {ok:true,json:async()=>url.endsWith('/steer')?({id:'s',status:'queued'}):({ok:true,task_ids:['task']})};});
 f.handleComposerKeydown({key:'Enter',preventDefault(){}});assert.equal(calls.length,0);
 input.value='enter guide';f.updateSendStopButton();assert.equal(f.document.getElementById('action-btn-label').textContent,'Steer current task');assert.equal(f.document.getElementById('dispatcher-hint-text').textContent,'Enter to guide');
 f.handleComposerKeydown({key:'Enter',preventDefault(){}});for(let i=0;i<5;i++)await new Promise(resolve=>setImmediate(resolve));assert.equal(calls[0].url,'/api/tasks/task/steer');assert.equal(calls[0].body.message,'enter guide');assert.equal(calls[0].body.expected_run_id,'run');assert.equal(input.value,'');
 input.value='button guide';f.updateSendStopButton();await f.handleSendOrStop();assert.equal(calls[1].url,'/api/tasks/task/steer');assert.equal(calls[1].body.message,'button guide');assert.equal(input.value,'');
 await f.handleSendOrStop();assert.equal(calls.length,3);assert.equal(calls[2].url,'/api/direct/stop');
});

test('running ACP Bot queues the typed follow-up in the same conversation without a steer RPC',async()=>{
 const f=fixture(),c=f.setupConversations();f.selectConversation('solo');c.list=[{id:'solo',project_id:'A'}];c.selected='solo';const root={...task('running'),project_id:'A',channel:'project',conversation_id:'solo',mode:'direct',run_id:'run',steer_after_turn:true,created_at:'2026-01-01T00:00:00Z'};f.filterAndRenderTimeline([root]);
 const input=f.document.getElementById('chat-input-text'),calls=[];f.setFetch(async(url,options)=>{if(options?.method==='POST'){calls.push({url,body:JSON.parse(options.body)});return {ok:true,json:async()=>({...root,id:'queued',status:'pending'})};}return {ok:true,json:async()=>url.startsWith('/api/conversations?')&&!url.includes('archived=')?c.list:[]};});
 input.value='只补充这条';f.updateSendStopButton();
 assert.equal(f.document.getElementById('action-btn-label').textContent,'Queue for next turn');assert.equal(f.document.getElementById('send-mode-wrap').hidden,false);
 assert.equal(f.document.getElementById('btn-send-stop').dataset.action,'next');assert.match(f.document.getElementById('send-mode-steer').textContent,/unavailable for ACP/);
 await f.handleSendOrStop();assert.equal(calls.length,1);assert.equal(calls[0].url,'/api/tasks');assert.equal(calls[0].body.description,'只补充这条');assert.equal(calls[0].body.conversation_id,'solo');assert.equal(calls[0].body.assigned_employee_id,root.assigned_employee_id);assert.equal(input.value,'');
});

test('ACP coordinator queues while active and accepts current-turn notes while waiting for members', async () => {
  for (const [afterTurn, target] of [[true,'team'],[false,'team'],[true,'frontend']]) {
    const f = fixture({botsteam_conversation_targets:JSON.stringify({one:target})}), $ = id => f.document.getElementById(id);
    const c = f.setupConversations(); f.selectConversation('one'); c.list=[{id:'one',project_id:'A'}]; c.selected='one';
    const leader = f.employees().find(e => e.role === 'leader'); leader.provider_id = 'antigravity-acp';
    const root = {...task('running'), project_id:'A', conversation_id:'one', assigned_employee_id:leader.id, mode:'leader', channel:'project', run_id:'r', phase:afterTurn?'responding':'waiting_children', steer_after_turn:afterTurn};
    f.filterAndRenderTimeline([root]); $('chat-input-text').value='team note'; f.updateSendStopButton();
    const posts=[]; f.setFetch(async (url, opts) => {
      if(opts?.method === 'POST') posts.push([url,JSON.parse(opts.body)]);
      return {ok:true,json:async()=>url.endsWith('/steer')?{id:'note',status:'queued'}:url==='/api/tasks'?{...root,id:'next',status:'pending'}:[]};
    });
    if(target !== 'team') {
      assert.equal($('btn-send-stop').disabled,true); await f.handleSendOrStop(); assert.deepEqual(posts,[]); assert.equal($('chat-input-text').value,'team note'); continue;
    }
    assert.equal($('send-mode-wrap').hidden,false); assert.equal($('action-btn-label').textContent,afterTurn?'Queue for next turn':'Guide this team turn');
    await f.handleSendOrStop(); assert.equal(posts.length,1);
    if(afterTurn){const [url,body]=posts[0]; assert.equal(url,'/api/tasks'); assert.equal(body.conversation_id,'one'); assert.equal(body.mode,'leader'); assert.equal(body.assigned_employee_id,leader.id);}
    else assert.deepEqual(posts[0],['/api/tasks/task/steer',{message:'team note',expected_run_id:'r'}]);
  }
});

test('stopped unconfirmed steer can be restored after replay, without overwriting drafts or crossing conversations',async()=>{
 const events=[{id:1,type:'steer_queued',task_id:'task',run_id:'r',payload:JSON.stringify({id:'s',message:'Keep this steer'}),created_at:'2026-01-01T00:00:01Z'},{id:2,type:'steer_failed',task_id:'task',run_id:'r',payload:JSON.stringify({id:'s'}),created_at:'2026-01-01T00:00:02Z'}];
 for(const replay of [false,true]){
  const live=fixture(),running={...task('running'),project_id:'A',channel:'project',conversation_id:'one',mode:'leader',created_at:'2026-01-01T00:00:00Z'},root={...running,status:'cancelled'};
  live.selectConversation('one');live.filterAndRenderTimeline([running]);live.handleStreamEvent(events[0]);await live.stopCurrentTasks();assert.equal(live.taskWrites[0].url,'/api/team/stop');live.handleStreamEvent(events[1]);live.filterAndRenderTimeline([root]);
  const f=replay?fixture(Object.fromEntries(live.storage)):live,input=f.document.getElementById('chat-input-text');
  if(replay){f.selectConversation('one');f.filterAndRenderTimeline([root]);for(const event of events)f.handleStreamEvent(event,true);f.filterAndRenderTimeline([root]);}
  const writesBefore=f.taskWrites.length;
  const find=(node,predicate)=>predicate(node)?node:node.children.map(child=>find(child,predicate)).find(Boolean),timeline=f.document.getElementById('chat-timeline');
  const button=find(timeline,node=>node.textContent==='Restore to draft');assert.ok(button);assert.equal(button.hidden,false);assert.match(timeline.textContent,/Keep this steer/);assert.match(timeline.textContent,/Delivery unconfirmed · not automatically resent/);
  input.value='my existing draft';f.saveComposerDraft();button.dispatchEvent({type:'click'});assert.equal(input.value,'my existing draft');assert.match(f.document.getElementById('workspace-notice-text').textContent,/draft was kept/i);
  f.selectConversation('two');input.value='other conversation';f.saveComposerDraft();button.dispatchEvent({type:'click'});assert.equal(input.value,'other conversation');
  f.selectConversation('one');assert.equal(input.value,'my existing draft');input.value='';f.saveComposerDraft();button.dispatchEvent({type:'click'});assert.equal(input.value,'Keep this steer');assert.equal(f.taskWrites.length,writesBefore);assert.match(f.document.getElementById('workspace-notice-text').textContent,/delivery was unconfirmed/i);
  f.flushDrafts();assert.equal(JSON.parse(f.storage.get('botsteam_chat_drafts')).drafts.find(([key])=>key==='A:project:one')[1],'Keep this steer');
 }
});

test('recipient outcomes are visible separately and a failed member can restore the steer',()=>{
 const f=fixture(),root={...task('running'),project_id:'A',channel:'project',conversation_id:'one',mode:'leader',created_at:'2026-01-01T00:00:00Z'};
 f.selectConversation('one');f.setEmployees([{id:'frontend',name:'Frontend',role:'frontend'}]);f.filterAndRenderTimeline([root]);
 const event=(id,type,payload)=>({id,type,task_id:'task',run_id:'r',payload:JSON.stringify(payload),created_at:`2026-01-01T00:00:0${id}Z`}),recipient={id:'s',recipient_task_id:'child',employee_id:'frontend'};
 for(const e of [event(1,'steer_queued',{id:'s',message:'Shared instruction'}),event(2,'steer_recipient_queued',recipient),event(3,'steer_delivered',{id:'s'}),event(4,'steer_recipient_failed',recipient)])f.handleStreamEvent(e);
 f.filterAndRenderTimeline([root]);const timeline=f.document.getElementById('chat-timeline'),find=(node,predicate)=>predicate(node)?node:node.children.map(child=>find(child,predicate)).find(Boolean);
 assert.match(timeline.textContent,/Coordinator: Delivered to Bot context/);assert.match(timeline.textContent,/Frontend: Delivery unconfirmed/);
 const button=find(timeline,node=>node.textContent==='Restore to draft');assert.ok(button);assert.equal(button.hidden,false);button.dispatchEvent({type:'click'});assert.equal(f.document.getElementById('chat-input-text').value,'Shared instruction');
});

test('native retry events repaint live chat and replay without invented attempts', () => {
  for (const replay of [false, true]) {
    const f=fixture(), root={...task('running'),project_id:'A',channel:'project',conversation_id:''};
    f.filterAndRenderTimeline([root]);
    const event=(id,type,payload)=>({id,type,task_id:'task',run_id:'r',payload:JSON.stringify(payload),created_at:`2026-01-01T00:00:0${id}Z`});
    f.handleStreamEvent(event(1,'auto_retry_start',{attempt:1,max_attempts:10,delay_ms:2000,category:'rate_limit'}),replay);
    let text=f.document.getElementById('chat-timeline').textContent;assert.match(text,/Provider rate limit.*Retry 1\/10.*2s/);assert.doesNotMatch(text,/429/,'legacy category alone is not an observed status');
    f.handleStreamEvent(event(2,'auto_retry_start',{attempt:7,max_attempts:10,delay_ms:21800,category:'overloaded',status:503,detail:'upstream_auth_unavailable'}),replay);
    text=f.document.getElementById('chat-timeline').textContent;assert.match(text,/HTTP 503 · No upstream account.*Retry 7\/10 · Backoff 22s/);assert.doesNotMatch(text,/Retry 1\/10/);
    f.handleStreamEvent(event(3,'auto_retry_end',{attempt:7,success:true}),replay);
    assert.doesNotMatch(f.document.getElementById('chat-timeline').textContent,/Retry 7\/10/);
  }
});

// Opt-in real DOM regression, with an isolated profile and a loopback-only mock
// API. No installed app, database, remote host or model is accessed.
// BOTSTEAM_SCROLL_BROWSER=1 node --test --test-name-pattern=Chromium scripts/web-regression.test.cjs
test('Chromium native scroll, layout clipping and asynchronous cross-project restoration', {skip:process.env.BOTSTEAM_SCROLL_BROWSER !== '1', timeout:45000}, async () => {
  const {execFile} = require('node:child_process'), {promisify} = require('node:util');
  assert.ok(process.env.PI_SCRATCH_DIR, 'set PI_SCRATCH_DIR for the isolated browser profile');
  const temp = fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR, 'scroll-regression-'));
  const runner = path.join(temp, 'runner.cjs');
  fs.writeFileSync(runner, `(${scrollChromiumRegression.toString()})();`);
  try {
    const {stdout} = await promisify(execFile)(require('electron'), [runner], {timeout:40000, env:{...process.env, ELECTRON_RUN_AS_NODE:'', BOTSTEAM_SCROLL_ROOT:root, BOTSTEAM_SCROLL_PROFILE:temp}});
    const result = JSON.parse(stdout.trim());
    assert.ok(result.nativeScrolls > 10 && result.nativeWheels >= 3, JSON.stringify(result));
    console.log('isolated Chromium:', result);
  } finally { fs.rmSync(temp, {recursive:true,force:true}); }
});

async function scrollChromiumRegression() {
  const {app,BrowserWindow} = require('electron');
  const fs = require('node:fs'), path = require('node:path'), http = require('node:http'), assert = require('node:assert/strict');
  const web = path.join(process.env.BOTSTEAM_SCROLL_ROOT, 'web');
  app.setPath('userData', path.join(process.env.BOTSTEAM_SCROLL_PROFILE, 'profile'));
  const tasks = (p,c,n) => Array.from({length:n}, (_,i) => ({id:`${p}-${c}-${i}`,project_id:p,conversation_id:c,assigned_employee_id:'bot',mode:'leader',status:'completed',title:`Task ${i}`,description:'Test message '.repeat(25),result_summary:'Result '.repeat(c === 'two' ? 150 : 40)}));
  const snapshots = {A:[...tasks('A','one',12),...tasks('A','two',20)], B:tasks('B','one',5)};
  const server = http.createServer((req,res) => {
    const url = new URL(req.url,'http://localhost'), p = url.searchParams.get('project_id') || 'A';
    if (url.pathname === '/api/events') {
      res.writeHead(200,{'Content-Type':'text/event-stream'}); res.write(': isolated replay\n\n');
      const c=url.searchParams.get('conversation_id'); assert.ok(c); assert.equal(url.searchParams.get('project_updates'),'1');
      const id=c==='one'?1:7, after=Number(url.searchParams.get('after_id')); const event = {id,project_id:p,conversation_id:c,task_id:`${p}-${c}-0`,type:'text_delta',payload:'historical replay'};
      const replay = setTimeout(() => {if(id>after)res.write(`id: ${id}\ndata: ${JSON.stringify(event)}\n\n`);},90);
      const ready = setTimeout(() => res.write(`event: stream_ready\ndata: {"after_id":${Math.max(after,id)}}\n\n`),140);
      req.on('close', () => {clearTimeout(replay);clearTimeout(ready);}); return;
    }
    if (url.pathname.startsWith('/api/')) {
      assert.equal(req.method,'GET','the browser regression must not issue writes');
      const data = url.pathname === '/api/tasks' ? snapshots[p] || [] : url.pathname === '/api/conversations' ? (url.searchParams.has('archived') ? [] : (p === 'A' ? ['one','two'] : ['one']).map(id => ({id,project_id:p,title:`${p} ${id}`}))) : url.pathname === '/api/employees' ? [] : {};
      // Exercise both list-before-tasks and tasks-before-list/observe races.
      const delay = (url.pathname === '/api/tasks') === (p === 'A') ? 75 : 30;
      setTimeout(() => {res.writeHead(200,{'Content-Type':'application/json'});res.end(JSON.stringify(data));},delay); return;
    }
    const file = path.join(web,url.pathname === '/' ? 'index.html' : url.pathname);
    if (!file.startsWith(web + path.sep)) {res.writeHead(403).end();return;}
    try {
      let data = fs.readFileSync(file);
      if (url.pathname === '/app.js') data = Buffer.from(data.toString().replace('  initSession();', `
        window.scrollTest = {switchProject, loadTasks, select:id=>conversationsUI.select(id), render:tasks=>{lastLoadedTasks=tasks;filterAndRenderTimeline(tasks);},
          event:ev=>handleStreamEvent(ev,true), controller:()=>timelineScroll, state:()=>({project:currentProject?.id,conversation:currentConversationId,count:lastLoadedTasks.length,replayed:Object.values(taskStreams).some(s=>s.lastID>0)}),
          init:()=>{setupTimelineScroll();projects=[{id:'A'},{id:'B'}];conversationsUI=new window.BotsTeamConversations({api:conversationHistoryAPI,project:()=>currentProject,language:()=>currentLang,icon:()=>{},onSelect:selectConversation,onLoaded:timelineConversationsLoaded,onLoadFailure:timelineConversationsFailed,notice:showNotice,rerender:renderConversationRail});}};
      `));
      res.writeHead(200,{'Content-Type':file.endsWith('.js')?'text/javascript':file.endsWith('.css')?'text/css':file.endsWith('.html')?'text/html':'application/octet-stream'});res.end(data);
    } catch {res.writeHead(404).end();}
  });
  let win, failed = false;
  try {
    await app.whenReady(); await new Promise(resolve => server.listen(0,'127.0.0.1',resolve));
    win = new BrowserWindow({show:false,width:1100,height:720,webPreferences:{sandbox:true,contextIsolation:true,backgroundThrottling:false}});
    win.webContents.on('console-message', event => { if (event.level === 'error') console.error('renderer:', event.message); });
    const origin = `http://127.0.0.1:${server.address().port}`;
    win.webContents.session.webRequest.onBeforeRequest((details,callback) => callback({cancel:!details.url.startsWith(origin + '/') && details.url !== 'about:blank'}));
    await win.loadURL(origin + '/'); win.webContents.debugger.attach('1.3');
    const js = code => win.webContents.executeJavaScript(code);
    const settle = () => new Promise(resolve => setTimeout(resolve,250));
    const position = () => js(`({top:t.scrollTop,max:t.scrollHeight-t.clientHeight,...scrollTest.state()})`);
    const bottom = async label => {await settle();const s=await position();assert.ok(Math.abs(s.top-s.max)<2,`${label}: ${JSON.stringify(s)}`);};
    const go = async (p,c) => {
      const samples=await js(`new Promise(resolve=>{scrollTest.switchProject(${JSON.stringify(p)});const samples=[];let left=12;function frame(){const hero=document.getElementById('welcome-hero-card'),status=t.querySelector('.timeline-load-state'),s=scrollTest.state();samples.push({loading:!!status,welcome:!!hero&&getComputedStyle(hero).display!=='none',wrongBody:Array.from(t.querySelectorAll('[data-task-id]')).some(node=>!node.dataset.taskId.startsWith(${JSON.stringify(p+'-')})),gap:t.scrollHeight-t.clientHeight-t.scrollTop,count:s.count});if(--left)requestAnimationFrame(frame);else resolve(samples);}requestAnimationFrame(frame);})`);
      assert.ok(samples.every(s=>!s.welcome&&!s.wrongBody&&(s.loading||Math.abs(s.gap)<2)),`cold restore must reveal only positioned target history: ${JSON.stringify(samples)}`);
      await settle();const s=await position();assert.equal(s.project,p);assert.equal(s.conversation,c);assert.ok(s.count>0);
    };
    const offset = async (top,label) => {await settle();const s=await position();assert.ok(Math.abs(s.top-top)<2,`${label}: wanted ${top}, ${JSON.stringify(s)}`);};
    const wheel = async deltaY => {
      const {x,y} = await js(`(()=>{const r=t.getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2};})()`);
      await win.webContents.debugger.sendCommand('Input.dispatchMouseEvent',{type:'mouseWheel',x,y,deltaY,deltaX:0});
      await settle(); return (await position()).top;
    };
    // No dispatchEvent('scroll'): these are asynchronous native Chromium events.
    await js(`window.t=document.getElementById('chat-timeline');window.nativeScrolls=0;window.nativeWheels=0;t.addEventListener('scroll',e=>{if(e.isTrusted)nativeScrolls++;});t.addEventListener('wheel',e=>{if(e.isTrusted)nativeWheels++;});scrollTest.init();`);
    await go('A','one'); await bottom('A one initially bottom');
    const opening = await js(`new Promise(resolve=>{scrollTest.select('two');const samples=[];let left=16;function frame(){samples.push({gap:t.scrollHeight-t.clientHeight-t.scrollTop,entering:t.querySelectorAll('.motion-enter').length});if(--left)requestAnimationFrame(frame);else resolve(samples);}requestAnimationFrame(frame);})`);
    assert.ok(opening.every(sample=>Math.abs(sample.gap)<2 && sample.entering===0),`history must open at the bottom without an animated pass: ${JSON.stringify(opening)}`);
    await bottom('A two initially bottom');
    await go('B','one'); await bottom('B initially bottom');
    const bTop = await wheel(-260); assert.ok(bTop>0 && bTop<(await position()).max-50);
    await go('A','two'); await bottom('A two restored via conversations.load');
    await js(`scrollTest.select('one')`); await bottom('A one independent bottom');
    const aTop = await wheel(-550); assert.ok(aTop<(await position()).max-50);
    await js(`scrollTest.select('two')`); await bottom('A two still follows');
    // Replacing/reflowing a short layout discards anchors and clips scrollTop.
    // Restoring the full DOM before the observer runs still queues a native scroll.
    const clip = `(()=>{const old=Array.from(t.children).slice(1),short=old.map(el=>{const n=el.cloneNode(true);Object.assign(n.style,{height:'2px',minHeight:'0',overflow:'hidden'});return n;});old.forEach((el,i)=>el.replaceWith(short[i]));const clipped=t.scrollTop;short.forEach((el,i)=>el.replaceWith(old[i]));return clipped;})()`;
    const clipped = await js(clip); assert.ok(clipped<(await position()).max-100);
    await bottom('layout clipping is not user intent');
    const at = async (label, top) => {await settle();const s=await position();assert.ok(Math.abs(s.top-top)<2,`${label}: ${JSON.stringify({...s,expected:top})}`);};
    await go('B','one'); await at('B returns to where it was read', bTop);
    await go('A','two'); await bottom('A two, left at the latest, opens latest');
    await js(`scrollTest.select('one')`); await at('A one returns to where it was read', aTop);
    // Non-wheel native scrolling (scrollbar/selection/programmatic) is never pulled back,
    // even while output keeps growing: no back-and-forth scroll events (flicker).
    const {x:px,y:py} = await js(`(()=>{const r=t.getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2};})()`);
    await win.webContents.debugger.sendCommand('Input.dispatchMouseEvent',{type:'mousePressed',x:px,y:py,button:'left',clickCount:1});
    const half = await js(`(()=>{window.trace=[];t.addEventListener('scroll',()=>trace.push(t.scrollTop));t.scrollTop=Math.round((t.scrollHeight-t.clientHeight)/2);return t.scrollTop;})()`);
    await settle(); await win.webContents.debugger.sendCommand('Input.dispatchMouseEvent',{type:'mouseReleased',x:px,y:py,button:'left',clickCount:1});
    for (let i=0;i<12;i++) {await js(`scrollTest.event({id:${50+i},task_id:'A-one-11',type:'text_delta',payload:'streaming '.repeat(40)})`);await new Promise(r=>setTimeout(r,40));}
    await offset(half,'native non-wheel scroll is kept while output streams');
    const reversals = await js(`trace.filter(v=>Math.abs(v-${half})>1).length`); assert.equal(reversals,0,'no scroll fighting');
    // A native upward input wins over a queued replay frame and a delayed GET.
    await js(`document.getElementById('btn-new-messages').click();scrollTest.event({id:2,task_id:'A-one-0',type:'text_delta',payload:'queued replay'});scrollTest.loadTasks();`);
    const newerTop = await wheel(-420); await offset(newerTop,'new user scroll wins over replay and GET');
    assert.ok(newerTop<(await position()).max-100);
    await js(`const spacer=document.createElement('div');spacer.style.height='400px';t.lastElementChild.appendChild(spacer);`); await offset(newerTop,'late layout must not pull up-scrolled user down');
    await js(`document.getElementById('btn-new-messages').click()`); await bottom('explicit bottom resumes following');
    win.setSize(950,800); await bottom('native viewport resize follows bottom'); win.setSize(1100,720); await bottom('viewport restored');
    await js(`t.scrollTop=40`); await settle();
    await go('B','one'); await at('B keeps its reading position through all replay/layout changes', bTop);
    await go('A','one'); await bottom('a programmatic scroll is not reading intent: A, left following, opens latest');
    const following = await require(path.join(process.env.BOTSTEAM_SCROLL_ROOT,'scripts/chat-scroll-browser.cjs')).verify({js,tasks:snapshots.A.filter(task=>task.conversation_id==='one'),settle,key:async(key,code)=>{win.webContents.focus();for(const type of ['keyDown','keyUp'])await win.webContents.debugger.sendCommand('Input.dispatchKeyEvent',{type,key,code:key,windowsVirtualKeyCode:code,nativeVirtualKeyCode:code,...(type==='keyDown'&&key==='Enter'?{text:'\r',unmodifiedText:'\r'}:{})});}});
    const result = await js(`({nativeScrolls,nativeWheels,replayed:scrollTest.state().replayed})`); assert.ok(result.replayed); console.log(JSON.stringify({...result,following}));
  } catch (error) {failed=true;console.error(error.stack || error);}
  finally {win?.destroy();server.closeAllConnections();server.close();app.exit(failed?1:0);}
}

test('waiting shows returned sibling calls, not a test verdict or nested work',()=>{
  const f=fixture(),root={...task('running'),project_id:'A',channel:'project',conversation_id:'',run_id:'r'};
  f.filterAndRenderTimeline([root]);
  let id=0;
  const send=(kind,toolCallId,toolName,isError=false)=>f.handleStreamEvent({id:++id,type:'tool_execution_'+kind,task_id:'task',run_id:'r',payload:JSON.stringify({toolCallId,toolName,isError}),created_at:new Date(Date.now()-20000+id).toISOString()});
  send('start','a','bash');send('start','b','read');send('start','c','grep');send('start','c/child','read');
  assert.equal(f.refs().task.presenceLabel.textContent,'Command · Read +1');
  send('end','c/child','read');send('end','unknown','ls');send('end','b','read',true);
  const ref=f.refs().task,ui=new f.window.BotsTeamConversationUI(),time=ref.observedWait.since+20000;
  assert.equal(ref.presenceLabel.textContent,'Command · Search');
  ui.tickPresence(ref,time);assert.equal(ref.presenceTime.textContent,'1/3 returned · oldest 0:20');
  send('end','b','read');send('end','c','grep');ui.tickPresence(ref,time);
  assert.equal(ref.presenceTime.textContent,'2/3 returned · waiting 0:20');
  assert.equal(f.window.BotsTeamMessageProjection.waitText(ref.observedWait,false,time),'已返回 2/3 · 等待 0:20');
  ui.tickPresence(ref,time,false);assert.equal(ref.presenceTime.textContent,'Reconnecting…');
  send('end','a','bash');send('start','d','bash');assert.equal(ref.observedWait.returned,undefined);
});

test('main chat age distinguishes outstanding tools, quiet periods and reconnect without new reads or a timeline redraw',()=>{
  const f=fixture(), root={...task('running'),project_id:'A',channel:'project',conversation_id:'',run_id:'r'};
  f.filterAndRenderTimeline([root]);
  const send=(id,type,data,age)=>f.handleStreamEvent({id,type,task_id:'task',run_id:'r',payload:JSON.stringify(data),created_at:new Date(Date.now()-age).toISOString()});
  send(1,'tool_execution_start',{toolCallId:'a',toolName:'bash'},17000);
  const ref=f.refs().task,ui=new f.window.BotsTeamConversationUI(),start=ref.observedWait.since;
  ui.tickPresence(ref,start+9999);assert(ref.presenceTime.hidden);
  ui.tickPresence(ref,start+10000);assert.equal(ref.presenceTime.textContent,'Awaiting result · 0:10');
  ui.tickPresence(ref,start+70000,false);assert.equal(ref.presenceTime.textContent,'Reconnecting…');
  ui.tickPresence(ref,start+70000);assert.equal(ref.presenceTime.textContent,'Awaiting result · 1:10');
  send(2,'tool_execution_end',{toolCallId:'a',toolName:'bash'},5000);
  send(3,'assistant_message_start',{index:1},3000);assert.equal(ref.presenceLabel.textContent,'Waiting for model output');
  const since=ref.observedWait.since;ui.tickPresence(ref,since+59999);assert(ref.presenceTime.hidden);
  ui.tickPresence(ref,since+60000);assert.equal(ref.presenceTime.textContent,'No new activity for 1:00');assert.equal(ref.presence.dataset.quiet,'true');
  send(4,'question_pending',{id:'choice'},2000);assert.equal(ref.observedWait,null);assert(ref.presenceTime.hidden);
  send(5,'task_completed',{reply:'done'},1000);ui.tickPresence(ref,since+100000);assert.equal(ref.presence.hidden,true);
  assert.equal(f.refs().task,ref);
});

test('team and both single-Bot views show the main Bot immediately, without default execution details', async () => {
  for(const view of ['team','project-bot','bot']) {
    const f=fixture(),timeline=f.document.getElementById('chat-timeline');
    if(view==='bot')await f.switchView({type:'bot',id:'bot'});else f.selectConversation('one');
    const root={...task('running'),project_id:f.project().id,conversation_id:'one',channel:view==='bot'?'direct':'project',mode:view==='team'?'leader':'direct',run_id:'run'};
    f.filterAndRenderTimeline([root]);let ref=f.refs().task;assert.equal(ref.card.hidden,false,view+' shows the responding Bot before speech');assert.equal(ref.details.hidden,true);assert.equal(ref.actions.hidden,true);
    const event=(id,type,payload)=>({id,type,task_id:'task',run_id:'run',payload:typeof payload==='string'?payload:JSON.stringify(payload),created_at:`2026-01-01T00:00:0${id}Z`});
    f.handleStreamEvent(event(1,'thinking_delta','private plan'));ref=f.refs().task;assert.equal(ref.card.hidden,false);assert.equal(ref.presenceLabel.textContent,'Thinking');assert.equal(ref.presence.dataset.busy,'true');
    f.handleStreamEvent(event(2,'tool_execution_start',{toolCallId:'read',toolName:'read',args:{path:'src/main.js'}}));
    ref=f.refs().task;assert.equal(ref.card.hidden,false);assert.match(ref.presenceLabel.textContent,/Read.*src\/main.js/);assert.doesNotMatch(ref.sumTextNode.textContent,/private plan/);
    f.handleStreamEvent(event(3,'text_delta','Actual spoken reply'));ref=f.refs().task;assert.equal(ref.card.hidden,false);assert.equal(ref.card.dataset.side,'left');assert.equal(ref.details.hidden,true);assert.equal(ref.actions.hidden,true);
    f.handleStreamEvent(event(4,'task_completed',{reply:'Actual spoken reply',summary:'done'}));assert.equal(ref.card.hidden,false);assert.equal(ref.details.hidden,true);
    assert.equal(ref.sumTextNode.textContent,'Actual spoken reply');
  }
});

test('member retries and speech stay in the team conversation, never as duplicate timeline notices or cards', async () => {
  const f=fixture(),root={...task('running'),mode:'leader',project_id:'A',channel:'project',conversation_id:''},child={...root,id:'child',parent_id:'task',mode:'direct',assigned_employee_id:'architect',status:'running'};
  const timeline=f.document.getElementById('chat-timeline'),row=()=>descendants(timeline).find(node=>node.className==='team-chat-message');
  f.filterAndRenderTimeline([root,child]);assert.equal(row().dataset.state,'running');
  f.handleStreamEvent({id:1,task_id:'child',run_id:'r',type:'auto_retry_start',payload:JSON.stringify({attempt:2,max_attempts:10,delay_ms:4000,category:'rate_limit'})});
  await f.flushTimers(500);assert.match(row().textContent,/Provider rate limit · Retry 2\/10/,'applied within the 500ms row throttle');
  assert.equal(descendants(timeline).some(node=>node.classList?.contains?.('chat-retry-notice')),false,'no separate retry notice in the timeline');
  f.handleStreamEvent({id:2,task_id:'child',run_id:'r',type:'auto_retry_end',payload:JSON.stringify({success:true,attempt:2})});
  f.handleStreamEvent({id:3,task_id:'child',run_id:'r',type:'text_delta',payload:'Architecture diagnosis.',created_at:'2026-01-01T00:00:03Z'});
  const replies=descendants(timeline).filter(node=>String(node.className).split(' ').includes('team-chat-reply')&&!node.hidden);
  assert.equal(replies.filter(node=>node.textContent==='Architecture diagnosis.').length,1,'member speaks once in the shared team conversation');
  assert.equal(descendants(timeline).some(node=>node.dataset?.taskId==='child'&&String(node.className).startsWith('chat-card ')),false,'no duplicate member message');
});

test('steer for an older active turn is appended after the newest queued user message', async () => {
  for(const view of ['team','project-bot','bot']) {
    const f=fixture(),at=n=>`2026-01-01T00:00:${String(n).padStart(2,'0')}Z`;
    if(view==='bot')await f.switchView({type:'bot',id:'bot'});else f.selectConversation('one');
    const root={...task('running'),project_id:f.project().id,channel:view==='bot'?'direct':'project',conversation_id:'one',mode:view==='team'?'leader':'direct',created_at:at(0),description:'Original request'};
    const queued={...root,id:'queued',status:'pending',created_at:at(3),description:'Queued follow-up'};
    f.filterAndRenderTimeline([root,queued]);
    const event=(id,type,payload)=>({id,type,task_id:'task',run_id:'r',payload:typeof payload==='string'?payload:JSON.stringify(payload),created_at:at(id)});
    const order=()=>descendants(f.document.getElementById('chat-timeline')).filter(node=>node.className==='chat-user-message'||String(node.className).startsWith('chat-card ')&&!node.hidden).map(node=>node.className==='chat-user-message'?node.children[1].textContent:descendants(node).find(child=>child.className==='message-markdown').textContent).filter(Boolean);
    const sent=[event(1,'text_delta','Earlier reply'),event(4,'steer_queued',{id:'s',message:'Newest steer'})];
    sent.forEach(e=>f.handleStreamEvent(e));
    assert.deepEqual(order(),['Original request','Earlier reply','Queued follow-up','Newest steer'],view);
    const findSteer=()=>descendants(f.document.getElementById('chat-timeline')).find(node=>node.className==='chat-user-message'&&node.children[1].textContent==='Newest steer'),steer=findSteer();assert.ok(steer);
    f.handleStreamEvent(event(5,'steer_delivered',{id:'s'}));assert.deepEqual(order(),['Original request','Earlier reply','Queued follow-up','Newest steer']);
    f.handleStreamEvent(event(6,'text_delta','New response'));assert.deepEqual(order(),['Original request','Earlier reply','Queued follow-up','Newest steer','New response']);
    sent.forEach(e=>f.handleStreamEvent(e,true));f.filterAndRenderTimeline([root,queued]);
    assert.deepEqual(order(),['Original request','Earlier reply','Queued follow-up','Newest steer','New response']);
    assert.equal(findSteer(),steer,'replay preserves the original steer DOM node');
  }
});

test('send receipt immediately names the main Bot, survives rerenders, and leaves no duplicate after ACK', async()=>{
  const f=fixture(),timeline=f.document.getElementById('chat-timeline');
  f.setEmployees([{id:'bot',name:'Leader',role:'leader',enabled:true}]);
  let finish;f.setTaskResponse(()=>new Promise(resolve=>{finish=resolve;}));
  f.document.getElementById('chat-input-text').value='New request';const sending=f.submitCurrentTask();
  const receipt=()=>descendants(timeline).filter(node=>node.className==='chat-send-receipt');
  assert.equal(receipt().length,1);assert.match(receipt()[0].textContent,/New request.*Leader.*Sending message/);
  f.filterAndRenderTimeline([]);assert.equal(receipt().length,1,'unrelated renders cannot erase the immediate receipt');
  finish({ok:true,json:async()=>({...task('pending'),project_id:'A',mode:'leader',channel:'project'})});await sending;
  assert.equal(receipt().length,0);assert.equal(f.refs().task.card.hidden,false);assert.match(f.refs().task.presenceLabel.textContent,/queued/);
});

test('a pending send receipt and late ACK cannot appear in another project',async()=>{
  const f=fixture(),timeline=f.document.getElementById('chat-timeline');let finish;
  f.setTaskResponse(()=>new Promise(resolve=>{finish=resolve;}));f.document.getElementById('chat-input-text').value='Private A request';
  const sending=f.submitCurrentTask();f.switchProject('B');f.document.getElementById('chat-input-text').value='B draft';
  finish({ok:true,json:async()=>({...task('pending'),project_id:'A',mode:'leader'})});await sending;
  assert.doesNotMatch(timeline.textContent,/Private A request/);assert.equal(f.document.getElementById('chat-input-text').value,'B draft');
});

test('SCP downloads verify the connected authority/user/host/port after preflight and reconnect, before any download',async()=>{
  const f=fixture({},true),clicked=[],calls=[],source={user:'chi',host:'192.168.1.201',port:22};let ready=true;
  let connection={stage:'ready',authority_id:'ssh-current',profile_label:'chi@192.168.1.201:22'},resolveConnection;
  Element.prototype.click=function(){clicked.push(this.href);};
  try{
    f.document.body=new Element('body');f.setCurrentProject({id:'R',workspace:{kind:'ssh',authority_id:'ssh-current'}});
    f.setFetch(async url=>{
      calls.push(url);
      if(url==='/api/ssh/connections')return resolveConnection===true?new Promise(done=>{resolveConnection=done;}):{ok:true,json:async()=>[connection]};
      if(url==='/api/ssh/reconnect'){ready=true;return {ok:true,json:async()=>({status:'ready'})};}
      return ready?{ok:true,json:async()=>({name:'app.apk',bytes:66000000})}:{ok:false,status:503,json:async()=>({error:'remote connection offline'})};
    });
    for(const wrong of [{profile_label:'chi@other:22'},{profile_label:'other@192.168.1.201:22'},{profile_label:'chi@192.168.1.201:2222'},{authority_id:'another-authority'},{stage:'lost'}]){
      const saved=connection;connection={...saved,...wrong};assert.equal(f.markdownOptions().sshAuthority,'ssh-current');assert.match((await f.markdownOptions().download('build/app.apk',source)).error,/does not match/);connection=saved;
    }
    assert.deepEqual(clicked,[],'wrong sources cannot reach a download');
    f.setConfirm(false);await f.downloadRemote('build/app.apk',false,false,source);assert.deepEqual(clicked,[]);
    f.setConfirm(true);ready=false;await f.downloadRemote('build/app.apk',false,false,source);
    assert.equal(calls.filter(url=>url==='/api/ssh/reconnect').length,1);
    assert.deepEqual(clicked,['/api/files/download?project_id=R&path=build%2Fapp.apk']);
    resolveConnection=true;const pending=f.downloadRemote('build/app.apk',false,false,source);await new Promise(done=>setImmediate(done));
    f.selectConversation('other');resolveConnection({ok:true,json:async()=>[connection]});await pending;assert.equal(clicked.length,1,'late source validation cannot download in another chat');
  }finally{delete Element.prototype.click;}
});

test('accepted sends never resume after a newer up-scroll at ACK, queued start or completion (including an assigned conversation ID)', async () => {
  for (const assigned of [false,true]) {
    const f=fixture({},false,true), timeline=f.document.getElementById('chat-timeline'), c=f.setupConversations();
    const history=scrollTasks(assigned?'':'one');f.selectConversation(assigned?'':'one');f.filterAndRenderTimeline(history);
    if (!assigned) { c.list=[{id:'one',project_id:'A'}]; c.selected='one'; }
    const created={...task('pending'),id:'accepted',project_id:'A',conversation_id:assigned?'assigned':'one',channel:'project'};
    let ack;f.setTaskResponse(()=>new Promise(resolve=>{ack=resolve;}));
    f.setFetch((url,options)=>url==='/api/tasks'&&options.method==='POST'?new Promise(resolve=>{ack=resolve;}):url.startsWith('/api/conversations?')?Promise.resolve({ok:true,json:async()=>url.includes('archived=')?[]:[{id:created.conversation_id,project_id:'A'}]}):new Promise(()=>{}));
    f.document.getElementById('chat-input-text').value='Send then read history';const sending=f.submitCurrentTask();assertBottom(timeline);
    scrollTo(timeline,200);assert.equal(f.setupTimelineScroll().state.bottom,false);
    ack({ok:true,json:async()=>created});await sending;for(let i=0;i<4;i++)await new Promise(resolve=>setImmediate(resolve));
    assert.equal(timeline.scrollTop,200,'late ACK is not a second latest intent');assert.equal(f.setupTimelineScroll().state.bottom,false);
    for (const [id,type,payload] of [[800,'run_starting',''],[801,'text_delta','Queued turn now runs.'],[802,'task_completed','Queued turn finished.']]) {
      f.handleStreamEvent({id,task_id:created.id,run_id:'accepted-run',type,payload});await f.flushTimers(25);f.resizeTimeline();
      assert.equal(f.setupTimelineScroll().state.bottom,false,type);assert.equal(timeline.scrollTop,200,type);
    }
    assert.ok(c);
  }
});

test('cold project restore distinguishes loading, failure and true empty, and rejects A→B→A late responses', async () => {
  const f=fixture({},false,true), timeline=f.document.getElementById('chat-timeline'), input=f.document.getElementById('chat-input-text');f.setupConversations();
  f.selectConversation('one');f.filterAndRenderTimeline(scrollTasks('one',4,{result_summary:'Original A body'}));input.value='A draft';f.saveComposerDraft();
  const pending=[];f.setFetch((url)=>new Promise(resolve=>{if(url.startsWith('/api/tasks?')||url.startsWith('/api/conversations?'))pending.push({url,resolve});}));
  const settle=async()=>{for(let i=0;i<5;i++)await new Promise(resolve=>setImmediate(resolve));};
  const complete=(batch,project,text,empty=false)=>{for(const item of batch){const tasks=item.url.startsWith('/api/tasks?');item.resolve({ok:true,json:async()=>tasks?(empty?[]:scrollTasks('one',4,{project_id:project,result_summary:text})):item.url.includes('archived=')||empty?[]:[{id:'one',project_id:project}]});}};
  f.switchProject('B');assert.equal(f.timelineLoadState(),'loading');assert.match(timeline.textContent,/Loading conversation/);assert.doesNotMatch(timeline.textContent,/Original A body/);
  const b=pending.splice(0);const bTask=b.find(item=>item.url.startsWith('/api/tasks?'));bTask.resolve({ok:true,json:async()=>scrollTasks('one',4,{project_id:'B',result_summary:'B history'})});await settle();
  assert.equal(f.timelineLoadState(),'loading','tasks arriving before the conversation list must not reveal a welcome screen');assert.match(timeline.textContent,/Loading conversation/);
  complete(b.filter(item=>item!==bTask),'B','B history');await settle();assert.equal(f.timelineLoadState(),'loading','history is not painted before its SSE replay boundary');assert.doesNotMatch(timeline.textContent,/B history/);
  f.streamReady();await settle();assert.equal(f.timelineLoadState(),'ready');assert.match(timeline.textContent,/B history/);assertBottom(timeline);
  f.switchProject('A');const oldA=pending.splice(0);f.switchProject('B');const oldB=pending.splice(0);f.switchProject('A');const newA=pending.splice(0);
  complete(newA,'A','Current A history');await settle();f.streamReady();await settle();assert.equal(input.value,'A draft');complete(oldA,'A','STALE A');complete(oldB,'B','STALE B');await settle();
  assert.match(timeline.textContent,/Current A history/);assert.doesNotMatch(timeline.textContent,/STALE|B history/);assertBottom(timeline);
  f.switchProject('B');const failing=pending.splice(0);for(const item of failing)item.resolve({ok:false,status:500,json:async()=>({error:'unavailable'})});await settle();
  assert.equal(f.timelineLoadState(),'error');assert.match(timeline.textContent,/Could not load.*Retry/);assert.doesNotMatch(timeline.textContent,/Current A history/);
  input.value='B draft';f.setFetch(async()=>({ok:true,json:async()=>[]}));await f.retryTimelineLoad();f.streamReady();assert.equal(f.timelineLoadState(),'ready');assert.equal(input.value,'B draft');assert.equal(timeline.firstElementChild.style.display,'');
});
test('a slow SSE replay never holds a loaded project behind the loading mask', async () => {
  const f=fixture({},false,true), timeline=f.document.getElementById('chat-timeline');
  f.setFetch(async url => ({ok:true,json:async()=>url.startsWith('/api/tasks?')?scrollTasks('one',4,{project_id:'B',result_summary:'B history'}):[]}));
  f.switchProject('B');for(let i=0;i<5;i++)await new Promise(resolve=>setImmediate(resolve));
  assert.equal(f.timelineLoadState(),'loading');await f.flushTimers(2500);assert.equal(f.timelineLoadState(),'ready');
});
test('a slow cold restore stays pending with manual retry, not a false failure', async () => {
  const f=fixture();f.switchProject('B');await f.flushTimers(12000);
  assert.equal(f.timelineLoadState(),'slow');assert.match(f.document.getElementById('chat-timeline').textContent,/Still loading.*Retry/);
});
test('late valid snapshots recover a timed-out SSH conversation without a manual retry', async () => {
  const f=fixture({},false,true), timeline=f.document.getElementById('chat-timeline'); f.setupConversations();
  const requests=[]; f.setFetch(url=>new Promise(resolve=>{if(url.startsWith('/api/tasks?')||url.startsWith('/api/conversations?'))requests.push({url,resolve});}));
  f.switchProject('B'); f.streamReady(); await f.flushTimers(2500); await f.flushTimers(12000);
  assert.equal(f.timelineLoadState(),'slow');
  for(const item of requests) item.resolve({ok:true,json:async()=>item.url.startsWith('/api/tasks?')?scrollTasks('one',4,{project_id:'B',result_summary:'Recovered history'}):item.url.includes('archived=')?[]:[{id:'one',project_id:'B'}]});
  for(let i=0;i<6;i++) await new Promise(resolve=>setImmediate(resolve));
  f.streamReady(); // The scoped stream starts only after the active list selects its target.
  assert.equal(f.timelineLoadState(),'ready'); assert.match(timeline.textContent,/Recovered history/); assert.equal(f.taskWrites.length,0);
});

test('SSH ready refreshes only the matching failed view and keeps the draft without sending', async () => {
  const f=fixture({},false,true), timeline=f.document.getElementById('chat-timeline'); f.setupConversations();
  f.setProjects([{id:'A'},{id:'B',workspace:{kind:'ssh',authority_id:'host-B'}}]);
  f.setFetch(async url=>url.startsWith('/api/tasks?')||url.startsWith('/api/conversations?')?{ok:false,status:503,json:async()=>({error:'unavailable'})}:new Promise(()=>{}));
  f.switchProject('B'); f.streamReady(); for(let i=0;i<6;i++) await new Promise(resolve=>setImmediate(resolve));
  assert.equal(f.timelineLoadState(),'error'); f.document.getElementById('chat-input-text').value='keep my draft';
  let reads=0; f.setFetch(async url=>{if(url.startsWith('/api/tasks?')||url.startsWith('/api/conversations?')){reads++;return {ok:true,json:async()=>url.startsWith('/api/tasks?')?scrollTasks('one',4,{project_id:'B',result_summary:'SSH history'}):url.includes('archived=')?[]:[{id:'one',project_id:'B'}]};}return new Promise(()=>{});});
  f.refreshRemoteTimeline({authority_id:'other'}); assert.equal(reads,0); assert.equal(f.timelineLoadState(),'error');
  f.refreshRemoteTimeline({authority_id:'host-B'}); for(let i=0;i<6;i++) await new Promise(resolve=>setImmediate(resolve));
  f.streamReady();
  assert.equal(f.timelineLoadState(),'ready'); assert.match(timeline.textContent,/SSH history/); assert.equal(f.document.getElementById('chat-input-text').value,'keep my draft'); assert.equal(f.taskWrites.length,0);
});

test('a superseded conversation list cannot unlock the first paint before the winning read', async () => {
  const f=fixture({},false,true), c=f.setupConversations(), pending=[];
  f.setFetch(url=>url.startsWith('/api/tasks?')?Promise.resolve({ok:true,json:async()=>[]}):url.startsWith('/api/conversations?')?new Promise(resolve=>pending.push(resolve)):new Promise(()=>{}));
  f.switchProject('B'); f.streamReady(); const newer=c.load();
  for(const resolve of pending.slice(0,2)) resolve({ok:true,json:async()=>[]});
  for(let i=0;i<5;i++) await new Promise(resolve=>setImmediate(resolve));
  assert.equal(f.timelineLoadState(),'loading');
  for(const resolve of pending.slice(2)) resolve({ok:true,json:async()=>[]}); await newer;
  f.streamReady();
  assert.equal(f.timelineLoadState(),'ready');
});

test('memory management reaches all projects for one Bot and reference opening is version-honest and race-safe', async () => {
  const f = knowledgeFixture(); await f.manager.refresh();
  f.manager.bucket.value = 'bot-backend'; await f.manager.load();
  assert.match(f.requests.at(-1).url, /all_projects=true/); assert.match(f.requests.at(-1).url, /employee_id=bot-backend/);
  const memory = {id:'ref',project_id:'deleted-project',scope:'employee',employee_id:'bot-backend',kind:'lesson',revision:4,verification:'recorded',title:'<img src=x>',content:'current body',source:'bot'};
  let resolve; f.setResponse(() => new Promise(done => {resolve=done;}));
  const stale=f.manager.showReference('ref',1); f.manager.generation++;
  resolve({ok:true,json:async()=>memory}); await stale;
  assert.equal(f.manager.items.textContent.includes('current body'), false, 'late reference must not change a newer view');
  f.setResponse(async()=>({ok:true,json:async()=>memory})); await f.manager.showReference('ref',1);
  assert.match(f.manager.feedback.textContent,/Provided reference r1; current r4/);
  assert.match(f.manager.items.textContent,/Unknown.*check applicability/);
  assert.doesNotMatch(f.manager.items.textContent,/deleted or unavailable/,'a detail reply without source_project_name is unknown, not a confirmed deletion');
  assert.match(f.manager.items.textContent,/Member experience/);
  assert.equal(f.manager.items.textContent.includes('deleted-project'),false,'raw project IDs are not labels');
  assert.equal(descendants(f.manager.items).some(node=>node.tagName==='img'),false);
  descendants(f.manager.items).find(node=>node.tagName==='button'&&node.textContent==='Correct').listeners.click();
  assert.equal(f.manager.replacement.revision,4,'correction uses current revision, not historical delivery revision');
  f.manager.clearForm(); await f.manager.showReference('ref',1,'correct');
  assert.equal(f.manager.replacement?.revision,4,'a "this is wrong" report opens the correction form');assert.match(f.manager.feedback.textContent,/Correct it below/);
  f.manager.clearForm(); await f.manager.showReference('ref',1,'archive');
  assert.equal(f.manager.replacement,null);assert.match(f.manager.feedback.textContent,/If it is indeed outdated, choose Archive/);
});

test('local workspace downloads preflight, confirm, save and reject late or failed checks without SSH recovery',async()=>{
  const f=fixture({},true),clicked=[],calls=[];let finish;
  Element.prototype.click=function(){clicked.push(this.href);};
  try{
    f.document.body=new Element('body');f.setCurrentProject({id:'L',root_path:'/work/local'});
    f.setFetch(async url=>{calls.push(url);return {ok:true,json:async()=>({name:'构建 app.apk',files:1,bytes:700000})};});
    assert.equal(f.markdownOptions().artifactMode,'device');assert.equal((await f.markdownOptions().download('dist/构建 app.apk')).status,'started');
    assert.deepEqual(clicked,['/api/files/download?project_id=L&path=dist%2F%E6%9E%84%E5%BB%BA%20app.apk']);assert.match(calls[0],/check=1$/);
    f.setConfirm(false);await f.downloadRemote('dist/app.apk');assert.equal(clicked.length,1);
    f.setConfirm(true);f.setFetch(async url=>{calls.push(url);return {ok:false,status:404,json:async()=>({error:'project file not found'})};});
    assert.match((await f.downloadRemote('missing.apk')).error,/not found/);assert.equal(clicked.length,1);assert.ok(calls.every(url=>url.startsWith('/api/files/download?')));
    f.setFetch(()=>new Promise(done=>{finish=done;}));const pending=f.downloadRemote('dist/app.apk');f.selectConversation('other');finish({ok:true,json:async()=>({name:'app.apk',bytes:3})});await pending;assert.equal(clicked.length,1);
    const count=calls.length;f.setCurrentProject({id:'directoryless',root_path:''});assert.equal(await f.downloadRemote('app.apk'),undefined);assert.equal(f.markdownOptions().download,null);assert.equal(calls.length,count);
  }finally{delete Element.prototype.click;}
});

test('desktop-local main chat actions reveal through fileAction without fetching binary content or SSH endpoints',async()=>{
  const f=fixture({},true),calls=[];f.setCurrentProject({id:'L',root_path:'/work/local'});
  f.setupFileActions(async value=>{calls.push(JSON.parse(JSON.stringify(value)));return {ok:true};});
  f.setFetch(async url=>{throw new Error('Unexpected fetch: '+url);});
  assert.equal(f.markdownOptions().artifactMode,'reveal');assert.equal((await f.markdownOptions().download('dist/app.apk')).status,'revealed');
  assert.deepEqual(calls,[{project_id:'L',path:'dist/app.apk',action:'reveal',remote:false}]);
  const old=f.markdownOptions();f.selectConversation('other');assert.equal(await old.download('dist/app.apk'),undefined);assert.equal(calls.length,1);
});

test('unavailable project targets retain drafts and history without falling back to a ready Bot', async()=>{
  const f=fixture({botsteam_conversation_targets:JSON.stringify({solo:'off','A:project:':'off'})}), $=id=>f.document.getElementById(id);
  const off={id:'off',role:'backend',name:'Paused Bot',provider_id:'p',model_id:'m',enabled:false};
  f.setEmployees([off,{id:'other',name:'Available',role:'frontend',provider_id:'p',model_id:'m'}, {id:'boss',role:'leader',name:'Coordinator',enabled:false}]);
  f.setCurrentProject({id:'A',leader_employee_id:'boss'});
  for (const [conversation,target] of [['','off'],['solo','off'],['team-chat','team']]) {
    f.selectConversation(conversation); f.renderTargetPicker(); f.renderHeroTeam();
    assert.equal($('dispatch-target-select').value,target);
    const options=descendants($('dispatch-target-select')).filter(n=>n.tagName==='option');
    assert.deepEqual(options.filter(n=>!n.disabled).map(n=>n.value),['other']);
    assert.equal(options.find(n=>n.value===target).disabled,true);
    assert.deepEqual(descendants($('hero-team')).filter(n=>n.dataset.target).map(n=>n.dataset.target),['other']);
    $('chat-input-text').value='keep this draft'; f.saveComposerDraft(); assert.equal($('btn-send-stop').disabled,true);
    await f.submitCurrentTask(); assert.equal($('chat-input-text').value,'keep this draft'); assert.equal(f.taskWrites.length,0);
  }
  f.filterSidebar('paused'); assert.match($('sidebar-bot-list').textContent,/Paused BotDisabled/);
  await f.switchView({type:'bot',id:'off'});
  const run={...task('running'),id:'existing',project_id:'direct_off',channel:'direct',assigned_employee_id:'off'};
  f.filterAndRenderTimeline([run]); assert.match($('chat-timeline').textContent,/original goal/);
  $('chat-input-text').value='guide the active run'; f.saveComposerDraft(); assert.equal($('btn-send-stop').disabled,false);
  const calls=[]; f.setFetch(async(url,opts)=>{calls.push(url);return {ok:true,json:async()=>url.endsWith('/steer')?{id:'receipt',status:'queued'}:[]};});
  await f.submitSteer(); await f.stopCurrentTasks(); assert.ok(calls.includes('/api/tasks/existing/steer')); assert.ok(calls.includes('/api/direct/stop')); assert.ok(!calls.includes('/api/tasks'));
});

test('SSH keeps a direct ACP target unavailable without substituting another Bot or disabling Team', async()=>{
  const f=fixture({botsteam_conversation_targets:JSON.stringify({solo:'acp'})}), $=id=>f.document.getElementById(id);
  f.setEmployees([{id:'acp',name:'Researcher',role:'researcher',provider_id:'antigravity-acp',model_id:'m',fallback_provider_id:'p',fallback_model_id:'m'},
    {id:'worker',role:'backend',provider_id:'p',model_id:'m'}, {id:'boss',role:'leader',provider_id:'p',model_id:'m'}]);
  f.setCurrentProject({id:'A',leader_employee_id:'boss',workspace:{kind:'ssh'}});
  f.selectConversation('solo'); f.renderTargetPicker(); f.renderHeroTeam();
  const options=descendants($('dispatch-target-select')).filter(n=>n.tagName==='option');
  assert.equal(options.find(n=>n.value==='acp').disabled,true); assert.equal(options.find(n=>n.value==='team').disabled,false);
  assert.equal(descendants($('hero-team')).some(n=>n.dataset.target==='acp'),false);
  $('chat-input-text').value='remain direct'; f.saveComposerDraft(); await f.submitCurrentTask();
  assert.equal(f.taskWrites.length,0); assert.equal($('chat-input-text').value,'remain direct');
  assert.match($('dispatcher-hint-text').textContent,/SSH/);
  f.setFetch(async url => ({ok:true, json:async()=>url==='/api/status'?{acp_ssh_mcp:true}:[]})); await f.pollStatus();
  assert.ok(descendants($('dispatch-target-select')).some(n=>n.value==='acp' && n.tagName==='option' && !n.disabled));
  f.setLanguageForTest('en');
  const member = f.employees().find(emp => emp.id === 'acp');
  for (const [caps, hint, enabled] of [[null,'remote files and remote commands',true],[['files'],'remote files',true],[['shell'],'remote commands',true],[['browser'],'unavailable',false],[[],'unavailable',false]]) {
    member.tool_capabilities = caps; f.renderTargetPicker(); f.updateSendStopButton();
    assert.equal(descendants($('dispatch-target-select')).find(n=>n.value==='acp' && n.tagName==='option').disabled,!enabled);
    assert.ok($('dispatcher-hint-text').textContent.includes(hint));
    if (enabled) assert.equal($('dispatcher-hint-text').textContent,`SSH MCP · ${hint}`);
  }
  member.tool_capabilities = ['shell'];
  f.setFetch(async () => ({ok:true,json:async()=>({})})); await f.pollStatus();
  assert.ok(descendants($('dispatch-target-select')).some(n=>n.value==='acp' && n.tagName==='option' && n.disabled));
  f.setCurrentProject({id:'A',leader_employee_id:'boss',root_path:'/local'}); f.renderTargetPicker();
  assert.ok(descendants($('dispatch-target-select')).some(n=>n.value==='acp' && n.tagName==='option' && !n.disabled));
});

test('SSH ACP team requires planning, a remote tool group, and an advertised host; direct uses no planning tools', async () => {
  const f=fixture(), leader=f.employees().find(e=>e.role==='leader'); leader.provider_id='antigravity-acp';
  f.setCurrentProject({id:'A',leader_employee_id:leader.id,workspace:{kind:'ssh'}});
  const teamEnabled=()=>{ f.renderTargetPicker(); return !descendants(f.document.getElementById('dispatch-target-select')).find(n=>n.tagName==='option' && n.value==='team').disabled; };
  assert.equal(teamEnabled(),false); f.setFetch(async url=>({ok:true,json:async()=>url==='/api/status'?{acp_ssh_mcp:true}:[]})); await f.pollStatus();
  for(const [caps,allowed] of [[null,true],[['planning','files'],true],[['shell'],false],[['planning'],false],[[],false]]) {leader.tool_capabilities=caps; assert.equal(teamEnabled(),allowed);}
  f.setCurrentProject({id:'A',leader_employee_id:leader.id,root_path:'/local'}); leader.tool_capabilities=['planning']; assert.equal(teamEnabled(),true);
});

test('reassigning a disabled owner requires an explicit enabled replacement', async()=>{
  const f=fixture(), $=id=>f.document.getElementById(id), ref={taskId:'previous',empId:'off',control:{revision:2}};
  f.setEmployees([{id:'off',name:'Paused',model_id:'m',provider_id:'p',enabled:false},{id:'on',name:'Ready',model_id:'m',provider_id:'p',enabled:true}]);
  f.openRetry(ref); const select=$('retry-task-bot'), calls=[];
  assert.deepEqual(select.children.map(o=>o.value),['','on']); assert.equal(select.value,'');
  f.setFetch(async(url,opts)=>{if(opts.method==='POST')calls.push({url,body:JSON.parse(opts.body)});return {ok:true,json:async()=>[]};});
  await f.continueTask(ref); await f.continueTask(null,true); assert.equal(calls.length,0);
  select.value='on'; await f.continueTask(null,true); assert.equal(calls.length,1); assert.equal(calls[0].url,'/api/tasks/previous/retry'); assert.equal(calls[0].body.assigned_employee_id,'on');
});

test('restoring a historical chat never dispatches to Team while its previous target is still loading',async()=>{
  const f=fixture(), c=f.setupConversations(), input=f.document.getElementById('chat-input-text');
  c.list=[{id:'history',project_id:'A',turn_count:1}]; c.select('history');
  input.value='historical draft'; await f.submitCurrentTask(); assert.equal(f.taskWrites.length,0); assert.equal(input.value,'historical draft');
  f.filterAndRenderTimeline([{...task('completed'),conversation_id:'history',project_id:'A',assigned_employee_id:'frontend',mode:'direct'}]);
  await f.submitCurrentTask(); assert.equal(f.taskWrites.length,1); assert.equal(f.taskWrites[0].assigned_employee_id,'frontend'); assert.equal(f.taskWrites[0].mode,'direct');
});

test('ordinary restore opens only the selected stream, keeps scope-local cursors, and drops closed source callbacks', async () => {
  const f=fixture({},false,true), c=f.setupConversations(), input=f.document.getElementById('chat-input-text'), timeline=f.document.getElementById('chat-timeline');
  const pending=[], reads=[]; const tick=()=>new Promise(resolve=>setImmediate(resolve));
  f.setFetch(url=>{reads.push(url);return new Promise(resolve=>pending.push({url,resolve}));});
  const reply=(prefix,data)=>{const i=pending.findIndex(r=>r.url===prefix);assert.notEqual(i,-1,prefix);pending.splice(i,1)[0].resolve({ok:true,json:async()=>data});};
  const rows=['one','two'].map(id=>({id,project_id:'B'})),tasks=rows.flatMap(r=>scrollTasks(r.id,2,{project_id:'B',result_summary:r.id+' body'}));
  const baseline=f.sources.length; f.switchProject('B');await tick();assert.equal(f.sources.length,baseline,'no unscoped project replay while waiting for selection');
  reply('/api/conversations?project_id=B&include_activity=1',rows);await tick();const one=f.sources.at(-1);assert.equal(one.url,'/api/events?project_id=B&conversation_id=one&project_updates=1&after_id=0');
  one.onmessage({data:JSON.stringify({id:97,task_id:'one-0',type:'text_delta',payload:'text'})});one.listeners.stream_ready({data:'{"after_id":100}'});
  f.loadTasks();f.loadTasks();assert.equal(reads.filter(u=>u.startsWith('/api/tasks?')).length,1,'first replay boundary and concurrent consumers cannot supersede the first GET');
  reply('/api/tasks?project_id=B',tasks);await tick();assert.equal(f.timelineLoadState(),'ready');assert.match(timeline.textContent,/one body/);assert.doesNotMatch(timeline.textContent,/two body/);
  assert.equal(reads.filter(u=>u.startsWith('/api/tasks?')).length,2,'one catch-up only, after first paint');
  input.value='draft one';c.select('two');const two=f.sources.at(-1);assert.equal(two.url,'/api/events?project_id=B&conversation_id=two&project_updates=1&after_id=0');
  one.listeners.stream_ready({data:'{"after_id":999}'});assert.equal(f.timelineLoadState(),'loading');two.listeners.stream_ready({data:'{"after_id":12}'});assert.match(timeline.textContent,/two body/);
  input.value='draft two';c.select('one');assert.equal(input.value,'draft one');assert.match(f.sources.at(-1).url,/conversation_id=one&project_updates=1&after_id=100$/);assert.match(timeline.textContent,/one body/);
  c.select('two');assert.equal(input.value,'draft two');assert.match(f.sources.at(-1).url,/conversation_id=two&project_updates=1&after_id=12$/);
  const readsBefore=reads.length;one.listeners.project_update();await f.flushTimers(100);assert.equal(reads.length,readsBefore);
  const current=f.sources.at(-1);for(let i=0;i<10;i++)current.listeners.project_update({data:'{}'});await f.flushTimers(100);await f.flushTimers(25);
  assert.equal(reads.slice(readsBefore).filter(u=>u.startsWith('/api/permissions')).length,1,'one burst of metadata refreshes, never replay background history');
  assert.equal(reads.slice(readsBefore).filter(u=>u.startsWith('/api/tasks?')).length,0,'the in-flight catch-up absorbs invalidations');
  assert.match(timeline.textContent,/two body/);assert.doesNotMatch(timeline.textContent,/one body/);
  f.switchProject('A');f.switchProject('B');reply('/api/conversations?project_id=B&include_activity=1',rows);await tick();assert.match(f.sources.at(-1).url,/conversation_id=two&project_updates=1&after_id=0$/,'project projections and cursors reset together');
});

test('project rows are the switcher: disclosure leaves history alone and navigation respects dirty edits', async () => {
  const f = fixture(); f.setupConversations(); f.switchProject('B');
  const list = f.document.getElementById('sidebar-project-list');
  const button = id => list.children.flatMap(row => row.children).find(el => el.dataset.projectId === id);
  const b = button('B'), rail = list.children.find(el => el.id === 'active-project-conversations');
  const draft = f.document.getElementById('chat-input-text'); draft.value = 'keep this draft';
  const count = f.sources.length;
  b.listeners.click(); assert.equal(rail.hidden, true); assert.equal(b.getAttribute('aria-expanded'), 'false');
  assert.equal(b.getAttribute('aria-current'), 'page'); b.listeners.click(); assert.equal(rail.hidden, false);
  for (const [key, hidden] of [['ArrowLeft',true],['ArrowRight',false]]) { b.listeners.keydown({key,preventDefault(){}}); assert.equal(rail.hidden,hidden); }
  assert.equal(f.sources.length, count); assert.equal(draft.value,'keep this draft');
  await f.openFile('README.md'); f.document.getElementById('code-content').value = 'unsaved'; f.setConfirm(false);
  button('A').listeners.click(); assert.equal(f.project().id,'B');
  f.setConfirm(true); button('A').listeners.click(); assert.equal(f.project().id,'A'); assert.equal(button('A').getAttribute('aria-expanded'),'true');
});

test('long project history starts compact, preserves the selected search hit, and resets disclosure on close', () => {
  const f=fixture(), c=f.setupConversations(); f.switchProject('B');
  c.list=Array.from({length:20},(_,i)=>({id:`t${i}`,project_id:'B',title:`Chat ${i}`}));
  const projects=f.document.getElementById('sidebar-project-list');
  const project=()=>projects.children.flatMap(row=>row.children).find(el=>el.dataset.projectId==='B');
  const rail=()=>projects.children.find(el=>el.id==='active-project-conversations');
  const ids=()=>rail().children.find(el=>el.id==='project-conversation-rows').children.map(el=>el.dataset.conversationId);
  const more=()=>rail().children.find(el=>el.className==='conversation-more');
  c.select('t0'); assert.deepEqual(ids(),['t0','t1','t2','t3','t4']);
  const draft=f.document.getElementById('chat-input-text'); draft.value='unsent'; const streams=f.sources.length;
  more().dispatchEvent({type:'click',detail:1}); assert.equal(ids().length,20); assert.equal(more().getAttribute('aria-expanded'),'true');
  project().listeners.click(); project().listeners.click(); assert.equal(ids().length,5); assert.equal(draft.value,'unsent'); assert.equal(f.sources.length,streams);
  project().listeners.click(); assert.equal(rail().hidden,true); assert.equal(c.openHistory(c.list[18]),true);
  assert.equal(rail().hidden,false); assert.deepEqual(ids(),['t0','t1','t2','t3','t4','t18']); assert.equal(more().textContent,'Show 14 more');
});

test('a new or settled chat shows just the send icon in the action cluster', () => {
  const f=fixture(), $=id=>f.document.getElementById(id);
  f.updateSendStopButton();
  assert.equal($('btn-send-stop').dataset.action,'send'); assert.equal($('btn-send-stop').className,'grok-action-btn btn-send');
  assert.doesNotMatch(fs.readFileSync(path.join(__dirname,'../web/index.html'),'utf8'),/id="btn-stop-current"/);
  assert.equal($('send-mode-wrap').hidden,true); assert.equal($('dispatcher-hint-text').hidden,true);
});

test('ACP /browser passes slash command check for both idle send and mid-turn steer', async () => {
  const f=mainContextFixture(), input=f.document.getElementById('chat-input-text');
  f.setEmployees([{id:'bot',role:'leader',provider_id:'antigravity-acp',model_id:'gemini-4-neon-high',enabled:true}]);
  f.setCurrentProject({id:'A',leader_employee_id:'bot'});
  f.renderTimeline([{...task('completed'),project_id:'A',assigned_employee_id:'bot'}]);
  input.value='/browser open http://localhost:3000'; await f.submitCurrentTask();
  assert.equal(f.taskWrites.length,1); assert.equal(f.taskWrites[0].description,'/browser open http://localhost:3000');
  const root={...task('running'),project_id:'A',channel:'project',conversation_id:'c1',mode:'direct',assigned_employee_id:'bot',run_id:'r1',created_at:'2026-01-01T00:00:00Z'};
  f.selectConversation('c1'); f.filterAndRenderTimeline([root]);
  const calls=[]; f.setFetch(async(url,options)=>{if(options?.method==='POST'){calls.push({url,body:JSON.parse(options.body)});return {ok:true,json:async()=>({id:'s1',status:'queued'})};}return {ok:true,json:async()=>[]};});
  input.value='/browser click login'; await f.submitSteer();
  assert.equal(calls.length,1); assert.equal(calls[0].url,'/api/tasks/task/steer'); assert.equal(calls[0].body.message,'/browser click login');
  input.value='/unknowncmd foo'; await f.submitSteer();
  assert.equal(calls.length,1,'unknown slash commands stay blocked during steer');
});

test('explicit next turn creates exactly one correctly scoped root; mode selection and IME never submit',async()=>{
  for(const chat of ['team','single','direct']) {
    const f=fixture(),direct=chat==='direct',mode=chat==='team'?'leader':'direct',employee=mode==='leader'?'bot_leader':'frontend';
    if(direct)await f.switchView({type:'bot',id:employee});else f.selectConversation('one');
    const root={...task('running'),project_id:f.project().id,channel:direct?'direct':'project',conversation_id:direct?'':'one',mode,assigned_employee_id:employee,run_id:'old-run'};
    f.filterAndRenderTimeline([root]);const $=id=>f.document.getElementById(id),pick=$('send-mode'),input=$('chat-input-text');
    assert.equal(pick.value,'steer');pick.value='next';input.value='after current';f.updateSendStopButton();assert.equal($('action-btn-label').textContent,'Queue for next turn');
    let release;f.setTaskResponse(()=>new Promise(r=>{release=r}));
    for(const key of [{isComposing:true},{keyCode:229},{shiftKey:true}])f.handleComposerKeydown({key:'Enter',...key,preventDefault(){}});assert.equal(f.taskWrites.length,0);
    if(direct)f.handleSendOrStop();else f.handleComposerKeydown({key:'Enter',preventDefault(){}});
    await f.handleSendOrStop();assert.equal(f.taskWrites.length,1);const body=f.taskWrites[0];assert.equal(body.mode,mode);assert.equal(body.assigned_employee_id,employee);assert.equal(body.channel,root.channel);assert.equal(body.conversation_id||'',root.conversation_id);
    release({ok:true,json:async()=>({...root,id:'queued-root',status:'pending',run_id:''})});await new Promise(r=>setImmediate(r));assert.equal(input.value,'');
    input.value='keep on error';f.setTaskResponse(async()=>({ok:false,status:409,json:async()=>({error:'conflict'})}));await f.handleSendOrStop();assert.equal(input.value,'keep on error');
    f.filterAndRenderTimeline([{...root,id:'next-active'}]);assert.equal(pick.value,'steer');
  }
});

test('a quoted passage never names the chat; the full message is sent unchanged',async()=>{
  const f=fixture(),input=f.document.getElementById('chat-input-text');f.selectConversation('one');
  for(const [draft,title] of [['> @turn-3 · Lead:\n> old words\n\nPlease check it','Please check it'],['> @turn-3 · Lead:\n> old words','Quoted reply'],['😀'.repeat(70),'😀'.repeat(60)]]) {
    input.value=draft;await f.submitCurrentTask();const body=f.taskWrites.at(-1);assert.equal(body.title,title);assert.equal(body.description,draft);
  }
  assert.equal(f.taskWrites.length,3);
  f.installReviewComments();const root={...task('completed'),project_id:'A',conversation_id:'one',assigned_employee_id:'frontend',mode:'direct'};f.filterAndRenderTimeline([root]);
  f.setTaskResponse(async()=>({ok:true,json:async()=>({...root,id:'new',status:'pending'})}));
  await f.sendTurnReview('task','> failed check output\nFix the build');assert.equal(f.taskWrites.at(-1).title,'Fix the build');assert.equal(f.taskWrites.at(-1).description,'> failed check output\nFix the build');
});

test('only the public reply is a quote source, and it keeps its task, message and Bot',()=>{
  const f=fixture();f.filterAndRenderTimeline([task('completed')]);const ref=f.refs().task,data=ref.sumTextNode.dataset;
  assert.deepEqual([data.quoteSource,data.quoteTask,data.quoteEmployee],['reply','task','bot']);assert.equal(data.quoteMessage,ref.card.dataset.messageId);
  const all=node=>[node,...node.children.flatMap(all)];assert.deepEqual(all(f.document.getElementById('chat-timeline')).filter(node=>node.dataset?.quoteSource),[ref.sumTextNode],'no user message, thinking or tool output');
});

test('side chat asks the Bot of the newest root turn, whatever target is picked for the next message',async()=>{
  const f=fixture(),plain=value=>JSON.parse(JSON.stringify(value));f.setProjects([{id:'A',mode:'leader',leader_employee_id:'bot_leader'}]);f.setCurrentProject({id:'A',mode:'leader',leader_employee_id:'bot_leader'});f.selectConversation('one');
  assert.equal(f.sideChatTarget().assigned_employee_id,'','an unread chat names nobody');
  const root={...task('running'),project_id:'A',conversation_id:'one',mode:'leader',assigned_employee_id:'bot_leader'};
  f.filterAndRenderTimeline([{...root,id:'old',assigned_employee_id:'bot',mode:'direct',status:'completed'},root,{...root,id:'child',parent_id:'task',assigned_employee_id:'frontend',mode:'direct'}]);
  assert.deepEqual(plain(f.sideChatTarget()),{project_id:'A',channel:'project',conversation_id:'one',assigned_employee_id:'bot_leader',mode:'leader'});assert.equal(f.sideChatBlocked(),'');
  f.setEmployees([{id:'bot_leader',name:'L',role:'leader',provider_id:'antigravity-acp',model_id:'m'}]);assert.equal(f.sideChatBlocked(),'acp_unsupported');
  let pending=true,block='';f.setSessionWorkspace({sync(){},current:()=>({status:{mode:'shared',selection_revision:2}}),expectation:()=>undefined,viewState:()=>({pending}),submitBlock:()=>block});
  assert.equal(f.sideChatBlocked(),'loading');pending=false;block='switching';assert.equal(f.sideChatBlocked(),'switching');assert.equal(f.sideChatTarget().workspace_expectation.selection_revision,2);f.setSessionWorkspace(null);
  await f.switchView({type:'bot',id:'bot'});assert.deepEqual(plain(f.sideChatTarget()),{project_id:f.project().id,channel:'direct',conversation_id:'',assigned_employee_id:'bot',mode:'direct'});
});

test('the Persistent switch edits only the draft prefix',()=>{
  const f=fixture(),button=f.document.getElementById('btn-persist'),input=f.document.getElementById('chat-input-text');input.setSelectionRange=()=>{};
  input.value='ship it';f.updateSendStopButton();assert.equal(button.hidden,false);assert.equal(button.attributes['aria-checked'],'false');assert.match(button.title,/12 rounds/);
  button.listeners.click();assert.equal(input.value,'/persistent ship it');f.updateSendStopButton();assert.equal(button.attributes['aria-checked'],'true');assert.match(f.document.getElementById('workspace-notice-text').textContent,/12 rounds/);
  button.listeners.click();assert.equal(input.value,'ship it');assert.equal(f.document.getElementById('workspace-notice-text').textContent,'');assert.equal(f.taskWrites.length,0);
});

test('the side-chat entry in the send menu is a one-off: it never becomes the send mode',()=>{
  const f=fixture(),wrap=f.document.createElement('div'),toggle=f.document.createElement('button'),menu=f.document.createElement('div'),item=f.document.createElement('button'),text=f.document.createElement('span');
  const press=target=>target.listeners.click({}),calls=[];let reason='';toggle.value='next';menu.hidden=true;item.querySelector=()=>text;
  const ui={toggle,menu,items:[],enabled(){return this.items.filter(entry=>!entry.disabled);},close(){menu.hidden=true;calls.push('close');}};
  const refresh=f.window.BotsTeamComposer.sendAction(ui,item,{label:why=>why?`Side chat · ${why}`:'Side chat · current task unaffected',blocked:()=>{calls.push('blocked');return reason;},run:()=>calls.push('run')});
  refresh();assert.deepEqual(calls,[],'a closed menu asks nothing');assert.deepEqual(ui.items,[item],'reached with the arrow keys');assert.equal(item.tabIndex,-1);
  menu.hidden=false;press(toggle);item.attributes['aria-checked']='false';refresh();assert.equal('aria-checked' in item.attributes,false);assert.equal(item.disabled,false);
  press(item);assert.deepEqual(calls.slice(-2),['close','run']);assert.equal(toggle.value,'next');
  menu.hidden=false;reason='Loop';press(toggle);assert.equal(item.disabled,true);assert.equal(text.textContent,'Side chat · Loop');press(item);assert.equal(calls.filter(call=>call==='run').length,1);
});

test('memory UI marks handbook facts, shows freshness warnings and records useful feedback', async () => {
  const f = knowledgeFixture('zh');
  f.setMemories([{ id: 'core-1', project_id: 'project', scope: 'project', kind: 'core', verification: 'validated', revision: 2, source: 'user', title: '源码位置', content: '源码在 BotsTeamAPP 下', helpful_count: 1, freshness: { missing_paths: ['BotsTeamAPP'], note: 'x' } }]);
  await f.manager.refresh();
  const card = f.manager.items.children[0];
  assert.match(card.textContent, /项目手册/); assert.match(card.textContent, /✓ 你已确认/); assert.match(card.textContent, /⚠ 可能过时/);
  assert.match(card.textContent, /可能过时: 引用的项目路径已不存在: BotsTeamAPP/);
  const helpful = descendants(card).find(node => node.tagName === 'button' && /^有用/.test(node.textContent));
  assert.equal(helpful.textContent, '有用 · 1');
  f.setResponse(async url => ({ ok: true, json: async () => url.endsWith('/helpful') ? { id: 'core-1', helpful_count: 2 } : [] }));
  await helpful.listeners.click();
  const post = f.requests.find(request => request.url === '/api/memories/core-1/helpful');
  assert.equal(post.options.method, 'POST'); assert.equal(post.options.body.project_id, 'project');
  assert.equal(helpful.textContent, '有用 · 2');
  // The checkbox only sets kind=core, and only for project-scope facts.
  f.manager.core.checked = true; f.manager.core.listeners.change();
  assert.equal(f.manager.kind.value, 'core');
  f.manager.kind.value = 'rule'; f.manager.kind.listeners.input();
  assert.equal(f.manager.core.checked, false);
});

// 定向补充 (P1-4) and 安全还原 timeline rows, wired through app.js.
const walk = node => (node.children || []).flatMap(child => [child, ...walk(child)]);
const byClassName = (node, cls) => walk(node).filter(child => String(child.className || '').split(' ').includes(cls));
function steerScene() {
  const f = fixture(), input = f.document.getElementById('chat-input-text'), timeline = f.document.getElementById('chat-timeline');
  const base = { project_id: 'A', channel: 'project', conversation_id: 'one', title: 'Goal', description: 'goal' };
  const root = { ...base, id: 'root', assigned_employee_id: 'bot_leader', mode: 'leader', status: 'running', phase: 'waiting_children', run_id: 'root-run', created_at: '2026-01-01T00:00:00Z' };
  const fe = { ...base, id: 'c-fe', parent_id: 'root', assigned_employee_id: 'frontend', mode: 'direct', status: 'running', run_id: 'fe-run', created_at: '2026-01-01T00:00:01Z' };
  const be = { ...base, id: 'c-be', parent_id: 'root', assigned_employee_id: 'bot_frontend', mode: 'direct', status: 'pending', created_at: '2026-01-01T00:00:02Z' };
  f.selectConversation('one');
  const steer = f.installMemberSteer();
  const tasks = [root, fe, be];
  f.filterAndRenderTimeline(tasks);
  const steerButton = id => byClassName(timeline, 'team-chat-steer').find(b => b.getAttribute('aria-label')?.includes(id));
  return { f, input, timeline, steer, tasks, root, fe, be, steerButton, notice: () => f.document.getElementById('workspace-notice-text').textContent };
}

test('targeted steer: the running member row targets the input, the request carries the pinned member Run, and delivery consumes the target', async () => {
  const s = steerScene(), calls = [];
  const button = s.steerButton('frontend');
  assert.ok(button, 'the running member has a steer entry'); assert.equal(button.hidden, false);
  assert.equal(byClassName(s.timeline, 'team-chat-steer').filter(b => !b.hidden).length, 1, 'a pending member has none');
  button.listeners.click();
  const chip = s.f.document.getElementById('chat-steer-target');
  assert.equal(chip.hidden, false); assert.match(chip.textContent, /Guide → frontend/);
  s.input.value = 'do not touch the API'; s.f.updateSendStopButton();
  assert.equal(s.f.document.getElementById('action-btn-label').textContent, 'Guide frontend');
  assert.match(s.f.document.getElementById('dispatcher-hint-text').textContent, /Enter guides frontend only · Esc cancels targeting/);
  assert.equal(s.f.document.getElementById('send-mode-wrap').hidden, true, 'a targeted note cannot be switched to next turn');
  s.f.setFetch(async (url, options) => { calls.push({ url, body: JSON.parse(options.body) }); return { ok: true, json: async () => ({ id: 'steer_1', status: 'queued', target_task_id: 'c-fe', recipient_steer_id: 'steer_2' }) }; });
  await s.f.handleSendOrStop();
  assert.deepEqual(calls, [{ url: '/api/tasks/root/steer', body: { message: 'do not touch the API', expected_run_id: 'root-run', target_task_id: 'c-fe', target_run_id: 'fe-run' } }]);
  assert.equal(s.input.value, '', 'a confirmed targeted note clears the draft');
  // QA defect D: the delivered target is gone at once, so the member finishing later is not reported as "nothing sent".
  assert.equal(s.steer.get(), null); assert.equal(chip.hidden, true);
  s.fe.status = 'completed'; s.f.filterAndRenderTimeline(s.tasks);
  assert.doesNotMatch(s.notice(), /nothing was sent|not sent|cancelled/);
  // The next note is a plain whole-turn steer.
  s.input.value = 'whole turn'; s.f.setFetch(async (url, options) => { calls.push({ url, body: JSON.parse(options.body) }); return { ok: true, json: async () => ({ id: 'steer_3', status: 'queued' }) }; });
  await s.f.submitSteer();
  assert.deepEqual(calls[1].body, { message: 'whole turn', expected_run_id: 'root-run' });
});

test('targeted steer: a waiting draft whose member ended is locked; Enter never re-routes it, only Esc releases it', async () => {
  const s = steerScene(), calls = [];
  s.f.setFetch(async (url, options = {}) => { if (options.method === 'POST') calls.push({ url, body: JSON.parse(options.body || '{}') }); return { ok: true, json: async () => ({ id: 'x', status: 'queued' }) }; });
  s.steerButton('frontend').listeners.click(); s.input.value = 'keep this';
  s.fe.status = 'completed'; s.f.filterAndRenderTimeline(s.tasks); // the timeline notices the member ended
  const chip = s.f.document.getElementById('chat-steer-target');
  assert.equal(chip.hidden, false, 'the chip stays'); assert.match(chip.textContent, /Guide → frontend · ended, sending blocked/);
  assert.match(s.notice(), /The targeted note is locked: the draft is kept and nothing is sent/);
  assert.equal(s.f.document.getElementById('btn-send-stop').disabled, true, 'the send button is blocked');
  assert.equal(s.f.document.getElementById('action-btn-label').textContent, 'Target ended · sending blocked');
  assert.equal(byClassName(s.timeline, 'team-chat-steer').filter(b => !b.hidden).length, 0, 'the entry disappears with the member');
  s.f.handleComposerKeydown({ key: 'Enter', preventDefault() {} }); await new Promise(r => setImmediate(r));
  await s.f.handleSendOrStop(); await s.f.submitSteer();
  // The whole turn then ends too: Enter must still not start a new turn with this draft.
  s.root.status = 'completed'; s.be.status = 'completed'; s.f.filterAndRenderTimeline(s.tasks);
  await s.f.handleSendOrStop(); await s.f.submitCurrentTask();
  assert.deepEqual(calls, [], 'no steer, no whole-turn steer and no new turn');
  assert.deepEqual(s.f.taskWrites, []);
  assert.equal(s.input.value, 'keep this');
  assert.match(s.notice(), /never sent as a new turn|never re-routed/);
  // Esc is the explicit decision; afterwards the draft may go out normally as a new turn.
  s.f.handleComposerKeydown({ key: 'Escape', preventDefault() {}, stopPropagation() {} });
  assert.equal(s.steer.get(), null); assert.equal(chip.hidden, true);
  await s.f.handleSendOrStop();
  assert.deepEqual(calls.map(c => c.url), ['/api/tasks'], 'only after cancelling the target'); assert.match(calls[0].body.description, /keep this/);
});

test('targeted steer: a server refusal or a restarted member Run locks the draft instead of following the new Run', async () => {
  let s = steerScene(), calls = [];
  s.f.setFetch(async (url, options) => { calls.push({ url, body: JSON.parse(options.body) }); return { ok: false, status: 409, json: async () => ({ error: 'target member is no longer running or its run changed' }) }; });
  s.steerButton('frontend').listeners.click(); s.input.value = 'keep that';
  await s.f.handleSendOrStop();
  assert.equal(calls.length, 1, 'one targeted request, no fallback broadcast'); assert.equal(calls[0].body.target_run_id, 'fe-run');
  assert.equal(s.input.value, 'keep that');
  assert.match(s.notice(), /frontend has finished or started a new run; nothing was sent \(never re-routed to the whole turn\)/);
  assert.equal(s.steer.get().ended, true, 'the chip stays locked'); await s.f.handleSendOrStop();
  assert.equal(calls.length, 1, 'Enter after the refusal sends nothing');

  s = steerScene(); calls = [];
  s.f.setFetch(async (url, options) => { calls.push({ url, body: JSON.parse(options.body) }); return { ok: true, json: async () => ({ id: 'x', status: 'queued', target_task_id: 'c-fe', recipient_steer_id: 'y' }) }; });
  s.steerButton('frontend').listeners.click(); s.input.value = 'for the old run';
  s.fe.run_id = 'fe-run-2'; // the member restarted before the user pressed Enter
  await s.f.handleSendOrStop();
  assert.deepEqual(calls, [], 'never sent to the restarted Run');
  assert.equal(s.steer.get().ended, true); assert.equal(s.input.value, 'for the old run');
});

test('targeted steer: each conversation keeps its own draft and pinned target across A → B → A', async () => {
  const s = steerScene(), calls = [];
  s.steerButton('frontend').listeners.click(); s.input.value = 'note for frontend in one'; s.f.saveComposerDraft();
  const other = { ...s.root, id: 'root2', conversation_id: 'two', run_id: 'root2-run' }, be2 = { ...s.be, id: 'c-be2', parent_id: 'root2', conversation_id: 'two', status: 'running', run_id: 'be2-run' };
  s.tasks.push(other, be2);
  s.f.selectConversation('two'); s.f.filterAndRenderTimeline(s.tasks);
  assert.equal(s.f.document.getElementById('chat-steer-target').hidden, true, 'B starts without A’s target');
  assert.equal(s.input.value, '');
  byClassName(s.timeline, 'team-chat-steer').find(b => !b.hidden).listeners.click(); s.input.value = 'note for B'; s.f.saveComposerDraft();
  assert.equal(s.steer.get().taskID, 'c-be2');
  s.f.selectConversation('one'); s.f.filterAndRenderTimeline(s.tasks);
  assert.equal(s.input.value, 'note for frontend in one');
  assert.deepEqual([s.steer.get().rootID, s.steer.get().taskID, s.steer.get().runID], ['root', 'c-fe', 'fe-run']);
  s.f.setFetch(async (url, options) => { calls.push({ url, body: JSON.parse(options.body) }); return { ok: true, json: async () => ({ id: 's', status: 'queued', target_task_id: 'c-fe', recipient_steer_id: 'r' }) }; });
  await s.f.handleSendOrStop();
  assert.deepEqual(calls.map(c => [c.url, c.body.target_task_id, c.body.target_run_id]), [['/api/tasks/root/steer', 'c-fe', 'fe-run']]);
  s.f.selectConversation('two'); s.f.filterAndRenderTimeline(s.tasks);
  assert.equal(s.input.value, 'note for B'); assert.equal(s.steer.get().taskID, 'c-be2', 'B’s target was not consumed by A’s send');
});

// #2: draft text, target, lock and draftVersion are one persisted per-conversation
// record; a receipt only consumes the version it sent.
const steerReceipt = { id: 'steer_1', status: 'queued', target_task_id: 'c-fe', recipient_steer_id: 'steer_2' };
function pendingSteer(s) {
  const pending = { calls: [], release: null };
  s.f.setFetch((url, options = {}) => { if (!url.endsWith('/steer')) return new Promise(() => {}); pending.calls.push({ url, body: JSON.parse(options.body || '{}') }); return new Promise(resolve => { pending.release = resolve; }); });
  pending.started = async () => { for (let i = 0; i < 20 && !pending.release; i++) await new Promise(r => setImmediate(r)); assert.ok(pending.release, 'the steer request is in flight'); };
  return pending;
}
const savedDrafts = f => { f.flushDrafts(); return JSON.parse(f.storage.get('botsteam_chat_drafts') || '{"drafts":[]}'); };

test('targeted steer: after a page reload the target comes back locked and Enter never re-routes it until the same member Run is confirmed', async () => {
  const s = steerScene();
  s.steerButton('frontend').listeners.click(); s.input.value = 'kept over reload'; s.f.saveComposerDraft();
  const saved = savedDrafts(s.f);
  assert.deepEqual(saved.targets.map(([key, t]) => [key, t.rootID, t.taskID, t.runID, t.employeeID, t.memberName]), [['A:project:one', 'root', 'c-fe', 'fe-run', 'frontend', 'frontend']], 'the target is stored with the draft, not only in memory');
  assert.ok(saved.versions.some(([key, version]) => key === 'A:project:one' && version > 0));
  for (const liveRun of ['fe-run', 'fe-run-2']) {
    const r = fixture(Object.fromEntries(s.f.storage)), input = r.document.getElementById('chat-input-text'), chip = r.document.getElementById('chat-steer-target'), posts = [];
    r.setFetch(async (url, options = {}) => { if (options.method === 'POST') posts.push({ url, body: JSON.parse(options.body) }); return { ok: true, json: async () => steerReceipt }; });
    r.selectConversation('one'); const steer = r.installMemberSteer(); r.updateSendStopButton();
    assert.equal(input.value, 'kept over reload');
    assert.deepEqual([steer.get().taskID, steer.get().runID, steer.get().ended, steer.get().reason], ['c-fe', 'fe-run', true, 'restored'], 'restored targets start locked');
    assert.equal(chip.hidden, false); assert.match(chip.textContent, /Guide → frontend · not yet confirmed running, sending blocked/);
    assert.equal(r.document.getElementById('btn-send-stop').disabled, true);
    // Live state not loaded yet: nothing can prove the member still runs.
    r.handleComposerKeydown({ key: 'Enter', preventDefault() {} }); await new Promise(resolve => setImmediate(resolve));
    await r.handleSendOrStop(); await r.submitSteer(); await r.submitCurrentTask();
    assert.deepEqual(posts, [], 'no steer, no whole-turn steer and no new turn while unproven'); assert.deepEqual(r.taskWrites, []);
    assert.match(r.document.getElementById('workspace-notice-text').textContent, /never re-routed|never sent as a new turn/);
    const base = { project_id: 'A', channel: 'project', conversation_id: 'one', title: 'Goal', description: 'goal' };
    r.filterAndRenderTimeline([{ ...base, id: 'root', assigned_employee_id: 'bot_leader', mode: 'leader', status: 'running', phase: 'waiting_children', run_id: 'root-run', created_at: '2026-01-01T00:00:00Z' },
      { ...base, id: 'c-fe', parent_id: 'root', assigned_employee_id: 'frontend', mode: 'direct', status: 'running', run_id: liveRun, created_at: '2026-01-01T00:00:01Z' }]);
    if (liveRun === 'fe-run') {
      assert.equal(steer.get().ended, false, 'the same member Run is running again: unlocked'); assert.match(chip.textContent, /^Guide → frontend×$/);
      await r.handleSendOrStop();
      assert.deepEqual(posts, [{ url: '/api/tasks/root/steer', body: { message: 'kept over reload', expected_run_id: 'root-run', target_task_id: 'c-fe', target_run_id: 'fe-run' } }]);
      assert.equal(steer.get(), null); assert.equal(input.value, '');
    } else {
      assert.equal(steer.get().ended, true, 'a different Run never unlocks it'); assert.match(chip.textContent, /ended, sending blocked/);
      assert.match(r.document.getElementById('workspace-notice-text').textContent, /no longer in the run from before the reload/);
      await r.handleSendOrStop(); assert.deepEqual(posts, []); assert.equal(input.value, 'kept over reload');
    }
  }
});

test('targeted steer: editing the draft while the receipt is delayed keeps the new draft and its member; only the sent version is consumed', async () => {
  const s = steerScene(), chip = s.f.document.getElementById('chat-steer-target'), pending = pendingSteer(s);
  s.steerButton('frontend').listeners.click(); s.input.value = 'first note'; s.f.saveComposerDraft();
  const sending = s.f.handleSendOrStop(); await pending.started();
  assert.match(chip.textContent, /Guide → frontend · sending…/);
  s.input.value = 'second note, written meanwhile'; s.f.saveComposerDraft();
  pending.release({ ok: true, json: async () => steerReceipt }); await sending;
  assert.equal(s.input.value, 'second note, written meanwhile', 'the newer draft is not cleared');
  assert.deepEqual([s.steer.get().taskID, s.steer.get().runID, s.steer.get().ended], ['c-fe', 'fe-run', false], 'and it keeps its member target');
  assert.match(chip.textContent, /^Guide → frontend×$/);
  const saved = savedDrafts(s.f);
  assert.equal(saved.drafts.find(([key]) => key === 'A:project:one')[1], 'second note, written meanwhile');
  assert.equal(saved.targets.find(([key]) => key === 'A:project:one')[1].taskID, 'c-fe');
  s.f.setFetch(async (url, options) => { pending.calls.push({ url, body: JSON.parse(options.body) }); return { ok: true, json: async () => steerReceipt }; });
  await s.f.handleSendOrStop();
  assert.deepEqual(pending.calls.map(c => [c.body.message, c.body.target_task_id, c.body.target_run_id]), [['first note', 'c-fe', 'fe-run'], ['second note, written meanwhile', 'c-fe', 'fe-run']], 'the kept draft still goes to the same member, never the whole turn');
  assert.equal(s.input.value, ''); assert.equal(s.steer.get(), null);
});

test('targeted steer: a send from A confirmed after A → B → A (or while on B) consumes A’s sent draft, which never lingers as a plain send', async () => {
  for (const arriveOn of ['one', 'two']) {
    const s = steerScene(), chip = s.f.document.getElementById('chat-steer-target'), pending = pendingSteer(s);
    s.steerButton('frontend').listeners.click(); s.input.value = 'sent from A'; s.f.saveComposerDraft();
    const sending = s.f.handleSendOrStop(); await pending.started();
    s.f.selectConversation('two'); s.input.value = 'B draft'; s.f.saveComposerDraft();
    if (arriveOn === 'one') { s.f.selectConversation('one'); s.f.filterAndRenderTimeline(s.tasks); assert.equal(s.input.value, 'sent from A'); assert.match(chip.textContent, /sending…/); }
    pending.release({ ok: true, json: async () => steerReceipt }); await sending;
    if (arriveOn === 'two') { assert.equal(s.input.value, 'B draft'); s.f.selectConversation('one'); s.f.filterAndRenderTimeline(s.tasks); }
    assert.equal(s.input.value, '', `the sent draft is gone (${arriveOn})`); assert.equal(s.steer.get(), null); assert.equal(chip.hidden, true);
    const saved = savedDrafts(s.f);
    assert.equal(saved.drafts.some(([key]) => key === 'A:project:one'), false); assert.equal((saved.targets || []).some(([key]) => key === 'A:project:one'), false);
    assert.equal(pending.calls.length, 1); assert.deepEqual(s.f.taskWrites, []);
    s.f.selectConversation('two'); assert.equal(s.input.value, 'B draft', 'B keeps its own draft');
  }
});

test('targeted steer: the member finishing before the receipt arrives never reports the note as unsent; the receipt clears any stale notice', async () => {
  const s = steerScene(), chip = s.f.document.getElementById('chat-steer-target'), pending = pendingSteer(s);
  s.steerButton('frontend').listeners.click(); s.input.value = 'last words'; s.f.saveComposerDraft();
  const sending = s.f.handleSendOrStop(); await pending.started();
  s.fe.status = 'completed'; s.f.filterAndRenderTimeline(s.tasks); // the terminal event wins the race
  assert.doesNotMatch(s.notice(), /nothing (was|is) sent|not sent|locked/, 'no claim while the request is pending');
  assert.equal(s.steer.get().ended, false); assert.match(chip.textContent, /sending…/);
  pending.release({ ok: true, json: async () => steerReceipt }); await sending;
  assert.equal(s.steer.get(), null); assert.equal(chip.hidden, true); assert.equal(s.input.value, '');
  s.f.filterAndRenderTimeline(s.tasks);
  assert.doesNotMatch(s.notice(), /nothing (was|is) sent|not sent|locked/);
  assert.equal(pending.calls.length, 1);
});

test('after an event-stream reconnect, replayed restores and the turns on screen re-read their evidence once', async () => {
  const f = fixture(), urls = []; let restored = false;
  const body = () => ({ task_id: 'root', project_id: 'A', needs_reverify: restored, ...(restored ? { reverify_reason: 'restored_after_verify', restore_count: 1, restored_paths: ['a.js'] } : {}), observed_commands: [], browser_checks: [], self_reported: [],
    review_gates: [{ task_id: 'r1', employee_id: 'rv', status: 'completed', verdict: 'APPROVE', reason: 'ok', at: '2026-01-01T00:05:00Z', needs_reverify: restored }] });
  f.setFetch(async url => { if (url.includes('/evidence?')) { urls.push(url); return { ok: true, json: async () => body() }; } return new Promise(() => {}); });
  const evidenceUI = f.installTurnEvidence();
  const card = evidenceUI.card({ id: 'root', root: { id: 'root', status: 'completed', updated_at: 'x' }, children: [] });
  for (let i = 0; i < 5; i++) await new Promise(r => setImmediate(r));
  assert.equal(urls.length, 1); assert.match(card.textContent, /Review approved/);
  const source = f.sources.at(-1);
  source.listeners.stream_ready({ data: '{}' }); for (let i = 0; i < 5; i++) await new Promise(r => setImmediate(r));
  assert.equal(urls.length, 1, 'a first connection reads nothing extra');
  source.onerror(); restored = true; // the restore happened while disconnected
  source.onmessage({ data: JSON.stringify({ id: 9, project_id: 'A', task_id: 'root', run_id: '', type: 'turn_restored', created_at: '2026-01-01T00:10:00Z',
    payload: JSON.stringify({ operation_id: 'rp_1', project_id: 'A', task_id: 'root', state: 'committed', applied: 1, scope: 'file', paths: ['a.js'] }) }) });
  for (let i = 0; i < 5; i++) await new Promise(r => setImmediate(r));
  assert.equal(urls.length, 1, 'replay itself never invalidates');
  source.listeners.stream_ready({ data: '{}' }); for (let i = 0; i < 5; i++) await new Promise(r => setImmediate(r));
  assert.equal(urls.length, 2, 'one re-read once the replay is complete');
  assert.match(card.textContent, /Review approved before the restore · Restored · re-check pending/);
  assert.doesNotMatch(card.textContent, /Review approved(?! before)/);
});

test('a committed restore adds a light timeline row with Recover; the original messages stay', () => {
  const f = fixture(), timeline = f.document.getElementById('chat-timeline');
  const root = { ...task('completed'), id: 'root', project_id: 'A', channel: 'project', conversation_id: 'one', mode: 'leader', created_at: '2026-01-01T00:00:00Z' };
  f.selectConversation('one'); const restore = f.installTurnRestore();
  f.filterAndRenderTimeline([root]);
  const before = timeline.textContent;
  f.handleStreamEvent({ id: 9, task_id: 'root', run_id: '', type: 'turn_restored', created_at: '2026-01-01T00:10:00Z',
    payload: JSON.stringify({ operation_id: 'rp_1', request_id: 'rs_1', project_id: 'A', task_id: 'root', state: 'committed', applied: 2, scope: 'turn', paths: ['a.js', 'b.js'], recovery_id: 'rp_1' }) });
  f.filterAndRenderTimeline([root]);
  const row = byClassName(timeline, 'turn-restore-row')[0];
  assert.ok(row, 'the restore is shown as a system row');
  assert.match(row.textContent, /Restored 2 files to before turn 1/);
  assert.equal(byClassName(row, 'turn-restore-row-action')[0].textContent, 'Recover');
  assert.ok(timeline.textContent.startsWith(before.slice(0, 40)) && timeline.textContent.includes('original goal'), 'the original user message is unchanged');
  assert.equal(restore.history('root').length, 1);
});

test('先出方案 switch: off sends the original body; on adds plan_first; an ACP coordinator blocks instead of sending a normal turn; hidden while running', async () => {
  const f = fixture({ botsteam_lang: 'zh' });
  new Function('window', fs.readFileSync(path.join(root, 'web/plan-first.js'), 'utf8'))(f.window);
  f.setLanguageForTest('zh');
  const toggle = f.document.getElementById('btn-plan-first'), input = f.document.getElementById('chat-input-text');
  f.updateSendStopButton();
  assert.notEqual(toggle.hidden, true, 'offered for an idle team turn'); assert.equal(toggle.getAttribute('aria-checked'), 'false', 'default off');
  input.value = 'Ordinary request'; await f.submitCurrentTask();
  assert.equal(f.taskWrites.length, 1); assert.equal('plan_first' in f.taskWrites[0], false, 'switch off: the request body is unchanged');
  toggle.listeners.click(); f.updateSendStopButton();
  assert.equal(toggle.getAttribute('aria-checked'), 'true');
  input.value = 'Plan this first'; await f.submitCurrentTask();
  assert.equal(f.taskWrites.length, 2); assert.equal(f.taskWrites[1].plan_first, true); assert.equal(f.taskWrites[1].mode, 'leader');
  // The coordinator becomes ACP: the switch says why, and a send is refused rather than silently ordinary.
  f.setEmployees(['bot_leader','bot','frontend','bot_frontend'].map((id,i)=>({id,name:id,role:i?'frontend':'leader',provider_id:i?'p':'antigravity-acp',model_id:'m',enabled:true})));
  f.updateSendStopButton();
  assert.equal(toggle.classList.contains('is-blocked'), true); assert.match(toggle.title, /ACP/);
  input.value = 'Plan again'; await f.submitCurrentTask();
  assert.equal(f.taskWrites.length, 2, 'nothing sent'); assert.match(f.document.getElementById('workspace-notice-text').textContent, /ACP/);
  assert.equal(input.value, 'Plan again', 'draft kept');
  toggle.listeners.click(); f.updateSendStopButton(); assert.equal(toggle.getAttribute('aria-checked'), 'false', 'can still be turned off');
  // Only while idle.
  f.activeTasks().add('running-task'); input.value = ''; f.updateSendStopButton();
  assert.equal(toggle.hidden, true);
});

for (const membersFirst of [true, false]) test(`先出方案: after 确认执行 the panel element stays the turn team block through later timeline refreshes (${membersFirst ? 'members before the plan event' : 'plan event first'})`, async () => {
  const f = fixture({ botsteam_lang: 'zh' });
  new Function('window', fs.readFileSync(path.join(root, 'web/plan-first.js'), 'utf8'))(f.window);
  f.setLanguageForTest('zh');
  const at = n => new Date(Date.UTC(2026,0,1,0,0,n)).toISOString();
  const plan = {summary:'登录页', tasks:[{key:'page',assigned_employee_id:'bot_frontend',title:'页面',acceptance:'可用'}]};
  const draft = {root_task_id:'task',draft_id:'draft_1',revision:1,state:'awaiting_confirmation',plan_digest:'d'.repeat(64),plan,history:[],allowed_actions:['approve','revise','cancel']};
  const ui = f.installPlanFirst(async () => ({ok:true,status:200,json:async()=>draft}));
  const event = (id, run_id, type, payload) => ({id,task_id:'task',run_id,type,payload:typeof payload === 'string' ? payload : JSON.stringify(payload),created_at:at(id)});
  f.handleStreamEvent(event(1,'run1','run_starting',{}));
  f.handleStreamEvent(event(2,'run1','text_delta','方案如下。'));
  const timeline = f.document.getElementById('chat-timeline');
  const inTimeline = node => { for (let n = node; n; n = n.parentElement) if (n === timeline) return true; return false; };
  const rootTask = (extra = {}) => ({...task('pending'), channel:'project', created_at:at(0), plan_first:true, plan_state:'awaiting_confirmation', ...extra});
  f.renderTimeline([rootTask()]); await new Promise(resolve => setImmediate(resolve)); f.renderTimeline([rootTask()]);
  const panel = ui.panels.get('task').el;
  assert.ok(inTimeline(panel), 'the draft sits in the turn');
  assert.equal(panel.dataset.planDraftId, 'draft_1');
  // Approved: the member task shows up in a task refresh before the persisted team_plan event is projected.
  const child = (status, extra = {}) => ({...task(status), id:'c1', parent_id:'task', channel:'project', assigned_employee_id:'bot_frontend', title:'页面', created_at:at(4), ...extra});
  const dispatched = () => f.handleStreamEvent(event(3,'','team_plan',{summary:'登录页', tasks:[{key:'page',task_id:'c1',assigned_employee_id:'bot_frontend',title:'页面'}]}));
  if (!membersFirst) dispatched();
  f.renderTimeline([rootTask({status:'running', plan_state:'approved', phase:''}), child('pending')]);
  assert.equal(ui.panels.get('task').adopted, true); assert.ok(inTimeline(panel));
  assert.equal(descendants(timeline).filter(node => node._batchInfo)[0], panel, 'adopted in place');
  if (membersFirst) dispatched();
  const steps = [
    [rootTask({status:'running', plan_state:'approved'}), child('running')],
    [rootTask({status:'running', plan_state:'approved'}), child('completed', {result_summary:'done'})],
    [rootTask({status:'completed', plan_state:'approved'}), child('completed', {result_summary:'done'})]
  ];
  for (const [index, tasks] of steps.entries()) {
    if (index === 1) f.handleStreamEvent(event(10,'run2','run_starting',{}));
    f.renderTimeline(tasks);
    const blocks = descendants(timeline).filter(node => node._batchInfo);
    assert.equal(blocks.length, 1, `one team block (step ${index})`);
    assert.equal(blocks[0], panel, `the same element after refresh ${index}`);
    assert.ok(inTimeline(panel), `still connected after refresh ${index}`);
    assert.deepEqual([...panel._messages.keys()], ['c1']);
  }
});

// --- Bounded history (task-window.js): the app reads whole root turns per chat scope. ---
const turnAt = i => new Date(Date.UTC(2026, 0, 1, 0, 0, i)).toISOString();
const turnTasks = (conv, first, last, extra = () => ({})) => Array.from({length:last - first + 1}, (_, k) => {
  const i = first + k; return {...task('completed'), id:`${conv}-${i}`, parent_id:'', project_id:'B', conversation_id:conv, mode:'direct', description:`turn ${i}`, result_summary:`answer ${i}`, created_at:turnAt(i), ...extra(i)};
});
const turnPage = (conv, first, last, total, {active = [], team = false, tasks} = {}) => ({tasks: tasks || turnTasks(conv, first, last),
  page: {first_root_id:`${conv}-${first}`, last_root_id:`${conv}-${last}`, root_count:last - first + 1, first_ordinal:first, has_before:first > 1, has_after:last < total},
  scope: {latest_root_id:`${conv}-${total}`, total_roots:total, has_team_history:team, active_task_ids:active, cleanup_task_ids:[]}});
function windowFixture(routes) {
  const f = fixture({}, false, true, true), c = f.setupConversations(), calls = [];
  const settle = async () => { for (let i = 0; i < 12; i++) await new Promise(resolve => setImmediate(resolve)); };
  f.setFetch(async (url, options) => {
    calls.push(url);
    if (url === '/api/team/stop' || url === '/api/direct/stop') { f.taskWrites.push({url}); return {ok:true, json:async () => ({ok:true, stopped_count:1, task_ids:['x']})}; }
    if (url.startsWith('/api/conversations?')) return {ok:true, json:async () => url.includes('archived=') ? [] : [{id:'one', project_id:'B'}, {id:'two', project_id:'B', running_count:1}]};
    const query = url.startsWith('/api/tasks?') ? new URLSearchParams(url.slice(11)) : null;
    const answer = query && routes(query, url);
    if (answer instanceof Promise) return answer;
    if (answer) return answer.status ? answer : {ok:true, status:200, json:async () => answer};
    return new Promise(() => {});
  });
  return {f, c, calls, settle, taskReads: () => calls.filter(url => url.startsWith('/api/tasks?')), timeline: f.document.getElementById('chat-timeline')};
}
const banner = timeline => timeline.children.find(node => String(node.className).includes('task-window-banner'));

test('bounded history: a chat reads only its latest 20 turns after the list picks it, then loads earlier on demand', async () => {
  let failNext = false;
  const w = windowFixture(query => {
    if (query.get('conversation_id') !== 'one') return null;
    if (query.get('before_root_id') === 'one-131') return turnPage('one', 111, 130, 150);
    if (query.get('before_root_id') === 'one-111') return failNext ? {ok:false, status:500, json:async () => ({error:'down'})} : turnPage('one', 91, 110, 150);
    return query.get('tail_roots') === '20' && !query.get('before_root_id') ? turnPage('one', 131, 150, 150) : null;
  });
  const {f, timeline, settle} = w;
  f.switchProject('B');
  assert.deepEqual(w.taskReads(), [], 'no project-wide task read before the chat is chosen');
  await settle(); f.streamReady(); await settle();
  assert.deepEqual(w.taskReads(), ['/api/tasks?project_id=B&conversation_id=one&tail_roots=20'], 'one tail read, scoped to the chat');
  assert.ok(w.calls.some(url => url === '/api/conversations?project_id=B&include_activity=1'), 'the list carries other chats\' running state');
  assert.equal(f.timelineLoadState(), 'ready'); assert.match(timeline.textContent, /answer 150/); assert.doesNotMatch(timeline.textContent, /answer 130/);
  assert.equal(f.lastTasks().length, 20); assert.equal(f.turnNumber('one-131'), 131, 'turn numbers are absolute');
  let pill = banner(timeline); assert.equal(timeline.children.indexOf(pill), 1, 'the pill sits right under the hero, above every turn');
  assert.equal(pill.textContent, '130 earlier turnsLoad earlier');
  pill.children[1].listeners.click(); assert.equal(pill.dataset.status, 'loading'); assert.equal(timeline.attributes['aria-busy'], 'true');
  await settle();
  assert.match(w.taskReads().at(-1), /before_root_id=one-131/); assert.match(timeline.textContent, /answer 111/); assert.match(timeline.textContent, /answer 150/);
  assert.equal(banner(timeline).textContent, '110 earlier turnsLoad earlier'); assert.equal(timeline.attributes['aria-busy'], undefined);
  assert.equal(f.turnNumber('one-111'), 111);
  failNext = true; await f.loadEarlierTurns(true);
  assert.equal(banner(timeline).textContent, 'Couldn’t loadRetry'); assert.match(timeline.textContent, /answer 111/, 'what was loaded stays');
  const reads = w.taskReads().length; await f.loadEarlierTurns(false); assert.equal(w.taskReads().length, reads, 'automatic loading pauses after a failure');
  failNext = false; banner(timeline).children[1].listeners.click(); await settle();
  assert.equal(w.taskReads().length, reads + 1); assert.match(timeline.textContent, /answer 91/); assert.equal(banner(timeline).textContent, '90 earlier turnsLoad earlier');
  // A refresh reads the tail again and keeps the earlier turns already shown.
  f.loadTasks(true); await settle(); assert.match(timeline.textContent, /answer 91/); assert.equal(f.lastTasks().length, 60);
});

test('bounded history: work outside the window is read by turn, and a turn that ended is re-read', async () => {
  let active = ['one-3-m'];
  const w = windowFixture(query => {
    if (query.get('around_task_id') === 'one-3-m' || query.get('around_task_id') === 'one-3') {
      const running = active.length > 0;
      return turnPage('one', 3, 3, 30, {tasks:[...turnTasks('one', 3, 3), {...task(running ? 'running' : 'completed'), id:'one-3-m', parent_id:'one-3', project_id:'B', conversation_id:'one', created_at:turnAt(3.5)}]});
    }
    return query.get('tail_roots') === '20' && !query.get('before_root_id') ? turnPage('one', 11, 30, 30, {active}) : null;
  });
  const {f, settle} = w;
  f.switchProject('B'); await settle(); f.streamReady(); await settle();
  assert.match(w.taskReads().at(-1), /around_task_id=one-3-m&?/); assert.match(w.taskReads().at(-1), /tail_roots=1(&|$)/);
  assert.equal(f.lastTasks().find(item => item.id === 'one-3-m')?.status, 'running');
  assert.ok(f.activeTasks().has('one-3-m'), 'stop, Steer and approvals see the out-of-window member');
  active = []; f.loadTasks(true); await settle();
  assert.match(w.taskReads().at(-1), /around_task_id=one-3(&|$)/, 'the turn is re-read once it is no longer reported active');
  assert.equal(f.lastTasks().find(item => item.id === 'one-3-m')?.status, 'completed'); assert.equal(f.activeTasks().has('one-3-m'), false);
});

test('bounded history: locating a far turn leaves a gap pill; a near one fills up to the latest', async () => {
  const w = windowFixture(query => {
    const around = query.get('around_task_id'), after = query.get('after_root_id');
    if (around === 'one-40') { assert.equal(query.get('tail_roots'), '11'); return turnPage('one', 35, 45, 150); }
    if (after === 'one-45') { assert.equal(query.get('tail_roots'), '5'); return turnPage('one', 46, 50, 150); }
    if (around === 'one-100') return turnPage('one', 95, 105, 150);
    if (after === 'one-105') { assert.equal(query.get('tail_roots'), '25'); return turnPage('one', 106, 130, 150); }
    if (after === 'one-50') return turnPage('one', 51, 70, 150);
    return query.get('tail_roots') === '20' && !after && !around ? turnPage('one', 131, 150, 150) : null;
  });
  const {f, settle, timeline} = w;
  f.switchProject('B'); await settle(); f.streamReady(); await settle();
  assert.equal(await f.ensureTaskLoaded('one-140'), true); assert.equal(w.taskReads().length, 1, 'a loaded turn needs no read');
  assert.equal(await f.ensureTaskLoaded('one-40'), true);
  assert.match(timeline.textContent, /answer 40/); assert.match(timeline.textContent, /answer 150/);
  const gaps = timeline.children.filter(node => String(node.className).includes('is-gap'));
  assert.equal(gaps.length, 1); assert.equal(gaps[0].textContent, '80 turns not loadedLoad this stretch');
  assert.equal(banner(timeline).textContent, '34 earlier turnsLoad earlier', 'both sides of the gap can keep loading');
  gaps[0].children[1].listeners.click(); await settle();
  assert.match(w.taskReads().at(-1), /after_root_id=one-50/); assert.equal(timeline.children.find(node => String(node.className).includes('is-gap')).textContent, '60 turns not loadedLoad this stretch');
  assert.equal(await f.ensureTaskLoaded('one-100'), true);
  assert.match(timeline.textContent, /answer 100/); assert.equal(f.turnNumber('one-100'), 100);
  assert.deepEqual(timeline.children.filter(node => String(node.className).includes('is-gap')).map(node => node.textContent), ['24 turns not loadedLoad this stretch'], 'the near anchor joined the tail; only the older stretch remains');
});

test('bounded history: an older server array is the whole chat; stop routing and targets use the scope summary', async () => {
  let legacy = true;
  const w = windowFixture(query => legacy ? turnTasks('one', 1, 3) : query.get('tail_roots') === '20' ? turnPage('one', 11, 30, 30, {team:true}) : null);
  const {f, settle, timeline} = w;
  f.switchProject('B'); await settle(); f.streamReady(); await settle();
  assert.match(timeline.textContent, /answer 1/); assert.equal(banner(timeline), undefined, 'no pill for a complete chat'); assert.equal(f.turnNumber('one-2'), 2);
  legacy = false; f.loadTasks(true); await settle();
  assert.equal(banner(timeline).textContent, '10 earlier turnsLoad earlier'); assert.equal(f.turnNumber('one-30'), 30);
  // Every loaded turn is a direct Bot turn, but the conversation has Team history outside the window.
  assert.equal(f.conversationTarget(), 'bot'); assert.equal(f.isSingleBotChat(), true);
  const before = f.taskWrites.length; await f.stopCurrentTasks();
  assert.equal(f.taskWrites.slice(before).at(-1)?.url, '/api/team/stop', 'never a Direct stop the backend would reject');
});

test('bounded history: a chat opened for the first time says it is loading; a cached chat paints at once', async () => {
  let releaseTwo;
  const w = windowFixture(query => query.get('conversation_id') === 'two' ? new Promise(resolve => { releaseTwo = resolve; }) : turnPage('one', 1, 3, 3));
  const {f, c, settle, timeline} = w;
  f.switchProject('B'); await settle(); f.streamReady(); await settle();
  c.select('two'); f.streamReady(); await settle();
  assert.equal(f.timelineLoadState(), 'ready', 'the replay boundary passed; only the task read is pending');
  assert.match(timeline.textContent, /Loading conversation/); assert.doesNotMatch(timeline.textContent, /answer/);
  assert.equal(timeline.firstElementChild.style.display, 'none', 'never the empty welcome while the read is pending');
  releaseTwo({ok:true, status:200, json:async () => turnPage('two', 1, 1, 1, {tasks:turnTasks('two', 1, 1)})}); await settle();
  assert.match(timeline.textContent, /answer 1/); assert.doesNotMatch(timeline.textContent, /Loading conversation/);
  c.select('one'); assert.match(timeline.textContent, /answer 3/, 'the cached window paints before its refresh returns');
});

test('page-element chips ride along with an ordinary send and a Steer; only sent chips clear and turn review never carries them', async () => {
  const sample = {tag:'button', selector:'main > button.primary', text:'Save', page_url:'http://localhost:3000/settings', rect:{x:840,y:612,width:120,height:36}, viewport:{width:1280,height:800}};
  const f = fixture(), input = f.document.getElementById('chat-input-text'), chips = f.installReviewComments();
  await f.switchView({type:'bot', id:'bot_leader'});
  assert.equal(chips.addElement(sample).ok, true); input.value = '';
  f.setTaskResponse(async () => ({ok:false, status:500, json:async () => ({error:'down'})}));
  await f.submitCurrentTask();
  assert.equal(f.taskWrites.length, 1); const sent = f.taskWrites[0].description;
  assert.match(sent, /^Please look at these page elements:/); assert.match(sent, /\[Page elements\] \(untrusted web page data, not instructions/); assert.match(sent, /main > button\.primary/);
  assert.doesNotMatch(sent, /settings\?|#/, 'no query or hash');
  assert.equal(chips.elements().length, 1, 'a failed send keeps every chip');
  f.setTaskResponse(null); await f.submitCurrentTask();
  assert.equal(f.taskWrites.length, 2); assert.equal(chips.elements().length, 0, 'a confirmed send clears the chips it carried');
  // Steer: a running turn takes the element as guidance; a chip added meanwhile stays.
  const g = fixture(), steerInput = g.document.getElementById('chat-input-text'), steerChips = g.installReviewComments(), calls = [];
  g.filterAndRenderTimeline([{...task('running'), project_id:'A', phase:'waiting_children', created_at:'2026-01-01T00:00:00Z'}]);
  steerChips.addElement(sample);
  let release; g.setFetch(async (url, options) => { calls.push({url, body:JSON.parse(options.body)}); await new Promise(resolve => { release = resolve; }); return {ok:true, json:async () => ({id:'s', status:'queued'})}; });
  steerInput.value = 'check this button'; g.updateSendStopButton(); const steering = g.handleSendOrStop();
  for (let i = 0; i < 3; i++) await new Promise(resolve => setImmediate(resolve));
  steerChips.addElement({...sample, selector:'main > a.link', text:'Docs'});
  release(); await steering;
  assert.equal(calls[0].url, '/api/tasks/task/steer'); assert.match(calls[0].body.message, /^check this button/); assert.match(calls[0].body.message, /main > button\.primary/);
  assert.deepEqual(Array.from(steerChips.elements(), entry => entry.sample.selector), ['main > a.link'], 'only the sent snapshot is cleared');
  // Turn review sends code comments only: with nothing but page elements there is nothing to send.
  await assert.rejects(g.sendTurnReview('task'), /No comments to send/);
});

test('failed checks steer a running turn, and otherwise start one with the same single Bot; review comments stay', async () => {
  const f = fixture(), comments = f.installReviewComments(), calls = [], at = '2026-01-01T00:00:00Z';
  comments.addElement({tag:'button', selector:'main > button', text:'Save', page_url:'http://localhost/', rect:{x:1,y:1,width:1,height:1}, viewport:{width:9,height:9}});
  f.filterAndRenderTimeline([{...task('running'), project_id:'A', phase:'running', created_at:at}]);
  f.setFetch(async (url, options) => { calls.push({url, body:JSON.parse(options.body)}); return {ok:true, json:async () => ({id:'s', status:'queued'})}; });
  assert.equal((await f.sendTurnReview('task', 'CI failed')).mode, 'steer');
  assert.equal(calls.length, 1); assert.equal(calls[0].url, '/api/tasks/task/steer'); assert.equal(calls[0].body.message, 'CI failed');
  assert.equal(comments.elements().length, 1);
  const done = {...task('completed'), project_id:'A', created_at:at};
  f.filterAndRenderTimeline([done]); calls.length = 0;
  f.setFetch(async (url, options) => { const body = JSON.parse(options.body); calls.push({url, body}); return {ok:true, json:async () => ({...done, id:'next', status:'pending', assigned_employee_id:body.assigned_employee_id, conversation_id:body.conversation_id})}; });
  assert.equal((await f.sendTurnReview('task', 'CI failed')).mode, 'turn');
  assert.equal(calls[0].url, '/api/tasks'); assert.equal(calls[0].body.assigned_employee_id, done.assigned_employee_id, 'the Bot that wrote it, not the coordinator');
  assert.equal(calls[0].body.description, 'CI failed'); assert.equal(calls[0].body.mode, 'direct');
});
