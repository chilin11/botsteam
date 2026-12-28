'use strict';
// Single keys on a focused approval card: Y = allow once, N = deny, Esc = back to the composer.
// Runs the actual prompts.js, approvals.js and notifications.js against a small DOM.
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
const assert = require('node:assert/strict'), { test } = require('node:test');
const web = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');
const settle = async (n = 8) => { for (let i = 0; i < n; i++) await new Promise(resolve => setImmediate(resolve)); };
const NOW = Date.parse('2026-12-25T10:00:00Z');

class El {
  constructor(document, tag = 'div') {
    Object.assign(this, { document, tagName: tag.toUpperCase(), children: [], parentNode: null, dataset: {}, attributes: {}, listeners: {}, _text: '', hidden: false, _disabled: false, className: '', scrollHeight: 20, clientHeight: 20 });
    const classes = () => new Set(this.className.split(' ').filter(Boolean));
    this.classList = { contains: c => classes().has(c), add: c => this.classList.toggle(c, true), remove: c => this.classList.toggle(c, false),
      toggle: (c, on) => { const s = classes(); if (on ?? !s.has(c)) s.add(c); else s.delete(c); this.className = [...s].join(' '); } };
  }
  set textContent(v) { this._text = String(v); this.children = []; }
  get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
  get parentElement() { return this.parentNode; }
  get disabled() { return this._disabled; }
  set disabled(v) { this._disabled = v; if (v && this.document.activeElement === this) this.document.activeElement = this.document.body; } // as Chromium does
  appendChild(c) { c.parentNode?.children.splice(c.parentNode.children.indexOf(c), 1); this.children.push(c); c.parentNode = this; return c; }
  append(...cs) { cs.forEach(c => this.appendChild(c)); }
  remove() {
    if (this.contains(this.document.activeElement)) this.document.activeElement = this.document.body;
    if (this.parentNode) this.parentNode.children.splice(this.parentNode.children.indexOf(this), 1); this.parentNode = null;
  }
  contains(n) { return n === this || this.children.some(c => c.contains(n)); }
  setAttribute(k, v) { this.attributes[k] = String(v); }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
  click() { if (!this.disabled) this.listeners.click?.forEach(fn => fn({})); }
  focus() { if (!this.disabled) this.document.activeElement = this; }
  scrollIntoView() { this.scrolled = (this.scrolled || 0) + 1; }
  querySelector(selector) { for (const c of this.children) { if (c.classList.contains(selector.slice(1))) return c; const hit = c.querySelector(selector); if (hit) return hit; } return null; }
}
const response = (data, status = 200) => ({ ok: status < 400, status, headers: { get: () => null }, json: async () => data });
const request = (id, extra = {}) => ({ id, task_id: 'task', run_id: 'run', project_id: 'p', employee_id: 'fe', capability: 'shell', resource: `echo ${id}`, reason: '', status: 'pending', run_allowed: true, expires_at: new Date(NOW + 90000).toISOString(), ...extra });

async function fixture({ ids = ['a'], requests = ids.map(id => request(id)), touch = false, platform = 'MacIntel' } = {}) {
  const documentListeners = {}, windowListeners = {}, posts = [], state = { now: NOW, modal: false, focused: true, touch, inView: true, lang: 'zh', resolve: null };
  const listen = map => (type, fn) => (map[type] ||= []).push(fn);
  const document = { visibilityState: 'visible', hasFocus: () => state.focused, addEventListener: listen(documentListeners), querySelector: () => (state.modal ? {} : null) };
  document.createElement = tag => new El(document, tag);
  document.body = new El(document, 'body'); document.activeElement = document.body;
  const banner = new El(document, 'section'), row = new El(document), tip = new El(document, 'span'), inbox = new El(document), composer = new El(document, 'textarea'), timeline = new El(document);
  row.className = 'approval-title-box'; tip.className = 'approval-tip'; row.append(tip); banner.append(row, inbox);
  document.getElementById = id => ({ 'approval-banner': banner, 'approval-inbox': inbox, 'chat-input-text': composer, 'chat-timeline': timeline })[id] || null;
  const server = { requests };
  const context = { document, navigator: { platform }, window: { addEventListener: listen(windowListeners), matchMedia: () => ({ matches: state.touch }), BotsTeamWorkspace: { isRemote: () => false, root: () => '/project' } },
    Date: class extends Date { static now() { return state.now; } }, confirm: () => { throw new Error('no shortcut reaches a confirmation'); },
    setInterval: () => 1, clearInterval() {}, setTimeout: () => 0, clearTimeout() {} };
  vm.createContext(context);
  for (const file of ['localize.js', 'prompts.js', 'approvals.js']) vm.runInContext(web(file), context);
  const api = async (url, init) => {
    if (init?.method !== 'POST') return response(server.requests);
    const id = url.split('/').at(-2); posts.push([id, init.body.allow, init.body.scope]);
    if (state.resolve) return state.resolve(id);
    server.requests = server.requests.filter(r => r.id !== id); return response({ ok: true });
  };
  const approvals = new context.window.BotsTeamApprovals({ api, language: () => state.lang, translate: key => key, project: () => ({ id: 'p' }), tasks: () => [{ id: 'task', title: 'T' }], task: () => ({ id: 'task', title: 'T' }),
    inView: () => state.inView, employees: () => [], employeeName: () => '', rail: () => null, questionInbox: () => null, questionDialog: () => null, permissionsManager: () => null, scheduleTimeline() {} });
  await approvals.poll();
  const down = (key, init = {}) => {
    const event = { key, code: /^[a-z]$/i.test(key) ? `Key${key.toUpperCase()}` : key, target: document.activeElement, prevented: false, stopped: false, preventDefault() { this.prevented = this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; }, ...init };
    for (let el = event.target; el && !event.stopped; el = el.parentNode) el.listeners.keydown?.forEach(fn => fn(event));
    return event;
  };
  const up = (key, code = `Key${key.toUpperCase()}`) => documentListeners.keyup.forEach(fn => fn({ key, code }));
  const press = (key, init) => { const event = down(key, init); up(key); return event; };
  return { document, state, posts, server, approvals, composer, timeline, banner, down, up, press, blur: () => windowListeners.blur.forEach(fn => fn({})), card: (id = 'a') => approvals.cards.get(id), advance: ms => { state.now += ms; } };
}

test('Y allows once, N denies, through the card’s own buttons; wider grants get no key', async () => {
  for (const [key, allow] of [['y', true], ['Y', true], ['n', false]]) {
    const f = await fixture(); f.card().card.focus();
    const event = f.press(key); await settle();
    assert.deepEqual(f.posts, [['a', allow, 'once']]); assert.equal(event.prevented && event.stopped, true);
    assert.equal(f.document.activeElement, f.composer, 'nothing left: back to the composer');
  }
  const f = await fixture(), ref = f.card();
  assert.deepEqual([...ref.choices], [false, true, 'run', 'project']);
  assert.deepEqual(Array.from(ref.buttons, b => b.dataset.key), ['N', 'Y', undefined, undefined]);
  assert.deepEqual(Array.from(ref.buttons, b => b.attributes['aria-keyshortcuts']), ['N', 'Y', undefined, undefined]);
  assert.deepEqual(Array.from(ref.buttons, b => b.textContent), ['拒绝', '仅这一次', '本轮允许', '此项目始终允许'], 'keycaps never enter the label');
  ref.buttons[3].focus(); f.press('y'); await settle();
  assert.deepEqual(f.posts, [['a', true, 'once']], 'Y never means the focused wider grant');
});

test('Esc only hands the focus back and does not reach the drawer handlers', async () => {
  const f = await fixture(); f.card().card.focus();
  const event = f.down('Escape'); await settle();
  assert.equal(f.document.activeElement, f.composer); assert.equal(event.stopped, true); assert.deepEqual(f.posts, []); assert.equal(f.approvals.cards.size, 1);
  f.composer.disabled = true; f.card().card.focus(); f.down('Escape');
  assert.equal(f.document.activeElement, f.timeline, 'an unavailable composer falls back to the timeline');
});

test('zero requests outside a card, and a new card never takes the focus', async () => {
  const f = await fixture();
  assert.equal(f.document.activeElement, f.document.body, 'arrival does not focus');
  for (const el of [f.document.body, f.composer, f.timeline, f.banner]) { el.focus(); for (const key of ['y', 'n']) assert.equal(f.press(key).prevented, false); }
  f.composer.focus(); f.server.requests = [request('a'), request('b')]; await f.approvals.poll();
  assert.equal(f.approvals.cards.size, 2); assert.equal(f.document.activeElement, f.composer); assert.deepEqual(f.posts, []);
});

test('combinations, repeats, IME, text fields, dialogs, hidden or blurred windows and other chats are ignored', async () => {
  const f = await fixture(), ref = f.card(); ref.card.focus();
  const input = new El(f.document, 'input'), editable = new El(f.document); editable.isContentEditable = true;
  for (const init of [{ ctrlKey: true }, { metaKey: true }, { altKey: true }, { shiftKey: true }, { repeat: true }, { isComposing: true }, { keyCode: 229 }, { defaultPrevented: true }]) for (const key of ['y', 'n', 'Escape']) f.press(key, init);
  ref.card.append(input, editable);
  for (const el of [input, editable]) { el.focus(); f.press('y'); }
  ref.card.focus();
  f.state.modal = true; f.press('y'); f.state.modal = false;
  f.state.focused = false; f.press('y'); f.state.focused = true;
  f.document.visibilityState = 'hidden'; f.press('y'); f.document.visibilityState = 'visible';
  f.state.inView = false; f.press('y'); f.state.inView = true;
  assert.equal(f.press('a').prevented, false, 'other keys stay native');
  await settle(); assert.deepEqual(f.posts, []); assert.equal(f.document.activeElement, ref.card);
  f.press('y'); await settle(); assert.equal(f.posts.length, 1, 'ignored presses leave no lock behind');
});

test('two cards: a quick second Y does nothing; the next needs a release and 600 ms', async () => {
  const f = await fixture({ ids: ['a', 'b', 'c'] }); f.card('b').card.focus();
  f.down('y'); await settle();
  assert.deepEqual(f.posts.map(p => p[0]), ['b']); assert.equal(f.document.activeElement, f.card('c').card, 'the following card'); assert.equal(f.card('c').card.scrolled, 1);
  f.advance(700); f.down('y'); await settle(); assert.equal(f.posts.length, 1, 'still held, even without the repeat flag');
  f.up('y'); f.press('y'); await settle(); assert.equal(f.posts.length, 2, 'released and 600 ms passed');
  assert.equal(f.document.activeElement, f.card('a').card, 'wraps to the earlier card');
  f.advance(599); f.press('y'); await settle(); assert.equal(f.posts.length, 2);
  f.advance(1); f.press('n'); await settle();
  assert.deepEqual(f.posts, [['b', true, 'once'], ['c', true, 'once'], ['a', false, 'once']]); assert.equal(f.document.activeElement, f.composer);
});

test('the pause starts when the focus lands, not when the previous key went down', async () => {
  const f = await fixture({ ids: ['a', 'b'] }); let release;
  f.state.resolve = () => new Promise(resolve => { release = () => { f.server.requests = [request('b')]; resolve(response({ ok: true })); }; });
  f.card().card.focus(); f.press('y'); f.advance(5000); release(); await settle();
  assert.equal(f.document.activeElement, f.card('b').card);
  f.press('y'); await settle(); assert.equal(f.posts.length, 1, 'card b has only just been shown');
  f.advance(600); f.press('y'); await settle(); assert.equal(f.posts.length, 2);
});

test('a keyup lost to ⌘ or a window blur does not lock the keys', async () => {
  for (const release of [f => f.up('Meta', 'MetaLeft'), f => f.blur()]) {
    const f = await fixture({ ids: ['a', 'b'] }); f.card().card.focus(); f.down('y'); await settle();
    release(f); f.advance(600); f.press('y'); await settle(); assert.equal(f.posts.length, 2);
  }
});

test('a late response never takes a focus the user moved, and a removed card never slides to the next', async () => {
  const f = await fixture({ ids: ['a', 'b'] }); let release;
  f.state.resolve = () => new Promise(resolve => { release = () => { f.server.requests = [request('b')]; resolve(response({ ok: true })); }; });
  f.card().card.focus(); f.press('y'); f.timeline.focus(); release(); await settle();
  assert.equal(f.document.activeElement, f.timeline); assert.equal(f.approvals.cards.size, 1);
  const g = await fixture({ ids: ['a', 'b'] }); g.card().card.focus();
  g.server.requests = [request('b')]; await g.approvals.poll();
  assert.equal(g.document.activeElement, g.composer, 'expired elsewhere: not card b'); assert.deepEqual(g.posts, []);
});

test('expired: Y is dead and N works, and the focus survives the lock', async () => {
  const f = await fixture(), ref = f.card(); ref.buttons[1].focus();
  f.advance(90000); f.approvals.tick();
  assert.equal(f.document.activeElement, ref.card, 'the locked button hands the focus to its card');
  f.press('y'); await settle(); assert.deepEqual(f.posts, []);
  f.advance(600); f.press('n'); await settle(); assert.deepEqual(f.posts, [['a', false, 'once']]);
});

test('submitting, 409 and lost connections: both keys are dead until a fresh read, nothing is resent', async () => {
  for (const failure of [() => response({ error: 'handled' }, 409), () => { throw new Error('network down'); }]) {
    const f = await fixture(), ref = f.card(); let settlePost, releaseRead;
    f.state.resolve = () => new Promise((resolve, reject) => { settlePost = () => { try { resolve(failure()); } catch (error) { reject(error); } }; });
    ref.card.focus(); f.press('y');
    f.advance(700); f.press('y'); f.advance(700); f.press('n'); await settle(); assert.equal(f.posts.length, 1, 'submitting');
    f.approvals.o.api = () => new Promise(resolve => { releaseRead = () => resolve(response(f.server.requests)); });
    settlePost(); await settle(); assert.equal(ref.uncertain, true); assert.equal(f.document.activeElement, ref.card);
    f.advance(700); f.press('y'); f.advance(700); f.press('n'); await settle(); assert.equal(f.posts.length, 1, 'outcome unknown');
    releaseRead(); await settle(); assert.equal(ref.uncertain, false); assert.equal(ref.buttons[1].disabled, false);
    f.press('y'); await settle(); assert.equal(f.posts.length, 1, 'mashing does not decide at the moment it unlocks');
  }
});

test('mouse decisions continue the same way; touch never pops up the keyboard', async () => {
  const f = await fixture({ ids: ['a', 'b'] }), button = f.card().buttons[1]; button.focus(); button.click(); await settle();
  assert.equal(f.document.activeElement, f.card('b').card);
  const g = await fixture({ touch: true }), tapped = g.card().buttons[1]; tapped.focus(); tapped.click(); await settle();
  assert.equal(g.posts.length, 1); assert.equal(g.document.activeElement, g.document.body);
});

test('the title row names the locate shortcut once, for the keyboard in use', async () => {
  const f = await fixture(), hint = () => f.banner.querySelector('.approval-locate-hint');
  assert.equal(hint().textContent, '⌘⇧K 定位'); f.state.lang = 'en'; f.approvals.render(); assert.equal(hint().textContent, '⌘⇧K to locate');
  assert.equal(f.banner.querySelector('.approval-title-box').children.length, 2);
  const g = await fixture({ platform: 'Win32' });
  assert.equal(g.banner.querySelector('.approval-locate-hint').textContent, 'Ctrl+Shift+K 定位');
});

test('opening a notification focuses only an approval card, and not over the user’s own input', async () => {
  const open = async ({ kind = 'permission_pending', during = () => {}, modal = false } = {}) => {
    const listeners = {}, classes = { add() {}, remove() {} }, target = { focused: 0, classList: classes, scrollIntoView() {}, focus() { this.focused++; } };
    const entry = { id: 'x', kind, source_id: 'perm1', task_id: 't', project_id: 'p', conversation_id: 'c' };
    const sync = { record: { pending: [entry], items: [] }, view: () => ({ unread: 0, unreadActions: 0, pendingCount: 1, pending: [entry], results: [] }), poll: async () => {}, start() {}, input() {}, presenceTick() {}, markRead: async () => ({ ok: true }) };
    const window = { BotsTeamDom: { node: () => ({}) }, BotsTeamNotificationSync: { ACTION_KINDS: ['permission_pending', 'question_pending', 'credential_pending', 'loop_waiting'], MemoryStore: class {}, Sync: function () { return sync; }, readPrefs: () => ({}) }, addEventListener: (type, fn) => (listeners[type] ||= []).push(fn) };
    const document = { visibilityState: 'visible', getElementById: () => null, addEventListener() {}, querySelector: selector => (selector.startsWith('dialog') ? (modal ? {} : null) : target) };
    const context = { window, document, setTimeout: () => 0, clearTimeout() {}, setInterval() {} };
    vm.runInNewContext(web('notifications.js'), context);
    const fire = (type, event) => listeners[type].forEach(fn => fn({ isTrusted: true, ...event }));
    window.BotsTeamNotifications.init({ api: async () => response({}), language: () => 'zh', notice() {}, hideModal() {}, showModal() {}, navigate: async () => true, refreshActions: async () => during(fire) });
    assert.equal(await window.BotsTeamNotifications.openPending('x'), true);
    return target.focused;
  };
  assert.equal(await open(), 1); assert.equal(await open({ kind: 'question_pending' }), 0, 'questions keep their own controls');
  assert.equal(await open({ modal: true }), 0);
  assert.equal(await open({ during: fire => fire('input') }), 0, 'typing while the chat loads keeps the caret');
  assert.equal(await open({ during: fire => fire('pointerdown') }), 0); assert.equal(await open({ during: fire => fire('keydown', { key: 'Tab' }) }), 0);
  assert.equal(await open({ during: fire => { fire('keydown', { key: 'Meta' }); fire('input', { isTrusted: false }); } }), 1, 'a restored draft or the shortcut’s own keys do not count');
});

test('key hints use theme colours only, never resize a button and stay off touch screens', () => {
  const css = web('prompts.css'), block = css.slice(css.indexOf('/* Keyboard hints.'), css.indexOf('@media(max-height:650px)'));
  assert.match(block, /:focus-within button\[data-key\]:not\(:disabled\)::after \{[^}]*position:absolute/);
  assert.match(block, /@media\(hover:none\)[^\n]*approval-locate-hint \{ display:none; \}[^\n]*::after \{ content:none; \}/);
  assert.doesNotMatch(block, /#[0-9a-f]{3,8}\b|\b(?:rgb|hsl|oklch|color)a?\(|animation|transition/i);
});
