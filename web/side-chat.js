// Read-only side chat ("旁问"): ask about this chat without touching its task. One
// temporary workbench tab per chat, kept in memory only. A question is posted exactly
// once; when its outcome is unclear this module only reads the state again. Nothing here
// is a task: it never feeds the send/stop buttons, recent status, notifications or usage.
//
// app.js wiring: const sideChat = BotsTeamSideChat.create({
//   api: apiFetch, language: () => "zh" | "en", notice: (text, error) => void,
//   scope: () => ({key: draftKey(), ...BotsTeamSideChat.target(…), name, folder}) | null,   // folder:false = no working folder
//   blocked: () => reason | code | "",  // optional, known locally: Loop, ACP, workspace switching
//   workbench: () => Workbench, input: () => textarea, markdown: () => markdownOptions() })
// Call sync() after a chat or project switch (cheap otherwise), localize() after a language
// change and forget(key, prefix) when a chat or project is deleted. Entries:
//   selection bar  sideChat: snapshot => sideChat.ask(snapshot), sideChatBlocked: () => sideChat.blocked()
//   send menu      sideChat.openFromComposer()
//   ⌘K             ...sideChat.commands()
//
// Server contract (internal/api/side_chat.go, internal/engine/side_chat.go):
//   POST /api/side-chat {request_id, project_id, channel, conversation_id?, assigned_employee_id, mode, question, quote?,
//     previous: [{question, answer}], workspace_expectation?: {mode, binding_id, generation, selection_revision}}
//     Before the first event a refusal is JSON {code, error: code}: 400 invalid_side_chat, 403 acp_/engine_/loop_unsupported,
//     409 scope_changed, side_chat_busy, duplicate_request, stopped, cleanup_unknown, 429 capacity, 503 ssh_disconnected,
//     timeout, runtime_unavailable. Otherwise text/event-stream, one JSON object per event and a comment every 5 s:
//   meta {as_of, running, history_disabled, files, total_turns, omitted_turns, truncated_turns[, lease_seconds]}
//     files:false = no folder, or the Bot may not read it. lease_seconds (remote only): the answer ends unless status
//     is read for this exact request within that time.
//   delta {text}   done {state, answer, usage}   stopped {state, usage}   error {state: error|unknown, code, usage}
//   GET /api/side-chat/status?project_id&channel&conversation_id&assigned_employee_id[&request_id]
//     {available, code?, mode?, busy, files, request?: {state: running|done|stopped|error|unknown, code?, usage}}
//   POST /api/side-chat/cancel {request_id, project_id, channel, conversation_id?, assigned_employee_id} → {accepted}
//   usage {known, tokens?: {input, output, cache_read, cache_write, total}}
(function () {
  "use strict";
  const { node: el, pick } = window.BotsTeamDom;
  const MAX_PAIRS = 5, MAX_PREVIOUS = 4, QUESTION_BYTES = 8 * 1024, ANSWER_BYTES = 96 * 1024, BODY_BYTES = 120 * 1024;
  const SILENT_MS = 30000, STOP_MS = 10000, READ_MS = 10000, RENEW_MS = 10000, FRESH_MS = 15000, PAINT_MS = 50, RECHECK_MS = [0, 1000, 3000, 6000];
  const REASONS = {
    acp_unsupported: ["当前引擎无法保证只读，不能旁问", "This engine cannot guarantee read-only access, so side chat is unavailable"],
    engine_unsupported: ["当前引擎无法保证只读，不能旁问", "This engine cannot guarantee read-only access, so side chat is unavailable"],
    loop_unsupported: ["Loop 会话暂不支持旁问", "Side chat is not available in Loop chats"],
    ssh_disconnected: ["SSH 连接已断开，请先重连", "SSH is disconnected; reconnect first"],
    conversation_required: ["先在这个对话里发送一条消息，再旁问", "Send a message in this chat before asking on the side"],
    loading: ["正在读取这个对话，请稍后再试", "This chat is still loading; try again shortly"],
    scope_changed: ["对话、Bot 或工作区已变化，请确认后再问", "The chat, Bot or workspace changed; check it before asking"],
    invalid_side_chat: ["问题或引用不符合要求", "The question or quote was not accepted"],
    duplicate_request: ["这次提问已经提交过", "This question was already submitted"],
    cleanup_unknown: ["未确认这次旁问已完全结束，重启 BotsTeam 后才能在这个对话里再旁问", "This side question was not confirmed to have ended; restart BotsTeam before asking on the side in this chat again"],
    stopped: ["已停止", "Stopped"],
    side_chat_busy: ["这个对话已有一个旁问正在回答", "This chat already has a side question being answered"],
    capacity: ["当前没有空闲的执行位，请稍后再问", "No run slot is free right now; ask again later"],
    runtime_unavailable: ["聊天引擎暂不可用", "The chat engine is unavailable"],
    timeout: ["回答超时", "The answer timed out"]
  };
  const bytes = value => new TextEncoder().encode(value).length;
  const wait = ms => new Promise(resolve => setTimeout(resolve, ms));
  function requestID() { return "side_" + Array.from(globalThis.crypto.getRandomValues(new Uint8Array(16)), value => value.toString(16).padStart(2, "0")).join(""); }
  const identity = scope => ({project_id: scope.project_id, channel: scope.channel, ...(scope.conversation_id ? {conversation_id: scope.conversation_id} : {}), assigned_employee_id: scope.assigned_employee_id});

  // Who answers is the server's rule: a direct chat's own Bot, a fork's own Bot, otherwise the Bot of the newest root
  // turn, or the project default before the first one. latest: that root turn; conversation: the chat's list record.
  // A Bot that cannot be told yet is left empty, never guessed. Only a team chat is asked as leader: a fork never
  // is, even of the coordinator's own chat. latest.mode decides only without a record, because an ordinary chat
  // whose newest turn went straight to the coordinator is still a team chat to the server.
  // execution: the chat's last read workspace status; managed: its separate-workspace expectation.
  function target({project, bot, conversationID, latest, conversation, directoryless, execution, managed}) {
    if (!project) return null;
    if (bot) return {project_id: project.id, channel: "direct", conversation_id: "", assigned_employee_id: bot, mode: "direct"};
    const chat = conversation?.id === conversationID ? conversation : null, forked = chat ? !!chat.forked : latest?.mode === "direct";
    const owner = (chat?.forked ? chat.fork_employee_id : latest?.assigned_employee_id || (chat?.turn_count !== 0 ? "" : project.mode === "leader" ? project.leader_employee_id : project.default_employee_id)) || "";
    // Back in the shared folder after a separate workspace, the selection still has a revision the server compares.
    const shared = execution?.mode === "shared" && Number(execution.selection_revision) > 0 ? {mode: "shared", binding_id: "", generation: 0, selection_revision: Number(execution.selection_revision)} : undefined;
    return {project_id: project.id, channel: "project", conversation_id: conversationID || "", assigned_employee_id: owner,
      mode: owner && !directoryless && !forked && owner === project.leader_employee_id ? "leader" : "direct", workspace_expectation: managed || shared};
  }

  // Reads one event stream. onEvent returns true at the final event; anything cut off
  // before that is not an answer. Resolves to whether the final event arrived.
  async function readEvents(body, onEvent, onBytes) {
    const reader = body.getReader(), decoder = new TextDecoder(); let buffer = "";
    try {
      for (;;) {
        const { value, done } = await reader.read();
        if (done) return false;
        onBytes?.(); buffer += decoder.decode(value, {stream: true});
        for (let match; (match = /\r?\n\r?\n/.exec(buffer));) {
          const frame = buffer.slice(0, match.index); buffer = buffer.slice(match.index + match[0].length);
          let name = ""; const data = [];
          for (const line of frame.split(/\r?\n/)) {
            if (line.startsWith("event:")) name = line.slice(6).trim();
            else if (line.startsWith("data:")) data.push(line.slice(5).replace(/^ /, ""));
          }
          if (data.length && onEvent(name, JSON.parse(data.join("\n")))) return true;
        }
      }
    } finally { reader.cancel().catch(() => {}); }
  }

  class SideChat {
    constructor(options) {
      this.o = options; this.sessions = new Map(); this.drafts = new Map(); this.facts = new Map(); this.releasing = new Map(); this.shown = null;
      window.addEventListener?.("pagehide", () => this.dispose());
    }
    english() { return this.o.language?.() === "en"; }
    text(zh, en) { return pick(this.english(), zh, en); }
    reason(data, fallback) { const known = REASONS[data?.code]; return known ? this.text(...known) : String(data?.reason || data?.error || "").trim() || fallback; }
    current() { const scope = this.o.scope?.(); return scope?.key && scope.project_id ? scope : null; }
    local(scope) {
      if (!scope) return this.text("请先打开一个对话", "Open a chat first");
      if (scope.channel === "project" && !scope.conversation_id) return this.text(...REASONS.conversation_required);
      if (!scope.assigned_employee_id) return this.text(...REASONS.loading);
      const blocked = this.o.blocked?.() || ""; return REASONS[blocked] ? this.text(...REASONS[blocked]) : blocked;
    }
    // Why the entry is disabled, or "". The server's answer is reused briefly and refreshed behind.
    blocked() {
      const scope = this.current(), local = this.local(scope); if (local) return local;
      const fact = this.facts.get(scope.key);
      if (!fact || Date.now() - fact.at > FRESH_MS) this.refresh(scope).catch(() => {});
      return fact?.available === false ? fact.reason : "";
    }
    async status(scope, id) {
      const query = new URLSearchParams(identity(scope)); if (id) query.set("request_id", id);
      const abort = new AbortController(), timer = setTimeout(() => abort.abort(), READ_MS);
      try {
        const response = await this.o.api(`/api/side-chat/status?${query}`, {signal: abort.signal}), data = await response.json();
        if (!response.ok) throw new Error(data?.error || `HTTP ${response.status}`);
        this.facts.set(scope.key, {at: Date.now(), available: data.available !== false, files: data.files, bot: scope.assigned_employee_id, mode: data.mode,
          reason: data.available === false ? this.reason(data, this.text("当前对话不能旁问", "Side chat is unavailable in this chat")) : ""});
        return data;
      } finally { clearTimeout(timer); }
    }
    refresh(scope) {
      if (this.reading?.key !== scope.key) { const reading = this.reading = {key: scope.key}; reading.promise = this.status(scope).finally(() => { if (this.reading === reading) this.reading = null; }); }
      return this.reading.promise;
    }
    async check(session) {
      if (session.checking) return;
      session.checking = true; this.paint(session);
      try { await this.refresh(session.scope); session.unread = false; } catch { session.unread = true; }
      session.checking = false; this.paint(session);
    }

    // --- entries ---
    open({text = "", quote = null} = {}) {
      const scope = this.current(), local = this.local(scope);
      if (local) { this.o.notice?.(local, true); return false; }
      let session = this.sessions.get(scope.key);
      if (!session) {
        session = {key: scope.key, scope, pairs: [], quote: null, problem: "", closed: false, selected: true, unread: false, checking: false};
        this.sessions.set(scope.key, session); this.build(session);
        const draft = this.drafts.get(scope.key); this.drafts.delete(scope.key);
        if (draft) { session.input.value = draft.text; session.quote = draft.quote; }
      }
      session.scope = scope;
      if (text) session.input.value = [session.input.value, text].filter(Boolean).join("\n");
      if (quote) session.quote = quote;
      const bench = this.o.workbench(), shown = this.shown === session; session.selected = true; this.sync(); bench.open(); if (shown) bench.select("side");
      this.paint(session); this.focus(session);
      if (!this.busy(session)) this.check(session);
      return true;
    }
    // The selection bar and ⌘K: the passage goes along as a quote; the user still writes the question.
    ask(snapshot) { return this.open({quote: {text: snapshot.excerpt, name: snapshot.name || "", turn: snapshot.turn || 0}}); }
    // The send menu: moves the composer text here. Attachments and the chosen send mode stay as they are.
    openFromComposer() {
      const input = this.o.input(), text = input?.value || "";
      if (!this.open({text})) return false;
      if (text) this.setComposer("");
      return true;
    }
    commands() {
      return [{id: "side-chat", zh: "旁问当前会话", en: "Side chat about this conversation", aliases: "side chat ask read-only pangwen 旁问 只读", available: () => !this.blocked(), run: () => this.open()}];
    }
    setComposer(value) { const input = this.o.input(); input.value = value; input.dispatchEvent(new Event("input", {bubbles: true})); }

    // --- visibility: another chat hides the tab, the answer goes on ---
    sync() {
      const key = this.current()?.key || "", bench = this.o.workbench?.();
      if (this.shown && this.shown.key !== key) { this.shown.selected = bench.setSidePane(null); this.shown = null; }
      const session = this.sessions.get(key); if (!session || !bench) return;
      if (this.shown !== session) { this.shown = session; bench.setSidePane(session.root, session.selected); this.paint(session); this.follow(session, true); }
      else if (session.local !== this.local(this.current())) this.paint(session);
    }
    localize() { for (const session of this.sessions.values()) this.paint(session, true); }

    // --- one question ---
    busy(session) { const last = session.pairs.at(-1); return !!last && (!!last.run || last.state === "unknown" && !last.checked); }
    barred(session) { const last = session.pairs.at(-1); if (last?.code === "cleanup_unknown") return this.text(...REASONS.cleanup_unknown); return this.shown === session ? session.local || (this.facts.get(session.key)?.available === false ? this.facts.get(session.key).reason : "") : ""; }
    submit(session) {
      const question = session.input.value.trim(); session.problem = "";
      if (!question || this.busy(session) || session.pairs.length >= MAX_PAIRS) return false;
      if (bytes(question) > QUESTION_BYTES) { session.problem = this.text("问题太长，请缩短到 8 KB 以内。", "The question is too long; keep it under 8 KB."); this.paint(session); return false; }
      const quote = session.quote;
      if (!this.send(session, question, quote)) return false;
      session.input.value = ""; session.quote = null; this.paint(session); return true;
    }
    retry(session) {
      const last = session.pairs.at(-1); if (!last || this.busy(session)) return;
      session.pairs.pop();
      if (!this.send(session, last.question, last.quote)) { session.pairs.push(last); this.paint(session); }
    }
    // The server's own answer for this Bot while it is fresh, else what the page derived.
    mode(scope) { const fact = this.facts.get(scope.key); return fact?.mode && fact.bot === scope.assigned_employee_id && Date.now() - fact.at <= FRESH_MS ? fact.mode : scope.mode; }
    send(session, question, quote) {
      const scope = this.current();
      session.local = this.local(scope);
      if (session.closed || scope?.key !== session.key || this.barred(session)) { this.paint(session); return false; }
      session.scope = scope;
      const body = {request_id: requestID(), ...identity(scope), mode: this.mode(scope), question, ...(quote ? {quote: quote.text} : {}), previous: [], ...(scope.workspace_expectation ? {workspace_expectation: scope.workspace_expectation} : {})};
      // Only finished answers are context. Oldest ones are left out first, and the panel says so.
      const done = session.pairs.filter(pair => pair.state === "done" && pair.answer.trim()), previous = done.slice(-MAX_PREVIOUS).map(pair => ({question: this.withQuote(pair), answer: pair.answer}));
      previous.splice(0, previous.findLastIndex(pair => bytes(pair.answer) > ANSWER_BYTES) + 1);
      while (previous.length && bytes(JSON.stringify({...body, previous})) > BODY_BYTES) previous.shift();
      body.previous = previous;
      const run = {id: body.request_id, scope, abort: new AbortController(), timer: null, lease: null, stopping: false};
      const pair = {run, id: run.id, scope, question, quote, answer: "", state: "asking", meta: null, usage: null, detail: "", skipped: done.length - previous.length};
      session.pairs.push(pair); this.paint(session); this.follow(session, true);
      this.post(session, pair, run, body);
      return true;
    }
    withQuote(pair) { const text = pair.quote ? `${pair.quote.text.split("\n").map(line => `> ${line}`).join("\n")}\n\n${pair.question}` : pair.question; return bytes(text) > QUESTION_BYTES ? pair.question : text; }
    live(session, pair, run) { return !session.closed && pair.run === run; }
    async post(session, pair, run, body) {
      const alive = () => { clearTimeout(run.timer); run.timer = setTimeout(() => this.reconcile(session, pair), SILENT_MS); };
      const current = () => this.live(session, pair, run);
      try {
        await this.releasing.get(session.key); // a side chat just closed here must let go first
        if (!current()) return;
        if (run.stopping) { this.settle(session, pair, "stopped"); return; } // never posted
        alive();
        const response = await this.o.api("/api/side-chat", {method: "POST", headers: {Accept: "text/event-stream"}, body, signal: run.abort.signal});
        if (!current()) return;
        if (!response.ok) {
          const data = await response.json().catch(() => null);
          if (!current()) return;
          // A refusal with a reason was not started. A conflict or a gateway error does not say.
          if (response.status !== 409 && response.status !== 408 && (response.status < 500 || response.status === 503 && data?.error)) this.settle(session, pair, "error", {detail: this.reason(data, `HTTP ${response.status}`)});
          else this.reconcile(session, pair, this.reason(data, ""));
          return;
        }
        const finished = await readEvents(response.body, (name, data) => current() ? this.event(session, pair, name, data) : true, () => { if (current() && !run.stopping) alive(); });
        if (!finished && current()) this.reconcile(session, pair);
      } catch { if (current()) this.reconcile(session, pair); }
    }
    event(session, pair, name, data) {
      if (name === "meta") { pair.meta = data; if (data.lease_seconds > 0) this.renew(session, pair, pair.run); this.paint(session); return false; }
      if (name === "delta") { if (data.text) { pair.answer += data.text; pair.state = "answering"; this.paintSoon(session); } return false; }
      if (name === "done") { this.settle(session, pair, "done", {answer: typeof data.answer === "string" ? data.answer : pair.answer, usage: data.usage}); return true; }
      if (name === "stopped") { this.settle(session, pair, "stopped", {usage: data.usage}); return true; }
      if (name === "error") { this.fail(session, pair, data); return true; }
      return false;
    }
    fail(session, pair, data) { this.settle(session, pair, "error", {code: data.code, detail: this.reason(data, this.text("原因未知", "unknown reason")), usage: data.usage}); }
    // Behind a proxy the server cannot see this page leave, so it ends a remote answer nobody reads the state of.
    renew(session, pair, run) {
      clearTimeout(run.lease); if (run.stopping) return;
      run.lease = setTimeout(() => { if (!this.live(session, pair, run)) return; this.renew(session, pair, run); this.status(pair.scope, pair.id).catch(() => {}); }, RENEW_MS);
    }
    settle(session, pair, state, extra = {}) { this.release(pair); Object.assign(pair, {state, probe: null, detail: ""}, extra); this.paint(session); this.follow(session); }
    release(pair) { if (!pair.run) return; clearTimeout(pair.run.timer); clearTimeout(pair.run.lease); pair.run = null; }

    // The outcome is unclear: drop the connection and only read. The question is never sent again by itself.
    async reconcile(session, pair, detail = pair.detail) {
      pair.run?.abort.abort(); this.release(pair);
      const probe = pair.probe = {}; Object.assign(pair, {state: "unknown", checked: false, detail}); this.paint(session);
      const current = () => !session.closed && pair.probe === probe;
      for (const delay of RECHECK_MS) {
        if (delay) await wait(delay);
        if (!current()) return;
        let data; try { data = await this.status(pair.scope, pair.id); } catch { continue; }
        if (!current()) return;
        const request = data.request, usage = request?.usage;
        if (request?.state === "done") { this.settle(session, pair, "lost", {usage}); return; }
        if (request?.state === "stopped") { this.settle(session, pair, "stopped", {usage}); return; }
        if (request?.state === "error" || request?.state === "unknown") { this.fail(session, pair, request); return; }
        if (!data.busy && request?.state !== "running") { pair.probe = null; pair.checked = true; this.paint(session); return; }
      }
      pair.probe = null; this.paint(session);
    }
    cancel(pair) { return this.o.api("/api/side-chat/cancel", {method: "POST", keepalive: true, body: {request_id: pair.id, ...identity(pair.scope)}}); }
    async stop(session) {
      const pair = session.pairs.at(-1), run = pair?.run; if (!run || run.stopping) return;
      run.stopping = true; clearTimeout(run.timer); clearTimeout(run.lease); run.timer = setTimeout(() => this.reconcile(session, pair), STOP_MS); this.paint(session);
      let ok = false; try { ok = (await this.cancel(pair)).ok; } catch { /* read the state below */ }
      if (!ok && this.live(session, pair, run)) this.reconcile(session, pair);
    }

    // --- closing ---
    // Stops the answer and forgets it. The connection is dropped even if the cancel cannot be delivered.
    end(session) {
      const pair = session.pairs.at(-1), active = pair && this.busy(session);
      session.closed = true; this.sessions.delete(session.key); clearTimeout(session.painting);
      if (!active) return;
      const cancelled = Promise.race([this.cancel(pair).catch(() => {}), wait(READ_MS)]);
      pair.run?.abort.abort(); this.release(pair); pair.probe = null;
      const held = cancelled.finally(() => { if (this.releasing.get(session.key) === held) this.releasing.delete(session.key); });
      this.releasing.set(session.key, held);
    }
    close(session) {
      const text = session.input.value, composer = this.o.input?.(), here = this.shown === session, focused = session.root.contains(document.activeElement);
      this.end(session);
      if (here) { this.shown = null; this.o.workbench().setSidePane(null); }
      if (text.trim()) {
        if (here && composer && !composer.value && !composer.disabled && !composer.readOnly) this.setComposer(text);
        else this.drafts.set(session.key, {text, quote: session.quote});
      }
      if (here && focused) { this.uncover(); composer?.focus({preventScroll: true}); }
    }
    // A narrow window shows the workbench over the composer.
    uncover() { const layout = this.o.workbench().options?.layout; if (layout?.overlay) layout.setOpen(false); }
    forget(key, prefix = false) {
      const match = id => prefix ? id.startsWith(key) : id === key;
      for (const session of [...this.sessions.values()]) if (match(session.key)) { this.end(session); if (this.shown === session) { this.shown = null; this.o.workbench().setSidePane(null); } }
      for (const map of [this.drafts, this.facts]) for (const id of [...map.keys()]) if (match(id)) map.delete(id);
    }
    dispose() { this.forget("", true); }
    restart(session) { session.pairs = []; session.problem = ""; this.paint(session); this.focus(session); this.check(session); }

    // --- view ---
    focus(session) { const target = session.composer.hidden ? session.fresh : session.input; target.focus({preventScroll: true}); }
    build(session) {
      const root = session.root = el("section", "side-chat"), head = el("header", "side-chat-head");
      const button = (cls, action) => { const item = el("button", cls); item.type = "button"; item.addEventListener("click", action); return item; };
      session.title = el("h3", "side-chat-title"); session.closeButton = button("icon-btn side-chat-close", () => this.close(session)); session.closeButton.textContent = "×";
      head.append(session.title, session.closeButton);
      session.basis = el("p", "side-chat-basis"); session.note = el("p", "side-chat-note");
      session.log = el("div", "side-chat-log"); session.log.tabIndex = 0; session.log.setAttribute("role", "region");
      session.live = el("p", "sr-only"); session.live.setAttribute("role", "status");
      session.problemLine = el("p", "side-chat-problem"); session.recheck = button("text-btn", () => this.check(session));
      session.composer = el("form", "side-chat-composer");
      session.quoteBox = el("div", "side-chat-quote"); session.quoteLabel = el("strong", ""); session.quoteText = el("p", "");
      session.unquote = button("icon-btn", () => { session.quote = null; this.paint(session); this.focus(session); }); session.unquote.textContent = "×";
      const passage = el("div", "side-chat-quote-text"); passage.append(session.quoteLabel, session.quoteText); session.quoteBox.append(passage, session.unquote);
      session.input = el("textarea", "grok-textarea side-chat-input"); session.input.rows = 2;
      session.input.addEventListener("input", () => this.paint(session));
      session.input.addEventListener("keydown", event => { if (event.key === "Enter" && !event.shiftKey && !event.isComposing && event.keyCode !== 229) { event.preventDefault(); this.submit(session); } });
      session.send = el("button", "grok-btn grok-btn-primary"); session.send.type = "submit"; session.stop = button("grok-btn grok-btn-subtle", () => { this.stop(session); session.input.focus({preventScroll: true}); });
      const row = el("div", "side-chat-row"); row.append(session.input, session.send, session.stop);
      session.composer.append(session.quoteBox, row); session.composer.addEventListener("submit", event => { event.preventDefault(); this.submit(session); });
      session.fresh = button("grok-btn grok-btn-subtle side-chat-fresh", () => this.restart(session));
      root.append(head, session.basis, session.note, session.log, session.live, session.problemLine, session.recheck, session.composer, session.fresh);
    }
    paintSoon(session) { session.painting ||= setTimeout(() => this.paint(session), PAINT_MS); }
    paint(session, relabel = false) {
      if (session.closed) return;
      clearTimeout(session.painting); session.painting = null;
      if (this.shown === session) { session.local = this.local(this.current()); session.markdown = this.o.markdown?.() || {}; }
      const t = (zh, en) => this.text(zh, en), set = (target, text) => { if (target.textContent !== text) target.textContent = text; };
      const name = (target, text) => { if (target.title !== text) { target.title = text; target.setAttribute("aria-label", text); } };
      const last = session.pairs.at(-1), meta = last?.run ? last.meta : session.pairs.findLast(pair => pair.meta)?.meta, busy = this.busy(session), barred = this.barred(session), full = session.pairs.length >= MAX_PAIRS && !busy;
      set(session.title, t("旁问 · 只读", "Side chat · read-only")); name(session.closeButton, t("关闭旁问", "Close side chat"));
      session.log.setAttribute("aria-label", t("旁问问答", "Side chat answers"));
      set(session.basis, this.basis(meta, last?.skipped || 0));
      const files = meta ? meta.files : this.facts.get(session.key)?.files;
      session.note.hidden = files !== false; set(session.note, session.scope.folder === false ? t("没有工作目录，仅根据对话回答", "No working folder; answers use the chat only") : t("当前权限不能读取文件，仅根据对话回答", "File reading is not allowed here; answers use the chat only"));
      const stick = session.log.scrollHeight - session.log.scrollTop - session.log.clientHeight < 40;
      const rows = session.pairs.map(pair => this.paintPair(session, pair, pair === last, relabel));
      if (rows.length !== session.log.children.length || rows.some((item, index) => session.log.children[index] !== item)) session.log.replaceChildren(...rows);
      if (stick && busy) this.follow(session, true);
      set(session.live, last?.state === "done" ? t("回答完成", "Answer complete") : last ? this.stateText(last) : "");
      const problem = barred || session.problem || (session.unread ? t("暂时无法确认能否旁问，提问时会再核对。", "Availability is unconfirmed; it is checked again when you ask.") : "");
      session.problemLine.hidden = !problem; set(session.problemLine, problem);
      session.recheck.hidden = !barred && !session.unread; session.recheck.disabled = !!session.checking; set(session.recheck, session.checking ? t("正在检查…", "Checking…") : t("重新检查", "Check again"));
      session.composer.hidden = full; session.fresh.hidden = !full; set(session.fresh, t("开始新的旁问", "Start a new side chat"));
      session.quoteBox.hidden = !session.quote;
      if (session.quote) { set(session.quoteLabel, this.quoteName(session.quote)); set(session.quoteText, session.quote.text); }
      name(session.unquote, t("移除引用", "Remove quote"));
      session.input.placeholder = t("只提问，不会改文件或影响当前任务", "Ask only; no file changes and no effect on the current task"); session.input.setAttribute("aria-label", t("旁问内容", "Side question"));
      set(session.send, t("提问", "Ask")); session.send.hidden = !!last?.run; session.send.disabled = busy || !!barred || !session.input.value.trim();
      set(session.stop, last?.run?.stopping ? t("正在停止…", "Stopping…") : t("停止", "Stop")); session.stop.hidden = !last?.run; session.stop.disabled = !!last?.run?.stopping;
      if (session.input.scrollHeight) window.BotsTeamChatState?.resizeInput(session.input);
    }
    // Always the moment of the question, even after the main turn has ended.
    basis(meta, skipped) {
      const t = (zh, en) => this.text(zh, en), at = new Date(meta?.as_of || NaN), clock = Number.isNaN(at.getTime()) ? "" : at.toLocaleTimeString(this.english() ? "en-GB" : "zh-CN", {hour: "2-digit", minute: "2-digit", hour12: false});
      const parts = [clock ? t(`依据截至 ${clock} 的对话`, `Based on the chat up to ${clock}`) : t("依据提问时的对话", "Based on the chat when you ask")];
      if (meta?.running) parts.push(t("当前轮仍在进行", "current turn still running"));
      if (meta?.omitted_turns > 0 && !meta.history_disabled) parts.push(t(`较早 ${meta.omitted_turns} 轮未带入`, `${meta.omitted_turns} earlier turn${meta.omitted_turns === 1 ? "" : "s"} left out`));
      if (meta?.truncated_turns > 0) parts.push(t(`${meta.truncated_turns} 轮内容过长已截短`, `${meta.truncated_turns} long turn${meta.truncated_turns === 1 ? "" : "s"} shortened`));
      if (meta?.history_disabled) parts.push(t("历史已关闭，未带入", "history is off and was left out"));
      if (skipped > 0) parts.push(t(`较早 ${skipped} 组旁问未带入`, `${skipped} earlier side question${skipped === 1 ? "" : "s"} left out`));
      return parts.join(" · ");
    }
    quoteName(quote) { return [this.text("引用", "Quote"), quote.turn > 0 ? this.text(`第 ${quote.turn} 轮`, `turn ${quote.turn}`) : "", quote.name].filter(Boolean).join(" · "); }
    stateText(pair) {
      const t = (zh, en) => this.text(zh, en);
      if (pair.run?.stopping) return t("正在停止…", "Stopping…");
      switch (pair.state) {
        case "asking": return t("正在查看对话…", "Reading the chat…");
        case "answering": return t("回答中…", "Answering…");
        case "stopped": return t("已停止 · 回答不完整", "Stopped · incomplete answer");
        case "error": return t(`没有完成：${pair.detail}`, `Not completed: ${pair.detail}`);
        case "lost": return t("已回答完，但连接中断，内容没有完整收到", "Answered, but the connection dropped before it all arrived");
        case "unknown": {
          const what = pair.meta || pair.answer ? t("连接中断，未确认是否完成，未自动重发", "Connection lost; completion unconfirmed; not sent again") : t("未确认是否已开始，未自动重发", "Start unconfirmed; not sent again");
          const next = pair.probe ? t("正在重新读取状态…", "Reading the state again…") : pair.checked ? t("现在可以重新提问", "You can ask again now") : t("请重新读取状态后再提问", "Read the state again before asking");
          return [what, pair.detail, next].filter(Boolean).join(" · ");
        }
        default: return "";
      }
    }
    usageText(usage) {
      if (!usage) return "";
      if (!usage.known || !usage.tokens) return this.text("本次用量未知", "Usage unknown");
      const { total, input, output } = usage.tokens, n = value => Number(value || 0).toLocaleString("en-US");
      return this.text(`本次用量 ${n(total)} tokens（输入 ${n(input)} · 输出 ${n(output)}）`, `This answer: ${n(total)} tokens (in ${n(input)} · out ${n(output)})`);
    }
    paintPair(session, pair, last, relabel) {
      const t = (zh, en) => this.text(zh, en), button = (action, cls = "text-btn") => { const item = el("button", cls); item.type = "button"; item.addEventListener("click", () => action(item)); return item; };
      let view = pair.view;
      if (!view) {
        view = pair.view = {root: el("article", "side-chat-pair"), question: el("div", "side-chat-question"), body: el("div", "side-chat-answer message-markdown"), state: el("p", "side-chat-state"), actions: el("div", "side-chat-actions"), usage: el("small", "side-chat-usage")};
        if (pair.quote) { const quote = view.quote = el("div", "side-chat-quote-text"); view.quoteLabel = el("strong", ""); quote.append(view.quoteLabel, el("p", "", pair.quote.text)); view.question.append(quote); }
        view.question.append(el("p", "side-chat-question-text", pair.question));
        view.copy = button(item => this.copy(pair, item)); view.cite = button(() => this.cite(pair)); view.again = button(() => this.retry(session)); view.probe = button(() => this.reconcile(session, pair));
        view.actions.append(view.copy, view.cite, view.again, view.probe, view.usage); view.root.append(view.question, view.body, view.state, view.actions);
      }
      if (pair.quote) view.quoteLabel.textContent = this.quoteName(pair.quote);
      view.body.hidden = !pair.answer;
      if (pair.answer && (relabel || view.answer !== pair.answer)) {
        view.answer = pair.answer; const options = {...session.markdown, english: this.english()};
        if (window.BotsTeamMessages?.render) window.BotsTeamMessages.render(view.body, pair.answer, options); else view.body.textContent = pair.answer;
        window.BotsTeamMessageSelection?.mark(view.body, {kind: "side", messageID: pair.id, employeeID: pair.scope.assigned_employee_id, name: pair.scope.name});
      }
      const state = this.stateText(pair); view.state.hidden = !state; if (view.state.textContent !== state) view.state.textContent = state;
      view.state.dataset.tone = ["error", "unknown", "lost"].includes(pair.state) ? "attention" : "";
      const settled = !pair.run && !!pair.answer, retry = last && !pair.run && (["error", "lost", "stopped"].includes(pair.state) || pair.state === "unknown" && pair.checked), probe = pair.state === "unknown" && !pair.probe && !pair.checked, usage = this.usageText(pair.usage);
      view.copy.hidden = view.cite.hidden = !settled; view.again.hidden = !retry; view.again.disabled = !!this.barred(session); view.probe.hidden = !probe;
      if (relabel || !view.copy.textContent) view.copy.textContent = t("复制", "Copy");
      view.cite.textContent = t("引用到输入框", "Quote in composer"); view.again.textContent = t("重新提问", "Ask again"); view.probe.textContent = t("重新读取状态", "Read state again");
      view.usage.hidden = !usage; view.usage.textContent = usage;
      view.actions.hidden = !(settled || retry || probe || usage);
      return view.root;
    }
    follow(session, force = false) {
      const log = session.log, selection = window.getSelection?.();
      if (selection && !selection.isCollapsed && log.contains(selection.anchorNode)) return;
      if (!log.clientHeight) return; // hidden: keep the saved position
      if (force || log.scrollHeight - log.scrollTop - log.clientHeight < 120) log.scrollTop = log.scrollHeight;
    }
    async copy(pair, button) {
      try { await navigator.clipboard.writeText(pair.answer); button.textContent = this.text("已复制", "Copied"); }
      catch { button.textContent = this.text("复制失败，请选中文字复制", "Copy failed; select the text instead"); }
      setTimeout(() => { button.textContent = this.text("复制", "Copy"); }, 1500);
    }
    // The only way back into the main chat: visible text the user still has to send.
    cite(pair) {
      const input = this.o.input(), selection = window.BotsTeamMessageSelection;
      if (!input || input.disabled || input.readOnly) { this.o.notice?.(this.text("当前对话不能输入，未插入引用。", "This chat does not accept input; nothing was quoted."), true); return; }
      this.uncover();
      selection.insertQuote(input, selection.formatQuote({text: pair.answer, name: pair.scope.name, kind: "side"}, this.english()));
    }
  }
  window.BotsTeamSideChat = Object.freeze({create: options => new SideChat(options), target, readEvents});
})();
