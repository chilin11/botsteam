'use strict';
// macOS menu bar status: a native Tray and Menu, no page and no polling. The app's own
// main frame pushes one bounded snapshot at a time; anything older than STALE_MS, from an
// earlier page load, or malformed shows as unknown without a number. Menu items only
// bring BotsTeam forward and hand back references for the page to verify again.
const STALE_MS = 10000, MAX_ITEMS = 5, MAX_COUNT = 99999, MAX_BYTES = 16 * 1024, TITLE_LENGTH = 28;
const REF = /^[A-Za-z0-9_.-]{1,192}$/;
const ACTION_ID = /^(?:([pqc]):[A-Za-z0-9_.-]{1,192}|(l):[A-Za-z0-9_.-]{1,192}:[A-Za-z0-9_.-]{1,192})$/;
const PENDING = Object.freeze({
  permission_pending: ['p', '等你授权', 'Needs approval'],
  question_pending: ['q', '等你回答', 'Needs an answer'],
  credential_pending: ['c', '等你提供凭据', 'Needs credentials'],
  loop_waiting: ['l', 'Loop 等你处理', 'Loop needs you'],
});

function plain(value, keys) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const proto = Object.getPrototypeOf(value);
  if (proto !== Object.prototype && proto !== null) return false;
  const own = Object.keys(value);
  return own.length === keys.length && keys.every(key => own.includes(key));
}
function cleanTitle(value) {
  const text = value.toWellFormed()
    .replace(/[\u200B\u200E\u200F\u202A-\u202E\u2060-\u2069\uFEFF]/g, '')
    .replace(/[\s\p{Cc}]+/gu, ' ').trim();
  const chars = [...text];
  return chars.length > TITLE_LENGTH ? `${chars.slice(0, TITLE_LENGTH - 1).join('').trimEnd()}…` : text;
}
function pendingItem(item) {
  if (!plain(item, ['kind', 'id', 'title']) || !Object.values(item).every(value => typeof value === 'string')) return null;
  const match = Object.hasOwn(PENDING, item.kind) && ACTION_ID.exec(item.id);
  if (!match || (match[1] || match[2]) !== PENDING[item.kind][0]) return null;
  return { kind: item.kind, id: item.id, title: cleanTitle(item.title) };
}
function runningItem(item) {
  if (!plain(item, ['project_id', 'channel', 'conversation_id', 'employee_id', 'title']) || !Object.values(item).every(value => typeof value === 'string')) return null;
  const { project_id, channel, conversation_id, employee_id } = item;
  if (!REF.test(project_id)) return null;
  if (channel === 'project') { if (!REF.test(conversation_id) || (employee_id && !REF.test(employee_id))) return null; }
  else if (channel !== 'direct' || conversation_id || !REF.test(employee_id)) return null;
  return { project_id, channel, conversation_id, employee_id, title: cleanTitle(item.title) };
}
function parseSnapshot(value) {
  if (!plain(value, ['generation', 'known', 'pendingCount', 'runningCount', 'pending', 'running'])) return null;
  let bytes = Infinity;
  try { bytes = Buffer.byteLength(JSON.stringify(value), 'utf8'); } catch { /* Not JSON data. */ }
  if (bytes > MAX_BYTES || !Number.isSafeInteger(value.generation) || value.generation < 0 || typeof value.known !== 'boolean') return null;
  const lists = {};
  for (const [name, count, clean] of [['pending', value.pendingCount, pendingItem], ['running', value.runningCount, runningItem]]) {
    if (!Number.isSafeInteger(count) || count < 0 || count > MAX_COUNT) return null;
    const list = value[name];
    if (!Array.isArray(list) || list.length > MAX_ITEMS || list.length > count) return null;
    lists[name] = Array.from(list, clean);
    if (lists[name].includes(null)) return null;
  }
  return { generation: value.generation, known: value.known, pendingCount: value.pendingCount, runningCount: value.runningCount, ...lists };
}

// Plain rows: { label, open } is clickable, { label } is a heading, { separator } a line.
function menuRows(snapshot, english) {
  const text = (zh, en) => english ? en : zh, rows = [];
  const more = (total, shown, filter) => {
    if (total > shown) rows.push({ label: text(`另有 ${total - shown} 个…`, `${total - shown} more…`), open: { kind: 'filter', filter } });
  };
  if (!snapshot) rows.push({ label: text('状态未知 · 打开 BotsTeam 查看', 'Status unknown · Open BotsTeam to check'), open: { kind: 'home' } });
  else if (!snapshot.pendingCount && !snapshot.runningCount) rows.push({ label: text('目前没有运行中的会话', 'No chats are running') });
  if (snapshot?.pendingCount) {
    rows.push({ label: `${text('需要你处理', 'Needs you')} · ${snapshot.pendingCount}` });
    for (const { kind, id, title } of snapshot.pending) {
      const state = PENDING[kind][english ? 2 : 1];
      rows.push({ label: title ? `${state} · ${title}` : state, open: { kind: 'pending', id } });
    }
    more(snapshot.pendingCount, snapshot.pending.length, 'pending');
  }
  if (snapshot?.runningCount) {
    rows.push({ label: `${text('运行中', 'Running')} · ${snapshot.runningCount}` });
    for (const { title, ...target } of snapshot.running) rows.push({ label: title || text('未命名会话', 'Untitled chat'), open: { kind: 'conversation', ...target } });
    more(snapshot.runningCount, snapshot.running.length, 'running');
  }
  rows.push({ separator: true }, { label: text('打开 BotsTeam', 'Open BotsTeam'), open: { kind: 'home' } });
  return rows;
}

// options: Tray, Menu, nativeImage, iconPath, getWindow(), send(payload), language(), load(), save(enabled)
function createTray(options) {
  let enabled = options.load() !== false, started = false, stopped = false, generation = 0;
  let tray = null, snapshot = null, timer = null, menuOpen = false, shownRows = '', shownTitle = '';

  function open(payload) {
    const win = options.getWindow();
    if (!win || win.isDestroyed()) return;
    if (win.isMinimized()) win.restore();
    win.show();
    win.focus();
    options.send(payload);
  }
  function render() {
    if (!tray) return;
    const title = snapshot?.pendingCount ? String(snapshot.pendingCount) : '';
    if (title !== shownTitle) { shownTitle = title; tray.setTitle(title, { fontType: 'monospacedDigit' }); }
    // Replacing a native menu while it is open would lose the user's click.
    if (menuOpen) return;
    const rows = menuRows(snapshot, options.language() === 'en'), key = JSON.stringify(rows);
    if (key === shownRows) return;
    shownRows = key;
    // A single "&" is a mnemonic marker in native menu labels.
    const menu = options.Menu.buildFromTemplate(rows.map(row => row.separator ? { type: 'separator' }
      : { label: row.label.replaceAll('&', '&&'), enabled: !!row.open, ...(row.open && { click: () => open(row.open) }) }));
    menu.on('menu-will-show', () => { menuOpen = true; });
    menu.on('menu-will-close', () => { menuOpen = false; setImmediate(render); });
    tray.setContextMenu(menu);
  }
  function forget() {
    clearTimeout(timer);
    timer = snapshot = null;
    render();
  }
  function sync() {
    if (enabled && started) {
      if (tray) return;
      const image = options.nativeImage.createFromPath(options.iconPath);
      image.setTemplateImage(true);
      tray = new options.Tray(image);
      tray.setToolTip('BotsTeam');
      render();
    } else {
      const old = tray;
      tray = null; menuOpen = false; shownRows = shownTitle = '';
      forget();
      old?.destroy();
    }
  }
  const state = () => ({ enabled, generation });
  const stop = () => { started = false; stopped = true; sync(); };
  return {
    start() { started = !stopped; sync(); },
    stop,
    refresh: render,
    attach(win) {
      // Snapshots must carry the generation of the page that is loaded now.
      win.webContents.on('did-navigate', () => { generation++; forget(); });
      win.webContents.on('render-process-gone', forget);
      win.on('unresponsive', forget);
      win.on('closed', stop);
    },
    setting(value) {
      if (value === undefined || value === null) return state();
      if (!plain(value, ['enabled']) || typeof value.enabled !== 'boolean') throw new Error('Invalid setting');
      if (value.enabled !== enabled) { enabled = value.enabled; options.save(enabled); sync(); }
      return state();
    },
    update(value) {
      const next = parseSnapshot(value);
      if (!next) { forget(); throw new Error('Invalid tray snapshot'); }
      if (next.generation !== generation) throw new Error('Stale tray snapshot');
      if (!next.known || !enabled || stopped) forget();
      else {
        clearTimeout(timer);
        timer = setTimeout(forget, STALE_MS);
        snapshot = next;
        render();
      }
      return state();
    },
  };
}

module.exports = { createTray, parseSnapshot, menuRows, cleanTitle, STALE_MS, MAX_BYTES };
