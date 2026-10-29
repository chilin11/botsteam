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
    const height = Math.max(60, Math.min(200, input.scrollHeight));
    input.style.height = `${height}px`;
    input.style.overflowY = input.scrollHeight > 200 ? "auto" : "hidden";
  }
  window.BotsTeamChatState = {Drafts, readView, rememberView, resizeInput};
})();
