// Display-only localization helpers used by app.js. Nothing here changes stored data.
(function () {
  "use strict";
  // Match only actual seeded names for this ID. An English display translation
  // was never a stored default; an identical user-entered name stays untouched.
  const presets = {
    bot_leader: { zh: "协调", en: "Coordinator", names: ["Leader", "Leader (团队主管)", "协调员"] },
    bot_architect: { zh: "架构", en: "Architect", names: ["系统架构师", "架构师"] },
    bot_designer: { zh: "设计", en: "Designer", names: [] },
    bot_researcher: { zh: "调研", en: "Researcher", names: [] },
    bot_frontend: { zh: "前端", en: "Frontend", names: ["前端开发", "高级前端", "前端工程师", "进阶前端"] },
    bot_backend_senior: { zh: "后端", en: "Backend", names: ["后端开发", "高级后端", "高级后端工程师", "进阶后端"] },
    bot_tester: { zh: "测试", en: "Tester", names: [] },
    bot_reviewer: { zh: "审查", en: "Reviewer", names: ["代码审查员", "代码审查"] }
  };

  // Capture pairs from the static markup before app.js renders user data.
  // A title like "阿明 / Alex" can be a single custom name, not a translation.
  const bilingual = /^(.*[\u3400-\u9fff].*?) \/ ([^\u3400-\u9fff]+)$/;
  // Shortcut hints follow the keyboard in use (not the BotsTeam host): ⌘ on Apple
  // devices, Ctrl elsewhere. "⌘/Ctrl+Enter" style hints already name both.
  const nav = globalThis.navigator, apple = /Mac|iPhone|iPad/.test(nav?.platform || nav?.userAgent || "");
  const shortcut = text => apple ? String(text) : String(text).replace(/⌘(?=[^\s/])/g, "Ctrl+");
  const sources = new WeakMap();
  function capture(root) {
    const entries = [];
    for (const attr of ["aria-label", "title", "placeholder", null]) {
      for (const el of root.querySelectorAll(attr ? `[${attr}]` : "[data-i18n-pair]")) {
        let original = attr ? el.getAttribute(attr) : el.textContent;
        if (attr && !apple && original.includes("⌘")) el.setAttribute(attr, original = shortcut(original));
        const parts = bilingual.exec(original);
        if (parts) entries.push({el, attr, original, zh: parts[1], en: parts[2]});
      }
    }
    sources.set(root, entries);
    return entries;
  }
  if (globalThis.document?.querySelectorAll) capture(document);
  function applyStatic(root, lang) {
    for (const {el, attr, original, zh, en} of sources.get(root) || capture(root)) {
      const current = attr ? el.getAttribute(attr) : el.textContent;
      if (current !== original && current !== zh && current !== en) continue; // now owned by a script
      const value = lang === "en" ? en : zh;
      if (attr) el.setAttribute(attr, value); else el.textContent = value;
    }
  }

  window.BotsTeamLocalize = {
    shortcut,
    presetName(employee, lang) {
      const preset = employee && Object.hasOwn(presets, employee.id) && presets[employee.id];
      return preset && (employee.name === preset.zh || preset.names.includes(employee.name)) ? preset[lang === "en" ? "en" : "zh"] : "";
    },
    // The server recognizes exact seed instructions. Never infer copy from a name or duty.
    presetCopy(employee, lang) {
      const copy = employee?.preset_copy, key = lang === "en" ? "en" : "zh";
      if (!employee?.id || typeof copy?.instructions?.zh !== "string" || employee.instructions !== copy.instructions.zh) return null;
      const summary = copy.summary?.[key], instructions = copy.instructions?.[key];
      return typeof summary === "string" && typeof instructions === "string" ? { summary, instructions } : null;
    },
    apply(root, lang) {
      applyStatic(root, lang);
      const skillBody = root.getElementById?.("skill-body-input");
      if (skillBody) skillBody.placeholder = lang === "en" ? "## When to use\n...\n## Guidelines\n..." : "## 何时使用\n...\n## 要点\n...";
      // Self-rendering modules (notifications, etc.) refresh their text on this event.
      if (root === globalThis.document && typeof CustomEvent === "function") globalThis.dispatchEvent?.(new CustomEvent("botsteam-language", {detail:{language:lang === "en" ? "en" : "zh"}}));
    }
  };
})();
