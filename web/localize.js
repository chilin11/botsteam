// Display-only localization helpers used by app.js. Nothing here changes stored data.
(function () {
  "use strict";
  // Preset Bots keep their stored default name; while the user has not renamed
  // them, show the localized short name. Older default names still match.
  const presets = {
    bot_leader: { zh: "Leader", en: "Leader", names: ["Leader", "Leader (团队主管)"] },
    bot_architect: { zh: "架构师", en: "Architect", names: ["架构师", "系统架构师"] },
    bot_backend_senior: { zh: "高级后端", en: "Senior Backend", names: ["高级后端", "高级后端工程师"] },
    bot_backend_junior: { zh: "初级后端", en: "Junior Backend", names: ["初级后端", "初级后端工程师"] },
    bot_frontend: { zh: "高级前端", en: "Senior Frontend", names: ["高级前端", "前端工程师"] },
    bot_frontend_junior: { zh: "初级前端", en: "Junior Frontend", names: ["初级前端", "初级前端工程师"] },
    bot_reviewer: { zh: "代码审查", en: "Reviewer", names: ["代码审查", "代码审查员"] }
  };

  // Static markup writes accessible labels and tooltips as "中文 / English".
  // Show only the active language; keep the source so switching back works, but
  // treat any value a script has written since as the new source.
  const bilingual = /^(.*[\u3400-\u9fff].*?) \/ ([^\u3400-\u9fff]+)$/;
  function attributes(root, lang) {
    for (const attr of ["aria-label", "title", "placeholder"]) {
      const store = `data-i18n-source-${attr}`;
      root.querySelectorAll(`[${attr}]`).forEach(el => {
        const current = el.getAttribute(attr), saved = el.getAttribute(store);
        const savedParts = saved && bilingual.exec(saved);
        const source = savedParts && (current === savedParts[1] || current === savedParts[2]) ? saved : current;
        const parts = bilingual.exec(source);
        if (!parts) { if (saved) el.removeAttribute(store); return; }
        el.setAttribute(store, source);
        el.setAttribute(attr, lang === "en" ? parts[2] : parts[1]);
      });
    }
  }

  // Opt-in static text written as "中文 / English" (data-i18n-pair). Never applied to
  // arbitrary nodes: user and model text may legitimately contain " / ".
  function pairs(root, lang) {
    root.querySelectorAll("[data-i18n-pair]").forEach(el => {
      const saved = el.getAttribute("data-i18n-pair"), current = el.textContent;
      const savedParts = saved && bilingual.exec(saved);
      const source = savedParts && (current === savedParts[1] || current === savedParts[2]) ? saved : current;
      const parts = bilingual.exec(source);
      if (!parts) return; // a script has since written its own text
      el.setAttribute("data-i18n-pair", source);
      el.textContent = lang === "en" ? parts[2] : parts[1];
    });
  }

  window.BotsTeamLocalize = {
    presetName(employee, lang) {
      const preset = employee && presets[employee.id];
      return preset && preset.names.includes(employee.name) ? preset[lang === "en" ? "en" : "zh"] : "";
    },
    apply(root, lang) {
      attributes(root, lang);
      pairs(root, lang);
      const skillBody = root.getElementById?.("skill-body-input");
      if (skillBody) skillBody.placeholder = lang === "en" ? "## When to use\n...\n## Guidelines\n..." : "## 何时使用\n...\n## 要点\n...";
      // Self-rendering modules (notifications, etc.) refresh their text on this event.
      if (root === globalThis.document && typeof CustomEvent === "function") globalThis.dispatchEvent?.(new CustomEvent("botsteam-language", {detail:{language:lang === "en" ? "en" : "zh"}}));
    }
  };
})();
