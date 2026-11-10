// Team block: one row per Bot for one Leader plan, replacing the pipeline board,
// member reply cards and the member rail. A row has a fixed height and its
// content is replaced in place; only a failed row grows (it needs a decision).
// Status comes from durable tasks; the current action from the message projection.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const pick = (english, zh, en) => english ? en : zh;
  const SETTLED_OK = ["done", "approved", "skipped"];
  const THROTTLE_MS = 500;

  // ---- Text helpers (pure) ----
  function plainText(markdown) {
    return String(markdown || "")
      .replace(/```[\s\S]*?(?:```|$)/g, "\n")
      .replace(/!\[[^\]]*\]\([^)]*\)/g, "")
      .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
      .replace(/<\/?[a-z][^>\n]*>/gi, " ")
      .replace(/`([^`\n]*)`/g, "$1")
      .replace(/^\s{0,3}(?:#{1,6}\s+|>\s?|[-*+•]\s+(?:\[[ xX]\]\s+)?|\d+[.)]\s+)/gm, "")
      .replace(/^\s*\|?(?:\s*:?-{2,}:?\s*\|)+\s*:?-*:?\s*$/gm, "")
      .replace(/\|/g, " ")
      .replace(/(\*\*|__|~~|\*)(?=\S)([^\n]*?\S)\1/g, "$2")
      .replace(/(^|[^\w])_(?=\S)([^_\n]*?\S)_(?!\w)/g, "$1$2")
      .replace(/[ \t]+/g, " ");
  }
  // First sentence of Markdown, without markup. Boundaries: 。！？ always,
  // .!? only before whitespace/end (so "Orders.tsx" or "v1.2" stay whole).
  function firstSentence(text, max = 80) {
    // Headings are titles, not conclusions: skip them unless nothing else is said.
    const lines = String(text || "").split("\n"), body = lines.filter(line => !/^\s{0,3}#{1,6}\s/.test(line));
    const line = plainText(body.some(part => part.trim()) ? body.join("\n") : text).split("\n").map(part => part.trim()).find(Boolean) || "";
    const match = line.match(/^.*?(?:[。！？]|[.!?](?=\s|$))/);
    let sentence = (match ? match[0] : line).replace(/[。.]$/, "").trim();
    if (max > 0 && sentence.length > max) sentence = sentence.slice(0, max - 1).trimEnd() + "…";
    return sentence;
  }
  function issueCount(text) {
    const lines = String(text || "").split("\n").map(line => line.trim()).filter(Boolean);
    const items = lines.filter(line => /^(?:[-*+•]|\d+[.)])\s+/.test(line));
    return items.length || (lines.length ? 1 : 0);
  }
  const fileCount = handoff => new Set((handoff?.changed_files || []).filter(Boolean)).size;
  // Conclusion source order: handoff headline (phase 2), handoff summary, final reply.
  const conclusion = (handoff, reply, max = 80) => firstSentence(handoff?.headline, max) || firstSentence(handoff?.summary, max) || firstSentence(reply, max);
  function duration(ms, english) {
    if (!Number.isFinite(ms) || ms < 0) return "";
    const s = Math.round(ms / 1000), h = Math.floor(s / 3600), m = Math.floor(s % 3600 / 60), sec = s % 60;
    if (english) return h ? `${h}h ${m}m` : m ? `${m}m ${sec}s` : `${sec}s`;
    return h ? `${h} 小时 ${m} 分` : m ? `${m} 分 ${sec} 秒` : `${sec} 秒`;
  }
  const retryReasons = {rate_limit:["服务商限流","Provider rate limit"],network:["网络中断","Network error"],overloaded:["服务暂时繁忙","Provider busy"],quota:["服务商额度限制","Provider quota limit"],unknown:["请求暂时失败","Temporary failure"]};

  // "{category} · {object}" for the Run's open tool, else thinking/writing.
  function actionText(run, english, options = {}) {
    if (run?.retry) return `${(retryReasons[run.retry.category] || retryReasons.unknown)[english ? 1 : 0]} · ${pick(english, "重试", "Retry")} ${run.retry.attempt}/${run.retry.max}`;
    if (run?.phase === "starting") return pick(english, "启动中", "Starting");
    const describe = window.BotsTeamActivity?.describe, last = run?.lastActivity, open = run?.tools?.size > 0;
    let text = "";
    if (open) {
      const current = last && !last.ended ? last : {tool: [...run.tools.values()].at(-1), args: {}};
      const args = current.args || {}, title = (describe && describe({name: current.tool, args: {}}, english).title) || current.tool || pick(english, "调用工具", "Tool");
      // Same redaction as the execution trace: a command may carry KEY=secret.
      const redact = window.BotsTeamActivity?.redact || (value => String(value)), object = args.path ? redact(options.path ? options.path(args.path) : args.path)
        : args.command ? redact(String(args.command).split("\n")[0].trim()).slice(0, 40) : "";
      text = object ? `${title} · ${object}` : title;
    } else text = run?.lastStream === "text" ? pick(english, "撰写中", "Writing") : pick(english, "思考中", "Thinking");
    const todos = options.todos;
    if (Array.isArray(todos) && todos.length) {
      const counted = todos.filter(item => item.status !== "cancelled"), done = counted.filter(item => item.status === "completed").length;
      if (counted.length && done < counted.length) text += english ? ` (${done}/${counted.length})` : `（${done}/${counted.length}）`;
    }
    return text;
  }

  // ---- Model (pure) ----
  // Children of the root that no plan names: legacy or direct delegations still
  // belong to the turn, so they appear in its block instead of vanishing.
  function extras(plans, children) {
    const named = new Set((plans || []).flatMap(plan => (plan?.tasks || []).map(work => work.task_id).filter(Boolean)));
    return (children || []).filter(task => !named.has(task.id));
  }
  // One row per Bot per turn. A turn may hold several plans (the Leader resumed
  // and delegated again) plus unplanned children; a Bot given several tasks in
  // them stays one row whose stop targets all of its unfinished tasks in this
  // turn, never another turn's. Each plan keeps its own dependency keys.
  function model(plans, tasksByID, nameOf, english = false, extraTasks = []) {
    const pipeline = window.BotsTeamPipeline, rows = new Map(), seen = new Set(), nodes = [];
    for (const plan of (Array.isArray(plans) ? plans : [plans]).filter(Boolean))
      for (const node of pipeline.view(plan, tasksByID, nameOf, english).nodes.values()) {
        const id = node.work.task_id;
        if (id && seen.has(id)) continue;
        if (id) seen.add(id);
        nodes.push(node);
      }
    // Unplanned children keep their real dependencies (task IDs act as keys).
    const unplanned = extraTasks.filter(task => !seen.has(task.id)), works = unplanned.map(task => ({key: task.id, task_id: task.id, assigned_employee_id: task.assigned_employee_id, depends_on: task.dependency_task_ids || [], kind: task.kind}));
    const lookup = {tasks: [...works, ...[...tasksByID.values()].filter(task => !unplanned.includes(task)).map(task => ({key: task.id, task_id: task.id, assigned_employee_id: task.assigned_employee_id}))]};
    for (const work of works) nodes.push({work, ...pipeline.nodeState(work, tasksByID.get(work.task_id), lookup, tasksByID, nameOf, english)});
    for (const node of nodes) {
      const task = tasksByID.get(node.work.task_id), employeeID = task?.assigned_employee_id || node.work.assigned_employee_id || "";
      if (!rows.has(employeeID)) rows.set(employeeID, []);
      rows.get(employeeID).push({work: node.work, task, node});
    }
    return [...rows].map(([employeeID, items]) => {
      const live = items.filter(item => item.task && !terminal(item.task.status));
      const active = live.find(item => item.task.status === "running" && !item.task.control?.user_interrupted) || live[0];
      const issue = items.find(item => ["failed", "changes", "blocked", "stopped"].includes(item.node.state));
      const current = active || issue || items[items.length - 1];
      const stopping = live.length > 0 && live.every(item => item.task.control?.user_interrupted);
      return {employeeID, name: nameOf(employeeID), task: current.task || null, work: current.work, taskID: current.task?.id || current.work.task_id || "",
        taskIDs: items.map(item => item.task?.id || item.work.task_id).filter(Boolean), liveTaskIDs: live.map(item => item.task.id),
        // A planned task whose snapshot has not arrived yet is neither live nor finished.
        live: live.length > 0, known: items.every(item => item.task), count: items.length, state: stopping ? "stopping" : current.node.state, label: current.node.label};
    });
  }
  // Text, tone and trailing meta for one row. info: {run, handoff, reply, todos, path}.
  // info.reply is the Run's authoritative final reply; result_summary is its bounded copy.
  function rowContent(row, info = {}, english = false) {
    const task = row.task || {}, reply = String(info.reply ?? task.result_summary ?? ""), handoff = info.handoff || null, meta = [];
    if (row.count > 1) meta.push({kind: "count", text: pick(english, `${row.count} 项`, `${row.count} tasks`)});
    let text = row.label, tone = "";
    const afterVerdict = () => firstSentence(reply.split("\n").slice(1).join("\n"));
    switch (row.state) {
      case "running": text = actionText(info.run, english, info); break;
      case "approval": text = row.label + (info.capability ? ` · ${info.capability}` : ""); tone = "amber"; break;
      case "stopping": text = pick(english, "停止中…", "Stopping…"); break;
      case "done": text = conclusion(handoff, reply) || row.label; break;
      case "approved": { const rest = conclusion(handoff, "") || afterVerdict(); text = rest ? `${row.label} · ${rest}` : row.label; break; }
      case "changes": {
        const reason = reply.startsWith("ESCALATION_REQUIRED:") ? firstSentence(reply.slice(20)) : afterVerdict();
        text = reason ? `${row.label} · ${reason}` : row.label; tone = "amber";
        const open = issueCount(handoff?.unresolved_issues);
        if (open) meta.push({kind: "issues", text: pick(english, `${open} 条遗留`, `${open} open item${open === 1 ? "" : "s"}`)});
        break;
      }
      case "failed": text = firstSentence(reply) || row.label; tone = "rose"; break;
      default: break;
    }
    if (SETTLED_OK.includes(row.state) && handoff) {
      const files = fileCount(handoff);
      meta.push({kind: "files", text: pick(english, `${files} 个文件`, `${files} file${files === 1 ? "" : "s"}`)});
    }
    // The row shows one bounded sentence; its title/accessible name carry the whole one.
    const full = row.state === "done" ? conclusion(handoff, reply, 0) || text : row.state === "failed" ? firstSentence(reply, 0) || text : text;
    return {text, full, tone, meta};
  }
  function summary(rows, english, times = {}) {
    // Finished means every task of the row is loaded and terminal, never "not found yet".
    const total = rows.length, settled = rows.filter(row => !row.live && row.known !== false).length;
    const failed = rows.filter(row => row.state === "failed").length, waiting = rows.filter(row => row.state === "approval").length;
    const allSettled = total > 0 && settled === total, allOk = allSettled && rows.every(row => SETTLED_OK.includes(row.state));
    const issues = [failed ? pick(english, `${failed} 项失败`, `${failed} failed`) : "", waiting ? pick(english, `${waiting} 项等你`, `${waiting} waiting for you`) : ""].filter(Boolean);
    let progress = `${settled} / ${total} ${pick(english, "完成", "done")}`;
    if (issues.length) progress = issues.join(" · ");
    else if (allSettled) { const took = duration(times.end - times.start, english); progress += took ? ` · ${took}` : ""; }
    return {total, settled, failed, waiting, allSettled, allOk, progress, tone: issues.length ? "rose" : ""};
  }

  // ---- DOM ----
  const el = (tag, cls, text) => { const node = document.createElement(tag); node.className = cls; if (text !== undefined) node.textContent = text; return node; };
  const setText = (node, text) => { if (node.textContent !== text) node.textContent = text; };
  const glyphs = {done: "✓", approved: "✓", skipped: "✓", changes: "!", failed: "×", blocked: "–", stopped: "–"};
  const stateWords = {queued:["排队","Queued"],waiting:["等待","Waiting"],running:["执行中","Working"],approval:["等待授权","Needs approval"],done:["已完成","Done"],approved:["审查通过","Approved"],skipped:["已跳过","Skipped"],changes:["需要修改","Changes requested"],failed:["失败","Failed"],blocked:["未执行","Not run"],stopped:["已停止","Stopped"],stopping:["停止中","Stopping"]};

  class UI {
    // options: employee(id), name(emp), avatar(container, emp, size), focus(taskID),
    // interrupt(rootID, employeeID), interrupting(rootID, employeeID), continue(taskID),
    // retry(taskID), run(taskID), handoff(task, fetch), todos(taskID), capability(taskID), path(path).
    constructor(options) { this.o = options; }
    nameOf(id) { const emp = this.o.employee(id); return emp ? this.o.name(emp) : id; }
    create() { const root = el("section", "team-block"); root.setAttribute("aria-label", "Team"); return root; }
    // input: {plans (all plans of this turn) | plan, tasksByID, extra, rootID, latest, startedAt, english}
    update(root, input) {
      const english = !!input.english, plans = (input.plans || [input.plan]).filter(Boolean), plan = plans.findLast(item => item.workflow) || plans.at(-1) || {};
      const rows = model(plans, input.tasksByID, id => this.nameOf(id), english, input.extra || []);
      const tasks = rows.flatMap(row => row.taskIDs.map(id => input.tasksByID.get(id)).filter(Boolean));
      const end = Math.max(0, ...tasks.map(task => Date.parse(task.updated_at) || 0));
      const view = summary(rows, english, {start: Date.parse(input.startedAt) || Math.min(...tasks.map(task => Date.parse(task.created_at) || Infinity)), end});
      // Older settled turns fold to one line; the latest turn is always open.
      const collapsed = !input.latest && view.allSettled && root._expanded !== true;
      root._ctx = {rootID: input.rootID, english}; root.dataset.collapsed = String(collapsed);
      root.setAttribute("aria-label", pick(english, "团队", "Team"));
      if (!root._refs || root._refs.english !== english) this.build(root, english);
      const refs = root._refs, flow = plan.workflow;
      setText(refs.title, flow?.name ? pick(english, `工作流 · ${flow.name}`, `Workflow · ${flow.name}`) : pick(english, "团队", "Team"));
      refs.round.hidden = !(flow?.round > 0); if (flow?.round > 0) setText(refs.round, pick(english, `第 ${flow.round}/${flow.max_rounds} 轮`, `Round ${flow.round}/${flow.max_rounds}`));
      setText(refs.progress, view.progress); refs.progress.dataset.tone = view.tone;
      refs.bar.style.width = `${view.total ? Math.round(view.settled / view.total * 100) : 0}%`;
      refs.fold.hidden = !!input.latest || !view.allSettled;
      refs.body.hidden = collapsed; refs.summary.hidden = !collapsed;
      // Collapsed rows are not rendered, so they never request deliveries.
      if (collapsed) { this.renderSummary(root, rows, view, english, input.tasksByID); return rows; }
      const desired = rows.map(row => this.renderRow(root, row, english));
      for (let i = 0; i < desired.length; i++) if (refs.list.children[i] !== desired[i]) refs.list.insertBefore(desired[i], refs.list.children[i] || null);
      for (const [key, item] of root._rows) if (!desired.includes(item.li)) { clearTimeout(item.timer); item.li.remove(); root._rows.delete(key); }
      return rows;
    }
    build(root, english) {
      const head = el("header", "team-block-head"), title = el("span", "team-block-title"), round = el("span", "team-block-round"), progress = el("span", "team-block-progress");
      const fold = el("button", "team-block-fold", pick(english, "收起", "Collapse")); fold.type = "button";
      fold.addEventListener("click", () => { root._expanded = false; this.o.refresh?.(); });
      progress.setAttribute("role", "status"); head.append(title, round, progress, fold);
      const track = el("div", "team-block-track"), bar = el("i", ""); track.setAttribute("aria-hidden", "true"); track.appendChild(bar);
      const list = el("ul", "team-block-rows"), body = el("div", "team-block-body"); body.append(head, track, list);
      const summaryButton = el("button", "team-block-summary"); summaryButton.type = "button";
      const mark = el("span", "team-block-summary-mark"), label = el("span", "team-block-summary-text"), more = el("span", "team-block-summary-more", pick(english, "展开", "Expand"));
      mark.setAttribute("aria-hidden", "true"); summaryButton.append(mark, label, more); summaryButton.setAttribute("aria-expanded", "false");
      summaryButton.addEventListener("click", () => { root._expanded = true; this.o.refresh?.(); });
      for (const item of root._rows?.values() || []) clearTimeout(item.timer);
      root.replaceChildren(summaryButton, body);
      root._rows = new Map(); root._refs = {english, title, round, progress, fold, bar, list, body, summary: summaryButton, mark, label};
    }
    renderSummary(root, rows, view, english, tasksByID) {
      const refs = root._refs, files = new Set();
      let known = true;
      for (const row of rows) for (const id of row.taskIDs) {
        const task = tasksByID.get(id), handoff = task ? this.o.handoff?.(task, false) : null;
        if (handoff === undefined) known = false;
        for (const path of handoff?.changed_files || []) if (path) files.add(path);
      }
      const people = pick(english, `${view.total} 位成员`, `${view.total} member${view.total === 1 ? "" : "s"}`);
      let text = view.allOk ? `${people}${pick(english, "全部完成", " all done")}` : `${people} · ${view.progress}`;
      if (known && files.size) text += pick(english, ` · ${files.size} 个文件`, ` · ${files.size} file${files.size === 1 ? "" : "s"}`);
      setText(refs.mark, view.allOk ? "✓" : "!"); refs.summary.dataset.tone = view.allOk ? "" : "rose";
      setText(refs.label, `${pick(english, "团队", "Team")}  ${text}`);
    }
    renderRow(root, row, english) {
      let item = root._rows.get(row.employeeID);
      if (!item) { item = this.buildRow(root, row.employeeID); root._rows.set(row.employeeID, item); }
      item.row = row;
      const li = item.li, state = row.state;
      const info = {run: state === "running" ? this.o.run?.(row.taskID) : null, handoff: row.task && terminal(row.task.status) ? this.o.handoff?.(row.task, true) : null,
        reply: row.task && terminal(row.task.status) ? this.o.reply?.(row.taskID) ?? undefined : undefined,
        todos: state === "running" ? this.o.todos?.(row.taskID) : null, capability: state === "approval" ? this.o.capability?.(row.taskID) || "" : "", path: this.o.path};
      const content = rowContent(row, info, english);
      if (li.dataset.state !== state) {
        li.dataset.state = state;
        item.icon.replaceChildren(); item.icon.textContent = "";
        if (state === "approval" && window.BotsTeamAppearance) window.BotsTeamAppearance.mountIcon(item.icon, "shield", 13);
        else if (glyphs[state]) item.icon.textContent = glyphs[state];
      }
      const emp = this.o.employee(row.employeeID), avatarKey = `${row.employeeID}:${emp?.avatar || ""}:${emp?.role || ""}`;
      if (item.avatarKey !== avatarKey) { item.avatarKey = avatarKey; this.o.avatar(item.avatar, emp || {id: row.employeeID}, 24); }
      setText(item.name, row.name); item.name.title = row.name;
      item.text.dataset.tone = content.tone;
      // Live action text changes at most every 500ms per row; others apply at once.
      const now = Date.now(), throttle = state === "running" && item.state === "running" && now - (item.textAt || 0) < THROTTLE_MS;
      item.state = state;
      if (throttle) {
        item.pending = content.text;
        if (!item.timer) item.timer = setTimeout(() => { item.timer = null; if (item.pending !== undefined) { this.applyText(item, item.pending); item.pending = undefined; } }, THROTTLE_MS);
      } else { clearTimeout(item.timer); item.timer = null; item.pending = undefined; this.applyText(item, content.text); }
      const metaText = content.meta.map(part => part.text).join(" · "), metaKey = content.meta.map(part => `${part.kind}:${part.text}`).join("|");
      if (item.metaKey !== metaKey) { item.metaKey = metaKey; item.meta.replaceChildren(...content.meta.map(part => el("span", `team-row-meta-${part.kind}`, part.text))); }
      item.meta.hidden = !metaText;
      item.word = (stateWords[state] || stateWords.queued)[english ? 1 : 0]; item.metaText = metaText; item.full = content.full;
      this.label(item);
      // Stop: only while this Bot has unfinished tasks in this turn.
      const ctx = root._ctx, busy = state === "stopping" || !!this.o.interrupting?.(ctx.rootID, row.employeeID);
      item.stop.hidden = !row.live; item.stop.disabled = busy;
      const stopLabel = busy ? pick(english, `正在停止 ${row.name}`, `Stopping ${row.name}`) : pick(english, `停止 ${row.name}`, `Stop ${row.name}`);
      item.stop.title = stopLabel; item.stop.setAttribute("aria-label", stopLabel); item.stop.setAttribute("aria-busy", String(busy));
      // Failure is the only state that adds a second line: it needs a decision.
      const actionable = state === "failed" && !!row.task && !row.task.control?.replacement_task_id && !!(this.o.continue || this.o.retry);
      item.actions.hidden = !actionable;
      if (actionable) { setText(item.resume, pick(english, "让它继续", "Let it continue")); setText(item.reassign, pick(english, "改派…", "Reassign…")); }
      return li;
    }
    // The visible text may land later (throttle), so title and accessible name follow it.
    applyText(item, text) { setText(item.text, text); item.textAt = Date.now(); this.label(item); }
    label(item) {
      const text = item.state === "running" ? item.text.textContent : item.full || item.text.textContent, name = item.row?.name || "";
      item.main.title = `${name}\n${text}`;
      if (item.word) item.main.setAttribute("aria-label", `${name} · ${item.word} · ${text}${item.metaText ? ` · ${item.metaText}` : ""}`);
    }
    buildRow(root, employeeID) {
      const li = el("li", "team-row"), main = el("button", "team-row-main"), icon = el("span", "team-row-icon"), avatar = el("span", "team-row-avatar");
      const name = el("span", "team-row-name"), text = el("span", "team-row-text"), meta = el("span", "team-row-meta");
      icon.setAttribute("aria-hidden", "true"); main.type = "button"; li.dataset.employeeId = employeeID;
      const item = {li, main, icon, avatar, name, text, meta};
      main.addEventListener("click", () => this.o.focus(item.row?.taskID));
      main.append(icon, avatar, name, text, meta);
      const stop = el("button", "team-row-stop"), square = el("span", "team-row-stop-icon"); stop.type = "button";
      if (window.BotsTeamAppearance) window.BotsTeamAppearance.mountIcon(square, "square", 12); else square.textContent = "■";
      square.setAttribute("aria-hidden", "true"); stop.appendChild(square);
      stop.addEventListener("click", event => {
        event?.stopPropagation?.(); if (stop.disabled) return; stop.disabled = true;
        const ctx = root._ctx;
        return Promise.resolve(this.o.interrupt?.(ctx.rootID, employeeID)).finally(() => { stop.disabled = item.row?.state === "stopping" || !!this.o.interrupting?.(ctx.rootID, employeeID); });
      });
      const actions = el("div", "team-row-actions"), resume = el("button", "text-btn team-row-resume"), reassign = el("button", "text-btn team-row-reassign");
      resume.type = reassign.type = "button"; actions.hidden = true; actions.append(resume, reassign);
      resume.addEventListener("click", () => this.o.continue?.(item.row?.taskID));
      reassign.addEventListener("click", () => this.o.retry?.(item.row?.taskID));
      li.append(main, stop, actions);
      Object.assign(item, {stop, actions, resume, reassign});
      return item;
    }
  }

  window.BotsTeamTeamBlock = Object.freeze({model, extras, rowContent, summary, actionText, firstSentence, plainText, issueCount, duration, UI});
})();
