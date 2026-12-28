// Per-turn verification evidence. Four sources stay apart and say where they
// come from: Go-observed commands (process status, not a test verdict), browser
// visits, review-gate verdicts, and member self-reports (never "verified").
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const { node } = window.BotsTeamDom;
  const POLL_MS = [4000, 6000, 10000, 15000, 30000], MAX_POLLS = 80;
  const arrays = ["observed_commands", "review_gates", "browser_checks", "self_reported"];

  function valid(data, taskID, projectID) {
    return !!data && typeof data === "object" && (!projectID || data.project_id === projectID) && (!taskID || typeof data.task_id === "string") && arrays.every(key => Array.isArray(data[key]));
  }

  // "" | restored | uncertain | pending | reconciled: files were restored after
  // the checks, a restore is unconfirmed on the server (uncertain) or in this
  // window (pending: applying, reply lost, needs reconciliation or being
  // re-read), or a reconciliation found nothing restored (reconciled). In every
  // case the checks describe older or unconfirmed content.
  function restoreState(data) {
    if (data?.local_restore_pending === true) return "pending";
    if (data?.restore_uncertain === true || data?.reverify_reason === "restore_uncertain") return "uncertain";
    if (data?.reverify_reason === "restored_after_verify" || Number(data?.restore_count) > 0) return "restored";
    if (data?.reverify_reason === "restore_reconciled" || data?.restore_reconciled === true) return "reconciled";
    return "";
  }
  // Cached evidence while this turn's restore outcome is not known: nothing in
  // it may read as a current approval until the server is asked again.
  function pendingView(data) {
    if (!data) return data;
    return { ...data, local_restore_pending: true, needs_reverify: true, review_gates: (data.review_gates || []).map(gate => gate?.verdict === "APPROVE" ? { ...gate, needs_reverify: true } : gate) };
  }

  // "" | approved | historical | reverify | changes | skipped | partial | running | unknown
  // "historical": an APPROVE that predates a restore — kept visible, no longer current.
  function gateState(data) {
    const gates = data?.review_gates || [], restored = restoreState(data);
    if (!gates.length) return "";
    if (gates.some(gate => gate.verdict === "CHANGES_REQUESTED" && gate.needs_reverify)) return "reverify";
    if (!restored && (data.needs_reverify || gates.some(gate => gate.needs_reverify))) return "reverify";
    if (gates.some(gate => !terminal(gate.status))) return "running";
    if (gates.some(gate => gate.status !== "completed" || !["APPROVE", "CHANGES_REQUESTED", "skipped"].includes(gate.verdict))) return "unknown";
    const approved = gates.some(gate => gate.verdict === "APPROVE");
    if (gates.some(gate => gate.verdict === "CHANGES_REQUESTED" && (!approved || gate.needs_reverify !== false))) return "changes";
    if (gates.some(gate => gate.verdict === "skipped")) return approved ? "partial" : "skipped";
    return restored ? "historical" : "approved";
  }

  function counts(data) {
    const commands = data?.observed_commands || [];
    return {
      commands: commands.length,
      running: commands.filter(item => item.status === "running").length,
      failed: commands.filter(item => item.status === "failed").length,
      unknown: commands.filter(item => item.status !== "running" && item.status !== "completed" && item.status !== "failed").length,
      browser: (data?.browser_checks || []).length,
      self: (data?.self_reported || []).length,
      gates: (data?.review_gates || []).length,
      gate: gateState(data),
      restore: restoreState(data)
    };
  }

  // Compact line under the Leader summary. Only an explicit APPROVE from the
  // review gate may read as "passed"; member reports never do.
  function summarize(data, english) {
    const t = (zh, en) => english ? en : zh, c = counts(data), parts = [];
    const restoreLabel = { restored: t("已还原 · 待复验", "Restored · re-check pending"), uncertain: t("还原待对账 · 待复验", "Restore unconfirmed · re-check pending"),
      pending: t("还原状态待确认 · 待核验", "Restore state unconfirmed · to be verified"), reconciled: t("还原已对账 · 待复验", "Restore reconciled · re-check pending") }[c.restore];
    if (!c.commands && !c.browser && !c.self && !c.gates) return restoreLabel ? { title: t("检查", "Checks"), meta: restoreLabel, tone: "attention", counts: c } : { title: t("本轮未记录检查", "No checks recorded this turn"), meta: "", tone: "neutral", counts: c };
    if (c.commands) {
      const extra = [c.running ? t(`${c.running} 项运行中`, `${c.running} running`) : "", c.failed ? t(`${c.failed} 项非零退出`, `${c.failed} non-zero exit`) : "", c.unknown ? t(`${c.unknown} 项状态未知`, `${c.unknown} unknown`) : ""].filter(Boolean);
      parts.push(t(`${c.commands} 项来自工具记录`, `${c.commands} from tool records`) + (extra.length ? t(`（${extra.join("，")}）`, ` (${extra.join(", ")})`) : ""));
    }
    if (c.browser) parts.push(t(`浏览器 ${c.browser} 次`, `Browser ${c.browser}×`));
    if (c.self) parts.push(t(`${c.self} 项成员自报`, `${c.self} member-reported`));
    const gate = { approved: t("审查 通过", "Review approved"), historical: historicalApproval(c.restore, english), reverify: t("审查 需修改 · 待复验", "Review: changes requested · re-check pending"), changes: t("审查 需修改", "Review: changes requested"),
      partial: t("部分审查已跳过", "Some reviews skipped"), skipped: t("审查 已跳过", "Review skipped"), running: t("审查 进行中", "Review in progress"), unknown: t("审查 结论未知", "Review verdict unknown") }[c.gate];
    if (gate) parts.push(gate);
    if (restoreLabel) parts.push(restoreLabel);
    const tone = restoreLabel || ["reverify", "changes", "unknown", "partial"].includes(c.gate) || c.failed ? "attention" : c.running || c.gate === "running" ? "running" : "neutral";
    return { title: t("检查", "Checks"), meta: parts.join(" · "), tone, counts: c };
  }

  // Why a "mark reviewed" deserves a second look, in the same honest terms as the
  // summary. Exit status 0 is never a pass; only a current APPROVE counts as one, so a
  // skipped, unknown, running, changes-requested or restored review is named here.
  function attention(data, english) {
    const t = (zh, en) => english ? en : zh, c = counts(data), reasons = [];
    if (c.failed) reasons.push(t(`${c.failed} 项命令非零退出`, `${c.failed} command${c.failed === 1 ? "" : "s"} exited non-zero`));
    if (c.unknown) reasons.push(t(`${c.unknown} 项命令状态未知`, `${c.unknown} command status${c.unknown === 1 ? "" : "es"} unknown`));
    if (c.running) reasons.push(t(`${c.running} 项命令仍在运行`, `${c.running} command${c.running === 1 ? "" : "s"} still running`));
    const gate = { reverify: t("审查要求修改，待复验", "review requested changes; re-check pending"), changes: t("审查要求修改", "review requested changes"), skipped: t("审查已跳过（不是批准）", "review was skipped (not an approval)"),
      partial: t("部分审查已跳过，不能视为全部批准", "some reviews were skipped; approval is incomplete"), running: t("审查仍在进行", "review still in progress"), unknown: t("审查结论未知", "review verdict unknown"), historical: t("审查批准发生在还原之前，待复验", "the approval predates a restore; re-check pending") }[c.gate];
    if (gate) reasons.push(gate);
    else if (c.restore) reasons.push(t("文件还原后检查待复验", "checks need re-checking after a restore"));
    if (data?.truncated) reasons.push(t("检查记录不完整", "check records are incomplete"));
    return reasons;
  }

  function commandStatus(item, english) {
    const t = (zh, en) => english ? en : zh;
    if (item.status === "running") return t("运行中", "Running");
    if (item.status === "completed") return t("退出码 0", "Exit 0");
    if (item.status === "failed") return Number.isInteger(item.exit_code) ? t(`退出码 ${item.exit_code}`, `Exit ${item.exit_code}`) : t("失败 · 退出码未知", "Failed · exit code unknown");
    return t("状态未知", "Status unknown");
  }
  function historicalApproval(restore, english) {
    const t = (zh, en) => english ? en : zh;
    if (restore === "pending" || restore === "uncertain") return t("审查 历史批准（还原状态待确认）", "Review: earlier approval (restore state unconfirmed)");
    if (restore === "reconciled") return t("审查 历史批准（对账后待复验）", "Review: earlier approval (re-check after reconciliation)");
    return t("审查 曾批准（还原前）", "Review approved before the restore");
  }
  function gateLabel(gate, english, restored = "") {
    const t = (zh, en) => english ? en : zh;
    if (!terminal(gate.status)) return t("审查进行中", "Review in progress");
    if (gate.status !== "completed") return t("结论未知", "Verdict unknown");
    if (gate.verdict === "APPROVE" && restored && gate.needs_reverify !== false) {
      if (restored === "pending" || restored === "uncertain") return t("历史结论：批准（还原状态待确认）· 待核验", "Earlier verdict: approve (restore state unconfirmed) · to be verified");
      if (restored === "reconciled") return t("历史结论：批准（对账前）· 待复验", "Earlier verdict: approve (before reconciliation) · re-check pending");
      return t("历史结论：批准（还原前）· 待复验", "Earlier verdict: approve (before the restore) · re-check pending");
    }
    if (gate.verdict === "APPROVE") return t("审查结论：批准", "Verdict: approve");
    if (gate.verdict === "CHANGES_REQUESTED") return gate.needs_reverify !== false ? t("要求修改 · 待复验", "Changes requested · re-check pending") : t("要求修改 · 已有后续批准", "Changes requested · later approved");
    if (gate.verdict === "skipped") return t("已跳过", "Skipped");
    return t("结论未知", "Verdict unknown");
  }
  const clock = (value, english) => { const at = Date.parse(value); return Number.isFinite(at) ? new Date(at).toLocaleString(english ? "en" : "zh", { hour12: false }) : ""; };
  const excerpt = (text, limit) => { const chars = Array.from(String(text || "").trim()); return chars.length > limit ? chars.slice(0, limit).join("") + "…" : chars.join(""); };

  // Rows are keyed so a background command finishing only rewrites its own
  // status text; nothing above it moves.
  function row(container, key, build) {
    const rows = container._rows || (container._rows = new Map());
    let item = rows.get(key);
    if (!item) { item = node("button", "turn-evidence-item"); item.type = "button"; rows.set(key, item); }
    build(item);
    return item;
  }
  function renderList(container, data, english, options = {}) {
    const t = (zh, en) => english ? en : zh, name = id => options.name?.(id) || id || t("未知成员", "Unknown member");
    const signature = JSON.stringify([english, arrays.map(key => data?.[key]), data?.truncated, data?.reverify_reason, data?.restore_count, data?.restored_paths, data?.restore_uncertain, data?.restore_reconciled, data?.local_restore_pending, data?.last_restored_at]);
    if (container._signature === signature) return;
    container._signature = signature;
    const sections = [], used = new Set();
    const keyed = (key, build) => { used.add(key); return row(container, key, build); };
    const inspect = (item, taskID) => { item.onclick = taskID && options.inspect ? () => options.inspect(taskID) : null; item.disabled = !taskID || !options.inspect; };
    const section = (kind, title, note, rows) => {
      if (!rows.length) return;
      const box = node("section", `turn-evidence-group is-${kind}`), head = node("h5", "turn-evidence-group-title", title), list = node("div", "turn-evidence-rows");
      box.appendChild(head); if (note) box.appendChild(node("p", "turn-evidence-note", note));
      list.append(...rows); box.appendChild(list); sections.push(box);
    };
    const c = counts(data);
    if (c.restore) {
      // The restore notice comes first; every record below stays as it was written.
      const paths = Array.isArray(data.restored_paths) ? data.restored_paths.filter(path => typeof path === "string") : [];
      const shown = paths.slice(0, 6).join(t("、", ", ")) + (paths.length > 6 ? t(` 等 ${paths.length} 个文件`, ` and ${paths.length - 6} more`) : "");
      const when = clock(data.last_restored_at, english);
      const box = node("section", "turn-evidence-group is-restore");
      box.appendChild(node("h5", "turn-evidence-group-title", {
        uncertain: t("还原待对账 · 待复验", "Restore unconfirmed · re-check pending"), pending: t("还原状态待确认 · 待核验", "Restore state unconfirmed · to be verified"),
        reconciled: t("还原已对账 · 待复验", "Restore reconciled · re-check pending") }[c.restore] || t("已还原 · 待复验", "Restored · re-check pending")));
      box.appendChild(node("p", "turn-evidence-note", c.restore === "uncertain"
        ? t("有一次还原尚未确认完成，文件现状未知。以下检查和审查结论描述的是还原前的内容，仅作历史记录；对账并重新验证后才能作为当前依据。", "A restore is not confirmed and the files’ state is unknown. The checks and verdicts below describe the content before it and are history only until reconciled and re-checked.")
        : c.restore === "pending"
        ? t("这一轮的还原正在进行、结果未知或待对账，文件现状尚未确认。以下检查和审查结论仅作历史记录，核验还原状态并重新验证后才能作为当前依据。", "A restore of this turn is running, has an unknown outcome or needs reconciliation, so the files’ state is unconfirmed. The checks and verdicts below are history only until the restore state is verified and they are re-checked.")
        : c.restore === "reconciled"
        ? t("一次未确认的还原已对账确认，没有文件被确认为已还原（未执行或被外部修改）。为保守起见，以下检查和审查结论仍需重新验证后才能作为当前依据。", "An unconfirmed restore was reconciled and no file was confirmed as restored (not applied or changed externally). To be safe, the checks and verdicts below need a new check before they count as current.")
        : t(`本轮之后有文件被还原${shown ? `（${shown}）` : ""}${when ? `，最近一次在 ${when}` : ""}。以下检查和审查结论描述的是还原前的内容，原记录保留可见，但不再代表当前文件，需要重新验证。`, `Files of this turn were restored afterwards${shown ? ` (${shown})` : ""}${when ? `, last at ${when}` : ""}. The checks and verdicts below describe the earlier content; they stay visible as history but no longer vouch for the current files.`)));
      sections.push(box);
    }
    section("commands", t(`工具观测命令 · ${c.commands}`, `Observed commands · ${c.commands}`), t("来自工具记录。退出码只代表进程状态，不代表测试套件通过。", "From tool records. An exit code is process status, not a test-suite verdict."),
      (data?.observed_commands || []).map((item, index) => keyed(`cmd:${item.job_id || `${item.task_id}:${item.run_id}:${item.start_event_id || item.end_event_id || index}`}`, button => {
        const status = commandStatus(item, english);
        button.dataset.status = item.status || "unknown";
        button.replaceChildren(node("span", "turn-evidence-status", status), node("code", "turn-evidence-command", item.command || t("（命令不可用）", "(command unavailable)")), node("span", "turn-evidence-who", [name(item.employee_id), item.background ? t("后台", "background") : "", item.source === "command_job" ? t("命令任务记录", "command job record") : t("工具事件", "tool event")].filter(Boolean).join(" · ")));
        button.setAttribute("aria-label", `${status} · ${item.command || ""} · ${name(item.employee_id)} · ${t("查看执行现场", "View execution")}`);
        inspect(button, item.task_id);
      })));
    section("browser", t(`浏览器访问 · ${c.browser}`, `Browser visits · ${c.browser}`), t("来自工具记录，仅记录访问，未保留截图。", "From tool records: visits only, no screenshots retained."),
      (data?.browser_checks || []).map((item, index) => keyed(`web:${item.event_id || index}`, button => {
        const shot = item.screenshot_retained ? t("已保留截图", "screenshot retained") : t("未保留截图", "no screenshot");
        button.dataset.status = "browser";
        button.replaceChildren(node("span", "turn-evidence-status", item.action || t("访问", "visit")), node("span", "turn-evidence-url", item.url || t("未记录地址", "address not recorded")), node("span", "turn-evidence-who", [name(item.employee_id), clock(item.at, english), shot].filter(Boolean).join(" · ")));
        button.setAttribute("aria-label", `${item.action || ""} · ${item.url || ""} · ${name(item.employee_id)} · ${t("查看执行现场", "View execution")}`);
        inspect(button, item.task_id);
      })));
    const historyNote = c.restore === "pending" || c.restore === "uncertain" ? t("还原状态尚未确认，批准保留为历史记录；确认现场并重新审查前不代表当前文件。", "The restore state is unconfirmed; the approval is kept as history and does not vouch for the current files until they are checked and reviewed again.")
      : c.restore === "reconciled" ? t("批准发生在对账之前，保留为历史记录；为保守起见需要重新审查。", "The approval predates the reconciliation and is kept as history; to be safe it needs a new review.")
      : t("批准发生在还原之前，保留为历史记录；还原后的文件需要重新审查。", "The approval predates the restore and is kept as history; the restored files need a new review.");
    section("review", t(`审查门 · ${c.gates}`, `Review gate · ${c.gates}`), c.gate === "reverify" ? t("需针对原问题复验并批准。其他任务通过审查不会解除此提醒。", "The original finding needs a re-check. Approval of an unrelated task does not clear it.") : c.gate === "historical" ? historyNote : "",
      (data?.review_gates || []).map((item, index) => keyed(`gate:${item.task_id || index}`, button => {
        const label = gateLabel(item, english, c.restore);
        button.dataset.status = item.needs_reverify ? "reverify" : item.status === "completed" && item.verdict === "APPROVE" ? "approved" : "review";
        button.replaceChildren(node("span", "turn-evidence-status", label), node("span", "turn-evidence-reason", item.reason || t("未给出理由", "No reason given")), node("span", "turn-evidence-who", [name(item.employee_id), clock(item.at, english)].filter(Boolean).join(" · ")));
        button.setAttribute("aria-label", `${label} · ${name(item.employee_id)} · ${t("查看审查原文", "View review")}`);
        inspect(button, item.task_id);
      })));
    section("self", t(`成员自报 · ${c.self}`, `Member reports · ${c.self}`), t("成员自己写的检查说明，未经工具独立核对。", "Written by the member; not independently checked by tools."),
      (data?.self_reported || []).map((item, index) => keyed(`self:${item.task_id || index}`, button => {
        button.dataset.status = "self";
        const quote = node("q", "turn-evidence-quote", excerpt(item.test_evidence, 280));
        button.replaceChildren(node("span", "turn-evidence-status", t("成员自报", "Member report")), quote, node("span", "turn-evidence-who", name(item.employee_id)));
        button.setAttribute("aria-label", `${t("成员自报，未独立验证", "Member report, not independently checked")} · ${name(item.employee_id)} · ${t("查看成员原文", "View the member's text")}`);
        inspect(button, item.task_id);
      })));
    for (const key of [...(container._rows?.keys() || [])]) if (!used.has(key)) container._rows.delete(key);
    if (!sections.length) sections.push(node("p", "turn-evidence-note", t("本轮未记录命令、浏览器访问、审查或成员自报的检查。", "No commands, browser visits, reviews or member-reported checks were recorded this turn.")));
    if (data?.truncated) sections.push(node("p", "turn-evidence-note", t("工具事件超过读取上限，以上可能不完整。", "Tool events exceeded the read limit; this list may be incomplete.")));
    container.replaceChildren(...sections);
  }

  const hasRunning = data => (data?.observed_commands || []).some(item => item.status === "running") || (data?.review_gates || []).some(gate => !terminal(gate.status));

  class TurnEvidence {
    // options: api(url), project(), scope(), language(), name(employeeID), inspect(taskID),
    // restorePending(rootID) -> a restore of that turn is applying, lost or awaiting reconciliation
    constructor(options) { this.o = options; this.cards = new Map(); this.scope = ""; this.epoch = 0; }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    reset() {
      const scope = this.o.scope?.() || this.o.project()?.id || "";
      if (scope === this.scope) return;
      for (const entry of this.cards.values()) clearTimeout(entry.timer);
      this.cards.clear(); this.scope = scope; this.epoch++;
    }
    async fetch(taskID, projectID = this.o.project()?.id || "") {
      const response = await this.o.api(`/api/tasks/${encodeURIComponent(taskID)}/evidence?project_id=${encodeURIComponent(projectID)}`);
      const data = await response.json();
      if (!response.ok) throw new Error(data?.error || `HTTP ${response.status}`);
      if (!valid(data, taskID, projectID)) throw new Error("Evidence belongs to a different task or project");
      return data;
    }
    card(group) {
      this.reset();
      if (!group.root || group.root.parent_id || !terminal(group.root.status) || !group.children.every(task => terminal(task.status))) return null;
      const stamp = [group.root, ...group.children].map(task => `${task.id}:${task.status}:${task.updated_at || ""}`).sort().join("|");
      let entry = this.cards.get(group.id);
      if (!entry) {
        const el = node("details", "turn-evidence"), head = node("summary", "turn-evidence-head"), title = node("span", "turn-evidence-title"), meta = node("span", "turn-evidence-meta"), body = node("div", "turn-evidence-body");
        el.hidden = true; el.open = false; el.dataset.parentTaskId = group.id; head.append(title, meta); el.append(head, body);
        entry = { id: group.id, el, title, meta, body, stamp, data: null, polls: 0 };
        el.addEventListener("toggle", () => { if (el.open) this.render(entry); });
        this.cards.set(group.id, entry);
        if (this.cards.size > 128) { const key = this.cards.keys().next().value; clearTimeout(this.cards.get(key).timer); this.cards.delete(key); }
      }
      if (entry.stamp !== stamp) { clearTimeout(entry.timer); entry.timer = null; entry.stamp = stamp; entry.error = ""; entry.polls = 0; entry.stale = true; }
      if ((!entry.data || entry.stale) && !entry.timer && !entry.error) this.load(group.id, entry);
      this.render(entry);
      return entry.el;
    }
    // A restore (or its reconciliation) changes what the checks still prove
    // without changing any task: read this turn's evidence again.
    // Until the new reply arrives the cached checks are shown as unconfirmed.
    invalidate(rootID) {
      const entry = this.cards.get(rootID);
      if (!entry) return false;
      clearTimeout(entry.timer); entry.timer = null; entry.error = ""; entry.polls = 0; entry.stale = true; entry.rev = (entry.rev || 0) + 1; entry.loading = "";
      entry.revalidating = !!entry.data;
      this.render(entry);
      this.load(rootID, entry);
      return true;
    }
    // The restore lock of a turn changed (TurnRestore.on). Becoming unconfirmed
    // downgrades the cached approval at once; settling re-reads the server.
    // rootID "*": a project-wide block was released.
    restoreChanged(rootID) {
      if (rootID === "*") {
        for (const [id, entry] of [...this.cards]) if (entry.restorePending || restoreState(entry.data) === "uncertain") { entry.restorePending = !!this.o.restorePending?.(id); this.invalidate(id); }
        return;
      }
      const entry = this.cards.get(rootID);
      if (!entry) return;
      const pending = !!this.o.restorePending?.(rootID);
      if (pending === !!entry.restorePending) { this.render(entry); return; }
      entry.restorePending = pending;
      if (pending) this.render(entry); else this.invalidate(rootID);
    }
    // After an event-stream reconnect: re-read the turns on screen plus any turn
    // whose restore events were replayed, since replay never invalidates.
    refresh(ids = []) {
      this.reset();
      const wanted = new Set(ids);
      for (const [id, entry] of [...this.cards]) if (wanted.has(id) || (entry.data || entry.error) && entry.el.isConnected !== false) this.invalidate(id);
    }
    pending(entry) { return !!entry.revalidating || !!this.o.restorePending?.(entry.id); }
    async load(id, entry) {
      const key = `${entry.stamp}#${entry.rev || 0}`;
      if (entry.loading === key) return;
      const scope = this.scope, epoch = this.epoch, stamp = entry.stamp, rev = entry.rev || 0, project = this.o.project()?.id || "";
      const current = () => this.epoch === epoch && this.scope === scope && this.cards.get(id) === entry && entry.stamp === stamp && (entry.rev || 0) === rev;
      entry.loading = key;
      try {
        const data = await this.fetch(id, project);
        if (!current()) return;
        entry.data = data; entry.error = ""; entry.stale = false; entry.revalidating = false; entry.lost = false;
        // A background command may exit after the turn settled: re-read until
        // nothing is running, then stop. Each update rewrites text in place.
        if (hasRunning(data) && entry.polls < MAX_POLLS) {
          const delay = POLL_MS[Math.min(entry.polls, POLL_MS.length - 1)]; entry.polls++;
          entry.timer = setTimeout(() => { entry.timer = null; if (current()) { entry.loading = ""; this.load(id, entry); } }, delay);
        }
      } catch (error) {
        if (!current()) return;
        // A failed re-read never falls back to the earlier (possibly approved) reply.
        entry.lost = entry.lost || !!entry.data; entry.data = null; entry.revalidating = false;
        entry.error = error.message || String(error);
      } finally { if (entry.loading === key) entry.loading = ""; if (current()) this.render(entry); }
    }
    render(entry) {
      const english = this.o.language() === "en";
      if (!entry.data) {
        entry.el.hidden = !entry.error;
        entry.title.textContent = this.text("检查", "Checks");
        entry.meta.textContent = !entry.error ? "" : entry.lost ? this.text("读取失败 · 状态未知", "Failed to load · state unknown") : this.text("读取失败", "Failed to load");
        entry.meta.dataset.tone = entry.title.dataset.tone = entry.lost ? "attention" : "neutral"; entry.meta.hidden = !entry.error;
        if (entry.error) {
          const retry = node("button", "text-btn", this.text("重新读取", "Retry")); retry.type = "button";
          retry.addEventListener("click", () => { entry.error = ""; this.load(entry.id, entry); });
          const notes = [node("p", "turn-evidence-note", entry.error)];
          if (entry.lost) notes.push(node("p", "turn-evidence-note", this.text("未能重新读取本轮检查，此前显示的检查与审查结论可能已过期，不作为当前依据。", "This turn’s checks could not be read again. The checks and verdicts shown before may be out of date and no longer count as current.")));
          entry.body.replaceChildren(...notes, retry); entry.body._signature = ""; entry.body._rows = null;
        }
        return;
      }
      const data = this.pending(entry) ? pendingView(entry.data) : entry.data, view = summarize(data, english);
      entry.el.hidden = false;
      if (entry.title.textContent !== view.title) entry.title.textContent = view.title;
      if (entry.meta.textContent !== view.meta) entry.meta.textContent = view.meta;
      entry.meta.dataset.tone = entry.title.dataset.tone = view.tone;
      entry.meta.hidden = !view.meta;
      if (entry.el.open) renderList(entry.body, data, english, { name: this.o.name, inspect: this.o.inspect });
    }
  }
  TurnEvidence.pendingView = pendingView;
  TurnEvidence.summarize = summarize;
  TurnEvidence.attention = attention;
  TurnEvidence.renderList = renderList;
  TurnEvidence.counts = counts;
  TurnEvidence.gateState = gateState;
  TurnEvidence.restoreState = restoreState;
  TurnEvidence.hasRunning = hasRunning;
  TurnEvidence.valid = valid;
  window.BotsTeamTurnEvidence = TurnEvidence;
})();
