'use strict';
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
const assert = require('node:assert/strict'), {test} = require('node:test');
const read = name => fs.readFileSync(path.join(__dirname, '../web', name), 'utf8');
function fixture(saved, blocked = false) {
  const storage = new Map(), styles = new Map(), elements = new Map(), writes = [], themes = [];
  if (saved !== undefined) storage.set('botsteam_typography', saved);
  for (const id of ['appearance-font-family', 'appearance-chat-size', 'appearance-code-size', 'appearance-chat-size-value', 'appearance-code-size-value', 'btn-appearance-reset', 'appearance-theme', 'appearance-storage-warning']) {
    elements.set(id, {id, value: '', hidden: true, listeners: {}, addEventListener(event, fn) {this.listeners[event] = fn;}});
  }
  const context = {window: {BotsTeamTheme: {apply: value => themes.push(value)}},
    document: {documentElement: {style: {setProperty: (k, v) => styles.set(k, v), removeProperty: k => styles.delete(k)}}, getElementById: id => elements.get(id)},
    localStorage: {getItem: k => {if (blocked) throw Error('blocked'); return storage.get(k) ?? null;}, setItem: (k, v) => {if (blocked) throw Error('blocked'); writes.push(k); storage.set(k, v);}}
  };
  vm.createContext(context); vm.runInContext(read('typography.js'), context);
  return {typography: context.window.BotsTeamTypography, storage, styles, elements, writes, themes};
}
test('typography restores synchronously before CSS without rewriting or networking on boot', () => {
  const f = fixture(JSON.stringify({family: 'serif', chatSize: 18, codeSize: 16}));
  assert.equal(f.styles.get('--chat-font-offset'), '5px'); assert.equal(f.styles.get('--code-font-offset'), '4px');
  assert.match(f.styles.get('--font-sans'), /Georgia/); assert.deepEqual(f.writes, []);
  const html = read('index.html');
  assert.ok(html.indexOf('src="typography.js"') < html.indexOf('rel="stylesheet"'));
  assert.ok(html.indexOf('appearance-settings.css') > html.indexOf('long-conversation.css'));
  assert.doesNotMatch(read('typography.js'), /fetch\(|\.zoom|setZoom|innerHTML/);
});
test('bad, missing and blocked preferences retain defaults', () => {
  for (const saved of [undefined, '{invalid', 'null', 'true', '{}', '[]', '"text"']) {
    const f = fixture(saved); assert.equal(f.typography.preference().chatSize, 13); assert.equal(f.typography.preference().codeSize, 12);
  }
  const f = fixture('{"chatSize":18}', true); assert.equal(f.typography.preference().chatSize, 13);
  assert.equal(f.typography.apply({chatSize: 18}), false); assert.equal(f.styles.get('--chat-font-offset'), '5px');
});
test('size bounds and enum-only font families reject unsafe/unusable values', () => {
  const f = fixture(); f.typography.apply({family: 'url(https://example.invalid)', chatSize: 1000, codeSize: -2});
  assert.equal(f.typography.preference().family, 'system'); assert.equal(f.styles.has('--font-sans'), false);
  assert.equal(f.typography.preference().chatSize, 22); assert.equal(f.typography.preference().codeSize, 10);
  for (const value of [null, true, false, '', '  ', 'NaN', 'Infinity', {}, []]) {
    f.typography.apply({chatSize: value, codeSize: value});
    assert.equal(f.typography.preference().chatSize, 13); assert.equal(f.typography.preference().codeSize, 12);
  }
  f.typography.apply({family: '__proto__', chatSize: '16.7', codeSize: '14'});
  assert.equal(f.typography.preference().family, 'system'); assert.equal(f.typography.preference().chatSize, 17);
});
test('sliders update immediately and independently, save and restore through reload', () => {
  const f = fixture(); f.typography.mount();
  const chat = f.elements.get('appearance-chat-size'); chat.value = '19'; chat.listeners.input();
  assert.equal(f.typography.preference().chatSize, 19); assert.equal(f.typography.preference().codeSize, 12);
  assert.equal(f.elements.get('appearance-chat-size-value').textContent, '19 px');
  const code = f.elements.get('appearance-code-size'); code.value = '16'; code.listeners.input();
  assert.equal(f.typography.preference().codeSize, 16); assert.equal(f.typography.preference().chatSize, 19);
  const restored = fixture(f.storage.get('botsteam_typography'));
  assert.equal(restored.typography.preference().chatSize, 19); assert.equal(restored.typography.preference().codeSize, 16);
  assert.equal(f.elements.get('appearance-storage-warning').hidden, true);
});
test('reset restores typography and theme but never changes language or provider configuration', () => {
  const f = fixture('{"family":"serif","chatSize":22,"codeSize":20}');
  f.storage.set('botsteam_lang', 'en'); f.typography.mount(); f.elements.get('btn-appearance-reset').listeners.click();
  assert.equal(f.typography.preference().chatSize, 13); assert.equal(f.typography.preference().codeSize, 12);
  assert.equal(f.styles.has('--font-sans'), false); assert.deepEqual(f.themes, ['dark']);
  assert.equal(f.elements.get('appearance-theme').value, 'dark'); assert.equal(f.storage.get('botsteam_lang'), 'en');
  assert.ok(f.writes.every(k => k === 'botsteam_typography'));
});
test('blocked storage shows a truthful session-only warning while changing the page', () => {
  const f = fixture(undefined, true); f.typography.mount();
  const font = f.elements.get('appearance-font-family'); font.value = 'serif'; font.listeners.change();
  assert.equal(f.elements.get('appearance-storage-warning').hidden, false); assert.match(f.styles.get('--font-sans'), /Georgia/);
});
test('real HTML has one settings pane and unique accessible typography IDs', () => {
  const html = read('index.html'), ids = [...html.matchAll(/\bid="([^"]+)"/g)].map(m => m[1]);
  assert.equal(ids.length, new Set(ids).size, 'no duplicate IDs');
  assert.doesNotMatch(html.slice(0, html.indexOf('</head>')), /<section|^PUT /m);
  for (const id of ['appearance-chat-size', 'appearance-code-size']) {
    assert.match(html, new RegExp(`label for="${id}"`)); assert.ok(ids.includes(`${id}-value`)); assert.ok(ids.includes(`${id}-hint`));
  }
  assert.match(read('settings.js'), /BotsTeamTypography\?\.mount\(\)/);
});
test('actual Chromium verifies appearance settings, persistence and text without zoom', {skip: !process.env.BOTSTEAM_APPEARANCE_TEST}, () => {
  const {spawnSync} = require('node:child_process');
  const result = spawnSync(process.execPath, [path.join(__dirname, 'appearance-settings-browser.cjs')], {env: process.env, encoding: 'utf8', timeout: 60000});
  assert.equal(result.status, 0, result.stdout + result.stderr);
});
