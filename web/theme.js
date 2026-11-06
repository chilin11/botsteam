// Parser-blocking: restore the theme before styles/first paint. No network or model calls.
(function () {
  "use strict";
  const root = document.documentElement;
  const valid = value => ["dark", "light", "system"].includes(value) ? value : "dark";
  let preference = "dark", frame = 0;
  const system = typeof matchMedia === "function" ? matchMedia("(prefers-color-scheme: dark)") : null;
  try { preference = valid(localStorage.getItem("botsteam_theme")); } catch { /* Storage can be unavailable. */ }
  function syncHost() {
    const handler = window.webkit?.messageHandlers?.setAppTheme;
    if (handler) Promise.resolve(handler.postMessage({ theme: preference, resolved: root.dataset.theme })).catch(() => {});
  }
  function apply(value, persist = true) {
    preference = valid(value);
    const next = preference === "system" ? (system?.matches ? "dark" : "light") : preference;
    if (root.dataset.theme !== next) {
      cancelAnimationFrame(frame);
      root.classList.add("theme-switching");
      root.dataset.theme = next;
      // Resolve all tokens with transitions suppressed, then keep suppression
      // through the first painted frame. Rapid switches replace the pending frame.
      getComputedStyle(root).backgroundColor;
      frame = requestAnimationFrame(() => {
        frame = requestAnimationFrame(() => root.classList.remove("theme-switching"));
      });
    }
    if (persist) { try { localStorage.setItem("botsteam_theme", preference); } catch { /* Session-only theme. */ } }
    syncHost();
    return preference;
  }
  function ready() {
    requestAnimationFrame(() => requestAnimationFrame(() => {
      document.querySelectorAll?.(".motion-enter, .grok-hero-card > *, .team-plan, .turn-usage, .turn-changes, .task-delivery, .todo-dock, .approval-card")?.forEach(el => el.classList.add("startup-settled"));
      root.classList.remove("app-starting");
      root.dataset.uiReady = "true";
      const handler = window.webkit?.messageHandlers?.appUIReady;
      if (handler) Promise.resolve(handler.postMessage()).catch(() => {});
    }));
  }
  window.BotsTeamTheme = { apply, ready, preference: () => preference, syncHost };
  apply(preference, false);
  system?.addEventListener("change", () => { if (preference === "system") apply(preference, false); });
  window.addEventListener("DOMContentLoaded", syncHost, { once: true });
})();
