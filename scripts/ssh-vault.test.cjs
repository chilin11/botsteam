'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const crypto = require('node:crypto');
const { SSHVault, credentialKey } = require('../desktop/ssh-vault.cjs');

const scope = { host: 'example.test', port: 22, user: 'alice', hostKey: 'SHA256:test', kind: 'ssh-password' };
const key = crypto.randomBytes(32);
const safeStorage = {
  isEncryptionAvailable: () => true,
  getSelectedStorageBackend: () => 'gnome_libsecret',
  encryptString(value) {
    const iv = crypto.randomBytes(12), cipher = crypto.createCipheriv('aes-256-gcm', key, iv);
    return Buffer.concat([iv, cipher.update(value, 'utf8'), cipher.final(), cipher.getAuthTag()]);
  },
  decryptString(value) {
    const decipher = crypto.createDecipheriv('aes-256-gcm', key, value.subarray(0, 12));
    decipher.setAuthTag(value.subarray(value.length - 16));
    return Buffer.concat([decipher.update(value.subarray(12, -16)), decipher.final()]).toString('utf8');
  },
};
function fixture(t, options = {}) {
  const dir = fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'ssh-vault-test-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  return { dir, file: path.join(dir, 'ssh-credentials.json'), vault: new SSHVault({ directory: dir, safeStorage, ...options }) };
}

test('encrypted credentials survive a new vault and are scoped to host identity and purpose', t => {
  const { dir, file, vault } = fixture(t);
  const secret = 'fixture-password-请勿保存明文';
  vault.set(scope, secret);
  assert.equal(vault.get(scope), secret);
  assert.equal(new SSHVault({ directory: dir, safeStorage }).get(scope), secret);
  assert.ok(!fs.readFileSync(file, 'utf8').includes(secret));
  if (process.platform !== 'win32') assert.equal(fs.statSync(file).mode & 0o777, 0o600);
  for (const changed of [{ host: 'other.test' }, { port: 23 }, { user: 'bob' }, { hostKey: 'SHA256:other' }, { kind: 'sudo-password' }]) {
    assert.equal(vault.get({ ...scope, ...changed }), null);
  }
  assert.equal(credentialKey(scope), credentialKey({ ...scope, host: 'EXAMPLE.TEST' }));
  assert.equal(vault.delete(scope), true);
  assert.equal(vault.get(scope), null);
  assert.equal(vault.delete(scope), false);
});

test('unavailable or insecure storage never writes a secret', t => {
  const fake = { ...safeStorage, getSelectedStorageBackend: () => 'basic_text' };
  const { file, vault } = fixture(t, { platform: 'linux', safeStorage: fake });
  assert.equal(vault.available(), false);
  assert.throws(() => vault.set(scope, 'secret'), /unavailable/);
  assert.equal(fs.existsSync(file), false);
});

test('corrupt vault is not replaced and crypto errors do not leak secrets', t => {
  const { file, vault } = fixture(t);
  fs.writeFileSync(file, 'broken');
  assert.throws(() => vault.set(scope, 'secret'), /existing data was preserved/);
  assert.equal(fs.readFileSync(file, 'utf8'), 'broken');
  fs.unlinkSync(file);
  const failing = new SSHVault({ directory: path.dirname(file), safeStorage: { ...safeStorage, encryptString() { throw Error('secret'); } } });
  assert.throws(() => failing.set(scope, 'secret'), err => !err.message.includes('secret'));
  assert.equal(fs.existsSync(file), false);
});

test('key passphrase requires an identity and does not collide with password', t => {
  const { vault } = fixture(t);
  assert.throws(() => vault.set({ ...scope, kind: 'ssh-key-passphrase' }, 'secret'), /scope/);
  const passphrase = { ...scope, kind: 'ssh-key-passphrase', identity: '/path/to/key' };
  vault.set(scope, 'password'); vault.set(passphrase, 'passphrase');
  assert.equal(vault.get(passphrase), 'passphrase');
  assert.equal(vault.get({ ...passphrase, identity: '/path/to/other' }), null);
  assert.equal(vault.get(scope), 'password');
});

test('swapped ciphertext cannot be decrypted for a different host', t => {
  const { file, vault } = fixture(t);
  const other = { ...scope, host: 'other.test' };
  vault.set(scope, 'first-password');
  vault.set(other, 'second-password');
  const data = JSON.parse(fs.readFileSync(file, 'utf8'));
  data.entries[credentialKey(other)] = data.entries[credentialKey(scope)];
  fs.writeFileSync(file, JSON.stringify(data));
  assert.throws(() => vault.get(other), /does not match its scope/);
  assert.equal(vault.get(scope), 'first-password');
});

test('forget removes all purposes, identities and host fingerprints for one account only', t => {
  const { vault } = fixture(t);
  const other = { ...scope, user: 'bob' };
  const sudo = { ...scope, kind: 'sudo-password' };
  const old = { ...scope, hostKey: 'SHA256:old' };
  for (const s of [scope, other, sudo, old]) vault.set(s, 'fixture');
  vault.forget({ ...scope, hostKey: 'forget-only' });
  for (const s of [scope, sudo, old]) assert.equal(vault.get(s), null);
  assert.equal(vault.get(other), 'fixture');
});
