'use strict';
const { contextBridge, ipcRenderer } = require('electron');
// No ipcRenderer, generic invoke, filesystem, environment or host token is exposed.
if (process.isMainFrame) {
  window.addEventListener('DOMContentLoaded', () => {
    document.documentElement.dataset.desktopPlatform = process.platform;
  }, { once: true });
  contextBridge.exposeInMainWorld('webkit', { messageHandlers: {
    chooseProjectDirectory: { postMessage: value => ipcRenderer.invoke('botsteam:choose-directory', value) },
    chooseSSHIdentityFile: { postMessage: value => ipcRenderer.invoke('botsteam:choose-ssh-identity', value) },
    setAppLanguage: { postMessage: value => ipcRenderer.invoke('botsteam:set-language', value) },
    setAppTheme: { postMessage: value => ipcRenderer.invoke('botsteam:set-theme', value) },
    appUIReady: { postMessage: () => ipcRenderer.invoke('botsteam:ui-ready') },
    copyRemoteAccessToken: { postMessage: value => ipcRenderer.invoke('botsteam:copy-remote-token', value) },
    copyRemoteConnection: { postMessage: value => ipcRenderer.invoke('botsteam:copy-remote-connection', value) },
    saveConversationExport: { postMessage: value => ipcRenderer.invoke('botsteam:save-conversation-export', value) },
    browserPanel: { postMessage: value => ipcRenderer.invoke('botsteam:browser-panel', value) },
    webLinkMenu: { postMessage: value => ipcRenderer.invoke('botsteam:web-link-menu', value) },
    openWebExternal: { postMessage: value => ipcRenderer.invoke('botsteam:open-web-external', value) },
    fileLinkMenu: { postMessage: value => ipcRenderer.invoke('botsteam:file-link-menu', value) },
    fileAction: { postMessage: value => ipcRenderer.invoke('botsteam:file-action', value) },
  } });
  // Windows: a renderer-native confirm()/alert() leaves the page blurred after it closes
  // (document.hasFocus() false while the window and webContents stay focused), so the
  // next clicked input gets no caret or :focus until the window is re-activated. A
  // message box owned by the window, shown by the main process, restores focus. Same
  // synchronous contract; only the message text crosses, and the answer is a boolean.
  if (process.platform === 'win32') {
    const show = (kind, message) => ipcRenderer.sendSync('botsteam:native-dialog', { kind, message: message === undefined ? '' : String(message) });
    contextBridge.exposeInMainWorld('botsteamNativeDialog', Object.freeze({
      confirm: message => show('confirm', message) === true,
      alert: message => { show('alert', message); },
    }));
    contextBridge.executeInMainWorld({
      func: () => {
        const dialogs = window.botsteamNativeDialog;
        window.confirm = function confirm(message) { return dialogs.confirm(message === undefined ? '' : String(message)); };
        window.alert = function alert(message) { dialogs.alert(message === undefined ? '' : String(message)); };
      },
    });
  }
  ipcRenderer.on('botsteam:browser-state', (_event, state) => {
    // Structured arguments, not interpolated JavaScript or HTML.
    contextBridge.executeInMainWorld({
      func: detail => window.dispatchEvent(new CustomEvent('botsteam-browser-state', { detail })),
      args: [state],
    });
  });
  ipcRenderer.on('botsteam:download-state', (_event, state) => {
    contextBridge.executeInMainWorld({
      func: detail => window.dispatchEvent(new CustomEvent('botsteam-download-state', { detail })),
      args: [state],
    });
  });
  // Structured system notifications only: status enum + opaque references. Main
  // builds all visible text and re-checks the sender on every call.
  contextBridge.exposeInMainWorld('botsteamNotifications', Object.freeze({
    show: value => ipcRenderer.invoke('botsteam:notification-show', value),
    close: value => ipcRenderer.invoke('botsteam:notification-close', value),
    windowState: () => ipcRenderer.invoke('botsteam:notification-window'),
    setDownloadSetting: value => ipcRenderer.invoke('botsteam:notification-download-setting', value),
  }));
  ipcRenderer.on('botsteam:notification-open', (_event, value) => {
    if (typeof value?.server_id !== 'string' || typeof value?.id !== 'string') return;
    contextBridge.executeInMainWorld({
      func: detail => window.dispatchEvent(new CustomEvent('botsteam-notification-open', { detail })),
      args: [{ server_id: value.server_id, id: value.id }],
    });
  });
  ipcRenderer.on('botsteam:notification-window-changed', (_event, value) => {
    contextBridge.executeInMainWorld({
      func: detail => window.dispatchEvent(new CustomEvent('botsteam-notification-window', { detail })),
      args: [{ foreground: value?.foreground === true, recent_input: value?.recent_input === true, supported: value?.supported === true }],
    });
  });
  const commands = new Set(['new-conversation', 'open-project', 'settings', 'search', 'toggle-sidebar', 'toggle-workbench', 'stop']);
  ipcRenderer.on('botsteam:command', (_event, name) => {
    if (!commands.has(name)) return;
    contextBridge.executeInMainWorld({
      func: detail => window.dispatchEvent(new CustomEvent('botsteam-command', { detail })),
      args: [name],
    });
  });
}
