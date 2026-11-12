'use strict';
// Prefetch only the locked binary. Electron's installer retains its checksum
// validation and normal download cache; no test or build command is retried.
const { spawnSync } = require('node:child_process');

function ensureElectron({
  run = spawnSync,
  wait = milliseconds => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, milliseconds),
  installer = require.resolve('electron/install.js'),
  warn = console.warn,
} = {}) {
  for (let attempt = 1; attempt <= 3; attempt++) {
    const result = run(process.execPath, [installer], { stdio: 'inherit', timeout: 180000 });
    if (result.error) throw result.error;
    if (result.signal) throw new Error(`Electron installer terminated by ${result.signal}`);
    if (result.status === 0) return;
    if (attempt === 3) throw new Error('Locked Electron binary installation failed after 3 attempts');
    const delay = attempt * 5000;
    warn(`Electron binary installation failed; retrying download in ${delay / 1000}s (${attempt}/3).`);
    wait(delay);
  }
}

if (require.main === module) {
  try { ensureElectron(); }
  catch (error) { console.error(error.message); process.exitCode = 1; }
}
module.exports = { ensureElectron };
