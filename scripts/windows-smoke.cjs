'use strict';
// Native package acceptance only: no model prompt, user profile or live data.
// --resources also allows the same checks against isolated native Mac resources.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const { randomBytes } = require('node:crypto');
const { spawn, spawnSync } = require('node:child_process');
const readline = require('node:readline');
const { DatabaseSync } = require('node:sqlite');
const { stopOwnedBackend } = require('../desktop/lifecycle.cjs');

const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
async function bounded(promise, ms, label) {
  let timer;
  try { return await Promise.race([promise, new Promise((_, reject) => { timer = setTimeout(() => reject(new Error(`${label} timed out`)), ms); })]); }
  finally { clearTimeout(timer); }
}
function tracked(binary, args, options) {
  const child = spawn(binary, args, { ...options, windowsHide: true, stdio: ['pipe', 'pipe', 'pipe'] });
  child.output = ''; child.failure = null;
  for (const stream of [child.stdout, child.stderr]) stream.on('data', bytes => { child.output = (child.output + bytes.toString()).slice(-131072); });
  child.on('error', error => { child.failure = error; });
  return child;
}
async function until(child, predicate, label) {
  const end = Date.now() + 45000;
  while (Date.now() < end) {
    if (child.failure) throw child.failure;
    if (child.exitCode !== null || child.signalCode !== null) throw new Error(`${label}: process exited: ${child.output}`);
    const result = await predicate();
    if (result) return result;
    await sleep(50);
  }
  throw new Error(`${label} timed out: ${child.output}`);
}
async function stop(child, strict = true) {
  const outcome = await stopOwnedBackend(child, { requestStop: owned => owned.stdin.end(), graceMs: strict ? 25000 : 3000, forceMs: 5000 });
  if (strict) {
    assert.equal(outcome.cleanupTimedOut, false, `backend did not drain: ${child.output}`);
    assert.equal(child.exitCode, 0, `backend exit failed: ${child.output}`);
  }
  assert.notEqual(outcome.status, 'exit-unconfirmed');
}
async function runSmoke(resources) {
  const home = fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'botsteam-package-smoke-'));
  const children = [];
  try {
    // An allowlisted environment, never inherited API keys or the caller's Pi profile.
    const env = { PATH: process.env.PATH || '', SystemRoot: process.env.SystemRoot || '', WINDIR: process.env.WINDIR || '',
      HOME: home, USERPROFILE: home, APPDATA: home, LOCALAPPDATA: home, TMP: home, TEMP: home, TMPDIR: home,
      PI_CODING_AGENT_DIR: path.join(home, 'agent'), PI_OFFLINE: '1', PI_TELEMETRY: '0', NO_COLOR: '1', TERM: 'dumb' };
    fs.mkdirSync(env.PI_CODING_AGENT_DIR, { recursive: true });
    fs.writeFileSync(path.join(env.PI_CODING_AGENT_DIR, 'settings.json'), JSON.stringify({ retry: { enabled: false } }));
    const suffix = process.platform === 'win32' ? '.exe' : '';
    const backend = path.join(resources, `BotsTeam-backend${suffix}`), pi = path.join(resources, 'pi-engine', `pi${suffix}`);
    assert(fs.statSync(backend).isFile()); assert(fs.statSync(pi).isFile());
    const version = spawnSync(pi, ['--version'], { cwd: home, env, encoding: 'utf8', timeout: 30000, windowsHide: true });
    assert.equal(version.status, 0, version.error?.message || version.stderr);
    assert(version.stdout.trim(), 'Pi version was empty');
    const token = randomBytes(32).toString('hex'), dbFile = path.join(home, 'botsteam.db'), data = path.join(home, '.botsteam');
    const launchBackend = async () => {
      const child = tracked(backend, ['-addr=127.0.0.1:0', '-open=false', `-db=${dbFile}`, `-data-dir=${data}`, `-workspace=${home}`, `-pi=${pi}`, '-shutdown-on-stdin-eof'],
        { cwd: home, env: { ...env, BOTSTEAM_BROWSER_HOST_TOKEN: token } });
      children.push(child);
      await until(child, async () => {
        const url = child.output.match(/Desktop Workbench: (http:\/\/127\.0\.0\.1:\d+)/)?.[1];
        if (!url) return false;
        try {
          const response = await fetch(`${url}/api/browser-host/poll?ready=1`, { headers: { Authorization: `Bearer ${token}` }, signal: AbortSignal.timeout(1500) });
          await response.body?.cancel();
          return response.status === 204;
        } catch { return false; }
      }, 'authenticated backend readiness');
      return child;
    };
    const first = await launchBackend();
    await stop(first);
    assert.equal(fs.readFileSync(dbFile).subarray(0, 16).toString(), 'SQLite format 3\0');
    let db = new DatabaseSync(dbFile);
    try {
      assert(db.prepare("SELECT count(*) AS n FROM sqlite_master WHERE type='table'").get().n > 0);
      db.exec("CREATE TABLE windows_smoke (value TEXT NOT NULL); INSERT INTO windows_smoke VALUES ('persisted');");
    } finally { db.close(); }
    const second = await launchBackend();
    await stop(second);
    db = new DatabaseSync(dbFile, { readOnly: true });
    try {
      assert.equal(db.prepare('SELECT value FROM windows_smoke').get().value, 'persisted');
      assert.equal(db.prepare('PRAGMA integrity_check').get().integrity_check, 'ok');
    } finally { db.close(); }

    // Load the exact Go-embedded extension and validate real Pi active tools.
    const marker = path.join(home, 'extension-loaded.json'), wrapper = path.join(home, 'probe.ts');
    const extension = path.join(data, 'control-entry.ts');
    fs.writeFileSync(wrapper, `import control from ${JSON.stringify(pathToFileURL(extension).href)};\nimport { writeFileSync } from 'node:fs';\nexport default async function(pi) { await control(pi); pi.on('session_start', () => writeFileSync(${JSON.stringify(marker)}, JSON.stringify(pi.getActiveTools()))); }\n`);
    const rpc = tracked(pi, ['--mode', 'rpc', '--no-session', '--no-extensions', '--no-mcp', '--no-skills', '--no-prompt-templates', '--no-themes', '--no-context-files', '--no-approve', '-e', wrapper],
      { cwd: home, env: { ...env, BOTSTEAM_BRIDGE_URL: 'http://127.0.0.1:1/api/runtime', BOTSTEAM_RUN_TOKEN: 'isolated-smoke', BOTSTEAM_TOOL_CAPABILITIES: '["shell"]' } });
    children.push(rpc);
    const lines = readline.createInterface({ input: rpc.stdout });
    const reply = new Promise((resolve, reject) => {
      lines.on('line', line => {
        let message; try { message = JSON.parse(line); } catch { return; }
        if (message.id === 'package-smoke' && message.type === 'response') {
          if (!message.success) reject(new Error(JSON.stringify(message)));
          else resolve(message);
        }
      });
      rpc.once('error', reject);
      rpc.once('exit', () => reject(new Error(`Pi exited before RPC reply: ${rpc.output}`)));
    });
    rpc.stdin.write(JSON.stringify({ type: 'get_state', id: 'package-smoke' }) + '\n');
    await bounded(reply, 45000, 'Pi get_state RPC');
    await until(rpc, () => fs.existsSync(marker), 'actual control extension session_start');
    const tools = JSON.parse(fs.readFileSync(marker, 'utf8'));
    const shell = process.platform === 'win32' ? 'powershell' : 'bash';
    assert(tools.includes(shell), `native ${shell} did not activate: ${JSON.stringify(tools)}`);
    assert(!tools.includes(shell === 'bash' ? 'powershell' : 'bash'));
    await stop(rpc, false);
    lines.close();
    console.log(`Package smoke PASS (${process.platform}/${process.arch}): SQLite write/reopen/integrity; authenticated backend + stdin drain; Pi ${version.stdout.trim()} + RPC + control extension/${shell}; no model prompt.`);
  } finally {
    for (const child of children) {
      if (child.exitCode === null && child.signalCode === null) await stop(child, false);
    }
    fs.rmSync(home, { recursive: true, force: true });
  }
}
if (require.main === module) {
  const args = process.argv.slice(2);
  const resources = args[0] === '--resources' ? args[1] : args[0] && path.join(args[0], 'resources');
  if (!resources) { console.error('Usage: node scripts/windows-smoke.cjs <packaged-app-directory> | --resources <native-resources-directory>'); process.exitCode = 1; }
  else runSmoke(path.resolve(resources)).catch(error => { console.error(error.stack); process.exitCode = 1; });
}
module.exports = { runSmoke };
