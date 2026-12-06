// Explicit JSON configuration interchange only. Never scans other applications,
// resolves variables, installs packages or starts an MCP process.
(function () {
  "use strict";
  const plain = value => value !== null && typeof value === "object" && !Array.isArray(value);
  const bytes = value => new TextEncoder().encode(value).length;
  const singleLine = value => typeof value === "string" && value.length <= 8192 && !/[\u0000\r\n]/.test(value);
  const WORKSPACE = /\$\{(workspaceFolder|workspaceRoot)\}/g;
  // ${VAR}, ${env:VAR}, ${input:id} (VS Code), {env:VAR} (OpenCode), !command (Pi).
  const dynamic = value => value.includes("${") || /\{env:[^}]*\}/.test(value) || value.trimStart().startsWith("!");
  const literal = value => singleLine(value) && !dynamic(value);
  const templated = value => singleLine(value) && !dynamic(value.replace(WORKSPACE, ""));
  const ENV_KEY = /^[A-Za-z_][A-Za-z0-9_]*$/, HEADER_KEY = /^[A-Za-z0-9-]+$/, QUERY_KEY = /^[A-Za-z0-9_.\-\[\]]{1,128}$/;
  const known = new Set(["type", "transport", "command", "args", "cwd", "env", "environment", "url", "serverUrl", "headers", "enabled", "disabled", "description", "timeout", "startup_timeout_sec", "tool_timeout_sec", "alwaysAllow", "autoApprove", "envFile", "env_file", "name", "trust", "gallery", "version"]);
  known.add("allowed_tools"); known.add("exposure");

  // Private fields: dynamic values are never imported; the key stays with an
  // empty value for the user to fill. Returns null for an invalid shape.
  function secrets(input, keyPattern, allowWorkspace, emptied) {
    if (input === undefined) return {};
    if (!plain(input)) return null;
    const out = {}, seen = new Set();
    for (const [key, value] of Object.entries(input)) {
      const lower = key.toLowerCase();
      if (!keyPattern.test(key) || typeof value !== "string" || !singleLine(value) || (keyPattern === HEADER_KEY && seen.has(lower))) return null;
      seen.add(lower);
      const ok = allowWorkspace ? templated(value) : literal(value);
      out[key] = ok ? value : "";
      if (!ok) emptied.push(key);
    }
    return out;
  }
  // Sources disagree on units (seconds in Pi/Cline, ms in some clients): >600 means ms.
  function seconds(input) {
    const raw = input.tool_timeout_sec ?? input.timeout ?? input.startup_timeout_sec;
    if (typeof raw !== "number" || !Number.isFinite(raw) || raw <= 0) return 0;
    return Math.min(600, Math.max(1, Math.ceil(raw > 600 ? raw / 1000 : raw)));
  }

  function parse(text, existing = [], limit = 16) {
    if (typeof text !== "string" || bytes(text) > 128 * 1024) throw Error("Configuration must be JSON <=128 KiB. / 配置必须为不超过128 KiB的 JSON。");
    let root;
    try { root = JSON.parse(text); } catch { throw Error("Invalid JSON. Remove comments/trailing commas; TOML is not JSON. / JSON 无效，请移除注释、末尾逗号；不支持直接粘贴 TOML。"); }
    if (!plain(root)) throw Error("Expected an MCP configuration object. / 需要 MCP 配置对象。");
    let source, format;
    if (plain(root.mcpServers)) { source = root.mcpServers; format = "mcpServers (Claude/Cursor)"; }
    else if (plain(root.servers)) { source = root.servers; format = "servers (VS Code)"; }
    else if (plain(root.mcp?.servers)) { source = root.mcp.servers; format = "mcp.servers (VS Code)"; }
    else if (plain(root.mcp)) { source = root.mcp; format = "mcp (OpenCode)"; }
    else throw Error("Expected mcpServers, servers or mcp. / 未找到 mcpServers、servers 或 mcp。");
    const entries = Object.entries(source), servers = [], warnings = [];
    if (entries.length > 64) throw Error("At most 64 source entries per import. / 单次最多预览64项。");
    const used = new Set(existing.map(server => server.id));
    entries.forEach(([original, input], index) => {
      // Never put user-provided names/values in messages; field keys only (fields to fill).
      const label = `#${index + 1}`;
      const skip = reason => warnings.push(`${label}: ${reason}`);
      const note = reason => warnings.push(`${label}: ${reason}`);
      if (!plain(input)) return skip("Invalid entry / 无效条目");
      if (!original || original.length > 128) return skip("Invalid server name / 服务名无效");
      let id = original.toLowerCase().replace(/[^a-z0-9_]+/g, "_").replace(/_+/g, "_").replace(/^_+|_+$/g, "");
      if (!/^[a-z]/.test(id)) id = `s_${id}`;
      id = id.slice(0, 64).replace(/_+$/g, "");
      if (!/^[a-z][a-z0-9_]{0,63}$/.test(id)) return skip("Cannot convert server name / 无法转换服务名");
      if (used.has(id)) return skip("Name conflicts with an existing/imported server; not overwritten / 与已有服务重名，不覆盖");
      if (input.type && input.transport && input.type !== input.transport) return skip("Conflicting transports / 传输声明冲突");
      const address = input.url ?? input.serverUrl;
      const type = String(input.type || input.transport || (address ? "http" : "stdio")).toLowerCase();
      if (type === "sse") return skip("Legacy SSE transport is not supported; use the server's Streamable HTTP endpoint (often /mcp instead of /sse) / 不支持旧 SSE，请改用 Streamable HTTP（通常把 /sse 换成 /mcp）");
      const emptied = [];
      let server = { id, enabled: false };
      if (["stdio", "local"].includes(type)) {
        let command = input.command, args = input.args ?? [];
        if (type === "local" && Array.isArray(command)) {
          if (input.args !== undefined) return skip("Ambiguous command/args / command 与 args 含义冲突");
          [command, ...args] = command;
        }
        if (input.env && input.environment) return skip("Ambiguous environment fields / 环境字段冲突");
        const env = secrets(input.env ?? input.environment, ENV_KEY, true, emptied);
        if (!literal(command) || !command.trim() || !Array.isArray(args) || args.length > 64 || !args.every(templated) || !env || Object.keys(env).length > 64 || Object.keys(env).some(key => /^(BOTSTEAM_|PI_)/.test(key)) || address || input.headers) return skip("Invalid stdio configuration, variables in command/arguments, or reserved env names; keep secrets in env fields / stdio 无效、命令或参数含变量，或使用保留环境名；密钥请放 env 字段");
        if (input.cwd !== undefined && (typeof input.cwd !== "string" || !templated(input.cwd))) return skip("cwd must be a literal path (relative paths use the project folder) / cwd 必须是字面路径（相对路径基于项目目录）");
        server = { ...server, type: "stdio", command, args, cwd: input.cwd || "", env };
      } else if (["http", "streamable-http", "streamable_http", "streamablehttp", "remote"].includes(type)) {
        let url;
        try { url = new URL(address); } catch { return skip("Invalid HTTP URL / HTTP 地址无效"); }
        const headers = secrets(input.headers, HEADER_KEY, false, emptied);
        const base = `${url.origin}${url.pathname}`;
        if (typeof address !== "string" || !singleLine(address) || !["http:", "https:"].includes(url.protocol) || !url.hostname || url.username || url.password || url.hash || dynamic(address.split("?")[0]) || input.command || input.args || input.cwd || input.env || input.environment || !headers || Object.keys(headers).length > 32) return skip("Invalid HTTP config (credentials in URL, variables in host/path, or stdio fields) / HTTP 配置无效（URL 含账号、主机/路径含变量或混入 stdio 字段）");
        // ?apiKey=… style credentials become private query fields (redacted, never exported).
        const query = {};
        for (const [key, value] of url.searchParams) {
          if (!QUERY_KEY.test(key) || Object.hasOwn(query, key)) return skip("Unsupported URL query; enter it manually / URL 查询参数不受支持，请手工填写");
          query[key] = literal(value) ? value : "";
          if (!literal(value)) emptied.push(key);
        }
        if (Object.keys(query).length > 16) return skip("Too many URL query fields / URL 查询参数过多");
        server = { ...server, type: "http", url: base, headers, ...(Object.keys(query).length ? { query } : {}) };
        if (Object.keys(query).length) note("URL query moved to private query fields (redacted like headers) / URL 查询参数已转为私密字段");
        if (/\/sse\/?$/i.test(url.pathname)) note("URL ends in /sse: legacy SSE servers do not work; prefer the Streamable HTTP endpoint (often /mcp) / 地址以 /sse 结尾：旧 SSE 不可用，建议改为 /mcp");
      } else return skip("Unsupported transport / 不支持该传输");
      if (existing.length + servers.length >= limit) return skip(`Scope limit: ${limit} servers / 最多${limit}个服务`);
      const timeout = seconds(input);
      if (timeout) server.timeout = timeout;
      if (input.allowed_tools !== undefined) {
        const names = input.allowed_tools;
        if (!Array.isArray(names) || names.length > 128 || names.some(n => typeof n !== "string" || !/^[A-Za-z0-9_.-]{1,128}$/.test(n)) || new Set(names).size !== names.length) return skip("Invalid tool allowlist / 工具白名单无效");
        if (names.length) server.allowed_tools = names.slice();
      }
      if (input.exposure === "deferred") server.exposure = "deferred";
      else if (input.exposure !== undefined && input.exposure !== "direct") return skip("Unsupported tool exposure / 不支持该工具可见性");
      if (id !== original) note("Name normalized; inspect the preview / 名称已规范化，请检查预览");
      if (emptied.length) note(`Variables are never imported: fill private field(s) ${emptied.join(", ")} after saving / 变量不会导入：保存后请填写私密字段 ${emptied.join(", ")}`);
      if (input.alwaysAllow !== undefined || input.autoApprove !== undefined) note("alwaysAllow/autoApprove ignored: BotsTeam permissions still apply to every call / 忽略自动批准，每次调用仍受本应用权限控制");
      if (input.envFile !== undefined || input.env_file !== undefined) note("envFile is not read; add its variables as private env fields / 不读取 envFile，请把变量填入私密 env 字段");
      if (input.oauth !== undefined || input.auth !== undefined) note("OAuth/auth settings not imported; use Sign in in Settings for OAuth servers / 未导入 OAuth 设置，OAuth 服务请在设置中登录");
      const ignored = Object.keys(input).filter(key => !known.has(key) && key !== "oauth" && key !== "auth");
      if (ignored.length) note(`${ignored.length} unsupported field(s) ignored / 已忽略 ${ignored.length} 个不支持的字段`);
      used.add(id); servers.push(server);
    });
    return { format, servers, warnings };
  }

  // Input is the already-redacted settings response. Strip values again as defense
  // in depth; exported config never contains stored or newly pasted credentials.
  function exportConfig(servers, format = "mcpServers") {
    const blank = fields => Object.fromEntries(Object.keys(fields || {}).map(key => [key, ""]));
    const entries = Object.fromEntries(servers.map(server => {
      const timeout = server.timeout ? { timeout: server.timeout } : {};
      if (server.allowed_tools?.length) timeout.allowed_tools = server.allowed_tools.slice();
      if (server.exposure === "deferred") timeout.exposure = "deferred";
      if (server.type === "stdio") return [server.id, { command: server.command, args: server.args || [], ...(server.cwd ? { cwd: server.cwd } : {}), ...(Object.keys(server.env || {}).length ? { env: blank(server.env) } : {}), ...timeout }];
      const query = Object.keys(server.query || {});
      const url = query.length ? `${server.url}?${query.map(key => `${encodeURIComponent(key)}=`).join("&")}` : server.url;
      return [server.id, { type: "http", url, ...(Object.keys(server.headers || {}).length ? { headers: blank(server.headers) } : {}), ...timeout }];
    }));
    return JSON.stringify({ [format === "servers" ? "servers" : "mcpServers"]: entries }, null, 2);
  }

  window.BotsTeamMCPInterop = { parse, exportConfig };
})();
