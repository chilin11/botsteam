// Every case runs in its own Node process with the guard preloaded. Refused cases also
// preload a probe in front of the native handles, so a hole in the guard is reported
// instead of reaching a network; the targets are reserved names and addresses anyway.
"use strict";
const assert = require("node:assert/strict"), { test, after } = require("node:test"), { spawn } = require("node:child_process");
const fs = require("node:fs"), os = require("node:os"), path = require("node:path");

const guard = path.join(__dirname, "test-network-guard.cjs");
const dir = fs.mkdtempSync(path.join(process.platform === "win32" ? os.tmpdir() : "/tmp", "bt-guard-"));
after(() => fs.rmSync(dir, { recursive: true, force: true }));
const probe = path.join(dir, "probe.cjs");
fs.writeFileSync(probe, `
  const fs = require("node:fs"), block = (owner, name) => { const original = owner[name]; owner[name] = function (...args) {
    if (args.some(arg => typeof arg === "string" && /^(127\\.|::1$)/.test(arg))) return original.apply(this, args);
    fs.writeSync(2, "EGRESS " + name + "\\n"); return -1;
  }; };
  const { TCP } = process.binding("tcp_wrap"), { UDP } = process.binding("udp_wrap"), cares = process.binding("cares_wrap");
  for (const name of ["connect", "connect6"]) { block(TCP.prototype, name); block(UDP.prototype, name); }
  for (const name of ["send", "send6"]) block(UDP.prototype, name);
  for (const name of ["getaddrinfo", "getnameinfo"]) block(cares, name);
  for (const name of Object.getOwnPropertyNames(cares.ChannelWrap.prototype)) if (/^(query|getHostByAddr)/.test(name)) block(cares.ChannelWrap.prototype, name);
`);

function node(args, env = {}) {
  const inherited = Object.fromEntries(Object.entries(process.env).filter(([name]) => !/^node_|_proxy$/i.test(name)));
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, args, { env: { ...inherited, ...env }, timeout: 20000 });
    const result = { stdout: "", stderr: "" };
    for (const name of ["stdout", "stderr"]) child[name].setEncoding("utf8").on("data", text => { result[name] += text; });
    child.on("error", reject).on("close", status => resolve({ ...result, status }));
  });
}
const guarded = (code, env, flags = []) => node(["--require", guard, ...flags, "-e", code], env);
const refused = (code, env, flags = []) => node(["--require", probe, "--require", guard, ...flags, "-e", code], env);

// Each snippet swallows its error, so only the guard can fail the process.
const swallow = "const log = error => console.log(error.code || error.cause?.code);";
const cases = {
  "net to a LAN address": ["net.connect(9100, '192.168.7.42').on('error', log)", "tcp to 192.168.x.x:9100"],
  "net to a public IPv6 address": ["net.connect({ port: 80, host: '2001:db8::7' }).on('error', log)", "tcp to [2001:…]:80"],
  "net to the wildcard address": ["net.connect(80, '0.0.0.0').on('error', log)", "tcp to 0.0.x.x:80"],
  "net to an IPv4-mapped public address": ["net.connect(80, '::ffff:192.0.2.1').on('error', log)", "tcp to [:…]:80"],
  "net to a loopback look-alike": ["net.connect(80, 'localhost.SECRET.example.test').on('error', log)", "tcp to *.example.test:80"],
  "net to a name whose custom lookup says loopback": ["net.connect({ port: 80, host: 'example.test', lookup: (h, o, cb) => cb(null, '127.0.0.1', 4) }).on('error', log)", "tcp to example.test:80"],
  "tls": ["tls.connect(443, 'SECRET.example.test').on('error', log)", "tls to *.example.test:443"],
  "http": ["http.get('http://user:SECRET@SECRET.example.test/SECRET?token=SECRET').on('error', log)", "tcp to *.example.test:80"],
  "https": ["https.request('https://SECRET.example.test/', { method: 'POST' }).on('error', log).end('SECRET')", "tls to *.example.test:443"],
  "http2": ["http2.connect('https://SECRET.example.test').on('error', log)", "tls to *.example.test:443"],
  "fetch": ["fetch('https://SECRET.example.test/?token=SECRET', { headers: { authorization: 'SECRET' } }).catch(log)", "tls to *.example.test:443"],
  "WebSocket": ["new WebSocket('wss://SECRET.example.test/?token=SECRET').onerror = () => log({ code: 'ERR_TEST_NETWORK_BLOCKED' })", "tls to *.example.test:443"],
  "dgram send to an address": ["const s = dgram.createSocket('udp4'); s.send('SECRET', 53, '192.0.2.1', error => { log(error); s.close(); })", "udp to 192.0.x.x:53"],
  "dgram send with offsets": ["const s = dgram.createSocket('udp4').on('error', error => { log(error); s.close(); }); s.send(Buffer.from('SECRET'), 0, 2, 53, 'SECRET.example.test')", "udp to *.example.test:53"],
  "dgram connect": ["const s = dgram.createSocket('udp4'); s.connect(53, '192.0.2.1', error => { log(error); s.close(); })", "udp to 192.0.x.x:53"],
  "dns.lookup": ["dns.lookup('SECRET.example.test', { all: true }, log)", "dns to *.example.test"],
  "dns.lookup given a whole URL": ["dns.lookup('https://u:SECRET@example.test/?SECRET', log)", "dns to <invalid host>"],
  "dns.promises.lookup": ["dns.promises.lookup('intranet-SECRET').catch(log)", "dns to <single-label host>"],
  "dns.resolve": ["dns.resolveTxt('SECRET.example.test', log)", "dns to *.example.test"],
  "dns.Resolver": ["new dns.Resolver().resolve4('SECRET.example.test', log)", "dns to *.example.test"],
  "dns.promises.Resolver": ["new dns.promises.Resolver().reverse('192.0.2.1').catch(log)", "dns to 192.0.x.x"],
  "the native TCP handle": ["const { TCP } = process.binding('tcp_wrap'); try { new TCP(0).connect({}, '192.0.2.1', 80) } catch (error) { log(error) }", "tcp to 192.0.x.x:80"],
  "a worker thread": ["new worker_threads.Worker(`require('node:net').connect(80, '192.0.2.1').on('error', error => console.log(error.code))`, { eval: true })", "tcp to 192.0.x.x:80"],
};
test("every way out is refused, redacted, and fails a process that swallows the error", async t => {
  await Promise.all(Object.entries(cases).map(([name, [code, target]]) => t.test(name, async () => {
    const { status, stdout, stderr } = await refused(`${swallow} ${code}`);
    assert.equal(stderr.trim(), `Test network guard blocked ${target}`);
    assert.equal(stdout.trim(), "ERR_TEST_NETWORK_BLOCKED");
    assert.equal(status, 1);
  })));
});

test("Unix sockets outside the temporary directories and remote pipes are refused", async () => {
  const { status, stdout, stderr } = await refused(`${swallow} net.connect(process.platform === 'win32' ? '\\\\\\\\SECRET\\\\pipe\\\\x' : '/var/run/SECRET.sock').on('error', log)`);
  assert.equal(stderr.trim(), "Test network guard blocked ipc to a socket outside the temporary directories");
  assert.equal(stdout.trim(), "ERR_TEST_NETWORK_BLOCKED"); assert.equal(status, 1);
});

test("a UDP lookup that answers with a public address stops at the native handle", async () => {
  const { status, stderr } = await refused("dgram.createSocket({ type: 'udp4', lookup: (host, family, cb) => cb(null, host === '0.0.0.0' ? '127.0.0.1' : '192.0.2.1', 4) }).send('x', 53, 'localhost')");
  assert.match(stderr, /blocked udp to 192\.0\.x\.x:53/); assert.doesNotMatch(stderr, /EGRESS|192\.0\.2\.1/); assert.notEqual(status, 0);
});

test("a loopback redirect or a loopback proxy from the environment cannot carry a request out", async () => {
  const redirect = await refused(`${swallow} const s = http.createServer((q, r) => r.writeHead(302, { location: 'http://SECRET.example.test/?token=SECRET' }).end())
    .listen(0, '127.0.0.1', () => fetch('http://127.0.0.1:' + s.address().port).catch(log).finally(() => s.close()))`);
  assert.equal(redirect.stderr.trim(), "Test network guard blocked tcp to *.example.test:80"); assert.equal(redirect.status, 1);
  // Through the proxy these would only be refused loopback connections, not violations.
  for (const request of ["fetch('http://SECRET.example.test/').catch(log)", "http.get('http://SECRET.example.test/').on('error', log)"]) {
    const proxy = await refused(`${swallow} console.log(process.env.HTTP_PROXY); ${request}`, { NODE_USE_ENV_PROXY: "1", HTTP_PROXY: "http://user:SECRET@127.0.0.1:9" });
    assert.equal(proxy.stderr.trim(), "Test network guard blocked tcp to *.example.test:80");
    assert.deepEqual(proxy.stdout.trim().split(/\r?\n/), ["undefined", "ERR_TEST_NETWORK_BLOCKED"]); assert.equal(proxy.status, 1);
  }
});

test("a violation outlives process.exit(0) and keeps an existing failure code; ES imports are covered", async () => {
  const blocked = "net.connect(80, '192.0.2.1').on('error', () => {});";
  assert.equal((await refused(`${blocked} setTimeout(() => process.exit(0), 20)`)).status, 1);
  assert.equal((await refused(`${blocked} process.exitCode = 3`)).status, 3);
  const esm = await refused("import { lookup } from 'node:dns'; lookup('example.test', error => console.log(error.code));", {}, ["--input-type=module"]);
  assert.equal(esm.stdout.trim(), "ERR_TEST_NETWORK_BLOCKED"); assert.equal(esm.status, 1);
});

test("node --test passes the guard on to its isolated test processes", async () => {
  const file = path.join(dir, "swallowed.test.cjs"), clean = path.join(dir, "clean.test.cjs");
  fs.writeFileSync(file, "require('node:test')('swallows', () => fetch('http://example.test').catch(() => {}));");
  fs.writeFileSync(clean, "require('node:test')('is local', () => {});");
  const run = await node(["--test", "--require", guard, file]);
  assert.match(run.stdout + run.stderr, /blocked tcp to example\.test:80/); assert.equal(run.status, 1);
  assert.equal((await node(["--test", "--require", guard, clean])).status, 0);
});

const local = async (code, expected) => {
  const { status, stdout, stderr } = await guarded(code);
  assert.equal(stderr, ""); assert.equal(stdout.trim(), expected); assert.equal(status, 0);
};
test("loopback servers stay reachable over every client", async () => {
  await local(`(async () => {
    const s = http.createServer((q, r) => r.end('ok')).listen(0, '127.0.0.1'); await events.once(s, 'listening'); const { port } = s.address();
    const get = options => new Promise((resolve, reject) => http.get({ port, agent: false, ...options }, r => { r.resume(); resolve(r.statusCode); }).on('error', reject));
    console.log(await get({ host: '127.0.0.1' }), await get({ host: 'LOCALHOST' }), await get({}), await get({ host: '::ffff:127.0.0.1' }),
      await get({ host: 'localhost', lookup: (h, o, cb) => cb(null, '192.0.2.1', 4) }), await (await fetch('http://localhost:' + port)).text());
    s.closeAllConnections(); s.close();
    const h2 = http2.createServer((q, r) => r.end()).listen(0, 'localhost'); await events.once(h2, 'listening');
    const client = http2.connect('http://localhost:' + h2.address().port), request = client.request(); const [headers] = await events.once(request, 'response');
    console.log(headers[':status']); request.resume(); client.close(); h2.close();
  })()`, "200 200 200 200 200 ok\n200");
});

test("local UDP, localhost lookups, sockets in the temporary directory and child IPC keep working", async () => {
  await local(`const s = dgram.createSocket('udp4').on('message', text => { console.log(String(text)); s.close(); });
    s.bind(0, '127.0.0.1', () => { const c = dgram.createSocket('udp4'); c.send('hello', s.address().port, 'localhost', () => c.close()); })`, "hello");
  await local(`(async () => { const lookup = util.promisify(dns.lookup);
    console.log((await lookup('localhost')).address, (await lookup('localhost', 6)).address, (await dns.promises.lookup('127.0.0.1')).address, (await dns.promises.lookup('localhost', { all: true })).length); })()`, "127.0.0.1 ::1 127.0.0.1 1");
  const socket = process.platform === "win32" ? `\\\\.\\pipe\\${path.basename(dir)}` : path.join(dir, "s");
  await local(`const s = net.createServer(c => c.end('ipc')).listen(${JSON.stringify(socket)}, () => net.connect(${JSON.stringify(socket)}).on('data', text => { console.log(String(text)); s.close(); }))`, "ipc");
  const child = path.join(dir, "child.cjs"); fs.writeFileSync(child, "process.send('fork'); process.disconnect();");
  await local(`child_process.fork(${JSON.stringify(child)}).on('message', text => console.log(text))`, "fork");
});
