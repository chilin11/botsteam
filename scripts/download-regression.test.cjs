const fs = require('node:fs'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');
const main = fs.readFileSync(path.join(__dirname, '../desktop/main.cjs'), 'utf8');

test('the desktop UI saves only explicit workspace files and generated images via the native Save dialog', () => {
  const source = main.match(/function downloadAllowed\(url, baseURL\) \{[\s\S]*?\n\}/);
  assert.ok(source, 'downloadAllowed is defined');
  const downloadAllowed = new Function(`${source[0]}; return downloadAllowed;`)();
  const base = 'http://127.0.0.1:8099/';
  assert.equal(downloadAllowed('http://127.0.0.1:8099/api/files/download?project_id=R&path=a.apk', base), true);
  const image = '/api/tasks/task_fixture/images/image_' + 'a'.repeat(32);
  assert.equal(downloadAllowed(base.slice(0,-1)+image+'?download=1', base), true);
  for (const url of [base.slice(0,-1)+image, base.slice(0,-1)+image+'?download=0', 'https://example.com'+image+'?download=1', base.slice(0,-1)+image+'/other?download=1', 'http://user:pass@127.0.0.1:8099'+image+'?download=1']) assert.equal(downloadAllowed(url, base), false, url);
  for (const url of ['http://127.0.0.1:8099/api/file?project_id=R&path=a', 'http://127.0.0.1:8099/x.zip', 'https://example.com/api/files/download', 'http://127.0.0.1:9999/api/files/download', 'not a url'])
    assert.equal(downloadAllowed(url, base), false, url);
  const handler = main.slice(main.indexOf("uiSession.on('will-download'"), main.indexOf("uiSession.webRequest"));
  assert.match(handler, /if \(!downloadAllowed\(item\.getURL\(\), baseURL\)\) \{ event\.preventDefault\(\); return; \}/);
  assert.doesNotMatch(handler, /setSavePath/, 'the user chooses where to save');
});
