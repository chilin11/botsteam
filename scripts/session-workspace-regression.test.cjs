'use strict';
// 阶段二 · 会话级独立工作区前端：输入区「主目录 / 独立工作区（新）/ 继续原独立工作区」、
// 侧栏轻量标签、工作台 selector 与缓存隔离、过期响应丢弃、收尾三选一（合并 / 转分支 /
// 丢弃）及回执未知锁。所有变更请求都只发一次；失败从不改用主目录，也从不自动重发。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

class El {
  constructor(tag = 'div') {
    this.tagName = String(tag).toUpperCase(); this.children = []; this.parentNode = null; this.dataset = {}; this.style = {}; this.attributes = {}; this.listeners = {};
    this._text = ''; this.hidden = false; this.disabled = false; this.checked = false; this.value = ''; this.title = ''; this.type = ''; this._classes = new Set();
    const self = this;
    this.classList = { add: (...c) => c.forEach(x => self._classes.add(x)), remove: (...c) => c.forEach(x => self._classes.delete(x)), contains: c => self._classes.has(c),
      toggle: (c, on) => { const v = on === undefined ? !self._classes.has(c) : !!on; if (v) self._classes.add(c); else self._classes.delete(c); return v; } };
  }
  get className() { return [...this._classes].join(' '); }
  set className(v) { this._classes = new Set(String(v || '').split(/\s+/).filter(Boolean)); }
  set textContent(v) { this._text = String(v); for (const c of this.children) c.parentNode = null; this.children = []; }
  get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
  get isConnected() { let n = this; while (n.parentNode) n = n.parentNode; return n.tagName === 'BODY'; }
  detach(c) { const i = this.children.indexOf(c); if (i >= 0) this.children.splice(i, 1); c.parentNode = null; }
  appendChild(c) { c.parentNode?.detach(c); c.parentNode = this; this.children.push(c); return c; }
  append(...cs) { cs.forEach(c => this.appendChild(c)); }
  prepend(c) { c.parentNode?.detach(c); c.parentNode = this; this.children.unshift(c); }
  insertBefore(c, ref) { c.parentNode?.detach(c); const i = ref ? this.children.indexOf(ref) : -1; c.parentNode = this; this.children.splice(i < 0 ? this.children.length : i, 0, c); return c; }
  replaceChildren(...cs) { this._text = ''; for (const c of this.children) c.parentNode = null; this.children = []; this.append(...cs); }
  after(c) { const p = this.parentNode; if (!p) return; c.parentNode?.detach(c); c.parentNode = p; p.children.splice(p.children.indexOf(this) + 1, 0, c); }
  remove() { this.parentNode?.detach(this); }
  setAttribute(k, v) { this.attributes[k] = String(v); } getAttribute(k) { return this.attributes[k] ?? null; } removeAttribute(k) { delete this.attributes[k]; }
  addEventListener(k, fn) { (this.listeners[k] ||= []).push(fn); }
  dispatch(k, extra = {}) { const ev = { preventDefault() { ev.prevented = true; }, stopPropagation() {}, ...extra }; for (const fn of this.listeners[k] || []) fn(ev); return ev; }
  click(extra) { if (!this.disabled) this.dispatch('click', extra); }
  getBoundingClientRect() { return { width: 900, top: 0, bottom: 0 }; }
  scrollIntoView() {} focus() {} select() {}
  querySelector() { return null; } querySelectorAll() { return []; }
}
const all = el => el.children.flatMap(c => [c, ...all(c)]);
const byClass = (el, cls) => all(el).filter(c => c._classes?.has(cls));
const buttons = el => all(el).filter(c => c.tagName === 'BUTTON');
const button = (el, text) => buttons(el).find(c => c.textContent === text);
const tick = async (n = 12) => { for (let i = 0; i < n; i++) await new Promise(resolve => setImmediate(resolve)); };
const response = (body, status = 200) => ({ ok: status < 400, status, json: async () => body });
const WEB = path.join(__dirname, '../web');

function context(files, extra = {}) {
  const ids = new Map(), body = new El('body');
  const document = { body, activeElement: null, createElement: tag => new El(tag), getElementById: id => { if (!ids.has(id)) ids.set(id, new El()); return ids.get(id); }, querySelectorAll: () => [], querySelector: () => null };
  const ctx = { window: {}, document, navigator: {}, console, confirm: () => true, setTimeout: () => 0, clearTimeout() {}, ...extra };
  vm.createContext(ctx);
  for (const file of files) vm.runInContext(fs.readFileSync(path.join(WEB, file), 'utf8'), ctx, { filename: file });
  return ctx;
}
const A40 = 'a'.repeat(40), B40 = 'b'.repeat(40), C40 = 'c'.repeat(40);
const actions = over => ({ create: { allowed: true }, resume: { allowed: false, reason: 'workspace_not_found' }, switch_shared: { allowed: false, reason: 'already_shared' }, merge: { allowed: false, reason: 'workspace_not_found' }, branch: { allowed: false, reason: 'workspace_not_found' }, discard: { allowed: false, reason: 'workspace_not_found' }, setup: { allowed: false, reason: 'workspace_not_found' }, ...over });
const sharedStatus = (conv = 'c1', extra = {}) => ({ project_id: 'A', conversation_id: conv, mode: 'shared', selection_revision: 0, supported: true, reason: '', idle: true, idle_reason: '', actions: actions({}), ...extra });
const managedStatus = (conv = 'c1', extra = {}, binding = {}) => ({ project_id: 'A', conversation_id: conv, mode: 'managed_worktree', selection_revision: 1, supported: true, reason: '', idle: true, idle_reason: '',
  binding: { id: 'wb_1', generation: 1, state: 'retained', workspace_revision: 3, base_commit: A40, base_branch: 'main', head_commit: B40, changed_files: 2, unmerged_files: 2, ignored_files: 0, untracked_files: 1, recovery_protected: false, ...binding },
  actions: actions({ create: { allowed: false, reason: 'workspace_exists' }, resume: { allowed: false, reason: 'already_selected' }, switch_shared: { allowed: true }, merge: { allowed: true }, branch: { allowed: true }, discard: { allowed: true } }), ...extra });
const finishPreview = (body, extra = {}) => ({ preview_id: 'wop_1', expires_at: '2026-12-17T00:05:00Z', action: body.action, branch_name: body.branch_name || '', allowed: true, base_commit: A40, workspace_head: B40, workspace_tree: B40, candidate_commit: C40, target_head: A40, target_branch: 'main',
  changed_files: 2, unmerged_files: 2, untracked_files: 1, untracked_paths: ['new.txt'], ignored_files: 1, ignored_paths: ['dist/out.js'], excluded_files: 0, excluded_paths: null, conflicts: null, manifest_digest: 'sha', requires_second_confirmation: body.action === 'discard', cleanup_allowed: true, recovery_protected: false, ...extra });
const finishReceipt = (body, extra = {}) => ({ operation_id: 'wop_1', state: 'committed', action: body.action, result_commit: C40, workspace_state: 'removed', cleanup_state: 'removed', needs_reverify: body.action === 'merge', ...(body.branch_name ? { branch_name: body.branch_name } : {}), ...extra });

function fixture({ status = sharedStatus(), files = ['dom.js', 'session-workspace.js'], storage = new Map(), lang = 'zh' } = {}) {
  const ctx = context(files);
  const requests = [], notices = [], views = [];
  let project = { id: 'A', root_path: '/work/A' }, conversation = { id: 'c1' }, leave = true, leaveCalls = 0, busy = false, loop = false, language = lang;
  const statuses = new Map([['c1', status]]);
  const h = {
    status: conv => statuses.has(conv) ? (typeof statuses.get(conv) === 'function' ? statuses.get(conv)() : response(statuses.get(conv))) : response(sharedStatus(conv)),
    switch: body => response({ ...managedStatus('c1', { selection_revision: body.expected_selection_revision + 1 }), operation_id: 'wop_s', state: 'committed' }, body.strategy === 'create' ? 201 : 200),
    preview: body => response(finishPreview(body)), finish: body => response(finishReceipt(body)),
    receipt: () => response({ error: 'operation_not_found', code: 'operation_not_found', reason: 'operation_not_found' }, 404),
    reconcile: () => response({ code: 'reconciliation_required' }, 503), setup: () => response({ operation_id: 'wop_x', state: 'committed', action: 'setup', success: true }),
    approve: body => response({ approved: true, script_sha: body.script_sha }), other: () => response({}, 404)
  };
  const api = async (url, options = {}) => {
    const body = options.body ? JSON.parse(JSON.stringify(options.body)) : undefined;
    requests.push({ url, method: options.method || 'GET', body });
    let m;
    if ((m = /^\/api\/conversations\/([^/?]+)\/workspace\?/.exec(url))) return h.status(decodeURIComponent(m[1]));
    if (url.endsWith('/workspace/switch')) return h.switch(body);
    if (url.endsWith('/workspace/finish-preview')) return h.preview(body);
    if (url.endsWith('/workspace/finish')) return h.finish(body);
    if (url.endsWith('/workspace/setup')) return h.setup(body);
    if (url.endsWith('/worktrees/approve-script')) return h.approve(body);
    if (url.startsWith('/api/workspace-operations/')) return url.endsWith('/reconcile') ? h.reconcile(body, url) : h.receipt(url);
    return h.other(url, options);
  };
  const store = { getItem: k => storage.has(k) ? storage.get(k) : null, setItem: (k, v) => storage.set(k, String(v)), removeItem: k => storage.delete(k) };
  const options = { api, project: () => project, conversation: () => conversation, conversationView: () => true, language: () => language,
    notice: (text, error) => notices.push([String(text), !!error]), canLeave: () => { leaveCalls++; return leave; }, busy: () => busy, loopActive: () => loop,
    onViewChange: view => views.push(view.key), onChange: () => {}, storage: store, openPicker: () => notices.push(['picker', false]) };
  const ws = new ctx.window.BotsTeamSessionWorkspace(options);
  return { ctx, ws, api, requests, notices, views, storage, statuses, h, options,
    posts: suffix => requests.filter(r => r.method === 'POST' && r.url.endsWith(suffix)),
    dialog: () => byClass(ctx.document.body, 'ws-dialog')[0],
    set: v => { if ('project' in v) project = v.project; if ('conversation' in v) conversation = v.conversation; if ('leave' in v) leave = v.leave; if ('busy' in v) busy = v.busy; if ('loop' in v) loop = v.loop; if ('language' in v) language = v.language; },
    leaveCalls: () => leaveCalls };
}
async function ready(f) { f.ws.sync(); await tick(); return f.ws.viewState(); }

test('shared conversations keep the original requests: no selector, no expectation, never blocked', async () => {
  const f = fixture();
  const view = await ready(f);
  assert.equal(view.selector, null); assert.equal(view.blocked, '');
  assert.equal(f.ws.query(), ''); assert.equal(f.ws.expectation(), undefined); assert.equal(f.ws.submitBlock(), '');
  assert.equal(Object.keys(f.ws.body()).length, 0);
  assert.equal(f.ws.summary('c1'), null, 'no sidebar tag for a shared conversation');
  assert.equal(f.views.length, 0, 'the first shared conversation never resets the workbench');
  assert.equal(f.requests.length, 1); assert.equal(f.requests[0].url, '/api/conversations/c1/workspace?project_id=A');
  // An older server without the route: the old shared path, unchanged.
  const old = fixture(); old.statuses.set('c1', () => ({ ok: false, status: 404, json: async () => { throw new Error('not json'); } }));
  const legacy = await ready(old);
  assert.equal(legacy.selector, null); assert.equal(legacy.blocked, ''); assert.equal(old.ws.submitBlock(), '');
});

test('a managed selection gives the selector, cache key, POST expectation and a sidebar tag', async () => {
  const f = fixture({ status: managedStatus() });
  const view = await ready(f);
  assert.deepEqual({ ...view.selector }, { conversation_id: 'c1', binding_id: 'wb_1', generation: 1, selection_revision: 1 });
  assert.equal(f.ws.query(), '&conversation_id=c1&binding_id=wb_1&generation=1&selection_revision=1');
  assert.deepEqual({ ...f.ws.expectation() }, { mode: 'managed_worktree', binding_id: 'wb_1', generation: 1, selection_revision: 1 });
  assert.deepEqual(JSON.parse(f.ws.cacheKey('src/a.js')), ['A', 'c1', 'wb_1', 1, 'src/a.js']);
  const shared = fixture(); await ready(shared);
  assert.notEqual(shared.ws.cacheKey('src/a.js'), f.ws.cacheKey('src/a.js'), 'main folder and separate workspace never share a cache entry');
  assert.equal(f.ws.summary('c1').text, '⑂ 独立'); assert.equal(f.ws.summary('c1').kind, 'isolated');
  assert.deepEqual(f.views, [view.key], 'a managed conversation resets the workbench once');
  f.set({ language: 'en' }); assert.equal(f.ws.summary('c1').text, '⑂ Separate');
});

test('closed, preparing, quarantined and unreadable states block views and sending; nothing falls back to the main folder', async () => {
  const cases = [
    [managedStatus('c1', { mode: 'closed' }, { state: 'removed' }), 'closed', '已移除'],
    [managedStatus('c1', {}, { state: 'preparing' }), 'preparing', '准备中'],
    [managedStatus('c1', { operation_id: 'wop_q' }, { state: 'quarantined' }), 'workspace_quarantined', '待核验']
  ];
  for (const [status, blocked, tag] of cases) {
    const f = fixture({ status });
    const view = await ready(f);
    assert.equal(view.selector, null); assert.equal(view.blocked, blocked);
    assert.ok(f.ws.submitBlock(), `${blocked} blocks a new task`);
    assert.equal(f.ws.summary('c1').text, tag);
  }
  const broken = fixture(); broken.statuses.set('c1', () => response({ error: 'workspace_binding_changed', code: 'workspace_binding_changed' }, 409));
  const view = await ready(broken);
  assert.equal(view.blocked, 'status_unavailable'); assert.match(broken.ws.blockedText(view), /暂停读取文件/);
  assert.equal(broken.ws.submitBlock(), '', 'the server still decides task admission; sending is not blocked by a failed read');
});

test('switching between conversations: a shared → unknown switch waits; a managed → unknown switch resets at once', async () => {
  const f = fixture();
  f.statuses.set('c2', managedStatus('c2'));
  await ready(f);
  let release; f.statuses.set('c3', () => new Promise(resolve => { release = () => resolve(response(sharedStatus('c3'))); }));
  f.set({ conversation: { id: 'c2' } }); f.ws.sync();
  assert.equal(f.views.length, 0, 'still the old shared view while the status loads');
  const pending = f.ws.ready(); await tick();
  assert.equal(f.views.length, 1, 'the managed selection replaced the shared view'); assert.ok((await pending).selector);
  f.set({ conversation: { id: 'c3' } }); f.ws.sync();
  assert.equal(f.views.length, 2, 'leaving a separate workspace resets at once'); assert.match(f.views[1], /^pending:/);
  const waiting = f.ws.ready(); let settled = false; waiting.then(() => { settled = true; });
  await tick(); assert.equal(settled, false, 'reads wait for the selection to be known');
  release(); const view = await waiting;
  assert.equal(view.selector, null); assert.equal(f.views.at(-1), 'legacy:A');
});

test('composer choices: main folder / new / resume with server reasons; unsupported environments say why', async () => {
  const f = fixture({ status: sharedStatus('c1', { supported: false, reason: 'acp_isolation_unsupported', actions: actions({ create: { allowed: false, reason: 'acp_isolation_unsupported' } }) }) });
  await ready(f);
  let section = f.ws.renderChoices();
  const choice = id => all(section).find(n => n.dataset.workspaceChoice === id);
  assert.equal(choice('shared').getAttribute('aria-pressed'), 'true');
  assert.equal(choice('create').disabled, true); assert.match(choice('create').textContent, /ACP 不支持独立工作区/);
  assert.equal(choice('resume'), undefined, 'no previous workspace to resume');
  // SSH projects
  const ssh = fixture({ status: sharedStatus('c1', { supported: false, reason: 'remote_isolation_unsupported', actions: actions({ create: { allowed: false, reason: 'remote_isolation_unsupported' } }) }) });
  await ready(ssh); assert.match(ssh.ws.renderChoices().textContent, /远端（SSH）项目不支持独立工作区/);
  // A retained workspace after switching back to the main folder can be resumed.
  const back = fixture({ status: managedStatus('c1', { mode: 'shared', selection_revision: 2, actions: actions({ create: { allowed: false, reason: 'workspace_exists' }, resume: { allowed: true }, switch_shared: { allowed: false, reason: 'already_shared' } }) }) });
  await ready(back); section = back.ws.renderChoices();
  const resume = all(section).find(n => n.dataset.workspaceChoice === 'resume');
  assert.equal(resume.disabled, false); assert.match(resume.textContent, /继续原独立工作区/);
  assert.match(section.textContent, /原独立工作区仍保留，尚未收尾/);
  assert.equal(all(section).find(n => n.dataset.workspaceChoice === 'create').disabled, true);
  // Only while idle.
  back.set({ busy: true }); section = back.ws.renderChoices();
  assert.equal(all(section).find(n => n.dataset.workspaceChoice === 'resume').disabled, true);
  assert.match(section.textContent, /空闲后再操作/);
  const notIdle = fixture({ status: managedStatus('c1', { idle: false, idle_reason: 'preview_service_running' }) });
  await ready(notIdle); section = notIdle.ws.renderChoices();
  assert.equal(all(section).find(n => n.dataset.workspaceChoice === 'shared').disabled, true);
  assert.match(section.textContent, /预览服务仍在运行/);
  // A new chat has no conversation id yet: no workspace is claimed by project.
  const fresh = fixture(); fresh.set({ conversation: null }); fresh.ws.sync(); await tick();
  assert.match(fresh.ws.renderChoices().textContent, /新会话需要先创建/); assert.equal(fresh.requests.length, 0);
});

test('create: leave guard first, submit blocked while creating, exactly one request, workbench reset afterwards', async () => {
  const f = fixture(); await ready(f);
  f.set({ leave: false });
  assert.equal(await f.ws.switchTo('create'), false); assert.equal(f.posts('/workspace/switch').length, 0, 'cancelled at the leave guard');
  f.set({ leave: true });
  let finish; f.h.switch = body => new Promise(resolve => { finish = () => resolve(response({ ...managedStatus('c1', { selection_revision: 1 }), operation_id: 'wop_s', state: 'committed', copied_includes: [], skipped_includes: [{ path: '.env', reason: 'protected' }] }, 201)); });
  const creating = f.ws.switchTo('create'); await tick();
  assert.match(f.ws.submitBlock(), /正在创建独立工作区/); assert.equal(f.ws.summary('c1').text, '准备中');
  assert.equal(await f.ws.switchTo('create'), false, 'a second click while creating sends nothing');
  const [post] = f.posts('/workspace/switch');
  assert.equal(f.posts('/workspace/switch').length, 1);
  assert.deepEqual({ ...post.body, request_id: 'x' }, { project_id: 'A', expected_selection_revision: 0, request_id: 'x', mode: 'managed_worktree', strategy: 'create', allow_low_disk_space: false });
  finish(); assert.equal(await creating, true);
  assert.equal(f.ws.submitBlock(), ''); assert.ok(f.ws.selector()); assert.match(f.views.at(-1), /^wt:/);
  assert.match(f.notices.at(-1)[0], /独立工作区已创建。1 个 include 文件出于安全原因未复制/);
  assert.equal(f.leaveCalls(), 2);
});

test('507: shows need and available space; only an explicit 仍然创建 sends the override with the server confirmation', async () => {
  const f = fixture(); await ready(f);
  const low = { error: 'insufficient_disk_space', code: 'insufficient_disk_space', reason: 'insufficient_disk_space', details: { available_bytes: 100 * 1024 * 1024, required_bytes: 3 * 1024 * 1024 * 1024, estimated_bytes: 2 * 1024 * 1024 * 1024, can_override: true, volume: 'checkout' }, disk_confirmation: 'confirm-digest' };
  let calls = 0; f.h.switch = body => { calls++; return calls === 1 ? response(low, 507) : response({ ...managedStatus(), operation_id: 'wop_s', state: 'committed' }, 201); };
  await f.ws.switchTo('create');
  const dialog = f.dialog();
  assert.ok(dialog, 'a confirmation, not a silent retry'); assert.equal(calls, 1);
  assert.match(dialog.textContent, /预计需要3\.0 GB/); assert.match(dialog.textContent, /当前可用100\.0 MB/); assert.match(dialog.textContent, /磁盘可用空间可能不足/);
  assert.equal(f.ws.submitBlock(), '', 'nothing is being created while the dialog asks');
  button(dialog, '仍然创建').click(); await tick();
  const sent = f.posts('/workspace/switch');
  assert.equal(sent.length, 2); assert.equal(sent[1].body.allow_low_disk_space, true); assert.equal(sent[1].body.disk_confirmation, 'confirm-digest');
  assert.notEqual(sent[0].body.request_id, sent[1].body.request_id);
  assert.equal(f.ws.leaveCalls === undefined, true);
  // Without can_override there is no way past the warning.
  const g = fixture(); await ready(g);
  g.h.switch = () => response({ ...low, code: 'disk_space_unknown', reason: 'disk_space_unknown', details: { ...low.details, can_override: false } }, 507);
  await g.ws.switchTo('create');
  assert.equal(button(g.dialog(), '仍然创建'), undefined); assert.match(g.dialog().textContent, /当前可用未知/);
});

test('a lost switch reply locks the workspace; checking only reads the receipt and never re-posts', async () => {
  const storage = new Map();
  const f = fixture({ storage }); await ready(f);
  f.h.switch = async () => { throw new Error('network down'); };
  assert.equal(await f.ws.switchTo('create'), false);
  assert.equal(f.posts('/workspace/switch').length, 1);
  assert.match(f.ws.submitBlock(), /操作状态未知/); assert.equal(f.ws.summary('c1').text, '待核验');
  const lock = JSON.parse(storage.get('botsteam_workspace_pending:A:c1'));
  assert.equal(lock.action, 'switch'); assert.ok(lock.request_id);
  await tick();
  assert.ok(storage.has('botsteam_workspace_pending:A:c1'), 'a background read never lifts the lock on "no record"');
  const section = f.ws.renderChoices();
  assert.match(section.textContent, /操作状态未知，请先核实/);
  assert.equal(all(section).find(n => n.dataset.workspaceChoice === 'create').disabled, true, 'no switching until verified');
  button(section, '刷新核实').click(); await tick();
  const reads = f.requests.filter(r => r.url.startsWith('/api/workspace-operations/'));
  assert.equal(reads.at(-1).url, `/api/workspace-operations/by-request/${lock.request_id}`); assert.ok(reads.every(r => r.method === 'GET'));
  assert.equal(f.posts('/workspace/switch').length, 1, 'never resent');
  assert.equal(storage.has('botsteam_workspace_pending:A:c1'), false, 'operation_not_found: it did not run, the lock lifts');
  assert.equal(f.ws.submitBlock(), '');
});

test('merge: preview, one confirmation, one request; committed + retained_protected is a success that keeps the workspace', async () => {
  const f = fixture({ status: managedStatus() }); await ready(f);
  f.h.finish = body => response(finishReceipt(body, { workspace_state: 'retained', cleanup_state: 'retained_protected', reason: 'recovery_points_protected' }));
  assert.equal(f.ws.finish('merge'), true); await tick();
  const dialog = f.dialog();
  assert.deepEqual({ ...f.posts('/workspace/finish-preview')[0].body }, { project_id: 'A', binding_id: 'wb_1', generation: 1, expected_selection_revision: 1, action: 'merge' });
  assert.match(dialog.textContent, /快进方式合入主目录分支「main」/); assert.match(dialog.textContent, /未跟踪文件1/); assert.match(dialog.textContent, /dist\/out\.js/);
  const confirm = button(dialog, '确认合并'); confirm.click(); confirm.click(); await tick();
  await f.ws.execute(f.ws.view);
  const sent = f.posts('/workspace/finish');
  assert.equal(sent.length, 1, 'double click or a re-entry sends one request');
  assert.equal(sent[0].body.preview_id, 'wop_1'); assert.equal(sent[0].body.confirm, true); assert.ok(sent[0].body.request_id);
  const status = byClass(dialog, 'turn-restore-status')[0];
  assert.match(status.textContent, /已合并回主目录/); assert.match(status.textContent, /工作区因恢复保护暂时保留/);
  assert.equal(status.dataset.kind, 'kept'); assert.doesNotMatch(status.textContent, /失败|未知/);
  assert.equal(f.ws.current().unknown, null);
  // Branch with retained_protected says the same, with the real branch name.
  const g = fixture({ status: managedStatus() }); await ready(g);
  g.h.finish = body => response(finishReceipt(body, { cleanup_state: 'retained_protected', workspace_state: 'retained', branch_name: 'feature/real-name' }));
  g.ws.finish('branch'); await tick();
  const input = byClass(g.dialog(), 'ws-branch-input')[0]; input.value = 'feature/x'; button(g.dialog(), '预检').click(); await tick();
  button(g.dialog(), '确认创建分支').click(); await tick();
  assert.match(g.dialog().textContent, /已转为分支（分支「feature\/real-name」/); assert.match(g.dialog().textContent, /工作区因恢复保护暂时保留/);
});

test('merge conflicts list files and offer 转为分支稍后处理; a dirty main folder explains why; neither offers automatic resolution', async () => {
  const f = fixture({ status: managedStatus() }); await ready(f);
  f.h.preview = body => body.action === 'merge' ? response({ error: 'merge_conflict', code: 'merge_conflict', reason: 'merge_conflict', conflicts: ['src/a.js', 'src/b.js'], details: { conflicts: ['src/a.js', 'src/b.js'] } }, 409) : response(finishPreview(body));
  f.ws.finish('merge'); await tick();
  const dialog = f.dialog();
  assert.match(dialog.textContent, /冲突文件 2 个/); assert.match(dialog.textContent, /src\/a\.js/); assert.match(dialog.textContent, /不会自动解决冲突/);
  assert.equal(f.posts('/workspace/finish').length, 0);
  assert.ok(buttons(dialog).every(b => !/解决|resolve/i.test(b.textContent)), 'no auto-resolve button');
  button(dialog, '转为分支稍后处理').click();
  assert.ok(byClass(dialog, 'ws-branch-input')[0], 'the branch form opens in place');
  const dirty = fixture({ status: managedStatus() }); await ready(dirty);
  dirty.h.preview = () => response({ error: 'main_workspace_dirty', code: 'main_workspace_dirty', reason: 'main_workspace_dirty' }, 409);
  dirty.ws.finish('merge'); await tick();
  assert.match(dirty.dialog().textContent, /主目录有未提交的改动/);
  assert.ok(buttons(dirty.dialog()).every(b => !/解决|stash|清理/.test(b.textContent)));
  assert.equal(dirty.posts('/workspace/finish').length, 0);
});

test('branch: names are checked before any request; server rejections keep the form; the receipt shows the real branch', async () => {
  const f = fixture({ status: managedStatus() }); await ready(f);
  f.ws.finish('branch');
  const input = () => byClass(f.dialog(), 'ws-branch-input')[0];
  for (const bad of ['', '-x', 'a..b', 'a b', 'feature/', 'x.lock', 'HEAD', 'a@{1}', 'a~1']) { input().value = bad; button(f.dialog(), '预检').click(); }
  await tick();
  assert.equal(f.posts('/workspace/finish-preview').length, 0, 'invalid names never reach the server');
  assert.match(f.dialog().textContent, /分支名不合法/);
  f.h.preview = body => body.branch_name === 'taken' ? response({ code: 'branch_exists', reason: 'branch_exists' }, 409) : response(finishPreview(body));
  input().value = 'taken'; button(f.dialog(), '预检').click(); await tick();
  assert.match(f.dialog().textContent, /已存在同名分支/); assert.equal(input().value, 'taken');
  input().value = 'feature/login'; button(f.dialog(), '预检').click(); await tick();
  assert.match(f.dialog().textContent, /创建本地分支「feature\/login」/); assert.match(f.dialog().textContent, /主目录不切换、不推送/);
  button(f.dialog(), '确认创建分支').click(); await tick();
  const sent = f.posts('/workspace/finish');
  assert.equal(sent.length, 1); assert.equal(sent[0].body.branch_name, 'feature/login'); assert.equal(sent[0].body.action, 'branch');
  assert.match(f.dialog().textContent, /已转为分支（分支「feature\/login」 → cccccccccc，可在外部 IDE 中看到）/);
  assert.match(f.dialog().textContent, /工作区已移除/);
});

test('discard: second confirmation names unmerged and other lost files, needs the checkbox, and submits once with matching counts', async () => {
  const f = fixture({ status: managedStatus() }); await ready(f);
  f.h.preview = body => response(finishPreview(body, { unmerged_files: 3, untracked_files: 1, ignored_files: 2, excluded_files: 1, excluded_paths: ['staged.txt'] }));
  f.ws.finish('discard'); await tick();
  assert.equal(button(f.dialog(), '确认丢弃'), undefined, 'no one-step discard');
  button(f.dialog(), '继续…').click();
  const text = f.dialog().textContent;
  assert.match(text, /将永久丢失：3 个未合并的净改动文件，以及其他 4 个文件（未跟踪 1、被忽略 2、暂存版本 1）/);
  const go = button(f.dialog(), '丢弃工作区');
  assert.equal(go.disabled, true); go.click(); await tick();
  assert.equal(f.posts('/workspace/finish').length, 0);
  const box = all(f.dialog()).find(n => n.tagName === 'INPUT' && n.type === 'checkbox');
  box.checked = true; box.dispatch('change');
  assert.equal(go.disabled, false);
  go.click(); go.click(); await tick();
  const sent = f.posts('/workspace/finish');
  assert.equal(sent.length, 1);
  assert.deepEqual([sent[0].body.confirm_unmerged_files, sent[0].body.confirm_untracked_files, sent[0].body.confirm_ignored_files, sent[0].body.confirm_excluded_files], [3, 1, 2, 1]);
  assert.match(f.dialog().textContent, /已丢弃工作区。工作区已移除/);
  // Unknown counts are never confirmed as zero.
  const g = fixture({ status: managedStatus() }); await ready(g);
  g.h.preview = body => response(finishPreview(body, { unmerged_files: null }));
  g.ws.finish('discard'); await tick(); button(g.dialog(), '继续…').click();
  assert.match(g.dialog().textContent, /无法确认，不能丢弃/); assert.equal(button(g.dialog(), '丢弃工作区'), undefined);
});

test('Loop running or a non-idle conversation disables finishing; nothing is requested', async () => {
  const f = fixture({ status: managedStatus() }); await ready(f);
  f.set({ loop: true });
  const row = f.ws.finishButtons(new El('div'));
  assert.ok(buttons(row).length === 3 && buttons(row).every(b => b.disabled && /Loop 正在运行/.test(b.title)));
  assert.equal(f.ws.finish('merge'), false); assert.match(f.notices.at(-1)[0], /Loop 正在运行/);
  const host = new El('div'); f.ws.renderReview(host, { id: 'root', project_id: 'A', conversation_id: 'c1' });
  assert.equal(host.hidden, false); assert.match(host.textContent, /收尾入口已禁用/);
  f.set({ loop: false, busy: true }); assert.equal(f.ws.finish('discard'), false);
  const loopConv = fixture({ status: managedStatus() }); await ready(loopConv); loopConv.set({ conversation: { id: 'c1', loop_id: 'loop_1' } });
  assert.equal(loopConv.ws.finishGate('merge'), 'unattended_operation_forbidden');
  assert.equal(f.requests.filter(r => r.method === 'POST').length + loopConv.requests.filter(r => r.method === 'POST').length, 0);
});

test('an unknown finish receipt locks finishing, survives a reload and is only checked with GET', async () => {
  const storage = new Map();
  const f = fixture({ status: managedStatus(), storage }); await ready(f);
  f.h.finish = () => response({ error: 'operation_status_unknown', code: 'operation_status_unknown', reason: 'operation_status_unknown', operation_id: 'wop_1' }, 503);
  f.ws.finish('merge'); await tick(); button(f.dialog(), '确认合并').click(); await tick();
  assert.match(f.dialog().textContent, /操作状态未知，请先核实/);
  assert.equal(byClass(f.dialog(), 'turn-restore-status')[0].dataset.kind, 'unknown');
  assert.ok(button(f.dialog(), '刷新核实')); assert.equal(button(f.dialog(), '确认合并'), undefined, 'no resend button');
  assert.equal(f.ws.finishGate('branch'), 'pending_operation'); assert.match(f.ws.submitBlock(), /操作状态未知/);
  assert.equal(JSON.parse(storage.get('botsteam_workspace_pending:A:c1')).operation_id, 'wop_1');
  // Reload: a new page reads the receipt on its own (GET), never the POST.
  const g = fixture({ status: managedStatus(), storage });
  g.h.receipt = url => response({ operation_id: 'wop_1', state: 'needs_reconciliation', action: 'merge', project_id: 'A' });
  await ready(g); await tick();
  assert.equal(g.requests.find(r => r.url.startsWith('/api/workspace-operations/')).url, '/api/workspace-operations/wop_1');
  assert.equal(g.requests.filter(r => r.method === 'POST').length, 0);
  assert.equal(g.ws.current().unknown.needsReconcile, true);
  const section = g.ws.renderChoices();
  assert.match(section.textContent, /需要对账核实/); assert.ok(button(section, '对账核实…'));
  // Reconcile only on an explicit click, then a committed receipt lifts the lock.
  g.h.reconcile = (body, url) => response({ operation_id: 'wop_1', state: 'committed', action: 'merge', cleanup_state: 'retained', workspace_state: 'retained' });
  button(section, '对账核实…').click(); await tick();
  const rec = g.posts('/reconcile');
  assert.equal(rec.length, 1); assert.deepEqual({ ...rec[0].body }, { project_id: 'A', confirm: true });
  assert.equal(g.posts('/workspace/finish').length, 0);
  assert.equal(storage.has('botsteam_workspace_pending:A:c1'), false); assert.match(g.notices.at(-1)[0], /已合并回主目录/);
});

test('a lost finish reply (no response at all) locks by request ID and checking never repeats the POST', async () => {
  const f = fixture({ status: managedStatus() }); await ready(f);
  f.h.finish = async () => { throw new Error('reset'); };
  f.ws.finish('branch'); byClass(f.dialog(), 'ws-branch-input')[0].value = 'b1'; button(f.dialog(), '预检').click(); await tick();
  button(f.dialog(), '确认创建分支').click(); await tick();
  const requestID = f.posts('/workspace/finish')[0].body.request_id;
  f.h.receipt = url => response({ operation_id: 'wop_1', state: 'committed', action: 'branch', branch_name: 'b1', cleanup_state: 'removed', project_id: 'A' });
  button(f.dialog(), '刷新核实').click(); await tick();
  assert.equal(f.requests.filter(r => r.url.startsWith('/api/workspace-operations/'))[0].url, `/api/workspace-operations/by-request/${requestID}`);
  assert.equal(f.posts('/workspace/finish').length, 1);
  assert.equal(f.ws.current().unknown, null); assert.match(f.notices.at(-1)[0], /已转为分支（分支「b1」/);
});

test('review head and the conversation menu offer the three actions only for this conversation’s separate workspace', async () => {
  const f = fixture({ status: managedStatus() }); await ready(f);
  const host = new El('div');
  f.ws.renderReview(host, { id: 'r1', project_id: 'A', conversation_id: 'c1' });
  assert.equal(host.hidden, false); assert.deepEqual(buttons(host).map(b => b.textContent), ['合并回主目录', '转为分支', '丢弃工作区']);
  f.ws.renderReview(host, { id: 'r2', project_id: 'A', conversation_id: 'other' }); assert.equal(host.hidden, true);
  const shared = fixture(); await ready(shared); shared.ws.renderReview(host, { id: 'r1', project_id: 'A', conversation_id: 'c1' }); assert.equal(host.hidden, true);
  f.ws.openMenu();
  const menu = f.dialog();
  assert.deepEqual(all(menu).filter(n => n.dataset.workspaceFinish).map(n => n.dataset.workspaceFinish), ['merge', 'branch', 'discard']);
  all(menu).find(n => n.dataset.workspaceFinish === 'discard').click(); await tick();
  assert.equal(f.posts('/workspace/finish-preview')[0].body.action, 'discard');
  shared.ws.openMenu(); assert.deepEqual(shared.notices.at(-1), ['picker', false], 'without a workspace the menu opens the location picker');
});

test('setup scripts use the approval card and run only after an explicit approval', async () => {
  const f = fixture({ status: managedStatus('c1', {}, { script_sha: 'f'.repeat(64), script_approved: false }) }); await ready(f);
  const section = f.ws.renderChoices();
  const card = byClass(section, 'approval-card')[0];
  assert.ok(card); assert.match(card.textContent, /不会自动运行/); assert.match(card.textContent, /不在沙箱中/);
  assert.equal(f.requests.filter(r => r.method === 'POST').length, 0, 'nothing runs on render');
  f.ctx.confirm = () => false; button(card, '批准并运行').click(); await tick();
  assert.equal(f.requests.filter(r => r.method === 'POST').length, 0, 'declined');
  f.ctx.confirm = () => true; button(card, '批准并运行').click(); await tick();
  assert.deepEqual(f.requests.filter(r => r.method === 'POST').map(r => r.url), ['/api/projects/A/worktrees/approve-script', '/api/conversations/c1/workspace/setup']);
  const setup = f.posts('/workspace/setup')[0].body;
  assert.equal(setup.script_sha, 'f'.repeat(64)); assert.equal(setup.confirm, true); assert.equal(setup.binding_id, 'wb_1');
  assert.match(f.notices.at(-1)[0], /setup 脚本已运行完成/);
});

test('sidebar rows show ⑂ 独立 / 准备中 / 待核验 / 已移除 without changing row states; the selected tag opens the menu', async () => {
  const f = fixture({ status: managedStatus(), files: ['dom.js', 'session-workspace.js', 'conversations.js'] });
  f.statuses.set('c2', managedStatus('c2', {}, { state: 'preparing' }));
  f.statuses.set('c3', managedStatus('c3', { operation_id: 'wop_q' }, { state: 'quarantined' }));
  f.statuses.set('c4', managedStatus('c4', { mode: 'closed' }, { state: 'removed' }));
  for (const id of ['c1', 'c2', 'c3', 'c4', 'c5']) { f.set({ conversation: { id } }); f.ws.sync(); await tick(); }
  f.set({ conversation: { id: 'c1' } }); f.ws.sync();
  let opened = 0;
  const icon = () => {};
  const rail = new f.ctx.window.BotsTeamConversations({ api: f.api, project: () => ({ id: 'A' }), language: () => 'zh', icon, onSelect() {}, notice() {}, rerender() {},
    workspaceTag: item => f.ws.summary(item.id, item), workspaceMenu: () => { opened++; } });
  rail.scope = 'A'; rail.selected = 'c1';
  rail.list = ['c1', 'c2', 'c3', 'c4', 'c5'].map(id => ({ id, project_id: 'A', title: id, active_count: 0 }));
  const container = new El('div'), live = new Set(['c2']);
  rail.render(container, live, new Set());
  const rows = byClass(container, 'conversation-row');
  const tag = id => byClass(rows.find(r => r.dataset.conversationId === id), 'conversation-workspace-tag')[0];
  assert.equal(tag('c1').textContent, '⑂ 独立'); assert.equal(tag('c1').tagName, 'BUTTON');
  assert.equal(tag('c2').textContent, '准备中'); assert.equal(tag('c2').tagName, 'SPAN');
  assert.equal(tag('c3').textContent, '待核验'); assert.equal(tag('c4').textContent, '已移除'); assert.equal(tag('c5'), undefined);
  assert.ok(rows.find(r => r.dataset.conversationId === 'c2')._classes.has('is-running'), 'the running state is unchanged');
  assert.ok(rows.find(r => r.dataset.conversationId === 'c1')._classes.has('is-active'));
  tag('c1').click(); assert.equal(opened, 1);
  // An optional server workspace_summary labels rows this session never read, without a request per row.
  const before = f.requests.length;
  assert.equal(f.ws.summary('c9', { id: 'c9', workspace_summary: { mode: 'managed_worktree', state: 'retained' } }).text, '⑂ 独立');
  assert.equal(f.requests.length, before);
  // Signature includes the tag: a state change rebuilds the rail.
  const signature = container._railSignature;
  f.statuses.set('c2', managedStatus('c2')); f.set({ conversation: { id: 'c2' } }); await f.ws.load(true);
  rail.render(container, live, new Set()); assert.notEqual(container._railSignature, signature);
});

test('file editor: reads carry the selector, turn snapshots use the real root task only, stale responses are dropped', async () => {
  const f = fixture({ status: managedStatus(), files: ['dom.js', 'session-workspace.js', 'file-editor.js'] }); await ready(f);
  const files = [];
  f.h.other = url => { files.push(url); if (url.startsWith('/api/file?')) return response({ content: 'wt', version: 'v1', path: 'a.js' }); if (url.startsWith('/api/diff?')) return response({ status: 'modified', diff: '', baseline: 'turn_snapshot' }); if (url.startsWith('/api/diff/sources')) return response({ is_git: true, has_turn_ref: url.includes('task_id=') }); return response({}); };
  const editor = new f.ctx.window.BotsTeamFileEditor({ api: f.api, project: () => ({ id: 'A' }), language: () => 'zh', translate: k => k, notice: t => f.notices.push([t, true]), workbench: () => null, markdownOptions: () => ({}), viewOnly: true, workspace: () => f.ws, latestTaskID: () => 'root1', scope: () => 'A:project:c1' });
  await editor.open('a.js'); await tick();
  assert.equal(files[0], '/api/file?project_id=A&path=a.js&conversation_id=c1&binding_id=wb_1&generation=1&selection_revision=1');
  await editor.openTurnSnapshot('a.js', 'root9'); await tick();
  const diff = files.find(u => u.startsWith('/api/diff?'));
  assert.match(diff, /source=turn&task_id=root9/); assert.doesNotMatch(diff, /binding_id/, 'history is resolved from the root task, not the current selection');
  const sources = files.filter(u => u.startsWith('/api/diff/sources'));
  assert.ok(sources.some(u => u.includes('binding_id=wb_1') && !u.includes('task_id')), 'current sources use the selector');
  assert.ok(sources.some(u => u.includes('task_id=root9') && !u.includes('binding_id')), 'the turn ref check uses the real root task');
  assert.ok(files.some(u => u === '/api/projects/A/workspace-safety?conversation_id=c1&binding_id=wb_1&generation=1&selection_revision=1'));
  // A response from the old selection never fills the new one.
  editor.workspaceChanged(); files.length = 0;
  let late; f.h.other = url => url.startsWith('/api/file?') ? new Promise(resolve => { late = () => resolve(response({ content: 'OLD', version: 'v0' })); }) : response({});
  const opening = editor.open('b.js'); await tick();
  f.statuses.set('c1', managedStatus('c1', { selection_revision: 2 }, { id: 'wb_2', generation: 2 })); await f.ws.load(true);
  late(); await opening;
  assert.notEqual(editor.path, 'b.js', 'the stale read was discarded');
  // Closed workspace: no current-file read; the turn snapshot (history) is still shown.
  f.statuses.set('c1', managedStatus('c1', { mode: 'closed' }, { state: 'removed' })); await f.ws.load(true);
  files.length = 0; f.h.other = url => { files.push(url); return url.startsWith('/api/diff?') ? response({ status: 'modified', diff: '', baseline: 'turn_snapshot' }) : response({}); };
  await editor.open('c.js'); assert.equal(files.length, 0); assert.match(f.notices.at(-1)[0], /已收尾/);
  await editor.openTurnSnapshot('c.js', 'root9'); await tick();
  assert.ok(!files.some(u => u.startsWith('/api/file?')), 'the main folder file never stands in');
  assert.ok(files.some(u => u.startsWith('/api/diff?') && u.includes('task_id=root9')));
});

test('workbench preview and preview services carry the selector; host file actions refuse a separate workspace', async () => {
  const files = ['dom.js', 'i18n.js', 'vendor/marked.umd.js', 'remote.js', 'memory-labels.js', 'memory-bar.js', 'activity.js', 'markdown-dom.js', 'chat-scroll.js', 'member-history.js', 'file-actions.js', 'preview-kit.js', 'preview-services.js', 'workbench.js', 'session-workspace.js'];
  const f = fixture({ status: managedStatus(), files }); await ready(f);
  const urls = [];
  f.h.other = (url, options) => { urls.push([url, options.body]); return url.startsWith('/api/preview?') ? response({ url: '/preview/wt/A/wb_1/1/1/tok/index.html', path: 'index.html' }) : response({ service: { running: false } }); };
  const wb = new f.ctx.window.BotsTeamWorkbench({ api: f.api, project: () => ({ id: 'A', root_path: '/work/A' }), language: () => 'zh', notice: (t, e) => f.notices.push([t, !!e]), openFile: async () => {}, refreshFiles: () => {}, workspace: () => f.ws });
  await wb.previewFile('index.html');
  assert.equal(urls[0][0], '/api/preview?project_id=A&path=index.html&conversation_id=c1&binding_id=wb_1&generation=1&selection_revision=1');
  assert.equal(wb.previewPath, 'index.html');
  wb.workspaceChanged();
  assert.equal(wb.previewPath, '', 'a local preview of the old workspace is cleared'); assert.equal(wb.filesLoaded, false);
  assert.equal(wb.hostFileBlocked(), true); assert.match(f.notices.at(-1)[0], /桌面端尚未传递工作区选择/);
  const services = new f.ctx.window.BotsTeamPreviewServices({ api: f.api, project: () => ({ id: 'A' }), workspace: () => f.ws, isRemote: () => false, text: (zh) => zh, files: () => null, navigate() {}, notice() {} });
  await services.refresh(); await tick();
  assert.ok(urls.some(([u]) => u === '/api/preview-services?project_id=A&conversation_id=c1&binding_id=wb_1&generation=1&selection_revision=1'));
  // Stale preview responses after a selection change are dropped.
  let finish; f.h.other = url => new Promise(resolve => { finish = () => resolve(response({ url: '/preview/wt/A/wb_1/1/1/tok/old.html', path: 'old.html' })); });
  const pending = wb.previewFile('old.html'); await tick();
  f.statuses.set('c1', managedStatus('c1', { selection_revision: 2 })); await f.ws.load(true);
  finish(); await pending;
  assert.notEqual(wb.previewPath, 'old.html');
  // Closed: no preview request at all.
  f.statuses.set('c1', managedStatus('c1', { mode: 'closed' }, { state: 'removed' })); await f.ws.load(true);
  urls.length = 0; f.h.other = (url, options) => { urls.push([url]); return response({}); };
  await wb.previewFile('index.html'); assert.equal(urls.length, 0); assert.match(f.notices.at(-1)[0], /已收尾/);
  // Shared conversations: the original preview request, byte for byte.
  const shared = fixture({ files }); await ready(shared);
  const sharedURLs = []; shared.h.other = url => { sharedURLs.push(url); return response({ url: '/preview/A/tok/index.html', path: 'index.html' }); };
  const wb2 = new shared.ctx.window.BotsTeamWorkbench({ api: shared.api, project: () => ({ id: 'A', root_path: '/work/A' }), language: () => 'zh', notice() {}, openFile: async () => {}, refreshFiles: () => {}, workspace: () => shared.ws });
  await wb2.previewFile('index.html'); assert.deepEqual(sharedURLs, ['/api/preview?project_id=A&path=index.html']); assert.equal(wb2.hostFileBlocked(), false);
});

test('reason texts: every new workspace error code is explained in both languages', () => {
  const ctx = context(['dom.js', 'session-workspace.js']);
  const { REASONS, reasonText } = ctx.window.BotsTeamSessionWorkspaceInternals;
  const go = fs.readdirSync(path.join(__dirname, '../internal/api')).filter(n => /^workspace.*\.go$/.test(n) && !n.endsWith('_test.go')).map(n => fs.readFileSync(path.join(__dirname, '../internal/api', n), 'utf8')).join('\n');
  const codes = new Set();
  for (const m of go.matchAll(/workspaceError\(w, "([a-z_]+)"/g)) codes.add(m[1]);
  for (const m of go.matchAll(/case "([a-z_", ]+)":/g)) for (const c of m[1].split(/",\s*"/)) if (/^[a-z_]+$/.test(c)) codes.add(c);
  for (const m of go.matchAll(/(?:why|reason|idleReason|unsupported) = "([a-z_]+)"/g)) codes.add(m[1]);
  for (const c of ['merge', 'branch', 'discard', 'switch', 'finish', 'finish-preview', 'setup', 'create', 'resume', 'switch_shared', 'shared', 'managed_worktree', 'invalid_request']) codes.delete(c);
  assert.ok(codes.size >= 30, `found ${codes.size} codes`);
  for (const code of codes) {
    assert.ok(REASONS[code], `missing explanation for ${code}`);
    assert.match(reasonText(code, false), /[\u4e00-\u9fff]/); assert.doesNotMatch(reasonText(code, false), /原因码/);
    assert.ok(reasonText(code, true).length > 10);
  }
});

test('wiring: app sends the expectation, waits for the selection before listing files and keeps restore driven by capabilities', () => {
  const app = fs.readFileSync(path.join(WEB, 'app.js'), 'utf8'), html = fs.readFileSync(path.join(WEB, 'index.html'), 'utf8');
  assert.ok(html.indexOf('session-workspace.js') > 0 && html.indexOf('session-workspace.js') < html.indexOf('src="app.js"'));
  assert.match(html, /session-workspace\.css/);
  assert.match(app, /if \(window\.BotsTeamSessionWorkspace\) sessionWorkspace = new window\.BotsTeamSessionWorkspace/);
  assert.match(app, /\.\.\.\(botSubmission \|\| !workspaceSnapshot\?\.expectation \? \{\} : \{workspace_expectation: workspaceSnapshot\.expectation\}\)/);
  assert.match(app, /const view = sessionWorkspace \? await sessionWorkspace\.ready\(\) : null;/);
  assert.match(app, /btn\.disabled = loop \|\| !!workspaceBlock/);
  assert.match(app, /const refusal = remote \? "" : hostFileRefusal\(\);/);
  // Whole-turn undo stays a pure function of the server's restore-capabilities.
  const restore = fs.readFileSync(path.join(WEB, 'turn-restore.js'), 'utf8'), review = fs.readFileSync(path.join(WEB, 'turn-review.js'), 'utf8');
  assert.doesNotMatch(restore, /SessionWorkspace|⑂|\bmanaged_worktree\b|workspace_summary/);
  const head = review.slice(review.indexOf('    renderRestore('), review.indexOf('\n    }', review.indexOf('    renderRestore(')));
  assert.ok(head.length > 0); assert.doesNotMatch(head, /workspace\(\)|SessionWorkspace|isolated/);
  assert.match(review, /whole\.disabled = !caps \|\| !caps\.whole_turn\.allowed \|\| !!caps\.reason \|\| busy;/);
});

test('turn review: finish controls render in the head; whole-turn undo still follows capabilities even in a separate workspace', async () => {
  const files = ['dom.js', 'remote.js', 'review-comments.js', 'turn-changes.js', 'turn-evidence.js', 'turn-restore.js', 'turn-review.js', 'session-workspace.js'];
  const f = fixture({ status: managedStatus(), files }); await ready(f);
  const dir = { task_id: 'root', project_id: 'A', status: 'completed', running: false, baseline: 'turn_snapshot', reason: 'workspace_changed', files: [] };
  const caps = { task_id: 'root', project_id: 'A', snapshot_state: 'sealed', whole_turn: { allowed: false, reason: 'shared_workspace_read_only_turn_diff' }, files: [] };
  f.h.other = url => url.includes('/review?') ? response(dir) : url.includes('/restore-capabilities?') ? response(caps) : url.includes('/evidence?') ? response({ task_id: 'root', project_id: 'A', observed_commands: [], review_gates: [], browser_checks: [], self_reported: [] }) : response({}, 404);
  const restore = new f.ctx.window.BotsTeamTurnRestore({ api: f.api, language: () => 'zh', project: () => ({ id: 'A' }), notice() {}, turnNumber: () => 1, refresh() {} });
  const comments = new f.ctx.window.BotsTeamReviewComments.ReviewComments({ language: () => 'zh', scope: () => 'A:project:c1', notice: () => {} });
  const container = new El('section'), editorPane = new El('div'); container.appendChild(editorPane); f.ctx.document.body.appendChild(container);
  const host = { mountTurnPane(pane, onClose) { editorPane.after(pane); this.onClose = onClose; return true; }, closeTurn() {} };
  const review = new f.ctx.window.BotsTeamTurnReview({ api: f.api, project: () => ({ id: 'A' }), language: () => 'zh', scope: () => 'A:project:c1', name: id => id, comments: () => comments, evidence: () => null, host: () => host,
    task: id => ({ id, project_id: 'A', conversation_id: 'c1', status: 'completed', title: 't' }), send: async () => ({}), inspect() {}, notice() {}, snapshot() {}, restore: () => restore, running() {}, workspace: () => f.ws });
  review.open('root', 'A'); await tick();
  const pane = byClass(container, 'turn-review')[0];
  const ws = byClass(pane, 'turn-review-workspace')[0];
  assert.equal(ws.hidden, false); assert.deepEqual(buttons(ws).map(b => b.textContent), ['合并回主目录', '转为分支', '丢弃工作区']);
  assert.match(byClass(pane, 'turn-review-baseline')[0].textContent, /不读取主目录的当前文件/);
  const whole = byClass(pane, 'turn-review-restore-turn')[0];
  assert.ok(whole, 'whole-turn undo control present'); assert.equal(whole.disabled, true, 'disabled because the server said so, despite ⑂ 独立');
  f.set({ loop: true }); review.refreshWorkspace();
  assert.ok(buttons(ws).every(b => b.disabled));
});

test('composer: the session section sits above the original folder list, which still switches projects; it re-renders on state changes', async () => {
  const f = fixture({ status: managedStatus(), files: ['dom.js', 'session-workspace.js', 'composer.js'] }); await ready(f);
  f.ctx.window.BotsTeamWorkspace = { root: p => p?.root_path || '', isRemote: () => false };
  const changed = [];
  const composer = new f.ctx.window.BotsTeamComposer({ language: () => 'zh', project: () => ({ id: 'A', root_path: '/work/A' }), projects: () => [{ id: 'A', name: 'A', root_path: '/work/A' }, { id: 'B', name: 'B', root_path: '/work/B' }],
    projectName: p => p.name, view: () => ({ type: 'project', id: 'A' }), changeWorkspace: async id => { changed.push(id); return true; }, addWorkspace() {}, sessionWorkspace: () => f.ws });
  composer.toggle('workspace');
  const body = f.ctx.document.getElementById('composer-popover-body');
  assert.ok(body.children[0]._classes.has('ws-choices'), 'session choices first');
  assert.match(body.children[0].textContent, /独立工作区（当前）/);
  const rows = byClass(body, 'composer-option').filter(n => !n.dataset.workspaceChoice);
  assert.deepEqual(rows.map(r => r.children[0].textContent), ['A', 'B'], 'the original folder rows are kept');
  rows[1].click(); await tick(); assert.deepEqual(changed, ['B']);
  // State change → only the session section is replaced, the search list stays.
  const first = body.children[0], list = byClass(body, 'composer-option-list')[0];
  f.set({ busy: true });
  composer.kind = 'workspace'; f.ctx.window.BotsTeamTargets = { available: () => true };
  composer.sessionSection = first; composer.renderSessionChoices();
  assert.notEqual(body.children[0], first); assert.equal(byClass(body, 'composer-option-list')[0], list);
  assert.equal(all(body.children[0]).find(n => n.dataset.workspaceChoice === 'shared').disabled, true);
});

test('a stream reconnect re-reads the selection and checks a pending lock by receipt only', async () => {
  const storage = new Map([['botsteam_workspace_pending:A:c1', JSON.stringify({ project_id: 'A', operation_id: 'wop_7', action: 'discard' })]]);
  const f = fixture({ status: managedStatus(), storage });
  f.h.receipt = () => response({ operation_id: 'wop_7', state: 'applying', action: 'discard', project_id: 'A' });
  await ready(f);
  assert.ok(f.ws.current().unknown, 'still applying: the lock stays');
  f.h.receipt = () => response({ operation_id: 'wop_7', state: 'committed', action: 'discard', cleanup_state: 'removed', project_id: 'A' });
  f.statuses.set('c1', managedStatus('c1', { mode: 'closed' }, { state: 'removed' }));
  f.ws.reconnected(); await tick();
  assert.equal(f.ws.current().unknown, null); assert.equal(f.ws.viewState().blocked, 'closed');
  assert.match(f.notices.at(-1)[0], /已丢弃工作区/);
  assert.equal(f.requests.filter(r => r.method === 'POST').length, 0);
  assert.equal(f.requests.filter(r => r.url === '/api/workspace-operations/wop_7').length, 2);
});

// ---- P0-3 races (task_452d3c17facf9b2a) and the QA file-list notice (task_c722955d029f0f46) ----

test('P0-3: a status GET in flight before a confirmed switch never writes the old shared selection back', async () => {
  const f = fixture(); await ready(f);
  const late = [];
  f.statuses.set('c1', () => new Promise(resolve => late.push(() => resolve(response(sharedStatus())))));
  f.ws.load(true); await tick(); // an old refresh is in fligh
  let commit; f.h.switch = () => new Promise(resolve => { commit = () => resolve(response({ ...managedStatus(), operation_id: 'wop_s', state: 'committed' }, 201)); });
  const switching = f.ws.switchTo('create'); await tick();
  f.ws.load(true); await tick(); // and one started while the POST was in flight (may read pre-commit state)
  commit(); assert.equal(await switching, true);
  assert.ok(f.ws.selector(), 'confirmed managed selection');
  for (const release of late) release();
  await tick();
  assert.deepEqual({ ...f.ws.selector() }, { conversation_id: 'c1', binding_id: 'wb_1', generation: 1, selection_revision: 1 }, 'late shared replies are dropped');
  assert.ok(f.ws.expectation()); assert.match(f.views.at(-1), /^wt:/);
  // The next read after the switch is honoured again.
  f.statuses.set('c1', managedStatus('c1', { selection_revision: 2 })); await f.ws.load(true);
  assert.equal(f.ws.selector().selection_revision, 2);
});

test('P0-3: finish and setup also invalidate an in-flight status read', async () => {
  const f = fixture({ status: managedStatus('c1', {}, { script_sha: 'e'.repeat(64), script_approved: true }) }); await ready(f);
  let release; f.statuses.set('c1', () => new Promise(resolve => { release = () => resolve(response(managedStatus('c1', { mode: 'shared', selection_revision: 0 }))); }));
  f.ws.load(true); await tick();
  const old = release;
  f.statuses.set('c1', managedStatus('c1', { selection_revision: 1 }, { script_sha: 'e'.repeat(64), script_approved: true }));
  await f.ws.runSetup(); await tick();
  old(); await tick();
  assert.equal(f.ws.current().status.mode, 'managed_worktree', 'the pre-setup reply did not overwrite');
});

test('P0-3: a known separate workspace whose refresh fails blocks sending and keeps the isolation expectation', async () => {
  const f = fixture({ status: managedStatus() }); await ready(f);
  const before = f.ws.snapshot();
  assert.equal(before.block, ''); assert.ok(before.expectation);
  f.statuses.set('c1', () => response({ error: 'workspace_storage_unavailable', code: 'workspace_storage_unavailable' }, 503));
  await f.ws.load(true);
  assert.match(f.ws.submitBlock(), /最新状态读取失败/, 'never sent as a main-folder task');
  assert.deepEqual({ ...f.ws.expectation() }, { mode: 'managed_worktree', binding_id: 'wb_1', generation: 1, selection_revision: 1 }, 'the expectation is not dropped');
  assert.equal(f.ws.matches(before), false, 'a send frozen before the failure is refused');
  f.statuses.set('c1', () => Promise.reject(new Error('offline'))); await f.ws.load(true);
  assert.ok(f.ws.submitBlock(), 'network failure blocks too');
  // A closed (finished) conversation stays blocked as well.
  const closed = fixture({ status: managedStatus('c1', { mode: 'closed' }, { state: 'removed' }) }); await ready(closed);
  closed.statuses.set('c1', () => response({ code: 'workspace_storage_unavailable' }, 503)); await closed.ws.load(true);
  assert.ok(closed.ws.submitBlock());
  // Shared conversations: a failed read leaves sending to the server, as before.
  const shared = fixture(); await ready(shared);
  shared.statuses.set('c1', () => response({ code: 'workspace_storage_unavailable' }, 503)); await shared.ws.load(true);
  assert.equal(shared.ws.submitBlock(), ''); assert.equal(shared.ws.expectation(), undefined);
  const fresh = fixture(); fresh.statuses.set('c1', () => response({ code: 'workspace_storage_unavailable' }, 503)); await ready(fresh);
  assert.equal(fresh.ws.submitBlock(), '', 'a conversation never read as separate is not blocked');
});

test('P0-3: the frozen send snapshot fails after a conversation switch or a selection change, not when a pending shared read resolves', async () => {
  const f = fixture({ status: managedStatus() }); await ready(f);
  let snap = f.ws.snapshot();
  f.set({ conversation: { id: 'c2' } }); f.ws.sync(); await tick();
  assert.equal(f.ws.matches(snap), false, 'conversation switched during attachment preparation');
  f.set({ conversation: { id: 'c1' } }); f.ws.sync(); await tick();
  assert.equal(f.ws.matches(snap), true);
  f.statuses.set('c1', managedStatus('c1', { selection_revision: 3 }, { id: 'wb_2', generation: 2 })); await f.ws.load(true);
  assert.equal(f.ws.matches(snap), false, 'another window switched the workspace');
  f.statuses.set('c1', managedStatus('c1', { mode: 'shared', selection_revision: 4 })); await f.ws.load(true);
  assert.equal(f.ws.matches(snap), false, 'switched back to the main folder elsewhere: the managed send is refused');
  // A brand-new shared read that was pending at send time and resolves shared keeps the send.
  const g = fixture(); let release; g.statuses.set('c1', () => new Promise(resolve => { release = () => resolve(response(sharedStatus())); }));
  g.ws.sync(); snap = g.ws.snapshot(); assert.equal(snap.block, '');
  release(); await tick();
  assert.equal(g.ws.matches(snap), true);
  // Wiring: frozen before the async attachment step, re-checked after it, and the POST uses the frozen expectation.
  const app = fs.readFileSync(path.join(WEB, 'app.js'), 'utf8');
  const start = app.indexOf('  async function submitCurrentTask('), body = app.slice(start, app.indexOf('\n  }\n', start));
  const freeze = body.indexOf('sessionWorkspace?.snapshot()'), prepare = body.indexOf('await chatAttachments.prepareForSend'), recheck = body.indexOf('!workspaceUnchanged()', prepare), post = body.indexOf('apiFetch("/api/tasks"');
  assert.ok(freeze > 0 && freeze < prepare && prepare < recheck && recheck < post, 'freeze → attachments → re-check → POST');
  assert.match(body, /target === dispatchTarget\(\) && replying\?\.id === dispatchEmployee\(target\)\?\.id && dispatchAvailable\(target\) && workspaceUnchanged\(\)/);
  assert.match(body, /workspace_expectation: workspaceSnapshot\.expectation/);
});

test('P0-3: ready() names the conversation it resolved; a switch while waiting returns stale, and pending is never usable', async () => {
  const f = fixture();
  let release; f.statuses.set('c1', () => new Promise(resolve => { release = () => resolve(response(managedStatus())); }));
  f.statuses.set('c2', sharedStatus('c2'));
  f.ws.sync();
  const waiting = f.ws.ready();
  f.set({ conversation: { id: 'c2' } }); f.ws.sync();
  release(); const view = await waiting;
  assert.equal(view.stale, true); assert.equal(view.conversationID, 'c1'); assert.equal(view.projectID, 'A');
  assert.equal(view.selector, null, 'no selector of another conversation leaks out');
  assert.equal(f.ws.unusable(view), 'stale');
  assert.equal(f.ws.unusable({ key: 'pending:A:c1', selector: null, blocked: '', pending: true }), 'status_pending');
  assert.equal(f.ws.unusable({ key: 'legacy:A', selector: null, blocked: '' }), '');
  const now = await f.ws.ready();
  assert.equal(now.conversationID, 'c2'); assert.equal(now.stale, undefined);
});

test('P0-3: every file entry refuses a stale or pending view (editor, diff, preview, preview services)', async () => {
  const files = ['dom.js', 'i18n.js', 'vendor/marked.umd.js', 'remote.js', 'memory-labels.js', 'memory-bar.js', 'activity.js', 'markdown-dom.js', 'chat-scroll.js', 'member-history.js', 'file-actions.js', 'preview-kit.js', 'preview-services.js', 'workbench.js', 'file-editor.js', 'session-workspace.js'];
  const f = fixture({ status: managedStatus(), files }); await ready(f);
  const reads = []; f.h.other = (url, options) => { reads.push(url); return response({ content: 'x', version: 'v', url: '/preview/wt/x', path: 'a', service: {} }); };
  const real = f.ws.ready.bind(f.ws);
  let mode = 'pending';
  f.ws.ready = async () => { const v = await real(); return mode === 'pending' ? { ...v, key: 'pending:A:c1', selector: null, blocked: '', pending: true } : { ...v, stale: true, selector: null }; };
  const editor = new f.ctx.window.BotsTeamFileEditor({ api: f.api, project: () => ({ id: 'A' }), language: () => 'zh', translate: k => k, notice: t => f.notices.push([t, true]), workbench: () => null, markdownOptions: () => ({}), viewOnly: true, workspace: () => f.ws, latestTaskID: () => '', scope: () => 'A:project:c1' });
  const wb = new f.ctx.window.BotsTeamWorkbench({ api: f.api, project: () => ({ id: 'A', root_path: '/work/A' }), language: () => 'zh', notice: (t, e) => f.notices.push([t, !!e]), openFile: async () => {}, refreshFiles: () => {}, workspace: () => f.ws });
  const services = new f.ctx.window.BotsTeamPreviewServices({ api: f.api, project: () => ({ id: 'A' }), workspace: () => f.ws, isRemote: () => false, text: zh => zh, files: () => null, navigate() {}, notice() {} });
  for (const m of ['pending', 'stale']) {
    mode = m; reads.length = 0; const notes = f.notices.length;
    await editor.open('a.js'); await wb.previewFile('index.html'); await services.refresh(); await tick();
    assert.deepEqual(reads, [], `${m}: nothing is read without a resolved selection`);
    if (m === 'pending') assert.ok(f.notices.slice(notes).some(([t]) => /正在确认会话的工作区/.test(t)));
    else assert.equal(f.notices.length, notes, 'stale: silently replaced by the new conversation\'s own read');
  }
  // The diff of an open file is refused the same way; a bound turn snapshot still reads its root task only.
  mode = 'resolved'; f.ws.ready = real; await editor.open('a.js'); await tick();
  f.ws.ready = async () => ({ ...(await real()), key: 'pending:A:c1', selector: null, pending: true });
  reads.length = 0; await editor.loadDiff('a.js'); await tick();
  assert.ok(!reads.some(u => u.startsWith('/api/diff?')), 'pending: no current-workspace diff');
  await editor.openTurnSnapshot('a.js', 'root7'); await tick();
  assert.ok(reads.some(u => u.startsWith('/api/diff?') && u.includes('task_id=root7') && !u.includes('binding_id')));
  assert.ok(!reads.some(u => u.startsWith('/api/file?')), 'the current file is never read for a pending view');
});

test('QA: a later successful file list clears the transient load error it left; a newer notice is kept', async () => {
  const app = fs.readFileSync(path.join(WEB, 'app.js'), 'utf8');
  const source = app.slice(app.indexOf('  let fileListNotice = 0;'), app.indexOf('  function renderFileList('));
  assert.ok(source.includes('async function loadFiles'));
  const make = new Function('handlers', `
    let currentProject = {id:'A'}, currentLang = 'zh', fileListSequence = 0, fileListLoading = 0, noticeVersion = 0, shown = '', rendered = [];
    let mentionFiles = null; // the "@" cache loadFiles writes on a failed read (key = project + chat + workspace view)
    const mentionFileKey = () => JSON.stringify([currentProject.id, 'chat', sessionWorkspace ? sessionWorkspace.viewState().key : 'main']);
    const isDirectoryless = () => false, t = k => k === 'filesLoadError' ? '无法加载文件：' : k, sessionWorkspace = handlers.ws;
    const window = {BotsTeamWorkspace:{isRemote:()=>false}, BotsTeamSessionWorkspace:{query:()=>''}}, document = {querySelector:()=>null};
    const workspaceMissing = null, sshRecover = () => null;
    function showNotice(message) { noticeVersion++; shown = message; return noticeVersion; }
    const renderFileList = files => rendered.push(files);
    const apiFetch = url => handlers.api(url);
    ${source}
    return {loadFiles, notice: () => shown, other: message => showNotice(message), rendered: () => rendered};
  `);
  const queue = [];
  const api = () => Promise.resolve(queue.shift());
  const h = make({ api, ws: null });
  queue.push(response({ error: 'workspace_binding_changed' }, 400)); await h.loadFiles();
  assert.equal(h.notice(), '无法加载文件：workspace_binding_changed');
  queue.push(response(['a.txt'])); await h.loadFiles();
  assert.equal(h.notice(), '', 'the 200 clears the stale error');
  queue.push(response({ error: 'boom' }, 400)); await h.loadFiles();
  h.other('别的提示');
  queue.push(response(['a.txt'])); await h.loadFiles();
  assert.equal(h.notice(), '别的提示', 'a newer, unrelated notice is not cleared');
  // A stale workspace view re-lists for the conversation now shown instead of listing for the old one.
  let calls = 0;
  const views = [{ key: 'stale:A:c1', selector: null, blocked: '', stale: true, projectID: 'A', conversationID: 'c1' }, { key: 'legacy:A', selector: null, blocked: '', projectID: 'A', conversationID: 'c2' }];
  // The chat now shown is c2 (shared folder); c1's answer arrived stale.
  const ws = { ready: async () => views[Math.min(calls++, 1)], unusable: v => v.stale ? 'stale' : v.pending ? 'status_pending' : v.blocked || '', reason: c => c,
    viewState: () => views[1], token: () => `${views[1].key}#1` };
  const g = make({ api, ws }); queue.length = 0; queue.push(response(['b.txt']));
  await g.loadFiles();
  assert.equal(calls, 2); assert.deepEqual(g.rendered().map(x => [...x]), [['b.txt']]);
});
