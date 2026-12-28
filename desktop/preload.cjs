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
    quickEntry: { postMessage: value => ipcRenderer.invoke('botsteam:quick-entry', value) },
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
  // One terminal element-picker result per request. Only the known fields cross,
  // rebuilt as plain data; the sample is bounded and re-validated by the page.
  const pickID = value => typeof value === 'string' && /^[a-f0-9]{32}$/.test(value);
  ipcRenderer.on('botsteam:browser-pick', (_event, value) => {
    if (!value || !pickID(value.scope) || !pickID(value.request_id) || !['picked', 'cancelled', 'error'].includes(value.status)) return;
    const detail = { scope: value.scope, request_id: value.request_id, status: value.status,
      host_epoch: typeof value.host_epoch === 'string' && /^[a-f0-9]{1,64}$/.test(value.host_epoch) ? value.host_epoch : '',
      reason: typeof value.reason === 'string' && /^[a-z_]{1,32}$/.test(value.reason) ? value.reason : '' };
    if (value.status === 'picked') {
      let json = '';
      try { json = JSON.stringify(value.sample) || ''; } catch { /* rejected below */ }
      if (json[0] === '{' && new TextEncoder().encode(json).length <= 2048) detail.sample = JSON.parse(json);
      else { detail.status = 'error'; detail.reason = 'too_large'; }
    }
    contextBridge.executeInMainWorld({
      func: detail => window.dispatchEvent(new CustomEvent('botsteam-browser-pick', { detail })),
      args: [detail],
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
  // macOS menu bar status: a yes/no setting, one bounded snapshot at a time, and menu
  // clicks coming back as references the page verifies before it navigates.
  if (process.platform === 'darwin') {
    contextBridge.exposeInMainWorld('botsteamTray', Object.freeze({
      getSetting: () => ipcRenderer.invoke('tray:setting'),
      setSetting: enabled => ipcRenderer.invoke('tray:setting', { enabled }),
      snapshot: value => ipcRenderer.invoke('tray:snapshot', value),
    }));
    const targets = { pending: ['id'], conversation: ['project_id', 'channel', 'conversation_id', 'employee_id'], filter: ['filter'], home: [] };
    ipcRenderer.on('tray:open', (_event, value) => {
      if (!Object.hasOwn(targets, value?.kind)) return;
      const detail = { kind: value.kind };
      for (const key of targets[value.kind]) {
        if (typeof value[key] !== 'string') return;
        detail[key] = value[key];
      }
      contextBridge.executeInMainWorld({
        func: detail => window.dispatchEvent(new CustomEvent('botsteam-tray-open', { detail })),
        args: [detail],
      });
    });
  }
  const commands = new Set(['new-conversation', 'open-project', 'settings', 'quick-jump', 'search', 'next-attention', 'toggle-sidebar', 'toggle-workbench', 'stop', 'focus-composer']);
  ipcRenderer.on('botsteam:command', (_event, name) => {
    if (!commands.has(name)) return;
    contextBridge.executeInMainWorld({
      func: detail => window.dispatchEvent(new CustomEvent('botsteam-command', { detail })),
      args: [name],
    });
  });
}
