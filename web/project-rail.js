// Project selection changes the workspace. Disclosure only changes the sidebar.
(function () {
  "use strict";
  const el = (tag, cls) => { const node = document.createElement(tag); node.className = cls; return node; };
  class ProjectRail {
    render(o) {
      const list = document.getElementById("sidebar-project-list");
      if (!list) return;
      const focusID = document.activeElement?.dataset?.projectId;
      if (this.selected !== o.selected) { this.selected = o.selected; this.collapsed = false; }
      const rows = o.projects.map(p => ({p, label:o.name(p), root:window.BotsTeamWorkspace.root(p) || ""}));
      const counts = entries => { const map = new Map(); for (const {label} of entries) map.set(label, (map.get(label) || 0) + 1); return map; };
      const visible = rows.filter(r => !o.query || `${r.label} ${r.root}`.toLowerCase().includes(o.query));
      const names = counts(visible);
      list.replaceChildren(); o.rail(null);
      if (!visible.length) { const empty = el("p", "sidebar-empty"); empty.textContent = o.empty; list.appendChild(empty); }
      for (const {p, label, root} of visible) {
        const selected = o.selected === p.id, remote = window.BotsTeamWorkspace.isRemote(p);
        const item = el("button", "sidebar-item" + (selected ? " is-active" : "")); item.type = "button"; item.dataset.projectId = p.id;
        item.title = remote ? `SSH · ${p.name || ""}\n${root}` : root || p.name || p.id;
        if (selected) item.setAttribute("aria-current", "page");
        const avatar = el("span", "sidebar-item-avatar"); o.icon(avatar, remote ? "globe" : "folder", 18);
        const info = el("span", "project-item-info"), name = el("span", "sidebar-item-name"); name.textContent = label; info.appendChild(name);
        if (names.get(label) > 1 && root) { const path = el("span", "sidebar-project-path"); path.textContent = root; info.appendChild(path); }
        item.append(avatar, info); window.BotsTeamProjectLive?.mount(item);
        const row = el("div", "sidebar-project-row"), remove = el("button", "sidebar-project-delete"); remove.type = "button";
        remove.title = o.en ? "Delete project (keep files)" : "删除项目（保留工程文件）"; remove.setAttribute("aria-label", remove.title); o.icon(remove, "trash", 14);
        remove.disabled = !!o.manager?.deleting.has(p.id); remove.setAttribute("aria-busy", String(remove.disabled));
        remove.addEventListener("click", event => { event.stopPropagation(); o.manager?.remove(p); });
        row.append(item, remove); list.appendChild(row);
        const rail = selected && o.hasConversations ? el("div", "sidebar-conversations") : null;
        if (rail) { rail.id = "active-project-conversations"; list.appendChild(rail); item.setAttribute("aria-controls", rail.id); }
        const disclose = open => {
          if (rail) { this.collapsed = !open; rail.hidden = !open; if (!open) o.fold?.(); o.rail(rail); }
          item.setAttribute("aria-expanded", String(!!rail && open));
        };
        disclose(!this.collapsed);
        const openProject = () => { if (o.open(p.id) && o.query) o.clearFilter(); };
        item.addEventListener("click", () => { if (selected) disclose(this.collapsed); else openProject(); });
        item.addEventListener("keydown", event => {
          if (event.key === "ArrowLeft" && rail) { event.preventDefault(); disclose(false); }
          if (event.key === "ArrowRight") { event.preventDefault(); if (rail) disclose(true); else if (!selected) openProject(); }
        });
        if (p.id === focusID) item.focus?.({preventScroll:true});
      }
    }
  }
  window.BotsTeamProjectRail = ProjectRail;
})();
