(function () {
  "use strict";
  const providers = ["keenable", "brave"];
  const node = (tag, cls, text) => {
    const el = document.createElement(tag); el.className = cls;
    if (text !== undefined) el.textContent = text;
    return el;
  };
  class WebSearchSettings {
    constructor(options) { this.options = options; this.hide(); }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    mount(container) { this.container = container; this.render(); }
    get dirty() { return !!this.config && (this.provider !== this.config.provider || !!this.key.trim()); }
    hide() {
      this.epoch = (this.epoch || 0) + 1; this.config = null; this.provider = "keenable";
      this.key = ""; this.loading = false; this.busy = false; this.feedback = ""; this.render();
    }
    async request(options) {
      const response = await this.options.api("/api/web-search/settings", options);
      const data = await response.json();
      if (!response.ok) {
        if (response.status === 403 && data.error === "local-only endpoint") throw new Error(this.text("请在 BotsTeam 主机上修改搜索服务。", "Change the search provider on the BotsTeam host."));
        if (response.status === 409) throw new Error(this.text("设置已变化，请重新读取。", "Settings changed. Reload before saving."));
        throw new Error(data.error || `HTTP ${response.status}`);
      }
      if (!providers.includes(data.provider) || !Number.isSafeInteger(data.revision) || data.revision < 0 || providers.some(p => typeof data.configured?.[p] !== "boolean") || data.has_api_key !== data.configured[data.provider] || (data.provider === "brave" && !data.has_api_key)) {
        throw new Error(this.text("未收到有效设置。", "No valid search settings received."));
      }
      return data;
    }
    apply(config) { this.config = config; this.provider = config.provider; this.key = ""; }
    async load(reload = false) {
      if (this.busy || this.loading || (this.config && !reload)) return;
      if (this.dirty && !confirm(this.text("放弃未保存的搜索设置？", "Discard unsaved search settings?"))) return;
      const epoch = ++this.epoch;
      this.loading = true; this.feedback = ""; this.render();
      try { const data = await this.request(); if (epoch === this.epoch) this.apply(data); }
      catch (error) { if (epoch === this.epoch) { this.config = null; this.key = ""; this.feedback = error.message; } }
      finally { if (epoch === this.epoch) { this.loading = false; this.render(); } }
    }
    get canSave() {
      return !this.loading && !this.busy && this.dirty && (this.provider === "keenable" || this.config.configured[this.provider] || !!this.key.trim());
    }
    async save(remove = false) {
      if (!this.config || this.busy || this.loading || (!remove && !this.canSave)) return;
      let provider = this.provider;
      if (remove) {
        if (!this.config.configured[provider]) return;
        const switchToPublic = provider === "brave" && this.config.provider === "brave";
        const prompt = switchToPublic ? this.text("移除 Brave 密钥并切换到 Keenable？", "Remove the Brave key and switch to Keenable?") : this.text("移除所选服务的密钥？", "Remove the selected provider’s key?");
        if (!confirm(prompt)) return;
        provider = switchToPublic ? "keenable" : this.config.provider;
      }
      const epoch = ++this.epoch, revision = this.config.revision;
      const body = {provider, revision, ...(remove ? {clear_key: this.provider} : this.key.trim() ? {api_key: this.key.trim()} : {})};
      this.key = ""; this.busy = true; this.feedback = ""; this.render();
      try {
        const data = await this.request({method: "POST", body});
        if (data.provider !== provider || data.revision !== revision + 1) throw new Error(this.text("保存回执不符，请重新读取。", "Unexpected save response. Reload settings."));
        if (epoch === this.epoch) { this.apply(data); this.feedback = "saved"; }
      } catch (error) { if (epoch === this.epoch) { this.config = null; this.feedback = error.message; } }
      finally { if (epoch === this.epoch) { this.busy = false; this.render(); } }
    }
    render() {
      if (!this.container) return;
      const panel = node("div", "grok-form-group");
      const label = node("label", "", this.text("网页搜索服务", "Web search provider"));
      label.htmlFor = "web-search-provider";
      const select = node("select", "grok-select"); select.id = label.htmlFor;
      for (const [value, title] of [["keenable", "Keenable MCP"], ["brave", "Brave Search"]]) {
        const option = node("option", "", title); option.value = value; select.appendChild(option);
      }
      select.value = this.provider; select.disabled = this.loading || this.busy || !this.config;
      select.addEventListener("change", () => { this.provider = select.value; this.key = ""; this.feedback = ""; this.render(); this.container.querySelector("#web-search-provider")?.focus(); });
      panel.append(label, select);
      panel.appendChild(node("p", "field-hint", this.text("本地和 SSH 的 Pi Bot 默认可用。由 BotsTeam 主机按项目网络审批发起搜索；Antigravity 不受影响。", "Available to local and SSH Pi Bots. Searches run on the BotsTeam host under project network approvals; Antigravity is unchanged.")));
      const save = node("button", "grok-btn grok-btn-primary", this.text("保存搜索设置", "Save search settings"));
      save.type = "submit"; save.disabled = !this.canSave;
      const brave = this.provider === "brave", stored = this.config?.configured[this.provider];
      const keyLabel = node("label", "", brave ? "Brave Search API Key" : this.text("Keenable API Key（可选）", "Keenable API Key (optional)"));
      keyLabel.htmlFor = "web-search-key";
      const input = node("input", "grok-input"); input.id = keyLabel.htmlFor; input.type = "password";
      input.autocomplete = "new-password"; input.spellcheck = false; input.maxLength = 512;
      input.placeholder = stored ? this.text("已保存，留空不更改", "Saved; leave blank to keep it") : brave ? this.text("请输入 Brave 密钥", "Enter a Brave key") : this.text("留空使用免费公共额度", "Leave blank for the free public tier");
      input.disabled = select.disabled; input.value = this.key;
      input.addEventListener("input", () => { this.key = input.value; save.disabled = !this.canSave; });
      panel.append(keyLabel, input);
      panel.appendChild(node("p", "field-hint", brave
        ? this.text("Brave Search 需要密钥，按账户额度计费。", "Brave Search requires a key and uses your account quota.")
        : this.text("免密钥搜索按 IP 限流。使用密钥可提高限额，可能产生费用。", "Keyless searches are limited by IP. A key raises limits and may incur charges.")));
      panel.appendChild(node("p", "field-hint", this.text("两家密钥分开保存。搜索失败时不会自动重试或切换服务。", "Keys are stored separately. Failed searches never retry or switch providers automatically.")));
      const reload = node("button", "text-btn", this.text("重新读取", "Reload")); reload.type = "button";
      reload.disabled = this.busy || this.loading; reload.addEventListener("click", () => this.load(true));
      const actions = node("div", "inline-form-row"); actions.append(save, reload);
      if (stored) {
        const remove = node("button", "text-btn", this.text("移除密钥", "Remove key"));
        remove.type = "button"; remove.disabled = select.disabled;
        remove.addEventListener("click", () => this.save(true)); actions.appendChild(remove);
      }
      const status = node("p", "field-hint", this.loading ? this.text("正在读取…", "Loading…") : this.busy ? this.text("正在保存…", "Saving…") : this.feedback === "saved" ? this.text("已保存，下次搜索生效。", "Saved. Applies to the next search.") : this.feedback);
      status.setAttribute("role", "status");
      const form = node("form", ""); form.append(panel, actions, status);
      form.addEventListener("submit", event => { event.preventDefault(); this.save(); });
      this.container.replaceChildren(form);
    }
  }
  window.BotsTeamWebSearch = WebSearchSettings;
})();
