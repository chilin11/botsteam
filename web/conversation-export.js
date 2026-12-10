// Conversation text export. This job owns a disposable replay, never the
// timeline cursor, the draft, the project files, or a live SSE subscription.
(() => {
  "use strict";
  const FILE_THRESHOLD = 32 * 1024;
  const OUTPUT_LIMIT = 32 * 1024 * 1024;
  const WIRE_RECORD_LIMIT = 16 * 1024 * 1024;
  const SNAPSHOT_LIMIT = 64 * 1024 * 1024;
  const ID = /^[A-Za-z0-9_-]{1,200}$/;
  const terminal = new Set(["task_completed", "task_failed", "task_cancelled", "task_interrupted"]);
  const boundary = new Set(["tool_execution_start", "tool_execution_end", "question_pending", "question_answered", "question_cancelled", "permission_requested", "permission_pending", "permission_granted", "permission_denied", "team_plan"]);
  const composerContinuation = "\n\nUser continued:\n";
  const bytes = text => new TextEncoder().encode(text).byteLength;
  const abortError = () => new DOMException("Export cancelled", "AbortError");
  const tooLarge = () => new Error("conversation_export_limit");
  const flat = value => String(value || "").replace(/[\p{C}\s]+/gu, " ").trim();
  const heading = value => flat(value).replace(/[\\<>#*_&\[\]()]/g, "\\$&");
  const localized = (en, cn, eng) => en ? eng : cn;
  const scopeKey = scope => scope ? JSON.stringify([scope.project, scope.conversation || "", scope.employee || "", scope.navigation]) : "";
  const validScope = scope => scope && ID.test(scope.project) &&
    (!scope.conversation || ID.test(scope.conversation)) && (!scope.employee || ID.test(scope.employee)) &&
    !(scope.conversation && scope.employee);
  const parameters = scope => new URLSearchParams({project_id: scope.project,
    ...(scope.conversation ? {conversation_id: scope.conversation} : {})});

  async function boundedTasks(response) {
    if (!response.ok) throw new Error("conversation_export_history");
    if (!response.body?.getReader) {
      // Read-only fallback for a mocked or old browser's Fetch implementation.
      const data = await response.json();
      if (JSON.stringify(data).length > SNAPSHOT_LIMIT) throw tooLarge();
      return data;
    }
    const reader = response.body.getReader(), decoder = new TextDecoder();
    let total = 0, result = "";
    try {
      for (;;) {
        const {done, value} = await reader.read();
        if (done) break;
        total += value.byteLength;
        if (total > SNAPSHOT_LIMIT) throw tooLarge();
        result += decoder.decode(value, {stream:true});
      }
      return JSON.parse(result + decoder.decode());
    } finally { reader.cancel().catch(() => {}); }
  }

  function visibleTasks(tasks, scope) {
    if (!Array.isArray(tasks)) throw new Error("conversation_export_history");
    if (tasks.length > 50000) throw tooLarge();
    const seen = new Set(), visible = [];
    for (const t of tasks) {
      if (!t || typeof t.id !== "string" || !ID.test(t.id) || seen.has(t.id) || t.parent_id ||
        t.project_id !== scope.project || t.title === "[Pivot] User requested task stop.") continue;
      if (scope.employee ? t.channel !== "direct" || t.assigned_employee_id !== scope.employee :
        t.channel === "direct" || (t.conversation_id || "") !== (scope.conversation || "")) continue;
      seen.add(t.id);
      visible.push({
        id: t.id,
        assigned_employee_id: t.assigned_employee_id,
        created_at: t.created_at,
        updated_at: t.updated_at,
        status: t.status,
        title: typeof t.title === "string" ? t.title : "",
        description: typeof t.description === "string" ? t.description : "",
        // Legacy completed rows may not have a durable reply event. Failed and
        // interrupted rows can have diagnostic or captured-but-unsettled data.
        result_summary: t.status === "completed" && typeof t.result_summary === "string" ? t.result_summary : "",
        attachments: Array.isArray(t.attachments) ? t.attachments.slice(0, 4).map(item => flat(item?.name).slice(0, 240)).filter(Boolean) : [],
      });
    }
    return visible;
  }

  function projectedEvent(ev, rootIDs) {
    if (!rootIDs.has(ev.task_id)) return null;
    const event = {id:ev.id, task_id:ev.task_id, run_id:ev.run_id, type:ev.type, created_at:ev.created_at};
    if (ev.type === "text_delta") return typeof ev.payload === "string" ? {...event, payload:ev.payload} : null;
    if (boundary.has(ev.type)) return {...event, type:"tool_execution_start", payload:"{}"};
    if (["run_starting", "assistant_message_start", "assistant_message_end", "steer_queued", "steer_delivered", "steer_failed"].includes(ev.type) || terminal.has(ev.type)) {
      let data;
      try { data = JSON.parse(ev.payload || "{}"); } catch { data = {}; }
      if (ev.type === "task_completed") {
        event.payload = JSON.stringify({reply:typeof data?.reply === "string" ? data.reply :
          typeof data?.summary === "string" ? data.summary : undefined});
      } else if (ID.test(ev.run_id || "") && data && typeof data.captured_reply === "string" &&
        window.BotsTeamMessageProjection.completionUnconfirmed(ev, data)) {
        // Only this typed outcome deliberately displays captured model words
        // in the real conversation. Never export its diagnostics or call it final.
        event.payload = JSON.stringify({outcome:"completion_unconfirmed", captured_reply:data.captured_reply,
          pi_failure:{source:"transport", code:"stdout_record_too_large"}});
      } else if (ev.type.startsWith("steer_")) {
        event.payload = JSON.stringify({id:data?.id, message:ev.type === "steer_queued" ? data?.message : undefined});
      } else if (ev.type.startsWith("assistant_message_")) {
        event.payload = JSON.stringify({index:data?.index});
      } else {
        // Keep enough ordering information without importing failure, tool,
        // system prompt, thinking, credential, run diagnostics or handoff data.
        event.payload = "{}";
      }
      return event;
    }
    return null;
  }

  function replay(path, scope, rootIDs, projection, {signal, source = url => new EventSource(url)} = {}) {
    return new Promise((resolve, reject) => {
      if (signal?.aborted) { reject(abortError()); return; }
      const events = source(path);
      let last = 0, visibleCharacters = 0, finished = false;
      const finish = error => {
        if (finished) return;
        finished = true;
        signal?.removeEventListener("abort", abort);
        events.close();
        if (error) reject(error); else resolve();
      };
      const abort = () => finish(abortError());
      signal?.addEventListener("abort", abort, {once:true});
      events.onerror = () => finish(new Error("conversation_export_replay"));
      events.onmessage = ev => {
        if (finished) return;
        try {
          if (typeof ev.data !== "string" || ev.data.length > WIRE_RECORD_LIMIT) throw tooLarge();
          const parsed = JSON.parse(ev.data);
          if (!Number.isSafeInteger(parsed?.id) || parsed.id < 1) throw new Error("conversation_export_replay");
          if (parsed.id <= last) return;
          last = parsed.id;
          if (parsed.project_id && parsed.project_id !== scope.project ||
              parsed.conversation_id && parsed.conversation_id !== (scope.conversation || "")) return;
          const event = projectedEvent(parsed, rootIDs);
          if (!event) return;
          visibleCharacters += event.payload.length + 128;
          if (visibleCharacters > OUTPUT_LIMIT * 2) throw tooLarge();
          projection.ingest(event);
        } catch (error) { finish(error); }
      };
      events.addEventListener("stream_ready", ev => {
        try {
          const data = JSON.parse(ev.data);
          if (!Number.isSafeInteger(data?.after_id) || data.after_id < last) throw new Error("conversation_export_replay");
          finish();
        } catch (error) { finish(error); }
      });
    });
  }

  async function collect(scope, options) {
    if (!validScope(scope)) throw new Error("conversation_export_scope");
    const query = parameters(scope);
    const response = await options.api("/api/tasks?" + query, {signal:options.signal});
    const tasks = visibleTasks(await boundedTasks(response), scope);
    if (options.signal?.aborted) throw abortError();
    if (!tasks.length) return [];
    const projection = new (options.Projection || window.BotsTeamMessageProjection)();
    query.set("after_id", "0");
    await replay("/api/events?" + query, scope, new Set(tasks.map(t => t.id)), projection, options);
    const en = options.en, you = localized(en, "你", "You"), bot = localized(en, "助手", "Assistant");
    return projection.project(tasks).flatMap(entry => {
      if (entry.kind === "user") {
        const original = entry.task.description || entry.task.title;
        // Match the visible bubble. Forked tasks can keep private source text
        // before this marker for their next backend context.
        const raw = original.includes(composerContinuation)
          ? original.split(composerContinuation).slice(1).join(composerContinuation) : original;
        return raw.trim() || entry.task.attachments.length ? [{who:you, text:raw, files:entry.task.attachments}] : [];
      }
      if (entry.kind === "steer" && typeof entry.text === "string" && entry.text.trim())
        return [{who:you, tag:localized(en, "引导", "Steer"), text:entry.text}];
      if (entry.kind !== "reply") return [];
      const segments = (entry.speech || []).filter(b => !b.engine && !b.failure && !b.fallback && !b.startup && typeof b.text === "string" && b.text.trim());
      if (!segments.length) return [];
      const incomplete = ["failed", "interrupted", "cancelled", "pending", "running"].includes(entry.status);
      const who = flat(options.botName?.(entry.task.assigned_employee_id)).slice(0, 120) || bot;
      const tag = entry.outcome === "completion_unconfirmed" ? localized(en, "结果待确认", "Result unconfirmed") :
        incomplete ? localized(en, "未完成", "Incomplete") : "";
      return [{who, tag, text:segments.map(b => b.text).join("\n\n")}];
    });
  }

  function render(rows, {title, en, now = new Date()}) {
    const date = now.toISOString().slice(0, 10);
    const words = rows.map(row => {
      const name = row.who + (row.tag ? " · " + row.tag : "");
      const fileLabel = localized(en, "附件名称", "Attachment names");
      const files = row.files?.length ? [fileLabel + ": " + row.files.join(", "), fileLabel + ": " + row.files.map(heading).join(", ")] : null;
      return {plain:name + ":\n" + row.text + (files ? "\n" + files[0] : ""),
        markdown:"## " + heading(name) + "\n\n" + row.text + (files ? "\n\n" + files[1] : "")};
    });
    const plain = words.map(w => w.plain).join("\n\n");
    const label = flat(title).slice(0, 160) || localized(en, "对话", "Conversation");
    const disclosure = localized(en, "包含对话中的用户消息、引导和助手回复；附件仅保留名称，不含附件内容、工具记录或内部信息。",
      "Includes user messages, steers and assistant replies. Attachment names only; no attachments, tool logs or internal traces.");
    const markdown = "# " + heading(label) + "\n\n" + disclosure + "\n\n" + words.map(w => w.markdown).join("\n\n") + "\n";
    if (bytes(markdown) > OUTPUT_LIMIT) throw tooLarge();
    const slug = Array.from(label.normalize("NFKC").replace(/[^\p{L}\p{M}\p{N} -]/gu, " ").replace(/[\s-]+/g, "-").replace(/^-|-$/g, "")).slice(0, 48).join("").replace(/-$/g, "") || "conversation";
    return {plain, markdown, filename:"botsteam-" + slug + "-" + date + ".md", long:bytes(plain) >= FILE_THRESHOLD};
  }

  class Controller {
    constructor(options) {
      this.o = options;
      this.button = options.button;
      this.button?.addEventListener("click", () => this.run());
      this.sync();
    }
    sync() {
      const scope = this.o.scope(), key = scopeKey(scope);
      if (this.job && this.job.key !== key) this.job.controller.abort();
      if (this.offer && this.offer.key !== key) this.clearOffer();
      if (!this.button) return;
      this.button.disabled = !validScope(scope) || this.job?.key === key;
      this.button.setAttribute("aria-busy", this.job?.key === key ? "true" : "false");
    }
    clearOffer() {
      if (!this.offer) return;
      clearTimeout(this.offer.timer);
      this.o.clearNotice?.(this.offer.notice);
      this.offer = null;
    }
    async save(file, english) {
      const native = window.webkit?.messageHandlers?.saveConversationExport;
      if (native?.postMessage) {
        const result = await native.postMessage({name:file.filename, text:file.markdown, language:english ? "en" : "zh"});
        if (result?.cancelled) return "cancelled";
        if (result?.ok) return "saved";
        throw new Error("conversation_export_save");
      }
      const blob = new Blob([file.markdown], {type:"text/markdown;charset=utf-8"});
      const url = URL.createObjectURL(blob), link = document.createElement("a");
      try {
        link.href = url; link.download = file.filename; link.hidden = true;
        document.body.appendChild(link); link.click();
      } finally { link.remove(); setTimeout(() => URL.revokeObjectURL(url), 1500); }
      return "download";
    }
    saved(where, en) {
      if (where === "saved") this.o.notice(localized(en, "已保存本地 Markdown 文件。", "Saved a local Markdown file."));
      if (where === "download") this.o.notice(localized(en, "已开始下载本地 Markdown 文件。", "Started a local Markdown download."));
    }
    offerFile(file, key, en) {
      const notice = this.o.notice(localized(en, "无法访问剪贴板。可以保存为本地 Markdown 文件。", "Clipboard is unavailable. Save as a local Markdown file instead."), true);
      const node = this.o.noticeTarget?.();
      if (!node) return;
      const btn = document.createElement("button");
      btn.type = "button"; btn.className = "text-btn";
      btn.textContent = localized(en, "保存 .md", "Save .md");
      node.appendChild(btn);
      this.offer = {key, notice, timer:setTimeout(() => this.clearOffer(), 120000)};
      if (navigator.clipboard?.writeText) {
        const copy = document.createElement("button");
        copy.type = "button"; copy.className = "text-btn";
        copy.textContent = localized(en, "重试复制", "Retry copy");
        copy.addEventListener("click", async () => {
          if (scopeKey(this.o.scope()) !== key || copy.disabled) return;
          copy.disabled = true;
          try {
            await navigator.clipboard.writeText(file.plain);
            if (scopeKey(this.o.scope()) === key) {
              this.clearOffer();
              this.o.notice(localized(en, "已复制完整对话。", "Copied the complete conversation."));
            }
          } catch { /* The explicit local file option remains available. */ }
          finally { copy.disabled = false; }
        });
        node.insertBefore(copy, btn);
      }
      btn.addEventListener("click", async () => {
        if (scopeKey(this.o.scope()) !== key || btn.disabled) return;
        btn.disabled = true;
        try {
          const result = await this.save(file, en);
          if (scopeKey(this.o.scope()) !== key) return;
          if (result !== "cancelled") { this.clearOffer(); this.saved(result, en); }
        } catch {
          if (scopeKey(this.o.scope()) === key) { this.clearOffer(); this.o.notice(localized(en, "无法保存文件，请重试。", "Could not save the file. Try again."), true); }
        } finally { btn.disabled = false; }
      });
    }
    async run() {
      const scope = this.o.scope();
      if (!validScope(scope) || this.job) return;
      this.clearOffer();
      const key = scopeKey(scope), en = this.o.language() === "en", controller = new AbortController();
      const job = this.job = {key, controller};
      const current = () => this.job === job && key === scopeKey(this.o.scope()) && !controller.signal.aborted;
      const timeout = setTimeout(() => controller.abort(), 45000);
      this.o.closeMenu?.();
      this.sync();
      const notice = this.o.notice(localized(en, "正在读取完整对话…", "Reading the complete conversation…"));
      try {
        const rows = await collect(scope, {...this.o, en, signal:controller.signal});
        if (!current()) return;
        if (!rows.length) { this.o.notice(localized(en, "此对话没有可复制的消息。", "This conversation has no messages to copy.")); return; }
        const file = render(rows, {title:scope.title, en});
        if (file.long) {
          const result = await this.save(file, en);
          if (current()) this.saved(result, en);
        } else {
          try {
            if (!navigator.clipboard?.writeText) throw new Error("Clipboard unavailable");
            await navigator.clipboard.writeText(file.plain);
            if (current()) this.o.notice(localized(en, "已复制完整对话。", "Copied the complete conversation."));
          } catch { if (current()) this.offerFile(file, key, en); }
        }
      } catch (error) {
        if (key !== scopeKey(this.o.scope())) return;
        if (error?.message === "conversation_export_limit")
          this.o.notice(localized(en, "对话太大，未复制或保存不完整的记录。", "Conversation exceeds the export limit. No partial copy was made."), true);
        else this.o.notice(localized(en, "未能复制或保存完整对话，请重试。", "Could not copy or save the complete conversation. Try again."), true);
      } finally {
        clearTimeout(timeout);
        if (this.job === job) this.job = null;
        this.o.clearNotice?.(notice);
        this.sync();
      }
    }
  }

  function mount({api, view, language, botName, projectName, notice, clearNotice, closeMenu}) {
    return new Controller({
      button:document.getElementById("btn-copy-conversation"), api, language, botName, notice, clearNotice, closeMenu,
      noticeTarget:()=>document.getElementById("workspace-notice-text"),
      scope:() => {
        const {project, employee, conversation, chat, navigation, mayRead, legacy} = view();
        if (!project || !mayRead || (!employee && !conversation && !legacy)) return null;
        return {project:project.id, conversation:employee ? "" : conversation, employee,
          navigation, title:employee ? botName(employee) : chat?.title || projectName(project)};
      },
    });
  }
  window.BotsTeamConversationExport = {Controller, collect, render, FILE_THRESHOLD, mount};
})();
