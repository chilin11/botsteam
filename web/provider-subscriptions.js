// Subscription sign-in (modelled on PI-Desktop's /login): the bundled Pi runs
// the provider's own OAuth flow on the backend; this panel relays its steps —
// open the sign-in page, show a device code, answer a prompt — and then lets
// the user pick which of the subscription's models Bots may use.
(function () {
  "use strict";
  const node = (tag, className, text) => {
    const el = document.createElement(tag);
    el.className = className || "";
    if (text !== undefined) el.textContent = text;
    return el;
  };
  const POLL_MS = 1000;
  const services = {
    "openai-codex": { name: "ChatGPT Plus/Pro", detail: ["OpenAI Codex 模型 · 浏览器登录", "OpenAI Codex models · browser sign-in"], aliases: "openai chatgpt codex gpt" },
    anthropic: { name: "Claude Pro/Max", detail: ["Claude 模型 · 浏览器登录", "Claude models · browser sign-in"], aliases: "anthropic claude" },
    "github-copilot": { name: "GitHub Copilot", detail: ["设备码登录 · 支持 Enterprise", "Device code · Enterprise supported"], aliases: "github copilot microsoft" },
    "kimi-coding": { name: "Kimi Code", detail: ["Kimi 编程订阅 · 设备码登录", "Kimi coding plan · device code"], aliases: "kimi moonshot 月之暗面" },
    xai: { name: "Grok (xAI)", detail: ["Grok / X 订阅 · 设备码登录", "Grok / X subscription · device code"], aliases: "xai grok x" }
  };
  const serviceName = id => services[id]?.name || id;
  const compact = n => !n ? "" : n >= 1e6 ? `${+(n / 1e6).toFixed(2)}M` : `${Math.round(n / 1000)}K`;

  function openExternal(url) {
    const bridge = window.webkit?.messageHandlers?.openWebExternal;
    if (bridge) return Promise.resolve(bridge.postMessage({ url })).catch(() => window.open(url, "_blank", "noopener"));
    window.open(url, "_blank", "noopener");
    return Promise.resolve();
  }

  const methods = {
    async loadSubscriptions() {
      try { this.subscriptionInfo = await this.json("/api/subscriptions"); }
      catch { this.subscriptionInfo = null; }
      if (this.el("provider-chooser")?.hidden === false) this.renderChooser?.();
      return this.subscriptionInfo;
    },
    subscriptionTiles(box, query, tile) {
      const info = this.subscriptionInfo;
      if (!info?.providers?.length) return 0;
      const items = info.providers.filter(item => !query || `${item.id} ${serviceName(item.id)} ${services[item.id]?.aliases || ""}`.toLowerCase().includes(query));
      if (!items.length) return 0;
      const section = node("section", "provider-chooser-group is-subscription"), grid = node("div", "provider-chooser-grid");
      section.appendChild(node("h5", "", this.text("用订阅登录 · 无需 API Key", "Sign in with a subscription · no API key")));
      if (!info.supported) section.appendChild(node("p", "field-hint", this.text("当前系统暂不支持订阅登录。", "Subscription sign-in is not supported on this system yet.")));
      for (const item of items) {
        const english = this.options.language() === "en", base = services[item.id]?.detail?.[english ? 1 : 0] || item.id;
        const detail = item.conflict ? this.text(`已有同名 API Key 服务商「${item.id}」`, `An API-key provider already uses “${item.id}”`) : item.signedIn ? this.text("已登录 · ", "Signed in · ") + base : base;
        const button = tile(serviceName(item.id), detail, () => this.openSubscription(item.id), " is-subscription");
        button.disabled = this.busy || !info.supported || item.conflict;
        button.dataset.subscription = item.id;
        grid.appendChild(button);
      }
      section.appendChild(grid); box.appendChild(section);
      return items.length;
    },
    // Open the panel for one subscription; returns false if a draft blocks it.
    openSubscription(id, force = false) {
      if (this.busy || !this.edit(null, force)) return false;
      const pane = this.el("pane-providers");
      pane.classList.add("is-subscription");
      pane.querySelector?.(".provider-detail")?.classList.add("is-subscription");
      this.el("provider-subscription").hidden = false;
      this.setProviderView?.("editor");
      const info = this.subscriptionInfo?.providers?.find(item => item.id === id);
      this.selected = info?.signedIn ? id : null;
      this.subscription = { id, catalog: [], chosen: new Set((info?.models || []).map(model => model.id)), login: null, opened: "", loading: false };
      const running = this.subscriptionInfo?.login;
      if (running?.provider === id) this.subscription.login = running;
      this.el("provider-editing-label").textContent = serviceName(id);
      this.renderProviders();
      this.renderSubscription();
      if (info?.signedIn) this.loadSubscriptionCatalog();
      if (running?.provider === id && running.status === "running") this.pollSubscription(running.id);
      return true;
    },
    closeSubscription() {
      const pane = this.el("pane-providers"), panel = this.el("provider-subscription");
      if (!panel || panel.hidden) return;
      clearTimeout(this.subscriptionTimer);
      pane.classList.remove("is-subscription");
      pane.querySelector?.(".provider-detail")?.classList.remove("is-subscription");
      panel.hidden = true; panel.replaceChildren();
      this.subscription = null;
    },
    subscriptionState() { return this.subscriptionInfo?.providers?.find(item => item.id === this.subscription?.id); },
    async startSubscriptionLogin() {
      const sub = this.subscription;
      if (!sub || sub.starting) return;
      sub.starting = true; this.renderSubscription();
      try {
        const login = await this.json(`/api/subscriptions/${encodeURIComponent(sub.id)}/login`, { method: "POST", body: { browser: true } });
        if (this.subscription !== sub) return; // the user moved on; never touch the current panel's polling
        sub.login = login;
        this.pollSubscription(login.id);
      } catch (error) { this.feedback(error.message, true); }
      finally { sub.starting = false; if (this.subscription === sub) this.renderSubscription(); }
    },
    pollSubscription(loginId) {
      clearTimeout(this.subscriptionTimer);
      const sub = this.subscription;
      const step = async () => {
        if (this.subscription !== sub || sub.login?.id !== loginId) return;
        try { sub.login = await this.json(`/api/subscription-logins/${encodeURIComponent(loginId)}`); }
        catch (error) { sub.login = { ...sub.login, status: "failed", error: error.message }; }
        if (this.subscription !== sub || sub.login?.id !== loginId) return;
        this.autoOpenSignIn(sub);
        if (sub.login.status === "succeeded") return this.finishSubscriptionLogin(sub);
        const signature = JSON.stringify(sub.login);
        if (signature !== sub.rendered) { sub.rendered = signature; this.renderSubscription(); }
        if (sub.login.status === "running") this.subscriptionTimer = setTimeout(step, POLL_MS);
      };
      this.subscriptionTimer = setTimeout(step, 150);
    },
    // The desktop app opens the provider page once per sign-in; a browser
    // page cannot (pop-up blocking), so it shows the link instead.
    autoOpenSignIn(sub) {
      const url = sub.login?.authUrl || sub.login?.verificationUri;
      if (!url || sub.opened === sub.login.id || !window.webkit?.messageHandlers?.openWebExternal) return;
      sub.opened = sub.login.id;
      openExternal(url);
    },
    async finishSubscriptionLogin(sub) {
      this.feedback(this.text(`已登录 ${serviceName(sub.id)}。`, `Signed in to ${serviceName(sub.id)}.`));
      await this.load();
      if (this.subscription !== sub) return;
      this.selected = sub.id;
      this.renderProviders();
      await this.loadSubscriptionCatalog({ recommend: !sub.chosen.size });
    },
    async loadSubscriptionCatalog(options = {}) {
      const sub = this.subscription;
      if (!sub) return;
      sub.loading = true; sub.catalogError = ""; this.renderSubscription();
      try {
        const data = await this.json(`/api/subscriptions/${encodeURIComponent(sub.id)}/catalog`);
        if (this.subscription !== sub) return;
        sub.catalog = data.models || [];
        if (options.recommend && window.BotsTeamProviderWizard) {
          let hints = {};
          try { hints = (await this.json("/api/models/metadata", { method: "POST", body: { ids: sub.catalog.map(model => model.id), providerId: sub.id } })).hints || {}; } catch { /* no hints, no guesses */ }
          if (this.subscription !== sub) return;
          const ids = window.BotsTeamProviderWizard.recommend(sub.catalog, hints);
          sub.chosen = new Set(ids);
          if (ids.length) this.dirty = true;
          this.feedback(ids.length
            ? this.text(`已登录 · 已勾选推荐的 ${ids.length} 个模型，点“保存模型”后 Bot 即可选用。`, `Signed in · ${ids.length} recommended models selected. Save models to let Bots use them.`)
            : this.text("已登录 · 勾选要给 Bot 使用的模型后保存。", "Signed in · select the models Bots may use, then save."));
        }
      } catch (error) { if (this.subscription === sub) sub.catalogError = error.message; }
      finally { if (this.subscription === sub) { sub.loading = false; this.renderSubscription(); } }
    },
    toggleSubscriptionModel(id, on) {
      const sub = this.subscription;
      if (!sub || this.busy) return;
      if (on) sub.chosen.add(id); else sub.chosen.delete(id);
      this.dirty = true; this.renderSubscription();
    },
    async saveSubscriptionModels() {
      const sub = this.subscription;
      if (!sub || this.busy) return;
      const known = new Map([...(this.subscriptionState()?.models || []), ...sub.catalog].map(model => [model.id, model]));
      const models = [...sub.chosen].map(id => known.get(id)).filter(Boolean);
      this.busy = true; this.renderSubscription();
      try {
        await this.json(`/api/subscriptions/${encodeURIComponent(sub.id)}/models`, { method: "POST", body: { models } });
        this.dirty = false;
        await this.load();
        this.feedback(this.text(`已保存 ${models.length} 个模型，用于后续任务。`, `Saved ${models.length} models for subsequent tasks.`));
      } catch (error) { this.feedback(error.message, true); }
      finally { this.busy = false; this.renderProviders(); if (this.subscription === sub) this.renderSubscription(); }
    },
    async logoutSubscription() {
      const sub = this.subscription;
      if (!sub || this.busy) return;
      if (!confirm(this.text(`退出 ${serviceName(sub.id)}？使用这些模型的 Bot 需要改用其他模型；已勾选的模型会保留，重新登录后恢复。`, `Sign out of ${serviceName(sub.id)}? Bots using these models need another model; your model selection is kept for the next sign-in.`))) return;
      this.busy = true; this.renderSubscription();
      try {
        await this.json(`/api/subscriptions/${encodeURIComponent(sub.id)}/logout`, { method: "POST", body: {} });
        this.dirty = false; sub.catalog = []; sub.login = null;
        await this.load();
        this.selected = null; this.renderProviders();
        this.feedback(this.text("已退出登录。", "Signed out."));
      } catch (error) { this.feedback(error.message, true); }
      finally { this.busy = false; this.renderProviders(); if (this.subscription === sub) this.renderSubscription(); }
    },
    async subscriptionInput(text) {
      const sub = this.subscription, login = sub?.login;
      if (!login || login.status !== "running") return;
      try {
        const state = await this.json(`/api/subscription-logins/${encodeURIComponent(login.id)}/input`, { method: "POST", body: { text } });
        if (this.subscription !== sub || sub.login?.id !== login.id) return;
        sub.login = state; this.pollSubscription(login.id);
      }
      catch (error) { this.feedback(error.message, true); }
    },
    async cancelSubscriptionLogin() {
      const login = this.subscription?.login;
      if (!login || login.status !== "running") return;
      try { await this.json(`/api/subscription-logins/${encodeURIComponent(login.id)}/cancel`, { method: "POST", body: {} }); } catch { /* poll reports the result */ }
    },
    promptLabel(login) {
      const prompt = login.prompt || "";
      if (/enterprise/i.test(prompt)) return this.text("GitHub Enterprise 域名（个人 GitHub 账号直接留空提交）", "GitHub Enterprise domain (leave blank for a personal GitHub account)");
      if (/paste/i.test(prompt) && /code#state/i.test(prompt)) return this.text("登录后把 Anthropic 页面显示的授权码粘贴到这里", "After signing in, paste the code Anthropic shows");
      if (/paste/i.test(prompt)) return this.text("通常会自动完成。若浏览器停在打不开的 localhost 页面（或浏览器在另一台设备上），把地址栏的完整网址粘贴到这里", "This usually completes by itself. If the browser stops on an unreachable localhost page (or runs on another device), paste the full address-bar URL here");
      return prompt;
    },
    renderSubscriptionLogin(login, parent) {
      const box = node("div", "subscription-login"), running = login.status === "running";
      box.dataset.status = login.status;
      const title = { running: this.text("正在登录…", "Signing in…"), failed: this.text("登录失败", "Sign-in failed"), cancelled: this.text("登录已取消", "Sign-in cancelled"), succeeded: this.text("登录成功", "Signed in") }[login.status] || login.status;
      box.appendChild(node("strong", "subscription-login-title", title));
      if (running && login.userCode) {
        const code = node("div", "subscription-device-code");
        code.append(node("span", "field-hint", this.text("在打开的页面输入这个代码：", "Enter this code on the page:")), node("code", "", login.userCode));
        const copy = node("button", "grok-btn grok-btn-subtle", this.text("复制代码", "Copy code")); copy.type = "button";
        copy.addEventListener("click", () => navigator.clipboard?.writeText(login.userCode));
        code.appendChild(copy); box.appendChild(code);
      }
      const url = running && (login.authUrl || login.verificationUri);
      if (url) {
        const row = node("div", "subscription-login-actions");
        const open = node("a", "grok-btn grok-btn-primary", this.text("打开登录页面", "Open sign-in page"));
        open.href = url; open.target = "_blank"; open.rel = "noopener noreferrer";
        open.addEventListener("click", event => { event.preventDefault(); openExternal(url); });
        const copy = node("button", "grok-btn grok-btn-subtle", this.text("复制链接", "Copy link")); copy.type = "button";
        copy.addEventListener("click", () => navigator.clipboard?.writeText(url));
        row.append(open, copy); box.appendChild(row);
      }
      if (running && login.prompt) {
        const form = node("form", "subscription-prompt"), label = node("label", "", this.promptLabel(login)), input = node("input", "grok-input"), submit = node("button", "grok-btn grok-btn-subtle", this.text("提交", "Submit"));
        input.id = "subscription-prompt-input"; label.htmlFor = input.id; input.autocomplete = "off"; input.spellcheck = false;
        input.placeholder = (login.prompt.match(/\(([^()]*)\):?\s*$/) || [])[1] || "";
        submit.type = "submit";
        form.addEventListener("submit", event => { event.preventDefault(); this.subscriptionInput(input.value); input.value = ""; });
        const row = node("div", "inline-form-row"); row.append(input, submit);
        form.append(label, row); box.appendChild(form);
      }
      if (login.lines?.length) box.appendChild(node("p", "subscription-login-log", login.lines.slice(-3).join("\n")));
      if (login.error) box.appendChild(node("p", "subscription-login-error", login.error));
      if (running) {
        const cancel = node("button", "text-btn", this.text("取消登录", "Cancel sign-in")); cancel.type = "button";
        cancel.addEventListener("click", () => this.cancelSubscriptionLogin());
        box.appendChild(cancel);
      }
      parent.appendChild(box);
    },
    renderSubscription() {
      const panel = this.el("provider-subscription"), sub = this.subscription;
      if (!panel || !sub) return;
      const state = this.subscriptionState() || { id: sub.id, signedIn: false, models: [] }, login = sub.login;
      const running = login?.status === "running";
      const focus = document.activeElement?.id === "subscription-prompt-input" ? document.activeElement.value : null;
      panel.replaceChildren();
      const head = node("header", "subscription-head");
      head.append(node("h4", "", serviceName(sub.id)), node("span", "subscription-status" + (state.signedIn ? " is-on" : ""), state.signedIn ? this.text("已登录", "Signed in") : this.text("未登录", "Not signed in")));
      panel.appendChild(head);
      panel.appendChild(node("p", "field-hint", this.text("由内置 Pi 完成该服务商的官方登录，凭据只保存在本机 BotsTeam 数据目录，并在任务运行时自动续期。", "The bundled Pi runs the provider's own sign-in. Credentials stay in BotsTeam's local data folder and are refreshed automatically during tasks.")));
      if (sub.id === "anthropic") panel.appendChild(node("p", "subscription-warning", this.text("Anthropic 说明：第三方工具使用 Claude 订阅时计入“额外用量（extra usage）”，按 token 单独计费，不占套餐额度。可在 claude.ai/settings/usage 管理。", "Anthropic: third-party harness usage draws from extra usage and is billed per token, not your Claude plan limits. Manage it at claude.ai/settings/usage.")));
      const actions = node("div", "subscription-actions");
      const login_ = node("button", "grok-btn " + (state.signedIn ? "grok-btn-subtle" : "grok-btn-primary"), sub.starting ? this.text("正在启动…", "Starting…") : state.signedIn ? this.text("重新登录", "Sign in again") : this.text("登录", "Sign in"));
      login_.type = "button"; login_.disabled = this.busy || running || sub.starting || !this.subscriptionInfo?.supported;
      login_.addEventListener("click", () => this.startSubscriptionLogin());
      actions.appendChild(login_);
      if (state.signedIn) {
        const out = node("button", "grok-btn grok-btn-danger", this.text("退出登录", "Sign out")); out.type = "button"; out.disabled = this.busy || running;
        out.addEventListener("click", () => this.logoutSubscription());
        actions.appendChild(out);
      }
      panel.appendChild(actions);
      if (login && login.status !== "succeeded") this.renderSubscriptionLogin(login, panel);
      if (state.signedIn) {
        const models = node("section", "subscription-models"), heading = node("div", "provider-model-heading");
        heading.append(node("strong", "", this.text("给 Bot 使用的模型", "Models for Bots")), node("span", "field-hint", this.text(`已选 ${sub.chosen.size} / ${sub.catalog.length || state.models.length}`, `${sub.chosen.size} / ${sub.catalog.length || state.models.length} selected`)));
        models.appendChild(heading);
        const list = node("div", "model-catalog-list");
        const rows = sub.catalog.length ? sub.catalog : state.models;
        if (sub.loading) list.appendChild(node("p", "settings-empty", this.text("正在读取模型…", "Loading models…")));
        else if (sub.catalogError) list.appendChild(node("p", "settings-empty", sub.catalogError));
        for (const model of sub.loading ? [] : rows) {
          const row = node("label", "model-catalog-row"), box = node("input");
          box.type = "checkbox"; box.checked = sub.chosen.has(model.id); box.disabled = this.busy;
          box.setAttribute("aria-label", `${this.text("选择", "Select")} ${model.id}`);
          box.addEventListener("change", () => this.toggleSubscriptionModel(model.id, box.checked));
          const identity = node("span", "model-catalog-identity"); identity.appendChild(node("span", "model-catalog-id", model.id));
          if (model.name && model.name !== model.id) identity.appendChild(node("span", "model-catalog-name", model.name));
          row.append(box, identity, node("span", "model-catalog-meta", compact(model.contextWindow) ? `${compact(model.contextWindow)} ctx` : ""));
          const card = node("div", "model-catalog-card" + (box.checked ? " is-selected" : "")); card.appendChild(row); list.appendChild(card);
        }
        models.appendChild(list);
        const save = node("button", "grok-btn grok-btn-primary", this.text("保存模型", "Save models")); save.type = "button"; save.disabled = this.busy || sub.loading;
        save.addEventListener("click", () => this.saveSubscriptionModels());
        models.appendChild(save);
        panel.appendChild(models);
      }
      if (focus !== null) { const input = this.el("subscription-prompt-input"); if (input) { input.value = focus; input.focus?.(); } }
    }
  };

  window.BotsTeamProviderSubscriptions = Object.freeze({ methods, services, openExternal });
})();
