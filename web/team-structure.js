// Compact, deterministic task graph. No extra history, scheduler or inferred work.
(function () {
  "use strict";
  const WIDTH = 184, HEIGHT = 76, STEP_X = 220, STEP_Y = 88, PAD = 16;
  const pick = (english, zh, en) => english ? en : zh;
  const el = (tag, cls, text) => { const node = document.createElement(tag); node.className = cls; if (text !== undefined) node.textContent = text; return node; };
  const svgEl = tag => document.createElementNS("http://www.w3.org/2000/svg", tag);
  let nextID = 0;

  function layout(nodes, root, tasksByID, nameOf, english = false) {
    const byID = new Map(nodes.map(node => [node.id, node])), depths = new Map();
    const parents = node => [...new Set(node.dependencies || [])].filter(id => id !== node.id && byID.has(id));
    const depth = (node, seen = new Set()) => {
      if (depths.has(node.id)) return depths.get(node.id);
      if (seen.has(node.id)) return 0;
      const next = new Set(seen); next.add(node.id);
      const value = Math.max(0, ...parents(node).map(id => depth(byID.get(id), next) + 1));
      depths.set(node.id, value); return value;
    };
    const columns = [];
    for (const node of nodes) (columns[depth(node)] ||= []).push(node);
    const groups = columns.filter(Boolean);
    if (root) {
      const state = window.BotsTeamPipeline.nodeState({kind: root.kind}, root, {tasks: []}, tasksByID, nameOf, english);
      if (root.phase === "waiting_children") state.label = pick(english, "等待成员", "Waiting for team");
      groups.unshift([{id: root.id, work: {task_id: root.id}, ...state}]);
    }
    const rows = Math.max(1, ...groups.map(column => column.length));
    const height = PAD * 2 + rows * STEP_Y - (STEP_Y - HEIGHT);
    const placed = groups.flatMap((column, index) => column.map((node, row) => {
      const task = tasksByID.get(node.work.task_id), employeeID = task?.assigned_employee_id || node.work.assigned_employee_id;
      return {...node, name: nameOf(employeeID || ""), title: task?.title || node.work.title || "", known: !!task,
        x: PAD + index * STEP_X, y: PAD + (rows - column.length) * STEP_Y / 2 + row * STEP_Y};
    }));
    const edges = nodes.flatMap(node => {
      const dependencies = parents(node);
      if (dependencies.length) return dependencies.map(from => ({from, to: node.id, kind: "dependency"}));
      return root ? [{from: root.id, to: node.id, kind: "delegation"}] : [];
    });
    return {nodes: placed, edges, width: PAD * 2 + Math.max(0, groups.length - 1) * STEP_X + WIDTH, height};
  }

  class UI {
    constructor(options) {
      this.o = options; this.open = true; this.items = new Map();
      this.el = el("section", "team-structure");
      this.toggle = el("button", "team-structure-toggle"); this.toggle.type = "button";
      this.legend = el("span", "team-structure-legend");
      const header = el("div", "team-structure-header"); header.append(this.toggle, this.legend);
      this.scroll = el("div", "team-structure-scroll"); this.scroll.id = `team-structure-${++nextID}`;
      this.scroll.setAttribute("tabindex", "0"); this.scroll.setAttribute("role", "group");
      this.toggle.setAttribute("aria-controls", this.scroll.id);
      this.canvas = el("div", "team-structure-canvas"); this.svg = svgEl("svg"); this.svg.setAttribute("aria-hidden", "true");
      this.canvas.append(this.svg); this.scroll.append(this.canvas); this.el.append(header, this.scroll);
      this.toggle.addEventListener("click", () => { this.open = !this.open; this.setOpen(); });
    }
    setOpen() {
      this.scroll.hidden = !this.open; this.legend.hidden = !this.open;
      this.toggle.setAttribute("aria-expanded", String(this.open));
      this.toggle.textContent = pick(this.english, "任务结构图", "Task structure") + (this.open ? " ▾" : " ▸");
    }
    update(input) {
      this.english = !!input.english; this.setOpen();
      this.scroll.setAttribute("aria-label", pick(this.english, "任务关系图，可横向和纵向滚动，点击节点查看详情", "Task graph, scroll in either direction and select a node for details"));
      this.legend.textContent = pick(this.english, "虚线：派工 · 实线：依赖", "Dashed: delegation · solid: dependency");
      const view = layout(input.nodes, input.root, input.tasksByID, input.nameOf, this.english);
      this.el.hidden = !input.nodes.length;
      const signature = JSON.stringify([view, this.english]);
      if (signature === this.signature) return;
      this.signature = signature;
      this.canvas.style.width = `${view.width}px`; this.canvas.style.height = `${view.height}px`;
      const positions = new Map(view.nodes.map(node => [node.id, node]));
      const paths = view.edges.map(edge => {
        const from = positions.get(edge.from), to = positions.get(edge.to);
        const sx = from.x + WIDTH, sy = from.y + HEIGHT / 2, tx = to.x, ty = to.y + HEIGHT / 2, mid = (sx + tx) / 2;
        const path = svgEl("path"); path.setAttribute("data-from", edge.from); path.setAttribute("data-to", edge.to);
        path.setAttribute("class", `team-structure-edge is-${edge.kind}`);
        path.setAttribute("d", `M${sx},${sy} C${mid},${sy} ${mid},${ty} ${tx - 6},${ty} M${tx - 6},${ty - 3} L${tx},${ty} L${tx - 6},${ty + 3}`);
        return path;
      });
      this.svg.setAttribute("width", view.width); this.svg.setAttribute("height", view.height); this.svg.replaceChildren(...paths);
      const keep = new Set();
      for (const node of view.nodes) {
        keep.add(node.id);
        let item = this.items.get(node.id);
        if (!item) {
          const button = el("button", "team-structure-node"), name = el("strong", "team-structure-name"), status = el("span", "team-structure-status"), title = el("span", "team-structure-task");
          button.type = "button"; button.append(name, status, title); button.addEventListener("click", () => this.o.focus?.(node.id));
          item = {button, name, status, title}; this.items.set(node.id, item); this.canvas.append(button);
        }
        item.button.style.left = `${node.x}px`; item.button.style.top = `${node.y}px`;
        item.button.dataset.taskId = node.id; item.button.dataset.state = node.state; item.button.disabled = !node.known;
        item.name.textContent = node.name; item.status.textContent = node.label; item.title.textContent = node.title;
        const dependencies = view.edges.filter(edge => edge.to === node.id && edge.kind === "dependency").map(edge => positions.get(edge.from).name);
        const description = [node.name, node.title, node.label, dependencies.length ? pick(this.english, "依赖：", "Depends on: ") + dependencies.join(" · ") : ""].filter(Boolean).join("\n");
        item.button.title = description; item.button.setAttribute("aria-label", description);
      }
      for (const [id, item] of this.items) if (!keep.has(id)) { item.button.remove(); this.items.delete(id); }
    }
  }
  window.BotsTeamStructure = Object.freeze({layout, UI});
})();
