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
    browserPanel: { postMessage: value => ipcRenderer.invoke('botsteam:browser-panel', value) },
    webLinkMenu: { postMessage: value => ipcRenderer.invoke('botsteam:web-link-menu', value) },
    openWebExternal: { postMessage: value => ipcRenderer.invoke('botsteam:open-web-external', value) },
    fileLinkMenu: { postMessage: value => ipcRenderer.invoke('botsteam:file-link-menu', value) },
    fileAction: { postMessage: value => ipcRenderer.invoke('botsteam:file-action', value) },
  } });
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
  const commands = new Set(['new-conversation', 'open-project', 'settings', 'search', 'toggle-sidebar', 'toggle-workbench', 'stop']);
  ipcRenderer.on('botsteam:command', (_event, name) => {
    if (!commands.has(name)) return;
    contextBridge.executeInMainWorld({
      func: detail => window.dispatchEvent(new CustomEvent('botsteam-command', { detail })),
      args: [name],
    });
  });
}
