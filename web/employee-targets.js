// The management roster is also used for history and settings. Filter only when assigning new work.
(function () {
  "use strict";
  function hasModel(employee) {
    const p = employee?.provider_id?.trim(), m = employee?.model_id?.trim();
    return !!(p && m && !(p === "default" && m === "claude-sonnet-4"));
  }
  const available = employee => !!employee && (employee.enabled ?? hasModel(employee));
  // For new work only: a direct chat never inherits the coordinator's team tools.
  function sshMCP(isRemote, changed) {
    let ready = false;
    const applies = emp => emp?.provider_id === "antigravity-acp" && isRemote();
    const supports = (emp, cap) => emp.tool_capabilities == null || (Array.isArray(emp.tool_capabilities) && emp.tool_capabilities.includes(cap));
    const blocked = emp => !ready || !(supports(emp, "files") || supports(emp, "shell"));
    const canPlan = emp => emp.provider_id !== "antigravity-acp" || ((emp.id === "bot_leader" || /^(leader|coordinator)$/i.test((emp.role || "").trim())) && supports(emp, "planning"));
    const targetAvailable = emp => available(emp) && !(applies(emp) && blocked(emp));
    return {
      targetAvailable,
      teamAvailable: emp => targetAvailable(emp) && canPlan(emp),
      setReady(value) { if (ready !== value) { ready = value; changed(); } },
      hint(emp, english, team = false) {
        if (team && emp && !canPlan(emp)) return english ? "ACP team turns require a coordinator with Planning & delegation enabled." : "ACP 团队任务需要协调员启用「统筹与派发」。";
        if (!applies(emp)) return "";
        if (blocked(emp)) return english ? "SSH MCP is unavailable for this target. Choose another Bot." : "此对象的 SSH MCP 不可用。请选择其他 Bot。";
        const tools = [];
        if (supports(emp, "files")) tools.push(english ? "remote files" : "远程文件");
        if (supports(emp, "shell")) tools.push(english ? "remote commands" : "远程命令");
        return `SSH MCP · ${tools.join(english ? " and " : "和")}`;
      }
    };
  }
  function picker(select, roster, target, leader, name, t, english, canUse = available, teamReady = canUse(leader)) {
    const option = (id, label, disabled = false) => {
      const node = document.createElement("option"); node.value = id; node.textContent = label; node.disabled = disabled; return node;
    };
    const unavailable = english ? "Unavailable" : "不可用";
    select.replaceChildren();
    if (teamReady || target === "team") select.appendChild(option("team", t("teamOption") + (teamReady ? "" : ` · ${unavailable}`), !teamReady));
    const group = document.createElement("optgroup"); group.label = t("directGroup");
    for (const employee of roster.filter(canUse)) group.appendChild(option(employee.id, name(employee) + (employee.role === "leader" ? ` · ${t("directShort")}` : "")));
    // A stored target that became unavailable is a disabled selection, never a fallback to Team.
    const current = roster.find(emp => emp.id === target);
    if (target !== "team" && !canUse(current)) group.appendChild(option(target, target ? `${current ? name(current) : target} · ${unavailable}` : (english ? "Loading conversation target…" : "正在读取对话对象…"), true));
    select.appendChild(group); select.value = target;
  }
  function workerPicker(select, roster, selected, name, english) {
    const workers = roster.filter(available), placeholder = document.createElement("option"); placeholder.value = "";
    placeholder.textContent = workers.length ? (english ? "Choose an enabled Bot" : "请选择已启用的 Bot") : (english ? "No enabled Bots — check member settings" : "没有已启用的 Bot，请检查成员设置");
    select.replaceChildren(placeholder);
    for (const emp of workers) { const option = document.createElement("option"); option.value = emp.id; option.textContent = name(emp); select.appendChild(option); }
    select.value = workers.some(emp => emp.id === selected) ? selected : "";
  }
  window.BotsTeamTargets = Object.freeze({available, hasModel, picker, workerPicker, sshMCP});
})();
