// Settings controller: provider credentials never enter chat or browser storage.
(function () {
  "use strict";
  const presets = {
    custom: { id: "", api: "openai-completions", baseUrl: "" },
    openai: { id: "openai", api: "openai-responses", baseUrl: "https://api.openai.com/v1" },
    anthropic: { id: "anthropic", api: "anthropic-messages", baseUrl: "https://api.anthropic.com/v1" },
    deepseek: { id: "deepseek", api: "openai-completions", baseUrl: "https://api.deepseek.com/v1" },
    openrouter: { id: "openrouter", api: "openai-completions", baseUrl: "https://openrouter.ai/api/v1" },
    siliconflow: { id: "siliconflow", api: "openai-completions", baseUrl: "https://api.siliconflow.cn/v1" },
    ollama: { id: "ollama", api: "openai-completions", baseUrl: "http://localhost:11434/v1" },
    groq: { id: "groq", api: "openai-completions", baseUrl: "https://api.groq.com/openai/v1" }
  };
  const node = (tag, className, text) => {
    const el = document.createElement(tag);
    el.className = className || "";
    if (text !== undefined) el.textContent = text;
    return el;
  };
  class Settings {
    constructor(options) {
      this.options = options;
      this.providers = [];
      this.models = [];
      this.selected = null;
      this.dirty = false;
      this.busy = false;
      this.loaded = false;
      this.sequence = 0;
      this.tab = "providers";
    }
    el(id) { return document.getElementById(id); }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    feedback(message = "", error = false) {
      const el = this.el("prov-test-feedback");
      el.textContent = message;
      el.style.display = message ? "block" : "none";
      el.className = "prov-feedback-box" + (error ? " is-error" : " is-success");
    }
    async json(url, options) {
      const res = await this.options.api(url, options);
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      return data;
    }
    init() {
      ["providers", "bots", "skills", "appearance"].forEach(tab => {
        this.el(`tab-btn-${tab}`).addEventListener("click", () => this.selectTab(tab));
        this.el(`tab-btn-${tab}`).addEventListener("keydown", event => {
          const tabs = ["providers", "bots", "skills", "appearance"];
          const offset = event.key === "ArrowDown" ? 1 : event.key === "ArrowUp" ? -1 : 0;
          if (!offset && event.key !== "Home" && event.key !== "End") return;
          event.preventDefault();
          const next = event.key === "Home" ? tabs[0] : event.key === "End" ? tabs.at(-1) : tabs[(tabs.indexOf(tab) + offset + tabs.length) % tabs.length];
          this.selectTab(next);
          this.el(`tab-btn-${next}`).focus();
        });
      });
      this.el("btn-provider-new").addEventListener("click", () => this.edit(null));
      this.el("prov-preset-select").addEventListener("change", e => this.applyPreset(e.target.value));
      ["prov-id-input", "prov-url-input", "prov-api-select", "prov-key-input"].forEach(id => {
        this.el(id).addEventListener("input", () => { this.dirty = true; });
        this.el(id).addEventListener("change", () => { this.dirty = true; });
      });
      this.el("btn-prov-toggle-key").addEventListener("click", () => {
        const input = this.el("prov-key-input");
        input.type = input.type === "password" ? "text" : "password";
        this.el("btn-prov-toggle-key").setAttribute("aria-pressed", String(input.type === "text"));
      });
      this.el("btn-prov-test").addEventListener("click", () => this.discover());
      this.el("btn-prov-save").addEventListener("click", () => this.save());
      this.el("btn-prov-delete").addEventListener("click", () => this.remove());
      this.el("btn-prov-add-model").addEventListener("click", () => this.addModel());
      this.el("prov-model-add-input").addEventListener("keydown", event => {
        if (event.key === "Enter" && !event.isComposing && event.keyCode !== 229) { event.preventDefault(); this.addModel(); }
      });
      this.el("btn-settings-knowledge").addEventListener("click", this.options.openKnowledge);
      this.el("btn-settings-plugins").addEventListener("click", this.options.openPlugins);
      this.el("appearance-language").value = this.options.language();
      this.el("appearance-language").addEventListener("change", event => this.options.onLanguage(event.target.value));
      const stored = localStorage.getItem("botsteam_theme") || "dark";
      this.el("appearance-theme").value = stored;
      this.setTheme(stored);
      this.el("appearance-theme").addEventListener("change", event => this.setTheme(event.target.value));
      if (typeof matchMedia === "function") {
        matchMedia("(prefers-color-scheme: dark)").addEventListener("change", () => {
          if (this.el("appearance-theme").value === "system") this.setTheme("system");
        });
      }
    }
    setTheme(value) {
      const theme = ["dark", "light", "system"].includes(value) ? value : "dark";
      const dark = theme === "dark" || (theme === "system" && typeof matchMedia === "function" && matchMedia("(prefers-color-scheme: dark)").matches);
      document.documentElement.dataset.theme = dark ? "dark" : "light";
      localStorage.setItem("botsteam_theme", theme);
    }
    selectTab(tab) {
      this.tab = ["providers", "bots", "skills", "appearance"].includes(tab) ? tab : "providers";
      ["providers", "bots", "skills", "appearance"].forEach(key => {
        const active = key === this.tab;
        const button = this.el(`tab-btn-${key}`);
        button.classList.toggle("active", active);
        button.setAttribute("aria-selected", String(active));
        button.tabIndex = active ? 0 : -1;
        this.el(`pane-${key}`).setAttribute("role", "tabpanel");
        this.el(`pane-${key}`).style.display = active ? "block" : "none";
      });
    }
    async load() {
      const sequence = ++this.sequence;
      try {
        const providers = await this.json("/api/providers");
        if (sequence !== this.sequence) return;
        this.providers = Array.isArray(providers) ? providers : [];
        this.options.onProviders(this.providers);
        this.renderProviders();
        if (!this.loaded) {
          // A slow initial load must not erase a draft typed in the meantime.
          if (!this.dirty) this.edit(this.providers[0] || null, true);
          this.loaded = true;
        }
      } catch (error) {
        if (sequence === this.sequence) this.feedback(error.message, true);
      }
    }
    canDiscard() {
      return !this.dirty || confirm(this.text("放弃尚未保存的服务商修改？", "Discard unsaved provider changes?"));
    }
    edit(provider, force = false) {
      if (this.busy || (!force && !this.canDiscard())) return false;
      this.selected = provider ? provider.id : null;
      this.models = (provider?.models || []).map(model => ({ ...model }));
      this.el("prov-id-input").value = provider?.id || "";
      this.el("prov-id-input").disabled = !!provider;
      this.el("prov-api-select").value = provider?.api || "openai-completions";
      this.el("prov-url-input").value = provider?.baseUrl || "";
      const key = this.el("prov-key-input");
      key.value = "";
      key.type = "password";
      key.placeholder = provider?.apiKey ? this.text("已保存密钥 · 留空保留", "Saved key · leave blank to keep") : this.text("输入 API Key（本地服务可留空）", "API key (optional for local services)");
      this.el("prov-preset-select").value = "custom";
      this.el("btn-prov-delete").disabled = !provider;
      this.el("prov-model-add-input").value = "";
      this.dirty = false;
      this.feedback();
      this.renderProviders();
      this.renderModels();
      return true;
    }
    applyPreset(key) {
      const preset = presets[key];
      if (!preset || this.busy) return;
      if (!this.edit(null)) {
        this.el("prov-preset-select").value = "custom";
        return;
      }
      this.el("prov-preset-select").value = key;
      this.el("prov-id-input").value = preset.id;
      this.el("prov-api-select").value = preset.api;
      this.el("prov-url-input").value = preset.baseUrl;
      this.dirty = true;
    }
    renderProviders() {
      const list = this.el("providers-cards-list");
      list.replaceChildren();
      if (!this.providers.length) list.appendChild(node("p", "settings-empty", this.text("暂无服务商。添加一个连接开始使用。", "No providers yet. Add a connection to get started.")));
      for (const provider of this.providers) {
        const button = node("button", "provider-card-item" + (this.selected === provider.id ? " is-active" : ""));
        button.type = "button";
        button.setAttribute("aria-pressed", String(this.selected === provider.id));
        const mark = node("span", "provider-monogram", provider.id.slice(0, 1).toUpperCase());
        const info = node("span", "provider-card-info");
        info.append(node("span", "provider-card-name", provider.id), node("span", "provider-card-sub", `${provider.models?.length || 0} ${this.text("个模型", "models")}`));
        button.append(mark, info);
        button.disabled = this.busy;
        button.addEventListener("click", () => this.edit(provider));
        list.appendChild(button);
      }
    }
    renderModels() {
      const list = this.el("prov-models-chips");
      list.replaceChildren();
      if (!this.models.length) list.appendChild(node("p", "settings-empty", this.text("获取服务商模型，或手动添加模型 ID。", "Fetch models from your provider, or add a model ID manually.")));
      for (const model of this.models) {
        const chip = node("span", "prov-model-chip");
        const title = node("span", "", model.id);
        const remove = node("button", "prov-model-chip-remove", "×");
        remove.type = "button";
        remove.disabled = this.busy;
        remove.setAttribute("aria-label", `${this.text("移除", "Remove")} ${model.id}`);
        remove.addEventListener("click", () => {
          this.models = this.models.filter(item => item.id !== model.id);
          this.dirty = true;
          this.renderModels();
        });
        chip.append(title, remove);
        list.appendChild(chip);
      }
    }
    addModel() {
      if (this.busy) return;
      const input = this.el("prov-model-add-input");
      const id = input.value.trim();
      if (!id) return;
      if (!this.models.some(model => model.id === id)) {
        this.models.push({ id, name: id });
        this.dirty = true;
        this.renderModels();
      }
      input.value = "";
    }
    draft() {
      return {
        id: this.el("prov-id-input").value.trim(),
        api: this.el("prov-api-select").value,
        baseUrl: this.el("prov-url-input").value.trim(),
        apiKey: this.el("prov-key-input").value.trim(),
        models: this.models.map(model => ({ ...model }))
      };
    }
    validate(draft) {
      if (!draft.id) throw new Error(this.text("请输入服务商标识。", "Enter a provider ID."));
      if (!draft.api) throw new Error(this.text("请选择支持的 API 协议。", "Select a supported API protocol."));
      let url;
      try { url = new URL(draft.baseUrl); } catch { /* reported below */ }
      if (!url || !["http:", "https:"].includes(url.protocol) || url.username || url.password || url.search || url.hash) {
        throw new Error(this.text("请输入有效的 HTTP(S) Base URL，不含密钥、查询参数或片段。", "Enter a valid HTTP(S) base URL without credentials, query or fragment."));
      }
      if (!this.selected && this.providers.some(provider => provider.id === draft.id)) {
        throw new Error(this.text("此标识已存在，请从左侧选择并编辑。", "This ID already exists. Select it on the left to edit."));
      }
      if (this.selected && !draft.apiKey) {
        const saved = this.providers.find(provider => provider.id === this.selected);
        if (saved?.apiKey && (saved.baseUrl.replace(/\/+$/, "") !== draft.baseUrl.replace(/\/+$/, "") || saved.api !== draft.api)) {
          throw new Error(this.text("端点或协议已更改，请重新输入密钥；不会将旧密钥发送至新端点。", "Endpoint or protocol changed. Re-enter your key; the saved key will not be sent to a new endpoint."));
        }
      }
    }
    setBusy(value) {
      this.busy = value;
      const pane = this.el("pane-providers");
      pane.setAttribute("aria-busy", String(value));
      pane.querySelectorAll("input, select, button").forEach(el => { el.disabled = value; });
      this.el("prov-id-input").disabled = value || !!this.selected;
      this.el("btn-prov-delete").disabled = value || !this.selected;
    }
    async discover() {
      if (this.busy) return;
      try {
        const draft = this.draft();
        this.validate(draft);
        this.setBusy(true);
        this.feedback(this.text("正在获取模型…", "Fetching models…"));
        const data = await this.json("/api/providers/test", { method: "POST", body: draft });
        const existing = new Map(this.models.map(model => [model.id, model]));
        for (const model of data.models || []) {
          if (!existing.has(model.id)) existing.set(model.id, model);
        }
        this.models = [...existing.values()];
        this.dirty = true;
        this.renderModels();
        this.feedback(this.text(`模型接口可达，返回 ${data.models?.length || 0} 个模型。保存后可分配给 Bot；这不是推理测试。`, `Model endpoint reachable: ${data.models?.length || 0} models returned. Save to assign them to a bot. This is not an inference test.`));
      } catch (error) { this.feedback(error.message, true); }
      finally { this.setBusy(false); }
    }
    async save() {
      if (this.busy) return;
      try {
        const draft = this.draft();
        this.validate(draft);
        this.setBusy(true);
        await this.json("/api/providers", { method: "POST", body: draft });
        this.selected = draft.id;
        this.dirty = false;
        this.el("prov-key-input").value = "";
        this.el("prov-key-input").type = "password";
        await this.load();
        this.el("prov-key-input").placeholder = this.text("留空保留已保存的密钥", "Leave blank to keep the saved key");
        this.feedback(this.text("已保存。新配置用于后续任务。", "Saved. Changes apply to subsequent tasks."));
      } catch (error) { this.feedback(error.message, true); }
      finally { this.setBusy(false); }
    }
    async remove() {
      if (this.busy || !this.selected) return;
      const id = this.selected;
      if (!confirm(this.text(`删除服务商「${id}」？已分配的 Bot 需要重新选择连接，正在运行的任务不变。`, `Delete provider “${id}”? Reassign bots using it. Running tasks keep their current configuration.`))) return;
      try {
        this.setBusy(true);
        await this.json(`/api/providers/${encodeURIComponent(id)}`, { method: "DELETE" });
        this.dirty = false;
        this.selected = null;
        await this.load();
        this.setBusy(false);
        this.edit(this.providers[0] || null, true);
        this.feedback(this.text("服务商已删除。", "Provider deleted."));
      } catch (error) { this.feedback(error.message, true); }
      finally { this.setBusy(false); }
    }
  }
  window.BotsTeamSettings = Settings;
})();
