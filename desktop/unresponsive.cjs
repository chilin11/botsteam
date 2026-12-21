'use strict';
const fs = require('node:fs');
const path = require('node:path');
const { rendererHasUnsavedChanges } = require('./lifecycle.cjs');

function logHang(win, logDir, metrics) {
  try {
    // Never serialize Electron objects, page URLs, titles, probe results or errors.
    const line = JSON.stringify({ time: new Date().toISOString(), reason: 'unresponsive',
      visible: win.isVisible(), focused: win.isFocused(), minimized: win.isMinimized(),
      mainRSS: process.memoryUsage.rss(), processes: metrics().length }) + '\n';
    fs.mkdirSync(logDir, { recursive: true, mode: 0o700 });
    const file = path.join(logDir, 'renderer-hang.log');
    const size = fs.statSync(file, { throwIfNoEntry: false })?.size ?? 0;
    fs.writeFileSync(file, line, { flag: size + Buffer.byteLength(line) > 65536 ? 'w' : 'a', mode: 0o600 });
  } catch { /* Diagnostics must never prevent recovery. */ }
}

function recoveryOptions(en, dirty, signal) {
  const warning = en ? 'Unsaved drafts or edits may be lost.' : '未保存的草稿或修改可能会丢失。';
  const status = dirty === null ? (en ? 'Save status unknown. ' : '无法确认保存状态。')
    : dirty ? (en ? 'There are unsaved changes. ' : '检测到未保存的修改。') : '';
  const detail = en ? 'Reloading only affects the interface. Running tasks will continue.' : '仅重新加载界面，正在运行的任务会继续执行。';
  return { type: 'warning', noLink: true, defaultId: 0, cancelId: 0, signal,
    buttons: en ? ['Keep waiting', 'Reload interface'] : ['继续等待', '重新加载界面'],
    message: en ? 'BotsTeam is not responding' : 'BotsTeam 界面无响应',
    detail: `${status}${warning}\n${detail}` };
}

// Only attach to the main window, whose persist:app-ui partition is separate
// from browser guests. No backend, task or application lifecycle capabilities.
function watchUnresponsive({ win, baseURL, logDir, metrics, dialog, language, allowed,
  setTimer = setTimeout, clearTimer = clearTimeout }) {
  const contents = win.webContents;
  let incident, timer, busy = false, replacing = false;
  const live = () => !win.isDestroyed() && !contents.isDestroyed() && allowed();
  function cancel() {
    const old = incident;
    incident = null;
    clearTimer(timer);
    old?.abort();
  }
  function schedule(delay) {
    timer = setTimer(prompt, delay);
    timer?.unref?.();
  }
  async function prompt() {
    const current = incident;
    if (!current || !live()) return cancel();
    busy = true;
    try {
      logHang(win, logDir, metrics);
      const dirty = await rendererHasUnsavedChanges({ webContents: contents, baseURL, timeoutMs: 500, unknown: null, setTimer, clearTimer });
      if (incident !== current || !live()) return;
      const { response } = await dialog.showMessageBox(win, recoveryOptions(language() === 'en', dirty, current.signal));
      // Some platforms cannot dismiss an open native dialog on abort.
      if (response !== 1 || incident !== current || !live()) return;
      // A queued navigation alone cannot reliably recover a blocked JS thread.
      replacing = true;
      contents.forcefullyCrashRenderer();
      contents.reload();
      cancel();
    } catch { replacing = false; /* Never treat dialog failure as consent. */ }
    finally {
      busy = false;
      if (incident && live()) schedule(incident === current ? 60000 : 5000);
      else cancel();
    }
  }
  win.on('unresponsive', () => {
    if (incident || replacing || !live()) return;
    incident = new AbortController();
    if (!busy) schedule(5000);
  });
  win.on('responsive', cancel);
  win.once('closed', cancel);
  contents.on('did-finish-load', () => { replacing = false; cancel(); });
  return {
    cancel,
    rendererGone(details) {
      cancel();
      const expected = replacing && ['killed', 'crashed'].includes(details.reason);
      replacing = false;
      return expected;
    },
  };
}
module.exports = { watchUnresponsive };
