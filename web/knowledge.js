// Authenticated knowledge management. All model/user text uses safe DOM text APIs.
(function () {
  "use strict";
  const labels = {
    zh: { project: "当前项目（含角色经验）", global: "通用事实（所有 Bot 可见）", personal: "跨项目岗位经验", all: "所有状态", recorded: "Bot 已记录（未独立验证）", candidate: "旧候选（不召回）", validated: "用户或独立确认（见依据）", rejected: "已拒绝", stale: "已归档", search: "搜索标题/内容/别名", refresh: "检索 / 刷新", hint: "Bot 按需自主记录与检索，无需你确认或管理。已记录不代表独立验证；任务完成和模型自报的测试也不是验证。下方管理为可选功能。通用事实跨项目共享，请勿包含项目隐私或密钥。召回送达仅统计工具返回，不代表采用或成功。", add: "用户管理（可选）：新增 / 修正已确认事实", title: "标题", content: "事实内容（最多 2000 字符）", evidence: "确认依据（可选，不要包含密钥）", aliases: "别名（可选，每行一项，最多 8 项）", aliasLabel: "检索别名", match: "关键词命中", kind: "类型，例如 lesson / rule", save: "保存用户确认的事实", reset: "取消修正", archive: "归档停用", correct: "用户修正（可选）", revisions: "查看修订", empty: "此范围暂无匹配记忆。", loading: "加载中…", failure: "操作失败：", prev: "上一页", next: "下一页", source: "来源", role: "角色", saved: "已保存。Bot 按需检索已记录或已确认事实，无需审核。", replacing: "正在修正", history: "修订", conv: "来源对话", access: "召回送达" },
    en: { project: "Current project (all roles)", global: "Generic facts (all bots)", personal: "Cross-project role facts", all: "All statuses", recorded: "Bot-recorded (not independently verified)", candidate: "Legacy candidate (not recalled)", validated: "User or independently confirmed (see evidence)", rejected: "Rejected", stale: "Archived", search: "Search title / content / aliases", refresh: "Search / Refresh", hint: "Bots autonomously record and retrieve relevant facts on demand; you never need to approve or manage memory. Recorded does not mean independently verified, and task completion or model-reported tests are not verification. Management below is optional. Generic facts are shared across projects: exclude private facts and credentials. Recall deliveries count tool results, not adoption or success.", add: "Optional user management: add / correct a confirmed fact", title: "Title", content: "Fact (up to 2000 characters)", evidence: "Confirmation evidence (optional, no secrets)", aliases: "Aliases (optional, one per line, up to 8)", aliasLabel: "Search aliases", match: "Keyword match", kind: "Kind, e.g. lesson / rule", save: "Save user-confirmed fact", reset: "Cancel correction", archive: "Archive", correct: "Optional user correction", revisions: "View revision", empty: "No matching memories in this scope.", loading: "Loading…", failure: "Operation failed: ", prev: "Previous", next: "Next", source: "Source", role: "Role", saved: "Saved. Bots retrieve recorded or confirmed facts on demand; no review is needed.", replacing: "Correcting", history: "Revision", conv: "Thread", access: "Recall deliveries" }
  };
  // Core facts, freshness and "useful" feedback (shared memory contract for Pi and ACP Bots).
  Object.assign(labels.zh, { coreToggle: "核心事实：每次对话固定提供给本项目所有 Bot（只放源码位置、构建命令等关键约定）", coreBadge: "核心事实", helpful: "有用", helpfulCount: "有用反馈", outdated: "可能过时", missing: "引用的项目路径已不存在", unverified: "Bot 记录已超过 {n} 天未更新、未经确认" });
  Object.assign(labels.en, { coreToggle: "Core fact: always provided to every Bot of this project (only key conventions such as source location or build commands)", coreBadge: "Core fact", helpful: "Useful", helpfulCount: "Marked useful", outdated: "Possibly outdated", missing: "Referenced project paths no longer exist", unverified: "Unconfirmed Bot record not updated for {n} days" });
  const el = (tag, className, text) => { const node = document.createElement(tag); if (className) node.className = className; if (text !== undefined) node.textContent = text; return node; };
  window.BotsTeamKnowledge = class {
    constructor(api, project, employees, language, employeeName) {
      this.api = api; this.project = project; this.employees = employees; this.language = language;
      this.employeeName = employee => (employeeName && employeeName(employee)) || employee.name;
      this.offset = 0; this.generation = 0; this.replacement = null; this.bucketValue = "project";
    }
    text(key) { if (key === "project") return this.language() === "en" ? "Project records (user management)" : "项目全部记录（用户管理）"; return (labels[this.language()] || labels.zh)[key] || key; }
    async json(url, options) {
      const response = await this.api(url, options);
      const data = await response.json();
      if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
      return data;
    }
    reset() { this.generation++; this.offset = 0; this.replacement = null; this.bucketValue = "project"; this.rootProject = null; }
    build() {
      const root = document.getElementById("memories-list-view");
      if (!root) return;
      root.replaceChildren();
      root.classList.add("knowledge-manager");
      root.appendChild(el("p", "knowledge-hint", this.text("hint")));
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
      this.bucket.addEventListener("change", () => { this.bucketValue = this.bucket.value; this.offset = 0; this.clearForm(); this.load(); });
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
      this.content = el("textarea", "grok-input"); this.content.placeholder = this.text("content"); this.content.rows = 4; this.content.required = true;
      this.evidence = el("textarea", "grok-input"); this.evidence.placeholder = this.text("evidence"); this.evidence.rows = 2;
      this.kind = el("input", "grok-input"); this.kind.placeholder = this.text("kind"); this.kind.maxLength = 64; this.kind.value = "lesson";
      this.aliases = el("textarea", "grok-input"); this.aliases.placeholder = this.text("aliases"); this.aliases.rows = 2; this.aliases.maxLength = 512;
      for (const input of [this.title, this.content, this.evidence, this.aliases, this.kind]) { input.setAttribute("aria-label", input.placeholder); form.appendChild(input); }
      // Only user-confirmed project facts can be core; the checkbox just sets kind=core.
      const coreLabel = el("label", "knowledge-meta knowledge-core-toggle"); this.core = el("input"); this.core.type = "checkbox";
      coreLabel.append(this.core, el("span", "", " " + this.text("coreToggle"))); form.appendChild(coreLabel);
      this.core.addEventListener("change", () => { this.kind.value = this.core.checked ? "core" : (this.kind.value === "core" ? "lesson" : this.kind.value); });
      this.kind.addEventListener("input", () => { this.core.checked = this.kind.value.trim() === "core"; });
      this.syncCore = () => { const project = this.replacement ? this.replacement.scope === "project" : this.bucket.value === "project"; coreLabel.hidden = !project; if (!project && this.core.checked) { this.core.checked = false; if (this.kind.value === "core") this.kind.value = "lesson"; } };
      this.bucket.addEventListener("change", () => this.syncCore()); this.syncCore();
      this.replaceLabel = el("span", "knowledge-meta"); form.appendChild(this.replaceLabel);
      this.save = el("button", "grok-btn grok-btn-primary", this.text("save")); this.save.type = "submit";
      form.append(this.save, this.button("reset", () => this.clearForm()));
      form.addEventListener("submit", event => { event.preventDefault(); this.create(); });
      this.editor.appendChild(form); root.appendChild(this.editor);
      this.rootProject = this.project().id;
    }
    button(key, action) { const button = el("button", "grok-btn grok-btn-subtle", this.text(key)); button.type = "button"; button.addEventListener("click", action); return button; }
    owner() {
      if (this.bucket.value === "project") return { project_id: this.project().id, scope: "project" };
      if (this.bucket.value === "global") return { project_id: "", scope: "global" };
      return { project_id: "", scope: "employee", employee_id: this.bucket.value };
    }
    clearForm() { this.replacement = null; for (const node of [this.title, this.content, this.evidence, this.aliases]) node.value = ""; this.kind.value = "lesson"; if (this.core) this.core.checked = false; this.syncCore?.(); this.replaceLabel.textContent = ""; }
    async refresh() {
      if (!this.project()) return;
      if (this.rootProject !== this.project().id || this.builtLanguage !== this.language()) { this.build(); this.builtLanguage = this.language(); }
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
        this.items.replaceChildren();
        if (!memories.length) this.items.appendChild(el("p", "", this.text("empty")));
        memories.forEach(memory => this.items.appendChild(this.card(memory, generation)));
        this.prev.disabled = this.offset === 0; this.next.disabled = memories.length < 50;
        this.feedback.textContent = "";
      } catch (error) { if (generation === this.generation) this.feedback.textContent = this.text("failure") + error.message; }
    }
    async showReference(id, revision) {
      const projectID = this.project()?.id;
      if (!projectID) return;
      if (this.rootProject !== projectID) this.build();
      const generation = ++this.generation;
      this.feedback.textContent = this.text("loading");
      try {
        const memory = await this.json(`/api/memories/${encodeURIComponent(id)}?project_id=${encodeURIComponent(projectID)}`);
        if (generation !== this.generation || projectID !== this.project()?.id) return;
        this.items.replaceChildren(this.card(memory, generation));
        this.feedback.textContent = this.language() === "en" ? `Provided reference r${revision}; current r${memory.revision}. Archiving stops future recall, not existing history or in-flight work.` : `当时提供 r${revision}；当前 r${memory.revision}。归档只停止后续召回，不撤回已有历史或正在执行的步骤。`;
      } catch (error) { if (generation === this.generation) this.feedback.textContent = this.text("failure") + error.message; }
    }
    card(memory, generation) {
      const card = el("article", `knowledge-card memory-${memory.verification}`);
      card.appendChild(el("strong", "", `${memory.kind === "core" && memory.scope === "project" ? this.text("coreBadge") + " · " : ""}${this.text(memory.verification)} · ${memory.title}`));
      const freshness = memory.freshness;
      if (freshness) {
        const reasons = [];
        if (freshness.missing_paths?.length) reasons.push(`${this.text("missing")}: ${freshness.missing_paths.join(" · ")}`);
        if (freshness.unverified_days) reasons.push(this.text("unverified").replace("{n}", String(freshness.unverified_days)));
        card.appendChild(el("p", "knowledge-meta knowledge-stale", `⚠ ${this.text("outdated")}: ${reasons.join("；")}`));
      }
      const role = this.employees().find(e => e.id === memory.employee_id);
      const convMeta = memory.conversation_id ? ` · ${this.text("conv")}: ${memory.conversation_id}` : "";
      const accessMeta = (memory.access_count || 0) > 0 ? ` · ${this.text("access")}: ${memory.access_count}` : "";
      card.appendChild(el("p", "knowledge-meta", `${memory.scope}${role ? " / " + this.employeeName(role) : ""} · ${memory.kind} · r${memory.revision} · ${this.text("source")}: ${memory.source || "legacy"}${memory.source_task_id ? " / " + memory.source_task_id : ""}${convMeta}${accessMeta}`));
	      if (memory.project_id) {
	        const sourceName = memory.source_project_name === "no-workspace" ? (this.language() === "en" ? "No workspace chat" : "无目录私聊") : memory.source_project_name;
	        card.appendChild(el("p", "knowledge-meta", `${this.language() === "en" ? "Learned in project" : "来源项目"}: ${sourceName ? sourceName + " · " : ""}${memory.project_id}`));
	      }
	      const environment = memory.source_environment || (this.language() === "en" ? "Unknown (legacy or user-authored); check applicability" : "未知（旧记录或用户填写），需核对适用条件");
	      card.appendChild(el("p", "knowledge-meta", `${this.language() === "en" ? "Execution source (not verification)" : "执行来源（不代表验证）"}: ${environment}`));
      card.appendChild(el("p", "knowledge-content", memory.content));
      if (memory.evidence) card.appendChild(el("p", "knowledge-meta", memory.evidence));
      if (memory.aliases?.length) card.appendChild(el("p", "knowledge-meta", `${this.text("aliasLabel")}: ${memory.aliases.join(" · ")}`));
      if (memory.retrieval?.method === "keyword") card.appendChild(el("p", "knowledge-meta", `${this.text("match")}: ${memory.retrieval.fields.join(" / ")} · ${memory.retrieval.matched_terms.join(" · ")}`));
      if (memory.replaces_id) card.appendChild(el("p", "knowledge-meta", `↳ ${memory.replaces_id}`));
      const actions = el("div", "knowledge-toolbar");
      const review = async verification => {
        actions.querySelectorAll("button").forEach(b => { b.disabled = true; });
        try {
          await this.json(`/api/memories/${encodeURIComponent(memory.id)}/review`, { method: "POST", body: { project_id: memory.project_id || "", revision: memory.revision, verification } });
          if (generation === this.generation) await this.load();
        } catch (error) { if (generation === this.generation) { this.feedback.textContent = this.text("failure") + error.message; actions.querySelectorAll("button").forEach(b => { b.disabled = false; }); } }
      };
      if (["recorded", "validated"].includes(memory.verification)) {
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
      if (["recorded", "validated"].includes(memory.verification)) {
        actions.append(this.button("correct", () => {
          this.replacement = memory; this.title.value = memory.title; this.content.value = memory.content; this.kind.value = memory.kind; this.core.checked = memory.kind === "core"; this.syncCore(); this.evidence.value = ""; this.aliases.value = (memory.aliases || []).join("\n");
          this.replaceLabel.textContent = `${this.text("replacing")}: ${memory.id} (r${memory.revision})`; this.editor.open = true; this.content.focus();
        }));
      }
      const revision = el("input", "grok-input knowledge-revision"); revision.type = "number"; revision.min = "1"; revision.max = String(memory.revision); revision.value = String(memory.revision); revision.setAttribute("aria-label", this.text("history"));
      const history = el("pre", "knowledge-history"); history.hidden = true;
      actions.append(revision, this.button("revisions", async () => {
	        try {
	          const data = await this.json(`/api/memories/${encodeURIComponent(memory.id)}/revisions/${encodeURIComponent(revision.value)}?project_id=${encodeURIComponent(memory.project_id || "")}`);
	          if (generation !== this.generation) return;
	          history.textContent = `r${data.revision} · ${this.text(data.verification)}\n${data.title}\n\n${data.content}\n\n${this.text("source")}: ${data.source || "legacy"}${data.source_task_id ? " / " + data.source_task_id : ""}${data.evidence ? "\n" + data.evidence : ""}${data.aliases?.length ? "\n" + this.text("aliasLabel") + ": " + data.aliases.join(" · ") : ""}`;
	          history.hidden = false;
	        }
        catch (error) { if (generation === this.generation) this.feedback.textContent = this.text("failure") + error.message; }
      }));
      card.append(actions, history); return card;
    }
    async create() {
      if (this.save.disabled) return;
      const projectID = this.project().id, generation = this.generation;
      const replacement = this.replacement;
      const owner = replacement ? { project_id: replacement.project_id || "", employee_id: replacement.employee_id || "", scope: replacement.scope } : this.owner();
      this.save.disabled = true;
      try {
        await this.json("/api/memories", { method: "POST", body: { ...owner, title: this.title.value, content: this.content.value, evidence: this.evidence.value, aliases: this.aliases.value.split(/\r?\n/).map(value => value.trim()).filter(Boolean), kind: this.kind.value, replaces_id: replacement?.id || "", ...(replacement ? { expected_revision: replacement.revision } : {}) } });
        if (projectID !== this.project()?.id || generation !== this.generation) return;
        this.clearForm(); this.offset = 0; await this.load(); this.feedback.textContent = this.text("saved");
      } catch (error) { if (generation === this.generation) this.feedback.textContent = this.text("failure") + error.message; }
      finally { this.save.disabled = false; }
    }
  };
})();
