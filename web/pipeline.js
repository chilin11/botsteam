// Live team pipeline for a persisted Leader plan. Stages come from the plan's real
// dependency keys; node state comes only from durable task status/phase/control,
// never from elapsed time. Clicking a Bot opens the expanded right-side execution view.
(function () {
  "use strict";
  const MAX_TASKS = 9; // 8 Leader tasks + 1 engine-appended review gate
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const pick = (english, zh, en) => english ? en : zh;
  const cleanupPending = task => ["cleanup_unknown", "waiting_cleanup"].includes(task?.phase);

  // Group plan tasks into columns by dependency depth (0 = can start immediately).
  function stages(plan) {
    const tasks = (plan?.tasks || []).slice(0, MAX_TASKS), byKey = new Map(tasks.map(work => [work.key, work])), depth = new Map();
    const visit = (work, seen) => {
      if (depth.has(work.key)) return depth.get(work.key);
      if (seen.has(work.key)) return 0; // malformed cycle: never loop
      seen.add(work.key);
      let value = 0;
      for (const key of work.depends_on || []) { const dep = byKey.get(key); if (dep) value = Math.max(value, visit(dep, seen) + 1); }
      depth.set(work.key, value); return value;
    };
    const columns = [];
    for (const work of tasks) { const d = visit(work, new Set()); (columns[d] ||= []).push(work); }
    const filtered = columns.filter(Boolean);
    // Review gates and final verification gates must strictly appear at the very end.
    const reviewWorks = [];
    for (const col of filtered) {
      for (let i = col.length - 1; i >= 0; i--) {
        if (col[i].kind === "review") reviewWorks.push(...col.splice(i, 1));
      }
    }
    const cleanColumns = filtered.filter(col => col.length > 0);
    if (reviewWorks.length) cleanColumns.push(reviewWorks);
    return cleanColumns;
  }

  function nodeState(work, task, plan, tasksByID, nameOf, english) {
    if (!task) return { state: "queued", label: pick(english, "排队中", "Queued") };
    const status = task.status, phase = task.phase || "", text = String(task.result_summary || "").trim();
    if (task.control?.blocked_by) return { state: "blocked", label: pick(english, "未执行 · 上游被打断", "Not run · upstream stopped") };
    if (phase === "cleanup_unknown") return {state:"blocked",label:pick(english,"已中断 · 清理待核验","Interrupted · cleanup unconfirmed")};
    if (phase === "waiting_cleanup") return {state:"waiting",label:pick(english,"等待远端清理","Waiting for remote cleanup")};
    if (status === "completed") {
      if (work.kind === "review" || task.kind === "review") {
        if (text.startsWith("[Review skipped]")) return { state: "skipped", label: pick(english, "无改动 · 已跳过", "No changes · skipped") };
        const verdict = text.split("\n", 1)[0].toUpperCase();
        if (verdict.includes("CHANGES_REQUESTED")) return { state: "changes", label: pick(english, "需要修改", "Changes requested") };
        if (verdict.includes("APPROVE")) return { state: "approved", label: pick(english, "审查通过", "Approved") };
      }
      return { state: "done", label: pick(english, "已完成", "Done") };
    }
    if (status === "failed" && text.startsWith("ESCALATION_REQUIRED:")) return { state: "changes", label: pick(english, "能力瓶颈 · 待升级", "Capability blocker · needs escalation") };
    if (status === "failed") return text.startsWith("Not executed") ? { state: "blocked", label: pick(english, "未执行 · 上游失败", "Not run · upstream failed") } : { state: "failed", label: pick(english, "失败", "Failed") };
    if (terminal(status)) return { state: "stopped", label: pick(english, "已停止", "Stopped") };
    if (task.control?.user_interrupted) return { state: "stopping", label: pick(english, "停止中", "Stopping") };
    if (phase === "waiting_approval") return { state: "approval", label: pick(english, "等待你的授权", "Awaiting approval") };
    if (phase === "waiting_input") return { state: "approval", label: pick(english, "等待你的选择", "Waiting for your choice") };
    if (status === "running") return phase === "starting" ? { state: "running", label: pick(english, "启动中", "Starting") } : { state: "running", label: pick(english, "执行中", "Working") };
    const waiting = (work.depends_on || []).map(key => plan.tasks.find(item => item.key === key)).filter(dep => dep && tasksByID.get(dep.task_id)?.status !== "completed");
    if (waiting.length) return { state: "waiting", label: pick(english, "等待 ", "Waiting for ") + waiting.map(dep => nameOf(dep.assigned_employee_id)).join(" · ") };
    if (phase === "workspace_queue") return { state: "queued", label: pick(english, "排队 · 工作区被其他对话占用", "Queued · workspace busy") };
    if (phase === "run_slot_queue") return { state: "queued", label: pick(english, "排队 · 等待空闲执行位", "Queued · waiting for a run slot") };
    return { state: "queued", label: pick(english, "排队中", "Queued") };
  }

  // Pure view model, shared by the DOM renderer and tests.
  function view(plan, tasksByID, nameOf, english = false) {
    const columns = stages(plan), all = columns.flat();
    const nodes = all.map(work => ({ work, ...nodeState(work, tasksByID.get(work.task_id), plan, tasksByID, nameOf, english) }));
    const settled = all.filter(work => terminal(tasksByID.get(work.task_id)?.status)).length;
    const labels = columns.map((column, index) => column.every(work => work.kind === "review") ? pick(english, "审查", "Review") : pick(english, `第 ${index + 1} 步`, `Step ${index + 1}`));
    return { columns, labels, nodes: new Map(nodes.map(node => [node.work.key, node])), settled, total: all.length };
  }

  // Stage label of one member task inside a plan ("第 1 步" / "Review"), or "".
  function stageLabel(plan, taskID, english = false) {
    const columns = stages(plan), index = columns.findIndex(column => column.some(work => work.task_id && work.task_id === taskID));
    if (index < 0) return "";
    return columns[index].every(work => work.kind === "review") ? pick(english, "审查", "Review") : pick(english, `第 ${index + 1} 步`, `Step ${index + 1}`);
  }

  const el = (tag, cls, text) => { const node = document.createElement(tag); node.className = cls; if (text !== undefined) node.textContent = text; return node; };

  class UI {
    // options: employee, name, avatar, focus(taskID). Steps are inspection-only.
    constructor(options) { this.options = options; }
    nameOf(id) { const emp = this.options.employee(id); return emp ? this.options.name(emp) : id; }
    create() { const root = el("section", "team-plan"); root.setAttribute("aria-label", "Team pipeline"); return root; }
    update(root, plan, tasksByID, english = false) {
      const model = view(plan, tasksByID, id => this.nameOf(id), english);
      root.setAttribute("aria-label", pick(english, "团队流程", "Team pipeline"));
      const shape = `${english}|${JSON.stringify(plan.workflow || null)}|${JSON.stringify((plan.tasks || []).map(work => [work.key,work.task_id,this.nameOf(work.assigned_employee_id),work.title,work.acceptance,work.assessment,work.member_level]))}`;
      if (root._shape !== shape) this.build(root, plan, model, english, shape);
      const refs = root._refs;
      refs.progress.textContent = model.settled === model.total ? pick(english, `全部结束 · ${model.total} 项`, `All settled · ${model.total}`) : `${model.settled}/${model.total} ${pick(english, "已结束", "settled")}`;
      refs.bar.style.width = `${model.total ? Math.round(model.settled / model.total * 100) : 0}%`;
      for (const [key, node] of model.nodes) {
        const item = refs.nodes.get(key); if (!item) continue;
        if (item.button.dataset.state !== node.state) item.button.dataset.state = node.state;
        if (item.status.textContent !== node.label) item.status.textContent = node.label;
      }
      return model;
    }
    build(root, plan, model, english, shape) {
      // A saved workflow ran verbatim: name it (and its Loop round) instead of a Leader plan.
      const flow = plan.workflow, head = el("header", "pipeline-head"), title = el("span", "pipeline-title", flow?.name ? pick(english, `工作流 · ${flow.name}`, `Workflow · ${flow.name}`) : pick(english, "团队流水线", "Team pipeline"));
      const summary = el("span", "pipeline-summary", String(plan.summary || "")), progress = el("span", "pipeline-progress");
      const track = el("div", "pipeline-track"), bar = el("i", "");
      const list = el("ol", "pipeline-stages"), nodes = new Map(), toggle = el("button", "pipeline-toggle");
      // Details are opt-in in every chat; rebuilding preserves the user's choice.
      if (root._expanded === undefined) root._expanded = false;
      list.id = `pipeline-${String(plan.plan_id || model.columns.flat()[0]?.task_id || "plan").replace(/[^\w-]/g, "_")}`;
      const sync = () => { list.hidden = !root._expanded; toggle.textContent = root._expanded ? pick(english, "收起", "Collapse") : pick(english, "展开流水线", "Show pipeline"); toggle.setAttribute("aria-expanded", String(!!root._expanded)); };
      toggle.type = "button"; toggle.setAttribute("aria-controls", list.id);
      toggle.addEventListener("click", () => { root._expanded = !root._expanded; sync(); });
      track.setAttribute("aria-hidden", "true"); track.appendChild(bar); head.append(title);
      if (flow?.round > 0) head.appendChild(el("span", "pipeline-workflow-round", pick(english, `第 ${flow.round}/${flow.max_rounds} 轮`, `Round ${flow.round}/${flow.max_rounds}`)));
      head.append(summary, progress, toggle);
      model.columns.forEach((column, index) => {
        const stage = el("li", "pipeline-stage"), label = el("span", "pipeline-stage-label", model.labels[index]), body = el("div", "pipeline-stage-nodes");
        stage.dataset.parallel=String(column.length);
        for (const work of column) {
          const emp = this.options.employee(work.assigned_employee_id), button = el("button", "pipeline-node");
          const tile = el("div", "pipeline-tile");
          button.type = "button"; button.dataset.kind = work.kind || "work";
          button.title = `${work.title}\n${pick(english, "验收：", "Acceptance: ")}${work.acceptance || ""}`;
          if(work.assessment) button.title+=`\n${work.assessment.work_class} → ${work.member_level||emp?.task_level||"—"}: ${work.assessment.selection_reason||""}`;
          button.addEventListener("click", () => this.options.focus(work.task_id));
          const who = el("span", "pipeline-node-who"), avatar = el("span", "pipeline-node-avatar");
          this.options.avatar(avatar, emp || { id: work.assigned_employee_id }, 18);
          who.append(avatar, el("span", "pipeline-node-name", this.nameOf(work.assigned_employee_id)));
          const status = el("span", "pipeline-node-status");
          status.setAttribute("role", "status");
          button.append(who, el("span", "pipeline-node-title", work.kind === "review" ? pick(english, "自动审查本轮改动", "Auto review of changes") : work.title), status);
          tile.appendChild(button); body.appendChild(tile); nodes.set(work.key, { button, status });
        }
        stage.append(label, body); list.appendChild(stage);
      });
      root.replaceChildren(head, track, list); sync();
      root._refs = { progress, bar, nodes }; root._shape = shape;
    }
  }

  window.BotsTeamPipeline = { MAX_TASKS, stages, nodeState, view, stageLabel, cleanupPending, UI };
})();
