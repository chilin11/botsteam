// One row per Bot in each team turn, never one stop control per pipeline step.
// Durable task status is authoritative; unrelated Bots/turns are never merged.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const pick = (english, zh, en) => english ? en : zh;
  const time = task => Date.parse(task?.created_at) || 0;

  function model(tasks, plansFor, nameOf, english = false, maxTurns = 3) {
    const byID = new Map(tasks.map(task => [task.id, task])), children = new Map();
    for (const task of tasks) if (task.parent_id && byID.has(task.parent_id)) (children.get(task.parent_id) || children.set(task.parent_id, []).get(task.parent_id)).push(task);
    // A Leader turn is listed even when the Leader did the work itself.
    const roots = tasks.filter(task => !task.parent_id && (children.has(task.id) || task.mode === "leader")).sort((a, b) => time(b) - time(a) || String(b.id).localeCompare(String(a.id)));
    const chosen = roots.filter(root => !terminal(root.status) || (children.get(root.id) || []).some(child => !terminal(child.status)));
    if (roots[0] && !chosen.includes(roots[0])) chosen.push(roots[0]);
    let running = 0;
    const turns = chosen.slice(0, maxTurns).map(root => {
      const kids = children.get(root.id) || [], byMember = new Map(), nodes = new Map(), pipeline = window.BotsTeamPipeline;
      for (const plan of plansFor(root.id) || []) {
        for (const node of pipeline.view(plan, byID, nameOf, english).nodes.values()) nodes.set(node.work.task_id, node);
      }
      const fallback = {tasks:kids.map(task => ({key:task.id, task_id:task.id, assigned_employee_id:task.assigned_employee_id, depends_on:task.dependency_task_ids || [], kind:task.kind}))};
      for (const task of kids) {
        const node = nodes.get(task.id) || pipeline.nodeState(fallback.tasks.find(work => work.task_id === task.id), task, fallback, byID, nameOf, english);
        const list = byMember.get(task.assigned_employee_id) || [];
        list.push({task, node}); byMember.set(task.assigned_employee_id, list);
      }
      const rows = [...byMember].map(([employeeID, list]) => {
        const live = list.filter(item => !terminal(item.task.status));
        const active = live.find(item => item.task.status === "running" && !item.task.control?.user_interrupted) || live[0];
        const settledIssue = list.find(item => ["changes", "failed", "blocked", "stopped"].includes(item.node.state));
        const current = active || settledIssue || list[list.length - 1];
        const stopping = live.length > 0 && live.every(item => item.task.control?.user_interrupted);
        if (list.some(item => item.node.state === "running")) running++;
        return {employeeID, taskID:current.task.id, taskIDs:list.map(item => item.task.id), liveTaskIDs:live.map(item => item.task.id), name:nameOf(employeeID), live:live.length > 0,
          state:stopping ? "stopping" : current.node.state,
          title:pick(english, `本轮 ${list.length} 项任务`, `${list.length} task${list.length === 1 ? "" : "s"} this turn`),
          label:stopping ? pick(english,"停止中…","Stopping…") : (live.length ? pick(english,`${live.length} 项未结束 · `,`${live.length} unfinished · `) : "") + current.node.label};
      });
      const settled = kids.filter(task => terminal(task.status)).length;
      // The Leader is inspectable like any Bot (thinking, replies, tools). Its stop
      // is the team stop at the top, so the row has no separate stop control.
      const leadState = pipeline?.cleanupPending(root) ? "cleanup" : terminal(root.status) ? (root.status === "completed" ? "done" : root.status === "failed" ? "failed" : "stopped") : root.phase === "waiting_children" ? "waiting" : "running";
      const lead = root.mode === "leader" ? {employeeID:root.assigned_employee_id, taskID:root.id, taskIDs:[root.id], liveTaskIDs:terminal(root.status)?[]:[root.id], name:nameOf(root.assigned_employee_id), live:!terminal(root.status), lead:true, state:leadState,
        title:pick(english,"主管 · 协调本轮","Lead · coordinates this turn"),
        label:{done:pick(english,"已完成","Done"),failed:pick(english,"失败","Failed"),stopped:pick(english,"已停止","Stopped"),waiting:pick(english,"等待成员交付","Waiting for members"),cleanup:pick(english,"等待远端清理","Waiting for remote cleanup"),running:pick(english,"执行中","Working")}[leadState]} : null;
      return {id:root.id, title:root.title, lead, groups:[{label:pick(english,"本轮 Bot","Bots this turn"),rows}], settled, total:kids.length, live:!terminal(root.status) || settled < kids.length};
    });
    return {turns, running};
  }

  const el = (tag, cls, text) => { const node = document.createElement(tag); node.className = cls; if (text !== undefined) node.textContent = text; return node; };
  class Rail {
    // interrupt(rootID, employeeID) stops this Bot's observed unfinished tasks in this turn.
    constructor(options) {
      this.o = options; this.root = options.root; this.collapsed = options.collapsed || false; this.shape = "";
      this.root.replaceChildren();
      const head = el("header", "rail-head"); this.title = el("h2", "rail-title"); this.count = el("span", "rail-count"); this.count.setAttribute("role", "status");
      this.toggle = el("button", "icon-btn rail-toggle"); this.toggle.type = "button";
      this.toggle.addEventListener("click", () => { this.collapsed = !this.collapsed; this.o.onCollapse?.(this.collapsed); this.shape = ""; this.render(this.last); });
      head.append(this.title, this.count, this.toggle); this.body = el("div", "rail-body"); this.root.append(head, this.body);
    }
    update(tasks, plansFor, english = false, visible = true) {
      this.root.hidden = !visible; this.english = english;
      if (!visible) return null;
      this.last = model(tasks, plansFor, id => { const emp = this.o.employee(id); return emp ? this.o.name(emp) : id; }, english);
      this.render(this.last); return this.last;
    }
    render(view) {
      if (!view) return;
      const english = this.english;
      this.root.dataset.collapsed = String(this.collapsed); this.title.textContent = pick(english, "成员", "Members");
      this.count.textContent = view.running ? pick(english, `${view.running} 个 Bot 运行中`, `${view.running} running`) : "";
      this.toggle.textContent = this.collapsed ? "‹" : "›";
      this.toggle.title = this.collapsed ? pick(english, "展开成员栏", "Expand member rail") : pick(english, "紧凑成员栏", "Compact member rail");
      this.toggle.setAttribute("aria-label", this.toggle.title); this.toggle.setAttribute("aria-expanded", String(!this.collapsed));
      const shape = `${english}|${this.collapsed}|` + JSON.stringify(view.turns.map(turn => [turn.id,turn.title,turn.lead?.name,turn.groups[0].rows.map(row => [row.employeeID,row.name])]));
      if (shape !== this.shape) this.build(view, english, shape);
      for (const turn of view.turns) {
        const refs = this.turnRefs.get(turn.id); if (!refs) continue;
        refs.section.dataset.live = String(turn.live);
        refs.progress.style.width = `${turn.total ? Math.round(turn.settled / turn.total * 100) : 0}%`; refs.meta.textContent = turn.total ? `${turn.settled}/${turn.total}` : "";
        for (const r of [turn.lead, ...turn.groups[0].rows].filter(Boolean)) {
          const item = this.rows.get(`${turn.id}:${r.employeeID}`); if (!item) continue;
          item.current = r;
          const busy = !!this.o.interrupting?.(turn.id,r.employeeID) || r.state === "stopping";
          item.node.dataset.state = busy ? "stopping" : r.state;
          item.status.textContent = busy ? pick(english,"停止中…","Stopping…") : r.label;
          item.summary.textContent = r.title; item.main.title = `${r.name} · ${r.title}\n${r.label}`;
          item.stop.hidden = !!r.lead; item.stop.disabled = !r.live || busy;
          item.stopLabel.textContent = busy ? pick(english,"停止中","Stopping") : r.live ? pick(english,"停止","Stop") : pick(english,"已结束","Settled");
          item.stop.title = r.live ? pick(english,`停止 ${r.name}（本轮全部未结束任务）`,`Stop ${r.name} (all unfinished tasks this turn)`) : pick(english,`${r.name} 本轮已结束`,`${r.name} has settled this turn`);
          item.stop.setAttribute("aria-label", item.stop.title); item.stop.setAttribute("aria-busy", String(busy));
        }
      }
    }
    build(view, english, shape) {
      this.shape = shape; this.rows = new Map(); this.turnRefs = new Map(); const sections = [];
      if (!view.turns.length && !this.collapsed) sections.push(el("p", "rail-empty", pick(english,"Leader 分派后，每个 Bot 在这里单独停止；步骤仅供查看。","Each delegated Bot can be stopped here. Pipeline steps are for inspection.")));
      for (const turn of view.turns) {
        const section = el("section", "rail-turn"), header = el("div", "rail-turn-head"), title = el("span", "rail-turn-title", turn.title), meta = el("span", "rail-turn-meta");
        title.title = turn.title; const track = el("div", "rail-track"), bar = el("i", ""); track.appendChild(bar); track.setAttribute("aria-hidden", "true"); header.append(title, meta); section.append(header); if (!this.collapsed) section.append(track);
        const list = el("ul", "rail-members");
        for (const r of [turn.lead, ...turn.groups[0].rows].filter(Boolean)) {
          const key = `${turn.id}:${r.employeeID}`, li = el("li", r.lead ? "rail-member rail-lead" : "rail-member"), main = el("button", "rail-member-main"), avatar = el("span", "rail-avatar");
          li.dataset.employeeId = r.employeeID; li.dataset.rootId = turn.id;
          main.type = "button"; main.addEventListener("click", () => this.o.focus(this.rows.get(key)?.current.taskID || r.taskID));
          this.o.avatar(avatar,this.o.employee(r.employeeID) || {id:r.employeeID},28);
          const text = el("span", "rail-member-text"), summary = el("span", "rail-member-task"), status = el("span", "rail-member-status");
          text.append(el("span","rail-member-name",r.name),summary,status); main.append(avatar,text); main.setAttribute("aria-label",pick(english,`查看 ${r.name}`,`Inspect ${r.name}`));
          const stop = el("button", "rail-stop"), stopLabel = el("span", "rail-stop-label"); stop.type = "button";
          const icon = el("span", "rail-stop-icon"); if(window.BotsTeamAppearance)window.BotsTeamAppearance.mountIcon(icon,"square",12); else icon.textContent="■"; stop.append(icon,stopLabel);
          stop.addEventListener("click",event => {
            event.stopPropagation(); if(stop.disabled)return; stop.disabled=true;
            return Promise.resolve(this.o.interrupt(turn.id,r.employeeID)).finally(() => {
              const item=this.rows.get(key); if(item)item.stop.disabled=!item.current.live || !!this.o.interrupting?.(turn.id,r.employeeID);
            });
          });
          li.append(main,stop); list.appendChild(li); this.rows.set(key,{node:li,main,status,summary,stop,stopLabel,current:r});
        }
        section.appendChild(list); sections.push(section); this.turnRefs.set(turn.id,{section,progress:bar,meta});
      }
      this.body.replaceChildren(...sections);
    }
  }
  window.BotsTeamRail = {model,Rail};
})();
