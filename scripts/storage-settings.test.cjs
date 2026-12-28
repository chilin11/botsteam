'use strict';
// Run: node --test scripts/storage-settings.test.cjs
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
const web = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');
const plain = value => JSON.parse(JSON.stringify(value));
const response = (data, status = 200) => ({ ok: status < 400, status, json: async () => data });
const MB = 1024 ** 2;
const status = (patch = {}) => ({ db_bytes: 1.5 * 1024 * MB, wal_bytes: 4 * MB, free_pages: 10, reclaimable_bytes: 40960, auto_vacuum: 'incremental', auto_prune: false, auto_threshold_bytes: 512 * MB, prunable_count: 40, prunable_bytes: 3 * MB, last_prune: null, ...patch });
const result = (patch = {}) => ({ at: '2026-12-24T06:30:00Z', automatic: false, pruned_count: 32, saved_bytes: 2 * MB, reclaimed_bytes: 512 * 1024, batch_full: false, ...patch });

class Element {
  constructor(tag) { this.tagName = tag; this.children = []; this.attrs = {}; this.listeners = {}; this.classes = new Set(); this.classList = { toggle: (key, on) => on ? this.classes.add(key) : this.classes.delete(key) }; }
  set textContent(text) { this.text = String(text); this.children = []; }
  get textContent() { return (this.text || '') + this.children.map(child => child.textContent).join(' '); }
  append(...nodes) { this.children.push(...nodes); }
  replaceChildren(...nodes) { this.children = nodes; }
  setAttribute(key, value) { this.attrs[key] = value; }
  addEventListener(name, fn) { this.listeners[name] = fn; }
  all() { return this.children.flatMap(child => [child, ...child.all()]); }
}
function fixture({ remote = 'false', language = 'zh' } = {}) {
  const requests = [], events = {}, timers = [], window = { addEventListener: (name, fn) => { events[name] = fn; } }, dataset = { remote };
  let handler = async () => response(status());
  const context = vm.createContext({ window, document: { createElement: tag => new Element(tag), documentElement: { dataset } }, setTimeout: fn => timers.push(fn), setInterval: fn => timers.push(fn) });
  for (const file of ['dom.js', 'storage.js']) vm.runInContext(web(file), context);
  const container = new Element('div'), storage = new window.BotsTeamStorage({ api: (url, options = {}) => { requests.push({ url, method: options.method || 'GET', body: options.body }); return handler(url, options); }, language: () => language });
  storage.mount(container);
  const byID = id => container.all().find(el => el.id === id);
  return { storage, container, requests, timers, dataset, prune: () => byID('storage-prune'), auto: () => byID('storage-auto-prune'), text: () => container.textContent,
    note: () => container.all().find(el => el.attrs.role === 'status'), refresh: () => container.all().find(el => el.className === 'text-btn'),
    setHandler: fn => { handler = fn; }, setLanguage: value => { language = value; events['botsteam-language'](); }, writes: () => requests.filter(item => item.method !== 'GET') };
}

test('opening the tab reads once, shows readable figures in both languages and starts no timer', async () => {
  const f = fixture(); assert.equal(f.requests.length, 0, 'mounting reads nothing');
  await f.storage.show();
  assert.deepEqual(plain(f.requests), [{ url: '/api/storage', method: 'GET' }]); assert.equal(f.timers.length, 0);
  for (const expected of [/数据库 1\.5 GB/, /WAL） 4 MB/, /可回收空闲空间 40 KB/, /40 条 · 3 MB/, /空间回收方式 增量/, /上次清理 尚未清理/, /默认关闭.*512 MB.*每小时最多一次/, /聊天正文、计划、失败诊断和每条输出末尾 2 KB/]) assert.match(f.text(), expected);
  assert.equal(f.auto().checked, false); assert.equal(f.prune().disabled, false);
  const button = f.prune(); f.setLanguage('en');
  assert.equal(f.prune(), button, 'updates keep the control and its focus');
  assert.match(f.text(), /Database 1\.5 GB/); assert.match(f.text(), /Off by default/); assert.doesNotMatch(f.text(), /[\u4e00-\u9fff]/); assert.equal(f.requests.length, 1);
  f.storage.hide(); f.setHandler(async () => response(status({ auto_vacuum: 'none', last_prune: result({ automatic: true, reclaimed_bytes: 0 }) }))); await f.storage.show();
  assert.equal(f.requests.length, 2); assert.match(f.text(), /automatic · 32 trimmed · 2 MB freed/); assert.match(f.text(), /reused by new data/);
});

test('cleanup posts an empty object once, blocks repeat clicks, reports the batch and refreshes the figures', async () => {
  const f = fixture(); await f.storage.show();
  let finish; f.setHandler((url, options) => options.method ? new Promise(resolve => { finish = resolve; }) : Promise.resolve(response(status({ prunable_count: 8, last_prune: result({ batch_full: true }) }))));
  const cleaning = f.prune().listeners.click();
  assert.equal(f.prune().disabled, true); assert.equal(f.auto().disabled, true); assert.equal(f.prune().textContent, '正在清理…');
  f.storage.prune(); f.storage.setAuto(true); f.refresh().listeners.click();
  finish(response(result({ batch_full: true }))); await cleaning;
  assert.deepEqual(plain(f.requests.slice(1)), [{ url: '/api/storage/prune', method: 'POST', body: {} }, { url: '/api/storage', method: 'GET' }]);
  assert.match(f.note().textContent, /裁剪 32 条 · 释放 2 MB · 归还磁盘 512 KB.*再次点击继续下一批/); assert.match(f.text(), /8 条/); assert.equal(f.prune().disabled, false);
  f.setHandler(async (url, options) => response(options.method ? result({ pruned_count: 0, saved_bytes: 0, reclaimed_bytes: 0 }) : status()));
  await f.prune().listeners.click(); assert.equal(f.note().textContent, '没有需要清理的旧工具输出。');
});

test('409 says maintenance is running; failed or unreadable receipts are never resent or shown as success', async () => {
  for (const [reply, expected] of [[async () => response({ error: 'storage maintenance in progress' }, 409), /正在进行存储维护/], [async () => response({ error: 'secret path' }, 500), /未能确认清理是否完成，没有自动重试/], [async () => { throw new Error('offline /Users/me'); }, /没有自动重试/], [async () => response({ pruned_count: 1 }), /没有自动重试/]]) {
    const f = fixture(); await f.storage.show(); f.setHandler((url, options) => options.method ? reply() : Promise.resolve(response(status())));
    await f.prune().listeners.click();
    assert.match(f.note().textContent, expected); assert.ok(f.note().classes.has('is-error')); assert.equal(f.writes().length, 1); assert.doesNotMatch(f.text(), /secret|Users|清理完成/); assert.equal(f.prune().disabled, false);
  }
});

test('the automatic switch follows the server receipt and falls back to the real setting', async () => {
  const f = fixture(); await f.storage.show(); let saved = false;
  f.setHandler(async (url, options) => { if (options.method) { saved = options.body.auto_prune; return response({ auto_prune: saved }); } return response(status({ auto_prune: saved })); });
  f.auto().checked = true; await f.auto().listeners.change();
  assert.deepEqual(plain(f.writes()), [{ url: '/api/storage/settings', method: 'PUT', body: { auto_prune: true } }]); assert.equal(f.auto().checked, true); assert.match(f.note().textContent, /已开启/);
  f.setHandler(async (url, options) => options.method ? response({}, 500) : response(status({ auto_prune: true })));
  f.auto().checked = false; await f.auto().listeners.change();
  assert.equal(f.auto().checked, true, 'an unsaved change does not stay on screen'); assert.match(f.note().textContent, /未能确认设置已保存/); assert.equal(f.writes().length, 2);
});

test('remote browsers get a local-only note without a request; a server refusal has the same result', async () => {
  for (const remote of ['true', undefined]) {
    const f = fixture({ remote }); f.dataset.remote = remote; await f.storage.show(); await f.storage.prune(); await f.storage.setAuto(true);
    assert.equal(f.requests.length, 0); assert.match(f.text(), /仅在运行 BotsTeam 的电脑上可用/); assert.equal(f.prune(), undefined); assert.equal(f.auto(), undefined);
  }
  const refused = fixture(); refused.setHandler(async () => response({ error: 'local-only endpoint' }, 403)); await refused.storage.show();
  assert.match(refused.text(), /仅在运行 BotsTeam 的电脑上可用/); assert.equal(refused.prune(), undefined);
});

test('a failed read disables the controls until Refresh; a late read cannot repaint a closed tab', async () => {
  const f = fixture(); f.setHandler(async () => response({ db_bytes: 'x' })); await f.storage.show();
  assert.match(f.note().textContent, /无法读取存储状态/); assert.equal(f.prune().disabled, true); assert.equal(f.auto().disabled, true); assert.doesNotMatch(f.text(), /NaN|undefined/);
  f.setHandler(async () => response(status())); await f.refresh().listeners.click(); assert.equal(f.prune().disabled, false); assert.equal(f.note().textContent, '');
  let late; f.setHandler(() => new Promise(resolve => { late = resolve; })); const reading = f.refresh().listeners.click(); f.storage.hide(); late(response(status({ db_bytes: 1 }))); await reading;
  assert.equal(f.storage.state.db_bytes, 1.5 * 1024 * MB);
});

test('settings wiring: the pane loads on entry only and nothing polls it', () => {
  const html = web('index.html'), settings = web('settings.js'), source = web('storage.js');
  assert.match(html, /id="tab-btn-storage"[^>]*aria-controls="pane-storage"/); assert.match(html, /id="pane-storage"[^]*?id="storage-settings"/); assert.ok(html.indexOf('src="storage.js"') < html.indexOf('src="settings.js"'));
  assert.match(settings, /if\(this\.tab==="storage"\)this\.storage\?\.show\(\)/); assert.match(settings, /if \(tab !== "storage"\) this\.storage\?\.hide\(\)/);
  assert.doesNotMatch(source, /setInterval|setTimeout|innerHTML|localStorage/); assert.match(web('appearance.js'), /\n    database: \[/);
});
