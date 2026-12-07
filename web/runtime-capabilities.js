// Capability-driven runtime degradation: read authoritative server-provided
// capabilities first, with a minimal fallback for older snapshots.
(function () {
  "use strict";

  const PI_DEFAULTS = Object.freeze({
    runtime: "pi",
    steer_mid_turn: true,
    auto_compact_threshold: true,
    idle_compact: true,
    compact_retention_notes: true,
    conversation_model_override: true,
    attachments_local: true,
    attachments_remote: true,
    native_browser: false,
    project_mcp: true,
    file_locks: true
  });

  const ACP_DEFAULTS = Object.freeze({
    runtime: "antigravity-acp",
    steer_mid_turn: true,
    auto_compact_threshold: true,
    idle_compact: true,
    compact_retention_notes: false,
    conversation_model_override: false,
    attachments_local: true,
    attachments_remote: false,
    // The runtime has its own /browser command. This is NOT evidence that the right
    // panel or a headless browser is available to a given run (see GET /api/antigravity).
    native_browser: true,
    project_mcp: true,
    file_locks: false
  });

  function of(employee) {
    if (employee?.capabilities && typeof employee.capabilities === "object") {
      return { ...(employee.capabilities.runtime === "antigravity-acp" ? ACP_DEFAULTS : PI_DEFAULTS), ...employee.capabilities };
    }
    return employee?.provider_id === "antigravity-acp" ? { ...ACP_DEFAULTS } : { ...PI_DEFAULTS };
  }

  function supports(employee, key) {
    return !!of(employee)[key];
  }

  const STARTUP_LABELS = {
    spawning_process: ["正在启动运行时进程…", "Starting runtime process…"],
    initializing_protocol: ["正在初始化协议握手…", "Initializing protocol handshake…"],
    waiting_mcp: ["正在准备 MCP 工具连接…", "Preparing MCP tools…"],
    resuming_session: ["正在恢复历史会话…", "Resuming existing session…"],
    creating_session: ["正在创建新会话…", "Creating new session…"],
    confirming_model: ["正在确认模型配置…", "Confirming model settings…"]
  };

  function startupLabel(phase, english = false) {
    const pair = STARTUP_LABELS[phase];
    return pair ? pair[english ? 1 : 0] : "";
  }

  window.BotsTeamCapabilities = { of, supports, startupLabel, STARTUP_LABELS };
})();
