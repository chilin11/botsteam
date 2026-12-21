'use strict';
// "@" references in the composer: workspace files and turns of this chat, inserted
// as visible plain text only. IME, Escape and Enter never lose or send the draft;
// an incomplete, unavailable or foreign-workspace file list is "unconfirmed".
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
const assert = require('node:assert/strict'), { test } = require('node:test');
const web = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');

class El {
  constructor(document, tag = 'div') { this.ownerDocument = document; this.tagName = tag.toUpperCase(); this.children = []; this.attributes = {}; this.listeners = {}; this.dataset = {}; this.hidden = false; this._text = ''; this.className = ''; this.value = ''; this.selectionStart = 0; this.selectionEnd = 0; this.events = []; }
  set textContent(v) { this._text = String(v); this.children = []; }
  get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
  append(...cs) { this.children.push(...cs); }
  replaceChildren(...cs) { this._text = ''; this.children = [...cs]; }
  contains(n) { return n === this || this.children.some(c => c.contains?.(n)); }
  setAttribute(k, v) { this.attributes[k] = String(v); } removeAttribute(k) { delete this.attributes[k]; }
  addEventListener(k, fn) { (this.listeners[k] ||= []).push(fn); }
  emit(k, ev = {}) { for (const fn of this.listeners[k] || []) fn(ev); }
  dispatchEvent(ev) { this.events.push(ev.type); this.emit(ev.type, ev); return true; }
  setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; }
  focus() { this.ownerDocument.activeElement = this; }
  click() { this.emit('click', {}); }
}
function load() {
  const document = {}; document.createElement = tag => new El(document, tag);
  const context = { window: {}, document, Event: class { constructor(type) { this.type = type; } } };
  vm.createContext(context); vm.runInContext(web('mentions.js'), context);
  return { M: context.window.BotsTeamMentions, document };
}
const { M } = load();

function fixture({ files = ['src/main.go', 'src/app.js', 'docs/含 空格/文件.go', 'README.md'], status = 'ready', complete = true, key = 'K', stateKey = 'K', turns, lang = 'zh' } = {}) {
  const { M, document } = load(), input = new El(document, 'textarea'), menu = new El(document, 'section'); menu.hidden = true;
  let refreshes = 0, language = lang, enabled = true;
  const state = { key: stateKey, status, files, complete };
  const ui = new M(input, menu, { language: () => language, enabled: () => enabled, fileKey: () => key, files: () => state, refreshFiles: () => refreshes++,
    turns: () => turns || [{ id: 'r1', number: 1, title: '搭建登录页' }, { id: 'r3', number: 3, title: '修复样式' }] });
  const type = (text, caret = text.length) => { input.value = text; input.setSelectionRange(caret, caret); input.emit('input', {}); };
  const key_ = (k, extra = {}) => { const ev = { key: k, preventDefault() { this.prevented = true; }, stopPropagation() { this.stopped = true; }, ...extra }; ev.handled = ui.keydown(ev); return ev; };
  const options = () => menu.children.filter(c => c.className.startsWith('mention-option'));
  return { ui, input, menu, type, key: key_, options, state, refreshes: () => refreshes, setLanguage: v => { language = v; }, setEnabled: v => { enabled = v; } };
}

test('trigger: "@" starts a word (not an e-mail); a quoted token may hold spaces until its closing quote', () => {
  assert.equal(M.trigger('see @src/ma', 11).query, 'src/ma');
  assert.equal(M.trigger('@', 1).start, 0);
  assert.equal(M.trigger('mail a@b.c', 10), null, 'e-mail addresses never open the menu');
  assert.equal(M.trigger('@src/a.js done', 14), null, 'a finished reference is not reopened');
  assert.equal(JSON.stringify(M.trigger('看看 @"含 空', 9)), JSON.stringify({ start: 3, query: '含 空', quoted: true }));
  assert.equal(M.trigger('@"a b" x', 8), null);
  assert.equal(M.trigger('（@第', 3).query, '第', 'full-width punctuation is a word boundary');
  assert.equal(M.formatFile('src/main.go'), '@src/main.go');
  assert.equal(M.formatFile('docs/含 空格/文件.go'), '@"docs/含 空格/文件.go"');
  assert.equal(M.formatTurn(3, false), '@第3轮'); assert.equal(M.formatTurn(3, true), '@turn-3');
});

test('fuzzy ranks basename prefix first and filters 2000 files well under 200 ms', () => {
  const files = [];
  for (let i = 0; i < 2000; i++) files.push(`pkg/module${i % 40}/sub${i % 7}/file_${i}.ts`);
  files.push('web/composer.js', 'docs/composer-notes.md', 'web/app.js');
  assert.deepEqual([...M.fuzzy(files, 'composer', 3)], ['web/composer.js', 'docs/composer-notes.md']);
  assert.equal(M.fuzzy(files, 'wcjs', 1)[0], 'web/composer.js', 'in-order subsequence still matches');
  M.fuzzy(files, 'f'); // first call builds the lowercase cache
  let worst = 0;
  for (const q of ['file_1999', 'm39', 'zz', 'p/m/s/f', 'ts']) { const at = performance.now(); M.fuzzy(files, q); worst = Math.max(worst, performance.now() - at); }
  assert.ok(worst < 200, `worst filter ${worst.toFixed(1)} ms`);
  const cold = [...files], start = performance.now(); M.fuzzy(cold, 'file'); assert.ok(performance.now() - start < 200, 'a cold list too');
});

test('typing "@" lists files and turns; Enter only chooses, inserting visible plain text and an input event', () => {
  const f = fixture();
  f.type('请看 @ma');
  assert.equal(f.menu.hidden, false);
  assert.deepEqual(f.options().map(o => o.children[0].textContent), ['src/main.go']);
  f.type('请看 @');
  assert.deepEqual(f.options().map(o => o.children[0].textContent).slice(-2), ['第 3 轮', '第 1 轮'], 'turns follow files, newest first');
  f.type('请看 @ma和后文', 6);
  const enter = f.key('Enter');
  assert.equal(enter.handled, true); assert.equal(enter.prevented, true, 'an open menu never sends');
  assert.equal(f.input.value, '请看 @src/main.go 和后文'); assert.equal(f.input.selectionStart, 16);
  assert.equal(f.menu.hidden, true); assert.deepEqual(f.input.events, ['input'], 'draft save and send state follow the normal input path');
  f.type('改 @含');
  f.key('Tab');
  assert.equal(f.input.value, '改 @"docs/含 空格/文件.go" ', 'paths with spaces are quoted');
  f.type('回到 @3'); f.key('ArrowDown'); f.key('ArrowUp');
  assert.equal(f.options()[0].attributes['aria-selected'], 'true');
  f.key('Enter'); assert.equal(f.input.value, '回到 @第3轮 ');
  assert.doesNotMatch(web('mentions.js'), /\/api\/|fetch\(|readFile|attachments?\./, 'no file content is read or attached');
});

test('IME composition never opens the menu; Escape keeps the typed text and stays closed for that "@"', () => {
  const f = fixture();
  f.input.emit('compositionstart'); f.input.value = '@m'; f.input.setSelectionRange(2, 2); f.input.emit('input', { isComposing: true });
  assert.equal(f.menu.hidden, true, 'no menu while composing');
  assert.equal(f.key('Enter', { isComposing: true }).handled, false, 'IME Enter belongs to the IME');
  f.input.emit('compositionend'); assert.equal(f.menu.hidden, false, 'opens once the composition ends');
  const esc = f.key('Escape');
  assert.equal(esc.handled, true); assert.equal(esc.stopped, true); assert.equal(f.menu.hidden, true); assert.equal(f.input.value, '@m');
  f.type('@ma'); assert.equal(f.menu.hidden, true, 'the dismissed "@" stays dismissed while typing on');
  assert.equal(f.key('Enter').handled, false, 'with the menu closed Enter is the composer’s again');
  f.type('@ma @s'); assert.equal(f.menu.hidden, false, 'a new "@" opens again');
  f.setEnabled(false); f.type('@s'); assert.equal(f.menu.hidden, true, 'disabled composers (Loop chats) get no menu');
});

test('an incomplete, unavailable or other-workspace list is unconfirmed and never borrowed', () => {
  const capped = fixture({ files: Array.from({ length: 5000 }, (_, i) => `f${i}.js`), complete: true });
  capped.type('@f49'); assert.match(capped.menu.textContent, /超过 5000 条上限，未确认/);
  const partial = fixture({ complete: false }); partial.type('@x'); assert.match(partial.menu.textContent, /未确认：没列出的文件不代表不存在/);
  const down = fixture({ status: 'unavailable' }); down.type('@ma');
  assert.equal(down.options().filter(o => o.className.includes('is-file')).length, 0); assert.match(down.menu.textContent, /文件列表不可用，未确认；不会改用其他工作区/);
  const other = fixture({ key: 'chat-B', stateKey: 'chat-A' }); other.type('@ma');
  assert.equal(other.options().filter(o => o.className.includes('is-file')).length, 0, 'another workspace’s list is never shown');
  assert.match(other.menu.textContent, /读取中，未确认/); assert.equal(other.refreshes(), 1);
  other.type('@mai'); assert.equal(other.refreshes(), 1, 'one re-list per key, not per keystroke');
  const en = fixture({ lang: 'en', status: 'unavailable' }); en.type('@');
  assert.match(en.menu.textContent, /unavailable \(unconfirmed\); no other workspace is used/);
  en.key('Enter'); assert.equal(en.input.value, '@turn-3 ');
});

test('app wiring: "@" runs first in the composer keys, turns use absolute ordinals only, files come from the actual workspace list', () => {
  const app = web('app.js'), html = web('index.html');
  const keydown = app.slice(app.indexOf('function handleComposerKeydown('), app.indexOf('let pluginsUI;'));
  assert.ok(keydown.indexOf('mentionsUI?.keydown(event)') < keydown.indexOf('composerHistory?.keydown') && keydown.indexOf('mentionsUI?.keydown(event)') < keydown.indexOf('handleSendOrStop'));
  assert.match(app, /turns: \(\) => \{ const win = currentWindow\(\); return win \? [^\n]*win\.ordinal\(task\.id\)[^\n]*\.filter\(turn => turn\.number > 0\) : \[\]; \}/, 'unknown ordinals are dropped, never a local index');
  assert.match(app, /function mentionFileKey\(\) \{ return currentProject \? JSON\.stringify\(\[currentProject\.id, draftKey\(\), sessionWorkspace \? sessionWorkspace\.viewState\(\)\.key/);
  assert.match(app, /mentionFiles = \{key, status, files: [^\n]*complete: status === "ready" && \(files \|\| \[\]\)\.length < 5000\}/);
  for (const branch of ['if (unusable) { renderFileList([], "unavailable", key);', 'if (workspaceMissing?.files(res.ok, res.status, files)) { renderFileList([], "unavailable", key);']) assert.ok(app.includes(branch), branch);
  assert.ok(html.indexOf('src="mentions.js"') > 0 && html.indexOf('src="mentions.js"') < html.indexOf('src="app.js"'));
  assert.match(html, /<section class="mention-menu" id="mention-menu" role="listbox"[^>]*hidden><\/section>\s*<textarea id="chat-input-text"[^>]*aria-controls="slash-commands mention-menu"/);
});

// The "@" file cache under chat switches: a list is stored only under the project, chat and workspace
// (key + selection token) it was requested for; a failed read says "unavailable", never "loading" forever.
function filesHarness() {
  const app = web('app.js'), source = app.slice(app.indexOf('  let fileListNotice = 0;'), app.indexOf('  function renderFileList('));
  assert.ok(source.includes('async function loadFiles'));
  const h = { conv: 'A', version: 1, views: { A: { key: 'legacy:P', selector: null, blocked: '' } }, notices: [], rendered: [], requests: [] };
  h.ws = {
    viewState: () => h.views[h.conv], token: () => `${h.views[h.conv].key}#${h.version}`,
    ready: async () => ({ ...h.views[h.conv], projectID: 'P', conversationID: h.conv }),
    unusable: v => !v ? '' : v.stale ? 'stale' : v.pending ? 'status_pending' : v.blocked || '', reason: code => code,
  };
  h.api = url => new Promise((resolve, reject) => h.requests.push({ url, resolve, reject }));
  const make = new Function('h', `
    let currentProject = {id:'P'}, currentLang = 'zh', fileListSequence = 0, fileListLoading = 0, noticeVersion = 0;
    let mentionFiles = {key: '', status: 'loading', files: [], complete: false};
    const isDirectoryless = () => false, t = k => k === 'filesLoadError' ? '无法加载文件：' : k, sessionWorkspace = h.ws, apiFetch = url => h.api(url);
    const window = {BotsTeamWorkspace: {isRemote: () => false}, BotsTeamSessionWorkspace: {query: s => s ? '&binding_id=' + s.binding_id : ''}}, document = {querySelector: () => null};
    const workspaceMissing = null, sshRecover = () => null;
    const mentionFileKey = () => JSON.stringify(['P', h.conv, sessionWorkspace.viewState().key]);
    function showNotice(message) { noticeVersion++; h.notices.push(message); return noticeVersion; }
    function renderFileList(files, status = 'ready', key = mentionFileKey()) { mentionFiles = {key, status, files: status === 'ready' ? files : [], complete: status === 'ready'}; h.rendered.push([key, status, [...files]]); }
    ${source}
    return {loadFiles, mention: () => mentionFiles, key: mentionFileKey, bump: () => fileListSequence++};
  `);
  return Object.assign(h, make(h));
}
const flush = async () => { for (let i = 0; i < 6; i++) await Promise.resolve(); };
const ok = body => ({ ok: true, status: 200, json: async () => body });
function mentionsFor(h) {
  const { M, document } = load(), input = new El(document, 'textarea'), menu = new El(document, 'section'); menu.hidden = true;
  let refreshes = 0;
  const ui = new M(input, menu, { language: () => 'zh', fileKey: () => h.key(), files: () => h.mention(), refreshFiles: () => refreshes++, turns: () => [] });
  return { ui, menu, refreshes: () => refreshes, type: text => { input.value = text; input.setSelectionRange(text.length, text.length); input.emit('input', {}); } };
}

test('race: the main folder list of the chat left behind never fills the "@" cache of a chat whose workspace is still unconfirmed', async () => {
  const h = filesHarness();
  const load = h.loadFiles(); await flush();
  assert.equal(h.requests.length, 1); assert.equal(h.requests[0].url, '/api/files?project_id=P');
  // Switch to chat B while A's read is in flight; B's workspace status is still pending, which keeps the
  // shared view and fires no view change (session-workspace keepShared), so nothing bumped the sequence.
  h.conv = 'B'; h.views.B = { key: 'pending:P:B', selector: null, blocked: '', pending: true };
  h.requests[0].resolve(ok(['main-only.go'])); await load;
  assert.deepEqual(h.rendered, [], 'the late list is dropped');
  assert.deepEqual(h.mention(), { key: '', status: 'loading', files: [], complete: false });
  const m = mentionsFor(h); m.type('@main');
  assert.equal(m.ui.items.filter(item => item.kind === 'file').length, 0, 'no main-folder file is offered in chat B');
  assert.match(m.menu.textContent, /文件列表读取中，未确认/);
  // Once B resolves to its own worktree, its own list is stored under its own key.
  h.views.B = { key: 'wt:P:B:7:1:1', selector: { binding_id: '7' }, blocked: '' };
  const again = h.loadFiles(); await flush();
  assert.equal(h.requests[1].url, '/api/files?project_id=P&binding_id=7');
  h.requests[1].resolve(ok(['wt-only.go'])); await again;
  assert.deepEqual(h.mention(), { key: JSON.stringify(['P', 'B', 'wt:P:B:7:1:1']), status: 'ready', files: ['wt-only.go'], complete: true });
});

test('race: leaving and coming back (A → B → A) still drops the old read: the selection token changed', async () => {
  const h = filesHarness();
  const load = h.loadFiles(); await flush();
  h.conv = 'B'; h.views.B = { key: 'legacy:P', selector: null, blocked: '' }; h.version++;
  h.conv = 'A'; h.version++;
  h.requests[0].resolve(ok(['a.go'])); await load;
  assert.deepEqual(h.rendered, [], 'same key, different selection token');
  // The key written is the one of the request, even when a later chat shares the same workspace view.
  const next = h.loadFiles(); await flush(); h.requests[1].resolve(ok(['a.go'])); await next;
  assert.deepEqual(h.rendered, [[JSON.stringify(['P', 'A', 'legacy:P']), 'ready', ['a.go']]]);
  // A conversation switch bumps the sequence too (selectConversation): dropped even without a key change.
  const third = h.loadFiles(); await flush(); h.bump(); h.requests[2].resolve(ok(['x.go'])); await third;
  assert.equal(h.rendered.length, 1);
});

test('a failed or unreachable list makes "@" say unavailable for that workspace; a failure for a chat already left changes nothing', async () => {
  const h = filesHarness(), key = JSON.stringify(['P', 'A', 'legacy:P']);
  let load = h.loadFiles(); await flush();
  h.requests[0].resolve({ ok: false, status: 500, json: async () => ({ error: 'disk busy' }) }); await load;
  assert.deepEqual(h.mention(), { key, status: 'unavailable', files: [], complete: false });
  assert.deepEqual(h.notices, ['无法加载文件：disk busy']); assert.deepEqual(h.rendered, [], 'the panel keeps its last list');
  const m = mentionsFor(h); m.type('@d');
  assert.match(m.menu.textContent, /当前工作区文件列表不可用，未确认；不会改用其他工作区/); assert.doesNotMatch(m.menu.textContent, /读取中/);
  assert.equal(m.refreshes(), 0, 'an unavailable answer is an answer, not a reason to re-list on every key');
  load = h.loadFiles(); await flush(); h.requests[1].reject(new TypeError('Failed to fetch')); await load;
  assert.equal(h.mention().status, 'unavailable'); assert.equal(h.notices.at(-1), '无法加载文件：Failed to fetch');
  // The read fails after the user moved on: nothing is written under either chat, no stale notice.
  load = h.loadFiles(); await flush();
  h.conv = 'C'; h.views.C = { key: 'blocked:P:C:closed', selector: null, blocked: 'closed' };
  h.requests[2].resolve({ ok: false, status: 500, json: async () => ({ error: 'late' }) }); await load;
  assert.equal(h.mention().key, key); assert.equal(h.notices.length, 2);
  // A closed or quarantined workspace lists nothing and is unavailable under its own key, with no request.
  await h.loadFiles();
  assert.equal(h.requests.length, 3);
  assert.deepEqual(h.rendered.at(-1), [JSON.stringify(['P', 'C', 'blocked:P:C:closed']), 'unavailable', []]);
});

test('switching chats or projects drops the in-flight list, closes the menu and lets the new chat ask once', () => {
  const app = web('app.js');
  const select = app.slice(app.indexOf('  function selectConversation('), app.indexOf('  function renderConversationRail('));
  const bump = select.indexOf('++fileListSequence'), sync = select.indexOf('sessionWorkspace?.sync();');
  assert.ok(bump > 0 && bump < sync && select.indexOf('mentionsUI?.reset();') < sync, 'the old read is fenced before the new chat’s workspace is resolved');
  assert.match(select, /const relist = !!fileListLoading && fileListLoading === fileListSequence, listed = \+\+fileListSequence;/);
  assert.match(select, /if \(relist && listed === fileListSequence && !isDirectoryless\(\)\) scheduleWorkspaceRefresh\(\);/, 'a dropped read is replaced (debounced) unless the view change already re-listed');
  assert.match(app, /getFileEditor\(\)\.reset\(\);\n\s*fileListSequence\+\+; mentionsUI\?\.reset\(\);/, 'project switches too');
  assert.match(app, /function renderFileList\(files, status = "ready", key = mentionFileKey\(\)\) \{\n[^\n]*\n\s*mentionFiles = \{key, status,/);
  const f = fixture({ key: 'chat-B', stateKey: 'chat-A' });
  f.type('@ma'); assert.equal(f.refreshes(), 1);
  f.ui.reset(); assert.equal(f.menu.hidden, true);
  f.type('@ma'); assert.equal(f.refreshes(), 2, 'after a switch the pending request is forgotten, so a dropped read is asked for again');
  f.key('Escape'); f.ui.reset(); f.type('@ma'); assert.equal(f.menu.hidden, false, 'a dismissal does not follow into another chat');
});
