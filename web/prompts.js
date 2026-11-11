// Direct questions and existing approval-card text; no pending-item dashboard.
(function () {
  "use strict";
  class QuestionDialog {
    constructor(dialog, source, options) {
      this.el = dialog; this.source = source; this.o = options; this.scope = options.scope();
      this.title = dialog.querySelector("h2");
      // Only the original card can answer/cancel the actual question. Escape
      // must not silently abandon it or hide it behind another entry point.
      dialog.addEventListener("cancel", event => event.preventDefault());
      this.refresh();
    }
    reset() { this.scope = this.o.scope(); if (this.el.open) this.el.close(); }
    refresh() {
      if (this.scope !== this.o.scope()) this.reset();
      this.title.textContent = this.o.language() === "en" ? "Question from your Bot" : "Bot 的问题";
      if (this.source.hidden) { if (this.el.open) this.el.close(); return; }
      if (!this.el.open) { this.el.showModal(); this.title.focus({preventScroll:true}); }
    }
  }
  function describeApproval(ref, request, options) {
    const redact = value => window.BotsTeamActivity?.redact(value) ?? String(value || "");
    const resource = redact(request.resource), root = (options.root || "").replace(/\/$/, "");
    ref.title.textContent = options.capability;
    ref.resource.textContent = ["file_read", "file_write"].includes(request.capability) && root && resource.startsWith(root + "/") ? resource.slice(root.length + 1) : resource;
    ref.resource.title = resource;
    ref.card.dataset.ownerName = options.name || request.employee_id; ref.card.dataset.employeeId = request.employee_id; ref.card.dataset.taskId = request.task_id;
    ref.attribution.textContent = [ref.card.dataset.ownerName, options.taskTitle].filter(Boolean).join(" · ");
    if (!ref.reason) { ref.reason = document.createElement("small"); ref.reason.className = "approval-reason"; ref.attribution.parentElement.appendChild(ref.reason); }
    ref.reason.textContent = redact(request.reason);
  }
  window.BotsTeamPrompts = Object.freeze({QuestionDialog, describeApproval});
})();
