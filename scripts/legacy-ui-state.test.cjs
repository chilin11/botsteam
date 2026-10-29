'use strict';
// Reusable fixture-only test. Runs against Electron's actual bundled Node/SQLite,
// not the developer Node installation; never reads the real WK/defaults profile.
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const { spawnSync, spawn } = require('node:child_process');
if (!process.versions.electron) {
  const result = spawnSync(require('electron'), [__filename], {
    env: { ...process.env, ELECTRON_RUN_AS_NODE: '1' }, stdio: 'inherit', timeout: 90000,
  });
  process.exit(result.status === 0 ? 0 : 1);
}
const assert = require('node:assert/strict');
const { test, after } = require('node:test');
const { once, EventEmitter } = require('node:events');
const vm = require('node:vm');
const { createHash } = require('node:crypto');
const { DatabaseSync } = require('node:sqlite');
const { exportLegacyUI, importUIState, pendingUIState, completeUIState, decodeOrigins,
  safeWindowBounds, cocoaWindowBounds, legacyWindowBounds, IMPORT_FILE, COMPLETE_FILE, MAX_IMPORT } = require('../desktop/legacy-ui.cjs');
const { stopOwnedBackend, gracefulQuit } = require('../desktop/lifecycle.cjs');
const baseURL = 'http://127.0.0.1:8099';
const origin = Buffer.from('04000000016874747009000000013132372e302e302e3101a31f04000000016874747009000000013132372e302e302e3101a31f', 'hex');
const root = fs.realpathSync(fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'botsteam-legacy-test-')));
after(() => fs.rmSync(root, { recursive: true, force: true }));
let next = 0;
function fixture() {
  const dir = path.join(root, `case-${++next}`), desktopHome = path.join(dir, 'Desktop');
  const webkitRoot = path.join(dir, 'WK/Default'), client = path.join(webkitRoot, 'topHash/clientHash');
  const store = path.join(client, 'LocalStorage/localstorage.sqlite3');
  fs.mkdirSync(path.dirname(store), { recursive: true }); fs.mkdirSync(desktopHome, { recursive: true });
  fs.writeFileSync(path.join(client, 'origin'), origin);
  return { dir, desktopHome, webkitRoot, client, store,
    options: { desktopHome, webkitRoot, baseURL, platform: 'darwin', tempRoot: dir } };
}
function database(f, rows, { wal = false } = {}) {
  const db = new DatabaseSync(f.store);
  if (wal) db.exec('PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0');
  db.exec('CREATE TABLE ItemTable(key TEXT UNIQUE, value BLOB)');
  if (wal) db.exec('PRAGMA wal_checkpoint(TRUNCATE)');
  const insert = db.prepare('INSERT INTO ItemTable(key,value) VALUES (?,?)');
  for (const [key, value] of rows) insert.run(key, typeof value === 'string' ? Buffer.from(value, 'utf16le') : value);
  if (!wal) db.close();
  return wal ? db : null;
}
function fingerprint(file) {
  if (!fs.existsSync(file)) return null;
  const s = fs.statSync(file);
  return { content: createHash('sha256').update(fs.readFileSync(file)).digest('hex'),
    size: s.size, mtimeMs: s.mtimeMs, ctimeMs: s.ctimeMs, mode: s.mode };
}
function snapshotSource(f) {
  return [f.store, f.store + '-wal', f.store + '-shm', path.join(f.client, 'origin')].map(fingerprint);
}
function fakeContents(originURL = baseURL, failing = false) {
  const values = new Map();
  let executed = 0;
  return { values, get executed() { return executed; }, isDestroyed: () => false, getURL: () => originURL,
    executeJavaScript: async script => {
      executed++;
      return vm.runInNewContext(script, { location: { origin: new URL(originURL).origin }, localStorage: {
        setItem: (key, value) => { if (failing) throw new Error('fixture quota'); values.set(key, value); },
      } });
    } };
}

test('Electron built-in SQLite really supports readOnly and refuses writes', () => {
  const f = fixture(); database(f, [['botsteam_theme', 'dark']]);
  const before = snapshotSource(f);
  const db = new DatabaseSync(f.store, { readOnly: true });
  assert.equal(db.prepare("SELECT sqlite_version() AS v").get().v, process.versions.sqlite);
  assert.throws(() => db.exec('CREATE TABLE forbidden(a)'), /readonly|read.only/i);
  db.close(); assert.deepEqual(snapshotSource(f), before);
  console.log(`Electron ${process.versions.electron}; Node ${process.versions.node}; SQLite ${process.versions.sqlite}; readOnly verified`);
});
test('origin parser requires both exact origins and complete canonical binary data', () => {
  assert.equal(decodeOrigins(origin, baseURL), true);
  for (const value of [origin.subarray(0, origin.length - 1), Buffer.concat([origin, Buffer.from([0])]), Buffer.alloc(0)]) assert.equal(decodeOrigins(value, baseURL), false);
  for (const index of [5, 18, 23, 29, 42, 47]) {
    const wrong = Buffer.from(origin); wrong[index] ^= 1;
    assert.equal(decodeOrigins(wrong, baseURL), false);
  }
  assert.equal(decodeOrigins(origin, 'http://127.0.0.1:8100'), false);
  assert.equal(decodeOrigins(origin, 'https://127.0.0.1:8099'), false);
  assert.equal(decodeOrigins(origin, 'http://example.com:8099'), false);
  assert.equal(decodeOrigins(origin, 'http://localhost:8099'), false);
});
test('UTF16LE ASCII/Chinese/emoji are exported privately; unrelated and non-string items are excluded', () => {
  const f = fixture();
  database(f, [['botsteam_theme', 'dark'], ['botsteam_draft', '中文草稿😀𐐀\n</script>"\\'], ['other_key', 'unrelated'],
    ['botsteam_number', 12], ['botsteam_null', null], ['botsteam_bad', Buffer.from([0x01])], ['botsteam_surrogate', Buffer.from([0, 0xd8])]]);
  const before = snapshotSource(f);
  assert.equal(exportLegacyUI(f.options).status, 'exported');
  const file = path.join(f.desktopHome, IMPORT_FILE);
  assert.deepEqual(JSON.parse(fs.readFileSync(file)), { botsteam_theme: 'dark', botsteam_draft: '中文草稿😀𐐀\n</script>"\\' });
  assert.equal(fs.statSync(file).mode & 0o777, 0o600);
  assert.deepEqual(snapshotSource(f), before);
  assert(!fs.readdirSync(f.dir).some(name => name.startsWith('botsteam-wk-read-')));
});
test('uncheckpointed committed WAL is respected without modifying DB, WAL or SHM', () => {
  const f = fixture(), writer = database(f, [['botsteam_wal', '仅在WAL😀']], { wal: true });
  try {
    assert(fs.statSync(f.store + '-wal').size > 0);
    const before = snapshotSource(f);
    assert.equal(exportLegacyUI(f.options).status, 'exported');
    assert.deepEqual(JSON.parse(fs.readFileSync(path.join(f.desktopHome, IMPORT_FILE))), { botsteam_wal: '仅在WAL😀' });
    assert.deepEqual(snapshotSource(f), before);
  } finally { writer.close(); }
});
test('no relevant keys, corrupt DB, missing ItemTable and wrong origin do not create imports', () => {
  const irrelevant = fixture(); database(irrelevant, [['not_botsteam', 'ignore']]);
  const corrupt = fixture(); fs.writeFileSync(corrupt.store, 'not a sqlite database');
  const missing = fixture(); const db = new DatabaseSync(missing.store); db.exec('CREATE TABLE other(a)'); db.close();
  const wrong = fixture(); database(wrong, [['botsteam_draft', 'ignore']]);
  const bad = Buffer.from(origin); bad[47] ^= 1; fs.writeFileSync(path.join(wrong.client, 'origin'), bad);
  for (const f of [irrelevant, corrupt, missing, wrong]) {
    const before = snapshotSource(f);
    assert.equal(exportLegacyUI(f.options).status, 'empty');
    assert.equal(fs.existsSync(path.join(f.desktopHome, IMPORT_FILE)), false);
    assert.deepEqual(snapshotSource(f), before);
  }
});
test('isolated/non-macOS launches do not export and existing imports are not overwritten', () => {
  const f = fixture(); database(f, [['botsteam_draft', 'WK old']]);
  assert.equal(exportLegacyUI({ ...f.options, isolated: true }).status, 'disabled');
  assert.equal(exportLegacyUI({ ...f.options, platform: 'linux' }).status, 'disabled');
  const pending = path.join(f.desktopHome, IMPORT_FILE);
  fs.writeFileSync(pending, '{"botsteam_draft":"manual existing"}', { mode: 0o600 });
  const before = fingerprint(pending);
  assert.equal(exportLegacyUI(f.options).status, 'pending');
  assert.deepEqual(fingerprint(pending), before);
});
test('symlink root/directory/origin/SQLite/WAL/SHM and excessive depth are never followed', () => {
  for (const target of ['root', 'directory', 'origin', 'SQLite', 'WAL', 'SHM']) {
    const f = fixture(); database(f, [['botsteam_draft', 'fixture']]);
    const actual = { root: f.webkitRoot, directory: f.client, origin: path.join(f.client, 'origin'), SQLite: f.store,
      WAL: f.store + '-wal', SHM: f.store + '-shm' }[target];
    const saved = path.join(f.dir, 'outside');
    if (fs.existsSync(actual)) fs.renameSync(actual, saved); else fs.writeFileSync(saved, 'fixture');
    fs.symlinkSync(saved, actual);
    assert.notEqual(exportLegacyUI(f.options).status, 'exported');
    assert.equal(fs.existsSync(path.join(f.desktopHome, IMPORT_FILE)), false);
  }
  const f = fixture(); database(f, [['botsteam_draft', 'fixture']]);
  const deeper = path.join(path.dirname(f.client), 'extra'); fs.mkdirSync(deeper); fs.renameSync(f.client, path.join(deeper, 'clientHash'));
  assert.equal(exportLegacyUI(f.options).status, 'empty');
});
test('bounded directory count, DB size, rows and JSON output fail closed', () => {
  const crowded = fixture(); database(crowded, [['botsteam_draft', 'fixture']]);
  for (let i = 0; i < 65; i++) fs.mkdirSync(path.join(crowded.webkitRoot, 'hash' + i));
  assert.equal(exportLegacyUI(crowded.options).status, 'unavailable');
  const oversized = fixture(); fs.writeFileSync(oversized.store, ''); fs.truncateSync(oversized.store, 16 * 1024 * 1024 + 1);
  assert.equal(exportLegacyUI(oversized.options).status, 'empty');
  const tooMany = fixture(); database(tooMany, Array.from({ length: 4097 }, (_, i) => ['botsteam_' + i, 'x']));
  assert.equal(exportLegacyUI(tooMany.options).status, 'empty');
  const tooBig = fixture(); database(tooBig, [['botsteam_a', 'x'.repeat(700000)], ['botsteam_b', 'x'.repeat(700000)], ['botsteam_c', 'x'.repeat(700000)]]);
  assert.equal(exportLegacyUI(tooBig.options).status, 'empty');
  const file = path.join(tooBig.desktopHome, IMPORT_FILE); fs.writeFileSync(file, ' '.repeat(MAX_IMPORT + 1));
  assert.equal(pendingUIState(tooBig.desktopHome), null);
});
test('successful safe import deletes pending file only after content-free marker; no second WK overwrite', async () => {
  const f = fixture(); database(f, [['botsteam_draft', '中文😀'], ['botsteam_theme', 'dark']]);
  exportLegacyUI(f.options);
  const wc = fakeContents();
  assert.equal(await importUIState({ desktopHome: f.desktopHome, webContents: wc, baseURL }), true);
  assert.equal(wc.values.get('botsteam_draft'), '中文😀');
  assert.equal(fs.existsSync(path.join(f.desktopHome, IMPORT_FILE)), false);
  const marker = path.join(f.desktopHome, COMPLETE_FILE);
  assert.deepEqual(JSON.parse(fs.readFileSync(marker)), { version: 1, completed: true });
  assert.equal(fs.statSync(marker).mode & 0o777, 0o600);
  wc.values.set('botsteam_draft', 'Chromium new');
  assert.equal(exportLegacyUI(f.options).status, 'completed');
  assert.equal(await importUIState({ desktopHome: f.desktopHome, webContents: wc, baseURL }), false);
  assert.equal(wc.values.get('botsteam_draft'), 'Chromium new');
  // A crash after marker but before unlink cannot re-import stale data.
  fs.writeFileSync(path.join(f.desktopHome, IMPORT_FILE), '{"botsteam_draft":"stale"}');
  assert.equal(pendingUIState(f.desktopHome), null);
});
test('failed/foreign-origin/changed imports are retained without completion marker', async () => {
  const f = fixture(); fs.writeFileSync(path.join(f.desktopHome, IMPORT_FILE), '{"botsteam_draft":"fixture"}');
  const fail = fakeContents(baseURL, true), foreign = fakeContents('http://127.0.0.1:8100');
  for (const wc of [fail, foreign]) assert.equal(await importUIState({ desktopHome: f.desktopHome, webContents: wc, baseURL }), false);
  assert.equal(foreign.executed, 0);
  assert.equal(fs.existsSync(path.join(f.desktopHome, COMPLETE_FILE)), false);
  const old = pendingUIState(f.desktopHome);
  fs.writeFileSync(path.join(f.desktopHome, IMPORT_FILE), '{"botsteam_draft":"newer"}');
  assert.equal(completeUIState(f.desktopHome, old), false);
  assert.equal(fs.existsSync(path.join(f.desktopHome, IMPORT_FILE)), true);
});
test('flat manual isolated import remains supported and filters non-string/non-prefix entries', async () => {
  const f = fixture(), wc = fakeContents();
  fs.writeFileSync(path.join(f.desktopHome, IMPORT_FILE), JSON.stringify({ botsteam_draft: 'fixture 😀', botsteam_number: 123, forbidden: 'no' }));
  assert.equal(await importUIState({ desktopHome: f.desktopHome, webContents: wc, baseURL, isolated: true }), true);
  assert.deepEqual([...wc.values], [['botsteam_draft', 'fixture 😀']]);
});
const primary = { bounds: { x: 0, y: 0, width: 1440, height: 900 }, workArea: { x: 0, y: 25, width: 1440, height: 850 } };
const above = { bounds: { x: 0, y: -1080, width: 1920, height: 1080 }, workArea: { x: 0, y: -1080, width: 1920, height: 1050 } };
test('Cocoa bottom coordinates convert to Electron top coordinates and reject offscreen/invalid geometry', () => {
  assert.deepEqual(cocoaWindowBounds('100 80 1200 700 0 0 1440 900', [primary], primary), { x: 100, y: 120, width: 1200, height: 700 });
  assert.deepEqual(cocoaWindowBounds('100 1080 1200 700 0 900 1920 1080', [primary, above], primary), { x: 100, y: -880, width: 1200, height: 700 });
  for (const input of ['5000 80 1200 700 0 0 1440 900', '100 80 1 1 0 0 1440 900', '1 2 NaN 4 0 0 1440 900', '1 2 1200 700', '100 80 999999 700 0 0 1440 900']) assert.equal(cocoaWindowBounds(input, [primary], primary), null);
  assert.equal(safeWindowBounds({ x: 0, y: -800, width: 1200, height: 820 }, [primary]), null);
  assert.equal(safeWindowBounds({ x: 0, y: 25, width: -1, height: 820 }, [primary]), null);
});
test('legacy window defaults are read only in non-isolated macOS mode', () => {
  let calls = 0;
  const args = { displays: [primary], primaryDisplay: primary, platform: 'darwin', readDefault: () => { calls++; return '100 80 1200 700 0 0 1440 900'; } };
  assert.equal(legacyWindowBounds({ ...args, isolated: true }), null);
  assert.equal(legacyWindowBounds({ ...args, platform: 'linux' }), null);
  assert.equal(calls, 0); assert(legacyWindowBounds(args)); assert.equal(calls, 1);
});
async function backendFixture(ignoreTerm = false) {
  const marker = path.join(root, 'child-cleaned-' + ++next);
  const source = `const fs=require('node:fs');process.on('SIGTERM',()=>{${ignoreTerm ? '' : `setTimeout(()=>{fs.writeFileSync(${JSON.stringify(marker)},'cleaned');process.exit(0)},100)`}});setInterval(()=>{},1000);console.log('ready')`;
  const child = spawn(process.execPath, ['-e', source], { env: { ...process.env, ELECTRON_RUN_AS_NODE: '1' }, stdio: ['ignore', 'pipe', 'ignore'] });
  await once(child.stdout, 'data');
  return { child, marker };
}
test('graceful quit waits for the owned child cleanup/exit and prevents repeated quit/SIGTERM', async () => {
  const { child, marker } = await backendFixture();
  let prepared = 0, quit = 0, prevented = 0, outcomes = [];
  const controller = gracefulQuit({ app: { quit: () => { quit++; assert.equal(child.exitCode, 0); assert(fs.existsSync(marker)); }, exit: () => assert.fail('unexpected forced app exit') },
    getBackend: () => child, prepare: () => { prepared++; }, onOutcome: value => outcomes.push(value), graceMs: 2000, forceMs: 500 });
  const event = { preventDefault: () => prevented++ };
  controller.beforeQuit(event); controller.beforeQuit(event);
  assert.equal(quit, 0); assert.equal(controller.ready, false);
  const result = await controller.pending;
  assert.equal(result.status, 'exited'); assert.equal(result.cleanupTimedOut, false);
  assert.equal(prepared, 1); assert.equal(quit, 1); assert.equal(prevented, 2); assert.equal(outcomes.length, 1);
  controller.beforeQuit(event); assert.equal(prevented, 2);
});
test('timeout signals only the owned child, observes forced exit, and reports incomplete cleanup', async () => {
  const { child, marker } = await backendFixture(true);
  const result = await stopOwnedBackend(child, { graceMs: 60, forceMs: 1000 });
  assert.equal(result.status, 'forced-exit'); assert.equal(result.signal, 'SIGKILL');
  assert.equal(result.cleanupTimedOut, true); assert.equal(fs.existsSync(marker), false);
  assert.equal(child.signalCode, 'SIGKILL');
  assert.equal((await stopOwnedBackend(child)).status, 'already-exited');
  assert.equal((await stopOwnedBackend(null)).status, 'not-started');
});
test('unconfirmed owned exit is bounded and cannot be reported as successful app shutdown', async () => {
  const child = new EventEmitter(); Object.assign(child, { pid: 123, exitCode: null, signalCode: null });
  const signals = []; child.kill = signal => { signals.push(signal); return false; };
  let failed = null;
  const controller = gracefulQuit({ app: { quit: () => assert.fail('unconfirmed exit must fail'), exit: code => { failed = code; } },
    getBackend: () => child, prepare: () => {}, graceMs: 5, forceMs: 5 });
  controller.beforeQuit({ preventDefault() {} });
  assert.equal((await controller.pending).status, 'exit-unconfirmed');
  assert.deepEqual(signals, ['SIGTERM', 'SIGKILL']); assert.equal(failed, 1);
});
