'use strict';
// Windows replacement for the renderer's native confirm()/alert() (see preload.cjs).
// Electron's renderer JS dialog leaves the page blurred on Windows after it closes:
// the window and webContents report focus but document.hasFocus() stays false, so a
// clicked input shows no caret or :focus until the window is re-activated. A message
// box owned by the window and shown from the main process returns focus correctly.
// The reply is asynchronous (the main process keeps serving the browser host and
// bridge); only the renderer waits, as with the built-in dialog.
const MAX_MESSAGE = 4000;

function dialogOptions(value, language) {
  const kind = value?.kind === 'alert' ? 'alert' : value?.kind === 'confirm' ? 'confirm' : '';
  if (!kind) return null;
  let message = typeof value.message === 'string' ? value.message : '';
  if (message.length > MAX_MESSAGE) message = message.slice(0, MAX_MESSAGE) + '…';
  const en = language === 'en';
  const ok = en ? 'OK' : '确定', cancel = en ? 'Cancel' : '取消';
  return kind === 'confirm'
    ? { type: 'question', title: 'BotsTeam', message, buttons: [ok, cancel], defaultId: 0, cancelId: 1, noLink: true }
    : { type: 'info', title: 'BotsTeam', message, buttons: [ok], defaultId: 0, cancelId: 0, noLink: true };
}

// installNativeDialogs({ ipcMain, dialog, window(), trusted(event), language() })
function installNativeDialogs({ ipcMain, dialog, window, trusted, language }) {
  let open = false;
  ipcMain.on('botsteam:native-dialog', (event, value) => {
    // Untrusted senders, a closed window or a re-entrant call answer "Cancel".
    const reply = value => { try { event.returnValue = value; } catch { /* Renderer gone. */ } };
    const win = window(), options = trusted(event) && dialogOptions(value, language());
    if (!options || !win || win.isDestroyed() || open) { reply(false); return; }
    const confirm = options.buttons.length === 2;
    open = true;
    dialog.showMessageBox(win, options)
      .then(result => reply(confirm ? result.response === 0 : true), () => reply(false))
      .finally(() => {
        open = false;
        // The box is owned by the window; make sure the page itself is focused again.
        if (!win.isDestroyed() && win.isFocused() && !win.webContents.isDestroyed()) win.webContents.focus();
      });
  });
}

module.exports = { dialogOptions, installNativeDialogs, MAX_MESSAGE };
