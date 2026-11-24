const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
const web = name => fs.readFileSync(path.join(__dirname, '../web', name), 'utf8');

test('every workbench dictionary entry and static lookup has both locales', () => {
  const sandbox = {window: {}};
  vm.runInNewContext(web('i18n.js'), sandbox);
  const {zh, en} = sandbox.window.BotsTeamI18n;
  const keys = new Set([...Object.keys(zh), ...Object.keys(en)]);
  for (const match of web('index.html').matchAll(/\bdata-i18n="([^"]+)"/g)) keys.add(match[1]);
  for (const match of web('app.js').matchAll(/\bt\("(\w+)"\)/g)) keys.add(match[1]);
  for (const key of keys) {
    assert.ok(zh[key]?.trim(), `Missing Chinese: ${key}`);
    assert.ok(en[key]?.trim(), `Missing English: ${key}`);
  }
});
