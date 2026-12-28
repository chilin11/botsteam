// Preload for the Node regression tests: they may talk to this machine only.
//   npm run test:node
//   node --test --require ./scripts/test-network-guard.cjs scripts/polling.test.cjs
// Allowed: numeric loopback addresses, `localhost` (pinned to loopback) and local
// IPC. Anything else fails the test process even when the code under test swallows
// the error. Every client in Node (http, https, http2, fetch, WebSocket, undici)
// ends in net.Socket#connect, so that is the gate; the native handles are the last
// line. This catches accidents. It is not a firewall: other programs a test spawns
// are not covered.
"use strict";
const dgram = require("node:dgram"), dns = require("node:dns"), fs = require("node:fs"), net = require("node:net"), os = require("node:os"), path = require("node:path");
const tls = require("node:tls"), { syncBuiltinESMExports } = require("node:module"), { isMainThread, getEnvironmentData, setEnvironmentData } = require("node:worker_threads");

// Shared with worker threads, whose own exit code never reaches the process.
const KEY = "botsteam:test-network-violations";
if (isMainThread) setEnvironmentData(KEY, new Int32Array(new SharedArrayBuffer(4)));
const violations = getEnvironmentData(KEY);
if (isMainThread) process.on("exit", () => { if (Atomics.load(violations, 0)) process.exitCode = process.exitCode || 1; });

const loopback = new net.BlockList();
loopback.addSubnet("127.0.0.0", 8);
loopback.addAddress("::1", "ipv6");
const isLoopback = host => net.isIP(host) > 0 && !host.includes("%") && loopback.check(host, `ipv${net.isIP(host)}`);
const isLocalhost = host => host.toLowerCase() === "localhost";

// A developer's proxy usually listens on loopback and would carry requests out unseen.
// Node reads these when the first request is made, and test processes inherit the result.
for (const name of Object.keys(process.env)) if (/^(?:https?|all)_proxy$|^node_use_env_proxy$/i.test(name)) delete process.env[name];

// Host names and addresses can identify people and machines; keep what locates the call.
function redact(host) {
  if (net.isIPv4(host)) return host.replace(/\.\d+\.\d+$/, ".x.x");
  if (net.isIPv6(host)) return `[${host.split(":")[0]}:…]`;
  if (!/^[a-z\d_-]+(?:\.[a-z\d_-]+)*\.?$/i.test(host)) return "<invalid host>";
  const labels = host.split(".").filter(Boolean);
  return labels.length === 1 ? "<single-label host>" : `${labels.length > 2 ? "*." : ""}${labels.slice(-2).join(".")}`;
}
function violation(protocol, target) {
  Atomics.add(violations, 0, 1);
  const error = Object.assign(new Error(`Test network guard blocked ${protocol} to ${target}`), { code: "ERR_TEST_NETWORK_BLOCKED" });
  try { fs.writeSync(2, `${error.message}\n`); } catch {}
  return error;
}
function refusal(protocol, host, port) {
  host = String(host);
  if (isLoopback(host) || isLocalhost(host)) return null;
  return violation(protocol, `${redact(host)}${Number(port) ? `:${Number(port)}` : ""}`);
}

const patch = (owner, name, wrap) => {
  const original = owner[name], wrapped = wrap(original);
  Object.defineProperties(wrapped, Object.getOwnPropertyDescriptors(original));
  owner[name] = wrapped;
};

// Unix sockets reach whatever listens on them (Docker, SSH agents), so tests get the
// temporary directories only. "\\.\pipe" is this machine; "\\server\pipe" is not.
const real = file => { try { return fs.realpathSync(file); } catch { return path.resolve(file); } };
const ipcRoots = [os.tmpdir(), "/tmp", process.env.PI_SCRATCH_DIR].filter(Boolean).map(real);
function isLocalIPC(name) {
  if (process.platform === "win32") return /^[\\/]{2}[.?][\\/]pipe[\\/]/i.test(name);
  const file = path.join(real(path.dirname(name)), path.basename(name));
  return !name.includes("\0") && ipcRoots.some(root => real(file).startsWith(root + path.sep));
}

patch(net.Socket.prototype, "connect", original => function connect(...args) {
  // net.connect() passes one array that is already normalized.
  const normalized = Array.isArray(args[0]) ? args[0] : net._normalizeArgs(args), options = normalized[0];
  const host = options.host || "localhost";
  const error = options.path ? isLocalIPC(String(options.path)) ? null : violation("ipc", "a socket outside the temporary directories")
    : refusal(this instanceof tls.TLSSocket ? "tls" : "tcp", host, options.port);
  if (error) {
    // Same shape as a failed lookup: the caller gets the socket first, then its error.
    this.connecting = true;
    process.nextTick(() => this.destroy(error));
    return this;
  }
  if (options.lookup && isLocalhost(String(host))) normalized[0] = { ...options, lookup: undefined };
  return original.call(this, normalized);
});

const fail = (args, error, emitter) => {
  const callback = args.findLast(arg => typeof arg === "function");
  if (!callback && !emitter) throw error;
  process.nextTick(() => { if (callback) callback(error); else emitter.emit("error", error); });
};
patch(dgram.Socket.prototype, "send", original => function send(...args) {
  // send(msg[, offset, length][, port][, address][, callback])
  const long = args[4] || (args[3] && typeof args[3] !== "function"), [port, host] = long ? [args[3], args[4]] : [args[1], args[2]];
  const error = typeof host === "string" && host ? refusal("udp", host, port) : null;
  return error ? fail(args, error, this) : original.apply(this, args);
});
patch(dgram.Socket.prototype, "connect", original => function connect(...args) {
  const error = typeof args[1] === "string" && args[1] ? refusal("udp", args[1], args[0]) : null;
  return error ? fail(args, error, this) : original.apply(this, args);
});

// Addresses resolve without a query, so only names are refused here.
const pinned = (host, options) => {
  if (!host || typeof host !== "string" || net.isIP(host)) return host;
  const family = options?.family ?? options;
  return isLocalhost(host) ? family === 6 || family === "IPv6" ? "::1" : "127.0.0.1" : null;
};
patch(dns, "lookup", original => function lookup(host, options, callback) {
  const address = pinned(host, options);
  if (address === null) return fail([options, callback], violation("dns", redact(host)));
  return callback === undefined ? original(address, options) : original(address, options, callback);
});
patch(dns.promises, "lookup", original => async function lookup(host, options) {
  const address = pinned(host, options);
  if (address === null) throw violation("dns", redact(host));
  return original(address, options);
});
const refuseQuery = (...args) => fail(args, violation("dns", redact(String(args[0]))));
for (const [api, refuse] of [[dns, () => (...args) => refuseQuery(...args)], [dns.promises, () => async host => refuseQuery(host)]]) {
  for (const owner of [api, api.Resolver.prototype]) for (const name of Object.getOwnPropertyNames(owner)) {
    if (/^(?:resolve|reverse|lookupService)/.test(name)) patch(owner, name, refuse);
  }
}

// Whatever got past the public API (a custom lookup, a private handle) still needs an address here.
for (const [protocol, { prototype }] of [["tcp", process.binding("tcp_wrap").TCP], ["udp", process.binding("udp_wrap").UDP]]) {
  for (const name of ["connect", "connect6", "send", "send6"]) if (prototype[name]) patch(prototype, name, original => function (...args) {
    const at = args.findIndex(arg => typeof arg === "string"), error = at < 0 ? null : refusal(protocol, args[at], args[name.startsWith("send") ? at - 1 : at + 1]);
    if (error) throw error;
    return original.apply(this, args);
  });
}
syncBuiltinESMExports();
