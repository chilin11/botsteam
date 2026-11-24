// This guard applies only to new tasks. Current runs and drafts stay accessible.
(function () {
  "use strict";
  let state = {missing:false, english:false}, card = null;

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
    button.addEventListener("click", () => state.openSettings?.("bots", state.employee?.id || ""));
    const add = document.createElement("button"); add.type = "button"; add.className = "text-btn model-setup-provider";
    add.addEventListener("click", openProviders);
    body.append(title, hint); card.append(body, add, button);
    island.parentNode.insertBefore(card, island);
    return card;
  }
  function render() {
    const el = ensureCard();
    if (!el) return;
    el.hidden = !state.missing;
    el.querySelector(".model-setup-title").textContent = state.team ? text("团队协调员暂不能接收新任务", "The team coordinator cannot accept new tasks") : text("此成员暂不能接收新任务", "This member cannot accept new tasks");
    el.querySelector(".model-setup-hint").textContent = text("在成员设置中选择服务商和模型，打开「接收新任务」后保存。历史和草稿会保留。", "In member settings, choose a provider and model, turn on Accept new tasks, then save. History and drafts are kept.");
    el.querySelector(".model-setup-action").textContent = text("成员设置", "Member settings");
    const add = el.querySelector(".model-setup-provider"); add.hidden = !state.needsProvider; add.textContent = text("添加模型服务", "Add model service");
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
  function sync({employee, project, english, team, openSettings, needsProvider} = {}) {
    state = {missing:!!project && !window.BotsTeamTargets.available(employee), english:!!english, employee, team, openSettings, needsProvider};
    render();
  }
  // Send gate: true means "do not send"; the card is already visible and gets focus.
  function blocks() {
    if (!state.missing) return false;
    render();
    const action = card?.querySelector(".model-setup-action");
    card?.classList.remove("is-attention"); void card?.offsetWidth; card?.classList.add("is-attention");
    action?.focus({preventScroll:true});
    return true;
  }
  window.BotsTeamModelGate = Object.freeze({sync, blocks, openProviders});
})();
