// Background command jobs on Bash activity rows. A job receipt is not a command
// verdict: "running" never shows success, and only Go-observed states are shown.
// notifyOnExit ("let the Bot continue after exit") has no toggle here: the server
// rejects enabling it until a verified provider adapter exists (422), so the UI
// must not offer a switch that cannot work.
(function () {
  "use strict";
  let api = null;
  const jobs = new Map(); // job ID -> {taskID, state, exitCode, reason, output, truncated, busy, error, listeners, timer}
  const POLL_MS = 3000, ID = /^[A-Za-z0-9_.:-]{1,128}$/;
  const node = (tag, cls, text) => { const el = document.createElement(tag); if (cls) el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  function attach(options) { api = options?.api || null; }
  // Only a Go-managed Bash call that returned before its process ended carries a job.
  function receipt(call) {
    if (!call || call.name !== "bash" || !call.ended || typeof call.summary !== "string" || call.summary[0] !== "{") return null;
    let data;
    try { data = JSON.parse(call.summary); } catch { return null; }
    if (!data || data.background !== true || typeof data.job_id !== "string" || !ID.test(data.job_id) || typeof data.state !== "string" || !call.taskID) return null;
    return data;
  }
  function job(call) {
    const data = receipt(call);
    if (!data) return null;
    let item = jobs.get(data.job_id);
    if (!item) { item = { id: data.job_id, taskID: call.taskID, state: data.state, exitCode: Number.isInteger(data.exit_code) ? data.exit_code : null, reason: "", output: "", truncated: !!data.truncated, listeners: new Set() }; jobs.set(item.id, item); }
    return item;
  }
  function label(item, en) {
    const t = (zh, eng) => en ? eng : zh;
    switch (item.state) {
      case "running": return t("已转入后台 · 运行中", "Moved to background · running");
      case "exited": return item.exitCode === 0 ? t("✓ 已结束 · 退出码 0", "✓ Finished · exit 0") : item.exitCode === null ? t("已结束 · 退出码未知", "Finished · exit code unknown") : t(`✗ 退出码 ${item.exitCode}`, `✗ Exit ${item.exitCode}`);
      case "failed": return t("✗ 启动或运行失败", "✗ Failed");
      case "stopped": return t("已停止", "Stopped");
      default: return t("状态未知，可查看最后输出", "Status unknown; see the last output");
    }
  }
  const failed = item => item.state === "failed" || item.state === "exited" && item.exitCode !== 0 && item.exitCode !== null;
  function adjust(view, call, en) {
    const item = job(call);
    if (!item) return;
    view.outcome = label(item, en); view.active = item.state === "running"; view.error = failed(item); view.quietOutcome = false;
  }
  function apply(item, data) {
    if (!data || data.job_id !== item.id || typeof data.state !== "string") return false;
    const before = JSON.stringify([item.state, item.exitCode, item.output, item.truncated]);
    item.state = data.state; item.exitCode = Number.isInteger(data.exit_code) ? data.exit_code : null; item.reason = typeof data.reason === "string" ? data.reason.slice(0, 128) : "";
    item.output = typeof data.output === "string" ? data.output : item.output; item.truncated = !!data.truncated;
    return before !== JSON.stringify([item.state, item.exitCode, item.output, item.truncated]);
  }
  const notify = item => { for (const fn of [...item.listeners]) fn(); };
  async function request(item, path = "", init) {
    if (!api) throw new Error("unavailable");
    const response = await api(`/api/tasks/${encodeURIComponent(item.taskID)}/command-jobs/${encodeURIComponent(item.id)}${path}`, init);
    const data = await response.json().catch(() => ({}));
    if (!response.ok) throw Object.assign(new Error(data.code || data.error || `HTTP ${response.status}`), { code: data.code });
    return data;
  }
  // Observe while visible and running; a read never stops or restarts the job.
  // A row that left the page unsubscribes; rendering it again resumes polling.
  const visible = item => { for (const fn of [...item.listeners]) if (typeof fn.alive === "function" && !fn.alive()) item.listeners.delete(fn); return item.listeners.size > 0; };
  function poll(item) {
    if (item.timer || item.state !== "running" || !api) return;
    item.timer = setTimeout(async () => {
      item.timer = null;
      if (!visible(item)) return;
      try { if (apply(item, await request(item))) notify(item); }
      catch (error) {
        // The server no longer knows this job: stop observing instead of polling forever.
        if (error.code === "job_not_found") { item.state = "unknown"; notify(item); return; }
        /* otherwise keep the last observed state; try again later */
      }
      poll(item);
    }, POLL_MS);
  }
  async function stop(item, en) {
    if (item.busy || item.state !== "running") return;
    item.busy = true; item.error = ""; notify(item);
    try { apply(item, await request(item, "/stop", { method: "POST", body: {} })); }
    catch (error) { item.error = error.code === "cleanup_unconfirmed" ? (en ? "Stop requested, but cleanup is unconfirmed." : "已请求停止，但未确认进程已清理。") : `${en ? "Couldn't stop: " : "无法停止："}${error.message}`; }
    finally { item.busy = false; notify(item); }
  }
  // Appends the job state, Stop and the last bounded output to a rendered row.
  function decorate(next, call, options, rerender, alive) {
    const item = job(call);
    if (!item) return;
    const en = !!options.english, box = node("div", "command-job");
    box.dataset.state = item.state;
    const status = node("span", "command-job-status", label(item, en)); status.setAttribute("role", "status");
    box.appendChild(status);
    if (item.state === "running") {
      const button = node("button", "text-btn", item.busy ? (en ? "Stopping…" : "正在停止…") : (en ? "Stop" : "停止"));
      button.type = "button"; button.disabled = !!item.busy || !api; button.setAttribute("aria-busy", String(!!item.busy));
      button.title = en ? "Stop this background command (it is not restarted or replayed)" : "停止这个后台命令（不会重启或重放）";
      button.addEventListener("click", () => stop(item, en));
      box.appendChild(button);
    }
    if (item.error) { const error = node("span", "command-job-error", item.error); error.setAttribute("role", "alert"); box.appendChild(error); }
    if (item.state !== "running" && item.output) {
      box.appendChild(node("pre", "activity-output command-job-output", item.output));
      if (item.truncated) box.appendChild(node("p", "activity-preview-note", en ? "This record kept only part of the output." : "此记录仅保留了部分输出。"));
    }
    next.appendChild(box);
    item.listeners.clear(); // the current row is the only subscriber
    if (typeof alive === "function") rerender.alive = alive;
    item.listeners.add(rerender);
    poll(item);
  }
  window.BotsTeamCommandJobs = Object.freeze({ attach, receipt, adjust, decorate, label, jobs });
})();
