// 「先出方案」(P1-2): an optional plan confirmation before any member works.
// With the composer switch on, the coordinator only drafts; the turn's team
// block shows the draft as "待你确认" with one row per proposed work (member,
// goal, dependencies, acceptance). The user approves, comments rows to get a
// new revision (older ones fold as "已被替换"), or cancels. Every decision is
// one POST with its own request ID; a lost reply locks the decision until the
// user checks the server's receipt (GET only). Nothing here ever re-sends.
// With the switch off nothing in this file runs.
(function () {
  "use strict";
  const { node, pick } = window.BotsTeamDom;
  const STORE = "botsteam_plan_decision:";
  const MAX_COMMENTS = 24, MAX_CHARS = 12000;
  const ACP = "antigravity-acp";
  const DRAFT_STATES = new Set(["drafting", "awaiting_confirmation", "approved", "superseded", "cancelled"]);

  const REASONS = {
    plan_first_acp_unsupported: ["协调员使用 ACP 运行时，暂不支持先出方案。", "The coordinator runs on ACP; plan-first is not supported."],
    plan_first_readonly_unavailable: ["协调员未开启「规划」能力，或本条消息带有附件，无法先出方案。", "The coordinator lacks the Planning capability, or the message has attachments; plan-first is unavailable."],
    plan_first_team_only: ["先出方案只用于团队协作（由协调员派工）。", "Plan-first is only for team collaboration through the coordinator."],
    plan_first_unsupported_mode: ["Loop 和工作流不支持先出方案。", "Loops and workflows do not support plan-first."],
    plan_stale: ["方案依据的成员、模型或依赖已变化，没有执行；请让协调员重出方案或取消。", "Members, models or dependencies behind this plan changed; nothing ran. Ask for a revised plan or cancel."],
    plan_revision_conflict: ["方案已更新或已被处理，没有执行；已刷新为最新状态。", "The plan was updated or already handled; nothing ran. Refreshed to the latest state."],
    plan_request_conflict: ["请求编号冲突，没有执行；请刷新核实。", "Request ID conflict; nothing ran. Refresh to check."],
    plan_busy: ["项目正在停止或服务正在关闭，没有执行；稍后再试。", "The project is stopping or the service is closing; nothing ran. Try again later."],
    invalid_plan_decision: ["请求无效（批注为空、超过 24 条或 12000 字，或方案已变化），没有执行。", "Invalid request (empty comment, over 24 comments or 12000 characters, or the plan changed); nothing ran."],
    plan_status_unknown: ["操作状态未知，请刷新核实；不会自动重发。", "Operation state unknown; refresh to check. Nothing is re-sent."],
    plan_decision_not_found: ["尚未找到这次操作的回执；请求可能仍在处理中，锁定保持。", "No receipt for this decision yet; it may still be processing, so the lock stays."],
    csrf_required: ["登录校验已失效，没有执行；请刷新页面后再试。", "The session check expired and nothing ran; reload the page and try again."],
    attachments: ["先出方案暂不支持附件，请先移除附件或关闭「先出方案」。", "Plan-first does not support attachments yet; remove them or turn plan-first off."],
    planning_capability: ["协调员未开启「规划」能力，无法先出方案；可在成员设置中开启。", "The coordinator does not have the Planning capability; enable it in member settings."]
  };
  function reasonText(code, english) {
    const pair = REASONS[code];
    return pair ? pair[english ? 1 : 0] : (english ? `Not available (reason: ${code || "unknown"}).` : `暂不可用（原因码：${code || "未知"}）。`);
  }
  function requestID() {
    const bytes = new Uint8Array(16);
    if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(bytes); else for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
    return [...bytes].map(b => b.toString(16).padStart(2, "0")).join("");
  }
  // Whether the composer switch is offered and why it is disabled. Hidden: not a
  // team turn, a Loop, a direct chat, no folder, or work still running (only idle).
  function availability({ team, loop, directoryless, running, leader, attachments }) {
    if (!team || loop || directoryless || running) return { visible: false, reason: "" };
    if (!leader) return { visible: true, reason: "plan_first_team_only" };
    if (leader.provider_id === ACP) return { visible: true, reason: "plan_first_acp_unsupported" };
    if (Array.isArray(leader.tool_capabilities) && !leader.tool_capabilities.includes("planning")) return { visible: true, reason: "planning_capability" };
    if (attachments) return { visible: true, reason: "attachments" };
    return { visible: true, reason: "" };
  }
  // Refusals that prove this request did not commit (the server rejects before its transaction). Anything else, including
  // any 5xx even with a code, a network error or an unexpected reply, leaves the outcome unknown.
  const DEFINITE = { invalid_plan_decision: 400, csrf_required: 403, plan_stale: 409, plan_revision_conflict: 409, plan_request_conflict: 409, plan_busy: 409, plan_first_readonly_unavailable: 409 };
  const DECIDED = { approve: "approved", cancel: "cancelled", revise: "superseded" };
  const DECIDED_STATES = new Set(Object.values(DECIDED));
  const list = value => Array.isArray(value) ? value : [];
  const parsePlan = value => value && typeof value === "object" && Array.isArray(value.tasks) ? value : null;

  class PlanFirst {
    // options: api, language(), name(employeeID), notice(text, error), refresh() (tasks + timeline),
    // render() (timeline only), storage, confirm(text)
    constructor(options) { this.o = options; this.panels = new Map(); }
    english() { return this.o.language() === "en"; }
    text(zh, en) { return this.english() ? en : zh; }
    reason(code) { return reasonText(code, this.english()); }
    storage() { try { return this.o.storage === undefined ? globalThis.localStorage : this.o.storage; } catch { return null; } }
    readLock(root) { try { const raw = this.storage()?.getItem?.(STORE + root); const data = raw ? JSON.parse(raw) : null; return data?.request_id ? data : null; } catch { return null; } }
    writeLock(panel, lock) {
      panel.lock = lock;
      try { if (lock) this.storage()?.setItem?.(STORE + panel.root, JSON.stringify(lock)); else this.storage()?.removeItem?.(STORE + panel.root); } catch { /* the in-memory lock still holds */ }
    }
    panel(root) {
      let p = this.panels.get(root);
      if (!p) {
        p = { root, el: node("section", "team-block plan-first-block"), draft: null, history: [], actions: [], fetched: "", loading: false, error: "", lock: this.readLock(root), busy: "", comments: new Map(), revising: false, openRows: new Set(), adopted: false, stamp: "", outcome: "", seq: 0 };
        p.el.setAttribute("aria-label", this.text("团队协作 · 先出方案", "Team · plan first"));
        this.panels.set(root, p);
        if (p.lock) this.verify(p, true);
      }
      return p;
    }

    // The plan panel for a plan-first root turn, or null once the real team block took it over.
    node(task) {
      if (!task?.plan_first || task.parent_id || !DRAFT_STATES.has(task.plan_state)) return null;
      const p = this.panel(task.id);
      if (p.adopted) return null;
      p.task = task;
      const want = `${task.plan_state}:${task.status}`;
      if (p.fetched !== want && !p.loading) this.load(p, want);
      this.paint(p);
      return p.el;
    }
    // Approval created the real DAG: the same element becomes the team block, in place.
    adopt(root) {
      const p = this.panels.get(root);
      if (!p || p.adopted) return null;
      p.adopted = true; p.el.classList.remove("plan-first-block"); p.el.replaceChildren(); delete p.el.dataset.planDraftId;
      return p.el;
    }
    held(root) { const p = this.panels.get(root); return p?.adopted ? p.el : null; }
    reset() { this.panels.clear(); }
    // A plan_decision event or a task phase change for this root: read the draft again.
    changed(root) { const p = this.panels.get(root); if (p && !p.adopted) { p.fetched = ""; this.o.render?.(); } }

    async load(p, want) {
      const seq = ++p.seq; p.loading = true;
      let response = null, data = null;
      try {
        response = await this.o.api(`/api/tasks/${encodeURIComponent(p.root)}/plan`);
        try { data = await response.json(); } catch { data = null; }
      } catch { response = null; }
      if (seq !== p.seq) return;
      p.loading = false; p.fetched = want;
      if (response?.ok && data?.root_task_id === p.root && typeof data.draft_id === "string") {
        // A new draft to confirm replaces whatever the previous decision said ("正在重出第 N 版…").
        if (data.state === "awaiting_confirmation" && !(p.draft?.draft_id === data.draft_id && p.draft.state === "awaiting_confirmation")) p.outcome = "";
        p.draft = data; p.history = list(data.history); p.actions = list(data.allowed_actions); p.error = "";
        if (p.lock && !p.busy && this.decided(data, p.lock)) this.verify(p, true);
      } else if (response?.status === 404 && data?.code === "plan_not_found") { p.draft = null; p.error = ""; }
      else p.error = data?.code || data?.error || (response ? `HTTP ${response.status}` : "network");
      this.o.render?.();
    }

    state(p) { return p.draft?.state || p.task?.plan_state || "drafting"; }
    paint(p) {
      const english = this.english(), state = this.state(p);
      const stamp = JSON.stringify([english, state, p.task?.status, p.draft?.draft_id, p.draft?.revision, p.draft?.plan_digest, p.history.map(d => [d.revision, d.state]), p.actions, p.error, p.loading && !p.draft, p.lock, p.busy, p.revising, p.outcome, [...p.openRows]]);
      if (stamp === p.stamp) return;
      p.stamp = stamp;
      const t = (zh, en) => pick(english, zh, en), el = p.el;
      el.dataset.planState = state;
      if (state === "awaiting_confirmation" && p.draft?.draft_id) el.dataset.planDraftId = p.draft.draft_id; else delete el.dataset.planDraftId;
      const head = node("header", "team-block-head"), title = node("span", "team-block-title", t("团队协作 · 先出方案", "Team · plan first")), status = node("span", "team-block-progress plan-first-status");
      status.setAttribute("role", "status");
      const revision = p.draft?.revision > 1 ? t(` · 第 ${p.draft.revision} 版`, ` · revision ${p.draft.revision}`) : "";
      const words = {
        drafting: p.history.length ? t("协调员正在根据你的意见重出方案…", "The coordinator is revising the plan…") : t("协调员正在出方案…", "The coordinator is drafting a plan…"),
        awaiting_confirmation: t("待你确认", "Waiting for your confirmation"),
        approved: t("已确认 · 正在派工", "Confirmed · dispatching"),
        cancelled: t("已取消 · 本轮已结束，没有创建成员任务", "Cancelled · the turn ended with no member tasks"),
        superseded: t("已被替换", "Replaced")
      };
      status.textContent = (words[state] || state) + revision;
      status.dataset.tone = state === "awaiting_confirmation" ? "amber" : state === "cancelled" ? "muted" : "";
      head.append(title, status);
      const body = node("div", "team-block-body plan-first-body");
      body.appendChild(head);
      if (state === "drafting" || state === "awaiting_confirmation") body.appendChild(node("p", "plan-first-note", t("确认执行之前不会创建任何成员任务，也不会写入文件。", "No member task is created and no file is written until you confirm.")));
      if (p.error) {
        const retry = node("button", "text-btn", t("重新读取", "Retry")); retry.type = "button";
        retry.addEventListener("click", () => { p.fetched = ""; p.error = ""; this.o.render?.(); });
        const box = node("p", "plan-first-error", t("方案读取失败：", "Could not read the plan: ") + p.error + " "); box.setAttribute("role", "alert"); box.appendChild(retry);
        body.appendChild(box);
      }
      const plan = parsePlan(p.draft?.plan);
      if (plan && state !== "drafting") {
        if (plan.summary) body.appendChild(node("p", "plan-first-summary", plan.summary));
        body.appendChild(this.rows(p, plan, state === "awaiting_confirmation" && p.revising && !p.lock && !p.busy, state === "cancelled"));
      } else if (state === "awaiting_confirmation" && !p.error) body.appendChild(node("p", "plan-first-note", p.loading ? t("正在读取方案…", "Reading the plan…") : t("方案内容暂不可用。", "The plan is not available.")));
      if (state === "awaiting_confirmation" || p.lock || p.outcome) body.appendChild(this.footer(p, plan, state));
      for (const old of p.history) body.appendChild(this.oldPlan(old));
      el.replaceChildren(body);
    }
    nameOf(id) { return this.o.name?.(id) || id || this.text("未指定成员", "unassigned"); }
    rows(p, plan, commenting, folded) {
      const t = (zh, en) => this.text(zh, en), tasks = list(plan.tasks), byKey = new Map(tasks.map(task => [task.key, task]));
      const listEl = node("ol", "plan-first-rows");
      for (const [index, work] of tasks.entries()) {
        const item = node("li", "plan-first-row"); item.dataset.planKey = work.key || String(index);
        const head = node("div", "plan-first-row-head");
        head.append(node("strong", "plan-first-member", this.nameOf(work.assigned_employee_id)), node("span", "plan-first-title", work.title || work.key || ""));
        if (work.read_only) head.appendChild(node("span", "plan-first-tag", t("只读", "read-only")));
        item.appendChild(head);
        const deps = [...list(work.depends_on).map(key => byKey.get(key) ? `${this.nameOf(byKey.get(key).assigned_employee_id)} · ${byKey.get(key).title || key}` : key), ...list(work.dependency_task_ids).map(id => t(`已完成任务 ${id}`, `completed task ${id}`))];
        item.appendChild(node("p", "plan-first-line", `${t("依赖：", "Depends on: ")}${deps.length ? deps.join(t("、", ", ")) : t("无，可立即开始", "none, can start at once")}`));
        if (work.acceptance) item.appendChild(node("p", "plan-first-line plan-first-acceptance", `${t("验收：", "Acceptance: ")}${work.acceptance}`));
        else item.appendChild(node("p", "plan-first-line plan-first-missing", t("验收：未写明", "Acceptance: not stated")));
        if (work.description && work.description !== work.title) {
          const more = node("details", "plan-first-brief"), summary = node("summary", "", t("任务说明", "Task brief"));
          more.open = p.openRows.has(item.dataset.planKey);
          more.addEventListener("toggle", () => { if (more.open) p.openRows.add(item.dataset.planKey); else p.openRows.delete(item.dataset.planKey); p.stamp = ""; });
          more.append(summary, node("p", "plan-first-description", work.description)); item.appendChild(more);
        }
        if (commenting && work.key) {
          const label = node("label", "plan-first-comment-label", t(`对「${work.title || work.key}」的修改意见`, `Changes for “${work.title || work.key}”`)), area = node("textarea", "grok-input plan-first-comment");
          const id = `plan-comment-${p.root}-${work.key}`.replace(/[^A-Za-z0-9_-]/g, "_"); area.id = id; label.setAttribute("for", id);
          area.rows = 2; area.value = p.comments.get(work.key) || ""; area.maxLength = MAX_CHARS;
          area.addEventListener("input", () => { p.comments.set(work.key, area.value); this.updateCount(p); });
          item.append(label, area);
        }
        listEl.appendChild(item);
      }
      if (!tasks.length) listEl.appendChild(node("li", "plan-first-row plan-first-missing", t("方案没有拟派任何成员工作。", "The plan proposes no member work.")));
      if (folded) { const box = node("details", "plan-first-fold"); box.append(node("summary", "", t(`方案 · ${tasks.length} 项`, `Plan · ${tasks.length} item${tasks.length === 1 ? "" : "s"}`)), listEl); return box; }
      return listEl;
    }
    // Draft comments: per row; an overall note is attached to the first row (the backend keys every comment to a row).
    collect(p, plan) {
      const keys = new Set(list(plan?.tasks).map(work => work.key).filter(Boolean)), out = [];
      const overall = String(p.comments.get("\u0000overall") || "").trim(), first = list(plan?.tasks).find(work => work.key)?.key;
      if (overall && first) out.push({ key: first, text: this.text(`总体意见（针对整个方案）：${overall}`, `Overall (whole plan): ${overall}`) });
      for (const [key, value] of p.comments) if (keys.has(key) && String(value).trim()) out.push({ key, text: String(value).trim() });
      return out;
    }
    limits(comments) {
      const chars = comments.reduce((sum, c) => sum + [...c.text].length, 0);
      return { count: comments.length, chars, over: comments.length > MAX_COMMENTS || chars > MAX_CHARS };
    }
    updateCount(p) {
      const plan = parsePlan(p.draft?.plan), comments = this.collect(p, plan), lim = this.limits(comments);
      if (p.countEl) { p.countEl.textContent = this.text(`${lim.count} 条意见 · ${lim.chars}/${MAX_CHARS} 字`, `${lim.count} comment${lim.count === 1 ? "" : "s"} · ${lim.chars}/${MAX_CHARS} characters`); p.countEl.dataset.over = String(lim.over); }
      if (p.submitEl) p.submitEl.disabled = !lim.count || lim.over || !!p.busy || !!p.lock;
    }
    footer(p, plan, state) {
      const t = (zh, en) => this.text(zh, en), bar = node("footer", "plan-first-bar"), note = node("p", "plan-first-bar-note");
      note.setAttribute("role", "status");
      const button = (label, cls, fn) => { const b = node("button", `grok-btn ${cls}`, label); b.type = "button"; b.addEventListener("click", fn); return b; };
      const locked = !!p.lock || !!p.busy, allowed = action => state === "awaiting_confirmation" && p.actions.includes(action) && !locked;
      if (p.lock) {
        note.textContent = t("操作状态未知，请刷新核实；在核实之前不能再次确认或取消，不会自动重发。", "Operation state unknown; refresh to check. Confirming or cancelling stays locked until then, and nothing is re-sent.");
        note.dataset.kind = "unknown"; note.setAttribute("role", "alert");
        const verify = button(p.busy === "verify" ? t("正在核实…", "Checking…") : t("刷新核实", "Refresh to check"), "grok-btn-subtle plan-first-verify", () => this.verify(p));
        verify.disabled = p.busy === "verify";
        bar.append(note, verify); return bar;
      }
      if (p.outcome) { note.textContent = p.outcome; bar.appendChild(note); }
      if (state !== "awaiting_confirmation") return bar;
      if (p.revising) {
        const label = node("label", "plan-first-comment-label", t("总体修改意见（可选）", "Overall changes (optional)")), area = node("textarea", "grok-input plan-first-comment plan-first-overall");
        const id = `plan-overall-${p.root}`.replace(/[^A-Za-z0-9_-]/g, "_"); area.id = id; label.setAttribute("for", id);
        area.rows = 2; area.value = p.comments.get("\u0000overall") || "";
        area.addEventListener("input", () => { p.comments.set("\u0000overall", area.value); this.updateCount(p); });
        const count = node("span", "plan-first-count"); p.countEl = count;
        const submit = button(t("提交修改意见", "Send changes"), "grok-btn-primary plan-first-submit", () => this.decide(p, "revise")); p.submitEl = submit;
        const back = button(t("返回", "Back"), "grok-btn-subtle", () => { p.revising = false; p.stamp = ""; this.paint(p); });
        back.disabled = locked;
        bar.append(label, area, count, back, submit);
        this.updateCount(p);
        return bar;
      }
      const approve = button(p.busy === "approve" ? t("正在确认…", "Confirming…") : t("确认执行", "Confirm and run"), "grok-btn-primary plan-first-approve", () => this.decide(p, "approve"));
      const revise = button(t("批注修改", "Comment for changes"), "grok-btn-subtle plan-first-revise", () => { if (!allowed("revise")) return; p.revising = true; p.stamp = ""; this.paint(p); });
      const cancel = button(p.busy === "cancel" ? t("正在取消…", "Cancelling…") : t("取消", "Cancel"), "grok-btn-subtle plan-first-cancel", () => this.decide(p, "cancel"));
      approve.disabled = !allowed("approve") || !list(plan?.tasks).length; revise.disabled = !allowed("revise") || !list(plan?.tasks).some(work => work.key); cancel.disabled = !allowed("cancel");
      bar.append(revise, cancel, approve);
      return bar;
    }
    oldPlan(old) {
      const t = (zh, en) => this.text(zh, en), plan = parsePlan(old.plan), box = node("details", "plan-first-old");
      box.dataset.planRevision = String(old.revision);
      const label = old.state === "superseded" ? t(`第 ${old.revision} 版 · 已被替换`, `Revision ${old.revision} · replaced`) : t(`第 ${old.revision} 版 · ${old.state}`, `Revision ${old.revision} · ${old.state}`);
      box.appendChild(node("summary", "plan-first-old-summary", label));
      if (plan) box.appendChild(this.rows({ comments: new Map(), openRows: new Set(), root: "" }, plan, false, false));
      const comments = list(old.comments).filter(c => c && c.text);
      if (comments.length) {
        const notes = node("ul", "plan-first-old-comments");
        for (const c of comments) notes.appendChild(node("li", "", `${c.key}：${c.text}`));
        box.append(node("p", "plan-first-line", t("你的修改意见：", "Your changes: ")), notes);
      }
      return box;
    }

    // One decision = one POST. A lost or unknown reply locks until verify() reads the receipt.
    async decide(p, action) {
      if (p.busy || p.lock || !p.draft || this.state(p) !== "awaiting_confirmation" || !p.actions.includes(action)) return false;
      const plan = parsePlan(p.draft.plan), comments = action === "revise" ? this.collect(p, plan) : [];
      if (action === "revise" && (!comments.length || this.limits(comments).over)) return false;
      if (action === "cancel" && !(this.o.confirm ? this.o.confirm(this.text("取消这个方案？本轮会结束，不会创建任何成员任务。", "Cancel this plan? The turn ends and no member task is created.")) : true)) return false;
      const body = { request_id: requestID(), draft_id: p.draft.draft_id, revision: p.draft.revision, plan_digest: p.draft.plan_digest, action, ...(comments.length ? { comments } : {}) };
      p.busy = action; p.outcome = ""; p.stamp = ""; this.paint(p);
      // Known before the request leaves: a reload in between still checks this receipt.
      const lock = { request_id: body.request_id, action, revision: body.revision, draft_id: body.draft_id, at: Date.now() };
      try { this.storage()?.setItem?.(STORE + p.root, JSON.stringify(lock)); } catch { /* best effort */ }
      let response = null, data = null;
      try {
        response = await this.o.api(`/api/tasks/${encodeURIComponent(p.root)}/plan/decision`, { method: "POST", body });
        try { data = await response.json(); } catch { data = null; }
      } catch { response = null; }
      p.busy = "";
      const code = data?.code || "";
      if (response?.ok && this.validReceipt(data, p.root, lock)) { this.settle(p, data); return true; }
      if (response && DEFINITE[code] === response.status) {
        this.writeLock(p, null);
        p.outcome = this.reason(code); p.stamp = ""; p.fetched = "";
        this.o.notice?.(p.outcome, true); this.o.render?.();
        return false;
      }
      this.writeLock(p, lock);
      p.stamp = ""; this.o.notice?.(this.reason("plan_status_unknown"), true); this.o.render?.();
      return false;
    }
    // The receipt must be this request's: same root, request, revision and action, in the state that action produces.
    validReceipt(data, root, lock) {
      if (!data || !lock || data.request_id !== lock.request_id || data.root_task_id !== root || data.action !== lock.action || !DECIDED[lock.action]) return false;
      if (!Number.isInteger(data.revision) || data.revision !== lock.revision || data.state !== DECIDED[lock.action]) return false;
      return lock.action === "revise" ? data.next_revision === lock.revision + 1 : !data.next_revision;
    }
    // Whether the locked revision is provably closed: either that exact draft is in a decided state
    // (approved/superseded/cancelled), or a valid newer revision exists for this root without contradicting it.
    decided(data, lock) {
      if (!data || !lock || typeof data.root_task_id !== "string" || !data.root_task_id) return false;
      if (!Number.isInteger(lock.revision) || !Number.isInteger(data.revision) || data.revision < lock.revision) return false;
      if (typeof data.draft_id !== "string" || !data.draft_id || !DRAFT_STATES.has(data.state)) return false;
      const drafts = [data, ...list(data.history)];
      const sameRoot = d => d && typeof d === "object" && (d.root_task_id === undefined || d.root_task_id === data.root_task_id);
      const validDraft = d => sameRoot(d) && typeof d.draft_id === "string" && d.draft_id && Number.isInteger(d.revision) && DRAFT_STATES.has(d.state);
      const own = drafts.find(d => sameRoot(d) && (lock.draft_id ? d.draft_id === lock.draft_id : d.revision === lock.revision));
      if (own) {
        if (!validDraft(own) || own.revision !== lock.revision) return false;
        if (DECIDED_STATES.has(own.state)) return true;
        return false;
      }
      if (data.revision > lock.revision) {
        if (lock.draft_id && data.draft_id === lock.draft_id) return false;
        return drafts.some(d => validDraft(d) && d.revision > lock.revision && (!lock.draft_id || d.draft_id !== lock.draft_id));
      }
      return false;
    }
    settle(p, receipt) {
      this.writeLock(p, null);
      const t = (zh, en) => this.text(zh, en);
      p.revising = false; p.comments = new Map();
      p.outcome = receipt.action === "approve" ? t("已确认，团队开始执行。", "Confirmed; the team is starting.") : receipt.action === "cancel" ? t("已取消，本轮结束，没有创建成员任务。", "Cancelled; the turn ended with no member tasks.") : t(`已提交修改意见，协调员正在重出第 ${receipt.next_revision || receipt.revision + 1} 版方案。`, `Changes sent; the coordinator is drafting revision ${receipt.next_revision || receipt.revision + 1}.`);
      if (p.draft) p.draft = { ...p.draft, state: receipt.state === "superseded" ? "superseded" : receipt.state };
      p.actions = []; p.stamp = ""; p.fetched = "";
      this.o.refresh?.();
    }
    async receipt(p, lock) {
      let response = null, data = null;
      try {
        response = await this.o.api(`/api/tasks/${encodeURIComponent(p.root)}/plan/decision/${encodeURIComponent(lock.request_id)}`);
        try { data = await response.json(); } catch { data = null; }
      } catch { response = null; }
      if (response?.ok) return this.validReceipt(data, p.root, lock) ? { kind: "receipt", data } : { kind: "mismatch" };
      return response?.status === 404 && data?.code === "plan_decision_not_found" ? { kind: "missing" } : { kind: "error" };
    }
    async latest(p) {
      try {
        const response = await this.o.api(`/api/tasks/${encodeURIComponent(p.root)}/plan`);
        const data = await response.json();
        return response.ok && data?.root_task_id === p.root && typeof data.draft_id === "string" ? data : null;
      } catch { return null; }
    }
    // GET only, never repeats the decision. No receipt is not proof it did not run (the POST may still be in flight):
    // the lock lifts on this request's receipt, or when the latest plan shows its revision can no longer be decided and
    // a second receipt read still finds nothing.
    async verify(p, automatic = false) {
      if (!p.lock || p.busy) return;
      const lock = p.lock;
      p.busy = "verify"; p.stamp = ""; if (!automatic) this.o.render?.();
      let result = await this.receipt(p, lock), latest = null;
      if (result.kind === "missing") {
        latest = await this.latest(p);
        if (latest && this.decided(latest, lock)) { result = await this.receipt(p, lock); if (result.kind === "missing") result = { kind: "moved" }; }
      }
      p.busy = ""; p.stamp = "";
      if (p.lock !== lock) { this.o.render?.(); return; }
      if (result.kind === "receipt") { this.settle(p, result.data); return; }
      if (result.kind === "moved") {
        this.writeLock(p, null);
        p.draft = latest; p.history = list(latest.history); p.actions = list(latest.allowed_actions); p.error = ""; p.fetched = "";
        p.outcome = this.text("这次操作没有生效：方案已被其他操作处理，已刷新为最新状态。", "This decision did not take effect: the plan was already handled elsewhere. Showing the latest state.");
        this.o.notice?.(p.outcome); this.o.refresh?.(); this.o.render?.(); return;
      }
      if (!automatic) {
        const text = result.kind === "missing" ? this.text("尚未找到这次操作的回执，方案仍待确认；请求可能仍在处理中，锁定保持，不会重发。稍后可再次核实，或停止本轮来放弃。", "No receipt for this decision yet and the plan still waits; the request may still be processing. The lock stays and nothing is re-sent. Check again later, or stop the turn to give up.")
          : result.kind === "mismatch" ? this.text("回执与这次操作不符，锁定保持不变。", "The receipt does not match this decision; the lock stays.")
          : this.text("暂时无法核实，锁定保持不变。", "Could not check right now; the lock stays.");
        this.o.notice?.(text, true);
      }
      this.o.render?.();
    }
  }

  window.BotsTeamPlanFirst = Object.freeze({ PlanFirst, availability, reasonText, requestID, REASONS });
})();
