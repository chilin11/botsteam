// Long settled replies fold to a readable height with an explicit "Show full reply".
// Presentation only: the full text stays in the DOM (copy, search, find-in-page) and
// streaming replies are never folded, so nothing is truncated or hidden while it arrives.
(function () {
  const FOLD_ABOVE = 720, expanded = new Set();
  const label = (english, open) => open ? (english ? "Collapse" : "收起") : (english ? "Show full reply" : "展开全文");
  function toggleFor(target) {
    let button = target._foldToggle;
    if (!button) {
      button = document.createElement("button");
      button.type = "button"; button.className = "reply-fold-toggle"; button.hidden = true;
      button.addEventListener("click", () => {
        const key = target._foldKey; if (!key) return;
        if (expanded.has(key)) expanded.delete(key); else expanded.add(key);
        measure(target);
      });
      target.after(button); target._foldToggle = button;
    }
    return button;
  }
  function measure(target) {
    const button = toggleFor(target), open = expanded.has(target._foldKey);
    if (!target._foldSettled) { target.classList.remove("reply-folded"); button.hidden = true; return; }
    const tall = target.scrollHeight > FOLD_ABOVE;
    target.classList.toggle("reply-folded", tall && !open);
    button.hidden = !tall; button.textContent = label(target._foldEnglish, open);
    button.setAttribute("aria-expanded", String(open));
  }
  // key identifies the reply (task/message); settled=false unfolds it immediately.
  function apply(target, { key, settled, english } = {}) {
    if (!target || !key) return;
    target._foldKey = key; target._foldSettled = !!settled; target._foldEnglish = !!english;
    if (!settled) { measure(target); return; }
    const run = () => { if (target.isConnected) measure(target); };
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(run); else run();
  }
  window.BotsTeamReplyFold = { apply, FOLD_ABOVE };
})();
