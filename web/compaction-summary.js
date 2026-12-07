// Compaction summary bars (compaction_summary events). One collapsed bar per
// compaction at a message boundary; never inserted into text that is streaming.
(function () {
  "use strict";
  const STATES = new Set(["completed", "failed", "aborted"]), TRIGGERS = new Set(["manual", "threshold", "overflow", "idle"]);
  const expanded = new Set(); // session-scoped, like reply-fold
  const node = (tag, cls, text) => { const el = document.createElement(tag); if (cls) el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  const count = value => Number.isSafeInteger(value) && value >= 0 ? value : null;
  const prose = value => typeof value === "string" && value.trim() ? value : null;
  // Server DTO v1; unknown values are not zero and never become markup.
  function parse(payload) {
    let d;
    try { d = typeof payload === "string" ? JSON.parse(payload) : payload; } catch { return null; }
    if (!d || d.v !== 1 || typeof d.compaction_id !== "string" || !d.compaction_id || d.compaction_id.length > 256 || !STATES.has(d.state)) return null;
    return { id: d.compaction_id, state: d.state, trigger: TRIGGERS.has(d.trigger) ? d.trigger : "manual", engine: typeof d.engine === "string" ? d.engine.slice(0, 64) : "",
      summary: prose(d.summary_md), notes: prose(d.retention_notes), before: count(d.tokens_before), after: count(d.estimated_tokens_after),
      truncated: d.truncated === true, error: typeof d.error_code === "string" ? d.error_code.slice(0, 128) : "" };
  }
  const tokens = n => n >= 1000 ? `${(n / 1000).toFixed(n >= 100000 ? 0 : 1)}k` : String(n);
  const clock = value => { const at = new Date(value); return Number.isFinite(at.getTime()) ? `${String(at.getHours()).padStart(2, "0")}:${String(at.getMinutes()).padStart(2, "0")}` : ""; };
  const redact = text => window.BotsTeamActivity?.redact ? window.BotsTeamActivity.redact(text) : text;
  const REASONS = { legacy_compaction_unavailable: ["旧记录没有可用结果", "the old record has no usable result"], cancelled: ["已取消", "cancelled"], aborted: ["已取消", "cancelled"] };
  function headline(item, en) {
    const t = (zh, eng) => en ? eng : zh, d = item.data;
    if (d.state !== "completed") {
      const reason = d.state === "aborted" ? REASONS.aborted : REASONS[d.error] || [d.error || "未知原因", d.error || "unknown reason"];
      return t(`压缩未完成：${reason[0]}`, `Compaction did not complete: ${reason[1]}`);
    }
    if (!d.summary) return t("已压缩 · 摘要不可用", "Compacted · summary unavailable");
    const auto = d.trigger !== "manual";
    const numbers = d.before !== null && d.after !== null ? ` · ${tokens(d.before)} → ~${tokens(d.after)} tokens` : "";
    const at = clock(item.time);
    return `${t(auto ? "自动 · 已压缩上下文" : "已压缩上下文", auto ? "Auto-compacted context" : "Compacted context")}${numbers}${at ? ` · ${at}` : ""}`;
  }
  function bar(item, en, onToggle) {
    const t = (zh, eng) => en ? eng : zh, d = item.data, key = item.key, open = expanded.has(key);
    const expandable = d.state === "completed" && !!d.summary;
    const row = node("div", `compaction-bar${d.state === "completed" ? "" : " is-error"}${open && expandable ? " is-open" : ""}`);
    row.dataset.compactionId = d.id;
    const heading = node(expandable ? "button" : "div", "activity-heading compaction-heading");
    heading.append(node("span", "activity-mark", d.state === "completed" ? "✻" : "✕"), node("strong", "", headline(item, en)));
    if (d.engine === "antigravity") heading.title = t("使用 Antigravity 原生压缩", "Antigravity native compaction");
    if (expandable) {
      heading.type = "button"; heading.setAttribute("aria-expanded", String(open));
      heading.append(node("span", "activity-chevron", open ? "▾" : "▸"));
      heading.addEventListener("click", () => { if (expanded.has(key)) expanded.delete(key); else expanded.add(key); onToggle(); });
    } else if (d.state !== "completed") heading.setAttribute("role", "note");
    row.appendChild(heading);
    if (!expandable || !open) return row;
    const body = node("div", "compaction-body"), summary = node("div", "compaction-summary message-markdown"), text = redact(d.summary);
    if (window.BotsTeamMessages?.render) window.BotsTeamMessages.render(summary, text, { english: en }); else summary.textContent = text;
    body.appendChild(summary);
    if (d.notes) { const notes = node("p", "compaction-notes"); notes.append(node("strong", "", t("保留重点：", "Kept focus: ")), document.createTextNode(redact(d.notes))); body.appendChild(notes); }
    if (d.truncated) body.appendChild(node("p", "compaction-note", t("摘要过长，已截断显示。", "Summary was truncated for display.")));
    const actions = node("div", "compaction-actions"), copy = node("button", "text-btn", t("复制摘要", "Copy summary")), status = node("span", "compaction-copy-status");
    copy.type = "button"; status.setAttribute("role", "status");
    copy.addEventListener("click", async () => {
      try { await navigator.clipboard.writeText(text); status.textContent = t("已复制", "Copied"); }
      catch { status.textContent = t("无法复制", "Couldn't copy"); }
    });
    actions.append(copy, status); body.appendChild(actions);
    body.appendChild(node("p", "compaction-note", t("以上历史仍可查看，但模型此后只看到这份摘要和之后的消息。", "Earlier history stays visible, but from here the model only sees this summary and later messages.")));
    row.appendChild(body);
    return row;
  }
  // Bars before a reply's words (compacted before it answered) and after them
  // (manual/idle or in-turn). "After" bars wait until the reply stops streaming.
  function render(ref, entry, en) {
    const items = Array.isArray(entry.compactions) ? entry.compactions : [];
    const streaming = ["pending", "running"].includes(entry.status) && entry.latest !== false;
    const groups = { before: items.filter(item => item.position === "before"), after: streaming ? [] : items.filter(item => item.position !== "before") };
    const stamp = JSON.stringify([en, streaming, items.map(item => [item.key, item.eventID, expanded.has(item.key)])]);
    if (ref._compactionStamp === stamp) return;
    ref._compactionStamp = stamp;
    for (const side of ["before", "after"]) {
      const slotKey = side === "before" ? "compactionBefore" : "compactionAfter";
      if (!groups[side].length && !ref[slotKey]) continue;
      if (!ref[slotKey]) {
        ref[slotKey] = node("div", `compaction-bars compaction-${side}`);
        const anchor = side === "before" ? ref.sumContent?.parentElement : ref.actions;
        ref.card.insertBefore(ref[slotKey], anchor && anchor.parentElement === ref.card ? anchor : null);
      }
      const slot = ref[slotKey];
      slot.hidden = !groups[side].length;
      slot.replaceChildren(...groups[side].map(item => bar(item, en, () => { ref._compactionStamp = ""; render(ref, entry, en); })));
    }
  }
  window.BotsTeamCompactionSummary = Object.freeze({ parse, render, headline, expanded });
})();
