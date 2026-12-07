// "Fork from this reply" for single-Bot chats. Non-destructive: one click, no
// confirmation, failures are reported in place and never retried automatically.
(function () {
  "use strict";
  let o = null; // navigation primitives shared with history search (history-navigation.js)
  const requests = new Map(); // `${task}:${event}` -> idempotent request_id, reused by a manual retry
  const SVG = "http://www.w3.org/2000/svg";
  const REASONS = {
    conversation_busy: ["原对话仍有排队、运行或维护中的工作，结束后再试", "the source chat still has queued, running or maintenance work; try after it finishes"],
    fork_context_unavailable: ["无法确认这条回复对应的完整模型上下文（例如位于已压缩的历史中），暂不支持分叉", "the exact model context for this reply can't be verified (for example, it is before a compaction)"],
    fork_not_single_chat: ["只有单 Bot 单聊中已完成的回复可以分叉", "only a completed reply in a single-Bot chat can be forked"],
    fork_source_not_found: ["原回复已不可用", "the source reply is no longer available"],
    invalid_fork_anchor: ["这条回复没有可分叉的边界", "this reply has no fork boundary"],
    fork_request_conflict: ["请求冲突，请重试", "the request conflicted; retry"],
    fork_unavailable: ["聊天引擎暂不可用", "the chat engine is unavailable"],
  };
  const english = () => o?.language?.() === "en";
  const t = (zh, en) => english() ? en : zh;
  function attach(options) { o = options; }
  const directoryless = () => { const p = o?.project?.(); return !!p?.id?.startsWith("direct_") && !window.BotsTeamWorkspace?.root?.(p); };
  // Shown only on finished, spoken replies of a single-Bot chat (never team, member,
  // plan, Loop, running or empty replies). The server re-verifies every rule.
  function state(entry) {
    const task = entry?.task;
    if (!o || !task || task.parent_id || task.mode !== "direct" || task.status !== "completed" || !Number.isSafeInteger(entry.forkEventID) || entry.forkEventID <= 0 || !String(entry.text || "").trim()) return "";
    if (document.getElementById("chat-timeline")?.dataset.view !== "bot" || o.conversations?.()?.current?.()?.loop_id) return "";
    return directoryless() ? "directoryless" : "ok";
  }
  function icon(button) {
    if (typeof document.createElementNS !== "function") { button.textContent = "⑂"; return; }
    const svg = document.createElementNS(SVG, "svg");
    for (const [k, v] of Object.entries({ viewBox: "0 0 24 24", width: "14", height: "14", fill: "none", stroke: "currentColor", "stroke-width": "1.8", "stroke-linecap": "round", "aria-hidden": "true" })) svg.setAttribute(k, v);
    for (const d of ["M6 3v12", "M18 9a3 3 0 1 0 0-6 3 3 0 0 0 0 6Z", "M6 21a3 3 0 1 0 0-6 3 3 0 0 0 0 6Z", "M18 9a9 9 0 0 1-9 9"]) { const p = document.createElementNS(SVG, "path"); p.setAttribute("d", d); svg.appendChild(p); }
    button.replaceChildren(svg);
  }
  function decorate(ref, entry) {
    const copy = ref.copyBtn || ref.card?.querySelector?.(".copy-reply-button"), status = state(entry);
    if (!copy || (!ref.forkButton && !status)) return;
    let button = ref.forkButton;
    if (!button) {
      button = document.createElement("button"); button.type = "button"; button.className = "task-message-button fork-reply-button"; icon(button);
      copy.insertAdjacentElement ? copy.insertAdjacentElement("afterend", button) : copy.parentElement?.appendChild(button);
      button.addEventListener("click", () => fork(ref));
      ref.forkButton = button;
    }
    ref.forkEntry = entry;
    // Same visibility as the copy button; a running request keeps it busy.
    button.hidden = !status || copy.hidden;
    button.disabled = !!ref.forkBusy || status !== "ok";
    button.setAttribute("aria-busy", String(!!ref.forkBusy));
    const label = status === "directoryless" ? t("无工作目录的单聊暂不支持在此打开分叉", "Forks of chats without a working folder can't be opened here yet")
      : t("从这条回复分叉新对话（只复制对话历史，不复制项目文件，也不回滚文件）", "Fork a new chat from this reply (copies chat history only; no project files are copied or rolled back)");
    button.title = label; button.setAttribute("aria-label", label);
  }
  function showError(ref, message) {
    if (!ref.forkError) {
      ref.forkError = document.createElement("div"); ref.forkError.className = "fork-reply-error"; ref.forkError.setAttribute("role", "alert");
      ref.card.appendChild(ref.forkError);
    }
    const text = document.createElement("span"), retry = document.createElement("button");
    text.textContent = t(`分叉失败：${message}。原对话未改变。`, `Fork failed: ${message}. The original chat is unchanged.`);
    retry.type = "button"; retry.className = "text-btn"; retry.textContent = t("重试", "Retry"); retry.addEventListener("click", () => fork(ref));
    ref.forkError.replaceChildren(text, retry); ref.forkError.hidden = false;
  }
  async function read(path) {
    const response = await o.api(path), data = await response.json();
    if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
    return data;
  }
  // Same navigation as the Recent rail: the source draft is saved by the switch and
  // the new branch opens with an empty, focused composer.
  async function open(result) {
    const pid = encodeURIComponent(result.project_id);
    const [project, chat] = await Promise.all([read(`/api/history/projects/${pid}`), read(`/api/conversations/${encodeURIComponent(result.conversation_id)}?project_id=${pid}`)]);
    if (project?.id !== result.project_id || chat?.id !== result.conversation_id) throw new Error(t("分支已创建，但未能载入", "the branch was created but could not be loaded"));
    if (o.project()?.id === project.id && !o.canLeave()) return false;
    if (!o.activateProject(project, { type: "project", id: project.id })) return false;
    if (!o.conversations()?.openHistory(chat)) throw new Error(t("分支已创建，请从侧栏打开", "the branch was created; open it from the sidebar"));
    return true;
  }
  function origin(entry, result) {
    const notice = document.getElementById("workspace-notice"), host = document.getElementById("workspace-notice-text");
    if (!notice || !host) return;
    const at = new Date(entry.time), when = Number.isFinite(at.getTime()) ? `${String(at.getMonth() + 1).padStart(2, "0")}-${String(at.getDate()).padStart(2, "0")} ${String(at.getHours()).padStart(2, "0")}:${String(at.getMinutes()).padStart(2, "0")}` : "";
    const title = entry.task.title || t("原对话", "original chat"), jump = document.createElement("button");
    host.textContent = t(`分叉自「${title}」${when ? ` · ${when}` : ""} `, `Forked from “${title}”${when ? ` · ${when}` : ""} `);
    jump.type = "button"; jump.className = "text-btn"; jump.textContent = t("查看原处", "View source");
    jump.addEventListener("click", () => {
      const go = window.BotsTeamHistoryNavigation?.(o), source = result.source || {};
      go?.({ task_id: source.task_id, project_id: result.project_id, conversation_id: source.conversation_id || "", event_id: source.event_id, source: "reply" }, () => true).catch(error => { host.textContent = error.message; });
    });
    host.appendChild(jump); notice.hidden = false; notice.classList.remove("is-error"); notice.setAttribute("role", "status");
  }
  async function fork(ref) {
    const entry = ref.forkEntry;
    if (!o || ref.forkBusy || state(entry) !== "ok") return;
    const key = `${entry.task.id}:${entry.forkEventID}`;
    if (!requests.has(key)) requests.set(key, `fork-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`);
    ref.forkBusy = true; decorate(ref, entry);
    if (ref.forkError) ref.forkError.hidden = true;
    try {
      const response = await o.api(`/api/tasks/${encodeURIComponent(entry.task.id)}/fork`, { method: "POST", body: { assistant_end_event_id: entry.forkEventID, request_id: requests.get(key) } });
      const data = await response.json().catch(() => ({}));
      if (!response.ok) {
        if (data.code === "fork_request_conflict") requests.delete(key);
        const reason = REASONS[data.code];
        throw new Error(reason ? reason[english() ? 1 : 0] : data.error || `HTTP ${response.status}`);
      }
      if (typeof data.conversation_id !== "string" || !data.conversation_id || typeof data.project_id !== "string" || !data.project_id) throw new Error(t("分叉回执无效", "invalid fork receipt"));
      if (await open(data)) origin(entry, data);
    } catch (error) { showError(ref, error?.message || String(error)); }
    finally { ref.forkBusy = false; if (ref.forkButton?.isConnected !== false) decorate(ref, ref.forkEntry); }
  }
  window.BotsTeamForkReply = Object.freeze({ attach, decorate, state, fork });
})();
