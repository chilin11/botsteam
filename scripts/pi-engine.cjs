#!/usr/bin/env node
'use strict';
// The macOS Pi engine is the official release tree pinned by
// resources/pi-engine/darwin.json, without the paths in its `excluded` list
// (GPL-2.0 binaries that must not be tracked or shipped). Pi resolves package.json (its version) and
// photon_rs_bg.wasm (image decode/resize) next to its executable, so the binary
// alone is not a working engine.
//
//   node scripts/pi-engine.cjs verify                 # build/test gate; never executes Pi
//   node scripts/pi-engine.cjs install [--archive F]  # download (or use F), verify, replace, record inventory
//
// To upgrade: pin one official release in darwin.json and windows.json, then
// run install for the macOS inventory (scripts/pi-engine.test.cjs checks both pins).
// SSH hosts never get a
// remote Pi download; the remote runtime is unrelated to these pins.
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const crypto = require('node:crypto');
const { execFileSync } = require('node:child_process');

const ENGINE = path.resolve(__dirname, '../resources/pi-engine');
const MANIFEST = path.join(ENGINE, 'darwin.json');
// The tree is tracked in git: GitHub rejects any file above 100 MiB, so fail at
// install/verify rather than at push.
const MAX_FILES = 2000, MAX_FILE = 100 << 20, MAX_TOTAL = 512 << 20;

const sha256 = file => crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex');
const load = (file = MANIFEST) => JSON.parse(fs.readFileSync(file, 'utf8'));

// Regular files only, relative POSIX paths, sorted; links or special files are refused.
function walk(root) {
  const out = [];
  const visit = dir => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const full = path.join(dir, entry.name), rel = path.relative(root, full).split(path.sep).join('/');
      if (entry.isSymbolicLink()) throw new Error(`Refusing link in Pi engine: ${rel}`);
      if (entry.isDirectory()) visit(full);
      else if (entry.isFile()) out.push(rel);
      else throw new Error(`Refusing special file in Pi engine: ${rel}`);
    }
  };
  visit(root);
  return out.sort();
}

const isExcluded = (rel, manifest) => (manifest.excluded || []).some(prefix => rel === prefix || rel.startsWith(`${prefix}/`));

function isMachOArm64(file) {
  const fd = fs.openSync(file, 'r'), head = Buffer.alloc(8);
  try { fs.readSync(fd, head, 0, 8, 0); } finally { fs.closeSync(fd); }
  return head.readUInt32LE(0) === 0xfeedfacf && head.readUInt32LE(4) === 0x0100000c; // MH_MAGIC_64, CPU_TYPE_ARM64
}

function verify(engine = ENGINE, manifest = load(path.join(engine, 'darwin.json'))) {
  const problems = [], files = manifest.files || {};
  if (!Object.keys(files).length) problems.push('darwin.json has no file inventory; run `node scripts/pi-engine.cjs install`');
  for (const rel of manifest.excluded || []) if (fs.existsSync(path.join(engine, rel))) problems.push(`excluded path present: ${rel}`);
  for (const rel of Object.keys(files)) if (isExcluded(rel, manifest)) problems.push(`excluded path in inventory: ${rel}`);
  const present = walk(engine), owned = new Set(manifest.owned || []);
  for (const rel of present) if (!owned.has(rel) && !(rel in files) && !isExcluded(rel, manifest)) problems.push(`unlisted file: ${rel}`);
  for (const [rel, digest] of Object.entries(files)) {
    const full = path.join(engine, rel);
    if (!fs.existsSync(full)) { problems.push(`missing: ${rel}`); continue; }
    if (fs.statSync(full).size > MAX_FILE) problems.push(`over GitHub's 100 MiB file limit: ${rel}`);
    else if (sha256(full) !== digest) problems.push(`modified: ${rel}`);
  }
  const exe = path.join(engine, manifest.executable || 'pi');
  if (fs.existsSync(exe)) {
    if (!isMachOArm64(exe)) problems.push('executable is not a Mach-O arm64 binary');
    if ((fs.statSync(exe).mode & 0o111) === 0) problems.push('executable bit missing');
  }
  try {
    const pkg = JSON.parse(fs.readFileSync(path.join(engine, 'package.json'), 'utf8'));
    if (pkg.version !== manifest.version) problems.push(`package.json version ${pkg.version} != pinned ${manifest.version}`);
  } catch { problems.push('package.json missing or invalid'); }
  if (problems.length) throw new Error(`Pi engine does not match darwin.json (v${manifest.version}):\n  ${problems.slice(0, 20).join('\n  ')}`);
  return { version: manifest.version, files: Object.keys(files).length };
}

async function download(asset, target) {
  const response = await fetch(asset.url, { redirect: 'follow' });
  if (!response.ok) throw new Error(`Download failed: HTTP ${response.status}`);
  const bytes = Buffer.from(await response.arrayBuffer());
  fs.writeFileSync(target, bytes);
}

async function install(argv, engine = ENGINE) {
  const manifestFile = path.join(engine, 'darwin.json'), manifest = load(manifestFile), asset = manifest.asset;
  const scratch = fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'pi-engine-'));
  try {
    if (argv.length && (argv.length !== 2 || argv[0] !== '--archive' || !argv[1])) throw new Error('usage: pi-engine.cjs install [--archive FILE]');
    const localArchive = argv[1], archive = localArchive ? path.resolve(localArchive) : path.join(scratch, asset.name);
    if (!localArchive) await download(asset, archive);
    const size = fs.statSync(archive).size, digest = sha256(archive);
    if (size !== asset.bytes || digest !== asset.sha256) throw new Error(`Archive mismatch: ${size} bytes ${digest}, expected ${asset.bytes} ${asset.sha256}`);
    // Inspect the listing before extracting: one root folder, no absolute/parent paths.
    const listing = execFileSync('tar', ['-tzf', archive], { encoding: 'utf8', maxBuffer: 16 << 20 }).split('\n').filter(Boolean);
    if (listing.length > MAX_FILES) throw new Error('Archive has too many entries');
    for (const name of listing) if (name.startsWith('/') || name.split('/').includes('..') || !(name === `${asset.root}/` || name.startsWith(`${asset.root}/`))) throw new Error(`Unexpected archive path: ${name}`);
    const out = path.join(scratch, 'x'); fs.mkdirSync(out);
    execFileSync('tar', ['-xzf', archive, '-C', out, '--no-same-owner']);
    const root = path.join(out, asset.root);
    // A renamed example must fail here, not slip back into the tree.
    for (const rel of manifest.excluded || []) {
      if (!fs.existsSync(path.join(root, rel))) throw new Error(`Excluded path is not in the release; review darwin.json: ${rel}`);
      fs.rmSync(path.join(root, rel), { recursive: true });
    }
    const files = walk(root);
    let total = 0;
    for (const rel of files) { const n = fs.statSync(path.join(root, rel)).size; if (n > MAX_FILE) throw new Error(`Oversized file: ${rel}`); total += n; }
    if (total > MAX_TOTAL) throw new Error('Archive expands beyond the size limit');
    const owned = new Set(manifest.owned || []);
    for (const rel of files) if (owned.has(rel)) throw new Error(`Release file collides with a BotsTeam-owned file: ${rel}`);
    // Replace everything except BotsTeam-owned files; the remaining tree is copied verbatim.
    for (const rel of walk(engine)) if (!owned.has(rel)) fs.rmSync(path.join(engine, rel));
    for (const dir of fs.readdirSync(engine, { withFileTypes: true })) if (dir.isDirectory()) fs.rmSync(path.join(engine, dir.name), { recursive: true });
    const inventory = {};
    for (const rel of files) {
      const from = path.join(root, rel), to = path.join(engine, rel);
      fs.mkdirSync(path.dirname(to), { recursive: true });
      fs.copyFileSync(from, to); fs.chmodSync(to, fs.statSync(from).mode & 0o777);
      inventory[rel] = sha256(to);
    }
    manifest.files = inventory;
    fs.writeFileSync(manifestFile, JSON.stringify(manifest, null, 2) + '\n');
    return verify(engine);
  } finally { fs.rmSync(scratch, { recursive: true, force: true }); }
}

module.exports = { verify, install, walk, isMachOArm64, load };

if (require.main === module) {
  const [command, ...rest] = process.argv.slice(2);
  (command === 'install' ? install(rest) : command === 'verify' ? Promise.resolve(verify()) : Promise.reject(new Error('usage: pi-engine.cjs verify | install [--archive FILE]')))
    .then(result => console.log(`Pi engine OK: v${result.version}, ${result.files} files match darwin.json`))
    .catch(error => { console.error(error.message); process.exit(1); });
}
