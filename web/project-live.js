// A single /api/status poll covers every project (including unselected rows).
// Legacy live IDs prove only that work exists, not that a particular Bot is running.
(function () {
  "use strict";
  let projects = new Map(), employees = new Map(), detailed = false, english = () => false;
  const labels = {
    running: ["运行中", "Running"], waiting_input: ["等待回复", "Needs input"],
    waiting_approval: ["等待批准", "Needs approval"], waiting: ["等待中", "Waiting"],
    queued: ["排队中", "Queued"], starting: ["启动中", "Starting"],
    compacting: ["压缩上下文", "Compacting context"], unknown: ["状态未知", "Status unknown"]
  };

  function describe(rows) {
    const en = english(), groups = new Map();
    for (const row of rows) {
      const state = typeof row?.state === "string" && Object.hasOwn(labels, row.state) ? row.state : "unknown";
      const id = typeof row?.employee_id === "string" ? row.employee_id : "";
      const raw = typeof row?.name === "string" ? row.name.trim() : "";
      const name = window.BotsTeamLocalize?.presetName({id, name:raw}, en ? "en" : "zh") || raw || id;
      if (!groups.has(state)) groups.set(state, new Set());
      if (name || state === "running") groups.get(state).add(name || (en ? "Unknown bot" : "未知成员"));
    }
    const states = Object.keys(labels).filter(s => groups.has(s));
    if (!states.length) states.push("unknown");
    const parts = states.map(state => {
      const names = [...(groups.get(state) || [])].join(en ? ", " : "、");
      return labels[state][en ? 1 : 0] + (names ? (en ? ": " : "：") + names : "");
    });
    return {state: states[0], text: parts.join(" · ")};
  }

  function paint(item) {
    const rows = projects.get(item.dataset.projectId), label = item.querySelector(".sidebar-project-activity");
    item.classList.toggle("is-live", !!rows);
    if (!label) return;
    const summary = rows ? describe(rows) : {state:"", text:""};
    label.hidden = !rows;
    label.dataset.state = summary.state;
    label.textContent = label.title = summary.text;
  }

  function mount(item) {
    const label = document.createElement("span");
    label.className = "sidebar-project-activity";
    (item.querySelector(".project-item-info") || item).appendChild(label);
    paint(item);
  }

  function update(status, isEnglish) {
    if (typeof isEnglish === "function") english = isEnglish;
    const ids = Array.isArray(status) ? status : status?.live_project_ids, details = status?.live_project_activity;
    projects = new Map(); employees = new Map(); detailed = !!details && typeof details === "object" && !Array.isArray(details);
    for (const id of Array.isArray(ids) ? ids : []) {
      if (typeof id !== "string" || !id) continue;
      projects.set(id, details && Object.hasOwn(details, id) && Array.isArray(details[id]) ? details[id] : []);
      for (const row of projects.get(id)) {
        if (!row?.employee_id) continue;
        const state = Object.hasOwn(labels, row.state) ? row.state : "unknown";
        const states = employees.get(row.employee_id) || new Set(); states.add(state); employees.set(row.employee_id, states);
      }
    }
    document.querySelectorAll("#sidebar-project-list .sidebar-item[data-project-id]").forEach(paint);
  }

  function employee(id) {
    if (!detailed) return null;
    const states = employees.get(id), state = Object.keys(labels).find(s => states?.has(s));
    return state ? {state, text:labels[state][english() ? 1 : 0]} : {state:"idle", text:""};
  }
  window.BotsTeamProjectLive = { mount, update, employee, has: id => projects.has(id) };
})();
