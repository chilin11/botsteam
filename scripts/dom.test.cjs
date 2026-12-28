const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const assert = require('node:assert/strict');
const { test } = require('node:test');
const read = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');

test('shared DOM builders keep textContent-only semantics', () => {
  const made = [];
  const element = (tag, ns) => { const el = { tag, ns, attrs: {}, setAttribute(k, v) { this.attrs[k] = v; } }; made.push(el); return el; };
  const c = { window: {}, document: { createElement: tag => element(tag), createElementNS: (ns, tag) => element(tag, ns) } };
  vm.createContext(c); vm.runInContext(read('dom.js'), c);
  const { node, svg, pick } = c.window.BotsTeamDom;
  assert.equal(Object.isFrozen(c.window.BotsTeamDom), true);
  const a = node('p', 'x', '<b>literal</b>');
  assert.deepEqual([a.tag, a.className, a.textContent], ['p', 'x', '<b>literal</b>']);
  const b = node('span');
  assert.equal(b.className, ''); assert.equal('textContent' in b, false, 'no text argument leaves text untouched');
  assert.equal(node('i', '', '').textContent, '', 'an empty string is still written');
  const s = svg('path', { d: 'M0 0', width: 16 });
  assert.equal(s.ns, 'http://www.w3.org/2000/svg'); assert.deepEqual(s.attrs, { d: 'M0 0', width: 16 });
  assert.equal(pick(true, '中', 'en'), 'en'); assert.equal(pick(false, '中', 'en'), '中');
});

test('modules using BotsTeamDom load after dom.js and no longer carry their own copy', () => {
  const html = read('index.html'), order = name => html.indexOf(`src="${name}"`);
  assert.ok(order('dom.js') > 0);
  const users = fs.readdirSync(path.join(__dirname, '../web')).filter(file => file.endsWith('.js') && file !== 'dom.js' && /window\.BotsTeamDom/.test(read(file)));
  assert.ok(users.length >= 10, users.join(','));
  for (const file of ['message-selection.js', 'side-chat.js', 'tray-status.js']) assert.ok(users.includes(file) && order(file) > order('workbench.js') && order(file) < order('app.js'), `${file} loads between workbench.js and app.js`);
  for (const file of users) {
    assert.ok(order(file) > order('dom.js'), `${file} loads after dom.js`);
    assert.doesNotMatch(read(file), /const (node|el) ?= ?\(tag, ?(cls|className), ?text\) ?=>|const pick = \(english, zh, en\)/, file);
  }
});
