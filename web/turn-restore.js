// 安全还原 (P0-3): put one file — or a whole turn, when the server allows it —
// back to how it was before the turn. Only workspace files change; messages,
// team blocks and task history stay as they are. Capabilities are display
// only: the server re-checks everything when the user confirms. One click sends
// exactly one request; a lost response locks restore for that turn until the
// user verifies the outcome. Nothing here retries or replays a restore.
(function () {
  "use strict";
  const { node } = window.BotsTeamDom;
  const MAX_PREVIEW_LINES = 400;

  // Server reason codes → plain words. Unknown codes are shown with the code.
  const REASONS = {
    active_sessions_running: ["有会话正在运行或排队，结束后再还原。", "Sessions are still running or queued; restore after they finish."],
    active_command_jobs: ["仍有后台命令或预览服务在运行，停止后再还原。", "Background commands or preview services are still running; stop them first."],
    shared_workspace_read_only_turn_diff: ["共享主目录不支持整轮撤销，可逐个还原文件；在独立工作区运行可启用整轮撤销。", "Undoing a whole turn is not available in the shared main folder; restore files one by one. Running in a separate workspace enables whole-turn undo."],
    shared_directory_has_other_writers: ["其他会话也在使用这个目录，整轮撤销可能误伤他人改动。", "Other conversations also use this folder; undoing the whole turn could discard their changes."],
    unmanaged_worktree: ["这个工作树不是 BotsTeam 创建并登记的，不支持整轮撤销。", "This worktree was not created and registered by BotsTeam; whole-turn undo is unavailable."],
    unsupported_workspace: ["远端（SSH）、Loop 或当前平台不支持安全还原，只能复制反向补丁手动处理。", "Remote (SSH), Loop or this platform cannot restore safely; copy a reverse patch and apply it yourself."],
    workspace_unavailable: ["工作区目录当前不可用，无法还原。", "The workspace folder is unavailable; nothing can be restored."],
    not_git_repository: ["非 Git 目录没有本轮快照，不支持还原，只能复制反向补丁手动处理。", "Not a Git repository: there is no turn snapshot. Copy a reverse patch and apply it yourself."],
    snapshot_incomplete: ["本轮快照缺失或缺少可信的起止记录，无法确认「本轮之前」的内容。", "The turn snapshot is missing or lacks trusted start/end records, so “before this turn” cannot be confirmed."],
    file_modified_after_turn: ["该文件在本轮结束后又被修改过，不会覆盖。请先查看差异再决定。", "This file changed after the turn ended; it will not be overwritten. Review the difference first."],
    untracked_or_external_edits: ["该文件有终端命令、外部工具或未追踪的写入，无法确认本轮之前的内容，不会还原。", "This file was written by shell commands, external tools or untracked edits; its pre-turn content cannot be confirmed."],
    head_changed: ["本轮之后 Git HEAD 已变化（例如切换分支或提交），为避免误改，不能还原。", "Git HEAD changed after this turn (branch switch or commit); restore is blocked to avoid damage."],
    index_changed: ["本轮之后 Git 暂存区或仓库操作状态已变化，为避免误改，不能还原。", "The Git index or repository state changed after this turn; restore is blocked to avoid damage."],
    workspace_binding_changed: ["项目目录在本轮之后被重新绑定或已变化，不能还原。", "The project folder binding changed after this turn; restore is blocked."],
    unsupported_file_type: ["不支持还原此类文件（二进制、链接、权限变化或受保护/敏感文件）。", "This kind of file cannot be restored (binary, link, mode change, protected or sensitive)."],
    untrusted_content_conversion: ["Git 内容转换（换行或过滤器）会改变原始字节，无法保证还原准确。", "Git content conversion (line endings or filters) changes raw bytes; an exact restore cannot be guaranteed."],
    restore_in_progress: ["已有还原操作尚未结束或待核实，请先刷新核实。", "Another restore has not finished or needs verification; refresh to check first."],
    workspace_busy: ["独立工作区正被其他操作占用（执行、收尾或另一次还原），没有修改任何文件；稍后再试。", "The separate workspace is in use by another operation (a run, finishing or another restore); no file was changed. Try again later."],
    recovery_storage_unavailable: ["恢复点保存失败，为安全起见没有修改任何文件。", "The recovery point could not be saved; no file was changed."],
    recovery_unavailable: ["这个恢复点已被使用或已失效，无法再恢复。", "This recovery point was already used or is no longer valid."],
    preview_mismatch: ["预览之后现场已变化，没有修改任何文件；请重新预览。", "The workspace changed after the preview; no file was changed. Preview again."],
    preview_already_used: ["这个预览已被另一次确认使用，请刷新核实。", "This preview was already used by another confirmation; refresh to check."],
    preview_expired_or_request_conflict: ["预览已过期（5 分钟内有效）或请求冲突，没有修改任何文件；请重新预览。", "The preview expired (valid for 5 minutes) or the request conflicted; no file was changed. Preview again."],
    no_changes: ["本轮没有可还原的文件改动。", "This turn has no file changes to restore."],
    manifest_too_large: ["本轮改动的文件过多（超过 64 个），不支持整轮撤销，可逐个还原文件。", "Too many files changed (over 64) to undo the whole turn; restore files one by one."],
    path_not_in_turn: ["该文件不在本轮快照的改动里，无法还原。", "This file is not among the turn snapshot’s changes."],
    turn_not_found: ["找不到这一轮，或它不属于当前项目。", "Turn not found in this project."],
    operation_not_found: ["服务端没有这次还原的记录：请求未执行，可以重新预览。", "The server has no record of this restore: it did not run. You can preview again."],
    invalid_request: ["请求无效，未执行。", "Invalid request; nothing ran."],
    concurrent_edit_preserved: ["还原过程中文件被其他程序修改；已保留对方的内容，没有覆盖。", "Another program changed the file during the restore; its content was kept, not overwritten."],
    cleanup_unconfirmed: ["还原的临时文件清理未确认，请核实工作区。", "Cleanup of temporary restore files is unconfirmed; check the workspace."],
    publication_failed: ["写入文件失败，还原没有完成。", "Writing the file failed; the restore did not complete."],
    postcondition_unconfirmed: ["还原后的核验没有通过，请核实工作区文件。", "Post-restore verification did not pass; check the workspace files."],
    operation_status_unknown: ["服务端未能确认还原状态。", "The server could not confirm the restore state."],
    reconciliation_changed: ["对账报告已过期、被新的报告取代，或现场在核对后又变化了，封锁没有解除。请重新核对。", "The reconciliation report expired, was replaced, or the files changed after checking; nothing was released. Check again."],
    reconciliation_not_required: ["这次还原已不需要对账（可能已完成或已确认）。", "This restore no longer needs reconciliation (it completed or was already confirmed)."],
    reconciliation_unavailable: ["无法可靠读取工作区现场，暂时不能对账；封锁保持不变。", "The workspace could not be read reliably; reconciliation is unavailable and the block stays."],
    csrf_required: ["登录校验已失效，请求未执行；请刷新页面后再试。", "The session check expired and nothing ran; reload the page and try again."]
  };
  // Codes that may hide a partly applied restore: never offered as "try again".
  const UNCERTAIN = new Set(["operation_status_unknown", "cleanup_unconfirmed", "postcondition_unconfirmed", "concurrent_edit_preserved"]);
  const PATCH_ONLY = new Set(["unsupported_workspace", "not_git_repository"]);

  function reasonText(code, english) {
    const pair = REASONS[code];
    if (pair) return pair[english ? 1 : 0];
    return english ? `Restore is unavailable (reason: ${code || "unknown"}).` : `暂不能还原（原因码：${code || "未知"}）。`;
  }
  function requestID() {
    const bytes = new Uint8Array(12);
    if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(bytes); else for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
    return `rs_${Date.now().toString(36)}_${[...bytes].map(b => b.toString(16).padStart(2, "0")).join("")}`;
  }
  function validReceipt(data) {
    return !!data && typeof data === "object" && typeof data.operation_id === "string" && !!data.operation_id && typeof data.state === "string" && typeof data.task_id === "string";
  }

  // Reverse patch for projects the server cannot restore (SSH, non-Git). Only
  // complete data is used: a snapshot diff, or write records with every line
  // kept. Anything partial is refused rather than guessed.
  function reversePatch(path, detail) {
    if (!detail || detail.path !== path) return { error: "unloaded" };
    if (detail.binary || detail.truncated || detail.reason === "private") return { error: "incomplete" };
    const ops = Array.isArray(detail.operations) ? detail.operations : [];
    if (detail.baseline === "turn_snapshot" && detail.diff) return { text: reverseUnified(path, detail.status, detail.diff), context: true };
    if (!ops.length || detail.omitted_earlier) return { error: "incomplete" };
    const sections = [];
    for (const op of [...ops].reverse()) {
      if (op.reason) return { error: "incomplete" };
      if (!Array.isArray(op.lines) || !op.lines.length) continue;
      const hunks = zeroContextHunks(op.lines);
      if (!hunks) return { error: "incomplete" };
      const removal = op.created && op.lines.every(line => line.kind === "+");
      sections.push(`--- a/${path}\n+++ ${removal ? "/dev/null" : `b/${path}`}\n` + hunks.map(reverseHunk).join(""));
    }
    return sections.length ? { text: sections.join(""), context: false } : { error: "incomplete" };
  }
  function reverseUnified(path, status, diff) {
    // The forward diff goes before → after; its reverse goes after → before, so
    // a file the turn created is removed and one it deleted comes back.
    const out = [`--- ${status === "deleted" ? "/dev/null" : `a/${path}`}`, `+++ ${status === "added" ? "/dev/null" : `b/${path}`}`];
    // Within each change block removals come first, as in any unified diff.
    let removed = [], added = [];
    const flush = () => { out.push(...removed, ...added); removed = []; added = []; };
    for (const line of String(diff).split("\n")) {
      const head = /^@@ -(\d+(?:,\d+)?) \+(\d+(?:,\d+)?) @@(.*)$/.exec(line);
      if (head) { flush(); out.push(`@@ -${head[2]} +${head[1]} @@${head[3]}`); }
      else if (line[0] === "+") removed.push("-" + line.slice(1));
      else if (line[0] === "-") added.push("+" + line.slice(1));
      else if (line[0] === " ") { flush(); out.push(line); }
    }
    flush();
    return out.join("\n") + "\n";
  }
  // Write records keep changed lines only (old numbers for "-", new for "+"),
  // in edit-script order. Rebuild zero-context hunks from them.
  function zeroContextHunks(lines) {
    const hunks = [];
    let current = null, delta = 0;
    for (const line of lines) {
      const number = Number(line?.number), del = line?.kind === "-";
      if (!Number.isInteger(number) || number < 1 || !["+", "-"].includes(line?.kind) || typeof line.text !== "string") return null;
      const index = number - 1;
      if (current && (del ? index !== current.aPos : index !== current.bPos)) { delta += current.adds - current.dels; current = null; }
      if (!current) {
        current = del ? { aStart: index, bStart: index + delta } : { aStart: index - delta, bStart: index };
        if (current.aStart < 0 || current.bStart < 0) return null;
        Object.assign(current, { aPos: current.aStart, bPos: current.bStart, adds: 0, dels: 0, lines: [] });
        hunks.push(current);
      }
      current.lines.push(line);
      if (del) { current.aPos++; current.dels++; } else { current.bPos++; current.adds++; }
    }
    return hunks;
  }
  const range = (start, count) => `${count ? start + 1 : start},${count}`;
  function reverseHunk(h) {
    let text = `@@ -${range(h.bStart, h.adds)} +${range(h.aStart, h.dels)} @@\n`;
    // Reversed: the write's additions are removed first, then its removals come back.
    for (const line of [...h.lines.filter(l => l.kind === "+"), ...h.lines.filter(l => l.kind === "-")]) {
      const body = line.text.endsWith("\n") ? line.text.slice(0, -1) : line.text;
      text += (line.kind === "+" ? "-" : "+") + body + "\n";
      if (!line.text.endsWith("\n")) text += "\\ No newline at end of file\n";
    }
    return text;
  }

  class TurnRestore {
    // options: api, language(), project(), notice(text, error), turnNumber(rootID),
    // running() shows running conversations, compare(path, rootID) opens a diff,
    // copy(text) -> Promise, refresh() reloads tasks after a restore.
    constructor(options) {
      this.o = options; this.locks = new Map(); this.receipts = new Map(); this.listeners = new Set(); this.busy = new Set();
    }
    english() { return this.o.language() === "en"; }
    text(zh, en) { return this.english() ? en : zh; }
    reason(code) { return reasonText(code, this.english()); }
    patchOnly(code) { return PATCH_ONLY.has(code); }
    on(fn) { this.listeners.add(fn); return () => this.listeners.delete(fn); }
    // rootID "*" with reason "released": a project-wide block ended; re-read everything.
    emit(rootID, reason = "") { for (const fn of [...this.listeners]) { try { fn(rootID, reason); } catch (error) { console.error(error); } } }
    lock(rootID) { return this.locks.get(rootID) || null; }
    blocked(rootID) { return this.busy.has(rootID) || this.locks.has(rootID); }
    // The turn's files are in an unconfirmed state (request in flight, reply
    // lost, applying or needs_reconciliation): earlier checks prove nothing now.
    pending(rootID) { return this.blocked(rootID); }

    // Committed receipts (own replies and turn_restored events) per turn.
    record(receipt) {
      if (!validReceipt(receipt) || receipt.state !== "committed" || !Array.isArray(receipt.paths)) return false;
      if (this.receipts.has(receipt.operation_id)) return false;
      this.receipts.set(receipt.operation_id, receipt);
      this.emit(receipt.task_id);
      return true;
    }
    history(rootID) { return [...this.receipts.values()].filter(r => r.task_id === rootID); }
    undone(operationID) { return [...this.receipts.values()].some(r => r.undo_of === operationID); }
    // Paths currently restored in this turn, each with the recovery point that undoes it.
    restored(rootID) {
      const map = new Map();
      for (const r of this.history(rootID)) {
        if (r.undo_of) continue;
        if (this.undone(r.operation_id)) continue;
        for (const path of r.paths) map.set(path, r);
      }
      return map;
    }

    async capabilities(rootID, projectID) {
      const response = await this.o.api(`/api/tasks/${encodeURIComponent(rootID)}/restore-capabilities?project_id=${encodeURIComponent(projectID)}`);
      let data = null; try { data = await response.json(); } catch { /* reported below */ }
      if (!response.ok) { const error = new Error(this.reason(data?.reason || data?.error || "")); error.code = data?.reason || ""; throw error; }
      if (!data || data.task_id !== rootID || data.project_id !== projectID || !Array.isArray(data.files) || !data.whole_turn || typeof data.whole_turn !== "object") throw new Error(this.text("还原条件回执与本轮不符。", "Restore capabilities do not match this turn."));
      return data;
    }

    // request: {rootID, projectID, scope: "file"|"turn", path, recoveryID}
    open(request) {
      const project = this.o.project?.();
      if (!project || project.id !== request.projectID) { this.o.notice?.(this.text("请回到该项目后再还原。", "Open the project first."), true); return false; }
      if (this.lock(request.rootID)) { this.o.notice?.(this.text("还原状态未知，请先刷新核实。", "Restore state unknown; refresh to check first."), true); return false; }
      if (this.busy.has(request.rootID) || this.dialog?.open) return false;
      this.showDialog(request);
      this.preview(request);
      return true;
    }
    undo(rootID, projectID, recoveryID) { return this.open({ rootID, projectID, recoveryID }); }

    title(request) {
      const t = (zh, en) => this.text(zh, en), n = this.o.turnNumber?.(request.rootID) || 0;
      const turn = n ? t(`第 ${n} 轮`, `turn ${n}`) : t("本轮", "this turn");
      if (request.recoveryID) return t("恢复还原前的内容", "Recover the content from before the restore");
      if (request.scope === "turn") return t(`撤销${turn}全部改动`, `Undo all changes of ${turn}`);
      return t(`还原 ${request.path} 到${turn}之前`, `Restore ${request.path} to before ${turn}`);
    }
    showDialog(request) {
      const t = (zh, en) => this.text(zh, en);
      const dialog = node("dialog", "turn-restore-dialog"), id = `turn-restore-title-${Math.random().toString(36).slice(2, 10)}`;
      dialog.setAttribute("aria-labelledby", id);
      const heading = node("h2", "turn-restore-title", this.title(request)); heading.id = id;
      const compare = node("p", "turn-restore-compare", request.recoveryID ? t("对比：当前内容 → 还原前（恢复点）（− 为当前内容，+ 为恢复后的内容）", "Compare: current content → before the restore (recovery point; − is current, + is the recovered result)") : t("对比：当前内容 → 本轮之前（− 为当前内容，+ 为还原后的内容）", "Compare: current content → before this turn (− is the current content, + is the restored result)"));
      const body = node("div", "turn-restore-preview", t("正在生成预览…", "Preparing preview…")); body.setAttribute("aria-busy", "true");
      const safety = node("p", "turn-restore-safety", request.recoveryID
        ? t("确认后会先保存一个新的保护点，再把文件恢复到还原前。只改工作区文件，不改对话、任务记录、HEAD 或 Git 暂存区。", "A new protection point is saved first, then the files go back to how they were before the restore. Only workspace files change — never messages, task history, HEAD or the Git index.")
        : t("确认后将先保存恢复点，之后可在时间线一键「恢复」。只改工作区文件，不改对话、任务记录、HEAD 或 Git 暂存区。", "A recovery point is saved first; you can “Recover” from the timeline afterwards. Only workspace files change — never messages, task history, HEAD or the Git index."));
      const status = node("p", "turn-restore-status"); status.setAttribute("role", "status"); status.hidden = true;
      const actions = node("div", "turn-restore-actions");
      const cancel = node("button", "grok-btn grok-btn-subtle", t("取消", "Cancel")); cancel.type = "button";
      const confirm = node("button", "grok-btn grok-btn-primary turn-restore-confirm", request.recoveryID ? t("确认恢复", "Recover") : t("确认还原", "Restore")); confirm.type = "button"; confirm.disabled = true;
      const verify = node("button", "grok-btn grok-btn-subtle turn-restore-verify", t("刷新核实", "Refresh to check")); verify.type = "button"; verify.hidden = true;
      const reconcile = node("button", "grok-btn grok-btn-subtle turn-restore-reconcile", t("对账核实…", "Reconcile…")); reconcile.type = "button"; reconcile.hidden = true;
      actions.append(reconcile, verify, cancel, confirm);
      dialog.append(heading, compare, body, safety, status, actions);
      const close = () => { if (this.busy.has(request.rootID)) return; this.closeDialog(); };
      cancel.addEventListener("click", close);
      dialog.addEventListener("cancel", event => { event.preventDefault(); close(); });
      confirm.addEventListener("click", () => this.execute(request));
      verify.addEventListener("click", () => this.verify(request.rootID));
      reconcile.addEventListener("click", () => { const lock = this.lock(request.rootID); if (!lock?.operationID) return; this.closeDialog(); this.reconcile({ rootID: request.rootID, projectID: request.projectID, operationID: lock.operationID }); });
      this.view = { request, dialog, body, status, confirm, cancel, verify, reconcile, returnFocus: document.activeElement || null };
      (document.body || document.documentElement)?.appendChild(dialog);
      if (typeof dialog.showModal === "function") dialog.showModal(); else { dialog.open = true; dialog.setAttribute("open", ""); }
      this.dialog = dialog;
      cancel.focus?.();
    }
    closeDialog() {
      const dialog = this.dialog, back = this.view?.returnFocus; this.dialog = null; this.view = null;
      if (!dialog) return;
      if (typeof dialog.close === "function") dialog.close(); else dialog.open = false;
      dialog.remove?.();
      if (back?.isConnected) back.focus?.();
    }
    setStatus(text, kind = "info", locked = false) {
      const v = this.view; if (!v || v.kind === "reconcile") return;
      v.status.textContent = text; v.status.hidden = !text; v.status.dataset.kind = kind;
      v.status.setAttribute("role", kind === "error" || kind === "unknown" ? "alert" : "status");
      v.verify.hidden = !locked;
      if (v.reconcile) v.reconcile.hidden = !locked || !this.lock(v.request.rootID)?.operationID;
    }

    async preview(request) {
      const t = (zh, en) => this.text(zh, en), view = this.view;
      const body = request.recoveryID ? { project_id: request.projectID, recovery_id: request.recoveryID } : request.scope === "turn" ? { project_id: request.projectID, scope: "turn" } : { project_id: request.projectID, scope: "file", path: request.path };
      let data = null, failure = "";
      try {
        const response = await this.o.api(`/api/tasks/${encodeURIComponent(request.rootID)}/restore-preview`, { method: "POST", body });
        try { data = await response.json(); } catch { data = null; }
        if (!response.ok) failure = response.status === 403 ? this.reason("csrf_required") : this.reason(data?.reason || data?.error || "");
        else if (!data || data.task_id !== request.rootID || data.project_id !== request.projectID || typeof data.preview_id !== "string" || !data.preview_id || !Array.isArray(data.files) || !data.files.length) failure = t("预览回执与本次还原不符，未做任何修改。", "The preview does not match this restore; nothing changed.");
        if (failure && response.status !== 403) view.code = data?.reason || data?.error || "";
      } catch (error) { failure = t("预览读取失败（未做任何修改）：", "Could not prepare the preview (nothing changed): ") + (error.message || String(error)); }
      if (this.view !== view) return;
      view.body.setAttribute("aria-busy", "false");
      if (failure) {
        view.body.replaceChildren(node("p", "turn-restore-empty", failure));
        if (view.code === "file_modified_after_turn" && request.path && this.o.compare) {
          const look = node("button", "text-btn", t("查看当前与本轮的差异", "View current vs. this turn")); look.type = "button";
          look.addEventListener("click", () => { this.closeDialog(); this.o.compare(request.path, request.rootID); });
          view.body.appendChild(look);
        }
        if (view.code === "active_sessions_running" && this.o.running) {
          const look = node("button", "text-btn", t("查看运行中会话", "View running conversations")); look.type = "button";
          look.addEventListener("click", () => { this.closeDialog(); this.o.running(); });
          view.body.appendChild(look);
        }
        view.confirm.hidden = true; view.cancel.textContent = t("关闭", "Close");
        return;
      }
      view.preview = data;
      this.renderPreview(view, data);
      view.confirm.disabled = false;
      view.confirm.focus?.();
    }
    renderPreview(view, data) {
      const t = (zh, en) => this.text(zh, en), english = this.english(), diffs = Array.isArray(data.diffs) ? data.diffs : [];
      const actions = { replace: t("改回之前的内容", "content goes back"), remove: t("将删除（本轮新建的文件）", "will be deleted (created by this turn)"), create: t("将重新创建（本轮删除的文件）", "will be recreated (deleted by this turn)") };
      if (view.request.recoveryID) Object.assign(actions, { replace: t("恢复为还原前的内容", "back to pre-restore content"), remove: t("将删除", "will be deleted"), create: t("将重新创建", "will be recreated") });
      const list = node("ul", "turn-restore-files");
      for (const file of data.files) {
        const diff = diffs.find(d => d?.path === file.path), item = node("li", "turn-restore-file");
        const counts = diff && Number.isFinite(diff.additions) && Number.isFinite(diff.deletions) && !diff.binary && !diff.truncated ? `+${diff.additions} −${diff.deletions}` : t("增删行未知", "line counts unknown");
        item.append(node("span", "turn-restore-file-path", file.path), node("span", "turn-restore-file-meta", `${actions[file.action] || actions.replace} · ${counts}`));
        list.appendChild(item);
      }
      const parts = [node("p", "turn-restore-count", t(`${data.files.length} 个文件`, `${data.files.length} file${data.files.length === 1 ? "" : "s"}`)), list];
      const single = data.files.length === 1 && diffs[0]?.diff;
      if (single) {
        const lines = String(diffs[0].diff).split("\n").filter(Boolean), pre = node("pre", "turn-restore-diff");
        pre.setAttribute("aria-label", t("当前内容 → 还原后的差异", "Diff from current content to the restored result"));
        for (const line of lines.slice(0, MAX_PREVIEW_LINES)) pre.appendChild(node("span", `turn-restore-line ${line[0] === "+" ? "is-add" : line[0] === "-" ? "is-del" : line.startsWith("@@") ? "is-hunk" : ""}`, line + "\n"));
        parts.push(pre);
        if (lines.length > MAX_PREVIEW_LINES) parts.push(node("p", "turn-restore-note", t(`差异较长，只显示前 ${MAX_PREVIEW_LINES} 行。`, `Long diff; the first ${MAX_PREVIEW_LINES} lines are shown.`)));
      } else if (data.files.length === 1) parts.push(node("p", "turn-restore-note", t("该文件无法逐行展示差异（二进制或过大）。", "This file cannot be shown line by line (binary or too large).")));
      const seconds = Number(data.expires_in) || 300;
      parts.push(node("p", "turn-restore-note", english ? `This preview is valid for ${Math.round(seconds / 60)} minutes; the server re-checks everything when you confirm.` : `预览 ${Math.round(seconds / 60)} 分钟内有效；确认时服务端会重新复核。`));
      view.body.replaceChildren(...parts);
    }

    // Exactly one POST per confirmation. A missing or unreadable reply is an
    // unknown outcome: lock the turn and only allow a manual status check.
    async execute(request) {
      const view = this.view, preview = view?.preview, t = (zh, en) => this.text(zh, en);
      if (!view || view.request !== request || !preview || this.blocked(request.rootID) || view.sent) return;
      view.sent = true; this.busy.add(request.rootID); this.emit(request.rootID);
      view.confirm.disabled = true; view.cancel.disabled = true; view.confirm.setAttribute("aria-busy", "true");
      view.confirm.textContent = request.recoveryID ? t("正在恢复…", "Recovering…") : t("正在还原…", "Restoring…");
      const id = requestID();
      const body = { project_id: request.projectID, preview_id: preview.preview_id, request_id: id, ...(request.recoveryID ? { recovery_id: request.recoveryID } : {}) };
      let response = null, data = null, readable = false;
      try {
        response = await this.o.api(`/api/tasks/${encodeURIComponent(request.rootID)}/restore${request.recoveryID ? "/undo" : ""}`, { method: "POST", body });
        try { data = await response.json(); readable = true; } catch { readable = false; }
      } catch { response = null; }
      this.busy.delete(request.rootID);
      const unknown = (message, operationID = "") => {
        this.locks.set(request.rootID, { requestID: id, projectID: request.projectID, message, operationID });
        if (this.view === view) { view.confirm.hidden = true; view.cancel.disabled = false; view.cancel.textContent = t("关闭", "Close"); }
        this.setStatus(`${t("还原状态未知，请先刷新核实。不会自动重试。", "Restore state unknown. Refresh to check; nothing is retried automatically.")}${message ? ` ${message}` : ""}`, "unknown", true);
        this.o.notice?.(t("还原状态未知，请先刷新核实。", "Restore state unknown; refresh to check."), true);
        this.emit(request.rootID);
      };
      if (!response || !readable || response.status >= 500 && !validReceipt(data)) return unknown("");
      if (validReceipt(data)) return this.settle(request, view, data, id, unknown);
      const code = response.status === 403 ? "csrf_required" : data?.reason || data?.error || "";
      if (UNCERTAIN.has(code)) return unknown(this.reason(code));
      this.fail(view, this.reason(code));
      this.emit(request.rootID);
    }
    settle(request, view, receipt, id, unknown) {
      const t = (zh, en) => this.text(zh, en);
      if (receipt.task_id !== request.rootID || receipt.request_id && receipt.request_id !== id) return unknown(t("回执与本次请求不符。", "The receipt does not match this request."));
      if (receipt.state === "committed") {
        this.locks.delete(request.rootID);
        this.record(receipt);
        if (this.view === view) this.closeDialog();
        const n = receipt.paths?.length || receipt.applied || 0;
        this.o.notice?.(request.recoveryID ? t(`已恢复 ${n} 个文件到还原前的内容。`, `Recovered ${n} file${n === 1 ? "" : "s"} to the pre-restore content.`) : t(`已还原 ${n} 个文件；恢复点已保存，可在时间线「恢复」。`, `Restored ${n} file${n === 1 ? "" : "s"}; a recovery point was saved — use “Recover” in the timeline.`));
        this.o.refresh?.();
        this.emit(request.rootID);
        return;
      }
      if (receipt.state === "rejected") { this.locks.delete(request.rootID); this.fail(view, this.reason(receipt.reason)); this.emit(request.rootID); return; }
      // An unconfirmed count is never shown as fact: only reconciliation reads the files.
      const kept = receipt.preserved_path ? t(`对方内容保存在 ${receipt.preserved_path}。`, `The other content is kept at ${receipt.preserved_path}.`) : "";
      return unknown([receipt.state === "needs_reconciliation" ? this.unreconciled(receipt.reason) : t("服务端仍在处理。", "The server is still working on it."), kept].filter(Boolean).join(" "), receipt.operation_id);
    }
    unreconciled(reason) {
      return this.text("实际应用数量待对账核实，需要对账：", "The number of files actually applied is unconfirmed until reconciled; needs reconciliation: ") + this.reason(reason);
    }
    fail(view, message) {
      if (this.view !== view) { this.o.notice?.(message, true); return; }
      view.confirm.hidden = true; view.cancel.disabled = false; view.cancel.textContent = this.text("关闭", "Close");
      this.setStatus(`${this.text("未还原：", "Not restored: ")}${message}`, "error");
    }

    // Manual check after an unknown outcome: a status read, never a resend.
    async verify(rootID) {
      const lock = this.lock(rootID), t = (zh, en) => this.text(zh, en);
      if (!lock || lock.verifying) return null;
      lock.verifying = true; this.emit(rootID);
      let response = null, data = null;
      try { response = await this.o.api(`/api/restore-operations/by-request/${encodeURIComponent(lock.requestID)}`); try { data = await response.json(); } catch { data = null; } }
      catch { response = null; }
      lock.verifying = false;
      let message;
      if (response?.status === 404 && (data?.reason === "operation_not_found" || data?.error === "operation_not_found")) {
        this.locks.delete(rootID);
        message = this.reason("operation_not_found");
      } else if (response?.ok && validReceipt(data) && data.request_id === lock.requestID && data.task_id === rootID) {
        if (data.state === "committed") { this.locks.delete(rootID); this.record(data); this.o.refresh?.(); message = t(`已核实：还原已完成（${data.paths?.length || data.applied || 0} 个文件）。`, `Verified: the restore completed (${data.paths?.length || data.applied || 0} files).`); }
        else if (data.state === "rejected") { this.locks.delete(rootID); message = t("已核实：还原未执行。", "Verified: the restore did not run. ") + this.reason(data.reason); }
        else if (data.state === "reconciled") { this.locks.delete(rootID); this.o.refresh?.(); message = t("已核实：这次还原已对账确认，封锁已解除。", "Verified: this restore was reconciled and the block released."); }
        else {
          lock.operationID = data.operation_id;
          lock.message = data.state === "needs_reconciliation" ? this.unreconciled(data.reason) : t("服务端仍在处理；如长时间不变，可对账核实。", "The server is still working; if it stays like this, reconcile.");
          message = lock.message;
        }
      } else message = t("仍无法确认还原状态，请稍后再核实；不会自动重试。", "The restore state is still unknown; check again later. Nothing is retried.");
      const locked = this.locks.has(rootID);
      if (this.view?.request.rootID === rootID) this.setStatus(message, locked ? "unknown" : "info", locked);
      this.o.notice?.(message, locked);
      this.emit(rootID);
      return { locked, message };
    }

    // 对账核实: a restore that may be half published (needs_reconciliation)
    // blocks the project. Step one only reads the files and reports each one;
    // step two is the user's explicit confirmation, which releases the block
    // without writing anything. Nothing here repeats either step by itself.
    reconcile({ rootID = "", projectID, operationID }) {
      const project = this.o.project?.(), t = (zh, en) => this.text(zh, en);
      if (!operationID || !project || project.id !== projectID || this.dialog?.open) return false;
      const dialog = node("dialog", "turn-restore-dialog turn-reconcile-dialog"), id = `turn-reconcile-title-${Math.random().toString(36).slice(2, 10)}`;
      dialog.setAttribute("aria-labelledby", id);
      const heading = node("h2", "turn-restore-title", t("对账核实未确认的还原", "Reconcile an unconfirmed restore")); heading.id = id;
      const intro = node("p", "turn-restore-compare", t("这次还原可能只完成了一部分。先逐个文件读取现场，再由你确认；确认只解除封锁，不会写入或重放任何文件。", "This restore may be only partly applied. Each file is read first, then you confirm; confirming only releases the block — nothing is written or replayed."));
      const body = node("div", "turn-restore-preview"), status = node("p", "turn-restore-status"); status.hidden = true;
      const ack = node("label", "turn-reconcile-ack"), check = node("input", "turn-reconcile-check"); check.type = "checkbox"; ack.hidden = true;
      ack.append(check, node("span", "", t("我已检查以上文件的当前内容，接受现场现状", "I have checked these files and accept them as they are now")));
      const actions = node("div", "turn-restore-actions");
      const again = node("button", "grok-btn grok-btn-subtle turn-reconcile-again", t("重新核对", "Check again")); again.type = "button"; again.hidden = true;
      const cancel = node("button", "grok-btn grok-btn-subtle", t("关闭", "Close")); cancel.type = "button";
      const confirm = node("button", "grok-btn grok-btn-primary turn-reconcile-confirm", t("确认现场并解除封锁", "Confirm and release")); confirm.type = "button"; confirm.disabled = true;
      actions.append(again, cancel, confirm);
      dialog.append(heading, intro, body, ack, status, actions);
      const view = { kind: "reconcile", request: { rootID, projectID, operationID }, dialog, body, status, ack, check, again, cancel, confirm, returnFocus: document.activeElement || null };
      const close = () => { if (view.busy) return; this.closeDialog(); };
      cancel.addEventListener("click", close);
      dialog.addEventListener("cancel", event => { event.preventDefault(); close(); });
      check.addEventListener("change", () => { confirm.disabled = !check.checked || !view.report || !!view.busy; });
      again.addEventListener("click", () => this.inspectReconcile(view));
      confirm.addEventListener("click", () => this.confirmReconcile(view));
      this.view = view;
      (document.body || document.documentElement)?.appendChild(dialog);
      if (typeof dialog.showModal === "function") dialog.showModal(); else { dialog.open = true; dialog.setAttribute("open", ""); }
      this.dialog = dialog;
      cancel.focus?.();
      this.inspectReconcile(view);
      return true;
    }
    reconcileStatus(view, text, kind) {
      view.status.textContent = text; view.status.hidden = !text; view.status.dataset.kind = kind;
      view.status.setAttribute("role", kind === "error" || kind === "unknown" ? "alert" : "status");
    }
    async inspectReconcile(view) {
      const t = (zh, en) => this.text(zh, en), r = view.request;
      if (view.busy) return;
      view.busy = true; view.report = null; view.check.checked = false; view.confirm.disabled = true; view.ack.hidden = true; view.again.hidden = true;
      view.body.replaceChildren(node("p", "turn-restore-note", t("正在逐个读取文件现场…", "Reading each file…"))); view.body.setAttribute("aria-busy", "true");
      this.reconcileStatus(view, "", "info");
      let response = null, data = null;
      try { response = await this.o.api(`/api/restore-operations/${encodeURIComponent(r.operationID)}/reconcile`, { method: "POST", body: { project_id: r.projectID } }); try { data = await response.json(); } catch { data = null; } }
      catch { response = null; }
      view.busy = false; view.body.setAttribute("aria-busy", "false");
      if (this.view !== view) return;
      view.again.hidden = false;
      if (!response) { view.body.replaceChildren(); this.reconcileStatus(view, t("没能读取现场（网络中断）；封锁保持不变。可稍后重新核对。", "Could not read the files (network); the block stays. Check again later."), "error"); return; }
      if (!response.ok || data?.operation_id !== r.operationID || data.project_id !== r.projectID || data.state !== "needs_reconciliation" || typeof data.reconciliation_id !== "string" || !data.reconciliation_id || !Array.isArray(data.files)) {
        const code = response.status === 403 ? "csrf_required" : data?.reason || data?.error || "";
        view.body.replaceChildren();
        if (code === "reconciliation_not_required") this.released(r, data?.task_id);
        this.reconcileStatus(view, response.ok ? t("对账回执与这次还原不符；封锁保持不变。", "The reconciliation reply does not match this restore; the block stays.") : this.reason(code), code === "reconciliation_not_required" ? "info" : "error");
        return;
      }
      view.report = data; if (!r.rootID) r.rootID = data.task_id;
      this.renderReconcile(view, data);
      view.ack.hidden = false;
      view.confirm.disabled = !view.check.checked;
    }
    renderReconcile(view, data) {
      const t = (zh, en) => this.text(zh, en);
      const labels = {
        not_applied: t("未执行 · 仍是还原前的内容", "Not applied · still the pre-restore content"),
        applied: t("已执行 · 已是还原后的内容", "Applied · already the restored content"),
        externally_modified: t("外部变化 · 与还原前、还原后都不一致，请先人工核实", "Changed externally · matches neither side; check it yourself first")
      };
      const list = node("ul", "turn-restore-files turn-reconcile-files");
      for (const file of data.files) {
        const item = node("li", "turn-restore-file"), state = labels[file?.status] ? file.status : "unknown";
        item.dataset.status = state;
        item.append(node("span", "turn-restore-file-path", String(file?.path || "")), node("span", "turn-reconcile-state", labels[state] || t("状态未知 · 请人工核实", "Unknown · check it yourself")));
        if (file?.preserved_object) item.appendChild(node("span", "turn-restore-file-meta", t("被替换的原内容已保存在受保护存储中，可找回", "The replaced content is kept in protected storage and can be recovered")));
        list.appendChild(item);
      }
      const count = status => data.files.filter(file => file?.status === status).length;
      const summary = t(`${data.files.length} 个文件：已执行 ${count("applied")} · 未执行 ${count("not_applied")} · 外部变化 ${count("externally_modified")}`, `${data.files.length} file(s): applied ${count("applied")} · not applied ${count("not_applied")} · changed externally ${count("externally_modified")}`);
      const seconds = Number(data.expires_in) || 300;
      view.body.replaceChildren(node("p", "turn-restore-count", summary), list,
        node("p", "turn-restore-note", t(`报告 ${Math.round(seconds / 60)} 分钟内有效；确认时服务端会再次核对，现场变化就不会解除封锁。`, `The report is valid for ${Math.round(seconds / 60)} minutes; the server checks again when you confirm and releases nothing if the files changed.`)));
    }
    // One explicit POST; any doubt keeps the block and asks the user to check again.
    async confirmReconcile(view) {
      const t = (zh, en) => this.text(zh, en), r = view.request, report = view.report;
      if (view.busy || !report || !view.check.checked || view.sent === report.reconciliation_id) return;
      view.busy = true; view.sent = report.reconciliation_id; view.confirm.disabled = true; view.cancel.disabled = true; view.again.hidden = true;
      view.confirm.textContent = t("正在确认…", "Confirming…");
      let response = null, data = null;
      try { response = await this.o.api(`/api/restore-operations/${encodeURIComponent(r.operationID)}/reconcile`, { method: "POST", body: { project_id: r.projectID, reconciliation_id: report.reconciliation_id, confirm: true } }); try { data = await response.json(); } catch { data = null; } }
      catch { response = null; }
      view.busy = false; view.cancel.disabled = false; view.confirm.textContent = t("确认现场并解除封锁", "Confirm and release");
      if (this.view !== view) return;
      if (response?.ok && data?.operation_id === r.operationID && data.state === "reconciled" && data.released === true) {
        this.released(r, data.task_id || report.task_id);
        this.closeDialog();
        // Zero matches only describes the files now (externally changed files may
        // have been swapped earlier): never claim what the restore did or did not do.
        const applied = report.files.filter(file => file?.status === "applied").length;
        this.o.notice?.(applied ? t("已对账确认，封锁已解除；没有写入任何文件。", "Reconciled: the block is released and no file was written.")
          : t("已对账确认，封锁已解除：没有文件被确认为已还原；本次对账未写入文件。", "Reconciled: the block is released. No file is confirmed as restored; this reconciliation wrote no files."));
        return;
      }
      view.report = null; view.check.checked = false; view.ack.hidden = true; view.again.hidden = false;
      if (!response || !data) { this.reconcileStatus(view, t("确认结果未知，封锁可能仍在。请点「重新核对」读取最新现场；不会自动重发确认。", "The confirmation result is unknown and the block may remain. Use “Check again” to read the files; the confirmation is never resent automatically."), "unknown"); return; }
      const code = response.status === 403 ? "csrf_required" : data.reason || data.error || "";
      if (code === "reconciliation_not_required") { this.released(r, data.task_id || report.task_id); this.reconcileStatus(view, this.reason(code), "info"); return; }
      this.reconcileStatus(view, `${t("没有解除封锁：", "Not released: ")}${this.reason(code)}`, "error");
    }
    released(request, taskID) {
      const roots = new Set([request.rootID, taskID].filter(Boolean));
      for (const [root, lock] of [...this.locks]) if (roots.has(root) || lock.operationID === request.operationID) { this.locks.delete(root); roots.add(root); }
      this.o.refresh?.();
      for (const root of roots) this.emit(root);
      this.emit("*", "released");
    }
    // restore_reconciled event from any tab: the block on that turn is gone.
    reconciled(payload, taskID) {
      if (!payload || typeof payload.operation_id !== "string" || !payload.operation_id) return false;
      this.released({ rootID: taskID, operationID: payload.operation_id }, taskID);
      return true;
    }

    // Timeline system row: "已还原 N 个文件到第 M 轮之前 · 恢复".
    row(entry, existing) {
      const receipt = entry.receipt, t = (zh, en) => this.text(zh, en), rootID = entry.task.id;
      const row = existing || node("div", "turn-restore-row");
      if (!existing) { row.setAttribute("role", "note"); row._label = node("span", "turn-restore-row-text"); row._time = node("time", "turn-restore-row-time"); row._action = node("button", "text-btn turn-restore-row-action"); row._action.type = "button"; row.append(row._label, row._action, row._time); row._action.addEventListener("click", () => { const r = row._receipt; if (r) this.undo(r.task_id, r.project_id, r.recovery_id || r.operation_id); }); }
      row._receipt = receipt; row.dataset.operationId = receipt.operation_id;
      const n = receipt.paths.length, turn = this.o.turnNumber?.(rootID) || 0, turnText = turn ? t(`第 ${turn} 轮`, `turn ${turn}`) : t("该轮", "the turn");
      const undo = !!receipt.undo_of, undone = !undo && this.undone(receipt.operation_id);
      row._label.textContent = undo ? t(`已恢复 ${n} 个文件到还原前的内容`, `Recovered ${n} file${n === 1 ? "" : "s"} to the pre-restore content`) : t(`已还原 ${n} 个文件到${turnText}之前`, `Restored ${n} file${n === 1 ? "" : "s"} to before ${turnText}`);
      row._label.title = receipt.paths.join("\n");
      row._action.hidden = undo;
      const locked = this.blocked(rootID), sameProject = this.o.project?.()?.id === receipt.project_id;
      row._action.disabled = undone || locked || !sameProject;
      row._action.textContent = undone ? t("已恢复", "Recovered") : t("恢复", "Recover");
      row._action.setAttribute("aria-label", undone ? t("这次还原已恢复", "This restore was already recovered") : t(`恢复这 ${n} 个文件到还原前`, `Recover these ${n} files to before the restore`));
      row._action.title = locked ? t("还原状态未知，请先刷新核实", "Restore state unknown; refresh to check") : "";
      const at = Date.parse(entry.time);
      row._time.textContent = Number.isFinite(at) ? new Date(at).toLocaleTimeString(this.english() ? "en-GB" : "zh-CN", { hour12: false }) : "";
      if (Number.isFinite(at)) row._time.dateTime = new Date(at).toISOString();
      return row;
    }
  }
  TurnRestore.reasonText = reasonText;
  TurnRestore.reversePatch = reversePatch;
  TurnRestore.REASONS = REASONS;
  window.BotsTeamTurnRestore = TurnRestore;
})();
