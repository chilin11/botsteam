'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { test } = require('node:test');
const { textMenuTemplate, attachTextMenu } = require('../desktop/text-menu.cjs');

const roles = items => items.map(item => item.type === 'separator' ? '-' : `${item.role}:${item.label}:${item.enabled}`);

test('selected chat text gets a native Copy menu; empty space and links stay quiet', () => {
  assert.deepEqual(roles(textMenuTemplate({ selectionText: 'You said this', editFlags: { canCopy: true } }, 'zh')), ['copy:复制:true']);
  assert.deepEqual(roles(textMenuTemplate({ selectionText: 'Bot reply', editFlags: { canCopy: true } }, 'en')), ['copy:Copy:true']);
  assert.deepEqual(textMenuTemplate({ selectionText: '', editFlags: {} }, 'en'), []);
  assert.deepEqual(textMenuTemplate({}, 'zh'), []);
});

test('text fields get cut, copy, paste and select all from the real edit flags', () => {
  const items = textMenuTemplate({ isEditable: true, selectionText: '', editFlags: { canCut: false, canCopy: false, canPaste: true, canSelectAll: true } }, 'en');
  assert.deepEqual(roles(items), ['cut:Cut:false', 'copy:Copy:false', 'paste:Paste:true', '-', 'selectAll:Select All:true']);
});

test('the main window pops the menu only when there is something to show, in the current language', () => {
  let handler, language = 'zh';
  const popups = [], window = { webContents: { on: (name, fn) => { assert.equal(name, 'context-menu'); handler = fn; } } };
  const Menu = { buildFromTemplate: template => ({ popup: options => popups.push({ template, options }) }) };
  attachTextMenu({ Menu, window, language: () => language });
  handler({}, { selectionText: '' });
  assert.equal(popups.length, 0);
  handler({}, { selectionText: '复制我', editFlags: { canCopy: true } });
  language = 'en'; handler({}, { selectionText: 'copy me', editFlags: { canCopy: true } });
  assert.deepEqual(popups.map(p => p.template[0].label), ['复制', 'Copy']);
  assert.equal(popups[0].options.window, window);
});

test('the desktop host wires the text menu and packages its module', () => {
  const main = fs.readFileSync(path.join(__dirname, '../desktop/main.cjs'), 'utf8');
  const pack = fs.readFileSync(path.join(__dirname, '../desktop/package.cjs'), 'utf8');
  assert.match(main, /attachTextMenu\(\{ Menu, window: win, language: \(\) => prefs\.language \}\)/);
  assert.match(pack, /'text-menu\.cjs'/);
});

test('selected text is clearly highlighted, never the hover/bubble surface colour', () => {
  const css = fs.readFileSync(path.join(__dirname, '../web/style.css'), 'utf8');
  const rules = [...css.matchAll(/(?:^|\n)\s*::selection\s*\{([^}]*)\}/g)].map(m => m[1]);
  assert.equal(rules.length, 1, 'one global selection rule');
  const background = rules[0].match(/background:\s*([^;]+);/)[1].trim();
  assert.doesNotMatch(background, /--bg-(active|hover|card)/, 'user bubbles use --bg-active, so that colour made selections invisible');
  const rgb = background.match(/^rgb\((\d+) (\d+) (\d+) \/ (\d+)%\)$/);
  assert.ok(rgb, background);
  const [r, g, b, alpha] = rgb.slice(1).map(Number);
  assert.ok(b - Math.max(r, g) >= 80 && alpha >= 30 && alpha <= 60, 'a distinct translucent blue that keeps text readable on dark and light themes');
});
