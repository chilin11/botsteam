// Guards for the P0 front-end performance quick wins: each skip must keep the
// visible result of the work it skips (same text, same anchor, same DOM state).
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm'), assert = require('node:assert/strict'), {test} = require('node:test');
const web = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');

test('native Browser ignores transcript-only mutations but still follows overlays, layout and the timeline element itself', () => {
  const frames = [];
  const inside = {}, timeline = {contains: node => node === timeline || node === inside}, body = {}, drawer = {};
  let observer;
  const c = {window: {addEventListener() {}}, document: {body, getElementById: id => id === 'chat-timeline' ? timeline : null, querySelectorAll: () => []}, requestAnimationFrame: fn => { frames.push(fn); return frames.length; }};
  c.MutationObserver = c.window.MutationObserver = class { constructor(fn) { observer = fn; } observe() {} };
  vm.createContext(c); vm.runInContext(web('browser.js'), c);
  const browser = new c.window.BotsTeamNativeBrowser({slot: () => null, visible: () => true, onState() {}, text: (_, en) => en, context: () => ({})});
  browser.init();
  const scheduled = records => { browser.frame = null; frames.length = 0; observer(records); return frames.length; };
  assert.equal(scheduled([{type: 'childList', target: inside}, {type: 'attributes', target: inside}]), 0, 'streaming transcript changes');
  assert.equal(scheduled([{type: 'childList', target: timeline}]), 0, 'messages appended to the timeline');
  assert.equal(scheduled([{type: 'attributes', target: timeline}]), 1, 'timeline class/style/hidden can move things');
  assert.equal(scheduled([{type: 'childList', target: inside}, {type: 'attributes', target: drawer}]), 1, 'any outside record reschedules');
  assert.equal(scheduled([{type: 'childList', target: body}]), 1, 'body-level overlays');
  assert.equal(scheduled(undefined), 1, 'unknown notifications keep the old behaviour');
});

class Target {
  constructor() { this.listeners = new Map(); this.nodeType = 1; this.children = []; this.isConnected = true; }
  addEventListener(name, fn) { const list = this.listeners.get(name) || []; list.push(fn); this.listeners.set(name, list); }
  removeEventListener(name, fn) { this.listeners.set(name, (this.listeners.get(name) || []).filter(item => item !== fn)); }
  fire(type, data = {}) { for (const fn of this.listeners.get(type) || []) fn({type, target: this, ...data}); }
  closest() { return null; }
}
function scrollFixture(raf) {
  let time = 1000, top = 0, measures = 0;
  const win = new Target(), frames = []; win.getComputedStyle = () => ({overflowY: 'visible'});
  if (raf) { win.requestAnimationFrame = fn => { frames.push(fn); return frames.length; }; win.cancelAnimationFrame = () => { frames.length = 0; }; }
  const c = {window: win, Date}; vm.createContext(c); vm.runInContext(web('chat-scroll.js'), c);
  const el = new Target(); el.scrollHeight = 2100; el.clientHeight = 100; el.ownerDocument = new Target();
  const nodes = Array.from({length: 10}, (_, i) => { const n = new Target(); n.parentElement = el; n.y = i * 200; n.getBoundingClientRect = () => ({top: n.y - top, bottom: n.y - top + 150, height: 150}); return n; });
  el.children = nodes;
  el.contains = node => node === el || nodes.includes(node);
  el.getBoundingClientRect = () => ({top: 0, bottom: el.clientHeight, height: el.clientHeight});
  el.querySelectorAll = () => { measures++; return nodes; };
  Object.defineProperty(el, 'scrollTop', {get: () => top, set: value => { top = Math.max(0, Math.min(value, el.scrollHeight - el.clientHeight)); }});
  const ctl = new win.BotsTeamChatScroll.FollowController(el, {window: win, now: () => time, remember: true});
  ctl.begin('A'); ctl.end(true);
  const scroll = to => { el.fire('wheel', {deltaY: to - top || -1, deltaX: 0}); el.scrollTop = to; el.fire('scroll'); };
  return {ctl, el, nodes, frames, scroll, measures: () => measures, flush: () => { for (const fn of frames.splice(0)) fn(); }, tick: ms => { time += ms; }};
}

test('reading-anchor capture runs at most once per frame and yields the same anchor as inline capture', () => {
  const inline = scrollFixture(false), framed = scrollFixture(true);
  for (const f of [inline, framed]) for (const to of [1500, 1300, 1210, 1010]) f.scroll(to);
  assert.equal(inline.measures(), 4, 'without rAF every gesture scroll still measures inline');
  assert.equal(framed.measures(), 0); assert.equal(framed.frames.length, 1, 'one frame is queued for a burst of scroll events');
  framed.flush();
  assert.equal(framed.measures(), 1);
  assert.equal(framed.nodes.indexOf(framed.ctl.anchor.node), inline.nodes.indexOf(inline.ctl.anchor.node)); assert.equal(framed.ctl.anchor.offset, inline.ctl.anchor.offset);
  assert.equal(framed.ctl.anchor.node, framed.nodes[5], 'the first visible reading node');
});

test('explicit anchors win over a queued capture; save and render begin use a fresh anchor before the frame', () => {
  const f = scrollFixture(true);
  f.scroll(1500); const title = f.nodes[3]; f.ctl.hold(title); f.flush();
  assert.equal(f.ctl.anchor.node, title, 'a disclosure hold set after the scroll is not overwritten');
  f.tick(2000); f.scroll(1210); f.ctl.anchor = {node: f.nodes[2], offset: 5}; f.flush();
  assert.equal(f.ctl.anchor.node, f.nodes[2], 'external anchors (member history) are kept');
  f.tick(2000); f.scroll(1010); const before = f.measures();
  f.ctl.begin('A'); assert.equal(f.measures(), before + 1, 'a render begins from the current reading node'); assert.equal(f.ctl.anchor.node, f.nodes[5]); f.ctl.end(true);
  f.flush(); assert.equal(f.measures(), before + 1, 'the queued frame has nothing left to do');
  f.tick(2000); f.scroll(810); f.ctl.leave();
  assert.equal(f.ctl.saved.get('A').bottom, false); assert.equal(f.measures(), before + 2, 'leaving saves the position read now, not a stale anchor');
  f.flush(); assert.equal(f.measures(), before + 2);
});

class El {
  constructor(tag = 'div') { this.tagName = tag; this.children = []; this.listeners = {}; this.attributes = {}; this.dataset = {}; this.className = ''; this.value = ''; }
  appendChild(e) { this.children.push(e); return e; }
  append(...e) { this.children.push(...e); }
  replaceChildren(...e) { this.children = [...e]; }
  setAttribute(k, v) { this.attributes[k] = v; }
  getAttribute(k) { return this.attributes[k]; }
  removeAttribute(k) { delete this.attributes[k]; }
  addEventListener(k, f) { this.listeners[k] = f; }
  insertBefore(e, before) { const i = this.children.indexOf(before); this.children.splice(i < 0 ? this.children.length : i, 0, e); return e; }
  focus() {} select() {} querySelector() { return null; }
  set textContent(v) { this._text = v; this.children = []; } get textContent() { return (this._text || '') + this.children.map(c => c.textContent || '').join(''); }
}

test('conversation rail rebuilds only when something it shows changed', () => {
  let lang = 'en';
  const c = {window: {}, document: {createElement: tag => new El(tag)}, localStorage: {getItem: () => null, setItem() {}}, setTimeout() {}};
  vm.createContext(c); vm.runInContext(web('conversations.js'), c);
  const ui = new c.window.BotsTeamConversations({api: async () => ({}), project: () => ({id: 'A'}), language: () => lang, icon() {}, notice() {}, onSelect() {}, rerender() {}});
  ui.scope = 'A'; ui.list = Array.from({length: 7}, (_, i) => ({id: `c${i}`, project_id: 'A', title: `Chat ${i}`})); ui.selected = 'c0';
  const rail = new El(), head = () => rail.children[0], rows = () => rail.children.find(el => el.id === 'project-conversation-rows').children;
  ui.render(rail, new Set(), new Set()); const first = head();
  ui.render(rail, new Set(), new Set()); assert.equal(head(), first, 'identical snapshot keeps the DOM');
  ui.render(rail, new Set(['c1']), new Set()); assert.notEqual(head(), first, 'running state changes rebuild'); assert.match(rows()[1].className, /is-running/);
  let current = head(); ui.render(rail, new Set(['c1']), new Set()); assert.equal(head(), current);
  ui.list[2] = {...ui.list[2], title: 'Renamed'}; ui.render(rail, new Set(['c1']), new Set()); assert.notEqual(head(), current, 'titles rebuild');
  current = head(); ui.list[3].active_count = 1; ui.render(rail, new Set(['c1']), new Set()); assert.notEqual(head(), current, 'in-place active_count changes rebuild (archive/delete guards)');
  current = head(); ui.render(rail, new Set(['c1']), new Set(['c4'])); assert.notEqual(head(), current, 'cleanup state rebuilds');
  current = head(); lang = 'zh'; ui.render(rail, new Set(['c1']), new Set(['c4'])); assert.notEqual(head(), current, 'language rebuilds');
  current = head(); ui.busy = true; ui.render(rail, new Set(['c1']), new Set(['c4'])); assert.notEqual(head(), current, 'busy disables actions'); ui.busy = false;
  current = head(); ui.selected = 'c5'; ui.render(rail, new Set(['c1']), new Set(['c4'])); assert.notEqual(head(), current, 'selection rebuilds');
  current = head(); ui.editing = 'c0'; ui.render(rail, new Set(['c1']), new Set(['c4'])); const editing = head();
  assert.notEqual(editing, current); ui.render(rail, new Set(['c1']), new Set(['c4'])); assert.notEqual(head(), editing, 'renaming keeps the original rebuild/refocus behaviour');
  ui.editing = ''; ui.render(rail, new Set(), new Set());
  const more = () => rail.children.find(el => el.className === 'conversation-more');
  assert.equal(rows().length, 6, 'five recent plus the selected older chat');
  more().listeners.click({detail: 1}); assert.equal(rows().length, 7);
  more().listeners.click({detail: 1}); assert.equal(rows().length, 6);
  more().listeners.click({detail: 1}); assert.equal(rows().length, 7, 'expanded locally');
  ui.showOlder = false; ui.render(rail, new Set(), new Set()); assert.equal(rows().length, 6, 'a locally painted list is never mistaken for the last full render');
});

test('last-activity time uses the cached formatter and keeps the exact toLocaleTimeString text', () => {
  const c = {window: {BotsTeamActivity: {describe: () => ({title: 'Edit', outcome: 'done'})}}, document: {createElement: tag => new El(tag)}};
  vm.createContext(c); vm.runInContext(web('messages.js'), c);
  const ui = new c.window.BotsTeamConversationUI();
  for (const english of [true, false]) for (const at of [Date.UTC(2026, 0, 1, 0, 5, 9), Date.UTC(2026, 6, 15, 13, 45, 0), Date.UTC(2026, 11, 31, 23, 59, 59)]) {
    const ref = {card: new El('article'), authorInfo: new El('div'), typingCursor: {style: {}}, lastActivityLabel: new El('span')};
    ui.update(ref, {kind: 'reply', task: {id: 't', phase: ''}, runID: 'r', images: [], status: 'running', text: '', activity: {kind: 'tool'}, lastActivity: {at, tool: 'edit', ended: true, error: false}}, english);
    const clock = new Date(at).toLocaleTimeString(english ? 'en-GB' : 'zh-CN', {hour12: false});
    assert.equal(ref.lastActivityLabel.textContent, `${english ? 'Last observed' : '最近活动'}：Edit · done · ${clock}`);
    assert.equal(ref.presenceTime.textContent, `· ${clock}`); assert.equal(ref.presenceTime.title, ref.lastActivityLabel.textContent);
  }
});

test('diff search waits for typing to pause; Enter applies a pending query before moving', async () => {
  class Node {
    constructor(tag) { this.tagName = tag; this.children = []; this.listeners = {}; this.dataset = {}; this.style = {}; this.attributes = {}; this.value = ''; this._text = '';
      const set = new Set(); this.classes = set; this.classList = {add: (...v) => v.forEach(x => set.add(x)), remove: (...v) => v.forEach(x => set.delete(x)), toggle: (x, on) => (on ?? !set.has(x)) ? set.add(x) : set.delete(x), contains: x => set.has(x)}; }
    set textContent(v) { this._text = String(v); this.children = []; } get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
    append(...n) { this.children.push(...n); } appendChild(n) { this.children.push(n); return n; } prepend(...n) { this.children.unshift(...n); }
    replaceChildren(...n) { this.children = n; } insertBefore(n) { this.children.unshift(n); return n; }
    setAttribute(k, v) { this.attributes[k] = v; } removeAttribute(k) { delete this.attributes[k]; } getAttribute(k) { return this.attributes[k]; }
    addEventListener(k, f) { (this.listeners[k] ||= []).push(f); } fire(k, e = {}) { for (const f of this.listeners[k] || []) f({preventDefault() {}, stopPropagation() {}, ...e}); }
    querySelector() { return null; } querySelectorAll() { return []; } scrollIntoView() {} closest() { return null; } focus() {} select() {}
    all() { return [this, ...this.children.flatMap(c => c.all ? c.all() : [])]; }
  }
  const elements = new Map(), timers = [];
  const el = id => { if (!elements.has(id)) elements.set(id, new Node('div')); return elements.get(id); };
  const ctx = {window: {}, document: {getElementById: el, createElement: tag => new Node(tag), querySelectorAll: () => []}, navigator: {}, confirm: () => true,
    setTimeout: (fn, ms) => { const t = {fn, ms}; timers.push(t); return t; }, clearTimeout: t => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); }};
  vm.createContext(ctx); vm.runInContext(web('file-editor.js'), ctx);
  const diff = ['@@ -1,4 +1,4 @@', ' alpha one', '-alpha two', '+beta two', ' alpha three'].join('\n');
  const reply = body => ({ok: true, status: 200, json: async () => body});
  const editor = new ctx.window.BotsTeamFileEditor({api: async url => url.startsWith('/api/diff/sources') ? reply({is_git: true, has_turn_ref: false, commits: []}) : url.startsWith('/api/diff?') ? reply({status: 'modified', diff, additions: 1, deletions: 1}) : url.includes('workspace-safety') ? reply({}) : reply({content: 'x', version: 'v'}),
    project: () => ({id: 'A', root: '/tmp/a'}), language: () => 'en', translate: k => k, notice() {}, workbench: () => null, markdownOptions: () => ({})});
  await editor.open('a.txt', 'diff'); for (let i = 0; i < 5; i++) await new Promise(resolve => setImmediate(resolve));
  const nodes = () => el('diff-viewer').all(), input = nodes().find(n => n.className === 'diff-search-input'), count = nodes().find(n => n.className === 'diff-search-count');
  assert.ok(input, 'diff search box rendered');
  const hits = () => nodes().filter(n => n.classes.has('is-search-hit')).length, current = () => nodes().filter(n => n.classes.has('is-search-current'));
  timers.length = 0;
  for (const text of ['a', 'al', 'alpha']) { input.value = text; input.fire('input'); }
  assert.equal(hits(), 0, 'no row pass per keystroke'); assert.equal(timers.length, 1); assert.equal(timers[0].ms, 120);
  timers.shift().fn(); assert.equal(hits(), 3); assert.equal(count.textContent, '1/3');
  input.fire('keydown', {key: 'Enter'}); assert.equal(count.textContent, '2/3', 'Enter still moves immediately');
  input.value = 'beta'; input.fire('input'); assert.equal(hits(), 3, 'old highlights until the pause');
  input.fire('keydown', {key: 'Enter'}); assert.equal(timers.length, 0, 'Enter consumed the pending search');
  assert.equal(hits(), 1); assert.equal(count.textContent, '1/1'); assert.equal(current().length, 1);
});
