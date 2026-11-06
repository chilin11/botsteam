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

  window.BotsTeamMotion = { enter, reduced };
})();
