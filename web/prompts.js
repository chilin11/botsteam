// Direct questions and existing approval-card text; no pending-item dashboard.
(function () {
  "use strict";
  const identity = q => q && JSON.stringify([q.project_id, q.task_id, q.run_id, q.id]);
  // A question waits while the user is typing (composing, or a key within this window),
  // at most once per stack and for at most HOLD_MAX_MS.
  const TYPING_MS = 1500, HOLD_MAX_MS = 3000;
  const later = (fn, ms) => typeof setTimeout === "function" ? setTimeout(fn, ms) : null;
  const cancel = timer => { if (timer && typeof clearTimeout === "function") clearTimeout(timer); };
  const textEntry = el => !!el && (el.tagName === "TEXTAREA" || (el.tagName === "INPUT" && !/^(button|checkbox|radio|submit|reset|file|range|color|image|hidden)$/i.test(el.type || "")) || el.isContentEditable === true);
  class QuestionDialog {
    constructor(dialog, source, options) {
      this.el = dialog; this.source = source; this.o = options; this.scope = options.scope();
      this.deferred = new Map(); // presentation only; the Inbox owns pending state and drafts
      this.docked = new Map(); // shown inline beside approvals; never turned into a modal afterwards
      this.hold = null; this.typing = {at: -Infinity, composing: false};
      this.home = {parent: source.parentNode, next: source.nextSibling};
      this.now = options.now || (() => Date.now());
      this.title = dialog.querySelector("h2"); this.hint = dialog.querySelector("#question-dialog-hint");
      this.hideButton = dialog.querySelector("#btn-defer-question"); this.returnButton = document.getElementById("btn-return-question");
      this.hideButton.addEventListener("click", () => this.defer());
      dialog.addEventListener("cancel", event => { event.preventDefault(); this.defer(); });
      this.returnButton.addEventListener("click", () => {
        if (this.returnButton.hidden || this.scope !== this.o.scope()) return;
        if (this.hold) this.hold.release = true;
        for (const q of this.visible()) this.deferred.delete(q.id);
        this.refresh();
      });
      const typed = event => { if (this.typingIn(event.target)) this.typing.at = this.now(); };
      document.addEventListener?.("keydown", typed, true);
      document.addEventListener?.("compositionstart", event => { if (this.typingIn(event.target)) { this.typing.composing = true; this.typing.at = this.now(); } }, true);
      document.addEventListener?.("compositionend", () => { this.typing.composing = false; this.typing.at = this.now(); if (this.hold) this.refresh(); }, true);
      this.refresh();
    }
    typingIn(el) { return textEntry(el) && !this.el.contains?.(el) && !this.source.contains?.(el); }
    typingNow() { return this.typingIn(document.activeElement) && (this.typing.composing || this.now() - this.typing.at < TYPING_MS); }
    visible() {
      return this.source.hidden ? [] : Array.from(this.source.children, card => this.o.pending(card.dataset.requestId)).filter(Boolean);
    }
    remember(questions) {
      for (const q of questions) this.deferred.set(q.id, {scope:this.scope, identity:identity(q)});
    }
    defer() {
      if (!this.el.open || this.scope !== this.o.scope()) return;
      const opener = this.opener;
      this.remember(this.visible()); this.refresh();
      // Escape / "View conversation" hands focus back to where the user was typing.
      if (this.typingIn(opener) && opener.isConnected !== false && !opener.disabled) opener.focus({preventScroll:true});
      else if (!this.returnButton.hidden) this.returnButton.focus({preventScroll:true});
    }
    // Inline (non-modal) beside the composer, or back inside the dialog.
    dock(on) {
      const host = on ? this.o.dock?.() : {parent: this.home.parent, before: this.home.next?.parentNode === this.home.parent ? this.home.next : null};
      if (!host?.parent || (this.source.parentNode === host.parent && (!on || this.source.nextSibling === (host.before || null)))) return;
      const active = document.activeElement, inside = this.source.contains?.(active) ? active : null;
      host.parent.insertBefore(this.source, host.before || null);
      this.source.classList?.toggle("is-docked", on);
      if (inside && document.activeElement !== inside) inside.focus({preventScroll:true});
    }
    clearHold() { cancel(this.hold?.timer); this.hold = null; }
    close() {
      const wasOpen = this.el.open, opener = this.opener;
      this.clearHold();
      if (wasOpen) this.el.close();
      // A manual reopen used a now-hidden trigger. Don't strand keyboard focus
      // on the body after settlement, or move it away from an active reply link.
      if (document.activeElement === this.returnButton || (wasOpen && document.activeElement === document.body)) {
        if (this.typingIn(opener) && opener.isConnected !== false && !opener.disabled) opener.focus({preventScroll:true});
        else document.getElementById("chat-timeline").focus({preventScroll:true});
      }
      this.returnButton.hidden = true;
    }
    reset() { this.close(); this.deferred.clear(); this.docked.clear(); this.dock(false); this.scope = this.o.scope(); }
    showReturn(n, en) {
      const label = en ? (n === 1 ? "Return to question" : `Return to questions (${n})`) : (n === 1 ? "返回待答问题" : `返回待答问题（${n}）`);
      if (this.returnButton.textContent !== label) this.returnButton.textContent = label;
      this.returnButton.hidden = false;
    }
    refresh() {
      const scope = this.o.scope(), en = this.o.language() === "en";
      if (scope !== this.scope) { this.close(); this.docked.clear(); this.dock(false); this.scope = scope; }
      if (en !== this.english) {
        this.english = en; this.title.textContent = en ? "Question from your Bot" : "Bot 的问题";
        this.hideButton.textContent = en ? "View conversation" : "先收起，查看对话";
        this.hint.textContent = en ? "This won’t cancel the task. Read the reply or handle an approval, then return to answer." : "收起不会取消任务。你可以先查看原回复或处理授权，再回来回答。";
      }
      for (const [id, mark] of this.deferred) if (identity(this.o.pending(id)) !== mark.identity) this.deferred.delete(id);
      for (const [id, mark] of this.docked) if (identity(this.o.pending(id)) !== mark) this.docked.delete(id);
      const questions = this.visible();
      if (!questions.length) { this.close(); return; }
      if (questions.some(q => this.deferred.get(q.id)?.scope === scope)) {
        // Concurrent arrivals join a deferred stack without stealing focus.
        // Once none of its identities are pending, a fresh stack opens normally.
        this.remember(questions); this.clearHold();
        this.showReturn(questions.length, en);
        if (this.el.open) this.el.close();
        return;
      }
      // A pending approval must stay one click away: questions sit inline above
      // the composer instead of a modal that would cover the approval card.
      if ((this.o.approvals?.() || questions.some(q => this.docked.has(q.id))) && this.o.dock?.()) {
        for (const q of questions) this.docked.set(q.id, identity(q));
        this.clearHold();
        // Closing the dialog restores focus to its opener; an answer being typed stays focused.
        const active = document.activeElement, inside = this.source.contains?.(active) ? active : null;
        if (this.el.open) this.el.close();
        this.dock(true); this.returnButton.hidden = true;
        if (inside && inside.isConnected !== false && document.activeElement !== inside) inside.focus({preventScroll:true});
        return;
      }
      if (!this.el.open) {
        // Typing in the composer (or composing with an IME): wait until the user
        // pauses, once and for at most HOLD_MAX_MS; the return button shows the count.
        this.dock(false); // a closed dialog shows nothing while the question waits for a pause
        if (!this.hold && this.typingNow()) this.hold = {since: this.now(), timer: null};
        if (this.hold && !this.hold.release && this.typingIn(document.activeElement)) {
          const now = this.now(), idle = now - this.typing.at >= TYPING_MS, capped = now - this.hold.since >= HOLD_MAX_MS;
          // An IME composition is never cut: past the cap the dialog opens at compositionend.
          if (this.typing.composing || (!idle && !capped)) {
            this.showReturn(questions.length, en);
            cancel(this.hold.timer);
            this.hold.timer = this.typing.composing ? null : later(() => { if (this.hold) { this.hold.timer = null; this.refresh(); } }, Math.max(16, Math.min(this.typing.at + TYPING_MS, this.hold.since + HOLD_MAX_MS) - now));
            return;
          }
        }
        this.clearHold();
        const active = document.activeElement;
        this.opener = active && active !== document.body && active !== this.returnButton ? active : null;
        this.el.showModal(); this.title.focus({preventScroll:true});
      }
      else if (document.activeElement === document.body) this.title.focus({preventScroll:true}); // focused card removed
      this.returnButton.hidden = true;
    }
  }
  // Decision buttons in reading order: deny · once · this run · always for project.
  // A strict once-only request (allowed_scopes ["once"]) keeps only deny/once. The run
  // choice needs the server's run_allowed:true (desktop capabilities always had it);
  // an older server without that field never gets the new button.
  function approvalChoices(request) {
    const listed = Array.isArray(request?.allowed_scopes) ? request.allowed_scopes.filter(scope => typeof scope === "string" && scope) : [];
    if (listed[0] === "once" && listed.length === 1) return [false, true];
    const allows = scope => !listed.length || listed.includes(scope);
    const run = (request?.run_allowed === true || /^computer_(observe|control)$/.test(request?.capability || "")) && allows("run");
    return [false, true, ...(run ? ["run"] : []), ...(allows("project") ? ["project"] : [])];
  }
  function choiceLabel(choice, english) {
    return choice === false ? (english ? "Deny" : "拒绝") : choice === true ? (english ? "Allow once" : "仅这一次") : choice === "run" ? (english ? "Allow for this run" : "本轮允许") : (english ? "Always allow for project" : "此项目始终允许");
  }
  // Single keys of a focused approval card: Y allows once, N denies, Esc only leaves the card.
  // Wider grants have no key. Combinations, repeats, IME input and text fields are never ours.
  const CHOICE_KEYS = new Map([[true, "Y"], [false, "N"]]);
  function approvalKey(event) {
    if (event.defaultPrevented || event.repeat || event.isComposing || event.keyCode === 229) return "";
    if (event.ctrlKey || event.metaKey || event.altKey || event.shiftKey || textEntry(event.target)) return "";
    const key = String(event.key || "").toLowerCase();
    return key === "y" ? "allow" : key === "n" ? "deny" : key === "escape" ? "leave" : "";
  }
  // Server clock from response Date headers. Each sample bounds the offset to
  // [Date - received, Date + 1s - sent]; intersecting samples narrows it to about one
  // round trip without jitter. A clock jump (empty intersection) restarts from the newest sample.
  class ClockSkew {
    constructor() { this.lo = -Infinity; this.hi = Infinity; }
    sample(date, sent, received) {
      const server = Date.parse(date || "");
      if (!Number.isFinite(server) || !Number.isFinite(sent) || !Number.isFinite(received) || received < sent) return false;
      const lo = server - received, hi = server + 1000 - sent;
      if (Math.max(lo, this.lo) > Math.min(hi, this.hi)) { this.lo = lo; this.hi = hi; }
      else { this.lo = Math.max(lo, this.lo); this.hi = Math.min(hi, this.hi); }
      return true;
    }
    offset() { return Number.isFinite(this.lo) && Number.isFinite(this.hi) ? (this.lo + this.hi) / 2 : 0; }
  }
  // Seconds left until the server's expires_at, or null when the server sent none.
  function secondsLeft(request, offset = 0, now = Date.now()) {
    const at = Date.parse(request?.expires_at || "");
    if (!Number.isFinite(at) || at <= Date.UTC(2000, 0, 1)) return null;
    return Math.max(0, Math.ceil((at - (now + offset)) / 1000));
  }
  function countdownView(seconds, english) {
    if (seconds === null) return {level: "none", text: "", note: ""};
    if (seconds <= 0) return {level: "expired", text: english ? "Expired" : "已到期", note: english ? "Approval time is up; checking with the server. The request will not run." : "授权时间已到，正在向服务端核对；本次请求不会执行。"};
    const clock = `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
    return {level: seconds <= 10 ? "final" : seconds <= 30 ? "soon" : "normal", text: english ? `${clock} left` : `剩余 ${clock}`,
      note: seconds <= 10 ? (english ? "About to expire; after that this request will not run." : "即将过期，过期后本次请求不会执行。") : ""};
  }
  const make = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  // One approval card. Decisions go through choose(choice); the caller owns policy and POSTs.
  function createApproval(request, choose) {
    const card = make("div", "approval-card"), desc = make("div", "approval-desc"), head = make("div", "approval-head"), attribution = make("small", "approval-attribution");
    const countdown = make("span", "approval-countdown"), title = make("strong", "approval-capability"), resource = make("code", "approval-resource"), more = make("button", "approval-more");
    const reason = make("small", "approval-reason"), note = make("span", "approval-expiry-note"), error = make("span", "approval-error"), actions = make("div", "approval-action-btns"), scope = make("small", "approval-scope-note");
    card.dataset.requestId = request.id; card.tabIndex = -1; countdown.hidden = true; note.hidden = true; more.type = "button"; more.hidden = true; scope.hidden = true;
    error.setAttribute("role", "status"); note.setAttribute("aria-live", "polite"); countdown.setAttribute("aria-hidden", "true");
    const ref = {card, desc, head, attribution, countdown, title, resource, more, reason, note, error, actions, scope, expanded: false};
    more.addEventListener("click", () => { ref.expanded = !ref.expanded; paintResource(ref); });
    ref.choices = approvalChoices(request);
    ref.buttons = ref.choices.map(choice => {
      const button = make("button", choice === false ? "approval-btn-deny" : choice === "project" ? "approval-btn-deny approval-btn-secondary" : choice === "run" ? "approval-btn-allow approval-btn-run" : "approval-btn-allow");
      button.type = "button"; button.dataset.choice = String(choice); button.addEventListener("click", () => choose(choice));
      // The keycap is CSS generated from data-key, so labels stay plain text.
      const key = CHOICE_KEYS.get(choice); if (key) { button.dataset.key = key; button.setAttribute("aria-keyshortcuts", key); }
      actions.appendChild(button); return button;
    });
    if (ref.choices.includes("run")) actions.appendChild(scope);
    head.append(attribution, countdown);
    desc.append(head, title, resource, more, reason, note, error); card.append(desc, actions);
    return ref;
  }
  function paintResource(ref, english = ref.english) {
    ref.resource.classList?.toggle("is-expanded", ref.expanded);
    // Measure the 6-line clamp only while folded; a short command never shows the toggle.
    const overflow = ref.expanded || ref.resource.scrollHeight > ref.resource.clientHeight + 1;
    ref.more.hidden = !overflow;
    ref.more.textContent = ref.expanded ? (english ? "Show less" : "收起") : (english ? "Show full text" : "展开全文");
    ref.more.setAttribute("aria-expanded", String(ref.expanded));
  }
  function describeApproval(ref, request, options) {
    const redact = value => window.BotsTeamActivity?.redact(value) ?? String(value || "");
    const resource = redact(request.resource), root = (options.root || "").replace(/\/$/, ""), english = !!options.english;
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
    if (ref.buttons) {
      ref.english = english;
      ref.choices.forEach((choice, index) => { const button = ref.buttons[index]; button.textContent = choiceLabel(choice, english); if (choice === "run") button.title = english ? "Only this Bot’s current run; a retry or another member asks again" : "仅当前 Bot 的此次运行；重试或其他成员会重新询问"; });
      if (ref.scope) { ref.scope.hidden = !ref.choices.includes("run"); ref.scope.textContent = english ? "This run: only this Bot’s current run" : "本轮：仅当前 Bot 的此次运行"; }
      if (ref.more) paintResource(ref, english);
    }
  }
  // Paint the countdown; returns {seconds, expired}. Never grants or expires anything itself.
  function paintCountdown(ref, request, options = {}) {
    const english = !!options.english, seconds = secondsLeft(request, options.offset || 0, options.now ?? Date.now()), view = countdownView(seconds, english);
    if (!ref.countdown) return {seconds, expired: seconds === 0};
    ref.countdown.hidden = view.level === "none";
    if (ref.countdown.textContent !== view.text) ref.countdown.textContent = view.text;
    ref.card.dataset.urgency = view.level;
    if (ref.note) { ref.note.hidden = !view.note; if (ref.note.textContent !== view.note) ref.note.textContent = view.note; }
    return {seconds, expired: seconds === 0};
  }
  // Approvals waiting in other chats: counted once per pending Request, located only
  // through navigation (never decided from here). Rows come from the Recent status read;
  // requests of this project count only when their chat is known to be another one.
  function otherApprovals({requests = [], projectID = "", shown = new Set(), task = () => null, inView = () => true, rows = [], selected = () => false} = {}) {
    const ids = new Set(), byTask = new Map();
    let target = null;
    for (const r of rows || []) {
      if (!r?.statusKnown || r.status !== "needs_attention" || r.attention_type !== "permission" || !r.attention_id || selected(r)) continue;
      ids.add(r.attention_id); target ||= r;
      if (r.attention_task_id) byTask.set(r.attention_task_id, r);
    }
    for (const req of requests || []) {
      if (req?.status !== "pending" || req.project_id !== projectID || shown.has(req.id) || ids.has(req.id)) continue;
      const known = task(req.task_id), row = byTask.get(req.task_id);
      if (row) { ids.add(req.id); continue; }
      // An unloaded task may still belong to this chat (its snapshot can lag the request).
      if (!known || inView(known)) continue;
      ids.add(req.id);
      const direct = known.channel === "direct";
      target ||= {project_id: req.project_id, channel: direct ? "direct" : "project", conversation_id: direct ? "" : known.conversation_id || "", employee_id: direct ? known.assigned_employee_id : "", title: known.title || "", statusKnown: false};
    }
    return {count: ids.size, target};
  }
  function otherApprovalsLabel(count, english) {
    return english ? `${count} more waiting in other chats →` : `另有 ${count} 项在其他会话等你 →`;
  }
  window.BotsTeamPrompts = Object.freeze({QuestionDialog, describeApproval, createApproval, approvalChoices, choiceLabel, approvalKey, ClockSkew, secondsLeft, countdownView, paintCountdown, otherApprovals, otherApprovalsLabel, TYPING_MS, HOLD_MAX_MS});
})();
