const fs = require('node:fs'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');
const main = fs.readFileSync(path.join(__dirname, '../desktop/main.cjs'), 'utf8');

test('the desktop UI saves only explicit SSH workspace downloads, via the native Save dialog', () => {
  const source = main.match(/function downloadAllowed\(url, baseURL\) \{[\s\S]*?\n\}/);
  assert.ok(source, 'downloadAllowed is defined');
  const downloadAllowed = new Function(`${source[0]}; return downloadAllowed;`)();
  const base = 'http://127.0.0.1:8099/';
  assert.equal(downloadAllowed('http://127.0.0.1:8099/api/files/download?project_id=R&path=a.apk', base), true);
  for (const url of ['http://127.0.0.1:8099/api/file?project_id=R&path=a', 'http://127.0.0.1:8099/x.zip', 'https://example.com/api/files/download', 'http://127.0.0.1:9999/api/files/download', 'not a url'])
    assert.equal(downloadAllowed(url, base), false, url);
  const handler = main.slice(main.indexOf("uiSession.on('will-download'"), main.indexOf("uiSession.webRequest"));
  assert.match(handler, /if \(!downloadAllowed\(item\.getURL\(\), baseURL\)\) \{ event\.preventDefault\(\); return; \}/);
  assert.doesNotMatch(handler, /setSavePath/, 'the user chooses where to save');
});
