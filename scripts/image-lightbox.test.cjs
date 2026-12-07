'use strict';
// Unified conversation image viewer (web/image-lightbox.js) and its entry points.
const { test } = require('node:test');
const assert = require('node:assert/strict'), fs = require('node:fs'), vm = require('node:vm'), path = require('node:path');
const flush = () => new Promise(resolve => setImmediate(resolve));

function dom() {
  const document = { activeElement: null };
  class Element {
    constructor(tag) { this.tagName = tag.toUpperCase(); this.children = []; this.parentNode = null; this.listeners = {}; this.attributes = {}; this.dataset = {}; this.style = {}; this._text = ''; this.hidden = false; this.disabled = false; this.className = ''; this.classes = new Set();
      this.classList = { toggle: (name, on) => { if (on) this.classes.add(name); else this.classes.delete(name); }, contains: name => this.classes.has(name) }; }
    get textContent() { return this._text + this.children.map(c => c.textContent).join(''); }
    set textContent(value) { this.children = []; this._text = String(value); }
    get isConnected() { let n = this; while (n.parentNode) n = n.parentNode; return n === document.body; }
    append(...nodes) { for (const n of nodes) this.appendChild(n); }
    appendChild(n) { n.parentNode?.children.splice(n.parentNode.children.indexOf(n), 1); n.parentNode = this; this.children.push(n); return n; }
    remove() { if (this.parentNode) { this.parentNode.children.splice(this.parentNode.children.indexOf(this), 1); this.parentNode = null; } }
    setAttribute(k, v) { this.attributes[k] = String(v); } getAttribute(k) { return this.attributes[k] ?? null; } removeAttribute(k) { delete this.attributes[k]; if (k === 'href') delete this.href; }
    addEventListener(name, fn) { (this.listeners[name] ||= []).push(fn); }
    emit(name, event = {}) { for (const fn of this.listeners[name] || []) fn({ preventDefault() {}, stopPropagation() {}, type: name, ...event }); }
    focus() { document.activeElement = this; }
    showModal() { this.open = true; } close() { if (!this.open) return; this.open = false; this.emit('close'); }
    getBoundingClientRect() { return { left: 0, top: 0, width: this.clientWidth || 0, height: this.clientHeight || 0 }; }
    find(cls) { if (this.className.split(' ').includes(cls)) return this; for (const c of this.children) { const f = c.find(cls); if (f) return f; } return null; }
  }
  document.body = new Element('body'); document.createElement = tag => new Element(tag);
  return { document, Element };
}
function load({ head = 200, clipboard } = {}) {
  const { document, Element } = dom(), calls = [];
  const context = { window: {}, document, setTimeout, clearTimeout, navigator: { clipboard }, ClipboardItem: clipboard ? class { constructor(data) { this.data = data; } } : undefined,
    fetch: async (url, options = {}) => { calls.push([url, options.method || 'GET']); return { ok: head === 200, status: head, blob: async () => ({ type: 'image/png' }) }; } };
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/image-lightbox.js'), 'utf8'), context);
  return { L: context.window.BotsTeamImageLightbox, document, Element, context, calls };
}
const item = (id, name = `${id}.png`) => ({ src: `/api/attachments/${id}?project_id=P`, name, downloadURL: `/api/attachments/${id}?project_id=P&download=1`, downloadName: name });
const ready = (viewer, w = 4000, h = 2000) => { viewer.stage.clientWidth = 1000; viewer.stage.clientHeight = 800; viewer.image.naturalWidth = w; viewer.image.naturalHeight = h; viewer.image.emit('load'); };

test('fit never upscales, zoom is clamped to 10%-800% and zooms about the pointer', () => {
  const { L } = load();
  assert.equal(L.fitScale(4000, 2000, 1000, 800), 0.25); assert.equal(L.fitScale(100, 100, 1000, 800), 1);
  const z = L.zoomAt({ scale: 1, x: 0, y: 0 }, 2, 100, 50);
  assert.deepEqual({ ...z }, { scale: 2, x: -100, y: -50 }, 'the pointed image point stays under the pointer');
  assert.equal(L.zoomAt({ scale: 1, x: 0, y: 0 }, 99).scale, 8); assert.equal(L.zoomAt({ scale: 1, x: 0, y: 0 }, 0.001).scale, 0.1);
});

test('opens one message group, drops unsafe URLs, loads, zooms, switches and restores focus on Esc', () => {
  const { L, document, Element } = load(), opener = new Element('button'); document.body.appendChild(opener);
  const viewer = L.open({ items: [item('att_a'), { ...item('x'), src: 'https://evil.example/x.png' }, item('att_c', 'c.png')], index: 2, opener, english: false });
  assert.equal(viewer.dialog.open, true); assert.equal(viewer.dialog.className, 'image-lightbox'); assert.equal(viewer.dialog.parentNode, document.body);
  assert.equal(viewer.count.textContent, '2 / 2'); assert.equal(viewer.title.textContent, 'c.png'); assert.equal(viewer.prev.hidden, false);
  assert.equal(viewer.state, 'loading'); assert.equal(viewer.copyButton.disabled, true); assert.match(viewer.messageText.textContent, /正在加载图片/);
  assert.equal(viewer.download.href, '/api/attachments/att_c?project_id=P&download=1'); assert.equal(viewer.download.download, 'c.png');
  ready(viewer);
  assert.equal(viewer.state, 'ready'); assert.equal(viewer.copyButton.disabled, false); assert.equal(viewer.zoomLevel.textContent, '25%');
  const key = k => viewer.dialog.emit('keydown', { key: k });
  key('+'); assert.equal(viewer.zoomLevel.textContent, '31%'); for (let i = 0; i < 30; i++) key('+'); assert.equal(viewer.zoomLevel.textContent, '800%');
  key('0'); assert.equal(viewer.zoomLevel.textContent, '25%');
  viewer.stage.emit('dblclick', { clientX: 500, clientY: 400 }); assert.equal(viewer.zoomLevel.textContent, '100%'); assert.equal(viewer.dialog.classes.has('is-zoomed'), true);
  key('ArrowLeft'); assert.equal(viewer.index, 0); assert.equal(viewer.state, 'loading', 'switching resets the view'); assert.equal(viewer.title.textContent, 'att_a.png');
  key('ArrowLeft'); assert.equal(viewer.index, 0, 'never leaves the group');
  key('Escape');
  assert.equal(viewer.dialog.open, false); assert.equal(viewer.dialog.parentNode, null); assert.equal(document.activeElement, opener); assert.equal(L.current, null);
});

test('a single image hides navigation; a second viewer replaces the first without stealing focus', () => {
  const { L, document, Element } = load(), a = new Element('button'), b = new Element('button'); document.body.append(a, b);
  const first = L.open({ items: [item('att_a')], opener: a });
  assert.equal(first.prev.hidden, true); assert.equal(first.next.hidden, true); assert.equal(first.count.hidden, true);
  const second = L.open({ items: [item('att_b')], opener: b });
  assert.equal(first.dialog.open, false); assert.equal(L.current, second); assert.notEqual(document.activeElement, a);
  assert.equal(document.body.children.filter(el => el.className === 'image-lightbox').length, 1);
  second.close(); assert.equal(document.activeElement, b);
  assert.equal(L.open({ items: [{ ...item('x'), downloadURL: 'javascript:alert(1)' }] }), null);
});

test('missing images are unavailable without retry; other failures offer retry and download', async () => {
  for (const [status, state] of [[404, 'unavailable'], [500, 'error']]) {
    const { L, calls } = load({ head: status });
    const viewer = L.open({ items: [item('att_a')], english: true });
    viewer.image.emit('error'); await flush();
    assert.equal(viewer.state, state); assert.deepEqual(calls.at(-1), ['/api/attachments/att_a?project_id=P', 'HEAD']);
    if (state === 'unavailable') {
      assert.match(viewer.messageText.textContent, /no longer available/); assert.equal(viewer.retry.hidden, true);
      assert.equal(viewer.download.getAttribute('aria-disabled'), 'true'); assert.equal(viewer.download.href, undefined);
    } else {
      assert.match(viewer.messageText.textContent, /failed to load/); assert.equal(viewer.retry.hidden, false); assert.equal(viewer.downloadOriginal.hidden, false);
      viewer.retry.emit('click'); assert.equal(viewer.state, 'loading'); ready(viewer); assert.equal(viewer.state, 'ready');
    }
  }
});

test('copy writes a PNG clipboard item and reports success or failure', async () => {
  const written = [];
  let fail = false;
  const { L } = load({ clipboard: { write: async items => { if (fail) throw new Error('denied'); written.push(items); } } });
  const viewer = L.open({ items: [item('att_a')], english: false }); ready(viewer);
  await viewer.copy();
  assert.equal(written.length, 1); assert.deepEqual(Object.keys(written[0][0].data), ['image/png']);
  assert.equal(viewer.toast.hidden, false); assert.equal(viewer.toast.textContent, '已复制图片');
  fail = true; await viewer.copy(); assert.equal(viewer.toast.textContent, '无法复制，可改用下载'); assert.equal(viewer.toast.dataset.error, 'true');
  viewer.close();
});

test('generated images open in the shared viewer within their own message group', () => {
  const { context } = load();
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/image-generation.js'), 'utf8'), context);
  const id = n => `image_${String(n).repeat(32)}`, image = n => ({ id: id(n), url: `/api/tasks/task_1/images/${id(n)}`, file_name: `${id(n)}.png`, model_id: `model-${n}` });
  const group = [image(1), image(2)], viewer = context.window.BotsTeamImageGeneration.openImage(group[1], true, group);
  assert.equal(viewer.items.length, 2); assert.equal(viewer.index, 1); assert.equal(viewer.title.textContent, 'model-2');
  assert.equal(viewer.download.href, `${group[1].url}?download=1`); assert.equal(viewer.download.download, group[1].file_name);
  assert.equal(context.window.BotsTeamImageGeneration.openImage({ url: 'https://evil.example/a.png' }, true), null);
});
