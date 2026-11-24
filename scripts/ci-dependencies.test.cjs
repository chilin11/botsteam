'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { ensureElectron } = require('./ensure-electron.cjs');

function fixture(results) {
  const calls = [], delays = [];
  return {
    calls, delays,
    options: {
      installer: '/locked/electron/install.js', warn() {},
      run(...args) { calls.push(args); return results.shift(); },
      wait(delay) { delays.push(delay); },
    },
  };
}

test('Electron prefetch exits immediately when the locked installer succeeds', () => {
  const f = fixture([{ status: 0 }]);
  ensureElectron(f.options);
  assert.equal(f.calls.length, 1);
  assert.deepEqual(f.calls[0], [process.execPath, ['/locked/electron/install.js'], { stdio: 'inherit', timeout: 180000 }]);
  assert.deepEqual(f.delays, []);
});

test('Electron download failure backs off without retrying any test command', () => {
  const f = fixture([{ status: 1 }, { status: 1 }, { status: 0 }]);
  ensureElectron(f.options);
  assert.equal(f.calls.length, 3);
  assert.deepEqual(f.delays, [5000, 10000]);
  assert.ok(f.calls.every(call => call[1][0] === f.options.installer));
});

test('exhausted Electron installation attempts remain a hard CI failure', () => {
  const f = fixture([{ status: 1 }, { status: 1 }, { status: 1 }]);
  assert.throws(() => ensureElectron(f.options), /failed after 3 attempts/);
  assert.equal(f.calls.length, 3);
});

test('installer launch errors and termination signals are not hidden or retried', () => {
  for (const result of [{ error: new Error('ENOENT') }, { signal: 'SIGTERM' }]) {
    const f = fixture([result]);
    assert.throws(() => ensureElectron(f.options), /ENOENT|SIGTERM/);
    assert.equal(f.calls.length, 1);
    assert.deepEqual(f.delays, []);
  }
});

test('all desktop CI lanes prefetch cached Electron and reuse runner MSYS2', () => {
  const workflow = fs.readFileSync(path.join(__dirname, '../.github/workflows/build.yml'), 'utf8');
  assert.equal((workflow.match(/run: node scripts\/ensure-electron\.cjs/g) || []).length, 3);
  assert.equal((workflow.match(/key: electron-\$\{\{ runner\.os \}\}-\$\{\{ runner\.arch \}\}/g) || []).length, 3);
  assert.match(workflow, /uses: msys2\/setup-msys2@v2\s+with:[\s\S]*?release: false[\s\S]*?install: mingw-w64-x86_64-gcc/);
  assert.doesNotMatch(workflow, /continue-on-error/);
});

test('GitHub workflows can only be run manually', () => {
  const dir = path.join(__dirname, '../.github/workflows');
  const files = fs.readdirSync(dir).filter(name => /\.ya?ml$/i.test(name));
  assert.ok(files.includes('build.yml'), 'manual build workflow is missing');
  for (const file of files) {
    const workflow = fs.readFileSync(path.join(dir, file), 'utf8');
    const lines = workflow.split(/\r?\n/).filter(line => line.trim() && !line.trimStart().startsWith('#'));
    const start = lines.indexOf('on:');
    assert.notEqual(start, -1, `${file} must declare a manual trigger`);
    const next = lines.findIndex((line, index) => index > start && /^\S/.test(line));
    const entries = lines.slice(start + 1, next < 0 ? undefined : next).map(line => line.trim());
    assert.deepEqual(entries, ['workflow_dispatch:'], `${file} must not have automatic triggers`);
  }
});
