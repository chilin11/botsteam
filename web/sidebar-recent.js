// Recent is a read-only index of chat scopes, not a second conversation store.
(function () {
  "use strict";
  const byId = id => document.getElementById(id), page = 10;
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls; el.textContent = text; return el; };
  class RecentRail {
    constructor(o) {
      this.o = o; this.limit = page; this.click = 0; this.list = byId("sidebar-recent-list");
      this.tabs = [byId("tab-sidebar-projects"), byId("tab-sidebar-recent")];
      this.tabs.forEach((tab, i) => {
        tab.addEventListener("click", () => this.select(i));
        tab.addEventListener("keydown", e => {
          const next = {ArrowLeft:1-i, ArrowRight:1-i, Home:0, End:1}[e.key];
          if (next !== undefined) { e.preventDefault(); this.select(next); this.tabs[next].focus(); }
        });
      });
      this.select(localStorage.getItem("botsteam_sidebar_chat_tab") === "recent" ? 1 : 0);
    }
    select(i) {
      this.active = i === 1; this.click++;
      this.tabs.forEach((tab,j) => { tab.setAttribute("aria-selected", String(i===j)); tab.tabIndex = i===j ? 0 : -1; });
      byId("sidebar-project-list").hidden = this.active; this.list.hidden = !this.active;
      localStorage.setItem("botsteam_sidebar_chat_tab", this.active ? "recent" : "projects");
      if (this.active) { this.render(); this.refresh(true); }
    }
    async read(url) {
      const res = await this.o.api(url); if (!res.ok) throw new Error(`HTTP ${res.status}`);
      return res.json();
    }
    async refresh(force = false) {
      if (!this.active || this.pending || !force && Date.now() - this.fetched < 15000) return;
      this.pending = true; this.fetched = Date.now();
      try {
        const rows = await this.read("/api/conversations/recent");
        if (!Array.isArray(rows)) throw new Error("Invalid recent list");
        this.rows = rows.filter(r => r?.project_id && (r.channel === "direct" ? r.employee_id && !r.conversation_id : r.channel === "project" && r.conversation_id)); this.failed = false;
      } catch { this.failed = true; } finally { this.pending = false; this.render(); }
    }
    render() {
      if (!this.active) return;
      const o = this.o, en = o.language() === "en", query = o.query();
      if (this.query !== query) { this.query = query; this.limit = page; }
      const rows = (this.rows || []).map(r => {
        const direct = r.channel === "direct", title = direct ? o.name(r.employee_id) || r.title : r.title;
        const scope = direct && r.project_id.startsWith("direct_") ? (en ? "Direct chat" : "私聊") : r.project_name;
        return {r, title, scope, selected:o.selected(r)};
      }).filter(x => !query || `${x.title} ${x.scope}`.toLowerCase().includes(query));
      const visible = rows.slice(0, this.limit), more = Math.min(page, rows.length-visible.length);
      const stamp = JSON.stringify([en, query, !!this.rows, this.failed, more, visible]);
      if (this.stamp === stamp) return; this.stamp = stamp;
      const list = this.list, focus = list.contains(document.activeElement) && document.activeElement.dataset.recentKey;
      list.replaceChildren();
      if (this.failed) {
        const retry = node("button", "sidebar-recent-more", en ? "Couldn’t refresh · Retry" : "未能刷新 · 重试"); retry.type = "button";
        retry.onclick = () => this.refresh(true); list.appendChild(retry);
      } else if (!visible.length) list.appendChild(node("p", "sidebar-empty", !this.rows ? (en ? "Loading chats…" : "正在读取会话…") : query ? (en ? "No matches" : "没有匹配项") : (en ? "No recent chats" : "暂无最近会话")));
      for (const {r, title, scope, selected} of visible) {
        const row = node("button", "sidebar-item sidebar-recent-row", ""); row.type = "button"; row.title = `${title} · ${scope}`;
        row.dataset.recentKey = JSON.stringify([r.project_id,r.channel,r.conversation_id,r.employee_id]);
        if (selected) row.setAttribute("aria-current", "page");
        row.append(node("span", "sidebar-item-name", title), node("small", "sidebar-project-path", scope));
        row.onclick = () => this.open(r); list.appendChild(row);
      }
      if (more) {
        const btn = node("button", "sidebar-recent-more", en ? `Show ${more} more` : `再显示 ${more} 条`); btn.type = "button";
        btn.onclick = () => { const at = this.limit; this.limit += page; this.render(); list.querySelectorAll(".sidebar-recent-row")[at]?.focus(); }; list.appendChild(btn);
      }
      if (focus) [...list.children].find(el => el.dataset.recentKey === focus)?.focus({preventScroll:true});
    }
    async open(r) {
      const o = this.o, seq = ++this.click, nav = o.navigation(), en = o.language() === "en";
      const current = () => this.active && seq === this.click && o.navigation() === nav;
      if (o.busy()) return o.notice(en ? "Wait for the current operation to finish." : "请等待当前操作完成。");
      try {
        const pid = encodeURIComponent(r.project_id), direct = r.channel === "direct";
        const [project, chat] = await Promise.all([this.read(`/api/history/projects/${pid}`), direct ? null : this.read(`/api/conversations/${encodeURIComponent(r.conversation_id)}?project_id=${pid}`)]);
        if (!current() || o.busy()) return;
        if (project?.id !== r.project_id || (direct ? r.project_id.startsWith("direct_") && project.default_employee_id !== r.employee_id : !chat || chat.project_id !== project.id || chat.id !== r.conversation_id || chat.archived || chat.loop_id)) throw new Error(en ? "Chat no longer available" : "会话已变更或不再可用");
        // activateProject guards cross-project edits; guard same-project changes too.
        if (o.project()?.id === project.id && !o.canLeave()) return;
        if (!o.activateProject(project, direct ? {type:"bot",id:r.employee_id} : {type:"project",id:project.id})) return;
        if (chat && !o.conversations()?.openHistory(chat)) { o.notice(en ? "Could not open chat" : "未能打开会话"); return; }
        this.render();
      } catch (error) { if (current()) { o.notice(error.message); this.refresh(true); } }
    }
  }
  window.BotsTeamRecentRail = RecentRail;
})();
