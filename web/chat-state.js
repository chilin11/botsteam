// Small local conversation state: no model history, credentials or shared queue.
(function () {
  "use strict";
  const DRAFT_KEY = "botsteam_chat_drafts", VIEW_KEY = "botsteam_last_view";
  const MAX_DRAFTS = 50, MAX_BYTES = 128 * 1024;
  const id = value => typeof value === "string" && value.length > 0 && value.length <= 200;
  // A targeted note (定向补充) belongs to its conversation's draft. After a page
  // load nobody has proven the member still runs the same Run, so a restored
  // target starts locked ("restored") until live state confirms it.
  function restoredTarget(saved) {
    if (!saved || typeof saved !== "object" || ![saved.rootID, saved.taskID, saved.runID].every(id)) return null;
    const text = value => typeof value === "string" && value.length <= 200 ? value : "";
    const ended = saved.ended === true && saved.reason !== "restored";
    return {rootID:saved.rootID, taskID:saved.taskID, runID:saved.runID, employeeID:text(saved.employeeID), memberName:text(saved.memberName), ended:true, reason:ended ? text(saved.reason) || "ended" : "restored"};
  }
  // Per conversation: draft text (the Map itself), targeted-note recipient, a
  // monotonic draftVersion bumped on every change, and the version a request
  // in flight was sent with. A late receipt only consumes its own version.
  class Drafts extends Map {
    constructor(storage) {
      super(); this.storage = storage; this.timer = null; this.targets = new Map(); this.versions = new Map(); this.flights = new Map();
      try {
        const raw = storage.getItem(DRAFT_KEY);
        if (!raw || raw.length > MAX_BYTES) return;
        const saved = JSON.parse(raw);
        if (saved.version !== 1 || !Array.isArray(saved.drafts)) return;
        // A conversation whose saved target is unreadable never comes back as a plain draft.
        const broken = new Set();
        if (Array.isArray(saved.targets)) for (const pair of saved.targets.slice(-MAX_DRAFTS)) {
          if (!Array.isArray(pair) || typeof pair[0] !== "string") continue;
          const target = pair[0].length <= 500 ? restoredTarget(pair[1]) : null;
          if (target) this.targets.set(pair[0], {...target, scope:pair[0]}); else broken.add(pair[0]);
        }
        for (const pair of saved.drafts.slice(-MAX_DRAFTS)) if (Array.isArray(pair) && pair.length === 2 && typeof pair[0] === "string" && pair[0].length <= 500 && typeof pair[1] === "string" && pair[1] && !broken.has(pair[0])) super.set(pair[0], pair[1]);
        if (Array.isArray(saved.versions)) for (const pair of saved.versions.slice(-MAX_DRAFTS * 2)) if (Array.isArray(pair) && typeof pair[0] === "string" && Number.isSafeInteger(pair[1]) && pair[1] > 0) this.versions.set(pair[0], pair[1]);
      } catch { /* local preferences never block chatting */ }
    }
    set(key, value) {
      if (!value) { this.delete(key); return this; }
      if (super.get(key) !== value) this.bump(key);
      super.delete(key); super.set(key, value); this.schedule(); return this;
    }
    // A user edit is a new draft even when it happens to restore the same text.
    edit(key, value) { this.set(key, value); this.bump(key); return this; }
    delete(key) { const changed = super.delete(key); if (changed) { this.bump(key); this.schedule(); } return changed; }
    version(key) { return this.versions.get(key) || 0; }
    bump(key) { this.versions.set(key, this.version(key) + 1); }
    target(key) { return this.targets.get(key) || null; }
    setTarget(key, target) {
      const had = this.targets.has(key);
      if (target) this.targets.set(key, target); else this.targets.delete(key);
      if (target || had) { this.bump(key); this.schedule(); }
      return had;
    }
    // Lock state changed on the same target: persist without making a new draft.
    saveTarget() { this.schedule(); }
    forget(key) { this.delete(key); this.setTarget(key, null); this.flights.delete(key); }
    begin(key) { const version = this.version(key); this.flights.set(key, version); return version; }
    sending(key) { return this.flights.has(key); }
    // delivered: consume text and target only if nothing changed since the send.
    settle(key, version, delivered) {
      if (this.flights.get(key) === version) this.flights.delete(key);
      if (!delivered || this.version(key) !== version) return false;
      super.delete(key); this.targets.delete(key); this.bump(key); this.schedule();
      return true;
    }
    schedule() { clearTimeout(this.timer); this.timer = setTimeout(() => this.flush(), 200); }
    // One conversation = one record {text, target (with its lock), version},
    // kept or dropped whole, newest first, budgeted on the final JSON length
    // (the same measure the reader checks). Never text without its target.
    flush() {
      clearTimeout(this.timer); this.timer = null;
      const records = [];
      let size = JSON.stringify({version:1,drafts:[],targets:[],versions:[]}).length;
      for (const key of [...new Set([...this.keys(), ...this.targets.keys()])].reverse()) {
        if (key.length > 500 || records.length >= MAX_DRAFTS) continue;
        const text = super.get(key), t = this.targets.get(key), version = this.version(key);
        const record = {draft:text ? [key, text] : null, target:t ? [key, {rootID:t.rootID, taskID:t.taskID, runID:t.runID, employeeID:t.employeeID || "", memberName:t.memberName || "", ended:!!t.ended, reason:t.reason || ""}] : null, version:version > 0 ? [key, version] : null};
        const cost = [record.draft, record.target, record.version].reduce((sum, part) => sum + (part ? JSON.stringify(part).length + 1 : 0), 0);
        if (size + cost > MAX_BYTES) continue;
        records.unshift(record); size += cost;
      }
      const build = () => {
        const drafts = records.filter(r => r.draft).map(r => r.draft), targets = records.filter(r => r.target).map(r => r.target), versions = records.filter(r => r.version).map(r => r.version);
        return JSON.stringify({version:1, drafts, ...(targets.length ? {targets} : {}), ...(versions.length ? {versions} : {})});
      };
      let raw = build();
      while (raw.length > MAX_BYTES && records.length) { records.shift(); raw = build(); } // defensive; the budget above is an upper bound
      try { this.storage.setItem(DRAFT_KEY, raw); } catch { /* quota/private mode: keep the full live draft in memory */ }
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
