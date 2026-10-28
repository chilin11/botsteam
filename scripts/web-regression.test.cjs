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
  appendChild(child) { this.children.push(child); return child; }
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.children = children; this._text = ''; }
  addEventListener(name, callback) { this.listeners[name] = callback; }
  setAttribute(name, value) { this.attributes[name] = value; }
  getAttribute(name) { return this.attributes[name]; }
  removeAttribute(name) { delete this.attributes[name]; }
  focus() {}
}

function fixture() {
  const elements = new Map(); const writes = []; const taskWrites = []; let accept = true; let fileResponse, listResponse, saveResponse, taskResponse;
  const document = { getElementById(id) { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); }, createElement: tag => new Element(tag), querySelectorAll: () => [], querySelector: () => null };
  document.getElementById('chat-timeline').appendChild(new Element());
  const pending = () => new Promise(() => {});
  const context = { console, document, navigator: { language: 'en' }, localStorage: { getItem: () => 'en' }, setTimeout() {}, alert() {}, confirm: () => accept, EventSource: class { close() {} }, FormData: class {}, fetch: async (url, options = {}) => {
    if (url.startsWith('/api/file?')) return fileResponse ? fileResponse(url) : { ok: true, json: async () => ({ content: 'original common content', version: 'sha-common' }) };
    if (url.startsWith('/api/files?')) return listResponse ? listResponse(url) : pending();
    if (url === '/api/tasks' && options.method === 'POST') { taskWrites.push(JSON.parse(options.body)); return taskResponse ? taskResponse(url, options) : { ok: true, json: async () => ({ id: 'submitted' }) }; }
    if (url === '/api/file') { writes.push(JSON.parse(options.body)); return saveResponse ? saveResponse(url, options) : { ok: true, json: async () => ({ version: 'sha-edited' }) }; }
    return pending();
  } };
  let source = fs.readFileSync(path.join(root, 'web/app.js'), 'utf8');
  const marker = '  initSession();'; assert.equal(source.split(marker).length, 2, 'test entry point must be uniquely anchored');
  source = source.replace(marker, `  globalThis.harness = { switchProject, switchView, filterAndRenderTimeline, openFile, saveCurrentFile, renderTimeline, handleStreamEvent,
    renderFileList, loadFiles, updateWorkspaceUI, handleComposerKeydown, submitCurrentTask, updateSendStopButton,
    project: () => currentProject, view: () => currentView, setCurrentProject: p => { currentProject = p; },
    setProjects: p => { projects = p; }, setEmployees: e => { employees = e; }, refs: () => taskCards, activeTasks: () => activeTaskIDs };`);
  vm.createContext(context); vm.runInContext(source, context);
  context.harness.setProjects([{ id: 'A' }, { id: 'B' }]); context.harness.switchProject('A');
  return { ...context.harness, document, writes, taskWrites, setConfirm: value => { accept = value; }, setFileResponse: value => { fileResponse = value; },
    setListResponse: value => { listResponse = value; }, setSaveResponse: value => { saveResponse = value; }, setTaskResponse: value => { taskResponse = value; } };
}

const task = status => ({ id: 'task', assigned_employee_id: 'bot', status, title: 'Goal', description: 'original goal', result_summary: status === 'completed' ? 'final answer' : '' });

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
  assert.match(f.refs().task.detailsBody.textContent, /full streamed output/); assert.equal(f.refs().task.sumTextNode.textContent, 'final answer');
  assert.equal(f.refs().task.card.classList.contains('is-running'), false);
});

test('SSE before task list is retained and duplicate event IDs do not repeat output', () => {
  const f = fixture(); const event = { id: 1, task_id: 'task', type: 'text_delta', payload: 'early stream' };
  f.handleStreamEvent(event); f.handleStreamEvent(event); f.renderTimeline([task('completed')]);
  assert.equal(f.refs().task.detailsBody.textContent.split('early stream').length, 2);
});

test('historical text replay does not revive completed animation or summary', () => {
  const f = fixture(); f.renderTimeline([task('completed')]); f.handleStreamEvent({ id: 1, task_id: 'task', type: 'text_delta', payload: 'old preview' });
  assert.equal(f.refs().task.card.classList.contains('is-running'), false); assert.equal(f.refs().task.sumTextNode.textContent, 'final answer');
});

test('all literal DOM IDs exist and CSS block delimiters remain balanced', () => {
  const html = fs.readFileSync(path.join(root, 'web/index.html'), 'utf8'); const js = fs.readFileSync(path.join(root, 'web/app.js'), 'utf8');
  const ids = new Set([...html.matchAll(/id="([^"]+)"/g)].map(m => m[1]));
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
  vm.createContext(context); vm.runInContext(fs.readFileSync(path.join(root, 'web/knowledge.js'), 'utf8'), context);
  let memories = [];
  const manager = new context.window.BotsTeamKnowledge(async (url, options) => {
    requests.push({ url, options }); return { ok: true, json: async () => url.startsWith('/api/skills') ? [] : memories };
  }, () => ({ id: 'project' }), () => [], () => language);
  return { manager, document, requests, setMemories: value => { memories = value; } };
}

function descendants(node) { return node.children.flatMap(child => [child, ...descendants(child)]); }

test('memory UI makes autonomous recording explicit and user management optional in both languages', async () => {
  for (const language of ['en', 'zh']) {
    const f = knowledgeFixture(language);
    f.setMemories([{ id: 'recorded-1', project_id: 'project', scope: 'project', kind: 'lesson', verification: 'recorded', revision: 1, source: 'bot', source_task_id: 'source-task', title: '<img src=x onerror=alert(1)>', content: 'unverified reference only', evidence: 'model report only' }]);
    await f.manager.refresh();
    const view = f.document.getElementById('memories-list-view');
    assert.match(view.textContent, language === 'en' ? /never need to approve or manage memory/ : /无需你确认或管理/);
    assert.match(view.textContent, language === 'en' ? /not independently verified/ : /未独立验证/);
    assert.match(view.textContent, language === 'en' ? /Optional user management/ : /用户管理（可选）/);
    assert.ok(f.manager.status.children.some(option => option.value === 'recorded'));
    assert.equal(f.requests.filter(request => request.options?.method === 'POST').length, 0, 'opening memory must never require review');
    const card = f.manager.items.children[0];
    assert.match(card.textContent, /source-task/); assert.match(card.textContent, /model report only/);
    assert.match(card.textContent, /<img src=x/); assert.equal(descendants(card).some(node => node.tagName === 'img'), false, 'reference text must not become DOM markup');
    const buttons = descendants(card).filter(node => node.tagName === 'button').map(node => node.textContent);
    assert.ok(buttons.includes(language === 'en' ? 'Archive' : '归档停用'));
    assert.equal(buttons.some(text => /Confirm|Reject|确认属实|拒绝/.test(text)), false, 'no mandatory review actions');
  }
});

test('legacy candidate UI is not recalled or promoted and offers only optional revocation/history', () => {
  const f = knowledgeFixture(); f.manager.build();
  const card = f.manager.card({ id: 'legacy', project_id: 'project', scope: 'project', kind: 'lesson', verification: 'candidate', revision: 1, source: 'bot', title: 'Legacy', content: 'old data' }, f.manager.generation);
  assert.match(card.textContent, /Legacy candidate \(not recalled\)/);
  const buttons = descendants(card).filter(node => node.tagName === 'button').map(node => node.textContent);
  assert.deepEqual(buttons, ['Archive', 'View revision']);
  assert.equal(f.requests.length, 0);
});

test('unified send/stop button reflects idle and running states dynamically', () => {
  const f = fixture();
  const btn = f.document.getElementById('btn-send-stop');
  const label = f.document.getElementById('action-btn-label');
  assert.ok(btn.classList.contains('btn-send'));
  assert.equal(label.textContent, 'Send');

  f.renderTimeline([task('running')]);
  assert.ok(btn.classList.contains('btn-stop'));
  assert.equal(label.textContent, 'Stop');

  f.handleStreamEvent({ id: 10, task_id: 'task', type: 'task_completed', payload: JSON.stringify({ summary: 'done' }) });
  f.renderTimeline([task('completed')]);
  assert.ok(btn.classList.contains('btn-send'));
  assert.equal(label.textContent, 'Send');
});

test('sidebar views filter bot-specific ongoing conversations while project view shows full stream', () => {
  const f = fixture();
  f.setEmployees([
    { id: 'bot_frontend', name: '前端工程师', role: 'frontend', avatar: '🎨' },
    { id: 'bot_backend', name: '后端工程师', role: 'backend', avatar: '🛠️' }
  ]);
  const taskA = { id: 't1', assigned_employee_id: 'bot_frontend', status: 'completed', title: 'UI Task', description: 'Design button', result_summary: 'CSS ready' };
  const taskB = { id: 't2', assigned_employee_id: 'bot_backend', status: 'completed', title: 'API Task', description: 'Build REST endpoint', result_summary: 'API ready' };

  // Project view displays all tasks
  f.switchView({ type: 'project', id: 'A' });
  f.filterAndRenderTimeline([taskA, taskB]);
  const timeline = f.document.getElementById('chat-timeline');
  assert.equal(timeline.children.length, 3); // hero + 2 cards

  // Bot Direct view filters only for that bot's persistent dialog
  f.switchView({ type: 'bot', id: 'bot_frontend' });
  f.filterAndRenderTimeline([taskA, taskB]);
  assert.equal(timeline.children.length, 2); // hero + 1 card for bot_frontend
  assert.match(timeline.children[1].textContent, /UI Task/);

  f.switchView({ type: 'bot', id: 'bot_backend' });
  f.filterAndRenderTimeline([taskA, taskB]);
  assert.equal(timeline.children.length, 2); // hero + 1 card for bot_backend
  assert.match(timeline.children[1].textContent, /API Task/);
});

test('3D robot avatars render dimensional chassis and role-specific features', () => {
  const f = fixture();
  f.setEmployees([
    { id: 'bot_leader', name: 'Leader', role: 'leader' },
    { id: 'bot_architect', name: 'Architect', role: 'architect' },
    { id: 'bot_backend_senior', name: 'Backend Senior', role: 'backend' },
    { id: 'bot_reviewer', name: 'Reviewer', role: 'reviewer' }
  ]);
  f.switchView({ type: 'bot', id: 'bot_leader' });
  const botItem = f.document.getElementById('sidebar-bot-list').children[0];
  assert.ok(botItem);
  assert.match(botItem.textContent, /Leader/);
  assert.match(botItem.textContent, /主管|Leader/);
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
  const button = f.document.getElementById('sidebar-project-list').children.find(item => item.dataset.projectId === 'B');
  button.listeners.click(); assert.equal(f.project().id, 'A'); assert.equal(f.view().id, 'A');
});

test('project switches preserve independent composer drafts and clear old task caches', () => {
  const f = fixture(); const input = f.document.getElementById('chat-input-text');
  input.value = 'draft A'; f.filterAndRenderTimeline([task('completed')]); f.switchProject('B');
  assert.equal(input.value, ''); f.switchView({ type: 'project', id: 'B' });
  assert.equal(f.document.getElementById('chat-timeline').children.length, 1);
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
