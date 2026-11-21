// Default image generation is independent of Bot chat models. Never handles credentials.
(function () {
  "use strict";
  const protocols = ["openai-images", "google-generative-ai"];
  const node = (tag, className = "", text) => {
    const el = document.createElement(tag); el.className = className;
    if (text !== undefined) el.textContent = text;
    return el;
  };
  const capabilities = value => {
    const parameter = ["complexity", "thinkingLevel"].includes(value?.thinking_parameter) ? value.thinking_parameter : "";
    const levels = parameter && Array.isArray(value?.thinking_levels) ? [...new Set(value.thinking_levels.filter(level => ["minimal", "low", "medium", "high"].includes(level)))] : [];
    return {thinking_parameter:parameter, thinking_levels:levels, thinking_default:levels.includes(value?.thinking_default) ? value.thinking_default : ""};
  };
  const config = value => {
    if (!value || typeof value.provider_id !== "string" || typeof value.model_id !== "string" ||
        !protocols.includes(value.protocol) || !Number.isSafeInteger(value.revision) || value.revision < 0 ||
        !!value.provider_id !== !!value.model_id || value.thinking_level !== undefined && typeof value.thinking_level !== "string") throw new Error("invalid-config");
    const caps = capabilities(value.capabilities), level = value.thinking_level || "";
    if (level && !caps.thinking_levels.includes(level)) throw new Error("invalid-image-level");
    return {provider_id:value.provider_id, model_id:value.model_id, protocol:value.protocol, thinking_level:level, revision:value.revision, capabilities:caps};
  };
  const models = value => {
    if (!Array.isArray(value)) throw new Error("invalid-models");
    return value.filter(m => m && typeof m.id === "string" && m.id && m.id.length <= 256)
      .map(m => ({id:m.id, name:typeof m.name === "string" ? m.name : m.id, image_candidate:m.image_candidate === true, capabilities:capabilities(m.capabilities)}));
  };
  // Whitelist metadata: even the masked apiKey/baseUrl fields never enter this controller.
  const metadata = value => {
    if (!Array.isArray(value)) throw new Error("invalid-providers");
    return value.filter(p => p && typeof p.id === "string" && p.id && p.kind !== "subscription").map(p => ({
      id:p.id, api:typeof p.api === "string" ? p.api : "", models:models(Array.isArray(p.models) ? p.models : [])
    }));
  };
  class ImageGeneration {
    constructor(options) {
      this.options = options; this.saved = null; this.draft = null; this.providers = [];
      this.busy = false; this.loading = false; this.sequence = 0; this.conflict = false;
      this.protocolExplicit = false; this.query = ""; this.limit = 24; this.labels = [];
      this.catalogs = new Map(); this.catalogSequence = 0; this.discovering = false; this.catalogError = false;
    }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    get dirty() {
      return !!this.saved && ["provider_id", "model_id", "protocol", "thinking_level"].some(key => this.saved[key] !== this.draft[key]);
    }
    label(el, zh, en) { this.labels.push({el, zh, en}); el.textContent = this.text(zh, en); return el; }
    button(zh, en, action, cls = "grok-btn grok-btn-subtle") {
      const el = this.label(node("button", cls), zh, en); el.type = "button";
      el.addEventListener("click", action); return el;
    }
    mount(root) {
      this.root = root;
      this.bar = node("div", "settings-save-bar is-bottom imagegen-save-bar");
      const actions = node("div", "settings-save-actions"); this.stateLabel = node("strong");
      this.disableButton = this.button("停用", "Disable", () => this.save(true), "grok-btn grok-btn-danger");
      this.saveButton = this.button("保存默认配置", "Save default", () => this.save(), "grok-btn grok-btn-primary");
      actions.append(this.stateLabel, this.disableButton, this.saveButton);
      this.feedback = node("p", "settings-feedback imagegen-feedback"); this.feedback.setAttribute("role", "status");
      this.feedback.setAttribute("aria-live", "polite"); this.feedback.setAttribute("aria-atomic", "true");
      this.bar.append(actions, this.feedback);
      const heading = node("div", "settings-pane-heading");
      heading.append(this.label(node("h3"), "默认图像生成", "Default image generation"),
        this.label(node("p"), "供内置 imagegen 技能使用，模型与思考等级独立于 Bot 对话。获取目录和保存配置不会生成图片。", "Used by the built-in imagegen skill. Its model and thinking level are independent of Bot chat. Fetching the catalog and saving settings do not generate images."));
      const tools = node("div", "imagegen-toolbar");
      this.providerShortcut = this.button("管理服务商", "Manage providers", () => this.options.openProviders());
      this.reloadButton = this.button("重新加载", "Reload", () => this.reload());
      tools.append(this.providerShortcut, this.reloadButton);
      this.empty = this.label(node("p", "imagegen-note"), "尚无已保存的服务商。请先在「服务商」中添加支持图像 API 的连接。", "No saved providers. Add a connection exposing an image API in Providers first.");
      this.empty.hidden = true;
      this.fields = node("fieldset", "imagegen-fields");
      const legend = this.label(node("legend", "sr-only"), "图像生成配置", "Image generation configuration");
      const field = (id, zh, en, input) => {
        const wrap = node("div", "grok-form-group"), label = this.label(node("label"), zh, en);
        label.htmlFor = id; input.id = id; wrap.append(label, input); return wrap;
      };
      this.provider = node("select", "grok-select");
      this.provider.addEventListener("change", () => {
        if (!this.draft || this.busy || this.loading) return;
        this.draft.provider_id = this.provider.value;
        const selected = this.providers.find(p => p.id === this.provider.value);
        if (!this.protocolExplicit) this.draft.protocol = selected?.api === "google-generative-ai" ? "google-generative-ai" : "openai-images";
        this.resetModel(); this.changed(); this.syncFields(); this.fetchCatalog();
      });
      const protocolField = node("fieldset", "imagegen-protocol-field");
      protocolField.appendChild(this.label(node("legend"), "图像 API 协议", "Image API protocol"));
      const protocolGroup = node("div", "imagegen-protocols"); this.protocolButtons = [];
      for (const protocol of protocols) {
        const button = node("button", "imagegen-protocol", protocol); button.type = "button";
        button.addEventListener("click", () => {
          if (!this.draft || this.busy || this.loading || this.draft.protocol === protocol) return;
          this.protocolExplicit = true; this.draft.protocol = protocol;
          this.resetModel(); this.changed(); this.syncFields(); this.fetchCatalog();
        });
        this.protocolButtons.push(button); protocolGroup.appendChild(button);
      }
      protocolField.append(protocolGroup, this.label(node("p", "field-hint"), "服务商必须开放对应的图像 API。协议变化后请重新选择模型。", "The provider must expose the chosen image API. Choose a model again after changing protocols."));
      this.catalog = node("fieldset", "imagegen-catalog");
      this.catalog.appendChild(this.label(node("legend"), "图像模型", "Image model"));
      const catalogTools = node("div", "imagegen-catalog-toolbar");
      this.search = node("input", "grok-input"); this.search.type = "search"; this.search.autocomplete = "off";
      this.search.addEventListener("input", () => { this.query = this.search.value.toLowerCase().trim(); this.limit = 24; this.renderSuggestions(); });
      this.refreshModelsButton = this.button("获取／刷新模型", "Fetch / refresh models", () => this.fetchCatalog(true));
      catalogTools.append(field("imagegen-search", "搜索模型名称或 ID", "Search models by name or ID", this.search), this.refreshModelsButton);
      this.model = node("output", "imagegen-selected-model"); this.model.id = "imagegen-model";
      this.model.setAttribute("aria-live", "polite");
      this.suggestions = node("div", "imagegen-suggestions"); this.suggestions.setAttribute("role", "group");
      this.catalogStatus = node("p", "field-hint"); this.catalogStatus.setAttribute("role", "status");
      this.more = this.button("显示更多", "Show more", () => { this.limit += 24; this.renderSuggestions(); });
      this.catalog.append(catalogTools, this.model, this.catalogStatus, this.suggestions, this.more,
        this.label(node("p", "field-hint"), "从服务商目录点选，不必先启用为聊天模型。图像候选优先展示；名称与目录条目不保证网关支持对应图像 API。", "Select from the provider catalog without enabling a chat model. Image candidates appear first; names and catalog entries do not guarantee gateway image API support."));
      this.thinking = node("fieldset", "imagegen-thinking-field");
      this.thinking.appendChild(this.label(node("legend"), "图像思考／复杂度", "Image thinking / complexity"));
      this.thinkingChoices = node("div", "imagegen-thinking-choices"); this.thinkingChoices.setAttribute("role", "group");
      this.thinkingHint = node("p", "field-hint"); this.thinking.append(this.thinkingChoices, this.thinkingHint);
      this.fields.append(legend, field("imagegen-provider", "已保存的服务商", "Saved provider", this.provider), protocolField, this.catalog, this.thinking);
      root.append(heading, tools, this.empty, this.fields, this.bar);
      this.localize(); this.syncFields();
    }
    localize() {
      for (const item of this.labels) item.el.textContent = this.text(item.zh, item.en);
      for (const id of ["imagegen-tab-label", "imagegen-attach-label"]) {
        const el = document.getElementById(id); if (el) el.textContent = this.text("图像生成", "Image generation");
      }
      if (!this.root) return;
      this.suggestions.setAttribute("aria-label", this.text("选择图像模型", "Choose an image model"));
      this.thinkingChoices.setAttribute("aria-label", this.text("图像思考等级", "Image thinking level"));
      this.renderProviders(); this.renderSuggestions(); this.renderThinking(); this.update();
      if (this.notice) this.showNotice(...this.notice);
    }
    showNotice(zh, en, kind = "") {
      this.notice = [zh, en, kind]; this.feedback.textContent = this.text(zh, en);
      this.feedback.dataset.state = kind;
    }
    changed() {
      if (!this.conflict) this.showNotice("", "");
      this.update();
    }
    update() {
      if (!this.root) return;
      this.fields.disabled = this.busy || this.loading || !this.saved;
      this.root.setAttribute("aria-busy", String(this.busy || this.loading));
      this.bar.classList.toggle("is-dirty", this.dirty);
      this.stateLabel.textContent = this.busy ? this.text("正在保存…", "Saving…") : this.loading ? this.text("正在加载…", "Loading…") : !this.saved ? this.text("尚未加载", "Not loaded") : this.dirty ? this.text("未保存的修改", "Unsaved changes") : this.saved.provider_id ? this.text("已启用", "Enabled") : this.text("已停用", "Disabled");
      const valid = this.draft?.provider_id && this.draft?.model_id && this.providers.some(p => p.id === this.draft.provider_id);
      this.saveButton.disabled = this.busy || this.loading || !this.dirty || !valid || this.conflict;
      this.saveButton.setAttribute("aria-busy", String(this.busy));
      this.disableButton.disabled = this.busy || this.loading || !this.saved?.provider_id || this.conflict;
      this.reloadButton.disabled = this.busy || this.loading;
      this.providerShortcut.disabled = this.busy;
      this.refreshModelsButton.disabled = this.busy || this.loading || this.discovering || !this.providers.some(p => p.id === this.draft?.provider_id);
      this.refreshModelsButton.setAttribute("aria-busy", String(this.discovering));
      for (let i = 0; i < protocols.length; i++) this.protocolButtons[i].setAttribute("aria-pressed", String(protocols[i] === (this.draft?.protocol || "openai-images")));
    }
    renderProviders() {
      if (!this.provider) return;
      this.provider.replaceChildren();
      const placeholder = node("option", "", this.text("选择服务商", "Choose a provider")); placeholder.value = ""; placeholder.disabled = true; this.provider.appendChild(placeholder);
      for (const provider of this.providers) { const option = node("option", "", provider.id); option.value = provider.id; this.provider.appendChild(option); }
      const id = this.draft?.provider_id;
      if (id && !this.providers.some(p => p.id === id)) {
        const missing = node("option", "", `${id} · ${this.text("服务商已不可用", "provider unavailable")}`); missing.value = id; this.provider.appendChild(missing);
      }
      this.provider.value = id || "";
      this.empty.hidden = !this.saved || !!this.providers.length;
    }
    catalogKey() { return JSON.stringify([this.draft?.provider_id, this.draft?.protocol]); }
    modelChoices() {
      const provider = this.providers.find(p => p.id === this.draft?.provider_id);
      const choices = new Map((provider?.models || []).map(m => [m.id, m]));
      for (const model of this.catalogs.get(this.catalogKey()) || []) choices.set(model.id, model);
      if (this.draft?.model_id) {
        const current = choices.get(this.draft.model_id);
        choices.set(this.draft.model_id, {...current, id:this.draft.model_id, name:current?.name || this.draft.model_id, capabilities:this.draft.capabilities});
      }
      return [...choices.values()].sort((a, b) => Number(!!b.image_candidate) - Number(!!a.image_candidate) || a.id.localeCompare(b.id));
    }
    renderSuggestions() {
      if (!this.suggestions) return;
      const choices = this.modelChoices();
      const matches = choices.filter(model => `${model.id} ${model.name}`.toLowerCase().includes(this.query));
      this.suggestions.replaceChildren();
      this.model.textContent = this.draft?.model_id ? this.text(`已选：${this.draft.model_id}`, `Selected: ${this.draft.model_id}`) : this.text("尚未选择模型，请从目录点选。", "No model selected. Choose one from the catalog.");
      for (const model of matches.slice(0, this.limit)) {
        const button = node("button", "imagegen-model-option"); button.type = "button"; button.dataset.modelId = model.id;
        button.append(node("strong", "", model.name), node("span", "", model.id));
        button.setAttribute("aria-pressed", String(model.id === this.draft?.model_id));
        button.addEventListener("click", () => {
          if (!this.draft || this.busy || this.loading) return;
          if (this.draft.model_id !== model.id) this.draft.thinking_level = "";
          this.draft.model_id = model.id; this.draft.capabilities = model.capabilities || capabilities();
          this.changed(); this.renderSuggestions(); this.renderThinking();
          Array.from(this.suggestions.children).find(el => el.dataset.modelId === model.id)?.focus();
        });
        this.suggestions.appendChild(button);
      }
      this.catalogStatus.textContent = this.discovering ? this.text("正在读取服务商模型目录；不会生成图片…", "Fetching the provider model catalog; no image is being generated…") : this.catalogError ? this.text("模型目录获取失败，当前选择与草稿保留。可点击「获取／刷新模型」重试。", "Catalog fetch failed. Your selection and draft are kept. Use Fetch / refresh models to retry.") : !this.draft?.provider_id ? this.text("请先选择服务商。", "Choose a provider first.") : !choices.length ? this.text("尚无模型目录，请点击「获取／刷新模型」。服务商需开放模型列表。", "No catalog yet. Use Fetch / refresh models; the provider must expose a model list.") : !matches.length ? this.text("没有匹配模型，请更改搜索或刷新目录。", "No matching models. Change the search or refresh the catalog.") : this.text(`显示 ${Math.min(matches.length, this.limit)} / ${matches.length} 个模型`, `Showing ${Math.min(matches.length, this.limit)} / ${matches.length} models`);
      this.more.hidden = matches.length <= this.limit;
    }
    renderThinking() {
      if (!this.thinkingChoices) return;
      const caps = this.draft?.capabilities || capabilities();
      this.thinkingChoices.replaceChildren();
      for (const level of ["", ...caps.thinking_levels]) {
        const label = level || this.text(`服务商默认${caps.thinking_default ? `（${caps.thinking_default}）` : "（不传参数）"}`, `Provider default${caps.thinking_default ? ` (${caps.thinking_default})` : " (omit parameter)"}`);
        const button = node("button", "imagegen-thinking-option", label); button.type = "button"; button.dataset.level = level;
        button.setAttribute("aria-pressed", String(level === (this.draft?.thinking_level || "")));
        button.addEventListener("click", () => {
          if (!this.draft || this.busy || this.loading) return;
          this.draft.thinking_level = level; this.changed();
          for (const child of this.thinkingChoices.children) child.setAttribute("aria-pressed", String(child.dataset.level === level));
        });
        this.thinkingChoices.appendChild(button);
      }
      this.thinkingHint.textContent = caps.thinking_levels.length ? caps.thinking_parameter === "complexity" ? this.text("控制绘图前的规划复杂度，不是图片质量。仅支持 low / medium / high，没有 xhigh；不继承 Bot 对话等级。", "Controls planning before rendering, not image quality. Only low / medium / high are supported, never xhigh; Bot chat reasoning is not inherited.") : this.text("使用此 Gemini 图像模型支持的 thinkingLevel；服务商默认不发送等级，不继承 Bot 对话等级。", "Uses this Gemini image model’s supported thinkingLevel. Provider default omits the level; Bot chat reasoning is not inherited.") : this.text("尚未确认此模型／协议支持可调的图像等级：不发送思考参数，使用服务商默认。这不代表模型内部没有思考。", "Adjustable image thinking is not confirmed for this model / protocol. No thinking parameter is sent; provider defaults apply. This does not mean the model has no internal reasoning.");
    }
    resetModel() {
      ++this.catalogSequence; this.discovering = false; this.catalogError = false;
      this.draft.model_id = ""; this.draft.thinking_level = ""; this.draft.capabilities = capabilities();
      this.query = ""; this.search.value = ""; this.limit = 24;
    }
    syncFields() {
      this.renderProviders(); this.renderSuggestions(); this.renderThinking(); this.update();
    }
    async fetchCatalog(force = false) {
      if (this.busy || this.loading || !this.providers.some(p => p.id === this.draft?.provider_id)) return;
      const key = this.catalogKey();
      if (!force && this.catalogs.has(key)) { this.renderSuggestions(); return; }
      const sequence = ++this.catalogSequence;
      this.discovering = true; this.catalogError = false; this.renderSuggestions(); this.update();
      try {
        const result = await this.request("/api/image-generation/models", {provider_id:this.draft.provider_id, protocol:this.draft.protocol});
        const discovered = models(result.models);
        if (sequence !== this.catalogSequence || key !== this.catalogKey()) return;
        this.catalogs.set(key, discovered);
        const selected = discovered.find(model => model.id === this.draft.model_id);
        if (selected) this.draft.capabilities = selected.capabilities;
        this.renderThinking();
      } catch {
        if (sequence === this.catalogSequence && key === this.catalogKey()) this.catalogError = true;
      } finally {
        if (sequence === this.catalogSequence && key === this.catalogKey()) {
          this.discovering = false; this.renderSuggestions(); this.update();
        }
      }
    }
    async request(url, body) {
      const response = await this.options.api(url, body === undefined ? undefined : {method:"POST", body});
      if (!response.ok) { const error = new Error("request-failed"); error.status = response.status; throw error; }
      return response.json();
    }
    show() { this.localize(); if (!this.dirty && !this.loading && !this.busy) this.load(); }
    async reload() {
      if (this.busy || this.loading || !this.canDiscard()) return;
      await this.load(true);
    }
    async load(refresh = false) {
      if (this.busy || this.loading) return;
      const sequence = ++this.sequence; ++this.catalogSequence; this.discovering = false;
      this.loading = true; this.update();
      this.showNotice("正在读取默认配置与已保存的服务商…", "Loading the default and saved providers…");
      let loaded = false;
      try {
        const [saved, providers] = await Promise.all([this.request("/api/image-generation").then(config), this.request("/api/providers").then(metadata)]);
        if (sequence !== this.sequence) return;
        // Commit together, only after both reads succeed. No failure can erase a draft.
        this.saved = saved; this.draft = {...saved}; this.providers = providers;
        if (refresh) this.catalogs.clear();
        this.conflict = false; this.protocolExplicit = false; this.query = ""; this.search.value = ""; this.limit = 24; this.catalogError = false;
        this.syncFields(); loaded = true;
        if (saved.provider_id && !providers.some(p => p.id === saved.provider_id)) this.showNotice("已保存的服务商不可用；请选择其他服务商，或停用默认图像生成。", "The saved provider is unavailable. Choose another provider or disable image generation.", "error");
        else this.showNotice("", "");
      } catch {
        if (sequence === this.sequence) this.showNotice("加载失败，原配置与草稿未变。请重新加载。", "Loading failed. Your configuration and draft are unchanged. Try Reload.", "error");
      } finally { if (sequence === this.sequence) { this.loading = false; this.update(); } }
      if (loaded && sequence === this.sequence) await this.fetchCatalog();
    }
    async save(disable = false) {
      if (this.busy || this.loading || !this.saved || this.conflict) return;
      const draft = {provider_id:this.draft.provider_id, model_id:this.draft.model_id, protocol:this.draft.protocol, thinking_level:this.draft.thinking_level, revision:this.saved.revision};
      if (disable) {
        if (!this.saved.provider_id || !confirm(this.text("停用默认图像生成？已生成的图片会保留。", "Disable default image generation? Existing images are kept."))) return;
        draft.provider_id = ""; draft.model_id = ""; draft.thinking_level = "";
      } else if (!draft.provider_id || !draft.model_id || !this.providers.some(p => p.id === draft.provider_id)) return;
      ++this.catalogSequence; this.discovering = false; this.renderSuggestions();
      this.busy = true; this.update(); this.showNotice("正在保存配置，不会生成图片…", "Saving configuration only; no image is being generated…");
      try {
        const saved = config(await this.request("/api/image-generation", draft));
        this.saved = saved; this.draft = {...saved}; this.syncFields();
        this.showNotice(disable ? "已停用；已生成图片仍可查看与下载。" : "已保存默认配置。未执行图像生成。", disable ? "Disabled. Existing images remain available to view and download." : "Default saved. No image generation was performed.", "success");
      } catch (error) {
        if (error.status === 409) {
          this.conflict = true;
          this.showNotice("配置已被其他窗口修改，本次未保存。草稿保留；请重新加载最新配置后再编辑。不会自动重试。", "Another window changed this configuration; nothing was saved. Your draft is kept. Reload the latest configuration before editing again. No automatic retry.", "error");
        } else this.showNotice("保存失败，草稿保留。请检查连接或服务商配置；如提交结果不确定，可重新加载确认。", "Save failed; your draft is kept. Check the connection or provider configuration. Reload to verify if the submission outcome is uncertain.", "error");
      } finally { this.busy = false; this.update(); }
    }
    canDiscard() {
      return !this.busy && (!this.dirty || confirm(this.text("放弃尚未保存的图像生成配置？", "Discard unsaved image generation changes?")));
    }
    hide() {
      ++this.sequence; ++this.catalogSequence; this.loading = false; this.discovering = false; this.catalogError = false;
      if (this.saved) this.draft = {...this.saved};
      this.protocolExplicit = false; this.query = ""; this.search.value = "";
      this.showNotice("", ""); this.syncFields();
    }
  }
  // Electron denies arbitrary new windows; view originals in an accessible dialog.
  ImageGeneration.openImage = (image, english) => {
    if (!/^\/api\/tasks\/[A-Za-z0-9_-]{1,128}\/images\/image_[a-f0-9]{32}$/.test(image?.url || "")) return;
    document.querySelector(".imagegen-original-dialog")?.close();
    const opener = document.activeElement, dialog = node("dialog", "imagegen-original-dialog");
    const heading = node("header"), title = node("h3", "", image.model_id), close = node("button", "grok-btn", english ? "Close" : "关闭");
    const original = node("img"); original.alt = english ? "Generated image, original" : "生成的图片原图"; original.src = image.url;
    dialog.setAttribute("aria-label", english ? "Original generated image" : "生成图片原图"); close.type = "button"; close.autofocus = true;
    close.addEventListener("click", () => dialog.close());
    dialog.addEventListener("click", event => { if (event.target === dialog) dialog.close(); });
    dialog.addEventListener("keydown", event => event.stopPropagation());
    dialog.addEventListener("close", () => { dialog.remove(); if (opener?.isConnected) opener.focus(); }, {once:true});
    heading.append(title, close); dialog.append(heading, original); document.body.appendChild(dialog); dialog.showModal();
  };
  window.BotsTeamImageGeneration = ImageGeneration;
})();
