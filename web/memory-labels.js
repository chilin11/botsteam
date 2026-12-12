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
    full: ["已提供全文", "Full text provided"],
    card: ["仅提供摘要", "Summary only"],
    ref_only: ["仅提示存在（未提供内容）", "Existence hint only (no content)"],
    overflow: ["未能放入", "Not included"],
    byte_budget: ["超出 2048 字节预算", "over the 2048-byte budget"],
    slot_limit: ["超出 8 个格位", "beyond the 8 slots"],
    pending: ["待下次对话送达", "Waiting for the next conversation"],
    unknown: ["尚无可靠送达记录", "No reliable delivery record yet"],
    recordedNow: ["本轮新记住", "Recorded this turn"],
    forgottenNow: ["本轮已归档", "Archived this turn"],
    restricted: ["其他项目的经验（仅提示存在，不显示标题）", "Experience from another project (existence only; title hidden)"],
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
  function delivery(value, english, reason = "") {
    if (value === "overflow") return `${text("overflow", english)}${reason && words[reason] ? (english ? ": " : "：") + text(reason, english) : ""}`;
    return words[value] ? text(value, english) : text("unknown", english);
  }
  window.BotsTeamMemoryLabels = Object.freeze({ text, trust, scope, kind, delivery, isHandbook });
})();
