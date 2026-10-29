// Project conversations: many chat threads per project. Durable tasks stay the only
// history; a conversation only groups root requests (members inherit it server-side).
(function () {
  "use strict";
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  const storageKey = projectID => `botsteam_conversation:${projectID}`;
  class Conversations {
    // options: api(url, init), project(), language(), icon(el, name, size), onSelect(id), notice(message, error)
    constructor(options) { this.o = options; this.list = []; this.archived = []; this.selected = ""; this.scope = ""; this.sequence = 0; this.showArchived = false; this.editing = ""; this.editDrafts = new Map(); this.busy = false; }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    reset() { this.sequence++; this.list = []; this.archived = []; this.selected = ""; this.scope = this.o.project()?.id || ""; this.showArchived = false; this.editing = ""; this.editDrafts.clear(); }
    current() { return this.list.find(item => item.id === this.selected) || null; }
    title(item) { return item?.title || this.text("新对话", "New conversation"); }
    remember() { try { if (this.scope && this.selected) localStorage.setItem(storageKey(this.scope), this.selected); } catch { /* preference only */ } }
    async load(preferred = "") {
      const project = this.o.project(); if (!project) return;
      if (this.scope !== project.id) this.reset();
      const sequence = ++this.sequence, scope = project.id;
      const fetchList = async archived => {
        const response = await this.o.api(`/api/conversations?project_id=${encodeURIComponent(scope)}${archived ? "&archived=1" : ""}`);
        const data = await response.json();
        if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
        return Array.isArray(data) ? data.filter(item => item.project_id === scope) : [];
      };
      try {
        const [list, archived] = await Promise.all([fetchList(false), fetchList(true)]);
        if (sequence !== this.sequence || this.o.project()?.id !== scope) return;
        this.list = list; this.archived = archived;
        let saved = ""; try { saved = localStorage.getItem(storageKey(scope)) || ""; } catch { /* ignore */ }
        const next = [preferred, this.selected, saved].find(id => id && list.some(item => item.id === id)) || list[0]?.id || "";
        if (next !== this.selected) { this.selected = next; this.remember(); this.o.onSelect(next); }
        else this.o.rerender?.(); // titles/order may change without a selection change
      } catch (error) { if (sequence === this.sequence) this.o.notice(error.message, true); }
    }
    select(id) { if (!id || id === this.selected || !this.list.some(item => item.id === id)) return; this.selected = id; this.remember(); this.o.onSelect(id); }
    // An unseen ID (e.g. created by a send or another window) triggers one reload.
    observe(ids) { if ([...ids].some(id => id && !this.list.some(item => item.id === id) && !this.archived.some(item => item.id === id))) this.load(); }
    async request(url, body) {
      const response = await this.o.api(url, { method: "POST", body }); const data = await response.json();
      if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
      return data;
    }
    async create() {
      const project = this.o.project(); if (!project || this.busy) return;
      this.busy = true;
      try { const created = await this.request("/api/conversations", { project_id: project.id }); if (this.o.project()?.id === project.id) await this.load(created.id); }
      catch (error) { this.o.notice(error.message, true); }
      finally { this.busy = false; }
    }
    async update(id, patch) {
      const project = this.o.project(); if (!project || this.busy) return false;
      this.busy = true;
      try {
        await this.request(`/api/conversations/${encodeURIComponent(id)}`, { project_id: project.id, ...patch });
        if (this.o.project()?.id !== project.id) return false;
        if (patch.title !== undefined && this.editing === id) { this.editing = ""; this.editDrafts.delete(id); }
        await this.load(); return true;
      } catch (error) { if (this.o.project()?.id === project.id) this.o.notice(error.message, true); return false; }
      finally { this.busy = false; if (this.o.project()?.id === project.id) this.o.rerender?.(); }
    }
    async archive(id, archived) {
      // Keep the current chat selected until the server accepts the archive.
      return this.update(id, { archived });
    }
    // live: Set of conversation IDs with pending/running work, derived from loaded tasks.
    render(container, live = new Set()) {
      container.replaceChildren();
      container.className = "sidebar-conversations";
      const head = node("div", "conversation-head"), label = node("span", "conversation-head-title", this.text("对话", "Conversations"));
      const add = node("button", "sidebar-icon-btn conversation-new"); add.type = "button";
      add.title = this.text("新对话", "New conversation"); add.setAttribute("aria-label", add.title); this.o.icon(add, "plus", 14);
      add.addEventListener("click", event => { event.stopPropagation(); this.create(); });
      head.append(label, add); container.appendChild(head);
      const list = node("div", "conversation-list"); list.setAttribute("role", "list");
      for (const item of this.list) list.appendChild(this.row(item, live.has(item.id)));
      if (!this.list.length) list.appendChild(node("p", "conversation-empty", this.text("发送第一条消息即开始对话", "Send a message to start a conversation")));
      container.appendChild(list);
      if (this.archived.length) {
        const toggle = node("button", "conversation-archived-toggle", `${this.showArchived ? "▾" : "▸"} ${this.text("已归档", "Archived")} ${this.archived.length}`); toggle.type = "button";
        toggle.setAttribute("aria-expanded", String(this.showArchived));
        toggle.addEventListener("click", () => { this.showArchived = !this.showArchived; this.render(container, live); });
        container.appendChild(toggle);
        if (this.showArchived) {
          const archivedList = node("div", "conversation-list is-archived");
          for (const item of this.archived) {
            const row = node("div", "conversation-row is-archived"), name = node("span", "conversation-title", this.title(item));
            const restore = node("button", "conversation-action", this.text("恢复", "Restore")); restore.type = "button";
            restore.addEventListener("click", () => this.archive(item.id, false));
            row.append(name, restore); archivedList.appendChild(row);
          }
          container.appendChild(archivedList);
        }
      }
    }
    row(item, live) {
      const row = node("div", "conversation-row" + (item.id === this.selected ? " is-active" : "") + (live ? " is-running" : "")); row.setAttribute("role", "listitem"); row.dataset.conversationId = item.id;
      if (this.editing === item.id) {
        const input = node("input", "conversation-rename"); input.type = "text"; input.value = this.editDrafts.get(item.id) ?? item.title ?? ""; input.maxLength = 120; input.disabled = this.busy;
        input.setAttribute("aria-label", this.text("对话名称", "Conversation name"));
        let done = false, saving = false;
        const finish = async save => {
          if (done || saving) return;
          const value = input.value.trim(); this.editDrafts.set(item.id, input.value);
          if (!save || value === item.title) { done = true; this.editing = ""; this.editDrafts.delete(item.id); this.o.rerender(); return; }
          if (!value) { input.setAttribute("aria-invalid", "true"); this.o.notice(this.text("对话名称不能为空", "Conversation name cannot be empty"), true); return; }
          saving = true; input.disabled = true;
          if (await this.update(item.id, {title:value})) done = true;
          else { saving = false; input.disabled = false; input.setAttribute("aria-invalid", "true"); }
        };
        input.addEventListener("input", () => this.editDrafts.set(item.id, input.value));
        input.addEventListener("keydown", event => { if (event.isComposing || event.keyCode === 229) return; if (event.key === "Enter") { event.preventDefault(); return finish(true); } else if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); return finish(false); } });
        input.addEventListener("blur", () => finish(true));
        row.appendChild(input); setTimeout(() => { if (!input.disabled) { input.focus(); input.select?.(); } }, 0);
        return row;
      }
      const main = node("button", "conversation-main"); main.type = "button";
      main.setAttribute("aria-current", item.id === this.selected ? "true" : "false");
      const dot = node("span", "conversation-dot"); dot.setAttribute("aria-hidden", "true");
      const name = node("span", "conversation-title", this.title(item)); main.title = this.title(item);
      main.append(dot, name); main.addEventListener("click", () => this.select(item.id));
      main.addEventListener("dblclick", () => { this.editing = item.id; this.o.rerender(); });
      const rename = node("button", "conversation-action icon"); rename.type = "button"; rename.title = this.text("重命名", "Rename"); rename.setAttribute("aria-label", rename.title); this.o.icon(rename, "pencil", 13);
      rename.addEventListener("click", () => { this.editing = item.id; this.o.rerender(); });
      const archive = node("button", "conversation-action icon"); archive.type = "button"; archive.title = live ? this.text("运行中，先停止再归档", "Running; stop before archiving") : this.text("归档", "Archive"); archive.setAttribute("aria-label", archive.title); archive.disabled = live || this.busy; this.o.icon(archive, "archive", 13);
      archive.addEventListener("click", () => this.archive(item.id, true));
      row.append(main, rename, archive);
      return row;
    }
  }
  window.BotsTeamConversations = Conversations;
})();
