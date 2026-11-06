// Durable Loop plans. Only Go schedules runs; this module reads status and sends
// single-shot user commands. It never posts tasks or creates conversations itself.
(function () {
  "use strict";
  const $ = id => document.getElementById(id);
  const el = (tag, cls, text) => { const node = document.createElement(tag); node.className = cls; if (text !== undefined) node.textContent = text; return node; };
  const pendingKey = "botsteam_pending_loops";
  const resumable = job => job.status === "paused" && !job.current_task_id && (job.mode === "interval" || job.runs < job.max_runs);
  const validJob = (job, scope, id) => job?.id === id && job.project_id === scope && !!job.conversation_id && Number.isInteger(job.revision) && ["active", "paused", "completed", "exhausted"].includes(job.status);

  class Manager {
    // options: api, project, language, employees, name, avatar, show/hide,
    // available(), viewConversation(job). show/hide reuse the app's focus trap.
    constructor(options) {
      this.o = options; this.scope = ""; this.generation = 0; this.sequence = 0;
      this.list = []; this.cards = new Map(); this.pending = new Map();
      this.visible = false; this.formOpen = false; this.busy = false; this.loading = false; this.fresh = false;
      this.message = ""; this.error = false; this.timer = null; this.resetting = false;
      try { for (const [scope, id] of JSON.parse(sessionStorage.getItem(pendingKey) || "[]")) if (typeof scope === "string" && typeof id === "string" && id.startsWith("loop-")) this.pending.set(scope, id); } catch { /* storage is optional */ }
      this.picker = new window.BotsTeamWorkflows.LoopPicker({...options, onChange: () => this.syncForm()});
      $("btn-close-loops").addEventListener("click", () => this.o.hide("loops-modal"));
      $("btn-refresh-loops").addEventListener("click", () => this.load());
      $("btn-create-loop").addEventListener("click", () => this.newPlan());
      for (const id of ["btn-close-loop", "btn-cancel-loop"]) $(id).addEventListener("click", () => this.o.hide("loop-task-modal"));
      $("loop-task-form").addEventListener("submit", event => { event.preventDefault(); this.submit(); });
      $("loop-task-schedule").addEventListener("change", () => this.syncForm());
      $("loop-task-stop-early").addEventListener("change", () => this.syncForm());
      $("btn-loop-refresh-workflows").addEventListener("click", () => this.picker.open());
      document.addEventListener("visibilitychange", () => {
        this.invalidateRead();
        if (!document.hidden && this.visible) this.load();
      });
    }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    runtime() { return this.text("App 必须保持运行；睡眠或退出时不执行。忙时不重叠、不补跑。失败或遇阻仍会暂停。沿用项目权限；结果由模型报告，并非独立验证。", "The App must stay running; nothing runs while asleep or closed. Busy runs never overlap or catch up. Failure or a blocker still pauses the plan. Project permissions apply; results are model-reported, not independently verified."); }
    uncertain() { return this.text("创建结果不确定，可能已保存。请刷新列表核对；确认前不能重复创建，系统不会自动重发。", "Creation is uncertain and may have succeeded. Refresh the list to verify; creation stays locked until confirmed. Nothing is automatically resent."); }
    persistPending() { try { sessionStorage.setItem(pendingKey, JSON.stringify([...this.pending])); } catch { /* keep the in-memory lock */ } }
    invalidateRead() { this.sequence++; clearTimeout(this.timer); this.timer = null; this.loading = false; }
    validScope(scope = this.scope, generation = this.generation) { return this.scope === scope && this.o.project()?.id === scope && this.generation === generation; }
    canClose(id) { return this.resetting || !(id === "loop-task-modal" && this.busy); }
    closed(id) {
      if (id === "loops-modal") { this.visible = false; this.invalidateRead(); }
      if (id === "loop-task-modal") {
        this.formOpen = false; this.picker.sequence++;
        if (!this.resetting && this.validScope()) this.open();
      }
    }
    reset() {
      this.resetting = true; this.generation++; this.invalidateRead();
      this.o.hide("loop-task-modal"); this.o.hide("loops-modal");
      this.resetting = false; this.visible = this.formOpen = false;
      this.scope = ""; this.list = []; this.cards.clear(); this.fresh = false; this.message = "";
      $("loops-list").replaceChildren();
    }
    open() {
      if (!this.o.available()) return;
      const scope = this.o.project()?.id;
      if (scope !== this.scope) { this.reset(); this.scope = scope; }
      this.visible = true; this.o.show("loops-modal"); this.localize(); this.render(); this.load();
    }
    localize() {
      $("loops-title").textContent = this.text("Loop 计划", "Loop plans");
      $("loops-scope").textContent = `${this.text("当前项目", "Current project")} · ${this.o.project()?.name || this.scope}`;
      $("loops-runtime").textContent = this.runtime();
      $("btn-create-loop").textContent = this.text("新建计划", "New plan");
      $("btn-refresh-loops").textContent = this.text("刷新列表", "Refresh list");
      $("loop-task-title").textContent = this.text("新建 Loop 计划", "New Loop plan");
      $("btn-start-loop").textContent = this.busy ? this.text("正在保存…", "Saving…") : this.text("保存并启动", "Save & start");
      if (this.formOpen) this.syncForm();
      if (this.visible) this.render();
    }
    schedule() {
      clearTimeout(this.timer);
      if (this.visible && !document.hidden && this.validScope()) this.timer = setTimeout(() => this.load(), 3000);
    }
    async read(scope) {
      const response = await this.o.api(`/api/loops?project_id=${encodeURIComponent(scope)}`);
      const data = await response.json();
      if (!response.ok || !Array.isArray(data)) throw new Error(data?.error || `HTTP ${response.status}`);
      return data.filter(job => job.project_id === scope);
    }
    reconcile(scope, list) {
      const id = this.pending.get(scope), found = id && list.find(job => validJob(job, scope, id));
      if (found) { this.pending.delete(scope); this.persistPending(); }
      return found;
    }
    async load() {
      if (!this.visible || document.hidden || this.busy || this.loading || !this.validScope()) return;
      const scope = this.scope, generation = this.generation, sequence = ++this.sequence;
      this.loading = true; this.render();
      try {
        const list = await this.read(scope);
        if (!this.validScope(scope, generation) || sequence !== this.sequence || this.busy || !this.visible || document.hidden) return;
        this.list = list; this.fresh = true;
        if (this.reconcile(scope, list)) { this.message = this.text("已确认计划已保存。", "Plan confirmed saved."); this.error = false; }
        else if (this.readFailed) { this.message = ""; this.error = false; }
        this.readFailed = false;
      } catch (error) {
        if (this.validScope(scope, generation) && sequence === this.sequence) { this.fresh = false; this.readFailed = true; this.message = this.text("刷新失败，保留上次记录：", "Refresh failed; previous records kept: ") + error.message; this.error = true; }
      } finally {
        if (this.validScope(scope, generation) && sequence === this.sequence) { this.loading = false; this.render(); this.schedule(); }
      }
    }
    render() {
      const locked = this.busy || this.pending.has(this.scope);
      $("btn-create-loop").disabled = locked;
      $("btn-refresh-loops").disabled = this.busy || this.loading;
      $("loops-list").setAttribute("aria-busy", String(this.loading || this.busy));
      const feedback = $("loops-feedback");
      feedback.textContent = this.pending.has(this.scope) ? this.uncertain() : this.busy ? this.text("正在保存…", "Saving…") : this.loading ? this.text("正在刷新…", "Refreshing…") : this.message;
      feedback.classList.toggle("is-error", this.error || this.pending.has(this.scope));
      feedback.setAttribute("role", this.error || this.pending.has(this.scope) ? "alert" : "status");
      const host = $("loops-list"), ids = new Set(this.list.map(job => job.id));
      for (const [id, card] of this.cards) if (!ids.has(id)) { card.node.remove(); this.cards.delete(id); }
      if (!this.list.length) {
        host.replaceChildren(el("p", "empty-state", this.loading ? this.text("正在载入计划…", "Loading plans…") : !this.fresh ? this.text("列表尚未确认，请刷新重试。", "List not confirmed yet. Refresh to retry.") : this.text("还没有 Loop 计划。新建一个按次数或定时重复的计划。", "No Loop plans yet. Create a plan that repeats by count or on an interval.")));
        return;
      }
      if (!this.cards.size) host.replaceChildren();
      this.list.forEach((job, index) => {
        const signature = JSON.stringify([job, this.busy, this.fresh, this.o.language()]);
        let card = this.cards.get(job.id);
        if (card?.signature === signature) return;
        if (!card) { card = {node: el("article", "loop-job is-new")}; card.node.setAttribute("role", "listitem"); card.node.style.setProperty("--loop-delay", `${Math.min(index, 5) * 24}ms`); this.cards.set(job.id, card); host.appendChild(card.node); }
        else card.node.classList.remove("is-new");
        const focus = card.node.contains(document.activeElement) ? document.activeElement.dataset.action : "";
        const expanded = card.node.querySelector("details")?.open;
        card.signature = signature; this.renderJob(card.node, job);
        if (expanded) card.node.querySelector("details").open = true;
        if (focus) card.node.querySelector(`[data-action="${focus}"]`)?.focus();
      });
    }
    renderJob(node, job) {
      const running = !!job.current_task_id;
      const status = job.status === "active" ? running ? this.text("正在执行", "Running") : this.text("等待", "Waiting") : ({paused:this.text("暂停", "Paused"), completed:this.text("完成", "Completed"), exhausted:this.text("次数已用完", "Runs exhausted")}[job.status] || job.status);
      const head = el("div", "loop-job-head"), badge = el("span", "loop-job-status", status); badge.dataset.status = job.status;
      head.append(el("h3", "", job.title || job.goal), badge);
      const info = el("dl", "loop-job-info");
      const next = job.next_run_at && !job.next_run_at.startsWith("0001") ? new Date(job.next_run_at) : null;
      const time = job.status === "active" && next && !Number.isNaN(next.getTime()) ? next.toLocaleString(this.o.language() === "en" ? "en" : "zh-CN") : "—";
      const worker = this.o.employees().find(emp => emp.id === job.employee_id);
      const runs = job.mode === "interval" ? this.text(`已运行 ${job.runs} 次`, `${job.runs} runs so far`) : this.text(`运行 ${job.runs}/${job.max_runs}`, `Run ${job.runs}/${job.max_runs}`);
      for (const [label, value] of [
        [this.text("进度", "Progress"), runs],
        [this.text("重复方式", "Repeat"), job.mode === "interval" ? this.text(`每 ${job.interval_seconds / 60} 分钟 · 直到手动停止`, `Every ${job.interval_seconds / 60} min · until stopped manually`) : job.criteria?.trim() ? this.text("按次数 · 达标可提前结束", "By count · can finish early") : this.text("按次数 · 跑满设定次数", "By count · run all scheduled runs")],
        [this.text("执行者", "Runs with"), job.workflow_id ? `${this.text("工作流", "Workflow")} · ${job.workflow?.name || job.workflow_id}` : worker ? this.o.name(worker) : job.employee_id],
        [this.text("下一次（本地时间）", "Next run (local time)"), time]
      ]) { const group = el("div", ""); group.append(el("dt", "", label), el("dd", "", value)); info.appendChild(group); }
      const detail = el("details", "loop-job-details");
      const criteria = job.criteria?.trim();
      const summary = el("summary", "", criteria ? job.mode === "interval" ? this.text("任务说明与本轮完成条件", "Task details & per-run completion condition") : this.text("任务说明与停止条件", "Task details & stop condition") : this.text("任务说明", "Task details")); summary.tabIndex = 0; summary.dataset.action = "details";
      detail.appendChild(summary);
      if (job.goal?.trim()) detail.appendChild(el("p", "", job.goal));
      if (criteria) detail.append(el("h4", "", job.mode === "interval" ? this.text("本轮完成条件", "Per-run completion condition") : this.text("停止条件", "Stop condition")), el("p", "", job.criteria));
      const actions = el("div", "loop-job-actions");
      const button = (key, label, action, disabled) => { const b = el("button", "grok-btn grok-btn-subtle", label); b.type = "button"; b.dataset.action = key; b.disabled = disabled; b.addEventListener("click", action); actions.appendChild(b); return b; };
      button("view", this.text("查看专属会话", "View conversation"), () => { if (this.validScope() && this.o.viewConversation(job) !== false) this.o.hide("loops-modal"); }, this.busy || !job.conversation_id);
      if (job.status === "active") button("stop", this.text("停止", "Stop"), () => this.control(job.id, false), this.busy || !this.fresh).title = this.text("先暂停未来运行，再停止当前整个会话", "Pause future runs, then stop the entire current conversation");
      if (job.status === "paused") button("resume", this.text("恢复", "Resume"), () => this.control(job.id, true), this.busy || !this.fresh || !resumable(job)).title = running ? this.text("等待当前会话停止后才能恢复", "Wait for the current conversation to stop") : job.mode === "interval" ? this.text("恢复后再等待一个间隔，不立即运行", "Wait one full interval after resuming; no immediate run") : this.text("继续剩余次数", "Continue remaining runs");
      node.replaceChildren(head, info);
      if (job.last_error) node.appendChild(el("p", "loop-job-error", job.last_error));
      if (job.status === "paused" && running) node.appendChild(el("p", "field-hint", this.text("未来运行已暂停，当前会话正在停止。", "Future runs paused; the current conversation is stopping.")));
      node.append(detail, actions);
    }
    newPlan() {
      if (this.busy || this.pending.has(this.scope) || !this.validScope() || !this.o.available()) return;
      this.o.hide("loops-modal"); this.formOpen = true;
      $("loop-task-goal").value = ""; $("loop-task-workflow-goal").value = ""; $("loop-task-criteria").value = "";
      $("loop-task-stop-early").checked = false; $("loop-task-advanced").open = false;
      $("loop-task-rounds").value = "3"; $("loop-task-minutes").value = "5"; $("loop-task-schedule").value = "count";
      $("loop-task-error").textContent = "";
      const select = $("loop-task-bot"), placeholder = el("option", "", this.text("选择一个 Bot", "Choose one Bot")); placeholder.value = ""; select.replaceChildren(placeholder);
      for (const employee of this.o.employees()) { const option = el("option", "", this.o.name(employee)); option.value = employee.id; select.appendChild(option); }
      select.value = ""; this.picker.open(); this.localize(); this.syncForm(); this.o.show("loop-task-modal");
    }
    syncForm() {
      if (!this.formOpen) return;
      const locked = this.busy || this.pending.has(this.scope), interval = $("loop-task-schedule").value === "interval", workflow = this.picker.mode === "workflow";
      const early = !interval && $("loop-task-stop-early").checked;
      $("loop-task-form").setAttribute("aria-busy", String(this.busy));
      $("loop-task-form").querySelectorAll("input, textarea, select, button").forEach(field => { field.disabled = locked; });
      // An uncertain creation can be closed, but reopening never removes its lock.
      $("btn-close-loop").disabled = $("btn-cancel-loop").disabled = this.busy;
      for (const [id, on] of [["loop-task-rounds", !interval], ["loop-task-minutes", interval], ["loop-task-bot", !workflow], ["loop-task-workflow", workflow], ["loop-task-goal", !workflow], ["loop-task-criteria", early]]) { $(id).required = on && !locked; $(id).disabled = locked || !on; }
      $("loop-task-workflow-goal").required = false; $("loop-task-workflow-goal").disabled = locked || !workflow;
      $("loop-task-stop-early").disabled = locked || interval;
      $("loop-task-count-group").hidden = interval; $("loop-task-interval-group").hidden = !interval;
      $("loop-task-goal-group").hidden = workflow; $("loop-task-workflow-goal-group").hidden = !workflow;
      $("loop-task-advanced").hidden = interval && !workflow;
      $("loop-task-stop-early-group").hidden = interval; $("loop-task-criteria-group").hidden = !early;
      $("loop-task-goal-label").textContent = this.text("每轮执行什么", "Task for each run");
      $("loop-task-rounds-label").textContent = this.text("运行次数", "Runs");
      $("loop-task-advanced-label").textContent = this.text("高级设置（可选）", "Advanced settings (optional)");
      $("loop-task-workflow-goal-label").textContent = this.text("补充说明（可选）", "Additional instructions (optional)");
      $("loop-task-stop-early-label").textContent = this.text("满足条件后提前结束", "Stop early when a condition is met");
      $("loop-task-criteria-label").textContent = this.text("停止条件", "Stop condition");
      $("loop-task-schedule-hint").textContent = interval ? this.text("至少 1 分钟。第一轮在首个间隔后执行；每次成功只结束本轮，计划一直按间隔执行，直到你手动停止。恢复后也等待一个间隔。", "At least 1 minute. The first run waits one interval. Each success ends only that run; the plan keeps running on the interval until you stop it manually. Resuming also waits a full interval.") : early ? this.text("填写正整数，无固定次数上限。满足停止条件可提前结束，否则跑满设定次数。", "Enter a positive integer; there is no fixed run cap. The plan can finish early when its stop condition is met; otherwise it runs all scheduled runs.") : this.text("填写正整数，无固定次数上限。默认跑满设定次数；可在高级设置中启用达标提前结束。", "Enter a positive integer; there is no fixed run cap. By default, the plan runs all scheduled runs. Enable an optional stop condition in advanced settings to finish early.");
      $("loop-task-runtime").textContent = this.runtime();
      $("btn-start-loop").textContent = this.busy ? this.text("正在保存…", "Saving…") : this.text("保存并启动", "Save & start");
      $("btn-start-loop").disabled = locked || (workflow && (this.picker.loading || !!this.picker.loadError || !this.picker.list.length));
      $("btn-loop-refresh-workflows").disabled = locked || this.picker.loading;
      if (this.pending.has(this.scope) && !this.busy) $("loop-task-error").textContent = this.uncertain();
    }
    body() {
      const mode = $("loop-task-schedule").value, workflow = this.picker.mode === "workflow";
      // Read only the active mode's fields; hidden Bot/criteria drafts stay local.
      const goal = $(workflow ? "loop-task-workflow-goal" : "loop-task-goal").value.trim();
      const early = mode === "count" && $("loop-task-stop-early").checked;
      const criteria = early ? $("loop-task-criteria").value.trim() : "";
      const count = Number($("loop-task-rounds").value), minutes = Number($("loop-task-minutes").value);
      if (!workflow && !goal) throw new Error(this.text("请填写每轮执行的任务。", "Enter a task for each run."));
      if (early && (!criteria || new TextEncoder().encode(criteria).length > 4096)) throw new Error(this.text("请填写停止条件（最多 4096 字节），或关闭提前结束。", "Enter a stop condition (up to 4096 bytes), or turn off early stopping."));
      if (!["count", "interval"].includes(mode) || !(mode === "count" ? Number.isSafeInteger(count) && count > 0 : Number.isSafeInteger(minutes * 60) && Number.isInteger(minutes) && minutes >= 1)) throw new Error(this.text("次数须为正整数；定时间隔须为至少 1 分钟的整数。", "Runs must be a positive integer; the interval must be a whole number of minutes, at least 1."));
      const body = {project_id: this.scope, title: goal.slice(0, 80), goal, criteria, mode, max_runs: mode === "count" ? count : 0, interval_seconds: mode === "interval" ? minutes * 60 : 0};
      if (workflow) {
        const flow = this.picker.list.find(item => item.id === $("loop-task-workflow").value);
        if (this.picker.loading || this.picker.loadError || !flow || !this.picker.leader()) throw new Error(this.text("请选择已保存工作流，并为项目配置 Leader。", "Choose a saved workflow and configure this project's Leader."));
        body.workflow_id = flow.id;
      } else {
        const bot = $("loop-task-bot").value;
        if (!this.o.employees().some(employee => employee.id === bot)) throw new Error(this.text("请选择一个 Bot。", "Choose a Bot."));
        body.assigned_employee_id = bot;
      }
      return body;
    }
    async submit() {
      if (this.busy || !this.formOpen || this.pending.has(this.scope) || !this.validScope() || !this.o.available()) return;
      let body;
      try { body = {...this.body(), request_id: crypto.randomUUID ? crypto.randomUUID() : ([1e7] + -1e3 + -4e3 + -8e3 + -1e11).replace(/[018]/g, c => (c ^ crypto.getRandomValues(new Uint8Array(1))[0] & 15 >> c / 4).toString(16))}; } catch (error) { $("loop-task-error").textContent = error.message; return; }
      const scope = this.scope, generation = this.generation, id = `loop-${body.request_id}`;
      this.pending.set(scope, id); this.persistPending(); this.busy = true; this.invalidateRead(); this.syncForm();
      let created, definite = false, problem = "";
      try {
        const response = await this.o.api("/api/loops", {method: "POST", body});
        definite = !response.ok && response.status >= 400 && response.status < 500 && ![408, 409, 425, 429].includes(response.status);
        const data = await response.json();
        if (!response.ok) throw new Error(data?.error || `HTTP ${response.status}`);
        if (!validJob(data, scope, id)) throw new Error("Invalid Loop receipt");
        created = data;
      } catch (error) {
        problem = error.message;
        if (!definite) { // Read by the derived ID. Never replay an uncertain POST.
          try { created = (await this.read(scope)).find(job => validJob(job, scope, id)); } catch { /* retain the uncertainty lock */ }
        }
      } finally {
        if (created || definite) { this.pending.delete(scope); this.persistPending(); }
        this.busy = false;
        if (this.validScope(scope, generation)) {
          if (created) { this.message = this.text("计划已保存。查看专属会话可跟进每次运行。", "Plan saved. View its dedicated conversation to follow each run."); this.error = false; this.o.hide("loop-task-modal"); }
          else { $("loop-task-error").textContent = definite ? problem : this.uncertain(); this.syncForm(); }
          if (this.visible) this.load();
        } else if (this.visible) { this.render(); this.load(); }
      }
    }
    async control(id, active) {
      const job = this.list.find(item => item.id === id);
      if (!job || this.busy || !this.fresh || !this.validScope() || (active ? !resumable(job) : job.status !== "active")) return;
      const scope = this.scope, generation = this.generation;
      this.busy = true; this.invalidateRead(); this.render();
      try {
        const response = await this.o.api(`/api/loops/${encodeURIComponent(id)}`, {method: "POST", body: {revision: job.revision, active}});
        const data = await response.json();
        if (!response.ok) throw Object.assign(new Error(data?.error || `HTTP ${response.status}`), {status: response.status});
        if (!validJob(data, scope, id)) throw new Error("Invalid Loop receipt");
        if (this.validScope(scope, generation)) {
          this.list = this.list.map(item => item.id === id ? data : item);
          this.message = active ? this.text("已恢复；定时计划将在一个间隔后运行。", "Resumed; interval plans wait one full interval.") : this.text("未来运行已暂停，当前整个会话已请求停止。", "Future runs paused; the entire current conversation was requested to stop."); this.error = false;
        }
      } catch (error) {
        if (this.validScope(scope, generation)) {
          this.fresh = false; this.error = true;
          this.message = error.status === 409 ? this.text("计划已变化，正在刷新；不会自动重试操作。", "Plan changed. Refreshing; the action will not be retried.") : this.text("操作结果未确认，请核对刷新后的状态；不会自动重发：", "Action unconfirmed. Check the refreshed status; nothing is resent: ") + error.message;
        }
      } finally {
        this.busy = false;
        if (this.visible) { this.render(); await this.load(); }
      }
    }
  }
  window.BotsTeamLoops = Object.freeze({Manager, resumable});
})();
