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
    click() { this.listeners.click?.({ stopPropagation() {} }); }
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
  vm.runInNewContext(read('web/employee-targets.js'), {window,document});
  vm.runInNewContext(read('web/model-gate.js'), { window, document, setTimeout: fn => timers.push(fn) });
  const flush = () => { while (timers.length) timers.shift()(); };
  return { gate: window.BotsTeamModelGate, wrapper, island, clicks, flush };
}

test('only an available member can start new work, including on legacy APIs', () => {
  const d = dom(), project={id:'p'};
  for(const employee of [{enabled:true,provider_id:'p',model_id:'m'},{provider_id:'p',model_id:'m'}]) {
    d.gate.sync({project,employee}); assert.equal(d.gate.blocks(),false);
  }
  d.gate.sync({project:null,employee:null}); assert.equal(d.gate.blocks(),false);
  for (const employee of [null,{enabled:false,provider_id:'p',model_id:'m'},{model_id:''},{provider_id:'default',model_id:'claude-sonnet-4'}]) {
    d.gate.sync({project,employee,team:true,english:true}); assert.equal(d.gate.blocks(),true);
    assert.match(d.wrapper.children[0].querySelector('.model-setup-title').textContent,/team coordinator/i);
  }
  assert.equal(d.wrapper.children.length,2);
});

test('SSH ACP reviewer can start ordinary work without gaining coordination', () => {
  const window = {};
  vm.runInNewContext(read('web/employee-targets.js'), {window});
  const targets = window.BotsTeamTargets.sshMCP(() => true, () => {});
  const reviewer = {id:'bot_reviewer', role:'reviewer', provider_id:'antigravity-acp', model_id:'gemini', tool_capabilities:['files','review']};
  assert.equal(targets.targetAvailable(reviewer), false);
  targets.setReady(true);
  assert.equal(targets.targetAvailable(reviewer), true);
  assert.equal(targets.teamAvailable(reviewer), false);
  assert.equal(targets.targetAvailable({...reviewer, tool_capabilities:['review']}), false);
});

test('loading is quiet, a failed roster read can retry, and a removed target can be changed', () => {
  const d = dom(), calls = [];
  const options = { project:{id:'p'}, english:true, needsProvider:true,
    retryRoster:()=>calls.push('retry'), chooseTarget:()=>calls.push('target'), openSettings:()=>calls.push('settings') };
  d.gate.sync({...options, rosterStatus:'loading'});
  const card = d.wrapper.children[0], action = card.querySelector('.model-setup-action');
  assert.equal(card.hidden,true);
  assert.equal(d.gate.blocks(),true);
  assert.equal(action.focused,false);

  d.gate.sync({...options, rosterStatus:'error'});
  assert.equal(card.hidden,false);
  assert.equal(action.textContent,'Retry');
  action.click();

  d.gate.sync(options);
  assert.match(card.querySelector('.model-setup-title').textContent,/no longer on the team/);
  assert.equal(action.textContent,'Choose conversation target');
  assert.equal(card.querySelector('.model-setup-provider').hidden,true);
  action.click();
  assert.deepEqual(calls,['retry','target']);

  const employee = {id:'replacement',provider_id:'p',model_id:'m',enabled:false};
  d.gate.sync({...options,employee});
  assert.match(card.querySelector('.model-setup-hint').textContent,/No model change is needed/);
  assert.equal(action.textContent,'Member settings');
  d.gate.sync({...options,employee:{...employee,enabled:true}});
  assert.equal(card.hidden,true);
  assert.equal(d.gate.blocks(),false);
});

test('setup identifies the disabled member and links to roles as well as the first-run provider chooser', () => {
  const d = dom(), settings=[];
  d.gate.sync({ project: { id:'p' }, employee:{id:'bot',enabled:false,model_id:''}, needsProvider:true, openSettings:(...args)=>settings.push(args) });
  assert.equal(d.gate.blocks(), true);
  const card = d.wrapper.children[0], action = card.querySelector('.model-setup-action');
  assert.equal(action.focused, true);
  assert.equal(card.classList.contains('is-attention'), true);
  action.click(); assert.deepEqual(settings,[['bots','bot']]); card.querySelector('.model-setup-provider').click(); d.flush();
  assert.deepEqual(d.clicks, ['settings', 'add']);
});

test('composer and send path are wired without growing app.js', () => {
  assert.match(read('web/composer.js'), /BotsTeamModelGate\?\.sync\(\{employee:member,/);
  assert.match(read('web/app.js'), /allowSend\(desc, !queueNext && activeTaskIDs\.size > 0\) === false \|\| window\.BotsTeamModelGate\?\.blocks\(\)\) return;/);
  assert.match(read('web/app.js'), /onProviders:[\s\S]{0,350}loadEmployees\(\);/);
  // A slower, older roster response must not undo a newer resolved one (would re-block sending).
  assert.match(read('web/app.js'), /generation=loadEmployees\.generation=\(loadEmployees\.generation\|\|0\)\+1;[\s\S]{0,200}generation === loadEmployees\.generation/);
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
  const go = read('internal/engine/finish_execution.go');
  for (const line of ['Execution failed before a final result', 'No model configured: add a model service in Settings → Providers, then send again', 'Not executed: upstream was interrupted by the user']) assert.ok(go.includes(`"${line}"`), line);
});
