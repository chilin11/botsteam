'use strict';
const { app, BrowserWindow, Menu, Notification, Tray, dialog, ipcMain, nativeImage, screen, shell, clipboard, safeStorage, nativeTheme, globalShortcut } = require('electron');
const fs = require('node:fs');
const path = require('node:path');
const { spawn, execFileSync } = require('node:child_process');
const { randomBytes } = require('node:crypto');
const { BrowserHost, trustedAppSender } = require('./browser-host.cjs');
const { installNativeDialogs } = require('./native-dialog.cjs');
const { HostBridge } = require('./bridge.cjs');
const { exportLegacyUI, pendingUIState, importUIState, safeWindowBounds, legacyWindowBounds } = require('./legacy-ui.cjs');
const { watchUnresponsive } = require('./unresponsive.cjs');
const { enableDisplayLink, gracefulQuit, rendererHasUnsavedChanges, GPU_FALLBACK_MARKER, gpuFallbackActive, renderCrashBreaker } = require('./lifecycle.cjs');
const { userShellEnv } = require('./shell-path.cjs');
const { desktopAddresses, copyRemoteAccessToken, copyRemoteConnection } = require('./remote-access.cjs');
const { SSHVault } = require('./ssh-vault.cjs');
const { CredentialBridge } = require('./credential-bridge.cjs');
const { webLinkMenu, openWebExternal } = require('./external-links.cjs');
const { fileLinkMenu, fileAction, managerName } = require('./file-actions.cjs');
const { attachTextMenu } = require('./text-menu.cjs');
const { installUIPermissions } = require('./ui-permissions.cjs');
const { conversationExport } = require('./conversation-export.cjs');
const { DesktopNotifications } = require('./notifications.cjs');
const { createQuickEntry } = require('./quick-entry.cjs');
const { createTray } = require('./tray.cjs');

// Downloads are limited to explicit workspace files and persisted generated images.
function downloadAllowed(url, baseURL) {
  try {
    const target = new URL(url);
    if (target.origin !== new URL(baseURL).origin || target.username || target.password) return false;
    if (target.pathname === '/api/team-templates/export') return target.searchParams.getAll('employee_id').length > 0 && target.searchParams.getAll('employee_id').length <= 32 && [...target.searchParams].every(([key, value]) => key === 'employee_id' && /^bot_[A-Za-z0-9_-]{1,128}$/.test(value));
    if (/^\/api\/attachments\/att_[a-f0-9]{48}$/.test(target.pathname)) return target.searchParams.getAll('project_id').length === 1 && /^[A-Za-z0-9_-]{1,128}$/.test(target.searchParams.get('project_id') || '') && target.searchParams.getAll('download').length === 1 && target.searchParams.get('download') === '1' && [...target.searchParams.keys()].every(key => key === 'project_id' || key === 'download');
    return target.pathname === '/api/files/download' || target.searchParams.get('download') === '1' && /^\/api\/tasks\/[A-Za-z0-9_-]{1,128}\/images\/image_[a-f0-9]{32}$/.test(target.pathname);
  } catch { return false; }
}

app.setName('BotsTeam');
// Windows toasts need an AppUserModelID; the portable ZIP has no installer to register one.
if (process.platform === 'win32') app.setAppUserModelId('com.chi.botsteam');
const isolated = !!process.env.BOTSTEAM_DATA_HOME;
const legacy = app.isPackaged
  ? (process.platform === 'darwin' ? path.resolve(path.dirname(process.execPath), '../../..') : null)
  : path.resolve(__dirname, '..');
function chooseDataHome() {
  if (isolated) return path.resolve(process.env.BOTSTEAM_DATA_HOME);
  if (process.platform === 'darwin') {
    try {
      const saved = execFileSync('/usr/bin/defaults', ['read', 'com.chi.botsteam', 'dataHome'], { encoding: 'utf8', timeout: 2000, stdio: ['ignore', 'pipe', 'ignore'] }).trim();
      if (path.isAbsolute(saved) && fs.statSync(path.join(saved, 'botsteam.db')).isFile()) return saved;
    } catch { /* No valid legacy preference. Never copy an active database. */ }
  }
  if (legacy && fs.existsSync(path.join(legacy, 'botsteam.db'))) return legacy;
  return path.join(app.getPath('appData'), 'BotsTeam');
}
const dataHome = chooseDataHome();
const desktopHome = path.join(dataHome, 'Desktop');
fs.mkdirSync(desktopHome, { recursive: true, mode: 0o700 });
app.setPath('userData', desktopHome);
app.setPath('sessionData', desktopHome);
// Must run synchronously before app ready: a previous launch tripped the renderer
// crash-loop breaker, so this launch runs without GPU acceleration.
const gpuMarkerPath = path.join(desktopHome, GPU_FALLBACK_MARKER);
const crashLogDir = path.join(desktopHome, 'logs');
const gpuFallback = gpuFallbackActive({ fs, file: gpuMarkerPath });
if (gpuFallback) app.disableHardwareAcceleration();
else if (process.platform === 'darwin') enableDisplayLink(app.commandLine);
// After five hidden minutes Chromium runs page timers once a minute, so the page's 5s
// status sync would always leave the menu bar status past its 10s limit.
if (process.platform === 'darwin') {
  app.commandLine.appendSwitch('disable-features', [app.commandLine.getSwitchValue('disable-features'), 'IntensiveWakeUpThrottling'].filter(Boolean).join(','));
}
const { address, baseURL } = desktopAddresses(process.env.BOTSTEAM_ADDR);
// Ignore caller-supplied tokens: this launch owns its backend capability.
delete process.env.BOTSTEAM_BROWSER_HOST_TOKEN;
const hostToken = randomBytes(32).toString('hex');
for (const flag of ['remote-debugging-port', 'remote-debugging-address', 'remote-debugging-pipe']) app.commandLine.removeSwitch(flag);
if (isolated && /^[1-9][0-9]{0,4}$/.test(process.env.BOTSTEAM_REMOTE_DEBUG_PORT || '') && Number(process.env.BOTSTEAM_REMOTE_DEBUG_PORT) <= 65535) {
  app.commandLine.appendSwitch('remote-debugging-port', process.env.BOTSTEAM_REMOTE_DEBUG_PORT);
  app.commandLine.appendSwitch('remote-debugging-address', '127.0.0.1');
}
// UI zoom must stay at one CSS pixel per content DIP for the native panel slot.
app.commandLine.appendSwitch('force-color-profile', 'srgb');
let win, recovery, host, bridge, credentialBridge, backend, notifications, quickEntry, tray, quitting = false, choosingDirectory = false;
const prefsPath = path.join(desktopHome, 'window-state.json');
let prefs = {};
try { prefs = JSON.parse(fs.readFileSync(prefsPath, 'utf8')); } catch { /* First launch. */ }
function savePreferences() {
  if (!win || win.isDestroyed()) return;
  try {
    prefs = { ...prefs, bounds: win.getNormalBounds(), maximized: win.isMaximized(), language: prefs.language || 'zh' };
    fs.writeFileSync(prefsPath, JSON.stringify(prefs), { mode: 0o600 });
  } catch { /* Preferences cannot prevent shutdown. */ }
}
function menu(language) {
  const en = language === 'en';
  prefs.language = en ? 'en' : 'zh';
  // Shortcuts are handled by web/app-commands.js (also in the remote browser UI); the
  // menu only shows them (registerAccelerator:false) so one key press runs once.
  const command = (name, zh, english, accelerator) => ({ label: en ? english : zh, accelerator, registerAccelerator: false,
    click: () => { if (win && !win.isDestroyed()) win.webContents.mainFrame.send('botsteam:command', name); } });
  Menu.setApplicationMenu(Menu.buildFromTemplate([
    { label: 'BotsTeam', submenu: [{ role: 'about', label: en ? 'About BotsTeam' : '关于 BotsTeam' }, { type: 'separator' },
      ...(process.platform === 'darwin' ? [{ role: 'hide', label: en ? 'Hide BotsTeam' : '隐藏 BotsTeam' },
        { role: 'hideOthers', label: en ? 'Hide Others' : '隐藏其他' }, { role: 'unhide', label: en ? 'Show All' : '显示全部' }, { type: 'separator' }] : []),
      { role: 'quit', label: en ? 'Quit BotsTeam' : '退出 BotsTeam' }] },
    { label: en ? 'File' : '文件', submenu: [
      command('new-conversation', '新对话', 'New Conversation', 'CmdOrCtrl+N'),
      command('open-project', '打开文件夹…', 'Open Folder…', 'CmdOrCtrl+O'), { type: 'separator' },
      command('settings', '设置…', 'Settings…', 'CmdOrCtrl+,'),
    ] },
    { label: en ? 'Edit' : '编辑', submenu: [
      { role: 'undo', label: en ? 'Undo' : '撤销' }, { role: 'redo', label: en ? 'Redo' : '重做' }, { type: 'separator' },
      { role: 'cut', label: en ? 'Cut' : '剪切' }, { role: 'copy', label: en ? 'Copy' : '复制' },
      { role: 'paste', label: en ? 'Paste' : '粘贴' }, { role: 'selectAll', label: en ? 'Select All' : '全选' },
    ] },
    { label: en ? 'View' : '显示', submenu: [
      command('quick-jump', '快速跳转…', 'Quick Jump…', 'CmdOrCtrl+K'),
      command('search', '搜索聊天', 'Search Chats', 'CmdOrCtrl+Shift+F'),
      command('next-attention', '下一个待我处理', 'Next Needing Me', 'CmdOrCtrl+Shift+K'), { type: 'separator' },
      command('focus-composer', '定位到输入框', 'Focus Message Input'),
      command('toggle-sidebar', '显示/隐藏侧栏', 'Toggle Sidebar', 'CmdOrCtrl+B'),
      command('toggle-workbench', '显示/隐藏工作台', 'Toggle Workbench', 'CmdOrCtrl+J'), { type: 'separator' },
      command('stop', '停止当前对话', 'Stop Current Chat', 'CmdOrCtrl+.'),
    ] },
    { label: en ? 'Window' : '窗口', submenu: [{ role: 'minimize', label: en ? 'Minimize' : '最小化' },
      // 'zoom' maps to macOS performZoom and is inert on Windows.
      ...(process.platform === 'win32' ? [] : [{ role: 'zoom', label: en ? 'Zoom' : '缩放' }]), { role: 'togglefullscreen', label: en ? 'Toggle Full Screen' : '切换全屏' },
      { type: 'separator' }, { role: 'close', label: en ? 'Close' : '关闭' }] },
  ]));
  tray?.refresh();
}
function ipc(channel, handler) {
  ipcMain.handle(channel, (event, value) => {
    if (!trustedAppSender(event, win, baseURL)) throw new Error('IPC is restricted to the app main frame');
    return handler(value);
  });
}
function startBackend() {
  const root = path.resolve(__dirname, '..');
  const suffix = process.platform === 'win32' ? '.exe' : '';
  const binary = app.isPackaged ? path.join(process.resourcesPath, `BotsTeam-backend${suffix}`) : path.join(root, `build/BotsTeam-backend${suffix}`);
  const pi = app.isPackaged ? path.join(process.resourcesPath, `pi-engine/pi${suffix}`)
    : path.join(root, process.platform === 'win32' ? `build/pi-engine-windows-${process.arch}/pi.exe` : 'resources/pi-engine/pi');
  const workspace = dataHome === legacy ? legacy : path.join(dataHome, 'Workspace');
  fs.mkdirSync(workspace, { recursive: true });
  // Windows has no console for a GUI app: keep the backend's stderr so a failed
  // start (port in use, database migration error) is diagnosable.
  const backendLog = process.platform === 'win32' ? openBackendLog() : null;
  backend = spawn(binary, [`-addr=${address}`, '-open=false', `-db=${path.join(dataHome, 'botsteam.db')}`,
    `-data-dir=${path.join(dataHome, '.botsteam')}`, `-workspace=${workspace}`, `-pi=${pi}`,
    '-shutdown-on-stdin-eof'], {
    cwd: dataHome, env: { ...process.env, ...userShellEnv(), BOTSTEAM_BROWSER_HOST_TOKEN: hostToken },
    windowsHide: true, stdio: ['pipe', 'ignore', backendLog?.fd ?? 'ignore'],
  });
  if (backendLog) fs.closeSync(backendLog.fd); // The child owns its inherited handle.
  const detail = () => backendLog ? `\n\nBackend log: ${backendLog.file}` : '';
  backend.on('error', () => fail('Could not launch the bundled backend. Build the application first.' + detail()));
  backend.on('exit', () => { if (!quitting) fail('Backend exited. Check the listen port and data directory. No existing data was replaced.' + detail()); });
}
const BACKEND_LOG_LIMIT = 4 * 1024 * 1024;
function openBackendLog() {
  try {
    fs.mkdirSync(crashLogDir, { recursive: true, mode: 0o700 });
    const file = path.join(crashLogDir, 'backend.log');
    try { if (fs.statSync(file).size > BACKEND_LOG_LIMIT) fs.renameSync(file, `${file}.1`); } catch { /* First launch. */ }
    return { fd: fs.openSync(file, 'a', 0o600), file };
  } catch { return null; } // Logging must never block startup.
}
let failed = false;
function fail(message) {
  if (quitting || (process.platform === 'win32' && failed)) return;
  if (process.platform === 'win32') failed = true;
  dialog.showErrorBox('BotsTeam could not start', message);
  app.quit();
}
async function waitReady() {
  const end = Date.now() + 45000;
  while (Date.now() < end && !quitting) {
    try {
      // Require possession of our token, not merely an unrelated server on this port.
      const response = await bridge.request('/api/browser-host/poll?ready=1', undefined, 1500);
      if (response.status === 204) return;
      // The authenticated readiness endpoint must be exactly 204. Never attach
      // to a backend accepting the wrong token or consume a queued action here.
      await response.body?.cancel();
    } catch { /* Go is still starting or poll is waiting. */ }
    await new Promise(resolve => setTimeout(resolve, 100));
  }
  throw new Error('Backend startup timed out. No existing data was replaced.');
}
async function createWindow() {
  exportLegacyUI({ desktopHome, baseURL, isolated, home: app.getPath('home'), tempRoot: app.getPath('temp') });
  const displays = screen.getAllDisplays();
  const bounds = prefs.bounds || (!fs.existsSync(prefsPath) ? legacyWindowBounds({ isolated, displays,
    primaryDisplay: screen.getPrimaryDisplay() }) : null);
  const safeBounds = safeWindowBounds(bounds, displays) || {};
  const light = prefs.theme === 'light' || (prefs.theme === 'system' && !nativeTheme.shouldUseDarkColors);
  win = new BrowserWindow({
    width: 1200, height: 820, ...safeBounds, minWidth: 860, minHeight: 580,
    show: false, title: 'BotsTeam', backgroundColor: light ? '#dcdde1' : '#1b1c1e',
    titleBarStyle: process.platform === 'darwin' ? 'hiddenInset' : 'default',
    webPreferences: { preload: path.join(__dirname, 'preload.cjs'), sandbox: true, contextIsolation: true, nodeIntegration: false,
      partition: 'persist:app-ui', webSecurity: true, navigateOnDragDrop: false, safeDialogs: true },
  });
  // Keep the native traffic lights, not the redundant application title strip.
  win.on('page-title-updated', event => event.preventDefault());
  win.webContents.setZoomFactor(1);
  win.webContents.setVisualZoomLevelLimits(1, 1);
  win.webContents.setWindowOpenHandler(() => ({ action: 'deny' }));
  const guard = (event, url) => {
    try { if (new URL(url).origin === new URL(baseURL).origin) return; } catch { /* Deny. */ }
    event.preventDefault();
  };
  win.webContents.on('will-navigate', guard);
  win.webContents.on('will-redirect', guard);
  win.webContents.on('will-attach-webview', event => event.preventDefault());
  win.webContents.on('did-finish-load', () => crashBreaker.finishedLoad());
  win.webContents.on('render-process-gone', (_event, details) => {
    if (recovery?.rendererGone(details) || quitting || shutdown.started) return;
    logRendererCrash(details);
    crashBreaker.crashed(details);
  });
  attachTextMenu({ Menu, window: win, language: () => prefs.language });
  const uiSession = win.webContents.session;
  installUIPermissions(win, baseURL);
  // Only explicit workspace/generated-image downloads are allowed. No save path is preset,
  // so the user picks the location in the native Save dialog.
  // Structured system notifications (web/notifications.js). Web Notification
  // permission stays denied by installUIPermissions; only this narrow API shows them.
  notifications = new DesktopNotifications({ Notification, window: () => win, baseURL, language: () => prefs.language,
    downloads: () => prefs.notifyDownloads !== false, saveDownloads: enabled => { if (prefs.notifyDownloads !== enabled) { prefs.notifyDownloads = enabled; savePreferences(); } },
    onFailed: error => console.error(`BotsTeam: system notification failed, falling back to in-app results: ${error}`) });
  notifications.attach(win, require('electron').powerMonitor);
  // Only explicit workspace/generated-image downloads are allowed. No save path is preset,
  // so the user picks the location in the native Save dialog. The result is decided when the
  // download finishes: a focused, visible window gets only the in-app result; otherwise a
  // system notification without the file name or path (if enabled). Cancelled is silent.
  uiSession.on('will-download', (event, item, source) => {
    if (!downloadAllowed(item.getURL(), baseURL)) { event.preventDefault(); return; }
    const url = new URL(item.getURL()), id = url.pathname === '/api/files/download' && url.searchParams.getAll('bt_download_id').length === 1 ? url.searchParams.get('bt_download_id') : '';
    item.once('done', (_event, state) => {
      const tracked = /^[a-f0-9]{32}$/.test(id);
      const report = () => {
        if (source !== win.webContents || win.isDestroyed()) return;
        try { if (new URL(win.webContents.getURL()).origin === new URL(baseURL).origin) win.webContents.mainFrame.send('botsteam:download-state', { id: tracked ? id : '', state }); } catch { /* UI navigated or closed. */ }
      };
      // A toast that fails after showing (Windows 'failed') falls back to the in-app result.
      const outcome = notifications.downloadDone({ state, savePath: item.getSavePath(), manager: managerName(process.platform, prefs.language === 'en'), shell,
        fallback: () => { if (!tracked) report(); } });
      if (tracked || outcome === 'in-app') report();
    });
  });
  uiSession.webRequest.onBeforeRequest({ urls: ['<all_urls>'] }, (details, callback) => {
    let allowed = true;
    if (details.resourceType === 'mainFrame') {
      try { allowed = new URL(details.url).origin === new URL(baseURL).origin; } catch { allowed = false; }
    }
    callback({ cancel: !allowed });
  });
  host = new BrowserHost({ window: win, baseURL, isolated, onState: state => {
    bridge?.state(state);
    if (!win.isDestroyed()) {
      try { if (new URL(win.webContents.getURL()).origin === new URL(baseURL).origin) win.webContents.mainFrame.send('botsteam:browser-state', state); } catch { /* UI not ready. */ }
    }
  }, onPick: result => {
    // Element samples go only to the app's own main frame: never to bridge.state()
    // (the Go/Bot side) and never to a navigated or foreign frame.
    if (!win || win.isDestroyed()) return;
    try {
      const frame = win.webContents.mainFrame;
      if (frame && new URL(frame.url).origin === new URL(baseURL).origin) frame.send('botsteam:browser-pick', result);
    } catch { /* UI not ready or navigating. */ }
  } });
  bridge = new HostBridge({ baseURL, token: hostToken, host });
  ipc('botsteam:browser-panel', value => host.panel(value));
  ipc('botsteam:set-language', value => { menu(value?.language); savePreferences(); return { ok: true }; });
  ipc('botsteam:set-theme', value => {
    if (!['dark', 'light', 'system'].includes(value?.theme) || !['dark', 'light'].includes(value?.resolved)) throw new Error('Invalid theme');
    win.setBackgroundColor(value.resolved === 'light' ? '#dcdde1' : '#1b1c1e');
    if (prefs.theme !== value.theme) { prefs.theme = value.theme; savePreferences(); }
    return { ok: true };
  });
  let resolveInterface;
  const interfaceReady = new Promise(resolve => { resolveInterface = resolve; });
  ipc('botsteam:ui-ready', () => { resolveInterface(); return { ok: true }; });
  ipc('botsteam:copy-remote-token', value => copyRemoteAccessToken(value, clipboard));
  ipc('botsteam:copy-remote-connection', value => copyRemoteConnection(value, clipboard));
  ipc('botsteam:save-conversation-export', conversationExport({dialog, window:() => win, downloads:() => app.getPath('downloads')}));
  ipc('botsteam:choose-directory', async value => {
    if (choosingDirectory) throw new Error('A folder selection is already open');
    choosingDirectory = true;
    try {
      const en = value?.language === 'en';
      const result = await dialog.showOpenDialog(win, { title: en ? 'Open project folder' : '打开项目文件夹',
        message: en ? 'Choose or create a local project folder. Files stay on this computer.' : '选择或新建本地项目文件夹。文件始终保留在本机。',
        buttonLabel: en ? 'Open project' : '打开项目', properties: ['openDirectory', 'createDirectory', 'dontAddToRecent'] });
      return result.canceled || !result.filePaths[0] ? { cancelled: true } : { path: fs.realpathSync(result.filePaths[0]) };
    } finally { choosingDirectory = false; }
  });
  ipc('botsteam:choose-ssh-identity', async () => {
    if (choosingDirectory) throw new Error('A file or folder selection is already open');
    choosingDirectory = true;
    try {
      const result = await dialog.showOpenDialog(win, { title: prefs.language === 'en' ? 'SSH private key' : 'SSH 私钥', properties: ['openFile', 'dontAddToRecent'] });
      return result.canceled || !result.filePaths[0] ? { cancelled: true } : { path: fs.realpathSync(result.filePaths[0]) };
    } finally { choosingDirectory = false; }
  });
  // Windows: confirm()/alert() from preload.cjs; renderer-native dialogs leave the page unfocused.
  if (process.platform === 'win32') installNativeDialogs({ ipcMain, dialog, window: () => win, trusted: event => trustedAppSender(event, win, baseURL), language: () => prefs.language });
  ipc('botsteam:web-link-menu', value => webLinkMenu({ Menu, window: win, url: value?.url, language: value?.language }));
  ipc('botsteam:open-web-external', value => openWebExternal(shell, value?.url));
  ipc('botsteam:file-link-menu', value => fileLinkMenu({ Menu, window: win, language: value?.language, remote: value?.remote === true }));
  ipc('botsteam:file-action', value => fileAction({ bridge, shell, value }));
  ipc('botsteam:notification-show', value => notifications.show(value));
  ipc('botsteam:notification-close', value => notifications.close(value));
  ipc('botsteam:notification-window', () => notifications.state());
  ipc('botsteam:notification-download-setting', value => notifications.setDownloads(value));
  quickEntry = createQuickEntry({ globalShortcut, getWindow: () => win, platform: process.platform,
    hideApp: target => { if (process.platform === 'darwin') app.hide(); else target.minimize(); },
    send: (target, name) => target.webContents.mainFrame.send('botsteam:command', name),
    load: () => prefs.quickEntry, save: value => { prefs.quickEntry = value; savePreferences(); } });
  quickEntry.start();
  ipc('botsteam:quick-entry', value => value?.accelerator === undefined ? quickEntry.state() : quickEntry.set(value.accelerator));
  if (process.platform === 'darwin') {
    tray = createTray({ Tray, Menu, nativeImage, getWindow: () => win, language: () => prefs.language,
      iconPath: app.isPackaged ? path.join(process.resourcesPath, 'trayTemplate.png') : path.resolve(__dirname, '../resources/packaging/trayTemplate.png'),
      send: payload => notifications.trustedSend('tray:open', payload),
      load: () => prefs.menuBarStatus, save: enabled => { prefs.menuBarStatus = enabled; savePreferences(); } });
    tray.attach(win);
    ipc('tray:setting', tray.setting);
    ipc('tray:snapshot', tray.update);
  }
  menu(prefs.language);
  win.webContents.on('will-prevent-unload', event => { if (shutdown.ready || confirmDiscardChanges()) event.preventDefault(); });
  win.on('close', event => {
    savePreferences();
    if (!shutdown.ready) { event.preventDefault(); app.quit(); }
  });
  win.on('closed', () => { if (!shutdown.started) app.quit(); });
  startBackend();
  await waitReady();
  if (quitting) return;
  if (pendingUIState(desktopHome, isolated)) {
    // Import before any chat-state/pagehide handler can overwrite restored drafts.
    await win.loadURL(`${baseURL}/desktop-import.html`);
    if (!await importUIState({ desktopHome, webContents: win.webContents, baseURL, isolated })) {
      throw new Error('Could not restore the saved interface state. The migration source was kept; no database was replaced.');
    }
  }
  // A renderer crash during the initial load is recovered by the crash breaker.
  await win.loadURL(baseURL).catch(error => { if (!crashBreaker.crashes && !crashBreaker.tripped) throw error; });
  if (quitting || win.isDestroyed()) return;
  // Do not interrupt the one-time UI migration or reject the startup load.
  recovery = watchUnresponsive({ win, baseURL, logDir: crashLogDir, dialog,
    metrics: () => app.getAppMetrics(), language: () => prefs.language,
    allowed: () => !quitting && !shutdown.started && !crashBreaker.tripped });
  // Renderer signals after initial navigation/history and two painted frames.
  // A failed renderer must still be visible rather than leaving a hidden app.
  let readyTimer;
  await Promise.race([interfaceReady, new Promise(resolve => { readyTimer = setTimeout(resolve, 5000); })]);
  clearTimeout(readyTimer);
  if (quitting || win.isDestroyed()) return;
  if (prefs.maximized) win.maximize();
  win.show();
  tray?.start();
  credentialBridge = new CredentialBridge({ bridge, vault: new SSHVault({ directory: desktopHome, safeStorage, localKey: process.platform === 'darwin' }) });
  credentialBridge.start().catch(() => {});
  bridge.start().catch(() => {});
}
if (!app.requestSingleInstanceLock()) app.quit();
else {
  app.on('second-instance', () => { if (!quitting && win && !win.isDestroyed()) { if (win.isMinimized()) win.restore(); win.show(); win.focus(); } });
  app.whenReady().then(createWindow).catch(error => fail(error.message));
}
function confirmDiscardChanges() {
  if (!win || win.isDestroyed()) return true;
  if (win.isMinimized()) win.restore();
  if (!win.isVisible()) win.show();
  win.focus();
  const en = prefs.language === 'en';
  return dialog.showMessageBoxSync(win, { type: 'warning', buttons: en ? ['Keep editing', 'Discard and leave'] : ['继续编辑', '丢弃并离开'], defaultId: 0, cancelId: 0,
    message: en ? 'Unsaved changes or a save in progress' : '有未保存的修改或正在保存的内容', detail: en ? 'Leaving may discard these changes. Cancel to keep the app and its backend running.' : '离开可能丢失这些修改。取消后应用和后端会保持运行。' }) === 1;
}
const shutdown = gracefulQuit({
  app, getBackend: () => backend,
  canQuit: async () => {
    if (!win || win.isDestroyed()) return true;
    if (!await rendererHasUnsavedChanges({ webContents: win.webContents, baseURL })) return true;
    return confirmDiscardChanges();
  },
  // The private pipe also closes if Electron dies before it can request shutdown.
  requestStop: child => child.stdin.end(),
  prepare: () => {
    quitting = true;
    tray?.stop();
    recovery?.cancel();
    crashBreaker.disarm();
    savePreferences();
    if (win && !win.isDestroyed()) win.hide();
    quickEntry?.stop();
    credentialBridge?.stop();
    bridge?.stop();
    host?.close();
  },
  onOutcome: outcome => {
    if (outcome.cleanupTimedOut) {
      console.error(outcome.status === 'forced-exit'
        ? 'BotsTeam backend exceeded the 25s cleanup deadline and was forcibly terminated; task cleanup is not guaranteed.'
        : 'BotsTeam could not confirm owned backend exit after SIGTERM/SIGKILL; exiting with failure.');
    }
  },
});
function logRendererCrash(details) {
  try {
    fs.mkdirSync(crashLogDir, { recursive: true, mode: 0o700 });
    fs.appendFileSync(path.join(crashLogDir, 'renderer-crash.log'), `${new Date().toISOString()} main renderer gone reason=${details?.reason} exitCode=${details?.exitCode} gpuFallback=${gpuFallback}\n`, { mode: 0o600 });
  } catch { /* Logging cannot block recovery. */ }
}
async function showCrashLoopDialog({ cause }) {
  const en = prefs.language === 'en';
  const detail = cause === 'fallback-crashed'
    ? (en ? 'The interface kept crashing even with hardware acceleration disabled. Open the logs directory to report the problem, or quit.' : '已关闭硬件加速后界面仍反复崩溃。可打开日志目录反馈问题，或退出应用。')
    : (en ? 'The interface kept crashing and the GPU fallback could not be saved, so BotsTeam will not restart automatically. Open the logs directory to report the problem, or quit.' : '界面反复崩溃，且无法保存 GPU 降级标记，因此不会自动重启。可打开日志目录反馈问题，或退出应用。');
  for (;;) {
    const { response } = await dialog.showMessageBox({ type: 'error', noLink: true, defaultId: 1, cancelId: 1,
      buttons: en ? ['Open Logs Directory', 'Quit'] : ['打开日志目录', '退出'],
      message: en ? 'BotsTeam interface keeps crashing' : 'BotsTeam 界面反复崩溃', detail });
    if (response !== 0) break;
    try { fs.mkdirSync(crashLogDir, { recursive: true, mode: 0o700 }); await shell.openPath(crashLogDir); } catch { /* Offer the choice again. */ }
  }
  // Ordered quit: stops the owned backend first; never a hard exit.
  shutdown.quitAfterCrash();
}
const crashBreaker = renderCrashBreaker({
  fallbackActive: gpuFallback,
  writeMarker: info => {
    fs.writeFileSync(gpuMarkerPath, JSON.stringify({ version: 1, createdAt: new Date().toISOString(), ...info }), { mode: 0o600 });
    return true;
  },
  clearMarker: () => fs.rmSync(gpuMarkerPath, { force: true }),
  // Brief, growing pause so a crashing renderer is not respawned in a hot loop.
  reload: count => setTimeout(() => {
    if (!quitting && win && !win.isDestroyed()) win.loadURL(baseURL).catch(() => { /* render-process-gone/did-finish-load decide. */ });
  }, Math.min(2000, 250 * count)),
  relaunch: () => { shutdown.quitAfterCrash({ relaunch: true }); },
  showLoopDialog: info => { showCrashLoopDialog(info).catch(() => shutdown.quitAfterCrash()); },
});
app.on('before-quit', event => shutdown.beforeQuit(event));
app.on('window-all-closed', () => { if (!shutdown.started) app.quit(); });
