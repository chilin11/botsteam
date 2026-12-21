// 定向补充 (P1-4): a Steer aimed at one running member. The server always gives
// the coordinator a copy. Each conversation keeps its own target next to its
// own draft (one persisted store: text, target, lock and draftVersion), pinned
// to the root, member task and member Run chosen by the user.
// States per conversation:
//   active   — the chip shows "补充 → 成员"; Enter sends to that member only.
//   restored — read back after a page load: locked until live state shows the
//              same member Run still running; never sent while unproven.
//   ended    — the member stopped or its Run changed while a draft is waiting:
//              the chip stays, sending is blocked, and only Esc / ✕ (or choosing
//              a member again) lets the draft go anywhere else.
// While a send is in flight nothing is claimed about it; the receipt consumes
// exactly the draft version it sent, so a member finishing later (or earlier)
// is never reported as "nothing was sent".
(function () {
  "use strict";
  const { node } = window.BotsTeamDom;
  // Fallback when no persisted draft store is given (tests, very old hosts).
  function memoryStore() {
    const targets = new Map();
    return { target: key => targets.get(key) || null, setTarget: (key, target) => { const had = targets.has(key); if (target) targets.set(key, target); else targets.delete(key); return had; }, saveTarget() {}, sending: () => false };
  }
  class MemberSteer {
    // options: container element, language(), scope(), name(employeeID), changed(), notice(text, error) -> token,
    // dismiss(token), focus(), store (BotsTeamChatState.Drafts: target/setTarget/saveTarget/sending)
    constructor(options) {
      this.o = options; this.store = options.store || memoryStore(); this.notices = new Map();
      const c = options.container;
      if (c) {
        this.chip = node("div", "steer-target-chip");
        this.label = node("span", "steer-target-label");
        this.close = node("button", "steer-target-close", "×"); this.close.type = "button";
        this.close.addEventListener("click", () => { if (this.clear()) this.o.focus?.(); });
        this.chip.append(this.label, this.close);
        c.replaceChildren(this.chip);
      }
      this.render();
    }
    english() { return this.o.language() === "en"; }
    text(zh, en) { return this.english() ? en : zh; }
    scope() { return String(this.o.scope?.() || ""); }
    name(target = this.get()) { return target ? this.o.name?.(target.employeeID) || target.memberName || target.employeeID : ""; }
    sending(scope = this.scope()) { return !!this.store.sending?.(scope); }
    // target: {scope, rootID, taskID, runID, employeeID}; choosing again replaces
    // an ended or restored target, which is an explicit change of recipient.
    set(target) {
      if (!target?.scope || !target.rootID || !target.taskID || !target.runID) return false;
      const employeeID = target.employeeID || "";
      this.store.setTarget(target.scope, { scope: target.scope, rootID: target.rootID, taskID: target.taskID, runID: target.runID, employeeID, memberName: target.memberName || this.o.name?.(employeeID) || "", ended: false, reason: "" });
      this.render(); this.o.changed?.(); this.o.focus?.();
      return true;
    }
    get(scope = this.scope()) { return this.store.target(scope); }
    // Only a live target counts as "selected" for the member row's pressed state.
    is(taskID) { const target = this.get(); return !!target && !target.ended && target.taskID === taskID; }
    blocked(scope = this.scope()) { return !!this.get(scope)?.ended; }
    clear(scope = this.scope()) {
      if (!this.store.setTarget(scope, null)) return false;
      this.render(); this.o.changed?.();
      return true;
    }
    // A confirmed delivery. consumed: the store already dropped the sent draft
    // and its target (same version). Either way the delivery happened, so any
    // earlier "locked / not sent" notice for this conversation is withdrawn.
    sent(target, consumed = true) {
      if (!target) return false;
      const token = this.notices.get(target.scope);
      if (token !== undefined) { this.notices.delete(target.scope); this.o.dismiss?.(token); }
      const current = this.store.target(target.scope);
      if (!consumed || current && current !== target) { this.render(); return false; } // a newer choice stays
      if (current) this.store.setTarget(target.scope, null);
      this.render(); this.o.changed?.();
      return true;
    }
    // The target can no longer receive (ended, or the server refused it): keep the
    // chip and the draft, and block sending until the user decides.
    lock(target, reason = "ended") {
      if (!target || this.store.target(target.scope) !== target || target.ended) return false;
      target.ended = true; target.reason = reason; this.store.saveTarget(target.scope);
      this.render(); this.o.changed?.();
      return true;
    }
    // Esc in the composer: only consumed while a chip is shown.
    keydown(event) {
      if (event.key !== "Escape" || event.isComposing || !this.get()) return false;
      event.preventDefault(); event.stopPropagation?.();
      this.clear();
      this.o.notice?.(this.text("已取消定向补充，恢复为普通发送。", "Targeting cancelled; sending works normally again."));
      return true;
    }
    // live(target) -> whether that exact member Run still runs. With a waiting
    // draft an ended target is locked; without one it is simply dropped. A
    // restored target unlocks only when live state proves the same Run.
    sync(live, hasDraft) {
      const target = this.get();
      if (!target) { this.render(); return null; }
      if (this.sending(target.scope)) { this.render(); return target; } // the receipt decides, not the timeline
      if (target.ended && target.reason === "restored") {
        if (!live(target)) return this.gone(target, hasDraft, true);
        target.ended = false; target.reason = ""; this.store.saveTarget(target.scope);
        this.render(); this.o.changed?.();
        return target;
      }
      if (target.ended || live(target)) { this.render(); return target; }
      return this.gone(target, hasDraft, false);
    }
    gone(target, hasDraft, restored) {
      const name = this.name(target);
      if (hasDraft) {
        target.ended = false; this.lock(target, "ended");
        this.notices.set(target.scope, this.o.notice?.(restored
          ? this.text(`${name} 已不在刷新前的那次运行中，定向补充保持锁定：草稿保留，不会发送。按 Esc 或点 × 取消定向后才能改发。`, `${name} is no longer in the run from before the reload. The targeted note stays locked: the draft is kept and nothing is sent. Press Esc or × to stop targeting before sending elsewhere.`)
          : this.text(`${name} 已结束或已换新的运行，定向补充已锁定：草稿保留，不会发送。按 Esc 或点 × 取消定向后才能改发。`, `${name} has finished or started a new run. The targeted note is locked: the draft is kept and nothing is sent. Press Esc or × to stop targeting before sending elsewhere.`), true));
        return target;
      }
      this.clear(target.scope);
      this.o.notice?.(this.text(`${name} 已结束，已取消对 TA 的定向补充。`, `${name} has finished; targeting was cancelled.`));
      return null;
    }
    render() {
      if (!this.chip) return;
      const target = this.get(), c = this.o.container;
      c.hidden = !target;
      if (!target) return;
      const name = this.name(target), restored = target.ended && target.reason === "restored", sending = this.sending(target.scope);
      const state = sending ? "sending" : restored ? "restored" : target.ended ? "ended" : "active";
      this.chip.classList?.toggle("is-ended", !!target.ended);
      this.chip.dataset.state = state;
      this.chip.setAttribute("role", target.ended ? "alert" : "status");
      this.label.textContent = {
        sending: this.text(`补充 → ${name} · 发送中…`, `Guide → ${name} · sending…`),
        restored: this.text(`补充 → ${name} · 待确认仍在运行，暂不发送`, `Guide → ${name} · not yet confirmed running, sending blocked`),
        ended: this.text(`补充 → ${name} · 已结束，禁止发送`, `Guide → ${name} · ended, sending blocked`),
        active: this.text(`补充 → ${name}`, `Guide → ${name}`)
      }[state];
      this.chip.title = restored ? this.text(`页面刷新前定向给 ${name}。确认 TA 仍在同一次运行中之前不会发送；按 Esc 或点 × 取消定向后才能改发。`, `Targeted at ${name} before the reload. Nothing is sent until ${name} is confirmed to be in the same run; press Esc or × to stop targeting first.`)
        : target.ended ? this.text(`${name} 已结束或已换新的运行。草稿不会发送；按 Esc 或点 × 取消定向后才能改发。`, `${name} has finished or started a new run. The draft is not sent; press Esc or × to stop targeting first.`)
        : this.text(`只发给 ${name}，协调员同步收到副本。Esc 取消定向。`, `Sent only to ${name}; the coordinator gets a copy. Esc cancels targeting.`);
      this.close.setAttribute("aria-label", this.text(`取消补充给 ${name}，恢复普通发送`, `Stop targeting ${name}; send normally`));
      this.close.title = this.text("取消定向（Esc）", "Cancel targeting (Esc)");
    }
    // Server refusal of a target (ended, new run, not in this turn) → plain words.
    static targetGone(message) {
      return /target member is no longer running|its run changed|target does not belong to this turn/i.test(String(message || ""));
    }
  }
  window.BotsTeamMemberSteer = MemberSteer;
})();
