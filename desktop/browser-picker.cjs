'use strict';
// User-driven, single-shot element picking for the visible native Browser tab.
// Chromium's own Overlay inspect mode does the hover highlight and swallows the
// click (no page script is installed); one fixed isolated-world function then reads
// a few allowlisted fields. Nothing here is reachable from Bot browser actions,
// raw `cdp` calls or the Go state endpoint; results only go to the app UI.
const SCOPE = /^[a-f0-9]{32}$/, REQUEST = /^[a-f0-9]{32}$/;
const PICK_TIMEOUT_MS = 30000, LINGER_MS = 600;
const WORLD = 'botsteam-element-picker', GROUP = 'botsteam-element-picker';
const LIMITS = Object.freeze({ tag: 32, role: 48, selector: 384, levels: 5, text: 512, style: 64, url: 512, sample: 2048 });
const STYLE_KEYS = Object.freeze(['display', 'position', 'width', 'height', 'color', 'background-color', 'font-size', 'font-weight', 'line-height', 'border-radius']);
const BLOCKED_TAGS = new Set(['input', 'textarea', 'select', 'option', 'optgroup', 'datalist']);
const color = (r, g, b, a) => ({ r, g, b, a });
const HIGHLIGHT = Object.freeze({ showInfo: true, showStyles: false, showRulers: false, showAccessibilityInfo: false, showExtensionLines: false,
  contentColor: color(111, 168, 220, 0.35), paddingColor: color(147, 196, 125, 0.3), borderColor: color(255, 229, 153, 0.7), marginColor: color(246, 178, 107, 0.3) });
const PICKED = Object.freeze({ showInfo: false, contentColor: color(111, 168, 220, 0.45), borderColor: color(37, 99, 235, 0.9) });
// Reasons a session ends. Cancellations are silent in the UI; errors explain themselves.
const CANCELLED = new Set(['cancelled', 'timeout', 'navigated', 'panel_hidden', 'blurred', 'closed', 'detached', 'renderer_gone', 'model_command', 'superseded', 'app_reloaded']);
const SAMPLE_ERRORS = new Set(['sensitive', 'hidden', 'frame', 'unreadable', 'too_large']);

function pickError(reason) {
  return Object.assign(new Error(`pick:${reason}`), { reason });
}

// Runs once in an isolated world with `this` = the picked node. Self-contained:
// it is sent as source text, so it must not close over anything in this module.
function sampleElement() {
  'use strict';
  const BLOCKED = new Set(['input', 'textarea', 'select', 'option', 'optgroup', 'datalist']);
  const SKIP = new Set(['input', 'textarea', 'select', 'option', 'optgroup', 'datalist', 'script', 'style', 'noscript', 'template', 'iframe', 'frame', 'object', 'embed', 'canvas', 'video', 'audio']);
  const KEYS = ['display', 'position', 'width', 'height', 'color', 'background-color', 'font-size', 'font-weight', 'line-height', 'border-radius'];
  const SECRET = /pass(?:word|wd|code)?|secret|token|session|csrf|xsrf|auth|api[-_]?key|private|credential|otp|jwt|bearer|cvv|ssn/i;
  const ROLES = { a: 'link', button: 'button', nav: 'navigation', main: 'main', header: 'banner', footer: 'contentinfo', aside: 'complementary', form: 'form', img: 'img',
    ul: 'list', ol: 'list', li: 'listitem', table: 'table', dialog: 'dialog', article: 'article', summary: 'button', h1: 'heading', h2: 'heading', h3: 'heading', h4: 'heading', h5: 'heading', h6: 'heading' };
  const encoder = new TextEncoder(), bytes = value => encoder.encode(value).length;
  const cut = (value, max) => {
    if (bytes(value) <= max) return value;
    let out = '';
    for (const ch of value) { if (bytes(out + ch) > max - 3) break; out += ch; }
    return out + '…';
  };
  let el = this, frame = '', shadow = false;
  if (el && el.nodeType === 3) el = el.parentElement;
  if (!el || el.nodeType !== 1) return { error: 'unreadable' };
  // A same-origin child frame degrades to its <iframe> here; frame content is never read.
  for (let hops = 0; el.ownerDocument !== document; hops++) {
    let owner = null;
    try { owner = el.ownerDocument.defaultView && el.ownerDocument.defaultView.frameElement; } catch (_) { owner = null; }
    if (!owner || hops > 8) return { error: 'frame' };
    el = owner; frame = 'embedded';
  }
  // Shadow content degrades to its outermost host in the document.
  for (let root = el.getRootNode(), hops = 0; root && root !== document && root.host && hops < 32; root = el.getRootNode(), hops++) { el = root.host; shadow = true; }
  const secretControl = node => node.matches("[type='password' i], [autocomplete*='password' i], [autocomplete='one-time-code' i], [autocomplete^='cc-' i]");
  if (BLOCKED.has(el.localName) || el.isContentEditable || el.closest("[contenteditable]:not([contenteditable='false']), select, textarea, datalist") || secretControl(el)) return { error: 'sensitive' };
  const style = getComputedStyle(el), box = el.getBoundingClientRect();
  if (style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse' || el.closest('[hidden]') || !(box.width > 0) || !(box.height > 0)) return { error: 'hidden' };
  const safeToken = value => /^[A-Za-z_][A-Za-z0-9_-]{0,31}$/.test(value) && !SECRET.test(value) && !/\d{4,}/.test(value)
    && value.replace(/[^0-9]/g, '').length <= 3 && !(/\d/.test(value) && /[0-9a-f]{6,}/i.test(value)) && !/^(?:css|sc|jsx|emotion|styled|svelte|tw)-/i.test(value);
  const parts = [];
  for (let node = el; node && node.nodeType === 1 && parts.length < 5; node = node.parentElement) {
    const tag = node.localName;
    if (tag === 'html') break;
    if (node.id && safeToken(node.id) && document.querySelectorAll('#' + node.id).length === 1) { parts.unshift(tag + '#' + node.id); break; }
    let part = tag;
    for (const name of [...node.classList].filter(safeToken).slice(0, 2)) part += '.' + name;
    const parent = node.parentElement;
    if (parent) {
      const same = [...parent.children].filter(child => child.localName === tag);
      if (same.length > 1) part += ':nth-of-type(' + (same.indexOf(node) + 1) + ')';
    }
    parts.unshift(part);
    if (tag === 'body') break;
  }
  while (parts.length > 1 && bytes(parts.join(' > ')) > 384) parts.shift();
  let role = String(el.getAttribute('role') || '').trim().toLowerCase();
  if (!/^[a-z][a-z -]{0,47}$/.test(role)) role = ROLES[el.localName] || '';
  if (el.localName === 'a' && !el.hasAttribute('href') && role === 'link') role = '';
  // Visible text only, gathered node by node so hidden, input and secret subtrees
  // never enter the sample (no whole-subtree innerText that is cut afterwards).
  const skipped = new Map(), boundary = el.parentElement;
  const hiddenText = node => {
    for (let cur = node; cur && cur !== boundary; cur = cur.parentElement) {
      if (!skipped.has(cur)) {
        let skip = SKIP.has(cur.localName) || cur.hasAttribute('hidden') || cur.isContentEditable || secretControl(cur);
        if (!skip) { const s = getComputedStyle(cur); skip = s.display === 'none' || s.visibility === 'hidden' || s.visibility === 'collapse'; }
        skipped.set(cur, skip);
      }
      if (skipped.get(cur)) return true;
    }
    return false;
  };
  let text = '', last = null;
  const inline = node => /^(?:inline|contents)/.test(getComputedStyle(node).display);
  const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  for (let node = walker.nextNode(), seen = 0; node && seen < 2000 && text.length < 1200; node = walker.nextNode(), seen++) {
    const value = String(node.nodeValue || '').replace(/\s+/g, ' '), parent = node.parentElement;
    if (!value.trim() || !parent || hiddenText(parent)) continue;
    // Separate text from different blocks ("Title" + "Body"), not inline runs.
    if (last && parent !== last && (!inline(parent) || !inline(last))) text += ' ';
    text += value; last = parent;
  }
  const styles = {};
  for (const key of KEYS) {
    const value = style.getPropertyValue(key).trim();
    if (value && !/url\(/i.test(value) && bytes(value) <= 64) styles[key] = value;
  }
  const view = document.defaultView;
  return { tag: el.localName, role, selector: parts.join(' > '), text: cut(text.replace(/\s+/g, ' ').trim(), 512), styles,
    rect: { x: Math.round(box.x), y: Math.round(box.y), width: Math.round(box.width), height: Math.round(box.height) },
    viewport: { width: Math.round(view.innerWidth), height: Math.round(view.innerHeight) }, frame, shadow };
}
const SAMPLE_FUNCTION = sampleElement.toString();

const utf8 = value => Buffer.byteLength(value, 'utf8');
function cutBytes(value, max) {
  if (utf8(value) <= max) return value;
  let out = '';
  for (const ch of value) { if (utf8(out + ch) > max - 3) break; out += ch; }
  return out + '…';
}
// Conservative scrubbing of token-like text a page may render.
const REDACT = [
  /\bBearer\s+[A-Za-z0-9._~+/-]+=*/gi,
  /\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{4,}/g,
  /\b(?:sk|pk|rk)[-_](?:live|test|proj|ant)?[-_]?[A-Za-z0-9_-]{16,}/g,
  /\b(?:ghp|gho|ghu|ghs|ghr|github_pat)_[A-Za-z0-9_]{20,}/g,
  /\bxox[abprs]-[A-Za-z0-9-]{10,}/g,
  /\bAKIA[0-9A-Z]{16}\b/g,
  /\bAIza[0-9A-Za-z_-]{30,}/g,
  /\b[0-9a-f]{32,}\b/gi,
  /[A-Za-z0-9+/_-]{40,}={0,2}/g,
];
function redact(value) { return REDACT.reduce((text, pattern) => text.replace(pattern, '[redacted]'), value); }
const SECRET_TOKEN = /pass(?:word|wd|code)?|secret|token|session|csrf|xsrf|auth|api[-_]?key|private|credential|otp|jwt|bearer|cvv|ssn/i;
const SELECTOR_PART = /^([a-z][a-z0-9-]{0,31})(?:#([A-Za-z_][A-Za-z0-9_-]{0,31}))?((?:\.[A-Za-z_][A-Za-z0-9_-]{0,31}){0,2})(?::nth-of-type\([1-9][0-9]{0,3}\))?$/;
function validSelector(value) {
  if (typeof value !== 'string' || !value || utf8(value) > LIMITS.selector) return false;
  const parts = value.split(' > ');
  if (parts.length > LIMITS.levels) return false;
  return parts.every(part => {
    const match = SELECTOR_PART.exec(part);
    if (!match) return false;
    const tokens = [match[2] || '', ...match[3].split('.').filter(Boolean)];
    return tokens.every(token => !SECRET_TOKEN.test(token) && !/\d{4,}/.test(token));
  });
}
// origin + pathname of an http(s) page; never query, hash or credentials.
function pageURLOf(value) {
  let url;
  try { url = new URL(value); } catch { return ''; }
  if (!['http:', 'https:'].includes(url.protocol)) return '';
  const segments = url.pathname.split('/').map(segment => {
    let decoded = segment;
    try { decoded = decodeURIComponent(segment); } catch { /* keep encoded */ }
    return redact(decoded) === decoded ? segment : '[redacted]';
  });
  let out = url.origin + segments.join('/');
  while (utf8(out) > LIMITS.url && segments.length > 1) { segments.pop(); out = `${url.origin}${segments.join('/')}/…`; }
  return utf8(out) > LIMITS.url ? '' : out;
}
const finite = value => typeof value === 'number' && Number.isFinite(value);
const bound = value => Math.max(-1e6, Math.min(1e6, Math.round(value)));
// Allowlist rebuild of the page-provided result. Unknown fields never pass.
function sanitizeSample(raw, pageURL) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) throw pickError('unreadable');
  if (typeof raw.error === 'string') throw pickError(SAMPLE_ERRORS.has(raw.error) ? raw.error : 'unreadable');
  const tag = typeof raw.tag === 'string' ? raw.tag.toLowerCase() : '';
  if (!/^[a-z][a-z0-9-]{0,31}$/.test(tag)) throw pickError('unreadable');
  if (BLOCKED_TAGS.has(tag)) throw pickError('sensitive');
  if (!validSelector(raw.selector)) throw pickError('unreadable');
  const page_url = pageURLOf(pageURL);
  if (!page_url) throw pickError('unreadable');
  const rect = raw.rect, viewport = raw.viewport;
  if (!rect || !['x', 'y', 'width', 'height'].every(key => finite(rect[key])) || !viewport || !finite(viewport.width) || !finite(viewport.height)) throw pickError('unreadable');
  const sample = { tag, selector: raw.selector };
  if (typeof raw.role === 'string' && /^[a-z][a-z -]{0,47}$/.test(raw.role)) sample.role = raw.role;
  const text = typeof raw.text === 'string' ? cutBytes(redact(raw.text.replace(/\s+/g, ' ').trim()), LIMITS.text) : '';
  if (text) sample.text = text;
  const styles = {};
  if (raw.styles && typeof raw.styles === 'object' && !Array.isArray(raw.styles)) {
    for (const key of STYLE_KEYS) {
      const value = raw.styles[key];
      if (typeof value === 'string' && value && utf8(value) <= LIMITS.style && /^[A-Za-z0-9#%(),.\s/+-]+$/.test(value) && !/url\(/i.test(value)) styles[key] = value;
    }
  }
  if (Object.keys(styles).length) sample.styles = styles;
  sample.page_url = page_url;
  sample.rect = { x: bound(rect.x), y: bound(rect.y), width: Math.max(0, bound(rect.width)), height: Math.max(0, bound(rect.height)) };
  sample.viewport = { width: Math.max(0, bound(viewport.width)), height: Math.max(0, bound(viewport.height)) };
  if (raw.frame === 'embedded') sample.frame = 'embedded';
  if (raw.shadow === true) sample.shadow = true;
  // Whole-sample budget: shorten text, then drop styles from the end; never exceed.
  const size = () => utf8(JSON.stringify(sample));
  if (size() > LIMITS.sample && sample.text) {
    const over = size() - LIMITS.sample;
    const keep = Math.max(0, utf8(sample.text) - over - 3);
    sample.text = keep > 8 ? cutBytes(sample.text, keep) : undefined;
    if (!sample.text) delete sample.text;
  }
  while (size() > LIMITS.sample && sample.styles) {
    const keys = Object.keys(sample.styles);
    delete sample.styles[keys.at(-1)];
    if (keys.length === 1) delete sample.styles;
  }
  if (size() > LIMITS.sample) throw pickError('too_large');
  return sample;
}

class ElementPicker {
  // host: BrowserHost (pages, visibleScope, window, pending, activeScope, closed, hostEpoch, guestURLAllowed)
  constructor({ host, emit = () => {}, timeoutMs = PICK_TIMEOUT_MS, lingerMs = LINGER_MS, timers = null }) {
    this.host = host; this.emit = emit; this.timeoutMs = timeoutMs; this.lingerMs = lingerMs;
    this.timers = { setTimeout, clearTimeout, ...(timers || {}) };
    this.session = null; this.cleaning = 0; this.tail = Promise.resolve();
  }
  // idle -> arming -> inspecting -> sampling -> idle; any of them -> cancelling -> idle.
  get state() { return this.session ? this.session.state : this.cleaning ? 'cancelling' : 'idle'; }
  active(scope) { return !!this.session && (!scope || this.session.scope === scope); }
  // Resolves when every started cleanup has finished (Overlay off, listeners gone).
  settled() { return this.tail; }
  start(input) {
    try {
      const host = this.host;
      if (host.closed) throw pickError('closed');
      if (typeof input?.scope !== 'string' || !SCOPE.test(input.scope) || typeof input.request_id !== 'string' || !REQUEST.test(input.request_id)) throw pickError('invalid');
      if (this.session?.request_id === input.request_id && this.session.scope === input.scope) return this.session.armed.then(() => ({ ok: true, request_id: input.request_id }));
      const scope = input.scope, page = host.pages.get(scope), win = host.window;
      if (!page || page.destroyed || host.visibleScope !== scope || page.parent !== win) throw pickError('not_visible');
      if (!win || win.isDestroyed() || !win.isFocused()) throw pickError('not_focused');
      const wc = page.view.webContents;
      if (wc.isDestroyed() || page.loadError) throw pickError('no_page');
      const url = wc.getURL();
      if (!/^https?:/i.test(url) || !host.urlAllowed(url)) throw pickError('no_page');
      if ((host.pending.get(scope) || 0) > 0 || host.activeScope === scope) throw pickError('busy');
      if (this.session) this.abort('superseded');
      const session = { request_id: input.request_id, scope, page, wc, epoch: page.epoch, state: 'arming', overlay: false, group: false, work: null };
      this.session = session;
      this.listen(session);
      session.timer = this.timers.setTimeout(() => this.trigger(session, 'timeout'), this.timeoutMs);
      session.timer?.unref?.();
      session.armed = this.tail.then(() => this.arm(session));
      session.armed.catch(error => { if (this.session === session) this.finish(session, 'error', error?.reason && !CANCELLED.has(error.reason) ? error.reason : 'unavailable'); });
      return session.armed.then(() => ({ ok: true, request_id: session.request_id }));
    } catch (error) { return Promise.reject(error?.reason ? error : pickError('unavailable')); }
  }
  // Idempotent: an unknown or already finished request still succeeds.
  cancel(input) {
    if (typeof input?.scope !== 'string' || !SCOPE.test(input.scope) || typeof input.request_id !== 'string' || !REQUEST.test(input.request_id)) return Promise.reject(pickError('invalid'));
    const session = this.session;
    if (session && session.request_id === input.request_id && session.scope === input.scope) this.finish(session, 'cancelled', 'cancelled');
    return Promise.resolve({ ok: true, request_id: input.request_id });
  }
  // Host-side triggers (hide, destroy, navigation, model command) for one page.
  pageEvent(page, reason) {
    for (const session of [this.session, this.lingering]) if (session && session.page === page) this.trigger(session, reason);
  }
  abort(reason) { const session = this.session; if (session) this.finish(session, 'cancelled', reason); }
  trigger(session, reason) {
    if (this.session === session) this.finish(session, CANCELLED.has(reason) ? 'cancelled' : 'error', reason);
    else session.interrupt?.();
  }
  check(session) {
    if (this.session !== session) throw pickError('cancelled');
    if (session.page.epoch !== session.epoch || session.page.destroyed || session.wc.isDestroyed()) { this.finish(session, 'cancelled', 'navigated'); throw pickError('navigated'); }
  }
  send(session, method, params = {}) { return session.wc.debugger.sendCommand(method, params); }
  async arm(session) {
    this.check(session);
    await session.page.cdp.attach(session.wc);
    this.check(session);
    session.overlay = true;
    await this.send(session, 'Overlay.enable');
    this.check(session);
    await this.send(session, 'Overlay.setInspectMode', { mode: 'searchForNode', highlightConfig: HIGHLIGHT });
    this.check(session);
    session.state = 'inspecting';
  }
  listen(session) {
    const { wc } = session, win = this.host.window, app = win && !win.isDestroyed() ? win.webContents : null, off = [];
    const on = (target, name, fn) => { if (!target?.on) return; target.on(name, fn); off.push(() => { try { target.off?.(name, fn) ?? target.removeListener?.(name, fn); } catch { /* destroyed */ } }); };
    on(wc.debugger, 'message', (_event, method, params) => {
      if (this.session !== session) return;
      if (method === 'Overlay.inspectNodeRequested') this.picked(session, params?.backendNodeId);
      else if (method === 'Overlay.inspectModeCanceled') this.trigger(session, 'cancelled');
    });
    on(wc.debugger, 'detach', () => { session.detached = true; this.trigger(session, 'detached'); });
    // Esc inside the guest page never reaches the page while picking.
    on(wc, 'before-input-event', (event, input) => {
      if (this.session === session && input?.type === 'keyDown' && input.key === 'Escape') { event.preventDefault(); this.trigger(session, 'cancelled'); }
    });
    on(wc, 'did-start-navigation', (_event, _url, _inPlace, mainFrame) => { if (mainFrame !== false) this.trigger(session, 'navigated'); });
    on(wc, 'did-navigate-in-page', (_event, _url, mainFrame) => { if (mainFrame !== false) this.trigger(session, 'navigated'); });
    on(wc, 'render-process-gone', () => this.trigger(session, 'renderer_gone'));
    on(wc, 'destroyed', () => this.trigger(session, 'closed'));
    on(win, 'blur', () => this.trigger(session, 'blurred'));
    on(win, 'closed', () => this.trigger(session, 'closed'));
    on(app, 'did-start-navigation', (_event, _url, inPlace, mainFrame) => { if (mainFrame !== false && !inPlace) this.trigger(session, 'app_reloaded'); });
    on(app, 'render-process-gone', () => this.trigger(session, 'app_reloaded'));
    session.unlisten = () => { for (const fn of off.splice(0)) fn(); };
  }
  picked(session, backendNodeId) {
    if (session.state !== 'inspecting' || !Number.isSafeInteger(backendNodeId) || backendNodeId <= 0) return;
    session.state = 'sampling';
    session.work = this.sample(session, backendNodeId);
    session.work.then(sample => {
      if (this.session !== session) return;
      session.highlight = backendNodeId;
      this.finish(session, 'picked', '', sample);
    }, error => {
      if (this.session === session) this.finish(session, 'error', SAMPLE_ERRORS.has(error?.reason) ? error.reason : 'unreadable');
    });
  }
  async sample(session, backendNodeId) {
    await this.send(session, 'Overlay.setInspectMode', { mode: 'none', highlightConfig: HIGHLIGHT });
    this.check(session);
    const tree = await this.send(session, 'Page.getFrameTree');
    const frameId = tree?.frameTree?.frame?.id;
    if (typeof frameId !== 'string' || !frameId) throw pickError('unreadable');
    this.check(session);
    const world = await this.send(session, 'Page.createIsolatedWorld', { frameId, worldName: WORLD, grantUniveralAccess: false });
    if (!Number.isSafeInteger(world?.executionContextId)) throw pickError('unreadable');
    this.check(session);
    session.group = true;
    let resolved;
    try { resolved = await this.send(session, 'DOM.resolveNode', { backendNodeId, executionContextId: world.executionContextId, objectGroup: GROUP }); }
    catch { throw pickError('frame'); }
    const objectId = resolved?.object?.objectId;
    if (typeof objectId !== 'string' || !objectId) throw pickError('frame');
    this.check(session);
    const result = await this.send(session, 'Runtime.callFunctionOn', { objectId, functionDeclaration: SAMPLE_FUNCTION, returnByValue: true, awaitPromise: false, silent: true, objectGroup: GROUP });
    this.check(session);
    if (result?.exceptionDetails) throw pickError('unreadable');
    return sanitizeSample(result?.result?.value, session.wc.getURL());
  }
  finish(session, status, reason, sample) {
    if (this.session !== session) return;
    this.session = null;
    session.state = 'done';
    this.timers.clearTimeout(session.timer);
    const event = { scope: session.scope, request_id: session.request_id, host_epoch: this.host.hostEpoch, status };
    if (sample) event.sample = sample;
    if (reason) event.reason = reason;
    this.cleaning++;
    const cleanup = this.tail.then(() => this.cleanup(session, status === 'picked'));
    this.tail = cleanup.catch(() => {}).then(() => { this.cleaning--; });
    try { Promise.resolve(this.emit(event)).catch(() => {}); } catch { /* A UI sink never blocks the host. */ }
  }
  // Serial, best effort. Never detaches the shared CDP session used by Bot commands.
  async cleanup(session, picked) {
    try {
      await session.armed?.catch(() => {});
      await session.work?.catch(() => {});
      const { wc } = session;
      const usable = () => !session.detached && !wc.isDestroyed() && wc.debugger.isAttached();
      const send = async (method, params) => { if (usable()) { try { await wc.debugger.sendCommand(method, params || {}); } catch { /* page changed */ } } };
      if (picked && session.highlight && this.lingerMs > 0 && usable()) {
        await send('Overlay.highlightNode', { backendNodeId: session.highlight, highlightConfig: PICKED });
        this.lingering = session;
        await new Promise(resolve => {
          const timer = this.timers.setTimeout(resolve, this.lingerMs);
          session.interrupt = () => { this.timers.clearTimeout(timer); resolve(); };
        });
        this.lingering = null; session.interrupt = null;
      }
      if (session.overlay) {
        await send('Overlay.setInspectMode', { mode: 'none', highlightConfig: HIGHLIGHT });
        await send('Overlay.hideHighlight');
        await send('Overlay.disable');
      }
      if (session.group) await send('Runtime.releaseObjectGroup', { objectGroup: GROUP });
    } finally { session.unlisten?.(); }
  }
  close() { this.abort('closed'); }
}

module.exports = { ElementPicker, sanitizeSample, pageURLOf, validSelector, redact, SAMPLE_FUNCTION, sampleElement, LIMITS, STYLE_KEYS, PICK_TIMEOUT_MS, HIGHLIGHT };
