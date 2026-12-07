'use strict';
// web/activity.js: live thinking tail (24-character chunks, 100 ms coalescing, settle once).
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm'), assert = require('node:assert/strict'), { test } = require('node:test');
class Element {
  constructor(tag = 'div') { this.tagName = tag; this.children = []; this.parentNode = null; this.dataset = {}; this.attributes = {}; this.listeners = {}; this._text = ''; this.hidden = false; this.classList = { add() {}, toggle() {} }; }
  get textContent() { return this._text + this.children.map(child => child.textContent).join(''); }
  set textContent(value) { this.replaceChildren(); this._text = String(value); }
  append(...children) { children.forEach(child => this.appendChild(child)); }
  appendChild(child) { return this.insertBefore(child, null); }
  insertBefore(child, before) { if (child === before) return child; child.remove(); const i = before ? this.children.indexOf(before) : this.children.length; this.children.splice(i, 0, child); child.parentNode = this; return child; }
  remove() { if (this.parentNode) { this.parentNode.children.splice(this.parentNode.children.indexOf(this), 1); this.parentNode = null; } }
  replaceChildren(...children) { for (const child of [...this.children]) child.remove(); this._text = ''; this.append(...children); }
  setAttribute(key, value) { this.attributes[key] = value; }
  addEventListener(key, fn) { this.listeners[key] = fn; }
  find(cls) { if ((this.className || '').split(' ').includes(cls)) return this; for (const c of this.children) { const f = c.find(cls); if (f) return f; } return null; }
}
function load() {
  const clock = { now: 1000, timers: [] }, renders = [];
  const FakeDate = class extends Date { static now() { return clock.now; } };
  const c = { window: { BotsTeamMessages: { render(target, text) { renders.push(text); target.textContent = `md:${text}`; } } }, document: { createElement: tag => new Element(tag), hidden: false },
    Date: FakeDate, setTimeout: (fn, ms) => { const t = { fn, at: clock.now + ms }; clock.timers.push(t); return t; }, clearTimeout: t => { clock.timers = clock.timers.filter(x => x !== t); } };
  vm.createContext(c);
  for (const file of ['dom.js', 'turn-changes.js', 'activity.js']) vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'), c);
  const advance = ms => { clock.now += ms; for (const t of clock.timers.filter(t => t.at <= clock.now)) { clock.timers = clock.timers.filter(x => x !== t); t.fn(); } };
  return { A: c.window.BotsTeamActivity, clock, advance, renders, document: c.document };
}
const delta = (id, text, type = 'thinking_delta') => ({ id, task_id: 'task', run_id: 'run', type, payload: text });

test('the visible tail advances only in 24-character chunks or to a line end', () => {
  const { A } = load();
  assert.equal(A.THINKING_CHUNK, 24); assert.equal(A.THINKING_THROTTLE_MS, 100);
  assert.equal(A.thinkingVisible('x'.repeat(23)), 0);
  assert.equal(A.thinkingVisible('x'.repeat(50)), 48);
  assert.equal(A.thinkingVisible('x'.repeat(50), 48), 48, 'never re-chunks or moves back');
  assert.equal(A.thinkingVisible('x'.repeat(60), 48), 48); assert.equal(A.thinkingVisible('x'.repeat(72), 48), 72);
  assert.equal(A.thinkingVisible('abc\nde'), 4, 'a finished line is shown at once');
});

test('collapsed preview keeps the previous line until the new one has a full chunk', () => {
  const { A } = load();
  assert.equal(A.thinkingPreview('**Plan**\nshort', true), 'Plan');
  assert.equal(A.thinkingPreview(`Plan\n${'y'.repeat(30)}`, true), 'y'.repeat(30));
  assert.equal(A.thinkingPreview('z'.repeat(200), true), `…${'z'.repeat(119)}`, 'streaming shows the newest tail');
  assert.equal(A.thinkingPreview(`first\n${'w'.repeat(200)}`, false), 'w'.repeat(120), 'settled keeps the last line head');
});

test('completed blocks stop before an open code fence', () => {
  const { A } = load();
  assert.equal(A.completedBlocks('para one\n\npara two'), 10);
  assert.equal(A.completedBlocks('intro\n\n```js\nconst a = 1;\n\nconst b'), 7, 'blank line inside an open fence is not a boundary');
  assert.equal(A.completedBlocks('```\ncode\n```\n\nafter'), 14);
  assert.equal(A.completedBlocks('no boundary yet'), 0);
});

test('streaming renders coalesce to one per 100 ms and settling renders the full text once', () => {
  const { A, advance, clock, renders } = load(), p = new A.Projection(), out = new Element();
  const options = { english: true, live: true, status: 'running' };
  const row = () => out.children.find(child => (child.className || '').includes('activity-thinking'));
  p.ingest(delta(1, 'x'.repeat(30))); p.render(out, 'task', 'run', options);
  const header = row().children[0];
  assert.match(row().textContent, /Thinking/); assert.equal(row().find('activity-thinking-preview').textContent, 'x'.repeat(24));
  const preview = row().find('activity-thinking-preview');
  for (let i = 2; i <= 6; i++) { p.ingest(delta(i, 'x'.repeat(10))); p.render(out, 'task', 'run', options); }
  assert.equal(preview.textContent, 'x'.repeat(24), 'updates inside the 100 ms window are merged');
  assert.equal(clock.timers.length, 1, 'one pending coalesced render');
  advance(100);
  assert.equal(preview.textContent, 'x'.repeat(72), 'the merged render shows whole chunks of the latest text (80 chars → 72)');
  assert.equal(row().children[0], header, 'the header is updated in place, not rebuilt');
  assert.equal(row().find('activity-thinking-preview'), preview);
  p.ingest(delta(7, ' done.', 'text_delta')); p.render(out, 'task', 'run', { ...options });
  assert.equal(clock.timers.length, 0, 'settling cancels the pending timer');
  assert.match(row().textContent, /Thought/); assert.equal(row().find('activity-thinking-preview').textContent, 'x'.repeat(80).slice(0, 120));
});

test('expanded streaming appends finished blocks and settles to one Markdown render', () => {
  const { A, advance, renders } = load(), container = new Element('div'), entry = { kind: 'thinking', text: '', version: 0 };
  container.className = 'activity-row activity-thinking'; container._open = true;
  const options = { english: false, streaming: true };
  entry.text = 'first para\n\nsecond'; A.renderThinking(container, entry, options);
  const first = container.find('activity-thinking-blocks').children[0];
  assert.equal(first.textContent, 'md:first para\n\n'); assert.equal(container.find('activity-thinking-tail').textContent, 'second', 'an opened body shows every received character');
  entry.text += ' para continues here and more\n\n```js\nlet a\n\n'; A.renderThinking(container, entry, options);
  const blocks = container.find('activity-thinking-blocks').children;
  assert.equal(blocks[0], first, 'earlier blocks are never re-rendered');
  assert.equal(blocks.length, 2); assert.match(blocks[1].textContent, /second para continues/);
  assert.match(container.find('activity-thinking-tail').textContent, /^```js\nlet a/, 'the open fence stays plain text');
  renders.length = 0;
  A.renderThinking(container, entry, { english: false, streaming: false });
  assert.equal(renders.length, 1); assert.equal(renders[0], entry.text, 'settled output is the exact full text');
  assert.match(container.textContent, /已思考/);
  advance(1000);
});
