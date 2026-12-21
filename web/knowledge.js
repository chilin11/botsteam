// Authenticated knowledge management. All model/user text uses safe DOM text APIs.
// Labels come from memory-labels.js; write results from memory-writes.js (server codes only).
(function () {
  "use strict";
  const labels = {
    zh: { project: "本项目：项目手册、团队知识、成员在本项目的经验", global: "我的全局偏好（所有 Bot 可见）", personal: "成员经验（跨项目）", all: "所有状态", recorded: "● Bot 记录（未验证）", candidate: "旧候选（不再提供）", validated: "✓ 你已确认", rejected: "已拒绝", stale: "▢ 已归档", search: "搜索标题/内容/别名", refresh: "检索 / 刷新",
      hint: "Bot 会自动记录和检索经验；你可以在这里查看来源、纠正或归档。手册每次都带上；团队知识按需查；成员经验跟着 Bot 走；全局偏好对所有 Bot 生效。“Bot 记录”未经验证，任务完成或模型自报的测试也不算验证；“已提供”只表示提供给了 Bot，不代表采用或成功。全局偏好跨项目共享，请勿写入项目隐私或密钥。",
      add: "新增或修正一条记录（保存即标记为 ✓ 你已确认）", title: "标题", content: "内容（最多 2000 字符）", evidence: "确认依据（可选，不要包含密钥）", aliases: "别名（可选，每行一项，最多 8 项）", aliasLabel: "检索别名", match: "关键词命中", kind: "类别", save: "保存（✓ 你已确认）", reset: "取消修正", archive: "归档停用", correct: "修正", revisions: "查看修订", empty: "此范围暂无匹配记忆。", loading: "加载中…", failure: "操作失败：", prev: "上一页", next: "下一页", replacing: "正在修正", history: "修订", access: "已提供", accessTimes: "次（不代表采用）",
      coreToggle: "放入项目手册：每次对话都提供给本项目所有 Bot（只放构建命令、代码目录等硬约定；格位有限，见项目手册）",
      summary: "一句话结论（可选，最多 120 字）", summaryPlaceholder: "一句话结论（可选，最多 120 字）：一句话说清结论；检索和随身要点会优先展示它", summaryEmpty: "留空时将用正文首句代替。", summaryTooLong: "一句话结论超过 120 字，请缩短后再保存（不会自动截断）。", summaryDrift: "正文已修改，结论还是旧的，请确认它仍然准确。", summaryStill: "结论仍然准确", summarySuggest: "顺手补写一句话结论（可选）。", addSummary: "＋补写一句话结论",
      setSummary: "设为随身 · 带结论", setTitle: "设为随身 · 仅标题", toTitle: "降为仅标题", toSummary: "升为带结论", unsetCore: "取消随身", confirm: "✓ 确认", openCore: "查看随身要点", archivedCore: "已归档：之后不再提供给 Bot，随身格位已释放；已有历史不会撤回。", unconfirmed: "（结果未确认，请刷新核对；不会自动重试）", helpful: "有用", helpfulCount: "有用反馈", outdated: "可能过时", missing: "引用的项目路径已不存在", unverified: "Bot 记录已超过 {n} 天未更新、未经确认", byBot: "由 Bot 记录", byUser: "由你添加或确认", legacy: "旧记录", pin: "放入项目手册", confirmPin: "确认并放入项目手册", unpin: "移出项目手册", viewLatest: "查看最新", rebase: "基于最新再改", discard: "放弃", openHandbook: "查看项目手册", replaced: "替换了较早的一条记录", learnedIn: "来源项目", deletedProject: "已删除或不可用的项目", environment: "执行来源（不代表验证）", unknownEnvironment: "未知（旧记录或用户填写），需核对适用条件" },
    en: { project: "This project: handbook, team knowledge, member experience here", global: "My global preferences (all Bots)", personal: "Member experience (all projects)", all: "All statuses", recorded: "● Bot record (unverified)", candidate: "Legacy candidate (no longer provided)", validated: "✓ Confirmed by you", rejected: "Rejected", stale: "▢ Archived", search: "Search title / content / aliases", refresh: "Search / Refresh",
      hint: "Bots record and retrieve experience on their own; here you can see where it came from, correct it or archive it. The handbook is always provided; team knowledge is looked up when relevant; member experience follows its Bot; global preferences apply to every Bot. Bot records are unverified, and task completion or model-reported tests are not verification. “Provided” only means a Bot received it, not that it was adopted or succeeded. Global preferences are shared across projects: keep project secrets and credentials out.",
      add: "Add or correct a record (saving marks it ✓ Confirmed by you)", title: "Title", content: "Content (up to 2000 characters)", evidence: "Confirmation evidence (optional, no secrets)", aliases: "Aliases (optional, one per line, up to 8)", aliasLabel: "Search aliases", match: "Keyword match", kind: "Category", save: "Save (✓ Confirmed by you)", reset: "Cancel correction", archive: "Archive", correct: "Correct", revisions: "View revision", empty: "No matching memories in this scope.", loading: "Loading…", failure: "Operation failed: ", prev: "Previous", next: "Next", replacing: "Correcting", history: "Revision", access: "Provided", accessTimes: "times (not adoption)",
      coreToggle: "Add to the project handbook: provided to every Bot of this project in every conversation (only conventions such as build commands or source folders; slots are limited, see the handbook)",
      summary: "One-line conclusion (optional, up to 120 characters)", summaryPlaceholder: "One-line conclusion (optional, up to 120 characters): state the conclusion in one sentence; search and core notes show it first", summaryEmpty: "Left empty, the first sentence of the text is used.", summaryTooLong: "The one-line conclusion is over 120 characters; shorten it before saving (it is never cut automatically).", summaryDrift: "The text changed but the conclusion is the old one; check that it is still accurate.", summaryStill: "The conclusion is still accurate", summarySuggest: "Consider adding a one-line conclusion (optional).", addSummary: "+ Add a one-line conclusion",
      setSummary: "Set as core · with conclusion", setTitle: "Set as core · title only", toTitle: "Downgrade to title only", toSummary: "Upgrade to with conclusion", unsetCore: "Remove from core", confirm: "✓ Confirm", openCore: "View core notes", archivedCore: "Archived: no longer provided to Bots and its core-note slot is released. Existing history is not withdrawn.", unconfirmed: " (outcome unconfirmed; refresh to check — nothing is retried)", helpful: "Useful", helpfulCount: "Marked useful", outdated: "Possibly outdated", missing: "Referenced project paths no longer exist", unverified: "Unconfirmed Bot record not updated for {n} days", byBot: "Recorded by a Bot", byUser: "Added or confirmed by you", legacy: "Legacy record", pin: "Add to handbook", confirmPin: "Confirm and add to handbook", unpin: "Remove from handbook", viewLatest: "View latest", rebase: "Edit on top of latest", discard: "Discard", openHandbook: "View handbook", replaced: "Replaces an earlier record", learnedIn: "Learned in project", deletedProject: "a deleted or unavailable project", environment: "Execution source (not verification)", unknownEnvironment: "Unknown (legacy or user-authored); check applicability" }
  };
  const KINDS = ["lesson", "rule", "decision", "preference", "convention"];
  const el = (tag, className, text) => { const node = document.createElement(tag); if (className) node.className = className; if (text !== undefined) node.textContent = text; return node; };
  const L = () => window.BotsTeamMemoryLabels, W = () => window.BotsTeamMemoryWrites;
  window.BotsTeamKnowledge = class {
    constructor(api, project, employees, language, employeeName) {
      this.api = api; this.project = project; this.employees = employees; this.language = language;
      this.employeeName = employee => (employeeName && employeeName(employee)) || employee.name;
      // editToken names one edit instance; beginCorrection/clearForm/reset retire it so late async replies are dropped.
      this.offset = 0; this.generation = 0; this.editToken = 0; this.replacement = null; this.bucketValue = "project"; this.saving = false;
    }
    english() { return this.language() === "en"; }
    text(key) { return (labels[this.language()] || labels.zh)[key] || key; }
    nameOf(id) { const member = this.employees().find(e => e.id === id); return member ? this.employeeName(member) : ""; }
    async json(url, options) {
      const response = await this.api(url, options);
      const data = await response.json();
      if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
      return data;
    }
    reset() { this.generation++; this.editToken++; this.offset = 0; this.replacement = null; this.bucketValue = "project"; this.rootProject = null; }
    build() {
      const root = document.getElementById("memories-list-view");
      if (!root) return;
      root.replaceChildren();
      root.classList.add("knowledge-manager");
      root.appendChild(el("p", "knowledge-hint", this.text("hint")));
      const project = window.BotsTeamMemoryProject, shared = { api: this.api, project: () => this.project()?.id || "", english: () => this.english(), employeeName: id => this.nameOf(id), onChange: () => { this.offset = 0; this.load(); } };
      this.handbook = project ? new project.Handbook(shared) : null; this.handbook?.mount(root);
      // Resolved lazily: a Bot's core notes replace the handbook while that Bot's experience is selected.
      const core = window.BotsTeamMemoryEmployeeCore;
      this.employeeCore = core ? new core.Panel({ ...shared, employee: () => this.employeeBucket(), privacy: () => this.privacy, onData: () => this.syncTiers() }) : null; this.employeeCore?.mount(root);
      this.privacy = project ? new project.Privacy(shared) : null; this.privacy?.mount(root);
      const toolbar = el("div", "knowledge-toolbar");
      this.bucket = el("select", "grok-select"); this.bucket.setAttribute("aria-label", this.text("project"));
      for (const [value, title] of [["project", this.text("project")], ["global", this.text("global")], ...this.employees().map(e => [e.id, `${this.employeeName(e)} · ${this.text("personal")}`])]) {
        const option = el("option", "", title); option.value = value; this.bucket.appendChild(option);
      }
      this.bucket.value = this.bucketValue;
      this.status = el("select", "grok-select"); this.status.setAttribute("aria-label", this.text("all"));
      for (const value of ["", "recorded", "validated", "candidate", "rejected", "stale"]) { const option = el("option", "", this.text(value || "all")); option.value = value; this.status.appendChild(option); }
      this.query = el("input", "grok-input"); this.query.type = "search"; this.query.placeholder = this.text("search"); this.query.maxLength = 256; this.query.setAttribute("aria-label", this.text("search"));
      const search = this.button("refresh", () => { this.offset = 0; this.load(); });
      toolbar.append(this.bucket, this.status, this.query, search); root.appendChild(toolbar);
      this.bucket.addEventListener("change", () => { this.bucketValue = this.bucket.value; this.offset = 0; this.clearForm(); this.syncPanels(); this.reloadPanels(); this.load(); });
      this.status.addEventListener("change", () => { this.offset = 0; this.load(); });
      this.query.addEventListener("keydown", event => { if (event.key === "Enter") { event.preventDefault(); this.offset = 0; this.load(); } });
      this.feedback = el("p", "knowledge-feedback"); this.feedback.setAttribute("role", "status"); root.appendChild(this.feedback);
      this.items = el("div", "knowledge-items"); root.appendChild(this.items);
      const paging = el("div", "knowledge-toolbar");
      this.prev = this.button("prev", () => { this.offset = Math.max(0, this.offset - 50); this.load(); });
      this.next = this.button("next", () => { this.offset += 50; this.load(); });
      paging.append(this.prev, this.next); root.appendChild(paging);
      this.editor = el("details", "knowledge-editor"); this.editor.appendChild(el("summary", "", this.text("add")));
      const form = el("form", "knowledge-form");
      this.title = el("input", "grok-input"); this.title.placeholder = this.text("title"); this.title.maxLength = 256; this.title.required = true;
      // No maxLength: a pasted long conclusion is counted and blocked, never silently cut.
      const summaryField = el("div", "knowledge-summary-field"); this.summary = el("input", "grok-input"); this.summary.type = "text"; this.summary.placeholder = this.text("summaryPlaceholder");
      this.summaryCount = el("span", "knowledge-meta knowledge-summary-count"); this.summaryNote = el("p", "knowledge-meta knowledge-summary-note");
      this.summaryStillLabel = el("label", "knowledge-meta knowledge-summary-confirm"); this.summaryStill = el("input"); this.summaryStill.type = "checkbox"; this.summaryStillLabel.append(this.summaryStill, el("span", "", " " + this.text("summaryStill"))); this.summaryStillLabel.hidden = true;
      summaryField.append(this.summary, this.summaryCount, this.summaryNote, this.summaryStillLabel);
      this.content = el("textarea", "grok-input"); this.content.placeholder = this.text("content"); this.content.rows = 4; this.content.required = true;
      this.evidence = el("textarea", "grok-input"); this.evidence.placeholder = this.text("evidence"); this.evidence.rows = 2;
      this.kind = el("select", "grok-select"); this.kind.placeholder = this.text("kind");
      for (const value of [...KINDS, "core"]) { const option = el("option", "", value === "core" ? L()?.text("handbook", this.english()) || value : L()?.kind(value, this.english()) || value); option.value = value; if (value === "core") option.hidden = true; this.kind.appendChild(option); }
      this.kind.value = "lesson";
      this.aliases = el("textarea", "grok-input"); this.aliases.placeholder = this.text("aliases"); this.aliases.rows = 2; this.aliases.maxLength = 512;
      for (const input of [this.title, this.content, this.evidence, this.aliases, this.kind]) { input.setAttribute("aria-label", input.placeholder); form.appendChild(input); if (input === this.title) form.appendChild(summaryField); }
      this.summary.setAttribute("aria-label", this.text("summary"));
      for (const input of [this.summary, this.content]) input.addEventListener("input", () => this.syncSummary());
      this.summaryStill.addEventListener("change", () => this.syncSummary());
      // Only user-confirmed project facts can be in the handbook; the checkbox just sets kind=core.
      const coreLabel = el("label", "knowledge-meta knowledge-core-toggle"); this.core = el("input"); this.core.type = "checkbox";
      coreLabel.append(this.core, el("span", "", " " + this.text("coreToggle"))); form.appendChild(coreLabel);
      this.core.addEventListener("change", () => { this.setKind(this.core.checked ? "core" : (this.kind.value === "core" ? "lesson" : this.kind.value)); });
      const kindChanged = () => { this.core.checked = this.kind.value.trim() === "core"; };
      this.kind.addEventListener("input", kindChanged); this.kind.addEventListener("change", kindChanged);
      this.syncCore = () => { const project = this.replacement ? this.replacement.scope === "project" : this.bucket.value === "project"; coreLabel.hidden = !project; if (!project && this.core.checked) { this.core.checked = false; if (this.kind.value === "core") this.setKind("lesson"); } };
      this.bucket.addEventListener("change", () => this.syncCore()); this.syncCore();
      this.replaceLabel = el("span", "knowledge-meta"); form.appendChild(this.replaceLabel);
      this.save = el("button", "grok-btn grok-btn-primary", this.text("save")); this.save.type = "submit";
      form.append(this.save, this.button("reset", () => this.clearForm()));
      this.conflict = el("div", "memory-conflict"); this.conflict.setAttribute("role", "alert"); this.conflict.hidden = true; form.appendChild(this.conflict);
      form.addEventListener("submit", event => { event.preventDefault(); this.create(); });
      this.editor.appendChild(form); root.appendChild(this.editor);
      this.rootProject = this.project().id; this.syncSummary(); this.syncPanels();
    }
    employeeBucket() { const value = this.bucket?.value || this.bucketValue; return value && value !== "project" && value !== "global" ? value : ""; }
    // One quota block at a time: the handbook for the project, a Bot's core notes for that Bot.
    syncPanels() { const bot = !!this.employeeBucket() && !!this.employeeCore; if (this.handbook?.root) this.handbook.root.hidden = bot; this.employeeCore?.show(bot); }
    reloadPanels() { if (this.employeeCore && this.employeeBucket()) this.employeeCore.load(); else this.handbook?.load(); }
    syncTiers() { for (const sync of this.tierSyncs || []) sync(); }
    // Counter, drift prompt (text changed, old conclusion kept) and the legacy suggestion.
    syncSummary() {
      if (!this.summary || !W()?.summaryCheck) return null;
      const check = W().summaryCheck(this.replacement, this.form()), drift = check.drift || !!this.syncRequired;
      this.summaryCount.textContent = `${check.length}/${check.max}`; this.summaryCount.classList.toggle("is-over", check.tooLong);
      this.summaryStillLabel.hidden = !drift; if (!drift) this.summaryStill.checked = false;
      this.summaryNote.textContent = check.tooLong ? this.text("summaryTooLong") : drift ? this.text("summaryDrift") : check.suggest ? this.text("summarySuggest") : check.length ? "" : this.text("summaryEmpty");
      this.summaryNote.classList.toggle("is-warning", check.tooLong || drift);
      return { ...check, drift };
    }
    // Custom categories typed elsewhere stay selectable instead of being dropped.
    setKind(value) {
      const kind = String(value || "lesson").trim() || "lesson";
      if (this.kind.options && !Array.from(this.kind.options).some(option => option.value === kind)) { const option = el("option", "", L()?.kind(kind, this.english()) || kind); option.value = kind; this.kind.appendChild(option); }
      this.kind.value = kind;
    }
    button(key, action) { const button = el("button", "grok-btn grok-btn-subtle", this.text(key)); button.type = "button"; button.addEventListener("click", action); return button; }
    owner() {
      if (this.bucket.value === "project") return { project_id: this.project().id, scope: "project" };
      if (this.bucket.value === "global") return { project_id: "", scope: "global" };
      return { project_id: "", scope: "employee", employee_id: this.bucket.value };
    }
    clearForm() { this.editToken++; this.replacement = null; this.syncRequired = false; for (const node of [this.title, this.summary, this.content, this.evidence, this.aliases]) if (node) node.value = ""; if (this.summaryStill) this.summaryStill.checked = false; this.setKind("lesson"); if (this.core) this.core.checked = false; this.syncCore?.(); this.replaceLabel.textContent = ""; this.hideConflict(); this.syncSummary(); }
    hideConflict() { if (this.conflict) { this.conflict.replaceChildren(); this.conflict.hidden = true; } }
    async refresh() {
      if (!this.project()) return;
      if (this.rootProject !== this.project().id || this.builtLanguage !== this.language()) { this.build(); this.builtLanguage = this.language(); }
      this.syncPanels(); this.reloadPanels(); this.privacy?.load();
      await this.load();
    }
    async load() {
      const generation = ++this.generation, projectID = this.project().id;
      const params = new URLSearchParams(this.owner());
      // A project view includes both project and project-local role/task facts.
      if (this.bucket.value === "project") params.delete("scope");
      if (this.bucket.value !== "project" && this.bucket.value !== "global") params.set("all_projects", "true");
      params.set("verification", this.status.value); params.set("q", this.query.value); params.set("offset", String(this.offset));
      this.feedback.textContent = this.text("loading");
      try {
        const memories = await this.json(`/api/memories?${params}`);
        if (generation !== this.generation || projectID !== this.project()?.id) return;
        this.items.replaceChildren(); this.tierSyncs = [];
        if (!memories.length) this.items.appendChild(el("p", "", this.text("empty")));
        memories.forEach(memory => this.items.appendChild(this.card(memory, generation, true)));
        this.prev.disabled = this.offset === 0; this.next.disabled = memories.length < 50;
        this.feedback.textContent = "";
      } catch (error) { if (generation === this.generation) this.feedback.textContent = this.text("failure") + error.message; }
    }
    async showReference(id, revision, intent = "") {
      const projectID = this.project()?.id;
      if (!projectID) return;
      if (this.rootProject !== projectID) this.build();
      const generation = ++this.generation;
      this.feedback.textContent = this.text("loading");
      try {
        const memory = await this.json(`/api/memories/${encodeURIComponent(id)}?project_id=${encodeURIComponent(projectID)}`);
        if (generation !== this.generation || projectID !== this.project()?.id) return;
        this.tierSyncs = []; this.items.replaceChildren(this.card(memory, generation));
        const en = this.english(), active = ["recorded", "validated"].includes(memory.verification);
        let note = en ? `Provided reference r${revision}; current r${memory.revision}. Archiving stops future recall, not existing history or in-flight work.` : `当时提供 r${revision}；当前 r${memory.revision}。归档只停止后续召回，不撤回已有历史或正在执行的步骤。`;
        if (intent === "correct" && active) { this.beginCorrection(memory); note += en ? " Correct it below; saving checks the current revision." : " 请在下方修正；保存时会核对当前版本。"; }
        if (intent === "archive" && active) note += en ? " If it is indeed outdated, choose Archive." : " 如确认已过时，可点【归档停用】。";
        this.feedback.textContent = note;
      } catch (error) { if (generation === this.generation) this.feedback.textContent = this.text("failure") + error.message; }
    }
    beginCorrection(memory, focusSummary = false) {
      this.hideConflict(); this.editToken++; this.syncRequired = false; this.summaryStill.checked = false;
      this.replacement = memory; this.title.value = memory.title; this.summary.value = memory.summary || ""; this.content.value = memory.content; this.setKind(memory.kind); this.core.checked = memory.kind === "core"; this.syncCore(); this.evidence.value = ""; this.aliases.value = (memory.aliases || []).join("\n");
      this.replaceLabel.textContent = `${this.text("replacing")}: ${memory.title} (r${memory.revision})`; this.editor.open = true; this.syncSummary(); (focusSummary ? this.summary : this.content).focus?.();
    }
    // Core-note tier moves (CAS, never confirming) and the separate “✓ Confirm” for one employee record.
    tierActions(memory, generation, actions, lock, locked) {
      const en = this.english(), C = () => window.BotsTeamMemoryEmployeeCore, from = ["summary", "title"].includes(memory.pin_tier) ? memory.pin_tier : "";
      const moves = from === "summary" ? [["toTitle", "title"], ["unsetCore", ""]] : from === "title" ? [["toSummary", "summary"], ["unsetCore", ""]] : [["setSummary", "summary"], ["setTitle", "title"]];
      const why = el("span", "knowledge-meta knowledge-tier-reason"); why.hidden = true;
      const tiers = moves.map(([key, to]) => { const action = this.button(key, () => this.act(memory, generation, lock, () => W().tier(this.api, memory, to), data => C()?.tierMessage(to, data.revision, en) || "")); actions.append(action); return [action, to]; });
      if (memory.verification === "recorded") actions.append(this.button("confirm", () => this.act(memory, generation, lock, () => W().confirm(this.api, memory), data => C()?.confirmMessage(data.revision, en) || "")));
      actions.append(why);
      // Disabled with a reason when the target tier is full (from the loaded core-notes block of the same Bot).
      return () => {
        const capacity = this.employeeCore?.capacity(), reasons = [];
        for (const [action, to] of tiers) {
          const check = capacity?.employee === memory.employee_id && C() ? C().room(capacity, from, to, en) : { ok: true, reason: "" };
          action.disabled = locked() || !check.ok; action.title = check.reason || ""; if (check.reason && !reasons.includes(check.reason)) reasons.push(check.reason);
        }
        why.textContent = reasons.join(en ? "; " : "；"); why.hidden = !reasons.length;
      };
    }
    // Single flight per card; the server decides. A success or 409 refreshes list and block; nothing is retried.
    async act(memory, generation, lock, request, success) {
      const en = this.english(); lock(true);
      try {
        const result = await request();
        if (generation !== this.generation) return;
        const outcome = W().outcome(result, en, id => this.nameOf(id), { employee: this.nameOf(memory.employee_id) }), changed = result.ok && outcome.code === "replaced";
        if (changed) window.BotsTeamMemoryBar?.reset();
        if (changed || result.status === 409) { this.reloadPanels(); await this.load(); } else lock(false);
        this.feedback.textContent = changed ? success(result.data) || outcome.message : outcome.message;
        if (outcome.conflict?.reason === "employee_core_limit" && this.employeeCore?.root && !this.employeeCore.root.hidden) this.feedback.appendChild(this.button("openCore", () => { this.employeeCore.root.scrollIntoView?.({ block: "start" }); this.employeeCore.load(); }));
      } catch (error) { if (generation === this.generation) { this.feedback.textContent = this.text("failure") + error.message + this.text("unconfirmed"); lock(false); } }
    }
    // listed: the list endpoint always resolves source names, so a missing one there means the project is gone.
    // Detail replies may not carry the name; absence there is unknown, never asserted as deleted.
    card(memory, generation, listed = false) {
      const en = this.english(), card = el("article", `knowledge-card memory-${memory.verification}`);
      const role = memory.scope === "employee" ? this.nameOf(memory.employee_id) : "";
      card.appendChild(el("strong", "", memory.title));
      const active = ["recorded", "validated"].includes(memory.verification), summary = typeof memory.summary === "string" ? memory.summary.trim() : "";
      // The card shows the authored conclusion only; without one it offers to write it (the text is right below).
      if (summary) card.appendChild(el("p", "knowledge-summary", summary));
      else if (active) { const add = el("button", "text-btn knowledge-summary-add", this.text("addSummary")); add.type = "button"; add.addEventListener("click", () => this.beginCorrection(memory, true)); card.appendChild(add); }
      const badges = el("div", "memory-bar-badges");
      if (active && L()?.tier) { const tier = L().tier(memory.pin_tier, en); if (tier) badges.appendChild(el("span", "memory-badge memory-tier", tier)); }
      for (const text of [L()?.scope(memory, en, role), ...(L()?.trust(memory, en) || []).map(badge => badge.text), L()?.kind(memory.kind, en)]) if (text) badges.appendChild(el("span", "memory-badge", text));
      card.appendChild(badges);
      const freshness = memory.freshness;
      if (freshness) {
        const reasons = [];
        if (freshness.missing_paths?.length) reasons.push(`${this.text("missing")}: ${freshness.missing_paths.join(" · ")}`);
        if (freshness.unverified_days) reasons.push(this.text("unverified").replace("{n}", String(freshness.unverified_days)));
        card.appendChild(el("p", "knowledge-meta knowledge-stale", `⚠ ${this.text("outdated")}: ${reasons.join("；")}`));
      }
      const source = memory.source === "bot" ? this.text("byBot") : ["user", "user_review"].includes(memory.source) ? this.text("byUser") : this.text("legacy");
      const access = (memory.access_count || 0) > 0 ? ` · ${this.text("access")} ${memory.access_count} ${this.text("accessTimes")}` : "";
      card.appendChild(el("p", "knowledge-meta", `r${memory.revision} · ${source}${access}`));
      if (memory.project_id && memory.scope === "employee") {
        const named = memory.source_project_name, known = listed || (named !== undefined && named !== "");
        const sourceName = named === "no-workspace" ? (en ? "No workspace chat" : "无目录私聊") : named || (known ? this.text("deletedProject") : "");
        if (sourceName) card.appendChild(el("p", "knowledge-meta", `${this.text("learnedIn")}: ${sourceName}`));
      }
      card.appendChild(el("p", "knowledge-meta", `${this.text("environment")}: ${memory.source_environment || this.text("unknownEnvironment")}`));
      card.appendChild(el("p", "knowledge-content", memory.content));
      if (memory.evidence) card.appendChild(el("p", "knowledge-meta", memory.evidence));
      if (memory.aliases?.length) card.appendChild(el("p", "knowledge-meta", `${this.text("aliasLabel")}: ${memory.aliases.join(" · ")}`));
      if (memory.retrieval?.method === "keyword") card.appendChild(el("p", "knowledge-meta", `${this.text("match")}: ${memory.retrieval.fields.join(" / ")} · ${memory.retrieval.matched_terms.join(" · ")}`));
      if (memory.replaces_id) card.appendChild(el("p", "knowledge-meta", `↳ ${this.text("replaced")}`));
      let locked = false, tierSync = null;
      const actions = el("div", "knowledge-toolbar"), lock = on => { locked = on; actions.querySelectorAll("button").forEach(b => { b.disabled = on; }); if (!on) tierSync?.(); };
      const review = async verification => {
        lock(true);
        try {
          const result = await W().request(this.api, `/api/memories/${encodeURIComponent(memory.id)}/review`, { method: "POST", body: { project_id: memory.project_id || "", revision: memory.revision, verification } });
          if (generation !== this.generation) return;
          const message = result.ok && verification === "stale" && result.data.code !== "unchanged" ? (memory.pin_tier ? this.text("archivedCore") : en ? "Archived: no longer provided to Bots. Existing history is not withdrawn." : "已归档：之后不再提供给 Bot；已有历史不会撤回。") : W().outcome(result, en, id => this.nameOf(id)).message;
          if (result.ok) { window.BotsTeamMemoryBar?.reset(); await this.load(); this.reloadPanels(); } else lock(false);
          this.feedback.textContent = message;
        } catch (error) { if (generation === this.generation) { this.feedback.textContent = this.text("failure") + error.message; lock(false); } }
      };
      if (active) {
        const helpful = this.button("helpful", async () => {
          helpful.disabled = true;
          try {
            const updated = await this.json(`/api/memories/${encodeURIComponent(memory.id)}/helpful`, { method: "POST", body: { project_id: this.project()?.id || "" } });
            if (generation === this.generation) helpful.textContent = `${this.text("helpful")} · ${updated.helpful_count || 0}`;
          } catch (error) { if (generation === this.generation) { this.feedback.textContent = this.text("failure") + error.message; helpful.disabled = false; } }
        });
        if (memory.helpful_count) helpful.textContent = `${this.text("helpful")} · ${memory.helpful_count}`;
        helpful.title = this.text("helpfulCount");
        actions.append(helpful);
      }
      if (["recorded", "validated", "candidate"].includes(memory.verification)) actions.append(this.button("archive", () => review("stale")));
      if (active) actions.append(this.button("correct", () => this.beginCorrection(memory)));
      if (active && memory.scope === "employee" && W()?.tier) { tierSync = this.tierActions(memory, generation, actions, lock, () => locked); tierSync(); (this.tierSyncs ||= []).push(tierSync); }
      if (active && memory.scope === "project" && W()) {
        const inHandbook = memory.kind === "core" && memory.verification === "validated";
        actions.append(this.button(inHandbook ? "unpin" : memory.verification === "validated" ? "pin" : "confirmPin", async () => {
          lock(true);
          try {
            const result = await W().pin(this.api, memory, !inHandbook);
            if (generation !== this.generation) return;
            const message = W().outcome(result, en, id => this.nameOf(id)).message;
            if (result.ok) { window.BotsTeamMemoryBar?.reset(); await this.load(); this.reloadPanels(); } else lock(false);
            this.feedback.textContent = message;
          } catch (error) { if (generation === this.generation) { this.feedback.textContent = this.text("failure") + error.message; lock(false); } }
        }));
      }
      const revision = el("input", "grok-input knowledge-revision"); revision.type = "number"; revision.min = "1"; revision.max = String(memory.revision); revision.value = String(memory.revision); revision.setAttribute("aria-label", this.text("history"));
      const history = el("pre", "knowledge-history"); history.hidden = true;
      actions.append(revision, this.button("revisions", async () => {
        try {
          const data = await this.json(`/api/memories/${encodeURIComponent(memory.id)}/revisions/${encodeURIComponent(revision.value)}?project_id=${encodeURIComponent(memory.project_id || "")}`);
          if (generation !== this.generation) return;
          const trust = (L()?.trust(data, en) || []).map(badge => badge.text).join(" ");
          history.textContent = `r${data.revision} · ${trust}\n${data.title}${data.summary ? `\n${this.text("summary")}: ${data.summary}` : ""}\n\n${data.content}${data.evidence ? "\n\n" + data.evidence : ""}${data.aliases?.length ? "\n" + this.text("aliasLabel") + ": " + data.aliases.join(" · ") : ""}`;
          history.hidden = false;
        }
        catch (error) { if (generation === this.generation) this.feedback.textContent = this.text("failure") + error.message; }
      }));
      card.append(actions, history); return card;
    }
    form() { return { title: this.title.value, summary: this.summary?.value ?? "", content: this.content.value, evidence: this.evidence.value, aliases: this.aliases.value, kind: this.kind.value, confirm: true }; }
    // Single flight. The server's result code decides the message; 409 keeps the input.
    async create() {
      if (this.saving || this.save.disabled) return;
      const projectID = this.project().id, generation = this.generation, editToken = this.editToken, replacement = this.replacement, en = this.english(), form = this.form();
      const check = this.syncSummary();
      if (check?.tooLong) { this.feedback.textContent = this.text("summaryTooLong"); this.summary.focus?.(); return; }
      if (check?.drift && !this.summaryStill.checked) { this.feedback.textContent = this.text("summaryDrift"); this.summary.focus?.(); return; }
      const summary = String(form.summary).trim(), confirmed = !!check?.drift && this.summaryStill.checked;
      const plan = W().plan(replacement, form);
      const owner = replacement ? { project_id: replacement.project_id || "", employee_id: replacement.employee_id || "", scope: replacement.scope } : this.owner();
      this.saving = true; this.save.disabled = true; this.hideConflict();
      try {
        const result = plan.kind === "metadata" ? await W().request(this.api, plan.url, { method: "PATCH", body: plan.body })
          : await W().request(this.api, "/api/memories", { method: "POST", body: { ...owner, title: form.title, content: form.content, evidence: form.evidence, aliases: W().aliasList(form.aliases), kind: form.kind, summary, ...(confirmed ? { summary_confirmed: true } : {}), confirm: true, replaces_id: replacement?.id || "", ...(replacement ? { expected_revision: replacement.revision } : {}) } });
        if (projectID !== this.project()?.id || generation !== this.generation) return;
        const outcome = W().outcome(result, en, id => this.nameOf(id)), current = editToken === this.editToken; // the user may have started another edit meanwhile
        if (outcome.code === "conflict") { if (current) this.showConflict(outcome, replacement); this.feedback.textContent = outcome.message; return; }
        if (outcome.code === "invalid" && current) { if (outcome.reason === "summary_sync_required") this.syncRequired = true; this.syncSummary(); if (outcome.reason.startsWith("summary_")) this.summary.focus?.(); }
        if (["created", "replaced", "unchanged"].includes(outcome.code)) { if (outcome.code !== "unchanged") window.BotsTeamMemoryBar?.reset(); if (current) this.clearForm(); this.offset = 0; await this.load(); this.reloadPanels(); }
        this.feedback.textContent = outcome.message;
      } catch (error) { if (generation === this.generation) this.feedback.textContent = `${this.text("failure")}${error.message}${this.text("unconfirmed")}`; }
      finally { this.saving = false; this.save.disabled = false; }
    }
    // 409: show the server's version and let the user decide. Nothing is overwritten.
    showConflict(outcome, replacement) {
      const en = this.english(), box = this.conflict, preview = el("pre", "knowledge-history"); preview.hidden = true;
      box.replaceChildren(el("p", "", outcome.message)); box.hidden = false;
      const actions = el("div", "knowledge-toolbar");
      const latest = async () => this.json(`/api/memories/${encodeURIComponent(replacement.id)}?project_id=${encodeURIComponent(replacement.project_id || this.project()?.id || "")}`);
      const limit = ["core_limit", "employee_core_limit"].includes(outcome.conflict.reason);
      if (replacement && !limit) {
        actions.append(this.button("viewLatest", async () => {
          try { const memory = await latest(); preview.textContent = `r${memory.revision} · ${(L()?.trust(memory, en) || []).map(badge => badge.text).join(" ")}\n${memory.title}\n\n${memory.content}`; preview.hidden = false; }
          catch (error) { preview.textContent = this.text("failure") + error.message; preview.hidden = false; }
        }));
        if (outcome.conflict.reason !== "inactive") actions.append(this.button("rebase", async () => {
          // Only the edit that hit the conflict may be rebased: same project, view generation, target and edit instance.
          const scope = { project: this.project()?.id, generation: this.generation, targetID: replacement.id, editToken: this.editToken };
          const owns = () => scope.project === this.project()?.id && scope.generation === this.generation && scope.targetID === this.replacement?.id && scope.editToken === this.editToken;
          if (!owns()) return;
          try {
            const memory = await latest();
            if (!owns() || memory?.id !== scope.targetID) return; // a late reply never retargets the current form
            if (!["recorded", "validated"].includes(memory.verification)) { preview.textContent = en ? "The latest version is archived; it cannot be edited." : "最新版本已归档，不能再修改。"; preview.hidden = false; return; }
            this.replacement = memory; this.syncCore(); this.syncRequired = false; this.summaryStill.checked = false; this.syncSummary(); // re-compare with the latest text and conclusion; an old tick never carries over
            this.replaceLabel.textContent = en ? `Editing on top of latest r${memory.revision} (your input is kept)` : `基于最新 r${memory.revision} 修改（你的输入已保留）`;
            this.hideConflict(); this.feedback.textContent = en ? `Switched to latest r${memory.revision}. Check your edit, then save again.` : `已切换到最新 r${memory.revision}，请核对后再保存。`;
          } catch (error) { if (owns()) { preview.textContent = this.text("failure") + error.message; preview.hidden = false; } }
        }));
      }
      if (outcome.conflict.reason === "employee_core_limit" && this.employeeCore?.root && !this.employeeCore.root.hidden) actions.append(this.button("openCore", () => { this.employeeCore.root.scrollIntoView?.({ block: "start" }); this.employeeCore.load(); }));
      if (outcome.conflict.reason === "core_limit" && this.handbook) actions.append(this.button("openHandbook", () => { this.handbook.root?.scrollIntoView?.({ block: "start" }); this.handbook.load(); }));
      actions.append(this.button("discard", () => { this.clearForm(); this.feedback.textContent = ""; this.load(); }));
      box.append(actions, preview);
    }
  };
})();
