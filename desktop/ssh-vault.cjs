'use strict';

// Encrypted desktop-only SSH credentials. This module does not decide when a
// credential is trusted, when it is saved, or which operation may use it.
//
// Two ciphers share one file. `safeStorage` entries are bare base64. With
// `localKey` (macOS) new entries are `local:`-prefixed AES-256-GCM under a
// random key in the owner-only `ssh-vault.key`, so reading them never raises a
// Keychain prompt. That is file-permission protection, like an unencrypted
// ~/.ssh key: other processes of the same OS account can read it. Older
// Keychain entries are re-encrypted locally the first time one decrypts.
const fs = require('node:fs');
const path = require('node:path');
const { createHash, randomBytes, createCipheriv, createDecipheriv } = require('node:crypto');

const kinds = new Set(['ssh-password', 'ssh-key-passphrase', 'sudo-password']);
const MAX_SECRET_BYTES = 64 * 1024;
const MAX_FILE_BYTES = 4 * 1024 * 1024;
const LOCAL = 'local:';
const BASE64 = /^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/;

function credentialKey(scope) {
  if (!scope || typeof scope !== 'object' || typeof scope.host !== 'string' || !scope.host.trim() ||
      typeof scope.user !== 'string' || !scope.user || !Number.isInteger(scope.port) || scope.port < 1 || scope.port > 65535 ||
      typeof scope.hostKey !== 'string' || !scope.hostKey || !kinds.has(scope.kind) ||
      (scope.kind === 'ssh-key-passphrase' && (typeof scope.identity !== 'string' || !scope.identity))) {
    throw new Error('Invalid SSH credential scope');
  }
  const fields = [scope.host.trim().toLowerCase(), scope.port, scope.user, scope.hostKey, scope.kind,
    scope.kind === 'ssh-key-passphrase' ? scope.identity : ''];
  if (fields.some(v => typeof v === 'string' && (v.length > 4096 || /[\u0000\r\n]/.test(v)))) {
    throw new Error('Invalid SSH credential scope');
  }
  return createHash('sha256').update(JSON.stringify(fields)).digest('hex');
}

// Owner-only random key file. Never replaced: an unreadable or unsafe file is
// an error, so existing ciphertext is not orphaned by a silently new key.
class LocalKey {
  constructor(directory) { this.directory = directory; this.file = path.join(directory, 'ssh-vault.key'); }
  load(create) {
    let st;
    try { st = fs.lstatSync(this.file); }
    catch (err) {
      if (err.code !== 'ENOENT') throw new Error('SSH vault key cannot be read');
      if (!create) return null;
      const key = randomBytes(32);
      let fd;
      try {
        fd = fs.openSync(this.file, 'wx', 0o600);
        fs.writeFileSync(fd, key); fs.fsyncSync(fd); fs.closeSync(fd); fd = undefined;
      } catch {
        if (fd !== undefined) { try { fs.closeSync(fd); } catch {} try { fs.unlinkSync(this.file); } catch {} }
        throw new Error('SSH vault key could not be created');
      }
      return key;
    }
    if (!st.isFile() || st.isSymbolicLink() || st.size !== 32 || (process.platform !== 'win32' && (st.mode & 0o077))) throw new Error('SSH vault key is invalid; existing data was preserved');
    let key;
    try { key = fs.readFileSync(this.file); } catch { throw new Error('SSH vault key cannot be read'); }
    if (key.length !== 32) throw new Error('SSH vault key is invalid; existing data was preserved');
    return key;
  }
  encrypt(text) {
    const iv = randomBytes(12), cipher = createCipheriv('aes-256-gcm', this.load(true), iv);
    return LOCAL + Buffer.concat([iv, cipher.update(text, 'utf8'), cipher.final(), cipher.getAuthTag()]).toString('base64');
  }
  decrypt(entry) {
    const raw = Buffer.from(entry.slice(LOCAL.length), 'base64'), key = this.load(false);
    if (!key || raw.length < 29) throw new Error();
    const decipher = createDecipheriv('aes-256-gcm', key, raw.subarray(0, 12));
    decipher.setAuthTag(raw.subarray(raw.length - 16));
    return Buffer.concat([decipher.update(raw.subarray(12, raw.length - 16)), decipher.final()]).toString('utf8');
  }
}

class SSHVault {
  constructor({ directory, safeStorage, platform = process.platform, localKey = false }) {
    if (!path.isAbsolute(directory) || !safeStorage) throw new Error('Invalid SSH vault configuration');
    this.directory = directory;
    this.file = path.join(directory, 'ssh-credentials.json');
    this.safeStorage = safeStorage;
    this.platform = platform;
    this.local = localKey ? new LocalKey(directory) : null;
  }

  // OS-protected storage; on macOS this may raise a Keychain prompt.
  osAvailable() {
    try {
      if (!this.safeStorage.isEncryptionAvailable()) return false;
      if (this.platform === 'linux' && (typeof this.safeStorage.getSelectedStorageBackend !== 'function' ||
          !['gnome_libsecret', 'kwallet', 'kwallet5', 'kwallet6'].includes(this.safeStorage.getSelectedStorageBackend()))) return false;
      return true;
    } catch { return false; }
  }

  available() {
    if (!this.local) return this.osAvailable();
    try {
      if (this.local.load(false)) return true;
      const hasLocalEntries = Object.values(this.read().entries).some(entry => entry.startsWith(LOCAL));
      return !!this.local.load(!hasLocalEntries);
    } catch { return false; }
  }

  // Plaintext payload of one stored entry. Legacy entries need the OS store.
  open(entry) {
    if (entry.startsWith(LOCAL)) { if (!this.local) throw new Error(); return this.local.decrypt(entry); }
    if (!this.osAvailable()) throw new Error();
    return this.safeStorage.decryptString(Buffer.from(entry, 'base64'));
  }

  seal(text) {
    if (this.local) return this.local.encrypt(text);
    const encrypted = this.safeStorage.encryptString(text);
    if (!Buffer.isBuffer(encrypted) || !encrypted.length) throw new Error();
    return encrypted.toString('base64');
  }

  // The OS store just answered, so the remaining legacy entries decrypt without
  // another prompt. Best effort: a failure leaves the original entries intact.
  migrate() {
    if (!this.local) return;
    try {
      const data = this.read();
      let changed = false;
      for (const [key, entry] of Object.entries(data.entries)) {
        if (entry.startsWith(LOCAL)) continue;
        try {
          const text = this.safeStorage.decryptString(Buffer.from(entry, 'base64')), payload = JSON.parse(text);
          if (!payload || payload.key !== key || credentialKey(payload.scope) !== key || typeof payload.secret !== 'string') continue;
          data.entries[key] = this.local.encrypt(text); changed = true;
        } catch { /* keep the legacy entry */ }
      }
      if (changed) this.write(data);
    } catch { /* migration is retried on the next legacy read */ }
  }

  read() {
    let raw;
    try {
      const st = fs.lstatSync(this.file);
      if (!st.isFile() || st.isSymbolicLink() || st.size > MAX_FILE_BYTES) throw new Error('Invalid SSH vault file');
      raw = fs.readFileSync(this.file, 'utf8');
    } catch (err) {
      if (err.code === 'ENOENT') return { version: 1, entries: {} };
      throw new Error('SSH vault cannot be read');
    }
    try {
      const value = JSON.parse(raw);
      if (!value || value.version !== 1 || !value.entries || Array.isArray(value.entries) || typeof value.entries !== 'object') throw new Error();
      for (const [key, ciphertext] of Object.entries(value.entries)) {
        const body = typeof ciphertext === 'string' && ciphertext.startsWith(LOCAL) ? ciphertext.slice(LOCAL.length) : ciphertext;
        if (!/^[a-f0-9]{64}$/.test(key) || typeof body !== 'string' || !body || !BASE64.test(body)) throw new Error();
      }
      return value;
    } catch { throw new Error('SSH vault is invalid; existing data was preserved'); }
  }

  get(scope) {
    const key = credentialKey(scope);
    if (!this.available()) throw new Error('Secure credential storage unavailable');
    const ciphertext = this.read().entries[key];
    if (!ciphertext) return null;
    let secret;
    try {
      const payload = JSON.parse(this.open(ciphertext));
      if (!payload || payload.key !== key || credentialKey(payload.scope) !== key || typeof payload.secret !== 'string') throw new Error();
      secret = payload.secret;
    } catch { throw new Error('SSH credential could not be decrypted or does not match its scope'); }
    if (!ciphertext.startsWith(LOCAL)) this.migrate();
    return secret;
  }

  set(scope, secret) {
    const key = credentialKey(scope);
    if (typeof secret !== 'string' || !secret || Buffer.byteLength(secret, 'utf8') > MAX_SECRET_BYTES || secret.includes('\0')) throw new Error('Invalid SSH credential');
    if (!this.available()) throw new Error('Secure credential storage unavailable');
    const data = this.read();
    let encrypted;
    try { encrypted = this.seal(JSON.stringify({ key, scope, secret })); }
    catch { throw new Error('SSH credential could not be encrypted'); }
    data.entries[key] = encrypted;
    this.write(data);
  }

  delete(scope) {
    const key = credentialKey(scope);
    const data = this.read();
    if (!(key in data.entries)) return false;
    delete data.entries[key];
    this.write(data);
    return true;
  }

  forget(scope) {
    credentialKey(scope);
    const data = this.read();
    if (!Object.keys(data.entries).length) return;
    if (!this.available()) throw new Error('Secure credential storage unavailable');
    try {
      for (const [key, ciphertext] of Object.entries(data.entries)) {
        const payload = JSON.parse(this.open(ciphertext));
        if (payload.key !== key || credentialKey(payload.scope) !== key) throw Error();
        const saved = payload.scope;
        if (saved.host.trim().toLowerCase() === scope.host.trim().toLowerCase() && saved.port === scope.port && saved.user === scope.user) delete data.entries[key];
      }
    } catch { throw new Error('SSH vault could not be read; existing data was preserved'); }
    this.write(data);
  }

  write(data) {
    const content = JSON.stringify(data);
    if (Buffer.byteLength(content) > MAX_FILE_BYTES) throw new Error('SSH vault is full');
    const temp = path.join(this.directory, `.ssh-credentials-${randomBytes(16).toString('hex')}.tmp`);
    let fd;
    try {
      fd = fs.openSync(temp, 'wx', 0o600);
      fs.writeFileSync(fd, content, 'utf8');
      fs.fsyncSync(fd);
      fs.closeSync(fd); fd = undefined;
      fs.renameSync(temp, this.file);
    } catch {
      if (fd !== undefined) try { fs.closeSync(fd); } catch {}
      try { fs.unlinkSync(temp); } catch {}
      throw new Error('SSH vault could not be saved; existing data was preserved');
    }
  }
}

module.exports = { SSHVault, credentialKey };
