'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.resolve(__dirname, '..');
const read = file => fs.readFileSync(path.join(root, file), 'utf8');

function dom() {
  class Element {
    constructor(tag) { this.tagName = tag; this.children = []; this.listeners = {}; this.hidden = false; this.textContent = '';
      this.classes = new Set(); this.isConnected = false; this.parentNode = null; this.attrs = {}; this.focused = false; }
    set className(value) { this.classes = new Set(String(value).split(/\s+/).filter(Boolean)); }
    get className() { return [...this.classes].join(' '); }
    get classList() { const c = this.classes; return { add: v => c.add(v), remove: v => c.delete(v), contains: v => c.has(v) }; }
    setAttribute(k, v) { this.attrs[k] = v; }
    addEventListener(type, fn) { this.listeners[type] = fn; }
    append(...nodes) { for (const n of nodes) { n.parentNode = this; n.isConnected = this.isConnected; this.children.push(n); } }
    insertBefore(node, ref) { node.parentNode = this; node.isConnected = true; this.children.splice(this.children.indexOf(ref), 0, node);
      const mark = n => { n.isConnected = true; n.children.forEach(mark); }; mark(node); }
    querySelector(sel) { const cls = sel.slice(1); const walk = n => { for (const c of n.children) { if (c.classes.has(cls)) return c; const hit = walk(c); if (hit) return hit; } return null; }; return walk(this); }
    focus() { this.focused = true; }
    click() { this.listeners.click?.(); }
    get offsetWidth() { return 1; }
  }
  const wrapper = new Element('div'); wrapper.isConnected = true;
  const island = new Element('div'); island.className = 'dispatcher-island'; wrapper.append(island);
  const pane = new Element('div'), add = new Element('button'), settings = new Element('button');
  const clicks = [];
  settings.click = () => { clicks.push('settings'); pane.classes.add('is-list'); };
  add.click = () => clicks.push('add');
  const byId = { 'pane-providers': pane, 'btn-provider-new': add, 'btn-sidebar-settings': settings };
  const document = { createElement: tag => new Element(tag), querySelector: sel => (sel === '.dispatcher-island' ? island : null), getElementById: id => byId[id] || null };
  const timers = [];
  const window = {};
  vm.runInNewContext(read('web/model-gate.js'), { window, document, setTimeout: fn => timers.push(fn) });
  const flush = () => { while (timers.length) timers.shift()(); };
  return { gate: window.BotsTeamModelGate, wrapper, island, clicks, flush };
}

test('setup card appears only for a project target without a resolved model', () => {
  const d = dom();
  d.gate.sync({ project: { id: 'p' }, employee: { id: 'bot', model_id: 'm' } });
  const card = d.wrapper.children[0];
  assert.equal(card.id, 'model-setup-card');
  assert.equal(card.hidden, true);
  assert.equal(d.gate.blocks(), false);
  for (const ready of [{ project: null, employee: { id: 'bot', model_id: '' } }, { project: { id: 'p' }, employee: null }]) {
    d.gate.sync(ready); assert.equal(card.hidden, true); assert.equal(d.gate.blocks(), false);
  }
  d.gate.sync({ project: { id: 'p' }, employee: { id: 'bot', model_id: '' } });
  assert.equal(card.hidden, false);
  assert.equal(d.wrapper.children.length, 2, 'card is created once, before the composer');
  assert.match(card.querySelector('.model-setup-title').textContent, /还没有可用的模型/);
  d.gate.sync({ project: { id: 'p' }, employee: { id: 'bot' }, english: true });
  assert.match(card.querySelector('.model-setup-action').textContent, /Add model service/);
});

test('send gate keeps the draft, focuses the action and opens the add-provider chooser', () => {
  const d = dom();
  d.gate.sync({ project: { id: 'p' }, employee: { id: 'bot', model_id: '' } });
  assert.equal(d.gate.blocks(), true);
  const card = d.wrapper.children[0], action = card.querySelector('.model-setup-action');
  assert.equal(action.focused, true);
  assert.equal(card.classList.contains('is-attention'), true);
  action.click(); d.flush();
  assert.deepEqual(d.clicks, ['settings', 'add']);
});

test('composer and send path are wired without growing app.js', () => {
  assert.match(read('web/composer.js'), /BotsTeamModelGate\?\.sync\(\{employee,project,english:/);
  assert.match(read('web/app.js'), /allowSend\(desc, activeTaskIDs\.size > 0\) === false \|\| window\.BotsTeamModelGate\?\.blocks\(\)\) return;/);
  assert.match(read('web/app.js'), /onProviders:[\s\S]{0,300}loadEmployees\(\); \/\/ re-resolve default\/fallback models/);
  // A slower, older roster response must not undo a newer resolved one (would re-block sending).
  assert.match(read('web/app.js'), /generation=loadEmployees\.generation=\(loadEmployees\.generation\|\|0\)\+1;[\s\S]{0,200}generation!==loadEmployees\.generation\)return;/);
  const html = read('web/index.html');
  assert.ok(html.includes('href="model-gate.css"') && html.indexOf('src="model-gate.js"') < html.indexOf('src="app.js"'));
});

test('engine status summaries are localized by exact match only', () => {
  const window = {};
  const sandbox = { window, document: { createElement: () => ({}) }, console };
  sandbox.globalThis = sandbox;
  vm.runInNewContext(read('web/messages.js'), sandbox);
  const summary = (window.BotsTeamMessageProjection || window.BotsTeamMessages).engineSummary;
  assert.equal(summary('No model configured: add a model service in Settings → Providers, then send again', false), '未配置模型：请在 设置 → 服务商 添加模型服务后重新发送');
  assert.equal(summary('Execution failed before a final result', true), 'Execution failed before a final result');
  assert.equal(summary('Execution failed before a final result, model said', false), 'Execution failed before a final result, model said');
  assert.equal(summary('toString', false), 'toString');
  const go = read('internal/engine/lifecycle.go');
  for (const line of ['Execution failed before a final result', 'No model configured: add a model service in Settings → Providers, then send again', 'Not executed: upstream was interrupted by the user']) assert.ok(go.includes(`"${line}"`), line);
});
