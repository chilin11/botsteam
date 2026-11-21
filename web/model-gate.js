// First-run guard: when the chat target has no usable model (the API resolves
// defaults/Leader fallbacks into employee.model_id), show a setup card above the
// composer and keep the draft instead of starting a task that can only fail.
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
    button.addEventListener("click", openProviders);
    body.append(title, hint); card.append(body, button);
    island.parentNode.insertBefore(card, island);
    return card;
  }
  function render() {
    const el = ensureCard();
    if (!el) return;
    el.hidden = !state.missing;
    el.querySelector(".model-setup-title").textContent = text("还没有可用的模型", "No model is ready yet");
    el.querySelector(".model-setup-hint").textContent = text("添加一个模型服务（API Key 或订阅登录）后即可开始对话。",
      "Add a model service (API key or subscription sign-in) to start chatting.");
    el.querySelector(".model-setup-action").textContent = text("＋ 添加模型服务", "+ Add model service");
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
  // Called from the composer refresh with the effective target (conversation override applied).
  function sync({employee, project, english} = {}) {
    state = {missing:!!project && !!employee && !employee.model_id, english:!!english};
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
