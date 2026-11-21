// Restore local reading preferences before CSS/first paint; never changes window zoom.
(function () {
  "use strict";
  const key = "botsteam_typography";
  const defaults = Object.freeze({ family: "system", chatSize: 13, codeSize: 12 });
  const fonts = Object.freeze({
    system: "",
    sans: 'Arial, "PingFang SC", "Microsoft YaHei", sans-serif',
    serif: 'Georgia, "Songti SC", SimSun, serif'
  });
  const size = (value, fallback, min, max) => {
    if ((typeof value !== "number" && typeof value !== "string") || String(value).trim() === "") return fallback;
    const number = Number(value);
    return Number.isFinite(number) ? Math.min(max, Math.max(min, Math.round(number))) : fallback;
  };
  function normalize(value) {
    value = value && typeof value === "object" ? value : {};
    return {
      family: Object.hasOwn(fonts, value.family) ? value.family : defaults.family,
      chatSize: size(value.chatSize, defaults.chatSize, 12, 22),
      codeSize: size(value.codeSize, defaults.codeSize, 10, 20)
    };
  }
  let current = defaults;
  function apply(value, persist = true) {
    current = Object.freeze(normalize(value));
    const style = document.documentElement.style;
    style.setProperty("--chat-font-offset", `${current.chatSize - defaults.chatSize}px`);
    style.setProperty("--code-font-offset", `${current.codeSize - defaults.codeSize}px`);
    if (current.family === "system") style.removeProperty("--font-sans");
    else style.setProperty("--font-sans", fonts[current.family]);
    let saved = true;
    if (persist) { try { localStorage.setItem(key, JSON.stringify(current)); } catch { saved = false; } }
    return saved;
  }
  try { current = normalize(JSON.parse(localStorage.getItem(key))); } catch { /* Invalid/unavailable storage uses defaults. */ }
  apply(current, false);
  function mount() {
    const family = document.getElementById("appearance-font-family");
    const chat = document.getElementById("appearance-chat-size");
    const code = document.getElementById("appearance-code-size");
    const warning = document.getElementById("appearance-storage-warning");
    if (!family || !chat || !code) return;
    const sync = () => {
      if (window.BotsTeamChoices) window.BotsTeamChoices.setValue(family.id, current.family);
      else family.value = current.family;
      for (const [input, value] of [[chat, current.chatSize], [code, current.codeSize]]) {
        input.value = String(value);
        document.getElementById(`${input.id}-value`).textContent = `${value} px`;
      }
    };
    const update = patch => { const saved = apply({ ...current, ...patch }); if (warning) warning.hidden = saved; sync(); };
    family.addEventListener("change", () => update({ family: family.value }));
    chat.addEventListener("input", () => update({ chatSize: chat.value }));
    code.addEventListener("input", () => update({ codeSize: code.value }));
    document.getElementById("btn-appearance-reset")?.addEventListener("click", () => {
      update(defaults);
      window.BotsTeamTheme.apply("dark");
      if (window.BotsTeamChoices) window.BotsTeamChoices.setValue("appearance-theme", "dark");
      else document.getElementById("appearance-theme").value = "dark";
    });
    sync();
  }
  window.BotsTeamTypography = Object.freeze({ apply, mount, defaults, preference: () => current });
})();
