'use strict';
// Isolated test host for Go + bundled Pi integration; never packaged or given app data.
const { app, BrowserWindow } = require('electron');
const { BrowserHost } = require('../desktop/browser-host.cjs');
const { HostBridge } = require('../desktop/bridge.cjs');
app.setPath('userData', process.env.BOTSTEAM_TEST_BROWSER_HOME);
let window, host, bridge;
app.whenReady().then(() => {
  const baseURL = process.env.BOTSTEAM_TEST_BROWSER_URL;
  window = new BrowserWindow({ show: false, webPreferences: { sandbox: true, contextIsolation: true, nodeIntegration: false } });
  host = new BrowserHost({ window, baseURL, isolated: true, onState: state => bridge?.state(state) });
  bridge = new HostBridge({ baseURL, token: process.env.BOTSTEAM_TEST_BROWSER_TOKEN, host });
  bridge.start().catch(() => app.exit(2));
}).catch(() => app.exit(2));
process.on('SIGTERM', () => app.quit());
app.on('before-quit', () => { bridge?.stop(); host?.close(); });
