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
    number(value) { return Number.isSafeInteger(value) && value >= 0 ? value.toLocaleString(this.o.language() === "en" ? "en-US" : "zh-CN") : "—"; }
    counts(tokens) {
      const list = node("dl", "turn-usage-counts");
      for (const [key, zh, en] of [["input", "输入", "Input"], ["output", "输出", "Output"], ["cache_read", "缓存读", "Cache read"], ["cache_write", "缓存写", "Cache write"]]) {
        const cell = node("div", "turn-usage-count"); cell.append(node("dt", "", this.text(zh, en)), node("dd", "", this.number(tokens?.[key]))); list.appendChild(cell);
      }
      return list;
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
      entry.meta.textContent = `${total} · ${count} Bot${count === 1 ? "" : "s"}${data.complete ? "" : this.text(" · 不完整", " · incomplete")}`;
      entry.el.dataset.complete = String(data.complete);
      const parts = [];
      if (data.tokens) {
        parts.push(node("p", "turn-usage-total", this.text(data.complete ? "本轮合计" : "已知用量小计（非完整总量）", data.complete ? "Turn total" : "Known subtotal (not the full total)")), this.counts(data.tokens));
      }
      for (const bot of data.bots) {
        const row = node("section", "turn-usage-bot"), name = this.o.name(bot.employee_id) || bot.employee_id;
        const known = bot.known_runs > 0 || bot.runs === 0;
        const summary = known ? `${this.number(bot.tokens?.total)} Tokens${bot.missing_runs || bot.partial_runs ? this.text("（小计）", " (subtotal)") : ""}` : this.text("未知", "Unknown");
        const head = node("div", "turn-usage-bot-head"); head.append(node("strong", "", name), node("span", "", summary)); row.appendChild(head);
        row.appendChild(node("p", "turn-usage-model", `${(bot.models || []).join(" · ") || this.text("无模型调用", "No model calls")} · ${bot.runs} Run${bot.runs === 1 ? "" : "s"}`));
        row.appendChild(this.counts(known ? bot.tokens : null));
        if (bot.missing_runs || bot.partial_runs) row.appendChild(node("p", "turn-usage-note", this.text(`${bot.missing_runs || 0} 次记录未知/旧版未计入，${bot.partial_runs || 0} 次只有过程采样。`, `${bot.missing_runs || 0} unknown/legacy runs excluded; ${bot.partial_runs || 0} runs have non-final samples only.`)));
        parts.push(row);
      }
      parts.push(node("p", "turn-usage-note", this.text("每个 Run 只取最后一次用量，续聊扣除前轮基线。缓存读写独立列出；这是 Token 消耗，不是上下文占用或费用账单。", "Last usage snapshot per Run; continued sessions exclude earlier turns. Cache reads/writes are separate. Token usage is not context occupancy or a billing statement.")));
      entry.body.replaceChildren(...parts);
    }
    // Preserve the single-chat DOM structure; append exactly once after its real root.
    layout(groups, entries, nodes) {
      const after = new Map();
      for (const group of groups) { const card = this.card(group); if (card && group.entries.length) after.set(group.entries.at(-1).id, card); }
      return nodes.flatMap((el, index) => after.has(entries[index].id) ? [el, after.get(entries[index].id)] : [el]);
    }
  }
  window.BotsTeamTurnUsage = TurnUsage;
})();
