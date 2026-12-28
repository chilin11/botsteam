'use strict';
// ⌘K quick jump: default groups and limits, local keyword scoring with the full-text
// row last, > command mode over visible controls only, keyboard/IME/modal guards,
// cache-first rendering with one background refresh, and no timers at all (the VM
// context has no setTimeout, so any timer would throw).
const fs = require('node:fs'), vm = require('node:vm'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');
const MODAL = 'dialog[open], .grok-modal-overlay.active';

let doc;
class El {
  constructor(tag = 'div') { this.tagName = String(tag).toUpperCase(); this.children = []; this.dataset = {}; this.attributes = {}; this.listeners = {}; this._text = ''; this.hidden = false; this.disabled = false; this.className = ''; this.value = ''; this.open = false; this.parentNode = null; this.hiddenAncestor = false; this.focusCalls = []; this.clicks = 0; }
  set textContent(v) { this._text = String(v); this.children = []; }
  get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
  get isConnected() { return this.connected ?? (this.parentNode ? this.parentNode.isConnected : false); }
  append(...cs) { for (const c of cs) { c.parentNode = this; this.children.push(c); } }
  replaceChildren(...cs) { this._text = ''; this.children = []; this.append(...cs); }
  remove() { if (this.parentNode) this.parentNode.children = this.parentNode.children.filter(c => c !== this); this.parentNode = null; }
  setAttribute(k, v) { this.attributes[k] = String(v); } getAttribute(k) { return this.attributes[k] ?? null; } removeAttribute(k) { delete this.attributes[k]; }
  addEventListener(k, fn) { (this.listeners[k] ||= []).push(fn); }
  fire(type, init = {}) { const event = { type, defaultPrevented: false, stopped: false, isComposing: false, keyCode: 0, repeat: false, metaKey: false, ctrlKey: false, shiftKey: false, altKey: false, ...init, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; } }; for (const fn of this.listeners[type] || []) fn(event); return event; }
  click() { if (this.disabled) return; this.clicks++; this.onClick?.(); this.fire('click'); }
  focus(options) { this.focusCalls.push(options); doc.activeElement = this; }
  closest(selector) { assert.equal(selector, '[hidden]'); return this.hiddenAncestor ? {} : null; }
  showModal() { this.open = true; } close() { this.open = false; this.fire('close'); }
  scrollIntoView() {}
  all(cls) { const out = []; const walk = n => { for (const c of n.children) { if (String(c.className).split(' ').includes(cls)) out.push(c); walk(c); } }; walk(this); return out; }
}
const tick = async (n = 6) => { for (let i = 0; i < n; i++) await new Promise(resolve => setImmediate(resolve)); };
const source = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');

function fixture({ platform = 'MacIntel', lang = 'zh', projects, recent, actionable, now = 100000 } = {}) {
  const ids = new Map(), selectors = new Map(), state = { modal: false, now };
  const body = new El('body'); body.connected = true;
  const control = (id, extra = {}) => { const el = Object.assign(new El('button'), { connected: true, id }, extra); ids.set(id, el); return el; };
  doc = { activeElement: null, body, readyState: undefined, createElement: tag => new El(tag), getElementById: id => ids.get(id) || null,
    querySelector: s => s === MODAL ? (state.modal || body.children.some(c => c.open) ? {} : null) : selectors.get(s) || null };
  const before = control('chat-input-text'); before.focus();
  for (const id of ['btn-new-project', 'btn-sidebar-settings', 'btn-history-search', 'btn-sidebar-toggle', 'btn-context-files', 'btn-new-loop', 'btn-sidebar-workflows', 'btn-sidebar-knowledge',
    'btn-composer-model', 'btn-composer-reasoning', 'btn-composer-target', 'btn-composer-workspace', 'btn-close-composer-popover']) control(id);
  control('btn-composer-permission', { hiddenAncestor: true });
  control('btn-plan-first', { disabled: true });
  const popover = control('composer-popover', { hidden: true });
  ids.get('btn-close-composer-popover').onClick = () => { popover.hidden = true; ids.get('btn-composer-model').focus(); };
  selectors.set('.conversation-new', Object.assign(new El('button'), { connected: true, id: 'conversation-new' }));
  const listeners = {};
  const window = { navigator: { platform }, addEventListener: (type, fn) => { (listeners[type] ||= []).push(fn); } };
  const ctx = { window, document: doc, navigator: window.navigator, Date: { now: () => state.now }, JSON, Promise, localStorage: { getItem: () => null, setItem() {} } };
  vm.createContext(ctx);
  for (const file of ['app-commands.js', 'sidebar-recent.js', 'quick-jump.js']) vm.runInContext(source(file), ctx);
  window.BotsTeamAppCommands.init(window, () => state.now);
  const statusLabel = window.BotsTeamRecentRail.statusLabel;
  const calls = [], opened = [], searches = [], jumps = [], focusComposer = [], notices = [];
  const rail = {
    needsMe: false, filter: {}, recentAt: 0, actionableAt: 0,
    recentRows: recent === undefined ? null : recent, known: true, failed: false, actionableRows: actionable,
    snapshot() { return { rows: this.recentRows, known: this.known, failed: this.failed, at: this.recentAt }; },
    actionableSnapshot() { return this.actionableRows ? { rows: this.actionableRows, known: this.known, at: this.actionableAt } : null; },
    recent() { calls.push('recent'); return this.pendingRecent || Promise.resolve(this.snapshot()); },
    actionable() { calls.push('actionable'); return Promise.resolve(this.actionableSnapshot()); },
    describe(r) { return { title: r.title, scope: r.project_name, state: statusLabel(r, lang === 'en') }; },
    current: r => r.conversation_id === 'current',
    open: async r => { opened.push([r.conversation_id, doc.querySelector(MODAL) ? 'modal-open' : 'closed']); return rail.openResult ?? 'open'; },
    nextAttention: async () => { jumps.push(doc.querySelector(MODAL) ? 'modal-open' : 'closed'); return true; },
    showNeedsMe: on => { calls.push(`needs-me:${on}`); return true; },
    openResult: undefined,
  };
  const projectList = projects ?? [{ id: 'p1', name: 'BotsTeam' }, { id: 'p2', name: 'Alpha site' }, { id: 'p3', name: 'beta' }, { id: 'p4', name: 'Docs' }, { id: 'p5', name: 'Infra' }, { id: 'p6', name: 'Sixth' }];
  const search = { open: q => searches.push([q, doc.querySelector(MODAL) ? 'modal-open' : 'closed', doc.activeElement?.id]) };
  const options = { language: () => lang, rail: () => rail, projects: () => projectList, currentProject: () => 'p1',
    openProject: p => { opened.push(['project', p.id]); return true; }, members: () => [{ id: 'fe', name: '前端' }, { id: 'be', name: 'Backend dev' }],
    openMember: m => { opened.push(['member', m.id]); return true; }, conversations: () => [], search: () => search,
    focusComposer: () => focusComposer.push(1), notice: text => notices.push(text) };
  const api = window.BotsTeamQuickJump; api.init(options);
  const panel = () => body.children.find(c => c.className === 'jump-palette') || null;
  const input = () => panel()?.children[0].children[0];
  const rows = () => panel() ? panel().all('jump-palette-row') : [];
  const groups = () => panel().all('jump-palette-group').map(g => ({ label: g.all('jump-palette-heading')[0]?.textContent || '', note: g.all('jump-palette-note')[0]?.textContent || '', rows: g.all('jump-palette-row').map(r => r.all('jump-palette-title')[0].textContent) }));
  const selected = () => rows().find(r => r.getAttribute('aria-selected') === 'true');
  const key = (k, mods = {}) => panel().fire('keydown', { key: k, ...mods });
  const type = text => { input().value = text; input().fire('input'); };
  const winKey = (k, mods = {}) => { const event = { key: k, metaKey: false, ctrlKey: false, shiftKey: false, altKey: false, repeat: false, isComposing: false, defaultPrevented: false, ...mods, preventDefault() { this.defaultPrevented = true; } }; for (const fn of listeners.keydown || []) fn(event); return event; };
  return { api, ctx, window, rail, ids, selectors, state, before, popover, panel, input, rows, groups, selected, key, type, winKey, calls, opened, searches, jumps, focusComposer, notices, options };
}
const chat = (id, status, extra = {}) => ({ project_id: 'p1', channel: 'project', conversation_id: id, title: `会话 ${id}`, project_name: 'BotsTeam', status, statusKnown: status !== undefined, task_id: `t-${id}`, ...extra });
const NEEDS = () => [chat('loop', 'needs_attention', { attention_type: 'loop_waiting' }), chat('q', 'needs_attention', { attention_type: 'question' }),
  chat('perm', 'needs_attention', { attention_type: 'permission' }), chat('cred', 'needs_attention', { attention_type: 'credential' })];
const RECENT = () => [chat('current', 'running'), chat('perm', 'needs_attention', { attention_type: 'permission' }), chat('bad', 'failed'), ...'abcdefgh'.split('').map(id => chat(id, 'idle'))];

test('empty input shows 需要我 / 最近会话 / 项目 / 常用动作 within 5/6/5/4, first row selected', () => {
  const f = fixture({ recent: RECENT(), actionable: NEEDS() });
  assert.equal(f.api.open(), true);
  const g = f.groups();
  assert.deepEqual(g.map(x => x.label), ['需要我', '最近会话', '项目', '常用动作']);
  assert.deepEqual(g[0].rows, ['会话 perm', '会话 q', '会话 cred', '会话 loop', '会话 bad'], 'approval > answer > credentials > Loop, then failed; capped at 5');
  assert.equal(g[1].rows.length, 6);
  assert.ok(!g[1].rows.includes('会话 current') && !g[1].rows.includes('会话 perm') && !g[1].rows.includes('会话 bad'), 'Recent skips the current chat and rows already in 需要我');
  assert.deepEqual(g[2].rows, ['BotsTeam', 'Alpha site', 'beta', 'Docs', 'Infra']);
  assert.match(f.rows().find(r => r.dataset.key === 'project:p1').textContent, /当前/);
  assert.deepEqual(g[3].rows, ['新建对话', '搜索聊天记录', '下一个待我处理 · 4', '打开本地文件夹']);
  assert.deepEqual(f.rows().filter(r => r.dataset.kind === 'command').map(r => r.all('jump-palette-kbd')[0].textContent), ['⌘N', '⌘⇧F', '⌘⇧K', '⌘O']);
  const first = f.rows()[0];
  assert.equal(first.getAttribute('aria-selected'), 'true'); assert.equal(first.dataset.status, 'needs_attention');
  assert.match(first.textContent, /BotsTeam · 等你授权/);
  const input = f.input(), list = f.panel().children[1];
  assert.equal(input.getAttribute('role'), 'combobox'); assert.equal(list.getAttribute('role'), 'listbox');
  assert.equal(input.getAttribute('aria-controls'), list.id); assert.equal(input.getAttribute('aria-activedescendant'), first.id);
  assert.equal(input.placeholder, '跳转到会话、项目或成员；输入 > 执行命令');
  assert.equal(f.panel().children[2].textContent, '↑↓ 选择 · ↵ 打开 · > 命令 · ⌘⇧F 搜索聊天 · Esc 关闭');
  assert.equal(f.ctx.document.activeElement, input);
});

test('empty and failure states follow the design copy', () => {
  const none = fixture({ recent: [chat('a', 'idle')], actionable: [] }); none.api.open();
  assert.equal(none.groups()[0].note, '目前没有需要你处理的会话'); assert.deepEqual(none.groups()[0].rows, []);
  const unknown = fixture({ recent: RECENT().map(r => ({ ...r, statusKnown: false })) }); unknown.rail.known = false; unknown.api.open();
  assert.equal(unknown.groups()[0].note, '状态未知，无法列出待处理会话');
  assert.ok(unknown.rows().filter(r => r.dataset.kind === 'chat').every(r => r.dataset.status === 'unknown' && /状态未知/.test(r.textContent)));
  const empty = fixture({ projects: [], recent: RECENT() }); empty.api.open();
  assert.deepEqual(empty.groups(), [{ label: '', note: '还没有项目', rows: ['打开本地文件夹', '设置'] }]);
  const loading = fixture(); loading.api.open();
  assert.equal(loading.groups()[0].note, '正在读取会话状态…');
  const en = fixture({ lang: 'en', platform: 'Win32', recent: [], actionable: [] }); en.api.open();
  assert.equal(en.groups()[0].note, 'Nothing needs you right now');
  assert.deepEqual(en.groups().at(-1).rows, ['New chat', 'Search chat history', 'Next chat that needs me', 'Open local folder']);
  assert.deepEqual(en.rows().filter(r => r.dataset.kind === 'command').map(r => r.all('jump-palette-kbd')[0].textContent), ['Ctrl+N', 'Ctrl+Shift+F', 'Ctrl+Shift+K', 'Ctrl+O']);
  assert.match(en.panel().children[2].textContent, /Ctrl\+Shift\+F Search chats · Esc Close/);
});

test('opens from cache at once and refreshes once in the background, keeping the selected row', async () => {
  const f = fixture({ recent: RECENT(), actionable: NEEDS() });
  f.rail.recentAt = f.rail.actionableAt = f.state.now - 3000;
  f.api.open(); await tick();
  assert.deepEqual(f.calls, [], 'data younger than 5s is not read again');
  f.api.close();
  f.state.now += 2500; f.api.open();
  assert.equal(f.rows().length > 0, true, 'rendered before any read finishes');
  f.key('ArrowDown'); f.key('ArrowDown');
  const kept = f.selected().dataset.key;
  assert.equal(kept, `chat:${JSON.stringify(['p1', 'project', 'cred', ''])}`);
  f.rail.actionableRows = [chat('new', 'needs_attention', { attention_type: 'permission' }), ...NEEDS()];
  await tick();
  assert.deepEqual(f.calls, ['recent', 'actionable'], 'one read of each, never /api/tasks or full-text search');
  assert.equal(f.groups()[0].rows[0], '会话 new');
  assert.equal(f.selected().dataset.key, kept, 'the row under the cursor stays selected');
  // A refresh that lands after the panel closed does not resurrect it.
  let finish; f.rail.pendingRecent = new Promise(resolve => { finish = resolve; });
  f.api.close(); f.state.now += 10000; f.api.open(); f.api.close();
  finish(f.rail.snapshot()); await tick();
  assert.equal(f.panel(), null); assert.equal(f.api.isOpen(), false);
  // Cold cache: if the user hasn't moved selection yet, newly loaded urgent chat takes row 0.
  const cold = fixture();
  let finishCold; cold.rail.pendingRecent = new Promise(resolve => { finishCold = resolve; });
  cold.api.open();
  assert.equal(cold.selected().dataset.key, 'project:p1', 'before status loads, first available row is selected');
  cold.rail.recentRows = RECENT(); cold.rail.actionableRows = NEEDS(); cold.rail.recentAt = cold.rail.actionableAt = cold.state.now;
  finishCold(cold.rail.snapshot()); await tick();
  assert.equal(cold.selected().dataset.key, `chat:${JSON.stringify(['p1', 'project', 'perm', ''])}`, 'urgent chat becomes selected when user has not navigated');
});

test('keywords match locally: prefix > word start > contains > meta; full-text row is last', async () => {
  const f = fixture({ recent: [chat('x1', 'idle', { title: 'Release notes', project_name: 'Ops' }), chat('x2', 'idle', { title: 'Pre-release checklist' }),
    chat('x3', 'idle', { title: 'Unreleased bits' }), chat('x4', 'idle', { title: 'Hotfix', project_name: 'release-train' }), chat('x5', 'failed', { title: 'Nightly release' })], actionable: [] });
  f.options.conversations = () => [chat('x6', undefined, { title: 'release plan (older chat)' }), chat('x1', undefined, { title: 'Release notes' })];
  f.api.open(); f.type('release');
  const g = f.groups();
  assert.deepEqual(g.map(x => x.label), ['会话', '']);
  assert.deepEqual(g[0].rows, ['Nightly release', 'Release notes', 'release plan (older chat)', 'Pre-release checklist', 'Unreleased bits', 'Hotfix'], 'needs-me first, then prefix, word start, contains, meta; capped at 6');
  assert.deepEqual(g[1].rows, ['在聊天记录中搜索“release”']);
  const searchRow = f.rows().at(-1); assert.equal(searchRow.all('jump-palette-kbd')[0].textContent, '⌘⇧F');
  assert.equal(f.rows()[0].getAttribute('aria-selected'), 'true');
  f.type('a'); const groups = f.groups();
  assert.deepEqual(groups.map(x => x.label), ['会话', '项目', '成员', '命令', ''], 'chats → projects → Bots → commands');
  assert.equal(groups[1].rows[0], 'Alpha site'); assert.ok(groups[3].rows.length <= 3);
  f.type('前端'); assert.deepEqual(f.groups()[0], { label: '成员', note: '', rows: ['前端'] });
  f.key('Enter'); await tick();
  assert.deepEqual(f.opened, [['member', 'fe']]); assert.equal(f.focusComposer.length, 1, 'a jump lands in the composer');
  f.api.open(); f.type('BOTS'); assert.equal(f.groups().find(g => g.label === '项目').rows[0], 'BotsTeam', 'case-insensitive');
  f.type('zzz-nothing');
  assert.deepEqual(f.groups(), [{ label: '', note: '没有匹配的会话、项目或命令', rows: [] }, { label: '', note: '', rows: ['在聊天记录中搜索“zzz-nothing”'] }]);
  assert.equal(f.selected().dataset.key, 'search');
  f.key('Enter'); await tick();
  assert.deepEqual(f.searches, [['zzz-nothing', 'closed', 'chat-input-text']], 'the panel closes first, then full-text search opens with the words');
});

test('> ＞ 》 enter command mode with only visible, enabled controls; Enter closes first, then presses', async () => {
  const f = fixture({ recent: [], actionable: [] });
  for (const prefix of ['>', '＞', '》']) {
    f.api.open(); f.type(prefix);
    const all = f.groups();
    assert.deepEqual(all.map(g => g.label), ['会话', '输入框', '界面', '前往'], prefix);
    const names = all.flatMap(g => g.rows);
    assert.ok(names.includes('切换模型…') && !names.includes('通知') && names.includes('设置'));
    assert.ok(!names.includes('切换权限模式…'), 'hidden controls are not listed');
    assert.ok(!names.some(n => n.startsWith('先出方案')), 'disabled controls are not listed');
    assert.ok(!names.includes('打开本轮审阅') && !names.includes('打开浏览器'), 'commands without their surface are not listed');
    f.api.close();
  }
  f.ids.get('btn-plan-first').disabled = false; f.ids.get('btn-plan-first').setAttribute('aria-checked', 'true');
  let reviewed = 0; f.options.turnReview = () => () => ++reviewed > 0;
  f.api.open(); f.type('> 方案'); assert.deepEqual(f.groups().flatMap(g => g.rows), ['先出方案：关']);
  f.type('》审阅'); assert.deepEqual(f.groups().flatMap(g => g.rows), ['打开本轮审阅']);
  f.key('Enter'); await tick(); assert.equal(reviewed, 1);
  f.api.open(); f.type('>model');
  assert.deepEqual(f.groups().flatMap(g => g.rows), ['切换模型…'], 'English names and aliases match too');
  let modalAtClick = null; f.ids.get('btn-composer-model').onClick = () => { modalAtClick = !!f.ctx.document.querySelector(MODAL); };
  f.key('Enter'); await tick();
  assert.equal(f.ids.get('btn-composer-model').clicks, 1); assert.equal(modalAtClick, false, 'pressed after the panel closed');
  f.api.open(); f.type('>no such thing'); assert.deepEqual(f.groups(), [{ label: '', note: '没有匹配的命令', rows: [] }]);
  f.type('>只看'); f.key('Enter'); await tick(); assert.deepEqual(f.calls.slice(-1), ['needs-me:true']);
  f.api.open(); f.type(''); assert.deepEqual(f.groups()[0].label, '需要我', 'clearing the prefix returns to the default view');
  // A click stops at the row so a document click handler never sees a removed row.
  f.type('>工作流'); const row = f.rows()[0]; const click = row.fire('click'); await tick();
  assert.equal(click.stopped, true); assert.equal(f.ids.get('btn-sidebar-workflows').clicks, 1);
});

test('keyboard: arrows wrap, IME is left alone, Esc and ⌘K close and restore focus', async () => {
  const f = fixture({ recent: RECENT(), actionable: NEEDS() });
  f.api.open(); const count = f.rows().length;
  f.key('ArrowUp'); assert.equal(f.selected(), f.rows()[count - 1], 'wraps to the end');
  f.key('ArrowDown'); assert.equal(f.selected(), f.rows()[0], 'wraps to the start');
  for (const mods of [{ isComposing: true }, { keyCode: 229 }]) {
    const enter = f.key('Enter', mods), down = f.key('ArrowDown', mods), esc = f.key('Escape', mods);
    assert.equal(enter.defaultPrevented || down.defaultPrevented || esc.defaultPrevented, false);
  }
  assert.equal(f.api.isOpen(), true, 'Esc during composition only cancels the composition'); assert.equal(f.selected(), f.rows()[0]); assert.deepEqual(f.opened, []);
  // Typing while composing does not filter until the composition ends.
  f.input().value = 'zz'; f.input().fire('input', { isComposing: true }); assert.equal(f.groups()[0].label, '需要我');
  f.input().fire('compositionend'); assert.equal(f.groups()[0].note, '没有匹配的会话、项目或命令');
  const cancel = f.panel().fire('cancel'); assert.equal(cancel.defaultPrevented, true, 'native dialog cancel is left to the keydown handler');
  const esc = f.key('Escape'); assert.equal(esc.defaultPrevented && esc.stopped, true);
  assert.equal(f.api.isOpen(), false); assert.equal(f.panel(), null);
  assert.equal(f.ctx.document.activeElement, f.before); assert.equal(f.before.focusCalls.at(-1).preventScroll, true);
  f.api.open(); f.key('k', { metaKey: true }); assert.equal(f.api.isOpen(), false, '⌘K toggles the panel closed');
  f.api.open(); f.type('rel'); f.key('F', { metaKey: true, shiftKey: true });
  assert.equal(f.api.isOpen(), false); assert.deepEqual(f.searches.at(-1), ['rel', 'closed', 'chat-input-text']);
  f.api.open(); f.type('>new'); f.key('F', { metaKey: true, shiftKey: true }); assert.deepEqual(f.searches.at(-1)[0], '', 'command text is not carried into search');
  f.api.open(); f.key('K', { metaKey: true, shiftKey: true }); await tick();
  assert.deepEqual(f.jumps, ['closed'], '⌘⇧K closes the panel, then jumps');
  f.api.open(); f.key('ArrowDown'); f.key('Enter'); await tick();
  assert.deepEqual(f.opened.at(-1), ['q', 'closed']); assert.equal(f.focusComposer.length, 1);
  f.rail.openResult = 'attend'; f.api.open(); f.key('Enter'); await tick();
  assert.equal(f.focusComposer.length, 1, 'a located waiting card keeps its own focus');
});

test('guards: modals block opening, composer popovers close first, menu and shortcuts share one handler', async () => {
  const f = fixture({ recent: [], actionable: [] });
  f.state.modal = true;
  assert.equal(f.api.open(), false); assert.equal(f.winKey('k', { metaKey: true }).defaultPrevented, false); assert.equal(f.panel(), null);
  f.state.modal = false;
  f.popover.hidden = false;
  assert.equal(f.winKey('k', { metaKey: true }).defaultPrevented, true);
  assert.equal(f.popover.hidden, true, 'the non-modal composer popover closed before the panel opened');
  assert.equal(f.api.isOpen(), true);
  f.api.close(); assert.equal(f.ctx.document.activeElement, f.ids.get('btn-composer-model'), 'focus returns to the control that owned the popover');
  assert.equal(f.winKey('K', { metaKey: true, shiftKey: true }).defaultPrevented, true); await tick();
  assert.deepEqual(f.jumps, ['closed']);
  f.api.open(); assert.equal(f.api.open(), true); assert.equal(f.ctx.document.body.children.filter(c => c.className === 'jump-palette').length, 1, 'a second open keeps one panel');
  assert.equal(f.winKey('k', { metaKey: true }).defaultPrevented, false, 'the page shortcut does not reopen over itself');
  f.api.close();
  f.options.rail = () => null; f.api.init(f.options);
  assert.equal(f.winKey('K', { metaKey: true, shiftKey: true }).defaultPrevented, false, 'without the shared rail ⌘⇧K stays native');
  f.api.open(); assert.equal(f.groups()[0].note, '正在读取会话状态…'); f.api.close();
});

test('selected text and side chat: captured before the input takes focus, listed only while usable', async () => {
  const f = fixture({ recent: RECENT(), actionable: NEEDS() }), ran = []; let snapshot = { text: 'words' }, sideReason = '';
  const row = (id, zh, en, available = () => true) => ({ id, zh, en, aliases: 'side chat quote', available, run: () => { ran.push([id, f.ctx.document.querySelector(MODAL) ? 'modal-open' : 'closed']); return true; } });
  f.options.selection = () => ({ capture() { ran.push(['capture', f.ctx.document.activeElement.id]); return snapshot; }, commands: held => held ? [row('quote-selection', '引用所选文字', 'Quote selected text'), row('side-chat-selection', '旁问所选文字', 'Side chat about selected text', () => !sideReason)] : [] });
  f.options.sideChat = () => ({ commands: () => [row('side-chat', '旁问当前会话', 'Side chat about this conversation', () => !sideReason)] }); f.api.init(f.options);
  const label = '所选文字', group = name => f.groups().find(item => item.label === name), key = id => f.rows().find(item => item.dataset.key === `command:${id}`);
  f.api.open(); assert.deepEqual(ran, [['capture', 'chat-input-text']]); assert.equal(f.groups()[0].label, '需要我', 'what needs the user stays first'); assert.equal(f.groups()[1].label, label);
  assert.ok(key('quote-selection') && key('side-chat-selection')); key('quote-selection').fire('click'); await tick(); assert.deepEqual(ran.at(-1), ['quote-selection', 'closed']);
  f.api.open(); f.type('旁问'); assert.ok(key('side-chat') && key('side-chat-selection')); f.type('>旁问'); key('side-chat').fire('click'); await tick(); assert.deepEqual(ran.at(-1), ['side-chat', 'closed']);
  sideReason = 'Loop'; f.api.open(); assert.equal(key('side-chat-selection'), undefined); assert.ok(key('quote-selection')); f.type('>旁问'); assert.equal(f.rows().length, 0); f.api.close();
  sideReason = ''; snapshot = null; f.api.open(); assert.equal(group(label), undefined, 'no stale passage from the last time'); f.type('>'); assert.equal(key('quote-selection'), undefined); assert.ok(key('side-chat')); f.api.close();
});

test('score and key labels', () => {
  const { score, keys } = fixture().api;
  assert.equal(score('rel', 'Release'), 4); assert.equal(score('rel', 'pre-release'), 3); assert.equal(score('rel', 'unreleased'), 2);
  assert.equal(score('rel', 'Hotfix', 'release train'), 1); assert.equal(score('rel', 'Hotfix', 'ops'), 0);
  assert.equal(score('方案', '先出方案：开'), 2); assert.equal(score('先出', '先出方案：开'), 4);
  assert.equal(keys('mod+shift+k', true), '⌘⇧K'); assert.equal(keys('mod+shift+k', false), 'Ctrl+Shift+K'); assert.equal(keys('mod+,', false), 'Ctrl+,');
});
