// Desktop/Web notification inbox, unread badge, "Settings → Notifications" and
// the Electron system-notification bridge. Sync state lives in
// notification-sync.js; business actions (approve, answer, credentials, Loop)
// stay on their original cards. Opening an entry never performs them.
(function () {
  "use strict";
  const S = window.BotsTeamNotificationSync;
  if (!S) return;
  const { node } = window.BotsTeamDom;
  // Shared status vocabulary (also used by desktop/notifications.cjs).
  const WORDS = {
    permission_pending: ["需要你授权", "Needs your approval"], question_pending: ["需要你回答", "Needs your answer"],
    credential_pending: ["需要凭据", "Credentials needed"], loop_waiting: ["Loop 等待处理", "Loop needs attention"],
    completed: ["已完成", "Completed"], failed: ["失败", "Failed"], interrupted: ["已中断", "Interrupted"],
  };
  const PAGE = 100;
  let o = null, sync = null, bridge = null, windowState = { foreground: false, recent_input: false, supported: false };
  let shown = PAGE, opening = false, settingsRoot = null, titles = new Map(), loadingTitles = new Set();
  const en = () => o?.language() === "en";
  const tr = (zh, english) => (en() ? english : zh);
  const word = key => (WORDS[key] || ["", ""])[en() ? 1 : 0];
  const $ = id => document.getElementById(id);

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

  function location(entry) {
    const project = entry.project_id ? o.projectName(entry.project_id) : "";
    const member = entry.employee_id ? o.employeeName(entry.employee_id) : "";
    const parts = [];
    if (entry.project_id?.startsWith("direct_")) parts.push(member ? tr(`单聊 · ${member}`, `Direct chat · ${member}`) : tr("单聊", "Direct chat"));
    else if (project) parts.push(project);
    else if (entry.project_id) parts.push(tr("项目", "Project"));
    if (entry.conversation_id) {
      const key = `${entry.project_id}\n${entry.conversation_id}`;
      if (titles.has(key)) parts.push(titles.get(key) || tr("会话", "Conversation"));
      else { parts.push(tr("会话", "Conversation")); loadTitle(entry.project_id, entry.conversation_id); }
    } else if (!entry.project_id?.startsWith("direct_") && member) parts.push(member);
    return parts.join(" · ") || (entry.kind === "credential_pending" ? tr("SSH 凭据", "SSH credentials") : tr("未关联会话", "No conversation"));
  }
  // Conversation titles are shown only inside the unlocked app; system
  // notifications use hashed short codes instead (see desktop/notifications.cjs).
  async function loadTitle(project, conversation) {
    const key = `${project}\n${conversation}`;
    if (loadingTitles.has(key) || loadingTitles.size > 8) return;
    loadingTitles.add(key);
    try {
      const response = await o.api(`/api/conversations/${encodeURIComponent(conversation)}?project_id=${encodeURIComponent(project)}`);
      const data = response.ok ? await response.json() : null;
      titles.set(key, typeof data?.title === "string" && data.title ? (data.archived ? tr(`${data.title}（已归档）`, `${data.title} (archived)`) : data.title) : "");
      if (titles.size > 400) titles.delete(titles.keys().next().value);
    } catch { titles.set(key, ""); }
    finally { loadingTitles.delete(key); if (isOpen()) render(); }
  }
  function when(value) {
    const time = Date.parse(value); if (!Number.isFinite(time)) return "";
    try { return new Date(time).toLocaleString(en() ? "en" : "zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }); } catch { return ""; }
  }
  const isOpen = () => $("notifications-modal")?.classList.contains("active");

  function renderBadge() {
    const button = $("btn-sidebar-inbox"), badge = $("inbox-badge"); if (!button || !badge) return;
    const v = sync.view(), count = v.unread;
    badge.hidden = !count; badge.textContent = count > 99 ? "99+" : String(count);
    badge.classList.toggle("is-urgent", v.unreadActions > 0);
    button.classList.toggle("has-pending", v.pendingCount > 0);
    const label = [tr("通知", "Notifications"), count ? tr(`${count} 条未读`, `${count} unread`) : "", v.pendingCount ? tr(`仍待处理 ${v.pendingCount} 项`, `${v.pendingCount} still need you`) : ""].filter(Boolean).join(" · ");
    button.setAttribute("aria-label", label); button.title = label;
    const text = $("inbox-label"); if (text) text.textContent = tr("通知", "Notifications");
  }

  function statusLine() {
    const record = sync.record, status = sync.status;
    if (status === "auth") return { text: tr("连接认证失效，请重新连接后再查看通知。", "Authentication expired. Reconnect to load notifications."), error: true };
    if (status === "unsupported") return { text: tr("当前后端不提供统一通知接口。", "This backend does not provide the notification inbox."), error: true };
    if (status === "offline") return record ? { text: tr("暂时无法同步，显示的是上次同步的内容。", "Can't sync right now; showing the last synced inbox."), error: true, retry: true }
      : { text: tr("通知读取失败。", "Could not load notifications."), error: true, retry: true };
    if (status === "loading") return { text: tr("正在读取通知…", "Loading notifications…") };
    return null;
  }

  function actionButton(label, cls, fn) {
    const button = node("button", cls, label); button.type = "button";
    button.addEventListener("click", event => { event.stopPropagation(); fn(button); });
    return button;
  }
  async function guarded(button, fn) {
    if (button.disabled) return; button.disabled = true;
    try { const result = await fn(); if (result && !result.ok) receiptFailed(result.status); }
    catch { receiptFailed(0); } finally { button.disabled = false; render(); }
  }
  function receiptFailed(status) {
    o.notice([409, 410].includes(status) ? tr("通知状态已变化，已重新同步，请重新操作。", "Notifications changed; refreshed. Please try again.")
      : tr("未能保存已读状态，请稍后重试。", "Could not save the read state. Try again later."), true);
  }

  function pendingCard(entry) {
    const card = node("article", `notification-card is-action${entry.unread ? " is-unread" : ""}`);
    card.dataset.notificationId = entry.id;
    const head = node("div", "notification-head");
    head.append(node("span", "notification-status is-action", word(entry.kind)));
    if (!entry.unread) head.append(node("span", "notification-read-tag", tr("已读 · 仍待处理", "Read · still needs you")));
    else head.append(node("span", "sr-only", tr("未读", "Unread")));
    const where = node("p", "notification-where", location(entry));
    const actions = node("div", "notification-actions");
    actions.append(actionButton(tr("前往处理", "Open"), "grok-btn grok-btn-primary", () => open(entry)));
    if (entry.unread) actions.append(actionButton(tr("标为已读", "Mark read"), "grok-btn grok-btn-subtle", button => guarded(button, () => sync.markRead(entry.id))));
    card.append(head, where, actions);
    return card;
  }
  function resultRow(entry) {
    const row = node("li", `notification-row${entry.unread ? " is-unread" : ""}`); row.dataset.notificationId = entry.id;
    const main = node("button", "notification-open"); main.type = "button";
    const status = node("span", `notification-status is-${entry.status}`, word(entry.status));
    const where = node("span", "notification-where", location(entry)), time = node("time", "notification-time", when(entry.created_at));
    time.dateTime = entry.created_at;
    main.append(status, where, time);
    if (entry.unread) main.append(node("span", "sr-only", tr("未读", "Unread")));
    main.addEventListener("click", () => open(entry));
    const actions = node("div", "notification-row-actions");
    if (entry.unread) actions.append(actionButton(tr("已读", "Read"), "text-btn", button => guarded(button, () => sync.markRead(entry.id))));
    actions.append(actionButton(tr("移除", "Remove"), "text-btn", button => guarded(button, () => sync.ignore(entry.id))));
    row.append(main, actions);
    return row;
  }

  function render() {
    renderBadge();
    if (settingsRoot?.isConnected) renderSettings(settingsRoot);
    const body = $("notifications-body"); if (!body || !isOpen()) return;
    const v = sync.view(), line = statusLine(), title = $("notifications-title");
    if (title) title.textContent = tr("通知", "Notifications");
    const all = $("btn-notifications-read-all"); all.textContent = tr("全部标为已读", "Mark all read"); all.disabled = !v.unread || !sync.record;
    const refresh = $("btn-notifications-refresh"); refresh.textContent = tr("刷新", "Refresh");
    const out = [];
    if (line) {
      const p = node("p", `notification-state${line.error ? " is-error" : ""}`, line.text); p.setAttribute("role", line.error ? "alert" : "status");
      if (line.retry) { const retry = actionButton(tr("重试", "Retry"), "text-btn", () => sync.poll()); p.append(" ", retry); }
      out.push(p);
    }
    if (sync.record?.gap) {
      const p = node("p", "notification-state is-gap", tr("离线期间的部分结果已超出保留范围（最多保留 1000 条），较早的条目可能缺失。", "Some results from while you were away are past the retention window (1,000 entries); older entries may be missing."));
      p.append(" ", actionButton(tr("知道了", "Dismiss"), "text-btn", () => sync.clearGap()));
      out.push(p);
    }
    if (sync.record) {
      if (v.pending.length) {
        const section = node("section", "notification-section"); section.setAttribute("aria-labelledby", "notifications-pending-title");
        const h = node("h3", "notification-section-title", tr(`需要你处理（${v.pending.length}）`, `Needs you (${v.pending.length})`)); h.id = "notifications-pending-title";
        section.append(h, ...v.pending.map(pendingCard)); out.push(section);
      }
      const section = node("section", "notification-section"); section.setAttribute("aria-labelledby", "notifications-results-title");
      const h = node("h3", "notification-section-title", tr("任务结果", "Task results")); h.id = "notifications-results-title"; section.append(h);
      if (v.results.length) {
        const list = node("ul", "notification-list"); list.append(...v.results.slice(0, shown).map(resultRow)); section.append(list);
        if (v.results.length > shown) section.append(actionButton(tr(`显示更多（剩余 ${v.results.length - shown}）`, `Show more (${v.results.length - shown} left)`), "text-btn notification-more", () => { shown += PAGE; render(); }));
      } else section.append(node("p", "notification-empty", v.pending.length ? tr("暂无任务结果。", "No task results yet.") : tr("暂无通知。任务完成、失败或中断，或需要你处理时会出现在这里。", "No notifications. Finished, failed or interrupted tasks and items that need you appear here.")));
      out.push(section);
    }
    body.replaceChildren(...out);
  }

  // Verify the entry is still current, then reuse the search navigation (it
  // checks task ownership, protects unsaved edits and confirms restoring an
  // archived conversation). Only a successfully shown target counts as read.
  async function open(entry) {
    if (opening) return; opening = true;
    const action = S.ACTION_KINDS.includes(entry.kind);
    try {
      if (isOpen()) o.hideModal("notifications-modal");
      await sync.poll();
      const current = action ? sync.record?.pending.find(item => item.id === entry.id) : sync.record?.items.find(item => item.id === entry.id);
      if (!current) { o.notice(action ? tr("此项已处理或已过期。", "This item was already handled or has expired.") : tr("这条结果已不在保留范围内。", "This result is no longer retained."), true); return; }
      let shownTarget = false;
      if (current.task_id && current.project_id && o.navigate) {
        if (!await o.navigate({ task_id: current.task_id, project_id: current.project_id, conversation_id: current.conversation_id, source: action ? "" : "summary" }, () => true)) return;
        shownTarget = !action;
      } else if (current.kind !== "credential_pending") { o.notice(tr("无法定位这条通知的会话。", "Could not locate this notification's conversation."), true); return; }
      if (action) shownTarget = await showAction(current);
      if (!shownTarget) { if (action) o.notice(tr("已打开会话，但这项待处理已不在原处，可能已处理或已过期。", "Opened the conversation, but this item is no longer there; it may have been handled or expired."), true); return; }
      const result = await sync.markRead(current.id);
      if (!result.ok && ![409, 410].includes(result.status)) receiptFailed(result.status);
    } catch (error) { o.notice(error?.message || tr("打开失败，请重试。", "Could not open it. Try again."), true); }
    finally { opening = false; }
  }
  async function showAction(entry) {
    if (entry.kind === "credential_pending") return !!await o.openCredential?.(entry.source_id);
    if (entry.kind === "loop_waiting") return !!o.openLoops?.();
    await o.refreshActions?.();
    const id = globalThis.CSS?.escape ? CSS.escape(entry.source_id) : entry.source_id.replace(/["\\]/g, ""), selector = `[data-request-id="${id}"]`;
    // A plan waiting for confirmation (「先出方案」) is answered in its team block, not in a new pending area.
    const draft = entry.kind === "question_pending" && /^draft_/.test(entry.source_id) ? `, #chat-timeline [data-plan-draft-id="${id}"]` : "";
    for (let i = 0; i < 30; i++) {
      const target = document.querySelector(`#approval-inbox ${selector}, #question-stack ${selector}${draft}`);
      if (target) { target.scrollIntoView?.({ block: "nearest" }); target.classList.add("is-located"); setTimeout(() => target.classList.remove("is-located"), 1800); return true; }
      await new Promise(resolve => setTimeout(resolve, 100));
    }
    return false;
  }

  function showInbox() {
    shown = PAGE; o.showModal("notifications-modal"); render(); sync.poll();
  }
  async function markAll(button) {
    await guarded(button, () => sync.markAllRead());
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
    heading.append(node("h3", "", tr("通知", "Notifications")), node("p", "", tr("收件箱、未读数和跨设备已读同步始终开启；这里只控制本机是否额外弹出系统通知。", "The inbox, unread count and cross-device read state are always on. These switches only control extra system notifications on this device.")));
    const status = node("p", `notification-platform${desktop && windowState.supported ? "" : " is-muted"}`, desktop
      ? (windowState.supported ? tr("系统通知：本机支持。是否显示横幅、声音和锁屏内容仍以系统通知设置为准（macOS：系统设置 → 通知 → BotsTeam；Windows：设置 → 系统 → 通知）。", "System notifications are supported. Banners, sounds and lock-screen display still follow your OS notification settings (macOS: System Settings → Notifications → BotsTeam; Windows: Settings → System → Notifications).")
        : tr("系统通知：当前系统不支持，仅在应用内提示。", "System notifications aren't supported on this system; in-app only."))
      : tr("网页版不弹系统通知（浏览器通知权限保持关闭）。请使用收件箱，或在桌面 App 中开启系统通知。", "The web version never shows system notifications (browser notification permission stays off). Use the inbox, or the desktop app for system notifications."));
    status.setAttribute("role", "status");
    const off = !desktop || !p.system_enabled;
    const group = node("div", "appearance-group notification-settings-group");
    group.append(
      toggle("system_enabled", tr("系统通知", "System notifications"), tr("总开关：关闭后仍记入收件箱和未读数。", "Master switch. When off, entries still reach the inbox and unread count."), !desktop),
      toggle("action_required", tr("需要你处理", "Needs you"), tr("等待授权、等待回答、需要凭据、Loop 等待处理。默认开启。", "Approvals, questions, credentials and Loops waiting for you. On by default."), off),
      toggle("task_problem", tr("任务失败与中断", "Failed and interrupted tasks"), tr("默认开启。", "On by default."), off),
      toggle("task_completed", tr("任务完成", "Completed tasks"), tr("默认关闭；完成结果仍进入收件箱。", "Off by default; completions still reach the inbox."), off),
      toggle("transfer_result", tr("下载结果", "Download results"), tr("仅在窗口不在前台时弹出“下载完成 / 下载失败”；前台只在应用内提示。下载记录不进入收件箱。", "Shows “Download complete / Download failed” only while the window is in the background; in the foreground it stays in-app. Downloads never enter the inbox."), off));
    const notes = node("ul", "notification-notes");
    for (const text of [
      tr("系统通知只显示“状态 · 项目 #短码 · 会话 #短码”，不包含回复、问题、命令、密码、文件名或路径。", "System notifications show only “status · project #code · conversation #code” — never replies, questions, commands, passwords, file names or paths."),
      tr("正在任一设备上查看的会话不弹系统通知（仍记入收件箱）；首次连接只建立基线，不补弹历史。", "A conversation open on any device produces no system notification (it still reaches the inbox). The first connection only records a baseline and never replays history."),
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
    if (bridge) {
      Promise.resolve(bridge.windowState()).then(state => { if (state) windowState = state; render(); }).catch(() => {});
      window.addEventListener("botsteam-notification-window", event => { if (event.detail) { windowState = { ...windowState, ...event.detail }; if (windowState.recent_input) sync.input(); sync.presenceTick(); } });
      window.addEventListener("botsteam-notification-open", event => {
        const detail = event.detail; if (!detail || detail.server_id !== sync.record?.server_id) return;
        const entry = sync.record.pending.find(item => item.id === detail.id) || sync.record.items.find(item => item.id === detail.id);
        if (entry) open(S.ACTION_KINDS.includes(entry.kind) ? entry : { ...entry });
        else o.notice(tr("此项已处理或已过期。", "This item was already handled or has expired."), true);
      });
      pushDownloadSetting();
    }
    document.addEventListener("visibilitychange", () => { sync.presenceTick(); if (document.visibilityState === "visible") sync.poll(); });
    window.addEventListener("focus", () => sync.presenceTick()); window.addEventListener("blur", () => sync.presenceTick());
    window.addEventListener("botsteam-language", () => render());
    setInterval(() => sync.presenceTick(), 1000);
    $("btn-sidebar-inbox")?.addEventListener("click", showInbox);
    $("btn-close-notifications")?.addEventListener("click", () => o.hideModal("notifications-modal"));
    $("btn-notifications-refresh")?.addEventListener("click", () => sync.poll());
    $("btn-notifications-read-all")?.addEventListener("click", event => markAll(event.currentTarget));
    sync.start();
    render();
    return sync;
  }

  // Sidebar Recent "needs you" rows reuse the inbox path: verify, open the chat, locate the card.
  async function openPending(id) {
    if (!o || !sync || typeof id !== "string" || !id) return false;
    if (!sync.record?.pending.some(item => item.id === id)) await sync.poll();
    const entry = sync.record?.pending.find(item => item.id === id);
    if (!entry) return false;
    await open(entry);
    return true;
  }

  window.BotsTeamNotifications = Object.freeze({ init, renderSettings: root => { if (o) renderSettings(root); }, words: WORDS, sync: () => sync, openPending });
})();
