'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

class Element {
  constructor() {
    this.value = ''; this.textContent = ''; this.children = []; this.style = {}; this.listeners = new Map();
    this.classList = { toggle() {} };
  }
  setAttribute() {}
  replaceChildren(...nodes) { this.children = nodes; }
  append(...nodes) { this.children.push(...nodes); }
  appendChild(node) { this.children.push(node); }
  addEventListener(name, listener) { const list = this.listeners.get(name) || []; list.push(listener); this.listeners.set(name, list); }
}
const response = (body, status = 200) => ({ ok: status < 400, status, json: async () => body });
function fixture(extra = {}) {
  const elements = new Map(), requests = [], notices = [];
  const el = id => { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); };
  let project = { id: 'A' }, handler = async () => response({ content: 'original', version: 'v1' }), accept = true;
  const context = { window: {}, document: { getElementById: el, createElement: () => new Element(), querySelectorAll: () => [] },
    confirm: () => accept, navigator: {}, setTimeout() {} };
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/file-editor.js'), 'utf8'), context);
  const editor = new context.window.BotsTeamFileEditor({ api: (url, options) => { requests.push({ url, options }); return handler(url, options); },
    project: () => project, language: () => 'en', translate: key => key, notice: text => notices.push(text),
    workbench: () => null, markdownOptions: () => ({}), ...extra });
  return { editor, el, requests, notices, window: context.window, setHandler: value => { handler = value; }, setProject: value => { project = value; }, setConfirm: value => { accept = value; } };
}

test('view-only editor shows files and changes without a Save button or typing', async () => {
  const f = fixture({ viewOnly: true }); f.editor.bind();
  await f.editor.open('one.txt');
  assert.equal(f.el('btn-save-file').style.display, 'none'); assert.equal(f.el('code-content').readOnly, true);
  f.editor.setMode('diff'); assert.equal(f.el('btn-save-file').style.display, 'none');
  f.editor.setMode('source'); assert.equal(f.el('btn-save-file').style.display, 'none');
  assert.equal(f.editor.hasUnsavedChanges(), false);
  const editable = fixture(); await editable.editor.open('one.txt');
  assert.equal(editable.el('btn-save-file').style.display, ''); assert.equal(editable.el('code-content').readOnly, false);
});

test('editor owns CAS baseline and keeps typing locked through refreshes until a merge settles', async () => {
  const f = fixture(); await f.editor.open('one.txt'); f.el('code-content').value = 'my edit';
  let finish; f.setHandler(() => new Promise(resolve => { finish = resolve; }));
  const saving = f.editor.save();
  assert.equal(f.editor.hasUnsavedChanges(), true); assert.equal(f.editor.saving, true);
  f.editor.updateState(); assert.equal(f.el('code-content').readOnly, true);
  await f.editor.save(); assert.equal(f.requests.length, 2, 'double save does not replay a write');
  assert.equal(f.requests[1].options.body.base, 'original'); assert.equal(f.requests[1].options.body.expected_version, 'v1');
  finish(response({ merged: true, content: 'merged edit', version: 'v2' })); await saving;
  assert.equal(f.el('code-content').readOnly, false); assert.equal(f.editor.hasUnsavedChanges(), false);
  f.el('code-content').value = 'next edit'; f.setHandler(async () => response({ version: 'v3' })); await f.editor.save();
  assert.equal(f.requests[2].options.body.base, 'merged edit'); assert.equal(f.requests[2].options.body.expected_version, 'v2');
});

test('reset owns dirty confirmation and invalidates late reads even after A-B-A navigation', async () => {
  const f = fixture(); await f.editor.open('one.txt'); f.el('code-content').value = 'unsaved'; f.setConfirm(false);
  assert.equal(f.editor.canLeave(), false); assert.equal(f.editor.path, 'one.txt');
  let finish; f.setConfirm(true); f.setHandler(() => new Promise(resolve => { finish = resolve; }));
  const opening = f.editor.open('two.txt');
  f.setProject({ id: 'B' }); f.editor.reset(); f.setProject({ id: 'A' }); f.editor.reset();
  finish(response({ content: 'late A secret', version: 'old' })); await opening;
  assert.equal(f.editor.path, ''); assert.equal(f.el('code-content').value, ''); assert.equal(f.editor.hasUnsavedChanges(), false);
});

test('deleted-file diff stays read-only and late diff responses cannot populate another editor', async () => {
  const f = fixture(); let finishDiff;
  f.setHandler(async url => url.startsWith('/api/diff?') ? new Promise(resolve => { finishDiff = resolve; }) : response({ error: 'missing' }, 404));
  await f.editor.open('deleted.txt', 'diff');
  assert.equal(f.el('btn-save-file').disabled, true); assert.equal(f.el('btn-editor-mode-source').disabled, true);
  await f.editor.save(); assert.equal(f.requests.filter(request => request.options?.method === 'POST').length, 0);
  const viewer = f.el('diff-viewer'); f.setProject({ id: 'B' }); f.editor.reset(); viewer.replaceChildren();
  finishDiff(response({ status: 'deleted', diff: '@@ -1 +0 @@\n-private', deletions: 1 }));
  await new Promise(resolve => setImmediate(resolve)); assert.equal(viewer.children.length, 0);
});

test('editor binds its controls once and reset preserves a previous project save guard', async () => {
  const f = fixture(); f.editor.bind(); f.editor.bind(); assert.equal(f.el('btn-save-file').listeners.get('click').length, 1);
  await f.editor.open('one.txt'); f.el('code-content').value = 'edit';
  let finish; f.setHandler(() => new Promise(resolve => { finish = resolve; })); const saving = f.editor.save();
  f.setProject({ id: 'B' }); f.editor.reset(); assert.equal(f.editor.hasUnsavedChanges(), true);
  finish(response({ version: 'v2' })); await saving;
  assert.equal(f.editor.path, ''); assert.equal(f.el('code-content').value, ''); assert.equal(f.editor.hasUnsavedChanges(), false);
});

test('local binary and oversized responses fall back to the download/reveal callback, not a missing-file editor',async()=>{
  const f=fixture(),downloads=[];f.setProject({id:'A',root_path:'/work/A'});
  f.editor.options.download=async(...args)=>{downloads.push(args);return {status:'revealed'};};
  f.setHandler(async()=>response({error:'file is not UTF-8 text or exceeds 512 KiB'},415));
  assert.equal((await f.editor.open('artifact.bin')).status,'revealed');assert.deepEqual(downloads,[['artifact.bin',false,true]]);assert.deepEqual(f.notices,[]);assert.equal(f.editor.path,'');
  f.setHandler(async()=>response({error:'cannot read allowed text file'},404));await f.editor.open('missing.bin');assert.equal(downloads.length,1);assert.match(f.notices.at(-1),/cannot read/);
});

// The real SessionWorkspace drives workspaceChanged() exactly as app.js wires it.
async function workspaceFixture(status) {
  let conversation = { id: 'c1' }, reply = () => response(status), file = async () => response({ content: 'original', version: 'v1' }), ws = null;
  const f = fixture({ workspace: () => ws });
  f.setHandler(async (url, options) => /\/workspace\?/.test(url) ? reply() : file(url, options));
  const context = { window: { BotsTeamDom: { node() {} } } }; vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/session-workspace.js'), 'utf8'), context);
  f.window.BotsTeamSessionWorkspace = context.window.BotsTeamSessionWorkspace;
  const views = [];
  ws = new context.window.BotsTeamSessionWorkspace({ api: f.editor.options.api, project: f.editor.options.project, conversation: () => conversation, language: () => 'en', notice() {}, storage: null,
    onViewChange: view => { views.push(view.blocked || view.key); f.editor.workspaceChanged(); } });
  ws.sync(); await ws.ready();
  return { ...f, ws, views, setFile: value => { file = value; }, setConversation: id => { conversation = { id }; },
    status: next => { reply = () => response(next); return ws.load(true); },
    drop: () => { reply = () => { throw new Error('offline'); }; return ws.reconnected() ?? ws.load(true); }, settle: () => new Promise(resolve => setImmediate(resolve)) };
}
const shared = (id = 'c1') => ({ project_id: 'A', conversation_id: id, mode: 'shared', idle: true, actions: {} });
const managed = (binding = {}, extra = {}) => ({ project_id: 'A', conversation_id: 'c1', mode: 'managed_worktree', selection_revision: 1, idle: true, actions: {}, binding: { id: 'wb_1', generation: 1, state: 'ready', ...binding }, ...extra });

test('losing and regaining the connection keeps the open file and its unsaved edits', async () => {
  for (const status of [shared(), managed()]) {
    const f = await workspaceFixture(status); await f.editor.open('one.txt');
    f.el('code-content').value = 'unsaved edit';
    await f.drop(); assert.equal(f.views.at(-1), 'status_unavailable', 'the reconnect read really failed');
    const kept = () => { assert.equal(f.editor.path, 'one.txt'); assert.equal(f.el('code-content').value, 'unsaved edit'); assert.equal(f.el('editor-pane').style.display, 'flex'); assert.equal(f.editor.dirty, true); };
    kept();
    const before = f.requests.length; await f.editor.save(); assert.equal(f.requests.length, before, 'nothing is written while the workspace is unknown'); kept();
    await f.status(status); assert.notEqual(f.views.at(-1), 'status_unavailable'); kept();
    f.setFile(async () => response({ version: 'v2' })); await f.editor.save();
    const body = f.requests.at(-1).options.body;
    assert.equal(body.content, 'unsaved edit'); assert.equal(body.base, 'original'); assert.equal(body.binding_id, status.binding?.id); assert.equal(f.editor.dirty, false);
  }
});

test('a workspace or conversation that really changed still closes the file, also across a disconnect', async () => {
  for (const next of [shared(), managed({ id: 'wb_2' }), managed({ generation: 2 }), managed({ state: 'removed' }), managed({}, { mode: 'closed' })]) for (const offline of [false, true]) {
    const f = await workspaceFixture(managed()); await f.editor.open('one.txt');
    if (offline) { await f.drop(); assert.equal(f.editor.path, 'one.txt'); }
    await f.status(next);
    assert.equal(f.editor.path, '', JSON.stringify([next.mode, next.binding, offline])); assert.equal(f.el('code-content').value, ''); assert.equal(f.el('editor-pane').style.display, 'none');
  }
  const starting = await workspaceFixture(shared()); await starting.editor.open('one.txt');
  await starting.status(managed({ state: 'preparing' })); assert.equal(starting.editor.path, '', 'a main-folder file does not stay beside a new workspace');
  const moved = await workspaceFixture(managed()); await moved.editor.open('one.txt'); await moved.drop();
  moved.setConversation('c2'); moved.ws.sync(); await moved.settle(); assert.equal(moved.editor.path, '', 'another conversation while offline');
});

test('a diff read cut off by a disconnect is read again once, a finished one is left alone', async () => {
  const f = await workspaceFixture(managed()), diffs = () => f.requests.filter(r => r.url.startsWith('/api/diff?')).length;
  await f.editor.open('one.txt');
  let finish; f.setFile(url => url.startsWith('/api/diff?') ? new Promise(resolve => { finish = resolve; }) : response({}));
  f.editor.setMode('diff'); await f.settle(); assert.equal(diffs(), 1);
  await f.drop(); finish(response({ status: 'modified', diff: '' })); await f.settle();
  f.setFile(async () => response({ status: 'modified', diff: '' })); await f.status(managed()); await f.settle(); assert.equal(diffs(), 2);
  await f.drop(); await f.status(managed()); await f.settle(); assert.equal(diffs(), 2); assert.equal(f.editor.path, 'one.txt');
});
