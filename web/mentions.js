// "@" references in the composer: workspace files and earlier turns of this chat.
// A choice inserts only visible plain text (@src/main.go, @"a b/c.go", @第3轮).
// Nothing is attached, read or injected, and the conversation target is unchanged;
// a Bot that wants the file still reads it through the normal permissions.
(function () {
  "use strict";
  const FILE_LIMIT = 5000, SHOWN_FILES = 8, SHOWN_TURNS = 5, MAX_TOKEN = 200;
  const SAFE = /^[^\s"'`@]+$/;
  const lower = new WeakMap();

  // The "@token" being typed at the caret, or null. "@" must start a word (not an
  // e-mail); a quoted token may contain spaces until its closing quote.
  function trigger(value, caret) {
    const text = String(value || ""), end = Math.max(0, Math.min(Number.isInteger(caret) ? caret : text.length, text.length));
    for (let i = end - 1; i >= 0 && end - i <= MAX_TOKEN + 2; i--) {
      if (text[i] !== "@") continue;
      if (i > 0 && !/[\s([{<,，。、;；:：'"“‘（【「『《]/.test(text[i - 1])) return null;
      const token = text.slice(i + 1, end);
      if (token.startsWith("\"")) return token.indexOf("\"", 1) >= 0 ? null : {start: i, query: token.slice(1), quoted: true};
      return /\s|@/.test(token) ? null : {start: i, query: token, quoted: false};
    }
    return null;
  }
  // Paths containing a double quote are never offered, so a quoted form is always exact.
  function formatFile(path) { return SAFE.test(path) ? `@${path}` : `@"${path}"`; }
  function formatTurn(number, english) { return english ? `@turn-${number}` : `@第${number}轮`; }

  // Ranked fuzzy match: basename prefix, basename substring, path substring, then an
  // in-order subsequence. Lowercased paths are cached per list.
  function fuzzy(files, query, limit = SHOWN_FILES) {
    const list = Array.isArray(files) ? files : [], q = String(query || "").toLowerCase();
    let low = lower.get(list);
    if (!low) { low = list.map(path => String(path).toLowerCase()); lower.set(list, low); }
    if (!q) return list.slice(0, limit);
    const hits = [];
    for (let i = 0; i < list.length; i++) {
      const path = low[i], slash = path.lastIndexOf("/"), base = path.slice(slash + 1);
      let score = -1;
      if (base.startsWith(q)) score = 400 - base.length;
      else if (base.includes(q)) score = 300 - base.indexOf(q);
      else if (path.includes(q)) score = 200 - path.indexOf(q) / 10;
      else {
        let at = 0, gaps = 0;
        for (const ch of q) { const next = path.indexOf(ch, at); if (next < 0) { at = -1; break; } gaps += next - at; at = next + 1; }
        if (at >= 0) score = 100 - Math.min(gaps, 99);
      }
      if (score >= 0) hits.push([score - path.length / 1000, i]);
    }
    hits.sort((a, b) => b[0] - a[0] || a[1] - b[1]);
    return hits.slice(0, limit).map(hit => list[hit[1]]);
  }
  function turnsFor(turns, query, english, limit = SHOWN_TURNS) {
    const q = String(query || "").toLowerCase().replace(/^(第|turn-?)/, "").replace(/轮$/, "");
    const matching = (turns || []).filter(turn => Number.isSafeInteger(turn.number) && turn.number > 0 &&
      (!q || String(turn.number).startsWith(q) || String(turn.title || "").toLowerCase().includes(q)));
    return matching.sort((a, b) => b.number - a.number).slice(0, limit);
  }

  class Mentions {
    // options: language(), files() -> {key, status:"ready"|"loading"|"unavailable", files, complete}, fileKey(),
    //   refreshFiles(), turns() -> [{id, number, title}], enabled(), changed()
    constructor(input, menu, options) {
      this.input = input; this.menu = menu; this.o = options; this.items = []; this.active = 0; this.open = false; this.composing = false; this.dismissed = null;
      input.addEventListener("compositionstart", () => { this.composing = true; this.close(); });
      input.addEventListener("compositionend", () => { this.composing = false; this.update(); });
      input.addEventListener("input", event => { if (!event?.isComposing) this.update(); });
      input.addEventListener("click", () => this.update());
      input.addEventListener("blur", () => { if (typeof setTimeout === "function") setTimeout(() => { if (document.activeElement !== this.input && !this.menu.contains?.(document.activeElement)) this.close(); }, 120); });
      menu.addEventListener?.("mousedown", event => event.preventDefault()); // keep the caret in the composer
    }
    english() { return this.o.language() === "en"; }
    text(zh, en) { return this.english() ? en : zh; }
    // Re-reads the "@token" at the caret; never while an IME is composing.
    update() {
      if (this.composing || this.o.enabled?.() === false) { this.close(); return; }
      const caret = this.input.selectionStart === this.input.selectionEnd ? this.input.selectionStart : -1;
      const found = caret >= 0 ? trigger(this.input.value, caret) : null;
      if (!found) { this.dismissed = null; this.close(); return; }
      if (this.dismissed && this.dismissed.start === found.start && this.input.value.slice(0, found.start) === this.dismissed.before) { this.close(); return; }
      this.dismissed = null; this.token = found;
      this.render();
    }
    // File list for this project, chat and actual workspace only; anything else is unconfirmed.
    fileState() {
      const state = this.o.files?.() || null, key = this.o.fileKey?.() || "";
      if (!state || !key || state.key !== key) { if (key && state?.key !== key && this.requested !== key) { this.requested = key; this.o.refreshFiles?.(); } return {status: "loading", files: [], complete: false}; }
      if (state.status !== "ready") return {status: state.status, files: [], complete: false};
      const files = Array.isArray(state.files) ? state.files : [];
      return {status: "ready", files, complete: state.complete !== false && files.length < FILE_LIMIT};
    }
    render() {
      const t = (zh, en) => this.text(zh, en), query = this.token.query, english = this.english();
      const started = typeof performance !== "undefined" ? performance.now() : Date.now();
      const files = this.fileState(), turns = this.token.quoted ? [] : turnsFor(this.o.turns?.() || [], query, english);
      const matches = fuzzy(files.files, query, SHOWN_FILES + 4).filter(path => !path.includes("\"")).slice(0, SHOWN_FILES);
      this.lastFilterMs = (typeof performance !== "undefined" ? performance.now() : Date.now()) - started;
      this.items = [...matches.map(path => ({kind: "file", path, label: path, insert: formatFile(path)})),
        ...turns.map(turn => ({kind: "turn", id: turn.id, number: turn.number, label: english ? `Turn ${turn.number}` : `第 ${turn.number} 轮`, title: turn.title || "", insert: formatTurn(turn.number, english)}))];
      if (this.active >= this.items.length) this.active = 0;
      const notes = [];
      if (files.status === "loading") notes.push(t("文件列表读取中，未确认。", "File list loading; unconfirmed."));
      else if (files.status === "unavailable") notes.push(t("当前工作区文件列表不可用，未确认；不会改用其他工作区。", "This workspace’s file list is unavailable (unconfirmed); no other workspace is used."));
      else if (!files.complete) notes.push(t(`文件列表超过 ${FILE_LIMIT} 条上限，未确认：没列出的文件不代表不存在。`, `File list exceeds ${FILE_LIMIT}; unconfirmed: a missing file may still exist.`));
      const rows = [];
      this.items.forEach((item, index) => {
        const row = document.createElement("button");
        row.type = "button"; row.className = `mention-option is-${item.kind}`; row.id = `mention-option-${index}`;
        row.setAttribute("role", "option"); row.setAttribute("aria-selected", String(index === this.active)); row.tabIndex = -1;
        const main = document.createElement("span"); main.className = "mention-label"; main.textContent = item.label;
        const meta = document.createElement("span"); meta.className = "mention-meta"; meta.textContent = item.kind === "file" ? t("文件", "File") : item.title || t("本会话轮次", "Turn in this chat");
        row.title = item.kind === "file" ? item.path : `${item.label}${item.title ? ` · ${item.title}` : ""}`;
        row.append(main, meta);
        row.addEventListener("click", () => this.choose(index));
        rows.push(row);
      });
      if (!this.items.length) { const empty = document.createElement("p"); empty.className = "mention-empty"; empty.textContent = t("没有匹配的文件或轮次；按 Esc 保留已输入的文字。", "No matching file or turn; Esc keeps what you typed."); rows.push(empty); }
      for (const text of notes) { const note = document.createElement("p"); note.className = "mention-note"; note.textContent = text; rows.push(note); }
      this.menu.replaceChildren(...rows);
      this.menu.setAttribute("aria-label", t("引用文件或轮次", "Reference a file or turn"));
      this.menu.hidden = false; this.open = true;
      this.input.setAttribute("aria-activedescendant", this.items.length ? `mention-option-${this.active}` : "");
    }
    // Another chat or project: forget this one's dismissed "@" and its pending list request.
    reset() { this.dismissed = null; this.requested = null; this.close(); }
    close() {
      if (!this.open && this.menu.hidden) return;
      this.open = false; this.menu.hidden = true; this.menu.replaceChildren(); this.items = [];
      this.input.removeAttribute?.("aria-activedescendant");
    }
    move(step) {
      if (!this.items.length) return;
      this.active = (this.active + step + this.items.length) % this.items.length;
      this.render();
      this.menu.children[this.active]?.scrollIntoView?.({block: "nearest"});
    }
    // Plain text only: replaces "@query" with the reference and keeps everything else.
    choose(index = this.active) {
      const item = this.items[index], token = this.token;
      if (!item || !token) return false;
      const value = this.input.value, end = this.input.selectionStart, after = value.slice(end);
      const insert = item.insert + (/^\s/.test(after) ? "" : " ");
      this.input.value = value.slice(0, token.start) + insert + after;
      const caret = token.start + insert.length;
      this.input.setSelectionRange?.(caret, caret);
      this.close(); this.input.focus?.();
      // The same path as typing: draft save, history reset, send-button state.
      if (typeof Event === "function" && this.input.dispatchEvent) this.input.dispatchEvent(new Event("input", {bubbles: true}));
      else this.o.changed?.();
      return true;
    }
    // Runs before history recall and Enter-to-send. Returns true when it handled the key.
    keydown(event) {
      if (event.isComposing || event.keyCode === 229) return false;
      if (!this.open) return false;
      if (event.key === "ArrowDown" || event.key === "ArrowUp") { event.preventDefault(); this.move(event.key === "ArrowDown" ? 1 : -1); return true; }
      if (event.key === "Escape") {
        event.preventDefault(); event.stopPropagation?.();
        this.dismissed = {start: this.token.start, before: this.input.value.slice(0, this.token.start)};
        this.close(); return true; // the typed "@…" stays as written
      }
      if ((event.key === "Enter" && !event.shiftKey) || event.key === "Tab") {
        event.preventDefault();
        if (!this.choose()) this.close(); // an open menu never sends the message
        return true;
      }
      return false;
    }
  }
  Mentions.trigger = trigger; Mentions.fuzzy = fuzzy; Mentions.formatFile = formatFile; Mentions.formatTurn = formatTurn; Mentions.turnsFor = turnsFor; Mentions.FILE_LIMIT = FILE_LIMIT;
  window.BotsTeamMentions = Mentions;
})();
