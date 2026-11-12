// Inspector-only presentation: stable disclosures over the shared Activity DOM.
// No events, tool statuses, replies or follow/scroll state are copied here.
(function () {
  "use strict";
  const LONG_HISTORY = 60, RECENT_RECORDS = 24;
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  const runKey = (taskID, runID) => JSON.stringify([taskID, runID]);
  const entryKey = (taskID, runID, entry, index) => JSON.stringify([taskID, runID, entry.kind, ["tool", "question", "diagnostic"].includes(entry.kind) ? entry.id : index]);
  function reconcileChildren(parent, desired) {
    for (let i = 0; i < desired.length; i++) if (parent.children[i] !== desired[i]) parent.insertBefore(desired[i], parent.children[i] || null);
    const keep = new Set(desired);
    for (const child of Array.from(parent.children)) if (!keep.has(child)) child.remove();
  }

  // Optional planWork.batch = {id, number, title} is supplied by the owner of
  // team_plan. Without that evidence, label the actual parent as a round, not a batch.
  function identity(meta, {task, planWork, parentTask, english, main}) {
    const T = (zh, en) => english ? en : zh, batch = planWork?.batch;
    let label = "";
    if (batch && (batch.id || Number.isInteger(batch.number) && batch.number > 0)) {
      label = T("所属批次", "Batch") + " · " + (Number.isInteger(batch.number) && batch.number > 0 ? String(batch.number) : String(batch.id));
      if (batch.title) label += " · " + batch.title;
    } else if (task.parent_id) {
      const sameScope = parentTask?.id === task.parent_id && parentTask.project_id === task.project_id && parentTask.conversation_id === task.conversation_id;
      label = T("所属轮次", "Round") + " · " + (sameScope && parentTask.title || task.parent_id);
    } else if (main) label = T("主会话", "Main chat");
    if (label) { const context = node("div", "member-inspector-context", label); context.title = label; meta.appendChild(context); }
  }

  function snapshot(projection, tasks, options) {
    const runs = [];
    for (const task of tasks) for (const [id, run] of projection?.tasks?.get(task.id)?.runs || []) {
      const records = run.entries.map((entry, index) => ({entry, key:entryKey(task.id, id, entry, index)})).filter(({entry}) => entry.kind !== "diagnostic" || options.showDiagnostics);
      if (records.length) runs.push({task, id, run, records});
    }
    const plans = new Map();
    if (runs.reduce((sum, run) => sum + run.records.length, 0) < LONG_HISTORY) return plans;
    for (const item of runs) {
      // A whole settled older Run is a natural boundary. In a long latest Run,
      // stop before a complete projected event/assistant-message row; never split text.
      const settled = terminal(item.run.status || item.task.status);
      let count = settled && item !== runs.at(-1) ? item.records.length : Math.max(0, item.records.length - RECENT_RECORDS);
      const pending = item.records.findIndex(({entry}) => entry.kind === "question" && entry.answerKind === "pending" || !settled && entry.kind === "tool" && !entry.ended);
      if (pending >= 0) count = Math.min(count, pending);
      if (!count) continue;
      plans.set(runKey(item.task.id, item.id), {keys:new Set(item.records.slice(0, count).map(record => record.key)), count, runID:item.id});
    }
    return plans;
  }

  // Called before Activity renders, once per mounted trace. The frozen set of
  // original entry identities is disclosure state, not a second event projection.
  // New Runs/roots/entries remain in order and are never moved into old buckets.
  function forTrace(trace, projection, tasks, options = {}) {
    if (trace._memberHistory) return trace._memberHistory;
    const plans = snapshot(projection, tasks, options);
    trace._memberHistory = {
      reconcile(container, desired, {taskID, runID, english, rows}) {
        const plan = plans.get(runKey(taskID, runID));
        if (!plan) { reconcileChildren(container, desired); return; }
        const keys = new Map(Array.from(rows, ([key, row]) => [row, key]));
        // The projection appends records. Keep a contiguous original prefix only;
        // never collect matching rows across a newly inserted event or reorder it.
        let count = 0;
        while (count < desired.length && plan.keys.has(keys.get(desired[count]))) count++;
        if (!count) { reconcileChildren(container, desired); return; }
        if (!plan.box) {
          plan.box = node("details", "member-history-group");
          plan.summary = node("summary", "member-history-summary");
          plan.body = node("div", "member-history-body");
          plan.box.append(plan.summary, plan.body);
        }
        const runLabel = plan.runID === "legacy" ? (english ? "Recorded events" : "已保存事件") : `Run ${plan.runID}`;
        const label = english ? `Earlier execution · ${count} records · ${runLabel}` : `较早执行 · ${count} 条记录 · ${runLabel}`;
        if (plan.summary.textContent !== label) plan.summary.textContent = label;
        plan.summary.title = label;
        reconcileChildren(plan.body, desired.slice(0, count));
        reconcileChildren(container, [plan.box, ...desired.slice(count)]);
      }
    };
    return trace._memberHistory;
  }
  window.BotsTeamMemberHistory = Object.freeze({identity, forTrace});
})();
