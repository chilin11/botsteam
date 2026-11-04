'use strict';

// Encrypted desktop-only SSH credentials. This module does not decide when a
// credential is trusted, when it is saved, or which operation may use it.
const fs = require('node:fs');
const path = require('node:path');
const { createHash, randomBytes } = require('node:crypto');

const kinds = new Set(['ssh-password', 'ssh-key-passphrase', 'sudo-password']);
const MAX_SECRET_BYTES = 64 * 1024;
const MAX_FILE_BYTES = 4 * 1024 * 1024;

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

class SSHVault {
  constructor({ directory, safeStorage, platform = process.platform }) {
    if (!path.isAbsolute(directory) || !safeStorage) throw new Error('Invalid SSH vault configuration');
    this.directory = directory;
    this.file = path.join(directory, 'ssh-credentials.json');
    this.safeStorage = safeStorage;
    this.platform = platform;
  }

  available() {
    try {
      if (!this.safeStorage.isEncryptionAvailable()) return false;
      if (this.platform === 'linux' && (typeof this.safeStorage.getSelectedStorageBackend !== 'function' ||
          !['gnome_libsecret', 'kwallet', 'kwallet5', 'kwallet6'].includes(this.safeStorage.getSelectedStorageBackend()))) return false;
      return true;
    } catch { return false; }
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
        if (!/^[a-f0-9]{64}$/.test(key) || typeof ciphertext !== 'string' || !/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(ciphertext) || !ciphertext) throw new Error();
      }
      return value;
    } catch { throw new Error('SSH vault is invalid; existing data was preserved'); }
  }

  get(scope) {
    const key = credentialKey(scope);
    if (!this.available()) throw new Error('Secure credential storage unavailable');
    const ciphertext = this.read().entries[key];
    if (!ciphertext) return null;
    try {
      const payload = JSON.parse(this.safeStorage.decryptString(Buffer.from(ciphertext, 'base64')));
      if (!payload || payload.key !== key || credentialKey(payload.scope) !== key || typeof payload.secret !== 'string') throw new Error();
      return payload.secret;
    } catch { throw new Error('SSH credential could not be decrypted or does not match its scope'); }
  }

  set(scope, secret) {
    const key = credentialKey(scope);
    if (typeof secret !== 'string' || !secret || Buffer.byteLength(secret, 'utf8') > MAX_SECRET_BYTES || secret.includes('\0')) throw new Error('Invalid SSH credential');
    if (!this.available()) throw new Error('Secure credential storage unavailable');
    const data = this.read();
    let encrypted;
    try { encrypted = this.safeStorage.encryptString(JSON.stringify({ key, scope, secret })); }
    catch { throw new Error('SSH credential could not be encrypted'); }
    if (!Buffer.isBuffer(encrypted) || !encrypted.length) throw new Error('SSH credential could not be encrypted');
    data.entries[key] = encrypted.toString('base64');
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
        const payload = JSON.parse(this.safeStorage.decryptString(Buffer.from(ciphertext, 'base64')));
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
