// Project memory settings shown in the memory manager:
// - Handbook: core facts (slots and byte budget from the server, last accepted delivery per item).
// - Privacy: whether a Bot's experience from other projects enters this project.
(function () {
  "use strict";
  const pick = (english, zh, en) => english ? en : zh;
  const node = (tag, cls, text) => { const el = document.createElement(tag); if (cls) el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  const button = (cls, text) => { const el = node("button", cls, text); el.type = "button"; return el; };
  const W = () => window.BotsTeamMemoryWrites, L = () => window.BotsTeamMemoryLabels;

  class Handbook {
    // options: api, project() -> id, english() -> bool, onChange()
    constructor(options) { this.o = options; this.generation = 0; this.data = null; this.busy = false; }
    mount(parent) {
      const en = this.o.english();
      this.root = node("section", "memory-handbook"); this.root.setAttribute("aria-label", pick(en, "项目手册", "Project handbook"));
      this.root.append(node("h4", "", pick(en, "项目手册", "Project handbook")), node("p", "knowledge-hint", pick(en, "每次对话都会提供给本项目所有 Bot。只放你确认过的硬约定，例如构建命令、代码目录；格位和字节预算见下方。", "Provided to every Bot of this project in every conversation. Keep only conventions you have confirmed, such as build commands or source folders; slots and byte budget are shown below.")));
      this.body = node("div", "memory-handbook-body"); this.status = node("p", "knowledge-feedback"); this.status.setAttribute("role", "status");
      this.root.append(this.body, this.status); parent.appendChild(this.root); return this.root;
    }
    async load() {
      const project = this.o.project(), generation = ++this.generation, en = this.o.english();
      if (!project || !this.body) return;
      this.body.replaceChildren(node("p", "memory-skeleton", pick(en, "正在读取项目手册…", "Loading the project handbook…")));
      try {
        const result = await W().request(this.o.api, `/api/projects/${encodeURIComponent(project)}/memory-core`, { method: "GET" });
        if (generation !== this.generation || project !== this.o.project()) return;
        if (!result.ok) throw new Error(result.data.error || `HTTP ${result.status}`);
        this.data = result.data; this.render();
      } catch (error) {
        if (generation !== this.generation) return;
        const retry = button("text-btn", pick(en, "重试", "Retry")); retry.addEventListener("click", () => this.load());
        this.body.replaceChildren(node("p", "knowledge-meta", `${pick(en, "项目手册读取失败：", "Could not load the handbook: ")}${error.message}`), retry);
      }
    }
    render() {
      const en = this.o.english(), data = this.data, max = Number.isInteger(data.max_items) ? data.max_items : 8, budget = Number.isInteger(data.budget_bytes) ? data.budget_bytes : 2048;
      const items = Array.isArray(data.items) ? data.items : [], active = Number.isInteger(data.active_count) ? data.active_count : items.length;
      const usage = node("div", "memory-usage"), meter = node("div", "memory-meter"), fill = node("span", "");
      const boundary = data.last_boundary, packed = Number.isInteger(boundary?.packed_bytes) ? boundary.packed_bytes : null;
      meter.setAttribute("role", "meter"); meter.setAttribute("aria-valuemin", "0"); meter.setAttribute("aria-valuemax", String(budget));
      if (packed !== null) { meter.setAttribute("aria-valuenow", String(packed)); fill.style.width = `${Math.min(100, Math.round(packed / budget * 100))}%`; }
      meter.appendChild(fill);
      const used = packed === null ? pick(en, "尚无送达记录：下一次对话开始时才会计算占用。", "No delivery yet: usage is measured when the next conversation starts.") : pick(en, `上次送达占用 ${packed} / ${budget} 字节（按字节计，不是 Token）`, `Last delivery used ${packed} / ${budget} bytes (bytes, not tokens)`);
      meter.setAttribute("aria-label", used);
      usage.append(node("span", "knowledge-meta", `${pick(en, "已用格位", "Slots used")} ${Math.min(active, max)} / ${max}`), meter, node("span", "knowledge-meta", used));
      const notes = [];
      if (active > max) notes.push(pick(en, `已超过 ${max} 条：多出的 ${active - max} 条不会送达，请移出或合并。`, `Over ${max} items: the extra ${active - max} are not delivered. Remove or merge some.`));
      else if (active >= max) notes.push(pick(en, "手册已满：新增前请先移出一条，或改写现有条目。", "The handbook is full: remove an item or rewrite an existing one before adding."));
      if (items.some(item => item.delivery === "overflow" && item.reason === "byte_budget")) notes.push(pick(en, `有条目超出 ${budget} 字节预算，未能放入；可缩短内容或移出其他条目。`, `Some items did not fit the ${budget}-byte budget; shorten them or remove others.`));
      const list = node("ol", "memory-slots");
      for (let i = 0; i < Math.max(max, items.length); i++) {
        const item = items[i], slot = node("li", item ? "memory-slot" : "memory-slot is-empty");
        if (!item) { slot.textContent = pick(en, "空位", "Empty slot"); list.appendChild(slot); continue; }
        slot.classList.toggle("is-overflow", item.delivery === "overflow");
        const delivery = L()?.delivery(item.delivery, en, item.reason, { budget, max }) || item.delivery;
        const previous = item.delivery === "pending" && Number.isInteger(item.provided_revision) && item.provided_revision > 0 ? pick(en, `（上次提供 r${item.provided_revision}）`, ` (last provided r${item.provided_revision})`) : "";
        slot.appendChild(node("strong", "", String(item.title || "")));
        // The server's effective conclusion; an automatic excerpt is marked as such.
        const summary = L()?.effectiveSummary?.(item);
        if (summary) { const line = node("p", `memory-slot-summary${summary.auto ? " is-auto" : ""}`, summary.text); if (summary.auto) line.appendChild(node("span", "memory-summary-source", L().text("autoSummary", en))); slot.appendChild(line); }
        slot.appendChild(node("span", `memory-delivery is-${item.delivery}`, `${delivery}${previous}`));
        const remove = button("text-btn", pick(en, "移出手册", "Remove from handbook"));
        remove.disabled = this.busy;
        remove.addEventListener("click", () => this.unpin(item));
        slot.appendChild(remove); list.appendChild(slot);
      }
      this.body.replaceChildren(usage, ...notes.map(text => node("p", "memory-warning", text)), list);
    }
    async unpin(item) {
      if (this.busy) return;
      const en = this.o.english(), project = this.o.project(), generation = this.generation;
      this.busy = true; this.render();
      try {
        const result = await W().pin(this.o.api, { id: item.id, revision: item.revision, project_id: project, verification: "validated" }, false);
        if (project !== this.o.project()) return;
        this.status.textContent = W().outcome(result, en, this.o.employeeName).message;
        if (result.ok) { window.BotsTeamMemoryBar?.reset(); this.o.onChange?.(); }
      } catch (error) { if (generation === this.generation) this.status.textContent = `${pick(en, "结果未确认，请刷新核对：", "Outcome unconfirmed; refresh to check: ")}${error.message}`; }
      finally { this.busy = false; if (project === this.o.project()) await this.load(); }
    }
  }

  const MODES = ["off", "ref_only", "summary"];
  // Last confirmed policy per project. Module-level like the chat bar's title cache, so a rebuilt
  // Privacy (project or language switch) still notices a change made meanwhile.
  const seen = new Map();
  class Privacy {
    constructor(options) { this.o = options; this.generation = 0; this.policy = null; this.busy = false; this.name = `memory-policy-${Math.random().toString(36).slice(2)}`; }
    // Cache invalidation is independent of form ownership (generation): any confirmed server value
    // for a project that differs from the last one seen drops chat titles, even when the reply is
    // too late to update the form. The first value seen is the baseline.
    observe(project, policy) {
      if (!project || !MODES.includes(policy?.cross_project) || !Number.isInteger(policy?.revision)) return;
      const known = seen.get(project), changed = !!known && (known.revision !== policy.revision || known.cross_project !== policy.cross_project);
      if (!known || policy.revision >= known.revision) seen.set(project, { revision: policy.revision, cross_project: policy.cross_project });
      if (changed) window.BotsTeamMemoryBar?.reset();
      return changed;
    }
    copy(mode, en) {
      return {
        off: [pick(en, "关闭", "Off"), pick(en, "不带入其他项目的经验：自动提供和 Bot 主动检索都拿不到。需要严格隔离时选这个。", "No experience from other projects: neither provided automatically nor readable by a Bot's own search. Choose this for strict isolation.")],
        ref_only: [pick(en, "仅提示存在", "Existence hint only"), pick(en, "自动只告诉 Bot『有相关经验』，不带内容。但 Bot 主动检索时仍能读取它自己在其他项目的经验原文——这只限制自动注入，不是严格隔离。", "Bots are only told that related experience exists, without content. A Bot can still read its own experience from other projects when it searches. This limits automatic injection only; it is not strict isolation.")],
        summary: [pick(en, "允许摘要", "Allow summaries"), pick(en, "强相关时自动带入它的一句话结论（最多 120 字）。随身要点里，带结论档只给结论、仅标题档只给标题。", "When strongly related, its one-line conclusion (up to 120 characters) is provided automatically. In core notes, the with-conclusion tier gives only the conclusion and the title-only tier only the title.")]
      }[mode];
    }
    mount(parent) {
      const en = this.o.english();
      this.root = node("fieldset", "memory-privacy");
      this.root.appendChild(node("legend", "", pick(en, "其他项目的经验", "Experience from other projects")));
      this.root.appendChild(node("p", "knowledge-hint", pick(en, "控制 Bot 在其他项目积累的成员经验能否带入本项目。", "Controls whether experience a Bot gained in other projects enters this project.")));
      this.inputs = new Map();
      for (const mode of MODES) {
        const [label, description] = this.copy(mode, en), row = node("label", "memory-privacy-option"), input = node("input", "");
        input.type = "radio"; input.name = this.name; input.value = mode; input.disabled = true;
        input.addEventListener("change", () => { if (input.checked) this.save(mode); });
        const text = node("span", "");
        const title = node("strong", "", label); if (mode === "ref_only") title.appendChild(node("span", "knowledge-meta", pick(en, "（默认）", " (default)")));
        text.append(title, node("span", "knowledge-meta", description));
        row.append(input, text); this.inputs.set(mode, input); this.root.appendChild(row);
      }
      this.root.appendChild(node("p", "knowledge-meta", pick(en, "切换只对之后新开始的运行生效；已经进入聊天历史、模型上下文或正在进行的运行中的内容不会被撤回。", "Changes apply only to runs that start afterwards. Content already in chat history, model context or a running task is not withdrawn.")));
      this.status = node("p", "knowledge-feedback"); this.status.setAttribute("role", "status"); this.root.appendChild(this.status);
      parent.appendChild(this.root); return this.root;
    }
    sync() { for (const [mode, input] of this.inputs) { input.checked = this.policy?.cross_project === mode; input.disabled = this.busy || !this.policy; } }
    async load() {
      const project = this.o.project(), generation = ++this.generation, en = this.o.english();
      if (!project || !this.inputs) return;
      this.policy = null; this.sync(); this.status.textContent = pick(en, "正在读取…", "Loading…");
      try {
        const result = await W().request(this.o.api, `/api/projects/${encodeURIComponent(project)}/memory-policy`, { method: "GET" });
        const changed = result.ok && this.observe(project, result.data); // even a late reply proves what the server holds
        if (generation !== this.generation || project !== this.o.project()) return changed;
        if (!result.ok || !MODES.includes(result.data.cross_project) || !Number.isInteger(result.data.revision)) throw new Error(result.data.error || `HTTP ${result.status}`);
        this.policy = result.data; this.status.textContent = ""; this.sync();
        return changed;
      } catch (error) { if (generation === this.generation) this.status.textContent = `${pick(en, "隐私设置读取失败，未做任何更改：", "Could not load the setting; nothing was changed: ")}${error.message}`; }
    }
    async save(mode) {
      if (this.busy || !this.policy || mode === this.policy.cross_project) return;
      const en = this.o.english(), project = this.o.project(), generation = this.generation;
      const current = () => generation === this.generation && project === this.o.project();
      let reload = ""; // message to show once a reload has really succeeded
      this.busy = true; this.sync(); this.status.textContent = pick(en, "正在保存…", "Saving…");
      try {
        const result = await W().request(this.o.api, `/api/projects/${encodeURIComponent(project)}/memory-policy`, { method: "PUT", body: { cross_project: mode, expected_revision: this.policy.revision } });
        const confirmed = result.ok && result.data.cross_project === mode && Number.isInteger(result.data.revision);
        if (confirmed && !this.observe(project, result.data)) window.BotsTeamMemoryBar?.reset(); // titles resolved under the old policy must not linger in chat, whoever owns the form
        if (!current()) { /* a reload or project switch owns the view now; the cache was still invalidated above */ }
        else if (confirmed) {
          this.policy = result.data;
          this.status.textContent = pick(en, `已保存为「${this.copy(mode, en)[0]}」，只对之后新开始的运行生效。`, `Saved as “${this.copy(mode, en)[0]}”. Applies to runs that start afterwards.`);
        } else if (result.ok) {
          window.BotsTeamMemoryBar?.reset();
          reload = pick(en, "服务器没有返回可确认的结果，已重新读取当前值；不会自动重试。", "The server did not return a confirmable result; the current value was reloaded. Nothing is retried.");
        } else if (result.status === 409) reload = pick(en, "设置已在别处被修改，已重新读取当前值；你的选择未保存，请确认后再选一次。", "The setting was changed elsewhere and has been reloaded. Your choice was not saved; choose again if needed.");
        else this.status.textContent = `${pick(en, "保存失败，设置未改变：", "Not saved; the setting is unchanged: ")}${result.data.error || `HTTP ${result.status}`}`;
      } catch (error) {
        if (current()) this.status.textContent = `${pick(en, "保存结果未确认，请刷新核对：", "Outcome unconfirmed; refresh to check: ")}${error.message}`;
      } finally { this.busy = false; this.sync(); }
      if (!reload || !current()) return;
      const changed = await this.load();
      // A 409 means the policy changed elsewhere (possibly tightened): titles resolved under it must go too.
      if (project === this.o.project() && this.policy) { if (!changed) window.BotsTeamMemoryBar?.reset(); this.status.textContent = reload; } // a failed load keeps its own message
    }
  }
  window.BotsTeamMemoryProject = Object.freeze({ Handbook, Privacy });
})();
