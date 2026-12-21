'use strict';
const { app, BrowserWindow, WebContentsView, session, nativeImage } = require('electron');
const { randomBytes } = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const { BrowserCdp, isAllowedCdpMethod } = require('./vendor/pi-browser-cdp/browser-cdp.cjs');
const { ElementPicker } = require('./browser-picker.cjs');
const SCOPE = /^[a-f0-9]{32}$/;
const MAX_IMAGE_BASE64 = Math.floor(1.4 * 1024 * 1024);
// Hidden pages idle this long give back their renderer (upstream PI-Desktop #2805).
const IDLE_RELEASE_MS = 30 * 60 * 1000, MAX_RELEASED = 64;
const READ_ONLY_CDP = new Set([
  'Page.enable', 'Page.getLayoutMetrics', 'DOM.enable', 'DOM.getDocument',
  'DOM.querySelector', 'DOM.querySelectorAll', 'DOM.getBoxModel', 'DOM.describeNode',
  'DOM.getOuterHTML', 'DOM.getAttributes', 'Runtime.enable', 'Runtime.getProperties',
  'Accessibility.enable', 'Accessibility.getFullAXTree', 'Accessibility.getPartialAXTree', 'Console.enable',
]);
const FRAME_OR_INPUT_CDP = new Set([
  'Runtime.callFunctionOn', 'Runtime.awaitPromise',
  'Input.dispatchMouseEvent', 'Input.dispatchKeyEvent', 'Input.insertText',
]);
function validScope(scope) {
  if (typeof scope !== 'string' || !SCOPE.test(scope)) throw new Error('Invalid browser scope');
  return scope;
}
// Chromium's built-in PDF viewer is a component extension. Its exact origin
// (sub-frame and sub-resources) plus shared chrome://resources sub-resources are
// allowed so PDFs render inside the guest (verified on Electron 43). Top-level
// navigation still accepts only http(s)/about:blank.
const PDF_VIEWER_ORIGIN = 'chrome-extension://mhjfbmdgcfjbbpaeojofohoefgiehjai/';
function guestSubresourceAllowed(value, baseURL) {
  if (typeof value === 'string' && (value.startsWith(PDF_VIEWER_ORIGIN) || value.startsWith('chrome://resources/'))) return true;
  return guestURLAllowed(value, baseURL);
}
function guestFrameAllowed(value, baseURL, mainFrame) {
  if (!mainFrame && typeof value === 'string' && value.startsWith(PDF_VIEWER_ORIGIN)) return true;
  return guestURLAllowed(value, baseURL);
}
function guestURLAllowed(value, baseURL) {
  if (value === 'about:blank') return true;
  try {
    const url = new URL(value), base = new URL(baseURL);
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) return false;
    // Deny this server's port even through DNS/loopback aliases. Other dev ports work.
    const port = url.port || (url.protocol === 'https:' ? '443' : '80');
    const basePort = base.port || '80';
    if (port === basePort) return url.origin === base.origin && url.pathname.startsWith('/preview/');
    return true;
  } catch { return false; }
}
// Per-tab (Go browserScope) mute preference. Only `muted: true` entries are kept,
// bounded and oldest-first; `audible` is live state and never persisted.
const AUDIO_FILE = 'browser-audio.json', MAX_MUTED_SCOPES = 512;
class AudioPreferences {
  constructor(file, fsImpl = fs) {
    this.file = file; this.fs = fsImpl; this.muted = new Map();
    if (!file) return;
    try {
      const data = JSON.parse(fsImpl.readFileSync(file, 'utf8'));
      if (data?.v === 1 && data.muted && typeof data.muted === 'object' && !Array.isArray(data.muted)) {
        const entries = Object.entries(data.muted).filter(([scope, at]) => SCOPE.test(scope) && Number.isFinite(at)).sort((a, b) => a[1] - b[1]);
        for (const [scope, at] of entries.slice(-MAX_MUTED_SCOPES)) this.muted.set(scope, at);
      }
    } catch { /* Missing or invalid file: nothing is muted. */ }
  }
  isMuted(scope) { return this.muted.has(scope); }
  // Atomic replace; on any failure memory is unchanged and the error propagates.
  set(scope, muted) {
    const next = new Map(this.muted);
    next.delete(scope);
    if (muted) next.set(scope, Date.now());
    while (next.size > MAX_MUTED_SCOPES) next.delete(next.keys().next().value);
    if (this.file) {
      const tmp = `${this.file}.${process.pid}.tmp`;
      this.fs.mkdirSync(path.dirname(this.file), { recursive: true, mode: 0o700 });
      this.fs.writeFileSync(tmp, JSON.stringify({ v: 1, muted: Object.fromEntries(next) }), { mode: 0o600 });
      try { this.fs.renameSync(tmp, this.file); } catch (error) { try { this.fs.rmSync(tmp, { force: true }); } catch { /* best effort */ } throw error; }
    }
    this.muted = next;
  }
}
function defaultAudioFile() {
  try { return path.join(app.getPath('userData'), AUDIO_FILE); } catch { return null; }
}
function trustedAppSender(event, win, baseURL) {
  if (!win || win.isDestroyed() || event.sender !== win.webContents) return false;
  const frame = event.senderFrame;
  if (!frame || frame !== win.webContents.mainFrame) return false;
  try { return new URL(frame.url).origin === new URL(baseURL).origin; } catch { return false; }
}
// Bound the complete wire JSON, including metadata, UTF-8 and JSON escaping.
function boundRuntimeResult(result) {
  const limit = 64 * 1024;
  if (Buffer.byteLength(JSON.stringify(result), 'utf8') <= limit) return result;
  const source = typeof result.value === 'string' ? result.value : JSON.stringify(result.value);
  const out = { ...result, value: { truncated: true, json: '' } };
  if (Buffer.byteLength(JSON.stringify(out), 'utf8') > limit) throw new Error('Browser result metadata exceeds limit');
  let low = 0, high = source.length;
  while (low < high) {
    const mid = Math.ceil((low + high) / 2);
    out.value.json = source.slice(0, mid);
    if (Buffer.byteLength(JSON.stringify(out), 'utf8') <= limit) low = mid;
    else high = mid - 1;
  }
  out.value.json = source.slice(0, low);
  if (/[\uD800-\uDBFF]$/.test(out.value.json)) out.value.json = out.value.json.slice(0, -1);
  return out;
}
class BrowserHost {
  // idleMs / timers / now are injectable for tests; idleMs <= 0 disables idle release.
  // onPick receives element-picker results; they are for the local app UI only and
  // must never be routed to the Go state endpoint like onState.
  constructor({ window, baseURL, isolated = false, onState = () => {}, onPick = () => {}, audioFile = defaultAudioFile(), idleMs = IDLE_RELEASE_MS, timers = null, now = Date.now, picker = {} }) {
    this.window = window;
    this.baseURL = baseURL;
    this.onState = onState;
    this.onPick = onPick;
    this.pages = new Map();
    this.visibleScope = null;
    this.activeScope = null;
    this.tail = Promise.resolve();
    // Mute commits are serialized separately so they never wait behind a navigation.
    this.muteTail = Promise.resolve();
    this.audioPrefs = new AudioPreferences(audioFile);
    // Per-launch identity plus per-scope monotonic revision, kept across LRU rebuilds,
    // lets the UI drop late pushes (scope + host_epoch + revision).
    this.hostEpoch = randomBytes(8).toString('hex');
    this.audio = new Map();
    this.closed = false;
    this.now = now;
    this.picker = new ElementPicker({ ...picker, host: this, emit: event => this.onPick(event) });
    this.idleMs = Number.isFinite(idleMs) && idleMs > 0 ? idleMs : 0;
    this.pending = new Map(); // scope -> queued or running commands
    this.released = new Map(); // scope -> { url, title } of an idle-released page, reopened on next use
    this.selectedScope = null; // last tab shown in the panel; stays exempt while hidden behind an overlay
    this.partition = isolated ? `work-browser-${randomBytes(16).toString('hex')}` : 'persist:work-browser';
    this.session = session.fromPartition(this.partition);
    this.session.setPermissionRequestHandler((_wc, _permission, callback) => callback(false));
    this.session.setPermissionCheckHandler(() => false);
    this.session.setDevicePermissionHandler(() => false);
    this.session.on('will-download', event => event.preventDefault());
    this.session.webRequest.onBeforeRequest({ urls: ['<all_urls>'] }, (details, callback) => {
      const allowed = details.resourceType === 'mainFrame' ? guestURLAllowed(details.url, this.baseURL) : guestSubresourceAllowed(details.url, this.baseURL);
      callback({ cancel: !allowed });
    });
    this.backing = new BrowserWindow({
      show: false, skipTaskbar: true, width: 1280, height: 900,
      webPreferences: { sandbox: true, contextIsolation: true, nodeIntegration: false, backgroundThrottling: true },
    });
    this.backing.loadURL('about:blank').catch(() => {});
    const clock = { setInterval, clearInterval, ...(timers || {}) };
    this.clearIdleTimer = () => {};
    if (this.idleMs) {
      const timer = clock.setInterval(() => this.releaseIdle(), Math.max(1000, Math.min(60000, Math.floor(this.idleMs / 4))));
      timer?.unref?.(); // never keeps the app (or a test) alive
      this.clearIdleTimer = () => clock.clearInterval(timer);
    }
  }
  enqueue(task) {
    const next = this.tail.then(() => {
      if (this.closed) throw new Error('Browser host closed');
      return task();
    });
    this.tail = next.catch(() => {});
    return next;
  }
  state(page) {
    const wc = page.view.webContents;
    return { scope: page.scope, url: wc.getURL() || 'about:blank', title: wc.getTitle(),
      can_go_back: wc.navigationHistory.canGoBack(), can_go_forward: wc.navigationHistory.canGoForward() };
  }
  audioRecord(scope) {
    let record = this.audio.get(scope);
    if (!record) { record = { revision: 0, mutedRevision: 0 }; this.audio.set(scope, record); }
    return record;
  }
  audioState(scope) {
    const page = this.pages.get(scope), record = this.audioRecord(scope);
    return { muted: this.audioPrefs.isMuted(scope), audible: !!page?.audible && !page.view.webContents.isDestroyed(),
      revision: record.revision, host_epoch: this.hostEpoch };
  }
  // Panel/UI state. The audio fields are enumerable, so Electron IPC structured clone
  // carries them to the app UI, while JSON (the Go state endpoint, which rejects
  // unknown fields) sees only the base state through the non-enumerable toJSON.
  publicState(page, base = this.state(page)) {
    const full = { ...base, ...this.audioState(base.scope) };
    Object.defineProperty(full, 'toJSON', { value: () => base, enumerable: false });
    return full;
  }
  emitState(state) {
    try { Promise.resolve(this.onState(state)).catch(() => {}); } catch { /* A state sink never blocks the host. */ }
  }
  changed(page) {
    if (this.closed || page.view.webContents.isDestroyed()) return;
    this.audioRecord(page.scope).revision++;
    this.emitState(this.publicState(page));
  }
  invalidate(page) { page.snapshotId = null; page.epoch += 1; this.picker.pageEvent(page, 'navigated'); }
  urlAllowed(url) { return guestURLAllowed(url, this.baseURL); }
  // restore: reopen an idle-released tab at its last URL (skipped when the caller navigates anyway).
  page(scope, { restore = true } = {}) {
    validScope(scope);
    let page = this.pages.get(scope);
    if (page) { page.used = this.now(); return page; }
    if (this.pages.size >= 8) {
      const candidates = [...this.pages.values()].filter(p => p.scope !== this.visibleScope && p.scope !== this.activeScope).sort((a, b) => a.used - b.used);
      this.destroyPage(candidates[0]);
    }
    const view = new WebContentsView({ webPreferences: {
      partition: this.partition, sandbox: true, contextIsolation: true, nodeIntegration: false,
      webSecurity: true, allowRunningInsecureContent: false, backgroundThrottling: true,
      navigateOnDragDrop: false, disableDialogs: true, disableHtmlFullscreenWindowResize: true,
    } });
    page = { scope, view, cdp: new BrowserCdp(), snapshotId: null, epoch: 0, used: this.now(), parent: this.backing,
      rect: { x: 0, y: 0, width: 1280, height: 800 }, loadError: null };
    this.pages.set(scope, page);
    this.backing.contentView.addChildView(view);
    view.setBounds(page.rect);
    const wc = view.webContents;
    // Restore the tab's mute before its first load, so nothing can play unmuted.
    // Chromium keeps it across navigations and renderer restarts of this view.
    wc.setAudioMuted(this.audioPrefs.isMuted(scope));
    page.audible = false;
    wc.on('audio-state-changed', event => {
      if (page.destroyed || this.pages.get(scope) !== page) return; // late event from an evicted view
      page.audible = !!event?.audible; this.changed(page);
    });
    wc.setWindowOpenHandler(() => ({ action: 'deny' }));
    wc.on('will-attach-webview', event => event.preventDefault());
    const guard = (event, url) => {
      if (!guestURLAllowed(url, this.baseURL)) {
        event.preventDefault();
        page.loadError = 'Navigation denied by browser host';
        this.invalidate(page);
      }
    };
    wc.on('will-navigate', guard);
    wc.on('will-redirect', guard);
    wc.on('will-frame-navigate', (event) => {
      if (!guestFrameAllowed(event.url, this.baseURL, event.isMainFrame !== false)) guard(event, event.url);
    });
    wc.on('did-start-navigation', (_event, _url, _inPlace, mainFrame) => {
      if (mainFrame) { page.loadError = null; this.invalidate(page); }
    });
    wc.on('did-fail-load', (_event, code, description, _url, mainFrame) => {
      if (mainFrame && code !== -3) { page.loadError = `Navigation failed: ${description} (${code})`; this.changed(page); }
    });
    for (const name of ['did-navigate', 'did-navigate-in-page', 'did-stop-loading', 'page-title-updated']) {
      wc.on(name, () => this.changed(page));
    }
    // Guest has no preload, native IPC bridge, popup, permissions or downloads.
    wc.on('render-process-gone', () => { this.picker.pageEvent(page, 'renderer_gone'); this.invalidate(page); page.loadError = 'Browser renderer exited'; });
    // New WebContentsViews otherwise have an uninitialized empty target. Give
    // state/snapshot and scoped CDP a real blank document before the first action.
    // An idle-released tab reopens at its URL instead (mute was applied above); a
    // failed reload is reported through loadError like any other navigation.
    const rest = this.released.get(scope);
    this.released.delete(scope);
    page.ready = restore && rest ? wc.loadURL(rest.url).catch(() => {}) : wc.loadURL('about:blank');
    page.ready.catch(() => {}); // destroyed/evicted pages are handled by the command deadline
    return page;
  }
  // Releasable: hidden and not the selected tab, no queued/running command, not
  // loading or playing sound, and unused for idleMs.
  idleReleasable(page, now) {
    if (page.destroyed || page.parent === this.window) return false;
    if ([this.visibleScope, this.selectedScope, this.activeScope].includes(page.scope)) return false;
    if ((this.pending.get(page.scope) || 0) > 0 || page.audible) return false;
    const wc = page.view.webContents;
    try { if (wc.isDestroyed() || wc.isCurrentlyAudible?.() || wc.isLoading?.()) return false; } catch { return false; }
    return now - page.used >= this.idleMs;
  }
  releaseIdle(now = this.now()) {
    if (this.closed || !this.idleMs) return [];
    const released = [];
    for (const page of [...this.pages.values()]) if (this.idleReleasable(page, now)) { this.release(page); released.push(page.scope); }
    return released;
  }
  // Destroy the renderer but remember where the tab was. The mute preference is
  // already persisted per scope and is re-applied before the reopened page loads.
  release(page) {
    const wc = page.view.webContents, url = wc.getURL();
    if (url && url !== 'about:blank' && guestURLAllowed(url, this.baseURL)) {
      this.released.delete(page.scope);
      this.released.set(page.scope, { url, title: wc.getTitle() || '' });
      while (this.released.size > MAX_RELEASED) this.released.delete(this.released.keys().next().value);
    }
    this.destroyPage(page);
  }
  destroyPage(page) {
    if (!page) return;
    this.picker.pageEvent(page, 'closed');
    // An evicted/cancelled audible page can no longer play: publish that, or the UI
    // keeps its "playing" marker until some unrelated state arrives.
    const wasAudible = !!page.audible && !this.closed;
    let base = null;
    if (wasAudible) {
      page.audible = false;
      try { base = page.view.webContents.isDestroyed() ? this.blankState(page.scope) : this.state(page); } catch { base = this.blankState(page.scope); }
    }
    page.destroyed = true;
    const hadFocus = this.guestFocused(page);
    if (page.parent && !page.parent.isDestroyed()) page.parent.contentView.removeChildView(page.view);
    if (hadFocus) this.restoreAppFocus();
    page.cdp.detach(page.view.webContents);
    if (!page.view.webContents.isDestroyed()) page.view.webContents.close({ waitForBeforeUnload: false });
    if (this.pages.get(page.scope) === page) this.pages.delete(page.scope);
    if (this.visibleScope === page.scope) this.visibleScope = null;
    if (wasAudible) {
      this.audioRecord(page.scope).revision++;
      this.emitState(this.publicState(page, base));
    }
  }
  // A focused guest that leaves the window (hidden behind an overlay, switched or
  // closed) takes keyboard focus with it: the app page is left with no focus at all,
  // so its inputs show no caret. Hand focus back to the app page in that case only.
  guestFocused(page) {
    try { return page.parent === this.window && !page.view.webContents.isDestroyed() && page.view.webContents.isFocused(); } catch { return false; }
  }
  restoreAppFocus() {
    const win = this.window;
    if (!win || win.isDestroyed() || !win.isFocused() || win.webContents.isDestroyed()) return;
    win.webContents.focus();
  }
  hide(page) {
    this.picker.pageEvent(page, 'panel_hidden');
    const hadFocus = this.guestFocused(page);
    if (page.parent === this.window && !this.window.isDestroyed()) this.window.contentView.removeChildView(page.view);
    if (page.parent !== this.backing) this.backing.contentView.addChildView(page.view);
    page.parent = this.backing;
    page.view.setBounds({ x: 0, y: 0, width: page.rect.width, height: page.rect.height });
    if (this.visibleScope === page.scope) this.visibleScope = null;
    page.used = this.now(); // the idle clock starts when the page leaves the panel
    if (hadFocus) this.restoreAppFocus();
  }
  present(input) {
    validScope(input.scope);
    if (typeof input.visible !== 'boolean') throw new Error('visible must be boolean');
    // Hiding an absent page must not create it or evict another session.
    if (!input.visible) {
      const old = this.pages.get(input.scope);
      if (old) this.hide(old);
      return old ? this.state(old) : { scope: input.scope };
    }
    const rect = input.rect;
    if (!rect || !['x', 'y', 'width', 'height'].every(k => Number.isFinite(rect[k]))) throw new Error('Invalid panel rectangle');
    const [width, height] = this.window.getContentSize();
    const x = Math.max(0, Math.min(width, Math.round(rect.x)));
    const y = Math.max(0, Math.min(height, Math.round(rect.y)));
    const bounds = { x, y, width: Math.max(0, Math.min(width - x, Math.round(rect.width))),
      height: Math.max(0, Math.min(height - y, Math.round(rect.height))) };
    if (bounds.width < 1 || bounds.height < 1) return this.present({ ...input, visible: false });
    const page = this.page(input.scope);
    if (this.visibleScope && this.visibleScope !== page.scope) this.hide(this.pages.get(this.visibleScope));
    if (page.parent !== this.window) {
      this.backing.contentView.removeChildView(page.view);
      this.window.contentView.addChildView(page.view);
    }
    page.parent = this.window;
    page.rect = bounds;
    page.view.setBounds(bounds);
    this.visibleScope = this.selectedScope = page.scope;
    page.used = this.now();
    return this.state(page);
  }
  async navigation(page, action, url) {
    const wc = page.view.webContents;
    this.invalidate(page);
    page.loadError = null;
    if (action === 'navigate') {
      if (typeof url !== 'string' || !guestURLAllowed(url, this.baseURL)) throw new Error('Navigation URL denied');
      await wc.loadURL(url);
    } else {
      if (action === 'back' && !wc.navigationHistory.canGoBack()) throw new Error('No back history');
      if (action === 'forward' && !wc.navigationHistory.canGoForward()) throw new Error('No forward history');
      await new Promise((resolve, reject) => {
        const finish = error => { cleanup(); error ? reject(error) : resolve(); };
        const done = () => finish(page.loadError ? new Error(page.loadError) : null);
        const inPage = (_event, _url, mainFrame) => { if (mainFrame) done(); };
        const destroyed = () => finish(new Error('Browser page closed during navigation'));
        const fail = (_event, code, description, _url, mainFrame) => {
          if (mainFrame && code !== -3) finish(new Error(`Navigation failed: ${description} (${code})`));
        };
        const cleanup = () => {
          clearTimeout(timer); wc.off('did-stop-loading', done); wc.off('did-fail-load', fail);
          wc.off('did-navigate-in-page', inPage); wc.off('destroyed', destroyed);
        };
        const timer = setTimeout(() => { finish(new Error('Navigation timed out')); wc.stop(); }, 20000);
        wc.on('did-stop-loading', done); wc.on('did-fail-load', fail);
        wc.on('did-navigate-in-page', inPage); wc.on('destroyed', destroyed);
        try {
          if (action === 'reload') wc.reload();
          else if (action === 'back') wc.navigationHistory.goBack();
          else wc.navigationHistory.goForward();
        } catch (error) { finish(error); }
      });
    }
    if (page.loadError) throw new Error(page.loadError);
  }
  async screenshot(page, fullPage) {
    const wc = page.view.webContents;
    // browser-cdp bounds the encoded capture by devicePixelRatio (scaled = it did);
    // the nativeImage pass below remains the safety valve for pixels and bytes.
    const image = await page.cdp.withFocus(wc, () => page.cdp.screenshot(wc, { fullPage }));
    let bitmap = nativeImage.createFromBuffer(Buffer.from(image.data, 'base64'));
    if (bitmap.isEmpty()) throw new Error('Screenshot is empty');
    let { width, height } = bitmap.getSize();
    const scale = Math.min(1, 1280 / width, 2048 / height);
    let resized = !!image.scaled || scale < 1, quality = 70;
    if (scale < 1) bitmap = bitmap.resize({ width: Math.max(1, Math.floor(width * scale)), height: Math.max(1, Math.floor(height * scale)) });
    let buffer = scale < 1 ? bitmap.toJPEG(quality) : Buffer.from(image.data, 'base64');
    while (buffer.toString('base64').length > MAX_IMAGE_BASE64) {
      if (quality > 35) quality -= 10;
      else {
        const size = bitmap.getSize();
        bitmap = bitmap.resize({ width: Math.max(1, Math.floor(size.width * .8)), height: Math.max(1, Math.floor(size.height * .8)) });
        resized = true;
      }
      buffer = bitmap.toJPEG(quality);
    }
    ({ width, height } = bitmap.getSize());
    return { image_base64: buffer.toString('base64'), mime_type: 'image/jpeg', width, height,
      quality, resized, truncated: false, full_page: !!fullPage };
  }
  command(input, origin = 'model') {
    // Counted from enqueue, so a queued command also keeps its page from idle release.
    const scope = typeof input?.scope === 'string' && SCOPE.test(input.scope) ? input.scope : null;
    if (scope) this.pending.set(scope, (this.pending.get(scope) || 0) + 1);
    // An automated (or navigating) action ends a pick on that page first, so a Bot
    // click can never be taken for the user's choice; it runs after the Overlay is off.
    const picking = scope && input.action !== 'state' && this.pages.get(scope);
    if (picking) this.picker.pageEvent(picking, origin === 'panel' ? 'navigated' : 'model_command');
    const run = this.enqueue(async () => {
      if (picking) await this.picker.settled();
      const page = this.page(input.scope, { restore: input.action !== 'navigate' }), wc = page.view.webContents;
      const deadline = Number.isFinite(input.deadline_ms) ? input.deadline_ms : Date.now() + 20000;
      if (deadline <= Date.now()) throw new Error('Browser command deadline exceeded');
      this.activeScope = page.scope;
      let timer;
      try {
        return await Promise.race([
          this.execute(page, input),
          new Promise((_resolve, reject) => {
            timer = setTimeout(() => {
              this.invalidate(page);
              reject(new Error('Browser command deadline exceeded; page closed to cancel pending effects'));
              // Destroy, rather than just racing an unresolved CDP call: it must
              // never resume later and apply input after the reported timeout.
              this.destroyPage(page);
            }, Math.min(60000, deadline - Date.now()));
          }),
        ]);
      } finally { clearTimeout(timer); this.activeScope = null; page.used = this.now(); }
    });
    if (!scope) return run;
    const settle = () => { const left = (this.pending.get(scope) || 1) - 1; if (left > 0) this.pending.set(scope, left); else this.pending.delete(scope); };
    run.then(settle, settle);
    return run;
  }
  async execute(page, input) {
    await page.ready;
    const wc = page.view.webContents, action = input.action;
    const withFocus = run => page.cdp.withFocus(wc, run);
    let extra = {};
    switch (action) {
      case 'navigate': case 'back': case 'forward': case 'reload':
        await this.navigation(page, action, input.url); break;
      case 'snapshot': {
        if (page.loadError) throw new Error(page.loadError);
        const epoch = page.epoch;
        extra = await page.cdp.snapshot(wc);
        if (page.epoch !== epoch) throw new Error('Page changed during snapshot; request snapshot again');
        page.snapshotId = randomBytes(16).toString('hex');
        extra.snapshot_id = page.snapshotId; break;
      }
      case 'click': case 'fill':
        if (!page.snapshotId || input.snapshot_id !== page.snapshotId) throw new Error('Stale snapshot_id; request snapshot again');
        if (typeof input.uid !== 'string' || !/^e[1-9][0-9]*$/.test(input.uid)) throw new Error('Invalid accessibility UID');
        if (action === 'fill') {
          if (typeof input.text !== 'string') throw new Error('fill requires text');
          await withFocus(() => page.cdp.fill(wc, input.uid, input.text));
        } else await withFocus(() => page.cdp.click(wc, input.uid));
        this.invalidate(page); break;
      case 'press':
        if (typeof input.key !== 'string' || !input.key) throw new Error('press requires key');
        if (input.uid !== undefined && (!page.snapshotId || input.snapshot_id !== page.snapshotId)) throw new Error('Stale snapshot_id; request snapshot again');
        if (input.uid !== undefined && (typeof input.uid !== 'string' || !/^e[1-9][0-9]*$/.test(input.uid))) throw new Error('Invalid accessibility UID');
        await withFocus(() => page.cdp.press(wc, input.key, input.uid));
        this.invalidate(page); break;
      case 'screenshot': extra = await this.screenshot(page, input.fullPage === true); break;
      case 'evaluate':
        if (typeof input.expression !== 'string') throw new Error('evaluate requires expression');
        this.invalidate(page);
        extra.value = await withFocus(() => page.cdp.evaluate(wc, input.expression)); break;
      case 'console': await page.cdp.attach(wc); extra.messages = page.cdp.console(input.limit); break;
      case 'cdp': {
        const method = typeof input.method === 'string' ? input.method.trim() : '';
        if (!isAllowedCdpMethod(method) || method === 'Page.bringToFront') throw new Error(`CDP method not allowed: ${method}`);
        const params = input.params || {};
        if (!params || typeof params !== 'object' || Array.isArray(params)) throw new Error('Invalid CDP params');
        if (!READ_ONLY_CDP.has(method)) this.invalidate(page);
        // Enforce the same bounded screenshot/evaluation contract through raw CDP.
        if (method === 'Page.captureScreenshot') extra = await this.screenshot(page, false);
        else if (method === 'Runtime.evaluate') extra.value = await withFocus(() => page.cdp.evaluate(wc, String(params.expression || '')));
        else if (method === 'Page.reload') await this.navigation(page, 'reload');
        else if (FRAME_OR_INPUT_CDP.has(method)) extra.value = await withFocus(() => page.cdp.send(wc, method, params));
        else extra.value = await page.cdp.send(wc, method, params);
        break;
      }
      case 'state': break;
      default: throw new Error(`Unknown browser action: ${action}`);
    }
    this.changed(page);
    const result = { ok: true, action, ...this.state(page), ...extra };
    return action === 'evaluate' || action === 'cdp' && String(input.method).startsWith('Runtime.') ? boundRuntimeResult(result) : result;
  }
  blankState(scope) { return { scope, url: 'about:blank', title: '', can_go_back: false, can_go_forward: false }; }
  // State of a tab without a live page: an idle-released tab still shows where it was.
  restingState(scope) {
    const rest = this.released.get(scope);
    return rest ? { ...this.blankState(scope), url: rest.url, title: rest.title } : this.blankState(scope);
  }
  // Set (not toggle) one tab's mute with compare-and-set on the revision the UI saw.
  // Persist and apply together; any failure restores the previous value and rejects.
  setMuted(input) {
    const run = async () => {
      if (this.closed) throw new Error('Browser host closed');
      const scope = validScope(input.scope);
      if (typeof input.muted !== 'boolean') throw new Error('muted must be boolean');
      if (!Number.isSafeInteger(input.expected_revision) || input.expected_revision < 0) throw new Error('expected_revision must be a non-negative integer');
      const record = this.audioRecord(scope);
      if (input.expected_revision < record.mutedRevision || input.expected_revision > record.revision) throw new Error('Browser tab state changed; refresh and retry');
      const page = this.pages.get(scope), previous = this.audioPrefs.isMuted(scope);
      const wc = page && !page.view.webContents.isDestroyed() ? page.view.webContents : null;
      if (previous !== input.muted) {
        if (wc) wc.setAudioMuted(input.muted);
        try { this.audioPrefs.set(scope, input.muted); }
        catch (error) {
          if (wc) try { wc.setAudioMuted(previous); } catch { /* reported below */ }
          throw new Error(`Could not save the tab mute setting: ${error.message}`);
        }
        if (wc) this.changed(page); else record.revision++;
        record.mutedRevision = record.revision;
      }
      return { ...(wc ? this.state(page) : this.restingState(scope)), ...this.audioState(scope) };
    };
    const next = this.muteTail.then(run);
    this.muteTail = next.catch(() => {});
    return next;
  }
  panel(input) {
    if (!input || typeof input !== 'object') return Promise.reject(new Error('Invalid panel message'));
    const withAudio = result => ({ ...result, ...this.audioState(result.scope) });
    if (input.op === 'present') {
      // Presentation must not wait for a twenty-second model navigation. It
      // changes only native attachment, never the command's scoped target.
      try {
        if (this.closed) throw new Error('Browser host closed');
        return Promise.resolve(withAudio(this.present(input)));
      } catch (error) { return Promise.reject(error); }
    }
    if (input.op === 'set_muted') return this.setMuted(input);
    // Element picking: only for the visible, focused page; results arrive via onPick.
    if (input.op === 'pick_start' || input.op === 'pick_cancel') {
      if (this.closed) return Promise.reject(new Error('Browser host closed'));
      return input.op === 'pick_start' ? this.picker.start(input) : this.picker.cancel(input);
    }
    if (!['navigate', 'back', 'forward', 'reload', 'state'].includes(input.op)) return Promise.reject(new Error('Panel operation denied'));
    // Reading a hidden tab's state never creates (or evicts for) a page.
    if (input.op === 'state') {
      try {
        if (this.closed) throw new Error('Browser host closed');
        if (!this.pages.has(validScope(input.scope))) return Promise.resolve(withAudio(this.restingState(input.scope)));
      } catch (error) { return Promise.reject(error); }
    }
    return this.command({ ...input, action: input.op }, 'panel').then(withAudio);
  }
  close() {
    this.closed = true;
    this.picker.close();
    this.clearIdleTimer();
    for (const page of [...this.pages.values()]) this.destroyPage(page);
    if (!this.backing.isDestroyed()) this.backing.destroy();
  }
}
module.exports = { BrowserHost, AudioPreferences, IDLE_RELEASE_MS, guestURLAllowed, guestSubresourceAllowed, guestFrameAllowed, trustedAppSender, validScope };
