// Preview shortcuts: previewable kinds, loopback dev-server URL detection and
// explicit tool-row actions (never automatic navigation).
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm'), assert = require('node:assert/strict'), { test } = require('node:test');
class Element {
  constructor(tag = 'div') { this.tagName = tag; this.children = []; this.parentNode = null; this.dataset = {}; this.attributes = {}; this.listeners = {}; this._text = ''; this.className = ''; this.classList = { toggle() {}, add() {} }; }
  get textContent() { return this._text + this.children.map(child => child.textContent).join(''); }
  set textContent(value) { this.replaceChildren(); this._text = String(value); }
  append(...children) { children.forEach(child => typeof child === 'string' ? (this._text += child) : this.appendChild(child)); }
  appendChild(child) { if (child.parentNode) child.remove(); this.children.push(child); child.parentNode = this; return child; }
  remove() { if (this.parentNode) { this.parentNode.children.splice(this.parentNode.children.indexOf(this), 1); this.parentNode = null; } }
  replaceChildren(...children) { for (const child of [...this.children]) child.remove(); this._text = ''; this.append(...children); }
  setAttribute(key, value) { this.attributes[key] = value; }
  addEventListener(key, fn) { this.listeners[key] = fn; }
}
const find = (root, cls) => { const out = []; const walk = el => { if (String(el.className).split(' ').includes(cls)) out.push(el); el.children.forEach(walk); }; walk(root); return out; };
function load() {
  const c = { window: {}, document: { createElement: tag => new Element(tag) }, URL };
  vm.createContext(c);
  for (const file of ['preview-kit.js', 'activity.js']) vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', file), 'utf8'), c);
  c.window.BotsTeamMessages = { localPath: value => (typeof value === 'string' && !value.startsWith('/') && !value.includes('..') ? value : null) };
  return c.window;
}

test('preview kinds and loopback URL detection only offer reachable dev servers', () => {
  const kit = load().BotsTeamPreviewKit;
  assert.equal(kit.previewKind('dist/shot.PNG'), 'image');
  assert.equal(kit.previewKind('docs/guide.md'), 'markdown');
  assert.equal(kit.previewKind('report.pdf?x=1'), 'pdf');
  assert.equal(kit.previewKind('main.go'), '');
  assert.equal(kit.browserPreviewable('docs/guide.md'), false);
  assert.deepEqual([...kit.localUrls('  ➜  Local:   http://localhost:5173/\n  ➜  Network: http://192.168.1.5:5173/')], ['http://localhost:5173/']);
  assert.deepEqual([...kit.localUrls('Serving HTTP on 0.0.0.0 port 8000 (http://0.0.0.0:8000/) ...')], ['http://localhost:8000/']);
  assert.deepEqual([...kit.localUrls('Server listening on port 3000.')], ['http://localhost:3000/']);
  assert.deepEqual([...kit.localUrls('see https://example.com:8443/ and http://10.0.0.2:9000')], []);
  assert.equal(kit.localUrls(Array.from({ length: 10 }, (_, i) => `http://127.0.0.1:${3000 + i}`).join('\n')).length, 3);
});

test('tool rows offer explicit preview and port buttons only for finished, successful results', () => {
  const w = load(), A = w.BotsTeamActivity, opened = [], urls = [];
  const options = { english: false, status: 'completed', open: p => opened.push(p), openUrl: u => urls.push(u) };
  const render = call => { const row = new Element(); A.renderTool(row, call, options); return find(row, 'activity-action'); };
  let buttons = render({ name: 'preview_file', args: { path: 'site/index.html' }, ended: true, error: false });
  assert.equal(buttons.length, 1); assert.equal(buttons[0].textContent, '打开预览');
  buttons[0].listeners.click({ stopPropagation() {} }); assert.deepEqual(opened, ['site/index.html']);
  assert.equal(render({ name: 'write', args: { path: 'README.md' }, ended: true, error: false, changes: { added: 1, removed: 0 } })[0].textContent, '预览 Markdown');
  assert.equal(render({ name: 'write', args: { path: 'main.go' }, ended: true, error: false }).length, 0);
  assert.equal(render({ name: 'preview_file', args: { path: 'a.html' }, ended: true, error: true }).length, 0);
  assert.equal(render({ name: 'preview_file', args: { path: 'a.html' }, ended: false }).length, 0);
  buttons = render({ name: 'bash', args: { command: 'npm run dev' }, ended: true, error: false, exitCode: 0, summary: 'VITE ready\nLocal: http://localhost:5173/' });
  assert.equal(buttons.length, 1); assert.equal(buttons[0].textContent, '打开 localhost:5173');
  buttons[0].listeners.click({ stopPropagation() {} }); assert.deepEqual(urls, ['http://localhost:5173/']);
  // Rendering alone never navigates.
  assert.equal(opened.length, 1); assert.equal(urls.length, 1);
});

test('Browser tool rows reveal the chat Browser page without re-navigating it', () => {
  const w = load(), A = w.BotsTeamActivity, opened = [];
  let reveals = 0;
  const base = { english: false, status: 'running', open: p => opened.push(p) };
  const render = (call, options) => { const row = new Element(); A.renderTool(row, call, options); return { row, buttons: find(row, 'activity-action') }; };
  const withReveal = { ...base, revealBrowser: () => { reveals++; } };
  let { row, buttons } = render({ name: 'Browser', args: { action: 'navigate', url: 'https://example.com/a?token=abc#x' } }, withReveal);
  assert.equal(buttons.length, 1, 'offered while the Bot is still driving the page');
  assert.equal(buttons[0].textContent, '在右侧浏览器查看');
  assert.match(row.textContent, /操作浏览器/); assert.match(row.textContent, /https:\/\/example\.com\/a/); assert.doesNotMatch(row.textContent, /token=abc/);
  buttons[0].listeners.click({ stopPropagation() {} }); assert.equal(reveals, 1);
  ({ buttons } = render({ name: 'BrowserPreview', args: { path: 'site/index.html' }, ended: true, error: false }, { ...withReveal, status: 'completed' }));
  assert.deepEqual(buttons.map(b => b.dataset.browserReveal || b.dataset.previewPath), ['1'], 'reveal replaces the reloading preview');
  ({ buttons } = render({ name: 'BrowserPreview', args: { path: 'site/index.html' }, ended: true, error: false }, { ...base, status: 'completed' }));
  assert.equal(buttons[0].dataset.previewPath, 'site/index.html', 'without a native panel the file preview stays');
  assert.equal(render({ name: 'Browser', args: { action: 'click' }, ended: true, error: false, handedOff: true }, withReveal).buttons.length, 0);
  assert.equal(render({ name: 'Browser', args: { action: 'click' }, ended: true, error: false }, base).buttons.length, 0);
  assert.equal(opened.length, 0); assert.equal(reveals, 1);
});

test('index wires preview assets and the editor preview toggle', () => {
  const html = fs.readFileSync(path.join(__dirname, '../web/index.html'), 'utf8');
  assert.ok(html.indexOf('preview-kit.js') < html.indexOf('activity.js'));
  assert.ok(html.indexOf('preview-services.js') < html.indexOf('workbench.js'));
  for (const id of ['btn-preview-services', 'preview-services', 'btn-editor-mode-preview', 'markdown-preview']) assert.match(html, new RegExp(`id="${id}"`));
  assert.match(html, /preview\.css/);
});

// The preview service command runs in the shell the backend reports: PowerShell
// on local Windows ($env:PORT), POSIX elsewhere and on SSH targets ($PORT).
test('preview service templates follow the backend shell, not the client platform', async () => {
  const c = { window: {}, document: { createElement: tag => new Element(tag), activeElement: null }, localStorage: { saved: null, getItem() { return this.saved; }, setItem() {} }, setTimeout: () => 0, clearTimeout() {} };
  vm.createContext(c);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/preview-services.js'), 'utf8'), c);
  const render = async (service, remote = false) => {
    const root = new Element(); root.hidden = false;
    const panel = new c.window.BotsTeamPreviewServices({ project: () => ({ id: 'p' }), isRemote: () => remote, text: (_zh, en) => en, files: () => new Set(),
      api: async () => ({ ok: true, json: async () => ({ service }) }), navigate() {} });
    panel.mount(root, null); await panel.refresh();
    return { panel, root, notes: find(root, 'preview-services-note').map(n => n.textContent), errors: find(root, 'preview-services-error').map(n => n.textContent) };
  };
  const windows = await render({ shell: 'powershell' });
  assert.equal(windows.panel.commandInput.placeholder, 'python -m http.server $env:PORT --bind 127.0.0.1');
  assert.ok(windows.notes.some(n => n.includes('Runs in PowerShell; $env:PORT is set.')), windows.notes.join('\n'));
  assert.ok(!windows.notes.some(n => /\$PORT\b/.test(n)));
  assert.ok(!find(windows.root, 'preview-services-scope').some(n => /Mac/.test(n.textContent)));
  const posix = await render({ shell: 'posix' }, true);
  assert.equal(posix.panel.commandInput.placeholder, 'python3 -m http.server $PORT --bind 127.0.0.1');
  assert.ok(posix.notes.some(n => n.includes('$PORT is set')) && !posix.notes.some(n => n.includes('$env:PORT')));
  // Older backends without `shell` keep the POSIX template.
  assert.equal((await render({})).panel.commandInput.placeholder, 'python3 -m http.server $PORT --bind 127.0.0.1');
  // A POSIX-style command on PowerShell is flagged before it starts with an empty port.
  c.localStorage.saved = JSON.stringify({ command: 'python -m http.server $PORT', port: 8000 });
  const stale = await render({ shell: 'powershell' });
  assert.ok(stale.errors.some(n => n.includes('use $env:PORT')), stale.errors.join('\n'));
});
