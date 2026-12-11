// Per-root usage from durable FINAL run snapshots, never a sum of live counters.
// Total/cache accounting is independent of optional request-paired output speed.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const { node } = window.BotsTeamDom;
  const parts = [["total", "合计", "Total"], ["input", "输入", "Input"], ["output", "输出", "Output"], ["cache_read", "缓存读", "Cache read"], ["cache_write", "缓存写", "Cache write"]];
  class TurnUsage {
    // `results` outlives a chat switch: a revisit shows settled usage at once instead of
    // re-reading every round and growing the transcript line by line.
    constructor(options) { this.o = options; this.cards = new Map(); this.results = new Map(); this.scope = ""; this.epoch = 0; }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    reset() {
      const scope = this.o.scope();
      if (scope === this.scope) return;
      for (const entry of this.cards.values()) clearTimeout(entry.timer);
      this.cards.clear(); this.scope = scope; this.epoch++;
    }
    card(group) {
      this.reset();
      // Any settled round is reported, including stopped and failed ones: their tokens were spent.
      if (!group.root || group.root.parent_id || !terminal(group.root.status) || !group.children.every(task => terminal(task.status))) return null;
      const stamp = [group.root, ...group.children].map(task => `${task.id}:${task.status}:${task.updated_at || ""}`).sort().join("|");
      let entry = this.cards.get(group.id);
      if (!entry) {
        const el = node("details", "turn-usage"), head = node("summary", "turn-usage-head"), title = node("span", "turn-usage-title"), meta = node("span", "turn-usage-meta"), body = node("div", "turn-usage-body");
        el.hidden = true; el.open = false; el.dataset.parentTaskId = group.id;
        head.append(title, meta); el.append(head, body);
        entry = { el, title, meta, body, stamp, attempts: 0, data: null };
        const kept = this.results.get(group.id);
        if (kept && kept.stamp === stamp && kept.project === this.o.project()?.id) entry.data = kept.data;
        this.cards.set(group.id, entry);
        if (this.cards.size > 128) { const key = this.cards.keys().next().value; clearTimeout(this.cards.get(key).timer); this.cards.delete(key); }
      }
      if (entry.stamp !== stamp) { clearTimeout(entry.timer); entry.timer = null; entry.error = ""; entry.stamp = stamp; entry.data = null; entry.attempts = 0; entry.el.hidden = true; }
      if (!entry.data && !entry.timer && !entry.error) this.load(group.id, entry);
      this.render(entry);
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
        this.results.delete(id); this.results.set(id, {stamp, project, data});
        if (this.results.size > 256) this.results.delete(this.results.keys().next().value);
      } catch (error) {
        if (!current()) return;
        entry.error = error.message || String(error);
        // Errors stay non-numeric and may be retried by the user.
      } finally { if (entry.loading === stamp) entry.loading = ""; if (current()) this.render(entry); }
    }
    exact(value) { return Number.isSafeInteger(value) && value >= 0 ? value.toLocaleString(this.o.language() === "en" ? "en-US" : "zh-CN") : "—"; }
    // Decimal K/M/B in every language: at most two decimals, trailing zeros dropped, rounding promotes the unit.
    number(value) {
      if (!Number.isSafeInteger(value) || value < 0) return "—";
      if (value < 1000) return String(value);
      let unit = value >= 1e9 ? 3 : value >= 1e6 ? 2 : 1;
      let scaled = Number((value / 1000 ** unit).toFixed(2));
      if (scaled >= 1000 && unit < 3) { unit++; scaled = Number((value / 1000 ** unit).toFixed(2)); }
      return `${scaled}${["", "K", "M", "B"][unit]}`;
    }
    // Cache rate: cache read ÷ (input + cache read + cache write). "—" without prompt tokens;
    // a partial hit never rounds to 0% or 100%.
    cache(tokens) {
      const input = tokens?.input, read = tokens?.cache_read, write = tokens?.cache_write;
      if (![input, read, write].every(value => Number.isSafeInteger(value) && value >= 0)) return "—";
      const prompt = input + read + write;
      if (!prompt) return "—";
      const percent = Math.round(read / prompt * 100);
      return `${read > 0 && read < prompt ? Math.min(99, Math.max(1, percent)) : percent}%`;
    }
    // "11.16M Tokens · Cache 95%"; the cache part is left out when it is unknown.
    figure(tokens) {
      const rate = this.cache(tokens);
      return `${this.number(tokens?.total)} Tokens${rate === "—" ? "" : ` · ${this.text("缓存", "Cache")} ${rate}`}`;
    }
    speed(sample) {
      if (![sample?.output_tokens, sample?.duration_ms, sample?.measured_calls].every(n => Number.isSafeInteger(n) && n > 0)) return "";
      const rounded = Math.round(sample.output_tokens / sample.duration_ms * 1000);
      return `${rounded || "<1"} tok/s${sample.partial ? this.text("（部分）", " (partial)") : ""}`;
    }
    speedDetail(sample) {
      if (!this.speed(sample)) return "";
      return this.text(`已测 ${this.exact(sample.measured_calls)} 次请求：${this.exact(sample.output_tokens)} 输出 token ÷ ${this.exact(sample.duration_ms)} ms；并行请求分别计时，不含工具和任务等待。`, `Measured ${this.exact(sample.measured_calls)} requests: ${this.exact(sample.output_tokens)} output tokens / ${this.exact(sample.duration_ms)} ms. Parallel request times are added; tools and time between requests are excluded.`);
    }
    // Exact counts stay one hover away instead of filling the table.
    detail(tokens) { return tokens ? parts.map(([key, zh, en]) => `${this.text(zh, en)} ${this.exact(tokens[key])}`).join(" · ") : ""; }
    render(entry) {
      const data = entry.data;
      // A read in flight already holds its line (title only), so the numbers fill in
      // place instead of inserting a new line under every settled round.
      entry.el.hidden = !data && !entry.error && !entry.loading && !entry.timer;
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
      // Nothing ran in a round that was stopped or failed before its first Run: no usage line.
      const idle = data.status && data.status !== "completed" && data.bots.every(bot => !bot.runs);
      if (idle) { entry.el.hidden = true; return; }
      // Unknown figures (e.g. an ACP Run without speed or cache data) are left out, never labelled "unknown".
      const count = data.bots.length, total = data.tokens ? this.figure(data.tokens) : "";
      // A stopped or failed round still spent these tokens; say how it ended instead of hiding it.
      const ended = { cancelled: ["已停止", "stopped"], failed: ["失败", "failed"], interrupted: ["已中断", "interrupted"] }[data.status];
      const speed = this.speed(data.speed);
      // Nothing measured at all (e.g. only ACP Runs without usage records): no usage line.
      if (!total && !speed) { entry.el.hidden = true; return; }
      entry.meta.textContent = [total, speed, ended ? this.text(...ended) : "", data.complete || !total ? "" : this.text("不完整", "incomplete")].filter(Boolean).join(" · ");
      entry.meta.title = this.detail(data.tokens);
      entry.el.dataset.complete = String(data.complete);
      const table = node("table", "turn-usage-table"), head = node("thead", ""), headings = node("tr", ""), body = node("tbody", "");
      const known = bot => bot.known_runs > 0 || bot.runs === 0;
      const cache = [data.tokens, ...data.bots.map(bot => known(bot) ? bot.tokens : null)].some(tokens => this.cache(tokens) !== "—");
      for (const label of [this.text("Bot / 模型", "Bot / model"), "Tokens", ...(cache ? [this.text("缓存", "Cache")] : []), ...(speed ? [this.text("输出速度", "Output speed")] : [])]) {
        const cell = node("th", "", label); cell.scope = "col"; headings.appendChild(cell);
      }
      head.appendChild(headings); table.append(head, body);
      const appendCounts = (row, tokens, sample) => {
        const blank = value => value === "—" ? "" : value;
        for (const value of [blank(this.number(tokens?.total)), ...(cache ? [blank(this.cache(tokens))] : [])]) { const cell = node("td", "turn-usage-number", value); if (value) cell.title = this.detail(tokens); row.appendChild(cell); }
        if (speed) { const value = this.speed(sample), cell = node("td", "turn-usage-number", value); if (value) cell.title = this.speedDetail(sample); row.appendChild(cell); }
      };
      for (const bot of data.bots) {
        const row = node("tr", "turn-usage-bot"), identity = node("th", "turn-usage-identity"); identity.scope = "row";
        const uncertain = known(bot) && bot.partial_runs;
        identity.appendChild(node("strong", "", this.o.name(bot.employee_id) || bot.employee_id));
        identity.appendChild(node("span", "turn-usage-model", (bot.models || []).join(" · ") || this.text("无模型调用", "No model calls")));
        if (uncertain) {
          const note = node("span", "turn-usage-uncertain", this.text(`${bot.partial_runs} 次过程采样`, `${bot.partial_runs} partial`));
          note.title = this.text("被中断的 Run 只有过程采样，并非最终用量。", "Interrupted runs have only an in-progress sample, not final usage.");
          identity.appendChild(note);
        }
        row.appendChild(identity); appendCounts(row, known(bot) ? bot.tokens : null, bot.speed); body.appendChild(row);
      }
      // A total row only when several Bots worked; a single Bot's row already is the turn.
      if (count > 1 && data.tokens) {
        const foot = node("tfoot", ""), row = node("tr", ""), label = node("th", "", this.text(data.complete ? "合计" : "已知小计 · 不完整", data.complete ? "Total" : "Known subtotal · incomplete")); label.scope = "row";
        row.appendChild(label); appendCounts(row, data.tokens, data.speed); foot.appendChild(row); table.appendChild(foot);
      }
      const scroller = node("div", "turn-usage-table-scroll"); scroller.tabIndex = 0; scroller.appendChild(table);
      entry.body.replaceChildren(scroller);
    }
    // Preserve the single-chat DOM structure; append exactly once after its real root.
    layout(groups, entries, nodes, changes) {
      const after = new Map(), visible = new Set(entries.filter((_, i) => nodes[i]).map(entry => entry.id));
      // Anchor after the last visible root entry, never a hidden member reply.
      for (const group of groups) {
        const last = group.entries.findLast(entry => visible.has(entry.id));
        if (!last) continue;
        const cards = [changes?.(group), this.card(group)].filter(Boolean).map(card => window.BotsTeamTurnChanges?.restore ? window.BotsTeamTurnChanges.restore(card) : card);
        if (cards.length) after.set(last.id, cards);
      }
      return nodes.flatMap((el, index) => after.has(entries[index].id) ? [el, ...after.get(entries[index].id)] : [el]);
    }
  }
  window.BotsTeamTurnUsage = TurnUsage;
})();
