const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const assert = require('node:assert/strict');
const { test } = require('node:test');
const root = path.resolve(__dirname, '..');

function fixture(picker) {
  const elements = new Map(), requests = [], opened = [], notices = [], modals = [];
  const document = { getElementById(id) {
    if (!elements.has(id)) elements.set(id, { value: '', textContent: '', disabled: false, attrs: {}, listeners: {}, setAttribute(k, v) { this.attrs[k] = v; }, removeAttribute(k) { delete this.attrs[k]; }, focus() {}, addEventListener(k, fn) { this.listeners[k] = fn; } });
    return elements.get(id);
  } };
  const window = picker ? { webkit: { messageHandlers: { chooseProjectDirectory: { postMessage: picker } } } } : {};
  const context = { window, document };
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(root, 'web/projects.js'), 'utf8'), context);
  let response = async body => ({ ok: true, json: async () => ({ id: 'local', root_path: body.root_path, name: 'My project' }) });
  const manager = new window.BotsTeamProjects({
    language: () => 'zh', onOpen: p => opened.push(p), notice: (...args) => notices.push(args),
    showModal: id => modals.push(['show', id]), hideModal: id => modals.push(['hide', id]),
    api: async (url, options) => { requests.push({ url, options }); return response(options.body); }
  });
  manager.init();
  return { manager, document, window, requests, opened, notices, modals, setResponse: fn => { response = fn; } };
}

test('native project picker uses the selected absolute path, not a name prompt or dot root', async () => {
  const f = fixture(async options => { assert.equal(options.language, 'zh'); return { path: '/Users/test/本地项目 with spaces' }; });
  await f.manager.open();
  assert.equal(f.requests.length, 1);
  assert.equal(f.requests[0].options.body.root_path, '/Users/test/本地项目 with spaces');
  assert.equal(Object.hasOwn(f.requests[0].options.body, 'name'), false);
  assert.equal(f.opened.length, 1); assert.equal(f.manager.busy, false);
});

test('cancelling the native picker creates no record and shows no error', async () => {
  const f = fixture(async () => ({ cancelled: true })); await f.manager.open();
  assert.equal(f.requests.length, 0); assert.equal(f.notices.length, 0); assert.equal(f.opened.length, 0);
  assert.equal(f.document.getElementById('btn-new-project').disabled, false);
});

test('native picker prevents duplicate requests while the sheet is open', async () => {
  let finish, calls = 0;
  const f = fixture(() => { calls++; return new Promise(resolve => { finish = resolve; }); });
  const first = f.manager.open(); await f.manager.open();
  assert.equal(calls, 1); assert.equal(f.document.getElementById('btn-new-project').disabled, true);
  finish({ cancelled: true }); await first; assert.equal(f.manager.busy, false);
});

test('native picker and API errors surface instead of silently succeeding', async () => {
  for (const response of [async () => { throw new Error('picker unavailable'); }, async () => ({ path: '/valid/folder' })]) {
    const f = fixture(response);
    f.setResponse(async () => ({ ok: false, status: 400, json: async () => ({ error: 'folder missing' }) }));
    await f.manager.open(); assert.equal(f.notices.length, 1); assert.equal(f.opened.length, 0); assert.equal(f.manager.busy, false);
  }
});

test('browser fallback opens an explicit path form and does not upload directory contents', async () => {
  const f = fixture(); await f.manager.open();
  assert.deepEqual(f.modals, [['show', 'project-folder-modal']]); assert.equal(f.requests.length, 0);
  await f.manager.submit('.'); assert.equal(f.requests.length, 0);
  assert.match(f.document.getElementById('project-folder-error').textContent, /绝对路径/);
  await f.manager.submit('/Users/test/My project');
  assert.equal(f.opened.length, 1); assert.equal(f.modals.at(-1)[0], 'hide');
});

test('browser fallback retains the folder path and stays open on validation failure', async () => {
  const f = fixture(); f.document.getElementById('project-folder-path').value = '/missing/folder';
  f.setResponse(async () => ({ ok: false, status: 400, json: async () => ({ error: 'folder missing' }) }));
  await f.manager.open(); await f.manager.submit('/missing/folder');
  assert.equal(f.document.getElementById('project-folder-path').value, '/missing/folder');
  assert.match(f.document.getElementById('project-folder-error').textContent, /folder missing/);
  assert.equal(f.modals.some(([action]) => action === 'hide'), false); assert.equal(f.manager.busy, false);
});

test('project module DOM hooks exist and native bridge is main-frame origin restricted', () => {
  const source = fs.readFileSync(path.join(root, 'web/projects.js'), 'utf8');
  const html = fs.readFileSync(path.join(root, 'web/index.html'), 'utf8');
  const ids = new Set([...html.matchAll(/id="([^"]+)"/g)].map(match => match[1]));
  for (const [, id] of source.matchAll(/this\.el\("([^"]+)"\)/g)) assert.ok(ids.has(id), id);
  const desktop = fs.readFileSync(path.join(root, 'desktop/main.cjs'), 'utf8');
  const browser = fs.readFileSync(path.join(root, 'desktop/browser-host.cjs'), 'utf8');
  for (const check of ["ipc('botsteam:choose-directory'", "trustedAppSender(event, win, baseURL)", "['openDirectory', 'createDirectory', 'dontAddToRecent']"]) assert.ok(desktop.includes(check), check);
  for (const check of ['event.senderFrame', 'mainFrame', 'origin']) assert.ok(browser.includes(check), check);
  assert.equal(fs.existsSync(path.join(root, 'scripts/app_launcher.swift')), false);
  assert.equal(/root_path:\s*["']\.["']/.test(fs.readFileSync(path.join(root, 'web/app.js'), 'utf8')), false);
});

test('folder picker preserves the initiating direct Bot target through native and browser flows', async () => {
  for (const native of [true,false]) {
    const f=fixture(native ? async()=>({path:'/Users/test/direct-workspace'}) : null),target={type:'bot',id:'bot_frontend'};
    let routed;f.manager.options.onOpen=(project,view)=>{routed={project,view};};
    await f.manager.open(target);if(!native) await f.manager.submit('/Users/test/direct-workspace');
    assert.equal(routed.view.id,'bot_frontend');assert.equal(routed.view.type,'bot');assert.equal(routed.project.root_path,'/Users/test/direct-workspace');
  }
});

test('project entries choose folders separately from SSH host management and preserve their target', async () => {
  const f = fixture(), calls = [], settings = [], target = { type: 'bot', id: 'frontend' };
  f.window.BotsTeamRemote = class { picker(...args) { calls.push(args); } };
  f.manager.options.openSettings = tab => settings.push(tab);
  f.manager.choose(target); target.id = 'changed';
  assert.equal(calls[0][0].id, 'frontend'); assert.equal(calls[0][3], false);
  calls[0][2]('remote-ssh'); assert.deepEqual(settings, ['remote-ssh']);
  await calls[0][1](); assert.equal(f.manager.target.id, 'frontend');
  assert.equal(f.modals.at(-1)[1], 'project-folder-modal');
  f.manager.openRemote({ type: 'bot', id: 'backend' });
  assert.equal(calls[1][0].id, 'backend'); assert.equal(calls[1][3], true);
  assert.equal(f.requests.length, 0, 'location selection does not create projects or authenticate');
  const composer = fs.readFileSync(path.join(root, 'web/composer.js'), 'utf8');
  assert.match(composer, /打开远程工程/);
  assert.match(composer, /Open remote project/);
  assert.doesNotMatch(composer, /SSH 连接与授权|Connect SSH workspace/);
});

test('project deletion explicitly keeps files and never writes after cancellation or a dirty-state veto',async()=>{
  const f=fixture(),project={id:'local',name:'My project'};let question='';f.manager.options.confirm=message=>{question=message;return false;};
  assert.equal(await f.manager.remove(project),false);assert.equal(f.requests.length,0);assert.match(question,/不会删除.*工程文件/);
  f.manager.options.beforeRemove=()=>false;f.manager.options.confirm=()=>assert.fail('dirty state must veto before the dialog');assert.equal(await f.manager.remove(project),false);assert.equal(f.requests.length,0);
});

test('project delete is one-shot and removes UI records only after the matching server acknowledgement',async()=>{
  const f=fixture(),removed=[],project={id:'local',name:'My project'};let release;f.manager.options.confirm=()=>true;f.manager.options.onRemoved=p=>removed.push(p.id);
  f.setResponse(()=>new Promise(resolve=>{release=resolve;}));const pending=f.manager.remove(project);assert.equal(await f.manager.remove(project),false);assert.deepEqual(removed,[]);assert.equal(f.requests.length,1);assert.equal(f.requests[0].options.method,'DELETE');
  release({ok:true,json:async()=>({ok:true,id:'local'})});assert.equal(await pending,true);assert.deepEqual(removed,['local']);assert.equal(f.manager.removed.has('local'),true);assert.equal(f.manager.deleting.size,0);
});

test('project delete failures and lost responses retain the item without automatic replay',async()=>{
  for(const unknown of [false,true]){
    const f=fixture(),removed=[];f.manager.options.confirm=()=>true;f.manager.options.onRemoved=p=>removed.push(p.id);
    if(unknown)f.setResponse(async()=>({ok:true,json:async()=>{throw new Error('lost response');}}));
    else f.setResponse(async()=>({ok:false,status:409,json:async()=>({error:'cleanup unconfirmed'})}));
    assert.equal(await f.manager.remove({id:'local'}),false);assert.equal(f.requests.length,1);assert.deepEqual(removed,[]);assert.equal(f.manager.removed.size,0);assert.equal(f.manager.deleting.size,0);assert.equal(f.notices.length,1);
  }
});

test('foreground polling and focus discover external projects without opening them or undoing local changes', async () => {
  const f = fixture(), hooks = {}, list = [{id:'active'}], reads = [], updates = [];
  f.window.addEventListener = f.document.addEventListener = (key, fn) => { hooks[key] = fn; };
  f.window.setInterval = (fn, ms) => { assert.equal(ms, 5000); hooks.tick = fn; };
  let reply;
  f.manager.options.api = url => { reads.push(url); return new Promise(resolve => { reply = resolve; }); };
  f.manager.watchOrder(() => list, ordered => { updates.push(ordered.length); list.splice(0, list.length, ...ordered); });
  f.document.hidden = true; await hooks.tick(); await hooks.visibilitychange(); assert.equal(reads.length, 0);
  f.document.hidden = false; const first = hooks.visibilitychange(); await hooks.focus(); await hooks.tick();
  assert.deepEqual(reads, ['/api/projects']);
  list.unshift({id:'desktop'}); f.manager.removed.add('deleted');
  const rows = ['phone','desktop','deleted','active'].map(id => ({id}));
  reply({ok:true,json:async()=>rows}); await first;
  assert.deepEqual(list.map(p=>p.id), ['desktop','active'], 'stale read cannot reorder a picker result');
  for (const result of [{ok:false}, {ok:true,json:async()=>null}, {ok:true,json:async()=>rows}]) {
    const next = hooks.tick(); reply(result); await next;
  }
  assert.deepEqual(list.map(p=>p.id), ['phone','desktop','active']);
  assert.deepEqual(updates, [3]);
  const moved = [rows[3], ...rows.slice(0,3)];
  const focused = hooks.focus(); reply({ok:true,json:async()=>moved}); await focused;
  assert.deepEqual(list.map(p=>p.id), ['active','phone','desktop'], 'work in a known project reorders it without navigation');
  const unchanged = hooks.tick(); reply({ok:true,json:async()=>moved}); await unchanged;
  assert.deepEqual(updates, [3,3]); assert.deepEqual(f.opened, []);
});
