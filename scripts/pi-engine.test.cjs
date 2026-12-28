'use strict';
// Offline: no downloads and Pi is never executed.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const crypto = require('node:crypto');
const { execFileSync } = require('node:child_process');
const { verify, install } = require('./pi-engine.cjs');
const darwin = require('../resources/pi-engine/darwin.json');
const windows = require('../resources/pi-engine/windows.json');

test('one Pi release is pinned for macOS and Windows', () => {
  for (const key of ['repository', 'version', 'tag', 'sourceCommit', 'sourceURL']) assert.equal(windows[key], darwin[key]);
  assert.deepEqual(windows.checksums, darwin.checksums);
  assert.deepEqual(windows.excluded, darwin.excluded);
  assert.equal(darwin.tag, `v${darwin.version}`);
  const releaseURL = `${darwin.repository}/releases/download/${darwin.tag}`;
  assert.equal(darwin.checksums.url, `${releaseURL}/SHA256SUMS`);
  for (const asset of [darwin.asset, ...Object.values(windows.assets)]) {
    assert.equal(asset.url, `${releaseURL}/${asset.name}`);
    assert.match(asset.sha256, /^[0-9a-f]{64}$/);
    assert.ok(Number.isSafeInteger(asset.bytes) && asset.bytes > 0);
  }
});

test('the tracked macOS engine is the pinned release tree without the GPL example', () => {
  const result = verify();
  assert.equal(result.version, darwin.version);
  for (const needed of ['pi', 'package.json', 'photon_rs_bg.wasm']) assert.ok(needed in darwin.files, `${needed} must ship beside the executable`);
  assert.deepEqual(darwin.excluded, ['examples/extensions/doom-overlay']);
  assert.ok(!Object.keys(darwin.files).some(file => /doom-overlay|doom\.(?:js|wasm)$/.test(file)));
});

test('install drops excluded release paths; verify refuses them on disk and in the inventory', async t => {
  const base = fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'pi-engine-install-'));
  t.after(() => fs.rmSync(base, { recursive: true, force: true }));
  const engine = path.join(base, 'engine'), archive = path.join(base, 'pi.tar.gz'), excluded = 'examples/extensions/doom-overlay';
  const macho = Buffer.alloc(64); macho.writeUInt32LE(0xfeedfacf, 0); macho.writeUInt32LE(0x0100000c, 4);
  const write = (root, rel, data, mode = 0o644) => { const file = path.join(root, rel); fs.mkdirSync(path.dirname(file), { recursive: true }); fs.writeFileSync(file, data, { mode }); };
  const pack = () => {
    execFileSync('tar', ['-czf', archive, '-C', base, 'pi'], { env: { ...process.env, COPYFILE_DISABLE: '1' } });
    const bytes = fs.readFileSync(archive);
    write(engine, 'darwin.json', JSON.stringify({ version: '9.9.9', executable: 'pi', owned: ['darwin.json'], excluded: [excluded], files: {},
      asset: { name: 'pi.tar.gz', root: 'pi', bytes: bytes.length, sha256: crypto.createHash('sha256').update(bytes).digest('hex') } }));
  };
  const release = path.join(base, 'pi');
  write(release, 'pi', macho, 0o755); write(release, 'package.json', JSON.stringify({ version: '9.9.9' }));
  write(release, `${excluded}/doom/build/doom.wasm`, 'gpl'); write(release, 'examples/extensions/doom-overlay-notes.ts', 'kept');
  pack(); write(engine, `${excluded}/index.ts`, 'left over');
  assert.deepEqual(await install(['--archive', archive], engine), { version: '9.9.9', files: 3 });
  const manifest = JSON.parse(fs.readFileSync(path.join(engine, 'darwin.json'), 'utf8'));
  assert.deepEqual(Object.keys(manifest.files), ['examples/extensions/doom-overlay-notes.ts', 'package.json', 'pi']);
  assert.deepEqual(manifest.excluded, [excluded], 'install keeps the exclusion');
  assert.ok(!fs.existsSync(path.join(engine, excluded)));
  fs.mkdirSync(path.join(engine, excluded)); assert.throws(() => verify(engine), /excluded path present: examples\/extensions\/doom-overlay/);
  write(engine, `${excluded}/index.ts`, 'x'); assert.throws(() => verify(engine), /excluded path present/);
  assert.throws(() => verify(engine, { ...manifest, files: { ...manifest.files, [`${excluded}/index.ts`]: '0' } }), /excluded path in inventory: examples\/extensions\/doom-overlay\/index\.ts/);
  // An upgrade that moves the example stops before the tracked tree is touched.
  fs.renameSync(path.join(release, excluded), path.join(release, 'examples/doom')); pack();
  await assert.rejects(install(['--archive', archive], engine), /Excluded path is not in the release/);
  assert.ok(fs.existsSync(path.join(engine, 'pi')));
});

test('verify rejects a modified, extra, missing or mismatched engine', t => {
  const dir = fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'pi-engine-fixture-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const macho = Buffer.alloc(64); macho.writeUInt32LE(0xfeedfacf, 0); macho.writeUInt32LE(0x0100000c, 4);
  const write = (rel, data, mode = 0o644) => { fs.mkdirSync(path.dirname(path.join(dir, rel)), { recursive: true }); fs.writeFileSync(path.join(dir, rel), data); fs.chmodSync(path.join(dir, rel), mode); };
  const digest = rel => crypto.createHash('sha256').update(fs.readFileSync(path.join(dir, rel))).digest('hex');
  write('pi', macho, 0o755); write('package.json', JSON.stringify({ version: '9.9.9' })); write('theme/dark.json', '{}');
  const manifest = { version: '9.9.9', executable: 'pi', owned: ['darwin.json'], files: {} };
  for (const rel of ['pi', 'package.json', 'theme/dark.json']) manifest.files[rel] = digest(rel);
  write('darwin.json', JSON.stringify(manifest));
  assert.deepEqual(verify(dir, manifest), { version: '9.9.9', files: 3 });
  write('theme/dark.json', '{"changed":true}'); assert.throws(() => verify(dir, manifest), /modified: theme\/dark\.json/);
  write('theme/dark.json', '{}'); write('extra.txt', 'x'); assert.throws(() => verify(dir, manifest), /unlisted file: extra\.txt/);
  fs.rmSync(path.join(dir, 'extra.txt')); fs.rmSync(path.join(dir, 'package.json')); assert.throws(() => verify(dir, manifest), /missing: package\.json/);
  assert.throws(() => verify(dir, { ...manifest, files: {} }), /no file inventory/);
  write('package.json', JSON.stringify({ version: '1.0.0' })); assert.throws(() => verify(dir, { ...manifest, files: { ...manifest.files, 'package.json': digest('package.json') } }), /version 1\.0\.0 != pinned 9\.9\.9/);
  write('pi', Buffer.from('#!/bin/sh\n'), 0o755); assert.throws(() => verify(dir, { ...manifest, files: { ...manifest.files, pi: digest('pi'), 'package.json': digest('package.json') }, version: '1.0.0' }), /not a Mach-O arm64/);
});
