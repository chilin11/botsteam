// User-only history lookup. No persistence, model requests or agent retrieval hooks.
(function () {
  "use strict";
  const { node } = window.BotsTeamDom;
  class HistorySearch {
    constructor(options) { this.o = options; this.generation = 0; this.hits = []; this.before = 0; this.loading = false; }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    // ⌘⇧F / Ctrl+Shift+F is owned by BotsTeamAppCommands ("search" presses this button),
    // so IME, modal, platform-modifier and menu-echo rules match every other shortcut.
    init(button) {
      this.button = button;
      button?.addEventListener("click", () => this.open());
      this.localize();
    }
    shortcut() {
      const nav = globalThis.navigator, apple = /Mac|iPhone|iPad/.test(nav?.platform || nav?.userAgent || "");
      return apple ? {label: "⌘⇧F", aria: "Meta+Shift+F"} : {label: "Ctrl+Shift+F", aria: "Control+Shift+F"};
    }
    // Button hint follows the language and keyboard; call again after a language switch.
    localize() {
      if (!this.button) return;
      const {label, aria} = this.shortcut();
      this.button.title = this.text(`搜索聊天记录 · ${label}`, `Search chat history · ${label}`);
      this.button.setAttribute("aria-keyshortcuts", aria);
    }
    // query: optional text (sidebar search box, quick-jump panel); searched right away.
    open(query = "") {
      const text = typeof query === "string" ? query.trim() : "";
      if (this.dialog?.open) {
        if (text && text !== this.input.value.trim()) { this.input.value = text; this.reset(); this.search(); }
        this.input.focus(); return;
      }
      if (document.querySelector("dialog[open], .grok-modal-overlay.active")) return;
      this.localize();
      this.returnFocus = document.activeElement;
      this.scope = this.o.project()?.id || "";
      const dialog = this.dialog = node("dialog", "history-search-dialog");
      dialog.setAttribute("aria-labelledby", "history-search-title");
      const head = node("div", "history-search-head"), title = node("h2", "", this.text("搜索聊天", "Search chats")); title.id = "history-search-title";
      const close = node("button", "grok-btn grok-btn-subtle", this.text("关闭", "Close")); close.type = "button"; close.addEventListener("click", () => dialog.close()); head.append(title, close);
      const form = node("form", "history-search-form"), input = this.input = node("input", "history-search-input");
      input.type = "search"; input.maxLength = 400; input.autocomplete = "off"; input.placeholder = this.text("输入关键词，搜索用户消息与最终回复", "Find user messages and final replies"); input.setAttribute("aria-label", input.placeholder);
      const submit = node("button", "grok-btn grok-btn-primary", this.text("搜索", "Search")); submit.type = "submit"; form.append(input, submit);
      const scopeLabel = node("label", "history-search-scope"), scope = this.scopeInput = node("input", ""); scope.type = "checkbox"; scope.checked = !!this.scope; scope.disabled = !this.scope;
      scopeLabel.append(scope, node("span", "", this.text("仅当前项目／Bot", "Current project / Bot only")));
      const hint = node("p", "history-search-hint", this.text("含已归档会话；不搜索思考和工具日志。旧记录仅有摘要时会明确标注。", "Includes archived chats; excludes thinking and tool logs. Legacy summaries are labeled."));
      const status = this.status = node("p", "history-search-status"); status.setAttribute("role", "status");
      this.results = node("div", "history-search-results");
      const more = this.more = node("button", "grok-btn grok-btn-subtle", this.text("继续搜索较早记录", "Search older history")); more.type = "button"; more.hidden = true;
      more.addEventListener("click", () => this.search(true));
      form.addEventListener("submit", event => {
        event.preventDefault();
        if (this.loading || this.composing) return;
        this.reset(); this.search();
      });
      const changed = () => {
        this.reset();
        if (!this.composing && input.value.trim()) this.timer = setTimeout(() => this.search(), 300);
      };
      this.composing = false;
      input.addEventListener("compositionstart", () => { this.composing = true; this.reset(); });
      input.addEventListener("compositionend", () => { this.composing = false; changed(); });
      dialog.addEventListener("keydown", event => {
        if (event.key === "Escape" && !event.isComposing && event.keyCode !== 229) { event.preventDefault(); event.stopPropagation(); dialog.close(); }
      });
      input.addEventListener("input", changed); scope.addEventListener("change", changed);
      dialog.addEventListener("close", () => { this.reset(); dialog.remove(); this.returnFocus?.focus?.({preventScroll:true}); });
      dialog.append(head, form, scopeLabel, hint, status, this.results, more); document.body.append(dialog); dialog.showModal(); this.reset(); input.focus(); if (text) { input.value = text; this.search(); }
    }
    reset() {
      clearTimeout(this.timer); this.abort?.abort(); this.generation++;
      this.hits = []; this.before = 0; this.loading = false; this.opening = false; this.searched = false;
      this.results?.replaceChildren(); if (this.more) this.more.hidden = true;
      if (this.status) this.status.textContent = "";
    }
    async search(append = false) {
      const query = this.input.value.trim(); if (!query || this.loading || !this.dialog.open) return;
      if ([...query].length > 200) { this.status.textContent = this.text("关键词最多 200 个字符", "Use at most 200 characters"); return; }
      const generation = this.generation, before = append ? this.before : 0;
      this.abort?.abort(); this.abort = new AbortController(); this.loading = true; this.more.disabled = true;
      this.status.textContent = this.text("正在搜索…", "Searching…");
      const params = new URLSearchParams({q:query, before:String(before)});
      if (this.scopeInput.checked && this.scope) params.set("project_id", this.scope);
      try {
        const response = await this.o.api(`/api/history/search?${params}`, {signal:this.abort.signal});
        const page = await response.json();
        if (generation !== this.generation || !this.dialog.open) return;
        if (!response.ok) throw new Error(page.error || `HTTP ${response.status}`);
        if (!Array.isArray(page.hits) || !Number.isSafeInteger(page.next_before) || page.next_before < 0 || (before && page.next_before >= before)) throw new Error(this.text("搜索结果格式无效", "Invalid search result"));
        const known = new Set(this.hits.map(hit => hit.task_id));
        const pattern = new RegExp(query.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"), "giu");
        const rows = [];
        for (const hit of page.hits) {
          if (this.hits.length >= 200) break;
          if (!hit?.task_id || known.has(hit.task_id)) continue;
          known.add(hit.task_id); this.hits.push(hit); rows.push(this.row(hit, pattern));
        }
        this.results.append(...rows);
        this.before = page.next_before; this.searched = true;
        this.more.textContent = this.text("继续搜索较早记录", "Search older history"); this.more.hidden = !this.before || this.hits.length >= 200;
        this.status.textContent = this.hits.length >= 200 ? this.text("已显示 200 条，请缩小关键词或项目范围。", "200 results shown; narrow your query or project scope.") : this.hits.length ? this.text(`找到 ${this.hits.length} 条${this.before ? "，还有较早记录可查" : ""}`, `${this.hits.length} results${this.before ? "; older history remains" : ""}`) : this.before ? this.text("本批未命中，可继续搜索较早记录。", "No match in this batch. Continue into older history.") : this.text("没有匹配的消息", "No matching messages");
      } catch (error) {
        if (generation !== this.generation || !this.dialog.open || error.name === "AbortError") return;
        this.status.textContent = this.text("搜索失败：", "Search failed: ") + error.message;
        this.more.textContent = this.text("重试搜索", "Retry search"); this.more.hidden = false;
      } finally { if (generation === this.generation) { this.loading = false; this.more.disabled = false; } }
    }
    snippet(text, pattern) {
      const span = node("span", "history-search-hit-snippet");
      let start = 0;
      if (pattern) for (const match of text.matchAll(pattern)) {
        span.append(text.slice(start, match.index), node("mark", "", match[0]));
        start = match.index + match[0].length;
      }
      if (!start) span.textContent = text;
      else span.append(text.slice(start));
      return span;
    }
    row(hit, pattern) {
      const item = node("button", "history-search-hit"); item.type = "button";
      const source = {user:this.text("用户消息", "User message"),steer:this.text("补充指令", "Follow-up"),reply:this.text("最终回复", "Final reply"),summary:this.text("历史摘要 · 非完整回复", "Legacy summary · not full reply")}[hit.source] || "";
      const name = window.BotsTeamLocalize?.presetName({id: hit.employee_id, name: hit.employee_name}, this.o.language()) || hit.employee_name;
      item.append(node("strong", "history-search-hit-title", hit.conversation_title || hit.title || name), node("span", "history-search-hit-meta", [hit.project_name, name, source, hit.loop_id ? "Loop" : "", hit.archived ? this.text("已归档 · 恢复并打开", "Archived · restore and open") : ""].filter(Boolean).join(" · ")), this.snippet(String(hit.snippet ?? ""), pattern));
      item.addEventListener("click", async () => {
        if (this.opening) return;
        const generation = this.generation; this.opening = true; item.disabled = true;
        try {
          const opened = await this.o.onOpen(hit, () => generation === this.generation && this.dialog.open);
          if (opened && generation === this.generation) this.dialog.close();
        } catch (error) { if (generation === this.generation) this.status.textContent = error.message; }
        finally { if (generation === this.generation) { this.opening = false; item.disabled = false; } }
      });
      return item;
    }
  }
  window.BotsTeamHistorySearch = HistorySearch;
})();
