// Real project files and sandboxed web previews. Never render model HTML in the app origin.
(function () {
  "use strict";
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls || ""; if (text !== undefined) el.textContent = text; return el; };
  function localPath(value, root = "") {
    let path;
    try { path = decodeURIComponent(value); } catch { return null; }
    path = path.split("#")[0];
    if (root && path.startsWith(root.replace(/\/$/, "") + "/")) path = path.slice(root.replace(/\/$/, "").length + 1);
    path = path.replace(/^(\.\/)+/, "");
    if (!path || path.startsWith("/") || /[\\?\x00-\x1f]/.test(path) || /^[a-z][a-z\d+.-]*:/i.test(path) || path.split("/").some(part => part === "..")) return null;
    return path;
  }
  function renderMessage(container, text, options = {}) {
    container.replaceChildren();
    const inline = (parent, value) => {
      const pattern = /\[([^\]\n]+)\]\(([^)\n]+)\)|`([^`\n]+)`|\*\*([^*\n]+)\*\*/g;
      let match, offset = 0;
      while ((match = pattern.exec(value))) {
        if (match.index > offset) parent.appendChild(node("span", "", value.slice(offset, match.index)));
        if (match[1]) {
          const path = localPath(match[2], options.root);
          if (path) {
            const exists = !options.files || options.files.has(path);
            const button = node("button", "message-file-link" + (exists ? "" : " is-missing"), match[1]);
            button.type = "button"; button.dataset.artifactPath = path;
            button.title = exists ? path : (options.english ? `File not found: ${path}` : `文件未找到：${path}`);
            button.addEventListener("click", () => options.open?.(path)); parent.appendChild(button);
          } else parent.appendChild(node("span", "", `${match[1]} (${match[2]})`));
        } else parent.appendChild(node(match[3] ? "code" : "strong", "", match[3] || match[4]));
        offset = pattern.lastIndex;
      }
      if (offset < value.length) parent.appendChild(node("span", "", value.slice(offset)));
    };
    const lines = String(text || "").split("\n"); let code = null, list = null;
    for (const line of lines) {
      if (/^\s*```/.test(line)) {
        list = null;
        if (code) { code = null; } else { const pre = node("pre", "message-code"); code = node("code"); pre.appendChild(code); container.appendChild(pre); }
        continue;
      }
      if (code) { code.textContent += line + "\n"; continue; }
      if (!line.trim()) { list = null; continue; }
      const bullet = line.match(/^\s*(?:[-*]|\d+\.)\s+(.+)/);
      if (bullet) { if (!list) { list = node("ul"); container.appendChild(list); } const item = node("li"); inline(item, bullet[1]); list.appendChild(item); continue; }
      list = null;
      const heading = line.match(/^#{1,6}\s+(.+)/), paragraph = node(heading ? "h4" : "p");
      inline(paragraph, heading ? heading[1] : line); container.appendChild(paragraph);
    }
  }
  class Workbench {
    constructor(options) { this.options = options; this.sequence = 0; this.projectID = ""; this.files = new Set(); this.filesLoaded = false; this.previewPath = ""; this.tools = new Map(); this.tab = "preview"; }
    el(id) { return document.getElementById(id); }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    init() {
      for (const tab of ["preview", "files", "tools"]) this.el(`workbench-tab-${tab}`).addEventListener("click", () => this.select(tab));
      this.el("btn-refresh-files").addEventListener("click", this.options.refreshFiles);
      this.el("btn-preview-reload").addEventListener("click", () => { if (this.previewPath) this.previewFile(this.previewPath, false); });
      this.el("btn-preview-source").addEventListener("click", () => { if (this.previewPath) { this.select("files"); this.options.openFile(this.previewPath); } });
      this.localize();
    }
    localize() {
      for (const [tab, zh, en] of [["preview", "浏览器预览", "Preview"], ["files", "文件", "Files"], ["tools", "工具活动", "Tools"]]) this.el(`workbench-tab-${tab}`).textContent = this.text(zh, en);
      this.el("preview-security-note").textContent = this.text("隔离预览 · 可运行本地脚本，不授予联网或应用 API 权限", "Sandboxed preview · local scripts allowed; no network or app API access");
      this.el("preview-empty").textContent = this.text("创建 HTML / SVG 后，预览会显示在这里。也可以从文件列表打开。", "Create an HTML / SVG file to preview it here, or open one from Files.");
      this.el("workbench-tools-empty").textContent = this.text("实际工具调用会显示在这里。未接入的外部浏览器不会显示假结果。", "Real tool calls appear here. Unconnected external browser tools do not produce simulated results.");
      this.el("btn-preview-source").textContent = this.text("源码", "Source");
    }
    open() { if (this.options.layout) this.options.layout.setOpen(true); else { this.el("files-drawer").classList.add("open"); this.el("btn-context-files").setAttribute("aria-expanded", "true"); } }
    select(tab, persist = true) {
      this.tab = tab;
      if (persist) this.options.layout?.selectTab(tab);
      if (tab === "tools") for (const entry of this.tools.values()) entry.card.hidden = false;
      for (const key of ["preview", "files", "tools"]) { this.el(`workbench-tab-${key}`).setAttribute("aria-selected", String(key === tab)); this.el(`workbench-pane-${key}`).hidden = key !== tab; }
    }
    reset(project) {
      this.sequence++; this.projectID = project?.id || ""; this.previewPath = ""; this.files = new Set(); this.filesLoaded = false; this.tools.clear();
      this.el("preview-frame").src = "about:blank"; this.el("preview-frame").hidden = true; this.el("preview-empty").hidden = false; this.el("preview-path").textContent = "";
      this.el("workbench-tool-list").replaceChildren(); this.el("workbench-tools-empty").hidden = false;
      this.select(this.options.layout?.tab || "preview", false);
      if (this.options.layout) this.options.layout.setOpen(!!project && this.options.layout.opened, false);
      else if (project) this.open();
    }
    setFiles(files) {
      this.files = new Set(files.filter(item => typeof item === "string")); this.filesLoaded = true;
      const preferred = this.files.has("index.html") ? "index.html" : [...this.files].find(path => /\.(html?|svg)$/i.test(path));
      if (this.previewPath && !this.files.has(this.previewPath)) { this.sequence++; this.previewPath = ""; this.el("preview-path").textContent = ""; this.el("preview-frame").src = "about:blank"; this.el("preview-frame").hidden = true; this.el("preview-empty").hidden = false; }
      if (!this.previewPath && preferred) this.previewFile(preferred, false);
    }
    async openArtifact(rawPath) {
      const path = localPath(rawPath, this.options.project()?.root_path);
      if (!path) return;
      if (this.filesLoaded && !this.files.has(path)) { this.options.notice(this.text(`项目中找不到文件：${path}`, `File not found in this project: ${path}`), true); return; }
      this.open();
      if (/\.(html?|svg|png|jpe?g|gif|webp)$/i.test(path)) await this.previewFile(path);
      else { this.select("files"); await this.options.openFile(path); }
    }
    async previewFile(path, select = true) {
      const project = this.options.project(); if (!project || !localPath(path)) return;
      const sequence = ++this.sequence;
      try {
        const response = await this.options.api(`/api/preview?project_id=${encodeURIComponent(project.id)}&path=${encodeURIComponent(path)}`), data = await response.json();
        if (sequence !== this.sequence || project.id !== this.options.project()?.id) return;
        if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
        if (!data.url?.startsWith("/preview/")) throw new Error("Invalid preview URL");
        this.previewPath = path; this.el("preview-path").textContent = path;
        this.el("preview-frame").src = data.url + `?rev=${sequence}`; this.el("preview-frame").hidden = false; this.el("preview-empty").hidden = true;
        if (select) { this.open(); this.select("preview"); }
      } catch (error) { if (sequence === this.sequence) this.options.notice(error.message, true); }
    }
    focusTask(taskID) {
      this.open(); this.select("tools");
      for (const entry of this.tools.values()) entry.card.hidden = entry.taskID !== taskID;
      this.el("workbench-tools-empty").hidden = [...this.tools.values()].some(entry => entry.taskID === taskID);
    }
    event(event, employeeName, replay = false) {
      if (event.type === "workspace_preview") { if (!replay) { try { this.previewFile(JSON.parse(event.payload).path); } catch { /* malformed old event */ } } return; }
      if(event.type==="task_phase" && window.BotsTeamActivity){
        try{if(JSON.parse(event.payload).phase==="waiting_children"){
          const entry=[...this.tools.values()].reverse().find(call=>call.taskID===event.task_id&&call.runID===event.run_id&&["delegate_task","delegate_tasks"].includes(call.name));
          if(entry){window.BotsTeamActivity.handoff(entry);this.renderTool(entry);}
        }}catch{/* Ignore malformed historical phases. */}
        return;
      }
	  if (["task_completed","task_cancelled","task_failed","task_interrupted"].includes(event.type)) {
	    for (const entry of this.tools.values()) if(entry.taskID===event.task_id && !entry.ended && window.BotsTeamActivity) { entry.status=event.type.slice(5); this.renderTool(entry); }
	    return;
	  }
      if (!["tool_execution_start", "tool_execution_end"].includes(event.type)) return;
      let data; try { data = JSON.parse(event.payload); } catch { return; }
      if(!data || typeof data!=="object")return;
      const key = `${event.run_id || event.task_id}:${data.toolCallId || event.id}`;
      const previous = this.tools.get(key); if (previous?.ended && event.type === "tool_execution_start") return;
      const card = previous?.card || node("details", "workbench-tool-card");
      const call=window.BotsTeamActivity?.merge(previous,event) || {name:data.toolName,args:previous?.args || data.args || {},ended:event.type==="tool_execution_end",error:!!data.isError};
      const entry={...call,card,taskID:event.task_id,employeeName:employeeName||previous?.employeeName||"Bot",status:"running"};
      this.renderTool(entry);
      if (!previous) this.el("workbench-tool-list").appendChild(card);
      this.tools.set(key, entry); this.el("workbench-tools-empty").hidden = true;
      if (this.tools.size > 100) { const oldest = this.tools.keys().next().value; this.tools.get(oldest).card.remove(); this.tools.delete(oldest); }
    }
    renderTool(entry) {
      const activity=window.BotsTeamActivity, view=activity?.describe(entry,this.options.language()==="en",entry.status);
      const title=node("summary","",`${entry.ended?(entry.error?"✕":"✓"):"◌"} ${view?.title || entry.name || this.text("工具活动","Tool activity")} · ${entry.employeeName}`), body=node("div","activity-tool-body");
      if(activity)activity.renderTool(body,entry,{english:this.options.language()==="en",status:entry.status,root:this.options.project()?.root_path,open:path=>this.openArtifact(path)});
      else body.textContent=entry.args.path||entry.args.command||"";
      const wasOpen=entry.card.open;entry.card.replaceChildren(title,body);entry.card.open=wasOpen;entry.card.classList.toggle("is-error",!!entry.error);
    }
  }
  window.BotsTeamWorkbench = Workbench;
  window.BotsTeamMessages = Object.freeze({render: renderMessage, localPath});
})();
