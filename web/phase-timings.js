// E5 阶段耗时: how long a member of a plan-first turn waited for dependencies,
// a slot and cache warm-up, executed, and waited for the user (approvals and
// answers). Shown only on demand inside the member detail, only for phases with
// data; nothing is added to the main timeline. Other turns never request it.
(function () {
  "use strict";
  const { node, pick } = window.BotsTeamDom;
  const PHASES = [
    ["dependency_wait_ms", "依赖等待", "Waiting for dependencies"],
    ["slot_wait_ms", "槽位等待", "Waiting for a slot"],
    ["cache_warm_wait_ms", "预热", "Warm-up"],
    ["execution_ms", "执行", "Execution"],
    ["user_wait_ms", "等待审批或回答", "Waiting for your approval or answer"]
  ];
  function format(ms, english) {
    if (ms < 1000) return english ? `${Math.max(0, Math.round(ms))} ms` : `${Math.max(0, Math.round(ms))} 毫秒`;
    if (ms < 60000) { const s = (ms / 1000).toFixed(ms < 10000 ? 1 : 0); return english ? `${s}s` : `${s} 秒`; }
    return window.BotsTeamTeamBlock?.duration(ms, english) || `${Math.round(ms / 1000)}s`;
  }
  // Phases with real data only; null (not recorded) and zero are left out.
  function phases(timing) {
    if (!timing || typeof timing !== "object") return [];
    return PHASES.map(([key, zh, en]) => ({ key, zh, en, ms: timing[key] })).filter(p => Number.isFinite(p.ms) && p.ms > 0);
  }
  function render(timing, english) {
    const rows = phases(timing);
    if (!rows.length) return null;
    const total = rows.reduce((sum, p) => sum + p.ms, 0), box = node("div", "phase-timings");
    const bar = node("div", "phase-timings-bar"); bar.setAttribute("aria-hidden", "true");
    const listEl = node("ul", "phase-timings-list");
    for (const p of rows) {
      const share = Math.max(2, Math.round(p.ms / total * 100)), seg = node("span", `phase-timings-seg is-${p.key}`);
      seg.style.flexGrow = String(share); bar.appendChild(seg);
      const item = node("li", `phase-timings-row is-${p.key}`), swatch = node("span", "phase-timings-swatch");
      swatch.setAttribute("aria-hidden", "true");
      item.append(swatch, node("span", "phase-timings-name", pick(english, p.zh, p.en)), node("span", "phase-timings-value", format(p.ms, english)));
      listEl.appendChild(item);
    }
    box.append(bar, listEl);
    if (timing.complete === false) box.appendChild(node("p", "phase-timings-note", pick(english, "记录不完整（任务仍在进行，或部分阶段没有记录）。", "Incomplete (the task is still running, or some phases were not recorded).")));
    return { el: box, total };
  }

  class PhaseTimings {
    // options: api, onChange(taskID)
    constructor(options) { this.o = options; this.cache = new Map(); }
    // Only members of a plan-first turn; any other task never triggers a request.
    item(task, parent) {
      if (!task?.id || !task.parent_id || !parent?.plan_first || parent.id !== task.parent_id) return null;
      const key = `${task.id}:${task.status}:${task.phase || ""}:${parent.status}`;
      let entry = this.cache.get(task.parent_id);
      if (!entry || entry.key !== key && !entry.loading) entry = this.load(task, key);
      return entry.items ? entry.items.find(item => item?.task_id === task.id) || null : null;
    }
    load(task, key) {
      const root = task.parent_id, entry = { key, loading: true, items: this.cache.get(root)?.items || null };
      this.cache.set(root, entry);
      Promise.resolve().then(() => this.o.api(`/api/tasks/${encodeURIComponent(root)}/phase-timings?project_id=${encodeURIComponent(task.project_id || "")}`))
        .then(async response => { const data = response?.ok ? await response.json() : null; if (this.cache.get(root) !== entry) return; entry.items = data?.root_task_id === root && Array.isArray(data.items) ? data.items : entry.items || []; })
        .catch(() => { if (this.cache.get(root) === entry) entry.items ||= []; })
        .finally(() => { if (this.cache.get(root) !== entry) return; entry.loading = false; this.o.onChange?.(task.id); });
      return entry;
    }
    reset() { this.cache.clear(); }
  }
  window.BotsTeamPhaseTimings = Object.freeze({ PhaseTimings, render, phases, format, PHASES });
})();
