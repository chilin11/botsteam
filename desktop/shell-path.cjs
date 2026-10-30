'use strict';
// A GUI launch on macOS inherits launchd's minimal environment (PATH
// /usr/bin:/bin:..., no JAVA_HOME), so Bots' shell commands could not find
// Homebrew/nvm/JDK tools that work in Terminal and wasted runs probing for them.
// Resolve the login-shell PATH plus a small allowlist of toolchain locations once
// at startup (as editors do). Secrets such as API keys are never imported.
// Pi still prepends its own private bin directory.
const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const START = '__BOTSTEAM_ENV_START__', END = '__BOTSTEAM_ENV_END__';
const FALLBACK = ['/opt/homebrew/bin', '/opt/homebrew/sbin', '/usr/local/bin'];
// Toolchain locations only: each must be an absolute path.
const TOOLCHAIN = ['JAVA_HOME', 'ANDROID_HOME', 'ANDROID_SDK_ROOT', 'ANDROID_NDK_HOME', 'GOPATH', 'GOROOT', 'NVM_DIR', 'PNPM_HOME', 'BUN_INSTALL', 'VOLTA_HOME', 'CARGO_HOME', 'RUSTUP_HOME', 'PYENV_ROOT', 'DEVELOPER_DIR'];

// Reads NAME=value lines printed between markers; banners or warnings are ignored.
function parseProbe(output) {
  const text = String(output || '');
  const start = text.lastIndexOf(START), end = text.lastIndexOf(END);
  if (start < 0 || end <= start) return {};
  const out = {};
  for (const line of text.slice(start + START.length, end).split('\n')) {
    const at = line.indexOf('=');
    if (at <= 0) continue;
    const name = line.slice(0, at), value = line.slice(at + 1);
    if ((name === 'PATH' || TOOLCHAIN.includes(name)) && value && value.length <= 32768 && !/[\r\0]/.test(value)) out[name] = value;
  }
  return out;
}

// Ordered, de-duplicated absolute directories: login shell, inherited, then
// common package-manager locations that actually exist.
function mergePath(shellPath, inherited, exists = dir => { try { return fs.statSync(dir).isDirectory(); } catch { return false; } }) {
  const out = [], seen = new Set();
  const add = dir => { if (dir && path.isAbsolute(dir) && !seen.has(dir)) { seen.add(dir); out.push(dir); } };
  for (const dir of String(shellPath || '').split(':')) add(dir);
  for (const dir of String(inherited || '').split(':')) add(dir);
  for (const dir of FALLBACK) if (!seen.has(dir) && exists(dir)) add(dir);
  return out.join(':');
}

// Environment overrides for the backend: merged PATH plus toolchain variables the
// GUI launch lacks. Values already inherited win; only absolute paths are taken.
function resolveEnv(probed, env) {
  const out = { PATH: mergePath(probed.PATH, env.PATH) };
  for (const name of TOOLCHAIN) if (!env[name] && probed[name] && path.isAbsolute(probed[name])) out[name] = probed[name];
  return out;
}

function userShellEnv(env = process.env, platform = process.platform) {
  if (platform === 'win32') return { PATH: env.PATH || '' };
  let probed = {};
  const shell = env.SHELL && path.isAbsolute(env.SHELL) ? env.SHELL : '/bin/zsh';
  const script = `printf '%s\\n' '${START}'; for n in PATH ${TOOLCHAIN.join(' ')}; do eval "v=\\\${$n-}"; [ -n "$v" ] && printf '%s=%s\\n' "$n" "$v"; done; printf '%s\\n' '${END}'`;
  try {
    const result = spawnSync(shell, ['-ilc', script], {
      encoding: 'utf8', timeout: 4000, stdio: ['ignore', 'pipe', 'ignore'], env: { ...env, BOTSTEAM_SHELL_PATH_PROBE: '1' },
    });
    probed = parseProbe(result.stdout);
  } catch { /* Keep the inherited environment plus known locations. */ }
  return resolveEnv(probed, env);
}

module.exports = { parseProbe, mergePath, resolveEnv, userShellEnv, TOOLCHAIN };
