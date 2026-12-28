'use strict';
// 本轮审阅 + 本轮验证证据条: cross-file review, comment limits and routing,
// honest evidence labels, and the turn-bound snapshot diff (seam 2).
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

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
  get lastChild() { return this.children.at(-1) || null; }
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
  dispatch(k, extra = {}) { const ev = { preventDefault() {}, stopPropagation() {}, ...extra }; for (const fn of this.listeners[k] || []) fn(ev); if (k === 'click' && this.onclick) this.onclick(ev); }
  click(extra) { this.dispatch('click', extra); }
  getBoundingClientRect() { return { width: this.width, top: 0, bottom: 0 }; }
  scrollIntoView() { this.scrolled = (this.scrolled || 0) + 1; }
  focus() {}
  querySelector() { return null; }
}
const all = el => el.children.flatMap(c => [c, ...all(c)]);
const byClass = (el, cls) => all(el).filter(c => c._classes?.has(cls));
const tick = async (n = 8) => { for (let i = 0; i < n; i++) await new Promise(resolve => setImmediate(resolve)); };
const response = (body, status = 200) => ({ ok: status < 400, status, json: async () => body });

function context() {
  const ids = new Map(), timers = [];
  const document = { createElement: tag => new El(tag), getElementById: id => { if (!ids.has(id)) ids.set(id, new El()); return ids.get(id); }, querySelectorAll: () => [] };
  const ctx = { window: {}, document, navigator: {}, confirm: () => true, console,
    setTimeout: (fn, ms) => { timers.push({ fn, ms }); return timers.length; }, clearTimeout: id => { if (timers[id - 1]) timers[id - 1].fn = null; } };
  vm.createContext(ctx);
  for (const file of ['dom.js', 'remote.js', 'review-comments.js', 'turn-changes.js', 'turn-evidence.js', 'turn-review.js', 'file-editor.js', 'member-detail.js'])
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'), ctx, { filename: file });
  ctx.run = () => { const pending = timers.filter(t => t.fn); timers.length = 0; for (const t of pending) t.fn(); return pending.length; };
  ctx.timers = timers;
  return ctx;
}

const author = (task_id, employee_id, status = 'completed') => ({ task_id, employee_id, status, source: 'tool_event' });
const fileSummary = (p, extra = {}) => ({ path: p, status: 'modified', baseline: 'turn_snapshot', additions: 2, deletions: 1, stats_known: true, truncated: false, binary: false, multiple_authors: false, has_running: false, has_unfinished: false, authors: [author('m1', 'fe')], ...extra });
const directory = (extra = {}) => ({ task_id: 'root', project_id: 'A', status: 'completed', running: false, baseline: 'turn_snapshot', incomplete: false, shell_untracked: false, files: [
  fileSummary('src/app.js', { multiple_authors: true, has_unfinished: true, authors: [author('m1', 'fe'), author('m2', 'be', 'failed')] }),
  fileSummary('docs/readme.md', { status: 'added', baseline: 'write_patch', additions: 2, deletions: 0 }),
  fileSummary('big.json', { additions: 3000, deletions: 0, truncated: true, authors: [] })], ...extra });
const detail = (p, extra = {}) => ({ task_id: 'root', project_id: 'A', path: p, status: 'modified', baseline: 'turn_snapshot', diff: '', additions: 0, deletions: 0, drifted: false, operations: [], omitted_earlier: false, ...extra });
const DETAILS = {
  'src/app.js': detail('src/app.js', { diff: '@@ -1,3 +1,4 @@\n const a = 1;\n-const b = 2;\n+const b = 3;\n+const c = 4;\n end();', additions: 2, deletions: 1, drifted: true }),
  'docs/readme.md': detail('docs/readme.md', { status: 'added', baseline: 'write_patch', operations: [{ task_id: 'm1', employee_id: 'fe', tool: 'write', at: '2026-12-17T10:00:00Z', created: true, lines: [{ kind: '+', number: 1, text: '# Title\n' }, { kind: '+', number: 2, text: 'Body\n' }] }] }),
  'big.json': detail('big.json', { truncated: true })
};
const evidence = (extra = {}) => ({ task_id: 'root', project_id: 'A', scope: 'process_status_only_not_test_verdict', truncated: false, needs_reverify: false, observed_commands: [], review_gates: [], browser_checks: [], self_reported: [], ...extra });

function reviewFixture({ dir = directory(), details = DETAILS, ev = evidence(), lang = 'zh', storage } = {}) {
  const ctx = context(), requests = [], notices = [], sends = [], snapshots = [], inspected = [], posts = [];
  let scope = 'A:project:c1', language = lang, sendImpl = async () => ({ mode: 'turn' }), handler = null;
  const tasks = new Map([['root', { id: 'root', title: '订单页', status: 'completed' }]]);
  const api = async (url, init) => {
    requests.push(url); if (init?.method === 'POST') posts.push([url, JSON.parse(JSON.stringify(init.body))]);
    if (handler) { const r = await handler(url, init); if (r) return r; }
    if (url.startsWith('/api/tasks/') && url.includes('/review/file?')) { const p = new URL(url, 'http://x').searchParams.get('path'); return details[p] ? response(details[p]) : response({ error: 'missing' }, 404); }
    if (url.includes('/review?')) return response(typeof dir === 'function' ? dir() : dir);
    if (url.includes('/evidence?')) return response(typeof ev === 'function' ? ev() : ev);
    return response({}, 404);
  };
  const comments = new ctx.window.BotsTeamReviewComments.ReviewComments({ language: () => language, scope: () => scope, notice: (text, error) => notices.push([text, error]) });
  const container = new El('section'), editorPane = new El('div'); container.appendChild(editorPane);
  const host = { pane: null, mountTurnPane(pane, onClose) { this.pane = pane; this.onClose = onClose; editorPane.after(pane); return true; }, closeTurn() { this.pane?.remove(); const close = this.onClose; this.pane = null; this.onClose = null; close?.(); } };
  const project = { id: 'A', root_path: '/work/A' };
  const evidenceUI = new ctx.window.BotsTeamTurnEvidence({ api, project: () => project, scope: () => scope, language: () => language, name: id => ({ fe: '前端', be: '后端', rv: '审查' }[id] || id), inspect: id => inspected.push(id) });
  const review = new ctx.window.BotsTeamTurnReview({ api, project: () => project, language: () => language, scope: () => scope, name: id => ({ fe: '前端', be: '后端' }[id] || id),
    comments: () => comments, evidence: () => evidenceUI, host: () => host, task: id => tasks.get(id), send: id => { sends.push(id); return sendImpl(id); },
    inspect: id => inspected.push(id), notice: (text, error) => notices.push([text, error]), snapshot: (...args) => snapshots.push(args),
    ...(storage !== undefined ? { storage } : {}) });
  return { ctx, review, comments, host, container, requests, notices, sends, snapshots, inspected, tasks, evidenceUI, posts,
    setScope: v => { scope = v; }, setLanguage: v => { language = v; }, setSend: fn => { sendImpl = fn; }, setHandler: fn => { handler = fn; } };
}
const pane = f => f.host.pane;
const sections = f => byClass(pane(f), 'turn-review-file');
const section = (f, p) => sections(f).find(s => s.dataset.path === p);
const lineButtons = el => byClass(el, 'turn-review-line');
const saveComment = (f, text) => { const form = byClass(f.host.pane, 'review-inline-popover')[0]; byClass(form, 'review-popover-input')[0].value = text; form.dispatch('submit'); };

test('review opens in the Files pane with header stats, baseline, author/multi/unfinished flags and session-only viewed note', async () => {
  const f = reviewFixture();
  assert.equal(f.review.open('m1', 'A', { focus: 'src/app.js' }), true);
  assert.ok(byClass(pane(f), 'turn-review-skeleton').length, 'directory skeleton before data');
  await tick();
  assert.equal(f.requests[0], '/api/tasks/m1/review?project_id=A', 'a member task opens its whole turn');
  assert.ok(f.requests.some(url => url.startsWith('/api/tasks/root/review/file?project_id=A&path=src%2Fapp.js')), 'file reads use the resolved root turn');
  const text = pane(f).textContent;
  assert.match(text, /本轮审阅 · 只读/); assert.match(text, /「订单页」/);
  assert.match(text, /3 个文件 · \+3004 −1 · 2 位成员 · 已看 0\/3/);
  assert.match(text, /本轮起点快照 → 本轮结束快照/);
  assert.match(text, /「已看」只在本次会话中保留，切换会话后清除/);
  const entries = byClass(pane(f), 'turn-review-entry');
  assert.deepEqual(entries.map(e => byClass(e, 'turn-review-entry-path')[0].textContent), ['src/app.js', 'docs/readme.md', 'big.json']);
  assert.match(entries[0].textContent, /前端、后端/); assert.match(entries[0].textContent, /多人修改/); assert.match(entries[0].textContent, /含未完成成员/);
  assert.match(entries[2].textContent, /作者未知/);
  assert.ok(byClass(pane(f), 'turn-review-send')[0].disabled, 'nothing to send without comments');
  assert.match(pane(f).textContent, /本轮已结束 · 经协调员发起新一轮修改/);
});

test('every hunk is commentable with keyboard buttons; comments carry path, range, snippet and author hint', async () => {
  const f = reviewFixture(); f.review.open('root', 'A'); await tick();
  const app = section(f, 'src/app.js'), buttons = lineButtons(app);
  assert.equal(buttons.length, 5);
  assert.ok(buttons.every(b => b.tagName === 'BUTTON' && b.type === 'button'));
  assert.equal(buttons[1].getAttribute('aria-label'), '批注 src/app.js 第 2 行（旧行）');
  assert.equal(buttons[2].getAttribute('aria-label'), '批注 src/app.js 第 2 行');
  assert.match(app.textContent, /该文件在本轮之后又被修改/); assert.match(pane(f).textContent, /1 个文件在本轮之后又被修改/);
  buttons[2].click(); buttons[3].click({ shiftKey: true });
  saveComment(f, '改成常量');
  const [item] = f.comments.list();
  assert.equal(item.path, 'src/app.js'); assert.equal(item.startLine, 2); assert.equal(item.endLine, 3); assert.equal(item.snippet, 'const b = 3;\nconst c = 4;');
  assert.equal(item.author, '前端、后端（多人修改）'); assert.equal(item.turn, 'root');
  assert.match(f.comments.formatForPrompt('', f.comments.capture()), /作者提示: 前端、后端（多人修改）/);
  assert.match(pane(f).textContent, /1 条批注/); assert.equal(byClass(pane(f), 'turn-review-send')[0].disabled, false);
  // Write records: each write is its own hunk with its author, tool and time.
  const readme = section(f, 'docs/readme.md');
  assert.match(readme.textContent, /前端 · write · .* · 新建/); assert.match(readme.textContent, /按写入顺序显示当时保留的增删行/);
  lineButtons(readme)[0].click(); saveComment(f, '标题改短');
  assert.equal(f.comments.list()[1].author, '前端'); assert.equal(f.comments.list()[1].side, 'new');
});

test('keyboard users select a range with Shift+Enter from the last chosen line', async () => {
  const f = reviewFixture(); f.review.open('root', 'A'); await tick();
  const buttons = lineButtons(section(f, 'src/app.js'));
  buttons[0].click(); byClass(pane(f), 'review-inline-popover')[0].remove();
  let prevented = false; buttons[4].dispatch('keydown', { key: 'Enter', shiftKey: true, preventDefault() { prevented = true; } });
  assert.equal(prevented, true);
  saveComment(f, 'whole hunk');
  const [item] = f.comments.list();
  assert.equal(item.startLine, 1); assert.equal(item.endLine, 4); assert.match(item.snippet, /^const a = 1;[\s\S]*end\(\);$/);
});

test('send back routes through the app once, keeps every comment on failure and reports the route', async () => {
  const f = reviewFixture(); f.review.open('root', 'A'); await tick();
  lineButtons(section(f, 'src/app.js'))[0].click(); saveComment(f, 'one');
  let fail = true; f.setSend(async () => { if (fail) throw new Error('offline'); f.comments.sent(f.comments.capture()); return { mode: 'steer' }; });
  const send = byClass(pane(f), 'turn-review-send')[0];
  send.click(); send.click(); await tick();
  assert.deepEqual(f.sends, ['root'], 'a double click sends once');
  assert.match(pane(f).textContent, /发送失败，批注已全部保留：offline/); assert.equal(f.comments.list().length, 1);
  fail = false; send.click(); await tick();
  assert.equal(f.comments.list().length, 0); assert.match(pane(f).textContent, /已作为补充发给本轮/); assert.match(pane(f).textContent, /0 条批注/);
  f.tasks.set('root', { id: 'root', status: 'running' }); f.review.renderBar(f.review.current);
  assert.match(pane(f).textContent, /本轮运行中 · 作为补充发给本轮/);
});

test('comment limits block the next comment with a notice instead of truncating', () => {
  const ctx = context(), notices = [];
  const rc = new ctx.window.BotsTeamReviewComments.ReviewComments({ language: () => 'zh', scope: () => 's', notice: (text, error) => notices.push([text, error]) });
  for (let i = 1; i <= 24; i++) assert.ok(rc.add({ path: 'a.js', startLine: i, comment: `c${i}` }));
  assert.equal(rc.add({ path: 'a.js', startLine: 25, comment: 'one too many' }), null);
  assert.equal(rc.list().length, 24); assert.equal(rc.usage().full, true); assert.match(notices.at(-1)[0], /已达上限（24 条或 12000 字符）.*不会自动截断/);
  rc.clear();
  const long = 'x'.repeat(1900), snippet = 'y'.repeat(590);
  let added = 0; while (rc.add({ path: 'big.js', startLine: added + 1, snippet, comment: long })) added++;
  assert.ok(added > 0 && added < 24, 'the character limit binds before the count limit');
  const block = ctx.window.BotsTeamReviewComments.formatCommentsBlock(rc.list(), false);
  assert.ok(block.length <= 12000); assert.doesNotMatch(block, /截断/, 'confirmed comments are never silently cut');
  assert.ok(rc.add({ path: 'k.js', startLine: 1, comment: 'k' }), 'a short comment still fits');
  const last = rc.list().at(-1), before = rc.usage().chars;
  assert.ok(before + 1990 > 12000, 'precondition: growing the last comment would overflow');
  assert.equal(rc.update(last.id, 'z'.repeat(1999)), false); assert.equal(rc.list().at(-1).comment, 'k'); assert.equal(rc.usage().chars, before);
  let heard = 0; const stop = rc.subscribe(() => heard++); rc.remove(rc.list()[0].id); stop(); rc.clear(); assert.equal(heard, 1);
});

test('the review bar and line buttons refuse new comments once the draft is full', async () => {
  const f = reviewFixture(); f.review.open('root', 'A'); await tick();
  for (let i = 1; i <= 24; i++) f.comments.add({ path: 'x.js', startLine: i, comment: `c${i}` });
  assert.match(pane(f).textContent, /24 条批注/); assert.match(pane(f).textContent, /批注已达上限/);
  lineButtons(section(f, 'src/app.js'))[0].click();
  assert.equal(byClass(pane(f), 'review-inline-popover').length, 0); assert.match(f.notices.at(-1)[0], /已达上限/);
});

test('one failing file shows its own retry; oversized, missing records and SSH are explained, never substituted', async () => {
  let fail = true;
  const f = reviewFixture({ details: { ...DETAILS, 'docs/readme.md': detail('docs/readme.md', { baseline: 'write_patch', reason: 'receipts_unavailable' }) } });
  f.setHandler(url => url.includes('path=src%2Fapp.js') && fail ? response({ error: 'disk busy' }, 503) : null);
  f.review.open('root', 'A'); await tick();
  const app = section(f, 'src/app.js');
  assert.match(app.textContent, /该文件读取失败：disk busy/); assert.equal(lineButtons(app).length, 0);
  assert.match(section(f, 'big.json').textContent, /无法逐行展示（上限 512 KiB \/ 2000 处编辑）/); assert.equal(lineButtons(section(f, 'big.json')).length, 0);
  const readme = section(f, 'docs/readme.md');
  assert.match(readme.textContent, /仅终端命令写入或记录已过期，未逐项追踪；不会读取当前文件替代/);
  const switcher = all(readme).find(el => el.textContent === '改看本轮快照对比'); switcher.click();
  assert.equal(f.snapshots[0][0], 'docs/readme.md'); assert.equal(f.snapshots[0][1], 'root'); assert.equal(typeof f.snapshots[0][2], 'function');
  fail = false; all(app).find(el => el.textContent === '重新读取').click(); await tick();
  assert.equal(lineButtons(section(f, 'src/app.js')).length, 5);

  const ssh = reviewFixture({ dir: directory({ baseline: 'write_patch', reason: 'ssh' }), details: { ...DETAILS, 'docs/readme.md': detail('docs/readme.md', { baseline: 'write_patch', reason: 'receipts_unavailable' }) } });
  ssh.review.open('root', 'A'); await tick();
  assert.match(pane(ssh).textContent, /远端项目无本轮快照，只有写入记录/);
  assert.equal(all(section(ssh, 'docs/readme.md')).some(el => el.textContent === '改看本轮快照对比'), false, 'no snapshot switch without a snapshot');
});

test('large directories load in segments of 12 and a focused file beyond the first segment is reachable', async () => {
  const files = Array.from({ length: 30 }, (_, i) => fileSummary(`f${String(i).padStart(2, '0')}.js`));
  const details = Object.fromEntries(files.map(file => [file.path, detail(file.path, { diff: '@@ -1 +1 @@\n-a\n+b' })]));
  const f = reviewFixture({ dir: directory({ files }), details });
  f.review.open('root', 'A'); await tick(20);
  assert.equal(sections(f).length, 12); assert.equal(byClass(pane(f), 'turn-review-entry').length, 12);
  assert.match(pane(f).textContent, /继续加载 12 个文件（还有 18 个）/);
  assert.equal(f.requests.filter(url => url.includes('/review/file?')).length, 12, 'only the visible segment is read');
  byClass(pane(f), 'turn-review-more')[0].click(); await tick(20);
  assert.equal(sections(f).length, 24);
  f.review.focus(f.review.current, 'f27.js'); await tick(20);
  assert.equal(sections(f).length, 30); assert.ok(section(f, 'f27.js').scrolled);
  const focused = reviewFixture({ dir: directory({ files }), details });
  focused.review.open('root', 'A', { focus: 'f20.js' }); await tick(20);
  assert.equal(sections(focused).length, 24); assert.ok(section(focused, 'f20.js').scrolled);
});

test('viewed marks are per conversation and switching conversation clears them', async () => {
  const f = reviewFixture(); f.review.open('root', 'A'); await tick();
  const check = byClass(byClass(pane(f), 'turn-review-entry')[0], 'turn-review-viewed')[0];
  check.checked = true; check.dispatch('change');
  assert.match(pane(f).textContent, /已看 1\/3/); assert.ok(section(f, 'src/app.js')._classes.has('is-viewed'));
  f.host.closeTurn(); assert.equal(f.review.current, null);
  f.review.open('root', 'A'); await tick();
  assert.match(pane(f).textContent, /已看 1\/3/, 'reopening in the same conversation keeps the mark');
  f.host.closeTurn(); f.setScope('A:project:c2'); f.review.open('root', 'A'); await tick();
  assert.match(pane(f).textContent, /已看 0\/3/);
});

test('a running turn polls, appends new files at the end and flags changed ones without redrawing them', async () => {
  let dir = directory({ running: true, status: 'running', baseline: 'write_patch', reason: 'turn_running' });
  const f = reviewFixture({ dir: () => dir });
  f.tasks.set('root', { id: 'root', status: 'running' });
  f.review.open('root', 'A'); await tick();
  assert.match(pane(f).textContent, /成员仍在写入，内容会更新/); assert.match(pane(f).textContent, /本轮仍在运行，结束后才有快照对比/);
  const before = lineButtons(section(f, 'src/app.js'))[0];
  dir = directory({ running: true, status: 'running', baseline: 'write_patch', reason: 'turn_running', files: [fileSummary('src/app.js', { additions: 9, multiple_authors: true, authors: [author('m1', 'fe'), author('m2', 'be', 'running')], has_running: true }), ...directory().files.slice(1), fileSummary('zz-new.js')] });
  f.ctx.run(); await tick();
  assert.deepEqual(sections(f).map(s => s.dataset.path), ['src/app.js', 'docs/readme.md', 'big.json', 'zz-new.js'], 'order kept, new file appended');
  assert.equal(lineButtons(section(f, 'src/app.js'))[0], before, 'loaded content is not redrawn');
  assert.match(section(f, 'src/app.js').textContent, /该文件在你打开后有新的写入/); assert.match(section(f, 'src/app.js').textContent, /未完成 · 仍在写入/);
  dir = directory(); f.tasks.set('root', { id: 'root', status: 'completed' });
  f.ctx.run(); await tick();
  assert.match(pane(f).textContent, /本轮已结束。/); assert.equal(f.ctx.timers.filter(t => t.fn && t.ms === 5000).length, 0, 'polling stops when the turn ends');
  all(pane(f)).find(el => el.textContent === '刷新为最终结果').click(); await tick();
  assert.match(pane(f).textContent, /本轮起点快照 → 本轮结束快照/); assert.equal(sections(f).length, 3);
});

test('closing the review stops its polling and late responses never fill a closed pane', async () => {
  let finish; const f = reviewFixture();
  f.setHandler(url => url.includes('/review?') ? new Promise(resolve => { finish = resolve; }) : null);
  f.review.open('root', 'A'); const opened = pane(f); f.host.closeTurn();
  finish(response(directory())); await tick();
  assert.equal(byClass(opened, 'turn-review-file').length, 0);
});

test('evidence summary separates tool records, browser, review and self-reports; none is neutral', () => {
  const ctx = context(), E = ctx.window.BotsTeamTurnEvidence;
  const none = E.summarize(evidence(), false);
  assert.equal(none.title, '本轮未记录检查'); assert.equal(none.tone, 'neutral'); assert.equal(none.meta, '');
  const mixed = E.summarize(evidence({ observed_commands: [{ task_id: 'm1', employee_id: 'fe', command: 'go test ./...', status: 'completed', exit_code: 0 }, { task_id: 'm1', employee_id: 'fe', command: 'npm run dev', status: 'running', exit_code: null, background: true }],
    browser_checks: [{ task_id: 'm1', employee_id: 'fe', event_id: 9, action: 'navigate', url: 'http://localhost:3000/', at: '2026-12-17T10:00:00Z', screenshot_retained: false }],
    self_reported: [{ task_id: 'm2', employee_id: 'be', source: 'self_reported', test_evidence: 'Ran unit tests locally.', revision: 1 }],
    review_gates: [{ task_id: 'r1', employee_id: 'rv', status: 'completed', verdict: 'APPROVE', reason: 'Looks fine', at: '2026-12-17T10:05:00Z', needs_reverify: false }] }), false);
  assert.equal(`${mixed.title} · ${mixed.meta}`, '检查 · 2 项来自工具记录（1 项运行中） · 浏览器 1 次 · 1 项成员自报 · 审查 通过');
  assert.equal(mixed.tone, 'running');
  const selfOnly = evidence({ self_reported: [{ task_id: 'm2', employee_id: 'be', source: 'self_reported', test_evidence: 'Ran unit tests locally.', revision: 1 }] });
  const view = E.summarize(selfOnly, false), list = new El();
  E.renderList(list, selfOnly, false, { name: id => id });
  assert.doesNotMatch(`${view.title}${view.meta}${list.textContent}`, /已验证|通过/, 'member reports never read as verified or passed');
  assert.match(list.textContent, /成员自己写的检查说明，未经工具独立核对/);
  const reverify = E.summarize(evidence({ needs_reverify: true, review_gates: [{ task_id: 'r1', employee_id: 'rv', status: 'completed', verdict: 'CHANGES_REQUESTED', reason: 'Missing test', at: '2026-12-17T10:05:00Z', needs_reverify: true }] }), false);
  assert.match(reverify.meta, /审查 需修改 · 待复验/); assert.equal(reverify.tone, 'attention'); assert.doesNotMatch(reverify.meta, /通过/);
  const failed = E.summarize(evidence({ observed_commands: [{ command: 'x', status: 'failed', exit_code: 2 }, { command: 'y', status: 'unknown', exit_code: null }] }), true);
  assert.equal(failed.meta, '2 from tool records (1 non-zero exit, 1 unknown)'); assert.equal(failed.tone, 'attention');
});

test('one approval cannot mask a pending, failed, ambiguous or skipped review', () => {
  const E = context().window.BotsTeamTurnEvidence;
  const approved = { task_id: 'a', status: 'completed', verdict: 'APPROVE', needs_reverify: false };
  const second = { task_id: 'b', status: 'completed', verdict: 'unknown' };
  for (const [change, expected] of [
    [{ status: 'running' }, 'running'], [{ status: 'failed', verdict: 'APPROVE' }, 'unknown'],
    [{}, 'unknown'], [{ verdict: 'skipped' }, 'partial'], [{ verdict: 'CHANGES_REQUESTED' }, 'changes'],
    [{ verdict: 'CHANGES_REQUESTED', needs_reverify: true }, 'reverify']
  ]) {
    for (const english of [false, true]) {
      const data = evidence({ review_gates: [approved, { ...second, ...change }] });
      const view = E.summarize(data, english);
      assert.equal(view.counts.gate, expected);
      assert.doesNotMatch(view.meta, /审查 通过|Review approved/);
      assert.equal(view.tone, expected === 'running' ? 'running' : 'attention');
      assert.ok(E.attention(data, english).length);
      const list = new El(); E.renderList(list, data, english);
      const rows = byClass(list, 'turn-evidence-item');
      assert.equal(rows.length, 2); assert.equal(rows[0].dataset.status, 'approved');
      assert.notEqual(rows[1].dataset.status, 'approved');
    }
  }
  const settled = evidence({ review_gates: [{ ...second, verdict: 'CHANGES_REQUESTED', needs_reverify: false }, approved] });
  assert.equal(E.gateState(settled), 'approved');
  assert.equal(E.attention(settled, true).length, 0);
});

test('evidence list names each source, tells exit status apart from test verdicts and traces every row', () => {
  const ctx = context(), E = ctx.window.BotsTeamTurnEvidence, list = new El(), inspected = [];
  const data = evidence({ observed_commands: [{ task_id: 'm1', employee_id: 'fe', job_id: 'job1', source: 'command_job', command: 'npm test', status: 'running', exit_code: null, background: true }, { task_id: 'm1', employee_id: 'fe', run_id: 'r', start_event_id: 3, source: 'runtime_tool_events', command: 'go vet', status: 'unknown', exit_code: null }],
    browser_checks: [{ task_id: 'm1', employee_id: 'fe', event_id: 9, action: 'navigate', url: '', at: '2026-12-17T10:00:00Z', screenshot_retained: false }],
    review_gates: [{ task_id: 'r1', employee_id: 'rv', status: 'completed', verdict: 'CHANGES_REQUESTED', reason: 'Missing test', at: '2026-12-17T10:05:00Z', needs_reverify: true }] });
  E.renderList(list, data, false, { name: id => id, inspect: id => inspected.push(id) });
  const text = list.textContent;
  assert.match(text, /退出码只代表进程状态，不代表测试套件通过/); assert.match(text, /运行中/); assert.match(text, /状态未知/);
  assert.match(text, /未记录地址/); assert.match(text, /未保留截图/); assert.match(text, /要求修改 · 待复验/); assert.match(text, /Missing test/);
  const rows = byClass(list, 'turn-evidence-item'); rows.forEach(row => row.click());
  assert.deepEqual(inspected, ['m1', 'm1', 'm1', 'r1']);
  const running = rows[0];
  data.observed_commands[0] = { ...data.observed_commands[0], status: 'completed', exit_code: 0 };
  E.renderList(list, data, false, { name: id => id, inspect: id => inspected.push(id) });
  assert.equal(byClass(list, 'turn-evidence-item')[0], running, 'a finishing command rewrites its own row in place');
  assert.match(running.textContent, /退出码 0/);
});

test('evidence footer card stays hidden until read, polls background commands and updates the same link text', async () => {
  const ctx = context(); let data = evidence({ observed_commands: [{ task_id: 'm1', employee_id: 'fe', job_id: 'j', command: 'npm test', status: 'running', exit_code: null, background: true }] });
  const urls = [], ui = new ctx.window.BotsTeamTurnEvidence({ api: async url => { urls.push(url); return response(data); }, project: () => ({ id: 'A' }), scope: () => 'A:c', language: () => 'zh', name: id => id, inspect() {} });
  const group = { id: 'root', root: { id: 'root', status: 'completed', updated_at: 'x' }, children: [{ id: 'm1', status: 'completed' }] };
  assert.equal(ui.card({ ...group, children: [{ id: 'm1', status: 'running' }] }), null, 'no line while members still run');
  const card = ui.card(group); assert.equal(card.hidden, true); await tick();
  assert.equal(urls[0], '/api/tasks/root/evidence?project_id=A');
  const footer = ctx.window.BotsTeamTurnChanges.footer(group, [card]), link = footer.children[0].children[0];
  assert.equal(link.dataset.for, 'turn-evidence'); assert.equal(card.hidden, false);
  assert.match(link.textContent, /检查.*1 项来自工具记录（1 项运行中）/);
  data = evidence({ observed_commands: [{ task_id: 'm1', employee_id: 'fe', job_id: 'j', command: 'npm test', status: 'completed', exit_code: 0, background: true }] });
  assert.equal(ctx.run(), 1); await tick();
  assert.equal(footer.children[0].children[0], link); assert.match(link.textContent, /1 项来自工具记录$/); assert.doesNotMatch(link.textContent, /运行中/);
  assert.equal(ctx.run(), 0, 'polling stops once nothing is running');
  const empty = new ctx.window.BotsTeamTurnEvidence({ api: async () => response(evidence()), project: () => ({ id: 'A' }), scope: () => 'A:c', language: () => 'zh', name: id => id });
  const neutral = empty.card({ ...group, id: 'r2', root: { id: 'r2', status: 'completed' } }); await tick();
  assert.match(neutral.textContent, /本轮未记录检查/);
  const wrong = new ctx.window.BotsTeamTurnEvidence({ api: async () => response({ ...evidence(), project_id: 'B' }), project: () => ({ id: 'A' }), scope: () => 'A:c', language: () => 'zh' });
  const bad = wrong.card(group); await tick(); assert.match(bad.textContent, /读取失败/);
});

test('after a restore the evidence says 已还原 · 待复验 and keeps the earlier APPROVE visible as history', () => {
  const ctx = context(), E = ctx.window.BotsTeamTurnEvidence;
  const approve = { task_id: 'r1', employee_id: 'rv', status: 'completed', verdict: 'APPROVE', reason: 'Looks fine', at: '2026-12-17T10:05:00Z', needs_reverify: true };
  const restored = evidence({ needs_reverify: true, reverify_reason: 'restored_after_verify', restore_count: 1, last_restored_at: '2026-12-17T11:00:00Z', restored_paths: ['src/app.js'],
    observed_commands: [{ task_id: 'm1', employee_id: 'fe', command: 'npm test', status: 'completed', exit_code: 0 }], review_gates: [approve] });
  const view = E.summarize(restored, false);
  assert.equal(view.meta, '1 项来自工具记录 · 审查 曾批准（还原前） · 已还原 · 待复验');
  assert.equal(view.tone, 'attention'); assert.doesNotMatch(view.meta, /审查 通过|需修改/, 'a pre-restore approval is not a current pass');
  const list = new El(); E.renderList(list, restored, false, { name: id => id });
  const text = list.textContent;
  assert.match(text, /^已还原 · 待复验本轮之后有文件被还原（src\/app\.js）/, 'the restore notice comes first');
  assert.match(text, /原记录保留可见，但不再代表当前文件，需要重新验证/);
  assert.match(text, /历史结论：批准（还原前）· 待复验/); assert.match(text, /Looks fine/, 'the original verdict and reason stay visible');
  assert.match(text, /批准发生在还原之前，保留为历史记录/);
  assert.equal(byClass(list, 'turn-evidence-item').find(row => /历史结论/.test(row.textContent)).dataset.status, 'reverify');
  const uncertain = E.summarize(evidence({ needs_reverify: true, reverify_reason: 'restore_uncertain', restore_uncertain: true, review_gates: [approve] }), false);
  assert.match(uncertain.meta, /审查 历史批准（还原状态待确认） · 还原待对账 · 待复验/);
  const noChecks = E.summarize(evidence({ needs_reverify: true, reverify_reason: 'restored_after_verify', restore_count: 2 }), false);
  assert.equal(`${noChecks.title} · ${noChecks.meta}`, '检查 · 已还原 · 待复验'); assert.equal(noChecks.tone, 'attention');
  // Changes still requested stays the stronger message; restore is added, not swapped.
  const both = E.summarize(evidence({ needs_reverify: true, reverify_reason: 'restored_after_verify', restore_count: 1, review_gates: [{ ...approve, verdict: 'CHANGES_REQUESTED', reason: 'Missing test' }] }), false);
  assert.match(both.meta, /审查 需修改 · 待复验 · 已还原 · 待复验/);
  // Without a restore nothing changes.
  assert.match(E.summarize(evidence({ review_gates: [{ ...approve, needs_reverify: false }] }), false).meta, /审查 通过/);
});

test('a restore re-reads the turn evidence although no task changed', async () => {
  const ctx = context(); let data = evidence({ review_gates: [{ task_id: 'r1', employee_id: 'rv', status: 'completed', verdict: 'APPROVE', reason: 'ok', at: '2026-12-17T10:05:00Z', needs_reverify: false }] });
  const urls = [], ui = new ctx.window.BotsTeamTurnEvidence({ api: async url => { urls.push(url); return response(data); }, project: () => ({ id: 'A' }), scope: () => 'A:c', language: () => 'zh', name: id => id, inspect() {} });
  const group = { id: 'root', root: { id: 'root', status: 'completed', updated_at: 'x' }, children: [] };
  const card = ui.card(group); await tick();
  assert.match(card.textContent, /审查 通过/);
  data = evidence({ needs_reverify: true, reverify_reason: 'restored_after_verify', restore_count: 1, review_gates: [{ ...data.review_gates[0], needs_reverify: true }] });
  assert.equal(ui.invalidate('root'), true); await tick();
  assert.equal(urls.length, 2);
  assert.match(card.textContent, /审查 曾批准（还原前） · 已还原 · 待复验/);
  ui.card(group); await tick(); assert.equal(urls.length, 2, 'no extra read once current');
  assert.equal(ui.invalidate('missing'), false);
});

const approveGate = (extra = {}) => ({ task_id: 'r1', employee_id: 'rv', status: 'completed', verdict: 'APPROVE', reason: 'Looks fine', at: '2026-12-17T10:05:00Z', needs_reverify: false, ...extra });

test('a reconciliation that found nothing applied never reads as a restore that happened', () => {
  const ctx = context(), E = ctx.window.BotsTeamTurnEvidence;
  // Backend contract: all not_applied → restore_count 0, restore_reconciled, reverify_reason restore_reconciled.
  const data = evidence({ needs_reverify: true, reverify_reason: 'restore_reconciled', restore_reconciled: true, review_gates: [approveGate({ needs_reverify: true })] });
  const view = E.summarize(data, false);
  assert.equal(view.meta, '审查 历史批准（对账后待复验） · 还原已对账 · 待复验');
  assert.doesNotMatch(view.meta, /已还原|审查 通过|需修改/);
  const list = new El(); E.renderList(list, data, false, { name: id => id });
  assert.match(list.textContent, /^还原已对账 · 待复验一次未确认的还原已对账确认，没有文件被确认为已还原/);
  assert.match(list.textContent, /历史结论：批准（对账前）· 待复验/); assert.match(list.textContent, /Looks fine/);
  assert.doesNotMatch(list.textContent, /已还原 · 待复验|本轮之后有文件被还原/);
  // A reconciliation that did apply files is counted by the server as a restore.
  assert.match(E.summarize(evidence({ needs_reverify: true, reverify_reason: 'restored_after_verify', restore_reconciled: true, restore_count: 1, restored_paths: ['a.js'] }), false).meta, /已还原 · 待复验/);
});

test('an unconfirmed restore downgrades the cached approval at once; settling re-reads instead of trusting the cache', async () => {
  const ctx = context(), urls = []; let pending = false, data = evidence({ review_gates: [approveGate()] });
  const ui = new ctx.window.BotsTeamTurnEvidence({ api: async url => { urls.push(url); return response(data); }, project: () => ({ id: 'A' }), scope: () => 'A:c', language: () => 'zh', name: id => id, inspect() {}, restorePending: () => pending });
  const group = { id: 'root', root: { id: 'root', status: 'completed', updated_at: 'x' }, children: [] };
  const card = ui.card(group); await tick(); card.open = true; ui.render(ui.cards.get('root'));
  assert.match(card.textContent, /审查 通过/);
  pending = true; ui.restoreChanged('root');
  assert.equal(urls.length, 1, 'the downgrade needs no network');
  assert.match(card.textContent, /审查 历史批准（还原状态待确认） · 还原状态待确认 · 待核验/);
  assert.match(card.textContent, /历史结论：批准（还原状态待确认）· 待核验/); assert.doesNotMatch(card.textContent, /审查 通过|审查结论：批准/);
  ui.card(group); assert.doesNotMatch(card.textContent, /审查 通过/, 'a timeline re-render keeps the downgrade');
  data = evidence({ needs_reverify: true, reverify_reason: 'restored_after_verify', restore_count: 1, review_gates: [approveGate({ needs_reverify: true })] });
  pending = false; ui.restoreChanged('root');
  assert.doesNotMatch(card.textContent, /审查 通过/, 'still unconfirmed while the re-read is in flight');
  await tick(); assert.equal(urls.length, 2);
  assert.match(card.textContent, /审查 曾批准（还原前） · 已还原 · 待复验/);
});

test('a failed evidence re-read never falls back to the earlier approval; it says the state is unknown and offers a retry', async () => {
  const ctx = context(); let fail = false;
  const ui = new ctx.window.BotsTeamTurnEvidence({ api: async () => fail ? response({ error: 'database is locked' }, 500) : response(evidence({ review_gates: [approveGate()] })), project: () => ({ id: 'A' }), scope: () => 'A:c', language: () => 'zh', name: id => id, inspect() {} });
  const group = { id: 'root', root: { id: 'root', status: 'completed', updated_at: 'x' }, children: [] };
  const card = ui.card(group); await tick(); card.open = true;
  assert.match(card.textContent, /审查 通过/);
  fail = true; ui.invalidate('root'); await tick();
  assert.doesNotMatch(card.textContent, /审查 通过|审查结论：批准/);
  assert.match(card.textContent, /读取失败 · 状态未知/); assert.match(card.textContent, /database is locked/); assert.match(card.textContent, /此前显示的检查与审查结论可能已过期，不作为当前依据/);
  ui.card(group); await tick(); assert.doesNotMatch(card.textContent, /审查 通过/, 'a re-render does not resurrect the old reply');
  fail = false; byClass(card, 'text-btn').find(b => b.textContent === '重新读取').click(); await tick();
  assert.match(card.textContent, /审查 通过/); assert.doesNotMatch(card.textContent, /读取失败/);
});

test('after a stream reconnect the cards on screen and any turn with replayed restore events are read again', async () => {
  const ctx = context(), urls = [];
  const ui = new ctx.window.BotsTeamTurnEvidence({ api: async url => { urls.push(url); return response(evidence({ task_id: url.split('/')[3] })); }, project: () => ({ id: 'A' }), scope: () => 'A:c', language: () => 'zh', name: id => id, inspect() {} });
  const group = id => ({ id, root: { id, status: 'completed', updated_at: 'x' }, children: [] });
  const shown = ui.card(group('r1')), gone = ui.card(group('r2')); await tick();
  shown.isConnected = true; gone.isConnected = false;
  ui.refresh(); await tick();
  assert.deepEqual(urls.map(u => u.split('/')[3]), ['r1', 'r2', 'r1'], 'only the card on screen');
  ui.refresh(['r2']); await tick();
  assert.deepEqual(urls.map(u => u.split('/')[3]).slice(3), ['r1', 'r2'], 'plus the turn whose restore was replayed');
});

test('review header: a failed evidence re-read shows no approval, and refresh() re-reads after a reconnect', async () => {
  let fail = false;
  const f = reviewFixture({ ev: () => evidence({ review_gates: [approveGate()] }) });
  f.setHandler(async url => url.includes('/evidence?') && fail ? response({ error: 'offline' }, 503) : null);
  f.review.open('root', 'A'); await tick();
  const strip = byClass(pane(f), 'turn-review-evidence')[0];
  assert.match(strip.textContent, /审查 通过/);
  fail = true; assert.equal(f.review.refresh(), true); await tick();
  assert.doesNotMatch(strip.textContent, /审查 通过|审查结论：批准/);
  assert.match(strip.textContent, /检查 · 读取失败 · 状态未知/); assert.match(strip.textContent, /不作为当前依据/);
  fail = false; byClass(strip, 'text-btn').find(b => b.textContent === '重新读取').click(); await tick();
  assert.match(strip.textContent, /审查 通过/);
});

test('review header shows the evidence strip and links each item back to its source', async () => {
  const f = reviewFixture({ ev: evidence({ self_reported: [{ task_id: 'm2', employee_id: 'be', source: 'self_reported', test_evidence: 'Checked the page by hand.', revision: 1 }] }) });
  f.review.open('root', 'A'); await tick();
  const strip = byClass(pane(f), 'turn-review-evidence')[0];
  assert.match(strip.textContent, /检查 · 1 项成员自报/); assert.doesNotMatch(strip.textContent, /已验证|通过/);
  byClass(strip, 'turn-evidence-item')[0].click(); assert.deepEqual(f.inspected, ['m2']);
  const toggle = byClass(strip, 'turn-review-evidence-toggle')[0]; toggle.click();
  assert.equal(toggle.getAttribute('aria-expanded'), 'false'); assert.equal(byClass(strip, 'turn-review-evidence-list')[0].hidden, true);
});

test('"本轮改动" offers 审阅全部 next to the files link in the footer and back in a single-chat card', async () => {
  const ctx = context(), reviews = [];
  const ui = new ctx.window.BotsTeamTurnChanges({ api: async () => response({ task_id: 'root', project_id: 'A', members: [{ task_id: 'c1', employee_id: 'fe', status: 'completed', changed_files: ['a.js'], observed: true }] }), project: () => ({ id: 'A', root_path: '/w' }), language: () => 'zh', open() {}, name: id => id, review: (...args) => reviews.push(args) });
  ctx.window.BotsTeamWorkspace = ctx.window.BotsTeamWorkspace || { root: p => p.root_path };
  const group = { id: 'root', children: [{ id: 'c1', status: 'completed', updated_at: 't' }] };
  const card = ui.card(group), footer = ctx.window.BotsTeamTurnChanges.footer(group, [card]);
  const [link, review] = footer.children[0].children;
  assert.match(link.textContent, /本轮改动/); assert.equal(review.textContent, '审阅全部'); assert.doesNotMatch(link.textContent, /审阅全部/, 'no button nested in the link');
  review.click(); assert.deepEqual(reviews, [['root', 'A']]);
  ctx.window.BotsTeamTurnChanges.restore(card);
  assert.equal(card.children[0].lastChild, review, 'single-chat cards keep the entry in their summary');
});

test('member detail "改动文件" offers 审阅全部 for the whole turn', () => {
  const ctx = context(), calls = [];
  ctx.window.BotsTeamWorkspace = { root: () => '/w' };
  const box = new El();
  ctx.window.BotsTeamMemberDetail.renderHandoff(box, { headline: 'Done', changed_files: ['a.js', 'b.js'] }, '/w', { english: false, renderMessage() {}, localPath: p => p, openDiff: p => calls.push(['diff', p]), reviewAll: () => calls.push(['all']) });
  const button = byClass(box, 'member-handoff-review')[0];
  assert.equal(button.textContent, '审阅全部'); button.click();
  byClass(box, 'member-handoff-diff')[0].click();
  assert.deepEqual(calls, [['all'], ['diff', 'a.js']]);
});

function editorFixture(extra = {}) {
  const ctx = context(), requests = [], reviews = [];
  const doc = ctx.document, holder = new El(); holder.appendChild(doc.getElementById('editor-pane'));
  const editor = new ctx.window.BotsTeamFileEditor({ api: async url => { requests.push(url); return url.startsWith('/api/file?') ? response({ content: 'x', version: 'v1' }) : url.startsWith('/api/diff/sources') ? response({ is_git: true, has_turn_ref: true }) : url.startsWith('/api/diff?') ? response({ status: 'modified', baseline: 'turn_snapshot', diff: '@@ -1 +1 @@\n-a\n+b', additions: 1, deletions: 1 }) : response({}) },
    project: () => ({ id: 'A', root_path: '/w' }), language: () => 'zh', translate: k => k, notice() {}, workbench: () => null, markdownOptions: () => ({}), viewOnly: true,
    latestTaskID: () => 'turn3', scope: () => 'A:project:c1', turnLabel: id => ({ turn2: '第 2 轮 · 旧需求', turn3: '第 3 轮 · 新需求' }[id] || ''), ...extra });
  return { ctx, editor, requests, reviews, el: id => doc.getElementById(id), holder };
}

test('seam 2: the turn snapshot diff compares the turn the user opened, not the latest turn', async () => {
  const f = editorFixture();
  let back = 0;
  await f.editor.openTurnSnapshot('a.js', 'turn2', () => back++); await tick();
  const diff = f.requests.find(url => url.startsWith('/api/diff?'));
  assert.match(diff, /source=turn&task_id=turn2/); assert.doesNotMatch(f.requests.join(' '), /turn3/);
  assert.ok(f.requests.some(url => url.startsWith('/api/diff/sources?project_id=A&task_id=turn2')));
  const viewer = f.el('diff-viewer');
  assert.match(viewer.textContent, /对比轮次：第 2 轮 · 旧需求/);
  all(viewer).find(el => el.textContent === '← 返回本轮审阅').click(); assert.equal(back, 1);
  f.requests.length = 0;
  await f.editor.open('other.js', 'diff'); await tick();
  assert.match(f.requests.find(url => url.startsWith('/api/diff?')), /task_id=turn3/, 'an unbound file falls back to the latest turn');
  assert.match(f.el('diff-viewer').textContent, /最新一轮：第 3 轮 · 新需求/);
});

test('seam 1: files from "本轮改动" open in the commentable turn review; without it the legacy read-only pane stays', async () => {
  const calls = [], f = editorFixture({ reviewTurn: (...args) => { calls.push(args); return true; } });
  await f.editor.openTurn('a.js', 'm1', 'A', []);
  assert.deepEqual(JSON.parse(JSON.stringify(calls)), [['m1', 'A', { focus: 'a.js', owners: [] }]]);
  assert.equal(f.requests.length, 0, 'no legacy receipt read');
  const legacy = editorFixture();
  await legacy.editor.openTurn('a.js', 'm1', 'A', []);
  assert.ok(legacy.requests[0].startsWith('/api/tasks/m1/changes/file?'), 'legacy single-file pane still works');
  const closed = []; const pane = new El('section');
  assert.equal(legacy.editor.mountTurnPane(pane, () => closed.push(1)), true);
  assert.equal(pane.parentNode, legacy.holder); legacy.editor.closeTurn();
  assert.deepEqual(closed, [1]); assert.equal(pane.parentNode, null);
});

// 「已看」 by server file version (review_version) on this device, and the closing footer.
class MemoryStorage {
  constructor() { this.map = new Map(); this.writes = 0; }
  get length() { return this.map.size; } key(i) { return [...this.map.keys()][i] ?? null; }
  getItem(k) { return this.map.has(k) ? this.map.get(k) : null; } setItem(k, v) { this.writes++; this.map.set(k, String(v)); } removeItem(k) { this.map.delete(k); }
}
const versioned = (versions = {}) => directory({ files: directory().files.map(file => ({ ...file, review_version: versions[file.path] ?? `v1:${file.path}` })) });
const tickFile = (f, p, on = true) => { const box = byClass(byClass(pane(f), 'turn-review-entry').find(e => byClass(e, 'turn-review-entry-path')[0].textContent === p), 'turn-review-viewed')[0]; box.checked = on; box.dispatch('change'); };
const viewedPaths = f => byClass(pane(f), 'turn-review-entry').filter(e => e._classes.has('is-viewed')).map(e => byClass(e, 'turn-review-entry-path')[0].textContent);

test('viewed marks persist per project + conversation + root turn by review_version and come back after switching chats', async () => {
  const storage = new MemoryStorage(); let dir = versioned();
  const f = reviewFixture({ dir: () => dir, storage });
  f.review.open('root', 'A'); await tick();
  assert.match(pane(f).textContent, /按文件版本保存在本机/); assert.doesNotMatch(pane(f).textContent, /只在本次会话中保留/);
  tickFile(f, 'src/app.js'); tickFile(f, 'big.json');
  const key = 'botsteam_turn_viewed:' + JSON.stringify(['A', 'A:project:c1', 'root']);
  assert.deepEqual(JSON.parse(storage.getItem(key)).files, { 'src/app.js': 'v1:src/app.js', 'big.json': 'v1:big.json' });
  f.host.closeTurn(); f.setScope('A:project:c2'); f.review.open('root', 'A'); await tick();
  assert.deepEqual(viewedPaths(f), [], 'another conversation has its own marks');
  f.host.closeTurn(); f.setScope('A:project:c1'); f.review.open('root', 'A'); await tick();
  assert.deepEqual(viewedPaths(f), ['src/app.js', 'big.json'], 'switching back restores them');
  // A fresh window (new instance) reads the same device storage.
  const again = reviewFixture({ dir: () => dir, storage }); again.review.open('root', 'A'); await tick();
  assert.deepEqual(viewedPaths(again), ['src/app.js', 'big.json']);
  assert.match(pane(again).textContent, /已看 2\/3/);
  // Same additions/deletions, different content version: the mark is cancelled and forgotten.
  dir = versioned({ 'src/app.js': 'v2:src/app.js' });
  const later = reviewFixture({ dir: () => dir, storage }); later.review.open('root', 'A'); await tick();
  assert.deepEqual(viewedPaths(later), ['big.json']);
  assert.deepEqual(JSON.parse(storage.getItem(key)).files, { 'big.json': 'v1:big.json' }, 'a stale mark never returns if the version flips back');
  tickFile(later, 'big.json', false); assert.equal(storage.getItem(key), null, 'no marks, no entry');
});

test('without review_version nothing is stored or restored; storage failures fall back to memory', async () => {
  const storage = new MemoryStorage(), f = reviewFixture({ storage });
  f.review.open('root', 'A'); await tick(); tickFile(f, 'src/app.js');
  assert.equal(storage.map.size, 0, 'unversioned marks are never persisted');
  assert.match(pane(f).textContent, /只在本次会话中保留，切换会话后清除（服务端未提供文件版本）/);
  const fresh = reviewFixture({ storage }); fresh.review.open('root', 'A'); await tick();
  assert.deepEqual(viewedPaths(fresh), [], 'history is not restored without a version');
  const broken = { getItem() { throw new Error('denied'); }, setItem() { throw new Error('quota'); }, removeItem() { throw new Error('denied'); } };
  const g = reviewFixture({ dir: versioned(), storage: broken }); g.review.open('root', 'A'); await tick();
  tickFile(g, 'docs/readme.md');
  assert.deepEqual(viewedPaths(g), ['docs/readme.md'], 'the review keeps working in memory');
  assert.match(pane(g).textContent, /本机无法保存「已看」，只在本次打开期间保留/);
});

test('a running turn keeps reading position and comments but never carries an old mark onto a new version', async () => {
  const storage = new MemoryStorage();
  let dir = { ...versioned(), running: true, status: 'running', baseline: 'write_patch', reason: 'turn_running' };
  const f = reviewFixture({ dir: () => dir, storage }); f.tasks.set('root', { id: 'root', status: 'running' });
  f.review.open('root', 'A'); await tick();
  tickFile(f, 'src/app.js'); tickFile(f, 'docs/readme.md');
  const before = lineButtons(section(f, 'src/app.js'))[0];
  dir = { ...versioned({ 'src/app.js': 'v2:src/app.js' }), running: true, status: 'running', baseline: 'write_patch', reason: 'turn_running' };
  f.ctx.run(); await tick();
  assert.equal(lineButtons(section(f, 'src/app.js'))[0], before, 'loaded content is not redrawn');
  assert.match(section(f, 'src/app.js').textContent, /该文件在你打开后有新的写入/);
  assert.deepEqual(viewedPaths(f), ['docs/readme.md'], 'only the changed file lost its mark');
  // Without versions, any change to a running file clears its session mark too.
  let plain = { ...directory(), running: true, status: 'running', baseline: 'write_patch', reason: 'turn_running' };
  const g = reviewFixture({ dir: () => plain }); g.tasks.set('root', { id: 'root', status: 'running' }); g.review.open('root', 'A'); await tick();
  tickFile(g, 'src/app.js');
  plain = { ...plain, files: [fileSummary('src/app.js', { additions: 7 }), ...directory().files.slice(1)] };
  g.ctx.run(); await tick();
  assert.deepEqual(viewedPaths(g), []);
});

test('footer: send back button with 已看 N/M over all files and an honest check summary; no ack button or POST', async () => {
  const f = reviewFixture({ dir: versioned(), ev: evidence({ observed_commands: [{ task_id: 'm1', employee_id: 'fe', command: 'npm test', status: 'completed', exit_code: 0 }], review_gates: [{ task_id: 'r1', employee_id: 'rv', status: 'completed', verdict: 'skipped', needs_reverify: false }] }) });
  f.review.open('root', 'A'); await tick();
  const footer = byClass(pane(f), 'turn-review-bar')[0], actions = byClass(footer, 'turn-review-bar-actions')[0];
  assert.equal(actions.children.length, 1);
  assert.equal(actions.children[0].textContent, '发回团队修改');
  const summary = byClass(footer, 'turn-review-summary')[0].textContent;
  assert.equal(summary, '已看 0/3 · 检查：1 项来自工具记录 · 审查 已跳过');
  assert.doesNotMatch(summary, /测试通过|审查 通过/, 'exit 0 is not a pass and a skipped review is not an approval');
  assert.equal(f.posts.length, 0, 'opening never posts');
  tickFile(f, 'src/app.js'); tickFile(f, 'docs/readme.md'); tickFile(f, 'big.json');
  assert.equal(f.posts.length, 0, 'ticking files never posts');
  assert.match(byClass(footer, 'turn-review-summary')[0].textContent, /^已看 3\/3 · /);
});

test('footer summary: a current APPROVE with everything viewed is plain; failures, unknowns, restores and partial lists are named', async () => {
  const gate = approveGate();
  const clean = reviewFixture({ dir: versioned(), ev: evidence({ review_gates: [gate] }) }); clean.review.open('root', 'A'); await tick();
  for (const p of ['src/app.js', 'docs/readme.md', 'big.json']) tickFile(clean, p);
  const footer = byClass(pane(clean), 'turn-review-bar')[0];
  assert.equal(byClass(footer, 'turn-review-summary')[0].textContent, '已看 3/3 · 检查：审查 通过');
  const cases = [
    evidence({ observed_commands: [{ command: 'go test', status: 'failed', exit_code: 1 }, { command: 'x', status: 'unknown', exit_code: null }] }),
    evidence({ review_gates: [{ ...gate, verdict: 'CHANGES_REQUESTED', needs_reverify: true }] }),
    evidence({ needs_reverify: true, reverify_reason: 'restored_after_verify', restore_count: 1, review_gates: [{ ...gate, needs_reverify: true }] }),
    evidence({ truncated: true })];
  for (const ev of cases) {
    const f = reviewFixture({ dir: versioned(), ev }); f.review.open('root', 'A'); await tick();
    for (const p of ['src/app.js', 'docs/readme.md', 'big.json']) tickFile(f, p);
    const bar = byClass(pane(f), 'turn-review-bar')[0];
    assert.doesNotMatch(byClass(bar, 'turn-review-summary')[0].textContent, /审查 通过/);
  }
  const lost = reviewFixture({ dir: { ...versioned(), incomplete: true } });
  lost.setHandler(url => url.includes('/evidence?') ? response({ error: 'offline' }, 503) : null);
  lost.review.open('root', 'A'); await tick();
  const bar = byClass(pane(lost), 'turn-review-bar')[0];
  assert.equal(byClass(bar, 'turn-review-summary')[0].textContent, '已看 0/3（范围不完整） · 检查：读取失败 · 状态未知');
  const running = reviewFixture({ dir: versioned() }); running.tasks.set('root', { id: 'root', status: 'running' }); running.review.open('root', 'A'); await tick();
  assert.match(byClass(pane(running), 'turn-review-summary')[0].textContent, /^已看 0\/3/, 'the summary still shows');
});

