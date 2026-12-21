'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const ts = require('typescript');
const { stopOwnedBackend, gracefulQuit } = require('../desktop/lifecycle.cjs');

const source = fs.readFileSync(path.join(__dirname, '../resources/extensions/control.ts'), 'utf8');
const compiled = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText;
async function activeTools(platform, capabilities, sshTools) {
  const hooks = {}, exports = {};
  let active = ['read', 'bash', 'powershell'];
  const definition = () => ({ label: 'fixture', parameters: {}, description: 'fixture' });
  const context = {
    exports, process: { platform, cwd: () => '/fixture', env: {
      BOTSTEAM_BRIDGE_URL: 'http://127.0.0.1:1/api/runtime', BOTSTEAM_RUN_TOKEN: 'fixture',
      BOTSTEAM_TOOL_CAPABILITIES: JSON.stringify(capabilities),
      ...(sshTools ? { BOTSTEAM_SSH_TOOLS: JSON.stringify(sshTools) } : {}),
    } },
    require: name => {
      if (name === './control-mcp.ts' || name === './control-command.ts') return require(path.join(__dirname, '../resources/extensions', name));
      assert.equal(name, '@earendil-works/pi-coding-agent');
      return { createWriteTool: definition, createEditTool: definition };
    },
    Set, Map, AbortSignal, Buffer, TextEncoder,
  };
  vm.runInNewContext(compiled, context, { filename: 'control.cjs' });
  const pi = {
    on: (name, handler) => { (hooks[name] ||= []).push(handler); }, registerTool() {},
    getActiveTools: () => active, setActiveTools: names => { active = names; },
  };
  await exports.default(pi);
  for (const hook of hooks.session_start || []) await hook({}, {});
  return [...active];
}

test('Windows activates only PowerShell and applies the shell role filter', async () => {
  const allowed = await activeTools('win32', ['shell']);
  assert(allowed.includes('powershell'));
  assert(!allowed.includes('bash'));
  const denied = await activeTools('win32', ['files']);
  assert(!denied.includes('powershell'));
  assert(!denied.includes('bash'));
});

test('POSIX uses Bash, while SSH preserves the remote tool allowlist on Windows', async () => {
  const local = await activeTools('darwin', ['shell']);
  assert(local.includes('bash'));
  assert(!local.includes('powershell'));
  assert.deepEqual(await activeTools('win32', ['files', 'shell'], ['read', 'bash']), ['read', 'bash']);
  assert.deepEqual(await activeTools('darwin', ['files', 'shell'], ['read', 'powershell']), ['read']);
  assert.deepEqual(await activeTools('win32', ['files'], ['read', 'bash', 'powershell']), ['read']);
});

test('owned stdin EOF drains before desktop quit without sending SIGTERM', async t => {
  const child = spawn(process.execPath, ['-e', `process.stdin.resume(); process.stdin.on('end', () => setTimeout(() => process.exit(0), 60)); console.log('ready');`], { stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true });
  t.after(() => { if (child.exitCode === null) child.kill('SIGKILL'); });
  await once(child.stdout, 'data');
  const signals = [], kill = child.kill.bind(child);
  child.kill = signal => { signals.push(signal); return kill(signal); };
  let quit = 0;
  const controller = gracefulQuit({ app: { quit: () => { quit++; assert.equal(child.exitCode, 0); }, exit: () => assert.fail('unconfirmed exit') },
    getBackend: () => child, prepare() {}, requestStop: owned => owned.stdin.end(), graceMs: 3000 });
  controller.beforeQuit({ preventDefault() {} });
  assert.equal(quit, 0);
  const outcome = await controller.pending;
  assert.equal(outcome.status, 'exited');
  assert.equal(outcome.cleanupTimedOut, false);
  assert.equal(quit, 1);
  assert.deepEqual(signals, []);
});

test('unresponsive pipe shutdown remains bounded and forces only the owned child', async t => {
  const child = spawn(process.execPath, ['-e', `process.stdin.resume(); setInterval(() => {}, 1000); console.log('ready');`], { stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true });
  t.after(() => { if (child.exitCode === null) child.kill('SIGKILL'); });
  await once(child.stdout, 'data');
  const signals = [], kill = child.kill.bind(child);
  child.kill = signal => { signals.push(signal); return kill(signal); };
  const result = await stopOwnedBackend(child, { requestStop: owned => owned.stdin.end(), graceMs: 60, forceMs: 3000 });
  assert.equal(result.status, 'forced-exit');
  assert.equal(result.cleanupTimedOut, true);
  assert.deepEqual(signals, ['SIGKILL']);
});
