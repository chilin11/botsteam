// ⌘K quick jump: one keyboard panel for chats, projects, Bots and app commands.
// It only reads what RecentRail already shares (at most one background refresh per
// open; never /api/tasks or full-text search) and never writes. The side-chat row may
// check its availability in the background. Every command runs
// after the panel has closed and presses an existing visible control, so busy,
// unsaved-edit and confirmation guards still apply.
//
// app.js wiring: BotsTeamQuickJump.init({
//   language: () => "zh" | "en",
//   rail: () => RecentRail,                       // shared recent/actionable reads, open(), nextAttention()
//   projects: () => [{id, name, meta?}],          // sidebar order, display names
//   currentProject: () => projectID,
//   openProject: project => boolean | Promise,    // switches through the usual draft-saving path
//   members: () => [{id, name, meta?}],           // Bots that have a direct chat
//   openMember: member => boolean | Promise,
//   conversations: () => [recent-shaped rows],    // optional: current project's chats
//   search: () => HistorySearch,                  // open(query)
//   turnReview: () => (() => boolean) | null,     // only when the latest turn has changes
//   workbench: () => Workbench,                   // open(), select(tab)
//   selection: () => MessageSelection,            // optional: quote / side chat about the text selected before opening
//   sideChat: () => SideChat,                     // optional: side chat about the current chat
//   focusComposer: () => void, dismiss: () => void, notice: text => void })
// init also registers the "quick-jump" and "next-attention" app commands.
(function () {
  "use strict";
  const REFRESH_MS = 5000;
  const LIMIT = {needs: 5, recent: 6, projects: 5, actions: 4, match: 6, commands: 3};
  const COMMAND_MODE = /^[>＞》]/;
  const ATTENTION_RANK = {permission: 0, question: 1, credential: 2, loop_waiting: 3};
  const NEEDS_ME = new Set(["needs_attention", "failed"]);
  const CYCLE = new Set(["needs_attention"]);
  const MODAL = "dialog[open], .grok-modal-overlay.active";
  const SEPARATOR = /[\s\-_/\\.,:;·・|()（）【】[\]「」"'“”]/;
  const GROUPS = [["session", "会话", "Chats"], ["composer", "输入框", "Composer"], ["view", "界面", "View"], ["go", "前往", "Go to"]];
  const byId = id => document.getElementById(id);
  const app = () => window.BotsTeamAppCommands;
  const visible = el => app()?.visible ? app().visible(el) : !!el?.isConnected && !el.disabled && !el.closest("[hidden]");
  const press = el => { if (!visible(el)) return false; el.click(); return true; };
  const apple = () => { const nav = globalThis.navigator; return /Mac|iPhone|iPad/.test(nav?.platform || nav?.userAgent || ""); };
  const rowKey = r => JSON.stringify([r.project_id, r.channel, r.conversation_id || "", r.employee_id || ""]);
  function node(tag, cls, text) {
    const el = document.createElement(tag);
    el.className = cls;
    if (text !== undefined) el.textContent = text;
    return el;
  }
  // "mod+shift+f" → ⌘⇧F on Apple keyboards, Ctrl+Shift+F elsewhere.
  function keys(spec, mac = apple()) {
    if (!spec) return "";
    const parts = spec.split("+"), key = parts.pop().toUpperCase();
    if (mac) return parts.map(p => ({mod: "⌘", shift: "⇧", alt: "⌥"})[p]).join("") + key;
    return [...parts.map(p => ({mod: "Ctrl", shift: "Shift", alt: "Alt"})[p]), key].join("+");
  }
  // Case-insensitive: title prefix 4 > word start 3 > title contains 2 > meta contains 1.
  function score(query, title, meta = "") {
    const q = String(query || "").toLowerCase(), t = String(title || "").toLowerCase();
    if (!q) return 1;
    if (t.startsWith(q)) return 4;
    let contains = false;
    for (let i = t.indexOf(q); i > 0; i = t.indexOf(q, i + 1)) { contains = true; if (SEPARATOR.test(t[i - 1])) return 3; }
    if (contains) return 2;
    return String(meta || "").toLowerCase().includes(q) ? 1 : 0;
  }
  const best = (items, limit) => items.filter(x => x.score > 0).sort((a, b) => (b.top || 0) - (a.top || 0) || b.score - a.score || a.index - b.index).slice(0, limit);

  class QuickJump {
    constructor(options) { this.o = options || {}; this.dialog = null; this.generation = 0; this.rows = []; this.options = []; this.index = 0; this.selectedKey = ""; this.userSelected = false; }
    text(zh, en) { return this.o.language?.() === "en" ? en : zh; }
    isOpen() { return !!this.dialog; }
    rail() { return this.o.rail?.() || null; }

    open() {
      if (this.dialog) { this.input.focus(); return true; }
      if (document.querySelector(MODAL)) return false;
      this.picked = this.o.selection?.()?.capture() || null; // before the input takes the focus
      // Non-modal composer popovers and menus close first, then focus is remembered.
      this.o.dismiss?.();
      const popover = byId("composer-popover");
      if (popover && !popover.hidden) press(byId("btn-close-composer-popover"));
      this.returnFocus = document.activeElement;
      this.generation++; this.selectedKey = ""; this.userSelected = false;
      const dialog = this.dialog = node("dialog", "jump-palette");
      dialog.setAttribute("aria-label", this.text("快速跳转", "Quick jump"));
      const field = node("div", "jump-palette-field"), input = this.input = node("input", "jump-palette-input");
      const list = this.list = node("div", "jump-palette-list");
      list.id = "jump-palette-list"; list.setAttribute("role", "listbox"); list.setAttribute("aria-label", this.text("跳转目标", "Jump targets"));
      input.type = "text"; input.autocomplete = "off"; input.spellcheck = false;
      input.placeholder = this.text("跳转到会话、项目或成员；输入 > 执行命令", "Jump to a chat, project or Bot; type > for commands");
      for (const [name, value] of [["role", "combobox"], ["aria-expanded", "true"], ["aria-controls", list.id], ["aria-autocomplete", "list"], ["aria-label", input.placeholder]]) input.setAttribute(name, value);
      field.append(input);
      const foot = node("p", "jump-palette-foot", this.text(`↑↓ 选择 · ↵ 打开 · > 命令 · ${keys("mod+shift+f")} 搜索聊天 · Esc 关闭`, `↑↓ Select · ↵ Open · > Commands · ${keys("mod+shift+f")} Search chats · Esc Close`));
      foot.setAttribute("aria-hidden", "true");
      input.addEventListener("input", event => { if (event.isComposing) return; this.selectedKey = ""; this.userSelected = false; this.render(); });
      input.addEventListener("compositionend", () => { this.selectedKey = ""; this.userSelected = false; this.render(); });
      dialog.addEventListener("keydown", event => this.key(event));
      // Escape is handled in keydown so an IME composition can swallow it.
      dialog.addEventListener("cancel", event => event.preventDefault());
      dialog.addEventListener("close", () => { if (this.dialog === dialog) this.close(); });
      dialog.append(field, list, foot);
      document.body.append(dialog);
      dialog.showModal();
      this.render();
      input.focus();
      this.refresh();
      return true;
    }
    // Closing runs synchronously so a command fired right after sees no open dialog.
    // restore=false: the caller moves focus (a jump, a command, full-text search).
    close(restore = true) {
      const dialog = this.dialog;
      if (!dialog) return false;
      this.dialog = null; this.generation++; this.rows = []; this.options = [];
      if (dialog.open) dialog.close();
      dialog.remove();
      const back = this.returnFocus;
      if (restore) { this.returnFocus = null; if (back?.isConnected) back.focus?.({preventScroll: true}); }
      return true;
    }
    toggle() { return this.dialog ? this.close() : this.open(); }
    // Opening renders from cache at once; statuses older than 5s are read once in the
    // background and the list re-renders keeping the selected row by key.
    refresh() {
      const rail = this.rail();
      if (!rail?.recent) return;
      const recentAt = rail.snapshot?.().at || 0, actionableAt = rail.actionableSnapshot?.()?.at || 0;
      if (Date.now() - Math.min(recentAt, actionableAt) <= REFRESH_MS) return;
      const generation = this.generation;
      Promise.allSettled([rail.recent(REFRESH_MS), rail.actionable?.(REFRESH_MS)]).then(() => {
        if (generation === this.generation && this.dialog) this.render(true);
      });
    }

    key(event) {
      if (event.isComposing || event.keyCode === 229) return; // IME owns ↑↓, ↵ and Esc
      const consume = () => { event.preventDefault(); event.stopPropagation(); };
      const mac = apple(), mod = mac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey;
      const letter = String(event.key || "").toLowerCase();
      if (mod && event.repeat) { if (letter === "k" || letter === "f") consume(); return; }
      if (mod && !event.altKey && letter === "k" && !event.shiftKey) { consume(); this.close(); return; }
      if (mod && !event.altKey && event.shiftKey && letter === "f") {
        const search = this.o.search?.();
        if (!search) return;
        consume();
        const query = this.input.value.trim();
        this.close();
        search.open(COMMAND_MODE.test(query) ? "" : query);
        return;
      }
      if (mod && !event.altKey && event.shiftKey && letter === "k") {
        const rail = this.rail();
        if (!rail?.nextAttention) return;
        consume(); this.close(); rail.nextAttention(); return;
      }
      if (event.metaKey || event.ctrlKey || event.altKey) return;
      if (event.key === "Escape") { consume(); this.close(); return; }
      if (event.key === "ArrowDown" || event.key === "ArrowUp") {
        consume();
        if (this.rows.length) { this.userSelected = true; this.select((this.index + (event.key === "ArrowDown" ? 1 : -1) + this.rows.length) % this.rows.length); }
        return;
      }
      if (event.key === "Enter") { consume(); if (!event.repeat) this.execute(this.rows[this.index]); return; }
      if (event.key === "Tab") consume(); // the input is the only stop; rows are reached with ↑↓
    }
    // Close first so modal guards pass and the native browser view comes back, with
    // focus back where it was (preventScroll); a jump or the next surface then moves it.
    async execute(row) {
      if (!row || !this.dialog) return false;
      this.close();
      try { return !!(await row.run()); } catch (error) { this.o.notice?.(error?.message || String(error)); return false; }
    }
    focusComposer() { if (this.o.focusComposer) this.o.focusComposer(); else app()?.run("focus-composer"); }
    async landed(result) {
      const ok = await result;
      if (ok) this.focusComposer();
      return !!ok;
    }

    // ---- data ----
    data() {
      const rail = this.rail();
      const recent = rail?.snapshot?.() || {rows: null, known: false, failed: false, at: 0};
      const actionable = rail?.actionableSnapshot?.() || null;
      return {rail, recent, actionable};
    }
    current(r) { return !!this.rail()?.current?.(r); }
    // Waiting for approval > answer > credentials > Loop, then failed;
    // the same kind keeps the server's most-recent-first order.
    needs({recent, actionable}) {
      const found = new Map(), add = r => { const key = rowKey(r); if (!found.has(key)) found.set(key, r); };
      const known = rows => (rows || []).filter(r => r.statusKnown);
      if (actionable?.known) known(actionable.rows).filter(r => CYCLE.has(r.status)).forEach(add);
      else if (recent.known) known(recent.rows).filter(r => CYCLE.has(r.status)).forEach(add);
      if (recent.known) known(recent.rows).filter(r => r.status === "failed").forEach(add);
      const rank = r => r.status === "needs_attention" ? (ATTENTION_RANK[r.attention_type] ?? 3) : 4;
      return [...found.values()].map((r, i) => ({r, i})).sort((a, b) => rank(a.r) - rank(b.r) || a.i - b.i).map(x => x.r);
    }
    statusUnknown({recent, actionable}) { return actionable ? !actionable.known : !!recent.rows && !recent.known; }
    chatRow(r, rail) {
      const {title, scope, state} = rail.describe ? rail.describe(r) : {title: r.title, scope: r.project_name, state: ""};
      return {key: `chat:${rowKey(r)}`, kind: "chat", status: r.statusless ? "" : r.statusKnown ? r.status : "unknown", title, meta: [scope, r.statusless ? "" : state].filter(Boolean).join(" · "),
        run: async () => { const outcome = await rail.open(r); if (outcome === "open") this.focusComposer(); return !!outcome; }};
    }
    projectRows() {
      const current = this.o.currentProject?.();
      return (this.o.projects?.() || []).map(p => ({key: `project:${p.id}`, kind: "project", title: p.name, meta: p.id === current ? this.text("当前", "Current") : p.meta || "",
        run: () => this.landed(this.o.openProject?.(p))}));
    }
    memberRows() {
      return (this.o.members?.() || []).map(m => ({key: `member:${m.id}`, kind: "member", title: m.name, meta: [this.text("私聊", "Direct chat"), m.meta].filter(Boolean).join(" · "),
        run: () => this.landed(this.o.openMember?.(m))}));
    }
    // Commands only list controls that are there and enabled right now.
    commands() {
      const o = this.o, rail = this.rail(), commands = app();
      const appCommand = (id, group, zh, en, kbd, aliases) => ({id, group, zh, en, kbd, aliases, available: () => !!commands?.available?.(id), run: () => commands.run(id)});
      const control = (id, group, zh, en, find, aliases) => ({id, group, zh, en, aliases, available: () => visible(find()), run: () => press(find())});
      const plan = byId("btn-plan-first"), planOn = plan?.getAttribute("aria-checked") === "true";
      const needsMe = !!rail?.needsMe, review = o.turnReview?.(), workbench = o.workbench?.();
      const tab = name => ({available: () => !!workbench && visible(byId("btn-context-files")), run: () => { workbench.open(); workbench.select(name); return true; }});
      const pending = this.pendingCount();
      return [
        ...this.pickedCommands(),
        ...(o.sideChat?.()?.commands() || []).map(command => ({...command, group: "session"})),
        appCommand("new-conversation", "session", "新建对话", "New chat", "mod+n", "new conversation 新对话 新会话"),
        {id: "next-attention", group: "session", zh: "下一个待我处理", en: "Next chat that needs me", kbd: "mod+shift+k", aliases: "next attention approval answer 待处理 授权 回答", count: pending,
          available: () => !!rail?.nextAttention, run: () => rail.nextAttention()},
        {id: "search", group: "session", zh: "搜索聊天记录", en: "Search chat history", kbd: "mod+shift+f", aliases: "search find history 搜索 查找 全文",
          available: () => !!o.search?.(), run: () => { o.search().open(""); return true; }},
        control("plan-first", "session", planOn ? "先出方案：关" : "先出方案：开", planOn ? "Plan first: off" : "Plan first: on", () => plan, "plan first 方案"),
        {id: "turn-review", group: "session", zh: "打开本轮审阅", en: "Open turn review", aliases: "review diff changes 审阅 改动 验收",
          available: () => typeof review === "function", run: () => review()},
        ...[["model", "切换模型…", "Switch model…", "model 模型"], ["reasoning", "切换推理强度…", "Change reasoning level…", "reasoning effort 推理"],
          ["target", "切换对话对象…", "Switch conversation target…", "target bot member team 对象 成员 团队"], ["workspace", "切换工作目录…", "Switch workspace…", "workspace folder directory 目录 文件夹"],
          ["permission", "切换权限模式…", "Change permission mode…", "permission mode 权限"]].map(([kind, zh, en, aliases]) => control(`composer-${kind}`, "composer", zh, en, () => byId(`btn-composer-${kind}`), aliases)),
        appCommand("toggle-sidebar", "view", "显示/隐藏侧栏", "Toggle sidebar", "mod+b", "sidebar 侧栏"),
        appCommand("toggle-workbench", "view", "显示/隐藏工作台", "Toggle workbench", "mod+j", "workbench 工作台"),
        {id: "open-browser", group: "view", zh: "打开浏览器", en: "Open browser", aliases: "browser preview 浏览器 预览", ...tab("preview")},
        {id: "open-files", group: "view", zh: "打开文件", en: "Open files", aliases: "files 文件", ...tab("files")},
        {id: "needs-me", group: "view", zh: needsMe ? "只看需要我：关" : "只看需要我：开", en: needsMe ? "Only what needs me: off" : "Only what needs me: on", aliases: "filter recent needs me 筛选 最近 需要我",
          available: () => !!rail?.showNeedsMe && !!rail.filter, run: () => rail.showNeedsMe(!needsMe)},
        control("loops", "go", "Loop 任务", "Loop tasks", () => byId("btn-new-loop"), "loop schedule 计划 定时"),
        control("workflows", "go", "工作流", "Workflows", () => byId("btn-sidebar-workflows"), "workflow 流程"),
        control("knowledge", "go", "技能与记忆", "Skills & memory", () => byId("btn-sidebar-knowledge"), "skills memory knowledge 技能 记忆"),
        appCommand("settings", "go", "设置", "Settings", "mod+,", "settings preferences 设置 偏好"),
        appCommand("open-project", "go", "打开本地文件夹", "Open local folder", "mod+o", "open folder project 打开 文件夹 项目"),
      ];
    }
    pickedCommands() { return (this.o.selection?.()?.commands(this.picked) || []).map(command => ({...command, group: "session"})); }
    pendingCount() {
      const actionable = this.rail()?.actionableSnapshot?.();
      return actionable?.known ? actionable.rows.length : 0;
    }
    commandRow(c) {
      const en = this.o.language?.() === "en", name = en ? c.en : c.zh;
      return {key: `command:${c.id}`, kind: "command", title: c.count ? `${name} · ${c.count}` : name, meta: "", kbd: keys(c.kbd), run: c.run};
    }
    searchRow(query) {
      if (!this.o.search?.()) return null;
      return {key: "search", kind: "search", title: this.text(`在聊天记录中搜索“${query}”`, `Search chats for “${query}”`), meta: "", kbd: keys("mod+shift+f"),
        run: () => { this.o.search().open(query); return true; }};
    }

    // ---- views ----
    view() {
      const raw = this.input.value.trim();
      if (COMMAND_MODE.test(raw)) return this.commandView(raw.slice(1).trim());
      return raw ? this.matchView(raw) : this.defaultView();
    }
    defaultView() {
      const data = this.data(), rail = data.rail, available = this.commands().filter(c => c.available());
      const action = id => available.find(c => c.id === id);
      if (!(this.o.projects?.() || []).length) {
        return [{note: this.text("还没有项目", "No projects yet"), rows: ["open-project", "settings"].map(action).filter(Boolean).map(c => this.commandRow(c))}];
      }
      const groups = [];
      const needs = rail ? this.needs(data).slice(0, LIMIT.needs) : [];
      const first = {label: this.text("需要我", "Needs me"), rows: []};
      if (!rail || (!data.recent.rows && !data.actionable)) first.note = this.text("正在读取会话状态…", "Reading chat status…");
      else if (this.statusUnknown(data)) first.note = this.text("状态未知，无法列出待处理会话", "Status unknown; can’t list chats that need you");
      else if (!needs.length) first.note = this.text("目前没有需要你处理的会话", "Nothing needs you right now");
      else first.rows = needs.map(r => this.chatRow(r, rail));
      groups.push(first);
      const picked = this.pickedCommands().filter(c => c.available());
      if (picked.length) groups.push({label: this.text("所选文字", "Selected text"), rows: picked.map(c => this.commandRow(c))});
      if (rail) {
        const shown = new Set(needs.map(rowKey));
        const recent = (data.recent.rows || []).filter(r => !shown.has(rowKey(r)) && !this.current(r)).slice(0, LIMIT.recent);
        if (recent.length) groups.push({label: this.text("最近会话", "Recent chats"), rows: recent.map(r => this.chatRow(r, rail))});
        else if (data.recent.failed && !data.recent.rows) groups.push({label: this.text("最近会话", "Recent chats"), rows: [], note: this.text("未能读取最近会话", "Couldn’t read recent chats")});
      }
      const projects = this.projectRows().slice(0, LIMIT.projects);
      if (projects.length) groups.push({label: this.text("项目", "Projects"), rows: projects});
      const actions = ["new-conversation", "search", "next-attention", "open-project"].map(action).filter(Boolean).slice(0, LIMIT.actions);
      if (actions.length) groups.push({label: this.text("常用动作", "Actions"), rows: actions.map(c => this.commandRow(c))});
      return groups;
    }
    // Local matching only: chats → projects → Bots → commands, then the full-text row.
    matchView(query) {
      const data = this.data(), rail = data.rail, en = this.o.language?.() === "en", groups = [];
      if (rail) {
        const seen = new Set(), chats = [];
        const extra = (this.o.conversations?.() || []).map(r => ({...r, statusless: true}));
        for (const r of [...(data.recent.rows || []), ...extra]) {
          const key = rowKey(r);
          if (seen.has(key)) continue;
          seen.add(key);
          const row = this.chatRow(r, rail);
          chats.push({row, index: chats.length, top: !r.statusless && r.statusKnown && NEEDS_ME.has(r.status) ? 1 : 0, score: score(query, row.title, row.meta)});
        }
        const hits = best(chats, LIMIT.match);
        if (hits.length) groups.push({label: this.text("会话", "Chats"), rows: hits.map(x => x.row)});
      }
      const ranked = (rows, limit) => best(rows.map((row, index) => ({row, index, score: score(query, row.title, row.meta)})), limit).map(x => x.row);
      const projects = ranked(this.projectRows(), LIMIT.match);
      if (projects.length) groups.push({label: this.text("项目", "Projects"), rows: projects});
      const members = ranked(this.memberRows(), LIMIT.match);
      if (members.length) groups.push({label: this.text("成员", "Bots"), rows: members});
      const commands = best(this.commands().filter(c => c.available()).map((c, index) => ({c, index, score: score(query, en ? c.en : c.zh, `${en ? c.zh : c.en} ${c.aliases || ""}`)})), LIMIT.commands);
      if (commands.length) groups.push({label: this.text("命令", "Commands"), rows: commands.map(x => this.commandRow(x.c))});
      const search = this.searchRow(query);
      if (!groups.length) groups.push({note: this.text("没有匹配的会话、项目或命令", "No matching chats, projects or commands"), rows: []});
      if (search) groups.push({rows: [search]});
      return groups;
    }
    commandView(query) {
      const en = this.o.language?.() === "en";
      const matches = this.commands().filter(c => c.available()).map((c, index) => ({c, index, score: score(query, en ? c.en : c.zh, `${en ? c.zh : c.en} ${c.aliases || ""}`)})).filter(x => x.score > 0);
      if (!matches.length) return [{note: this.text("没有匹配的命令", "No matching commands"), rows: []}];
      return GROUPS.map(([id, zh, enLabel]) => ({label: en ? enLabel : zh, rows: best(matches.filter(x => x.c.group === id), Infinity).map(x => this.commandRow(x.c))})).filter(g => g.rows.length);
    }

    // ---- rendering ----
    render(keep = false) {
      if (!this.dialog) return;
      const key = keep && this.userSelected ? this.selectedKey : "";
      const groups = this.view();
      this.rows = []; this.options = []; this.list.replaceChildren();
      groups.forEach((group, g) => {
        const section = node("div", "jump-palette-group");
        section.setAttribute("role", "group");
        if (group.label) {
          const heading = node("div", "jump-palette-heading", group.label);
          heading.id = `jump-palette-group-${g}`; heading.setAttribute("role", "presentation");
          section.setAttribute("aria-labelledby", heading.id); section.append(heading);
        }
        if (group.note) { const note = node("p", "jump-palette-note", group.note); note.setAttribute("role", "presentation"); section.append(note); }
        for (const row of group.rows) { const index = this.rows.push(row) - 1; section.append(this.options[index] = this.option(row, index)); }
        this.list.append(section);
      });
      const at = key ? this.rows.findIndex(row => row.key === key) : -1;
      this.select(at >= 0 ? at : 0, false);
    }
    option(row, index) {
      const el = node("div", "jump-palette-row");
      el.id = `jump-palette-option-${index}`; el.setAttribute("role", "option"); el.setAttribute("aria-selected", "false");
      el.dataset.kind = row.kind; el.dataset.key = row.key;
      if (row.status) el.dataset.status = row.status;
      const dot = node("span", "jump-palette-dot"); dot.setAttribute("aria-hidden", "true");
      const main = node("span", "jump-palette-main");
      main.append(node("span", "jump-palette-title", row.title));
      if (row.meta) main.append(node("span", "jump-palette-meta", row.meta));
      el.append(dot, main);
      if (row.kbd) el.append(node("kbd", "jump-palette-kbd", row.kbd));
      el.addEventListener("pointermove", () => { if (this.index !== index) { this.userSelected = true; this.dialog?.removeAttribute("data-keyboard"); this.select(index, false); } });
      el.addEventListener("mousedown", event => event.preventDefault()); // keep focus in the input
      // Stop here: a document click handler must not see a click from a removed row
      // (it would close the composer popover a command just opened).
      el.addEventListener("click", event => { event.stopPropagation(); this.execute(row); });
      return el;
    }
    select(index, scroll = true) {
      const options = this.options || [];
      options[this.index]?.setAttribute("aria-selected", "false");
      this.index = this.rows.length ? Math.max(0, Math.min(index, this.rows.length - 1)) : 0;
      const row = this.rows[this.index], el = options[this.index];
      this.selectedKey = row?.key || "";
      if (el) { el.setAttribute("aria-selected", "true"); this.input.setAttribute("aria-activedescendant", el.id); }
      else this.input.removeAttribute("aria-activedescendant");
      if (scroll && el) { this.dialog?.setAttribute("data-keyboard", ""); el.scrollIntoView?.({block: "nearest"}); }
    }
  }

  let instance = null, unregister = [];
  function init(options) {
    unregister.forEach(fn => fn?.());
    instance?.close(false);
    instance = new QuickJump(options);
    const commands = app();
    unregister = commands?.register ? [
      commands.register("quick-jump", () => instance.open()),
      commands.register("next-attention", () => { const rail = instance.rail(); if (!rail?.nextAttention) return false; rail.nextAttention(); return true; }),
    ] : [];
    return instance;
  }
  window.BotsTeamQuickJump = Object.freeze({
    init,
    open: () => !!instance?.open(),
    close: () => !!instance?.close(),
    toggle: () => !!instance?.toggle(),
    isOpen: () => !!instance?.isOpen(),
    keys, score, QuickJump,
  });
})();
