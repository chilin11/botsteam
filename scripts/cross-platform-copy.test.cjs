// Windows/Linux hosts and non-Apple keyboards: no Mac-only copy, shortcuts or path examples.
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm'), assert = require('node:assert/strict'), { test } = require('node:test');
const web = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');

function localize(platform) {
  const element = attrs => ({ attrs: { ...attrs }, getAttribute(k) { return this.attrs[k]; }, setAttribute(k, v) { this.attrs[k] = v; } });
  const elements = [
    element({ title: '切换侧栏 · ⌘B / Toggle sidebar · ⌘B' }),
    element({ 'aria-label': '工作台 · ⌘J / Workbench · ⌘J', title: '工作台 · ⌘J / Workbench · ⌘J' }),
    element({ placeholder: '输入意见（⌘/Ctrl+Enter 保存） / Comment (⌘/Ctrl+Enter to save)' }),
  ];
  const document = { querySelectorAll: selector => { const attr = /^\[([\w-]+)\]$/.exec(selector)?.[1]; return elements.filter(el => attr && el.attrs[attr] !== undefined); } };
  const ctx = { window: {}, document, navigator: { platform } };
  ctx.globalThis = ctx;
  vm.runInNewContext(web('localize.js'), ctx);
  return { api: ctx.window.BotsTeamLocalize, elements, document };
}

test('shortcut hints follow the keyboard platform and survive language switches', () => {
  const win = localize('Win32');
  win.api.apply(win.document, 'en');
  assert.equal(win.elements[0].attrs.title, 'Toggle sidebar · Ctrl+B');
  assert.equal(win.elements[1].attrs['aria-label'], 'Workbench · Ctrl+J');
  assert.equal(win.elements[2].attrs.placeholder, 'Comment (⌘/Ctrl+Enter to save)', 'hints that already name both keys stay');
  win.api.apply(win.document, 'zh');
  assert.equal(win.elements[0].attrs.title, '切换侧栏 · Ctrl+B');
  assert.equal(win.api.shortcut('⌘F'), 'Ctrl+F');
  const mac = localize('MacIntel');
  mac.api.apply(mac.document, 'en');
  assert.equal(mac.elements[0].attrs.title, 'Toggle sidebar · ⌘B');
  assert.equal(mac.api.shortcut('⌘F'), '⌘F');
  assert.match(web('file-editor.js'), /BotsTeamLocalize\?\.shortcut[^;]*\("⌘F"\)/, 'diff search hint uses the platform label');
});

test('user-visible copy does not assume the host is a Mac', () => {
  const files = fs.readdirSync(path.join(__dirname, '../web')).filter(name => /\.(js|html)$/.test(name));
  for (const name of files) {
    const source = web(name).split('\n').filter(line => !/^\s*\/\//.test(line)).join('\n');
    assert.doesNotMatch(source, /this Mac\b|这台 Mac|Mac App|Mac app\b|One Antigravity run at a time|\/Users\/you/, name);
  }
  const html = web('index.html');
  assert.match(html, /id="project-folder-path"[^>]*placeholder="[^"]*C:\\Users\\you\\my-app"/, 'local folder example includes a Windows path');
  const remote = web('remote.js');
  assert.doesNotMatch(remote, /System keychain unavailable: the private key is stored unencrypted/, 'new keys are never downgraded to plaintext');
  assert.match(remote, /Newly created keys are always encrypted/);
  for (const name of ['permissions.js', 'skills.js']) assert.match(web(name), /macOS only/, `${name} states Computer Use is macOS only`);
});
