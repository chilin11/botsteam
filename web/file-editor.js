// Owns file identity, CAS baseline and async fences. app.js only coordinates
// navigation; Workbench owns panels/browser preview, not editable file state.
(function () {
  "use strict";

  const emptyFile = () => ({ path: "", projectID: "", version: "", content: "", missing: false });

  class FileEditor {
    #file = emptyFile();
    #mode = "source";
    #openSequence = 0;
    #diffSequence = 0;
    #saving = false;
    #saveProject = "";
    #bound = false;

    constructor(options) { this.options = options; }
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
      this.el("code-content").readOnly = this.#saving || !!this.options.readOnly?.();
    }

    bind() {
      if (this.#bound) return;
      this.#bound = true;
      this.el("btn-save-file").addEventListener("click", () => this.save());
      this.el("btn-download-file")?.addEventListener("click", () => { if (this.path) this.options.download(this.path); });
      this.el("btn-editor-mode-source")?.addEventListener("click", () => this.setMode("source"));
      this.el("btn-editor-mode-diff")?.addEventListener("click", () => this.setMode("diff"));
      this.el("btn-editor-mode-preview")?.addEventListener("click", () => this.options.workbench()?.previewEditorFile(this.path, mode => this.setMode(mode)));
      this.el("code-content").addEventListener("input", () => this.updateState());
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
      this.el("btn-save-file").style.display = diff || preview ? "none" : "";
      if (diff) return this.loadDiff(this.path);
      this.#diffSequence++;
      this.updateState();
    }

    async loadDiff(path) {
      const viewer = this.el("diff-viewer"), project = this.options.project();
      if (!viewer || !project || !path) return;
      const projectID = project.id, sequence = ++this.#diffSequence, english = this.english();
      const stale = () => sequence !== this.#diffSequence || projectID !== this.options.project()?.id || path !== this.path || this.#mode !== "diff";
      diffNotice(viewer, english ? "Loading diff…" : "正在读取改动对比…");
      try {
        const res = await this.options.api(`/api/diff?project_id=${encodeURIComponent(projectID)}&path=${encodeURIComponent(path)}`);
        const data = await res.json();
        if (stale()) return;
        if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
        renderDiffViewer(viewer, data, english);
      } catch (error) {
        if (!stale()) diffNotice(viewer, error.message || String(error), true);
      }
    }

    async open(path, mode = "source") {
      const workbench = this.options.workbench(), project = this.options.project();
      workbench?.open?.();
      workbench?.select("files");
      if (!project || !path) return;
      if (this.#saving && this.#saveProject === project.id) {
        this.options.notice(this.english() ? "File saving; wait before opening another file." : "文件正在保存，请稍后再打开其他文件。", true);
        return;
      }
      if (path === this.path) {
        if (mode && mode !== this.#mode) this.setMode(mode);
        return;
      }
      if (!this.#file.missing && this.dirty && !confirm(this.english() ? "Discard unsaved edits and open another file?" : "丢弃未保存的修改并打开其他文件？")) return;
      const projectID = project.id, sequence = ++this.#openSequence, snapshot = this.el("code-content").value;
      const stale = () => sequence !== this.#openSequence || projectID !== this.options.project()?.id;
      try {
        const res = await this.options.api(`/api/file?project_id=${encodeURIComponent(projectID)}&path=${encodeURIComponent(path)}`);
        const data = await res.json();
        if (stale()) return;
        if (this.#saving && this.#saveProject === projectID) return;
        if (this.el("code-content").value !== snapshot && this.dirty && !confirm(this.english() ? "The file was edited while loading. Discard these new edits and open another file?" : "读取期间产生了新修改，丢弃这些修改并打开其他文件？")) return;
        // Deleted files remain reviewable, but never become writable empty files.
        const missing = !res.ok && res.status === 404 && mode === "diff";
        if (!res.ok && !missing) throw new Error(data.error || `HTTP ${res.status}`);
        this.#file = { path, projectID, missing, version: missing ? "" : data.version, content: missing ? "" : data.content };
        this.el("editor-current-path").textContent = path;
        this.el("code-content").value = this.#file.content;
        this.el("editor-pane").style.display = "flex";
        this.el("btn-save-file").textContent = this.t("save");
        const download = this.el("btn-download-file");
        if (download) download.hidden = missing || !window.BotsTeamWorkspace?.isRemote(project);
        document.querySelectorAll("[data-file-path]").forEach(item => item.classList.toggle("active", item.dataset.filePath === path));
        this.setMode(mode || "source");
        this.updateState();
      } catch (error) {
        if (stale()) return;
        if (window.BotsTeamWorkspace?.isRemote(project) && /512 KiB|not UTF-8|oversized/i.test(error.message || "")) {
          this.options.download(path, false, true);
          return;
        }
        this.options.notice(this.t("fileOpenError") + error.message, true);
      }
    }

    async save() {
      if (!this.path || !this.#file.projectID || this.#file.missing || this.#saving) return;
      const { projectID, path, version, content: base } = this.#file, sequence = this.#openSequence;
      const editor = this.el("code-content"), content = editor.value;
      this.#saving = true;
      this.#saveProject = projectID;
      this.updateState();
      try {
        // The server can merge independent Agent edits using this exact baseline.
        const res = await this.options.api("/api/file", { method: "POST", body: { project_id: projectID, path, content, expected_version: version, base } });
        const data = await res.json();
        if (!res.ok) throw new Error(data.conflict ? (this.english() ? "the file was changed on the same lines meanwhile; copy your edits, then reopen it" : "文件在同一处已被修改，请复制你的修改后重新打开文件") : data.error || `HTTP ${res.status}`);
        if (sequence !== this.#openSequence || path !== this.path || projectID !== this.#file.projectID) return;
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

  function renderDiffViewer(viewer, data, english) {
    const el = (tag, cls, text) => { const node = document.createElement(tag); node.className = cls; if (text !== undefined) node.textContent = text; return node; };
    const status = ["modified", "added", "deleted", "unchanged"].includes(data.status) ? data.status : "modified";
    const labels = { modified: ["已修改", "Modified"], added: ["新增", "Added"], deleted: ["已删除", "Deleted"], unchanged: ["无改动", "Unchanged"] };
    const metaBar = el("div", "diff-meta-bar"), metaLeft = el("div", "diff-meta-left");
    const counts = el("span", "diff-counts");
    counts.append(el("span", "diff-add-count", `+${Number(data.additions) || 0}`), el("span", "diff-del-count", `-${Number(data.deletions) || 0}`));
    const baseline = el("span", "diff-baseline", data.baseline === "git_head" ? (english ? "vs Git HEAD" : "对比 Git HEAD") : (english ? "No Git baseline" : "无 Git 基线"));
    metaLeft.append(el("span", `diff-status-pill ${status}`, labels[status][english ? 1 : 0]), counts, baseline);
    const copy = el("button", "diff-copy-btn", english ? "Copy diff" : "复制 Diff");
    copy.type = "button";
    copy.disabled = !data.diff;
    copy.addEventListener("click", () => {
      navigator.clipboard?.writeText(data.diff).then(() => {
        copy.textContent = english ? "Copied" : "已复制";
        setTimeout(() => { copy.textContent = english ? "Copy diff" : "复制 Diff"; }, 1800);
      }).catch(() => {});
    });
    metaBar.append(metaLeft, copy);
    const content = el("div", "diff-content");
    viewer.replaceChildren(metaBar, content);
    const note = text => content.appendChild(el("div", "diff-empty-notice", text));
    if (data.truncated) return note(english ? "File or change is too large to display line by line (512 KiB / 2000 edits)." : "文件或改动过大，无法逐行展示（上限 512 KiB / 2000 处编辑）。");
    if (data.binary) return note(english ? "Binary file changed; no line diff." : "二进制文件有变化，无法逐行对比。");
    if (status === "unchanged" || !data.diff) return note(english ? "Matches Git HEAD · no uncommitted changes." : "与 Git HEAD 一致 · 没有未提交改动。");
    let hunk = null;
    for (const line of String(data.diff).split("\n")) {
      if (line.startsWith("@@")) {
        hunk = el("div", "diff-hunk");
        hunk.appendChild(el("div", "diff-hunk-header", line));
        content.appendChild(hunk);
        continue;
      }
      if (!hunk || !line) continue;
      const kind = line[0] === "+" ? "add" : line[0] === "-" ? "del" : "context";
      const row = el("div", `diff-line ${kind}`);
      row.append(el("span", "diff-line-gutter", kind === "add" ? "+" : kind === "del" ? "−" : " "), el("span", "diff-line-text", line.slice(1)));
      hunk.appendChild(row);
    }
  }

  window.BotsTeamFileEditor = FileEditor;
})();
