// Codex-style member rail beside the project chat. It lists the sub-Bots of the
// current team turn(s), grouped by plan stage, with live state from durable tasks.
// It never replaces the workbench (browser/files/tools) and never invents progress.
(function () {
  "use strict";
  const terminal = status => ["completed", "failed", "cancelled", "interrupted"].includes(status);
  const pick = (english, zh, en) => english ? en : zh;
  const time = task => Date.parse(task?.created_at) || 0;

  // tasks: current project-chat tasks; plansFor(rootID) -> persisted plans in order.
  function model(tasks, plansFor, nameOf, english = false, maxTurns = 3) {
    const byID = new Map(tasks.map(task => [task.id, task])), children = new Map();
    for (const task of tasks) if (task.parent_id && byID.has(task.parent_id)) (children.get(task.parent_id) || children.set(task.parent_id, []).get(task.parent_id)).push(task);
    const roots = tasks.filter(task => !task.parent_id && children.has(task.id)).sort((a, b) => time(b) - time(a) || String(b.id).localeCompare(String(a.id)));
    const live = roots.filter(root => children.get(root.id).some(child => !terminal(child.status)));
    const chosen = [...live]; if (roots[0] && !chosen.includes(roots[0])) chosen.push(roots[0]);
    const pipeline = window.BotsTeamPipeline;
    let running = 0;
    const turns = chosen.slice(0, maxTurns).map(root => {
      const kids = children.get(root.id), seen = new Set(), groups = [];
      (plansFor(root.id) || []).forEach((plan, planIndex) => {
        const view = pipeline.view(plan, byID, nameOf, english);
        view.columns.forEach((column, index) => {
          const rows = column.filter(work => byID.has(work.task_id)).map(work => {
            seen.add(work.task_id); const node = view.nodes.get(work.key);
            return row(byID.get(work.task_id), work.kind === "review" ? pick(english, "自动审查本轮改动", "Auto review of changes") : work.title, node);
          });
          if (!rows.length) return;
          let label = view.labels[index];
          if (planIndex > 0) label = pick(english, `追加 ${planIndex} · `, `Follow-up ${planIndex} · `) + label;
          if (rows.length > 1) label += pick(english, ` · ${rows.length} 个并行`, ` · ${rows.length} in parallel`);
          groups.push({ label, rows });
        });
      });
      const loose = kids.filter(task => !seen.has(task.id));
      if (loose.length) {
        const looseByID = new Map(loose.map(t => [t.id, t])), depth = new Map();
        const indexByID = new Map(loose.map((t, i) => [t.id, i]));
        const visitLoose = (t, visited) => {
          if (depth.has(t.id)) return depth.get(t.id);
          if (visited.has(t.id)) return 0;
          visited.add(t.id);
          let d = 0;
          for (const depID of t.dependency_task_ids || []) {
            const depTask = byID.get(depID);
            if (depTask) d = Math.max(d, (looseByID.has(depID) ? visitLoose(depTask, visited) : 0) + 1);
            else d = Math.max(d, 1);
          }
          depth.set(t.id, d);
          return d;
        };
        loose.sort((a, b) => {
          const aRev = a.kind === "review" ? 1 : 0, bRev = b.kind === "review" ? 1 : 0;
          if (aRev !== bRev) return aRev - bRev;
          const da = visitLoose(a, new Set()), db = visitLoose(b, new Set());
          if (da !== db) return da - db;
          const dt = time(a) - time(b);
          if (dt !== 0) return dt;
          return (indexByID.get(a.id) || 0) - (indexByID.get(b.id) || 0);
        });
        const looseRows = loose.map(task => row(task, task.kind === "review" ? pick(english, "自动审查本轮改动", "Auto review of changes") : task.title, pipeline.nodeState({ key: task.id, depends_on: task.dependency_task_ids || [] }, task, { tasks: [] }, byID, nameOf, english)));
        groups.push({ label: pick(english, "单独委派", "Direct assignments"), rows: looseRows });
      }
      const settled = kids.filter(task => terminal(task.status)).length;
      return { id: root.id, title: root.title, groups, settled, total: kids.length, live: settled < kids.length };
    });
    function row(task, title, node) {
      const live = !terminal(task.status);
      if (task.status === "running") running++;
      return { taskID: task.id, employeeID: task.assigned_employee_id, name: nameOf(task.assigned_employee_id), title, state: node.state, label: node.label, live };
    }
    return { turns, running };
  }

  const el = (tag, cls, text) => { const node = document.createElement(tag); node.className = cls; if (text !== undefined) node.textContent = text; return node; };

  class Rail {
    // options: root element, employee(id), name(emp), avatar(container, emp, size), focus(taskID), interrupt(taskID), activity(taskID) -> string
    constructor(options) {
      this.o = options; this.root = options.root; this.collapsed = options.collapsed || false; this.shape = "";
      this.root.replaceChildren();
      const head = el("header", "rail-head"); this.title = el("h2", "rail-title"); this.count = el("span", "rail-count");
      this.count.setAttribute("role", "status");
      this.toggle = el("button", "icon-btn rail-toggle"); this.toggle.type = "button";
      this.toggle.addEventListener("click", () => { this.collapsed = !this.collapsed; this.o.onCollapse?.(this.collapsed); this.shape = ""; this.render(this.last); });
      head.append(this.title, this.count, this.toggle);
      this.body = el("div", "rail-body"); this.root.append(head, this.body);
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
      this.root.dataset.collapsed = String(this.collapsed);
      this.title.textContent = pick(english, "成员", "Members");
      this.count.textContent = view.running ? pick(english, `${view.running} 运行中`, `${view.running} running`) : "";
      this.toggle.textContent = this.collapsed ? "‹" : "›";
      this.toggle.title = this.collapsed ? pick(english, "展开成员栏", "Expand member rail") : pick(english, "收起成员栏", "Collapse member rail");
      this.toggle.setAttribute("aria-label", this.toggle.title); this.toggle.setAttribute("aria-expanded", String(!this.collapsed));
      const shape = `${english}|${this.collapsed}|` + view.turns.map(turn => turn.id + ":" + turn.groups.map(group => group.label + "=" + group.rows.map(r => r.taskID + "/" + r.name).join(",")).join(";")).join("|");
      if (shape !== this.shape) this.build(view, english, shape);
      for (const turn of view.turns) {
        const refs = this.turnRefs.get(turn.id); if (!refs) continue;
        refs.progress.style.width = `${turn.total ? Math.round(turn.settled / turn.total * 100) : 0}%`;
        refs.meta.textContent = `${turn.settled}/${turn.total}`;
        for (const group of turn.groups) for (const r of group.rows) {
          const item = this.rows.get(r.taskID); if (!item) continue;
          if (item.node.dataset.state !== r.state) item.node.dataset.state = r.state;
          const activity = r.state === "running" ? this.o.activity?.(r.taskID) || "" : "";
          const status = activity && activity !== r.label ? `${r.label} · ${activity}` : r.label;
          if (item.status.textContent !== status) item.status.textContent = status;
          item.node.title = `${r.name} · ${r.title}\n${status}`;
          if (item.stop) item.stop.hidden = !r.live || r.state === "stopping";
        }
      }
    }
    build(view, english, shape) {
      this.shape = shape; this.rows = new Map(); this.turnRefs = new Map();
      const sections = [];
      if (!view.turns.length && !this.collapsed) sections.push(el("p", "rail-empty", pick(english, "Leader 分派任务后，成员会在这里并行工作；点击成员可定位其消息。", "When the Leader delegates, members work here in parallel. Click one to jump to its messages.")));
      for (const turn of view.turns) {
        const section = el("section", "rail-turn"); section.dataset.live = String(turn.live);
        const header = el("div", "rail-turn-head"), title = el("span", "rail-turn-title", turn.title), meta = el("span", "rail-turn-meta");
        const track = el("div", "rail-track"), bar = el("i", ""); track.appendChild(bar); track.setAttribute("aria-hidden", "true");
        header.append(title, meta);
        if (!this.collapsed) section.append(header, track);
        for (const group of turn.groups) {
          if (!this.collapsed) section.appendChild(el("p", "rail-stage", group.label));
          const list = el("ul", "rail-members");
          for (const r of group.rows) {
            const li = el("li", "rail-member"), main = el("button", "rail-member-main"), avatar = el("span", "rail-avatar");
            main.type = "button"; main.addEventListener("click", () => this.o.focus(r.taskID));
            this.o.avatar(avatar, this.o.employee(r.employeeID) || { id: r.employeeID }, this.collapsed ? 24 : 22);
            const text = el("span", "rail-member-text"), status = el("span", "rail-member-status");
            text.append(el("span", "rail-member-name", r.name), el("span", "rail-member-task", r.title), status);
            main.append(avatar); if (!this.collapsed) main.append(text);
            main.setAttribute("aria-label", `${r.name} · ${r.title}`);
            li.appendChild(main);
            let stop = null;
            if (!this.collapsed) {
              stop = el("button", "rail-stop"); stop.type = "button";
              window.BotsTeamAppearance?.mountIcon(stop, "square", 16);
              stop.title = pick(english, `停止 ${r.name} 的任务`, `Stop ${r.name}'s task`);
              stop.setAttribute("aria-label", stop.title);
              stop.addEventListener("click", event => { event.stopPropagation(); stop.disabled = true; Promise.resolve(this.o.interrupt(r.taskID)).finally(() => { stop.disabled = false; }); });
              li.appendChild(stop);
            }
            list.appendChild(li); this.rows.set(r.taskID, { node: li, status, stop });
          }
          section.appendChild(list);
        }
        sections.push(section); this.turnRefs.set(turn.id, { progress: bar, meta });
      }
      this.body.replaceChildren(...sections);
    }
  }

  window.BotsTeamRail = { model, Rail };
})();
