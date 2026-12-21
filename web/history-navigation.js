(function () {
  "use strict";
  // Keep asynchronous search navigation separate from the app's state owners.
  window.BotsTeamHistoryNavigation = options => async (hit, alive) => {
    const o = options, english = o.language() === "en", stamp = o.navigation();
    const current = () => alive() && stamp === o.navigation();
    const read = async path => {
      const response = await o.api(path), data = await response.json();
      if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
      return data;
    };
    if (o.busy()) throw new Error(english ? "Wait for the current operation to finish." : "请等待当前操作完成。");
    const task = await read(`/api/tasks/${encodeURIComponent(hit.task_id)}`);
    if (!current()) return false;
    let conversation;
    if (task.project_id !== hit.project_id || (task.conversation_id || "") !== (hit.conversation_id || "")) throw new Error(english ? "This conversation moved. Search again." : "此对话已移动，请重新搜索。");
    const project = await read(`/api/history/projects/${encodeURIComponent(task.project_id)}`);
    if (!current() || !o.canLeave()) return false;
    if (hit.conversation_id) {
      conversation = await read(`/api/conversations/${encodeURIComponent(hit.conversation_id)}?project_id=${encodeURIComponent(hit.project_id)}`);
      if (!current()) return false;
      if (conversation.archived) {
        if (!window.confirm(english ? "Restore this archived conversation and open it?" : "恢复这个已归档的会话并打开？")) return false;
        const response = await o.api(`/api/conversations/${encodeURIComponent(hit.conversation_id)}`, {method:"POST", body:{project_id:hit.project_id, archived:false}});
        const data = await response.json();
        if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
        if (!current()) return false;
        conversation = await read(`/api/conversations/${encodeURIComponent(hit.conversation_id)}?project_id=${encodeURIComponent(hit.project_id)}`);
        if (conversation.archived) throw new Error(english ? "Restore not confirmed. Refresh before retrying." : "恢复未确认，请刷新核对后重试。");
      }
    }
    if (!current()) return false;
    const view = task.channel === "direct" ? {type:"bot", id:task.assigned_employee_id} : {type:"project", id:task.project_id};
    const opened = o.activateProject(project, view);
    if (!opened || !alive()) return false;
    if (o.project()?.id !== task.project_id) throw new Error(english ? "This chat moved. Search again." : "此聊天已移动，请重新搜索。");
    if (conversation && !o.conversations().openHistory(conversation)) throw new Error(english ? "Could not select this conversation; retry after saving." : "未能选择此会话，请等待保存完成后重试。");
    const selected = o.navigation();
    await o.loadTasks();
    for (let i = 0; o.ready && !o.ready() && i < 150; i++) {
      if (!alive() || selected !== o.navigation()) return false;
      await new Promise(resolve => setTimeout(resolve, 50));
    }
    if (!alive() || selected !== o.navigation() || o.project()?.id !== task.project_id) return false;
    // Bounded history: a turn outside the loaded window is read around its own place first.
    if (o.ensureTask && !(await o.ensureTask(task.id, () => alive() && selected === o.navigation()))) return false;
    if (!alive() || selected !== o.navigation()) return false;
    if (task.parent_id || !o.locate) o.focusTask(task.id);
    else {
      const timeline = document.getElementById("chat-timeline");
      const matches = [...timeline.querySelectorAll("[data-task-id]")].filter(node => node.dataset.taskId === task.id);
      const target = hit.source === "reply" || hit.source === "summary" ? matches.find(node => node.dataset.messageId?.startsWith("assistant:") || node.classList.contains("chat-bot-message")) || matches.at(-1) : matches[0];
      if (!target || o.ready && !o.ready()) {
        // Fallback to gap-preserving window fetch when jumping to an older event outside the current replay window.
        if (hit.event_id && window.BotsTeamHistoryGap?.HistoryGap) {
          const gap = new window.BotsTeamHistoryGap.HistoryGap({ api: o.api, language: o.language });
          const win = await gap.jumpToEvent(task.project_id, hit.conversation_id || "", hit.event_id, 30);
          if (win?.events?.length) {
            const topBanner = gap.renderBanner("before", win.gap_before, () => o.loadTasks?.(true));
            const botBanner = gap.renderBanner("after", win.gap_after, () => o.loadTasks?.(true));
            if (topBanner && timeline) timeline.prepend(topBanner);
            if (botBanner && timeline) timeline.append(botBanner);
            return true;
          }
        }
        throw new Error(english ? "Conversation opened; history is still loading. Retry locating the result." : "会话已打开，历史仍在读取，请重试定位结果。");
      }
      target.scrollIntoView({block:"center",behavior:"instant"}); o.locate(target);
      target.classList.add("is-located"); setTimeout(() => target.classList.remove("is-located"), 1800);
    }
    return true;
  };
  window.BotsTeamHistoryNavigation.init = options => {
    window.BotsTeamForkReply?.attach(options); // Fork opens its branch with the same navigation primitives.
    window.BotsTeamCommandJobs?.attach(options); // authenticated workbench API for job state/stop
    const search = new window.BotsTeamHistorySearch({...options, onOpen:window.BotsTeamHistoryNavigation(options)});
    search.init(document.getElementById("btn-history-search"));
    // The sidebar box filters projects/team as you type; one row (or Enter) carries
    // the same text into chat-history search.
    const input = document.getElementById("sidebar-search-input"), row = document.getElementById("sidebar-search-chats"), label = document.getElementById("sidebar-search-chats-label");
    if (input && row && label) {
      const sync = () => { const query = input.value.trim(); row.hidden = !query; label.textContent = options.language() === "en" ? `Search chats for “${query}”` : `在聊天记录中搜索“${query}”`; };
      input.addEventListener("input", sync);
      input.addEventListener("keydown", event => { if (event.key === "Enter" && !event.isComposing && event.keyCode !== 229 && input.value.trim()) { event.preventDefault(); search.open(input.value); } });
      row.addEventListener("click", () => search.open(input.value));
      sync();
    }
    return search;
  };
})();
