'use strict';
// Pure MCP bridge helpers from resources/extensions/control.ts (between the
// mcp-pure markers), evaluated without Pi: secret scrubbing, bounded errors,
// probe reasons, child environment and Windows command resolution.
const { test } = require('node:test'), assert = require('node:assert/strict'), fs = require('node:fs'), path = require('node:path');
const { stripTypeScriptTypes } = require('node:module');
const emit = process.emitWarning; process.emitWarning = (w, ...rest) => { if (!String(w).includes('stripTypeScriptTypes')) emit.call(process, w, ...rest); };
const source = fs.readFileSync(path.join(__dirname, '../resources/extensions/control.ts'), 'utf8');
const start = source.indexOf('// mcp-pure-begin'), end = source.indexOf('// mcp-pure-end');
assert.ok(start > 0 && end > start, 'pure MCP helper markers missing');
const h = new Function(`${stripTypeScriptTypes(source.slice(start, end))}; return { MCP_RESOURCE_TOOLS, mcpSecrets, mcpRedact, mcpErrorText, mcpChildEnv, mcpWindowsCommand, mcpProbeReport };`)();

test('secrets cover env, headers (and bearer token words) and URL query values', () => {
  const secrets = h.mcpSecrets([{ config: { env: { A: 'env-secret-1', SHORT: '1' }, headers: { Authorization: 'Bearer tok_abcdefgh123' } } }, { config: { url: 'https://x.test/mcp?apiKey=q%20secret%2Bvalue' } }]);
  for (const value of ['env-secret-1', 'Bearer tok_abcdefgh123', 'tok_abcdefgh123', 'q secret+value', encodeURIComponent('q secret+value')]) assert.ok(secrets.includes(value), value);
  assert.ok(!secrets.includes('1'));
  assert.deepEqual(secrets, [...secrets].sort((a, b) => b.length - a.length));
});

test('errors pass through bounded (4 KiB), scrubbed, and sign-in stays a user action', () => {
  const secrets = h.mcpSecrets([{ config: { env: { KEY: 'sk-live-123456' } } }]);
  const text = h.mcpErrorText(`quota exceeded for sk-live-123456 (${encodeURIComponent('sk-live-123456')})\u0007`, secrets);
  assert.match(text, /^MCP error \(no successful operation is confirmed\): quota exceeded for \[redacted\] \(\[redacted\]\)$/);
  const long = h.mcpErrorText('x'.repeat(10000) + 'sk-live-123456', secrets);
  assert.ok(long.length < 4200 && !long.includes('sk-live'));
  // A secret straddling the cut can never leak a prefix inside the kept window.
  const edge = h.mcpRedact('y'.repeat(4090) + 'sk-live-123456', secrets);
  assert.ok(!edge.includes('sk-live') && edge.length <= 4096);
  assert.match(h.mcpErrorText('MCP server "docs" requires sign-in. Run /mcp to sign in.', []), /requires sign-in\. The user must click Sign in under BotsTeam Settings → MCP; tasks never open a browser\.$/);
  assert.equal(h.mcpErrorText('', []), 'MCP tool failed or was cancelled; no successful operation is confirmed.');
  assert.deepEqual([...h.MCP_RESOURCE_TOOLS], ['list_mcp_resources', 'list_mcp_resource_templates', 'read_mcp_resource']);
});

test('probe report: tools win, then sign-in, failure lines, transport diagnostics, timeout', () => {
  const declared = new Map([['ok', ['echo']]]);
  const notices = ['MCP servers need attention:\n  auth: needs sign-in\n  bad: failed: MCP HTTP request failed with status 404: <html>\n  bad_two: failed: other\nRun /mcp to fix.', 'MCP servers are still connecting; their tools become available once connected.'];
  const diag = new Map([['bad_two', 'Command not found: npx'], ['slowx', 'Process exited (code 1) before finishing MCP setup: token=SECRETVALUE']]);
  const report = h.mcpProbeReport(['ok', 'auth', 'bad', 'bad_two', 'slow', 'slowx'], declared, notices, diag, ['SECRETVALUE']);
  assert.deepEqual(JSON.parse(JSON.stringify(report)), [
    { id: 'ok', state: 'connected', tools: ['echo'] },
    { id: 'auth', state: 'unavailable', tools: [], needs_sign_in: true, reason: 'Sign-in required' },
    { id: 'bad', state: 'unavailable', tools: [], reason: 'MCP HTTP request failed with status 404: <html>' },
    { id: 'bad_two', state: 'unavailable', tools: [], reason: 'Command not found: npx' },
    { id: 'slow', state: 'unavailable', tools: [], reason: 'No response before the connection test timed out' },
    { id: 'slowx', state: 'unavailable', tools: [], reason: 'Process exited (code 1) before finishing MCP setup: token=[redacted]' },
  ]);
  assert.deepEqual(JSON.parse(JSON.stringify(h.mcpProbeReport(['quiet'], new Map(), [], new Map(), []))), [{ id: 'quiet', state: 'connected', tools: [] }]);
});

test('child env: minimal POSIX set; Windows passes system variables case-insensitively', () => {
  const posix = h.mcpChildEnv('darwin', { PATH: '/bin', HOME: '/h', SECRET_PARENT: 'x', LANG: 'C' }, { TOKEN: 't' });
  assert.deepEqual(posix, { PATH: '/bin', HOME: '/h', LANG: 'C', TOKEN: 't' });
  const parent = { Path: 'C:\\Windows;C:\\node', PATHEXT: '.COM;.EXE;.BAT;.CMD', SystemRoot: 'C:\\Windows', ComSpec: 'C:\\Windows\\system32\\cmd.exe', APPDATA: 'A', LOCALAPPDATA: 'L', USERPROFILE: 'U', TEMP: 'T', TMP: 'T', 'ProgramFiles(x86)': 'P86', AWS_SECRET: 'no' };
  const win = h.mcpChildEnv('win32', parent, { path: 'C:\\custom' });
  assert.equal(win.AWS_SECRET, undefined); assert.equal(win.Path, undefined); assert.equal(win.path, 'C:\\custom');
  for (const key of ['PATHEXT', 'SystemRoot', 'ComSpec', 'APPDATA', 'LOCALAPPDATA', 'USERPROFILE', 'TEMP', 'TMP', 'ProgramFiles(x86)']) assert.equal(win[key], parent[key], key);
});

test('Windows: PATHEXT resolution, .cmd via cmd.exe with cross-spawn quoting, .exe direct', () => {
  const files = new Set(['C:\\node\\npx.cmd', 'C:\\py\\uvx.exe', 'C:\\proj\\node_modules\\.bin\\tool.cmd', 'C:\\proj\\run.bat']);
  const exists = file => files.has(file);
  const env = { Path: 'C:\\Windows;C:\\node;"C:\\py"', PATHEXT: '.COM;.EXE;.BAT;.CMD', ComSpec: 'C:\\Windows\\system32\\cmd.exe' };
  const npx = h.mcpWindowsCommand('npx', ['-y', '@scope/pkg', 'a b', 'x&y', 'q"t', 'C:\\dir\\'], 'C:\\proj', env, exists);
  assert.equal(npx.file, 'C:\\Windows\\system32\\cmd.exe'); assert.equal(npx.verbatim, true);
  assert.deepEqual(npx.args.slice(0, 3), ['/d', '/s', '/c']);
  assert.equal(npx.args[3], '"C:\\node\\npx.cmd ^"-y^" ^"@scope/pkg^" ^"a^ b^" ^"x^&y^" ^"q\\^"t^" ^"C:\\dir\\\\^""');
  assert.deepEqual(JSON.parse(JSON.stringify(h.mcpWindowsCommand('uvx', ['mcp-server'], 'C:\\proj', env, exists))), { file: 'C:\\py\\uvx.exe', args: ['mcp-server'], verbatim: false });
  const shim = h.mcpWindowsCommand('node_modules\\.bin\\tool', ['a&b'], 'C:\\proj', env, exists);
  assert.equal(shim.args[3], '"C:\\proj\\node_modules\\.bin\\tool.cmd ^^^"a^^^&b^^^""'); // cmd shims re-parse %*: double escape
  assert.equal(h.mcpWindowsCommand('run.bat', [], 'C:\\proj', env, exists).args[3], '"C:\\proj\\run.bat"');
  assert.deepEqual(JSON.parse(JSON.stringify(h.mcpWindowsCommand('missing', ['x'], 'C:\\proj', env, exists))), { file: 'missing', args: ['x'], verbatim: false });
  assert.equal(h.mcpWindowsCommand('C:\\node\\npx', [], 'C:\\elsewhere', env, exists).args[3], '"C:\\node\\npx.cmd"');
});
