// macOS menu bar status: projects what the app already knows into desktop/tray.cjs and
// shows its one switch in Settings → Appearance. It has no timer and no second state: a
// push follows each finished notification sync round, and only while the switch is on.
// A menu click brings back references only; every target is verified again before opening.
//
// app.js wiring, once after BotsTeamNotifications.init() and RecentRail exist:
//   BotsTeamTrayStatus?.init({ language: () => "zh" | "en", rail: () => recentRail,
//     employeeName: id => name | "", projectName: id => name | "" })
// index.html: <div class="appearance-group" id="tray-settings" hidden></div> right after
// #quick-entry-settings. Without the macOS bridge nothing is mounted or observed.
(function () {
  "use strict";
  const MAX_ITEMS = 5, TITLE_CHARS = 80, RUNNING_AGE = 5000;
  const UNKNOWN = Object.freeze({ known: false, pendingCount: 0, runningCount: 0, pending: [], running: [] });
  const keyOf = r => JSON.stringify([r.project_id, r.conversation_id || "", r.conversation_id ? "" : r.employee_id || ""]);
  const short = value => Array.from(String(value || "")).slice(0, TITLE_CHARS).join("");

  class TrayStatus {
    constructor(bridge, options) {
      this.bridge = bridge; this.o = options; this.enabled = null; this.generation = 0; this.busy = false; this.error = "";
      this.sequence = 0; this.rows = new Map(); this.leave = null;
    }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    notifications() { return window.BotsTeamNotifications; }
    async start() {
      window.addEventListener("botsteam-tray-open", event => { this.open(event.detail).catch(() => {}); });
      window.addEventListener("botsteam-language", () => this.render());
      this.render();
      try { this.adopt(await this.setting()); }
      catch { this.error = "read"; this.render(); }
    }
    async setting(enabled) {
      const state = await (enabled === undefined ? this.bridge.getSetting() : this.bridge.setSetting(enabled));
      if (typeof state?.enabled !== "boolean" || !Number.isSafeInteger(state.generation)) throw new Error("Invalid tray setting");
      return state;
    }
    adopt(state) {
      this.enabled = state.enabled; this.generation = state.generation; this.error = "";
      this.observe(state.enabled); this.render();
    }
    observe(on) {
      const sync = this.notifications()?.sync();
      if (on && !this.leave && sync) { this.leave = sync.observe(complete => { this.push(complete).catch(() => {}); }); sync.poll(); }
      else if (!on) { this.sequence++; this.leave?.(); this.leave = null; this.rows.clear(); }
    }

    // --- snapshot ---
    async push(complete) {
      const sequence = ++this.sequence;
      const running = complete ? await this.o.rail()?.running(RUNNING_AGE) : null;
      if (sequence !== this.sequence) return; // a newer round, or switched off meanwhile
      const value = running?.known ? this.snapshot(running.rows) : UNKNOWN;
      try { await this.bridge.snapshot({ generation: this.generation, ...value }); }
      catch {
        // The page's generation may have been read too early; only that is worth a second push.
        const state = await this.setting();
        if (sequence !== this.sequence || state.generation === this.generation) return;
        this.generation = state.generation;
        await this.bridge.snapshot({ generation: this.generation, ...value });
      }
    }
    snapshot(rows) {
      const { pending, pendingCount } = this.notifications().sync().view(), shown = rows.slice(0, MAX_ITEMS), rail = this.o.rail();
      this.rows = new Map(shown.map(row => [keyOf(row), row]));
      const known = new Map([...(rail.snapshot?.().rows || []), ...(rail.actionableSnapshot?.()?.rows || []), ...rows].map(row => [keyOf(row), row]));
      return { known: true, pendingCount, runningCount: rows.length,
        pending: pending.slice(0, MAX_ITEMS).map(item => ({ kind: item.kind, id: item.id, title: short(this.title(item, known.get(keyOf(item)))) })),
        running: shown.map(row => ({ project_id: row.project_id, channel: row.channel, conversation_id: row.conversation_id || "", employee_id: row.employee_id || "", title: short(this.title(row, row)) })) };
    }
    // Names of the chat, Bot or project that the app already shows elsewhere. An action's own
    // text (command, question, path) is never read; without a name the menu shows the state only.
    title(item, row) {
      if (!item.conversation_id && item.employee_id) return this.o.employeeName(item.employee_id) || this.text("单聊", "Direct chat");
      return (item.conversation_id && row?.title)
        || (item.project_id && this.o.projectName(item.project_id)) || (item.project_id ? this.text("会话", "Chat") : "");
    }

    // --- menu clicks: the main process has already brought the window forward ---
    async open(target) {
      if (target?.kind === "pending") return this.notifications().openPending(target.id, { report: true });
      if (target?.kind === "conversation") return this.o.rail()?.open(this.rows.get(keyOf(target)) || target);
      if (target?.kind === "filter") return this.o.rail()?.openFilter(target.filter === "running" ? "running" : "actionable");
      if (target?.kind === "home") window.focus?.();
    }

    // --- Settings → Appearance ---
    render() {
      const container = document.getElementById("tray-settings"); if (!container) return;
      const { node } = window.BotsTeamDom, focused = document.activeElement?.id === "tray-status-enabled";
      const row = node("div", "setting-row"), copy = node("div"), input = node("input", "switch-input"), title = node("label", "", this.text("在菜单栏显示状态", "Show status in menu bar"));
      input.type = "checkbox"; title.htmlFor = input.id = "tray-status-enabled";
      input.checked = !!this.enabled; input.disabled = this.enabled === null; input.setAttribute("aria-busy", String(this.busy));
      const hint = node("p", "field-hint", this.error === "read" ? this.text("无法读取菜单栏设置。", "Could not read the menu bar setting.")
        : this.error === "save" ? this.text("未能保存菜单栏设置，请重试。", "Could not save the menu bar setting. Try again.")
        : this.text("查看等你处理和运行中的会话，点击即可前往；不能在菜单里授权、回答或停止。关闭主窗口仍会退出应用。", "See chats that need you or are running, and click to open one. Nothing can be approved, answered or stopped from the menu. Closing the main window still quits the app."));
      hint.id = "tray-status-hint"; hint.setAttribute("role", "status"); input.setAttribute("aria-describedby", hint.id);
      input.addEventListener("change", () => this.change(input.checked));
      copy.append(title, hint); row.append(copy, input); container.replaceChildren(row); container.hidden = false;
      if (focused) input.focus({ preventScroll: true });
    }
    async change(enabled) {
      if (this.busy || this.enabled === null) { this.render(); return; }
      this.busy = true; this.error = "";
      if (!enabled) this.observe(false); // stop pushing before the icon goes
      this.enabled = enabled; this.render();
      let failed = false, state;
      try { state = await this.setting(enabled); }
      catch { failed = true; try { state = await this.setting(); } catch { state = { enabled: !enabled, generation: this.generation }; } }
      this.busy = false; this.adopt(state);
      if (failed && state.enabled !== enabled) { this.error = "save"; this.render(); }
    }
  }

  let instance = null;
  function init(options) {
    const bridge = window.botsteamTray;
    if (instance || typeof bridge?.snapshot !== "function") return instance;
    instance = new TrayStatus(bridge, options); instance.ready = instance.start();
    return instance;
  }
  window.BotsTeamTrayStatus = Object.freeze({ init });
})();
