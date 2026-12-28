// Owns file identity, CAS baseline and async fences. app.js only coordinates
// navigation; Workbench owns panels/browser preview, not editable file state.
(function () {
  "use strict";

  const emptyFile = () => ({ path: "", projectID: "", version: "", content: "", missing: false, key: "", workspace: "" });

  class FileEditor {
    #file = emptyFile();
    #mode = "source";
    #openSequence = 0;
    #diffSequence = 0;
    #saving = false;
    #saveProject = "";
    #bound = false;
    #turnPane = null;
    #turnClose = null;
    // The turn whose snapshot "本轮快照" compares: the turn the user opened,
    // never silently the latest one. Unbound (file tree) falls back to latest.
    #diffTaskID = "";
    #diffScope = "";
    #diffBack = null;
    #diffSource = "uncommitted";
    #diffCommit = "";
    #diffSources = null;
    #diffSafety = null;
    #targetLine = 0;
    #diffMetaKey = "";
    #diffShown = false;

    constructor(options) { this.options = options; }
    // Session workspace (phase 2): reads carry the conversation's selector; a
    // shared conversation has none and keeps the original requests.
    workspace() { return this.options.workspace?.() || null; }
    workspaceToken() { return this.workspace()?.token() || ""; }
    workspaceQuery() { return this.workspace()?.query() || ""; }
    fileKey(path) { return this.workspace()?.cacheKey(path) || JSON.stringify([this.options.project()?.id || "", "", "", 0, String(path)]); }
    // Whether the open file still belongs to the conversation's workspace. A status
    // that cannot be read (stream reconnect) is not a switch: the last confirmed
    // selection decides until the next successful read.
    sameWorkspace() {
      const ws = this.workspace(), view = ws?.viewState();
      if (view?.blocked === "status_unavailable") {
        const entry = ws.current(), status = entry?.status, opened = JSON.parse(this.#file.workspace || "null");
        if (this.#file.projectID !== this.options.project()?.id || !status && !entry?.absent || status?.mode === "closed") return false;
        if (status?.mode !== "managed_worktree") return !opened;
        return !!opened && opened.binding_id === String(status.binding?.id) && opened.generation === Number(status.binding?.generation);
      }
      return !view?.blocked && this.#file.key === this.fileKey(this.path);
    }
    // The view changed. A real change (switch, new generation, removal) drops the
    // open file and diff metadata from the old workspace; losing and regaining the
    // connection keeps both. A historical turn review stays.
    workspaceChanged() {
      if (this.path && this.sameWorkspace()) {
        const view = this.workspace()?.viewState();
        if (view && !view.blocked && !view.pending) {
          this.#file.workspace = JSON.stringify(view.selector || null);
          if (this.#mode === "diff" && !this.#diffShown) this.loadDiff(this.path); // its read was cut off
        }
        return;
      }
      this.#openSequence++;
      this.#diffSequence++;
      this.#diffSources = null; this.#diffSafety = null; this.#diffCommit = ""; this.#diffMetaKey = "";
      if (!this.path) return;
      this.#file = emptyFile();
      this.#mode = "source";
      this.el("code-content").value = "";
      this.el("editor-current-path").textContent = "";
      this.el("editor-pane").style.display = "none";
      document.querySelectorAll("[data-file-path]").forEach(item => item.classList.remove("active"));
      this.updateState();
    }
    get path() { return this.#file.path; }
    get dirty() { return !!this.path && this.el("code-content").value !== this.#file.content; }
    get saving() { return this.#saving; }
    el(id) { return document.getElementById(id); }
    english() { return this.options.language() === "en"; }
    t(key) { return this.options.translate(key); }
    hasUnsavedChanges() { return this.#saving || this.dirty; }

    canLeave() {
      return !this.dirty || confirm(this.english() ? "Discard unsaved edits and switch project?" : "有未保存的文件修改，丢弃并切换项目？");
    }

    reset() {
      this.closeTurn();
      this.unbindTurn();
      this.#openSequence++;
      this.#diffSequence++;
      this.#file = emptyFile();
      this.#mode = "source";
      this.el("code-content").value = "";
      this.el("editor-current-path").textContent = "";
      this.el("editor-pane").style.display = "none";
      // A save from the previous project still guards app exit until it settles.
      this.updateState();
    }

    updateState() {
      this.el("editor-save-status").textContent = this.dirty ? this.t("unsaved") : "";
      const save = this.el("btn-save-file");
      save.disabled = !this.path || this.#file.missing || this.#saving;
      save.setAttribute("aria-busy", String(this.#saving));
      // Workspace refreshes must not unlock typing during an in-flight merge.
      // viewOnly: the app shows files and changes for reading; Bots do the edits.
      this.el("code-content").readOnly = this.#saving || !!this.options.viewOnly || !!this.options.readOnly?.();
    }

    bind() {
      if (this.#bound) return;
      this.#bound = true;
      this.el("btn-save-file").addEventListener("click", () => this.save());
      this.el("btn-download-file")?.addEventListener("click", () => { if (this.path) this.options.download(this.path); });
      this.el("btn-editor-mode-source")?.addEventListener("click", () => this.setMode("source"));
      this.el("btn-editor-mode-diff")?.addEventListener("click", () => this.setMode("diff"));
      this.el("btn-editor-mode-preview")?.addEventListener("click", () => this.options.workbench()?.previewEditorFile(this.path, mode => this.setMode(mode)));
      this.el("btn-editor-annotate")?.addEventListener("click", () => this.annotateSourceSelection());
      this.el("code-content").addEventListener("input", () => this.updateState());
      this.el("diff-viewer")?.addEventListener("keydown", e => {
        if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "f") {
          const input = this.el("diff-viewer")?.querySelector(".diff-search-input");
          if (input) { e.preventDefault(); input.focus(); input.select(); }
        }
      });
    }

    annotateSourceSelection() {
      const comments = this.options.reviewComments?.();
      const area = this.el("code-content");
      if (!comments || !area || !this.path || this.#file.missing) return;
      const text = area.value || "";
      const startPos = Math.max(0, area.selectionStart || 0);
      const endPos = Math.max(startPos, area.selectionEnd || startPos);
      const startLine = text.slice(0, startPos).split("\n").length;
      const endLine = Math.max(startLine, text.slice(0, endPos).split("\n").length);
      const lines = text.split("\n").slice(startLine - 1, endLine).join("\n");
      const toolbar = this.el("editor-pane")?.querySelector(".editor-toolbar");
      if (toolbar) comments.openInlinePopover(toolbar, { path: this.path, startLine, endLine, side: "new", snippet: lines, mode: "source" });
    }

    setMode(mode) {
      const kind = window.BotsTeamPreviewKit?.previewKind(this.path) || "";
      this.#mode = mode === "diff" || this.#file.missing ? "diff" : mode === "preview" && kind === "markdown" ? "preview" : "source";
      const diff = this.#mode === "diff", preview = this.#mode === "preview";
      const source = this.el("btn-editor-mode-source");
      this.el("btn-editor-mode-diff")?.classList.toggle("active", diff);
      source?.classList.toggle("active", !diff && !preview);
      if (source) source.disabled = this.#file.missing;
      this.el("code-content").style.display = diff || preview ? "none" : "block";
      this.el("diff-viewer").style.display = diff ? "flex" : "none";
      this.options.workbench()?.syncEditorPreview(kind && !this.#file.missing, preview, this.el("code-content").value, this.options.markdownOptions());
      this.el("btn-save-file").style.display = diff || preview || this.options.viewOnly ? "none" : "";
      const annotateBtn = this.el("btn-editor-annotate");
      if (annotateBtn) annotateBtn.hidden = diff || preview || !this.path || this.#file.missing || !this.options.reviewComments?.();
      if (diff) return this.loadDiff(this.path);
      this.#diffSequence++;
      this.updateState();
    }

    async loadDiff(path) {
      const viewer = this.el("diff-viewer"), project = this.options.project();
      if (!viewer || !project || !path) return;
      const projectID = project.id, sequence = ++this.#diffSequence, english = this.english(), fileKey = this.#file.key;
      this.#diffShown = false;
      diffNotice(viewer, english ? "Loading diff…" : "正在读取改动对比…");
      const ws = this.workspace(), view = ws ? await ws.ready() : null;
      if (sequence !== this.#diffSequence) return;
      // Resolved for another project or conversation: the new one's own read replaces this one.
      if (view && (view.stale || view.projectID !== projectID)) return;
      const unusable = ws?.unusable(view) || "";
      const token = this.workspaceToken(), selector = view?.selector || null, scoped = selector ? window.BotsTeamSessionWorkspace.query(selector) : "";
      const stale = () => sequence !== this.#diffSequence || projectID !== this.options.project()?.id || path !== this.path || this.#mode !== "diff" || token !== this.workspaceToken() || fileKey !== this.#file.key;
      if (this.#diffTaskID && this.#diffScope !== String(this.options.scope?.() || "")) this.unbindTurn();
      const taskID = this.turnTaskID();
      const isRemote = !!window.BotsTeamWorkspace?.isRemote?.(project);
      const source = isRemote ? "uncommitted" : this.#diffSource;
      // Without a usable current workspace only a bound turn snapshot (history) stays readable.
      if (unusable && !(source === "turn" && this.#diffTaskID)) return diffNotice(viewer, ws.reason(unusable), true);
      if (source === "commit" && !this.#diffCommit && this.#diffSources?.commits?.length) {
        this.#diffCommit = this.#diffSources.commits[0].sha;
      }
      let diffURL = `/api/diff?project_id=${encodeURIComponent(projectID)}&path=${encodeURIComponent(path)}`;
      if (source && source !== "uncommitted") {
        diffURL += `&source=${encodeURIComponent(source)}`;
        if (source === "turn" && taskID) diffURL += `&task_id=${encodeURIComponent(taskID)}`;
        if (source === "commit" && this.#diffCommit) diffURL += `&commit=${encodeURIComponent(this.#diffCommit)}`;
      }
      // A turn snapshot is resolved by the server from the real root task's own
      // frozen workspace (never the current selection). Every other source reads
      // the conversation's current workspace.
      if (source !== "turn") diffURL += scoped;
      const diffReq = this.options.api(diffURL);
      const metaKey = ws ? ws.cacheKey("") : projectID;
      if (metaKey !== this.#diffMetaKey) { this.#diffSources = null; this.#diffSafety = null; this.#diffMetaKey = metaKey; }
      const json = url => Promise.resolve().then(() => this.options.api(url)).then(r => r?.ok ? r.json() : null).catch(() => null);
      const taskSources = taskID ? `&task_id=${encodeURIComponent(taskID)}` : "";
      const metaReq = isRemote ? null : Promise.all([
        selector
          ? Promise.all([json(`/api/diff/sources?project_id=${encodeURIComponent(projectID)}${scoped}`), taskID ? json(`/api/diff/sources?project_id=${encodeURIComponent(projectID)}${taskSources}`) : null]).then(([current, turn]) => current && typeof current === "object" ? { ...current, has_turn_ref: !!turn?.has_turn_ref } : null)
          : json(`/api/diff/sources?project_id=${encodeURIComponent(projectID)}${taskSources}`),
        unusable ? null : json(`/api/projects/${encodeURIComponent(projectID)}/workspace-safety${selector ? `?${scoped.slice(1)}` : ""}`)
      ]);
      try {
        const res = await diffReq;
        const data = await res.json();
        if (stale()) return;
        if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
        const draw = () => renderDiffViewer(viewer, data, english, {
          path,
          source,
          commit: this.#diffCommit,
          sources: isRemote ? null : this.#diffSources,
          safety: isRemote ? null : this.#diffSafety,
          reviewComments: this.options.reviewComments?.() || null,
          targetLine: this.#targetLine,
          turnLabel: taskID ? (this.options.turnLabel?.(taskID) || "") : "",
          bound: !!this.#diffTaskID,
          back: this.#diffBack,
          onSourceChange: (nextSource, nextCommit) => {
            this.#diffSource = nextSource;
            if (nextCommit !== undefined) this.#diffCommit = nextCommit;
            this.loadDiff(path);
          }
        });
        draw();
        this.#diffShown = true;
        this.#targetLine = 0;
        if (metaReq) {
          metaReq.then(([sources, safety]) => {
            if (stale()) return;
            let updated = false;
            if (sources && typeof sources === "object") { this.#diffSources = sources; updated = true; }
            if (safety && typeof safety === "object") { this.#diffSafety = safety; updated = true; }
            if (updated) draw();
          });
        }
      } catch (error) {
        if (!stale()) diffNotice(viewer, error.message || String(error), true);
      }
    }

    turnTaskID() { return this.#diffTaskID || this.options.latestTaskID?.() || ""; }
    unbindTurn() { this.#diffTaskID = ""; this.#diffScope = ""; this.#diffBack = null; }
    // "本轮快照" for one chosen turn (a review file without retained writes, or a
    // historical turn). `back` returns to the review that sent the user here.
    async openTurnSnapshot(path, taskID, back = null) {
      if (!path || !taskID) return;
      this.#diffTaskID = taskID; this.#diffScope = String(this.options.scope?.() || ""); this.#diffBack = back; this.#diffSource = "turn";
      await this.open(path, "diff", 0, { taskID });
    }

    // Historical evidence gets its own read-only pane, not an editor identity.
    // The source draft, CAS baseline and current-Git diff remain untouched.
    closeTurn() {
      if (!this.#turnPane) return;
      const close = this.#turnClose;
      this.#turnPane.remove(); this.#turnPane = null; this.#turnClose = null;
      this.el("editor-pane").style.display = this.path ? "flex" : "none";
      close?.();
    }
    // Hosts a read-only pane (the turn review) in the Files tab without touching
    // the editor's file identity, draft or save state.
    mountTurnPane(pane, onClose = null) {
      if (this.#saving) { this.options.notice(this.english() ? "Wait for the file save to finish." : "请等待文件保存完成。", true); return false; }
      this.closeTurn(); this.#openSequence++;
      const workbench = this.options.workbench(), editor = this.el("editor-pane");
      workbench?.open?.(); workbench?.select("files");
      editor.after(pane); editor.style.display = "none";
      this.#turnPane = pane; this.#turnClose = onClose;
      return true;
    }
    async openTurn(path, taskID, projectID, owners = []) {
      if (!taskID || !projectID || this.options.project()?.id !== projectID) return;
      // Files from "本轮改动", deliveries and member details open in the turn
      // review, where every line can be commented on.
      if (this.options.reviewTurn?.(taskID, projectID, { focus: path, owners })) return;
      if (this.#saving) return this.options.notice(this.english() ? "Wait for the file save to finish." : "请等待文件保存完成。", true);
      this.closeTurn(); this.#openSequence++;
      const workbench = this.options.workbench(), english = this.english(); workbench?.open?.(); workbench?.select("files");
      const editor = this.el("editor-pane"), pane = document.createElement("section"), head = document.createElement("div"), title = document.createElement("span"), back = document.createElement("button"), viewer = document.createElement("div");
      pane.className = "editor-pane"; pane.style.display = "flex"; head.className = "editor-toolbar"; title.className = "editor-file-path";
      title.textContent = `${english ? "Turn diff · read only" : "本轮差异 · 只读"} · ${path}`; title.title = `${taskID} · ${path}`;
      back.className = "text-btn"; back.type = "button"; back.textContent = english ? "Close" : "关闭"; back.addEventListener("click", () => this.closeTurn());
      head.append(title, back); viewer.className = "diff-viewer"; pane.append(head, viewer); editor.after(pane); editor.style.display = "none"; this.#turnPane = pane;
      diffNotice(viewer, english ? "Loading recorded changes…" : "正在读取写入记录…");
      const stale = () => this.#turnPane !== pane || this.options.project()?.id !== projectID;
      try {
        const res = await this.options.api(`/api/tasks/${encodeURIComponent(taskID)}/changes/file?project_id=${encodeURIComponent(projectID)}&path=${encodeURIComponent(path)}`);
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        const data = await res.json(); if (stale()) return;
        if (data.task_id !== taskID || data.project_id !== projectID || data.path !== path || !Array.isArray(data.operations)) throw new Error("Invalid receipt scope");
        window.BotsTeamTurnChanges.renderPatch(viewer, data, english, this.options.employeeName, owners);
      } catch (err) { if (!stale()) diffNotice(viewer, (english ? "Historical diff unavailable · " : "本轮差异不可用 · ") + err.message, true); }
    }
    async open(path, mode = "source", line = 0, context = null) {
      this.#targetLine = Number(line) > 0 ? Number(line) : 0;
      const workbench = this.options.workbench(), project = this.options.project();
      workbench?.open?.();
      workbench?.select("files");
      if (!project || !path) return;
      this.closeTurn();
      if (!context?.taskID && path !== this.path) this.unbindTurn();
      if (this.#saving && this.#saveProject === project.id) {
        this.options.notice(this.english() ? "File saving; wait before opening another file." : "文件正在保存，请稍后再打开其他文件。", true);
        return;
      }
      const ws = this.workspace(), view = ws ? await ws.ready() : null;
      if (ws && (project.id !== this.options.project()?.id || view.stale || view.projectID !== project.id)) return;
      // An unresolved (pending) or unusable selection never reads a current file; a bound turn
      // snapshot is history resolved from its own root task.
      const turnOnly = !!context?.taskID && mode === "diff", unusable = ws?.unusable(view) || "";
      if (unusable && !turnOnly) { this.options.notice(ws.reason(unusable), true); return; }
      const key = this.fileKey(path);
      if (path === this.path && key !== this.#file.key) this.workspaceChanged();
      if (path === this.path) {
        if (context?.taskID && mode === "diff" && this.#mode === "diff") this.loadDiff(path);
        else if (mode && mode !== this.#mode) this.setMode(mode);
        else if (this.#targetLine > 0 && this.#mode === "source") this.scrollToSourceLine(this.#targetLine);
        return;
      }
      if (!this.#file.missing && this.dirty && !confirm(this.english() ? "Discard unsaved edits and open another file?" : "丢弃未保存的修改并打开其他文件？")) return;
      const projectID = project.id, sequence = ++this.#openSequence, snapshot = this.el("code-content").value, token = this.workspaceToken(), scoped = view?.selector ? window.BotsTeamSessionWorkspace.query(view.selector) : "";
      const stale = () => sequence !== this.#openSequence || projectID !== this.options.project()?.id || token !== this.workspaceToken();
      try {
        // A finished/unusable workspace: a turn snapshot is still shown, but the
        // main folder's file never stands in for the current content.
        const res = unusable ? { ok: false, status: 404, json: async () => ({}) } : await this.options.api(`/api/file?project_id=${encodeURIComponent(projectID)}&path=${encodeURIComponent(path)}${scoped}`);
        const data = await res.json();
        if (stale()) return;
        if (this.#saving && this.#saveProject === projectID) return;
        if (this.el("code-content").value !== snapshot && this.dirty && !confirm(this.english() ? "The file was edited while loading. Discard these new edits and open another file?" : "读取期间产生了新修改，丢弃这些修改并打开其他文件？")) return;
        // Deleted files remain reviewable, but never become writable empty files.
        const missing = !res.ok && res.status === 404 && mode === "diff";
        if (!res.ok && !missing) throw new Error(data.error || `HTTP ${res.status}`);
        this.#file = { path, projectID, missing, version: missing ? "" : data.version, content: missing ? "" : data.content, key, workspace: JSON.stringify(view?.selector || null) };
        this.el("editor-current-path").textContent = path;
        this.el("code-content").value = this.#file.content;
        this.el("editor-pane").style.display = "flex";
        this.el("btn-save-file").textContent = this.t("save");
        const download = this.el("btn-download-file");
        if (download) download.hidden = missing || !window.BotsTeamWorkspace?.isRemote(project);
        document.querySelectorAll("[data-file-path]").forEach(item => item.classList.toggle("active", item.dataset.filePath === path));
        this.setMode(mode || "source");
        if (this.#targetLine > 0 && this.#mode === "source") {
          this.scrollToSourceLine(this.#targetLine);
          this.#targetLine = 0;
        }
        this.updateState();
      } catch (error) {
        if (stale()) return;
        if (this.options.download && /512 KiB|not UTF-8|oversized/i.test(error.message || "")) {
          return await this.options.download(path, false, true);
        }
        this.options.notice(this.t("fileOpenError") + error.message, true);
      }
    }

    scrollToSourceLine(line) {
      const area = this.el("code-content");
      if (!area || line <= 0) return;
      const lines = (area.value || "").split("\n");
      let offset = 0;
      for (let i = 0; i < Math.min(line - 1, lines.length); i++) offset += lines[i].length + 1;
      area.focus();
      area.setSelectionRange(offset, offset + (lines[line - 1]?.length || 0));
    }

    async save() {
      if (this.#turnPane || !this.path || !this.#file.projectID || this.#file.missing || this.#saving) return;
      const ws = this.workspace(), blocked = ws?.viewState().blocked;
      if (blocked) { this.options.notice(ws.reason(blocked), true); return; }
      const { projectID, path, version, content: base, key } = this.#file, sequence = this.#openSequence, selector = JSON.parse(this.#file.workspace || "null");
      if (key !== this.fileKey(path)) { this.options.notice(this.english() ? "The conversation's workspace changed; reopen the file before saving." : "会话的工作区已变化，请重新打开文件后再保存。", true); return; }
      const editor = this.el("code-content"), content = editor.value;
      this.#saving = true;
      this.#saveProject = projectID;
      this.updateState();
      try {
        // The server can merge independent Agent edits using this exact baseline.
        const res = await this.options.api("/api/file", { method: "POST", body: { project_id: projectID, path, content, expected_version: version, base, ...(selector || {}) } });
        const data = await res.json();
        if (!res.ok) throw new Error(data.conflict ? (this.english() ? "the file was changed on the same lines meanwhile; copy your edits, then reopen it" : "文件在同一处已被修改，请复制你的修改后重新打开文件") : data.error || `HTTP ${res.status}`);
        if (sequence !== this.#openSequence || path !== this.path || projectID !== this.#file.projectID || key !== this.#file.key) return;
        this.#file.version = data.version;
        this.#file.content = data.merged ? data.content : content;
        if (data.merged) {
          editor.value = data.content;
          this.options.notice(this.english() ? "Saved and merged with changes made meanwhile." : "已保存，并合并了期间其他人的修改。");
        }
        const workbench = this.options.workbench();
        if (workbench?.previewPath === path) workbench.previewFile(path, false);
        const button = this.el("btn-save-file");
        button.textContent = this.t("saved");
        setTimeout(() => { if (sequence === this.#openSequence) button.textContent = this.t("save"); }, 2000);
      } catch (error) {
        this.options.notice(this.t("saveError") + error.message, true);
      } finally {
        this.#saving = false;
        this.#saveProject = "";
        this.updateState();
      }
    }
  }

  function diffNotice(viewer, text, error = false) {
    const notice = document.createElement("div");
    notice.className = "diff-empty-notice" + (error ? " is-error" : "");
    notice.textContent = text;
    viewer.replaceChildren(notice);
  }

  function parseHunkStarts(header) {
    const m = /^@@\s+-(\d+)(?:,\d+)?\s+\+(\d+)(?:,\d+)?\s+@@/.exec(String(header || ""));
    return m ? { oldLine: parseInt(m[1], 10) || 1, newLine: parseInt(m[2], 10) || 1 } : { oldLine: 1, newLine: 1 };
  }

  function renderDiffViewer(viewer, data, english, opts = {}) {
    const el = (tag, cls, text) => { const node = document.createElement(tag); node.className = cls; if (text !== undefined) node.textContent = text; return node; };
    const t = (zh, en) => english ? en : zh;
    const status = ["modified", "added", "deleted", "unchanged"].includes(data.status) ? data.status : "modified";
    const labels = { modified: ["已修改", "Modified"], added: ["新增", "Added"], deleted: ["已删除", "Deleted"], unchanged: ["无改动", "Unchanged"] };
    const topNodes = [];

    // Multi-source Diff bar + in-diff search
    if (opts.sources?.is_git || opts.onSourceChange) {
      const bar = el("div", "diff-source-bar");
      const tabs = el("div", "diff-source-tabs");
      const defs = [
        { id: "uncommitted", zh: "未提交", en: "Uncommitted", enabled: true },
        { id: "turn", zh: "本轮快照", en: "Turn snapshot", enabled: !!opts.sources?.has_turn_ref },
        { id: "branch", zh: opts.sources?.base_branch ? `分支 vs ${opts.sources.base_branch}` : "分支对比", en: opts.sources?.base_branch ? `Branch vs ${opts.sources.base_branch}` : "Branch vs Base", enabled: !!opts.sources?.base_branch },
        { id: "commit", zh: "提交", en: "Commits", enabled: !!(opts.sources?.commits?.length) }
      ];
      for (const def of defs) {
        const btn = el("button", "diff-source-tab" + ((opts.source || "uncommitted") === def.id ? " active" : ""), english ? def.en : def.zh);
        btn.type = "button";
        btn.disabled = !def.enabled;
        if (def.id === "turn" && opts.turnLabel) btn.title = t(`对比轮次：${opts.turnLabel}`, `Turn: ${opts.turnLabel}`);
        btn.addEventListener("click", () => opts.onSourceChange?.(def.id));
        tabs.appendChild(btn);
      }
      if (opts.back) {
        const back = el("button", "text-btn diff-turn-back", t("← 返回本轮审阅", "← Back to turn review"));
        back.type = "button";
        back.addEventListener("click", () => opts.back());
        bar.appendChild(back);
      }
      bar.appendChild(tabs);
      if ((opts.source || "uncommitted") === "turn" && opts.turnLabel) {
        const label = el("span", "diff-turn-label", (opts.bound ? t("对比轮次：", "Turn: ") : t("最新一轮：", "Latest turn: ")) + opts.turnLabel);
        label.title = label.textContent;
        bar.appendChild(label);
      }
      if ((opts.source || "uncommitted") === "commit" && opts.sources?.commits?.length) {
        const sel = el("select", "diff-commit-select");
        sel.setAttribute("aria-label", t("选择提交", "Select commit"));
        for (const c of opts.sources.commits) {
          const opt = el("option", "", `${c.short_sha} · ${c.subject.slice(0, 40)}`);
          opt.value = c.sha;
          if (c.sha === opts.commit) opt.selected = true;
          sel.appendChild(opt);
        }
        sel.addEventListener("change", () => opts.onSourceChange?.("commit", sel.value));
        bar.appendChild(sel);
      }
      if (opts.safety && (opts.source === "turn" || opts.safety.is_worktree)) {
        const pillText = opts.safety.is_worktree ? t("独立 Worktree", "Isolated worktree") : t("只读快照 · 共享目录", "Read-only · shared dir");
        bar.appendChild(el("span", "diff-safety-pill", pillText));
      }
      const searchWrap = el("div", "diff-search-wrap");
      const searchInput = el("input", "diff-search-input");
      searchInput.type = "search";
      const find = (window.BotsTeamLocalize?.shortcut || (s => s))("⌘F"); searchInput.placeholder = t(`Diff 内搜索 (${find})`, `Search diff (${find})`);
      const searchCount = el("span", "diff-search-count", "");
      searchWrap.append(searchInput, searchCount);
      bar.appendChild(searchWrap);
      bar._searchInput = searchInput;
      bar._searchCount = searchCount;
      topNodes.push(bar);
    }

    const metaBar = el("div", "diff-meta-bar"), metaLeft = el("div", "diff-meta-left");
    const counts = el("span", "diff-counts");
    counts.append(el("span", "diff-add-count", `+${Number(data.additions) || 0}`), el("span", "diff-del-count", `-${Number(data.deletions) || 0}`));
    const baselineLabel = data.baseline === "git_head" ? t("对比 Git HEAD", "vs Git HEAD")
      : data.baseline === "turn_snapshot" ? t("隐藏 Ref 本轮快照（只读）", "Hidden Ref turn snapshot (read-only)")
      : data.baseline === "turn_snapshot_live" ? t("本轮起点快照 → 当前工作区", "Turn start snapshot → live tree")
      : data.baseline && data.baseline !== "none" ? data.baseline
      : t("无 Git 基线", "No Git baseline");
    metaLeft.append(el("span", `diff-status-pill ${status}`, labels[status][english ? 1 : 0]), counts, el("span", "diff-baseline", baselineLabel));
    const copy = el("button", "diff-copy-btn", t("复制 Diff", "Copy diff"));
    copy.type = "button";
    copy.disabled = !data.diff;
    copy.addEventListener("click", () => {
      navigator.clipboard?.writeText(data.diff).then(() => {
        copy.textContent = t("已复制", "Copied");
        setTimeout(() => { copy.textContent = t("复制 Diff", "Copy diff"); }, 1800);
      }).catch(() => {});
    });
    metaBar.append(metaLeft, copy);
    topNodes.push(metaBar);

    const content = el("div", "diff-content");
    viewer.replaceChildren(...topNodes, content);
    const note = text => content.appendChild(el("div", "diff-empty-notice", text));
    if (data.truncated) return note(t("文件或改动过大，无法逐行展示（上限 512 KiB / 2000 处编辑）。", "File or change is too large to display line by line (512 KiB / 2000 edits)."));
    if (data.binary) return note(t("二进制文件有变化，无法逐行对比。", "Binary file changed; no line diff."));
    if (status === "unchanged" || !data.diff) return note(t("没有差异改动。", "No changes in this diff view."));

    let hunk = null, oldLine = 1, newLine = 1;
    const lineRows = [];
    let anchorRow = null;
    const clearSelection = () => { for (const r of lineRows) r.row.classList.remove("is-selected"); };

    const openAnnotationForRange = (fromEntry, toEntry) => {
      const comments = opts.reviewComments;
      if (!comments || !opts.path) return;
      const i1 = lineRows.indexOf(fromEntry), i2 = lineRows.indexOf(toEntry);
      const lo = Math.min(i1, i2), hi = Math.max(i1, i2);
      const slice = lineRows.slice(lo, hi + 1);
      clearSelection();
      for (const item of slice) item.row.classList.add("is-selected");
      const first = slice[0], last = slice[slice.length - 1];
      const side = slice.every(item => item.kind === "del") ? "old" : "new";
      const startNum = side === "old" ? first.oldLine : (first.newLine || first.oldLine);
      const endNum = side === "old" ? last.oldLine : (last.newLine || last.oldLine);
      const snippet = slice.map(item => item.rawText).join("\n");
      comments.openInlinePopover(last.row, {
        path: opts.path, startLine: startNum, endLine: endNum, side, snippet, mode: "diff",
        onSaved: () => clearSelection()
      });
    };

    for (const line of String(data.diff).split("\n")) {
      if (line.startsWith("@@")) {
        const starts = parseHunkStarts(line);
        oldLine = starts.oldLine; newLine = starts.newLine;
        hunk = el("div", "diff-hunk");
        hunk.appendChild(el("div", "diff-hunk-header", line));
        content.appendChild(hunk);
        continue;
      }
      if (!hunk || !line) continue;
      const kind = line[0] === "+" ? "add" : line[0] === "-" ? "del" : "context";
      const curOld = kind === "add" ? 0 : oldLine++;
      const curNew = kind === "del" ? 0 : newLine++;
      const rawText = line.slice(1);
      const row = el("div", `diff-line ${kind}`);
      const displayNum = curNew || curOld;
      row.dataset.line = String(displayNum);
      const entry = { row, kind, oldLine: curOld, newLine: curNew, rawText };
      lineRows.push(entry);

      if (opts.reviewComments && opts.path) {
        const numBtn = el("span", "diff-line-num", String(displayNum));
        numBtn.title = t("点击批注此行，Shift+点击可框选多行", "Click to comment on line; Shift+click for range");
        numBtn.addEventListener("click", e => {
          if (e.shiftKey && anchorRow) openAnnotationForRange(anchorRow, entry);
          else { anchorRow = entry; openAnnotationForRange(entry, entry); }
        });
        const addBtn = el("button", "diff-line-add-comment", "+");
        addBtn.type = "button";
        addBtn.setAttribute("aria-label", t(`批注第 ${displayNum} 行`, `Comment on line ${displayNum}`));
        addBtn.addEventListener("click", e => {
          if (e.shiftKey && anchorRow) openAnnotationForRange(anchorRow, entry);
          else { anchorRow = entry; openAnnotationForRange(entry, entry); }
        });
        row.append(numBtn, addBtn);
      }
      row.append(el("span", "diff-line-gutter", kind === "add" ? "+" : kind === "del" ? "−" : " "), el("span", "diff-line-text", rawText));
      hunk.appendChild(row);
    }

    if (opts.targetLine > 0) {
      const target = lineRows.find(r => r.newLine === opts.targetLine || r.oldLine === opts.targetLine);
      if (target) {
        target.row.classList.add("is-selected");
        target.row.scrollIntoView?.({ block: "center" });
      }
    }

    // Bind in-diff search
    const sourceBar = topNodes[0];
    if (sourceBar?._searchInput) {
      let hits = [], idx = -1;
      const runSearch = () => {
        const q = sourceBar._searchInput.value.trim().toLowerCase();
        hits = []; idx = -1;
        for (const item of lineRows) {
          item.row.classList.remove("is-search-hit", "is-search-current");
          if (q && item.rawText.toLowerCase().includes(q)) {
            item.row.classList.add("is-search-hit");
            hits.push(item.row);
          }
        }
        if (hits.length) {
          idx = 0;
          hits[0].classList.add("is-search-current");
          hits[0].scrollIntoView?.({ block: "center" });
        }
        sourceBar._searchCount.textContent = q ? (hits.length ? `${idx + 1}/${hits.length}` : "0/0") : "";
      };
      // Typing is debounced (each pass touches every diff row); Enter first applies any pending query.
      let searchTimer = null;
      const flushSearch = () => { if (searchTimer === null) return; clearTimeout(searchTimer); searchTimer = null; runSearch(); };
      sourceBar._searchInput.addEventListener("input", () => { clearTimeout(searchTimer); searchTimer = setTimeout(() => { searchTimer = null; runSearch(); }, 120); });
      sourceBar._searchInput.addEventListener("keydown", e => {
        if (e.key === "Enter") flushSearch();
        if (e.key === "Enter" && hits.length) {
          e.preventDefault();
          hits[idx]?.classList.remove("is-search-current");
          idx = (idx + (e.shiftKey ? -1 : 1) + hits.length) % hits.length;
          hits[idx].classList.add("is-search-current");
          hits[idx].scrollIntoView?.({ block: "center" });
          sourceBar._searchCount.textContent = `${idx + 1}/${hits.length}`;
        }
      });
    }
  }

  window.BotsTeamFileEditor = FileEditor;
})();
