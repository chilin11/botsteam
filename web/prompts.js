// Direct questions and existing approval-card text; no pending-item dashboard.
(function () {
  "use strict";
  const identity = q => q && JSON.stringify([q.project_id, q.task_id, q.run_id, q.id]);
  class QuestionDialog {
    constructor(dialog, source, options) {
      this.el = dialog; this.source = source; this.o = options; this.scope = options.scope();
      this.deferred = new Map(); // presentation only; the Inbox owns pending state and drafts
      this.title = dialog.querySelector("h2"); this.hint = dialog.querySelector("#question-dialog-hint");
      this.hideButton = dialog.querySelector("#btn-defer-question"); this.returnButton = document.getElementById("btn-return-question");
      this.hideButton.addEventListener("click", () => this.defer());
      dialog.addEventListener("cancel", event => { event.preventDefault(); this.defer(); });
      this.returnButton.addEventListener("click", () => {
        if (this.returnButton.hidden || this.scope !== this.o.scope()) return;
        for (const q of this.visible()) this.deferred.delete(q.id);
        this.refresh();
      });
      this.refresh();
    }
    visible() {
      return this.source.hidden ? [] : Array.from(this.source.children, card => this.o.pending(card.dataset.requestId)).filter(Boolean);
    }
    remember(questions) {
      for (const q of questions) this.deferred.set(q.id, {scope:this.scope, identity:identity(q)});
    }
    defer() {
      if (!this.el.open || this.scope !== this.o.scope()) return;
      this.remember(this.visible()); this.refresh();
      if (!this.returnButton.hidden) this.returnButton.focus({preventScroll:true});
    }
    close() {
      const wasOpen = this.el.open;
      if (wasOpen) this.el.close();
      // A manual reopen used a now-hidden trigger. Don't strand keyboard focus
      // on the body after settlement, or move it away from an active reply link.
      if (document.activeElement === this.returnButton || (wasOpen && document.activeElement === document.body)) {
        document.getElementById("chat-timeline").focus({preventScroll:true});
      }
      this.returnButton.hidden = true;
    }
    reset() { this.close(); this.deferred.clear(); this.scope = this.o.scope(); }
    refresh() {
      const scope = this.o.scope(), en = this.o.language() === "en";
      if (scope !== this.scope) { this.close(); this.scope = scope; }
      if (en !== this.english) {
        this.english = en; this.title.textContent = en ? "Question from your Bot" : "Bot 的问题";
        this.hideButton.textContent = en ? "View conversation" : "先收起，查看对话";
        this.hint.textContent = en ? "This won’t cancel the task. Read the reply or handle an approval, then return to answer." : "收起不会取消任务。你可以先查看原回复或处理授权，再回来回答。";
      }
      for (const [id, mark] of this.deferred) if (identity(this.o.pending(id)) !== mark.identity) this.deferred.delete(id);
      const questions = this.visible();
      if (!questions.length) { this.close(); return; }
      if (questions.some(q => this.deferred.get(q.id)?.scope === scope)) {
        // Concurrent arrivals join a deferred stack without stealing focus.
        // Once none of its identities are pending, a fresh stack opens normally.
        this.remember(questions);
        const n = questions.length, label = en ? (n === 1 ? "Return to question" : `Return to questions (${n})`) : (n === 1 ? "返回待答问题" : `返回待答问题（${n}）`);
        if (this.returnButton.textContent !== label) this.returnButton.textContent = label;
        this.returnButton.hidden = false;
        if (this.el.open) this.el.close();
        return;
      }
      if (!this.el.open) { this.el.showModal(); this.title.focus({preventScroll:true}); }
      else if (document.activeElement === document.body) this.title.focus({preventScroll:true}); // focused card removed
      this.returnButton.hidden = true;
    }
  }
  function describeApproval(ref, request, options) {
    const redact = value => window.BotsTeamActivity?.redact(value) ?? String(value || "");
    const resource = redact(request.resource), root = (options.root || "").replace(/\/$/, "");
    ref.title.textContent = options.capability;
    // Windows roots (C:\… or \\server\…) report "\" paths, compared case-insensitively.
    const windowsRoot = /^(?:[A-Za-z]:[\\/]|\\\\)/.test(root), winRoot = root.replace(/\\/g, "/").replace(/\/+$/, "");
    const under = windowsRoot ? resource.replace(/\\/g, "/").toLowerCase().startsWith(winRoot.toLowerCase() + "/")
      : resource.startsWith(root + "/");
    ref.resource.textContent = ["file_read", "file_write"].includes(request.capability) && root && under ? resource.slice((windowsRoot ? winRoot : root).length + 1) : resource;
    ref.resource.title = resource;
    ref.card.dataset.ownerName = options.name || request.employee_id; ref.card.dataset.employeeId = request.employee_id; ref.card.dataset.taskId = request.task_id;
    ref.attribution.textContent = [ref.card.dataset.ownerName, options.taskTitle].filter(Boolean).join(" · ");
    if (!ref.reason) { ref.reason = document.createElement("small"); ref.reason.className = "approval-reason"; ref.attribution.parentElement.appendChild(ref.reason); }
    ref.reason.textContent = redact(request.reason);
  }
  window.BotsTeamPrompts = Object.freeze({QuestionDialog, describeApproval});
})();
