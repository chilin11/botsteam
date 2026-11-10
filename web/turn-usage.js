// Per-root usage from durable FINAL run snapshots, never a sum of live counters.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  class TurnUsage {
    constructor(options) { this.o = options; this.cards = new Map(); this.scope = ""; this.epoch = 0; }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    reset() {
      const scope = this.o.scope();
      if (scope === this.scope) return;
      for (const entry of this.cards.values()) clearTimeout(entry.timer);
      this.cards.clear(); this.scope = scope; this.epoch++;
    }
    card(group) {
      this.reset();
      if (!group.root || group.root.parent_id || group.root.status !== "completed" || !group.children.every(task => terminal(task.status))) return null;
      const stamp = [group.root, ...group.children].map(task => `${task.id}:${task.status}:${task.updated_at || ""}`).sort().join("|");
      let entry = this.cards.get(group.id);
      if (!entry) {
        const el = node("details", "turn-usage"), head = node("summary", "turn-usage-head"), title = node("span", "turn-usage-title"), meta = node("span", "turn-usage-meta"), body = node("div", "turn-usage-body");
        el.hidden = true; el.open = false; el.dataset.parentTaskId = group.id;
        head.append(title, meta); el.append(head, body);
        entry = { el, title, meta, body, stamp, attempts: 0, data: null };
        this.cards.set(group.id, entry);
        if (this.cards.size > 128) { const key = this.cards.keys().next().value; clearTimeout(this.cards.get(key).timer); this.cards.delete(key); }
      }
      if (entry.stamp !== stamp) { clearTimeout(entry.timer); entry.timer = null; entry.error = ""; entry.stamp = stamp; entry.data = null; entry.attempts = 0; entry.el.hidden = true; }
      this.render(entry);
      if (!entry.data && !entry.timer && !entry.error) this.load(group.id, entry);
      return entry.el;
    }
    async load(id, entry) {
      if (entry.loading === entry.stamp || entry.data) return;
      const scope = this.scope, epoch = this.epoch, stamp = entry.stamp, project = this.o.project()?.id;
      const current = () => this.o.scope() === scope && this.epoch === epoch && this.cards.get(id) === entry && entry.stamp === stamp;
      entry.loading = stamp;
      try {
        const response = await this.o.api(`/api/tasks/${encodeURIComponent(id)}/usage`), data = await response.json();
        if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
        if (data.task_id !== id || data.project_id !== project) throw new Error("Usage belongs to a different task or project");
        if (!current()) return;
        if (!data.ready) {
          // A terminal task can still be draining its actual subprocess/event pump.
          entry.attempts++;
          if (entry.attempts <= 8) entry.timer = setTimeout(() => { entry.timer = null; if (current()) this.load(id, entry); }, Math.min(4000, 250 * 2 ** entry.attempts));
          return;
        }
        if (!Array.isArray(data.bots)) throw new Error("Invalid usage summary");
        entry.data = data;
        entry.error = "";
      } catch (error) {
        if (!current()) return;
        entry.error = error.message || String(error);
        // Errors stay non-numeric and may be retried by the user.
      } finally { if (entry.loading === stamp) entry.loading = ""; if (current()) this.render(entry); }
    }
    exact(value) { return Number.isSafeInteger(value) && value >= 0 ? value.toLocaleString(this.o.language() === "en" ? "en-US" : "zh-CN") : "—"; }
    number(value) {
      if (!Number.isSafeInteger(value) || value < 0) return "—";
      if (value < 1000) return String(value);
      let unit = value >= 1e9 ? 3 : value >= 1e6 ? 2 : 1;
      let scaled = Number((value / 1000 ** unit).toFixed(2));
      if (scaled >= 1000 && unit < 3) { unit++; scaled = Number((value / 1000 ** unit).toFixed(2)); }
      return `${scaled}${["", "K", "M", "B"][unit]}`;
    }
    render(entry) {
      const data = entry.data;
      entry.el.hidden = !data && !entry.error;
      entry.title.textContent = this.text("本轮用量", "Usage this turn");
      if (!data) {
        entry.meta.textContent = entry.error ? this.text("读取失败", "Failed to load") : "";
        if (entry.error) {
          const retry = node("button", "text-btn", this.text("重试", "Retry")); retry.type = "button";
          retry.addEventListener("click", () => { entry.error = ""; this.load(entry.el.dataset.parentTaskId, entry); });
          entry.body.replaceChildren(node("p", "turn-usage-note", entry.error), retry);
        }
        return;
      }
      const count = data.bots.length, total = data.tokens ? `${this.number(data.tokens.total)} Tokens` : this.text("用量未知", "Usage unknown");
      const members = data.main_employee_id ? this.text(`主会话${count > 1 ? ` + ${count - 1} 子 Bot` : ""}`, `Main chat${count > 1 ? ` + ${count - 1} sub-Bot${count === 2 ? "" : "s"}` : ""}`) : `${count} Bot${count === 1 ? "" : "s"}`;
      entry.meta.textContent = `${total} · ${members}${data.complete ? "" : this.text(" · 不完整", " · incomplete")}`;
      entry.meta.title = data.tokens ? `${this.exact(data.tokens.total)} Tokens` : "";
      entry.el.dataset.complete = String(data.complete);
      const table = node("table", "turn-usage-table"), head = node("thead", ""), headings = node("tr", ""), body = node("tbody", "");
      const columns = [["input", "输入", "Input"], ["output", "输出", "Output"], ["cache_read", "缓存读", "Cache read"], ["cache_write", "缓存写", "Cache write"], ["total", "合计", "Total"]];
      for (const label of [this.text("会话 / 模型 · 执行阶段", "Chat / model · executions"), ...columns.map(([, zh, en]) => this.text(zh, en))]) {
        const cell = node("th", "", label); cell.scope = "col"; headings.appendChild(cell);
      }
      head.appendChild(headings); table.append(head, body);
      const appendCounts = (row, tokens) => { for (const [key] of columns) { const cell = node("td", "turn-usage-number", this.number(tokens?.[key])); cell.title = this.exact(tokens?.[key]); row.appendChild(cell); } };
      for (const bot of data.bots) {
        const row = node("tr", "turn-usage-bot"), identity = node("th", "turn-usage-identity"); identity.scope = "row";
        const known = bot.known_runs > 0 || bot.runs === 0, uncertain = bot.missing_runs || bot.partial_runs;
        const main = bot.employee_id === data.main_employee_id;
        identity.appendChild(node("strong", "", `${main ? this.text("主会话 · ", "Main chat · ") : ""}${this.o.name(bot.employee_id) || bot.employee_id}`));
        const runs = main ? this.text(`${bot.runs} 个执行阶段`, `${bot.runs} execution phase${bot.runs === 1 ? "" : "s"}`) : `${bot.runs} Run${bot.runs === 1 ? "" : "s"}`;
        const model = node("span", "turn-usage-model", `${(bot.models || []).join(" · ") || this.text("无模型调用", "No model calls")} · ${runs}`);
        model.title = this.text("执行阶段是进程运行次数，不是新会话数；Leader 派工后恢复主会话也会增加一次。", "Executions count process runs, not new conversations. Resuming the Leader after delegation adds a phase, not a sub-Bot.");
        identity.appendChild(model);
        if (main) {
          const context = data.main_context;
          const line = node("span", "turn-usage-context", `${this.text("本轮结束 Context", "Context at turn end")} · ${this.number(context?.tokens)} / ${this.number(context?.contextWindow)}`);
          line.title = this.text("主会话的最后快照，不含子 Bot，不是多次请求的累计量；后续消息会继续改变底栏 Context。", "Last main-chat snapshot, excluding sub-Bots and repeated requests. Later turns continue to change the composer Context meter.");
          identity.appendChild(line);
        }
        if (uncertain) {
          const note = node("span", "turn-usage-uncertain", this.text(`${known ? "小计" : "未知"} · ${bot.missing_runs || 0} 未知 / ${bot.partial_runs || 0} 过程采样`, `${known ? "Subtotal" : "Unknown"} · ${bot.missing_runs || 0} unknown / ${bot.partial_runs || 0} partial`));
          note.title = this.text("未知/旧版 Run 未计入；过程采样并非最终用量。", "Unknown/legacy runs excluded; partial samples are not final usage.");
          identity.appendChild(note);
        }
        row.appendChild(identity); appendCounts(row, known ? bot.tokens : null); body.appendChild(row);
      }
      if (count > 1 && data.tokens) {
        const foot = node("tfoot", ""), row = node("tr", ""), label = node("th", "", this.text(data.complete ? "合计" : "已知小计 · 不完整", data.complete ? "Total" : "Known subtotal · incomplete"));
        label.scope = "row"; row.appendChild(label); appendCounts(row, data.tokens); foot.appendChild(row); table.appendChild(foot);
      }
      const scroller = node("div", "turn-usage-table-scroll"); scroller.tabIndex = 0; scroller.appendChild(table);
      const note = node("p", "turn-usage-note", this.text("Tokens 是本轮所有模型请求的累计量（含缓存读写），不是当前上下文占用或账单。Context 只显示主会话在本轮结束时的快照。", "Tokens accumulate all model requests this turn (including cache reads/writes), not context occupancy or billing. Context is the main-chat snapshot at turn end."));
      note.title = this.text("K=1,000 · M=1,000,000 · B=1,000,000,000；悬停数字查看原值。每个 Run 只取最后用量；续聊扣除前轮基线，同一上下文在多次模型请求中可被重复读取。小计不含未知 Run，过程采样并非最终值。", "K=1,000 · M=1,000,000 · B=1,000,000,000; hover for exact values. Last usage per Run; continuations exclude earlier baselines. The same context can be read across many model requests. Subtotals exclude unknown runs; partial samples are not final.");
      entry.body.replaceChildren(scroller, note);
    }
    // Preserve the single-chat DOM structure; append exactly once after its real root.
    layout(groups, entries, nodes) {
      const after = new Map();
      // A card last shown as a group-chat footer link gets its summary back.
      for (const group of groups) { const card = window.BotsTeamTurnChanges?.restore ? window.BotsTeamTurnChanges.restore(this.card(group)) : this.card(group); if (card && group.entries.length) after.set(group.entries.at(-1).id, card); }
      return nodes.flatMap((el, index) => after.has(entries[index].id) ? [el, after.get(entries[index].id)] : [el]);
    }
  }
  window.BotsTeamTurnUsage = TurnUsage;
})();
