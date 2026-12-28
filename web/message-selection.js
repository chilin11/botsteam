// Quote or ask about a passage selected inside one public reply. It only reads the
// selection, floats two buttons next to it and inserts visible plain text into the
// composer; it never sends anything and makes no request.
//
// Public text is one of: a Bot reply in the timeline, a member's speech in a team block
// (data-quote-* set by team-block.js), the full reply in the member detail, or a side
// answer registered with mark(). User messages, thinking, tools and diffs never match.
//
// app.js wiring: const selection = BotsTeamMessageSelection.init({
//   language: () => "zh" | "en",
//   scope: () => draftKey(),                 // a snapshot is only usable in its own chat
//   task: id => task | undefined,
//   name: employeeID => displayName,
//   turn: rootOrMemberTaskID => ordinal | 0, // confirmed ordinal only (TaskWindow.ordinal), never a guess
//   detailTask: () => taskID,                // task shown in the member detail
//   input: () => textarea,
//   notice: text => void,
//   sideChat: snapshot => void,              // optional; without it the button is not offered
//   sideChatBlocked: () => reason | "" })    // optional; a reason disables the button and explains why
// Call selection.sync() after a chat switch or render. ⌘K: keep selection.capture() before
// the palette takes focus, then list selection.commands(snapshot).
(function () {
  "use strict";
  const { node: el, pick } = window.BotsTeamDom;
  const MAX = 1200, HEAD = 800, TAIL = 300, TITLE = 60, GAP = 8, SETTLE_MS = 80, MOVED = 4;
  const KINDS = new Set(["reply", "member", "detail", "side"]);
  const REPLY = ".chat-card[data-message-id] > .chat-summary-box > .chat-summary-content > .message-markdown, .chat-card[data-message-id] > .chat-plan-tail > .message-markdown";
  const DETAIL = ".member-fold-reply > .message-markdown";
  // Controls inside a reply are not its words; workbench notices are not the Bot's words.
  const SKIP = "[hidden], [aria-hidden=\"true\"], .message-code-toolbar, .transcript-continuation, .message-download-link:not(.has-label), .message-download-status";
  const NOTICE = ".model-fallback-notice, .pi-failure-heading, .pi-failure-note, .pi-failure-details";
  const PARAGRAPH = /^(P|PRE|BLOCKQUOTE|TABLE|UL|OL|HR|H[1-6])$/, LINE = /^(DIV|LI|TR|SECTION|DETAILS|SUMMARY)$/;

  // Declares an element as public text. source: {kind, taskID, messageID, employeeID, name}; null removes it.
  function mark(target, source) {
    const data = {quoteSource: source?.kind, quoteTask: source?.taskID, quoteMessage: source?.messageID, quoteEmployee: source?.employeeID, quoteName: source?.name};
    for (const [key, value] of Object.entries(data)) if (value) target.dataset[key] = value; else delete target.dataset[key];
  }
  function sourceOf(element) {
    const marked = element?.closest("[data-quote-source]");
    if (marked) return KINDS.has(marked.dataset.quoteSource) ? {container: marked, kind: marked.dataset.quoteSource} : null;
    for (const [kind, selector] of [["reply", REPLY], ["detail", DETAIL]]) { const container = element?.closest(selector); if (container) return {container, kind}; }
    return null;
  }

  // The selected words and the one container that holds them all, or null. A range may
  // end at offset 0 of the next message (triple click); only covered text counts.
  function read(range) {
    const nodes = []; let source = null, foreign = false, text = "", breaks = 0;
    const separate = count => { breaks = Math.max(breaks, count); };
    const visitText = (node, parent) => {
      const raw = node.data.slice(node === range.startContainer ? range.startOffset : 0, node === range.endContainer ? range.endOffset : undefined);
      if (!raw) return;
      if (raw.trim()) {
        const found = parent.closest(NOTICE) ? null : sourceOf(parent);
        if (!found || source && source.container !== found.container) { foreign = true; return; }
        source = found; nodes.push({node, data: node.data});
      }
      const pre = !!parent.closest("pre");
      let words = pre ? raw : raw.replace(/[ \t\r\n\f]+/g, " ");
      if (!pre && (breaks || !text || /\s$/.test(text))) words = words.trimStart();
      if (!words) return;
      if (text && breaks) text = text.trimEnd() + "\n".repeat(breaks);
      text += words; breaks = 0;
    };
    const visit = node => {
      if (foreign || !range.intersectsNode(node)) return;
      if (node.nodeType === 3) { visitText(node, node.parentElement); return; }
      if (node.nodeType !== 1 || node.matches(SKIP)) return;
      const tag = node.tagName.toUpperCase();
      if (tag === "BR") { breaks = Math.min(2, breaks + 1); return; }
      const edge = PARAGRAPH.test(tag) ? node.parentElement?.closest("li") ? 1 : 2 : LINE.test(tag) ? 1 : 0;
      if ((tag === "TD" || tag === "TH") && node.previousElementSibling && text && !breaks) text += "\t";
      separate(edge);
      for (const child of node.childNodes) visit(child);
      separate(edge);
    };
    const root = range.commonAncestorContainer, host = root.nodeType === 1 ? root : root.parentElement;
    if (!host || host.closest(SKIP)) return null;
    visit(root);
    text = text.replace(/\r\n?/g, "\n").replace(/^\n+|\s+$/g, "");
    return !foreign && source && text.trim() ? {...source, text, nodes} : null;
  }

  // Counted in Unicode code points; the omitted number is exact.
  function excerpt(text, english = false) {
    const chars = Array.from(String(text || ""));
    if (chars.length <= MAX) return {text: chars.join(""), omitted: 0};
    const omitted = chars.length - HEAD - TAIL;
    return {text: `${chars.slice(0, HEAD).join("")}\n${pick(english, `（省略 ${omitted} 字）`, `(${omitted} characters omitted)`)}\n${chars.slice(-TAIL).join("")}`, omitted};
  }
  // "> @第3轮 · 后端：" then the passage. An unconfirmed turn is left out, never guessed.
  function formatQuote({text, turn, name, kind} = {}, english = false) {
    const from = [Number.isSafeInteger(turn) && turn > 0 ? pick(english, `@第${turn}轮`, `@turn-${turn}`) : "",
      kind === "side" ? pick(english, "旁问", "Side chat") : "", String(name || "").replace(/\s+/g, " ").trim()].filter(Boolean).join(" · ") || pick(english, "引用", "Quote");
    const lines = excerpt(text, english).text.split("\n").map(line => line.trim() ? `> ${line}` : ">");
    return [`> ${from}${pick(english, "：", ":")}`, ...lines].join("\n");
  }
  // Adds the quote as its own block and never replaces draft text, not even a selected
  // part. A leading /command stays first, so the quote goes to the end.
  function insertQuote(input, quote) {
    const value = input.value, at = /^\s*\/(?:[a-z0-9-]+(?:\s|$)|$)/i.test(value) ? value.length : input.selectionEnd ?? value.length;
    const before = value.slice(0, at), blank = Math.min(2, value.slice(at).match(/^\n*/)[0].length);
    const insert = (before && !before.endsWith("\n") ? "\n" : "") + quote + "\n".repeat(2 - blank);
    input.setRangeText(insert, at, at, "end");
    const caret = at + insert.length + blank;
    input.focus({preventScroll: true}); input.setSelectionRange(caret, caret);
    // Same path as typing: draft save, height, history reset and send button. Nothing is sent.
    input.dispatchEvent(new Event("input", {bubbles: true}));
  }
  // The user's own words name the chat, not the passage they quoted.
  function titleFromDraft(text, english = false) {
    const lines = String(text || "").split("\n"), own = lines.filter(line => !/^\s*>/.test(line));
    const body = (own.length < lines.length ? own.join("\n").replace(/\n\s*\n/g, "\n") : own.join("\n")).trim();
    if (!body) return own.length < lines.length ? pick(english, "引用回复", "Quoted reply") : "";
    return Array.from(body).slice(0, TITLE).join("");
  }

  class MessageSelection {
    constructor(options) {
      this.o = options; this.view = null; this.bar = null; this.pointing = false; this.changed = false; this.timer = null;
      const on = (target, name, fn, capture) => target.addEventListener(name, fn, capture);
      on(document, "selectionchange", () => { this.changed = true; if (!this.pointing) this.settle(); });
      on(document, "pointerdown", event => { this.pointing = true; if (!this.bar?.contains(event.target)) this.dismiss(); }, true);
      for (const name of ["pointerup", "pointercancel", "contextmenu"]) on(document, name, () => { this.pointing = false; if (this.changed) this.settle(); }, true);
      on(document, "scroll", event => this.scrolled(event.target), true);
      on(document, "keydown", event => {
        if (event.key !== "Escape" || event.isComposing || event.keyCode === 229 || !this.view) return;
        event.preventDefault(); event.stopPropagation();
        const inside = this.bar.contains(document.activeElement);
        this.dismiss(); if (inside) this.input()?.focus({preventScroll: true});
      }, true);
      on(window, "resize", () => this.hide());
    }
    english() { return this.o.language?.() === "en"; }
    text(zh, en) { return pick(this.english(), zh, en); }
    scope() { return String(this.o.scope?.() || ""); }
    input() { return this.o.input ? this.o.input() : document.getElementById("chat-input-text"); }
    settle() { clearTimeout(this.timer); this.timer = setTimeout(() => this.refresh(), SETTLE_MS); }

    // A redraw that removed or rewrote the selected text collapses the selection by itself;
    // the remembered passage stays usable. The user's own change leaves that text intact.
    refresh() {
      if (this.pointing) return;
      this.changed = false;
      if (this.view && !this.view.nodes.every(item => item.node.isConnected && item.node.data === item.data)) { this.sync(); return; }
      const found = this.live();
      if (found) this.show(found); else this.hide();
    }
    live() {
      const selection = window.getSelection();
      if (!selection || selection.isCollapsed || selection.rangeCount !== 1) return null;
      const range = selection.getRangeAt(0), found = read(range);
      return found && {...found, range, snapshot: this.snapshot(found)};
    }
    snapshot({container, kind, text}) {
      const data = container.dataset, card = kind === "reply" ? container.closest(".chat-card") : null;
      const taskID = card?.dataset.taskId || (kind === "detail" ? this.o.detailTask?.() : "") || data.quoteTask || "";
      const employeeID = data.quoteEmployee || (taskID && this.o.task?.(taskID)?.assigned_employee_id) || "";
      const turn = kind !== "side" && taskID ? this.o.turn?.(taskID) : 0, cut = excerpt(text, this.english());
      return Object.freeze({kind, scope: this.scope(), taskID, employeeID, messageID: card?.dataset.messageId || data.quoteMessage || (taskID && `${kind}:${taskID}`),
        name: data.quoteName || (employeeID && this.o.name?.(employeeID)) || "", turn: Number.isSafeInteger(turn) && turn > 0 ? turn : 0,
        text, excerpt: cut.text, omitted: cut.omitted});
    }
    // For ⌘K, before it takes focus: the passage on offer, or the current valid selection.
    capture() { this.sync(); return (this.view || this.live())?.snapshot || null; }

    build() {
      const bar = this.bar = el("div", "message-selection-bar"); bar.hidden = true; bar.setAttribute("role", "group");
      const button = action => { const item = el("button", "message-selection-action"); item.type = "button"; item.addEventListener("click", () => { const snapshot = this.view?.snapshot; if (snapshot) action(snapshot); }); bar.append(item); return item; };
      this.quoteButton = button(snapshot => this.quote(snapshot)); this.sideButton = button(snapshot => this.ask(snapshot));
      bar.addEventListener("mousedown", event => event.preventDefault()); // keep the selection and the focus
      document.body.append(bar);
    }
    show(view) {
      if (!this.bar) this.build();
      this.view = view;
      const blocked = this.o.sideChatBlocked?.() || "", label = (button, text, full) => { button.textContent = text; button.title = full; button.setAttribute("aria-label", full); };
      this.bar.setAttribute("aria-label", this.text("所选文字操作", "Selected text actions"));
      label(this.quoteButton, this.text("引用", "Quote"), this.text("引用所选文字到输入框", "Quote selected text in the composer"));
      label(this.sideButton, this.text("旁问", "Side chat"), blocked ? this.text(`旁问不可用：${blocked}`, `Side chat unavailable: ${blocked}`) : this.text("旁问所选文字，不影响当前任务", "Side chat about the selected text; the current task is unaffected"));
      this.sideButton.hidden = !this.o.sideChat; this.sideButton.disabled = !!blocked;
      this.bar.hidden = false; this.place();
    }
    // Next to the selection, inside the visible part of its scroll area, so it never covers
    // the composer or an approval card. Touch puts it below, clear of the system menu.
    place() {
      const rect = this.view.range.getBoundingClientRect(), {width, height} = this.bar.getBoundingClientRect();
      let top = 0, bottom = window.innerHeight;
      for (let node = this.view.container.parentElement; node; node = node.parentElement) {
        if (!/auto|scroll/.test(getComputedStyle(node).overflowY)) continue;
        const area = node.getBoundingClientRect(); top = Math.max(top, area.top); bottom = Math.min(bottom, area.bottom);
      }
      const above = rect.top - height - GAP, below = rect.bottom + GAP, fits = y => y >= top && y + height <= bottom;
      const order = window.matchMedia?.("(pointer: coarse)").matches ? [below, above] : [above, below];
      const y = order.find(fits) ?? Math.max(top + GAP, Math.min(above, bottom - height - GAP));
      const x = Math.max(GAP, Math.min(rect.left + (rect.width - width) / 2, window.innerWidth - width - GAP));
      this.bar.style.left = `${Math.round(x)}px`; this.bar.style.top = `${Math.round(y)}px`;
      this.view.top = this.view.container.getBoundingClientRect().top;
    }
    // Scrolling the passage hides the bar. A scroll that keeps it where it was (the
    // timeline holding its place while a reply grows) does not.
    scrolled(target) {
      const container = this.view?.container;
      if (!container || container.isConnected && !container.contains(target) && !target.contains(container)) return;
      if (!container.isConnected || container.contains(target) || Math.abs(container.getBoundingClientRect().top - this.view.top) > MOVED) this.hide();
    }
    hide() { this.view = null; if (this.bar) this.bar.hidden = true; }
    // The user turned it away: a selection change still waiting to be read is dropped too.
    dismiss() { clearTimeout(this.timer); this.changed = false; this.hide(); }
    sync() { if (this.view && this.view.snapshot.scope !== this.scope()) this.hide(); }

    usable(snapshot) {
      if (snapshot && snapshot.scope === this.scope()) return true;
      this.hide(); if (snapshot) this.o.notice?.(this.text("对话已切换，未使用之前选中的文字。", "The chat changed; the earlier selection was not used."));
      return false;
    }
    quote(snapshot) {
      if (!this.usable(snapshot)) return false;
      const input = this.input(); this.hide();
      if (!input || input.disabled || input.readOnly) { this.o.notice?.(this.text("当前对话不能输入，未插入引用。", "This chat does not accept input; nothing was quoted.")); return false; }
      insertQuote(input, formatQuote(snapshot, this.english())); return true;
    }
    ask(snapshot) {
      if (!this.o.sideChat || !this.usable(snapshot)) return false;
      const blocked = this.o.sideChatBlocked?.(); this.hide();
      if (blocked) { this.o.notice?.(blocked); return false; }
      this.o.sideChat(snapshot); return true;
    }
    // Quick-jump command rows for a snapshot from capture(); empty without a valid selection.
    commands(snapshot) {
      if (!snapshot || snapshot.scope !== this.scope()) return [];
      const rows = [{id: "quote-selection", zh: "引用所选文字", en: "Quote selected text", aliases: "quote selection yinyong 引用", available: () => true, run: () => this.quote(snapshot)}];
      if (this.o.sideChat) rows.push({id: "side-chat-selection", zh: "旁问所选文字", en: "Side chat about selected text", aliases: "side chat ask selection pangwen 旁问", available: () => !this.o.sideChatBlocked?.(), run: () => this.ask(snapshot)});
      return rows;
    }
  }
  window.BotsTeamMessageSelection = Object.freeze({init: options => new MessageSelection(options), mark, read, excerpt, formatQuote, insertQuote, titleFromDraft});
})();
