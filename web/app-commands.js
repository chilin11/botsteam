// App-level commands shared by keyboard shortcuts and the desktop menu.
// Defaults follow PI-Desktop: ⌘N new chat, ⌘O open folder, ⌘, settings, ⌘K search,
// ⌘B sidebar, ⌘J workbench, ⌘. stop (Ctrl instead of ⌘ on non-Apple keyboards; labels via BotsTeamLocalize.shortcut). Commands only press existing visible
// controls, so every guard (busy state, unsaved edits, confirmations) still applies.
(function () {
  "use strict";
  // Not a layout check: ⌘N/⌘K must still work while the sidebar is collapsed.
  const visible = el => !!el?.isConnected && !el.disabled && !el.closest("[hidden]");
  const byId = id => document.getElementById(id);
  const press = el => { if (!visible(el)) return false; el.click(); return true; };
  const COMMANDS = {
    "new-conversation": () => press(document.querySelector(".conversation-new")),
    "open-project": () => press(byId("btn-new-project")),
    "settings": () => press(byId("btn-sidebar-settings")),
    "search": () => press(byId("btn-history-search")),
    "toggle-sidebar": () => press(byId("btn-sidebar-toggle")),
    "toggle-workbench": () => press(byId("btn-context-files")),
    "stop": () => press(byId("btn-stop-current")) || press(document.querySelector("#btn-send-stop.btn-stop")),
  };
  // Lowercase key (or code for punctuation) → command; all require ⌘ (Apple keyboards) / Ctrl (others).
  const KEYS = {n:"new-conversation", o:"open-project", ",":"settings", k:"search", b:"toggle-sidebar", j:"toggle-workbench", ".":"stop"};
  // Another modal surface owns the keyboard; only stop still reaches the chat beneath it.
  const modalOpen = () => !!document.querySelector("dialog[open], .grok-modal-overlay.active");

  function run(name) {
    const command = COMMANDS[name];
    if (!command) return false;
    if (name !== "stop" && modalOpen()) return false;
    return command();
  }
  function shortcut(event, mac) {
    if (event.defaultPrevented || event.isComposing || event.keyCode === 229 || event.repeat || event.altKey || event.shiftKey) return "";
    if (mac ? (!event.metaKey || event.ctrlKey) : (!event.ctrlKey || event.metaKey)) return "";
    return KEYS[String(event.key || "").toLowerCase()] || "";
  }
  function init(root = window, now = () => Date.now()) {
    const mac = /Mac|iPhone|iPad/.test(root.navigator?.platform || root.navigator?.userAgent || "");
    let last = {name:"", at:0};
    root.addEventListener("keydown", event => {
      const name = shortcut(event, mac);
      // Claim the key only when the command really ran, so native behavior stays otherwise.
      if (name && run(name)) { event.preventDefault(); last = {name, at:now()}; }
    });
    // On macOS the native menu also owns these key equivalents; if it fires for the same
    // key press the page already handled, drop it so toggles never flip twice.
    root.addEventListener("botsteam-command", event => {
      const name = String(event.detail || "");
      if (name === last.name && now() - last.at < 400) return;
      run(name);
    });
  }
  window.BotsTeamAppCommands = Object.freeze({run, shortcut, init, commands:Object.keys(COMMANDS)});
  if (typeof document !== "undefined" && document.readyState) init();
})();
