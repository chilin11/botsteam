// Pure state model for a persisted Leader plan (rendered by team-block.js). Stages
// come from the plan's real dependency keys; node state comes only from durable
// task status/phase/control, never from elapsed time.
(function () {
  "use strict";
  const MAX_TASKS = 9; // 8 Leader tasks + 1 engine-appended review gate
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const { pick } = window.BotsTeamDom;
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
        const verdict = text.split("\n", 1)[0].trim().toUpperCase();
        if (verdict === "CHANGES_REQUESTED" || verdict === "**CHANGES_REQUESTED**") return { state: "changes", label: pick(english, "需要修改", "Changes requested") };
        if (verdict === "APPROVE" || verdict === "**APPROVE**") return { state: "approved", label: pick(english, "审查通过", "Approved") };
      }
      return { state: "done", label: pick(english, "已完成", "Done") };
    }
    if (status === "failed" && text.startsWith("ESCALATION_REQUIRED:")) return { state: "changes", label: pick(english, "能力瓶颈 · 待升级", "Capability blocker · needs escalation") };
    if (status === "failed") return text.startsWith("Not executed") ? { state: "blocked", label: pick(english, "未执行 · 上游失败", "Not run · upstream failed") } : { state: "failed", label: pick(english, "失败", "Failed") };
    if (terminal(status)) return { state: "stopped", label: pick(english, "已停止", "Stopped") };
    if (task.control?.user_interrupted) return { state: "stopping", label: pick(english, "停止中", "Stopping") };
    if (phase === "waiting_approval") return { state: "approval", label: pick(english, "等待你的授权", "Awaiting approval") };
    if (phase === "waiting_input" || phase === "waiting_question") return { state: "approval", label: pick(english, "等待你的选择", "Waiting for your choice") };
    if (status === "running" && phase === "saving_attachments") return { state: "running", label: pick(english, "保存附件中", "Saving attachments") };
    if (status === "running" && phase === "compacting") return { state: "running", label: pick(english, "压缩上下文中", "Compacting context") };
    if (phase === "waiting_quota_reset") return {state:"waiting",label:pick(english,"等待额度重置","Waiting for quota reset")};
    if (phase === "waiting_children") return {state:"waiting",label:pick(english,"等待子任务交付","Waiting for child tasks")};
    if (phase === "dispatch_paused" || task.control?.dispatch_paused) return {state:"waiting",label:pick(english,"派工已暂停","Dispatch paused")};
    if (phase === "conversation_queue") return {state:"queued",label:pick(english,"等待上一条回复","Waiting for the previous reply")};
    if (phase === "workspace_queue") return { state: "queued", label: pick(english, "排队 · 工作区被其他对话占用", "Queued · workspace busy") };
    if (phase === "run_slot_queue") return { state: "queued", label: pick(english, "排队 · 等待空闲执行位", "Queued · waiting for a run slot") };
    if (status === "running" && phase !== "waiting_dependency") return phase === "starting" ? { state: "running", label: pick(english, "启动中", "Starting") } : { state: "running", label: pick(english, "执行中", "Working") };
    const declared = new Map((work.depends_on || []).map(key => plan.tasks.find(item => item.key === key)).filter(dep => dep?.task_id).map(dep => [dep.task_id, dep.assigned_employee_id]));
    for (const id of task.dependency_task_ids || []) if (!declared.has(id)) declared.set(id, "");
    const waitingOn = [], owners = new Set();
    for (const [id, fallback] of declared) {
      const dep = tasksByID.get(id);
      if (!dep || id === task.id || dep.status === "completed" || !["parent_id","project_id","conversation_id","channel"].every(key => (task[key] || "") === (dep[key] || ""))) continue;
      waitingOn.push(id);
      const owner = dep.assigned_employee_id, name = owner && nameOf(owner);
      const display = fallback && (!name || name === owner) ? nameOf(fallback) : name;
      if (display) owners.add(display);
    }
    if (waitingOn.length || phase === "waiting_dependency") return {state:"waiting", waitingOn,
      label: owners.size ? pick(english,"等待 ","Waiting for ") + [...owners].join(" · ") : pick(english,"等待前置交付","Waiting for dependencies")};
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

  // A route shows task activity, never data transfer or completion percentage.
  // A coordinator still running/waiting for members must not light every child.
  function routeState(edge, from, to, english = false) {
    const state = to?.state;
    const quiet = ["done", "approved", "skipped", "stopped"];
    const attention = ["approval", "blocked", "changes"];
    if (quiet.includes(state)) return {state: "idle", label: pick(english, "任务已结束", "Task ended")};
    if (state === "stopping") return {state: "idle", label: to.label || pick(english, "停止中", "Stopping")};
    if (state === "failed") return {state: "failed", label: pick(english, "任务失败", "Task failed")};
    if (attention.includes(state)) return {state: "attention", label: to.label || pick(english, "任务需要处理", "Task needs attention")};
    if (edge.kind === "dependency") {
      if (from?.state === "failed") return {state: "failed", label: pick(english, "上游失败", "Upstream failed")};
      if (["blocked", "changes", "stopped", "stopping"].includes(from?.state)) return {state: "attention", label: pick(english, "上游需要处理", "Upstream needs attention")};
    }
    if (state === "running") return {state: "active", label: edge.kind === "rework" ? pick(english, "按审查意见修复中", "Fixing review findings") : pick(english, "当前任务执行中", "Task is working")};
    if (edge.kind === "dependency" && ["waiting", "queued"].includes(state)) {
      if (from?.state === "approval") return {state: "attention", label: pick(english, "上游等待你的处理", "Upstream awaits your input")};
      if (from?.state === "running") return {state: "active", label: pick(english, "上游执行中，下游尚未启动", "Upstream is working; downstream has not started")};
    }
    return {state: "idle", label: to?.label || pick(english, "等待任务", "Waiting for task")};
  }

  // Diagram-only model: a plan entry is not a node until its persisted task exists.
  // Status never participates in geometry; first-seen order can be supplied by the UI.
  // The coordinator is a narrow hub so the usual four lanes fit a 760px chat column.
  // Card height includes up to two telemetry strip rows; status never changes geometry.
  const DIAGRAM = Object.freeze({width: 170, height: 156, hub: 100, gapX: 36, gapY: 22, pad: 16, heading: 30});
  function diagram(nodes, root, tasksByID, nameOf, english = false, order = new Map()) {
    const seen = new Set(), real = nodes.filter(node => {
      const id = node.work?.task_id;
      if (!id || !tasksByID.has(id) || id === root?.id || seen.has(id)) return false;
      seen.add(id); return true;
    }).map(node => ({...node, id: node.work.task_id}));
    real.sort((a, b) => (order.get(a.id) ?? Infinity) - (order.get(b.id) ?? Infinity));
    // A new batch keeps its direct earlier dependencies as reference nodes only.
    // Do not pull in their ancestors or confuse the scheduler with work provenance.
    const dependencyIDs = node => [...new Set([...(node.dependencies || []), ...(tasksByID.get(node.id)?.dependency_task_ids || [])])].filter(id => id !== node.id);
    const references = new Map(), sameScope = (a, b) => ["project_id", "conversation_id", "channel"].every(key => (a[key] || "") === (b[key] || ""));
    for (const node of real) for (const id of dependencyIDs(node)) {
      if (seen.has(id) || id === root?.id || references.has(id)) continue;
      const source = tasksByID.get(id), task = tasksByID.get(node.id);
      if (!source || !root || source.parent_id !== root.id || !sameScope(source, root) || !sameScope(source, task)) continue;
      const work = {key: id, task_id: id, assigned_employee_id: source.assigned_employee_id, kind: source.kind, read_only: !!source.read_only};
      references.set(id, {id, work, reference: true, ...nodeState(work, source, {tasks: []}, tasksByID, nameOf, english)});
    }
    const all = [...references.values(), ...real], byID = new Map(all.map(node => [node.id, node])), edges = [], depths = new Map();
    for (const node of real) {
      const task = tasksByID.get(node.id), declared = dependencyIDs(node);
      const dependencies = declared.filter(id => byID.has(id) || id === root?.id);
      if (declared.length) for (const from of dependencies) {
        const source = byID.get(from), review = (tasksByID.get(from)?.kind || source?.work.kind) === "review";
        edges.push({from, to: node.id, kind: review && source?.state === "changes" ? "rework" : "dependency"});
      }
      else if (task.parent_id && task.parent_id !== node.id && (byID.has(task.parent_id) || task.parent_id === root?.id))
        edges.push({from: task.parent_id, to: node.id, kind: "delegation"});
    }
    const depth = (id, visiting = new Set()) => {
      if (depths.has(id)) return depths.get(id);
      if (visiting.has(id)) return 0;
      const next = new Set(visiting); next.add(id);
      const incoming = edges.filter(edge => edge.to === id && byID.has(edge.from));
      const value = Math.max(references.size && !byID.get(id)?.reference ? 1 : 0, ...incoming.map(edge => depth(edge.from, next) + 1));
      depths.set(id, value); return value;
    };
    const columns = [];
    for (const node of all) (columns[depth(node.id)] ||= []).push(node);
    const groups = columns.filter(Boolean), showRoot = root && (!references.size || edges.some(edge => edge.from === root.id));
    if (showRoot && real.length) {
      const state = nodeState({kind: root.kind}, root, {tasks: []}, tasksByID, nameOf, english);
      if (nodes.every(node => terminal(tasksByID.get(node.work?.task_id)?.status))) { state.state = "done"; state.label = pick(english, "本批已结束", "Batch ended"); }
      else if (root.phase === "waiting_children" && !terminal(root.status) && !root.control?.user_interrupted) state.label = pick(english, "等待成员", "Waiting for team");
      groups.unshift([{id: root.id, work: {task_id: root.id}, ...state, coordinator: true}]);
    }
    const {width, height, hub, gapX, gapY, pad, heading} = DIAGRAM, rows = Math.max(1, ...groups.map(group => group.length));
    const widths = groups.map(group => group[0].coordinator ? hub : width), lefts = [];
    widths.reduce((x, w, index) => { lefts[index] = x; return x + w + gapX; }, pad);
    const placed = groups.flatMap((group, column) => group.map((node, row) => {
      const task = node.coordinator ? root : tasksByID.get(node.id);
      return {...node, employeeID: task.assigned_employee_id || node.work.assigned_employee_id || "", name: nameOf(task.assigned_employee_id || node.work.assigned_employee_id || ""),
        title: task.title || node.work.title || "", review: (task.kind || node.work.kind) === "review", readOnly: !!(task.read_only || node.work.read_only), column, w: widths[column], h: height,
        x: lefts[column], y: pad + heading + row * (height + gapY) + (rows - group.length) * (height + gapY) / 2};
    }));
    const lanes = groups.map((group, index) => ({x: lefts[index], y: pad, w: widths[index],
      label: group[0].coordinator ? pick(english, "调度", "COORDINATE")
        : group.every(node => node.reference) ? pick(english, "前序任务", "PRIOR TASKS")
        : group.every(node => (tasksByID.get(node.id)?.kind || node.work.kind) === "review") ? pick(english, "审查", "REVIEW")
        : index === (showRoot ? 1 : 0) + (references.size ? 1 : 0) ? pick(english, "执行", "EXECUTE") : pick(english, "依赖执行", "FOLLOW-ON")}));
    return {nodes: placed, edges, lanes, total: real.length,
      running: real.filter(node => node.state === "running").length,
      attention: real.filter(node => ["approval", "blocked", "changes", "failed"].includes(node.state)).length,
      width: groups.length ? lefts[groups.length - 1] + widths[groups.length - 1] + pad : pad * 2 + width,
      height: pad * 2 + heading + rows * (height + gapY) - gapY};
  }

  // Observed execution telemetry of one task, from its Runs only (messages.js):
  //  - elapsed: summed wall time of its Runs from their real start (`startedAt`):
  //    waiting for earlier steps, the chat or a run slot is not the Bot's time;
  //    only the latest unfinished Run of a live task keeps ticking against `now`.
  //  - tokens: each Run's latest run-scoped snapshot, summed. Missing => null, never 0.
  //  - speed: request-paired output tokens / response time (tools and waits excluded).
  const TOKEN_KEYS = ["input", "output", "cacheRead", "cacheWrite"];
  function metrics(runs, task, now = Date.now()) {
    const list = (Array.isArray(runs) ? runs : []).filter(Boolean), live = !!task && !terminal(task.status);
    let elapsed = 0, timed = 0, start = Infinity, end = -Infinity, ticking = false, steps = 0, usageRuns = 0, unknownRuns = 0, partialUsage = false;
    const tokens = {input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0}, speed = {output: 0, duration: 0, calls: 0, partial: false};
    for (const [index, run] of list.entries()) {
      steps += run.toolCalls?.size ?? run.tools?.size ?? 0;
      // startedAt === null: the Run exists only as a queue/dependency wait so far.
      const from = run.startedAt === null ? NaN : Date.parse(run.startedAt === undefined ? run.time : run.startedAt);
      if (Number.isFinite(from)) {
        let to = Date.parse(run.endedAt);
        if (!Number.isFinite(to)) {
          if (!run.terminal && live && index === list.length - 1) { to = now; ticking = true; }
          else to = Date.parse(run.lastAt) || Date.parse(task?.updated_at);
        }
        if (Number.isFinite(to) && to >= from) { elapsed += to - from; timed++; start = Math.min(start, from); end = Math.max(end, to); }
      }
      if (run.usage) {
        usageRuns++; if (!run.usage.final) partialUsage = true;
        for (const key of TOKEN_KEYS) tokens[key] += run.usage[key];
      } else if (run.usageUnknown || run.terminal) unknownRuns++;
      if (run.speed) { speed.output += run.speed.output; speed.duration += run.speed.duration; speed.calls += run.speed.calls; speed.partial ||= run.speed.partial; }
    }
    tokens.total = tokens.input + tokens.output + tokens.cacheRead + tokens.cacheWrite;
    tokens.partial = partialUsage || unknownRuns > 0;
    return {runs: list.length, steps, live: ticking,
      elapsed: timed ? elapsed : null, start: timed ? start : null, end: timed ? end : null,
      tokens: usageRuns ? tokens : null,
      speed: speed.calls && speed.duration > 0 ? {...speed, tps: speed.output / speed.duration * 1000} : null};
  }

  // Batch totals. Elapsed is the wall span from the first Run start to the last
  // end (parallel members overlap), never a sum of member times.
  function aggregate(list) {
    const items = list.filter(Boolean), timed = items.filter(item => item.start !== null);
    const usage = items.filter(item => item.tokens), sampled = items.filter(item => item.speed);
    let tokens = null;
    if (usage.length) {
      tokens = {input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0, partial: usage.length < items.filter(item => item.runs).length};
      for (const item of usage) { for (const key of [...TOKEN_KEYS, "total"]) tokens[key] += item.tokens[key]; tokens.partial ||= item.tokens.partial; }
    }
    const speed = {output: 0, duration: 0, calls: 0, partial: false};
    for (const item of sampled) { speed.output += item.speed.output; speed.duration += item.speed.duration; speed.calls += item.speed.calls; speed.partial ||= item.speed.partial; }
    return {live: items.some(item => item.live), tokens, steps: items.reduce((sum, item) => sum + item.steps, 0),
      elapsed: timed.length ? Math.max(...timed.map(item => item.end)) - Math.min(...timed.map(item => item.start)) : null,
      speed: speed.calls && speed.duration > 0 ? {...speed, tps: speed.output / speed.duration * 1000} : null};
  }

  // Compact readouts shared by cards, header and tests.
  function clock(ms) {
    if (!Number.isFinite(ms) || ms < 0) return "";
    const s = Math.floor(ms / 1000), h = Math.floor(s / 3600), m = Math.floor(s % 3600 / 60), sec = String(s % 60).padStart(2, "0");
    return h ? `${h}:${String(m).padStart(2, "0")}:${sec}` : `${m}:${sec}`;
  }
  // compact (cards): no decimal from 10K on, so "51K tok" fits a narrow card; headers keep one decimal.
  function tokenCount(value, compact = false) {
    if (!Number.isSafeInteger(value) || value < 0) return "";
    if (value < 1000) return String(value);
    const units = [["B", 1e9], ["M", 1e6], ["K", 1e3]];
    for (const [index, [unit, size]] of units.entries()) {
      if (value < size) continue;
      const scaled = value / size, digits = scaled >= 100 || compact && unit === "K" && scaled >= 10 ? 0 : unit === "K" || scaled >= 10 ? 1 : 2, shown = Number(scaled.toFixed(digits));
      if (shown >= 1000 && index > 0) return `${Number((value / units[index - 1][1]).toFixed(2))}${units[index - 1][0]}`;
      return `${shown}${unit}`;
    }
    return String(value);
  }
  function rate(tps) { return Number.isFinite(tps) && tps > 0 ? tps < 1 ? "<1" : String(Math.round(tps)) : ""; }

  window.BotsTeamPipeline = { MAX_TASKS, stages, nodeState, view, stageLabel, cleanupPending, DIAGRAM, diagram, routeState, metrics, aggregate, clock, tokenCount, rate };
})();
