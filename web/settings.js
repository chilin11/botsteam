// Settings controller: provider credentials never enter chat or browser storage.
(function () {
  "use strict";
  const presets = Object.fromEntries((window.BotsTeamProviderPresets || []).map(preset => [preset.id, preset]));
  presets.custom = { id: "", api: "openai-completions", baseUrl: "" };
  const thinkingLevels = ["off", "minimal", "low", "medium", "high", "xhigh", "max"];
  const thinkingLabel = (level, english) => (english ? { off: "Off", minimal: "Minimal", low: "Low", medium: "Medium", high: "High", xhigh: "Extra high", max: "max" } : { off: "关闭", minimal: "极低", low: "低", medium: "中", high: "高", xhigh: "超高", max: "max" })[level] || level;
  // Verified against the bundled Pi via RPC without a prompt/model request.
  // These are custom-model fallbacks, not vendor capability claims.
  const settingsTabs=["providers","bots","image-generation","skills","plugins","mcp","permissions","remote-ssh","remote-access","notifications","appearance"];
  const piDefaults = Object.freeze({contextWindow:128000, maxTokens:16384, reasoning:false});
  // App preference: undeclared reasoning starts enabled; an explicit false is authoritative.
  const reasoningEnabled = model => !!model && model.reasoning !== false;
  const supportedThinking = model => !reasoningEnabled(model) ? ["off"] : model.supportedThinkingLevels || thinkingLevels.filter(level => model.thinkingLevelMap?.[level] !== null && (!["xhigh", "max"].includes(level) || model.thinkingLevelMap?.[level] !== undefined));
  const capacity=(model,key)=>model?.[key]||model?.botsteam?.capacityDefaults?.[key]||piDefaults[key];
  const effectiveModel = model => ({...piDefaults, ...model, contextWindow:capacity(model,"contextWindow"), maxTokens:capacity(model,"maxTokens"), reasoning:reasoningEnabled(model)});
  // Same order as the server: a supported model default, medium, the first level that is not off, then off.
  const defaultThinking = (model, supported = supportedThinking(model)) => [model?.botsteam?.thinkingLevel, model?.defaultThinkingLevel, "medium"].find(level => level && supported.includes(level)) || supported.find(level => level !== "off") || "off";
  // Picker preference only: do not rewrite the provider's advertised default.
  const geminiSelection = (id, levels) => /(?:^|\/)gemini(?:[-_.][^/]+)?$/i.test(id?.trim()) ? (levels.includes("off") ? "off" : "") : undefined;
  const clone = value => JSON.parse(JSON.stringify(value));
  window.BotsTeamModelCapabilities = Object.freeze({ levels: thinkingLevels, supported: supportedThinking, label: thinkingLabel, defaults:piDefaults, effective:effectiveModel, defaultThinking, geminiSelection });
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
      this.catalog = [];
      this.modelQuery = "";
      this.modelLimit = 60;
      this.expandedModels = new Set();
      this.editingModelId = "";
      this.selected = null;
      this.dirty = false;
      this.busy = false;
      this.loaded = false;
      this.sequence = 0;
      this.tab = "providers";
      this.skillsEpoch = 0;
      this.skillProjectEpoch = 0;
      this.skillDraftEpoch = 0;
      this.skillSaving = false;
    }
    // The save bar shows an unsaved marker whenever the provider draft differs.
    get dirty() { return !!this._dirty || !!this.imageGeneration?.dirty || !!this.webSearch?.dirty; }
    set dirty(value) {
      this._dirty = !!value;
      if (typeof document !== "undefined") document.querySelector?.("#pane-providers .provider-save-bar")?.classList.toggle("is-dirty", this._dirty);
    }
    get busy() { return !!this._busy || !!this.imageGeneration?.busy || !!this.cacheWarming?.busy || !!this.permissionDefaults?.busy || !!this.webSearch?.busy; }
    set busy(value) { this._busy = !!value; }
    el(id) { return document.getElementById(id); }
    setChoice(id, value) {
      if (window.BotsTeamChoices) window.BotsTeamChoices.setValue(id, value);
      else this.el(id).value = value;
    }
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
      if(window.BotsTeamCacheWarming){this.cacheWarming=new window.BotsTeamCacheWarming({api:this.options.api,language:this.options.language});this.cacheWarming.mount(this.el("cache-warming-settings"));}
      if(window.BotsTeamWebSearch){this.webSearch=new window.BotsTeamWebSearch({api:this.options.api,language:this.options.language});this.webSearch.mount(this.el("web-search-settings"));}
      if (window.BotsTeamPermissionDefaults) { this.permissionDefaults = new window.BotsTeamPermissionDefaults({api: this.options.api, language: this.options.language, onChange: () => this.options.onPermissionDefaults?.()}); this.permissionDefaults.mount(); }
      if (window.BotsTeamComputerPermissions) { this.computerPermissions = new window.BotsTeamComputerPermissions(this.options); this.computerPermissions.mount(); }
      if (window.BotsTeamImageGeneration) {
        this.imageGeneration = new window.BotsTeamImageGeneration({api:this.options.api, language:this.options.language, openProviders:() => { if (this.selectTab("providers")) this.el("tab-btn-providers").focus(); }});
        this.imageGeneration.mount(this.el("image-generation-settings"));
      }
      if (window.BotsTeamRemoteAccess) this.remoteAccess = new window.BotsTeamRemoteAccess({api: this.options.api, language: this.options.language});
      if (window.BotsTeamRemote) this.remoteSSH = new window.BotsTeamRemote({
        api: this.options.api, language: this.options.language, notice: this.options.notice,
        onOpen: this.options.onRemoteProjectOpen, onReady: this.options.onRemoteReady
      });
      this.renderPresets();
      this.el("prov-model-search").addEventListener("input", event => { this.modelQuery = event.target.value.toLowerCase().trim(); this.modelLimit = 60; this.renderModels(); });
      this.el("btn-close-model-editor").addEventListener("click", () => { this.editingModelId=""; this.renderModels(); });
      this.el("btn-model-select-all").addEventListener("click", () => this.selectModels("all"));
      this.el("btn-model-select-none").addEventListener("click", () => this.selectModels("none"));
      this.el("btn-model-invert").addEventListener("click", () => this.selectModels("invert"));
      this.el("prov-auth-select").addEventListener("change", () => { this.dirty = true; });
      this.el("prov-api-select").addEventListener("change", () => { this.renderProtocolHint(); this.renderModels(); });
      settingsTabs.forEach(tab => {
        this.el(`tab-btn-${tab}`).addEventListener("click", () => this.selectTab(tab));
        this.el(`tab-btn-${tab}`).addEventListener("keydown", event => {
          const tabs = settingsTabs;
          const offset = event.key === "ArrowDown" ? 1 : event.key === "ArrowUp" ? -1 : 0;
          if (!offset && event.key !== "Home" && event.key !== "End") return;
          event.preventDefault();
          const next = event.key === "Home" ? tabs[0] : event.key === "End" ? tabs.at(-1) : tabs[(tabs.indexOf(tab) + offset + tabs.length) % tabs.length];
          if (this.selectTab(next)) this.el(`tab-btn-${next}`).focus();
        });
      });
      this.el("btn-provider-new").addEventListener("click", () => this.openChooser ? this.openChooser() : this.edit(null));
      this.bindWizard?.(); // web/provider-wizard.js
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
      this.el("btn-model-catalog-refresh")?.addEventListener("click", () => this.refreshCatalog());
      for (const id of ["prov-id-input", "prov-url-input"]) this.el(id).addEventListener("change", () => { this.modelEpoch=(this.modelEpoch||0)+1; this.fillCatalogDefaults(); });
      this.el("btn-prov-save").addEventListener("click", () => this.save());
      this.el("btn-prov-delete").addEventListener("click", () => this.remove());
      this.el("btn-prov-add-model").addEventListener("click", () => this.addModel());
      this.el("prov-model-add-input").addEventListener("keydown", event => {
        if (event.key === "Enter" && !event.isComposing && event.keyCode !== 229) { event.preventDefault(); this.addModel(); }
      });
      this.bindSkillEditor?.(); // web/skills.js
      this.el("appearance-language").value = this.options.language();
      this.el("appearance-language").addEventListener("change", event => this.options.onLanguage(event.target.value));
      this.el("appearance-theme").value = window.BotsTeamTheme.preference();
      this.el("appearance-theme").addEventListener("change", event => this.setTheme(event.target.value));
      window.BotsTeamTypography?.mount();
    }
    renderPresets() {
      const select = this.el("prov-preset-select"), previous = select.value;
      select.replaceChildren();
      const custom = node("option", "", this.text("自定义兼容服务", "Custom compatible service")); custom.value = "custom"; select.appendChild(custom);
      const groups = { global: ["国际服务商", "International"], china: ["国内服务商", "China"], coding: ["编程订阅 / Coding Plan", "Coding plans"], gateway: ["聚合与推理服务", "Gateways & inference"], local: ["本地服务", "Local services"] };
      for (const [key, labels] of Object.entries(groups)) {
        const group = node("optgroup"); group.label = this.text(...labels);
        for (const preset of Object.values(presets).filter(item => item.group === key)) {
          let title = preset.name;
          if (this.options.language() === "en") title = title.split(" / ").at(-1).replace("智谱", "Zhipu");
          const option = node("option", "", title); option.value = preset.id; group.appendChild(option);
        }
        select.appendChild(group);
      }
      select.value = presets[previous] ? previous : "custom";
      if (this.el("provider-chooser")?.hidden === false) this.renderChooser?.();
    }
    renderProtocolHint() {
      const api = this.el("prov-api-select").value;
      this.el("prov-auth-group").hidden = api !== "anthropic-messages";
      this.el("provider-protocol-hint").textContent = api === "anthropic-messages"
        ? this.text("Anthropic 支持根地址或 /v1。官方使用 x-api-key；要求 Authorization 的兼容网关可显式选择 Bearer。部分服务不开放模型列表，仍可手动添加。", "Anthropic accepts a root URL or /v1. Use x-api-key for the official API; explicitly choose Bearer for compatible gateways requiring Authorization. Some services require manual model IDs.")
        : api === "google-generative-ai" ? this.text("Gemini 使用 Google 原生模型接口与 x-goog-api-key，不使用 OpenAI 路径。", "Gemini uses Google's native model endpoint and x-goog-api-key, not an OpenAI endpoint.")
        : this.text("Base URL 使用服务商提供的兼容 API 地址，也可直接粘贴完整接口地址。填好 Key 后自动获取模型；新服务商会预选推荐模型，已有服务商不会自动勾选新模型。", "Use the provider's compatible API base URL, or paste a full endpoint URL. Models load once the key is entered; a new provider pre-selects recommended models, an existing one never auto-selects new models.");
    }
    setTheme(value) {
      window.BotsTeamTheme.apply(value);
    }
    selectTab(tab) {
      if (this.busy || this.options.roleBusy?.()) return false;
      tab = settingsTabs.includes(tab) ? tab : "providers";
      if (this.tab === "image-generation" && tab !== this.tab) {
        if (this.imageGeneration && !this.imageGeneration.canDiscard()) return false;
        this.imageGeneration?.hide();
      }
      if (this.tab === "permissions" && tab !== this.tab) this.computerPermissions?.hide();
      if (this.tab === "providers" && tab !== this.tab) {
        if (!this.canDiscardWebSearch()) return false;
        if (this.workBuddy && !this.backToProviders()) return false;
        this.webSearch?.hide();
      }
      if (tab !== "remote-access") this.remoteAccess?.leave();
      if (tab !== "remote-ssh") this.remoteSSH?.hideManager();
      this.tab = settingsTabs.includes(tab) ? tab : "providers";
      settingsTabs.forEach(key => {
        const active = key === this.tab;
        const button = this.el(`tab-btn-${key}`);
        button.classList.toggle("active", active);
        button.setAttribute("aria-selected", String(active));
        button.tabIndex = active ? 0 : -1;
        this.el(`pane-${key}`).setAttribute("role", "tabpanel");
        this.el(`pane-${key}`).style.display = active ? "block" : "none";
      });
      this.el("pane-providers").parentElement?.scrollTo(0, 0);
      if (this.tab === "permissions") { this.permissionDefaults?.load(); this.options.onPermissions?.(); this.computerPermissions?.show(); }
      if(this.tab==="providers"){this.cacheWarming?.load();this.webSearch?.load();this.focusChooser?.();}
      if(this.tab==="skills"){this.loadSkills();this.options.onSkills?.();}
      if(this.tab==="plugins")this.options.onPlugins?.();
      if(this.tab==="mcp")this.options.onMCP?.();
      if(this.tab==="remote-access")this.remoteAccess?.load();
      if(this.tab==="remote-ssh")this.remoteSSH?.mountManager(this.el("remote-ssh-settings"));
      if(this.tab==="image-generation")this.imageGeneration?.show();
      if(this.tab==="notifications")window.BotsTeamNotifications?.renderSettings(this.el("notification-settings"));
      return true;
    }
    // Call only after the app's unsaved-settings guard permits closing.
    hide() { this.computerPermissions?.hide(); this.remoteSSH?.hideManager(); this.remoteAccess?.leave(); this.imageGeneration?.hide(); this.cacheWarming?.hide(); this.webSearch?.hide(); this.backToProviders?.(true); }
    async load() {
      const sequence = ++this.sequence;
      try {
        this.cacheWarming?.load();
        if(this.tab==="providers")this.webSearch?.load();
        this.catalogStatus().catch(()=>{});
        const [providers] = await Promise.all([this.json("/api/providers"), this.loadSubscriptions?.(), this.loadAntigravity?.()]);
        if (sequence !== this.sequence) return;
        this.providers = Array.isArray(providers) ? providers : [];
        this.options.onProviders(this.providers);
        this.renderProviders();
        if (!this.loaded) {
          // A slow initial load must not erase a draft typed in the meantime.
          if (!this._dirty && !this.workBuddy) { this.edit(null, true); this.setProviderView?.("list"); }
          this.loaded = true;
        }
      } catch (error) {
        if (sequence === this.sequence) this.feedback(error.message, true);
      }
    }
    canDiscard() {
      return !this.busy && (!this._dirty || confirm(this.text("放弃尚未保存的服务商修改？", "Discard unsaved provider changes?"))) && (!this.imageGeneration || this.imageGeneration.canDiscard()) && this.canDiscardWebSearch();
    }
    canDiscardWebSearch() {
      if (!this.webSearch?.dirty) return true;
      if (!confirm(this.text("放弃未保存的搜索设置？", "Discard unsaved search settings?"))) return false;
      this.webSearch.apply(this.webSearch.config); this.webSearch.render(); return true;
    }
    edit(provider, force = false) {
      if (provider?.kind === "subscription" && this.openSubscription) return this.openSubscription(provider.id, force); // web/provider-subscriptions.js
      if (provider?.kind === "acp" && this.openAntigravity) return this.openAntigravity(force); // web/provider-antigravity.js
      if (provider?.kind === "workbuddy") return this.openWorkBuddy?.(provider.id, force) || false;
      if (this.busy || (!force && !this.canDiscard())) return false;
      this.closeAntigravity?.();
      this.closeWorkBuddy?.();
      this.closeSubscription?.();
      this.modelEpoch=(this.modelEpoch||0)+1;
      this.selected = provider ? provider.id : null;
      this.idAuto = !provider; this.lastDiscovery = ""; this.catalogHints = {}; this.pendingRecommend = false; clearTimeout(this.discoveryTimer);
      if (this.el("provider-chooser")?.hidden === false) this.closeChooser?.();
      this.models = clone(provider?.models || []);
      this.catalog = clone(this.models);
      this.modelQuery = "";
      this.modelLimit = 60;
      this.expandedModels.clear();
      this.editingModelId = this.models[0]?.id || "";
      this.el("prov-model-search").value = "";
      this.setChoice("prov-auth-select", provider?.authHeader === true ? "bearer" : "default");
      this.el("prov-id-input").value = provider?.id || "";
      this.el("prov-id-input").disabled = !!provider;
      this.setChoice("prov-api-select", provider?.api || "openai-completions");
      this.el("prov-url-input").value = provider?.baseUrl || "";
      const key = this.el("prov-key-input");
      key.value = "";
      key.type = "password";
      this.el("btn-prov-toggle-key").setAttribute("aria-pressed", "false");
      this.el("provider-editing-label").textContent = provider?.id || this.text("新服务商 · 未保存", "New provider · unsaved");
      key.placeholder = provider?.apiKey ? this.text("已保存密钥 · 留空保留", "Saved key · leave blank to keep") : this.text("输入 API Key（本地服务可留空）", "API key (optional for local services)");
      this.el("prov-preset-select").value = "custom";
      this.el("btn-prov-delete").disabled = !provider;
      this.el("btn-prov-delete").hidden = !provider; // nothing to delete before the first save
      this.el("btn-prov-duplicate").hidden = !provider;
      this.el("prov-model-add-input").value = "";
      this.dirty = false;
      this.feedback();
      this.renderProtocolHint();
      this.renderProviders();
      this.renderModels();
      this.fillCatalogDefaults();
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
      this.setChoice("prov-api-select", preset.api);
      this.el("prov-url-input").value = preset.baseUrl;
      this.el("prov-key-input").value = preset.group === "local" ? preset.id : "";
      this.renderProtocolHint();
      this.dirty = true;
      this.el("provider-editing-label").textContent = preset.id || this.text("新服务商", "New provider");
    }
    renderProviders() {
      const list = this.el("providers-cards-list");
      list.replaceChildren();
      const count = this.el("provider-count"); if (count) count.textContent = this.providers.length ? String(this.providers.length) : "";
      if (!this.providers.length) {
        const empty = node("div", "provider-empty"), add = node("button", "grok-btn grok-btn-primary", this.text("＋ 添加服务商", "+ Add provider"));
        add.type = "button"; add.disabled = this.busy; add.addEventListener("click", () => this.openChooser?.());
        empty.append(node("strong", "", this.text("还没有服务商", "No providers yet")), node("p", "", this.text("用 ChatGPT、Claude 等订阅直接登录，或填写 API Key 连接任意兼容服务。", "Sign in with a ChatGPT, Claude or other subscription, or connect any compatible service with an API key.")), add);
        list.appendChild(empty);
      }
      for (const provider of this.providers) {
        const button = node("button", "provider-card-item" + (this.selected === provider.id ? " is-active" : ""));
        button.type = "button";
        button.setAttribute("aria-pressed", String(this.selected === provider.id));
        const subscription = provider.kind === "subscription";
        const acp = provider.kind === "acp";
        const workBuddy = provider.kind === "workbuddy";
        const title = workBuddy ? this.workBuddyName?.(provider.id) || provider.id : acp ? "Antigravity" : subscription ? window.BotsTeamProviderSubscriptions?.services[provider.id]?.name || provider.id : provider.id;
        const mark = node("span", "provider-monogram", title.slice(0, 1).toUpperCase());
        const info = node("span", "provider-card-info");
        let host = ""; try { host = new URL(provider.baseUrl).host; } catch { /* subscriptions have no URL */ }
        const protocol = workBuddy ? "OAuth" : acp ? this.text("ACP · 本机直聊与委派", "ACP · local chat and delegation") : subscription ? this.text("订阅登录", "Subscription") : {"openai-completions":"Chat", "openai-responses":"Responses", "anthropic-messages":"Anthropic", "google-generative-ai":"Gemini"}[provider.api] || provider.api;
        info.append(node("span", "provider-card-name", title), node("span", "provider-card-sub", [protocol, host, `${provider.models?.length || 0} ${this.text("个模型", "models")}`].filter(Boolean).join(" · ")));
        const chevron = node("span", "provider-card-chevron"); window.BotsTeamAppearance?.mountIcon(chevron, "chevron-right", 16);
        button.append(mark, info, chevron);
        button.disabled = this.busy;
        button.addEventListener("click", () => this.openProvider ? this.openProvider(provider) : this.edit(provider));
        list.appendChild(button);
      }
    }
    filteredModels() { return this.catalog.filter(model => `${model.id} ${model.name || ""}`.toLowerCase().includes(this.modelQuery)); }
    selectModel(id, selected) {
      if (this.busy) return;
      const model = this.catalog.find(item => item.id === id);
      if (selected && model && !this.models.some(item => item.id === id)) this.models.push(clone(model));
      if (!selected) this.models = this.models.filter(item => item.id !== id);
      this.dirty = true; this.renderModels();
    }
    selectModels(action) {
      if (this.busy) return;
      const selected = new Map(this.models.map(model => [model.id, model]));
      for (const model of this.filteredModels()) {
        const include = action === "all" || (action === "invert" && !selected.has(model.id));
        if (include) selected.set(model.id, clone(model)); else selected.delete(model.id);
      }
      this.models = [...selected.values()]; this.dirty = true; this.renderModels();
    }
    updateModel(id, patch) {
      this.catalog = this.catalog.map(model => model.id === id ? { ...model, ...patch } : model);
      this.models = this.models.map(model => model.id === id ? { ...model, ...patch } : model);
      this.dirty = true;
      const row = this.el("prov-models-chips").querySelector?.(`[data-model-id="${CSS.escape(id)}"] .model-catalog-meta`);
      if(row){const model=effectiveModel(this.catalog.find(item=>item.id===id));row.textContent=this.modelSummary(model);}
    }
    modelSummary(model) {
      const value=effectiveModel(model),reason=value.reasoning?thinkingLabel(defaultThinking(value),this.options.language()==="en"):this.text("无推理","No reasoning");
      return `${Number(value.contextWindow).toLocaleString()} ctx · ${reason}`;
    }
    renderModelFields(model, parent) {
      const english=this.options.language()==="en";
      const profiles=node("div","model-profile-row");profiles.appendChild(node("span","field-hint",this.text("参数模板","Parameter presets")));
      for(const[reasoning,zh,en]of[[true,"推理模型（默认）","Reasoning (default)"],[false,"普通模型","Standard model"]]){
        const button=node("button","choice-button",this.text(zh,en));button.type="button";button.disabled=this.busy;button.dataset.modelPreset=reasoning?"reasoning":"plain";
        button.addEventListener("click",()=>{const current=this.catalog.find(item=>item.id===model.id);this.updateModel(model.id,{reasoning,thinkingLevelMap:reasoning?Object.fromEntries(thinkingLevels.map(level=>[level,["xhigh","max"].includes(level)?null:level])):{},botsteam:{...current.botsteam,thinkingLevel:reasoning?"medium":"off"}});this.renderModels();});profiles.appendChild(button);
      }
      parent.appendChild(profiles);
      for(const[key,label,values]of[["contextWindow",this.text("上下文窗口 · tokens","Context window · tokens"),[128000,256000,500000,1000000]],["maxTokens",this.text("最大输出 · tokens","Max output · tokens"),[32000,64000,128000]]]){
        const wrapper=node("div","model-token-field"),heading=node("label","",label),input=node("input","grok-input"),source=node("small","model-value-source");
        input.type="number";input.min="1";input.max="1000000000";input.step="1";input.value=capacity(model,key);input.placeholder=String(capacity(model,key));input.dataset.modelField=key;input.disabled=this.busy;input.id=`model-field-${key}`;heading.htmlFor=input.id;
        const updateSource=()=>{const current=this.catalog.find(item=>item.id===model.id),defaults=current?.botsteam?.capacityDefaults;source.textContent=current?.[key]!==undefined?this.text("手动覆盖 · 优先于自动资料","Manual override · takes precedence"):defaults?.[key]?this.text("自动 · models.dev 公开目录","Automatic · models.dev catalog"):this.text(`资料未知 · Pi 通用兜底 ${piDefaults[key].toLocaleString()}`,`Metadata unknown · generic Pi fallback ${piDefaults[key].toLocaleString()}`);};
        source.dataset.capacitySource=key;source.refreshSource=updateSource;
        input.addEventListener("input",()=>{this.updateModel(model.id,{[key]:input.value===""?undefined:Number(input.value)});updateSource();});
        input.addEventListener("blur",()=>{if(input.value==="")input.value=capacity(this.catalog.find(item=>item.id===model.id),key);});
        input.addEventListener("blur",()=>source.refreshSource());
        const quick=node("div","token-presets");
        for(const value of values){const button=node("button","token-preset",value>=1000000?`${value/1000000}M`:`${value/1000}K`);button.type="button";button.disabled=this.busy;button.title=value.toLocaleString();button.dataset.tokenValue=String(value);button.addEventListener("click",()=>{input.value=value;this.updateModel(model.id,{[key]:value});updateSource();});quick.appendChild(button);}
        const automatic=node("button","token-preset",this.text("跟随自动值","Automatic"));automatic.type="button";automatic.disabled=this.busy;automatic.dataset.tokenAuto=key;automatic.addEventListener("click",()=>{this.updateModel(model.id,{[key]:undefined});input.value=capacity(this.catalog.find(item=>item.id===model.id),key);updateSource();});quick.appendChild(automatic);
        wrapper.append(heading,input,source,quick);parent.appendChild(wrapper);updateSource();
      }
      const supportRow=node("label","model-reasoning-toggle"),support=node("input");support.type="checkbox";support.checked=reasoningEnabled(model);support.disabled=this.busy;support.dataset.modelField="reasoning";
      support.addEventListener("change",()=>{const current=this.catalog.find(item=>item.id===model.id);this.updateModel(model.id,{reasoning:support.checked,botsteam:{...current.botsteam,thinkingLevel:support.checked?(current.botsteam?.thinkingLevel==="off"?"medium":current.botsteam?.thinkingLevel||""):"off"}});this.renderModels();});
      supportRow.append(support,node("span","",this.text("支持推理 / 思考","Supports reasoning")));parent.appendChild(supportRow);
      const defaults=node("fieldset","model-default-thinking");defaults.appendChild(node("legend","",this.text("默认推理等级（Reasoning level）","Default reasoning level")));
      const supported=supportedThinking(model),preferred=model.botsteam?.thinkingLevel||"";
      for(const level of ["",...supported,...(preferred&&!supported.includes(preferred)?[preferred]:[])]){
        const label=node("label","model-level-option"),radio=node("input");radio.type="radio";radio.name="model-default-thinking";radio.value=level;radio.checked=level===preferred;radio.disabled=this.busy||(level!==""&&!supported.includes(level));radio.dataset.modelField="defaultThinking";
        radio.addEventListener("change",()=>{const current=this.catalog.find(item=>item.id===model.id);this.updateModel(model.id,{botsteam:{...current.botsteam,thinkingLevel:level}});});
        label.append(radio,node("span","",level?thinkingLabel(level,english):this.text("跟随角色","Keep role value")));defaults.appendChild(label);
      }
      parent.appendChild(defaults);
      if(reasoningEnabled(model)){
        const group=node("fieldset","model-thinking-levels");group.appendChild(node("legend","",this.text("支持的推理等级","Supported reasoning levels")));
        for(const level of thinkingLevels){
          const label=node("label","model-level-option"),checkbox=node("input");checkbox.type="checkbox";checkbox.checked=supported.includes(level);checkbox.disabled=this.busy;checkbox.dataset.thinkingLevel=level;
          checkbox.addEventListener("change",()=>{const current=this.catalog.find(item=>item.id===model.id),enabled=new Set(supportedThinking(current));if(checkbox.checked)enabled.add(level);else enabled.delete(level);const map=Object.fromEntries(thinkingLevels.map(key=>[key,enabled.has(key)?(current.thinkingLevelMap?.[key]||key):null]));const preferences={...current.botsteam};if(preferences.thinkingLevel&&!enabled.has(preferences.thinkingLevel))preferences.thinkingLevel="";this.updateModel(model.id,{thinkingLevelMap:map,botsteam:preferences});this.renderModels();});
          label.append(checkbox,node("span","",thinkingLabel(level,english)));group.appendChild(label);
        }
        parent.appendChild(group);
      }
      parent.appendChild(node("p","model-defaults-note",this.text("未声明的 Reasoning 默认开启，明确关闭或能力排除优先。自动容量来自 models.dev 离线目录，手动值优先；目录可显式刷新，仅影响后续任务。未知资料采用 Pi 通用兜底 128,000 / 16,384，不代表官方上限。快选按十进制 K/M。","Undeclared Reasoning defaults on; explicit exclusions win. Automatic capacities use the offline models.dev catalog; manual overrides take precedence. Explicit catalog refresh affects future runs only. Unknown metadata uses the generic Pi fallback 128,000 / 16,384, not a published limit. Presets use decimal K/M.")));
    }
    renderModels() {
      const list=this.el("prov-models-chips"),scroll=list.scrollTop||0,filtered=this.filteredModels();list.replaceChildren();
      this.el("prov-model-search").placeholder=this.text("搜索模型 ID 或名称","Search model ID or name");
      this.el("prov-model-selection-count").textContent=this.text(`已选 ${this.models.length} / ${this.catalog.length}`,`${this.models.length} / ${this.catalog.length} selected`);
      for(const id of["btn-model-select-all","btn-model-select-none","btn-model-invert"])this.el(id).disabled=this.busy||!filtered.length;
      if(!filtered.length)list.appendChild(node("p","settings-empty",this.catalog.length?this.text("没有匹配的模型。","No matching models."):this.text("先获取模型，或手动添加 ID。","Fetch models or add an exact ID.")));
      const selected=new Set(this.models.map(model=>model.id));
      for(const model of filtered.slice(0,this.modelLimit)){
        const card=node("div","model-catalog-card"+(selected.has(model.id)?" is-selected":""));card.dataset.modelId=model.id;
        const row=node("label","model-catalog-row"),checkbox=node("input");checkbox.type="checkbox";checkbox.checked=selected.has(model.id);checkbox.disabled=this.busy;checkbox.setAttribute("aria-label",`${this.text("选择","Select")} ${model.id}`);checkbox.addEventListener("change",()=>this.selectModel(model.id,checkbox.checked));
        const identity=node("span","model-catalog-identity");identity.appendChild(node("span","model-catalog-id",model.id));
        if (model.name && model.name !== model.id) identity.appendChild(node("span", "model-catalog-name", model.name));
        row.append(checkbox,identity,node("span","model-catalog-meta",this.modelSummary(model)));
        const edit=node("button","model-row-edit",this.text("参数","Edit"));edit.type="button";edit.disabled=this.busy;edit.setAttribute("aria-label",`${this.text("编辑参数","Edit parameters")} · ${model.id}`);edit.setAttribute("aria-expanded",String(this.editingModelId===model.id));
        edit.addEventListener("click",()=>{this.editingModelId=model.id;this.renderModels();this.el("model-editor").scrollIntoView?.({block:"nearest"});});card.append(row,edit);list.appendChild(card);
      }
      if(filtered.length>this.modelLimit){const more=node("button","text-btn model-show-more",this.text("显示更多模型","Show more models"));more.type="button";more.addEventListener("click",()=>{this.modelLimit+=60;this.renderModels();});list.appendChild(more);}
      list.scrollTop=scroll;
      const model=this.catalog.find(item=>item.id===this.editingModelId),editor=this.el("model-editor"),fields=this.el("model-fields-body");editor.hidden=!model;fields.replaceChildren();
      if(model){this.el("model-editor-id").textContent=model.id;this.renderModelFields(model,fields);}
    }
    addModel() {
      if (this.busy) return;
      const input = this.el("prov-model-add-input"), id = input.value.trim(); if (!id) return;
      if (!this.catalog.some(model => model.id === id)) this.catalog.push({ id, name: id, reasoning:true });
      if (!this.models.some(model => model.id === id)) this.models.push(clone(this.catalog.find(model => model.id === id)));
      this.dirty = true; this.editingModelId=id; this.modelQuery = ""; this.el("prov-model-search").value = ""; this.renderModels(); input.value = "";
      this.fillCatalogDefaults([id]);
    }
    draft() {
      return {
        id: this.el("prov-id-input").value.trim(),
        api: this.el("prov-api-select").value,
        baseUrl: this.el("prov-url-input").value.trim(),
        apiKey: this.el("prov-key-input").value.trim(),
        models: clone(this.models).map(model=>({...model,reasoning:reasoningEnabled(model)})),
        ...(this.el("prov-api-select").value === "anthropic-messages" ? { authHeader: this.el("prov-auth-select").value === "bearer" } : {})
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
      for (const model of draft.models) {
        for (const key of ["contextWindow", "maxTokens"]) if (model[key] !== undefined && (!Number.isSafeInteger(model[key]) || model[key] <= 0 || model[key] > 1000000000)) throw new Error(this.text(`${model.id} 的 token 数值必须为正整数。`, `${model.id}: token counts must be positive integers.`));
        const effective=effectiveModel(model);if(effective.maxTokens>effective.contextWindow)throw new Error(this.text(`${model.id} 的最大输出不能超过上下文窗口。`,`${model.id}: max output cannot exceed the context window.`));
        const supported = supportedThinking(model);
        if (!supported.length) throw new Error(this.text(`${model.id} 至少需要一个思考等级。`, `${model.id}: enable at least one thinking level.`));
        if (model.botsteam?.thinkingLevel && !supported.includes(model.botsteam.thinkingLevel)) throw new Error(this.text(`${model.id} 的默认思考等级不在支持列表中。`, `${model.id}: the default thinking level is not supported.`));
      }
    }
    setBusy(value) {
      this.busy = value;
      const pane = this.el("pane-providers");
      pane.setAttribute("aria-busy", String(value));
      pane.querySelectorAll("input, select, button").forEach(el => { el.disabled = value; });
      this.el("prov-id-input").disabled = value || !!this.selected;
      this.el("btn-prov-delete").disabled = value || !this.selected;
      this.renderModels();
      window.BotsTeamChoices?.refresh("prov-api-select");
      window.BotsTeamChoices?.refresh("prov-auth-select");
    }
    // options.auto: quiet background fetch (web/provider-wizard.js) that keeps
    // the form editable and drops results for input that has since changed.
    async discover(options = {}) {
      const auto = options.auto === true;
      if (this.busy) return;
      const run = this.discoveryRun = (this.discoveryRun || 0) + 1, selected = this.selected;
      const stale = () => auto && (run !== this.discoveryRun || selected !== this.selected || this.busy || options.signature !== this.discoverySignature?.());
      try {
        const draft = this.draft();
        this.validate(draft);
        if (!auto) this.setBusy(true);
        this.feedback(this.text("正在获取模型…", "Fetching models…"));
        const data = await this.json("/api/providers/test", { method: "POST", body: draft });
        if (stale()) return;
        const existing = new Map(this.catalog.map(model => [model.id, model]));
        for (const model of data.models || []) {
          const previous=existing.get(model.id);
          const merged={...model,...previous};
          for(const key of ["contextWindow","maxTokens"])if(previous?.[key]===undefined)delete merged[key];
          existing.set(model.id,merged);
        }
        this.catalog = [...existing.values()];
        this.models=this.models.map(model=>clone(existing.get(model.id)||model));
        this.dirty = true;
        // Only a brand-new provider with nothing chosen yet gets recommendations.
        this.pendingRecommend = !this.selected && !this.models.length; this.lastPicked = 0;
        this.renderModels();
        await this.fillCatalogDefaults();
        if (stale()) return;
        const count = data.models?.length || 0;
        this.feedback(this.lastPicked
          ? this.text(`已连接 · 获取到 ${count} 个模型，已勾选推荐的 ${this.lastPicked} 个，可再调整；保存后生效。`, `Connected · ${count} models found; ${this.lastPicked} recommended models selected. Adjust if needed, then save.`)
          : this.text(`已连接 · 获取到 ${count} 个模型。${this.models.length ? "已勾选的模型保持不变。" : "请勾选要使用的模型后保存。"}`, `Connected · ${count} models found. ${this.models.length ? "Your selection is unchanged." : "Select the models to use, then save."}`));
      } catch (error) { if (!stale()) this.feedback(window.BotsTeamProviderWizard?.friendlyError(error.message, this.text.bind(this)) || error.message, true); }
      finally { if (!auto) this.setBusy(false); }
    }
    async save() {
      if (this.busy) return;
      try {
        const draft = this.draft();
        this.validate(draft);
        this.setBusy(true);
        this.feedback(this.text("正在保存…", "Saving…"));
        await this.json("/api/providers", { method: "POST", body: draft });
        this.selected = draft.id;
        this.dirty = false;
        this.el("prov-key-input").value = "";
        this.el("prov-key-input").type = "password";
        this.el("btn-prov-toggle-key").setAttribute("aria-pressed", "false");
        this.el("provider-editing-label").textContent = draft.id;
        this.el("btn-prov-delete").hidden = false;
        this.el("btn-prov-duplicate").hidden = false;
        await this.load();
        this.el("prov-key-input").placeholder = this.text("留空保留已保存的密钥", "Leave blank to keep the saved key");
        this.feedback(this.text("已保存。新配置用于后续任务。", "Saved. Changes apply to subsequent tasks."));
      } catch (error) { this.feedback(error.message, true); }
      finally { this.setBusy(false); }
    }
    metadataContext(){return {providerId:this.el("prov-id-input").value.trim(),baseUrl:this.el("prov-url-input").value.trim()};}
    async fillCatalogDefaults(ids=this.catalog.map(model=>model.id)) {
      if(!ids.length)return;
      const epoch=this.modelEpoch,selected=this.selected,context=this.metadataContext();
      try{
        const data=await this.json("/api/models/metadata",{method:"POST",body:{ids,...context}});
        if(epoch!==this.modelEpoch||selected!==this.selected||JSON.stringify(context)!==JSON.stringify(this.metadataContext()))return;
        const requested=new Set(ids);
        const fill=model=>{
          if(!requested.has(model.id))return model;
          const defaults=data.defaults?.[model.id];
          const app={...model.botsteam};delete app.capacityDefaults;if(defaults)app.capacityDefaults=defaults;
          return {...model,botsteam:app};
        };
        this.catalog=this.catalog.map(fill);this.models=this.models.map(model=>clone(this.catalog.find(item=>item.id===model.id)||model));
        this.catalogHints={...this.catalogHints,...data.hints};
        if(this.pendingRecommend&&!this.selected&&!this.models.length&&window.BotsTeamProviderWizard){const ids=window.BotsTeamProviderWizard.recommend(this.catalog,this.catalogHints);this.models=ids.map(id=>clone(this.catalog.find(item=>item.id===id)));this.lastPicked=ids.length;this.pendingRecommend=false;if(ids.length){this.editingModelId=ids[0];this.dirty=true;}}
        this.renderCatalogStatus(data.catalog);
        const editor=this.el("model-editor");if(!editor.contains?.(document.activeElement))this.renderModels();
        else editor.querySelectorAll("input[data-model-field]").forEach(input=>{const model=this.catalog.find(item=>item.id===this.editingModelId);if(document.activeElement!==input&&model?.[input.dataset.modelField]===undefined)input.value=capacity(model,input.dataset.modelField);});
        editor.querySelectorAll("[data-capacity-source]").forEach(source=>source.refreshSource?.());
      }catch{/* Offline lookup failure never becomes guessed metadata. */}
    }
    renderCatalogStatus(status){
      const view=this.el("model-catalog-status");if(!view||!status)return;
      view.textContent=this.text(`models.dev · ${status.source==="refreshed"?"本次已刷新":"内置离线快照"} · ${status.models} 条资料`,`models.dev · ${status.source==="refreshed"?"refreshed this session":"bundled offline snapshot"} · ${status.models} records`);view.title=`${status.url}\nSHA-256: ${status.sha256}`;
      const button=this.el("btn-model-catalog-refresh");if(button)button.textContent=this.text("刷新公开模型资料","Refresh model metadata");
    }
    async catalogStatus(){this.renderCatalogStatus(await this.json("/api/models/catalog"));}
    async refreshCatalog(){
      if(this.busy)return;
      if(!confirm(this.text("从 models.dev 下载公开资料？不发送服务商密钥，不启用新模型，不覆盖手动值；本次运行应用内有效，重启恢复内置快照。","Download public models.dev metadata? No provider credentials, model enablement or manual override changes. This session only; restart restores the bundled snapshot.")))return;
      this.setBusy(true);
      try{const status=await this.json("/api/models/catalog/refresh",{method:"POST",body:{}});this.renderCatalogStatus(status);await this.fillCatalogDefaults();await this.load();this.feedback(this.text("公开资料已刷新，手动值未变；新任务采用自动值。","Catalog refreshed; manual values unchanged. Future runs use automatic values."));}
      catch(error){this.feedback(error.message,true);}finally{this.setBusy(false);}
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
        if (this.backToProviders) this.backToProviders(true); else this.edit(this.providers[0] || null, true);
        this.feedback(this.text("服务商已删除。", "Provider deleted."));
      } catch (error) { this.feedback(error.message, true); }
      finally { this.setBusy(false); }
    }
  }
  Object.assign(Settings.prototype, window.BotsTeamSkills?.methods || {}, window.BotsTeamProviderWizard?.methods || {}, window.BotsTeamProviderSubscriptions?.methods || {}, window.BotsTeamProviderAntigravity?.methods || {}, window.BotsTeamProviderWorkBuddy?.methods || {});
  window.BotsTeamSettings = Settings;
})();
