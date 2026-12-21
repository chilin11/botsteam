// Settings row for the desktop-only global summon shortcut (desktop/quick-entry.cjs).
// Absent outside the Electron app; only fixed presets cross the bridge.
(function () {
  "use strict";
  const LABELS = {
    off: ["关闭", "Off"],
    "Control+Alt+Space": ["⌃⌥空格", "⌃⌥Space"],
    "Alt+Space": ["⌥空格", "⌥Space"],
    "CommandOrControl+Shift+Space": ["⌘⇧空格", "⌘⇧Space"],
  };
  const apple = /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent || "");
  const label = (value, en) => {
    const text = (LABELS[value] || [value, value])[en ? 1 : 0];
    return apple ? text : text.replace("⌘", "Ctrl+").replace("⌃", "Ctrl+").replace("⌥", "Alt+").replace("⇧", "Shift+");
  };
  function mount(container, bridge) {
    if (!container || !bridge) return;
    const { node } = window.BotsTeamDom;
    let state = null, error = "", busy = false;
    let language = localStorage.getItem("botsteam_lang") || (navigator.language.startsWith("zh") ? "zh" : "en");
    const english = () => language === "en";
    const text = (zh, en) => english() ? en : zh;
    function render() {
      const row = node("div", "setting-row"), copy = node("div"), select = node("select", "grok-select");
      const title = node("label", "", text("全局唤起", "Summon shortcut"));
      title.htmlFor = select.id = "quick-entry-shortcut";
      let hint = text("在任何应用中按下，打开 BotsTeam 并定位到当前会话的输入框，草稿保留；BotsTeam 在最前时再按一次会隐藏。", "From any app, bring BotsTeam forward with the current chat's input focused, draft kept. Press again while BotsTeam is in front to hide it.");
      if (error) hint = error;
      else if (state && state.accelerator !== "off" && !state.registered) hint = text("该快捷键已被其他应用或系统占用，未生效。请换一个。", "Another app or the system already uses this shortcut, so it is not active. Choose another.");
      const status = node("p", "field-hint", hint);
      status.setAttribute("role", "status");
      copy.append(title, status);
      for (const value of state?.presets || []) {
        const option = node("option", "", label(value, english()));
        option.value = value;
        select.append(option);
      }
      select.value = state?.accelerator || "";
      select.disabled = busy || !state;
      select.addEventListener("change", () => change(select.value));
      row.append(copy, select);
      container.replaceChildren(row);
      container.hidden = false;
    }
    async function request(value) {
      const reply = await bridge.postMessage(value);
      if (!reply || typeof reply.accelerator !== "string" || typeof reply.registered !== "boolean" || !Array.isArray(reply.presets)) throw new Error("invalid");
      return reply;
    }
    async function change(value) {
      if (busy || !state || value === state.accelerator) return;
      busy = true; error = ""; render();
      try { state = await request({ accelerator: value }); }
      catch { error = text("未能保存快捷键，原设置保持不变。", "Could not save the shortcut; the previous setting is unchanged."); }
      busy = false; render();
    }
    request({}).then(reply => { state = reply; render(); }, () => { error = text("无法读取快捷键设置。", "Could not read the shortcut setting."); render(); });
    window.addEventListener("botsteam-language", event => { language = event.detail?.language === "en" ? "en" : "zh"; render(); });
  }
  window.BotsTeamQuickEntry = Object.freeze({ mount, label });
  const start = () => mount(document.getElementById("quick-entry-settings"), window.webkit?.messageHandlers?.quickEntry);
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", start, { once: true });
  else start();
})();
