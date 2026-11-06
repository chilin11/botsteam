// Explicit JSON configuration interchange only. Never scans other applications,
// resolves variables, installs packages or starts an MCP process.
(function () {
  "use strict";
  const plain = value => value !== null && typeof value === "object" && !Array.isArray(value);
  const literal = value => typeof value === "string" && value.length <= 8192 && !/[\u0000\r\n]/.test(value) && !value.includes("${") && !value.trimStart().startsWith("!");
  const fields = value => plain(value) && Object.values(value).every(literal);
  const bytes = value => new TextEncoder().encode(value).length;
  const common = new Set(["type", "transport", "command", "args", "cwd", "env", "environment", "url", "headers", "enabled", "disabled", "description", "timeout", "autoApprove"]);

  function parse(text, existing = []) {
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
      // Never include user-provided names/values in error messages: even names may contain secrets.
      const label = `#${index + 1}`;
      const skip = reason => warnings.push(`${label}: ${reason}`);
      if (!plain(input)) return skip("Invalid entry / 无效条目");
      const unsupported = Object.keys(input).some(key => !common.has(key));
      if (unsupported) return skip("Unsupported fields (e.g. OAuth/host options); configure manually / 含不支持字段，需手工配置");
      if (!original || original.length > 128) return skip("Invalid server name / 服务名无效");
      let id = original.toLowerCase().replace(/[^a-z0-9_]+/g, "_").replace(/_+/g, "_").replace(/^_+|_+$/g, "");
      if (!/^[a-z]/.test(id)) id = `s_${id}`;
      id = id.slice(0, 64).replace(/_+$/g, "");
      if (!/^[a-z][a-z0-9_]{0,63}$/.test(id)) return skip("Cannot convert server name / 无法转换服务名");
      if (used.has(id)) return skip("Name conflicts with an existing/imported server; not overwritten / 与已有服务重名，不覆盖");
      const type = input.type || input.transport || (input.url ? "http" : "stdio");
      if (input.type && input.transport && input.type !== input.transport) return skip("Conflicting transports / 传输声明冲突");
      let server = { id, enabled: false };
      if (["stdio", "local"].includes(type)) {
        let command = input.command, args = input.args ?? [];
        if (type === "local" && Array.isArray(command)) {
          if (input.args !== undefined) return skip("Ambiguous command/args / command 与 args 含义冲突");
          [command, ...args] = command;
        }
        const env = input.env ?? input.environment ?? {};
        if (input.env && input.environment) return skip("Ambiguous environment fields / 环境字段冲突");
        if (!literal(command) || !command.trim() || !Array.isArray(args) || args.length > 64 || !args.every(literal) || !fields(env) || Object.keys(env).length > 64 || Object.keys(env).some(key => !/^[A-Za-z_][A-Za-z0-9_]*$/.test(key) || /^(BOTSTEAM_|PI_)/.test(key)) || input.url || input.headers) return skip("Invalid stdio configuration or dynamic/reserved fields / stdio 无效或含动态/保留字段");
        if (input.cwd !== undefined && (!literal(input.cwd) || (input.cwd && !/^(\/|[A-Za-z]:[\\/])/.test(input.cwd)))) return skip("cwd must be absolute / cwd 必须是绝对路径");
        server = { ...server, type: "stdio", command, args, cwd: input.cwd || "", env: { ...env } };
      } else if (["http", "streamable-http", "remote"].includes(type)) {
        let url;
        try { url = new URL(input.url); } catch { return skip("Invalid HTTP URL / HTTP 地址无效"); }
        const headers = input.headers ?? {}, seen = new Set();
        if (!literal(input.url) || !["http:", "https:"].includes(url.protocol) || !url.hostname || url.username || url.password || url.search || url.hash || input.command || input.args || input.cwd || input.env || input.environment || !fields(headers) || Object.keys(headers).length > 32 || Object.keys(headers).some(key => { const lower = key.toLowerCase(); if (!/^[A-Za-z0-9-]+$/.test(key) || seen.has(lower)) return true; seen.add(lower); return false; })) return skip("Invalid HTTP config; tokens belong in private headers, not URL / HTTP 配置无效，令牌须放私密 headers");
        server = { ...server, type: "http", url: input.url, headers: { ...headers } };
      } else return skip("Unsupported transport (legacy SSE is not Streamable HTTP) / 不支持该传输，旧 SSE 不等于 Streamable HTTP");
      if (existing.length + servers.length >= 16) return skip("Project limit: 16 servers / 项目最多16个服务");
      if (id !== original) skip("Name normalized; inspect the preview / 名称已规范化，请检查预览");
      if (input.timeout !== undefined || input.autoApprove !== undefined) skip("Source timeout/autoApprove not imported; host permissions remain authoritative / 不导入来源超时或自动批准，继续使用本应用权限");
      used.add(id); servers.push(server);
    });
    return { format, servers, warnings };
  }

  // Input is the already-redacted settings response. Strip values again as defense
  // in depth; exported config never contains stored or newly pasted credentials.
  function exportConfig(servers, format = "mcpServers") {
    const entries = Object.fromEntries(servers.map(server => [server.id, server.type === "stdio"
      ? { command: server.command, args: server.args || [], ...(server.cwd ? { cwd: server.cwd } : {}), ...(Object.keys(server.env || {}).length ? { env: Object.fromEntries(Object.keys(server.env).map(key => [key, ""])) } : {}) }
      : { type: "http", url: server.url, ...(Object.keys(server.headers || {}).length ? { headers: Object.fromEntries(Object.keys(server.headers).map(key => [key, ""])) } : {}) }]));
    return JSON.stringify({ [format === "servers" ? "servers" : "mcpServers"]: entries }, null, 2);
  }

  window.BotsTeamMCPInterop = { parse, exportConfig };
})();
