// Small, visible choices instead of opaque native dropdowns. The hidden select
// remains the canonical form value for existing configuration validation.
(function () {
  "use strict";
  const controls = new Map();
  function refresh(id) {
    const select = document.getElementById(id), record = controls.get(id);
    if (!select || !record) return;
    const focused = record.host.contains(document.activeElement) ? document.activeElement?.dataset.value : null;
    record.host.replaceChildren();
    const values = Array.from(select.options);
    for (const option of values) {
      const button = document.createElement("button");
      button.type = "button"; button.className = "choice-button"; button.dataset.value = option.value;
      button.textContent = option.textContent; button.disabled = select.disabled || option.disabled;
      button.setAttribute("role", "radio"); button.setAttribute("aria-checked", String(select.value === option.value));
      button.tabIndex = select.value === option.value || (!select.value && option === values[0]) ? 0 : -1;
      button.addEventListener("click", () => {
        if (select.disabled || option.disabled) return;
        select.value = option.value; select.dispatchEvent(new Event("change", {bubbles:true})); refresh(id);
        controls.get(id).host.querySelectorAll("button").forEach(el => { if (el.dataset.value === select.value) el.focus(); });
      });
      button.addEventListener("keydown", event => {
        const direction = ["ArrowRight", "ArrowDown"].includes(event.key) ? 1 : ["ArrowLeft", "ArrowUp"].includes(event.key) ? -1 : 0;
        if (!direction && !["Home", "End"].includes(event.key)) return;
        event.preventDefault(); event.stopPropagation();
        const buttons = Array.from(record.host.querySelectorAll("button:not(:disabled)"));
        const index = buttons.indexOf(button), next = event.key === "Home" ? buttons[0] : event.key === "End" ? buttons.at(-1) : buttons[(index + direction + buttons.length) % buttons.length];
        next?.click();
      });
      record.host.appendChild(button);
    }
    if (focused !== null) record.host.querySelectorAll("button").forEach(el => { if (el.dataset.value === focused) el.focus(); });
  }
  function init() {
    document.querySelectorAll("select[data-choice]").forEach(select => {
      if (controls.has(select.id)) return;
      const host = document.createElement("div"); host.className = `choice-group choice-${select.dataset.choice}`; host.id = `${select.id}-choices`;
      host.setAttribute("role", "radiogroup");
      const label = document.querySelector(`label[for="${select.id}"]`);
      if (label) { label.id ||= `${select.id}-label`; host.setAttribute("aria-labelledby", label.id); }
      else host.setAttribute("aria-label", select.getAttribute("aria-label") || select.id);
      select.hidden = true; select.insertAdjacentElement("afterend", host); controls.set(select.id, {host});
      select.addEventListener("change", () => refresh(select.id));
      new MutationObserver(() => refresh(select.id)).observe(select, {childList:true, subtree:true, attributes:true, attributeFilter:["disabled"]});
      refresh(select.id);
    });
  }
  // Programmatic .value writes do not emit change and are not observed by
  // MutationObserver. Keep one explicit, side-effect-free path for form loads.
  function setValue(id, value) {
    const select = document.getElementById(id);
    if (!select) return;
    select.value = value;
    refresh(id);
  }
  window.BotsTeamChoices = {init, refresh, setValue, refreshAll: () => controls.forEach((_, id) => refresh(id))};
})();
