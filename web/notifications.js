// Conversation unread markers and optional desktop notifications share the
// same server receipts. Approvals and questions remain on their own cards.
(function () {
  "use strict";
  const S = window.BotsTeamNotificationSync;
  if (!S) return;
  const { node } = window.BotsTeamDom;
  let o = null, sync = null, bridge = null, windowState = { foreground: false, recent_input: false, supported: false };
  let opening = false, userMoves = 0, settingsRoot = null, unread = new Set();
  const en = () => o?.language() === "en";
  const tr = (zh, english) => (en() ? english : zh);
  function prefs() { return S.readPrefs(globalThis.localStorage); }
  function foreground() {
    if (document.visibilityState === "hidden") return false;
    if (bridge) return !!windowState.foreground;
    return typeof document.hasFocus !== "function" || document.hasFocus();
  }
  function pushDownloadSetting() {
    const p = prefs();
    if (bridge) Promise.resolve(bridge.setDownloadSetting({ enabled: p.system_enabled && p.transfer_result })).catch(() => {});
  }

  const chatKey = (project, chat, bot) => chat ? `${project}\n${chat}` : `${project}\n\n${bot}`;
  const hasUnread = (project, chat, bot = "") => unread.has(chatKey(project, chat, bot));
  function appendDot(button, container) {
    const dot = node("span", "chat-unread-dot");
    dot.setAttribute("aria-hidden", "true"); container.append(dot);
    button.setAttribute("aria-description", tr("未读", "Unread"));
  }
  function render() {
    const next = new Set(), view = sync.view();
    for (const item of [...view.pending, ...view.results]) {
      if (!item.unread || !item.project_id || (!item.conversation_id && !item.employee_id)) continue;
      next.add(chatKey(item.project_id, item.conversation_id, item.employee_id));
      // The team rail opens a directoryless DM by Bot ID, not a project chat.
      if (!item.conversation_id && item.project_id.startsWith("direct_")) next.add(chatKey("", "", item.employee_id));
    }
    if (next.size !== unread.size || [...next].some(key => !unread.has(key))) {
      unread = next;
      o.onUnreadChange?.();
    }
  }
  function viewed() {
    if (!unread.size || !sync) return;
    const view = o.viewing?.();
    if (view && hasUnread(view.project_id, view.conversation_id, view.employee_id)) return sync.readViewed();
  }
  function receiptFailed(status) {
    o.notice([409, 410].includes(status) ? tr("通知状态已变化，已重新同步，请重新操作。", "Notifications changed; refreshed. Please try again.")
      : tr("未能保存已读状态，请稍后重试。", "Could not save the read state. Try again later."), true);
  }

  // Verify the entry is still current, then reuse the search navigation (it
  // checks task ownership, protects unsaved edits and confirms restoring an
  // archived conversation). Only a successfully shown target counts as read.
  // `asked` is given by a caller that already verified it: the userMoves count when the user asked.
  async function open(entry, asked) {
    if (opening) return; opening = true;
    const action = S.ACTION_KINDS.includes(entry.kind), verified = asked !== undefined, moves = verified ? asked : userMoves;
    try {
      if (!verified) await sync.poll();
      const current = action ? sync.record?.pending.find(item => item.id === entry.id) : sync.record?.items.find(item => item.id === entry.id);
      if (!current) { o.notice(action ? tr("此项已处理或已过期。", "This item was already handled or has expired.") : tr("这条结果已不在保留范围内。", "This result is no longer retained."), true); return; }
      let shownTarget = false;
      if (current.task_id && current.project_id && o.navigate) {
        if (!await o.navigate({ task_id: current.task_id, project_id: current.project_id, conversation_id: current.conversation_id, source: action ? "" : "summary" }, () => true)) return;
        shownTarget = !action;
      } else if (current.kind !== "credential_pending") { o.notice(tr("无法定位这条通知的会话。", "Could not locate this notification's conversation."), true); return; }
      if (action) shownTarget = await showAction(current, moves);
      if (!shownTarget) { if (action) o.notice(tr("已打开会话，但这项待处理已不在原处，可能已处理或已过期。", "Opened the conversation, but this item is no longer there; it may have been handled or expired."), true); return; }
      const result = await sync.markRead(current.id);
      if (!result.ok && ![409, 410].includes(result.status)) receiptFailed(result.status);
    } catch (error) { o.notice(error?.message || tr("打开失败，请重试。", "Could not open it. Try again."), true); }
    finally { opening = false; }
  }
  // An approval card also takes the focus so its Y / N / Esc keys work, unless the user has
  // typed, clicked or tabbed since asking: a "y" meant for a draft must never approve.
  async function showAction(entry, moves) {
    if (entry.kind === "credential_pending") return !!await o.openCredential?.(entry.source_id);
    if (entry.kind === "loop_waiting") return !!o.openLoops?.();
    await o.refreshActions?.();
    const id = globalThis.CSS?.escape ? CSS.escape(entry.source_id) : entry.source_id.replace(/["\\]/g, ""), selector = `[data-request-id="${id}"]`;
    // A plan waiting for confirmation (「先出方案」) is answered in its team block, not in a new pending area.
    const draft = entry.kind === "question_pending" && /^draft_/.test(entry.source_id) ? `, #chat-timeline [data-plan-draft-id="${id}"]` : "";
    for (let i = 0; i < 30; i++) {
      const target = document.querySelector(`#approval-inbox ${selector}, #question-stack ${selector}${draft}`);
      if (target) { target.scrollIntoView?.({ block: "nearest" }); target.classList.add("is-located"); setTimeout(() => target.classList.remove("is-located"), 1800);
        if (entry.kind === "permission_pending" && moves === userMoves && !document.querySelector("dialog[open], .grok-modal-overlay.active")) target.focus({ preventScroll: true });
        return true; }
      await new Promise(resolve => setTimeout(resolve, 100));
    }
    return false;
  }

  // Settings → Notifications. Local to this device; never synced.
  function renderSettings(root) {
    settingsRoot = root;
    const p = prefs(), desktop = !!bridge;
    const toggle = (key, label, hint, disabled = false) => {
      const row = node("div", "setting-row notification-setting"), text = node("div"), input = node("input", "switch-input");
      const id = `notification-pref-${key}`; input.type = "checkbox"; input.id = id; input.checked = !!p[key]; input.disabled = disabled;
      const l = node("label", "", label); l.htmlFor = id; text.append(l);
      if (hint) { const h = node("p", "field-hint", hint); h.id = `${id}-hint`; input.setAttribute("aria-describedby", h.id); text.append(h); }
      input.addEventListener("change", () => {
        const result = S.writePrefs(globalThis.localStorage, { ...prefs(), [key]: input.checked });
        if (!result.saved) o.notice(tr("无法保存本机通知偏好。", "Could not save notification preferences on this device."), true);
        pushDownloadSetting(); renderSettings(root);
      });
      row.append(text, input); return row;
    };
    const heading = node("div", "settings-pane-heading");
    heading.append(node("h3", "", tr("通知", "Notifications")), node("p", "", tr("会话旁的红点表示有未读内容，打开会话后自动清除并同步到其他设备。下方设置只控制本机系统通知。", "A red dot marks unread chats. Opening a chat clears its dot across devices. These switches only control system notifications on this device.")));
    const status = node("p", `notification-platform${desktop && windowState.supported ? "" : " is-muted"}`, desktop
      ? (windowState.supported ? tr("系统通知：本机支持。是否显示横幅、声音和锁屏内容仍以系统通知设置为准（macOS：系统设置 → 通知 → BotsTeam；Windows：设置 → 系统 → 通知）。", "System notifications are supported. Banners, sounds and lock-screen display still follow your OS notification settings (macOS: System Settings → Notifications → BotsTeam; Windows: Settings → System → Notifications).")
        : tr("系统通知：当前系统不支持，仅在应用内提示。", "System notifications aren't supported on this system; in-app only."))
      : tr("网页版不弹系统通知（浏览器通知权限保持关闭）。未读内容会在会话旁标记。", "The web version never shows system notifications (browser notification permission stays off). Unread chats are marked with a dot."));
    status.setAttribute("role", "status");
    const off = !desktop || !p.system_enabled;
    const group = node("div", "appearance-group notification-settings-group");
    group.append(
      toggle("system_enabled", tr("系统通知", "System notifications"), tr("关闭后仍显示会话未读红点。", "Unread dots remain visible when off."), !desktop),
      toggle("action_required", tr("需要你处理", "Needs you"), tr("等待授权、等待回答、需要凭据、Loop 等待处理。默认开启。", "Approvals, questions, credentials and Loops waiting for you. On by default."), off),
      toggle("task_problem", tr("任务失败与中断", "Failed and interrupted tasks"), tr("默认开启。", "On by default."), off),
      toggle("task_completed", tr("任务完成", "Completed tasks"), tr("默认关闭，未读结果仍会标记红点。", "Off by default. Unread results still get a dot."), off),
      toggle("transfer_result", tr("下载结果", "Download results"), tr("仅在窗口不在前台时弹出“下载完成 / 下载失败”；前台只在应用内提示。下载不会标记会话未读。", "Shows “Download complete / Download failed” only while the window is in the background; in the foreground it stays in-app. Downloads never mark chats unread."), off));
    const notes = node("ul", "notification-notes");
    for (const text of [
      tr("系统通知只显示“状态 · 项目 #短码 · 会话 #短码”，不包含回复、问题、命令、密码、文件名或路径。", "System notifications show only “status · project #code · conversation #code” — never replies, questions, commands, passwords, file names or paths."),
      tr("正在任一设备上查看的会话不弹系统通知；首次连接只建立基线，不补弹历史。", "A conversation open on any device produces no system notification. The first connection only records a baseline and never replays history."),
      tr("这些偏好只保存在本机，不同步到手机；手机在“设置 → 通知”中单独设置。", "These preferences stay on this device; the phone has its own Settings → Notifications."),
    ]) notes.append(node("li", "field-hint", text));
    root.replaceChildren(heading, status, group, notes);
  }

  function init(options) {
    if (sync) return sync;
    o = options;
    bridge = globalThis.botsteamNotifications && typeof globalThis.botsteamNotifications.show === "function" ? globalThis.botsteamNotifications : null;
    let store;
    try { store = globalThis.indexedDB ? new S.IndexedDBStore(globalThis.indexedDB) : new S.MemoryStore(); } catch { store = new S.MemoryStore(); }
    const fallback = new S.MemoryStore(), safeStore = {
      get: key => store.get(key).catch(() => { store = fallback; return fallback.get(key); }),
      update: (key, mutate) => store.update(key, mutate).catch(() => { store = fallback; return fallback.update(key, mutate); }),
    };
    sync = new S.Sync({ api: o.api, store: safeStore, origin: globalThis.location?.origin || "", prefs, bridge: () => bridge, foreground,
      viewing: () => o.viewing?.() || null, onChange: render, crypto: globalThis.crypto, setTimeout: (fn, ms) => setTimeout(fn, ms), clearTimeout: id => clearTimeout(id),
      hidden: () => document.visibilityState === "hidden", hiddenInterval: 30000 });
    for (const type of ["keydown", "pointerdown", "wheel", "touchstart"]) window.addEventListener(type, () => sync.input(), { capture: true, passive: true });
    for (const type of ["input", "pointerdown", "keydown"]) window.addEventListener(type, event => { if (event.isTrusted && (type !== "keydown" || event.key === "Tab")) userMoves++; }, { capture: true, passive: true });
    if (bridge) {
      Promise.resolve(bridge.windowState()).then(state => { if (state) windowState = state; viewed(); if (settingsRoot?.isConnected) renderSettings(settingsRoot); }).catch(() => {});
      window.addEventListener("botsteam-notification-window", event => { if (event.detail) { windowState = { ...windowState, ...event.detail }; if (windowState.recent_input) sync.input(); sync.presenceTick(); viewed(); } });
      window.addEventListener("botsteam-notification-open", event => {
        const detail = event.detail; if (!detail || detail.server_id !== sync.record?.server_id) return;
        const entry = sync.record.pending.find(item => item.id === detail.id) || sync.record.items.find(item => item.id === detail.id);
        if (entry) open(S.ACTION_KINDS.includes(entry.kind) ? entry : { ...entry });
        else o.notice(tr("此项已处理或已过期。", "This item was already handled or has expired."), true);
      });
      pushDownloadSetting();
    }
    document.addEventListener("visibilitychange", () => { sync.presenceTick(); if (document.visibilityState === "visible") sync.poll(); });
    window.addEventListener("focus", () => { sync.presenceTick(); viewed(); }); window.addEventListener("blur", () => sync.presenceTick());
    window.addEventListener("botsteam-language", () => { if (settingsRoot?.isConnected) renderSettings(settingsRoot); });
    setInterval(() => { if (sync.presenceTick()) viewed(); }, 1000);
    if (o.viewing) sync.observe(complete => { if (complete) viewed(); });
    sync.start();
    render();
    return sync;
  }

  // Sidebar Recent "needs you" rows and the menu bar reuse the inbox path: verify against a
  // complete sync, open the chat, locate the card. Unverified or gone opens nothing; `report`
  // says why, for callers without a fallback of their own.
  async function openPending(id, { report = false } = {}) {
    if (!o || !sync || typeof id !== "string" || !id) return false;
    const asked = userMoves, complete = await sync.poll().catch(() => false) !== false, entry = complete && sync.record?.pending.find(item => item.id === id);
    if (!entry) {
      if (report) o.notice(complete ? tr("此项已处理或已过期。", "This item was already handled or has expired.") : tr("暂时无法核实此项，没有打开；请稍后重试。", "Could not verify this item right now, so nothing was opened. Try again later."), true);
      return false;
    }
    await open(entry, asked);
    return true;
  }
  window.BotsTeamNotifications = Object.freeze({ init, renderSettings: root => { if (o) renderSettings(root); }, sync: () => sync, openPending, hasUnread, appendDot, viewed });
})();
