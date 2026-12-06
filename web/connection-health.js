// Probe-first + foreground race reconnect guard for SSE / Remote Access.
// Avoids tearing down healthy connections on spurious OS offline signals (e.g. loopback).
(function () {
  "use strict";

  class ConnectionHealth {
    constructor(options = {}) {
      this.o = options;
      this.probing = false;
      this.lastHealthyAt = Date.now();
    }

    markHealthy() {
      this.lastHealthyAt = Date.now();
    }

    async probe(timeoutMs = 2500) {
      const controller = typeof AbortController === "function" ? new AbortController() : null;
      const timer = controller ? setTimeout(() => controller.abort(), timeoutMs) : null;
      try {
        const res = await (this.o.fetch || fetch)("/api/health", {
          method: "GET",
          cache: "no-store",
          signal: controller?.signal
        });
        if (res && res.ok) {
          this.markHealthy();
          return true;
        }
        return false;
      } catch {
        return false;
      } finally {
        if (timer) clearTimeout(timer);
      }
    }

    // On foreground resume or network change: probe existing health first; only
    // trigger reconnect if the existing stream is not open or fails health probe.
    async checkAndRecover() {
      if (this.probing) return "busy";
      this.probing = true;
      try {
        const healthy = await this.probe(2500);
        const streamOpen = !!this.o.isStreamOpen?.();
        if (healthy && streamOpen) {
          return "kept";
        }
        if (healthy && !streamOpen) {
          this.o.reconnect?.();
          return "reconnected";
        }
        // Unhealthy probe: do not immediately thrash; let single retry owner reconnect.
        this.o.reconnect?.();
        return "probe_failed";
      } finally {
        this.probing = false;
      }
    }

    bind() {
      if (this._bound || typeof window === "undefined") return;
      this._bound = true;
      document.addEventListener("visibilitychange", () => {
        if (document.visibilityState === "visible") this.checkAndRecover();
      });
      window.addEventListener("online", () => this.checkAndRecover());
      // On OS 'offline', verify via probe before declaring dead (loopback false positives).
      window.addEventListener("offline", () => {
        this.probe(1500).then(ok => { if (!ok) this.o.onOffline?.(); });
      });
    }
  }

  window.BotsTeamConnectionHealth = { ConnectionHealth };
})();
