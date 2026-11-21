const fs = require('node:fs'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');
const main = fs.readFileSync(path.join(__dirname, '../desktop/main.cjs'), 'utf8');

test('the desktop UI saves only explicit workspace files, generated images and selected team templates', () => {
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
  assert.equal(downloadAllowed(base+'api/team-templates/export?employee_id=bot_backend&employee_id=bot_frontend',base),true);
  for (const url of [base+'api/team-templates/export',base+'api/team-templates/export?employee_id=../secret',base+'api/team-templates/export?employee_id=bot_backend&path=secret','https://example.com/api/team-templates/export?employee_id=bot_backend','blob:'+base+'team']) assert.equal(downloadAllowed(url,base),false,url);
  const attachment = base+'api/attachments/att_'+'a'.repeat(48);
  assert.equal(downloadAllowed(attachment+'?project_id=A&download=1',base),true);
  for (const suffix of ['', '?download=1', '?project_id=A', '?project_id=A&download=0', '?project_id=A&download=1&path=secret', '?project_id=A&project_id=B&download=1', '?project_id=A&download=1&download=1']) assert.equal(downloadAllowed(attachment+suffix,base),false,suffix);
  assert.equal(downloadAllowed(attachment.replace('127.0.0.1:8099','example.com')+'?project_id=A&download=1',base),false);
  const handler = main.slice(main.indexOf("uiSession.on('will-download'"), main.indexOf("uiSession.webRequest"));
  assert.match(handler, /if \(!downloadAllowed\(item\.getURL\(\), baseURL\)\) \{ event\.preventDefault\(\); return; \}/);
  assert.doesNotMatch(handler, /setSavePath/, 'the user chooses where to save');
});
