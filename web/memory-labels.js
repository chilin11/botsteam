// One vocabulary for memory everywhere (chat bar, memory manager, handbook).
// Raw field values (employee, lesson, mem_…) are never shown as labels.
(function () {
  "use strict";
  const words = {
    confirmed: ["✓ 你已确认", "✓ Confirmed by you"],
    recorded: ["● Bot 记录（未验证）", "● Bot record (unverified)"],
    outdated: ["⚠ 可能过时", "⚠ Possibly outdated"],
    archived: ["▢ 已归档", "▢ Archived"],
    candidate: ["● 旧候选（不再提供）", "● Legacy candidate (no longer provided)"],
    handbook: ["项目手册", "Project handbook"],
    team: ["团队知识", "Team knowledge"],
    member: ["成员经验", "Member experience"],
    global: ["我的全局偏好", "My global preferences"],
    task: ["任务笔记", "Task note"],
    employeeCore: ["随身要点", "Core notes"],
    tier_summary: ["随身 · 带结论", "Core · with conclusion"],
    tier_title: ["随身 · 仅标题", "Core · title only"],
    autoSummary: ["自动摘取自正文", "Auto-excerpted from the text"],
    full: ["已提供全文", "Full text provided"],
    snippet: ["提供了结论和命中片段", "Conclusion and matching excerpt provided"],
    card: ["仅提供一句话结论", "One-line conclusion only"],
    summary: ["已提供：标题 + 一句话结论", "Provided: title + one-line conclusion"],
    title: ["仅提供标题", "Title only"],
    ref_only: ["仅提示存在（未提供内容）", "Existence hint only (no content)"],
    overflow: ["未能放入", "Not included"],
    pending: ["待下次对话送达", "Waiting for the next conversation"],
    unknown: ["尚无可靠送达记录", "No reliable delivery record yet"],
    recordedNow: ["本轮新记住", "Recorded this turn"],
    forgottenNow: ["本轮已归档", "Archived this turn"],
    restricted: ["其他项目的经验（仅提示存在，不显示标题）", "Experience from another project (existence only; title hidden)"],
    conclusionOnly: ["其他项目的随身要点（仅提供一句话结论）", "Core note from another project (conclusion only)"],
    unavailable: ["该参考已不可用", "This reference is no longer available"]
  };
  const kinds = { lesson: ["经验", "Lesson"], rule: ["规则", "Rule"], decision: ["决策", "Decision"], preference: ["偏好", "Preference"], convention: ["约定", "Convention"], architecture: ["架构说明", "Architecture"], "architecture-note": ["架构说明", "Architecture"], fact: ["事实", "Fact"] };
  const text = (key, english) => (words[key] || [key, key])[english ? 1 : 0];
  const archivedState = memory => ["stale", "rejected"].includes(memory?.verification) || memory?.state === "archived";
  // Badges in display order. Freshness adds a warning; archived replaces trust.
  function trust(memory, english) {
    if (archivedState(memory)) return [{ key: "archived", text: text("archived", english) }];
    const out = [];
    const verification = memory?.current_verification || memory?.verification;
    if (verification === "validated") out.push({ key: "confirmed", text: text("confirmed", english) });
    else if (verification === "candidate") out.push({ key: "candidate", text: text("candidate", english) });
    else if (verification === "recorded") out.push({ key: "recorded", text: text("recorded", english) });
    const fresh = memory?.freshness;
    if (fresh && (fresh.missing_paths?.length || fresh.unverified_days)) out.push({ key: "outdated", text: text("outdated", english) });
    return out;
  }
  function isHandbook(memory) { return memory?.scope === "project" && memory?.kind === "core" && (memory.current_verification || memory.verification) === "validated"; }
  // employee: optional display name for the owning or authoring Bot.
  function scope(memory, english, employee = "") {
    switch (memory?.scope) {
      case "project": return isHandbook(memory) ? text("handbook", english) : text("team", english);
      case "employee": return employee ? `${text("member", english)} · ${employee}` : text("member", english);
      case "global": return text("global", english);
      case "task": return text("task", english);
      default: return "";
    }
  }
  // Known categories get words; user-typed custom kinds are user text and stay as typed.
  function kind(value, english) {
    if (!value || value === "core") return "";
    return kinds[value] ? kinds[value][english ? 1 : 0] : String(value).slice(0, 64);
  }
  const count = value => Number.isInteger(value) && value > 0 ? value : 0;
  // Budgets and slot counts come from the server (handbook, core notes); nothing is hard-coded here.
  function limitText(reason, english, limits = {}) {
    const budget = count(limits.budget), max = count(limits.max);
    if (reason === "byte_budget") return budget ? (english ? `over the ${budget}-byte budget` : `超出 ${budget} 字节预算`) : (english ? "over the byte budget" : "超出字节预算");
    if (reason === "slot_limit") return max ? (english ? `beyond the ${max} slots` : `超出 ${max} 个格位`) : (english ? "beyond the slot limit" : "超出格位上限");
    return "";
  }
  const DELIVERIES = new Set(["full", "snippet", "card", "summary", "title", "ref_only", "pending", "unknown"]);
  function delivery(value, english, reason = "", limits) {
    if (value === "overflow") { const why = limitText(reason, english, limits); return `${text("overflow", english)}${why ? (english ? ": " : "：") + why : ""}`; }
    return DELIVERIES.has(value) ? text(value, english) : text("unknown", english);
  }
  // Core-note delivery in the receiving project, exactly as the server reported it.
  // tone: ok | degraded (amber) | muted (privacy, grey) | overflow | pending | unknown.
  function employeeDelivery(item, english, limits) {
    const p = (zh, en) => english ? en : zh, reason = item?.reason || "";
    switch (item?.delivery) {
      case "summary": return reason === "policy_summary" ? { tone: "muted", text: p("其他项目的经验：只提供一句话结论", "From another project: one-line conclusion only") } : { tone: "ok", text: text("summary", english) };
      case "title":
        if (reason === "byte_budget") return { tone: "degraded", text: p("预算不足，本次只提供标题", "Over budget: only the title is provided this time") };
        if (reason === "policy_summary") return { tone: "muted", text: p("其他项目的经验：只提供标题", "From another project: title only") };
        return { tone: "ok", text: p("已提供：仅标题（Bot 需要时再查全文）", "Provided: title only (the Bot reads the full text when needed)") };
      case "ref_only":
        if (reason === "policy_ref_only") return { tone: "muted", text: p("本项目只提示存在，不提供内容", "This project gets an existence hint only, no content") };
        return { tone: "degraded", text: p("预算不足，本次只提示存在", "Over budget: only an existence hint this time") };
      case "blocked": return { tone: "muted", text: p("本项目不提供（隐私设置：关闭）", "Not provided in this project (privacy: off)") };
      case "overflow": return { tone: "overflow", text: delivery("overflow", english, reason, limits) };
      case "pending": {
        const previous = count(item.provided_revision);
        return { tone: "pending", text: `${text("pending", english)}${previous ? p(`（上次提供 r${previous}）`, ` (last provided r${previous})`) : ""}` };
      }
      default: return { tone: "unknown", text: text("unknown", english) };
    }
  }
  const tier = (value, english) => value === "summary" || value === "title" ? text(`tier_${value}`, english) : "";
  // The server's effective conclusion: authored, or its own excerpt of the text. Never derived here.
  function effectiveSummary(memory) {
    const own = typeof memory?.summary === "string" ? memory.summary.trim() : "";
    const effective = typeof memory?.effective_summary === "string" ? memory.effective_summary.trim() : "";
    if (effective) return { text: effective, auto: memory.summary_source === "content_excerpt" };
    return own ? { text: own, auto: false } : null;
  }
  window.BotsTeamMemoryLabels = Object.freeze({ text, trust, scope, kind, delivery, employeeDelivery, limitText, tier, effectiveSummary, isHandbook });
})();
