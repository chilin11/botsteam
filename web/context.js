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
  class Context {
    constructor(options) {
      this.options = options; this.snapshots = new Map(); this.versions = new Map(); this.estimates = new Map();
      this.request = 0; this.signature = ""; this.scope = ""; this.busyScope = ""; this.dismissed = "";
      this.el("btn-context-compact").addEventListener("click", () => this.compact());
      this.el("btn-slash-compact").addEventListener("click", () => this.complete());
    }
    el(id) { return document.getElementById(id); }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    state() {
      const state = this.options.state();
      const roots = state.tasks.filter(task => !task.parent_id && task.assigned_employee_id === state.employee?.id);
      roots.sort((a, b) => String(a.created_at || "").localeCompare(String(b.created_at || "")));
      return { ...state, roots, root: roots.at(-1), busy: state.tasks.some(task => ["pending", "running"].includes(task.status)) || state.blocked };
    }
    isBusy() { return this.busyScope === this.scope && !!this.busyScope; }
    refresh() {
      const state = this.state(), modelKey = `${state.employee?.id || ""}:${state.employee?.provider_id || ""}:${state.employee?.model_id || ""}`;
      const scope = `${state.scope}:${modelKey}`;
      if (scope !== this.scope) {
        this.scope = scope; this.signature = ""; this.request++;
        this.el("main-context-feedback").textContent = "";
        this.snapshots.clear(); this.versions.clear();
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
      const awaiting = observedRoot && observedRoot.id !== state.root?.id;
      const ring = this.el("main-context-ring"), value = this.el("main-context-percent");
      const name = this.text("主会话", "Main chat"), prefix = current.estimated ? "~" : "", label = `${name} · Context ${prefix}${tokens(current.used)} / ${tokens(current.size)}`;
      ring.style.background = `conic-gradient(currentColor ${(current.percent ?? 0) * 3.6}deg, var(--border-subtle) 0)`;
      ring.classList.toggle("warning", current.percent !== null && current.percent >= 60 && current.percent < 80);
      ring.classList.toggle("danger", current.percent !== null && current.percent >= 80);
      ring.setAttribute("aria-label", label); ring.setAttribute("aria-valuetext", current.percent === null ? this.text("上下文用量未知", "Context usage unknown") : `${prefix}${current.percent}% · ${tokens(current.used)} / ${tokens(current.size)}`);
      if (current.percent === null) ring.removeAttribute("aria-valuenow"); else ring.setAttribute("aria-valuenow", String(current.percent));
      value.textContent = current.percent === null ? "—" : `${prefix}${current.percent}%`;
      this.el("main-context-label").textContent = `${name} · Context${current.estimated ? this.text("（估算）", " (est.)") : ""}`;
      this.el("main-context-tokens").textContent = `${prefix}${tokens(current.used)} / ${tokens(current.size)}`;
      this.el("main-context-readout").textContent = `${prefix}${tokens(current.used)} / ${tokens(current.size)}`;
      this.el("main-context-tokens").title = this.text("整个主会话跨轮保留的上下文占用 / 模型窗口容量，不是本轮新增量，也不是历轮请求消耗之和；不含子 Bot 私有历史。~ 为 Pi 原生压缩估算，未知显示 —。", "Retained context across all turns of the main chat / model window capacity. Not this turn's increment or cumulative request usage; excludes private sub-Bot histories. ~ is Pi's compaction estimate; unknown is —.");
      this.el("main-context-readout").title = this.el("main-context-tokens").title;
      this.el("main-context-detail").textContent = `${this.el("main-context-tokens").title}${awaiting ? this.text(" 新一轮等待读数，暂保留上一份主会话快照。", " Waiting for this turn's reading; retaining the last main-chat snapshot.") : ""}`;
      const button = this.el("btn-context-compact"), compacting = this.busyScope === this.scope;
      button.textContent = compacting ? this.text("压缩中…", "Compacting…") : this.text("压缩上下文", "Compact context");
      button.disabled = !state.root || state.busy || !!this.busyScope;
      button.title = state.busy ? this.text("会话忙碌，请等待任务结束后压缩", "Chat is busy; compact after its tasks finish") : this.text("压缩主会话上下文，也可输入 /compact [保留重点]", "Compact main-chat context, or type /compact [what to retain]");
      button.setAttribute("aria-busy", String(compacting));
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
      if (estimate === null || estimate === 0) return;
      this.estimates.set(taskID, estimate);
      if (this.estimates.size > 100) this.estimates.delete(this.estimates.keys().next().value);
      if (this.state().root?.id !== taskID && !this.snapshots.has(taskID)) return;
      const previous = this.snapshots.get(taskID);
      this.snapshots.set(taskID, { contextUsage: { ...previous?.contextUsage, tokens: null, percent: null } });
      this.versions.set(taskID, (this.versions.get(taskID) || 0) + 1);
      this.render();
    }
    async compact(instructions = "") {
      const state = this.state(), scope = this.scope;
      const fail = message => { this.options.notice(message, true); return false; };
      if (!state.root) return fail(this.text("主会话尚无可压缩的上下文。", "No main-chat context is available to compact yet."));
      if (state.busy || this.busyScope) return fail(this.text("会话忙碌，请等待任务结束后再压缩。", "Chat is busy. Wait for its tasks to finish before compacting."));
      this.busyScope = scope; this.options.onBusy?.(); this.render(state);
      this.el("main-context-feedback").textContent = this.text("正在使用 Pi 原生压缩…", "Using Pi native compaction…");
      try {
        const response = await this.options.api(`/api/tasks/${encodeURIComponent(state.root.id)}/compact`, { method: "POST", body: { instructions } });
        const data = await response.json();
        if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
        if (scope === this.scope) {
          this.compacted(state.root.id, data);
          const before = count(data.tokensBefore), after = count(data.estimatedTokensAfter);
          this.el("main-context-feedback").textContent = `${this.text("已压缩", "Compacted")}${before !== null && after !== null && after > 0 ? ` · ${tokens(before)} → ~${tokens(after)}` : ""}`;
          await this.load(state.root.id, scope);
        }
        return true;
      } catch (error) {
        if (scope === this.scope) {
          this.el("main-context-feedback").textContent = this.text("压缩未完成", "Compaction did not complete");
          fail(`${this.text("压缩失败：", "Compaction failed: ")}${error.message}`);
        }
        return false;
      } finally { this.busyScope = ""; this.options.onBusy?.(); this.render(); }
    }
    suggest() {
      const input = this.el("chat-input-text"), text = input.value.trim();
      const visible = !input.disabled && /^\/[a-z]*$/i.test(text) && "/compact".startsWith(text.toLowerCase()) && text !== this.dismissed;
      this.el("slash-commands").hidden = !visible;
      input.setAttribute("aria-expanded", String(visible));
      this.el("slash-compact-description").textContent = this.text("压缩主会话上下文 · 可附保留重点", "Compact main-chat context · optional retention instructions");
      if (text !== this.dismissed) this.dismissed = "";
    }
    complete() {
      this.el("chat-input-text").value = "/compact "; this.dismissed = "/compact";
      this.options.onDraft?.(); this.el("chat-input-text").focus(); this.suggest();
    }
    keydown(event) {
      if (event.isComposing || event.keyCode === 229) return false;
      if (!this.el("slash-commands").hidden && event.key === "Escape") {
        event.preventDefault(); event.stopPropagation(); this.dismissed = this.el("chat-input-text").value.trim(); this.suggest(); return true;
      }
      const text = this.el("chat-input-text").value.trim();
      if (!this.el("slash-commands").hidden && (event.key === "Tab" || (event.key === "Enter" && !event.shiftKey && text.toLowerCase() !== "/compact"))) {
        event.preventDefault(); this.complete(); return true;
      }
      return false;
    }
    async submit(text) {
      if (!text.trim().startsWith("/")) return null;
      const parsed = command(text);
      if (!parsed) { this.options.notice(this.text("可用命令：/compact [保留重点]", "Available command: /compact [what to retain]"), true); return false; }
      return this.compact(parsed.instructions);
    }
  }
  window.BotsTeamContext = { Context, usage, command };
})();
