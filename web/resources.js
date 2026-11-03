// Live CPU/memory of running Bots (a tiny take on gugu's resource monitor).
// Polls GET /api/resources every 3 s only while a Bot runs and the window is
// visible, then replaces the running Bot's sidebar "Active" with "12% · 312M".
(function () {
  "use strict";
  const INTERVAL = 3000;
  const byBot = new Map();
  let fetcher = null, english = () => false, timer = 0, busy = false;

  function formatBytes(bytes) {
    const mb = bytes / (1024 * 1024);
    return mb >= 1024 ? `${(mb / 1024).toFixed(1)}G` : `${Math.max(1, Math.round(mb))}M`;
  }

  // Sums a Bot's concurrent Runs; CPU stays unknown until every Run has a rate.
  function aggregate(runs) {
    const out = new Map();
    for (const run of Array.isArray(runs) ? runs : []) {
      if (!run || typeof run.employee_id !== "string" || !run.employee_id) continue;
      const cur = out.get(run.employee_id) || { rss: 0, cpu: 0, cpuKnown: true, processes: 0, runs: 0 };
      cur.rss += Number(run.rss_bytes) || 0;
      cur.processes += Number(run.processes) || 0;
      cur.runs++;
      if (typeof run.cpu_percent === "number" && Number.isFinite(run.cpu_percent)) cur.cpu += run.cpu_percent; else cur.cpuKnown = false;
      out.set(run.employee_id, cur);
    }
    return out;
  }

  function label(id) {
    const r = byBot.get(id);
    if (!r) return null;
    const cpu = r.cpuKnown ? `${Math.round(r.cpu)}%` : "";
    const en = english();
    const title = en
      ? `CPU ${r.cpuKnown ? cpu : "measuring…"} · memory ${formatBytes(r.rss)}B · ${r.processes} process${r.processes === 1 ? "" : "es"} (local Pi process group; SSH remote commands not included)`
      : `CPU ${r.cpuKnown ? cpu : "测量中…"} · 内存 ${formatBytes(r.rss)}B · ${r.processes} 个进程（本机 Pi 进程组，不含 SSH 远端命令）`;
    return { text: cpu ? `${cpu} · ${formatBytes(r.rss)}` : formatBytes(r.rss), title };
  }

  function apply(el, id) {
    const l = label(id);
    if (!el || !l) return;
    el.textContent = l.text;
    el.title = l.title;
    el.classList.add("is-resource");
  }

  function render() {
    document.querySelectorAll(".sidebar-bot-item.is-running[data-bot-id]").forEach(item => apply(item.querySelector(".sidebar-bot-time"), item.dataset.botId));
  }

  function schedule(delay = INTERVAL) {
    if (!timer) timer = setTimeout(tick, delay);
  }

  async function tick() {
    timer = 0;
    if (busy || !fetcher) return schedule();
    if (document.hidden || !document.querySelector(".sidebar-bot-item.is-running")) { byBot.clear(); return schedule(); }
    busy = true;
    try {
      const res = await fetcher("/api/resources");
      if (res.ok) {
        const data = await res.json();
        byBot.clear();
        for (const [id, value] of aggregate(data.runs)) byBot.set(id, value);
        render();
      }
    } catch { /* observation only: keep the plain running label */ }
    finally { busy = false; schedule(); }
  }

  function start(fetchFn, isEnglish) {
    fetcher = fetchFn;
    if (typeof isEnglish === "function") english = isEnglish;
    document.addEventListener("visibilitychange", () => {
      if (!document.hidden && !busy) { clearTimeout(timer); timer = 0; schedule(0); }
    });
    schedule(0);
  }

  window.BotsTeamResources = { start, apply, aggregate, formatBytes };
})();
