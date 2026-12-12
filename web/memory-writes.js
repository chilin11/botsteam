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
  // Returns {code, message, conflict?}. code is one of the five results, or "error".
  function outcome(result, english, employeeName) {
    const data = result?.data || {}, revision = Number.isInteger(data.revision) ? data.revision : 0;
    if (result?.status === 409) {
      const reason = ["revision_mismatch", "core_limit", "duplicate_target", "inactive"].includes(data.reason) ? data.reason : "revision_mismatch";
      const current = Number.isInteger(data.current_revision) ? data.current_revision : 0, who = editorName(data.editor, english, employeeName);
      const kept = pick(english, "你的输入已保留。", "Your input is kept.");
      const message = {
        revision_mismatch: pick(english, `保存未生效：这条记录已${current ? `在 r${current} ` : ""}被${who || "他人"}修改。`, `Not saved: this record was changed${current ? ` (now r${current})` : ""}${who ? ` by ${who}` : ""}.`),
        core_limit: pick(english, "保存未生效：项目手册已满 8 条。请先移出一条，或改写现有条目。", "Not saved: the project handbook is full (8 items). Remove one or rewrite an existing item first."),
        duplicate_target: pick(english, "保存未生效：修改后的内容与另一条有效记录重复，原记录保持不变。", "Not saved: the new content duplicates another active record; the original is unchanged."),
        inactive: pick(english, "保存未生效：这条记录已归档或停用，不能再修改。", "Not saved: this record is archived or inactive and can no longer be changed.")
      }[reason];
      return { code: "conflict", message: `${message}${english ? " " : ""}${kept}`, conflict: { reason, current, editor: data.editor || null } };
    }
    if (!result?.ok) return { code: "error", message: `${pick(english, "操作失败：", "Operation failed: ")}${data.error || `HTTP ${result?.status || 0}`}` };
    switch (data.code) {
      case "created": return { code: "created", message: pick(english, `已创建新记录（r${revision || 1}）。`, `Created a new record (r${revision || 1}).`) };
      case "replaced":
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
  // A correction whose text is unchanged is a metadata update on the same record
  // (PATCH, same ID, revision + 1). Only a text change replaces the record.
  function plan(original, form) {
    if (!original || form.content !== original.content) return { kind: "content" };
    const body = { project_id: original.project_id || "", expected_revision: original.revision };
    if (form.title !== original.title) body.title = form.title;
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
  window.BotsTeamMemoryWrites = Object.freeze({ request, outcome, plan, pin, aliasList, editorName });
})();
