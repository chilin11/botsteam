'use strict';
// Download only the pinned official archive. PowerShell performs native extraction.
const fs = require('node:fs/promises');
const { createReadStream, createWriteStream } = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const { createHash } = require('node:crypto');
const { Readable, Transform } = require('node:stream');
const { pipeline } = require('node:stream/promises');
const manifest = require('../resources/pi-engine/windows.json');

function selectAsset(arch = 'x64') {
  const asset = manifest.assets[arch];
  if (!asset?.desktopBuildSupported) throw new Error(`Unsupported Windows desktop architecture: ${arch}; only x64 is enabled.`);
  return asset;
}

async function fingerprint(file) {
  const hash = createHash('sha256');
  let bytes = 0;
  for await (const chunk of createReadStream(file)) { hash.update(chunk); bytes += chunk.length; }
  return { bytes, sha256: hash.digest('hex') };
}

async function verifyArchive(file, asset = selectAsset()) {
  const actual = await fingerprint(file);
  if (actual.bytes !== asset.bytes) throw new Error(`Pi archive size mismatch: expected ${asset.bytes}, got ${actual.bytes}.`);
  if (actual.sha256 !== asset.sha256) throw new Error('Pi archive SHA-256 mismatch; refusing to extract or package.');
  return actual;
}

// Check DOS + PE/COFF + PE32+ headers, not just the .exe extension or MZ magic.
function assertPE(header, arch = 'x64', label = 'Executable', peOffset) {
  if (arch !== 'x64') throw new Error(`Unsupported PE target architecture: ${arch}`);
  if (header.length < 64 || header.toString('ascii', 0, 2) !== 'MZ') throw new Error(`${label}: expected Windows PE executable (not Mach-O, ELF or a shim).`);
  const offset = peOffset ?? header.readUInt32LE(0x3c);
  if (offset < 64 || offset + 26 > header.length || header.toString('binary', offset, offset + 4) !== 'PE\0\0') throw new Error(`${label}: invalid PE header.`);
  if (header.readUInt16LE(offset + 4) !== 0x8664) throw new Error(`${label}: PE architecture mismatch; expected Windows x64 (AMD64).`);
  if (!(header.readUInt16LE(offset + 22) & 0x0002) || header.readUInt16LE(offset + 24) !== 0x020b) throw new Error(`${label}: expected executable PE32+ image.`);
}

async function validatePEFile(file) {
  const handle = await fs.open(file, 'r');
  try {
    const dos = Buffer.alloc(64);
    const { bytesRead } = await handle.read(dos, 0, dos.length, 0);
    if (bytesRead !== 64 || dos.toString('ascii', 0, 2) !== 'MZ') return assertPE(dos.subarray(0, bytesRead), 'x64', file);
    const offset = dos.readUInt32LE(0x3c);
    const stat = await handle.stat();
    if (offset < 64 || offset > 1024 * 1024 || offset + 26 > stat.size) throw new Error(`${file}: invalid PE header offset.`);
    // Relocate just the PE header after DOS to keep validation bounded for large Pi binaries.
    const header = Buffer.alloc(90);
    dos.copy(header);
    const pe = await handle.read(header, 64, 26, offset);
    if (pe.bytesRead !== 26) throw new Error(`${file}: truncated PE header.`);
    assertPE(header, 'x64', file, 64);
  } finally { await handle.close(); }
}

async function inventory(directory, prefix = '') {
  const result = [];
  for (const entry of await fs.readdir(path.join(directory, prefix), { withFileTypes: true })) {
    const relative = prefix ? `${prefix}/${entry.name}` : entry.name;
    if (relative === manifest.provenanceFile) continue;
    if (entry.isDirectory()) result.push(...await inventory(directory, relative));
    else if (entry.isFile()) result.push({ path: relative, ...await fingerprint(path.join(directory, relative)) });
    else throw new Error(`Pi archive contains a non-regular entry: ${relative}`);
  }
  return result.sort((a, b) => a.path < b.path ? -1 : a.path > b.path ? 1 : 0);
}

// The release's GPL-2.0 example must not be shipped; everything else stays as extracted.
async function removeExcluded(directory) {
  for (const name of manifest.excluded) await fs.rm(path.join(directory, name), { recursive: true });
}

async function validatePiDirectory(directory) {
  for (const name of manifest.excluded) {
    if (await fs.lstat(path.join(directory, name)).catch(error => { if (error.code !== 'ENOENT') throw error; })) throw new Error(`Excluded path present in Pi directory: ${name}`);
  }
  const files = await inventory(directory);
  for (const name of manifest.requiredFiles) {
    if (!files.some(file => file.path === name && file.bytes > 0)) throw new Error(`Incomplete Pi directory: missing ${name}`);
  }
  for (const name of manifest.requiredDirectories) {
    if (!files.some(file => file.path.startsWith(`${name}/`) && file.bytes > 0)) throw new Error(`Incomplete Pi directory: missing or empty ${name}`);
  }
  const pkg = JSON.parse(await fs.readFile(path.join(directory, 'package.json'), 'utf8'));
  if (pkg.version !== manifest.version) throw new Error(`Pi version mismatch: expected ${manifest.version}, got ${pkg.version}`);
  const native = files.filter(file => /\.(exe|dll|node)$/i.test(file.path));
  if (!native.some(file => file.path.startsWith('native/win32/prebuilds/win32-x64/'))) throw new Error('Pi native Windows x64 companion binary is missing.');
  for (const file of native) await validatePEFile(path.join(directory, file.path));
  return files;
}

function provenanceHeader() {
  return { schema: manifest.schema, version: manifest.version, sourceCommit: manifest.sourceCommit, sourceURL: manifest.sourceURL, asset: selectAsset(), excluded: manifest.excluded };
}

async function prepareDirectory(directory, archive) {
  await verifyArchive(archive);
  await removeExcluded(directory);
  const files = await validatePiDirectory(directory);
  const provenance = { ...provenanceHeader(), files };
  await fs.writeFile(path.join(directory, manifest.provenanceFile), `${JSON.stringify(provenance, null, 2)}\n`);
  return provenance;
}

async function verifyDirectory(directory) {
  const provenance = JSON.parse(await fs.readFile(path.join(directory, manifest.provenanceFile), 'utf8'));
  const { files, ...header } = provenance;
  if (JSON.stringify(header) !== JSON.stringify(provenanceHeader())) throw new Error('Pi provenance does not match the pinned Windows x64 release.');
  const actual = await validatePiDirectory(directory);
  if (JSON.stringify(files) !== JSON.stringify(actual)) throw new Error('Pi companion files differ from the verified archive inventory. Fetch and extract again.');
  return provenance;
}

async function download() {
  const asset = selectAsset();
  const directory = await fs.mkdtemp(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'botsteam-pi-windows-'));
  try {
    const archive = path.join(directory, asset.name);
    const response = await fetch(asset.url, { signal: AbortSignal.timeout(180000) });
    if (!response.ok || !response.body) throw new Error(`Pi download failed: HTTP ${response.status}`);
    let bytes = 0;
    const bounded = new Transform({ transform(chunk, encoding, callback) {
      bytes += chunk.length;
      callback(bytes > asset.bytes ? new Error('Pi download exceeds the pinned archive size.') : null, chunk);
    } });
    await pipeline(Readable.fromWeb(response.body), bounded, createWriteStream(archive, { flags: 'wx' }));
    await verifyArchive(archive);
    await fs.writeFile(path.join(directory, 'download.json'), `${JSON.stringify(provenanceHeader(), null, 2)}\n`);
    return { directory, archive };
  } catch (error) {
    await fs.rm(directory, { recursive: true, force: true });
    throw error;
  }
}

async function main(args) {
  if (args[0] === 'download' && args.length === 1) console.log(JSON.stringify(await download()));
  else if (args[0] === 'prepare' && args.length === 3) await prepareDirectory(path.resolve(args[1]), path.resolve(args[2]));
  else if (args[0] === 'verify' && args.length === 2) await verifyDirectory(path.resolve(args[1]));
  else throw new Error('Usage: node scripts/fetch-pi-windows.cjs download | prepare <extracted-directory> <verified-zip> | verify <pi-directory>');
}

module.exports = { selectAsset, verifyArchive, assertPE, validatePEFile, removeExcluded, validatePiDirectory, inventory, provenanceHeader, prepareDirectory, verifyDirectory, main };
if (require.main === module) main(process.argv.slice(2)).catch(error => { console.error(error.message); process.exitCode = 1; });
