// Saved workflows: global, fixed Bot DAGs (bot1 → bot2 ∥ bot3 → bot4).
// A Loop freezes a snapshot and Go schedules each complete DAG run.
// This module owns the editor and read-only graph; Go owns validation and revisions.
(function () {
  "use strict";
  const MAX_STEPS = 8;
  const NODE_W = 172, NODE_H = 58, COL_GAP = 46, ROW_GAP = 12, LABEL_H = 22, PAD = 4;
  const SVG = "http://www.w3.org/2000/svg";
  const el = (tag, cls, text) => { const node = document.createElement(tag); if (cls) node.className = cls; if (text !== undefined) node.textContent = text; return node; };
  const svg = (tag, attrs) => { const node = document.createElementNS(SVG, tag); for (const [key, value] of Object.entries(attrs)) node.setAttribute(key, String(value)); return node; };
  let graphSequence = 0;

  // Column = dependency depth (0 = can start immediately); rows keep step order.
  function layout(steps) {
    const byKey = new Map(steps.map(step => [step.key, step])), depth = new Map();
    const visit = (step, seen) => {
      if (depth.has(step.key)) return depth.get(step.key);
      if (seen.has(step.key)) return 0; // malformed cycle: never loop; the server rejects it
      seen.add(step.key);
      let value = 0;
      for (const key of step.depends_on || []) { const dep = byKey.get(key); if (dep) value = Math.max(value, visit(dep, seen) + 1); }
      depth.set(step.key, value); return value;
    };
    const columns = [];
    steps.forEach((step, index) => { const d = visit(step, new Set()); (columns[d] ||= []).push({ step, index }); });
    const filled = columns.filter(Boolean), pos = new Map();
    filled.forEach((column, c) => column.forEach((item, r) => pos.set(item.step.key, { x: PAD + c * (NODE_W + COL_GAP), y: LABEL_H + PAD + r * (NODE_H + ROW_GAP), index: item.index })));
    const rows = Math.max(1, ...filled.map(column => column.length));
    return { columns: filled, pos, width: PAD * 2 + filled.length * NODE_W + Math.max(0, filled.length - 1) * COL_GAP, height: LABEL_H + PAD * 2 + rows * NODE_H + (rows - 1) * ROW_GAP };
  }

  // options: employee(id), name(emp), avatar(container, emp, size), english,
  // selected (step index), onSelect(index).
  function renderGraph(host, steps, options) {
    const english = !!options.english;
    host.replaceChildren();
    if (!steps.length) { host.appendChild(el("p", "wf-graph-empty", english ? "Add a step to see the flow." : "添加步骤后在这里显示流程图。")); return; }
    const model = layout(steps), canvas = el("div", "wf-graph"), id = `wf-arrow-${++graphSequence}`;
    canvas.style.width = `${model.width}px`; canvas.style.height = `${model.height}px`;
    const lines = svg("svg", { class: "wf-graph-edges", width: model.width, height: model.height, viewBox: `0 0 ${model.width} ${model.height}`, "aria-hidden": "true", focusable: "false" });
    const marker = svg("marker", { id, viewBox: "0 0 8 8", refX: 7, refY: 4, markerWidth: 7, markerHeight: 7, orient: "auto-start-reverse" });
    marker.appendChild(svg("path", { d: "M0 0 8 4 0 8Z", class: "wf-graph-arrow" }));
    const defs = svg("defs", {}); defs.appendChild(marker); lines.appendChild(defs);
    model.columns.forEach((column, c) => {
      const label = el("span", "wf-graph-stage", english ? `Stage ${c + 1}${column.length > 1 ? " · parallel" : ""}` : `第 ${c + 1} 段${column.length > 1 ? " · 并行" : ""}`);
      label.style.left = `${PAD + c * (NODE_W + COL_GAP)}px`; label.style.width = `${NODE_W}px`;
      canvas.appendChild(label);
    });
    for (const step of steps) {
      const to = model.pos.get(step.key);
      for (const key of step.depends_on || []) {
        const from = model.pos.get(key); if (!from || !to) continue;
        const x1 = from.x + NODE_W, y1 = from.y + NODE_H / 2, x2 = to.x - 2, y2 = to.y + NODE_H / 2, bend = Math.max(18, (x2 - x1) / 2);
        lines.appendChild(svg("path", { d: `M${x1} ${y1} C${x1 + bend} ${y1} ${x2 - bend} ${y2} ${x2} ${y2}`, class: "wf-graph-edge", "marker-end": `url(#${id})` }));
      }
    }
    canvas.appendChild(lines);
    for (const step of steps) {
      const p = model.pos.get(step.key), emp = options.employee(step.employee_id), node = el(options.onSelect ? "button" : "div", "wf-graph-node");
      if (options.onSelect) { node.type = "button"; node.addEventListener("click", () => options.onSelect(p.index)); }
      node.style.left = `${p.x}px`; node.style.top = `${p.y}px`; node.style.width = `${NODE_W}px`; node.style.height = `${NODE_H}px`;
      node.dataset.missing = String(!emp && !!step.employee_id);
      if (options.selected === p.index) node.setAttribute("aria-current", "true");
      const avatar = el("span", "wf-graph-avatar"); options.avatar(avatar, emp || { id: step.employee_id }, 26);
      const text = el("span", "wf-graph-text"), who = emp ? options.name(emp) : step.employee_id ? (english ? "Missing Bot" : "Bot 不存在") : (english ? "Choose a Bot" : "未选择 Bot");
      text.append(el("span", "wf-graph-who", who), el("span", "wf-graph-title", step.title || (english ? "Untitled step" : "未命名步骤")));
      node.title = `${p.index + 1}. ${who} · ${step.title || ""}`;
      node.append(el("span", "wf-graph-index", String(p.index + 1)), avatar, text);
      canvas.appendChild(node);
    }
    host.appendChild(canvas);
  }

  const blank = () => ({ id: "", name: "", description: "", revision: 0, steps: [] });
  const clone = value => JSON.parse(JSON.stringify(value));
  const stepBody = step => ({ key: step.key, employee_id: step.employee_id, title: step.title.trim(), depends_on: step.depends_on || [] });
  const comparable = flow => JSON.stringify({ name: flow.name.trim(), description: flow.description.trim(), steps: flow.steps.map(stepBody) });

  class Manager {
    // options: api, language(), employees(), name(emp), avatar(container, emp, size), notice, onChange(list)
    constructor(options) { this.options = options; this.list = []; this.draft = blank(); this.saved = comparable(this.draft); this.busy = false; this.loaded = false; this.sequence = 0; this.focusStep = -1; }
    get english() { return this.options.language() === "en"; }
    text(zh, en) { return this.english ? en : zh; }
    employee(id) { return this.options.employees().find(emp => emp.id === id); }
    workers() { return this.options.employees().filter(emp => emp.role !== "leader" && window.BotsTeamTargets.available(emp)); }
    get dirty() { return comparable(this.draft) !== this.saved; }
    canDiscard() { return !this.dirty || confirm(this.text("放弃尚未保存的工作流修改？", "Discard unsaved workflow changes?")); }
    // After a confirmed discard: reopen shows the saved version, not the abandoned draft.
    revert() { if (!this.dirty || this.busy) return; this.select(this.list.find(flow => flow.id === this.draft.id) || this.list[0] || null, true); }
    async json(url, options) {
      const response = await this.options.api(url, options), data = await response.json().catch(() => ({}));
      if (!response.ok) throw Object.assign(new Error(data.error || `HTTP ${response.status}`), { status: response.status });
      return data;
    }
    mount(root) {
      if (this.root === root && this.mountedLang === this.options.language()) { this.render(); return; }
      this.root = root; this.mountedLang = this.options.language(); root.replaceChildren();
      const bar = el("div", "settings-save-bar"), actions = el("div", "settings-save-actions");
      this.label = el("strong", "", ""); this.deleteButton = el("button", "grok-btn grok-btn-danger", this.text("删除", "Delete")); this.saveButton = el("button", "grok-btn grok-btn-primary", this.text("保存工作流", "Save workflow"));
      this.deleteButton.type = this.saveButton.type = "button";
      this.feedback = el("p", "settings-feedback"); this.feedback.setAttribute("role", "status"); this.feedback.setAttribute("aria-live", "polite");
      actions.append(this.label, this.deleteButton, this.saveButton); bar.append(actions, this.feedback); this.bar = bar;
      const heading = el("div", "settings-pane-heading");
      // Plain-language guide: what it is, one complete example, how it starts.
      const example = el("p", "wf-intro-example");
      example.append(el("strong", "", this.text("例如「处理 GitHub Issues」：", "Example: Handle GitHub issues. ")), document.createTextNode(this.text("后端开发筛选问题 → 进阶后端修复 → 代码审查核对改动 → 后端开发按流程发布。", "Backend Developer triages issues → Advanced Backend fixes them → Code Reviewer checks the changes → Backend Developer publishes the release.")));
      heading.append(
        el("p", "", this.text("把常用的做事流程存下来：哪个 Bot 先做、哪个接着做、每步做什么。所有项目通用，每步只写一句话，具体怎么做由各 Bot 自己判断。", "Save a routine way of working: which Bot goes first, who follows, and what each step does. Usable in every project; one line per step, and each Bot works out the details.")),
        example,
        el("p", "", this.text("在团队对话里说「按处理 GitHub Issues 的流程走」，或让协调员根据适用场景选用工作流。要定时重复运行，请在 Loop 里选择它；工作流本身不会定时启动。", "Ask the team to follow the workflow by name, or let the coordinator choose one based on when it applies. To repeat it on a schedule, select it in a Loop. Workflows do not start on their own.")));
      const workspace = el("div", "provider-workspace wf-workspace"), side = el("aside", "provider-list-panel"), head = el("div", "provider-list-heading");
      const add = el("button", "sidebar-icon-btn"); add.type = "button"; add.title = add.ariaLabel = this.text("新建工作流", "New workflow");
      window.BotsTeamAppearance?.mountIcon(add, "plus", 16);
      add.addEventListener("click", () => this.select(null));
      head.append(el("span", "", this.text("已保存", "Saved")), add); this.listHost = el("div", "providers-cards-list");
      side.append(head, this.listHost);
      const detail = el("div", "provider-detail wf-detail");
      const nameGroup = el("div", "grok-form-group"), nameLabel = el("label", "", this.text("名称", "Name"));
      this.nameInput = el("input", "grok-input"); this.nameInput.id = nameLabel.htmlFor = "wf-name"; this.nameInput.maxLength = 80; this.nameInput.placeholder = this.text("例如：处理 GitHub Issues", "e.g. Handle GitHub issues"); this.nameInput.autocomplete = "off";
      nameGroup.append(nameLabel, this.nameInput);
      const descGroup = el("div", "grok-form-group"), descLabel = el("label", "", this.text("什么时候用", "When to use"));
      this.descInput = el("textarea", "grok-input"); this.descInput.id = descLabel.htmlFor = "wf-description"; this.descInput.rows = 2; this.descInput.maxLength = 1024;
      this.descInput.placeholder = this.text("例如：要处理仓库里新的 GitHub issue 并发版时（只是问问题时不用）", "e.g. When new GitHub issues in the repo should be fixed and released (not for plain questions)");
      descGroup.append(descLabel, this.descInput);
      this.graphHost = el("div", "wf-graph-host"); this.graphHost.setAttribute("aria-label", this.text("流程图", "Flow graph"));
      this.stepsHost = el("ol", "wf-steps");
      this.addStep = el("button", "grok-btn grok-btn-subtle wf-add-step", this.text("＋ 添加步骤", "+ Add step")); this.addStep.type = "button";
      detail.append(nameGroup, descGroup, el("span", "wf-section-label", this.text("流程图", "Flow")), this.graphHost, el("span", "wf-section-label", this.text("步骤", "Steps")), this.stepsHost, this.addStep);
      workspace.append(side, detail);
      root.append(bar, heading, workspace);
      this.nameInput.addEventListener("input", () => { this.draft.name = this.nameInput.value; this.sync(); this.renderList(); });
      this.descInput.addEventListener("input", () => { this.draft.description = this.descInput.value; this.sync(); });
      this.addStep.addEventListener("click", () => this.add());
      this.saveButton.addEventListener("click", () => this.save());
      this.deleteButton.addEventListener("click", () => this.remove());
      this.render();
    }
    async load() {
      const sequence = ++this.sequence;
      try {
        const rows = await this.json("/api/workflows");
        if (sequence !== this.sequence || this.busy) return; // a newer load or a write superseded it
        this.list = Array.isArray(rows) ? rows : [];
        this.options.onChange?.(this.list);
        if (!this.loaded) { this.loaded = true; if (!this.dirty && this.list[0]) this.select(this.list[0], true); }
        else if (this.draft.id && !this.dirty) { const fresh = this.list.find(flow => flow.id === this.draft.id); if (fresh) this.select(fresh, true); }
        this.render();
      } catch (error) { if (sequence === this.sequence) this.show(this.text("工作流加载失败：", "Could not load workflows: ") + error.message, true); }
    }
    select(flow, force = false) {
      if (this.busy || (!force && !this.canDiscard())) return false;
      this.draft = flow ? clone({ id: flow.id, name: flow.name, description: flow.description || "", revision: flow.revision, steps: (flow.steps || []).map(step => ({ key: step.key, employee_id: step.employee_id, title: step.title || "", depends_on: step.depends_on || [] })) }) : blank();
      if (!flow) this.add(true); // a fresh chain start; unsaved only after real edits
      this.saved = comparable(this.draft);
      this.focusStep = -1; this.show("");
      this.render();
      return true;
    }
    nextKey() { const used = new Set(this.draft.steps.map(step => step.key)); let n = this.draft.steps.length + 1; while (used.has(`s${n}`)) n++; return `s${n}`; }
    add(silent = false) {
      if (this.draft.steps.length >= MAX_STEPS) return;
      const previous = this.draft.steps.at(-1), worker = this.workers()[0];
      // Default to a chain: each new step waits for the previous one.
      this.draft.steps.push({ key: this.nextKey(), employee_id: worker?.id || "", title: "", depends_on: previous ? [previous.key] : [] });
      this.focusStep = this.draft.steps.length - 1;
      if (!silent) this.render();
    }
    move(index, offset) {
      const steps = this.draft.steps, target = index + offset;
      if (target < 0 || target >= steps.length) return;
      [steps[index], steps[target]] = [steps[target], steps[index]];
      // Dependencies only point to earlier steps, so the graph can never cycle.
      steps.forEach((step, i) => { const earlier = new Set(steps.slice(0, i).map(item => item.key)); step.depends_on = (step.depends_on || []).filter(key => earlier.has(key)); });
      this.focusStep = target; this.render();
    }
    removeStep(index) {
      const [gone] = this.draft.steps.splice(index, 1);
      this.draft.steps.forEach(step => { step.depends_on = (step.depends_on || []).filter(key => key !== gone.key); });
      this.focusStep = Math.min(index, this.draft.steps.length - 1); this.render();
    }
    show(message, error = false) { if (this.feedback) { this.feedback.textContent = message; this.feedback.classList.toggle("is-error", !!error); } }
    sync() {
      if (!this.root) return;
      const dirty = this.dirty, english = this.english;
      this.bar.classList.toggle("is-dirty", dirty);
      this.label.textContent = (this.draft.id ? this.draft.name || this.text("工作流", "Workflow") : this.text("新建工作流", "New workflow")) + (dirty ? this.text(" · 未保存", " · unsaved") : "");
      this.saveButton.disabled = this.busy || !dirty;
      this.deleteButton.hidden = !this.draft.id; this.deleteButton.disabled = this.busy;
      this.addStep.disabled = this.busy || this.draft.steps.length >= MAX_STEPS;
      this.addStep.textContent = this.draft.steps.length >= MAX_STEPS ? (english ? `Up to ${MAX_STEPS} steps` : `最多 ${MAX_STEPS} 步`) : (english ? "+ Add step" : "＋ 添加步骤");
      this.root.querySelectorAll("input, textarea, select, .wf-step button").forEach(control => { if (control !== this.saveButton) control.disabled = this.busy || control.dataset.locked === "true"; });
      this.renderGraph();
    }
    renderGraph() {
      renderGraph(this.graphHost, this.draft.steps, { employee: id => this.employee(id), name: this.options.name, avatar: this.options.avatar, english: this.english, selected: this.focusStep, onSelect: index => { this.focusStep = index; this.stepsHost.children[index]?.querySelector("select")?.focus(); this.renderGraph(); } });
    }
    renderList() {
      if (!this.listHost) return;
      this.listHost.replaceChildren();
      const rows = [...this.list];
      if (!this.draft.id) rows.unshift({ id: "", name: this.draft.name || this.text("新建工作流", "New workflow"), steps: this.draft.steps, draft: true });
      if (!rows.length) this.listHost.appendChild(el("p", "field-hint", this.text("还没有工作流", "No workflows yet")));
      for (const flow of rows) {
        const item = el("button", "provider-card-item" + (flow.id === this.draft.id ? " is-active" : "")), info = el("span", "provider-card-info");
        item.type = "button"; item.disabled = this.busy;
        const names = (flow.steps || []).map(step => { const emp = this.employee(step.employee_id); return emp ? this.options.name(emp) : "?"; });
        info.append(el("span", "provider-card-name", flow.name), el("span", "provider-card-sub", `${(flow.steps || []).length} ${this.text("步", "steps")} · ${names.join(" → ")}`));
        item.appendChild(info); if (flow.description) item.title = `${this.text("什么时候用：", "When to use: ")}${flow.description}`;
        if (!flow.draft) item.addEventListener("click", () => { if (flow.id !== this.draft.id) this.select(flow); });
        this.listHost.appendChild(item);
      }
    }
    render() {
      if (!this.root) return;
      if (document.activeElement !== this.nameInput) this.nameInput.value = this.draft.name;
      if (document.activeElement !== this.descInput) this.descInput.value = this.draft.description;
      this.stepsHost.replaceChildren();
      const workers = this.workers();
      this.draft.steps.forEach((step, index) => {
        const item = el("li", "wf-step"), head = el("div", "wf-step-head");
        const select = el("select", "grok-select wf-step-bot"); select.setAttribute("aria-label", this.text(`第 ${index + 1} 步的 Bot`, `Bot for step ${index + 1}`));
        if (!workers.some(emp => emp.id === step.employee_id)) { const member = this.employee(step.employee_id), missing = el("option", "", step.employee_id ? this.text("不可用：", "Unavailable: ") + (member ? this.options.name(member) : step.employee_id) : this.text("选择 Bot", "Choose a Bot")); missing.value = step.employee_id; missing.disabled = true; select.appendChild(missing); }
        for (const emp of workers) { const option = el("option", "", this.options.name(emp)); option.value = emp.id; select.appendChild(option); }
        select.value = step.employee_id;
        select.addEventListener("change", () => { step.employee_id = select.value; this.sync(); this.renderList(); });
        const avatar = el("span", "wf-step-avatar"); this.options.avatar(avatar, this.employee(step.employee_id) || { id: step.employee_id }, 22);
        select.addEventListener("change", () => this.options.avatar(avatar, this.employee(step.employee_id) || { id: step.employee_id }, 22));
        const title = el("input", "grok-input wf-step-title"); title.maxLength = 300; title.value = step.title; title.placeholder = this.text("这一步做什么，如：修复挑出的 issue", "What this step does, e.g. Fix the selected issues"); title.setAttribute("aria-label", this.text(`第 ${index + 1} 步做什么`, `What step ${index + 1} does`));
        title.addEventListener("input", () => { step.title = title.value; this.sync(); });
        const tools = el("span", "wf-step-tools");
        for (const [label, aria, action, disabled] of [["↑", this.text("上移", "Move up"), () => this.move(index, -1), index === 0], ["↓", this.text("下移", "Move down"), () => this.move(index, 1), index === this.draft.steps.length - 1], ["×", this.text("删除步骤", "Remove step"), () => this.removeStep(index), false]]) {
          const button = el("button", "text-btn", label); button.type = "button"; button.title = button.ariaLabel = aria; button.dataset.locked = String(disabled); button.addEventListener("click", action); tools.appendChild(button);
        }
        head.append(el("span", "wf-step-index", String(index + 1)), avatar, select, title, tools);
        const deps = el("div", "wf-step-deps");
        deps.appendChild(el("span", "wf-step-deps-label", this.text("等待：", "Waits for:")));
        const earlier = this.draft.steps.slice(0, index);
        if (!earlier.length) deps.appendChild(el("span", "field-hint", this.text("起点（立即开始）", "Start (runs first)")));
        earlier.forEach((other, otherIndex) => {
          const chip = el("button", "wf-dep-chip"), emp = this.employee(other.employee_id), on = (step.depends_on || []).includes(other.key);
          chip.type = "button"; chip.setAttribute("aria-pressed", String(on));
          chip.textContent = `${otherIndex + 1}. ${other.title || (emp ? this.options.name(emp) : "?")}`;
          chip.addEventListener("click", () => {
            step.depends_on = on ? step.depends_on.filter(key => key !== other.key) : [...(step.depends_on || []), other.key];
            this.focusStep = index; this.render();
          });
          deps.appendChild(chip);
        });
        if (earlier.length && !(step.depends_on || []).length) deps.appendChild(el("span", "field-hint", this.text("未选 = 与前面步骤并行", "None = runs in parallel")));
        item.append(head, deps);
        this.stepsHost.appendChild(item);
      });
      this.renderList(); this.sync();
    }
    async save() {
      if (this.busy || !this.dirty) return;
      const flow = this.draft, english = this.english;
      const workers = this.workers(), bad = flow.steps.findIndex(step => !workers.some(emp => emp.id === step.employee_id) || !step.title.trim());
      const problem = !flow.name.trim() ? this.text("请填写名称。", "Enter a name.") : !flow.description.trim() ? this.text("请说明适用场景，方便协调员选择这个工作流。", "Describe when the coordinator should choose this workflow.") : !flow.steps.length ? this.text("至少需要一个步骤。", "Add at least one step.") : bad >= 0 ? (english ? `Step ${bad + 1} needs a Bot and what it does.` : `第 ${bad + 1} 步需要选 Bot 并写做什么。`) : "";
      if (problem) { this.show(problem, true); return; }
      this.sequence++; this.busy = true; this.sync(); this.show(this.text("正在保存…", "Saving…"));
      const body = { name: flow.name, description: flow.description, revision: flow.revision, steps: flow.steps.map(stepBody) };
      try {
        const saved = await this.json(flow.id ? `/api/workflows/${encodeURIComponent(flow.id)}` : "/api/workflows", { method: flow.id ? "PUT" : "POST", body });
        if (!saved.id || saved.name !== body.name.trim()) throw new Error("Invalid workflow receipt");
        this.busy = false;
        this.list = [...this.list.filter(item => item.id !== saved.id), saved].sort((a, b) => a.name.localeCompare(b.name));
        this.options.onChange?.(this.list);
        this.select(saved, true); this.show(this.text("已保存。", "Saved."));
      } catch (error) {
        this.busy = false; this.sync();
        this.show((error.status === 409 ? this.text("已在其他地方修改，请重新载入后再保存：", "Changed elsewhere; reload before saving: ") : this.text("保存失败：", "Save failed: ")) + error.message, true);
        if (error.status === 409 || error.status === 404) this.load();
      }
    }
    async remove() {
      const flow = this.draft;
      if (this.busy || !flow.id || !confirm(this.text(`删除工作流「${flow.name}」？正在运行的 Loop 使用自己的副本，不受影响。`, `Delete workflow "${flow.name}"? Running Loops keep their own copy.`))) return;
      this.sequence++; this.busy = true; this.sync();
      try {
        await this.json(`/api/workflows/${encodeURIComponent(flow.id)}?revision=${flow.revision}`, { method: "DELETE" });
        this.busy = false;
        this.list = this.list.filter(item => item.id !== flow.id); this.options.onChange?.(this.list);
        this.select(this.list[0] || null, true); this.show(this.text("已删除。", "Deleted."));
      } catch (error) { this.busy = false; this.sync(); this.show(this.text("删除失败：", "Delete failed: ") + error.message, true); if (error.status === 409) this.load(); }
    }
  }

  // Loop dialog: one Bot or a saved workflow. Go controls repetition; each run
  // executes the entire frozen DAG once in the Loop's dedicated conversation.
  class LoopPicker {
    // options: api, language(), employees(), name(emp), avatar(container, emp, size), project()
    constructor(options) {
      this.options = options; this.mode = "bot"; this.list = []; this.sequence = 0; this.loading = false; this.loadError = "";
      const $ = id => document.getElementById(id);
      this.ui = { modes: Array.from(document.querySelectorAll("#loop-task-mode button")), botGroup: $("loop-task-bot-group"), group: $("loop-task-workflow-group"), select: $("loop-task-workflow"), graph: $("loop-task-workflow-graph"), scope: $("loop-task-scope"), error: $("loop-task-error") };
      for (const button of this.ui.modes) {
        button.addEventListener("click", () => this.setMode(button.dataset.mode));
        button.addEventListener("keydown", event => {
          if (!["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown"].includes(event.key)) return;
          event.preventDefault(); const next = this.mode === "bot" ? "workflow" : "bot";
          this.setMode(next); this.ui.modes.find(item => item.dataset.mode === next)?.focus();
        });
      }
      this.ui.select.addEventListener("change", () => this.renderGraph());
    }
    get english() { return this.options.language() === "en"; }
    leader() { const project = this.options.project(); return this.options.employees().find(emp => emp.id === project?.leader_employee_id && emp.role === "leader" && window.BotsTeamTargets.available(emp)); }
    usable(flow) { return !!flow && !!this.leader() && (flow.steps || []).every(step => this.options.employees().some(emp => emp.id === step.employee_id && emp.role !== "leader" && window.BotsTeamTargets.available(emp))); }
    setList(list) { this.list = Array.isArray(list) ? list : []; if (!this.ui.group.hidden) this.render(); this.options.onChange?.(); }
    open() {
      this.loading = true; this.loadError = ""; this.setMode(this.mode);
      const sequence = ++this.sequence, project = this.options.project()?.id;
      this.options.api("/api/workflows").then(async response => {
        const data = await response.json();
        if (!response.ok || !Array.isArray(data)) throw new Error(data.error || `HTTP ${response.status}`);
        if (sequence === this.sequence && this.options.project()?.id === project) this.setList(data);
      }).catch(error => { if (sequence === this.sequence && this.options.project()?.id === project) this.loadError = error.message; })
        .finally(() => { if (sequence === this.sequence && this.options.project()?.id === project) { this.loading = false; this.render(); this.options.onChange?.(); } });
    }
    setMode(mode) {
      this.mode = mode === "workflow" ? "workflow" : "bot";
      for (const button of this.ui.modes) { const on = button.dataset.mode === this.mode; button.setAttribute("aria-checked", String(on)); button.tabIndex = on ? 0 : -1; }
      this.ui.botGroup.hidden = this.mode !== "bot"; this.ui.group.hidden = this.mode !== "workflow";
      const project = this.options.project(), en = this.english, leader = this.leader(), who = leader ? this.options.name(leader) : (en ? "Coordinator" : "协调员");
      this.ui.scope.textContent = `${en ? "Project: " : "项目："}${this.options.projectName?.() || project?.name || project?.id || ""} · ${this.mode === "workflow" ? (en ? `Dedicated Loop conversation; ${who} runs the frozen DAG once per run. Go controls repetition.` : `Loop 专属会话；${who} 每次执行完整冻结 DAG 一遍，由 Go 控制重复。`) : (en ? "Dedicated Loop conversation for one Bot; Go controls repetition." : "单 Bot 的 Loop 专属会话，由 Go 控制重复。")}`;
      if (this.mode === "workflow") this.render();
      this.options.onChange?.();
    }
    render() {
      const select = this.ui.select, previous = select.value, en = this.english;
      const hint = document.getElementById("loop-task-workflow-hint");
      hint.textContent = this.loading ? (en ? "Loading saved workflows…" : "正在加载已保存工作流…") : this.loadError ? (en ? "Could not load workflows: " : "工作流加载失败：") + this.loadError : (en ? "Each run executes the entire frozen DAG once. Go schedules the next run, not the model." : "每次执行完整冻结 DAG 一遍；下一次由 Go 调度，不由模型自行连开。");
      hint.setAttribute("role", this.loadError ? "alert" : "status");
      select.replaceChildren();
      const usable = this.list.filter(flow => this.usable(flow));
      const placeholder = el("option", "", usable.length ? (en ? "Choose a workflow" : "选择一个工作流") : (en ? "No available workflow — check the coordinator and step members in Settings" : "没有可用工作流，请在设置中检查协调员和步骤成员")); placeholder.value = ""; select.appendChild(placeholder);
      for (const flow of usable) { const option = el("option", "", `${flow.name} · ${(flow.steps || []).length}${en ? " steps" : " 步"}`); option.value = flow.id; select.appendChild(option); }
      if (previous && !usable.some(flow => flow.id === previous)) {
        const label = this.list.find(flow => flow.id === previous)?.name || previous, old = el("option", "", `${label} · ${en ? "Unavailable" : "不可用"}`);
        old.value = previous; old.disabled = true; select.appendChild(old);
      }
      select.value = previous || (usable.length === 1 ? usable[0].id : "");
      this.renderGraph();
    }
    renderGraph() {
      const flow = this.list.find(item => item.id === this.ui.select.value);
      this.ui.graph.hidden = !flow;
      if (flow) renderGraph(this.ui.graph, flow.steps || [], { employee: id => this.options.employees().find(emp => emp.id === id), name: this.options.name, avatar: this.options.avatar, english: this.english });
    }
  }

  window.BotsTeamWorkflows = Object.freeze({ MAX_STEPS, layout, renderGraph, Manager, LoopPicker });
})();
