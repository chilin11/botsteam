import type { WebContents } from "electron";

/** Chrome DevTools Protocol revision attached to the work-panel guest. */
export const BROWSER_CDP_PROTOCOL = "1.3";

/**
 * Deny-by-default CDP methods the public `pi.browser.cdp` API may send.
 * Cookie, storage, target, and network-interception methods stay off this list.
 */
export const BROWSER_CDP_ALLOWLIST = new Set([
  "Page.enable",
  "Page.reload",
  "Page.captureScreenshot",
  "Page.getLayoutMetrics",
  "Page.bringToFront",
  "DOM.enable",
  "DOM.getDocument",
  "DOM.querySelector",
  "DOM.querySelectorAll",
  "DOM.getBoxModel",
  "DOM.describeNode",
  "DOM.scrollIntoViewIfNeeded",
  "DOM.getOuterHTML",
  "DOM.getAttributes",
  "Runtime.enable",
  "Runtime.evaluate",
  "Runtime.callFunctionOn",
  "Runtime.getProperties",
  "Runtime.awaitPromise",
  "Input.dispatchMouseEvent",
  "Input.dispatchKeyEvent",
  "Input.insertText",
  "Accessibility.enable",
  "Accessibility.getFullAXTree",
  "Accessibility.getPartialAXTree",
  "Console.enable",
]);

const MAX_EVALUATE_CHARS = 64 * 1024;
const MAX_CONSOLE_MESSAGES = 100;
const SCREENSHOT_MAX_WIDTH = 1280;
const SCREENSHOT_MAX_HEIGHT = 2048;

export type BrowserConsoleMessage = {
  type: string;
  text: string;
  timestamp: number;
};

export type AxValue = { type?: string; value?: unknown };

export type AxNode = {
  nodeId?: string;
  ignored?: boolean;
  role?: { value?: string };
  name?: { value?: string };
  value?: AxValue;
  properties?: { name?: string; value?: AxValue }[];
  backendDOMNodeId?: number;
  childIds?: string[];
};

const MAX_AX_VALUE_CHARS = 120;

/**
 * Value and interaction state of one AX node as ` value="..." checked focused`
 * so a snapshot can verify fill/click results without a screenshot. Chromium
 * masks password values in the accessibility tree.
 */
export function axDetails(node: AxNode, name = ""): string {
  const parts: string[] = [];
  const raw = node.value?.value;
  if ((typeof raw === "string" || typeof raw === "number") && String(raw) !== "" && String(raw) !== name) {
    const text = String(raw);
    parts.push(`value=${JSON.stringify(text.length > MAX_AX_VALUE_CHARS ? `${text.slice(0, MAX_AX_VALUE_CHARS)}…` : text)}`);
  }
  for (const property of node.properties ?? []) {
    const value = property.value?.value;
    switch (property.name) {
      case "checked":
      case "pressed":
        if (value === "true" || value === true) parts.push(property.name);
        else if (value === "mixed") parts.push(`${property.name}=mixed`);
        break;
      case "expanded":
        if (typeof value === "boolean") parts.push(value ? "expanded" : "collapsed");
        break;
      case "selected":
      case "disabled":
      case "focused":
      case "required":
      case "readonly":
      case "modal":
        if (value === true) parts.push(property.name);
        break;
      case "invalid":
        if (typeof value === "string" && value !== "false") parts.push("invalid");
        break;
    }
  }
  return parts.length ? ` ${parts.join(" ")}` : "";
}

const KEY_ALIASES: Record<string, string> = {
  esc: "Escape", return: "Enter", del: "Delete", space: " ", spacebar: " ",
  up: "ArrowUp", down: "ArrowDown", left: "ArrowLeft", right: "ArrowRight", pgup: "PageUp", pgdn: "PageDown",
};
const NAMED_KEYS: Record<string, { code: string; keyCode: number; text?: string }> = {
  Enter: { code: "Enter", keyCode: 13, text: "\r" }, Tab: { code: "Tab", keyCode: 9 },
  Escape: { code: "Escape", keyCode: 27 }, Backspace: { code: "Backspace", keyCode: 8 },
  Delete: { code: "Delete", keyCode: 46 }, Insert: { code: "Insert", keyCode: 45 }, " ": { code: "Space", keyCode: 32, text: " " },
  ArrowUp: { code: "ArrowUp", keyCode: 38 }, ArrowDown: { code: "ArrowDown", keyCode: 40 },
  ArrowLeft: { code: "ArrowLeft", keyCode: 37 }, ArrowRight: { code: "ArrowRight", keyCode: 39 },
  Home: { code: "Home", keyCode: 36 }, End: { code: "End", keyCode: 35 },
  PageUp: { code: "PageUp", keyCode: 33 }, PageDown: { code: "PageDown", keyCode: 34 },
  ...Object.fromEntries(Array.from({ length: 12 }, (_, i) => [`F${i + 1}`, { code: `F${i + 1}`, keyCode: 112 + i }])),
};
const MODIFIER_BITS: Record<string, number> = { alt: 1, option: 1, control: 2, ctrl: 2, meta: 4, cmd: 4, command: 4, shift: 8 };

export type KeyPress = { key: string; code: string; keyCode: number; text?: string; modifiers: number };

/** Parse "Enter", "a", "Shift+Tab" or "Control+k" into one CDP key press; null if unsupported. */
export function parseKeyCombo(combo: string): KeyPress | null {
  const trimmed = combo.trim();
  const parts = trimmed.endsWith("++") ? [...trimmed.slice(0, -2).split("+"), "+"] : trimmed.split("+");
  let modifiers = 0;
  for (const part of parts.slice(0, -1)) {
    const bit = MODIFIER_BITS[part.trim().toLowerCase()];
    if (!bit) return null;
    modifiers |= bit;
  }
  const last = parts[parts.length - 1] ?? "";
  const named = KEY_ALIASES[last.trim().toLowerCase()] ?? Object.keys(NAMED_KEYS).find((name) => name.toLowerCase() === last.trim().toLowerCase());
  const shortcut = (modifiers & 7) !== 0;
  if (named !== undefined) {
    const key = NAMED_KEYS[named];
    return { key: named, code: key.code, keyCode: key.keyCode, modifiers, ...(key.text && !shortcut ? { text: key.text } : {}) };
  }
  if ([...last].length !== 1) return null;
  const upper = last.toUpperCase();
  const key = modifiers & 8 ? upper : last;
  const code = /^[A-Z]$/.test(upper) ? `Key${upper}` : /^[0-9]$/.test(last) ? `Digit${last}` : "";
  const keyCode = code ? upper.charCodeAt(0) : 0;
  return { key, code, keyCode, modifiers, ...(shortcut ? {} : { text: key }) };
}

// Typing goes through the browser's editing pipeline (like Playwright's fill)
// rather than assigning .value: frameworks such as React track the instance
// value setter and ignore script assignments, leaving their state unchanged.
// Value-only controls use the prototype setter, which those trackers observe.
const FILL_PREPARE = `function (value) {
  const el = this, view = el.ownerDocument.defaultView;
  const set = proto => { Object.getOwnPropertyDescriptor(proto, "value").set.call(el, value); };
  const fire = () => { el.dispatchEvent(new Event("input", { bubbles: true })); el.dispatchEvent(new Event("change", { bubbles: true })); };
  if (el.disabled === true) return { error: "element is disabled" };
  if (el instanceof view.HTMLSelectElement) {
    const options = Array.from(el.options);
    const option = options.find(o => o.value === value) || options.find(o => o.label.trim() === value.trim());
    if (!option) return { error: "no <select> option with that value or label; options: " + options.slice(0, 20).map(o => JSON.stringify(o.label.trim() || o.value)).join(", ") };
    el.focus({ preventScroll: true });
    value = option.value; set(view.HTMLSelectElement.prototype); fire();
    return { mode: "set" };
  }
  if (el instanceof view.HTMLInputElement || el instanceof view.HTMLTextAreaElement) {
    if (el.readOnly) return { error: "element is read-only" };
    const type = el instanceof view.HTMLInputElement ? el.type : "textarea";
    if (["checkbox", "radio", "button", "submit", "reset", "image", "file", "hidden"].includes(type)) return { error: "fill does not apply to <input type=" + type + ">; use click" };
    el.focus({ preventScroll: true });
    if (["date", "time", "datetime-local", "month", "week", "color", "range"].includes(type)) { set(view.HTMLInputElement.prototype); fire(); return { mode: "set" }; }
    el.select();
    return { mode: "type" };
  }
  if (el.isContentEditable) {
    el.focus({ preventScroll: true });
    const range = el.ownerDocument.createRange(); range.selectNodeContents(el);
    const selection = view.getSelection(); selection.removeAllRanges(); selection.addRange(range);
    return { mode: "type" };
  }
  return { error: "element is not fillable; use the uid of an input, textarea, select or contenteditable element" };
}`;

export type SnapshotResult = {
  tree: string;
  url: string;
  title: string;
};

export function isAllowedCdpMethod(method: string): boolean {
  return BROWSER_CDP_ALLOWLIST.has(method.trim());
}

type ViewportMetrics = { pageX?: number; pageY?: number; clientWidth?: number; clientHeight?: number };
export type LayoutMetrics = {
  contentSize?: { width?: number; height?: number };
  cssContentSize?: { width?: number; height?: number };
  visualViewport?: ViewportMetrics;
  cssVisualViewport?: ViewportMetrics;
};

/**
 * The page's devicePixelRatio (device scale factor x page zoom), derived from
 * Page.getLayoutMetrics: the visual viewport in device pixels over the same
 * viewport in CSS pixels. Read from the browser, not page script, so a page
 * cannot redefine window.devicePixelRatio to inflate a capture. Unknown -> 1.
 */
export function layoutDevicePixelRatio(metrics: LayoutMetrics | undefined): number {
  const ratio = Number(metrics?.visualViewport?.clientWidth) / Number(metrics?.cssVisualViewport?.clientWidth);
  return Number.isFinite(ratio) && ratio > 0 ? Math.min(8, Math.max(0.25, ratio)) : 1;
}

/** clip.scale keeping a CSS-sized capture within the encoded pixel bounds. */
export function boundedCaptureScale(width: number, height: number, ratio: number): number {
  return Math.min(1, SCREENSHOT_MAX_WIDTH / (width * ratio), SCREENSHOT_MAX_HEIGHT / (height * ratio));
}

/**
 * Flatten an accessibility tree into indented text with stable `eN` uids.
 * Ignored nodes are skipped; uids map to backend DOM node ids for click/fill.
 */
export function flattenAxTree(nodes: AxNode[]): {
  tree: string;
  uids: Map<string, number>;
} {
  const byId = new Map<string, AxNode>();
  for (const node of nodes) {
    if (typeof node.nodeId === "string") byId.set(node.nodeId, node);
  }
  const childIds = new Set<string>();
  for (const node of nodes) {
    for (const id of node.childIds ?? []) childIds.add(id);
  }
  const roots = nodes.filter(
    (node) => typeof node.nodeId === "string" && !childIds.has(node.nodeId),
  );
  const uids = new Map<string, number>();
  const lines: string[] = [];
  let next = 1;

  const walk = (node: AxNode, depth: number) => {
    if (!node.ignored) {
      const role = node.role?.value?.trim() || "Generic";
      const name = node.name?.value?.trim() ?? "";
      const uid = `e${next}`;
      next += 1;
      if (typeof node.backendDOMNodeId === "number") {
        uids.set(uid, node.backendDOMNodeId);
      }
      const label = name ? `${role} ${JSON.stringify(name)}` : role;
      lines.push(`${"  ".repeat(depth)}- ${uid} ${label}${axDetails(node, name)}`);
    }
    for (const childId of node.childIds ?? []) {
      const child = byId.get(childId);
      if (child) walk(child, node.ignored ? depth : depth + 1);
    }
  };
  for (const root of roots) walk(root, 0);
  return { tree: lines.join("\n") || "(empty)", uids };
}

function consoleText(args: unknown): string {
  if (!Array.isArray(args)) return String(args ?? "");
  return args
    .map((arg) => {
      if (!arg || typeof arg !== "object") return String(arg);
      const record = arg as { value?: unknown; description?: string; type?: string };
      if (typeof record.value === "string") return record.value;
      if (record.value !== undefined) return String(record.value);
      if (typeof record.description === "string") return record.description;
      return record.type ?? "";
    })
    .filter(Boolean)
    .join(" ");
}

/**
 * CDP session bound to one guest WebContents. Re-attaches when the view is
 * recreated. Snapshot uids are valid only until the next snapshot.
 */
export class BrowserCdp {
  private attachedId: number | null = null;
  private uids = new Map<string, number>();
  private messages: BrowserConsoleMessage[] = [];
  private onDebuggerMessage?: (
    event: unknown,
    method: string,
    params: unknown,
  ) => void;

  isAttached(wc: WebContents): boolean {
    return this.attachedId === wc.id && !wc.isDestroyed() && wc.debugger.isAttached();
  }

  async attach(wc: WebContents): Promise<void> {
    if (wc.isDestroyed()) {
      throw new Error("browser guest is not available");
    }
    if (this.isAttached(wc)) return;
    this.detach();
    if (!wc.debugger.isAttached()) {
      wc.debugger.attach(BROWSER_CDP_PROTOCOL);
    }
    this.attachedId = wc.id;
    this.onDebuggerMessage = (_event, method, params) => {
      if (method !== "Runtime.consoleAPICalled" && method !== "Console.messageAdded") {
        return;
      }
      const record = params && typeof params === "object" ? (params as Record<string, unknown>) : {};
      const type =
        typeof record.type === "string"
          ? record.type
          : typeof (record.message as { level?: string } | undefined)?.level === "string"
            ? (record.message as { level: string }).level
            : "log";
      const text =
        method === "Console.messageAdded"
          ? String((record.message as { text?: string } | undefined)?.text ?? "")
          : consoleText(record.args);
      this.messages.push({ type, text, timestamp: Date.now() });
      if (this.messages.length > MAX_CONSOLE_MESSAGES) this.messages.shift();
    };
    wc.debugger.on("message", this.onDebuggerMessage);
    // No Runtime.enable (upstream #2796): with the Runtime domain on, console.table
    // timing exposes the debugger and anti-debugging sites close the guest, and
    // each console call is recorded twice. Console.enable still reports console
    // messages; Runtime.evaluate/callFunctionOn do not need the domain enabled.
    // An explicit raw `cdp` Runtime.enable still works when a caller opts in.
    await wc.debugger.sendCommand("Console.enable");
    await wc.debugger.sendCommand("Page.enable");
    await wc.debugger.sendCommand("DOM.enable");
    await wc.debugger.sendCommand("Accessibility.enable");
  }

  // BrowserHost serializes guest operations. Wake the page only for work that
  // needs focus or compositor frames; attaching to read AX/console must not
  // make a hidden page look visible indefinitely.
  async withFocus<T>(wc: WebContents, run: () => Promise<T>): Promise<T> {
    await this.attach(wc);
    try {
      await wc.debugger.sendCommand("Emulation.setFocusEmulationEnabled", { enabled: true });
      return await run();
    } finally {
      if (this.isAttached(wc)) {
        try {
          await wc.debugger.sendCommand("Emulation.setFocusEmulationEnabled", { enabled: false });
        } catch {
          // Detaching releases Chromium's emulation if the renderer/session
          // changed during the command. A subsequent snapshot can reattach.
          this.detach(wc);
        }
      }
    }
  }

  detach(wc?: WebContents): void {
    const target = wc && !wc.isDestroyed() ? wc : null;
    if (target?.debugger.isAttached()) {
      if (this.onDebuggerMessage) {
        target.debugger.off("message", this.onDebuggerMessage);
      }
      try {
        target.debugger.detach();
      } catch {
        // Already detached.
      }
    }
    this.onDebuggerMessage = undefined;
    this.attachedId = null;
    this.uids.clear();
  }

  async send(wc: WebContents, method: string, params?: unknown): Promise<unknown> {
    if (!isAllowedCdpMethod(method)) {
      throw Object.assign(new Error(`CDP method not allowed: ${method}`), {
        code: "PERMISSION_DENIED",
      });
    }
    await this.attach(wc);
    return wc.debugger.sendCommand(
      method,
      (params && typeof params === "object" ? params : {}) as Record<string, unknown>,
    );
  }

  async snapshot(wc: WebContents): Promise<SnapshotResult> {
    await this.attach(wc);
    const raw = (await wc.debugger.sendCommand("Accessibility.getFullAXTree")) as {
      nodes?: AxNode[];
    };
    const flattened = flattenAxTree(Array.isArray(raw?.nodes) ? raw.nodes : []);
    this.uids = flattened.uids;
    return {
      tree: flattened.tree,
      url: wc.getURL(),
      title: wc.getTitle(),
    };
  }

  // The capture is encoded in device pixels (CSS size x devicePixelRatio). Bound
  // it at the source (upstream #2730) so a high-DPI viewport or full page is not
  // encoded oversized and then decoded and shrunk again by the host.
  async screenshot(
    wc: WebContents,
    input: { fullPage?: boolean } = {},
  ): Promise<{ mimeType: string; data: string; scaled: boolean }> {
    await this.attach(wc);
    let clip: { x: number; y: number; width: number; height: number; scale: number } | undefined;
    const metrics = (await wc.debugger.sendCommand("Page.getLayoutMetrics")) as LayoutMetrics;
    const ratio = layoutDevicePixelRatio(metrics);
    if (input.fullPage) {
      const size = metrics?.cssContentSize ?? metrics?.contentSize ?? { width: 0, height: 0 };
      const width = Math.max(1, Number(size.width) || 1);
      const height = Math.max(1, Number(size.height) || 1);
      clip = { x: 0, y: 0, width, height, scale: boundedCaptureScale(width, height, ratio) };
    } else {
      // Viewport: clip to the visible area (document coordinates) only when it
      // would exceed the bounds; otherwise keep the plain viewport capture.
      const view = metrics?.cssVisualViewport;
      const width = Number(view?.clientWidth), height = Number(view?.clientHeight);
      if (width > 0 && height > 0 && Number.isFinite(width) && Number.isFinite(height)) {
        const scale = boundedCaptureScale(width, height, ratio);
        if (scale < 1) clip = { x: Number(view?.pageX) || 0, y: Number(view?.pageY) || 0, width, height, scale };
      }
    }
    const capture = wc.debugger.sendCommand("Page.captureScreenshot", {
      format: "jpeg",
      quality: 70,
      // Only a full page captures beyond the viewport; a viewport clip must not relayout the page.
      ...(clip ? { clip, ...(input.fullPage ? { captureBeyondViewport: true } : {}) } : {}),
    });
    // A hidden Windows WebContentsView may have no active compositor surface.
    // Electron's native capture raises the capturer count for the same frame
    // without showing/focusing its BrowserWindow. Queue both readbacks together;
    // retain the bounded full-page CDP image, not the native viewport image.
    const wake = process.platform === "win32" ? wc.capturePage(undefined, { stayAwake: true }) : undefined;
    const [result] = (await Promise.all([capture, wake])) as [{ data?: string }, unknown];
    if (typeof result?.data !== "string" || !result.data) {
      throw new Error("screenshot produced no data");
    }
    return { mimeType: "image/jpeg", data: result.data, scaled: !!clip && clip.scale < 1 };
  }

  async click(wc: WebContents, uid: string): Promise<void> {
    const backendNodeId = this.requireUid(uid);
    await this.attach(wc);
    const resolved = (await wc.debugger.sendCommand("DOM.resolveNode", { backendNodeId })) as {
      object?: { objectId?: string };
    };
    const objectId = resolved.object?.objectId;
    if (!objectId) throw Object.assign(new Error(`could not resolve ${uid}`), { code: "NOT_FOUND" });
    // CDP box quads can include the detached native view's offscreen offset.
    // Resolve the actual element in its page viewport, then use trusted input.
    const evaluated = (await wc.debugger.sendCommand("Runtime.callFunctionOn", {
      objectId,
      functionDeclaration: `function () {
        const view = this.ownerDocument.defaultView;
        let rect = this.getBoundingClientRect();
        if (rect.left < 0 || rect.top < 0 || rect.right > view.innerWidth || rect.bottom > view.innerHeight) {
          this.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
        }
        return new Promise(resolve => view.requestAnimationFrame(() => view.requestAnimationFrame(() => {
          rect = this.getBoundingClientRect();
          const left = Math.max(0, rect.left), right = Math.min(view.innerWidth, rect.right);
          const top = Math.max(0, rect.top), bottom = Math.min(view.innerHeight, rect.bottom);
          resolve(right > left && bottom > top ? { x: (left + right) / 2, y: (top + bottom) / 2 } : null);
        })));
      }`,
      awaitPromise: true,
      returnByValue: true,
    })) as { result?: { value?: { x?: number; y?: number } | null } };
    const point = evaluated.result?.value;
    if (typeof point?.x !== "number" || typeof point.y !== "number" || !Number.isFinite(point.x) || !Number.isFinite(point.y)) {
      throw Object.assign(new Error(`no visible box for ${uid}`), { code: "NOT_FOUND" });
    }
    const { x, y } = point;
    await wc.debugger.sendCommand("Input.dispatchMouseEvent", {
      type: "mouseMoved", x, y, button: "none", buttons: 0,
    });
    await wc.debugger.sendCommand("Input.dispatchMouseEvent", {
      type: "mousePressed",
      x,
      y,
      button: "left",
      buttons: 1,
      clickCount: 1,
    });
    await wc.debugger.sendCommand("Input.dispatchMouseEvent", {
      type: "mouseReleased",
      x,
      y,
      button: "left",
      clickCount: 1,
      buttons: 0,
    });
  }

  async fill(wc: WebContents, uid: string, text: string): Promise<void> {
    const backendNodeId = this.requireUid(uid);
    await this.attach(wc);
    const resolved = (await wc.debugger.sendCommand("DOM.resolveNode", { backendNodeId })) as {
      object?: { objectId?: string };
    };
    const objectId = resolved.object?.objectId;
    if (!objectId) {
      throw Object.assign(new Error(`could not resolve ${uid}`), { code: "NOT_FOUND" });
    }
    const prepared = (await wc.debugger.sendCommand("Runtime.callFunctionOn", {
      objectId,
      functionDeclaration: FILL_PREPARE,
      arguments: [{ value: text }],
      returnByValue: true,
    })) as { result?: { value?: { mode?: string; error?: string } } };
    const outcome = prepared.result?.value;
    if (outcome?.error) throw Object.assign(new Error(outcome.error), { code: "INVALID_ARGUMENT" });
    if (outcome?.mode !== "type") return;
    if (text) {
      await wc.debugger.sendCommand("Input.insertText", { text });
      return;
    }
    const del = { key: "Delete", code: "Delete", windowsVirtualKeyCode: 46 };
    await wc.debugger.sendCommand("Input.dispatchKeyEvent", { type: "rawKeyDown", ...del });
    await wc.debugger.sendCommand("Input.dispatchKeyEvent", { type: "keyUp", ...del });
  }

  /** Trusted key press on the focused element, or on `uid` after focusing it. */
  async press(wc: WebContents, combo: string, uid?: string): Promise<void> {
    const press = parseKeyCombo(combo);
    if (!press) {
      throw Object.assign(
        new Error(`unsupported key "${combo}"; use e.g. Enter, Tab, Escape, ArrowDown, Backspace, a, Shift+Tab or Control+k`),
        { code: "INVALID_ARGUMENT" },
      );
    }
    const backendNodeId = uid === undefined ? undefined : this.requireUid(uid);
    await this.attach(wc);
    if (backendNodeId !== undefined) await wc.debugger.sendCommand("DOM.focus", { backendNodeId });
    const base = { key: press.key, code: press.code, windowsVirtualKeyCode: press.keyCode, nativeVirtualKeyCode: press.keyCode, modifiers: press.modifiers };
    await wc.debugger.sendCommand("Input.dispatchKeyEvent", press.text
      ? { type: "keyDown", ...base, text: press.text, unmodifiedText: press.text }
      : { type: "rawKeyDown", ...base });
    await wc.debugger.sendCommand("Input.dispatchKeyEvent", { type: "keyUp", ...base });
  }

  async evaluate(wc: WebContents, expression: string): Promise<unknown> {
    await this.attach(wc);
    const result = (await wc.debugger.sendCommand("Runtime.evaluate", {
      expression,
      returnByValue: true,
      awaitPromise: true,
    })) as {
      result?: { value?: unknown; description?: string; type?: string };
      exceptionDetails?: { text?: string; exception?: { description?: string } };
    };
    if (result.exceptionDetails) {
      const message =
        result.exceptionDetails.exception?.description ||
        result.exceptionDetails.text ||
        "evaluation failed";
      throw Object.assign(new Error(message), { code: "TOOL_FAILED" });
    }
    const value = result.result?.value ?? result.result?.description ?? null;
    const serialized = JSON.stringify(value);
    if (serialized && serialized.length > MAX_EVALUATE_CHARS) {
      return {
        truncated: true,
        value: serialized.slice(0, MAX_EVALUATE_CHARS),
      };
    }
    return value;
  }

  console(limit = 50): BrowserConsoleMessage[] {
    const cap = Math.min(MAX_CONSOLE_MESSAGES, Math.max(1, Math.floor(limit) || 50));
    return this.messages.slice(-cap);
  }

  private requireUid(uid: string): number {
    const id = this.uids.get(uid.trim());
    if (typeof id !== "number") {
      throw Object.assign(
        new Error(`unknown or stale uid "${uid}"; call snapshot first`),
        { code: "INVALID_ARGUMENT" },
      );
    }
    return id;
  }
}
