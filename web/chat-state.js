// Small local conversation state: no model history, credentials or shared queue.
(function () {
  "use strict";
  const DRAFT_KEY = "botsteam_chat_drafts", VIEW_KEY = "botsteam_last_view";
  const MAX_DRAFTS = 50, MAX_BYTES = 128 * 1024;
  class Drafts extends Map {
    constructor(storage) {
      super(); this.storage = storage; this.timer = null;
      try {
        const raw = storage.getItem(DRAFT_KEY);
        if (!raw || raw.length > MAX_BYTES) return;
        const saved = JSON.parse(raw);
        if (saved.version !== 1 || !Array.isArray(saved.drafts)) return;
        for (const pair of saved.drafts.slice(-MAX_DRAFTS)) if (Array.isArray(pair) && pair.length === 2 && typeof pair[0] === "string" && pair[0].length <= 500 && typeof pair[1] === "string" && pair[1]) super.set(pair[0], pair[1]);
      } catch { /* local preferences never block chatting */ }
    }
    set(key, value) {
      if (!value) { this.delete(key); return this; }
      super.delete(key); super.set(key, value); this.schedule(); return this;
    }
    delete(key) { const changed = super.delete(key); if (changed) this.schedule(); return changed; }
    schedule() { clearTimeout(this.timer); this.timer = setTimeout(() => this.flush(), 200); }
    flush() {
      clearTimeout(this.timer); this.timer = null;
      const drafts = []; let size = 30;
      for (const pair of [...this].reverse()) {
        const bytes = JSON.stringify(pair).length + 1;
        if (bytes + size > MAX_BYTES || pair[0].length > 500) continue;
        drafts.unshift(pair); size += bytes;
        if (drafts.length >= MAX_DRAFTS) break;
      }
      try { this.storage.setItem(DRAFT_KEY, JSON.stringify({version:1,drafts})); } catch { /* quota/private mode: keep the full live draft in memory */ }
    }
  }
  function readView(storage) {
    try {
      const view = JSON.parse(storage.getItem(VIEW_KEY) || "null");
      if (["bot", "project"].includes(view?.type) && typeof view.id === "string" && view.id.length > 0 && view.id.length <= 200) return {type:view.type,id:view.id};
    } catch { /* ignore invalid state */ }
    return null;
  }
  function rememberView(storage, view) {
    if (!view?.id || !["bot", "project"].includes(view.type)) return;
    try { storage.setItem(VIEW_KEY, JSON.stringify({type:view.type,id:view.id})); } catch { /* preference only */ }
  }
  function resizeInput(input) {
    input.style.height = "auto";
    const style = window.getComputedStyle?.(input), min = parseFloat(style?.minHeight) || 60, max = parseFloat(style?.maxHeight) || 200;
    const height = Math.max(min, Math.min(max, input.scrollHeight));
    input.style.height = `${height}px`;
    input.style.overflowY = "auto";
  }
  // Accepted inputs only, scoped like drafts; never a second model transcript.
  class InputHistory {
    constructor(storage) {
      this.storage = storage; this.buckets = new Map(); this.reset();
      try {
        const raw = storage.getItem("botsteam_input_history");
        if (!raw || raw.length > MAX_BYTES) return;
        const saved = JSON.parse(raw);
        if (saved?.version !== 1 || !Array.isArray(saved.buckets)) return;
        for (const pair of saved.buckets.slice(-20)) {
          if (!Array.isArray(pair) || typeof pair[0] !== "string" || pair[0].length > 500 || !Array.isArray(pair[1])) continue;
          this.buckets.set(pair[0], pair[1].filter(text => typeof text === "string" && text.trim() && text.length <= 16384).slice(-50));
        }
      } catch { /* optional local history */ }
    }
    reset() { this.scope = null; this.index = -1; this.draft = ""; this.value = null; }
    record(scope, text) {
      if (!scope || typeof text !== "string" || !text.trim() || text.length > 16384) return;
      const entries = this.buckets.get(scope) || [];
      if (entries.at(-1) !== text) entries.push(text);
      this.buckets.delete(scope); this.buckets.set(scope, entries.slice(-50));
      while (this.buckets.size > 20) this.buckets.delete(this.buckets.keys().next().value);
      while (JSON.stringify([...this.buckets]).length > MAX_BYTES - 64) {
        const key = this.buckets.keys().next().value, oldest = this.buckets.get(key);
        oldest.shift(); if (!oldest.length) this.buckets.delete(key);
      }
      this.persist(); if (this.scope === scope) this.reset();
    }
    persist() {
      try { this.storage.setItem("botsteam_input_history", JSON.stringify({version:1,buckets:[...this.buckets]})); } catch { /* sending never depends on storage */ }
    }
    keydown(event, input, scope) {
      if (event.defaultPrevented || event.isComposing || event.keyCode === 229 || event.ctrlKey || event.metaKey || event.shiftKey || input.disabled || input.readOnly || !scope) return false;
      if (!["ArrowUp", "ArrowDown"].includes(event.key)) return false;
      if (scope !== this.scope || (this.index >= 0 && input.value !== this.value)) this.reset();
      const entries = this.buckets.get(scope) || [], up = event.key === "ArrowUp";
      if (!entries.length || (!event.altKey && (this.index < 0 ? !!input.value || !up : input.selectionStart !== input.selectionEnd || (up ? input.selectionStart !== 0 : input.selectionEnd !== input.value.length)))) return false;
      if (this.index < 0) { if (!up) return false; this.scope = scope; this.draft = input.value; this.index = entries.length; }
      this.index = Math.max(0, Math.min(entries.length, this.index + (up ? -1 : 1)));
      input.value = this.index === entries.length ? this.draft : entries[this.index]; this.value = input.value;
      input.setSelectionRange?.(up ? 0 : input.value.length, up ? 0 : input.value.length);
      if (this.index === entries.length) this.reset();
      event.preventDefault(); return true;
    }
    forget(scope, prefix = false) {
      for (const key of this.buckets.keys()) if (prefix ? key.startsWith(scope) : key === scope) this.buckets.delete(key);
      this.reset(); this.persist();
    }
  }
  window.BotsTeamChatState = {Drafts, InputHistory, readView, rememberView, resizeInput};
})();
