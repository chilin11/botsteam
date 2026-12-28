// Settings → Models & roles: the role editor. Owns which role is being edited, its
// unsaved-draft baseline and the saving lock. The roster itself (employees, providers,
// model metadata) stays with app.js and is read through the injected getters.
(function () {
  "use strict";
  const CAPABILITIES = ["files", "shell", "browser", "computer", "review", "planning"];
  const ALL_THINKING = ["off", "minimal", "low", "medium", "high", "xhigh", "max"];
  const FOCUS_MAX_BYTES = 480;
  const compactPresets = {"compact-early":60, "compact-default":75, "compact-late":90};
  const el = id => document.getElementById(id);

  class Roles {
    // options: api(url, init), language(), translate(key), employees(), setEmployees(list), reloadEmployees(),
    // providers(), models(), leader(), employeeName(employee), roleName(role), avatar(container, employee, size),
    // resolveModel(providerID, modelID), formatTokens(n), onModelsChanged()
    constructor(options) {
      this.o = options;
      this.editingID = null; // null is the unsaved "new role" draft
      this.baseline = ""; this.newDraft = false; this.saving = false;
      this.disabledControls = new Map();
    }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    levelName(level) { return { principal: this.o.translate("levelPrincipal"), senior: this.o.translate("levelSenior"), mid: this.o.translate("levelMid"), junior: this.o.translate("levelJunior") }[level] || level; }
    isLeader(employee) { return employee.id === "bot_leader" || /^(leader|coordinator)$/i.test(employee.role?.trim()); }
    capName(key) { return CAPABILITIES.includes(key) ? this.o.translate(`cap${key[0].toUpperCase()}${key.slice(1)}`) : key; }
    dutyAndLevel(role, level) {
      return `${this.o.translate("cfgRole")}: ${this.o.roleName(role)} · ${this.o.translate("cfgLevel")}: ${this.levelName(level || "senior")}`;
    }

    init() {
      el("btn-save-bot-cfg").addEventListener("click", () => this.save());
      el("btn-add-new-bot").addEventListener("click", () => this.select(null));
      el("btn-duplicate-bot")?.addEventListener("click", () => this.duplicate());
      el("btn-delete-bot")?.addEventListener("click", () => this.remove());
      el("cfg-name").addEventListener("input", () => { this.nameSource = null; }); // explicit rename, even to the translated spelling
      el("cfg-instructions").addEventListener("input", () => { if (this.instructionSource) this.showInstructions(null); }); // even retyping the displayed translation is an edit
      el("cfg-dispatch-focus").addEventListener("input", () => this.updateFocusBytes());
      el("cfg-provider").addEventListener("change", () => this.changeProvider());
      // Draft fields of THIS Bot: saved with the role, never a write to another Bot.
      el("cfg-fallback-fast").addEventListener("click", () => {
        if (this.saving || !this.fallbackFastCapability().supported) return;
        this.fallbackFast = !this.fallbackFast;
        this.renderFallbackFast(); this.draftChanged();
      });
      el("cfg-fallback-model").addEventListener("change", () => {
        if (!this.fallbackFastCapability().supported) this.fallbackFast = false;
        this.fallbackThinking = this.fallbackThinkingFor(this.fallbackPair());
        this.renderFallbackFast(); this.renderFallbackThinking();
      });
      el("cfg-fallback-thinking").addEventListener("change", () => { this.fallbackThinking = el("cfg-fallback-thinking").value; });
      el("role-model-search").addEventListener("input", () => this.renderModelPicker());
      for (const event of ["input", "change"]) el("pane-bots").addEventListener(event, () => this.draftChanged());
      const updateAvatar = () => this.o.avatar(el("avatar-preview"), { role: this.currentRole() }, 52);
      el("cfg-role-preset").addEventListener("change", () => { el("cfg-role").hidden = el("cfg-role-preset").value !== "custom"; updateAvatar(); });
      el("cfg-role").addEventListener("input", updateAvatar);
      el("btn-sync-leader-model").addEventListener("click", () => {
        const leader = this.o.leader();
        if (this.saving || !leader) return;
        el("cfg-model").value = leader.model_id || "";
        this.renderProviders(leader.provider_id || "");
        this.modelDraftChanged();
      });
      el("cfg-model").addEventListener("input", () => { this.renderModelPicker(); this.updateModelContextTip(); this.renderFallback(); });
      el("cfg-model").addEventListener("change", () => this.modelDraftChanged());
      el("cfg-compact-threshold").addEventListener("input", () => this.renderCompaction());
      el("cfg-auto-compact").addEventListener("change", () => this.renderCompaction());
      for (const [id, percent] of Object.entries(compactPresets)) {
        el(id).addEventListener("click", () => {
          if (this.saving || !el("cfg-auto-compact").checked) return;
          el("cfg-compact-threshold").value = String(percent);
          this.renderCompaction(); this.draftChanged();
        });
      }
      this.templates = window.BotsTeamTemplates?.init(this);
    }

    // --- Draft state -------------------------------------------------------------------
    capabilities() { return Array.from(document.querySelectorAll("#role-capabilities-chips input:checked"), input => input.value); }
    // Dirty checking and writes use the stored name until the display-name input is edited.
    rawName() {
      const input = el("cfg-name").value;
      return this.nameSource && input === this.shownName ? this.nameSource.name : input;
    }
    untouchedInstructionSource() { return el("cfg-instructions").value === this.shownInstructions ? this.instructionSource : null; }
    rawInstructions() { return this.untouchedInstructionSource()?.instructions ?? el("cfg-instructions").value; }
    formValues() {
      const value = id => el(id).value.trim();
      return {
        enabled: el("cfg-enabled").checked,
        name: this.rawName(), role: this.currentRole(), task_level: el("cfg-level").value || "mid", avatar: value("cfg-avatar-input") || "🤖",
        provider_id: value("cfg-provider"), model_id: value("cfg-model"), thinking_level: el("cfg-thinking").value, instructions: this.rawInstructions(),
        dispatch_focus: el("cfg-dispatch-focus").value,
        fallback_provider_id: this.fallbackPair()?.provider_id || "", fallback_model_id: this.fallbackPair()?.model_id || "",
        fallback_fast_mode: !!this.fallbackPair() && !!this.fallbackFast,
        // Only sent to computers that report the field; "" is the fallback model's own default.
        ...(this.fallbackThinkingSupported ? { fallback_thinking_level: this.fallbackPair() ? this.fallbackThinking || "" : "" } : {}),
        auto_compact: el("cfg-auto-compact").checked, compact_threshold: parseInt(el("cfg-compact-threshold").value, 10) || 75,
        tool_capabilities: this.capabilities()
      };
    }
    snapshot() { return JSON.stringify(this.formValues()); }
    hasChanges() { return this.newDraft || !!this.baseline && this.baseline !== this.snapshot(); }
    canDiscard() { return !this.saving && (!this.hasChanges() || confirm(this.text("放弃尚未保存的角色修改？", "Discard unsaved role changes?"))); }
    // The settings dialog closed after the user agreed to discard.
    discard() { this.baseline = ""; this.newDraft = false; }
    draftChanged() {
      const dirty = this.hasChanges();
      this.renderHeading();
      document.querySelector("#pane-bots .settings-save-bar")?.classList.toggle("is-dirty", dirty);
      if (!this.saving && dirty) this.feedback("", ""); // the bar itself shows the unsaved state
    }
    markLoaded(isNew = false) {
      this.newDraft = isNew;
      this.baseline = this.snapshot();
      this.feedback("", "");
      this.draftChanged();
    }
    setBusy(busy) {
      this.saving = busy;
      const pane = el("pane-bots");
      pane.setAttribute("aria-busy", String(busy));
      if (busy) pane.querySelectorAll("input, select, textarea, button").forEach(node => { this.disabledControls.set(node, node.disabled); node.disabled = true; });
      else { this.disabledControls.forEach((disabled, node) => { node.disabled = disabled; }); this.disabledControls.clear(); }
      window.BotsTeamChoices?.refreshAll();
      this.renderCards();
      // Controls rebuilt while busy (model options, capability chips) were never captured above.
      if (!busy) {
        this.renderCompaction();
        this.renderModelPicker();
        this.renderFallbackFast();
        document.querySelectorAll("#role-capabilities-chips input").forEach(input => { input.disabled = false; });
      }
    }

    // --- Role list ---------------------------------------------------------------------
    select(id) {
      if (id && id === this.editingID) return !this.saving;
      if (!this.canDiscard()) return false;
      this.load(id);
      return true;
    }
    // Open the editor on a role (Settings opened from the sidebar or a composer chip).
    open(id) {
      const employees = this.o.employees();
      if (id && employees.some(employee => employee.id === id)) this.editingID = id;
      if (employees.length > 0 && !this.editingID) this.editingID = employees[0].id;
      this.load(this.editingID);
    }
    // Bots saved with a model but switched off (the old per-role enable step).
    pausedWithModel() { return this.o.employees().filter(employee => window.BotsTeamTargets.hasModel(employee) && !window.BotsTeamTargets.available(employee)); }
    renderEnableAll() {
      const heading = document.querySelector("#pane-bots .roles-list-heading");
      if (!heading) return;
      let button = el("btn-enable-configured-bots");
      const count = this.pausedWithModel().length;
      if (!count) { button?.remove(); return; }
      if (!button) {
        button = document.createElement("button"); button.type = "button"; button.id = "btn-enable-configured-bots"; button.className = "text-btn roles-enable-all";
        button.addEventListener("click", () => this.enableConfigured());
        heading.after(button);
      }
      button.disabled = this.saving;
      button.textContent = this.text(`启用 ${count} 个已配模型的成员`, `Enable ${count} Bot${count > 1 ? "s" : ""} with a model`);
    }
    async enableConfigured() {
      if (this.saving || !this.canDiscard()) return;
      const targets = this.pausedWithModel();
      if (!targets.length) return;
      this.setBusy(true);
      const failed = [];
      try {
        for (const employee of targets) {
          try {
            const response = await this.o.api(`/api/employees/${encodeURIComponent(employee.id)}`, { method: "POST", body: { enabled: true } });
            if (!response.ok) failed.push(this.o.employeeName(employee));
          } catch { failed.push(this.o.employeeName(employee)); }
        }
        await this.o.reloadEmployees();
      } finally { this.setBusy(false); }
      this.baseline = ""; this.load(this.editingID);
      if (failed.length) this.feedback(`部分成员未启用：${failed.join("、")}`, `Some Bots were not enabled: ${failed.join(", ")}`);
      else this.feedback("已启用所有已配模型的成员。", "Enabled every Bot that has a model.");
    }
    renderCards() {
      const list = el("roles-cards-list");
      if (!list) return;
      this.renderEnableAll();
      list.replaceChildren();
      const english = this.o.language() === "en";
      for (const employee of this.o.employees()) {
        const card = document.createElement("button");
        card.type = "button"; card.disabled = this.saving;
        card.className = "role-nav-card" + (employee.id === this.editingID ? " active" : "");
        card.dataset.employeeId = employee.id;
        card.setAttribute("aria-pressed", String(employee.id === this.editingID));
        const avatar = document.createElement("div");
        avatar.className = "avatar-preview-box";
        this.o.avatar(avatar, employee, 26);
        const tools = document.createElement("div"); tools.className = "role-nav-card-sub";
        const caps = Array.isArray(employee.tool_capabilities) ? employee.tool_capabilities : CAPABILITIES;
        const native = employee.provider_id === "antigravity-acp";
        tools.textContent = native ? this.text("Antigravity 原生工具", "Native Antigravity tools") : this.text(`已选工具与能力：${caps.length}/${CAPABILITIES.length}`, `Tools & capabilities: ${caps.length}/${CAPABILITIES.length}`);
        const level = document.createElement("div"); level.className = "role-nav-card-sub";
        level.textContent = `${this.o.translate("cfgLevel")}: ${this.levelName(employee.task_level || "senior")}`;
        const info = document.createElement("div"), name = document.createElement("div"), sub = document.createElement("div"), model = document.createElement("div");
        info.className = "role-nav-card-info"; name.className = "role-nav-card-name"; sub.className = "role-nav-card-sub"; model.className = "role-nav-card-model";
        name.textContent = this.o.employeeName(employee);
        sub.textContent = `${this.text("职责", "Duty")}: ${this.o.roleName(employee.role)}`;
        const thinking = employee.thinking_level && window.BotsTeamModelCapabilities ? window.BotsTeamModelCapabilities.label(employee.thinking_level, english) : "";
        // A configured model means enabled; only an explicit opt-out is called out.
        const configured = window.BotsTeamTargets.hasModel(employee), paused = configured && !window.BotsTeamTargets.available(employee);
        model.textContent = configured ? [paused ? this.text("已停用", "Disabled") : "", employee.model_id, thinking].filter(Boolean).join(" · ") : this.text("未选模型 · 未启用", "No model · not enabled");
        card.classList.toggle("is-inactive", !configured || paused);
        const details = native ? this.text("本机原生工具权限由 Antigravity 管理", "Antigravity manages permissions for its native local tools") : (caps.map(key => this.capName(key)).join(", ") || this.text("无", "None"));
        card.title = `${name.textContent}\n${this.dutyAndLevel(employee.role, employee.task_level)}\n${tools.textContent} · ${details}\n${employee.provider_id ? `${employee.provider_id} / ` : ""}${model.textContent}`;
        card.setAttribute("aria-label", card.title);
        info.append(name, sub, level, tools, model);
        card.append(avatar, info);
        card.addEventListener("click", () => this.select(employee.id));
        list.appendChild(card);
      }
    }
    // The roster changed (or the language): keep an unsaved draft, otherwise follow the roster.
    renderList(refreshForm = true) {
      const employees = this.o.employees(), preserveDraft = this.saving || this.hasChanges();
      if (employees.length > 0 && !preserveDraft && (!this.editingID || !employees.some(employee => employee.id === this.editingID))) this.editingID = employees[0].id;
      this.renderCards();
      if (refreshForm && this.editingID && !preserveDraft) this.load(this.editingID);
    }
    localize() {
      this.renderList(false);
      if (this.baseline) {
        const input = el("cfg-name");
        if (this.nameSource && input.value === this.shownName) input.value = this.shownName = this.o.employeeName(this.nameSource);
        this.showInstructions(this.untouchedInstructionSource());
        for (const chip of el("role-capabilities-chips").children) chip.children[1].textContent = this.capName(chip.children[0].value);
        this.renderProviders();
        this.renderFallback();
        this.renderHeading();
        this.renderModelPicker();
      }
      this.updateModelContextTip();
      if (this.feedbackPair) this.feedback(...this.feedbackPair);
      this.templates?.localize();
    }

    // --- Form --------------------------------------------------------------------------
    // The picker is UI only: custom duties use their literal text, not a new role ID.
    currentRole() {
      const preset = el("cfg-role-preset").value;
      return preset === "custom" ? el("cfg-role").value : preset;
    }
    setRole(role) {
      const preset = el("cfg-role-preset"), input = el("cfg-role");
      const builtIn = role !== "custom" && Array.from(preset.options || []).some(option => option.value === role);
      preset.value = builtIn ? role : "custom";
      input.value = builtIn ? "" : role || "";
      input.hidden = builtIn;
    }
    editingLeader() { return this.isLeader({id: this.editingID, role: this.currentRole().trim()}); }
    // Backup model of THIS Bot (never another Bot), grouped by provider like the primary picker.
    fallbackValue(provider, model) { return provider && model ? JSON.stringify([provider, model]) : ""; }
    fallbackPair(value = el("cfg-fallback-model").value) {
      try { const [provider_id, model_id] = JSON.parse(value || "[]"); return provider_id && model_id ? { provider_id, model_id } : null; } catch { return null; }
    }
    renderFallback(selected = el("cfg-fallback-model").value) {
      const select = el("cfg-fallback-model"), primary = this.fallbackValue(el("cfg-provider").value, el("cfg-model").value.trim());
      const option = (value, label) => { const node = document.createElement("option"); node.value = value; node.textContent = label; return node; };
      select.replaceChildren(option("", this.text("关闭", "Off")));
      const providers = new Set([...this.o.providers().map(item => item.id), ...this.o.models().map(item => item.provider)].filter(Boolean));
      let listed = !selected;
      for (const provider of providers) {
        if (provider === "antigravity-acp" && this.editingLeader()) continue; // ACP coordination requires an explicit primary model.
        const models = this.providerModels(provider).filter(model => this.fallbackValue(provider, model.id) !== primary);
        if (!models.length) continue;
        const group = document.createElement("optgroup"); group.label = provider;
        for (const model of models) {
          const value = this.fallbackValue(provider, model.id); listed ||= value === selected;
          group.appendChild(option(value, model.name && model.name !== model.id ? `${model.name} · ${model.id}` : model.id));
        }
        select.appendChild(group);
      }
      const saved = this.fallbackPair(selected);
      // A saved model that is no longer listed stays visible; it is never dropped silently.
      if (!listed && saved && selected !== primary) select.appendChild(option(selected, `${saved.provider_id} / ${saved.model_id}${this.text(" · 未列出", " · unlisted")}`));
      select.value = selected === primary ? "" : selected;
      if (select.selectedIndex === -1) select.value = "";
      this.renderFallbackFast();
      this.renderFallbackThinking();
    }
    fallbackModel(pair = this.fallbackPair()) { return pair ? this.o.resolveModel(pair.provider_id, pair.model_id) : undefined; }
    // Back on the saved fallback model: its saved level ("" included). Another model: that model's OWN default,
    // never the primary model's level. An unlisted model leaves the default to the computer.
    fallbackThinkingFor(pair) {
      if (!pair) return "";
      if (this.savedFallback && this.fallbackValue(pair.provider_id, pair.model_id) === this.savedFallback.value) return this.savedFallback.thinking;
      const model = this.fallbackModel(pair);
      return model ? this.defaultThinking(model) : "";
    }
    renderFallbackThinking() {
      const select = el("cfg-fallback-thinking"), pair = this.fallbackPair(), capabilities = window.BotsTeamModelCapabilities, english = this.o.language() === "en";
      select.hidden = !this.fallbackThinkingSupported || !pair;
      select.replaceChildren();
      if (select.hidden) return;
      const option = (value, text, disabled = false) => { const node = document.createElement("option"); node.value = value; node.textContent = text; node.disabled = disabled; return node; };
      const label = level => capabilities ? capabilities.label(level, english) : level;
      const model = this.fallbackModel(pair), supported = this.thinkingLevels(model), current = this.fallbackThinking || "";
      const atSaved = this.savedFallback?.thinking === "" && this.fallbackValue(pair.provider_id, pair.model_id) === this.savedFallback.value;
      // A saved "" (older records) stays selectable as itself, showing which level it resolves to.
      if (current === "" || atSaved) {
        const level = model ? label(this.defaultThinking(model, supported)) : "";
        select.appendChild(option("", level ? this.text(`模型默认（${level}）`, `Model default (${level})`) : this.text("模型默认", "Model default")));
      }
      for (const level of supported) select.appendChild(option(level, label(level)));
      if (current && !supported.includes(current)) select.appendChild(option(current, `${label(current)} · ${this.text("不在此模型支持列表中", "not supported by this model")}`, true));
      select.value = current;
    }
    fallbackFastCapability() {
      const pair = this.fallbackPair(), fast = this.o.botFast?.();
      return pair && fast ? fast.capability(pair) : { isGPT: false, supported: false };
    }
    renderFallbackFast() {
      const button = el("cfg-fallback-fast"), cap = this.fallbackFastCapability(), on = !!this.fallbackFast && cap.supported;
      const mode = on ? this.text("已开启", "On") : this.text("已关闭", "Off");
      button.hidden = !cap.isGPT; button.disabled = this.saving || !cap.supported;
      button.dataset.state = on ? "on" : "off";
      button.setAttribute("aria-pressed", String(on)); button.setAttribute("aria-busy", "false");
      button.setAttribute("aria-label", this.text(`备用模型的 GPT 快速模式：${mode}`, `Fallback model GPT Fast mode: ${mode}`));
      button.title = cap.supported
        ? this.text(`备用模型 GPT 快速模式：${mode}。只在此 Bot 切换到备用模型时生效，随角色一起保存；可能额外消耗额度。`, `Fallback model GPT Fast mode: ${mode}. Applies only when this Bot switches to its fallback model; saved with the role. May use more quota.`)
        : this.text("仅 OpenAI Responses 或 Codex 订阅协议上的 GPT 模型支持快速模式。", "Fast mode is only available for GPT models on OpenAI Responses or Codex subscription.");
    }
    updateFocusBytes() {
      const input = el("cfg-dispatch-focus"), size = new TextEncoder().encode(input.value).length;
      el("cfg-dispatch-bytes").textContent = `${size} / ${FOCUS_MAX_BYTES} B`;
      input.setAttribute("aria-invalid", String(size > FOCUS_MAX_BYTES));
      return size;
    }
    renderCapabilities(value) {
      const container = el("role-capabilities-chips");
      if (!container) return;
      const selected = new Set(Array.isArray(value) ? value : CAPABILITIES);
      container.replaceChildren();
      for (const key of CAPABILITIES) {
        const chip = document.createElement("label"), input = document.createElement("input"), label = document.createElement("span");
        chip.className = "role-cap-chip";
        input.type = "checkbox"; input.value = key; input.checked = selected.has(key); input.disabled = this.saving;
        label.textContent = this.capName(key);
        input.addEventListener("change", () => this.draftChanged());
        chip.append(input, label); container.appendChild(chip);
      }
    }
    // A null source means the textarea belongs to the user: never rewrite it on a language switch.
    showInstructions(source) {
      this.instructionSource = source;
      const copy = window.BotsTeamLocalize?.presetCopy(source, this.o.language());
      if (source) {
        const input = el("cfg-instructions"), text = copy?.instructions ?? source.instructions ?? "";
        if (input.value !== text) input.value = text;
        this.shownInstructions = input.value; // textarea normalizes line endings; preserve the original for writes
      }
      const summary = el("role-preset-summary"), hint = el("role-preset-instructions-hint");
      summary.textContent = copy?.summary || ""; summary.hidden = !copy;
      hint.textContent = copy ? this.o.translate("presetInstructionsHint") : ""; hint.hidden = !copy;
    }
    // Fill every field from a role-shaped object (a saved role, or the defaults for a new one).
    fill(role, thinkingFallback = "off") {
      this.nameSource = role.id ? role : null;
      el("cfg-name").value = this.shownName = role.id ? this.o.employeeName(role) : role.name;
      this.setRole(role.role);
      el("cfg-level").value = role.task_level || "senior";
      el("cfg-avatar-input").value = role.avatar || "🤖";
      this.o.avatar(el("avatar-preview"), role, 52);
      this.renderProviders(role.provider_id || "");
      el("cfg-model").value = role.model_id || "";
      el("cfg-enabled").checked = window.BotsTeamTargets.available(role);
      this.syncEnabledControl();
      // An explicitly disabled Bot with a model: show the switch instead of hiding why.
      const advanced = el("role-advanced");
      if (advanced && window.BotsTeamTargets.hasModel(role) && !el("cfg-enabled").checked) advanced.open = true;
      this.thinkingModelKey = this.modelKey(); this.needsThinkingChoice = false;
      el("cfg-auto-compact").checked = role.auto_compact !== false;
      el("cfg-compact-threshold").value = role.compact_threshold || 75;
      this.updateModelContextTip(false, role.thinking_level || thinkingFallback);
      this.showInstructions(role);
      el("cfg-dispatch-focus").value = role.dispatch_focus ?? "";
      this.fallbackFast = !!role.fallback_fast_mode;
      // Older computers omit fallback_thinking_level; the field is always a string when supported.
      this.fallbackThinkingSupported = typeof role.fallback_thinking_level === "string" || this.o.employees().some(employee => typeof employee.fallback_thinking_level === "string");
      this.fallbackThinking = typeof role.fallback_thinking_level === "string" ? role.fallback_thinking_level : "";
      this.savedFallback = { value: this.fallbackValue(role.fallback_provider_id, role.fallback_model_id), thinking: this.fallbackThinking };
      this.renderFallback(this.fallbackValue(role.fallback_provider_id, role.fallback_model_id));
      this.updateFocusBytes();
      this.renderCapabilities(role.tool_capabilities);
    }
    renderHeading() {
      this.renderFallbackFast();
      const source = this.o.leader(), sync = el("btn-sync-leader-model");
      sync.hidden = !source || source.id === this.editingID;
      if (!sync.hidden) {
        const name = this.o.employeeName(source);
        sync.textContent = this.text(`使用「${name}」的模型`, `Use model from ${name}`);
      }
      const name = el("cfg-name").value || this.text("新成员", "New member");
      el("role-display-heading").textContent = name;
      el("role-editing-label").textContent = name;
      const badge = this.dutyAndLevel(this.currentRole(), el("cfg-level").value);
      el("role-display-badge").textContent = (this.newDraft ? this.text("未保存的草稿 · ", "Unsaved draft · ") : "") + badge;
    }
    highlight(id) {
      for (const card of el("roles-cards-list")?.children || []) {
        const active = !!id && card.dataset.employeeId === id;
        card.classList.toggle("active", active); card.setAttribute("aria-pressed", String(active));
      }
    }
    load(id) {
      el("role-model-search").value = "";
      el("role-model-picker").open = false;
      const remove = el("btn-delete-bot");
      if (!id) {
        this.editingID = null;
        const leader = this.o.leader(), name = "";
        if (remove) remove.style.display = "none";
        this.fill({ name, role: "backend", task_level: "mid", provider_id: leader?.provider_id || this.o.providers()[0]?.id || "", model_id: leader?.model_id || "", thinking_level: leader?.thinking_level, tool_capabilities: null });
        this.refreshModels();
        this.markLoaded(true);
        this.highlight(null);
        return;
      }
      const employee = this.o.employees().find(item => item.id === id);
      if (!employee) return;
      this.editingID = id;
      if (remove) remove.style.display = this.isLeader(employee) ? "none" : "inline-flex";
      this.fill(employee);
      this.refreshModels();
      this.markLoaded();
      this.highlight(employee.id);
    }
    duplicate() {
      if (!this.canDiscard()) return;
      const source = this.editingID ? this.o.employees().find(employee => employee.id === this.editingID) : null;
      this.load(null);
      if (source) this.fill({ ...source, id: undefined, name: `${this.o.employeeName(source)} (${this.text("副本", "Copy")})` });
      this.refreshModels(); this.markLoaded(true);
    }

    // --- Provider, model and thinking level --------------------------------------------
    renderProviders(selected) {
      const select = el("cfg-provider"), previous = selected ?? select.value, providers = this.o.providers();
      const ids = new Set(["", ...providers.map(provider => provider.id)]);
      this.o.employees().forEach(employee => { if (employee.provider_id) ids.add(employee.provider_id); });
      if (previous) ids.add(previous);
      select.replaceChildren();
      for (const id of ids) {
        const option = document.createElement("option");
        option.value = id; option.textContent = id || this.text("未选服务商", "No provider");
        select.appendChild(option);
      }
      select.value = previous;
      window.BotsTeamChoices?.refresh("cfg-provider");
    }
    providerModels(provider = el("cfg-provider").value) {
      const all = this.o.models().filter(model => model.provider === provider);
      for (const model of this.o.providers().find(item => item.id === provider)?.models || []) {
        const index = all.findIndex(item => item.id === model.id);
        if (index < 0) all.push({ ...model, provider }); else all[index] = { ...all[index], ...model };
      }
      return all;
    }
    selectedModel() { return this.o.resolveModel(el("cfg-provider").value, el("cfg-model").value.trim()); }
    // Same order as the server: a supported model default, medium, the first level that is not off, then off.
    defaultThinking(model, supported = this.thinkingLevels(model)) {
      return [model?.botsteam?.thinkingLevel, model?.defaultThinkingLevel, "medium"].find(level => level && supported.includes(level)) || supported.find(level => level !== "off") || "off";
    }
    thinkingLevels(model) {
      if (model?.supportedThinkingLevels) return model.supportedThinkingLevels;
      if (model && window.BotsTeamModelCapabilities) return window.BotsTeamModelCapabilities.supported(model);
      return ALL_THINKING;
    }
    renderModelPicker() {
      const list = el("role-model-options"), selected = el("cfg-model").value.trim();
      const provider = el("cfg-provider").value, all = this.providerModels();
      const model = all.find(item => item.id === selected), summary = el("role-model-selected");
      summary.textContent = selected
        ? `${model?.name && model.name !== selected ? model.name + " · " : ""}${selected}${model ? "" : this.text(" · 手动 / 未列出", " · manual / unlisted")}`
        : this.text(`浏览模型 · ${provider || "未选服务商"}`, `Browse models · ${provider || "No provider"}`);
      const query = el("role-model-search").value.trim().toLowerCase();
      const filtered = all.filter(item => `${item.name || ""} ${item.id}`.toLowerCase().includes(query));
      list.replaceChildren();
      for (const item of filtered) {
        const button = document.createElement("button"), name = document.createElement("span"), id = document.createElement("small");
        button.type = "button"; button.className = "role-model-option"; button.disabled = this.saving;
        button.setAttribute("aria-pressed", String(item.id === selected));
        name.textContent = item.name || item.id; id.textContent = item.id;
        button.append(name, id);
        const effective = window.BotsTeamModelCapabilities?.effective(item) || item;
        const facts = [];
        if (effective.contextWindow) facts.push(`${this.o.formatTokens(effective.contextWindow)} ${this.text("上下文", "context")}`);
        if (effective.maxTokens) facts.push(`${this.o.formatTokens(effective.maxTokens)} ${this.text("输出", "output")}`);
        if ((item.input || item.botsteam?.capacityDefaults?.input)?.includes("image")) facts.push(this.text("图像输入", "Image input"));
        if (facts.length) {
          const meta = document.createElement("small"); meta.textContent = facts.join(" · "); button.appendChild(meta);
        }
        button.addEventListener("click", () => {
          if (this.saving) return;
          el("cfg-model").value = item.id;
          el("role-model-picker").open = false;
          this.modelDraftChanged(); summary.focus();
        });
        list.appendChild(button);
      }
      if (!filtered.length) {
        const empty = document.createElement("p"); empty.className = "settings-empty";
        empty.textContent = this.text("无匹配的已启用模型。可在下方手动输入 ID，或配置此服务商。", "No matching enabled models. Enter an exact model ID below, or configure this provider.");
        list.appendChild(empty);
      }
    }
    changeProvider() {
      // Keep only a model actually listed by the new provider. Manual IDs must
      // be explicitly entered again; never mutate another role's configuration.
      const input = el("cfg-model");
      if (!this.providerModels().some(model => model.id === input.value.trim())) input.value = "";
      el("role-model-search").value = "";
      this.modelDraftChanged();
    }
    modelKey() { return JSON.stringify([el("cfg-provider").value, el("cfg-model").value.trim()]); }
    draftHasModel() { return window.BotsTeamTargets.hasModel({ provider_id: el("cfg-provider").value, model_id: el("cfg-model").value }); }
    // Without a model the switch cannot be on; with one it is the only way to opt out.
    syncEnabledControl() {
      const input = el("cfg-enabled"), ready = this.draftHasModel();
      if (!ready) input.checked = false;
      input.disabled = this.saving || !ready;
    }
    modelDraftChanged() {
      const key = this.modelKey(); let level;
      if (key !== this.thinkingModelKey) {
        this.thinkingModelKey = key;
        // Choosing (or changing) a model enables the Bot; clearing it turns it off.
        el("cfg-enabled").checked = this.draftHasModel();
        this.syncEnabledControl();
        const model = this.selectedModel(), supported = this.thinkingLevels(model);
        level = window.BotsTeamModelCapabilities?.geminiSelection(el("cfg-model").value, supported);
        this.needsThinkingChoice = level === "";
        // A new model never keeps a level it does not support: it starts at its own default (as on Android).
        if (level === undefined && model && !supported.includes(el("cfg-thinking").value)) level = this.defaultThinking(model, supported);
      }
      this.refreshModels(level); this.draftChanged();
    }
    renderCompaction() {
      const enabled = el("cfg-auto-compact").checked, slider = el("cfg-compact-threshold");
      const percent = Number(slider.value) || 75;
      el("cfg-threshold-group").hidden = !enabled;
      slider.disabled = this.saving || !enabled;
      el("cfg-compact-tip").textContent = enabled ? this.o.translate("cfgAutoCompactTip") : this.text(
        `已关闭。长对话可能达到模型上限；重新开启时沿用 ${percent}%。`,
        `Off. Long chats may reach the model limit. Turning this back on restores ${percent}%.`);
      el("cfg-threshold-val").textContent = `${percent}%`;
      for (const [id, value] of Object.entries(compactPresets)) {
        el(id).disabled = slider.disabled;
        el(id).setAttribute("aria-pressed", String(value === percent));
      }
      const size = this.contextWindow;
      const amount = Math.round(size * percent / 100);
      const estimate = size > 0 ? this.text(
        `约用到 ${this.o.formatTokens(amount)} tokens 时触发，剩余约 ${this.o.formatTokens(size - amount)}。`,
        `At about ${this.o.formatTokens(amount)} tokens used, with ${this.o.formatTokens(size - amount)} left.`)
        : this.text(`按模型实际窗口的 ${percent}% 触发。`, `Triggers at ${percent}% of the model’s actual window.`);
      el("cfg-compact-estimate").textContent = estimate;
      slider.setAttribute("aria-valuetext", `${percent}% · ${estimate}`);
      el("cfg-compact-tradeoff").textContent = percent < 70 ? this.text("更早腾出空间，适合大段代码和长日志，但会更频繁地生成摘要。", "More room for large code blocks and logs, with more frequent summaries.")
        : percent > 80 ? this.text("保留原文更久，但一次较大的工具返回就可能用完剩余空间。", "Keeps original messages longer, but a large tool result may exhaust the remaining space.")
        : this.text("兼顾原文细节和后续空间，适合日常任务。", "Balances original detail and room for follow-up work. Suitable for everyday tasks.");
    }
    updateModelContextTip(applyDefault = false, savedThinking) {
      const english = this.o.language() === "en", capabilities = window.BotsTeamModelCapabilities;
      const tip = el("cfg-model-context-tip"), model = this.selectedModel();
      const select = el("cfg-thinking"), previous = savedThinking ?? (select.value || (this.needsThinkingChoice ? "" : "off"));
      const supported = this.thinkingLevels(model);
      const defaultLevel = capabilities?.defaultThinking(model) || model?.botsteam?.thinkingLevel || model?.defaultThinkingLevel || "";
      const preferred = applyDefault ? (defaultLevel || (supported.includes(previous) ? previous : supported[0])) : previous;
      select.replaceChildren();
      if (preferred === "") {
        const option = document.createElement("option"); option.value = ""; option.disabled = true;
        option.textContent = this.text("请选择推理强度", "Choose a reasoning level"); select.appendChild(option);
      }
      for (const level of supported) {
        const option = document.createElement("option"); option.value = level;
        option.textContent = capabilities ? capabilities.label(level, english) : level;
        select.appendChild(option);
      }
      if (preferred && !supported.includes(preferred)) {
        const option = document.createElement("option"); option.value = preferred; option.disabled = true;
        option.textContent = `${preferred} · ${this.text("不在此模型支持列表中", "not supported by this model")}`; select.appendChild(option);
      }
      select.value = preferred;
      const effective = model && capabilities ? capabilities.effective(model) : model;
      this.contextWindow = Number(effective?.contextWindow) || 0;
      this.renderCompaction();
      const context = effective?.contextWindow ? `${this.o.formatTokens(effective.contextWindow)} tokens` : this.o.translate("unknownWindow");
      const output = effective?.maxTokens ? ` · ${this.text("最大输出", "Max output")} ${this.o.formatTokens(effective.maxTokens)}` : "";
      const source = model && !model.contextWindow ? model.botsteam?.capacityDefaults?.contextWindow ? " · models.dev" : this.text(" · Pi 自定义模型默认", " · Pi custom-model default") : "";
      tip.textContent = `${this.o.translate("contextLabel")} · ${context}${output}${source}`;
      window.BotsTeamChoices?.refresh("cfg-thinking");
    }
    // Provider or model metadata changed: refresh the picker, the thinking levels and dependants.
    refreshModels(thinking) {
      this.renderModelPicker();
      this.renderFallback();
      this.updateModelContextTip(false, thinking);
      window.BotsTeamChoices?.refreshAll();
      this.o.onModelsChanged?.();
    }

    // --- Persistence -------------------------------------------------------------------
    feedback(zh, en) { this.feedbackPair = [zh, en]; el("bot-save-feedback").textContent = this.text(zh, en); }
    async remove() {
      if (this.saving || !this.editingID || !this.canDiscard()) return;
      const employee = this.o.employees().find(item => item.id === this.editingID);
      if (!employee || this.isLeader(employee)) return;
      const name = this.o.employeeName(employee);
      if (!confirm(this.text(`确定删除角色「${name}」？`, `Delete role "${name}"?`))) return;
      const targetID = this.editingID;
      this.setBusy(true);
      try {
        const response = await this.o.api(`/api/employees/${encodeURIComponent(targetID)}`, { method: "DELETE" });
        if (!response.ok) {
          const data = await response.json();
          throw new Error(data.error || `HTTP ${response.status}`);
        }
        this.editingID = this.o.employees().find(item => item.id !== targetID)?.id || null;
        await this.o.reloadEmployees();
        this.load(this.editingID);
      } catch (error) { this.feedback(`删除失败：${error.message}`, `Delete failed: ${error.message}`); }
      finally { this.setBusy(false); }
    }
    async save() {
      if (this.saving) return;
      const targetID = this.editingID, form = this.formValues();
      const original = targetID && this.baseline ? JSON.parse(this.baseline) : {};
      // Existing profiles accept partial updates. Never materialize form defaults
      // (e.g. null = inherited tools) or overwrite unrelated settings from an old draft.
      const payload = Object.fromEntries(Object.entries(form).filter(([key, val]) => JSON.stringify(val) !== JSON.stringify(original[key])));
      const modelChanged = "provider_id" in payload || "model_id" in payload;
      // The level always rides with a model change, so the computer never keeps one the new model rejects.
      if (modelChanged) { payload.thinking_level = form.thinking_level; payload.enabled = form.enabled; } // keep an unconfigured, unchecked Bot off when adding a model
      const fallbackChanged = ["fallback_provider_id", "fallback_model_id", "fallback_fast_mode", "fallback_thinking_level"].some(key => key in payload);
      if (fallbackChanged) Object.assign(payload, { fallback_provider_id: form.fallback_provider_id, fallback_model_id: form.fallback_model_id, fallback_fast_mode: form.fallback_fast_mode && this.fallbackFastCapability().supported },
        "fallback_thinking_level" in form ? { fallback_thinking_level: form.fallback_thinking_level } : {});
      if (!form.name.trim()) { this.feedback("请填写显示名。", "Enter a display name."); return; }
      if ("role" in payload && !form.role.trim()) { this.feedback("请输入自定义职责名称，或选择预设职责。", "Enter a custom responsibility or choose a preset."); el("cfg-role").focus(); return; }
      if ("dispatch_focus" in payload && this.updateFocusBytes() > FOCUS_MAX_BYTES) {
        this.feedback(`派工说明最多 ${FOCUS_MAX_BYTES} 个 UTF-8 字节，请缩短后保存。`, `Shorten the delegation note to ${FOCUS_MAX_BYTES} UTF-8 bytes or fewer before saving.`);
        el("cfg-dispatch-focus").focus(); return;
      }
      if (form.enabled && (modelChanged || payload.enabled) && !window.BotsTeamTargets.hasModel(form)) { this.feedback("请先配置服务商和模型，再启用成员。也可停用后保存。", "Choose a provider and model to enable this member, or save it disabled."); return; }
      // Checked whether or not the Bot is enabled: enabling it later must not start with an unsupported level.
      const model = this.selectedModel(), checkThinking = modelChanged || payload.enabled || "thinking_level" in payload;
      if (checkThinking && (model ? !this.thinkingLevels(model).includes(form.thinking_level) : !form.thinking_level && window.BotsTeamTargets.hasModel(form))) {
        this.feedback("请选择此模型支持的思考等级，或先在服务商中配置模型能力。", "Choose a thinking level supported by this model, or update the model's capabilities first.");
        return;
      }
      const fallbackModel = this.fallbackModel();
      if ("fallback_thinking_level" in payload && payload.fallback_thinking_level && fallbackModel && !this.thinkingLevels(fallbackModel).includes(payload.fallback_thinking_level)) {
        this.feedback("请选择备用模型支持的思考等级。", "Choose a thinking level supported by the fallback model.");
        el("cfg-fallback-thinking").focus(); return;
      }
      this.setBusy(true);
      this.feedback("正在保存…", "Saving…");
      let saved = false;
      try {
        const response = await this.o.api(targetID ? `/api/employees/${encodeURIComponent(targetID)}` : "/api/employees", { method: "POST", body: payload });
        const data = await response.json();
        if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
        if (fallbackChanged && ((data.fallback_provider_id ?? "") !== payload.fallback_provider_id || (data.fallback_model_id ?? "") !== payload.fallback_model_id || !!data.fallback_fast_mode !== payload.fallback_fast_mode
          || "fallback_thinking_level" in payload && data.fallback_thinking_level !== payload.fallback_thinking_level)) throw new Error(this.text("备用模型未获确认，请刷新核对。", "Fallback model not confirmed. Refresh to check."));
        this.editingID = targetID || data.id;
        // Missing copy in the POST view invalidates any old preset metadata in the cached roster.
        const role = { ...payload, ...data, id: this.editingID, preset_copy: data.preset_copy }, employees = this.o.employees();
        this.o.setEmployees(targetID ? employees.map(employee => employee.id === targetID ? { ...employee, ...role } : employee) : [...employees, role]);
        await this.o.reloadEmployees();
        saved = true;
      } catch (error) { this.feedback(`保存失败：${error.message}`, `Save failed: ${error.message}`); }
      finally { this.setBusy(false); }
      if (saved) {
        // Refresh heading/badge/delete action from the saved role (new roles were "Unsaved draft").
        this.load(this.editingID);
        this.feedback("已保存，用于后续任务。", "Saved. Applies to subsequent tasks.");
        this.flash(el("bot-save-feedback"));
      }
    }
    // One-shot confirmation pulse; restarts cleanly on repeated saves.
    flash(node) {
      if (!node) return;
      node.classList.remove("is-flash");
      void node.offsetWidth;
      node.classList.add("is-flash");
    }
  }
  window.BotsTeamRoles = Roles;
})();
