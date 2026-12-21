'use strict';
// Global "summon BotsTeam" shortcut: from any app, bring the window forward with the
// composer focused; pressing it again while BotsTeam is in front hides it. Only fixed
// presets are offered, so no arbitrary accelerator string reaches globalShortcut, and
// Control+Space stays free for macOS input-source switching.
const PRESETS = Object.freeze(['off', 'Control+Alt+Space', 'Alt+Space', 'CommandOrControl+Shift+Space']);
const DEFAULT_ACCELERATOR = 'Control+Alt+Space';
// On Windows Alt+Space opens every window's system menu; registering it globally would
// silently take that menu away from all apps, so it is not offered there.
const RESERVED = Object.freeze({ win32: Object.freeze(['Alt+Space']) });

function presetsFor(platform) {
  const reserved = RESERVED[platform] || [];
  return Object.freeze(PRESETS.filter(value => !reserved.includes(value)));
}

function createQuickEntry({ globalShortcut, getWindow, hideApp, send, load, save, platform = process.platform }) {
  const presets = presetsFor(platform);
  // A saved preset this platform does not offer (e.g. Alt+Space carried to Windows) falls back to the default.
  const saved = load();
  let accelerator = presets.includes(saved) ? saved : DEFAULT_ACCELERATOR;
  let registered = false;
  function toggle() {
    const win = getWindow();
    if (!win || win.isDestroyed()) return;
    if (win.isVisible() && !win.isMinimized() && win.isFocused()) { hideApp(win); return; }
    if (win.isMinimized()) win.restore();
    win.show();
    win.focus();
    send(win, 'focus-composer');
  }
  function apply(value) {
    if (registered) globalShortcut.unregister(accelerator);
    registered = false;
    accelerator = value;
    if (value !== 'off') {
      try { registered = globalShortcut.register(value, toggle) === true; } catch { registered = false; }
    }
    return state();
  }
  function state() { return { accelerator, registered, presets: [...presets] }; }
  return {
    start: () => apply(accelerator),
    // A shortcut another app already owns is kept as the choice but reported unregistered.
    set(value) {
      if (!presets.includes(value)) throw new Error('Unsupported shortcut');
      const next = apply(value);
      save(value);
      return next;
    },
    state,
    stop() { if (registered) globalShortcut.unregister(accelerator); registered = false; },
    toggle,
  };
}

module.exports = { createQuickEntry, presetsFor, PRESETS, DEFAULT_ACCELERATOR };
