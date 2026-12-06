// WorkBuddy OAuth: credentials and the pending flow belong to the host, by region.
(function () {
  "use strict";
  const regions = new Map([["workbuddy-cn", "cn"], ["workbuddy-ai", "global"]]);
  const node = (tag, cls, text) => {
    const el = document.createElement(tag);
    el.className = cls || "";
    if (text !== undefined) el.textContent = text;
    return el;
  };
  const modelMap = models => new Map((models || []).map(m => [m.id, m]));
  const methods = {
    workBuddyName(id) {
      return id === "workbuddy-cn" ? this.text("WorkBuddy 中国版", "WorkBuddy China") : this.text("WorkBuddy 国际版", "WorkBuddy Global");
    },
    workBuddyTiles(box, query, tile) {
      const section = node("section", "provider-chooser-group is-subscription"), grid = node("div", "provider-chooser-grid");
      for (const [id, region] of regions) {
        const keywords = `${id} tencent 腾讯 workbuddy oauth ${region === "cn" ? "中国 国内 china cn" : "国际 全球 global ai"}`;
        if (query && !query.split(/\s+/).every(term => keywords.includes(term))) continue;
        const conflict = this.providers.some(p => p.id === id && p.kind !== "workbuddy");
        const detail = conflict ? this.text("同名服务商已存在", "Provider ID already in use") : this.text("在浏览器中登录", "Sign in with your browser");
        const button = tile(this.workBuddyName(id), detail, () => this.openWorkBuddy(id), " is-subscription");
        button.disabled = this.busy || conflict;
        grid.appendChild(button);
      }
      if (grid.children.length) {
        section.append(node("h5", "", "WorkBuddy · OAuth"), grid); box.appendChild(section);
      }
      return grid.children.length;
    },
    openWorkBuddy(id, force = false) {
      if (!regions.has(id) || this.providers.some(p => p.id === id && p.kind !== "workbuddy") || !this.edit(null, force)) return false;
      const pane = this.el("pane-providers");
      pane.classList.add("is-subscription");
      pane.querySelector?.(".provider-detail")?.classList.add("is-subscription");
      this.el("provider-subscription").hidden = false;
      this.setProviderView("editor");
      this.selected = id;
      this.el("provider-editing-label").textContent = this.workBuddyName(id);
      this.renderProviders();
      const panel = this.workBuddy = { id, base: `/api/workbuddy/${regions.get(id)}`, changes: new Map(), info: null, url: "", busy: "", error: "" };
      this.workBuddyAction(panel, "read");
      return true;
    },
    closeWorkBuddy() {
      if (!this.workBuddy) return;
      clearTimeout(this.workBuddy.timer);
      this.workBuddy = null; // Keep host login pending; reopening resumes polling and offers Cancel.
    },
    workBuddyAction(panel, action, body = {}) {
      if (this.workBuddy !== panel || panel.busy) return;
      clearTimeout(panel.timer);
      const polling = action === "poll";
      if (!polling) { panel.busy = action; panel.error = ""; this.renderWorkBuddy(); }
      // Reopening the same region waits for an in-flight POST, so its first GET
      // sees any new pending login or saved models. The other region is independent.
      const jobs = this.workBuddyJobs ||= new Map();
      const current = () => this.workBuddy === panel && (!polling || !panel.busy);
      const task = (jobs.get(panel.id) || Promise.resolve()).then(async () => {
        if (!current()) return;
        let changed = true;
        try {
          let result;
          if (action === "models") {
            const save = async () => {
              if (!current()) return;
              // Preserve enabled entries absent from this pane's catalog.
              const latest = await this.json(panel.base);
              if (!current()) return;
              const enabled = modelMap(latest.models), catalog = modelMap(latest.catalog);
              for (const [id, model] of panel.changes) {
                if (model) enabled.set(id, enabled.get(id) || catalog.get(id) || model);
                else enabled.delete(id);
              }
              return this.json(`${panel.base}/models`, { method: "POST", body: { models: [...enabled.values()] } });
            };
            // Same-origin panes serialize the full read/modify/write when Web Locks are available.
            const locks = window.navigator?.locks;
            result = locks ? await locks.request(panel.base, save) : await save();
            if (!result) return;
          } else result = action === "read" ? await this.json(panel.base) : await this.json(`${panel.base}/${action}`, { method: "POST", body });
          if (["models", "remove", "select"].includes(action) || (polling && result.done)) this.load(); // refresh Bot pickers, not the panel draft
          if (!current()) return;
          if (action === "login") {
            panel.info.pending = true;
            const url = new URL(result.url);
            if (url.protocol !== "https:") throw new Error(this.text("无效的登录链接", "Invalid sign-in link"));
            panel.url = url.href;
          } else if (action === "catalog") {
            panel.info.catalog = result.models || [];
          } else if (polling && !result.done) {
            changed = false; // Do not replace the focused link or Cancel button on each poll.
          } else {
            if (action === "models") { panel.changes.clear(); this.dirty = false; }
            if (action === "cancel" || polling) panel.url = "";
            const info = action === "read" ? result : await this.json(panel.base);
            if (!current()) return;
            panel.info = info;
            if (!info.pending) panel.url = "";
          }
        } catch (error) {
          if (!current()) return;
          panel.error = error.message;
          // A timeout need not mean the mutation failed. Read again before
          // restarting sign-in or editing against an unknown server state.
          panel.info = null; panel.url = "";
        } finally {
          if (current()) {
            panel.busy = "";
            if (changed) this.renderWorkBuddy();
            if (panel.info?.pending) panel.timer = setTimeout(() => this.workBuddyAction(panel, "poll"), 1500);
          }
        }
      });
      jobs.set(panel.id, task);
      return task.finally(() => { if (jobs.get(panel.id) === task) jobs.delete(panel.id); });
    },
    renderWorkBuddy() {
      const panel = this.workBuddy;
      if (!panel) return;
      const root = this.el("provider-subscription"), info = panel.info, t = this.text.bind(this);
      const current = () => this.workBuddy === panel && panel.info === info && !panel.busy;
      const act = (action, body) => current() && this.workBuddyAction(panel, action, body);
      const button = (label, fn, cls = "grok-btn-subtle") => {
        const el = node("button", `grok-btn ${cls}`, label); el.type = "button"; el.disabled = !!panel.busy;
        el.addEventListener("click", () => current() && fn()); return el;
      };
      const heading = node("header", "subscription-head"); heading.appendChild(node("h4", "", this.workBuddyName(panel.id)));
      root.replaceChildren(heading);
      if (panel.error) root.appendChild(node("p", "subscription-login-error", panel.error));
      if (!info) {
        root.appendChild(panel.busy ? node("p", "field-hint", t("正在读取账号…", "Loading accounts…")) : button(t("重试", "Retry"), () => act("read")));
        return;
      }
      const accounts = info.accounts || [], tools = node("div", "subscription-actions");
      root.appendChild(node("p", "field-hint", t("通过 WorkBuddy 网页授权，无需填写密钥。切换账号只影响新任务，进行中的任务继续使用原账号。", "Authorize on the WorkBuddy website; no API key is needed. Switching accounts affects new runs only. Active runs keep their original account.")));
      if (info.pending) {
        root.appendChild(node("p", "field-hint", panel.url ? t("打开登录页面完成授权，完成后此处会自动更新。", "Open the sign-in page to authorize. This panel updates automatically.") : t("正在等待之前的登录。如果已关闭授权页面，请取消后重新登录。", "Waiting for an earlier sign-in. If you closed its browser page, cancel and sign in again.")));
        if (panel.url) {
          const open = node("a", "grok-btn grok-btn-primary", t("打开 WorkBuddy 登录页面", "Open WorkBuddy sign-in"));
          open.href = panel.url; open.target = "_blank"; open.rel = "noopener noreferrer";
          open.addEventListener("click", event => { event.preventDefault(); if (current()) window.BotsTeamProviderSubscriptions.openExternal(open.href); });
          tools.appendChild(open);
        }
        tools.appendChild(button(t("取消登录", "Cancel sign-in"), () => act("cancel")));
      } else tools.appendChild(button(t("添加 WorkBuddy 账号", "Add WorkBuddy account"), () => act("login"), "grok-btn-primary"));
      root.appendChild(tools);
      const pool = node("ul", "antigravity-pool-list");
      for (const account of accounts) {
        const name = account.name || account.id, active = account.id === info.active;
        const row = node("li", "antigravity-pool-row" + (active ? " is-active" : "")), actions = node("div", "antigravity-pool-tools");
        row.appendChild(node("strong", "antigravity-pool-name", name));
        if (active) row.appendChild(node("span", "subscription-status is-on", t("当前账号", "Active account")));
        if (!info.pending) {
          if (!active) actions.appendChild(button(t(`切换到 ${name}`, `Switch to ${name}`), () => act("select", { id: account.id })));
          actions.appendChild(button(t(`移除 ${name}`, `Remove ${name}`), () => confirm(t(`从 BotsTeam 移除账号 ${name}？`, `Remove ${name} from BotsTeam?`)) && act("remove", { id: account.id }), "grok-btn-danger"));
        }
        row.appendChild(actions); pool.appendChild(row);
      }
      if (!accounts.length) root.appendChild(node("p", "field-hint", t("尚未添加账号。", "No accounts added yet.")));
      else {
        const rotation = node("label", "antigravity-pool-auto"), check = node("input"); check.type = "checkbox"; check.checked = !!info.rotate; check.disabled = !!(panel.busy || info.pending);
        check.addEventListener("change", () => act("rotation", { enabled: check.checked }));
        rotation.append(check, node("span", "", t("每次新任务轮流使用下一个账号", "Use accounts round-robin for new runs")));
        root.append(pool, rotation);
      }
      if (info.pending || (!accounts.length && !info.models?.length)) return;
      const models = node("section", "subscription-models"), list = node("div", "model-catalog-list");
      models.append(node("strong", "", t("给 Bot 使用的模型", "Models for Bots")), node("p", "field-hint", t("默认刷新只列零积分模型。刷新全部可能包含消耗积分或价格未知的模型，勾选并保存后才能使用。", "Refresh lists zero-credit models by default. Refresh all also lists metered and unpriced models. Select and save models to enable them.")));
      if (accounts.length) models.append(button(t("刷新模型列表", "Refresh catalog"), () => act("catalog")), button(t("刷新全部（含积分模型）", "Refresh all (includes credit models)"), () => act("catalog", { includePaid: true })));
      const enabled = modelMap(info.models), rows = modelMap(info.catalog);
      for (const [id, model] of enabled) if (!rows.has(id)) rows.set(id, model);
      for (const [id, m] of panel.changes) if (m && !rows.has(id)) rows.set(id, m);
      const save = button(t("保存模型", "Save models"), () => act("models"), "grok-btn-primary");
      save.disabled ||= !panel.changes.size;
      for (const [id, model] of rows) {
        const row = node("label", "model-catalog-row"), check = node("input"), identity = node("span", "model-catalog-identity");
        check.type = "checkbox"; check.disabled = !!panel.busy; check.checked = panel.changes.has(id) ? !!panel.changes.get(id) : enabled.has(id);
        check.addEventListener("change", () => {
          if (!current()) return;
          if (check.checked === enabled.has(id)) panel.changes.delete(id); else panel.changes.set(id, check.checked ? model : null);
          this.dirty = !!panel.changes.size; save.disabled = !panel.changes.size;
        });
        identity.appendChild(node("span", "model-catalog-id", id));
        if (model.name && model.name !== id) identity.appendChild(node("span", "model-catalog-name", model.name));
        if (model.credits) identity.appendChild(node("span", "model-catalog-name", t(`积分：${model.credits}`, `Credits: ${model.credits}`)));
        const meta = [model.contextWindow && t(`上下文 ${model.contextWindow}`, `${model.contextWindow} context`), model.maxTokens && t(`输出 ${model.maxTokens}`, `${model.maxTokens} output`), model.reasoning && t("推理", "Reasoning")].filter(Boolean).join(" · ");
        row.append(check, identity, node("span", "model-catalog-meta", meta)); list.appendChild(row);
      }
      if (!rows.size) models.appendChild(node("p", "field-hint", t("列表为空。刷新以获取可选模型。", "No models listed. Refresh to fetch available models.")));
      models.append(list, save); root.appendChild(models);
    }
  };
  window.BotsTeamProviderWorkBuddy = Object.freeze({ methods });
})();
