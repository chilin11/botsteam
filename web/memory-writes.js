// Honest memory write results. The server's code is the only truth: created,
// replaced, unchanged, duplicate_archived, or 409 conflict. A conflict keeps the
// user's input; nothing is retried or silently overwritten.
(function () {
  "use strict";
  const pick = (english, zh, en) => english ? en : zh;
  // HTTP errors are values, not exceptions; only a lost response throws.
  async function request(api, url, options) {
    const response = await api(url, options);
    const data = await response.json().catch(() => ({}));
    return { ok: response.ok, status: response.status, data: data && typeof data === "object" ? data : {} };
  }
  function editorName(editor, english, employeeName) {
    if (!editor || typeof editor !== "object") return "";
    if (editor.type === "user") return pick(english, "你（在别处）", "you (elsewhere)");
    if (editor.type === "bot") { const name = editor.employee_id ? employeeName?.(editor.employee_id) || "" : ""; return name ? pick(english, `Bot「${name}」`, `Bot “${name}”`) : pick(english, "某个 Bot", "a Bot"); }
    return "";
  }
  const TIERS = { summary: ["带结论档", "with-conclusion tier"], title: ["仅标题档", "title-only tier"], total: ["随身要点", "core notes"] };
  // Structured 400 reasons from the server; the raw error text is not parsed.
  const INVALID = {
    summary_too_long: ["一句话结论超过 120 字，请缩短后再保存。", "The one-line conclusion is over 120 characters; shorten it and save again."],
    summary_invalid: ["一句话结论只能是单行的一句话。", "The conclusion must be a single sentence on one line."],
    summary_sync_required: ["正文已修改，结论还是旧的：请更新结论，或勾选“结论仍然准确”。", "The text changed but the conclusion did not: update it, or tick “The conclusion is still accurate”."],
    invalid_pin_tier: ["只有成员经验的有效记录可以设为随身要点。", "Only active member experience can become a core note."],
    invalid_pin_transition: ["调整随身档位和确认要分开操作。", "Changing the core tier and confirming are separate steps."],
    possible_credential: ["内容疑似包含密钥或凭据，已拒绝保存；请删除后再试。", "The text seems to contain a secret or credential and was not saved; remove it and try again."]
  };
  // Returns {code, message, conflict?, reason?, field?}. code is one of the five results, "invalid" or "error".
  // context.employee: display name of the Bot whose core notes are concerned.
  function outcome(result, english, employeeName, context = {}) {
    const data = result?.data || {}, revision = Number.isInteger(data.revision) ? data.revision : 0;
    if (result?.status === 409) {
      const reason = ["revision_mismatch", "core_limit", "employee_core_limit", "duplicate_target", "inactive"].includes(data.reason) ? data.reason : "revision_mismatch";
      const current = Number.isInteger(data.current_revision) ? data.current_revision : 0, who = editorName(data.editor, english, employeeName);
      const limit = Number.isInteger(data.limit) && data.limit > 0 ? data.limit : 0, tier = TIERS[data.tier] ? data.tier : "total", bot = context.employee || pick(english, "这个 Bot", "this Bot");
      const kept = pick(english, "你的输入已保留。", "Your input is kept.");
      const message = {
        revision_mismatch: pick(english, `保存未生效：这条记录已${current ? `在 r${current} ` : ""}被${who || "他人"}修改。`, `Not saved: this record was changed${current ? ` (now r${current})` : ""}${who ? ` by ${who}` : ""}.`),
        core_limit: pick(english, `保存未生效：项目手册已满${limit ? `（${limit} 条）` : ""}。请先移出一条，或改写现有条目。`, `Not saved: the project handbook is full${limit ? ` (${limit} items)` : ""}. Remove one or rewrite an existing item first.`),
        employee_core_limit: pick(english, `保存未生效：${bot} 的${TIERS[tier][0]}已满${limit ? `（${limit} 条）` : ""}。请先降级或取消一条。`, `Not saved: the ${TIERS[tier][1]} of ${bot} is full${limit ? ` (${limit} items)` : ""}. Downgrade or remove one first.`),
        duplicate_target: pick(english, "保存未生效：修改后的内容与另一条有效记录重复，原记录保持不变。", "Not saved: the new content duplicates another active record; the original is unchanged."),
        inactive: pick(english, "保存未生效：这条记录已归档或停用，不能再修改。", "Not saved: this record is archived or inactive and can no longer be changed.")
      }[reason];
      return { code: "conflict", message: `${message}${english ? " " : ""}${kept}`, conflict: { reason, current, editor: data.editor || null, tier, limit } };
    }
    if (result?.status === 400 && INVALID[data.reason]) return { code: "invalid", reason: data.reason, field: typeof data.field === "string" ? data.field : "", message: `${pick(english, "保存未生效：", "Not saved: ")}${INVALID[data.reason][english ? 1 : 0]}${english ? " " : ""}${pick(english, "你的输入已保留。", "Your input is kept.")}` };
    if (!result?.ok) return { code: "error", message: `${pick(english, "操作失败：", "Operation failed: ")}${data.error || `HTTP ${result?.status || 0}`}${result?.status >= 500 ? pick(english, "（不会自动重试）", " (nothing is retried)") : ""}` };
    switch (data.code) {
      case "created": return { code: "created", message: pick(english, `已创建新记录（r${revision || 1}）。`, `Created a new record (r${revision || 1}).`) };
      case "replaced":
        if (data.change_type === "content" && (data.pin_tier === "summary" || data.pin_tier === "title")) return { code: "replaced", message: pick(english, `已替换为新版本 r${revision}，随身位置保留；原记录已归档，归档不撤回已有历史。`, `Replaced with a new version r${revision}; its core-note place is kept. The old record is archived; history is not withdrawn.`) };
        if (data.change_type === "content") return { code: "replaced", message: pick(english, `已替换为新版本（r${revision}），原记录已归档；归档不撤回已有历史。`, `Replaced with a new version (r${revision}); the old record is archived. History is not withdrawn.`) };
        if (data.change_type === "metadata") return { code: "replaced", message: pick(english, `已更新为 r${revision}（正文不变）。`, `Updated to r${revision} (text unchanged).`) };
        return { code: "replaced", message: pick(english, `已更新为 r${revision}。`, `Updated to r${revision}.`) };
      case "unchanged": return { code: "unchanged", message: pick(english, "与当前版本完全相同，没有做任何修改。", "Identical to the current version; nothing was changed.") };
      case "duplicate_archived": return { code: "duplicate_archived", message: pick(english, "与一条已归档的记录相同：没有新建，也没有重新启用它。如需恢复，请改写后再保存。", "Matches an archived record: nothing was created and it was not re-enabled. Rewrite it to restore.") };
      default: return { code: "error", message: pick(english, "服务器没有返回可确认的结果，请刷新核对，不会自动重试。", "The server did not return a confirmable result. Refresh to check; nothing is retried.") };
    }
  }
  const aliasList = value => (Array.isArray(value) ? value : String(value || "").split(/\r?\n/)).map(item => String(item).trim()).filter(Boolean);
  const sameList = (a, b) => a.length === b.length && a.every((item, index) => item === b[index]);
  // One-line conclusion: counted in Unicode code points after trimming, never cut silently.
  const SUMMARY_MAX = 120;
  const summaryText = value => String(value ?? "").trim();
  const summaryLength = value => Array.from(summaryText(value)).length;
  // Mirrors the server's ContentKey comparison closely enough for the prompt: whitespace-only edits are not text changes.
  const sameText = (a, b) => String(a ?? "").trim().replace(/\s+/g, " ") === String(b ?? "").trim().replace(/\s+/g, " ");
  // drift: the text changed, the record had a conclusion and it was left as it was — the user must
  // edit it or confirm it (summary_confirmed). suggest: a legacy record without one; advice only.
  function summaryCheck(original, form) {
    const length = summaryLength(form.summary), next = summaryText(form.summary), before = summaryText(original?.summary);
    const changed = !!original && !sameText(form.content, original.content);
    return { length, max: SUMMARY_MAX, tooLong: length > SUMMARY_MAX, drift: changed && !!before && next === before, suggest: changed && !before && !next };
  }
  // A correction whose text is unchanged is a metadata update on the same record
  // (PATCH, same ID, revision + 1). Only a text change replaces the record.
  function plan(original, form) {
    if (!original || form.content !== original.content) return { kind: "content" };
    const body = { project_id: original.project_id || "", expected_revision: original.revision };
    if (form.title !== original.title) body.title = form.title;
    if (form.summary !== undefined && summaryText(form.summary) !== summaryText(original.summary)) body.summary = summaryText(form.summary);
    if (form.kind !== original.kind) body.kind = form.kind;
    if (form.evidence.trim()) body.evidence = form.evidence;
    const aliases = aliasList(form.aliases);
    if (!sameList(aliases, aliasList(original.aliases))) body.aliases = aliases;
    if (form.confirm) body.confirm = true;
    return { kind: "metadata", url: `/api/memories/${encodeURIComponent(original.id)}/metadata`, body };
  }
  // Pin to / remove from the project handbook: a CAS metadata update only.
  function pin(api, memory, inHandbook) {
    const body = { project_id: memory.project_id || "", expected_revision: memory.revision, kind: inHandbook ? "core" : "lesson" };
    if (inHandbook && memory.verification !== "validated") body.confirm = true;
    return request(api, `/api/memories/${encodeURIComponent(memory.id)}/metadata`, { method: "PATCH", body });
  }
  // Core-note tier ("summary" | "title" | "" to remove): a CAS metadata update that never confirms.
  function tier(api, memory, value) {
    const body = { project_id: memory.project_id || "", expected_revision: memory.revision, pin_tier: value === "summary" || value === "title" ? value : "" };
    return request(api, `/api/memories/${encodeURIComponent(memory.id)}/metadata`, { method: "PATCH", body });
  }
  // Explicit confirmation only: text, tier and everything else stay as they are.
  function confirm(api, memory) {
    return request(api, `/api/memories/${encodeURIComponent(memory.id)}/metadata`, { method: "PATCH", body: { project_id: memory.project_id || "", expected_revision: memory.revision, confirm: true } });
  }
  window.BotsTeamMemoryWrites = Object.freeze({ request, outcome, plan, pin, tier, confirm, summaryCheck, summaryLength, SUMMARY_MAX, aliasList, editorName });
})();
