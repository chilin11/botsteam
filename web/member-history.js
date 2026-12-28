// Inspector-only presentation: stable disclosures over the shared Activity DOM.
// No events, tool statuses, replies or follow/scroll state are copied here.
(function () {
  "use strict";
  const LONG_HISTORY = 60, RECENT_RECORDS = 24;
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const { node } = window.BotsTeamDom;
  const runKey = (taskID, runID) => JSON.stringify([taskID, runID]);
  const entryKey = (taskID, runID, entry, index) => JSON.stringify([taskID, runID, entry.kind, ["tool", "question", "diagnostic"].includes(entry.kind) ? entry.id : index]);
  function reconcileChildren(parent, desired) {
    for (let i = 0; i < desired.length; i++) if (parent.children[i] !== desired[i]) parent.insertBefore(desired[i], parent.children[i] || null);
    const keep = new Set(desired);
    for (const child of Array.from(parent.children)) if (!keep.has(child)) child.remove();
  }

  // Fold adjacent observed calls, never infer that an arbitrary command is read-only.
  // Each history bucket reconciles independently so a new call cannot enter an old prefix.
  function reconcileExploration(parent, rows, {english, status, phase}) {
    const family = row => {
      const c = row._call;
      if (!c || c.approval || window.BotsTeamCommandJobs?.receipt?.(c) || c.error || c.unconfirmed || c.handedOff || (!c.ended && (status !== 'running' || ['waiting_approval','waiting_input'].includes(phase)))) return '';
      if (c.incomplete || c.readConflict || c.itemsClipped || c.items?.some(item => ['partial','error'].includes(item.status))) return '';
      if (c.name === 'read_batch') return c.ended && c.batchItems > 0 && c.batchComplete === c.batchItems ? 'batch' : '';
      if (['code_query','code_context'].includes(c.name)) return c.ended ? 'code' : '';
      if (['edit','write','codemode'].includes(c.name)) return c.name;
      if (['bash','powershell'].includes(c.name)) return 'command';
      return c.name === 'read' ? 'read' : ['grep', 'find'].includes(c.name) ? 'search' : c.name === 'ls' ? 'list' : '';
    };
    const category = kind => ['read','search','list','batch','code'].includes(kind) ? 'explore' : ['edit','write'].includes(kind) ? 'change' : kind;
    const desired = [];
    for (let i = 0; i < rows.length;) {
      const first = rows[i++];
      const group = category(family(first));
      if (!group) { desired.push(first); continue; }
      const members = [first];
      const batch = group === 'codemode';
      while (i < rows.length) {
        const next = rows[i], kind = family(next);
        if (!kind || next._call.explorationEpoch !== first._call.explorationEpoch) break;
        if (batch) {
          // Only explicit <parent call id>/<index> children, never nearby unrelated calls.
          if (kind === 'codemode' || next._call.id.replace(/\/\d+$/, '') !== first._call.id || next._call.id === first._call.id) break;
        } else if (category(kind) !== group) break;
        members.push(next); i++;
      }
      if (members.length === 1) { desired.push(first); continue; }
      let box = first._explorationBox;
      if (!box) {
        box = node('details', 'activity-exploration');
        box.append(node('summary', 'member-history-summary'), node('div', 'activity-exploration-body'));
        first._explorationBox = box;
        box.open = members.some(row => row._open);
      } else if (!box.open && members.some(row => row._open && row.parentElement !== box.children[1])) {
        box.open = true;
      }
      const counts = {search:0, read:0, list:0, batch:0, code:0, edit:0, write:0, command:0, codemode:0};
      let running = 0;
      for (const row of members) { counts[family(row)]++; if (!row._call.ended) running++; }
      const parts = [];
      for (const [kind, zh, one, many] of [['search','搜索','search','searches'],['read','读取','read','reads'],['list','列目录','listing','listings'],
        ['batch','批读','batch read','batch reads'],['code','代码查询','code query','code queries'],
        ['edit','修改','edit','edits'],['write','写入','write','writes'],['command','命令','command','commands']]) {
        const n = counts[kind];
        if (n) parts.push(english ? `${n} ${n === 1 ? one : many}` : `${zh} ${n} 次`);
      }
      if (running) parts.push(running === 1 ? (english ? 'Running' : '进行中') : (english ? `${running} running` : `${running} 项进行中`));
      box.classList.toggle('is-active', running > 0);
      const label = parts.join(' · ');
      if (box.children[0].textContent !== label) box.children[0].textContent = label;
      reconcileChildren(box.children[1], members);
      desired.push(box);
    }
    reconcileChildren(parent, desired);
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
    // The explicitly inspected older turn stays fully open; it is what the reader asked for.
    for (const task of tasks) if (task.id !== options.focus) for (const [id, run] of projection?.tasks?.get(task.id)?.runs || []) {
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
      reconcile(container, desired, context) {
        const {taskID, runID, english, rows} = context, plan = plans.get(runKey(taskID, runID));
        if (!plan) { reconcileExploration(container, desired, context); return; }
        const keys = new Map(Array.from(rows, ([key, row]) => [row, key]));
        // The projection appends records. Keep a contiguous original prefix only;
        // never collect matching rows across a newly inserted event or reorder it.
        let count = 0;
        while (count < desired.length && plan.keys.has(keys.get(desired[count]))) count++;
        if (!count) { reconcileExploration(container, desired, context); return; }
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
        reconcileExploration(plan.body, desired.slice(0, count), context);
        reconcileExploration(container, [plan.box, ...desired.slice(count)], context);
      }
    };
    return trace._memberHistory;
  }
  // A main chat belongs to one Bot. Clicking its newest started turn follows new
  // turns; clicking an older turn pins that turn. Queued roots never take over.
  // The pin is decided once per explicit inspection (pin === undefined).
  function mainFocus(roots, task, pin) {
    const started = roots.filter(item => item.id === task.id || item.status !== "pending"), latest = (started.length ? started : roots).at(-1) || task;
    if (pin === undefined || pin && !roots.some(item => item.id === pin)) pin = latest.id === task.id ? "" : task.id;
    return {pin, task: pin ? roots.find(item => item.id === pin) : latest};
  }
  // A task the user explicitly continued is represented by its newest continuation.
  function continuations(task, lookup) {
    const seen = new Set([task.id]);
    for (let hops = 0; hops < 8 && task.control?.replacement_task_id; hops++) {
      const next = lookup?.(task.control.replacement_task_id);
      if (!next || seen.has(next.id) || next.project_id !== task.project_id) break;
      seen.add(next.id); task = next;
    }
    return task;
  }
  function reveal(scroll, trace, taskID) {
    const turn = Array.from(trace?.querySelectorAll?.(".member-chat-turn") || []).find(el => el.dataset.taskId === taskID);
    if (!scroll?.active || !turn) return;
    scroll.release();
    const offset = turn.getBoundingClientRect().top - scroll.el.getBoundingClientRect().top;
    scroll.write(scroll.el.scrollTop + offset - 8);
    scroll.anchor = {node: turn, offset: turn.getBoundingClientRect().top - scroll.el.getBoundingClientRect().top};
  }
  function updateFailures(view, scroll, english) {
    const runs = (view.trace._turnViews?.get(view.taskID)?.body || view.trace)._runViews;
    const failures = [];
    for (const body of runs?.values() || []) for (const row of body._failedCalls || []) failures.push(row);
    const slot = view.failureSlot;
    let button = slot.children[0];
    if (button?._target && !failures.includes(button._target)) {
      button._target.classList.toggle('is-located',false); button._target = null;
    }
    if (!failures.length) {
      if (button) slot.replaceChildren();
      slot.hidden = true;
      return;
    }
    slot.hidden = false;
    if (!button) {
      button = node('button','member-failure-link'); button.type = 'button'; slot.appendChild(button);
      button.addEventListener('click', () => {
        const {rows, scroll, hero, render} = button._navigation;
        const index = rows.indexOf(button._target);
        const row = rows[index > 0 ? index - 1 : rows.length - 1];
        if (!scroll?.active || !scroll.el.contains(row)) return;
        for (let el = row.parentElement; el && el !== scroll.el; el = el.parentElement) if (el.tagName === 'DETAILS') el.open = true;
        button._target?.classList.toggle('is-located',false);
        button._target = row; row.classList.toggle('is-located',true); render();
        scroll.reveal(row, hero.getBoundingClientRect().height + 6);
      });
    }
    const render = () => {
      const count = failures.length, current = failures.indexOf(button._target) + 1;
      const position = current && count > 1 ? `${current}/${count}` : count;
      const label = english ? `Failed calls · ${position}` : `调用失败 · ${position}`;
      if (button.textContent !== label) button.textContent = label;
      const action = current && count > 1 ? (english ? 'Cycle through earlier failures' : '循环定位上一条失败记录') : (english ? 'Locate the last failed call in this task' : '定位此任务最后一条失败记录');
      button.title = action; button.setAttribute('aria-label', `${label} · ${action}`);
    };
    button._navigation = {rows:failures, scroll, hero:view.root.children[0], render};
    render();
  }
  window.BotsTeamMemberHistory = Object.freeze({identity, forTrace, mainFocus, continuations, reveal, reconcileExploration, updateFailures});
})();
