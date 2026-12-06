const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const { test } = require('node:test');

class MockElement {
  constructor(tag = 'div') {
    this.tagName = tag;
    this.children = [];
    this.dataset = {};
    this.listeners = {};
    this.attributes = {};
    this.hidden = false;
    this._text = '';
    this.width = 500;
    this.style = {
      display: '',
      setProperty: (key, val) => { this[key] = val; },
      removeProperty: key => { delete this[key]; }
    };
    const classes = new Set();
    this.classList = {
      add: x => classes.add(x),
      remove: x => classes.delete(x),
      contains: x => classes.has(x),
      toggle: (x, on) => on ? classes.add(x) : classes.delete(x)
    };
  }
  set textContent(v) { this._text = String(v); this.children = []; }
  get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
  appendChild(c) { this.children.push(c); return c; }
  append(...cs) { cs.forEach(c => this.appendChild(c)); }
  replaceChildren(...cs) { this._text = ''; this.children = []; this.append(...cs); }
  addEventListener(k, fn) { this.listeners[k] = fn; }
  setAttribute(k, v) { this.attributes[k] = v; }
  getAttribute(k) { return this.attributes[k]; }
  focus() { this.focused = true; }
  getBoundingClientRect() { return { width: this.width }; }
  setPointerCapture(id) { this.pointer = id; }
  hasPointerCapture(id) { return this.pointer === id; }
  releasePointerCapture() { this.pointer = null; }
}

function createEnv() {
  const elements = new Map();
  const storage = new Map();
  const el = id => {
    if (!elements.has(id)) elements.set(id, new MockElement());
    return elements.get(id);
  };
  el('app-sidebar').width = 252;
  el('files-drawer').width = 400;
  el('viewport').width = 1600;

  const doc = {
    listeners: {},
    addEventListener(k, fn) { this.listeners[k] = fn; },
    getElementById: el,
    querySelector: sel => el(sel === '.app-viewport' ? 'viewport' : sel),
    querySelectorAll: () => [],
    documentElement: new MockElement('html'),
    createElement: tag => new MockElement(tag)
  };
  const frames = new Map();
  let frameId = 0;
  const ctx = {
    window: { innerWidth: 1600, addEventListener() {} },
    document: doc,
    navigator: { clipboard: { writeText: async () => {} } },
    localStorage: {
      getItem: k => storage.get(k),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: k => storage.delete(k)
    },
    requestAnimationFrame: fn => { frames.set(++frameId, fn); return frameId; },
    cancelAnimationFrame: id => frames.delete(id)
  };
  vm.createContext(ctx);
  for (const f of ['dom.js', 'remote.js', 'activity.js', 'messages.js', 'file-actions.js', 'workbench.js', 'layout.js', 'turn-changes.js']) {
    vm.runInContext(fs.readFileSync(path.join(__dirname, '../web', f), 'utf8'), ctx);
  }
  return { ctx, doc, el, storage, flush: () => { const b = [...frames.values()]; frames.clear(); b.forEach(fn => fn()); } };
}

test('workbench removes tools tab and keeps only preview, files, and member', () => {
  const { ctx, el } = createEnv();
  const wb = new ctx.window.BotsTeamWorkbench({
    language: () => 'zh',
    refreshFiles: () => {},
    api: async () => ({ ok: true, json: async () => ({}) })
  });
  wb.init();

  // Select preview, files, member works
  wb.select('files');
  assert.equal(wb.tab, 'files');
  assert.equal(el('workbench-tab-files').getAttribute('aria-selected'), 'true');

  wb.select('member');
  assert.equal(wb.tab, 'member');
  assert.equal(el('workbench-tab-member').getAttribute('aria-selected'), 'true');

  // Attempting to select deprecated 'tools' falls back to 'preview'
  wb.select('tools');
  assert.equal(wb.tab, 'preview');
  assert.equal(el('workbench-tab-preview').getAttribute('aria-selected'), 'true');
  assert.doesNotMatch(fs.readFileSync(path.join(__dirname, '../web/index.html'), 'utf8'), /workbench-pane-tools|workbench-tab-tools/);
});

test('sidebar resizer allows dragging, double click reset, and remembers width in localStorage', () => {
  const { ctx, el, storage, flush } = createEnv();
  const layout = new ctx.window.BotsTeamLayout();
  layout.init();
  assert.equal(typeof ctx.document.listeners.keydown, 'function', 'overlay keyboard handling is registered');

  const handle = el('sidebar-resizer');
  const sidebar = el('app-sidebar');

  // Initial width should default to 252
  assert.equal(storage.get('botsteam_sidebar_width'), undefined);

  // Pointer drag to 320px
  handle.listeners.pointerdown({ button: 0, pointerId: 1, clientX: 252, preventDefault() {} });
  handle.listeners.pointermove({ pointerId: 1, clientX: 320 });
  flush();
  assert.equal(layout.sidebarWidth, 320);

  // Pointer up persists
  handle.listeners.pointerup({ pointerId: 1, clientX: 320 });
  assert.equal(storage.get('botsteam_sidebar_width'), '320');
  assert.equal(ctx.document.documentElement['--sidebar-user-width'], '320px');

  // Keyboard navigation
  handle.listeners.keydown({ key: 'ArrowRight', preventDefault() {} });
  assert.equal(layout.sidebarWidth, 336);
  assert.equal(storage.get('botsteam_sidebar_width'), '336');

  // Double click resets to default
  handle.listeners.dblclick();
  assert.equal(layout.sidebarWidth, null);
  assert.equal(storage.get('botsteam_sidebar_width'), undefined);
  assert.equal(ctx.document.documentElement['--sidebar-user-width'], undefined, 'reset must drop the inline override so the responsive default applies');

  // Cancelling the first-ever drag restores the default instead of keeping the dragged width.
  handle.listeners.pointerdown({ button: 0, pointerId: 2, clientX: 252, preventDefault() {} });
  handle.listeners.pointermove({ pointerId: 2, clientX: 360 });
  flush();
  assert.equal(ctx.document.documentElement['--sidebar-user-width'], '360px');
  handle.listeners.pointercancel({ pointerId: 2, clientX: 360 });
  assert.equal(layout.sidebarWidth, null);
  assert.equal(ctx.document.documentElement['--sidebar-user-width'], undefined);

  const css = fs.readFileSync(path.join(__dirname, '../web/style.css'), 'utf8');
  assert.match(css, /max-width: 1100px\) \{\n  \.app-sidebar \{ flex-basis: var\(--sidebar-user-width, 184px\)/, 'mid-width breakpoint honours the saved width');
  assert.doesNotMatch(css, /^\.app-sidebar \{ position: relative; \}/m, 'narrow overlay sidebar keeps position:absolute');
});

test('turn changes summary is collapsed by default and opens on demand', () => {
  const { ctx } = createEnv();
  const requests = [];
  const opens = [];
  const tc = new ctx.window.BotsTeamTurnChanges({
    api: async url => { requests.push(url); return { ok: true, json: async () => ({ task_id: 't1', project_id: 'p1', members: [] }) }; },
    project: () => ({ id: 'p1', root_path: '/work' }),
    language: () => 'zh',
    open: (p, mode) => opens.push({ p, mode }),
    name: id => id
  });

  const group = { id: 't1', children: [{ id: 'c1', status: 'completed', updated_at: 'now' }] };
  const card = tc.card(group, true);

  // Must be collapsed by default
  assert.equal(card.open, false, 'Leader file changed must be closed by default');
  assert.equal(requests.length, 0, 'No fetch before user expands');

  // Open triggers load
  card.open = true;
  card.listeners.toggle();
  assert.deepEqual(requests, ['/api/tasks/t1/changes']);
});
