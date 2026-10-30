'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { parseProbe, mergePath, resolveEnv, userShellEnv } = require('../desktop/shell-path.cjs');

test('login-shell probe reads only PATH and toolchain variables between markers', () => {
  const out = parseProbe('Welcome!\n__BOTSTEAM_ENV_START__\nPATH=/opt/homebrew/bin:/usr/bin\nJAVA_HOME=/jdk\nOPENAI_API_KEY=secret\n__BOTSTEAM_ENV_END__\n');
  assert.deepEqual(out, { PATH: '/opt/homebrew/bin:/usr/bin', JAVA_HOME: '/jdk' }, 'secrets and unknown variables are never imported');
  assert.deepEqual(parseProbe('no markers'), {});
});

test('merge keeps shell order first, drops duplicates/relative dirs and adds existing package-manager dirs', () => {
  const exists = dir => dir === '/opt/homebrew/bin';
  assert.equal(mergePath('/Users/me/.nvm/bin:/usr/bin:relative', '/usr/bin:/bin', exists), '/Users/me/.nvm/bin:/usr/bin:/bin:/opt/homebrew/bin');
  assert.equal(mergePath('', '/usr/bin:/bin', () => false), '/usr/bin:/bin', 'a failed probe keeps the inherited PATH');
});

test('toolchain variables fill only what the GUI launch lacks, and only absolute paths', () => {
  const env = resolveEnv({ PATH: '/opt/homebrew/bin', JAVA_HOME: '/jdk', GOPATH: 'relative', ANDROID_HOME: '/sdk' }, { PATH: '/usr/bin', ANDROID_HOME: '/kept' });
  assert.equal(env.JAVA_HOME, '/jdk');assert.equal(env.GOPATH, undefined);assert.equal(env.ANDROID_HOME, undefined, 'inherited values win');
});

test('a real login shell probe from a minimal GUI-like environment returns a usable PATH', { skip: process.platform === 'win32' }, () => {
  const resolved = userShellEnv({ HOME: process.env.HOME, SHELL: process.env.SHELL, PATH: '/usr/bin:/bin' });
  const dirs = resolved.PATH.split(':');
  assert.ok(dirs.includes('/usr/bin') && dirs.includes('/bin'));
});
