'use strict';
// Offline: no downloads and Pi is never executed.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const crypto = require('node:crypto');
const { verify } = require('./pi-engine.cjs');
const darwin = require('../resources/pi-engine/darwin.json');
const windows = require('../resources/pi-engine/windows.json');

test('one Pi release is pinned for macOS and Windows', () => {
  for (const key of ['repository', 'version', 'tag', 'sourceCommit', 'sourceURL']) assert.equal(windows[key], darwin[key]);
  assert.deepEqual(windows.checksums, darwin.checksums);
  assert.equal(darwin.tag, `v${darwin.version}`);
  const releaseURL = `${darwin.repository}/releases/download/${darwin.tag}`;
  assert.equal(darwin.checksums.url, `${releaseURL}/SHA256SUMS`);
  for (const asset of [darwin.asset, ...Object.values(windows.assets)]) {
    assert.equal(asset.url, `${releaseURL}/${asset.name}`);
    assert.match(asset.sha256, /^[0-9a-f]{64}$/);
    assert.ok(Number.isSafeInteger(asset.bytes) && asset.bytes > 0);
  }
});

test('the tracked macOS engine is the complete pinned release tree', () => {
  const result = verify();
  assert.equal(result.version, darwin.version);
  for (const needed of ['pi', 'package.json', 'photon_rs_bg.wasm']) assert.ok(needed in darwin.files, `${needed} must ship beside the executable`);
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
