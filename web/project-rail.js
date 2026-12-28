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
  // Status polls should not rebuild the same rows or check unread state for hidden Bots.
  ProjectRail.bots = function (o) {
    const list = document.getElementById("sidebar-bot-list");
    if (!list) return;
    const {en, query, fast} = o, shown = [];
    let unknown = !o.reachable;
    for (const emp of o.employees) {
      const activity = o.reachable ? window.BotsTeamProjectLive?.employee?.(emp.id) : {state:"unknown", text:en ? "Status unknown" : "状态未知"};
      const isRunning = activity?.state === "running";
      if (!activity || activity.state === "unknown") unknown = true;
      if (!query && !isRunning) continue;
      const label = o.name(emp);
      if (query && !`${label} ${emp.name || ""} ${emp.model_id || ""}`.toLowerCase().includes(query) && !(emp.role || "").toLowerCase().includes(query)) continue;
      const isSelected = o.selected === emp.id;
      const time = activity?.text || (isRunning ? (en ? "Active" : "运行中") : window.BotsTeamTargets.available(emp) ? (en ? "Ready" : "就绪") : (en ? "Disabled" : "已停用"));
      shown.push({emp, label, activity, isRunning, isSelected, time, unread:window.BotsTeamNotifications?.hasUnread?.("", "", emp.id)});
    }
    const signature = JSON.stringify([en, !!query, !shown.length && !query && unknown, !!fast,
      shown.map(({emp, label, activity, isRunning, isSelected, time, unread}) => [emp.id, unread, o.role(emp), label, emp.role || "", emp.model_id || "", emp.provider_id || "",
        !!emp.fast_mode, emp.fast_mode_supported ?? null, activity?.state || "", time, isRunning, isSelected])]);
    if (list.dataset.signature === signature) { fast?.refresh(); return; }
    list.dataset.signature = signature;
    list.replaceChildren();
    const make = window.BotsTeamDom.node;
    if (!shown.length) list.appendChild(make("p", "sidebar-empty", query ? o.noMatches : unknown ? (en ? "Status unknown" : "状态未知") : (en ? "No Bots running · search to start a chat" : "暂无运行中的 Bot，可搜索成员开聊")));

    shown.forEach(({emp, label, isRunning, isSelected, time, unread}) => {
      const item = make("button", "sidebar-item sidebar-bot-item" + (isSelected ? " is-active" : "") + (isRunning ? " is-running" : ""));
      item.type = "button"; item.dataset.botId = emp.id;
      if (isSelected) item.setAttribute("aria-current", "page");

      const avatar = make("span", "sidebar-item-avatar"); o.avatar(avatar, emp, 28);
      const name = make("span", "sidebar-item-name sidebar-bot-name", label);
      name.title = name.textContent;
      const topRow = make("div", "sidebar-bot-top-row");
      if (unread) window.BotsTeamNotifications.appendDot(item, topRow);
      topRow.append(name, make("span", "sidebar-bot-time", time));
      const sub = make("div", "sidebar-bot-sub", emp.model_id || (en ? "Model not configured" : "未配置模型"));
      sub.title = [emp.provider_id, emp.model_id].filter(Boolean).join(" / ");
      const info = make("div", "sidebar-bot-info");
      info.append(topRow, sub); item.append(avatar, info);

      item.addEventListener("click", () => o.open(emp.id));
      list.appendChild(fast?.wrap(item, emp) || item);
    });
    fast?.refresh();
  };
  window.BotsTeamProjectRail = ProjectRail;
})();
