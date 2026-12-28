// Project conversations: many chat threads per project. Durable tasks stay the only
// history; a conversation only groups root requests (members inherit it server-side).
(function () {
  "use strict";
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  const storageKey = projectID => `botsteam_conversation:${projectID}`;
  // Model overrides are versioned by the server. Compare visible/dispatch fields
  // separately so unchanged polls don't rebuild the conversation rail or composer;
  // the kept object still receives every other field (e.g. updated_at) in place.
  // running_count / cleanup_count (include_activity=1) carry each chat's live state, since
  // bounded history only holds task windows for chats that were opened.
  const railFields = ["title", "title_source", "archived", "model_revision", "turn_count", "active_count", "running_count", "cleanup_count"];
  const sameRailConversation = (current, incoming) => current &&
    railFields.every(key => current[key] === incoming[key]);
  // Server status words from the shared Recent read (sidebar-recent.js). These states stay
  // visible however far down the chat is; "unknown" is shown as such, never as idle.
  const PINNED = new Set(["needs_attention", "failed"]);
  class Conversations {
    // options: api(url, init), project(), language(), icon(el, name, size), onSelect(id), notice(message, error)
    constructor(options) { this.o = options; this.loops = window.BotsTeamLoops?.Rail ? new window.BotsTeamLoops.Rail({api: options.api, project: options.project, language: options.language, onChange: () => options.rerender?.()}) : null; this.list = []; this.archived = []; this.loopConversations = new Map(); this.selected = ""; this.scope = ""; this.sequence = 0; this.navigation = 0; this.showArchived = false; this.editing = ""; this.editDrafts = new Map(); this.busy = false; this.deleted = new Set(); }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    archiveVersion = 0; observed = new Set();
    reset() { this.sequence++; this.navigation++; this.archiveVersion++; this.archiveError = false; this.archiveExtra = null; this.observed.clear(); this.list = []; this.archived = []; this.loopConversations.clear(); this.selected = ""; this.scope = this.o.project()?.id || ""; this.showArchived = this.showOlder = false; this.editing = ""; this.editDrafts.clear(); }
    current() { return this.loopConversations.get(this.selected) || this.list.find(item => item.id === this.selected) || null; }
    title(item) { return item?.title || this.text("新对话", "New conversation"); }
    modelSelection(employeeID) { return this.scope === this.o.project()?.id ? this.current()?.model_overrides?.[employeeID] : undefined; }
    modelEmployee(employee) {
      const model = employee && this.modelSelection(employee.id);
      return model ? { ...employee, provider_id: model.provider_id, model_id: model.model_id, thinking_level: model.thinking_level } : employee;
    }
    async saveModel(employeeID, selection) {
      const project = this.o.project();
      if (!project || this.busy) throw new Error(this.text("会话配置正在保存，请稍后重试。", "Conversation settings are busy; retry after saving."));
      const scope = project.id, navigation = this.navigation;
      if (this.current()?.loop_id || this.current()?.archived) throw new Error(this.text("此会话不能更改模型。", "This conversation cannot change its model."));
      this.busy = true;
      try {
        let item = this.current();
        if (!this.selected) {
          item = await this.request("/api/conversations", { project_id: scope });
          if (this.o.project()?.id !== scope || navigation !== this.navigation) return false;
          if (!item?.id || item.project_id !== scope) throw new Error("Conversation result mismatch");
          this.sequence++; this.list = [item, ...this.list.filter(value => value.id !== item.id)];
          this.selected = item.id; this.remember(); this.o.onSelect(item.id, { adoptDraft: true });
        }
        if (!item || item.project_id !== scope) throw new Error(this.text("会话尚未载入，请刷新重试。", "Conversation is not loaded; refresh to retry."));
        const revision = item.model_revision || 0;
        const updated = await this.request(`/api/conversations/${encodeURIComponent(item.id)}/model`, { project_id: scope, employee_id: employeeID, revision, selection });
        const saved = updated?.model_overrides?.[employeeID];
        if (updated?.id !== item.id || updated.project_id !== scope || updated.model_revision !== revision + 1 || (selection ? !saved || saved.provider_id !== selection.provider_id || saved.model_id !== selection.model_id || saved.thinking_level !== selection.thinking_level : !!saved)) throw new Error("Conversation model result mismatch");
        if (this.o.project()?.id !== scope) return false;
        this.sequence++; // In-flight old list reads cannot undo the acknowledged model.
        this.list = this.list.map(value => value.id === item.id && (value.model_revision || 0) <= updated.model_revision ? updated : value);
        return this.selected === item.id && navigation === this.navigation;
      } catch (error) {
        if (this.o.project()?.id === scope && navigation === this.navigation) await this.load();
        throw error;
      } finally {
        this.busy = false;
        if (this.o.project()?.id === scope) this.o.rerender?.();
      }
    }
    remember() { if (this.loopConversations.has(this.selected)) return; try { if (this.scope) { if (this.selected) localStorage.setItem(storageKey(this.scope), this.selected); else localStorage.removeItem?.(storageKey(this.scope)); } } catch { /* preference only */ } }
    selectLoop(job) {
      if (!job.id || !job.conversation_id || job.project_id !== this.o.project()?.id) return false;
      if (this.scope !== job.project_id) this.reset();
      this.sequence++; this.navigation++; // Old ordinary loads/creates must not undo explicit navigation.
      this.loopConversations.set(job.conversation_id, {id:job.conversation_id, project_id:job.project_id, title:job.title || job.goal, loop_id:job.id});
      this.selected = job.conversation_id; this.o.onSelect(this.selected); this.o.onLoaded?.(job.project_id); return true;
    }
    leaveLoop() {
      if (!this.loopConversations.has(this.selected)) return;
      this.sequence++; this.navigation++;
      let saved = ""; try { saved = localStorage.getItem(storageKey(this.scope)); } catch { /* preference only */ }
      this.selected = this.list.find(item => item.id === saved)?.id || this.list[0]?.id || "";
      this.remember(); this.o.onSelect(this.selected);
    }
    async fetchList(scope, archived) {
      const response = await this.o.api(`/api/conversations?project_id=${encodeURIComponent(scope)}${archived ? "&archived=1" : "&include_activity=1"}`);
      const data = await response.json();
      if (!response.ok) throw new Error(data?.error || `HTTP ${response.status}`);
      if (!Array.isArray(data)) throw new Error("Invalid conversation list");
      return data.filter(item => item.project_id === scope && !this.deleted.has(`${scope}:${item.id}`));
    }
    // Refresh the active rail only. A background read must not select a different
    // chat, drop out-of-window history, or invalidate an in-flight navigation.
    async refreshOrder() {
      const scope = this.scope, sequence = this.sequence, previous = this.list;
      if (!this.selected || this.o.project()?.id !== scope || this.busy || this.editing) return;
      const all = await this.fetchList(scope, false);
      if (this.sequence !== sequence || this.list !== previous || this.o.project()?.id !== scope || this.busy || this.editing) return;
      const known = new Map(previous.map(item => [item.id, item]));
      const ordered = all.filter(item => !item.loop_id).map(item => {
        const current = known.get(item.id);
        return sameRailConversation(current, item) ? Object.assign(current, item) : item;
      });
      const selected = known.get(this.selected);
      if (selected && !ordered.some(item => item.id === selected.id)) ordered.push(selected);
      if (ordered.length === previous.length && ordered.every((item, i) => item === previous[i])) return;
      this.list = ordered; this.o.rerender?.();
    }
    async loadArchive(scope) {
      const version = ++this.archiveVersion, current = () => this.archiveVersion === version && this.o.project()?.id === scope;
      try {
        const items = await this.fetchList(scope, true);
        if (!current()) return;
        if (this.archiveExtra && !items.some(row => row.id === this.archiveExtra.id)) items.push(this.archiveExtra);
        for (const item of items) if (item.loop_id) this.loopConversations.set(item.id, item);
        this.archived = items.filter(item => !item.loop_id); this.archiveError = false;
      } catch { if (!current()) return; this.archiveError = true; } // Keep the previous archive on failure.
      this.o.rerender?.();
    }
    async load(preferred = "", selection = {}) {
      const project = this.o.project(); if (!project) return;
      if (this.scope !== project.id) this.reset();
      const sequence = ++this.sequence, scope = project.id;
      this.archiveExtra = null;
      this.loadArchive(scope); // Never gate active history on an optional archive read.
      try {
        const all = await this.fetchList(scope, false);
        if (sequence !== this.sequence || this.o.project()?.id !== scope) return;
        let saved = ""; try { saved = localStorage.getItem(storageKey(scope)) || ""; } catch { /* preference only */ }
        // Resolve an out-of-window search/restore without waiting for the archive.
        const wanted = preferred || this.selected || saved;
        if (wanted && !this.loopConversations.has(wanted) && !all.some(item => item.id === wanted) && !this.deleted.has(`${scope}:${wanted}`)) {
          const response = await this.o.api(`/api/conversations/${encodeURIComponent(wanted)}?project_id=${encodeURIComponent(scope)}`);
          if (response.ok) {
            const item = await response.json();
            if (sequence !== this.sequence || this.o.project()?.id !== scope) return;
            if (item?.id === wanted && item.project_id === scope) {
              if (!item.archived) all.push(item);
              else if (!item.loop_id) { this.archiveExtra = item; if (!this.archived.some(row => row.id === item.id)) this.archived.push(item); }
            }
          } else if (response.status !== 404) throw new Error(`HTTP ${response.status}`);
        }
        if (sequence !== this.sequence || this.o.project()?.id !== scope) return;
        for (const item of all) if (item.loop_id) this.loopConversations.set(item.id, item);
        const list = this.list = all.filter(item => !item.loop_id);
        this.archived = this.archived.filter(row => !list.some(item => item.id === row.id));
        const next = preferred && list.some(item => item.id === preferred) ? preferred : this.loopConversations.has(this.selected) ? this.selected : [this.selected, saved].find(id => id && list.some(item => item.id === id)) || list[0]?.id || "";
        if (next !== this.selected) { this.selected = next; this.remember(); this.o.onSelect(next, selection); }
        else this.o.rerender?.(); // titles/order may change without a selection change
        this.o.onLoaded?.(scope); this.loops?.load(true);
      } catch (error) { if (sequence === this.sequence && this.o.project()?.id === scope) { this.observed.clear(); this.o.onLoadFailure?.(scope); this.o.notice(error.message, true); } }
    }
    select(id) { if (!id || id === this.selected || !this.list.some(item => item.id === id)) return; this.sequence++; this.navigation++; this.selected = id; this.remember(); this.o.onSelect(id); }
    openHistory(item) {
      if (!item?.id || item.archived || item.project_id !== this.o.project()?.id || this.busy) return false;
      if (this.scope !== item.project_id) this.reset();
      this.sequence++; this.navigation++;
      if (item.loop_id) this.loopConversations.set(item.id, item);
      else this.list = this.list.some(value => value.id === item.id) ? this.list.map(value => value.id === item.id ? item : value) : [...this.list, item];
      this.selected = item.id; this.remember(); this.o.onSelect(item.id, {revealProject:true}); this.o.onLoaded?.(item.project_id); return true;
    }
    // Loop IDs are known, but never become ordinary navigation candidates.
    observe(ids) {
      // Rows outside the sidebar window (including a slow/unavailable archive) are
      // not new on every task refresh. Only a newly observed conversation triggers discovery.
      const unknown = [...ids].filter(id => id && !this.loopConversations.has(id) && !this.deleted.has(`${this.scope}:${id}`) && !this.list.some(item => item.id === id) && !this.archived.some(item => item.id === id));
      const changed = unknown.some(id => !this.observed.has(id)); this.observed = new Set(unknown);
      if (changed) this.load();
    }
    async request(url, body) {
      const response = await this.o.api(url, { method: "POST", body }); const data = await response.json();
      if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
      return data;
    }
    async create() {
      const project = this.o.project(); if (!project || this.busy) return;
      this.busy = true; const navigation = ++this.navigation;
      try { const created = await this.request("/api/conversations", { project_id: project.id }); if (this.o.project()?.id === project.id && navigation === this.navigation) await this.load(created.id); }
      catch (error) { if (this.o.project()?.id === project.id && navigation === this.navigation) this.o.notice(error.message, true); }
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
    async remove(id) {
      const project=this.o.project(),item=[...this.list,...this.archived].find(value=>value.id===id);
      if(!project||!item||this.busy||item.active_count>0)return false;
      const message=this.text(`删除对话「${this.title(item)}」及其应用内历史？此操作不可撤销；工程文件、项目知识和 Bot 长期经验不受影响。`,`Delete conversation “${this.title(item)}” and its in-app history? This cannot be undone. Project files, project knowledge and Bot long-term experience are kept.`);
      if(!(this.o.confirm?this.o.confirm(message):window.confirm(message)))return false;
      this.busy=true;this.removing={projectID:project.id,id};this.sequence++;this.o.onDeleteState?.();this.o.rerender?.();
      try{
        const response=await this.o.api(`/api/conversations/${encodeURIComponent(id)}?project_id=${encodeURIComponent(project.id)}`,{method:"DELETE"});
        let data;try{data=await response.json();}catch{throw new Error(this.text("删除结果未确认，请刷新核对；不会自动重发。","Deletion outcome unconfirmed. Refresh to verify; the request will not be retried."));}
        if(!response.ok)throw new Error(data?.error||`HTTP ${response.status}`);
        if(data?.ok!==true||data.id!==id||data.project_id!==project.id)throw new Error(this.text("删除结果不匹配，请刷新核对。","Deletion result mismatch. Refresh to verify."));
        this.deleted.add(`${project.id}:${id}`);this.o.onRemoved?.(id,project.id);
        if(this.o.project()?.id!==project.id)return true;
        this.list=this.list.filter(value=>value.id!==id);this.archived=this.archived.filter(value=>value.id!==id);
        this.editDrafts.delete(id);if(this.editing===id)this.editing="";
        if(this.selected===id){this.selected=this.list[0]?.id||"";this.remember();this.o.onSelect(this.selected);}
        this.o.rerender?.();
        await this.load();return true;
      }catch(error){if(this.o.project()?.id===project.id)this.o.notice(error.message,true);return false;}
      finally{this.busy=false;this.removing=null;this.o.onDeleteState?.();if(this.o.project()?.id===project.id)this.o.rerender?.();}
    }
    deleteButton(item,live=false) {
      const button=node("button","conversation-action icon is-destructive");button.type="button";
      button.title=live||item.active_count>0?this.text("任务未结算或清理待核验，暂不能删除","Tasks unsettled or cleanup unconfirmed; cannot delete yet"):this.text("删除对话","Delete conversation");
      button.setAttribute("aria-label",button.title);button.disabled=live||item.active_count>0||this.busy;this.o.icon(button,"trash",13);
      button.addEventListener("click",()=>this.remove(item.id));return button;
    }
    // Everything render() reads. Task snapshots arrive often; an identical rail is not rebuilt
    // (keeps keyboard focus and avoids rebuilding every row and its icons).
    status(item) { const value = this.o.status?.(item); return value?.state && value.label ? value : null; }
    running(state, live, cleanup) {
      return state?.state !== "needs_attention" && (live || (!cleanup && state?.state === "running"));
    }
    unread(id) { return !!window.BotsTeamNotifications?.hasUnread?.(this.scope, id); }
    railSignature(live, cleanup) {
      const tag = item => { const value = this.o.workspaceTag?.(item); return value ? [value.kind, value.text, value.title] : null; };
      const state = item => { const value = this.status(item); return value ? [value.state, value.label] : null; };
      const flags = id => [live.has(id), cleanup.has(id), this.unread(id)], row = item => [item.id, this.title(item), item.title ?? "", item.archived, item.active_count, item.running_count, item.cleanup_count, ...flags(item.id), tag(item), state(item)];
      const loops = (this.loops?.current(this.scope) || []).map(job => [job.id, job.conversation_id, job.title, job.goal, job.status, job.current_task_id, this.loops.waiting(job), this.loops.status(job), ...flags(job.conversation_id)]);
      return JSON.stringify([this.o.language(), this.scope, this.selected, this.editing, this.busy, !!this.showOlder, !!this.showArchived, !!this.archiveError, this.list.map(row), this.archived.map(row), loops]);
    }
    // Unsettled cleanup keeps action guards, but is not a running animation.
    render(container, live = new Set(), cleanup = new Set()) {
      const signature = this.railSignature(live, cleanup);
      if (!this.editing && container._railSignature === signature && container.children?.length) return; // renaming keeps the original rebuild/refocus
      container._railSignature = signature;
      container.replaceChildren();
      container.className = "sidebar-conversations";
      const head = node("div", "conversation-head"), label = node("span", "conversation-head-title", this.text("对话", "Conversations"));
      const add = node("button", "sidebar-icon-btn conversation-new"); add.type = "button";
      add.title = this.text("新对话", "New conversation"); add.setAttribute("aria-label", add.title); this.o.icon(add, "plus", 14);
      add.disabled=this.busy;
      add.addEventListener("click", event => { event.stopPropagation(); this.create(); });
      const running = new Set(this.list.filter(item => this.running(this.status(item), live.has(item.id), cleanup.has(item.id))).map(item => item.id));
      head.appendChild(label);
      if (running.size) head.appendChild(node("span", "conversation-live-count", this.text(`${running.size} 个运行中`, `${running.size} running`)));
      head.appendChild(add); container.appendChild(head);
      const list = node("div", "conversation-list"); list.id = "project-conversation-rows"; list.setAttribute("role", "list");
      const recent = this.list.filter((item, index) => index < 5 || this.unread(item.id) || item.id === this.selected || item.id === this.editing || running.has(item.id) || PINNED.has(this.status(item)?.state));
      const hiddenCount = this.list.length - recent.length;
      const paintRows = () => {
        list.replaceChildren();
        for (const item of this.showOlder ? this.list : recent) list.appendChild(this.row(item, live.has(item.id), cleanup.has(item.id)));
        if (!this.list.length) list.appendChild(node("p", "conversation-empty", this.text("发送第一条消息即开始对话", "Send a message to start a conversation")));
      };
      paintRows(); container.appendChild(list);
      if (hiddenCount) {
        const more = node("button", "conversation-more"); more.type = "button"; more.setAttribute("aria-controls", list.id);
        const label = () => { more.setAttribute("aria-expanded", String(!!this.showOlder)); more.textContent = this.showOlder ? this.text("收起较早对话", "Show fewer chats") : this.text(`再显示 ${hiddenCount} 个对话`, `Show ${hiddenCount} more`); };
        more.addEventListener("click", event => {
          this.showOlder = !this.showOlder; container._railSignature = ""; paintRows(); label(); // painted locally: the next render rebuilds
          if (this.showOlder && event.detail === 0) list.children[this.list.findIndex(item => !recent.includes(item))]?.querySelector(".conversation-main")?.focus();
        });
        label(); container.appendChild(more);
      }
      this.renderLoops(container, live);
      if (this.archiveError) {
        const retry = node("button", "conversation-archived-toggle", this.text("归档列表载入失败 · 重试", "Archived list unavailable · Retry")); retry.type = "button";
        retry.addEventListener("click", () => this.loadArchive(this.scope)); container.appendChild(retry);
      }
      if (this.archived.length) {
        const toggle = node("button", "conversation-archived-toggle", `${this.showArchived ? "▾" : "▸"} ${this.text("已归档", "Archived")} ${this.archived.length}`); toggle.type = "button";
        toggle.setAttribute("aria-expanded", String(this.showArchived));
        toggle.addEventListener("click", () => { this.showArchived = !this.showArchived; this.render(container, live, cleanup); });
        container.appendChild(toggle);
        if (this.showArchived) {
          const archivedList = node("div", "conversation-list is-archived");
          for (const item of this.archived) {
            const row = node("div", "conversation-row is-archived"), name = node("span", "conversation-title", this.title(item));
            const restore = node("button", "conversation-action", this.text("恢复", "Restore")); restore.type = "button";
            restore.addEventListener("click", () => this.archive(item.id, false));
            restore.disabled=this.busy;row.append(name, restore, this.deleteButton(item,live.has(item.id)||cleanup.has(item.id))); archivedList.appendChild(row);
          }
          container.appendChild(archivedList);
        }
      }
    }
    // Current Loop plans of this project: one click opens the plan's own conversation.
    renderLoops(container, live) {
      const jobs = this.loops?.current(this.scope) || [];
      if (!jobs.length) return;
      container.appendChild(node("div", "conversation-head conversation-loop-head", "")).appendChild(node("span", "conversation-head-title", "Loop"));
      const list = node("div", "conversation-list is-loops"); list.setAttribute("role", "list");
      for (const job of jobs) {
        const waiting = this.loops.waiting(job), running = live.has(job.conversation_id) || !!job.current_task_id;
        const row = node("div", "conversation-row is-loop" + (job.conversation_id === this.selected ? " is-active" : "") + (waiting ? " is-attention" : running ? " is-running" : "") + (job.status === "paused" ? " is-paused" : ""));
        row.setAttribute("role", "listitem"); row.dataset.conversationId = job.conversation_id;
        const main = node("button", "conversation-main"); main.type = "button"; main.setAttribute("aria-current", job.conversation_id === this.selected ? "true" : "false");
        const icon = node("span", "conversation-loop-icon"); icon.setAttribute("aria-hidden", "true"); this.o.icon(icon, "refresh", 12);
        const status = node("span", "conversation-loop-status", this.loops.status(job)), name = node("span", "conversation-title", job.title || job.goal || "Loop");
        main.title = `${job.title || job.goal || "Loop"} · ${status.textContent}`;
        main.append(icon, name, status);
        if (this.unread(job.conversation_id)) window.BotsTeamNotifications.appendDot(main, main);
        main.addEventListener("click", () => { if (job.conversation_id !== this.selected && this.selectLoop(job)) this.o.onLoopOpen?.(); });
        row.appendChild(main); list.appendChild(row);
      }
      container.appendChild(list);
    }
    row(item, live, cleanup = false) {
      const state = this.status(item), running = this.running(state, live, cleanup);
      const cleanupOnly = cleanup && !live, blocked = live || running || cleanup || item.active_count > 0;
      const row = node("div", "conversation-row" + (item.id === this.selected ? " is-active" : "") + (running ? " is-running" : cleanupOnly ? " is-cleanup" : "")); row.setAttribute("role", "listitem"); row.dataset.conversationId = item.id;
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
      const name = node("span", "conversation-title", this.title(item)); main.title = this.title(item) + (cleanupOnly ? this.text(" · 清理待核验", " · Cleanup unconfirmed") : "");
      main.append(dot, name);
      if (this.unread(item.id)) {
        main.className += " has-unread";
        main.setAttribute("aria-description", this.text("未读", "Unread"));
      }
      if (running) {
        const text = this.text("运行中", "Running");
        row.dataset.status = "running";
        main.appendChild(node("span", "conversation-live", text));
        main.title += ` · ${text}`;
      } else if (state && (PINNED.has(state.state) || state.state === "unknown")) {
        row.dataset.status = state.state; main.append(node("span", `conversation-status is-${state.state === "needs_attention" ? "attention" : state.state}`, state.label));
        main.title += ` · ${state.label}`;
      }
      main.addEventListener("click", () => this.select(item.id));
      // Session workspace tag (⑂ 独立 / 准备中 / 待核验 / 已移除). The selected row's tag opens the
      // workspace menu (finish: merge / branch / discard); others only label the row.
      const tag = this.o.workspaceTag?.(item);
      let tagNode = null;
      if (tag) {
        const menu = item.id === this.selected && this.o.workspaceMenu;
        tagNode = node(menu ? "button" : "span", `conversation-workspace-tag is-${tag.kind}`, tag.text); tagNode.title = tag.title || tag.text;
        if (menu) { tagNode.type = "button"; tagNode.setAttribute("aria-label", `${tag.text} · ${this.text("工作区菜单", "Workspace menu")}`); tagNode.setAttribute("aria-haspopup", "dialog"); tagNode.addEventListener("click", event => { event.stopPropagation(); this.o.workspaceMenu(item.id); }); }
        else main.title += ` · ${tag.text}`;
      }
      main.addEventListener("dblclick", () => { this.editing = item.id; this.o.rerender(); });
      const rename = node("button", "conversation-action icon"); rename.type = "button"; rename.title = this.text("重命名", "Rename"); rename.setAttribute("aria-label", rename.title); this.o.icon(rename, "pencil", 13);
      rename.addEventListener("click", () => { this.editing = item.id; this.o.rerender(); });
      rename.disabled=this.busy;
      const archive = node("button", "conversation-action icon"); archive.type = "button"; archive.title = cleanupOnly ? this.text("清理待核验，暂不能归档", "Cleanup unconfirmed; cannot archive yet") : blocked ? this.text("任务未结算，暂不能归档", "Tasks unsettled; cannot archive yet") : this.text("归档", "Archive"); archive.setAttribute("aria-label", archive.title); archive.disabled = blocked || this.busy; this.o.icon(archive, "archive", 13);
      archive.addEventListener("click", () => this.archive(item.id, true));
      row.append(main, ...(tagNode ? [tagNode] : []), rename, archive, this.deleteButton(item,blocked));
      return row;
    }
  }
  window.BotsTeamConversations = Conversations;
})();
