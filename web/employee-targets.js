// The management roster is also used for history and settings. Filter only when assigning new work.
(function () {
  "use strict";
  function hasModel(employee) {
    const p = employee?.provider_id?.trim(), m = employee?.model_id?.trim();
    return !!(p && m && !(p === "default" && m === "claude-sonnet-4"));
  }
  const available = employee => !!employee && (employee.enabled ?? hasModel(employee));
  function picker(select, roster, target, leader, name, t, english) {
    const option = (id, label, disabled = false) => {
      const node = document.createElement("option"); node.value = id; node.textContent = label; node.disabled = disabled; return node;
    };
    const unavailable = english ? "Unavailable" : "不可用";
    select.replaceChildren();
    if (available(leader) || target === "team") select.appendChild(option("team", t("teamOption") + (available(leader) ? "" : ` · ${unavailable}`), !available(leader)));
    const group = document.createElement("optgroup"); group.label = t("directGroup");
    for (const employee of roster.filter(available)) group.appendChild(option(employee.id, name(employee) + (employee.role === "leader" ? ` · ${t("directShort")}` : "")));
    // A stored target that became unavailable is a disabled selection, never a fallback to Team.
    const current = roster.find(emp => emp.id === target);
    if (target !== "team" && !available(current)) group.appendChild(option(target, target ? `${current ? name(current) : target} · ${unavailable}` : (english ? "Loading conversation target…" : "正在读取对话对象…"), true));
    select.appendChild(group); select.value = target;
  }
  function workerPicker(select, roster, selected, name, english) {
    const workers = roster.filter(available), placeholder = document.createElement("option"); placeholder.value = "";
    placeholder.textContent = workers.length ? (english ? "Choose an enabled Bot" : "请选择已启用的 Bot") : (english ? "No enabled Bots — check member settings" : "没有已启用的 Bot，请检查成员设置");
    select.replaceChildren(placeholder);
    for (const emp of workers) { const option = document.createElement("option"); option.value = emp.id; option.textContent = name(emp); select.appendChild(option); }
    select.value = workers.some(emp => emp.id === selected) ? selected : "";
  }
  window.BotsTeamTargets = Object.freeze({available, hasModel, picker, workerPicker});
})();
