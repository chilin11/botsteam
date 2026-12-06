// On-demand persisted handoffs. A task list refresh never fetches every delivery.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const { node } = window.BotsTeamDom;
  class Delivery {
    constructor(options) { this.o = options; this.cache = new Map(); this.values = new Map(); this.failed = new Set(); this.scope = ""; }
    reset() { this.cache.clear(); this.values.clear(); this.failed.clear(); this.scope = this.o.project()?.id || ""; }
    // A handoff commits atomically with its task's terminal state and never changes
    // afterwards, so the terminal status (not updated_at, which SSE and snapshots
    // report differently) identifies it: one request per settled task.
    key(scope, task) { return `${scope}:${task.id}:${task.status}`; }
    // One request per settled task, shared by peek() and show().
    fetch(scope, task) {
      const cacheKey = this.key(scope, task);
      if (!this.cache.has(cacheKey)) {
        const request = this.o.api(`/api/tasks/${encodeURIComponent(task.id)}`).then(async response => {
          const data = await response.json();
          if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
          if (data.id !== task.id || data.project_id !== scope) throw new Error("Delivery belongs to a different task or project");
          const handoff = data.handoff || null;
          if (this.scope === scope) { this.values.set(cacheKey, handoff); if (this.values.size > 256) this.values.delete(this.values.keys().next().value); }
          return handoff;
        });
        request.catch(() => { if (this.cache.get(cacheKey) === request) this.cache.delete(cacheKey); if (this.scope === scope) this.failed.add(cacheKey); });
        this.cache.set(cacheKey, request);
        if (this.cache.size > 256) this.cache.delete(this.cache.keys().next().value);
      }
      return this.cache.get(cacheKey);
    }
    // Synchronous read for compact views: undefined = not known yet, null = no handoff.
    // Only a settled task is read, once; onReady (if given) starts that read and
    // is called after it lands. Without onReady nothing is requested.
    peek(task, onReady) {
      const project = this.o.project();
      if (!project || !task || !terminal(task.status)) return undefined;
      if (this.scope !== project.id) this.reset();
      const cacheKey = this.key(project.id, task);
      if (this.values.has(cacheKey)) return this.values.get(cacheKey);
      if (onReady && !this.failed.has(cacheKey) && !this.cache.has(cacheKey)) this.fetch(project.id, task).then(() => { if (this.o.project()?.id === project.id) onReady(); }, () => {});
      return undefined;
    }
    async show(container, task, latest = true, options = {}) {
      const project = this.o.project();
      if (!project || !latest || !terminal(task.status)) { container.hidden = true; delete container.dataset.deliveryStamp; return; }
      const scope = project.id, cacheKey = this.key(scope, task), stamp = `${cacheKey}:${this.o.language()}`;
      if (this.scope !== scope) this.reset();
      if (container.dataset.deliveryStamp === stamp) return;
      container.dataset.deliveryStamp = stamp; container.hidden = false;
      container.replaceChildren(node("p", "delivery-note", this.text("读取交付…", "Loading delivery…")));
      try {
        this.failed.delete(cacheKey);
        const handoff = await this.fetch(scope, task);
        if (this.o.project()?.id !== scope || container.dataset.deliveryStamp !== stamp) return;
        (options.render || ((box, value, root) => this.render(box, value, root, task.id, scope)))(container, handoff, window.BotsTeamWorkspace.root(project) || "");
      } catch (error) {
        this.cache.delete(cacheKey);
        if (this.o.project()?.id !== scope || container.dataset.deliveryStamp !== stamp) return;
        const retry = node("button", "text-btn", this.text("重新读取交付", "Retry delivery")); retry.type = "button";
        retry.addEventListener("click", () => { delete container.dataset.deliveryStamp; this.show(container, task, latest, options); });
        container.replaceChildren(node("p", "delivery-note", error.message), retry);
      }
    }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    render(container, handoff, root, taskID, projectID) {
      container.replaceChildren();
      if (!handoff) { container.appendChild(node("p", "delivery-note", this.text("此任务尚无持久化交付。", "No persisted delivery is available for this task."))); return; }
      const observed = String(handoff.test_evidence || "").startsWith("Engine observed");
      const heading = node("h4", "delivery-title", this.text("交付", "Delivery") + ` · v${handoff.revision || 1}`);
      container.appendChild(heading);
      const normalize = window.BotsTeamTurnChanges?.receiptPath || window.BotsTeamMessages.localPath;
      const files = [...new Set((handoff.changed_files || []).map(path => normalize(path, root)).filter(Boolean))];
      container.appendChild(node("p", "delivery-note", observed ? this.text("文件来自成功的写入工具记录；检查结论仍以成员报告为准。", "Files come from successful write tools; check results remain member-reported.") : this.text("以下为成员交接记录，未经过引擎独立验证。", "This handoff is member-reported and has not been independently verified.")));
      if (files.length) {
        const list = node("div", "delivery-files");
        for (const path of files) {
          const button = node("button", "delivery-file", path); button.type = "button"; button.title = path;
          button.addEventListener("click", () => this.o.open(path, taskID, projectID)); list.appendChild(button);
        }
        container.appendChild(list);
      } else container.appendChild(node("p", "delivery-note", this.text("未记录 write/edit 文件。", "No write/edit files were recorded.")));
      if (String(handoff.test_evidence || "").includes("any file effects from shell are not tracked")) container.appendChild(node("p", "delivery-note", this.text("运行或尝试过终端命令，其文件影响未逐项追踪。", "Shell commands ran or were attempted; their file effects were not tracked per path.")));
      for (const [field, zh, en] of [["api_spec", "接口约定", "API contract"], ["unresolved_issues", "未解决事项", "Unresolved issues"]]) {
        if (!handoff[field]) continue;
        container.append(node("h4", "delivery-title", this.text(zh, en)), node("p", "delivery-content", String(handoff[field])));
      }
    }
  }
  window.BotsTeamDelivery = Delivery;
})();
