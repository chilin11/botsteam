// A Bot's core notes ("随身要点"), shown in the memory manager when one Bot's member experience is
// selected. Two tiers (with conclusion / title only), quotas and byte budget from the server, and the
// server's own delivery state for the receiving project. Tier moves are CAS metadata updates that never
// confirm; confirming is its own request. Untrusted text is written with textContent only.
(function () {
  "use strict";
  const pick = (english, zh, en) => english ? en : zh;
  const node = (tag, cls, text) => { const el = document.createElement(tag); if (cls) el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  const button = (cls, text) => { const el = node("button", cls, text); el.type = "button"; return el; };
  const W = () => window.BotsTeamMemoryWrites, L = () => window.BotsTeamMemoryLabels;
  const int = (value, fallback) => Number.isInteger(value) && value >= 0 ? value : fallback;
  // Fallbacks only when an older server omits a number; the server's values always win.
  const limitsOf = data => { const l = data?.limits || {}; return { summary: int(l.summary, 4), title: int(l.title, 8), total: int(l.total, 12) }; };
  const itemsOf = data => Array.isArray(data?.items) ? data.items : [];
  function countsOf(data) {
    const items = itemsOf(data), c = data?.counts || {}, s = items.filter(i => i.pin_tier === "summary").length, t = items.filter(i => i.pin_tier === "title").length;
    return { summary: int(c.summary, s), title: int(c.title, t), total: int(c.total, s + t) };
  }
  const TIER = { summary: ["带结论档", "With-conclusion tier"], title: ["仅标题档", "Title-only tier"] };
  // Can a record at tier `from` ("" when not a core note) move to `to`? Returns {ok, reason}.
  function room(capacity, from, to, english) {
    if (!capacity || !to || from === to) return { ok: true, reason: "" };
    const { limits, counts } = capacity;
    if (counts[to] >= limits[to]) return { ok: false, reason: pick(english, `${TIER[to][0]}已满 ${counts[to]}/${limits[to]}，请先${to === "summary" ? "降级" : "升级"}或取消一条`, `The ${TIER[to][1].toLowerCase()} is full (${counts[to]}/${limits[to]}); ${to === "summary" ? "downgrade" : "upgrade"} or remove one first`) };
    if (!from && counts.total >= limits.total) return { ok: false, reason: pick(english, `随身要点已满 ${counts.total}/${limits.total}，请先取消一条`, `Core notes are full (${counts.total}/${limits.total}); remove one first`) };
    return { ok: true, reason: "" };
  }
  function tierMessage(to, revision, english) {
    const r = Number.isInteger(revision) && revision > 0 ? ` r${revision}` : "";
    if (!to) return pick(english, `已取消随身${r ? `（${r.trim()}）` : ""}：之后不再每次提供；已送达的内容不撤回。可信度不变。`, `Removed from core notes${r ? ` (${r.trim()})` : ""}: no longer provided every time; delivered content is not withdrawn. Trust is unchanged.`);
    return pick(english, `已设为${L()?.tier(to, false) || to}${r ? `（${r.trim()}）` : ""}，从下一次对话起生效；可信度不变。`, `Set as ${L()?.tier(to, true) || to}${r ? ` (${r.trim()})` : ""}; applies from the next conversation. Trust is unchanged.`);
  }
  const confirmMessage = (revision, english) => pick(english, `已确认（r${revision}）：现在标为 ✓ 你已确认。正文和档位未改变。`, `Confirmed (r${revision}): now marked ✓ Confirmed by you. Text and tier are unchanged.`);
  function sourceName(item, english) {
    if (!item?.project_id) return pick(english, "不限项目（通用经验）", "Any project (general)");
    if (item.source_project_name === "no-workspace") return pick(english, "无目录私聊", "No workspace chat");
    return item.source_project_name || pick(english, "已删除或不可用的项目", "a deleted or unavailable project");
  }
  // Authored conclusion, or the server's excerpt marked as such. Nothing is cut from the text here.
  function summaryLine(memory, english, cls = "knowledge-summary") {
    const summary = L()?.effectiveSummary(memory);
    if (!summary) return null;
    const line = node("p", `${cls}${summary.auto ? " is-auto" : ""}`, summary.text);
    if (summary.auto) line.appendChild(node("span", "memory-summary-source", L()?.text("autoSummary", english) || ""));
    return line;
  }
  const MODES = { off: ["关闭", "Off"], ref_only: ["仅提示存在", "Existence hint only"], summary: ["允许摘要", "Allow summaries"] };

  class Panel {
    // options: api, project() -> id, employee() -> Bot id, employeeName(id), english(), onChange(), onData(), privacy() -> Privacy panel
    constructor(options) { this.o = options; this.generation = 0; this.data = null; this.key = ""; this.busy = false; }
    name() { return this.o.employeeName?.(this.o.employee()) || pick(this.o.english(), "这个 Bot", "this Bot"); }
    mount(parent) {
      const en = this.o.english();
      this.root = node("section", "memory-handbook memory-employee-core"); this.root.hidden = true;
      this.heading = node("h4", "", L()?.text("employeeCore", en) || "");
      this.root.append(this.heading, node("p", "knowledge-hint", pick(en, "每次对话都提供给这个 Bot，跟随它进入所有项目。只放它必须一直记住的个人做法；改动从下一次对话开始生效，已送达的内容不撤回。", "Provided to this Bot in every conversation and follows it into every project. Keep only personal practices it must always remember; changes apply from the next conversation, and delivered content is not withdrawn.")));
      this.body = node("div", "memory-handbook-body"); this.status = node("p", "knowledge-feedback"); this.status.setAttribute("role", "status");
      this.root.append(this.body, this.status); parent.appendChild(this.root); return this.root;
    }
    // Hiding retires any reply in flight; capacity() is unknown until the next load.
    show(on) { if (!this.root) return; this.root.hidden = !on; if (!on) { this.generation++; this.data = null; this.key = ""; this.status.textContent = ""; } }
    capacity() {
      const employee = this.o.employee();
      return this.data && this.key === `${this.o.project()}\n${employee}` ? { limits: limitsOf(this.data), counts: countsOf(this.data), employee } : null;
    }
    current(generation, project, employee, english) { return generation === this.generation && project === this.o.project() && employee === this.o.employee() && english === this.o.english(); }
    async load() {
      const project = this.o.project(), employee = this.o.employee(), en = this.o.english(), generation = ++this.generation;
      if (!this.body || this.root.hidden || !project || !employee) return;
      this.heading.textContent = pick(en, `${this.name()} 的随身要点`, `Core notes of ${this.name()}`);
      this.data = null; this.key = "";
      this.body.replaceChildren(node("p", "memory-skeleton", pick(en, "正在读取随身要点…", "Loading core notes…")));
      try {
        const result = await W().request(this.o.api, `/api/projects/${encodeURIComponent(project)}/memory-employee-core?employee_id=${encodeURIComponent(employee)}`, { method: "GET" });
        if (!this.current(generation, project, employee, en)) return; // Bot, project or language changed meanwhile
        const data = result.data;
        if (!result.ok || (data.items != null && !Array.isArray(data.items)) || (data.employee_id && data.employee_id !== employee)) throw new Error(data.error || `HTTP ${result.status}`);
        this.data = data; this.key = `${project}\n${employee}`; this.render(); this.o.onData?.();
      } catch (error) {
        if (!this.current(generation, project, employee, en)) return;
        const retry = button("text-btn", pick(en, "重试", "Retry")); retry.addEventListener("click", () => this.load());
        this.body.replaceChildren(node("p", "knowledge-meta", `${pick(en, "随身要点读取失败：", "Could not load core notes: ")}${error.message}`), retry);
      }
    }
    render() {
      const en = this.o.english(), data = this.data, limits = limitsOf(data), counts = countsOf(data), items = itemsOf(data), bot = this.name();
      const budget = int(data.budget_bytes, 0) || 1024, capacity = { limits, counts };
      const usage = node("div", "memory-usage"), meter = node("div", "memory-meter is-employee"), fill = node("span", "");
      const packed = Number.isInteger(data.last_boundary?.packed_bytes) ? data.last_boundary.packed_bytes : null;
      meter.setAttribute("role", "meter"); meter.setAttribute("aria-valuemin", "0"); meter.setAttribute("aria-valuemax", String(budget));
      if (packed !== null) { meter.setAttribute("aria-valuenow", String(packed)); fill.style.width = `${Math.min(100, Math.round(packed / budget * 100))}%`; }
      meter.appendChild(fill);
      const used = packed === null ? pick(en, "尚无送达记录：下一次对话开始时才会计算占用。", "No delivery yet: usage is measured when the next conversation starts.") : pick(en, `上次送达占用 ${packed} / ${budget} 字节（按字节计，不是 Token）`, `Last delivery used ${packed} / ${budget} bytes (bytes, not tokens)`);
      meter.setAttribute("aria-label", used);
      usage.append(node("span", "knowledge-meta", `${pick(en, "带结论", "With conclusion")} ${counts.summary} / ${limits.summary}`), node("span", "knowledge-meta", `${pick(en, "仅标题", "Title only")} ${counts.title} / ${limits.title}`), meter, node("span", "knowledge-meta", used));
      const parts = [usage], mode = MODES[data.policy?.cross_project];
      if (mode) {
        const policy = node("p", "knowledge-meta memory-core-policy", `${pick(en, "本项目对其他项目经验：", "Experience from other projects in this project: ")}${mode[en ? 1 : 0]}`);
        const adjust = button("text-btn", pick(en, "调整", "Adjust")); adjust.addEventListener("click", () => this.o.privacy?.()?.root?.scrollIntoView?.({ block: "start" }));
        policy.appendChild(adjust); parts.push(policy);
      }
      const notes = [];
      if (counts.total >= limits.total) notes.push(pick(en, `随身要点已满 ${counts.total}/${limits.total}：新增前请先取消一条。`, `Core notes are full (${counts.total}/${limits.total}): remove one before adding.`));
      else if (counts.summary >= limits.summary) notes.push(pick(en, `带结论档已满 ${counts.summary}/${limits.summary}：新的只能设为仅标题，或先降级一条。`, `The with-conclusion tier is full (${counts.summary}/${limits.summary}): add new ones as title only, or downgrade one first.`));
      if (items.some(i => ["policy_off", "policy_ref_only", "policy_summary"].includes(i.reason) || i.delivery === "blocked")) notes.push(pick(en, "配额按 Bot 计算，不分项目：本项目不提供或只提示存在的条目仍占用格位。", "Quotas are per Bot, not per project: items this project does not receive still take their slots."));
      if (items.some(i => i.reason === "byte_budget")) notes.push(pick(en, `${budget} 字节预算不够：部分条目本次被降级或未能放入；可缩短结论或减少条目。`, `The ${budget}-byte budget is not enough: some items were downgraded or left out; shorten conclusions or remove items.`));
      parts.push(...notes.map(text => node("p", "memory-warning", text)));
      if (!items.length) parts.push(node("p", "knowledge-meta", pick(en, `${bot} 还没有随身要点。可在下方任一条记录上选择“设为随身”。`, `${bot} has no core notes yet. Choose “Set as core” on any record below.`)));
      for (const tier of ["summary", "title"]) {
        const rows = items.filter(i => i.pin_tier === tier), list = node("ol", `memory-slots memory-core-slots is-${tier}`);
        list.setAttribute("aria-label", TIER[tier][en ? 1 : 0]);
        for (let i = 0; i < Math.max(limits[tier], rows.length); i++) list.appendChild(rows[i] ? this.slot(rows[i], tier, capacity, budget, en) : node("li", "memory-slot is-empty", pick(en, "空位", "Empty slot")));
        parts.push(node("h5", "memory-core-tier", `${TIER[tier][en ? 1 : 0]} · ${counts[tier]} / ${limits[tier]}`), list);
      }
      this.body.replaceChildren(...parts);
    }
    slot(item, tier, capacity, budget, en) {
      const state = L()?.employeeDelivery(item, en, { budget, max: capacity.limits.total }) || { tone: "unknown", text: "" };
      const slot = node("li", `memory-slot is-${state.tone}`);
      slot.appendChild(node("strong", "", String(item.title || "")));
      const summary = tier === "summary" ? summaryLine(item, en, "memory-slot-summary") : null;
      if (summary) slot.appendChild(summary);
      const badges = node("div", "memory-bar-badges"), tierBadge = node("span", "memory-badge memory-tier", L()?.tier(tier, en) || "");
      badges.appendChild(tierBadge);
      for (const badge of L()?.trust(item, en) || []) badges.appendChild(node("span", "memory-badge", badge.text));
      slot.append(badges, node("span", "knowledge-meta", `${pick(en, "来源项目", "Learned in project")}: ${sourceName(item, en)}`), node("span", `memory-delivery is-${state.tone}`, state.text));
      const actions = node("div", "memory-slot-actions"), add = (label, to, run) => {
        const check = to === null ? { ok: true } : room(capacity, tier, to, en), action = button("text-btn", label);
        action.disabled = this.busy || !check.ok; if (check.reason) action.title = check.reason;
        action.addEventListener("click", run); actions.appendChild(action);
      };
      const move = to => () => this.change(() => W().tier(this.o.api, item, to), data => tierMessage(to, data.revision, en));
      if (tier === "summary") add(pick(en, "降为仅标题", "Downgrade to title only"), "title", move("title"));
      else add(pick(en, "升为带结论", "Upgrade to with conclusion"), "summary", move("summary"));
      add(pick(en, "取消随身", "Remove from core"), "", move(""));
      if (item.verification === "recorded") add(pick(en, "✓ 确认", "✓ Confirm"), null, () => this.change(() => W().confirm(this.o.api, item), data => confirmMessage(data.revision, en)));
      slot.appendChild(actions);
      return slot;
    }
    // Single flight; the server's result decides. Conflicts refresh the block and never retry.
    async change(request, success) {
      if (this.busy) return;
      const en = this.o.english(), project = this.o.project(), employee = this.o.employee(), same = () => project === this.o.project() && employee === this.o.employee();
      let changed = false;
      this.busy = true; if (this.data) this.render(); this.status.textContent = pick(en, "正在保存…", "Saving…");
      try {
        const result = await request();
        if (!same()) return;
        const outcome = W().outcome(result, en, this.o.employeeName, { employee: this.name() });
        changed = result.ok && outcome.code === "replaced";
        this.status.textContent = changed ? success(result.data) : outcome.message;
        if (changed) window.BotsTeamMemoryBar?.reset();
      } catch (error) { if (same()) this.status.textContent = `${pick(en, "结果未确认，请刷新核对；不会自动重试：", "Outcome unconfirmed; refresh to check. Nothing is retried: ")}${error.message}`; }
      finally {
        this.busy = false;
        if (same()) { if (changed) this.o.onChange?.(); await this.load(); }
      }
    }
  }
  window.BotsTeamMemoryEmployeeCore = Object.freeze({ Panel, room, tierMessage, confirmMessage, sourceName, summaryLine, limitsOf, countsOf });
})();
