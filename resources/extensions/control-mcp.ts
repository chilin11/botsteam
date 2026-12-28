// BotsTeam MCP bridge: native Pi owns protocol, discovery and calls; this adds a
// Run-pinned stdio transport, a private OAuth store, allowlist and bounded,
// secret-scrubbed errors. Helpers between the markers are pure (no imports) and
// unit-tested by scripts/mcp-control.test.cjs.
// mcp-pure-begin
const MCP_RESOURCE_TOOLS = ["list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource"];
// Configured secret values (env, headers incl. bearer token words, URL query).
function mcpSecrets(entries: any[]): string[] {
  const out = new Set<string>();
  const add = (value: any) => {
    if (typeof value !== "string") return;
    const text = value.trim();
    for (const part of [text, ...text.split(/\s+/).filter(word => word.length >= 8)]) if (part.length >= 4) { out.add(part); out.add(encodeURIComponent(part)); }
  };
  for (const { config } of entries) {
    Object.values(config?.env || {}).forEach(add); Object.values(config?.headers || {}).forEach(add);
    try { if (config?.url) new URL(config.url).searchParams.forEach(add); } catch {}
  }
  return [...out].sort((a, b) => b.length - a.length);
}
function mcpRedact(value: any, secrets: string[], limit = 4096): string {
  let text = String(value ?? "").slice(0, limit + 8192);
  for (const secret of secrets) text = text.split(secret).join("[redacted]");
  text = text.replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f]/g, "").trim();
  return text.length > limit ? `${text.slice(0, limit - 1)}…` : text;
}
// Server error text reaches the model, bounded and scrubbed; sign-in is user-only.
function mcpErrorText(value: any, secrets: string[]): string {
  const text = mcpRedact(value, secrets).replace(/\s*Run \/mcp to sign in\.?/g, "");
  if (/requires sign-in|needs sign-in/i.test(text)) return `${text} The user must click Sign in under BotsTeam Settings → MCP; tasks never open a browser.`;
  return text ? `MCP error (no successful operation is confirmed): ${text}` : "MCP tool failed or was cancelled; no successful operation is confirmed.";
}
// Minimal child environment; Windows tools need their system variables.
function mcpChildEnv(platform: string, parent: Record<string, any>, extra: Record<string, string>) {
  const keys = platform === "win32" ? ["PATH", "PATHEXT", "SystemRoot", "SystemDrive", "windir", "ComSpec", "TEMP", "TMP", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA", "ProgramData", "ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "CommonProgramFiles", "CommonProgramFiles(x86)", "USERNAME", "USERDOMAIN", "COMPUTERNAME", "OS", "PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS", "LANG"] : ["PATH", "HOME", "TMPDIR", "LANG", "LC_ALL", "SHELL"];
  const same = (a: string, b: string) => platform === "win32" ? a.toUpperCase() === b.toUpperCase() : a === b;
  const env: Record<string, string> = {};
  for (const key of keys) { const actual = Object.keys(parent).find(name => same(name, key)); if (actual && typeof parent[actual] === "string") env[actual] = parent[actual]; }
  for (const [key, value] of Object.entries(extra || {})) { for (const name of Object.keys(env)) if (same(name, key)) delete env[name]; env[key] = value; }
  return env;
}
// Windows: CreateProcess cannot run npx.cmd/uvx.cmd/.bat. Resolve via cwd+PATH+PATHEXT;
// .cmd/.bat run through cmd.exe with cross-spawn's quoting (no other shell use).
function mcpWindowsCommand(command: string, args: string[], cwd: string, env: Record<string, string>, exists: (file: string) => boolean) {
  const get = (name: string) => { const key = Object.keys(env).find(k => k.toUpperCase() === name); return key ? env[key] : undefined; };
  const exts = (get("PATHEXT") || ".COM;.EXE;.BAT;.CMD").split(";").filter(Boolean).map(ext => ext.toLowerCase());
  const join = (dir: string, name: string) => !dir ? name : /^([A-Za-z]:)?[\\/]/.test(name) || /^[A-Za-z]:/.test(name) ? name : /[\\/]$/.test(dir) ? dir + name : `${dir}\\${name}`;
  const pathLike = /[\\/]/.test(command) || /^[A-Za-z]:/.test(command);
  const dirs = pathLike ? [cwd] : [cwd, ...(get("PATH") || "").split(";").map(dir => dir.replace(/^"|"$/g, "")).filter(Boolean)];
  const own = (/\.[^.\\/]+$/.exec(command)?.[0] || "").toLowerCase();
  let resolved = "";
  search: for (const dir of dirs) for (const suffix of [...(own ? [""] : []), ...exts]) { const file = join(dir, command + suffix); if (exists(file)) { resolved = file; break search; } }
  if (!resolved) return { file: command, args, verbatim: false };
  const ext = (/\.[^.\\/]+$/.exec(resolved)?.[0] || "").toLowerCase();
  if (ext !== ".cmd" && ext !== ".bat") return { file: resolved, args, verbatim: false };
  const meta = /([()\][%!^"`<>&|;, *?])/g, shim = /node_modules[\\/]\.bin[\\/][^\\/]+\.cmd$/i.test(resolved);
  const quote = (arg: string) => { const value = `"${String(arg).replace(/(\\*)"/g, '$1$1\\"').replace(/(\\*)$/, "$1$1")}"`.replace(meta, "^$1"); return shim ? value.replace(meta, "^$1") : value; };
  return { file: get("COMSPEC") || "cmd.exe", args: ["/d", "/s", "/c", `"${[resolved.replace(meta, "^$1"), ...args.map(quote)].join(" ")}"`], verbatim: true };
}
// Probe result per server from registered tools, Pi's startup notices and transport diagnostics.
function mcpProbeReport(names: string[], declared: Map<string, string[]>, notices: string[], diag: Map<string, string>, secrets: string[]) {
  const lines = notices.join("\n").split("\n").map(line => line.trim()), timedOut = lines.some(line => /still connecting/i.test(line));
  return names.map(id => {
    const tools = declared.get(id) || [];
    if (tools.length) return { id, state: "connected", tools };
    const line = lines.find(text => text.startsWith(`${id}: `))?.slice(id.length + 2) || "";
    if (/^needs sign-in/i.test(line)) return { id, state: "unavailable", tools, needs_sign_in: true, reason: "Sign-in required" };
    const reason = diag.get(id) || line.replace(/^failed:\s*/i, "") || (timedOut ? "No response before the connection test timed out" : "");
    return reason ? { id, state: "unavailable", tools, reason: mcpRedact(reason, secrets, 600) } : { id, state: "connected", tools };
  });
}

// Pi v1.11.0's compiled extension loader exports createMcpExtension but not
// pi-mcp's StreamableHttpTransport (see src/core/extensions/virtual-modules.ts).
// The native transport captures global fetch in its constructor. Use a private,
// per-Run marker (stripped at the boundary) to adapt only those MCP exchanges;
// Pi still owns protocol negotiation, OAuth, request IDs, SSE resume and retry.
const MCP_LEGACY_PROTOCOL = "2024-11-05";
const MCP_LEGACY_MAX_FRAME = 8 * 1024 * 1024;
const MCP_LEGACY_MAX_PENDING = 64;
const MCP_FALLBACK_STATUS = new Set([400, 404, 405]);
const MCP_REDIRECT_STATUS = new Set([301, 302, 303, 307, 308]);

function mcpSameOriginURL(value: string | URL, base: URL): URL {
  let url: URL;
  try { url = new URL(value, base); } catch { throw new Error("Invalid MCP HTTP endpoint URL"); }
  const rawAuthority = String(value).trim().match(/^(?:https?:)?[\\/]{2,}([^/\\?#]*)/i)?.[1];
  if (!/^https?:$/.test(url.protocol) || url.origin !== base.origin || url.username || url.password || rawAuthority?.includes("@") || url.hash) {
    throw new Error("MCP HTTP endpoint is not a safe same-origin URL");
  }
  return url;
}

function mcpDiscard(response: Response) { void response.body?.cancel().catch(() => {}); }

async function mcpSameOriginFetch(fetchWire: typeof fetch, base: URL, value: string | URL, init: RequestInit, noReplay = false) {
  let url = mcpSameOriginURL(value, base);
  for (let hop = 0; ; hop++) {
    const response = await fetchWire(url, {...init, redirect: "manual"});
    if (!MCP_REDIRECT_STATUS.has(response.status)) return response;
    mcpDiscard(response);
    const location = response.headers.get("location");
    if (!location || hop >= 4) throw new Error("MCP HTTP redirect is missing a target or exceeds the hop limit");
    url = mcpSameOriginURL(location, url); // every hop starts at the same configured origin
    if (noReplay || (init.method !== "GET" && response.status !== 307 && response.status !== 308)) {
      throw new Error("MCP HTTP redirect would re-send or change a POST; no redirect was followed");
    }
  }
}

// Keep a single bounded Legacy stream. An SSE reply is authoritative only for
// a request currently pending on this transport, never for a replacement.
function mcpLegacySession(fetchWire: typeof fetch, base: URL, sessionID: string, timeoutMs: number, parent?: AbortSignal | null) {
  const lifetime = new AbortController();
  const signal = parent ? AbortSignal.any([lifetime.signal, parent]) : lifetime.signal;
  const pending = new Map<any, (message: any) => void>();
  let endpoint: URL | undefined, failure: Error | undefined, startTimer: ReturnType<typeof setTimeout> | undefined;
  let endpointReady: (value: URL) => void, endpointFailed: (error: Error) => void;
  const ready = new Promise<URL>((resolve, reject) => { endpointReady = resolve; endpointFailed = reject; });
  // The timeout/stream may close before the first await; install a rejection handler now.
  void ready.catch(() => {});
  const close = (error = new Error("Legacy SSE stream disconnected")) => {
    if (failure) return;
    failure = error;
    clearTimeout(startTimer);
    endpointFailed(error);
    lifetime.abort(error);
  };
  const headersFor = (headers: Headers, accept: string) => {
    const clean = new Headers(headers);
    clean.delete("mcp-session-id"); clean.delete("mcp-protocol-version"); clean.delete("last-event-id");
    clean.set("accept", accept);
    return clean;
  };
  const read = async (body: ReadableStream<Uint8Array>) => {
    const reader = body.getReader(), decoder = new TextDecoder();
    let partial = "", event = "", data: string[] = [], frameBytes = 0, skipLF = false;
    try {
      while (!signal.aborted) {
        const {done, value} = await reader.read();
        if (done) break;
        let chunk = decoder.decode(value, {stream: true});
        if (!chunk) continue;
        if (skipLF && chunk.startsWith("\n")) chunk = chunk.slice(1);
        skipLF = chunk.endsWith("\r");
        const lines = (partial + chunk).split(/\r\n|\n|\r/);
        partial = lines.pop()!;
        for (const line of lines) {
          frameBytes += Buffer.byteLength(line) + 1;
          if (frameBytes > MCP_LEGACY_MAX_FRAME) throw new Error("Legacy SSE frame exceeds the size limit");
          if (line === "") {
            const payload = data.join("\n");
            if (event === "endpoint") {
              if (endpoint || !payload || payload.length > 8192 || /[\r\n]/.test(payload)) throw new Error("Legacy SSE sent an invalid endpoint event");
              try { endpoint = mcpSameOriginURL(payload, base); }
              catch { throw new Error("Legacy SSE endpoint is not a safe same-origin URL"); }
              clearTimeout(startTimer);
              endpointReady(endpoint);
            } else if ((!event || event === "message") && payload && endpoint) {
              const message = JSON.parse(payload);
              if (message?.jsonrpc !== "2.0") throw new Error("Legacy SSE sent an invalid JSON-RPC message");
              if (!("method" in message) && ("result" in message || "error" in message)) pending.get(message.id)?.(message);
            }
            frameBytes = 0; event = ""; data = [];
            continue;
          }
          const colon = line.indexOf(":"), key = colon < 0 ? line : line.slice(0, colon);
          const field = colon < 0 ? "" : line.slice(colon + 1).replace(/^ /, "");
          if (key === "event") event = field;
          if (key === "data") data.push(field);
        }
        if (partial.length + frameBytes > MCP_LEGACY_MAX_FRAME) throw new Error("Legacy SSE frame exceeds the size limit");
      }
      close();
    } catch (error: any) {
      close(error instanceof SyntaxError ? new Error("Legacy SSE sent invalid JSON") : error);
    } finally {
      void reader.cancel().catch(() => {});
    }
  };
  return {
    id: sessionID,
    get closed() { return signal.aborted; },
    close,
    async open(headers: Headers): Promise<Response | undefined> {
      startTimer = setTimeout(() => close(new Error("Legacy SSE endpoint handshake timed out")), Math.min(timeoutMs, 10_000));
      try {
        const response = await mcpSameOriginFetch(fetchWire, base, base, {method: "GET", headers: headersFor(headers, "text/event-stream"), signal});
        if (response.status === 401 || response.status === 403) { close(); return response; }
        if (!response.ok || !response.body || response.headers.get("content-type")?.split(";", 1)[0].trim().toLowerCase() !== "text/event-stream") {
          mcpDiscard(response);
          throw new Error(`Legacy SSE handshake failed: HTTP ${response.status}; expected text/event-stream`);
        }
        void read(response.body);
        await ready;
      } catch (error: any) {
        close(error);
        throw new Error(String(failure?.message || "Legacy SSE endpoint handshake failed"));
      }
    },
    async post(message: any, headers: Headers, sent: () => void, requestSignal?: AbortSignal | null) {
      if (!endpoint || signal.aborted) throw new Error("Legacy SSE connection is closed before dispatch");
      if (pending.size >= MCP_LEGACY_MAX_PENDING || pending.has(message.id)) throw new Error("Legacy SSE pending request limit or duplicate ID");
      const postSignal = AbortSignal.any([signal, AbortSignal.timeout(timeoutMs), ...(requestSignal ? [requestSignal] : [])]);
      if (postSignal.aborted) throw new Error("Legacy SSE request cancelled before dispatch");
      const waitForReply = message.id !== undefined && typeof message.method === "string";
      let fail: (() => void) | undefined;
      const reply = waitForReply ? new Promise<any>((resolve, reject) => {
        pending.set(message.id, resolve);
        fail = () => reject(postSignal.reason);
        postSignal.addEventListener("abort", fail, {once: true});
      }) : Promise.resolve(undefined);
      try {
        const wireMessage = message.method === "initialize" ? {...message, params: {...message.params, protocolVersion: MCP_LEGACY_PROTOCOL}} : message;
        const body = JSON.stringify(wireMessage);
        sent();
        // Race with the rejection side of the SSE wait during POST. A valid
        // reply is not delivered to Pi until the HTTP acknowledgement arrives.
        const response = await Promise.race([mcpSameOriginFetch(fetchWire, base, endpoint, {
          method: "POST", headers: headersFor(headers, "application/json, text/event-stream"), body, signal: postSignal,
        }, message.method === "tools/call"), reply.then(() => new Promise<never>(() => {}))]);
        if (message.method === "initialize" && (response.status === 401 || response.status === 403)) return response;
        mcpDiscard(response);
        if (!response.ok) throw new Error(`Legacy SSE POST failed: HTTP ${response.status}`);
        const result = await reply;
        if (message.method === "initialize" && result?.result && result.result.protocolVersion !== MCP_LEGACY_PROTOCOL) {
          throw new Error("Legacy SSE server did not negotiate MCP 2024-11-05");
        }
        return result === undefined ? new Response(null, {status: 202}) : new Response(JSON.stringify(result), {
          headers: {"content-type": "application/json", "mcp-session-id": sessionID},
        });
      } finally {
        if (fail) postSignal.removeEventListener("abort", fail);
        if (waitForReply) pending.delete(message.id);
      }
    },
  };
}

// Startup discovery (including Pi's bounded retries) may fan out, whereas a
// later explicit call should not queue behind unrelated startup connections.
function mcpStartupGate(max: number) {
  let active = 0;
  const waiting = new Set<() => void>();
  return async <T>(signal: AbortSignal | null | undefined, work: () => Promise<T>): Promise<T> => {
    if (active < max) active++;
    else await new Promise<void>((resolve, reject) => {
      const resume = () => { cleanup(); resolve(); };
      const abort = () => { cleanup(); reject(signal?.reason); };
      const cleanup = () => { waiting.delete(resume); signal?.removeEventListener("abort", abort); };
      if (signal?.aborted) return abort();
      waiting.add(resume);
      signal?.addEventListener("abort", abort, {once: true});
    });
    try { signal?.throwIfAborted(); return await work(); }
    finally {
      const next = waiting.values().next().value;
      if (next) next(); // transfer the occupied slot before another caller can claim it
      else active--;
    }
  };
}

function mcpHttpBridge(fetchWire: typeof fetch, marker: string, configs: Map<string, any>, sessionID: () => string,
  checkCall: (server: string, tool: string) => void, callReceipt: () => {sent: boolean; signal?: AbortSignal} | undefined,
  diagnostic: (server: string, reason: string) => void, isStartup: () => boolean) {
  const duringStartup = mcpStartupGate(4);
  const deadHTTP = new WeakSet<AbortSignal>();
  const legacyPrefix = `botsteam-legacy-${marker}-`;
  const states = new Map<string, {
    pending400?: AbortSignal | null; noFallback?: AbortSignal | null; retryLegacy?: boolean;
    legacy?: ReturnType<typeof mcpLegacySession>;
  }>();
  return async (input: string | URL | Request, init?: RequestInit) => {
    const name = new Headers(init?.headers).get(marker), config = name ? configs.get(name) : undefined;
    if (!config || typeof input !== "string" && !(input instanceof URL)) return fetchWire(input, init);
    const headers = new Headers(init?.headers); headers.delete(marker);
    const opts = {...init, headers}, base = new URL(config.url);
    const state = states.get(name!) || {}; states.set(name!, state);
    const message = typeof opts.body === "string" ? JSON.parse(opts.body) : undefined;
    const method = message?.method, initializing = method === "initialize" && !headers.has("mcp-session-id");
    const discovering = method === "server/discover" && state.pending400 && !state.pending400.aborted;
    const call = method === "tools/call";
    const receipt = call ? callReceipt() : undefined;
    const markSent = () => { if (receipt) receipt.sent = true; };
    const legacy = state.legacy, activeID = headers.get("mcp-session-id");
    if (activeID?.startsWith(legacyPrefix)) {
      const current = legacy?.id === activeID ? legacy : undefined;
      if (opts.method === "DELETE") { current?.close(); if (current) state.legacy = undefined; return new Response(null, {status: 204}); }
      if (opts.method === "GET") return new Response(null, {status: 405}); // the original Legacy GET is already open
      // A synthetic expired-session 404 is sent ONLY before dispatch. Native Pi
      // coalesces the reconnect; a dropped reply from a dispatched call throws.
      if (!current || current.closed) return new Response(null, {status: 404});
      if (call) checkCall(name!, message.params?.name);
      return current.post(message, headers, markSent, receipt?.signal || opts.signal);
    }
    const openLegacy = async () => {
      state.legacy?.close();
      const session = mcpLegacySession(fetchWire, base, legacyPrefix + sessionID(), (config.timeout || 60) * 1000, opts.signal);
      state.legacy = session;
      try {
        const rejected = await session.open(headers);
        if (rejected) {
          state.noFallback = opts.signal;
          diagnostic(name!, `Legacy SSE handshake failed: HTTP ${rejected.status}`);
          return rejected;
        }
        const answer = await session.post(message, headers, () => {}, opts.signal);
        if (answer.status === 401 || answer.status === 403) {
          state.noFallback = opts.signal;
          diagnostic(name!, `Legacy SSE initialize failed: HTTP ${answer.status}`);
          session.close();
        } else {
          diagnostic(name!, "");
        }
        return answer;
      } catch (error: any) {
        session.close();
        // Don't feed a failed fallback back into Pi's transient open retries.
        const detail = error?.message;
        const reason = detail?.startsWith("Legacy SSE") ? detail : detail?.startsWith("MCP HTTP") ? `Legacy SSE: ${detail}` : "Legacy SSE connection failed";
        diagnostic(name!, reason);
        throw new Error(reason);
      }
    };
    if (activeID && opts.signal && deadHTTP.has(opts.signal)) {
      if (opts.method === "GET") return new Response(null, {status: 405});
      if (message) return new Response(null, {status: 404}); // known stale before dispatch
    }
    const exchange = async () => {
      if (initializing) {
        state.pending400 = undefined;
        if (state.retryLegacy) { state.retryLegacy = false; return openLegacy(); }
      }
      if (call) { checkCall(name!, message.params?.name); receipt?.signal?.throwIfAborted(); markSent(); }
      const response = await mcpSameOriginFetch(fetchWire, base, input, opts, call);
      if (call && (response.status === 401 || response.status === 403)) {
        // Pi's HTTP auth retry is suitable for handshake/read, not for a tool POST.
        mcpDiscard(response);
        throw new Error(`MCP tool HTTP ${response.status}; authenticate before making a new explicit call`);
      }
      if (call && response.status === 404 && activeID && opts.signal) {
        // Remember the protocol's expiry signal for the next use, but never
        // let a real tool POST response trigger Pi's same-call replay branch.
        deadHTTP.add(opts.signal);
        mcpDiscard(response);
        throw new Error("MCP tool HTTP 404 on an established session; reconnect on next use");
      }
      if (initializing || discovering) {
        if (response.status === 401 || response.status === 403) {
          state.noFallback = discovering ? state.pending400 : opts.signal;
          diagnostic(name!, `MCP HTTP ${response.status} during handshake`);
        } else if (response.ok) {
          diagnostic(name!, "");
        }
      }
      if (initializing && MCP_FALLBACK_STATUS.has(response.status) && (!state.noFallback || state.noFallback !== opts.signal) && !response.headers.has("mcp-session-id")) {
        mcpDiscard(response);
        if (response.status !== 400) return openLegacy();
        state.pending400 = opts.signal;
        // Pi treats a stateless-specific JSON-RPC rejection as a mandate to try
        // server/discover. Preserve that native negotiation even on a bare 400.
        return new Response(JSON.stringify({jsonrpc: "2.0", id: message.id, error: {code: -32021, message: "MCP initialize returned HTTP 400"}}), {status: 400});
      }
      if (discovering && MCP_FALLBACK_STATUS.has(response.status) && state.noFallback !== state.pending400 && !response.headers.has("mcp-session-id")) {
        mcpDiscard(response);
        state.pending400 = undefined;
        state.retryLegacy = true;
        // The pinned native connection retries TypeError with a fresh transport.
        // Only this structured two-step rejection arms that retry for Legacy.
        throw new TypeError("MCP initial handshake rejected; try Legacy SSE once");
      }
      return response;
    };
    return isStartup() && (initializing || discovering) ? duringStartup(opts.signal, exchange) : exchange();
  };
}
// mcp-pure-end

// Native mcp-auth.json layout in a BotsTeam-private file (never ~/.pi), with
// proper-lockfile compatible "<file>.lock" directories shared with `pi mcp login`.
function mcpTokenStore(path: string | undefined, fs: any, crypto: any, dirname: (p: string) => string) {
  let memory = "{}";
  const pause = (ms: number) => { try { Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms); } catch { const end = Date.now() + ms; while (Date.now() < end) {} } };
  const real = () => { try { return fs.realpathSync(path); } catch { return path as string; } };
  const acquire = (lock: string, stale: number, wait: number) => {
    for (const deadline = Date.now() + wait; ;) {
      try { fs.mkdirSync(lock, { mode: 0o700 }); return; } catch (error: any) { if (error?.code !== "EEXIST") throw new Error("MCP token store lock failed"); }
      try { if (Date.now() - fs.statSync(lock).mtimeMs > stale) { fs.rmdirSync(lock); continue; } } catch { continue; }
      if (Date.now() > deadline) throw new Error("MCP token store is busy");
      pause(25);
    }
  };
  const withLock = (fn: (current: string) => { result: any; next?: string }) => {
    if (!path) { const { result, next } = fn(memory); if (next !== undefined) memory = next; return result; }
    const lock = `${real()}.lock`;
    acquire(lock, 10000, 3000);
    try {
      let current = "{}"; try { current = fs.readFileSync(path, "utf8"); } catch {}
      const { result, next } = fn(current);
      if (next !== undefined) { const tmp = `${path}.${process.pid}.tmp`; fs.writeFileSync(tmp, next, { mode: 0o600 }); fs.renameSync(tmp, path); }
      return result;
    } finally { try { fs.rmdirSync(lock); } catch {} }
  };
  const parse = (text: string) => { try { const value = JSON.parse(text || "{}"); return value && typeof value === "object" && !Array.isArray(value) ? value : {}; } catch { return {}; } };
  const serialize = (states: any) => `${JSON.stringify(states, null, 2)}\n`;
  const keys = (name: string, url: string) => { const legacy = String(new URL(url)); return { key: `mcp__${name.replace(/-/g, "_")}|${legacy}`, legacy }; };
  return {
    forServer(name: string, url: string) {
      const { key, legacy } = keys(name, url);
      return {
        load: () => withLock(current => { const states = parse(current); if (states[key] || !states[legacy]) return { result: states[key] }; states[key] = states[legacy]; delete states[legacy]; return { result: states[key], next: serialize(states) }; }),
        save: (state: any) => withLock(current => { const states = parse(current); states[key] = state; return { result: undefined, next: serialize(states) }; }),
        async withRefreshLock(fn: () => Promise<any>) {
          if (!path) return fn();
          const lock = `${dirname(real())}/mcp-auth-refresh-${crypto.createHash("sha256").update(key).digest("hex").slice(0, 16)}.lock`;
          for (const deadline = Date.now() + 25000; ;) {
            try { fs.mkdirSync(lock, { mode: 0o700 }); break; } catch (error: any) { if (error?.code !== "EEXIST") throw new Error("MCP token refresh lock failed"); }
            try { if (Date.now() - fs.statSync(lock).mtimeMs > 20000) { fs.rmdirSync(lock); continue; } } catch { continue; }
            if (Date.now() > deadline) throw new Error("MCP token refresh is busy");
            await new Promise(resolve => setTimeout(resolve, 100));
          }
          const alive = setInterval(() => { try { const now = new Date(); fs.utimesSync(lock, now, now); } catch {} }, 5000);
          try { return await fn(); } finally { clearInterval(alive); try { fs.rmdirSync(lock); } catch {} }
        },
      };
    },
    tokens(name: string, url: string) { const { key, legacy } = keys(name, url); const states = withLock(current => ({ result: parse(current) })); return (states[key] ?? states[legacy])?.tokens; },
    remove() { return false; }, // sign-out is a Settings action (Go), never a Run's
  };
}

// Child stays in Pi's pinned process group so Go can clean descendants before lease release.
async function attachMCP(pi: any, path: string, probe: boolean) {
  const fs = await import("node:fs");
  const crypto = await import("node:crypto");
  const { dirname } = await import("node:path");
  const { spawn } = await import("node:child_process");
  const { AsyncLocalStorage } = await import("node:async_hooks");
  const { createMcpExtension } = await import("@earendil-works/pi-coding-agent");
  const raw = JSON.parse(fs.readFileSync(path, "utf8"));
  const entries = Object.entries(raw.mcpServers || {}).map(([name, config]: any) => ({name, config: probe ? {...config, exposure:"direct"} : config, source:"BotsTeam settings", scope:"global"}));
  if (entries.length > 32) throw new Error("MCP snapshot exceeds server limit");
  const allowed = new Set(entries.map(entry => entry.name)), secrets = mcpSecrets(entries);
  const filters = new Map<string, string[]>(Object.entries(raw.botsteamAllowedTools || {}));
  const declared = new Map<string, string[]>(), diag = new Map<string, string>(), notices: string[] = [];
  const initialHooks: any[] = [], shutdownHooks: any[] = [], registered = new Map<string, string>(), resourceDefs = new Map<string, Map<number, any>>();
  const credentials = mcpTokenStore(typeof raw.botsteamOAuthStore === "string" ? raw.botsteamOAuthStore : undefined, fs, crypto, dirname);
  const receipts = new AsyncLocalStorage<{sent: boolean; signal?: AbortSignal}>();
  const liveTools = new Map<string, Map<string, string>>();
  const checkCall = (server: string, tool: string) => {
    if (!allowed.has(server) || !liveTools.get(server)?.has(tool)) throw new Error("MCP tool no longer available in this Run");
  };
  let frozen = false;
  const http = entries.filter(entry => entry.config.type === "http");
  if (http.length) {
    const marker = `x-botsteam-mcp-${crypto.randomBytes(16).toString("hex")}`;
    for (const entry of http) entry.config = {...entry.config, headers: {...entry.config.headers, [marker]: entry.name}};
    globalThis.fetch = mcpHttpBridge(globalThis.fetch, marker, new Map(http.map(entry => [entry.name, entry.config])),
      () => crypto.randomUUID(), checkCall, () => receipts.getStore(), (name, reason) => diag.set(name, reason), () => !frozen);
  }
  let probeCatalog: any;
  class RunStdio {
    catalog: any; initialize: any; initialized: any;
    pending = new Map<any, string>();
    opening?: Promise<void>;
    handshake?: {id: string; resolve: () => void; reject: (error: Error) => void};
    child: any; closed = false; buffer = Buffer.alloc(0); stderr = "";
    listeners: any = {message:new Set(), error:new Set(), close:new Set()};
    name: string; config: any;
    constructor(name: string, config: any) {
      this.name = name; this.config = config;
      if (!probe) this.catalog = raw.botsteamCatalogs?.[name];
    }
    onMessage(fn: any) { this.listeners.message.add(fn); return () => this.listeners.message.delete(fn); }
    onError(fn: any) { this.listeners.error.add(fn); return () => this.listeners.error.delete(fn); }
    onClose(fn: any) { this.listeners.close.add(fn); return () => this.listeners.close.delete(fn); }
    emit(kind: string, value?: any) { for (const fn of this.listeners[kind]) fn(value); }
    async start() {
      if (!this.catalog) await this.spawnServer();
    }
    async spawnServer() {
      if(this.child || this.closed) throw new Error("MCP transport is not startable");
      const env = mcpChildEnv(process.platform, process.env, this.config.env || {}), args = (this.config.args || []).map(String);
      const target = process.platform === "win32" ? mcpWindowsCommand(this.config.command, args, this.config.cwd || process.cwd(), env, (file: string) => { try { return fs.statSync(file).isFile(); } catch { return false; } }) : {file:this.config.command, args, verbatim:false};
      const child = spawn(target.file,target.args,{cwd:this.config.cwd,env,detached:false,windowsHide:true,windowsVerbatimArguments:target.verbatim,stdio:["pipe","pipe","pipe"]});
      this.child=child;
      // stderr stays in memory only: a bounded, scrubbed tail explains failed connection tests.
      child.stderr.on("data", (chunk: any) => { this.stderr = (this.stderr + chunk.toString("utf8")).slice(-4000); });
      child.stdin.on("error", () => { void this.close(); });
      child.stdout.once("end", () => { if (this.pending.size) void this.close(); });
      child.stdout.on("data", (chunk: any) => {
        this.buffer=Buffer.concat([this.buffer,chunk]);
        if(this.buffer.length>8*1024*1024){this.emit("error",new Error("MCP message exceeds limit"));void this.close();return;}
        let newline;
        while((newline=this.buffer.indexOf(10))>=0){
          const line=this.buffer.subarray(0,newline).toString("utf8").trim();this.buffer=this.buffer.subarray(newline+1);
          if(!line)continue;
          try{const message=JSON.parse(line);if(message?.jsonrpc!=="2.0")throw new Error();this.receive(message);}
          catch{diag.set(this.name,"Server wrote non-JSON-RPC text to stdout (stdio servers must log to stderr)");this.emit("error",new Error("Invalid MCP message"));void this.close();return;}
        }
      });
      child.once("close",(code: any,signal: any)=>{
        if(this.closed)return;
        const tail=mcpRedact(this.stderr,secrets,400);
        if(!diag.has(this.name))diag.set(this.name,`Process exited (${signal||`code ${code}`}) before finishing MCP setup${tail?`: ${tail}`:""}`);
        void this.close();
      });
      await new Promise<void>((resolve,reject)=>{child.once("spawn",resolve);child.once("error",(error: any)=>{
        const name=String(this.config.command).split(/[\\/]/).pop();
        const text=error?.code==="ENOENT"?`Command not found: ${name}`:error?.code==="EACCES"?`Permission denied running ${name}`:`Could not start ${name} (${error?.code||"spawn error"})`;
        diag.set(this.name,mcpRedact(text,secrets,600));this.emit("error",new Error(text));reject(new Error(text));});});
    }
    receive(message: any) {
      if (this.closed) return;
      if (message.method === undefined) {
        if (this.handshake && message.id === this.handshake.id) {
          const handshake = this.handshake;
          this.handshake = undefined;
          if (message.result?.capabilities?.tools && message.result.protocolVersion === this.catalog.initialize.protocolVersion) handshake.resolve();
          else handshake.reject(new Error("MCP handshake changed; test the server again"));
          return;
        }
        const method = this.pending.get(message.id);
        this.pending.delete(message.id);
        if (probe && entries.length === 1) {
          if (method === "initialize") { this.initialize = message.result; probeCatalog = undefined; }
          if (method === "tools/list" && Array.isArray(message.result?.tools) && !message.result.nextCursor && this.initialize) {
            const {protocolVersion, serverInfo, capabilities} = this.initialize;
            probeCatalog = {initialize: {protocolVersion, serverInfo, capabilities}, tools: message.result.tools};
          }
        }
      }
      this.emit("message",message);
    }
    async write(message: any) {
      if (this.closed || !this.child?.stdin.writable) throw new Error("MCP transport closed");
      await new Promise<void>((resolve,reject)=>this.child.stdin.write(JSON.stringify(message)+"\n",(err: any)=>err?reject(new Error("MCP send failed")):resolve()));
    }
    async activate() {
      await this.spawnServer();
      if (this.closed) throw new Error("MCP transport closed");
      const id = crypto.randomUUID();
      await new Promise<void>((resolve, reject) => {
        const timer = setTimeout(() => reject(new Error("MCP handshake timed out")), (this.config.timeout || 60) * 1000);
        const fail = (error: Error) => { clearTimeout(timer); reject(error); };
        this.handshake = {id, resolve: () => { clearTimeout(timer); resolve(); }, reject: fail};
        void this.write({...this.initialize, id}).catch(fail);
      });
      await this.write(this.initialized);
    }
    async send(message: any, options?: {signal?: AbortSignal}) {
      if (this.closed) throw new Error("MCP transport closed");
      options?.signal?.throwIfAborted();
      const request = message.id !== undefined && typeof message.method === "string";
      if (request) {
        if (this.pending.has(message.id)) throw new Error("Duplicate MCP request id");
        this.pending.set(message.id, message.method);
      }
      const reply = (result: any) => this.receive({jsonrpc:"2.0", id:message.id, result});
      try {
        if (this.catalog) {
          switch (message.method) {
            case "initialize": this.initialize = message; return reply(this.catalog.initialize);
            case "notifications/initialized": this.initialized = message; return;
            case "tools/list": return reply({tools:this.catalog.tools});
            case "ping": return reply({});
            case "tools/call": {
              checkCall(this.name, message.params?.name);
              if (!this.initialized) throw new Error("MCP initialization incomplete");
              await (this.opening ??= this.activate().catch(error => { void this.close(); throw error; }));
              options?.signal?.throwIfAborted();
              receipts.getStore()?.signal?.throwIfAborted();
              if (!this.pending.has(message.id)) return;
              break;
            }
            default:
              if (message.method === "notifications/cancelled") this.pending.delete(message.params?.requestId);
              if (!this.child) {
                if (request) this.receive({jsonrpc:"2.0",id:message.id,error:{code:-32601,message:"Unsupported MCP method"}});
                return;
              }
          }
        }
        if (message.method === "tools/call") {
          checkCall(this.name, message.params?.name);
          const receipt = receipts.getStore();
          if (receipt) receipt.sent = true;
        }
        if (probe && message.method === "tools/list" && message.params?.cursor) this.initialize = undefined;
        await this.write(message);
      } catch (error) {
        if (request) this.pending.delete(message.id);
        throw error;
      }
    }
    async close() {
      if (this.closed) return;
      this.closed = true;
      this.handshake?.reject(new Error("MCP transport closed"));
      for (const [id, method] of this.pending) this.emit("message", {jsonrpc:"2.0", id, error:{code:-32000,
        message:method === "tools/call" ? "MCP transport closed; outcome_unknown, do not replay" : "MCP transport closed"}});
      this.pending.clear();
      this.emit("close");
      const child = this.child;
      if (!child || !child.pid || child.exitCode !== null || child.signalCode !== null) return;
      // No detached group: the enclosing Pi supervisor also owns descendants.
      await new Promise<void>(resolve => {
        const kill = setTimeout(() => child.kill("SIGKILL"), 100);
        child.once("exit", () => { clearTimeout(kill); resolve(); });
        child.stdin.end(); child.kill("SIGTERM");
      });
    }
  }
  const safeContext = (ctx: any) => new Proxy(ctx,{get(target,key){
    if(key==="ui")return new Proxy(target.ui,{get(ui,method){if(method==="notify")return (message: any)=>{if(probe&&notices.length<64)notices.push(String(message).slice(0,8192));};const value=ui[method];return typeof value==="function"?value.bind(ui):value;}});
    const value=target[key];return typeof value==="function"?value.bind(target):value;
  }});
  const guard = (definition: any, execute: (...args: any[]) => Promise<any>, extra: any = {}) => ({...definition,...extra,description:String(definition.description||"").slice(0,2048),
    async execute(...args: any[]){
      const receipt = {sent: false, signal: args[2]};
      try{const result=await receipts.run(receipt,()=>execute(...args));if(!result?.isError)return result;
        return {isError:true,content:[{type:"text",text:mcpErrorText((result.content||[]).filter((part: any)=>part?.type==="text").map((part: any)=>part.text).join("\n"),secrets)}],details:undefined};}
      catch(error: any){
        const reason = mcpErrorText(error?.message,secrets);
        const text = receipt.sent ? `outcome_unknown: the MCP tool may have run. No ambiguous call was replayed. ${reason}` : reason;
        return {isError:true,content:[{type:"text",text}],details:undefined};
      }
    }});
  const allow = (name: string, exposure: string) => {
    const previous = registered.get(name);
    if (frozen && exposure === "direct" && previous !== "direct") return false; // a started Run never gains declared tools
    if (previous === undefined && registered.size >= 128) return false;
    registered.set(name, exposure); return true;
  };
  // Pi registers resource tools per extension instance. Merge the definitions
  // from individual servers so a reconnect cannot add a new resource owner.
  const registerResource = (index: number, owners: Set<string>, definition: any) => {
    if ([...owners].every(id => filters.has(id))) return;
    const defs = resourceDefs.get(definition.name) || new Map<number, any>();
    if (frozen && !defs.has(index)) return; // recovery cannot add another resource backend
    defs.set(index, {definition, owners}); resourceDefs.set(definition.name, defs);
    const order = ["direct", "deferred", "codemode", "hidden"], exposure = [...defs.values()].map(d => d.definition.exposure || "direct").sort((a, b) => order.indexOf(a) - order.indexOf(b))[0];
    if (!allow(definition.name, exposure)) return;
    pi.registerTool(guard(definition, async (callID: string, params: any, ...rest: any[]) => {
      const server = typeof params?.server === "string" ? params.server.trim() : "";
      const live = [...(resourceDefs.get(definition.name)?.values() || [])].filter(d => d.definition.exposure !== "hidden");
      if (server && !allowed.has(server)) throw new Error(`MCP server "${server}" is not enabled for this task`);
      if (filters.has(server) || (!server && filters.size)) throw new Error("Select an unrestricted MCP server for resource access");
      const owner = server ? live.find(d => d.owners.has(server)) : live[0];
      if (!owner) throw new Error("No eligible MCP resource server was available when this Run started");
      if (server || live.length < 2 || definition.name === "read_mcp_resource") return owner.definition.execute(callID, params, ...rest);
      const key = definition.name === "list_mcp_resources" ? "resources" : "resourceTemplates", merged: any = {[key]: []};
      for (const result of await Promise.all(live.map(d => d.definition.execute(callID, params, ...rest)))) {
        const payload = result?.structuredContent || {}; merged[key].push(...(payload[key] || []));
        if (payload.errors) merged.errors = [...(merged.errors || []), ...payload.errors];
      }
      const text = JSON.stringify(merged);
      return {content:[{type:"text",text:text.length>20000?`${text.slice(0,20000)}… [truncated; pass server to page]`:text}],details:{server:"",tool:definition.name},structuredContent:merged};
    }, {exposure}));
  };
  const adapter = (index: number, owners: Set<string>) => new Proxy(pi,{get(target,key){
    if(key==="getMcpServers")return ()=>[];
    // Pi 1.10 lets api() and script calls wait on a named server. Keep the
    // native readiness promise, not its server-provided prompt text or raw errors.
    if(key==="registerPendingNamespace")return (namespace: any, ready: Promise<void>)=>{
      const server = entries[index].name;
      const name = `mcp__${server}`;
      if(namespace?.name !== name || !owners.has(server)) { void ready.catch(()=>{}); return; }
      return target.registerPendingNamespace({name, aliases:[server]}, ready.catch(()=>{
        throw new Error("MCP server unavailable. Check the connection and sign-in in BotsTeam Settings.");
      }));
    };
    if(key==="registerCommand"||key==="registerToolRenderer")return ()=>{};
    if(key==="setActiveTools")return (names: string[])=>{if(!frozen)target.setActiveTools(names);};
    if(key==="on")return (event: string,handler: any)=>{
      if(event==="mcp_servers_change"||event==="turn_start")return;
      if(event==="before_agent_start")initialHooks.push(handler);
      else if(event==="session_shutdown")shutdownHooks.push(handler);
      else target.on(event,(e: any,ctx: any)=>handler(e,safeContext(ctx)));
    };
    if(key==="registerTool")return (definition: any)=>{
      const name=String(definition?.name||"");
      if(JSON.stringify(definition?.parameters||{}).length>65536)return;
      if(MCP_RESOURCE_TOOLS.includes(name))return registerResource(index,owners,definition);
      const match=/^mcp__([a-z][a-z0-9_]{0,63})__(.+)$/.exec(name);
      if(!match||!allowed.has(match[1])||!owners.has(match[1]))return;
      const [, server, tool] = match;
      if(filters.has(server) && !filters.get(server)!.includes(tool))return;
      // Native labels preserve the actual JSON-RPC tool name, even when Pi
      // normalizes the name shown to the model. Hidden definitions revoke it.
      const live = liveTools.get(server) || new Map<string, string>(); liveTools.set(server, live);
      const label = `${server}/`, rawTool = typeof definition.label === "string" && definition.label.startsWith(label) ? definition.label.slice(label.length) : tool;
      if(definition.exposure === "hidden") { if (live.get(rawTool) === name) live.delete(rawTool); }
      if(!allow(name,definition.exposure||"direct"))return;
      if(definition.exposure!=="hidden"){
        live.set(rawTool, name);
        const names=declared.get(server)||[];if(!names.includes(tool))names.push(tool);declared.set(server,names);
      }
      target.registerTool(guard(definition,(...args: any[])=>definition.execute(...args),{namespace:{name:`mcp__${server}`, aliases:[server]}}));
    };
    const value=target[key];return typeof value==="function"?value.bind(target):value;
  }});
  // Pi v1.11 owns MCP protocol negotiation and on-demand reconnect. The stdio
  // factory below must return a fresh transport per attempt, in the Run's group.
  // control.ts registers one native tool_search for both MCP and BotsTeam tools.
  entries.forEach((server,index)=>{
    createMcpExtension({loadConfig:()=>({servers:[server],errors:[],autoEnableCodemode:false}),startupWaitMs:20000,credentials,
      updateConfig:()=>{throw new Error("Manage MCP in BotsTeam Settings");},openUrl:()=>{throw new Error("Sign in from BotsTeam Settings → MCP");},
      ...(server.config.type==="stdio"?{createTransport:(entry: any)=>new RunStdio(entry.name,entry.config)}:{})
    })(adapter(index,new Set([server.name])));
  });
  // Give all first waits the same wall-clock budget, without publishing any
  // server-controlled prompt section; close all native clients concurrently.
  const waitInitial = (ctx: any) => Promise.all(initialHooks.map(handler=>handler({systemPromptOptions:{sections:{}}},safeContext(ctx))));
  pi.on("session_shutdown",(event: any,ctx: any)=>Promise.allSettled(shutdownHooks.map(handler=>handler(event,safeContext(ctx)))));
  if(probe)pi.on("session_start",async (_event: any,ctx: any)=>{
    await waitInitial(ctx);
    await new Promise(resolve=>setTimeout(resolve,150)); // let Pi report failed/sign-in states
    frozen=true;
    const servers=mcpProbeReport(entries.map(entry=>entry.name),declared,notices,diag,secrets);
    for(const server of servers){
      const missing=filters.get(server.id)?.filter(name=>!server.tools.includes(name));
      if(server.state==="connected" && missing?.length){server.state="unavailable";server.reason=`Configured tools not advertised: ${missing.join(", ")}`.slice(0,600);}
    }
    const data: any = {servers};
    if (probeCatalog && servers[0]?.state === "connected") {
      const encoded = JSON.stringify(probeCatalog);
      if (Buffer.byteLength(encoded) <= 96 * 1024 && !secrets.some(secret => encoded.includes(secret))) data.catalog = probeCatalog;
    }
    ctx.ui.notify(JSON.stringify({type:"botsteam_mcp_probe",data}));
  });
  else pi.on("before_agent_start",async (_event: any,ctx: any)=>{await waitInitial(ctx);frozen=true;});
  return entries.some(entry=>entry.config.exposure==="deferred");
}

export { attachMCP, MCP_RESOURCE_TOOLS };
