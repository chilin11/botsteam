/* Restrained, one-shot UI motion. Effects are CSS-driven, never replay on re-render
   (callers mark only newly created nodes) and are skipped under prefers-reduced-motion. */
(function () {
  "use strict";
  const reduced = () => typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;

  // Mark a freshly created node; the class is removed after its own animation ends,
  // so later moves/re-renders of the same node do not animate again.
  function enter(el, variant = "rise") {
    if (!el || !el.classList || reduced()) return el;
    el.dataset.motion = variant;
    el.classList.add("motion-enter");
    let timer = 0;
    const done = () => {
      clearTimeout(timer);
      el.removeEventListener("animationend", onEnd);
      el.classList.remove("motion-enter");
      delete el.dataset.motion;
    };
    const onEnd = event => { if (event.target === el) done(); };
    el.addEventListener("animationend", onEnd);
    timer = setTimeout(done, 900);
    return el;
  }

  // Cross-fade colors while the theme tokens swap.
  let themeTimer = 0;
  function themeTransition() {
    if (reduced() || typeof document === "undefined") return;
    const root = document.documentElement;
    root.classList.add("theme-switching");
    clearTimeout(themeTimer);
    themeTimer = setTimeout(() => root.classList.remove("theme-switching"), 380);
  }

  window.BotsTeamMotion = { enter, themeTransition, reduced };
})();
