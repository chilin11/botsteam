// App-level commands shared by keyboard shortcuts and the desktop menu.
// Defaults follow PI-Desktop: ⌘N new chat, ⌘O open folder, ⌘, settings, ⌘K quick jump,
// ⌘⇧F search chats, ⌘⇧K next chat that needs me, ⌘B sidebar, ⌘J workbench, ⌘. stop
// (Ctrl instead of ⌘ on non-Apple keyboards; labels via BotsTeamLocalize.shortcut).
// Control commands only press existing visible controls, so every guard (busy state,
// unsaved edits, confirmations) still applies. quick-jump and next-attention run the
// handlers app.js registers; until then they leave the key alone.
(function () {
  "use strict";
  // Not a layout check: ⌘N/⌘K must still work while the sidebar is collapsed.
  const visible = el => !!el?.isConnected && !el.disabled && !el.closest("[hidden]");
  const byId = id => document.getElementById(id);
  const press = el => { if (!visible(el)) return false; el.click(); return true; };
  const CONTROLS = {
    "new-conversation": () => document.querySelector(".conversation-new"),
    "open-project": () => byId("btn-new-project"),
    "settings": () => byId("btn-sidebar-settings"),
    "search": () => byId("btn-history-search"),
    "toggle-sidebar": () => byId("btn-sidebar-toggle"),
    "toggle-workbench": () => byId("btn-context-files"),
    // The visible single-chat stop wins over the team stop button.
    "stop": () => [byId("btn-stop-current"), document.querySelector("#btn-send-stop.btn-stop")].find(visible),
  };
  const HANDLED = ["quick-jump", "next-attention"];
  const handlers = Object.create(null);
  const COMMANDS = {
    ...Object.fromEntries(Object.entries(CONTROLS).map(([name, control]) => [name, () => press(control())])),
    // Global summon shortcut (desktop only): land in the current chat's input, draft intact.
    "focus-composer": () => { const input = byId("chat-input-text"); if (!visible(input) || input.readOnly) return false; input.focus(); input.setSelectionRange?.(input.value.length, input.value.length); return true; },
    ...Object.fromEntries(HANDLED.map(name => [name, () => !!handlers[name] && handlers[name]() !== false])),
  };
  // Lowercase key → command; all require ⌘ (Apple keyboards) / Ctrl (others).
  const KEYS = {n:"new-conversation", o:"open-project", ",":"settings", k:"quick-jump", b:"toggle-sidebar", j:"toggle-workbench", ".":"stop"};
  const SHIFT_KEYS = {f:"search", k:"next-attention"};
  // Another modal surface owns the keyboard; only stop still reaches the chat beneath it.
  const modalOpen = () => !!document.querySelector("dialog[open], .grok-modal-overlay.active");

  function run(name) {
    const command = COMMANDS[name];
    if (!command) return false;
    if (name !== "stop" && modalOpen()) return false;
    return command();
  }
  // Whether the command would do something right now (used to list commands, never runs them).
  function available(name) {
    if (CONTROLS[name]) return visible(CONTROLS[name]());
    if (HANDLED.includes(name)) return !!handlers[name];
    return name === "focus-composer" && visible(byId("chat-input-text")) && !byId("chat-input-text").readOnly;
  }
  // app.js plugs in quick-jump / next-attention; returns an unregister function.
  function register(name, handler) {
    if (!HANDLED.includes(name) || typeof handler !== "function") throw new Error(`Unknown command handler: ${name}`);
    handlers[name] = handler;
    return () => { if (handlers[name] === handler) delete handlers[name]; };
  }
  function shortcut(event, mac) {
    if (event.defaultPrevented || event.isComposing || event.keyCode === 229 || event.repeat || event.altKey) return "";
    if (mac ? (!event.metaKey || event.ctrlKey) : (!event.ctrlKey || event.metaKey)) return "";
    return (event.shiftKey ? SHIFT_KEYS : KEYS)[String(event.key || "").toLowerCase()] || "";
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
  window.BotsTeamAppCommands = Object.freeze({run, available, register, press, visible, shortcut, init, commands:Object.keys(COMMANDS)});
  if (typeof document !== "undefined" && document.readyState) init();
})();
