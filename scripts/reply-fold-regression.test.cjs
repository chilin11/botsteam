'use strict';
// web/reply-fold.js: long settled replies fold with an explicit expand; streaming replies never fold.
const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const path = require('path');
const vm = require('vm');

function load() {
  class ClassList { constructor() { this.set = new Set(); } toggle(name, on) { if (on) this.set.add(name); else this.set.delete(name); } remove(name) { this.set.delete(name); } contains(name) { return this.set.has(name); } }
  class Element {
    constructor(tag) { this.tag = tag; this.classList = new ClassList(); this.hidden = false; this.attributes = {}; this.listeners = {}; this.isConnected = true; this.textContent = ''; this.scrollHeight = 0; }
    setAttribute(name, value) { this.attributes[name] = value; }
    addEventListener(type, fn) { this.listeners[type] = fn; }
    after(node) { this.next = node; }
    click() { this.listeners.click?.(); }
  }
  const window = {};
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/reply-fold.js'), 'utf8'), { window, document: { createElement: tag => new Element(tag) } });
  return { fold: window.BotsTeamReplyFold, Element };
}

test('a tall settled reply folds and the toggle expands and collapses it', () => {
  const { fold, Element } = load(); const target = new Element('div'); target.scrollHeight = 2000;
  fold.apply(target, { key: 'task_1', settled: true, english: true });
  assert.ok(target.classList.contains('reply-folded'));
  assert.equal(target.next.hidden, false); assert.equal(target.next.textContent, 'Show full reply');
  target.next.click();
  assert.ok(!target.classList.contains('reply-folded')); assert.equal(target.next.textContent, 'Collapse'); assert.equal(target.next.attributes['aria-expanded'], 'true');
  fold.apply(target, { key: 'task_1', settled: true, english: true }); // re-render keeps the reader's choice
  assert.ok(!target.classList.contains('reply-folded'));
  target.next.click(); assert.ok(target.classList.contains('reply-folded'));
});

test('streaming and short replies are never folded', () => {
  const { fold, Element } = load(); const live = new Element('div'); live.scrollHeight = 5000;
  fold.apply(live, { key: 'task_live', settled: false });
  assert.ok(!live.classList.contains('reply-folded')); assert.equal(live.next.hidden, true);
  const short = new Element('div'); short.scrollHeight = fold.FOLD_ABOVE - 1;
  fold.apply(short, { key: 'task_short', settled: true });
  assert.ok(!short.classList.contains('reply-folded')); assert.equal(short.next.hidden, true);
});

test('index.html loads the fold module and its stylesheet', () => {
  const html = fs.readFileSync(path.join(__dirname, '../web/index.html'), 'utf8');
  assert.match(html, /<script src="reply-fold\.js"><\/script>/);
  assert.match(html, /<link rel="stylesheet" href="reply-fold\.css">/);
  assert.ok(html.indexOf('reply-fold.js') < html.indexOf('src="app.js"'));
});
