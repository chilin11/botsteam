'use strict';
// No Go, paid model, daily database or OS input is used. Optional
// BOTSTEAM_CLIPBOARD_TEST=1 writes fixed test text to the real system clipboard.
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const scratch = process.env.PI_SCRATCH_DIR || os.tmpdir();
// Canonicalize only our new fixture root; macOS /var is a system symlink.
// Production migration must continue to reject symlinked source paths.
const home = fs.realpathSync(fs.mkdtempSync(path.join(scratch, 'botsteam-electron-test-')));
const env = { ...process.env, BOTSTEAM_DATA_HOME: home };
delete env.ELECTRON_RUN_AS_NODE;
const child = spawn(require('electron'), [path.resolve(__dirname, '../desktop/test-main.cjs')], { env, stdio: 'inherit' });
const timer = setTimeout(() => { child.kill('SIGKILL'); }, 90000);
child.on('error', error => { console.error(error.message); process.exitCode = 1; });
child.on('exit', code => {
  clearTimeout(timer);
  fs.rmSync(home, { recursive: true, force: true });
  process.exitCode = code === 0 ? 0 : 1;
});
