"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const ROOT = path.resolve(__dirname, "..");

function makeEl(tag = "div") {
  const listeners = new Map();
  const classes = new Set();
  const attrs = new Map();
  const node = {
    tagName: tag.toUpperCase(),
    children: [],
    style: {},
    dataset: {},
    hidden: false,
    disabled: false,
    value: "",
    textContent: "",
    title: "",
    placeholder: "",
    selectionStart: 0,
    selectionEnd: 0,
    parentElement: null,
    classList: {
      add(...xs) { xs.forEach(x => classes.add(x)); },
      remove(...xs) { xs.forEach(x => classes.delete(x)); },
      toggle(x, on) { if (on === undefined) { if (classes.has(x)) classes.delete(x); else classes.add(x); } else if (on) classes.add(x); else classes.delete(x); },
      contains(x) { return classes.has(x); }
    },
    get className() { return [...classes].join(" "); },
    set className(v) { classes.clear(); String(v || "").split(/\s+/).filter(Boolean).forEach(x => classes.add(x)); },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? null; },
    append(...xs) { for (const x of xs) if (x) { x.parentElement = node; node.children.push(x); } },
    appendChild(x) { if (x) { x.parentElement = node; node.children.push(x); } return x; },
    replaceChildren(...xs) { node.children = []; node.append(...xs); },
    after(x) {
      if (!node.parentElement) return;
      const idx = node.parentElement.children.indexOf(node);
      x.parentElement = node.parentElement;
      node.parentElement.children.splice(idx + 1, 0, x);
    },
    remove() {
      if (!node.parentElement) return;
      const idx = node.parentElement.children.indexOf(node);
      if (idx >= 0) node.parentElement.children.splice(idx, 1);
      node.parentElement = null;
    },
    focus() {},
    select() {},
    setSelectionRange(a, b) { node.selectionStart = a; node.selectionEnd = b; },
    scrollIntoView() {},
    querySelector(sel) {
      const cls = sel.startsWith(".") ? sel.slice(1) : "";
      for (const c of node.children) {
        if (cls && c.classList?.contains(cls)) return c;
        const deep = c.querySelector?.(sel);
        if (deep) return deep;
      }
      return null;
    },
    querySelectorAll(sel) {
      const out = [], cls = sel.startsWith(".") ? sel.slice(1) : "";
      for (const c of node.children) {
        if (cls && c.classList?.contains(cls)) out.push(c);
        if (c.querySelectorAll) out.push(...c.querySelectorAll(sel));
      }
      return out;
    },
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    dispatch(type, ev = {}) {
      ev.preventDefault = ev.preventDefault || (() => { ev._prevented = true; });
      ev.stopImmediatePropagation = ev.stopImmediatePropagation || (() => {});
      for (const fn of listeners.get(type) || []) fn(ev);
      return ev;
    }
  };
  return node;
}

function loadScripts(names, extra = {}) {
  const byId = new Map();
  const doc = {
    visibilityState: "visible",
    _listeners: new Map(),
    createElement: tag => makeEl(tag),
    getElementById: id => { if (!byId.has(id)) byId.set(id, makeEl("div")); return byId.get(id); },
    querySelectorAll: () => [],
    addEventListener(type, fn) { if (!doc._listeners.has(type)) doc._listeners.set(type, []); doc._listeners.get(type).push(fn); }
  };
  const win = {
    document: doc,
    _listeners: new Map(),
    addEventListener(type, fn) { if (!win._listeners.has(type)) win._listeners.set(type, []); win._listeners.get(type).push(fn); },
    Blob,
    File: typeof File === "function" ? File : undefined,
    URLSearchParams,
    setTimeout,
    clearTimeout,
    AbortController,
    ...extra
  };
  win.window = win;
  const ctx = vm.createContext(win);
  for (const name of names) {
    vm.runInContext(fs.readFileSync(path.join(ROOT, "web", name), "utf8"), ctx, { filename: name });
  }
  return { win, doc, byId };
}

test("ReviewComments scopes drafts, formats path+range+snippet, and preserves on failed send", () => {
  let scope = "projA:conv1";
  let jumped = null;
  const { win, doc } = loadScripts(["review-comments.js"]);
  const rc = new win.BotsTeamReviewComments.ReviewComments({
    language: () => "zh",
    scope: () => scope,
    open: (p, m, l) => { jumped = { p, m, l }; }
  });

  const c1 = rc.add({ path: "internal/api/diff.go", startLine: 12, endLine: 15, snippet: "func foo() {\n  return\n}", comment: "补充错误处理" });
  const c2 = rc.add({ path: "web/app.js", startLine: 42, endLine: 42, snippet: "const x = 1;", comment: "不要硬编码" });
  assert.ok(c1 && c2);
  assert.equal(rc.list().length, 2);

  // Scope isolation
  scope = "projB:conv2";
  rc.refresh();
  assert.equal(rc.list().length, 0);
  assert.equal(doc.getElementById("chat-review-chips").hidden, true);

  scope = "projA:conv1";
  rc.refresh();
  assert.equal(rc.list().length, 2);
  const snap = rc.capture();
  const formatted = rc.formatForPrompt("请修复这两处", snap);
  assert.match(formatted, /internal\/api\/diff\.go:L12-L15/);
  assert.match(formatted, /func foo\(\)/);
  assert.match(formatted, /补充错误处理/);
  assert.match(formatted, /web\/app\.js:L42/);

  // Clicking chip jumps back to file + line
  const chips = doc.getElementById("chat-review-chips").querySelectorAll(".review-chip-jump");
  assert.equal(chips.length, 2);
  chips[0].dispatch("click");
  assert.deepEqual(jumped, { p: "internal/api/diff.go", m: "diff", l: 12 });

  // Without calling sent(snap), comments stay intact (e.g. failed send).
  assert.equal(rc.list().length, 2);
  rc.sent(snap);
  assert.equal(rc.list().length, 0);
});

test("RuntimeCapabilities drives capability checks and startupPhase labels", () => {
  const { win } = loadScripts(["runtime-capabilities.js"]);
  const acp = win.BotsTeamCapabilities.of({ provider_id: "antigravity-acp" });
  assert.equal(acp.compact_retention_notes, false);
  assert.equal(acp.native_browser, true);
  assert.equal(acp.attachments_remote, false);
  assert.equal(win.BotsTeamCapabilities.supports({ provider_id: "openai" }, "compact_retention_notes"), true);
  assert.match(win.BotsTeamCapabilities.startupLabel("resuming_session", false), /恢复历史会话/);
  assert.match(win.BotsTeamCapabilities.startupLabel("waiting_mcp", true), /MCP/);
});

test("QueuePolish recalls latest queued task on Alt+Up and promotes head to Steer on Cmd+Shift+Enter without touching draft", async () => {
  const calls = [];
  const { win, doc } = loadScripts(["queue-polish.js"]);
  const input = doc.getElementById("chat-input-text");
  const tasks = [
    { id: "t_run", status: "running", run_id: "run_1", created_at: "2026-01-01T00:00:00Z", description: "active" },
    { id: "t_q1", status: "pending", created_at: "2026-01-01T00:01:00Z", description: "first queued" },
    { id: "t_q2", status: "pending", created_at: "2026-01-01T00:02:00Z", description: "second queued" }
  ];
  const qp = new win.BotsTeamQueuePolish.QueuePolish({
    language: () => "en",
    tasks: () => tasks,
    runningRoot: () => tasks[0],
    api: async (url, opts) => {
      calls.push({ url, opts });
      return { ok: true, status: 200, json: async () => ({ id: "st_1", status: "queued" }) };
    }
  });

  // 1. Promote head queued task without modifying current draft
  input.value = "my unfinished draft";
  await qp.promoteHeadToSteer();
  assert.equal(input.value, "my unfinished draft");
  assert.equal(calls[0].url, "/api/tasks/t_run/steer");
  assert.equal(calls[0].opts.body.message, "first queued");
  assert.equal(calls[1].url, "/api/tasks/t_q1/cancel");

  // 2. Recall latest queued task when composer is empty
  input.value = "";
  await qp.recallQueuedTask(tasks[2]);
  assert.equal(input.value, "second queued");
  assert.equal(calls[2].url, "/api/tasks/t_q2/cancel");

  // 3. Delayed cancel on Alt+Up must NOT overwrite new text typed by user in the meantime
  const notices = [];
  let releaseCancel;
  const qpRace = new win.BotsTeamQueuePolish.QueuePolish({
    language: () => "zh",
    scope: () => "p1:c1",
    tasks: () => tasks,
    runningRoot: () => tasks[0],
    notice: (msg, err) => notices.push({ msg, err: !!err }),
    api: async (url) => {
      if (url.endsWith("/cancel")) {
        await new Promise(r => { releaseCancel = r; });
        return { ok: true, status: 200, json: async () => ({}) };
      }
      return { ok: true, status: 200, json: async () => ({ id: "st_2", status: "queued" }) };
    }
  });
  input.value = "";
  const pendingRecall = qpRace.recallQueuedTask(tasks[2]);
  input.value = "用户刚刚新输入的内容";
  releaseCancel();
  await pendingRecall;
  assert.equal(input.value, "用户刚刚新输入的内容");

  // 4. Promote to Steer when cancel returns 409 must report warning instead of clean success
  const warnNotices = [];
  const qpWarn = new win.BotsTeamQueuePolish.QueuePolish({
    language: () => "zh",
    tasks: () => tasks,
    runningRoot: () => tasks[0],
    notice: (msg, err) => warnNotices.push({ msg, err: !!err }),
    api: async (url) => {
      if (url.endsWith("/steer")) return { ok: true, status: 200, json: async () => ({ id: "st_3", status: "queued" }) };
      return { ok: false, status: 409, json: async () => ({ error: "already started" }) };
    }
  });
  const promoted = await qpWarn.promoteHeadToSteer();
  assert.equal(promoted, false);
  assert.equal(warnNotices.at(-1)?.err, true);
  assert.match(warnNotices.at(-1)?.msg || "", /409/);
});

test("Attachments makes a long plain paste a local .txt draft and stages only on Send", async () => {
  const uploaded = [];
  const { win, doc } = loadScripts(["attachments.js"]);
  const attachments = new win.BotsTeamAttachments.Attachments({
    language: () => "zh",
    notice: () => {},
    scope: () => ({ key: "s1", project_id: "p1", channel: "direct", employee_id: "bot_1" }),
    api: async (url, opts) => {
      uploaded.push({ url, size: opts.body.size });
      return { ok: true, json: async () => ({ id: "att_1", name: "pasted.txt", kind: "text", size: opts.body.size }) };
    }
  });
  const composer = doc.getElementById("chat-input-text");
  const big = "A".repeat(35 * 1024);
  const ev = composer.dispatch("paste", {
    clipboardData: { items: [], getData: type => (type === "text/plain" ? big : "") }
  });
  assert.equal(ev._prevented, true);
  assert.equal(uploaded.length, 0);
  assert.equal(attachments.group()[0].status, "local");
  assert.equal(attachments.allowSend("hello", true), false);
  assert.equal(attachments.allowSend("hello"), true);
  const snap = await attachments.prepareForSend(() => true);
  assert.equal(uploaded.length, 1);
  assert.equal(uploaded[0].size, 35 * 1024);
  assert.deepEqual(Array.from(snap.ids), ["att_1"]);
  attachments.sent(snap);
  assert.equal(attachments.has(), false);
});

test("HistoryGap requests bounded window and renders skipped gap banners", async () => {
  const { win } = loadScripts(["history-gap.js"]);
  const hg = new win.BotsTeamHistoryGap.HistoryGap({
    language: () => "zh",
    api: async () => ({
      ok: true,
      json: async () => ({ events: [{ id: 50 }], first_id: 40, last_id: 60, gap_before: 39, gap_after: 100 })
    })
  });
  const data = await hg.jumpToEvent("p1", "c1", 50, 10);
  assert.equal(data.gap_before, 39);
  assert.equal(hg.windowState.gapAfter, 100);
  const banner = hg.renderBanner("before", 39, () => {});
  assert.match(banner.children[0].textContent, /39/);
});

test("ConnectionHealth keeps live stream on healthy probe and reconnects only when needed", async () => {
  let reconnects = 0;
  let streamOpen = true;
  const { win } = loadScripts(["connection-health.js"]);
  const ch = new win.BotsTeamConnectionHealth.ConnectionHealth({
    fetch: async () => ({ ok: true }),
    isStreamOpen: () => streamOpen,
    reconnect: () => { reconnects++; }
  });
  assert.equal(await ch.checkAndRecover(), "kept");
  assert.equal(reconnects, 0);
  streamOpen = false;
  assert.equal(await ch.checkAndRecover(), "reconnected");
  assert.equal(reconnects, 1);
});
