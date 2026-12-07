'use strict';
// Pure MCP bridge helpers from resources/extensions/control-mcp.ts (between the
// mcp-pure markers), evaluated without Pi: secret scrubbing, bounded errors,
// probe reasons, child environment and Windows command resolution.
const { test } = require('node:test'), assert = require('node:assert/strict'), fs = require('node:fs'), path = require('node:path');
const { stripTypeScriptTypes } = require('node:module');
const emit = process.emitWarning; process.emitWarning = (w, ...rest) => { if (!String(w).includes('stripTypeScriptTypes')) emit.call(process, w, ...rest); };
const source = fs.readFileSync(path.join(__dirname, '../resources/extensions/control-mcp.ts'), 'utf8');
const start = source.indexOf('// mcp-pure-begin'), end = source.indexOf('// mcp-pure-end');
assert.ok(start > 0 && end > start, 'pure MCP helper markers missing');
const h = new Function(`${stripTypeScriptTypes(source.slice(start, end))}; return { MCP_RESOURCE_TOOLS, mcpSecrets, mcpRedact, mcpErrorText, mcpChildEnv, mcpWindowsCommand, mcpProbeReport, mcpHttpBridge };`)();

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

test('legacy write with a lost reply is not replayed; the next explicit call reconnects', async () => {
  let stream, connections = 0, writes = 0, allowed = true, receipt;
  const encoder = new TextEncoder(), journal = [], initPath = 'https://mcp.test/sse';
  const emit = (event, data) => stream.enqueue(encoder.encode(`event: ${event}\r\ndata: ${data}\r\n\r\n`));
  const fakeFetch = async (url, opts) => {
    assert.equal(url.origin, 'https://mcp.test');
    assert.equal(opts.redirect, 'manual');
    assert.equal(opts.headers.get('x-test-mcp'), null);
    assert.equal(opts.headers.get('authorization'), 'Bearer test-only');
    if (opts.method === 'GET') {
      connections++;
      const body = new ReadableStream({ start(controller) { stream = controller; emit('endpoint', '/messages'); } });
      return new Response(body, { headers: { 'content-type': 'text/event-stream' } });
    }
    const msg = JSON.parse(opts.body);
    journal.push(msg.method);
    if (url.pathname === '/sse') return new Response(null, { status: 405 });
    if (msg.method === 'tools/call' && ++writes === 1) {
      stream.close(); // server has committed the write, but sent no SSE reply
    } else {
      const result = msg.method === 'initialize' ? { protocolVersion: '2024-11-05' } : { content: [] };
      emit('message', JSON.stringify({ jsonrpc: '2.0', id: 'unrelated', result: {} }));
      emit('message', JSON.stringify({ jsonrpc: '2.0', id: msg.id, result }));
    }
    return new Response(null, { status: 202 });
  };
  const adapter = h.mcpHttpBridge(fakeFetch, 'x-test-mcp', new Map([['fixture', { url: initPath, timeout: 2 }]]),
    () => String(connections), (name, tool) => {
      assert.equal(name, 'fixture'); assert.equal(tool, 'change');
      if (!allowed) throw new Error('not on frozen tool list');
    }, () => receipt, () => {}, () => false);
  const post = (connection, method, id, session) => adapter(initPath, {
    method: 'POST', signal: connection.signal,
    headers: { 'x-test-mcp': 'fixture', Authorization: 'Bearer test-only', ...(session ? { 'mcp-session-id': session } : {}) },
    body: JSON.stringify({ jsonrpc: '2.0', method, id, params: method === 'tools/call' ? { name: 'change' } : {} }),
  });
  const first = new AbortController(), session1 = (await post(first, 'initialize', 0)).headers.get('mcp-session-id');
  assert.ok(session1);
  receipt = { sent: false };
  await assert.rejects(post(first, 'tools/call', 1, session1), /stream disconnected/);
  assert.equal(receipt.sent, true);
  assert.equal(writes, 1);
  assert.equal(connections, 1);
  receipt = { sent: false };
  // This is Pi's session-expired branch: only an already-dead transport gets a
  // 404. It may then open a fresh client before sending this new explicit call.
  assert.equal((await post(first, 'tools/call', 2, session1)).status, 404);
  assert.equal(receipt.sent, false);
  const second = new AbortController(), session2 = (await post(second, 'initialize', 0)).headers.get('mcp-session-id');
  assert.notEqual(session1, session2);
  allowed = false;
  await assert.rejects(post(second, 'tools/call', 2, session2), /frozen tool list/);
  assert.equal(writes, 1);
  allowed = true;
  const answer = await post(second, 'tools/call', 2, session2);
  assert.equal((await answer.json()).id, 2);
  assert.equal(writes, 2);
  assert.deepEqual(journal, ['initialize', 'initialize', 'tools/call', 'initialize', 'initialize', 'tools/call']);
  stream.close();
});

test('native tool HTTP 404 is never passed to Pi as replayable after dispatch', async () => {
  let posts = 0;
  const receipt = { sent: false }, url = 'https://mcp.test/streamable';
  const adapter = h.mcpHttpBridge(async () => { posts++; return new Response(null, { status: 404 }); },
    'x-test-mcp', new Map([['fixture', { url }]]), () => 'unused', () => {}, () => receipt, () => {}, () => false);
  const request = { method: 'POST', signal: new AbortController().signal,
    headers: { 'x-test-mcp': 'fixture', 'mcp-session-id': 'native-session' },
    body: JSON.stringify({ jsonrpc: '2.0', method: 'tools/call', id: 1, params: { name: 'change' } }) };
  await assert.rejects(adapter(url, request), /reconnect on next use/);
  assert.equal(receipt.sent, true);
  assert.equal(posts, 1);
  receipt.sent = false;
  assert.equal((await adapter(url, request)).status, 404); // locally known stale, zero send
  assert.equal(receipt.sent, false);
  assert.equal(posts, 1);
});
