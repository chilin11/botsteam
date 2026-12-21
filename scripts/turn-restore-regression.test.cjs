'use strict';
// 安全还原 (P0-3): restore entries inside 本轮审阅, the confirmation with a
// "current → before this turn" diff and recovery-point notice, exactly one
// request per confirmation, the unknown-outcome lock (never retried), the
// timeline system row with one-click recovery, plain reason texts for every
// server code, and reverse patches for projects that cannot restore.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const vm = require('node:vm');
const { execFileSync } = require('node:child_process');

class El {
  constructor(tag = 'div') {
    this.tagName = String(tag).toUpperCase(); this.children = []; this.parentNode = null; this.dataset = {}; this.style = {}; this.attributes = {}; this.listeners = {};
    this._text = ''; this.hidden = false; this.disabled = false; this.checked = false; this.value = ''; this.title = ''; this.width = 900; this._classes = new Set();
    const self = this;
    this.classList = { add: (...c) => c.forEach(x => self._classes.add(x)), remove: (...c) => c.forEach(x => self._classes.delete(x)), contains: c => self._classes.has(c),
      toggle: (c, on) => { const v = on === undefined ? !self._classes.has(c) : !!on; if (v) self._classes.add(c); else self._classes.delete(c); return v; } };
  }
  get className() { return [...this._classes].join(' '); }
  set className(v) { this._classes = new Set(String(v || '').split(/\s+/).filter(Boolean)); }
  set textContent(v) { this._text = String(v); for (const c of this.children) c.parentNode = null; this.children = []; }
  get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
  get isConnected() { let n = this; while (n.parentNode) n = n.parentNode; return n.tagName === 'BODY' || n.tagName === 'SECTION'; }
  detach(c) { const i = this.children.indexOf(c); if (i >= 0) this.children.splice(i, 1); c.parentNode = null; }
  appendChild(c) { c.parentNode?.detach(c); c.parentNode = this; this.children.push(c); return c; }
  append(...cs) { cs.forEach(c => this.appendChild(c)); }
  prepend(c) { c.parentNode?.detach(c); c.parentNode = this; this.children.unshift(c); }
  insertBefore(c, ref) { c.parentNode?.detach(c); const i = ref ? this.children.indexOf(ref) : -1; c.parentNode = this; this.children.splice(i < 0 ? this.children.length : i, 0, c); return c; }
  replaceChildren(...cs) { this._text = ''; for (const c of this.children) c.parentNode = null; this.children = []; this.append(...cs); }
  after(c) { const p = this.parentNode; if (!p) return; c.parentNode?.detach(c); c.parentNode = p; p.children.splice(p.children.indexOf(this) + 1, 0, c); }
  remove() { this.parentNode?.detach(this); }
  setAttribute(k, v) { this.attributes[k] = String(v); } getAttribute(k) { return this.attributes[k] ?? null; }
  addEventListener(k, fn) { (this.listeners[k] ||= []).push(fn); }
  dispatch(k, extra = {}) { const ev = { preventDefault() { ev.prevented = true; }, stopPropagation() {}, ...extra }; for (const fn of this.listeners[k] || []) fn(ev); if (k === 'click' && this.onclick) this.onclick(ev); return ev; }
  click(extra) { if (!this.disabled) this.dispatch('click', extra); }
  getBoundingClientRect() { return { width: this.width, top: 0, bottom: 0 }; }
  scrollIntoView() {} focus() {} select() {}
  querySelector() { return null; }
}
const all = el => el.children.flatMap(c => [c, ...all(c)]);
const byClass = (el, cls) => all(el).filter(c => c._classes?.has(cls));
const button = (el, text) => all(el).find(c => c.tagName === 'BUTTON' && c.textContent === text);
const tick = async (n = 10) => { for (let i = 0; i < n; i++) await new Promise(resolve => setImmediate(resolve)); };
const response = (body, status = 200) => ({ ok: status < 400, status, json: async () => body });

function context() {
  const ids = new Map(), timers = [], body = new El('body');
  const document = { body, createElement: tag => new El(tag), getElementById: id => { if (!ids.has(id)) ids.set(id, new El()); return ids.get(id); }, querySelectorAll: () => [] };
  const ctx = { window: {}, document, navigator: {}, confirm: () => true, console, Uint8Array, Date, Math,
    setTimeout: (fn, ms) => { timers.push({ fn, ms }); return timers.length; }, clearTimeout: id => { if (timers[id - 1]) timers[id - 1].fn = null; } };
  vm.createContext(ctx);
  for (const file of ['dom.js', 'remote.js', 'review-comments.js', 'turn-changes.js', 'turn-evidence.js', 'turn-restore.js', 'turn-review.js', 'messages.js'])
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'), ctx, { filename: file });
  ctx.run = () => { const pending = timers.filter(t => t.fn); timers.length = 0; for (const t of pending) t.fn(); return pending.length; };
  return ctx;
}

const author = (task_id, employee_id) => ({ task_id, employee_id, status: 'completed', source: 'tool_event' });
const fileSummary = (p, extra = {}) => ({ path: p, status: 'modified', baseline: 'turn_snapshot', additions: 1, deletions: 1, stats_known: true, truncated: false, binary: false, multiple_authors: false, has_running: false, has_unfinished: false, authors: [author('m1', 'fe')], ...extra });
const directory = (extra = {}) => ({ task_id: 'root', project_id: 'A', status: 'completed', running: false, baseline: 'turn_snapshot', incomplete: false, shell_untracked: false,
  files: [fileSummary('src/app.js'), fileSummary('docs/readme.md'), fileSummary('big.json')], ...extra });
const detail = (p, extra = {}) => ({ task_id: 'root', project_id: 'A', path: p, status: 'modified', baseline: 'turn_snapshot', diff: '', additions: 0, deletions: 0, drifted: false, operations: [], omitted_earlier: false, ...extra });
const DETAILS = {
  'src/app.js': detail('src/app.js', { diff: '@@ -1,3 +1,3 @@\n const a = 1;\n-const b = 2;\n+const b = 3;\n end();\n', additions: 1, deletions: 1 }),
  'docs/readme.md': detail('docs/readme.md', { drifted: true, diff: '@@ -1,1 +1,1 @@\n-# Old\n+# New\n', additions: 1, deletions: 1 }),
  'big.json': detail('big.json', { diff: '@@ -1,1 +1,1 @@\n-1\n+2\n' })
};
const file = (p, extra = {}) => ({ path: p, allowed: true, action: 'replace', mode: 420, current_exists: true, target_exists: true, current_sha256: 'c', target_sha256: 't', ...extra });
const caps = (extra = {}) => ({ task_id: 'root', project_id: 'A', snapshot_state: 'sealed', whole_turn: { allowed: false, reason: 'shared_workspace_read_only_turn_diff' },
  files: [file('src/app.js'), file('docs/readme.md', { allowed: false, reason: 'file_modified_after_turn' })], ...extra });
const preview = body => ({ task_id: 'root', project_id: 'A', scope: body.recovery_id ? 'file' : body.scope, preview_id: body.recovery_id ? 'rp_undo_preview' : 'rp_1', recovery_id: body.recovery_id || '', expires_in: 300,
  files: [file('src/app.js')], diffs: [{ path: 'src/app.js', baseline: body.recovery_id ? 'current_to_recovery' : 'current_to_before', status: 'modified', diff: '@@ -1,3 +1,3 @@\n const a = 1;\n-const b = 3;\n+const b = 2;\n end();\n', additions: 1, deletions: 1 }] });
const receipt = (body, extra = {}) => ({ operation_id: body.recovery_id ? 'rp_2' : 'rp_1', request_id: body.request_id, project_id: 'A', task_id: 'root', state: 'committed', applied: 1, scope: 'file', paths: ['src/app.js'],
  recovery_id: body.recovery_id ? 'rp_2' : 'rp_1', ...(body.recovery_id ? { undo_of: body.recovery_id } : {}), evidence_invalidated: true, ...extra });

const report = (operation = 'rp_9', id = 'rc_1') => ({ operation_id: operation, task_id: 'root', project_id: 'A', state: 'needs_reconciliation', reconciliation_id: id, released: false, expires_in: 300, files: [
  { path: 'src/app.js', status: 'applied', original_sha256: 'o', target_sha256: 't', current_sha256: 't', original_exists: true, target_exists: true, current_exists: true, current_mode: 420, preserved_object: 'obj1', preserved_sha256: 'o' },
  { path: 'src/b.js', status: 'not_applied', original_sha256: 'o', target_sha256: 't', current_sha256: 'o', original_exists: true, target_exists: true, current_exists: true, current_mode: 420 },
  { path: 'src/c.js', status: 'externally_modified', original_sha256: 'o', target_sha256: 't', current_sha256: 'x', original_exists: true, target_exists: true, current_exists: true, current_mode: 420 }] });
function fixture({ capabilities = caps(), dir = directory(), lang = 'zh', withEvidence = false } = {}) {
  const ctx = context(), requests = [], notices = [], snapshots = [], running = [], copies = [];
  let language = lang, capsImpl = () => response(typeof capabilities === 'function' ? capabilities() : capabilities), previewImpl = body => response(preview(body));
  let directoryImpl = () => response(dir);
  let evidenceImpl = () => response({ task_id: 'root', project_id: 'A', observed_commands: [], review_gates: [], browser_checks: [], self_reported: [] });
  let execImpl = body => response(receipt(body)), statusImpl = () => response({ error: 'operation_not_found', reason: 'operation_not_found' }, 404), refreshes = 0;
  let reconcileImpl = (body, url) => response(body.confirm ? { operation_id: url.split('/')[3], task_id: 'root', project_id: 'A', state: 'reconciled', reconciliation_id: body.reconciliation_id, released: true, files: [], expires_in: 300 } : report(url.split('/')[3]));
  const tasks = new Map([['root', { id: 'root', title: '订单页', status: 'completed' }]]);
  const api = async (url, options = {}) => {
    const body = options.body ? JSON.parse(JSON.stringify(options.body)) : undefined;
    requests.push({ url, method: options.method || 'GET', body });
    if (url.includes('/review/file?')) { const p = new URL(url, 'http://x').searchParams.get('path'); return DETAILS[p] ? response(DETAILS[p]) : response({ error: 'missing' }, 404); }
    if (url.includes('/review?')) return directoryImpl();
    if (url.includes('/evidence?')) return evidenceImpl();
    if (url.includes('/restore-capabilities?')) return capsImpl();
    if (url.endsWith('/restore-preview')) return previewImpl(body);
    if (url.endsWith('/restore') || url.endsWith('/restore/undo')) return execImpl(body, url);
    if (url.endsWith('/reconcile')) return reconcileImpl(body, url);
    if (url.startsWith('/api/restore-operations/')) return statusImpl(url);
    return response({}, 404);
  };
  const comments = new ctx.window.BotsTeamReviewComments.ReviewComments({ language: () => language, scope: () => 'A:project:c1', notice: () => {} });
  const container = new El('section'), editorPane = new El('div'); container.appendChild(editorPane);
  const host = { pane: null, mountTurnPane(pane, onClose) { this.pane = pane; this.onClose = onClose; editorPane.after(pane); return true; }, closeTurn() { this.pane?.remove(); const close = this.onClose; this.pane = null; this.onClose = null; close?.(); } };
  const project = { id: 'A', root_path: '/work/A' };
  const restore = new ctx.window.BotsTeamTurnRestore({ api, language: () => language, project: () => project, notice: (text, error) => notices.push([text, !!error]), turnNumber: id => id === 'root' ? 2 : 0,
    running: () => running.push('restore'), compare: (...args) => snapshots.push(['compare', ...args]), refresh: () => { refreshes++; } });
  const evidenceUI = withEvidence ? new ctx.window.BotsTeamTurnEvidence({ api, project: () => project, scope: () => 'A:project:c1', language: () => language, name: id => id, inspect() {}, restorePending: id => restore.pending(id) }) : null;
  if (evidenceUI) restore.on(id => evidenceUI.restoreChanged(id));
  const review = new ctx.window.BotsTeamTurnReview({ api, project: () => project, language: () => language, scope: () => 'A:project:c1', name: id => ({ fe: '前端' }[id] || id),
    comments: () => comments, evidence: () => evidenceUI, host: () => host, task: id => tasks.get(id), send: async () => ({ mode: 'turn' }), inspect: () => {},
    notice: (text, error) => notices.push([text, !!error]), snapshot: (...args) => snapshots.push(['snapshot', ...args]), restore: () => restore, running: () => running.push('review'),
    copy: async text => { copies.push(text); } });
  return { ctx, review, restore, host, requests, notices, snapshots, running, copies, tasks,
    setReconcile: fn => { reconcileImpl = fn; }, setEvidence: fn => { evidenceImpl = fn; }, setDirectory: fn => { directoryImpl = fn; }, evidenceUI,
    setCaps: v => { capsImpl = typeof v === 'function' ? v : () => response(v); }, setPreview: fn => { previewImpl = fn; }, setExec: fn => { execImpl = fn; }, setStatus: fn => { statusImpl = fn; },
    setLanguage: v => { language = v; }, refreshes: () => refreshes };
}
const pane = f => f.host.pane;
const section = (f, p) => byClass(pane(f), 'turn-review-file').find(s => s.dataset.path === p);
const dialog = f => byClass(f.ctx.document.body, 'turn-restore-dialog')[0];
const posts = (f, suffix) => f.requests.filter(r => r.method === 'POST' && r.url.endsWith(suffix));
async function openReview(f) { f.review.open('root', 'A'); await tick(); }

test('every server reason code has a plain Chinese explanation', () => {
  const sources = fs.readdirSync(path.join(__dirname, '../internal/api')).filter(name => /^restore.*\.go$/.test(name) && !name.endsWith('_test.go')).map(name => fs.readFileSync(path.join(__dirname, '../internal/api', name), 'utf8')).join('\n');
  const codes = new Set();
  for (const pattern of [/deny\("([a-z_]+)"\)/g, /restoreError\(w, "([a-z_]+)"\)/g, /fail\("([a-z_]+)"/g, /Reason(?: =|:) "([a-z_]+)"/g, /return "([a-z_]+)"/g, /reason == "([a-z_]+)"/g])
    for (const match of sources.matchAll(pattern)) codes.add(match[1]);
  assert.ok(codes.size >= 25, `found ${codes.size} reason codes in the restore handlers`);
  const { REASONS, reasonText } = (() => { const ctx = context(); return ctx.window.BotsTeamTurnRestore; })();
  for (const code of codes) {
    assert.ok(REASONS[code], `missing explanation for ${code}`);
    assert.match(reasonText(code, false), /[\u4e00-\u9fff]/, `${code} is explained in Chinese`);
    assert.doesNotMatch(reasonText(code, false), /原因码/, `${code} is not a raw fallback`);
    assert.ok(reasonText(code, true).length > 10, `${code} has English words too`);
  }
  assert.match(reasonText('something_new', false), /原因码：something_new/, 'an unknown code still says what the server said');
  assert.match(reasonText('active_sessions_running', false), /有会话正在运行或排队，结束后再还原/);
  assert.match(reasonText('not_git_repository', false), /非 Git 目录.*复制反向补丁/);
  assert.match(reasonText('file_modified_after_turn', false), /本轮结束后又被修改过，不会覆盖/);
});

test('turn review shows per-file restore and whole-turn undo from capabilities, with reasons in plain words', async () => {
  const f = fixture(); await openReview(f);
  assert.ok(f.requests.some(r => r.url === '/api/tasks/root/restore-capabilities?project_id=A'), 'capabilities are read for the turn');
  const head = byClass(pane(f), 'turn-review-restore')[0];
  const whole = button(head, '撤销本轮全部改动…');
  assert.ok(whole, 'the head offers whole-turn undo'); assert.equal(whole.disabled, true, 'shared main folder: whole-turn undo cannot be sent');
  assert.match(head.textContent, /共享主目录不支持整轮撤销，可逐个还原文件；在独立工作区运行可启用整轮撤销/);
  const app = button(section(f, 'src/app.js'), '还原此文件到本轮之前…');
  assert.equal(app.disabled, false); assert.equal(app.getAttribute('aria-label'), '还原 src/app.js 到本轮之前');
  const readme = section(f, 'docs/readme.md'), blocked = button(readme, '还原此文件到本轮之前…');
  assert.equal(blocked.disabled, true); assert.match(readme.textContent, /该文件在本轮结束后又被修改过，不会覆盖。请先查看差异再决定/);
  button(readme, '查看差异').click();
  assert.deepEqual(f.snapshots[0].slice(0, 3), ['snapshot', 'docs/readme.md', 'root'], 'a conflict shows the difference instead of overwriting');
  const big = section(f, 'big.json');
  assert.equal(button(big, '还原此文件到本轮之前…').disabled, true); assert.match(big.textContent, /不在本轮快照的改动里/);
  whole.click(); assert.equal(posts(f, '/restore-preview').length, 0, 'a disabled entry never sends');
});

test('confirmation shows current → before-turn diff and the recovery point; one click sends exactly one request', async () => {
  const f = fixture(); await openReview(f);
  let release; f.setExec(body => new Promise(resolve => { release = () => resolve(response(receipt(body))); }));
  button(section(f, 'src/app.js'), '还原此文件到本轮之前…').click();
  await tick();
  assert.deepEqual(posts(f, '/restore-preview')[0].body, { project_id: 'A', scope: 'file', path: 'src/app.js' });
  const box = dialog(f);
  assert.equal(box.open, true);
  assert.match(box.textContent, /还原 src\/app\.js 到第 2 轮之前/);
  assert.match(box.textContent, /对比：当前内容 → 本轮之前/);
  assert.match(box.textContent, /确认后将先保存恢复点/); assert.match(box.textContent, /不改对话、任务记录、HEAD 或 Git 暂存区/);
  assert.match(box.textContent, /-const b = 3;/); assert.match(box.textContent, /\+const b = 2;/);
  assert.match(box.textContent, /改回之前的内容 · \+1 −1/); assert.match(box.textContent, /预览 5 分钟内有效/);
  const confirm = button(box, '确认还原');
  confirm.click(); confirm.click(); confirm.dispatch('click');
  await tick();
  const sent = posts(f, '/api/tasks/root/restore');
  assert.equal(sent.length, 1, 'double clicks never produce a second restore');
  assert.equal(sent[0].body.preview_id, 'rp_1'); assert.match(sent[0].body.request_id, /^rs_[a-z0-9]+_[0-9a-f]{24}$/); assert.equal(sent[0].body.project_id, 'A');
  assert.equal(button(section(f, 'src/app.js'), '还原此文件到本轮之前…').disabled, true, 'restore entries wait while the request is in flight');
  release(); await tick();
  assert.equal(dialog(f), undefined, 'the dialog closes after a committed receipt');
  const app = section(f, 'src/app.js');
  assert.match(app.textContent, /已还原到本轮之前/); assert.ok(button(app, '恢复'), 'a restored file offers recovery');
  assert.ok(byClass(pane(f), 'turn-review-entry')[0].textContent.includes('已还原'), 'the directory marks the file restored');
  assert.match(pane(f).textContent, /已还原 1 个文件，可在文件处或时间线「恢复」/);
  assert.ok(f.notices.some(([text]) => /已还原 1 个文件；恢复点已保存/.test(text)));
  assert.equal(f.requests.filter(r => r.url.includes('/restore-capabilities?')).length, 2, 'capabilities are read again after a restore');
  assert.equal(f.refreshes(), 1);
});

test('a lost response locks restore until the user verifies; nothing is retried', async () => {
  for (const lost of [() => { throw new Error('socket closed'); }, () => ({ ok: true, status: 200, json: async () => { throw new SyntaxError('cut'); } }), () => response({ error: 'bad gateway' }, 502), () => response({ error: 'operation_status_unknown', reason: 'operation_status_unknown' }, 409)]) {
    const f = fixture(); await openReview(f);
    f.setExec(lost);
    button(section(f, 'src/app.js'), '还原此文件到本轮之前…').click(); await tick();
    button(dialog(f), '确认还原').click(); await tick();
    assert.match(dialog(f).textContent, /还原状态未知，请先刷新核实。不会自动重试。/);
    assert.equal(byClass(dialog(f), 'turn-restore-confirm')[0].hidden, true, 'no second confirm is offered');
    assert.ok(f.restore.lock('root'));
    for (let i = 0; i < 3; i++) { f.ctx.run(); await tick(); }
    assert.equal(posts(f, '/api/tasks/root/restore').length, 1, 'never retried automatically');
    button(dialog(f), '关闭').click();
    const head = byClass(pane(f), 'turn-review-restore')[0];
    assert.match(head.textContent, /还原状态未知，请先刷新核实。核实前不能再次还原/);
    assert.equal(button(section(f, 'src/app.js'), '还原此文件到本轮之前…').disabled, true, 'locked until verified');
    assert.equal(f.restore.open({ rootID: 'root', projectID: 'A', scope: 'file', path: 'src/app.js' }), false);
    assert.equal(posts(f, '/restore-preview').length, 1, 'a locked turn cannot even start a new preview');
    // Manual check: the server never claimed the request, so restore is free again.
    button(head, '刷新核实').click(); await tick();
    const check = f.requests.filter(r => r.url.startsWith('/api/restore-operations/by-request/'));
    assert.equal(check.length, 1); assert.equal(check[0].method, 'GET');
    assert.equal(check[0].url, `/api/restore-operations/by-request/${posts(f, '/api/tasks/root/restore')[0].body.request_id}`);
    assert.equal(f.restore.lock('root'), null);
    assert.ok(f.notices.some(([text]) => /服务端没有这次还原的记录：请求未执行/.test(text)));
    assert.equal(button(section(f, 'src/app.js'), '还原此文件到本轮之前…').disabled, false);
    assert.equal(posts(f, '/api/tasks/root/restore').length, 1);
  }
});

test('verification finds a committed or still-unconfirmed restore and reports it without resending', async () => {
  const f = fixture(); await openReview(f);
  f.setExec(() => { throw new Error('offline'); });
  button(section(f, 'src/app.js'), '还原此文件到本轮之前…').click(); await tick();
  button(dialog(f), '确认还原').click(); await tick();
  const id = posts(f, '/api/tasks/root/restore')[0].body.request_id;
  f.setStatus(() => response({ operation_id: 'rp_1', request_id: id, project_id: 'A', task_id: 'root', state: 'needs_reconciliation', applied: 1, reason: 'postcondition_unconfirmed', scope: 'file', paths: ['src/app.js'] }));
  let result = await f.restore.verify('root');
  assert.equal(result.locked, true); assert.match(result.message, /实际应用数量待对账核实，需要对账：还原后的核验没有通过/); assert.doesNotMatch(result.message, /已应用/, 'an unconfirmed count is never stated as fact');
  f.setStatus(() => response(receipt({ request_id: id })));
  result = await f.restore.verify('root'); await tick();
  assert.equal(result.locked, false); assert.match(result.message, /已核实：还原已完成/);
  assert.match(section(f, 'src/app.js').textContent, /已还原到本轮之前/);
  assert.equal(posts(f, '/api/tasks/root/restore').length, 1);
});

test('refusals: partial publication stays locked, rejection and CSRF explain and unlock', async () => {
  let f = fixture(); await openReview(f);
  f.setExec(body => response({ ...receipt(body), state: 'needs_reconciliation', applied: 1, reason: 'concurrent_edit_preserved', preserved_path: 'src/.botsteam-restore-x' }, 409));
  button(section(f, 'src/app.js'), '还原此文件到本轮之前…').click(); await tick(); button(dialog(f), '确认还原').click(); await tick();
  assert.match(dialog(f).textContent, /还原状态未知.*实际应用数量待对账核实，需要对账：还原过程中文件被其他程序修改；已保留对方的内容，没有覆盖。.*src\/\.botsteam-restore-x/);
  assert.ok(f.restore.lock('root'));

  f = fixture(); await openReview(f);
  f.setExec(body => response({ ...receipt(body), state: 'rejected', applied: 0, reason: 'file_modified_after_turn' }, 409));
  button(section(f, 'src/app.js'), '还原此文件到本轮之前…').click(); await tick(); button(dialog(f), '确认还原').click(); await tick();
  assert.match(dialog(f).textContent, /未还原：该文件在本轮结束后又被修改过，不会覆盖/); assert.equal(f.restore.lock('root'), null);

  f = fixture(); await openReview(f);
  f.setExec(() => response({ error: 'CSRF token required' }, 403));
  button(section(f, 'src/app.js'), '还原此文件到本轮之前…').click(); await tick(); button(dialog(f), '确认还原').click(); await tick();
  assert.match(dialog(f).textContent, /未还原：登录校验已失效，请求未执行/); assert.equal(f.restore.lock('root'), null);

  f = fixture(); await openReview(f);
  f.setPreview(() => response({ error: 'active_sessions_running', reason: 'active_sessions_running' }, 423));
  button(section(f, 'src/app.js'), '还原此文件到本轮之前…').click(); await tick();
  assert.match(dialog(f).textContent, /有会话正在运行或排队，结束后再还原/);
  assert.equal(button(dialog(f), '确认还原').hidden, true, 'no confirmation without a preview');
  button(dialog(f), '查看运行中会话').click(); assert.deepEqual(f.running, ['restore']);
  assert.equal(posts(f, '/api/tasks/root/restore').length, 0);
});

test('timeline row: restore is a light system row; recovery previews the recovery point and posts one undo', async () => {
  const f = fixture(); await openReview(f);
  const Messages = f.ctx.window.BotsTeamMessageProjection, projection = new Messages();
  const root = { id: 'root', project_id: 'A', title: '订单页', status: 'completed', created_at: '2026-12-17T09:00:00Z' };
  const event = (id, payload) => ({ id, task_id: 'root', run_id: '', type: 'turn_restored', payload: JSON.stringify(payload), created_at: `2026-12-17T10:00:0${id}Z` });
  const first = receipt({ request_id: 'rs_a' });
  projection.ingest({ id: 1, task_id: 'root', run_id: 'r1', type: 'text_delta', payload: 'Done.', created_at: '2026-12-17T09:00:01Z' });
  projection.ingest(event(2, first)); f.restore.record(first);
  let entries = projection.project([root]);
  assert.deepEqual(Array.from(entries, e => e.kind), ['user', 'reply', 'restore'], 'original user message and reply stay; the restore is appended');
  const row = f.restore.row(entries[2]);
  assert.match(row.textContent, /已还原 1 个文件到第 2 轮之前/); assert.equal(row.getAttribute('role'), 'note');
  const recover = byClass(row, 'turn-restore-row-action')[0];
  assert.equal(recover.textContent, '恢复'); assert.equal(recover.disabled, false);
  recover.click(); await tick();
  assert.deepEqual(posts(f, '/restore-preview').at(-1).body, { project_id: 'A', recovery_id: 'rp_1' });
  assert.match(dialog(f).textContent, /恢复还原前的内容/); assert.match(dialog(f).textContent, /当前内容 → 还原前（恢复点）/); assert.match(dialog(f).textContent, /先保存一个新的保护点/);
  const confirmUndo = byClass(dialog(f), 'turn-restore-confirm')[0]; confirmUndo.click(); confirmUndo.dispatch('click'); await tick();
  const undo = posts(f, '/api/tasks/root/restore/undo');
  assert.equal(undo.length, 1); assert.equal(undo[0].body.recovery_id, 'rp_1'); assert.equal(undo[0].body.preview_id, 'rp_undo_preview'); assert.match(undo[0].body.request_id, /^rs_/);
  projection.ingest(event(3, receipt(undo[0].body)));
  entries = projection.project([root]);
  const again = f.restore.row(entries[2], row), second = f.restore.row(entries[3]);
  assert.equal(again, row, 'the row node is reused');
  assert.equal(byClass(row, 'turn-restore-row-action')[0].textContent, '已恢复'); assert.equal(byClass(row, 'turn-restore-row-action')[0].disabled, true);
  assert.match(second.textContent, /已恢复 1 个文件到还原前的内容/); assert.equal(byClass(second, 'turn-restore-row-action')[0].hidden, true, 'a recovery cannot be recovered again');
  assert.doesNotMatch(section(f, 'src/app.js').textContent, /已还原到本轮之前/, 'the review clears the restored mark after recovery');
  assert.ok(button(section(f, 'src/app.js'), '还原此文件到本轮之前…'));
});

test('restore rows never move a turn footer or change which turn is latest in the layout', () => {
  const ctx = context(), Messages = ctx.window.BotsTeamMessageProjection, UI = new ctx.window.BotsTeamConversationUI(), projection = new Messages();
  const a = { id: 'a', project_id: 'A', status: 'completed', created_at: '2026-12-17T09:00:00Z' }, b = { id: 'b', project_id: 'A', status: 'completed', created_at: '2026-12-17T09:10:00Z' };
  projection.ingest({ id: 1, task_id: 'a', run_id: 'ra', type: 'text_delta', payload: 'A', created_at: '2026-12-17T09:00:01Z' });
  projection.ingest({ id: 2, task_id: 'b', run_id: 'rb', type: 'text_delta', payload: 'B', created_at: '2026-12-17T09:10:01Z' });
  projection.ingest({ id: 3, task_id: 'a', run_id: '', type: 'turn_restored', payload: JSON.stringify({ operation_id: 'rp_9', task_id: 'a', project_id: 'A', state: 'committed', paths: ['x'] }), created_at: '2026-12-17T09:20:00Z' });
  projection.ingest({ id: 4, task_id: 'a', run_id: '', type: 'turn_restored', payload: JSON.stringify({ operation_id: 'rp_bad', task_id: 'a', state: 'rejected', paths: ['x'] }), created_at: '2026-12-17T09:21:00Z' });
  const entries = projection.project([a, b]);
  assert.deepEqual(Array.from(entries, e => e.id), ['user:a', 'reply:a:ra', 'user:b', 'reply:b:rb', 'restore:a:rp_9'], 'only committed restores become rows');
  const nodes = entries.map(e => { const n = new El('div'); n.dataset.id = e.id; return n; });
  UI.footer = group => { const n = new El('footer'); n.dataset.id = `footer:${group.id}`; return n; };
  const turns = UI.layout(entries, nodes, [a, b], 'A');
  assert.deepEqual(Array.from(turns, t => t.children.map(c => c.dataset.id)), [['user:a', 'reply:a:ra', 'footer:a'], ['user:b', 'reply:b:rb', 'footer:b'], ['restore:a:rp_9']]);
  const single = projection.project([a]);
  const one = UI.layout(single, single.map(e => { const n = new El('div'); n.dataset.id = e.id; return n; }), [a], 'B');
  assert.deepEqual(one[0].children.map(c => c.dataset.id), ['user:a', 'reply:a:ra', 'footer:a', 'restore:a:rp_9'], 'within one turn the footer stays with the turn and the row follows it');
  const source = fs.readFileSync(path.join(__dirname, '../web/app.js'), 'utf8');
  assert.match(source, /latest:\[\.\.\.entries\]\.reverse\(\)\.find\(entry=>!entry\.task\.parent_id&&entry\.kind!=="restore"\)/, 'a restore row never becomes the latest team turn');
  assert.match(fs.readFileSync(path.join(__dirname, '../web/turn-usage.js'), 'utf8'), /entry\.kind !== "restore"/, 'single-chat footers skip restore rows too');
});

test('whole-turn undo only when the server allows it; running sessions link to Recent', async () => {
  let f = fixture({ capabilities: caps({ whole_turn: { allowed: true } }) }); await openReview(f);
  const whole = button(byClass(pane(f), 'turn-review-restore')[0], '撤销本轮全部改动…');
  assert.equal(whole.disabled, false); whole.click(); await tick();
  assert.deepEqual(posts(f, '/restore-preview')[0].body, { project_id: 'A', scope: 'turn' });
  assert.match(dialog(f).textContent, /撤销第 2 轮全部改动/);

  f = fixture({ capabilities: caps({ reason: 'active_sessions_running', whole_turn: { allowed: false, reason: 'active_sessions_running' }, files: [] }) }); await openReview(f);
  const head = byClass(pane(f), 'turn-review-restore')[0];
  assert.match(head.textContent, /有会话正在运行或排队，结束后再还原/);
  button(head, '查看运行中会话').click(); assert.deepEqual(f.running, ['review']);
  const app = button(section(f, 'src/app.js'), '还原此文件到本轮之前…');
  assert.equal(app.disabled, true); assert.match(app.title, /有会话正在运行/);
  assert.doesNotMatch(section(f, 'src/app.js').textContent, /有会话正在运行/, 'a global reason is explained once in the head');

  f = fixture({ capabilities: () => response({ error: 'boom' }, 500) }); await openReview(f);
  assert.match(byClass(pane(f), 'turn-review-restore')[0].textContent, /无法读取还原条件/);
  assert.equal(button(section(f, 'src/app.js'), '还原此文件到本轮之前…').disabled, true);
});

test('non-Git or SSH projects only offer a reverse patch, built from complete data and never applied here', async () => {
  const f = fixture({ capabilities: caps({ reason: 'not_git_repository', whole_turn: { allowed: false, reason: 'not_git_repository' }, files: [], snapshot_state: 'incomplete' }) }); await openReview(f);
  const head = byClass(pane(f), 'turn-review-restore')[0];
  assert.match(head.textContent, /非 Git 目录没有本轮快照，不支持还原/); assert.match(head.textContent, /复制反向补丁/);
  const app = section(f, 'src/app.js');
  assert.equal(button(app, '还原此文件到本轮之前…'), undefined, 'no restore entry at all');
  button(app, '复制反向补丁…').click();
  const area = byClass(app, 'turn-review-patch-text')[0];
  assert.match(area.value, /^--- a\/src\/app\.js\n\+\+\+ b\/src\/app\.js\n@@ -1,3 \+1,3 @@\n const a = 1;\n-const b = 3;\n\+const b = 2;\n end\(\);\n$/);
  button(app, '复制').click(); await tick();
  assert.deepEqual(f.copies, [area.value]);
  assert.equal(f.requests.filter(r => r.method === 'POST').length, 0, 'nothing is sent to the server');
});

test('reverse patches restore the pre-turn content when applied with git', t => {
  try { execFileSync('git', ['--version'], { stdio: 'ignore' }); } catch { t.skip('git unavailable'); return; }
  const { reversePatch } = context().window.BotsTeamTurnRestore;
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'botsteam-reverse-'));
  const apply = (name, content, patch, zero) => {
    fs.mkdirSync(path.join(dir, path.dirname(name)), { recursive: true });
    if (content !== null) fs.writeFileSync(path.join(dir, name), content);
    fs.writeFileSync(path.join(dir, 'p.diff'), patch);
    execFileSync('git', ['apply', ...(zero ? ['--unidiff-zero'] : []), 'p.diff'], { cwd: dir });
    return fs.existsSync(path.join(dir, name)) ? fs.readFileSync(path.join(dir, name), 'utf8') : null;
  };
  try {
    // Snapshot diff (with context), as the server formats it.
    const snap = reversePatch('a.txt', detail('a.txt', { diff: '@@ -1,3 +1,4 @@\n a\n-b\n+B\n c\n+d\n' }));
    assert.equal(snap.context, true);
    assert.equal(apply('a.txt', 'a\nB\nc\nd\n', snap.text, false), 'a\nb\nc\n');
    // Write records: two writes, undone newest first, zero context.
    const ops = [
      { task_id: 'm1', tool: 'edit', lines: [{ kind: '-', number: 2, text: 'b\n' }, { kind: '+', number: 2, text: 'B\n' }, { kind: '+', number: 5, text: 'e\n' }] },
      { task_id: 'm1', tool: 'edit', lines: [{ kind: '+', number: 1, text: 'x\n' }] }];
    const writes = reversePatch('w.txt', detail('w.txt', { baseline: 'write_patch', operations: ops }));
    assert.equal(writes.context, false);
    assert.equal(apply('w.txt', 'x\na\nB\nc\nd\ne\n', writes.text, true), 'a\nb\nc\nd\n');
    // A file the turn created is removed again.
    const created = reversePatch('n/new.md', detail('n/new.md', { status: 'added', baseline: 'write_patch', operations: [{ created: true, tool: 'write', lines: [{ kind: '+', number: 1, text: '# T\n' }, { kind: '+', number: 2, text: 'Body\n' }] }] }));
    assert.equal(apply('n/new.md', '# T\nBody\n', created.text, true), null);
  } finally { fs.rmSync(dir, { recursive: true, force: true }); }
  // Anything partial is refused rather than guessed.
  for (const partial of [{ omitted_earlier: true, operations: [{ lines: [{ kind: '+', number: 1, text: 'a\n' }] }] }, { operations: [{ reason: 'limit' }] }, { truncated: true }, { binary: true }, { reason: 'private' }, { operations: [] }])
    assert.equal(reversePatch('f', detail('f', { baseline: 'write_patch', ...partial })).error, 'incomplete', JSON.stringify(partial));
  assert.equal(reversePatch('f', null).error, 'unloaded');
});

test('a pending needs_reconciliation offers 对账核实: per-file report, explicit confirmation, one release request, no loop', async () => {
  const f = fixture({ capabilities: caps({ reason: 'restore_in_progress', operation_id: 'rp_9', whole_turn: { allowed: false, reason: 'restore_in_progress' }, files: [] }) }); await openReview(f);
  const head = byClass(pane(f), 'turn-review-restore')[0];
  assert.match(head.textContent, /有一次还原尚未确认完成，项目已暂停新的还原和新任务。请对账核实/);
  assert.equal(button(head, '刷新核实'), undefined, 'not just another status refresh');
  f.setCaps(caps());
  button(head, '对账核实…').click(); await tick();
  const step1 = posts(f, '/reconcile');
  assert.equal(step1.length, 1); assert.equal(step1[0].url, '/api/restore-operations/rp_9/reconcile'); assert.deepEqual(step1[0].body, { project_id: 'A' });
  const box = dialog(f);
  assert.match(box.textContent, /确认只解除封锁，不会写入或重放任何文件/);
  assert.match(box.textContent, /3 个文件：已执行 1 · 未执行 1 · 外部变化 1/);
  const rows = byClass(box, 'turn-restore-file');
  assert.deepEqual(rows.map(r => r.dataset.status), ['applied', 'not_applied', 'externally_modified']);
  assert.match(rows[0].textContent, /src\/app\.js已执行 · 已是还原后的内容被替换的原内容已保存在受保护存储中/);
  assert.match(rows[1].textContent, /未执行 · 仍是还原前的内容/); assert.match(rows[2].textContent, /外部变化 · 与还原前、还原后都不一致，请先人工核实/);
  const confirm = byClass(box, 'turn-reconcile-confirm')[0], check = byClass(box, 'turn-reconcile-check')[0];
  assert.equal(confirm.disabled, true, 'the user must state they checked the files');
  check.checked = true; check.dispatch('change');
  assert.equal(confirm.disabled, false);
  confirm.click(); confirm.dispatch('click'); await tick();
  const step2 = posts(f, '/reconcile').slice(1);
  assert.equal(step2.length, 1, 'one confirmation request'); assert.deepEqual(step2[0].body, { project_id: 'A', reconciliation_id: 'rc_1', confirm: true });
  assert.equal(dialog(f), undefined);
  assert.ok(f.notices.some(([text]) => text === '已对账确认，封锁已解除；没有写入任何文件。'));
  assert.equal(f.requests.filter(r => r.url.includes('/restore-capabilities?')).length, 2, 'capabilities are read again after release');
  assert.doesNotMatch(byClass(pane(f), 'turn-review-restore')[0].textContent, /尚未确认完成/);
  for (let i = 0; i < 3; i++) { f.ctx.run(); await tick(); }
  assert.equal(posts(f, '/reconcile').length, 2, 'nothing repeats by itself');
});

test('reconciliation that changed, failed or went silent keeps the block and only re-checks on request', async () => {
  const f = fixture({ capabilities: caps({ reason: 'restore_in_progress', operation_id: 'rp_9', whole_turn: { allowed: false, reason: 'restore_in_progress' }, files: [] }) }); await openReview(f);
  f.setReconcile((body, url) => body.confirm ? response({ error: 'reconciliation_changed', reason: 'reconciliation_changed' }, 409) : response(report('rp_9', 'rc_1')));
  button(byClass(pane(f), 'turn-review-restore')[0], '对账核实…').click(); await tick();
  const check = () => { const c = byClass(dialog(f), 'turn-reconcile-check')[0]; c.checked = true; c.dispatch('change'); };
  check(); byClass(dialog(f), 'turn-reconcile-confirm')[0].click(); await tick();
  assert.match(dialog(f).textContent, /没有解除封锁：对账报告已过期、被新的报告取代，或现场在核对后又变化了/);
  assert.equal(byClass(dialog(f), 'turn-reconcile-ack')[0].hidden, true, 'the old report cannot be confirmed again');
  assert.equal(byClass(dialog(f), 'turn-reconcile-confirm')[0].disabled, true);
  // Silence on confirmation: unknown, never resent.
  f.setReconcile((body, url) => { if (body.confirm) throw new Error('offline'); return response(report('rp_9', 'rc_2')); });
  button(dialog(f), '重新核对').click(); await tick();
  assert.equal(posts(f, '/reconcile').at(-1).body.reconciliation_id, undefined, 're-check is a fresh read-only report');
  check(); byClass(dialog(f), 'turn-reconcile-confirm')[0].click(); await tick();
  assert.match(dialog(f).textContent, /确认结果未知，封锁可能仍在。请点「重新核对」读取最新现场；不会自动重发确认/);
  const sent = posts(f, '/reconcile').length;
  for (let i = 0; i < 3; i++) { f.ctx.run(); await tick(); }
  assert.equal(posts(f, '/reconcile').length, sent);
  // An unreadable workspace explains itself and keeps the block.
  f.setReconcile(() => response({ error: 'reconciliation_unavailable', reason: 'reconciliation_unavailable' }, 409));
  button(dialog(f), '重新核对').click(); await tick();
  assert.match(dialog(f).textContent, /无法可靠读取工作区现场，暂时不能对账；封锁保持不变/);
  assert.equal(f.requests.filter(r => r.url.includes('/restore-capabilities?')).length, 1, 'the block was never shown as released');
});

test('an unconfirmed restore of this turn can be reconciled from its lock, which then lifts', async () => {
  const f = fixture(); await openReview(f);
  f.setExec(body => response({ ...receipt(body), operation_id: 'rp_5', state: 'needs_reconciliation', applied: 1, reason: 'postcondition_unconfirmed' }, 409));
  button(section(f, 'src/app.js'), '还原此文件到本轮之前…').click(); await tick(); button(dialog(f), '确认还原').click(); await tick();
  assert.equal(f.restore.lock('root').operationID, 'rp_5');
  assert.equal(byClass(dialog(f), 'turn-restore-reconcile')[0].hidden, false, 'the dialog offers reconciliation');
  button(dialog(f), '关闭').click();
  const head = byClass(pane(f), 'turn-review-restore')[0];
  assert.match(head.textContent, /还原状态未知/);
  button(head, '对账核实…').click(); await tick();
  assert.equal(posts(f, '/reconcile')[0].url, '/api/restore-operations/rp_5/reconcile');
  const c = byClass(dialog(f), 'turn-reconcile-check')[0]; c.checked = true; c.dispatch('change');
  byClass(dialog(f), 'turn-reconcile-confirm')[0].click(); await tick();
  assert.equal(f.restore.lock('root'), null, 'the turn is unlocked after the confirmed reconciliation');
  assert.equal(button(section(f, 'src/app.js'), '还原此文件到本轮之前…').disabled, false);
  // Another tab's confirmation arrives as an event and lifts the same lock.
  const g = fixture(); await openReview(g);
  g.setExec(body => response({ ...receipt(body), operation_id: 'rp_6', state: 'needs_reconciliation', applied: 0, reason: 'postcondition_unconfirmed' }, 409));
  button(section(g, 'src/app.js'), '还原此文件到本轮之前…').click(); await tick(); button(dialog(g), '确认还原').click(); await tick();
  assert.equal(g.restore.reconciled({ operation_id: 'rp_6', paths: ['src/app.js'] }, 'root'), true); await tick();
  assert.equal(g.restore.lock('root'), null);
});

// #4: an unconfirmed restore never leaves a current-looking approval behind, and
// an unconfirmed count is never reported as fact.
const gate = (extra = {}) => ({ task_id: 'r1', employee_id: 'rv', status: 'completed', verdict: 'APPROVE', reason: 'Original finding', at: '2026-12-17T10:05:00Z', needs_reverify: false, ...extra });
const ev = (extra = {}) => response({ task_id: 'root', project_id: 'A', needs_reverify: false, observed_commands: [], review_gates: [gate()], browser_checks: [], self_reported: [], ...extra });
test('needs_reconciliation says the applied count awaits reconciliation and at once downgrades the review header approval', async () => {
  for (const outcome of ['reconcile', 'lost']) {
    const f = fixture({ withEvidence: true }); f.setEvidence(() => ev()); await openReview(f);
    const strip = byClass(pane(f), 'turn-review-evidence')[0];
    assert.match(strip.textContent, /审查 通过/);
    const evidenceReads = () => f.requests.filter(r => r.url.includes('/evidence?')).length, before = evidenceReads();
    f.setExec(outcome === 'reconcile' ? body => response({ ...receipt(body), operation_id: 'rp_7', state: 'needs_reconciliation', applied: 0, paths: [], reason: 'postcondition_unconfirmed' }, 409) : () => { throw new Error('socket closed'); });
    button(section(f, 'src/app.js'), '还原此文件到本轮之前…').click(); await tick(); button(dialog(f), '确认还原').click(); await tick();
    if (outcome === 'reconcile') {
      assert.match(dialog(f).textContent, /实际应用数量待对账核实/); assert.doesNotMatch(dialog(f).textContent, /已应用 \d+ 个文件/, 'QA: never "已应用 0 个文件"');
    }
    // The server still returns the old APPROVE (nothing re-read yet): the header must not.
    assert.doesNotMatch(strip.textContent, /审查 通过|审查结论：批准/);
    assert.match(strip.textContent, /审查 历史批准（还原状态待确认）/); assert.match(strip.textContent, /还原状态待确认 · 待核验/);
    assert.match(strip.textContent, /历史结论：批准（还原状态待确认）· 待核验/); assert.match(strip.textContent, /Original finding/, 'the earlier verdict stays visible as history');
    assert.equal(evidenceReads(), before, 'the downgrade itself needs no request');
    button(dialog(f), '关闭').click();
    f.review.renderEvidence(f.review.current);
    assert.doesNotMatch(strip.textContent, /审查 通过/, 'any later render keeps it downgraded while the lock stands');
    if (outcome !== 'reconcile') continue;
    // All files not applied: the release is not described as a restore that happened.
    f.setReconcile((body, url) => body.confirm ? response({ operation_id: 'rp_7', task_id: 'root', project_id: 'A', state: 'reconciled', reconciliation_id: body.reconciliation_id, released: true, files: [], expires_in: 300 })
      : response({ ...report('rp_7'), files: [{ path: 'src/app.js', status: 'not_applied', original_sha256: 'o', target_sha256: 't', current_sha256: 'o', original_exists: true, target_exists: true, current_exists: true, current_mode: 420 }] }));
    f.setEvidence(() => ev({ needs_reverify: true, reverify_reason: 'restore_reconciled', restore_reconciled: true, review_gates: [gate({ needs_reverify: true })] }));
    button(byClass(pane(f), 'turn-review-restore')[0], '对账核实…').click(); await tick();
    assert.match(dialog(f).textContent, /1 个文件：已执行 0 · 未执行 1 · 外部变化 0/);
    const c = byClass(dialog(f), 'turn-reconcile-check')[0]; c.checked = true; c.dispatch('change');
    byClass(dialog(f), 'turn-reconcile-confirm')[0].click(); await tick();
    assert.ok(f.notices.some(([text]) => text === '已对账确认，封锁已解除：没有文件被确认为已还原；本次对账未写入文件。'));
    assert.ok(evidenceReads() > before, 'settling the lock re-reads the evidence');
    assert.match(strip.textContent, /审查 历史批准（对账后待复验） · 还原已对账 · 待复验/);
    assert.doesNotMatch(strip.textContent, /已还原 · 待复验|本轮之后有文件被还原|审查 通过/); assert.match(strip.textContent, /没有文件被确认为已还原/);
  }
});

test('reopening the review with a local unknown-restore lock: evidence answering before the directory never shows the old APPROVE', async () => {
  for (const opened of ['root', 'm1']) {
    const f = fixture({ withEvidence: true }); f.setEvidence(() => ev());
    f.restore.locks.set('root', { requestID: 'rs_lost', projectID: 'A', message: '', operationID: '' }); // reply lost before the pane was closed
    let releaseDirectory; f.setDirectory(() => new Promise(resolve => { releaseDirectory = () => resolve(response(directory())); }));
    f.review.open(opened, 'A'); await tick();
    assert.equal(f.review.current.rootID, '', 'the directory has not answered yet');
    const strip = byClass(pane(f), 'turn-review-evidence')[0];
    assert.match(strip.textContent, /审查 历史批准（还原状态待确认）/, `the evidence reply's own root (${opened}) is checked against the lock`);
    assert.doesNotMatch(strip.textContent, /审查 通过|审查结论：批准/);
    releaseDirectory(); await tick();
    assert.equal(f.review.current.rootID, 'root');
    assert.doesNotMatch(strip.textContent, /审查 通过|审查结论：批准/, 'still downgraded once the root is resolved');
    assert.match(byClass(pane(f), 'turn-review-restore')[0].textContent, /还原状态未知/);
  }
  // Without a root identity at all nothing reads as a current approval either.
  const g = fixture({ withEvidence: true }); g.setEvidence(() => ev({ task_id: '' }));
  let release; g.setDirectory(() => new Promise(resolve => { release = () => resolve(response(directory())); }));
  g.review.open('root', 'A'); await tick();
  const strip = byClass(pane(g), 'turn-review-evidence')[0];
  assert.doesNotMatch(strip.textContent, /审查 通过/); assert.match(strip.textContent, /还原状态待确认/);
  const reads = () => g.requests.filter(r => r.url.includes('/evidence?')).length, before = reads();
  g.setEvidence(() => ev()); release(); await tick();
  assert.equal(reads(), before + 1, 'evidence not tied to the resolved root is read again');
  assert.match(strip.textContent, /审查 通过/, 'no lock on the resolved root: the approval is current');
});

test('a reconciliation with zero matches never claims the restore changed nothing: all externally modified, or mixed', async () => {
  const file = (p, status) => ({ path: p, status, original_sha256: 'o', target_sha256: 't', current_sha256: status === 'not_applied' ? 'o' : 'x', original_exists: true, target_exists: true, current_exists: true, current_mode: 420 });
  for (const [files, summary] of [
    [[file('src/app.js', 'externally_modified'), file('src/b.js', 'externally_modified')], /2 个文件：已执行 0 · 未执行 0 · 外部变化 2/],
    [[file('src/app.js', 'externally_modified'), file('src/b.js', 'not_applied')], /2 个文件：已执行 0 · 未执行 1 · 外部变化 1/]]) {
    const f = fixture({ capabilities: caps({ reason: 'restore_in_progress', operation_id: 'rp_9', whole_turn: { allowed: false, reason: 'restore_in_progress' }, files: [] }) }); await openReview(f);
    f.setReconcile((body, url) => body.confirm ? response({ operation_id: 'rp_9', task_id: 'root', project_id: 'A', state: 'reconciled', reconciliation_id: body.reconciliation_id, released: true, files: [], expires_in: 300 }) : response({ ...report('rp_9'), files }));
    button(byClass(pane(f), 'turn-review-restore')[0], '对账核实…').click(); await tick();
    assert.match(dialog(f).textContent, summary);
    assert.equal(byClass(dialog(f), 'turn-restore-file').filter(r => r.dataset.status === 'externally_modified').length, files.filter(x => x.status === 'externally_modified').length);
    const c = byClass(dialog(f), 'turn-reconcile-check')[0]; c.checked = true; c.dispatch('change');
    byClass(dialog(f), 'turn-reconcile-confirm')[0].click(); await tick();
    const texts = f.notices.map(([text]) => text);
    assert.ok(texts.includes('已对账确认，封锁已解除：没有文件被确认为已还原；本次对账未写入文件。'));
    assert.ok(texts.every(text => !/没有文件被这次还原改动|从未|已还原 \d+ 个文件/.test(text)), 'current matches are not presented as what the restore did');
  }
});

test('a lock lifted before the directory answers re-reads the evidence; the old APPROVE never comes back as current', async () => {
  const reconciledEvidence = () => ev({ needs_reverify: true, reverify_reason: 'restore_reconciled', restore_reconciled: true, review_gates: [gate({ needs_reverify: true })] });
  for (const evidenceFirst of [true, false]) {
    const f = fixture({ withEvidence: true }), replies = [];
    f.restore.locks.set('root', { requestID: 'rs_lost', projectID: 'A', message: '', operationID: 'rp_8' });
    f.setEvidence(() => new Promise(resolve => replies.push(resolve)));
    let releaseDirectory; f.setDirectory(() => new Promise(resolve => { releaseDirectory = () => resolve(response(directory())); }));
    f.review.open('root', 'A'); await tick();
    const strip = byClass(pane(f), 'turn-review-evidence')[0], reads = () => f.requests.filter(r => r.url.includes('/evidence?')).length;
    const notCurrent = when => assert.doesNotMatch(strip.textContent, /审查 通过|审查结论：批准/, when);
    if (evidenceFirst) {
      replies.shift()(ev()); await tick(); // the old APPROVE arrives first: downgraded by the lock
      assert.match(strip.textContent, /审查 历史批准（还原状态待确认）/); notCurrent('downgraded by the lock');
    }
    assert.equal(f.review.current.rootID, '', 'the directory has not answered yet');
    // Another window reconciles: the lock is lifted before this pane knows its root from the directory.
    assert.equal(f.restore.reconciled({ operation_id: 'rp_8', paths: [] }, 'root'), true); await tick();
    assert.equal(f.restore.lock('root'), null);
    notCurrent('after the lock is lifted');
    if (evidenceFirst) assert.equal(reads(), 2, 'the cached reply is read again at once');
    else { replies.shift()(ev()); await tick(); notCurrent('a reply requested before the release is discarded'); assert.equal(reads(), 1, 'root unknown: wait for the directory'); }
    releaseDirectory(); await tick();
    assert.equal(f.review.current.rootID, 'root');
    notCurrent('after the directory answers, before the new evidence');
    assert.equal(reads(), 2, 'exactly one re-read in flight');
    replies.shift()(reconciledEvidence()); await tick();
    assert.match(strip.textContent, /审查 历史批准（对账后待复验） · 还原已对账 · 待复验/);
    notCurrent('the fresh reply describes the reconciliation');
    assert.equal(replies.length, 0);
  }
});
