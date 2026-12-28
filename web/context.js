// Main-chat context is a session snapshot, never the sum of billed/turn tokens.
(function () {
  "use strict";
  const count = value => typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : null;
  const tokens = value => value === null ? "—" : value >= 1000000000 ? `${(value / 1000000000).toFixed(1)}B` : value >= 1000000 ? `${(value / 1000000).toFixed(1)}M` : value >= 1000 ? `${(value / 1000).toFixed(1)}K` : String(Math.round(value));
  function usage(stats, configuredWindow, estimate) {
    const current = stats?.contextUsage, observed = count(current?.tokens), used = observed ?? count(estimate);
    const size = count(current?.contextWindow) || count(configuredWindow) || null;
    const percent = used === null ? null : size ? used / size * 100 : count(current?.percent);
    return { used, size, estimated: observed === null && used !== null, percent: percent === null ? null : Math.min(100, Math.max(0, Math.round(percent))) };
  }
  function command(text) {
    const match = /^\/compact(?:\s+([\s\S]*))?$/i.exec(text.trim());
    return match ? { instructions: (match[1] || "").trim() } : null;
  }
  function persistentGoal(text) {
    const match = /^\s*\/(?:persistent|persist|goal)(?:\s+|$)/i.exec(text);
    return match ? text.slice(match[0].length) : null;
  }
  class Context {
    constructor(options) {
      this.options = options; this.snapshots = new Map(); this.versions = new Map(); this.estimates = new Map();
      this.request = 0; this.signature = ""; this.scope = ""; this.busyScope = ""; this.dismissed = "";
      this.el("btn-context-compact").addEventListener("click", () => this.compact());
      const ring = this.el("main-context-ring"), panel = this.el("main-context-popover"), host = this.el("main-context");
      ring.setAttribute("aria-controls", "main-context-popover");
      const reveal = () => panel.classList.toggle("dismissed", false);
      ring.addEventListener("click", () => { ring.focus(); reveal(); });
      ring.addEventListener("focus", reveal);
      ring.addEventListener("pointerenter", reveal);
      host.addEventListener("keydown", event => {
        if (event.isComposing || event.keyCode === 229) return;
        if (event.repeat && (event.key === "Enter" || event.key === " ")) { event.preventDefault(); return; }
        if (event.key === "Escape") {
          event.preventDefault(); event.stopPropagation(); ring.focus(); panel.classList.toggle("dismissed", true);
        } else if (event.target === ring && ["Enter", " ", "ArrowDown"].includes(event.key)) {
          event.preventDefault(); reveal();
          const policy = this.el("btn-context-policy");
          if (!policy.hidden && !policy.disabled) policy.focus();
          else if (!this.el("btn-context-compact").disabled) this.el("btn-context-compact").focus();
        }
      });
      this.el("btn-context-policy").addEventListener("click", () => {
        const { employee } = this.state();
        if (!employee?.id || !this.options.openSettings) return;
        ring.focus({preventScroll:true});
        this.options.openSettings("bots", employee.id);
        const selected = document.querySelector("#bot-config-modal.active .role-nav-card.active");
        if (selected?.dataset.employeeId !== employee.id) return;
        const toggle = this.el("cfg-auto-compact");
        toggle.focus({preventScroll:true});
        (toggle.closest(".role-context") || toggle).scrollIntoView({block:"center"});
      });
      this.el("btn-slash-compact").addEventListener("click", () => this.complete());
    }
    el(id) { return document.getElementById(id); }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    // Read capability contract first (Antigravity /compact takes no retention notes).
    caps(state = this.options.state()) { return window.BotsTeamCapabilities?.of(state.employee) || null; }
    native(state = this.options.state()) { const c = this.caps(state); return c ? c.runtime === "antigravity-acp" : state.employee?.provider_id === "antigravity-acp"; }
    allowsNotes(state = this.options.state()) { const c = this.caps(state); return c ? !!c.compact_retention_notes : !this.native(state); }
    allowsNativeBrowser(state = this.options.state()) { const c = this.caps(state); return c ? !!c.native_browser : this.native(state); }
    compactHint(state) {
      return this.native(state) ? this.text("压缩主会话上下文 · Antigravity 原生压缩", "Compact main-chat context · Antigravity native")
        : this.text("压缩主会话上下文 · 可附保留重点", "Compact main-chat context · optional retention instructions");
    }
    state() {
      const state = this.options.state();
      const roots = state.tasks.filter(task => !task.parent_id && task.assigned_employee_id === state.employee?.id);
      roots.sort((a, b) => String(a.created_at || "").localeCompare(String(b.created_at || "")) || String(a.id).localeCompare(String(b.id)));
      return { ...state, roots, root: roots.at(-1), busy: state.tasks.some(task => ["pending", "running"].includes(task.status)) || state.blocked };
    }
    isBusy() { return this.busyScope === this.scope && !!this.busyScope; }
    // A switch can only act on the latest idle Pi root, never the older snapshot
    // or estimated occupancy the ring may display while a new reading is pending.
    switchKey(state = this.state()) {
      if (!state.switchReady || !state.enabled || !state.root || state.root.kind || state.busy || this.busyScope || state.employee?.provider_id === "antigravity-acp") return null;
      if (state.tasks.some(task => !["completed", "cancelled", "failed", "interrupted"].includes(task.status) || ["cleanup_unknown", "waiting_cleanup"].includes(task.phase))) return null;
      return JSON.stringify([state.scope, state.navigation, state.modelRevision, state.root.id, state.employee.id, state.employee.provider_id, state.employee.model_id, state.employee.thinking_level]);
    }
    switchOffer(targetWindow) {
      const state = this.state(), key = this.switchKey(state);
      if (!key) return null;
      const reading = this.snapshots.get(state.root.id)?.contextUsage, used = count(reading?.tokens);
      const windows = [reading?.contextWindow, targetWindow].filter(size => count(size) > 0);
      // Offer on sizeable absolute history or at the meter's warning band in
      // either known window. This is a UI threshold, not a savings estimate.
      if (!used || (used < 32768 && !windows.some(size => used >= size * 0.6))) return null;
      return { key, used };
    }
    refresh() {
      const state = this.state(), modelKey = `${state.employee?.id || ""}:${state.employee?.provider_id || ""}:${state.employee?.model_id || ""}`;
      const scope = `${state.scope}:${modelKey}`;
      if (scope !== this.scope) {
        this.scope = scope; this.signature = ""; this.request++;
        this.el("main-context-feedback").textContent = "";
        this.snapshots.clear(); this.versions.clear(); this.estimates.clear();
      }
      this.render(state); this.suggest();
      const signature = `${scope}:${state.root?.id || ""}:${state.root?.run_id || ""}:${state.root?.status || ""}:${state.root?.updated_at || ""}`;
      if (signature === this.signature) return;
      this.signature = signature;
      if (state.root) this.load(state.root.id, scope);
    }
    render(state = this.state()) {
      this.el("main-context").hidden = !state.enabled;
      const observedRoot = state.roots.slice().reverse().find(root => this.snapshots.has(root.id));
      const snapshot = observedRoot && this.snapshots.get(observedRoot.id), current = usage(snapshot, state.model?.contextWindow, observedRoot && this.estimates.get(observedRoot.id));
      const ring = this.el("main-context-ring"), value = this.el("main-context-percent");
      const previous = current.used !== null && observedRoot?.id !== state.root?.id;
      const configuredSize = current.size && !count(snapshot?.contextUsage?.contextWindow);
      const name = this.text("主会话上下文", "Main chat context"), prefix = current.estimated ? "~" : "";
      const source = previous ? this.text("上轮读数", "Previous turn") : current.used === null ? this.text("暂无读数", "Unavailable") : current.estimated ? this.text("压缩后", "After compaction") : configuredSize ? this.text("按配置窗口估算", "Configured window") : this.text("最近读数", "Last reading");
      const nearLimit = current.size && current.used !== null && current.used !== current.size && tokens(current.used) === tokens(current.size);
      const reading = nearLimit ? `${prefix}${current.used} / ${current.size}` : `${prefix}${tokens(current.used)} / ${tokens(current.size)}`;
      const label = `${name} · ${source} · ${reading}`;
      const percentText = this.renderCapacity(state, current, previous, configuredSize);
      ring.style.background = `conic-gradient(currentColor ${(current.percent ?? 0) * 3.6}deg, var(--border-subtle) 0)`;
      ring.classList.toggle("warning", current.percent !== null && current.percent >= 60 && current.percent < 80);
      ring.classList.toggle("danger", current.percent !== null && current.percent >= 80);
      ring.setAttribute("aria-label", label); ring.setAttribute("aria-valuetext", current.percent === null ? this.text("上下文用量未知", "Context usage unknown") : `${percentText} · ${reading}`);
      if (current.percent === null) ring.removeAttribute("aria-valuenow"); else ring.setAttribute("aria-valuenow", String(current.percent));
      value.textContent = percentText || "—";
      value.classList.toggle("long-percent", percentText.length > 4);
      this.el("main-context-label").textContent = name + (current.estimated ? this.text("（估算）", " (est.)") : "");
      this.el("main-context-source").textContent = source;
      this.el("main-context-tokens").textContent = reading;
      const button = this.el("btn-context-compact"), compacting = this.busyScope === this.scope;
      button.textContent = compacting ? this.text("压缩中…", "Compacting…") : this.text("压缩上下文", "Compact context");
      button.disabled = !state.root || state.busy || !!this.busyScope;
      button.title = state.busy ? this.text("会话忙碌，请等待任务结束后压缩", "Chat is busy; compact after its tasks finish") : this.native(state) ? this.text("压缩主会话上下文（Antigravity 原生 /compact）", "Compact main-chat context (Antigravity native /compact)") : this.text("压缩主会话上下文，也可输入 /compact [保留重点]", "Compact main-chat context, or type /compact [what to retain]");
      button.setAttribute("aria-busy", String(compacting));
      this.options.onContextChange?.();
    }
    renderCapacity(state, current, previous, configuredSize) {
      const {size, used, percent} = current, bot = state.employee;
      const prefix = current.estimated || configuredSize ? "~" : "";
      const left = size && used !== null ? Math.max(0, size - used) : null;
      const enabled = bot?.auto_compact, supported = this.caps(state)?.auto_compact_threshold !== false;
      const configured = bot?.compact_threshold || 75;
      const target = supported && enabled === true && Number.isInteger(configured) && configured >= 50 && configured <= 90 ? configured : null;
      this.el("main-context-left").textContent = left === null ? "—" : `${prefix}${tokens(left)}`;
      this.el("main-context-free").textContent = this.text("剩余 Token", left === 1 ? "token left" : "tokens left");
      const gap = left !== null && target !== null ? Math.ceil(size * target / 100) - used : null;
      const roundedUp = gap > 0 && percent === target || left > 0 && percent === 100;
      const percentText = percent === null ? "" : `${roundedUp && !prefix ? "<" : prefix}${percent}%`;
      this.el("main-context-used").textContent = this.text("已用", "Used") + (percentText ? ` ${percentText}` : "");
      const track = this.el("main-context-track"), marker = this.el("main-context-marker");
      track.classList.toggle("unknown", percent === null);
      this.el("main-context-fill").style.width = `${size && used !== null ? Math.min(100, used / size * 100) : percent ?? 0}%`;
      marker.hidden = target === null;
      if (target !== null) marker.style.left = `${target}%`;
      const policy = this.el("btn-context-policy");
      policy.hidden = !supported || !bot?.id;
      policy.disabled = !this.options.openSettings;
      policy.title = this.text("打开此 Bot 的自动压缩设置，适用于所有会话", "Open this Bot’s auto-compaction settings for all chats");
      this.el("main-context-policy").textContent = this.text("Bot 自动压缩", "Bot auto-compact");
      this.el("main-context-target").textContent = enabled === false ? this.text("已关闭", "Off") : target === null ? "—" : `${target}%`;
      let note = "";
      if (!state.root) note = this.text("发送消息后可查看上下文用量。", "Send a message to see context usage.");
      else if (previous) note = this.text("本轮尚无新读数，显示上轮用量。", "Showing the previous turn until a new reading arrives.");
      else if (state.busy) note = this.text("任务结束后可手动压缩。", "Manual compaction is available after the task ends.");
      else if (gap !== null && !current.estimated && !configuredSize) {
        note = gap > 0 ? this.text(`再使用 ${tokens(gap)} Token 将达到阈值`, `${tokens(gap)} ${gap === 1 ? "token" : "tokens"} to the threshold`) : this.text("已达到压缩阈值，不代表已压缩。", "Threshold reached. Compaction is not yet confirmed.");
      }
      const status = this.el("main-context-state");
      status.hidden = !note; status.textContent = note;
      return percentText;
    }
    async load(taskID, scope = this.scope) {
      const request = ++this.request, version = this.versions.get(taskID) || 0;
      try {
        const response = await this.options.api(`/api/tasks/${encodeURIComponent(taskID)}/stats`);
        if (!response.ok) return;
        const stats = await response.json();
        if (scope !== this.scope || request !== this.request || version !== (this.versions.get(taskID) || 0)) return;
        if (count(stats?.contextUsage?.tokens) !== null) this.estimates.delete(taskID);
        this.snapshots.set(taskID, stats); this.render();
      } catch { /* Missing snapshots are unknown, not zero. SSE/next state refresh retries. */ }
    }
    ingest(taskID, stats) {
      if (!this.state().tasks.some(task => task.id === taskID && !task.parent_id)) return;
      this.versions.set(taskID, (this.versions.get(taskID) || 0) + 1);
      if (count(stats?.contextUsage?.tokens) !== null) this.estimates.delete(taskID);
      this.snapshots.set(taskID, stats);
      if (this.snapshots.size > 100) { const first = this.snapshots.keys().next().value; this.snapshots.delete(first); this.versions.delete(first); }
      this.render();
    }
    compacted(taskID, result) {
      const estimate = count(result?.estimatedTokensAfter);
      if (estimate > 0) this.estimates.set(taskID, estimate);
      else this.estimates.delete(taskID); // Successful compaction invalidates the old reading, even without an estimate.
      if (this.estimates.size > 100) this.estimates.delete(this.estimates.keys().next().value);
      if (this.state().root?.id !== taskID && !this.snapshots.has(taskID)) return;
      const previous = this.snapshots.get(taskID);
      this.snapshots.set(taskID, { contextUsage: { ...previous?.contextUsage, tokens: null, percent: null } });
      this.versions.set(taskID, (this.versions.get(taskID) || 0) + 1);
      this.render();
    }
    async compact(instructions = "", expectedSwitchKey = null) {
      const state = this.state(), scope = this.scope;
      const stillHere = () => { const live = this.options.state(); return scope === this.scope && state.navigation === live.navigation && state.scope === live.scope; };
      const fail = message => { this.options.notice(message, true); return false; };
      if (expectedSwitchKey && this.switchKey(state) !== expectedSwitchKey) return false;
      if (!state.root) return fail(this.text("主会话尚无可压缩的上下文。", "No main-chat context is available to compact yet."));
      if (state.busy || this.busyScope) return fail(this.text("会话忙碌，请等待任务结束后再压缩。", "Chat is busy. Wait for its tasks to finish before compacting."));
      this.busyScope = scope; this.options.onBusy?.(); this.render(state);
      this.el("main-context-feedback").textContent = this.native(state) ? this.text("正在使用 Antigravity 原生压缩…", "Using Antigravity native compaction…") : this.text("正在使用 Pi 原生压缩…", "Using Pi native compaction…");
      try {
        const response = await this.options.api(`/api/tasks/${encodeURIComponent(state.root.id)}/compact`, { method: "POST", body: { instructions } });
        const data = await response.json();
        if (!response.ok) throw new Error(data?.error || `HTTP ${response.status}`);
        if (expectedSwitchKey && !(count(data?.tokensBefore) > 0 || data?.firstKeptEntryId || data?.summary)) throw new Error(this.text("未收到压缩确认；未切换模型。", "No compaction receipt; model not switched."));
        if (stillHere()) {
          this.compacted(state.root.id, data);
          const before = count(data.tokensBefore), after = count(data.estimatedTokensAfter);
          this.el("main-context-feedback").textContent = `${this.text("已压缩", "Compacted")}${before !== null && after !== null && after > 0 ? ` · ${tokens(before)} → ~${tokens(after)}` : ""}`;
          await this.load(state.root.id, scope);
        }
        return true;
      } catch (error) {
        if (stillHere()) {
          this.el("main-context-feedback").textContent = this.text("压缩未完成", "Compaction did not complete");
          fail(`${this.text("压缩失败：", "Compaction failed: ")}${error.message}`);
        }
        return false;
      } finally { this.busyScope = ""; this.options.onBusy?.(); this.render(); }
    }
    // Skills this Bot can use here, for /skill-name completion. Cached per scope;
    // a failed read only disables completion, the server still decides.
    skills() {
      const state = this.state(), key = `${state.project || ""}:${state.employee?.id || ""}`;
      if (!state.project || !state.employee?.id) return [];
      if (this.skillKey !== key) {
        this.skillKey = key; this.skillList = []; this.skillsLoaded = false;
        const url = `/api/skills?project_id=${encodeURIComponent(state.project)}&employee_id=${encodeURIComponent(state.employee.id)}`;
        this.skillLoad = Promise.resolve(this.options.api(url)).then(response => response.ok ? response.json() : []).then(list => {
          if (this.skillKey !== key) return;
          this.skillList = (Array.isArray(list) ? list : []).filter(item => item && typeof item.name === "string" && item.name !== "compact").map(item => ({ name: item.name, description: String(item.description || "") }));
          this.skillsLoaded = true; this.suggest();
        }).catch(() => {});
      }
      return this.skillList || [];
    }
    matches(text) {
      const lower = text.toLowerCase(), out = [];
      if ("/compact".startsWith(lower)) out.push({ name: "compact", description: this.compactHint() });
      const name = lower.startsWith("/g") ? "goal" : "persistent";
      if (`/${name}`.startsWith(lower)) out.push({ name, builtin: true, description: this.text("∞ 持续执行到目标完成 · 最多 12 轮，可能增加用量", "∞ Persist until done · up to 12 rounds, may use more tokens") });
      for (const skill of this.skills()) if (persistentGoal(`/${skill.name}`) === null && `/${skill.name}`.startsWith(lower) && out.length < 7) out.push(skill);
      return out;
    }
    suggest() {
      const input = this.el("chat-input-text"), text = input.value.trim();
      const items = !input.disabled && /^\/[a-z0-9-]*$/i.test(text) && text !== this.dismissed ? this.matches(text) : [];
      const visible = items.length > 0 && !(items.length === 1 && `/${items[0].name}` === text.toLowerCase() && items[0].name !== "compact");
      this.el("slash-commands").hidden = !visible;
      input.setAttribute("aria-expanded", String(visible));
      this.el("btn-slash-compact").hidden = !items.some(item => item.name === "compact");
      this.el("slash-compact-description").textContent = this.compactHint();
      const list = this.el("slash-skill-list");
      if (list?.replaceChildren) {
        list.replaceChildren(...items.filter(item => item.name !== "compact").map(item => {
          const button = document.createElement("button"), code = document.createElement("code"), detail = document.createElement("span");
          button.type = "button"; button.className = "slash-command"; code.textContent = `/${item.name}`;
          detail.textContent = item.builtin ? item.description : `${this.text("技能", "Skill")} · ${item.description}`; button.append(code, detail);
          button.addEventListener("click", () => this.complete(item.name));
          return button;
        }));
      }
      this.visibleItems = visible ? items : [];
      if (text !== this.dismissed) this.dismissed = "";
    }
    complete(name = "compact") {
      this.el("chat-input-text").value = `/${name} `; this.dismissed = `/${name}`;
      this.options.onDraft?.(); this.el("chat-input-text").focus(); this.suggest();
    }
    keydown(event) {
      if (event.isComposing || event.keyCode === 229) return false;
      if (!this.el("slash-commands").hidden && event.key === "Escape") {
        event.preventDefault(); event.stopPropagation(); this.dismissed = this.el("chat-input-text").value.trim(); this.suggest(); return true;
      }
      const text = this.el("chat-input-text").value.trim().toLowerCase(), first = this.visibleItems?.[0];
      if (!this.el("slash-commands").hidden && first && (event.key === "Tab" || (event.key === "Enter" && !event.shiftKey && !this.visibleItems.some(item => `/${item.name}` === text)))) {
        event.preventDefault(); this.complete(first.name); return true;
      }
      return false;
    }
    // Returns null when the text is a /skill-name message to send normally.
    async submit(text) {
      if (!text.trim().startsWith("/")) return null;
      const parsed = command(text);
      if (parsed) return this.compact(parsed.instructions);
      const name = /^\/([a-z0-9]+(?:-[a-z0-9]+)*)(?:\s|$)/.exec(text.trim())?.[1];
      if (this.allowsNativeBrowser() && name === "browser") return null;
      this.skills(); await this.skillLoad;
      if (name && this.skillList.some(skill => skill.name === name)) return null;
      const builtins = this.allowsNotes() ? ["/compact [保留重点]"] : ["/compact"];
      builtins.push("/persistent", "/goal");
      if (this.allowsNativeBrowser()) builtins.push("/browser");
      const names = [...builtins, ...this.skillList.slice(0, 8).map(skill => `/${skill.name}`)].join(", ");
      this.options.notice(this.text(`可用命令：${names}`, `Available commands: ${names.replace("保留重点", "what to retain")}`), true);
      return false;
    }
  }
  window.BotsTeamContext = { Context, usage, command, persistentGoal };
})();
