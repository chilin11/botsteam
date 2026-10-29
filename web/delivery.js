// On-demand persisted handoffs. A task list refresh never fetches every delivery.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  class Delivery {
    constructor(options) { this.o = options; this.cache = new Map(); this.scope = ""; }
    reset() { this.cache.clear(); this.scope = this.o.project()?.id || ""; }
    async show(container, task, latest = true) {
      const project = this.o.project();
      if (!project || !latest || !terminal(task.status)) { container.hidden = true; delete container.dataset.deliveryStamp; return; }
      const scope = project.id, cacheKey = `${scope}:${task.id}:${task.status}:${task.updated_at || ""}`, stamp = `${cacheKey}:${this.o.language()}`;
      if (this.scope !== scope) this.reset();
      if (container.dataset.deliveryStamp === stamp) return;
      container.dataset.deliveryStamp = stamp; container.hidden = false;
      container.replaceChildren(node("p", "delivery-note", this.text("读取交付…", "Loading delivery…")));
      try {
        if (!this.cache.has(cacheKey)) {
          const request = this.o.api(`/api/tasks/${encodeURIComponent(task.id)}`).then(async response => {
            const data = await response.json();
            if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
            if (data.id !== task.id || data.project_id !== scope) throw new Error("Delivery belongs to a different task or project");
            return data.handoff || null;
          });
          this.cache.set(cacheKey, request);
          if (this.cache.size > 64) this.cache.delete(this.cache.keys().next().value);
        }
        const handoff = await this.cache.get(cacheKey);
        if (this.o.project()?.id !== scope || container.dataset.deliveryStamp !== stamp) return;
        this.render(container, handoff, window.BotsTeamWorkspace.root(project) || "");
      } catch (error) {
        this.cache.delete(cacheKey);
        if (this.o.project()?.id !== scope || container.dataset.deliveryStamp !== stamp) return;
        const retry = node("button", "text-btn", this.text("重新读取交付", "Retry delivery")); retry.type = "button";
        retry.addEventListener("click", () => { delete container.dataset.deliveryStamp; this.show(container, task, latest); });
        container.replaceChildren(node("p", "delivery-note", error.message), retry);
      }
    }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    render(container, handoff, root) {
      container.replaceChildren();
      if (!handoff) { container.appendChild(node("p", "delivery-note", this.text("此任务尚无持久化交付。", "No persisted delivery is available for this task."))); return; }
      const observed = String(handoff.test_evidence || "").startsWith("Engine observed");
      const heading = node("h4", "delivery-title", this.text("交付", "Delivery") + ` · v${handoff.revision || 1}`);
      container.appendChild(heading);
      const files = [...new Set((handoff.changed_files || []).map(path => window.BotsTeamMessages.localPath(path, root)).filter(Boolean))];
      container.appendChild(node("p", "delivery-note", observed ? this.text("文件来自成功的写入工具记录；检查结论仍以成员报告为准。", "Files come from successful write tools; check results remain member-reported.") : this.text("以下为成员交接记录，未经过引擎独立验证。", "This handoff is member-reported and has not been independently verified.")));
      if (files.length) {
        const list = node("div", "delivery-files");
        for (const path of files) {
          const button = node("button", "delivery-file", path); button.type = "button"; button.title = path;
          button.addEventListener("click", () => this.o.open(path)); list.appendChild(button);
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
