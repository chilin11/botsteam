// Draft-only line-level review annotations from Diff/File views -> Composer context chips.
// Never persists a second database state; once sent, comments become part of the authoritative message.
(function () {
  "use strict";

  const MAX_COMMENTS = 24;
  const MAX_SNIPPET_CHARS = 600;
  const MAX_COMMENT_CHARS = 2000;
  const MAX_TOTAL_SERIALIZED = 12000;

  const el = (tag, cls, text) => {
    const node = document.createElement(tag);
    if (cls) node.className = cls;
    if (text !== undefined) node.textContent = text;
    return node;
  };

  function basename(path) {
    const clean = String(path || "").replace(/\\/g, "/");
    const idx = clean.lastIndexOf("/");
    return idx >= 0 ? clean.slice(idx + 1) : clean;
  }

  function clampText(text, limit) {
    const s = String(text || "");
    return s.length <= limit ? s : s.slice(0, limit - 1) + "…";
  }

  function formatRange(startLine, endLine) {
    const a = Math.max(1, Number(startLine) || 1);
    const b = Math.max(a, Number(endLine) || a);
    return a === b ? `L${a}` : `L${a}-L${b}`;
  }

  // Deterministic serialization carrying relative path + line range + code excerpt
  // so line drift from subsequent edits never leaves the Bot guessing.
  function formatCommentsBlock(items, english = false) {
    if (!Array.isArray(items) || !items.length) return "";
    const header = english ? "[Code review comments]" : "[代码行级批注]";
    const parts = [header];
    let used = header.length;
    for (const item of items) {
      const range = formatRange(item.startLine, item.endLine);
      const sideTag = item.side === "old" ? (english ? " (deleted)" : "（旧行）") : "";
      const snippet = clampText(String(item.snippet || "").trimEnd(), MAX_SNIPPET_CHARS);
      const comment = clampText(String(item.comment || "").trim(), MAX_COMMENT_CHARS);
      let block = `- \`${item.path}:${range}\`${sideTag}\n`;
      if (snippet) {
        const fence = snippet.includes("```") ? "~~~~" : "```";
        block += `  ${fence}\n  ${snippet.replace(/\n/g, "\n  ")}\n  ${fence}\n`;
      }
      block += `  ${english ? "Comment" : "批注"}: ${comment}`;
      if (used + block.length + 2 > MAX_TOTAL_SERIALIZED && parts.length > 1) {
        parts.push(english ? "- … (additional comments truncated at size limit)" : "- …（超出长度上限，其余批注已截断）");
        break;
      }
      parts.push(block);
      used += block.length + 2;
    }
    return parts.join("\n");
  }

  class ReviewComments {
    constructor(options = {}) {
      this.o = options;
      this.groups = new Map(); // scopeKey -> comment[]
      this.seq = 0;
      this.container = document.getElementById("chat-review-chips");
      this.activePopover = null;
      this.refresh();
    }

    english() { return this.o.language?.() === "en"; }
    text(zh, en) { return this.english() ? en : zh; }
    scopeKey() { return String(this.o.scope?.() || "default"); }
    list(key = this.scopeKey()) { return this.groups.get(key) || []; }
    has(key = this.scopeKey()) { return this.list(key).length > 0; }

    changed() {
      this.refresh();
      this.o.change?.();
    }

    add({ path, startLine, endLine, side = "new", snippet = "", comment = "", mode = "diff" }) {
      const cleanPath = String(path || "").trim();
      const cleanComment = clampText(String(comment || "").trim(), MAX_COMMENT_CHARS);
      if (!cleanPath || !cleanComment) return null;
      const key = this.scopeKey();
      const items = [...this.list(key)];
      if (items.length >= MAX_COMMENTS) {
        this.o.notice?.(this.text(`单次最多附加 ${MAX_COMMENTS} 条代码批注。`, `At most ${MAX_COMMENTS} code comments per message.`), true);
        return null;
      }
      const a = Math.max(1, Number(startLine) || 1);
      const b = Math.max(a, Number(endLine) || a);
      const entry = {
        id: `rc_${++this.seq}`,
        path: cleanPath,
        startLine: a,
        endLine: b,
        side: side === "old" ? "old" : "new",
        snippet: clampText(String(snippet || "").trimEnd(), MAX_SNIPPET_CHARS),
        comment: cleanComment,
        mode
      };
      items.push(entry);
      this.groups.set(key, items);
      this.changed();
      return entry;
    }

    update(id, comment) {
      const clean = clampText(String(comment || "").trim(), MAX_COMMENT_CHARS);
      if (!clean) return this.remove(id);
      const key = this.scopeKey();
      const items = this.list(key).map(item => item.id === id ? { ...item, comment: clean } : item);
      this.groups.set(key, items);
      this.changed();
    }

    remove(id, key = this.scopeKey()) {
      const items = this.list(key).filter(item => item.id !== id);
      if (items.length) this.groups.set(key, items);
      else this.groups.delete(key);
      this.changed();
    }

    clear(key = this.scopeKey()) {
      this.groups.delete(key);
      this.changed();
    }

    capture() {
      const key = this.scopeKey();
      const items = this.list(key).map(item => ({ ...item }));
      if (!items.length) return null;
      return { key, ids: items.map(i => i.id), items };
    }

    formatForPrompt(userText, snapshot = this.capture()) {
      const base = String(userText || "").trim();
      if (!snapshot?.items?.length) return base;
      const block = formatCommentsBlock(snapshot.items, this.english());
      return base ? `${base}\n\n${block}` : `${this.text("请根据以下代码批注修改：", "Please address these code review comments:")}\n\n${block}`;
    }

    // Clear only confirmed IDs after a successful send so failed sends keep all chips.
    sent(snapshot) {
      if (!snapshot?.ids?.length) return;
      const sentIDs = new Set(snapshot.ids);
      const rest = this.list(snapshot.key).filter(item => !sentIDs.has(item.id));
      if (rest.length) this.groups.set(snapshot.key, rest);
      else this.groups.delete(snapshot.key);
      this.changed();
    }

    closePopover() {
      if (this.activePopover) {
        this.activePopover.remove();
        this.activePopover = null;
      }
    }

    openInlinePopover(anchorEl, spec) {
      this.closePopover();
      if (!anchorEl) return null;
      const form = el("form", "review-inline-popover");
      const head = el("div", "review-popover-head");
      const loc = `${spec.path}:${formatRange(spec.startLine, spec.endLine)}`;
      head.append(el("span", "review-popover-loc", loc));
      const textarea = el("textarea", "review-popover-input");
      textarea.rows = 2;
      textarea.placeholder = this.text("输入对这段代码的修改意见…（⌘/Ctrl+Enter 保存）", "Write review comment for these lines… (⌘/Ctrl+Enter to save)");
      textarea.value = spec.initialComment || "";
      const actions = el("div", "review-popover-actions");
      const cancel = el("button", "text-btn", this.text("取消", "Cancel"));
      cancel.type = "button";
      const submit = el("button", "grok-btn grok-btn-primary review-popover-save", this.text("加入批注", "Add comment"));
      submit.type = "submit";
      actions.append(cancel, submit);
      form.append(head, textarea, actions);

      const save = () => {
        const text = textarea.value.trim();
        if (!text) { textarea.focus(); return; }
        const added = this.add({ ...spec, comment: text });
        if (added) {
          this.closePopover();
          spec.onSaved?.(added);
        }
      };
      form.addEventListener("submit", e => { e.preventDefault(); save(); });
      cancel.addEventListener("click", () => this.closePopover());
      textarea.addEventListener("keydown", e => {
        if (e.key === "Escape") { e.preventDefault(); this.closePopover(); }
        else if ((e.metaKey || e.ctrlKey) && e.key === "Enter") { e.preventDefault(); save(); }
      });

      anchorEl.after(form);
      this.activePopover = form;
      textarea.focus();
      return form;
    }

    refresh() {
      if (!this.container) this.container = document.getElementById("chat-review-chips");
      if (!this.container) return;
      const items = this.list();
      this.container.hidden = !items.length;
      if (!items.length) {
        this.container.replaceChildren();
        return;
      }
      const nodes = items.map(item => {
        const chip = el("div", "review-chip");
        chip.setAttribute("role", "listitem");
        const jump = el("button", "review-chip-jump");
        jump.type = "button";
        const loc = `${basename(item.path)}:${formatRange(item.startLine, item.endLine)}`;
        jump.title = `${item.path}:${formatRange(item.startLine, item.endLine)}\n${item.comment}`;
        jump.append(
          el("span", "review-chip-loc", loc),
          el("span", "review-chip-preview", clampText(item.comment, 42))
        );
        jump.addEventListener("click", () => this.o.open?.(item.path, item.mode || "diff", item.startLine));
        const remove = el("button", "review-chip-remove", "×");
        remove.type = "button";
        remove.setAttribute("aria-label", this.text(`移除批注 ${loc}`, `Remove comment ${loc}`));
        remove.addEventListener("click", () => this.remove(item.id));
        chip.append(jump, remove);
        return chip;
      });
      if (items.length > 1) {
        const clearBtn = el("button", "text-btn review-chips-clear", this.text("清空批注", "Clear comments"));
        clearBtn.type = "button";
        clearBtn.addEventListener("click", () => this.clear());
        nodes.push(clearBtn);
      }
      this.container.replaceChildren(...nodes);
    }
  }

  window.BotsTeamReviewComments = { ReviewComments, formatCommentsBlock, formatRange };
})();
