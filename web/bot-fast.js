// A persisted per-Bot Fast preference, shared by the sidebar and composer.
// Go validates capabilities and freezes the preference for each subsequent Run.
(function () {
  "use strict";
  const node = (tag, cls) => { const el = document.createElement(tag); el.className = cls; return el; };
  class BotFast {
    constructor(options) { this.o = options; this.pending = new Map(); this.buttons = new Map(); }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    employee(id) { return this.o.employees().find(employee => employee.id === id); }
    isBusy(id) { return this.pending.has(id); }
    capability(employee) {
      const model = this.o.model(employee) || {id: employee.model_id};
      const provider = this.o.providers().find(item => item.id === employee.provider_id);
      return window.BotsTeamServiceTier.capability(model, provider?.api);
    }
    create(employee) {
      if (!window.BotsTeamServiceTier?.isGPTFamily(employee?.model_id)) return null;
      const button = node("button", "bot-fast-toggle");
      button.type = "button"; button.dataset.employeeId = employee.id;
      const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg"), bolt = document.createElementNS("http://www.w3.org/2000/svg", "path");
      for (const [key, value] of Object.entries({viewBox:"0 0 24 24", width:"17", height:"17", fill:"none", stroke:"currentColor", "stroke-width":"1.8", "stroke-linecap":"round", "stroke-linejoin":"round", "aria-hidden":"true", focusable:"false"})) svg.setAttribute(key, value);
      bolt.setAttribute("d", "m13 2-9 12h7l-1 8 10-12h-7l1-8Z"); svg.appendChild(bolt); button.appendChild(svg);
      button.addEventListener("click", event => { event.preventDefault(); event.stopPropagation(); return this.toggle(employee.id, button); });
      if (!this.buttons.has(employee.id)) this.buttons.set(employee.id, new Set());
      this.buttons.get(employee.id).add(button); this.render(button, employee); return button;
    }
    wrap(item, employee) {
      const button = this.create(employee); if (!button) return item;
      const row = node("div", "sidebar-bot-row"); row.dataset.botId = employee.id;
      row.append(item, button); return row;
    }
    render(button, employee) {
      const cap = this.capability(employee), on = employee.service_tier === "fast", saving = this.pending.has(employee.id);
      const name = this.o.name(employee), mode = on && !cap.supported ? this.text("已保存 · 当前不可用", "Saved · unavailable") : on ? this.text("开启", "On") : this.text("关闭", "Off");
      button.hidden = !window.BotsTeamServiceTier.isGPTFamily(employee.model_id);
      button.dataset.state = on ? "fast" : "default"; button.dataset.available = String(cap.supported); button.dataset.saving = String(saving);
      button.setAttribute("aria-pressed", String(on)); button.setAttribute("aria-busy", String(saving));
      button.disabled = saving || (!cap.supported && !on);
      const saved = this.text(`已为 ${name} 保存，后续所有会话与任务沿用，直到关闭。`, `Saved for ${name}; all future conversations and tasks keep this preference until changed.`);
      const action = on ? (cap.supported ? saved : this.text("Fast 偏好已保存，但当前模型配置不可用；点击可关闭。", "Fast is saved but unavailable for this model configuration; click to turn it off.")) : this.text(`点击为 ${name} 开启并保存 Fast，之后无需每个会话重复设置。`, `Click to enable and save Fast for ${name}; no per-conversation setup is needed.`);
      const unavailable = cap.supported ? "" : ` ${window.BotsTeamServiceTier.stateLabel(cap, this.o.language() === "en")}.`;
      button.title = saving ? this.text(`正在保存 ${name} 的 Fast…`, `Saving Fast for ${name}…`) : `GPT Fast · ${mode} — ${action}${unavailable} ${window.BotsTeamServiceTier.warning(this.o.language() === "en")}`;
      button.setAttribute("aria-label", this.text(`${name} 的 Fast：${mode}（Bot 长期设置）`, `${name}: Fast ${mode} (saved Bot preference)`));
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
    }
    save(employee, value) {
      if (!["fast", "default"].includes(value)) return Promise.reject(new Error(this.text("Fast 档位无效。", "Invalid Fast preference.")));
      const previous = this.pending.get(employee.id);
      if (previous) return previous.value === value ? previous.promise : Promise.reject(new Error(this.text("正在保存此 Bot，请稍等。", "This Bot is being saved; please wait.")));
      const current = this.employee(employee.id);
      if (!current) return Promise.reject(new Error(this.text("此 Bot 已不存在，请刷新。", "This Bot is no longer available. Refresh first.")));
      if (value === "fast" && !this.capability(current).supported) return Promise.reject(new Error(this.text("当前模型或协议不能请求 Fast。", "The current model or protocol cannot request Fast.")));
      const promise = Promise.resolve().then(async () => {
        const response = await this.o.api(`/api/employees/${encodeURIComponent(current.id)}`, {method:"POST", body:{service_tier:value}});
        let saved; try { saved = await response.json(); } catch { throw new Error(this.text("保存结果未确认，请刷新核对；不会自动重发。", "Save outcome unconfirmed. Refresh to verify; the write will not be retried.")); }
        if (!response.ok) throw new Error(saved?.error || `HTTP ${response.status}`);
        if (saved?.id !== current.id || saved.service_tier !== value) throw new Error(this.text("保存结果与此 Bot 不匹配，请刷新核对。", "Save result does not match this Bot. Refresh to verify."));
        await this.o.onSaved(saved); return saved;
      }).finally(() => { this.pending.delete(current.id); this.refresh(); this.o.onBusy?.(); });
      this.pending.set(current.id, {value, promise}); this.refresh(); this.o.onBusy?.(); return promise;
    }
    async toggle(id, origin) {
      if (this.pending.has(id)) return;
      const employee = this.employee(id); if (!employee) return;
      const value = employee.service_tier === "fast" ? "default" : "fast";
      const restoreFocus = !!origin && document.activeElement === origin;
      try {
        const saved = await this.save(employee, value), name = this.o.name(this.employee(id) || saved);
        if (restoreFocus && (document.activeElement === origin || document.activeElement === document.body)) {
          for (const button of this.buttons.get(id) || []) if (button.isConnected !== false) { button.focus(); break; }
        }
        this.o.notice(value === "fast" ? this.text(`${name}：Fast 已开启并保存，后续会话自动沿用。`, `${name}: Fast enabled and saved for future conversations.`) : this.text(`${name}：Fast 已关闭并保存。`, `${name}: Fast disabled and saved.`));
      } catch (error) { this.o.notice(error.message, true); }
    }
  }
  window.BotsTeamBotFast = BotFast;
})();
