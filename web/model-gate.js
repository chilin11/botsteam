// This guard applies only to new tasks. Current runs and drafts stay accessible.
(function () {
  "use strict";
  let state = {}, card = null;

  function text(zh, en) { return state.english ? en : zh; }
  function ensureCard() {
    if (card?.isConnected) return card;
    const island = document.querySelector(".dispatcher-island");
    if (!island?.parentNode) return null;
    card = document.createElement("div");
    card.className = "model-setup-card"; card.id = "model-setup-card"; card.hidden = true;
    card.setAttribute("role", "status");
    const body = document.createElement("div"); body.className = "model-setup-body";
    const title = document.createElement("strong"); title.className = "model-setup-title";
    const hint = document.createElement("span"); hint.className = "model-setup-hint";
    const button = document.createElement("button"); button.type = "button"; button.className = "model-setup-action";
    button.addEventListener("click", event => {
      event.stopPropagation(); // Keep the target popover open on this click.
      if (state.reason === "error") state.retryRoster?.();
      else if (state.reason === "missing" && state.chooseTarget) state.chooseTarget();
      else state.openSettings?.("bots", state.employee?.id || "");
    });
    const add = document.createElement("button"); add.type = "button"; add.className = "text-btn model-setup-provider";
    add.addEventListener("click", openProviders);
    body.append(title, hint); card.append(body, add, button);
    island.parentNode.insertBefore(card, island);
    return card;
  }
  function render() {
    const el = ensureCard();
    if (!el) return;
    const reason = state.reason, subject = state.team ? text("团队协调员", "The team coordinator") : text("此成员", "This member");
    el.hidden = !reason || reason === "loading";
    if (el.hidden) return;
    let title, hint, action = text("成员设置", "Member settings");
    if (reason === "error") {
      title = text("无法读取成员名单", "Could not load team members");
      hint = text("请重试。历史和草稿会保留。", "Try again. History and drafts are kept.");
      action = text("重试", "Retry");
    } else if (reason === "missing") {
      title = text(`${subject}已不在成员名单中`, `${subject} is no longer on the team`);
      hint = state.chooseTarget ? text("选择其他对话对象后即可继续。历史和草稿会保留。", "Choose another conversation target to continue. History and drafts are kept.") : text("可从侧栏打开其他成员的对话。当前历史和草稿会保留。", "Open another member's chat from the sidebar. This chat's history and draft are kept.");
      action = state.chooseTarget ? text("选择对话对象", "Choose conversation target") : text("查看成员", "View members");
    } else if (reason === "model") {
      title = text(`${subject}尚未配置模型`, `${subject} has no model configured`);
      hint = text("在成员设置中选择服务商和模型，打开「接收新任务」后保存。历史和草稿会保留。", "In member settings, choose a provider and model, turn on Accept new tasks, then save. History and drafts are kept.");
    } else {
      title = text(`${subject}已关闭接收新任务`, `${subject} is not accepting new tasks`);
      hint = text("如需继续，在成员设置中打开「接收新任务」并保存。无需重新选择模型。", "To continue, turn on Accept new tasks in member settings and save. No model change is needed.");
    }
    el.querySelector(".model-setup-title").textContent = title;
    el.querySelector(".model-setup-hint").textContent = hint;
    el.querySelector(".model-setup-action").textContent = action;
    const add = el.querySelector(".model-setup-provider"); add.hidden = reason !== "model" || !state.needsProvider; add.textContent = text("添加模型服务", "Add model service");
  }
  // Opens Settings → Providers, then the add chooser once the provider list has loaded.
  function openProviders() {
    document.getElementById("btn-sidebar-settings")?.click();
    let tries = 0;
    const next = () => {
      const pane = document.getElementById("pane-providers"), add = document.getElementById("btn-provider-new");
      if (pane?.classList.contains("is-list") && add && !add.disabled) { add.click(); return; }
      if (++tries < 30) setTimeout(next, 100);
    };
    setTimeout(next, 50);
  }
  // Use the global member, not a conversation's model override.
  function sync({employee, project, english, team, openSettings, needsProvider, rosterStatus = "ready", retryRoster, chooseTarget} = {}) {
    const targets = window.BotsTeamTargets;
    const reason = !project || targets.available(employee) ? "" : rosterStatus !== "ready" ? rosterStatus : !employee ? "missing" : targets.hasModel(employee) ? "disabled" : "model";
    state = {reason, english:!!english, employee, team, openSettings, needsProvider, retryRoster, chooseTarget};
    render();
    return reason;
  }
  // Send gate only. Loading suppresses the warning, not the admission check.
  function blocks() {
    if (!state.reason) return false;
    if (state.reason === "loading") return true;
    render();
    const action = card?.querySelector(".model-setup-action");
    card?.classList.remove("is-attention"); void card?.offsetWidth; card?.classList.add("is-attention");
    action?.focus({preventScroll:true});
    return true;
  }
  window.BotsTeamModelGate = Object.freeze({sync, blocks, openProviders});
})();
