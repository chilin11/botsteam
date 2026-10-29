'use strict';
// One-way WK -> Chromium migration. Never open the original WK SQLite with a
// SQLite connection: even a read-only connection can update its WAL shared map.
// Instead copy a bounded, stable DB + WAL using O_RDONLY/O_NOFOLLOW, and query
// the private temporary snapshot with Electron's built-in node:sqlite.
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const { execFileSync } = require('node:child_process');
const { TextDecoder } = require('node:util');
const IMPORT_FILE = 'ui-state-import.json';
const COMPLETE_FILE = 'legacy-ui-state-imported.json';
const MAX_IMPORT = 2 * 1024 * 1024;
const MAX_DB = 16 * 1024 * 1024;
const MAX_WAL = 32 * 1024 * 1024;
const MAX_ROWS = 4096;
const utf16 = new TextDecoder('utf-16le', { fatal: true, ignoreBOM: true });

function noSymlinks(value) {
  const absolute = path.resolve(value);
  let current = path.parse(absolute).root;
  for (const segment of absolute.slice(current.length).split(path.sep).filter(Boolean)) {
    current = path.join(current, segment);
    if (fs.lstatSync(current).isSymbolicLink()) throw new Error('Symlinks are not migration sources');
  }
  return absolute;
}
function sameFile(a, b) {
  return a.dev === b.dev && a.ino === b.ino && a.size === b.size && a.mtimeMs === b.mtimeMs && a.ctimeMs === b.ctimeMs;
}
function readRegular(file, maxBytes, budget) {
  noSymlinks(file);
  const before = fs.lstatSync(file);
  if (!before.isFile() || before.size > maxBytes) throw new Error('Invalid migration file');
  if (budget) {
    if (budget.bytes + before.size > 64 * 1024 * 1024) throw new Error('WK migration read limit exceeded');
    budget.bytes += before.size;
  }
  const fd = fs.openSync(file, fs.constants.O_RDONLY | fs.constants.O_NOFOLLOW);
  try {
    if (!sameFile(before, fs.fstatSync(fd))) throw new Error('Migration source changed');
    const data = Buffer.alloc(before.size);
    let offset = 0;
    while (offset < data.length) {
      const bytes = fs.readSync(fd, data, offset, data.length - offset, offset);
      if (!bytes) throw new Error('Incomplete migration file');
      offset += bytes;
    }
    if (!sameFile(before, fs.fstatSync(fd)) || !sameFile(before, fs.lstatSync(file))) throw new Error('Migration source changed');
    return { data, stat: before };
  } finally { fs.closeSync(fd); }
}
function present(file) {
  try { fs.lstatSync(file); return true; } catch (error) { if (error.code === 'ENOENT') return false; throw error; }
}
function writeNewPrivate(file, data) {
  noSymlinks(path.dirname(file));
  let fd;
  try {
    fd = fs.openSync(file, fs.constants.O_WRONLY | fs.constants.O_CREAT | fs.constants.O_EXCL | fs.constants.O_NOFOLLOW, 0o600);
    fs.writeFileSync(fd, data);
    fs.fsyncSync(fd);
    return true;
  } catch (error) {
    if (fd !== undefined) { try { fs.unlinkSync(file); } catch { /* Only our new file. */ } }
    if (error.code === 'EEXIST') return false;
    throw error;
  } finally { if (fd !== undefined) fs.closeSync(fd); }
}
function decodeOrigins(data, baseURL) {
  try {
    const wanted = new URL(baseURL);
    if (wanted.protocol !== 'http:' || wanted.hostname !== '127.0.0.1' || wanted.username || wanted.password) return false;
    const port = Number(wanted.port || 80);
    let offset = 0;
    const latin1 = () => {
      if (offset + 5 > data.length) throw new Error('Short origin');
      const length = data.readUInt32LE(offset); offset += 4;
      if (length < 1 || length > 255 || data[offset++] !== 1 || offset + length > data.length) throw new Error('Invalid origin string');
      const result = data.subarray(offset, offset + length).toString('latin1'); offset += length;
      return result;
    };
    for (let i = 0; i < 2; i++) {
      const scheme = latin1(), host = latin1();
      if (offset + 3 > data.length || data[offset++] !== 1) return false;
      const originPort = data.readUInt16LE(offset); offset += 2;
      if (scheme !== 'http' || host !== '127.0.0.1' || originPort !== port) return false;
    }
    return offset === data.length;
  } catch { return false; }
}
function sourceStores(root, baseURL) {
  noSymlinks(root);
  const stores = [];
  let seen = 0;
  const children = dir => {
    const result = [], iterator = fs.opendirSync(dir);
    try {
      let entry;
      while ((entry = iterator.readSync())) {
        if (++seen > 512) throw new Error('WK migration directory limit exceeded');
        if (!entry.isDirectory() || !/^[A-Za-z0-9_-]{1,128}$/.test(entry.name)) continue;
        const child = path.join(dir, entry.name);
        if (!fs.lstatSync(child).isDirectory()) continue;
        noSymlinks(child);
        result.push(child);
        if (result.length > 64) throw new Error('WK migration directory limit exceeded');
      }
    } finally { iterator.closeSync(); }
    return result;
  };
  // Fixed depth: Default/<top-origin hash>/<client-origin hash>/LocalStorage.
  for (const top of children(root)) {
    for (const client of children(top)) {
      if (stores.length >= 32) throw new Error('WK migration database limit exceeded');
      try {
        const origin = readRegular(path.join(client, 'origin'), 4096);
        if (!decodeOrigins(origin.data, baseURL)) continue;
        const file = path.join(client, 'LocalStorage', 'localstorage.sqlite3');
        noSymlinks(file);
        const stat = fs.lstatSync(file);
        if (stat.isFile() && stat.size <= MAX_DB) stores.push({ file, origin: path.join(client, 'origin'), originData: origin.data, stat });
      } catch { /* Unknown/invalid origins are never queried. */ }
    }
  }
  return stores.sort((a, b) => b.stat.mtimeMs - a.stat.mtimeMs);
}
function readStore(store, tempRoot, budget) {
  const dbFile = readRegular(store.file, MAX_DB, budget);
  const walFile = store.file + '-wal', shmFile = store.file + '-shm';
  const wal = present(walFile) ? readRegular(walFile, MAX_WAL, budget) : null;
  // We intentionally do NOT use/copy source SHM; reject symlink/oversized SHM.
  if (present(shmFile)) {
    noSymlinks(shmFile);
    const stat = fs.lstatSync(shmFile);
    if (!stat.isFile() || stat.size > 1024 * 1024) throw new Error('Invalid WK shared map');
  }
  if (!sameFile(dbFile.stat, fs.lstatSync(store.file)) || (wal ? !sameFile(wal.stat, fs.lstatSync(walFile)) : present(walFile))) throw new Error('WK database changed');
  if (!readRegular(store.origin, 4096).data.equals(store.originData)) throw new Error('WK origin changed');
  const temp = fs.mkdtempSync(path.join(tempRoot, 'botsteam-wk-read-'));
  let db;
  try {
    const snapshot = path.join(temp, 'localstorage.sqlite3');
    fs.writeFileSync(snapshot, dbFile.data, { mode: 0o600 });
    if (wal) fs.writeFileSync(snapshot + '-wal', wal.data, { mode: 0o600 });
    const { DatabaseSync } = require('node:sqlite');
    db = new DatabaseSync(snapshot, { readOnly: true, enableDoubleQuotedStringLiterals: false, allowExtension: false });
    db.exec('PRAGMA query_only=ON; PRAGMA trusted_schema=OFF; BEGIN');
    const table = db.prepare("SELECT type, sql FROM sqlite_schema WHERE name = 'ItemTable'").get();
    if (table?.type !== 'table' || !/^CREATE\s+TABLE\b/i.test(table.sql || '')) throw new Error('Not a WK ItemTable');
    const rows = db.prepare("SELECT key, value FROM ItemTable WHERE typeof(key) = 'text' AND substr(key,1,9) = 'botsteam_' LIMIT ?").all(MAX_ROWS + 1);
    if (rows.length > MAX_ROWS) throw new Error('WK migration row limit exceeded');
    const values = Object.create(null);
    for (const row of rows) {
      if (row.key.length > 8192) throw new Error('WK migration key limit exceeded');
      if (typeof row.value === 'string') values[row.key] = row.value;
      else if (ArrayBuffer.isView(row.value) && row.value.byteLength % 2 === 0 && row.value.byteLength <= MAX_IMPORT) {
        try { values[row.key] = utf16.decode(row.value); } catch { /* Invalid UTF-16 is not a string item. */ }
      }
    }
    db.exec('ROLLBACK');
    const data = JSON.stringify(values);
    if (Buffer.byteLength(data) > MAX_IMPORT) throw new Error('WK migration output limit exceeded');
    return Object.keys(values).length ? data : null;
  } finally {
    db?.close();
    fs.rmSync(temp, { recursive: true, force: true });
  }
}
function exportLegacyUI({ desktopHome, baseURL, isolated = false, platform = process.platform,
  home = os.homedir(), webkitRoot, tempRoot = os.tmpdir() }) {
  if (isolated || platform !== 'darwin') return { status: 'disabled' };
  try {
    if (present(path.join(desktopHome, COMPLETE_FILE))) return { status: 'completed' };
    if (present(path.join(desktopHome, IMPORT_FILE))) return { status: 'pending' };
    const root = webkitRoot || path.join(home, 'Library/WebKit/com.chi.botsteam/WebsiteData/Default');
    const stores = sourceStores(root, baseURL), budget = { bytes: 0 };
    for (const store of stores) {
      try {
        const data = readStore(store, tempRoot, budget);
        if (!data) continue;
        return { status: writeNewPrivate(path.join(desktopHome, IMPORT_FILE), data) ? 'exported' : 'pending' };
      } catch { /* Corrupt/busy/unsafe stores cannot prevent app startup. */ }
    }
    return { status: 'empty' };
  } catch { return { status: 'unavailable' }; }
}
function pendingUIState(desktopHome, isolated = false) {
  try {
    if (!isolated && present(path.join(desktopHome, COMPLETE_FILE))) return null;
    const source = readRegular(path.join(desktopHome, IMPORT_FILE), MAX_IMPORT);
    const object = JSON.parse(source.data.toString('utf8'));
    if (!object || typeof object !== 'object' || Array.isArray(object)) return null;
    const entries = Object.entries(object).filter(([key, value]) => key.startsWith('botsteam_') && typeof value === 'string');
    return entries.length ? { ...source, entries } : null;
  } catch { return null; }
}
function completeUIState(desktopHome, source) {
  const file = path.join(desktopHome, IMPORT_FILE);
  try {
    const current = readRegular(file, MAX_IMPORT);
    if (!sameFile(source.stat, current.stat) || !source.data.equals(current.data)) return false;
    const marker = path.join(desktopHome, COMPLETE_FILE);
    // Record completion BEFORE removing the pending file, so an interrupted
    // unlink cannot cause WK drafts to overwrite later Chromium state.
    if (!writeNewPrivate(marker, '{"version":1,"completed":true}\n')) readRegular(marker, 1024);
    fs.unlinkSync(file);
    return true;
  } catch { return false; }
}
async function importUIState({ desktopHome, webContents, baseURL, isolated = false }) {
  const source = pendingUIState(desktopHome, isolated);
  if (!source || webContents.isDestroyed()) return false;
  const origin = new URL(baseURL).origin;
  if (new URL(webContents.getURL()).origin !== origin) return false;
  const success = await webContents.executeJavaScript(`(() => { try {
    if (location.origin !== ${JSON.stringify(origin)}) return false;
    const entries = ${JSON.stringify(source.entries)};
    for (const [key, value] of entries) localStorage.setItem(key, value);
    return true;
  } catch { return false; } })()`);
  return success === true && completeUIState(desktopHome, source);
}
function safeWindowBounds(bounds, displays) {
  if (!bounds || !['x', 'y', 'width', 'height'].every(key => Number.isFinite(bounds[key]) && Math.abs(bounds[key]) <= 100000)
    || bounds.width < 860 || bounds.height < 580 || bounds.width > 16384 || bounds.height > 16384) return null;
  const rounded = Object.fromEntries(['x', 'y', 'width', 'height'].map(key => [key, Math.round(bounds[key])]));
  // Require a useful visible titlebar, not a single offscreen corner.
  return displays.some(({ workArea: area }) => Math.min(rounded.x + rounded.width, area.x + area.width) - Math.max(rounded.x, area.x) >= 100
    && rounded.y >= area.y && rounded.y + 32 <= area.y + area.height) ? rounded : null;
}
function cocoaWindowBounds(value, displays, primaryDisplay) {
  if (typeof value !== 'string') return null;
  const parts = value.trim().split(/\s+/);
  if (parts.length !== 8 || !parts.every(part => /^-?\d+(?:\.\d+)?$/.test(part))) return null;
  const [x, y, width, height, screenX, screenY, screenWidth, screenHeight] = parts.map(Number);
  if (![x, y, width, height, screenX, screenY, screenWidth, screenHeight].every(n => Number.isFinite(n) && Math.abs(n) <= 100000)
    || screenWidth < 1 || screenHeight < 1 || screenWidth > 32768 || screenHeight > 32768) return null;
  // Cocoa's global origin is bottom-left of the primary display; Electron's
  // global origin is its top-left (including negative coordinates for displays above it).
  const top = primaryDisplay.bounds.y + primaryDisplay.bounds.height - (y + height);
  return safeWindowBounds({ x, y: top, width, height }, displays);
}
function legacyWindowBounds({ isolated = false, platform = process.platform, displays, primaryDisplay,
  readDefault = () => execFileSync('/usr/bin/defaults', ['read', 'com.chi.botsteam', 'NSWindow Frame BotsTeamMainWindow'],
    { encoding: 'utf8', timeout: 2000, stdio: ['ignore', 'pipe', 'ignore'] }) }) {
  if (isolated || platform !== 'darwin') return null;
  try { return cocoaWindowBounds(readDefault(), displays, primaryDisplay); } catch { return null; }
}
module.exports = { exportLegacyUI, importUIState, pendingUIState, completeUIState, decodeOrigins,
  safeWindowBounds, cocoaWindowBounds, legacyWindowBounds, IMPORT_FILE, COMPLETE_FILE, MAX_IMPORT };
