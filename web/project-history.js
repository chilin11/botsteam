// Project history has different authorities: the project task snapshot powers controls,
// while each conversation has its own replay cursor. Never advance one from another.
(function () {
  "use strict";
  class Snapshot {
    reset() { this.flight?.controller?.abort(); this.flight = null; }
    load(read, afterChange) {
      if (this.flight) {
        const f = this.flight;
        if (!afterChange) return f.promise;
        // Publish the first result; then reconcile changes concurrent with that GET.
        f.again = true;
        return f.promise.then(() => f.next);
      }
      const f = this.flight = {controller:typeof AbortController === "function" ? new AbortController() : null};
      f.promise = read(f.controller?.signal, () => this.flight === f).finally(() => {
        if (this.flight !== f) return;
        this.flight = null;
        if (f.again) f.next = this.load(read, false);
      });
      return f.promise;
    }
  }
  class Streams {
    constructor(options) { this.o = options; this.reset(); }
    reset() {
      this.main?.source.close(); this.member?.source.close(); clearTimeout(this.updateTimer);
      this.main = this.member = this.updateTimer = null; this.cursors = new Map(); this.ready = new Set();
    }
    // An explicitly inspected member may still be open while the main conversation changes.
    // At most one auxiliary stream, never an unscoped replay just for the inspector.
    inspect(project, conversation) {
      const wanted = this.main && this.main.project === project && this.main.conversation && conversation !== this.main.conversation ? conversation : "";
      if (this.member?.conversation === wanted) return;
      this.member?.source.close(); this.member = null;
      if (wanted) this.open("member", project, wanted);
    }
    select(project, conversation, force) {
      if (!force && this.main?.project === project && this.main.conversation === conversation && this.main.source.readyState !== 2) return;
      const previous = this.main;
      previous?.source.close(); this.member?.source.close(); this.member = null;
      this.open("main", project, conversation, !!previous);
    }
    open(slot, project, conversation, catchUp = false) {
      const primary = slot === "main", key = conversation; // reset() also resets all project projections
      const filter = conversation ? `&conversation_id=${encodeURIComponent(conversation)}${primary ? "&project_updates=1" : ""}` : "";
      // The known binding revision lets the server send a missed project_path_changed once.
      const binding = primary ? window.BotsTeamWorkspaceMissing?.knownRevision?.(project) || 0 : 0;
      const source = new EventSource(`/api/events?project_id=${encodeURIComponent(project)}${filter}&after_id=${this.cursors.get(key) || 0}${binding ? `&binding_revision=${binding}` : ""}`);
      const stream = this[slot] = {source, project, conversation};
      const current = () => this[slot] === stream && this.o.project() === project;
      const advance = id => { if (Number.isSafeInteger(id) && id > (this.cursors.get(key) || 0)) this.cursors.set(key,id); };
      let replay = true;
      if (primary) this.o.connect(this.ready.has(key));
      source.onerror = () => { if (current()) { replay = catchUp = true; if (primary) this.o.disconnected(); } };
      source.addEventListener("stream_ready", e => {
        if (!current()) return;
        try { advance(JSON.parse(e.data).after_id); } catch { /* older servers only signal readiness */ }
        this.ready.add(key); replay = false;
        if (primary) this.o.ready(catchUp);
        catchUp = false;
      });
      if (primary && conversation) source.addEventListener("project_update", () => {
        if (!current() || this.updateTimer) return;
        // This notification carries no event ID and must never advance a history cursor.
        this.updateTimer = setTimeout(() => { this.updateTimer = null; if (this.o.project() === project) this.o.update(); }, 100);
      });
      // A committed project rebind: named, project-scoped, never a history cursor.
      if (primary) source.addEventListener("project_path_changed", e => {
        if (!current()) return;
        try {
          const data = JSON.parse(e.data);
          if (data?.project_id === project || data?.absorbed_project_id === project) window.dispatchEvent(new CustomEvent("botsteam-project-path-changed", {detail:data}));
        } catch { /* malformed notification is ignored */ }
      });
      source.onmessage = e => {
        if (!current()) return;
        try {
          const ev = JSON.parse(e.data);
          if (ev.project_id && ev.project_id !== project || conversation && ev.conversation_id && ev.conversation_id !== conversation) return;
          if (this.o.event(ev, replay || !primary, !primary)) catchUp = true;
          advance(ev.id);
        } catch { /* malformed event is not a cursor */ }
      };
    }
  }
  class LoadState {
    constructor(projectID, conversations, paint) {
      this.projectID = projectID; this.conversations = conversations; this.paint = paint;
      this.tasks = this.events = false; this.arm();
    }
    arm() {
      clearTimeout(this.timer); this.slow = this.listError = this.taskError = false; this.finish();
      this.timer = setTimeout(() => { this.slow = true; this.finish(); this.paint(); }, 12000);
    }
    scope(cached) {
      clearTimeout(this.replayTimer); this.events = cached; this.finish();
      if (!cached) this.replayTimer = setTimeout(() => this.replayed(), 2500);
    }
    replayed() { if (!this.events) { this.events = true; this.finish(); this.paint(); } }
    finish() {
      this.status = this.tasks && this.events && this.conversations ? "ready" : this.taskError || this.listError ? "error" : this.slow ? "slow" : "loading";
      if (this.status === "ready") this.clear();
    }
    clear() { clearTimeout(this.timer); clearTimeout(this.replayTimer); }
  }
  window.BotsTeamProjectHistory = {Snapshot, Streams, LoadState};
})();
