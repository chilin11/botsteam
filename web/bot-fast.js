// Persistent per-Bot GPT Fast mode toggle next to GPT Bots in the sidebar.
// Wire matches PI-Desktop ADR 0334: service_tier="priority" on OpenAI Responses
// and Codex subscription wires. Go validates capability and freezes per Run.
(function () {
  "use strict";
  const NS = "http://www.w3.org/2000/svg";
  const GPT_PATTERN = /^(?:[^/\\\s]+\/)*gpt-[^/\\\s]+$/i;
  const SUPPORTED_APIS = new Set(["openai-responses", "openai-codex-responses", "responses", "openai_codex_responses"]);

  function isGPTFastModel(modelID) {
    const id = String(modelID || "").trim();
    if (!GPT_PATTERN.test(id)) return false;
    const leaf = id.slice(id.lastIndexOf("/") + 1).toLowerCase();
    return leaf !== "gpt-image" && !leaf.startsWith("gpt-image-");
  }

  function isSupportedAPI(api) {
    return SUPPORTED_APIS.has(String(api || "").trim().toLowerCase());
  }

  function providerAPI(providers, providerID, modelID) {
    const provider = (providers || []).find(item => item.id === providerID);
    if (!provider) return "";
    if (provider.kind === "subscription" && provider.id === "openai-codex") return "openai-codex-responses";
    const stored = (provider.models || []).find(item => item.id === modelID);
    return stored?.api || provider.api || "";
  }

  function capability(employee, providers) {
    const isGPT = isGPTFastModel(employee?.model_id);
    if (!isGPT) return { isGPT: false, supported: false, api: "" };
    const list = providers || [];
    const matched = list.find(item => item.id === employee?.provider_id);
    if (matched) {
      const api = providerAPI(list, employee.provider_id, employee.model_id);
      return { isGPT: true, supported: isSupportedAPI(api), api };
    }
    if (typeof employee?.fast_mode_supported === "boolean") {
      return { isGPT: true, supported: employee.fast_mode_supported, api: "" };
    }
    return { isGPT: true, supported: false, api: "" };
  }

  const node = (tag, cls) => { const el = document.createElement(tag); el.className = cls; return el; };

  class BotFast {
    constructor(options) { this.o = options; this.pending = new Map(); this.buttons = new Map(); }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    employee(id) { return this.o.employees().find(employee => employee.id === id); }
    isBusy(id) { return this.pending.has(id); }
    capability(employee) { return capability(employee, this.o.providers()); }

    create(employee) {
      if (!isGPTFastModel(employee?.model_id)) return null;
      const button = node("button", "bot-fast-toggle");
      button.type = "button";
      button.dataset.employeeId = employee.id;
      const svg = document.createElementNS(NS, "svg"), bolt = document.createElementNS(NS, "path");
      for (const [key, value] of Object.entries({ viewBox: "0 0 24 24", width: "16", height: "16", fill: "none", stroke: "currentColor", "stroke-width": "1.8", "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true", focusable: "false" })) svg.setAttribute(key, value);
      bolt.setAttribute("d", "m13 2-9 12h7l-1 8 10-12h-7l1-8Z");
      svg.appendChild(bolt);
      button.appendChild(svg);
      button.addEventListener("click", event => { event.preventDefault(); event.stopPropagation(); return this.toggle(employee.id, button); });
      if (!this.buttons.has(employee.id)) this.buttons.set(employee.id, new Set());
      this.buttons.get(employee.id).add(button);
      this.render(button, employee);
      return button;
    }

    wrap(item, employee) {
      const button = this.create(employee);
      if (!button) return item;
      const row = node("div", "sidebar-bot-row");
      row.dataset.botId = employee.id;
      row.append(item, button);
      return row;
    }

    render(button, employee) {
      const cap = this.capability(employee);
      const on = !!employee?.fast_mode && cap.supported;
      const saving = this.pending.has(employee.id);
      const name = this.o.name(employee);
      const mode = on ? this.text("已开启", "On") : this.text("已关闭", "Off");
      button.hidden = !cap.isGPT;
      button.dataset.state = on ? "on" : "off";
      button.dataset.available = String(cap.supported);
      button.dataset.saving = String(saving);
      button.setAttribute("aria-pressed", String(on));
      button.setAttribute("aria-busy", String(saving));
      button.disabled = saving || !cap.supported;
      button.title = saving
        ? this.text("正在保存快速模式…", "Saving Fast mode…")
        : cap.supported
          ? this.text(
              `${name} · GPT 快速模式：${mode}，点击${on ? "关闭" : "开启"}。仅对此 Bot 的后续任务生效（service_tier: priority），可能额外消耗额度或计费；实际加速由服务商决定。`,
              `${name} · GPT Fast mode: ${mode} — click to turn ${on ? "off" : "on"}. Subsequent tasks for this Bot only (service_tier: priority); may use more quota or cost extra. Actual speed depends on the provider.`
            )
          : this.text(
              `${name} · 仅 OpenAI Responses 或 Codex 订阅协议上的 GPT 模型支持快速模式。`,
              `${name} · Fast mode is only available for GPT models on OpenAI Responses or Codex subscription.`
            );
      button.setAttribute("aria-label", this.text(`${name} 的 GPT 快速模式：${mode}`, `${name}: GPT Fast mode ${mode}`));
    }

    refresh() {
      for (const [id, buttons] of this.buttons) {
        const employee = this.employee(id);
        for (const button of buttons) {
          if (button.isConnected === false || !employee) { buttons.delete(button); continue; }
          this.render(button, employee);
        }
        if (!buttons.size) this.buttons.delete(id);
      }
      this.o.onRefresh?.();
    }

    save(employee, value) {
      if (typeof value !== "boolean") return Promise.reject(new Error(this.text("快速模式参数无效。", "Invalid Fast mode value.")));
      const previous = this.pending.get(employee.id);
      if (previous) return previous.value === value ? previous.promise : Promise.reject(new Error(this.text("正在保存此 Bot，请稍等。", "This Bot is being saved; please wait.")));
      const current = this.employee(employee.id);
      if (!current) return Promise.reject(new Error(this.text("此 Bot 已不存在，请刷新。", "This Bot is no longer available. Refresh first.")));
      if (value && !this.capability(current).supported) return Promise.reject(new Error(this.text("仅 OpenAI Responses 或 Codex 订阅协议上的 GPT 模型可开启快速模式。", "Only GPT models on OpenAI Responses or Codex subscription can enable Fast mode.")));
      const promise = Promise.resolve().then(async () => {
        const response = await this.o.api(`/api/employees/${encodeURIComponent(current.id)}`, { method: "POST", body: { fast_mode: value } });
        let saved;
        try { saved = await response.json(); } catch { throw new Error(this.text("保存结果未确认，请刷新核对；不会自动重发。", "Save outcome unconfirmed. Refresh to verify; the write will not be retried.")); }
        if (!response.ok) throw new Error(saved?.error || `HTTP ${response.status}`);
        if (saved?.id !== current.id || Boolean(saved.fast_mode) !== value) throw new Error(this.text("保存结果与此 Bot 不匹配，请刷新核对。", "Save result does not match this Bot. Refresh to verify."));
        await this.o.onSaved(saved);
        return saved;
      }).finally(() => { this.pending.delete(current.id); this.refresh(); });
      this.pending.set(current.id, { value, promise });
      this.refresh();
      return promise;
    }

    async toggle(id, origin) {
      if (this.pending.has(id)) return;
      const employee = this.employee(id);
      if (!employee) return;
      const cap = this.capability(employee);
      if (!cap.supported) return;
      const next = !employee.fast_mode;
      const restoreFocus = !!origin && document.activeElement === origin;
      try {
        await this.save(employee, next);
        if (restoreFocus && (document.activeElement === origin || document.activeElement === document.body)) {
          for (const button of this.buttons.get(id) || []) if (button.isConnected !== false) { button.focus(); break; }
        }
      } catch (error) { this.o.notice(error.message, true); }
    }
  }

  BotFast.isGPTFastModel = isGPTFastModel;
  BotFast.isSupportedAPI = isSupportedAPI;
  BotFast.capability = capability;
  window.BotsTeamBotFast = BotFast;
})();
