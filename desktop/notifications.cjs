'use strict';
// Structured desktop system notifications. The renderer may only submit a
// status enum and opaque references; every visible string is built here.
// Lock-screen privacy: "status · project #code · conversation #code" — never
// replies, questions, commands, passwords, file names or paths.
const crypto = require('node:crypto');

// Shared status vocabulary (web/notifications.js uses the same words).
const WORDS = Object.freeze({
  permission_pending: ['需要你授权', 'Needs your approval'],
  question_pending: ['需要你回答', 'Needs your answer'],
  credential_pending: ['需要凭据', 'Credentials needed'],
  loop_waiting: ['Loop 等待处理', 'Loop needs attention'],
  completed: ['已完成', 'Completed'],
  failed: ['失败', 'Failed'],
  interrupted: ['已中断', 'Interrupted'],
});
const DOWNLOAD_WORDS = Object.freeze({ completed: ['下载完成', 'Download complete'], failed: ['下载失败', 'Download failed'] });
const RESULT = new Set(['completed', 'failed', 'interrupted']);
const ACTION_PREFIX = { permission_pending: 'p', question_pending: 'q', credential_pending: 'c', loop_waiting: 'l' };
const KEYS = ['server_id', 'id', 'status', 'project_id', 'conversation_id', 'employee_id'];
const HEX32 = /^[0-9a-f]{32}$/, REF = /^[A-Za-z0-9_.-]{0,192}$/, CURSOR = /^[0-9a-f]{32}:(0|[1-9][0-9]{0,18})$/;
const ACTION_ID = /^(?:([pqc]):[A-Za-z0-9_.-]{1,192}|(l):[A-Za-z0-9_.-]{1,192}:[A-Za-z0-9_.-]{1,192})$/;
const INPUT_WINDOW = 120000, MAX_SEEN = 5000, MAX_HANDLES = 200;

function plain(value, keys) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const proto = Object.getPrototypeOf(value);
  if (proto !== Object.prototype && proto !== null) return false;
  const own = Object.keys(value);
  return own.length === keys.length && keys.every(key => own.includes(key));
}
function validNotice(value) {
  if (!plain(value, KEYS) || !KEYS.every(key => typeof value[key] === 'string')) return null;
  const { server_id, id, status, project_id, conversation_id, employee_id } = value;
  if (!HEX32.test(server_id) || !Object.hasOwn(WORDS, status) || ![project_id, conversation_id, employee_id].every(ref => REF.test(ref))) return null;
  if (!project_id && (conversation_id || employee_id)) return null;
  if (RESULT.has(status)) { if (!CURSOR.test(id) || id.endsWith(':0')) return null; }
  else { const match = ACTION_ID.exec(id); if (!match || (match[1] || match[2]) !== ACTION_PREFIX[status]) return null; }
  return { server_id, id, status, project_id, conversation_id, employee_id };
}
function validKey(value) {
  if (!plain(value, ['server_id', 'id']) || typeof value.server_id !== 'string' || typeof value.id !== 'string') return null;
  if (!HEX32.test(value.server_id) || !(CURSOR.test(value.id) || ACTION_ID.test(value.id))) return null;
  return { server_id: value.server_id, id: value.id };
}
// A stable, non-reversible short code: titles may be excerpts of the first
// message, so names never reach the lock screen.
function shortCode(kind, value) { return crypto.createHash('sha256').update(`${kind}\0${value}`).digest('hex').slice(0, 4); }
function noticeText(notice, english) {
  const en = english ? 1 : 0, parts = [];
  if (notice.project_id) parts.push(`${en ? 'Project' : '项目'} #${shortCode('project', notice.project_id)}`);
  if (notice.conversation_id) parts.push(`${en ? 'Conversation' : '会话'} #${shortCode('conversation', notice.conversation_id)}`);
  else if (notice.employee_id) parts.push(`${en ? 'Direct chat' : '单聊'} #${shortCode('employee', notice.employee_id)}`);
  return { title: WORDS[notice.status][en], body: parts.join(' · ') };
}

// Download results belong to this device only. Decided when the download
// finishes: foreground → in-app only; background → a system notification if
// enabled and supported, otherwise the in-app result. Cancelled → nothing.
function downloadOutcome({ state, foreground, enabled, supported }) {
  if (state === 'cancelled') return 'none';
  if (foreground) return 'in-app';
  return enabled && supported ? 'system' : 'in-app';
}
function downloadText(state, english, manager) {
  const en = english ? 1 : 0;
  return state === 'completed'
    ? { title: DOWNLOAD_WORDS.completed[en], body: en ? `Click to show in ${manager}` : `点击在 ${manager} 中显示` }
    : { title: DOWNLOAD_WORDS.failed[en], body: en ? 'The file may have changed or the connection dropped.' : '文件可能已变化或连接中断。' };
}
function windowForeground(win, locked = false) {
  return !!win && !win.isDestroyed() && win.isVisible() && win.isFocused() && !win.isMinimized() && !locked;
}

class DesktopNotifications {
  // options: Notification, window(), baseURL, language(), downloads(),
  // saveDownloads(enabled), now(), onFailed(error)
  constructor(options) {
    this.o = options; this.seen = new Set(); this.handles = new Map(); this.locked = false; this.lastInput = -Infinity; this.lastEmit = ''; this.nativeFailed = false;
  }
  now() { return this.o.now ? this.o.now() : Date.now(); }
  english() { return this.o.language?.() === 'en'; }
  supported() {
    if (this.nativeFailed) return false;
    try { return !!this.o.Notification?.isSupported(); } catch { return false; }
  }
  // Windows reports a toast it could not create or show (for example a missing
  // AppUserModelID or notifications blocked by the system) only through 'failed'.
  // Later toasts would fail the same way, so this session falls back to in-app
  // results and the renderer is told the system channel is unavailable.
  nativeFailure(error) {
    const first = !this.nativeFailed;
    this.nativeFailed = true;
    if (first) { try { this.o.onFailed?.(String(error || 'unknown error')); } catch { /* reporting must not throw */ } }
    this.emit();
  }
  // Returns false when the toast failed while showing (the caller falls back);
  // a later 'failed' event runs fallback() instead.
  display(note, fallback) {
    let shown = false, failed = false;
    const fail = error => {
      if (failed) return;
      failed = true; this.nativeFailure(error);
      if (shown) { try { fallback?.(); } catch { /* the in-app fallback is best effort */ } }
    };
    note.on('failed', (_event, error) => fail(error));
    try { note.show(); } catch (error) { fail(error?.message || error); }
    shown = true;
    return !failed;
  }
  trustedSend(channel, payload) {
    const win = this.o.window();
    if (!win || win.isDestroyed()) return false;
    try { if (new URL(win.webContents.getURL()).origin !== new URL(this.o.baseURL).origin) return false; } catch { return false; }
    win.webContents.mainFrame.send(channel, payload); return true;
  }
  show(value) {
    const notice = validNotice(value);
    if (!notice) throw new Error('Invalid notification');
    const key = `${notice.server_id}\n${notice.id}`;
    // First observation wins, whether or not it is displayed.
    if (this.seen.has(key)) return { submitted: false };
    this.seen.add(key); while (this.seen.size > MAX_SEEN) this.seen.delete(this.seen.values().next().value);
    if (!this.supported()) return { submitted: false };
    const note = new this.o.Notification({ ...noticeText(notice, this.english()), silent: notice.status === 'completed' });
    note.on('click', () => this.activate(notice));
    const forget = () => { if (this.handles.get(key) === note) this.handles.delete(key); };
    note.on('close', forget);
    this.handles.set(key, note);
    while (this.handles.size > MAX_HANDLES) this.handles.delete(this.handles.keys().next().value);
    // The entry is already in the inbox and unread count, so a failed toast only drops the banner.
    if (!this.display(note, forget)) { forget(); return { submitted: false }; }
    return { submitted: true };
  }
  close(value) {
    const ref = validKey(value);
    if (!ref) throw new Error('Invalid notification');
    const key = `${ref.server_id}\n${ref.id}`, note = this.handles.get(key);
    this.handles.delete(key);
    try { note?.close(); } catch { /* already gone */ }
    return { ok: true };
  }
  activate(notice) {
    const win = this.o.window();
    if (!win || win.isDestroyed()) return;
    if (win.isMinimized()) win.restore();
    win.show(); win.focus();
    this.trustedSend('botsteam:notification-open', { server_id: notice.server_id, id: notice.id });
  }
  state() {
    const foreground = windowForeground(this.o.window(), this.locked);
    return { foreground, recent_input: foreground && this.now() - this.lastInput < INPUT_WINDOW, supported: this.supported() };
  }
  emit() {
    const state = this.state(), key = JSON.stringify(state);
    if (key === this.lastEmit) return;
    this.lastEmit = key; this.trustedSend('botsteam:notification-window-changed', state);
  }
  input() { const before = this.state().recent_input; this.lastInput = this.now(); if (!before) this.emit(); }
  attach(win, powerMonitor) {
    for (const event of ['focus', 'blur', 'show', 'hide', 'minimize', 'restore']) win.on(event, () => this.emit());
    win.webContents.on('before-input-event', () => this.input());
    try {
      powerMonitor?.on('lock-screen', () => { this.locked = true; this.emit(); });
      powerMonitor?.on('unlock-screen', () => { this.locked = false; this.emit(); });
    } catch { /* lock events are unavailable on some platforms */ }
  }
  setDownloads(value) {
    if (!plain(value, ['enabled']) || typeof value.enabled !== 'boolean') throw new Error('Invalid setting');
    this.o.saveDownloads?.(value.enabled);
    return { ok: true };
  }
  // Called from will-download 'done'. Returns what happened for tests. fallback()
  // shows the in-app result when the system notification cannot be displayed.
  downloadDone({ state, savePath, manager, shell, fallback }) {
    const foreground = windowForeground(this.o.window(), this.locked);
    const outcome = downloadOutcome({ state, foreground, enabled: this.o.downloads?.() !== false, supported: this.supported() });
    if (outcome !== 'system') return outcome;
    const note = new this.o.Notification(downloadText(state === 'completed' ? 'completed' : 'failed', this.english(), manager));
    if (state === 'completed' && savePath) note.on('click', () => shell.showItemInFolder(savePath));
    return this.display(note, fallback) ? outcome : 'in-app';
  }
}

module.exports = { DesktopNotifications, validNotice, validKey, noticeText, shortCode, downloadOutcome, downloadText, windowForeground, WORDS, DOWNLOAD_WORDS };
