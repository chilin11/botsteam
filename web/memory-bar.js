// "Memory this turn": one collapsible bar per reply / member run. Events carry only
// IDs and revisions; titles and states come from POST /api/memories/resolve, which
// re-checks permission on every call. Wording is "provided", never "adopted".
(function () {
  "use strict";
  const MAX_ITEMS = 128, BATCH = 64, SHOWN = 8, TTL = 30000, CACHE_LIMIT = 600;
  const STATES = new Set(["current", "changed", "archived", "restricted", "unavailable"]);
  // Highest disclosure wins when one reference is seen several ways; the role (handbook, core note,
  // reference) is kept separately. Old memory_recalled events without a representation were full text.
  const REPS = { full: 5, snippet: 4, card: 3, summary: 3, title: 2, ref_only: 1 };
  // Handbook limits when an older boundary event does not carry them; core-note limits always come from the event.
  const HANDBOOK = { budget: 2048, max: 8 };
  const positive = value => Number.isInteger(value) && value > 0 ? value : 0;
  const L = () => window.BotsTeamMemoryLabels;
  const pick = (english, zh, en) => english ? en : zh;
  const node = (tag, cls, text) => { const el = document.createElement(tag); if (cls) el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  const button = (cls, text) => { const el = node("button", cls, text); el.type = "button"; return el; };
  let ctx = { api: null, project: () => "", employeeName: () => "" };
  const cache = new Map(), inflight = new Map(), feedback = new Map(), mounted = new Set(); // mounted: expanded bars
  // resolveEpoch: bumped by reset(); a resolve reply from an older epoch never touches the cache or inflight.
  let version = 0, resolveEpoch = 0;

  const validRef = ref => ref && typeof ref.id === "string" && ref.id.trim() && ref.id.length <= 128 && Number.isInteger(ref.revision) && ref.revision > 0;
  const parse = raw => { try { return JSON.parse(raw); } catch { return null; } };
  function create() { return { kind: "memory", id: "memory", items: [], version: 0 }; }
  function upsert(entry, ref, flags) {
    if (!validRef(ref)) return false;
    let item = entry.items.find(row => row.id === ref.id && row.revision === ref.revision);
    if (!item) { if (entry.items.length >= MAX_ITEMS) return false; item = { id: ref.id, revision: ref.revision, representation: "" }; entry.items.push(item); }
    const before = JSON.stringify(item);
    for (const key of ["core", "employee", "reference", "recorded", "forgotten"]) if (flags[key]) item[key] = true;
    if (flags.representation && (REPS[flags.representation] || 0) > (REPS[item.representation] || 0)) item.representation = flags.representation;
    if (flags.overflow) { item.overflow = flags.overflow; if (flags.limits) item.limits = { ...flags.limits }; }
    if (flags.representation && item.overflow && (flags.core || flags.employee)) { delete item.overflow; delete item.limits; } // a later boundary did include it
    return JSON.stringify(item) !== before;
  }
  // Pure ingestion of one persisted event. Returns true when the bar changed.
  function collect(entry, type, payload) {
    const value = parse(payload);
    if (value === null || typeof value !== "object") return false;
    let changed = false;
    const each = (rows, flags) => { for (const ref of (Array.isArray(rows) ? rows : []).slice(0, MAX_ITEMS)) if (upsert(entry, ref, typeof flags === "function" ? flags(ref) : flags)) changed = true; };
    const rep = ref => REPS[ref?.representation] ? ref.representation : "";
    const reason = ref => ["byte_budget", "slot_limit"].includes(ref?.reason) ? ref.reason : "byte_budget";
    if (type === "memory_boundary") {
      const handbook = { budget: positive(value.budget_bytes) || HANDBOOK.budget, max: positive(value.max_items) || HANDBOOK.max }, personal = { budget: positive(value.employee_budget_bytes), max: positive(value.employee_max_items) };
      each(value.core, ref => ({ core: true, representation: rep(ref) }));
      each(value.employee_core, ref => ({ employee: true, representation: rep(ref) }));
      each(value.references, ref => ({ reference: true, representation: rep(ref) }));
      each(value.overflow, ref => ({ core: true, overflow: reason(ref), limits: handbook }));
      each(value.employee_overflow, ref => ({ employee: true, overflow: reason(ref), limits: personal }));
    } else if (type === "memory_recalled") {
      // Missing representation = legacy full text; an unknown new one (e.g. deferred) never claims more than a hint.
      const recalled = ref => typeof ref?.representation === "string" && ref.representation ? rep(ref) || "ref_only" : "full";
      each(Array.isArray(value) ? value : [value], ref => ({ reference: true, representation: recalled(ref) }));
    }
    else if (type === "memory_recorded") each([value], { recorded: true });
    else if (type === "memory_forgotten") each([value], { forgotten: true });
    else return false;
    if (changed) entry.version++;
    return changed;
  }
  // Several runs of one task become one turn-level bar.
  function merge(entries) {
    const out = create();
    for (const entry of entries) for (const item of entry.items) upsert(out, item, { ...item });
    out.version = entries.map(entry => entry.version).join(".");
    return out;
  }
  function counts(entry) {
    const c = { handbook: 0, employee: 0, references: 0, recorded: 0, forgotten: 0, overflow: 0 };
    for (const item of entry.items) {
      if (item.overflow && !item.representation) c.overflow++;
      else if (item.core) c.handbook++;
      else if (item.employee) c.employee++;
      else if (item.reference) c.references++;
      if (item.recorded) c.recorded++;
      if (item.forgotten) c.forgotten++;
    }
    return c;
  }
  function summary(entry, english) {
    const c = counts(entry), provided = [], parts = [];
    if (c.handbook) provided.push(`${L()?.text("handbook", english) || "Handbook"} ${c.handbook}`);
    if (c.employee) provided.push(`${L()?.text("employeeCore", english) || "Core notes"} ${c.employee}`);
    if (c.references) provided.push(`${pick(english, "参考", "references")} ${c.references}`);
    if (provided.length) parts.push(`${pick(english, "已提供", "Provided")} ${provided.join(pick(english, "、", ", "))}`);
    if (c.recorded) parts.push(`${pick(english, "新记住", "newly recorded")} ${c.recorded}`);
    if (c.forgotten) parts.push(`${pick(english, "已归档", "archived")} ${c.forgotten}`);
    if (c.overflow) parts.push(`${pick(english, "未能放入", "not included")} ${c.overflow}`);
    return `${pick(english, "本轮记忆", "Memory this turn")} · ${parts.join(" · ")}`;
  }

  // --- resolution: batched, deduplicated, short-lived cache; never infinite retries ---
  const keyOf = (project, task, ref) => JSON.stringify([project, task, ref.id, ref.revision]);
  function remember(key, value) { cache.delete(key); cache.set(key, { ...value, at: Date.now() }); while (cache.size > CACHE_LIMIT) cache.delete(cache.keys().next().value); }
  function sanitize(row) {
    const state = STATES.has(row?.state) ? row.state : "unavailable";
    if (state === "restricted" || state === "unavailable") return { state };
    const out = { state, title: typeof row.title === "string" ? row.title.slice(0, 512) : "" };
    for (const field of ["scope", "kind", "verification", "current_verification", "author_employee_id", "summary_source", "pin_tier"]) if (typeof row[field] === "string") out[field] = row[field].slice(0, 128);
    for (const field of ["summary", "effective_summary"]) if (typeof row[field] === "string") out[field] = row[field].slice(0, 512);
    if (Number.isInteger(row.current_revision)) out.current_revision = row.current_revision;
    // A cross-project core note in the with-conclusion tier is resolved without its title (conclusion only).
    const conclusion = String(out.effective_summary || out.summary || "").trim();
    if (!out.title && !(out.pin_tier === "summary" && conclusion)) return { state: "unavailable" };
    return out;
  }
  function lookup(project, task, ref) { const hit = cache.get(keyOf(project, task, ref)); return hit && (hit.error || Date.now() - hit.at <= TTL) ? hit : null; }
  function resolve(task, refs, done) {
    const project = ctx.project?.() || "", epoch = resolveEpoch;
    if (!ctx.api || !project || !task) return;
    const wanted = [];
    for (const ref of refs) {
      const key = keyOf(project, task, ref);
      if (lookup(project, task, ref) && !cache.get(key).error) continue;
      if (inflight.has(key)) { inflight.get(key).add(done); continue; }
      if (wanted.some(row => row.id === ref.id && row.revision === ref.revision)) continue;
      inflight.set(key, new Set([done])); wanted.push({ id: ref.id, revision: ref.revision });
    }
    for (let i = 0; i < wanted.length; i += BATCH) {
      const chunk = wanted.slice(i, i + BATCH), keys = chunk.map(ref => keyOf(project, task, ref));
      const finish = () => { if (epoch !== resolveEpoch) return; const waiting = new Set(); for (const key of keys) { for (const fn of inflight.get(key) || []) waiting.add(fn); inflight.delete(key); } version++; for (const fn of waiting) fn?.(); };
      Promise.resolve().then(() => ctx.api("/api/memories/resolve", { method: "POST", body: { project_id: project, task_id: task, refs: chunk } }))
        .then(async response => {
          const data = await response.json().catch(() => null);
          if (epoch !== resolveEpoch) return; // resolved under an older policy: drop it
          if (!response.ok || !Array.isArray(data?.items)) throw new Error(String(response.status));
          for (const ref of chunk) remember(keyOf(project, task, ref), { state: "unavailable" });
          for (const row of data.items) if (validRef(row)) remember(keyOf(project, task, row), sanitize(row));
        })
        .catch(() => { if (epoch === resolveEpoch) for (const key of keys) remember(key, { error: true }); })
        .finally(finish);
    }
  }

  // --- feedback: one request_id per (reference, type) until it is confirmed ---
  const requestID = () => (globalThis.crypto?.randomUUID?.() || `fb-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`);
  async function send(task, item, type, rerender) {
    const project = ctx.project?.() || "", key = keyOf(project, task, item), id = `${key}:${type}`;
    const state = feedback.get(id) || { request: requestID() };
    if (state.status === "sending" || state.status === "done" || !ctx.api || !project) return;
    state.status = "sending"; feedback.set(id, state); version++; rerender();
    try {
      const response = await ctx.api(`/api/memories/${encodeURIComponent(item.id)}/feedback`, { method: "POST", body: { project_id: project, task_id: task, revision: item.revision, type, request_id: state.request } });
      const data = await response.json().catch(() => ({}));
      if (response.ok) { Object.assign(state, { status: "done", applied: data.applied !== false, next: data.next_action, count: data.helpful_count }); }
      else if (response.status === 409) { Object.assign(state, { status: "conflict", reason: data.reason, current: data.current_revision }); cache.delete(key); }
      else if (response.status === 404) { Object.assign(state, { status: "gone" }); remember(key, { state: "unavailable" }); }
      else Object.assign(state, { status: "error", code: response.status });
    } catch { Object.assign(state, { status: "error", code: 0 }); }
    version++; rerender();
  }
  function feedbackMessage(state, type, english) {
    if (state.status === "sending") return pick(english, "正在提交…", "Sending…");
    if (state.status === "conflict") return state.reason === "inactive" ? pick(english, "这条记忆已归档，反馈未提交。", "This memory is archived; feedback was not sent.") : pick(english, `这条记忆已更新${state.current ? `为 r${state.current}` : ""}，反馈未提交；请先查看最新版本。`, `This memory changed${state.current ? ` to r${state.current}` : ""}; feedback was not sent. View the latest version first.`);
    if (state.status === "gone") return pick(english, "该参考已不可用，反馈未提交。", "This reference is no longer available; feedback was not sent.");
    if (state.status === "error") return pick(english, "反馈结果未确认，可以重试（不会重复计数）。", "Feedback was not confirmed. You can retry; it will not be counted twice.");
    if (!state.applied) return pick(english, "此前已记录过这条反馈，未重复计数。", "This feedback was already recorded; not counted again.");
    return {
      helpful: pick(english, `已记为有用${Number.isInteger(state.count) ? `（共 ${state.count} 次）` : ""}。`, `Marked useful${Number.isInteger(state.count) ? ` (${state.count} total)` : ""}.`),
      not_applicable: pick(english, "已记录：不适用于这里。原记忆不变。", "Noted as not applicable here. The memory itself is unchanged."),
      incorrect: pick(english, "已记录“这条错了”，记忆尚未修改。", "Reported as wrong. The memory has not been changed yet."),
      outdated: pick(english, "已记录“可能过时”，尚未归档。", "Reported as outdated. It has not been archived yet.")
    }[type] || "";
  }

  const open = (item, intent = "") => window.dispatchEvent(new CustomEvent("botsteam-open-memory", { detail: { id: item.id, revision: item.revision, ...(intent ? { intent } : {}) } }));
  function roleText(item, info, english) {
    const labels = L();
    if (item.overflow && !item.representation) return `${labels?.text(item.employee && !item.core ? "employeeCore" : "handbook", english)} · ${labels?.delivery("overflow", english, item.overflow, item.limits) || ""}`;
    const parts = [];
    // Without a title only the conclusion was provided: never claim “title + conclusion”.
    const shown = info && !info.title && item.representation === "summary" ? "card" : item.representation || "unknown";
    if (item.core) parts.push(`${labels?.text("handbook", english)} · ${labels?.delivery(shown, english)}`);
    else if (item.employee) parts.push(`${labels?.text("employeeCore", english)} · ${labels?.delivery(shown, english)}`);
    else if (item.reference) parts.push(labels?.delivery(shown, english));
    if (item.recorded) parts.push(labels?.text("recordedNow", english));
    if (item.forgotten) parts.push(labels?.text("forgottenNow", english));
    if (info?.state === "changed" && info.current_revision) parts.push(pick(english, `当时提供 r${item.revision}，现为 r${info.current_revision}`, `Provided r${item.revision}; now r${info.current_revision}`));
    if (info?.state === "archived") parts.push(pick(english, `当时提供 r${item.revision}，现已归档（不撤回已有历史）`, `Provided r${item.revision}; now archived (history is not withdrawn)`));
    return parts.filter(Boolean).join(" · ");
  }
  const FEEDBACK = [["helpful", "有用", "Useful"], ["not_applicable", "不适用于这里", "Not for this"], ["incorrect", "这条错了", "This is wrong"], ["outdated", "已过时", "Outdated"]];
  // Recorded feedback outcomes stay visible whatever the row became afterwards:
  // a 409 re-resolves to changed/archived, a 404 to unavailable.
  function feedbackStatus(item, task, english) {
    const key = keyOf(ctx.project?.() || "", task, item);
    let status = null;
    for (const [type] of FEEDBACK) {
      const state = feedback.get(`${key}:${type}`);
      if (!state) continue;
      status ||= node("p", "memory-bar-status"); status.setAttribute("role", "status");
      status.appendChild(node("span", "", feedbackMessage(state, type, english)));
      if (state.status === "done" && state.next === "correct") { const next = button("text-btn", pick(english, "去修正", "Correct it")); next.addEventListener("click", () => open(item, "correct")); status.appendChild(next); }
      if (state.status === "done" && state.next === "review_archive") { const next = button("text-btn", pick(english, "去审校归档", "Review for archiving")); next.addEventListener("click", () => open(item, "archive")); status.appendChild(next); }
    }
    return status;
  }
  function row(item, task, english, rerender) {
    const li = rowBody(item, task, english, rerender), status = feedbackStatus(item, task, english);
    if (status) li.appendChild(status);
    return li;
  }
  function rowBody(item, task, english, rerender) {
    const project = ctx.project?.() || "", info = lookup(project, task, item), li = node("li", "memory-bar-item");
    const title = node("div", "memory-bar-title"), meta = node("div", "memory-bar-meta");
    li.append(title, meta);
    if (!info || (info.error && inflight.has(keyOf(project, task, item)))) { title.appendChild(node("span", "memory-skeleton", pick(english, "正在读取标题…", "Loading title…"))); li.setAttribute("aria-busy", "true"); meta.textContent = roleText(item, null, english); return li; }
    if (info.error) {
      title.textContent = pick(english, "暂时无法读取这条记忆的标题。", "Could not load this memory's title.");
      const retry = button("text-btn", pick(english, "重试", "Retry"));
      retry.addEventListener("click", () => { cache.delete(keyOf(project, task, item)); version++; rerender(); });
      title.appendChild(retry); return li;
    }
    if (info.state === "restricted" || info.state === "unavailable") {
      li.classList.add(`is-${info.state}`); title.textContent = L()?.text(info.state, english) || ""; meta.textContent = info.state === "restricted" ? roleText(item, null, english) : ""; return li;
    }
    li.classList.toggle("is-archived", info.state === "archived");
    if (info.title) title.appendChild(node("span", "memory-bar-name", info.title));
    else { li.classList.add("is-conclusion-only"); title.appendChild(node("span", "memory-bar-name is-placeholder", L()?.text("conclusionOnly", english) || "")); }
    // One line with an ellipsis; the full conclusion goes into the title attribute (never markup).
    const summary = L()?.effectiveSummary?.(info);
    if (summary) {
      const line = node("div", `memory-bar-summary${summary.auto ? " is-auto" : ""}`); line.setAttribute("title", summary.text);
      line.appendChild(node("span", "memory-bar-summary-text", summary.text));
      if (summary.auto) line.appendChild(node("span", "memory-summary-source", L().text("autoSummary", english)));
      li.insertBefore(line, meta);
    }
    const badges = node("div", "memory-bar-badges"), memory = { ...info, scope: info.scope, verification: info.state === "archived" ? "stale" : info.verification };
    const author = info.author_employee_id ? ctx.employeeName?.(info.author_employee_id) || "" : "";
    for (const text of [L()?.scope(memory, english, info.scope === "employee" ? author : ""), ...(L()?.trust(memory, english) || []).map(b => b.text), L()?.kind(info.kind, english)]) if (text) badges.appendChild(node("span", "memory-badge", text));
    meta.textContent = roleText(item, info, english);
    li.append(badges);
    const actions = node("div", "memory-bar-actions"), view = button("text-btn", pick(english, "查看", "View"));
    view.addEventListener("click", () => open(item)); actions.appendChild(view);
    if (info.state === "current") {
      for (const [type, zh, en] of FEEDBACK) {
        const state = feedback.get(`${keyOf(project, task, item)}:${type}`);
        const action = button("text-btn", pick(english, zh, en));
        action.disabled = state?.status === "sending" || state?.status === "done" || state?.status === "conflict" || state?.status === "gone";
        action.addEventListener("click", () => send(task, item, type, rerender));
        actions.appendChild(action);
      }
    }
    li.appendChild(actions);
    return li;
  }
  // Handbook → core notes → references → newly recorded → archived → not included.
  const order = item => item.overflow && !item.representation ? 5 : item.core ? 0 : item.employee ? 1 : item.reference ? 2 : item.recorded ? 3 : 4;
  // options: english, taskID, onToggle(open). Open state lives on the container.
  function render(container, entry, options = {}) {
    const english = !!options.english, task = options.taskID || "", isOpen = !!container._open;
    container._memoryEntry = entry; container._memoryOptions = options;
    container._memoryUnmounted = false; // an explicit render by the owner (attach, activity) means it is live again
    if (isOpen && !container.hidden) mounted.add(container); else mounted.delete(container);
    if (mounted.size) schedulePrune(); // every render/expand/attach sweeps bars that left the page
    // Internal callbacks (late resolves, clicks) never revive a hidden, detached or unregistered bar.
    const rerender = () => { container._memoryStamp = ""; if (!retired(container)) render(container, container._memoryEntry, container._memoryOptions); };
    const stamp = JSON.stringify([entry.version, english, task, isOpen, !!container._showAll, isOpen ? version : 0, ctx.project?.() || ""]);
    if (container._memoryStamp === stamp) return;
    container._memoryStamp = stamp;
    container.classList?.add("memory-bar");
    const header = button("activity-heading memory-bar-heading");
    header.setAttribute("aria-expanded", String(isOpen));
    header.append(node("span", "memory-bar-mark", "📌"), node("strong", "", summary(entry, english)), node("span", "activity-chevron", isOpen ? "▾" : "▸"));
    header.title = pick(english, "已提供 ≠ 已采用：Bot 是否用到以它的回复为准", "Provided is not adopted: check the reply for actual use");
    header.addEventListener("click", () => { container._open = !container._open; options.onToggle?.(container._open); rerender(); });
    container.replaceChildren(header);
    if (!isOpen) return;
    const items = [...entry.items].sort((a, b) => order(a) - order(b)), shown = container._showAll ? items : items.slice(0, SHOWN);
    const project = ctx.project?.() || "", missing = shown.filter(item => !lookup(project, task, item));
    if (missing.length) resolve(task, missing, () => { if (container._open) rerender(); }); // collapsed meanwhile: nothing to redraw
    const list = node("ul", "memory-bar-list");
    for (const item of shown) list.appendChild(row(item, task, english, rerender));
    container.appendChild(list);
    if (items.length > SHOWN) {
      const more = button("text-btn memory-bar-more", container._showAll ? pick(english, "收起", "Show fewer") : pick(english, `显示其余 ${items.length - SHOWN} 条`, `Show ${items.length - SHOWN} more`));
      more.setAttribute("aria-expanded", String(!!container._showAll));
      more.addEventListener("click", () => { container._showAll = !container._showAll; rerender(); });
      container.appendChild(more);
    }
  }
  // Chat reply card: the bar sits below the reply, above the card's own actions.
  function attach(ref, entry, options = {}) {
    if (!ref?.card) return;
    if (!entry?.items?.length) { if (ref.memoryBar) { ref.memoryBar.hidden = true; unmount(ref.memoryBar); } return; }
    if (!ref.memoryBar) ref.memoryBar = node("div", "memory-bar chat-memory-bar");
    const anchor = [ref.recoveryActions, ref.actions].find(el => el?.parentElement === ref.card) || null;
    if (ref.memoryBar.parentElement !== ref.card) ref.card.insertBefore(ref.memoryBar, anchor);
    ref.memoryBar.hidden = false;
    render(ref.memoryBar, entry, options);
  }
  function configure(options) { ctx = { ...ctx, ...options }; }
  // mounted must not keep detached bars (and their closures) alive across conversation switches.
  // Pruning waits a microtask: outer renderers fill a new row before inserting it into the page.
  // isConnected === false (not falsy) so hosts without the property never lose live bars; in a
  // browser every element has the boolean, so this is !isConnected.
  const retired = container => container.isConnected === false || !!container.hidden || !!container._memoryUnmounted;
  const gone = container => retired(container) || !container._open || !container._memoryEntry;
  let pruneQueued = false;
  function prune() { pruneQueued = false; for (const container of [...mounted]) if (gone(container)) mounted.delete(container); }
  function schedulePrune() { if (!pruneQueued) { pruneQueued = true; Promise.resolve().then(prune); } }
  function unmount(container) { if (!container) return; mounted.delete(container); if (container._memoryEntry) container._memoryUnmounted = true; }
  const mountedCount = () => mounted.size; // diagnostics and tests
  // Policy or memory changes: forget titles and requests, then re-render every expanded bar at
  // once (old rows cleared, titles re-resolved) instead of waiting for an outer render.
  function reset() {
    resolveEpoch++; cache.clear(); inflight.clear(); feedback.clear(); version++;
    for (const container of [...mounted]) {
      if (gone(container)) { mounted.delete(container); continue; }
      container._memoryStamp = ""; render(container, container._memoryEntry, container._memoryOptions);
    }
  }
  const currentEpoch = () => resolveEpoch; // part of outer render signatures (activity.js)
  window.BotsTeamMemoryBar = Object.freeze({ create, collect, merge, counts, summary, render, attach, configure, reset, resolve, sanitize, epoch: currentEpoch, unmount, mountedCount });
})();
