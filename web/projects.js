// Local project folders: the desktop app's native folder picker, explicit path fallback in browsers.
(function () {
  "use strict";
  class Projects {
    constructor(options) { this.options = options; this.busy = false; this.deleting = new Set(); this.removed = new Set(); }
    watchOrder(current, onOrder, refreshConversations) {
      let pending = false;
      const refresh = async () => {
        if (document.hidden || pending) return;
        pending = true;
        const before = current().map(p => p.id);
        try {
          const response = await this.options.api("/api/projects");
          if (!response.ok) return;
          const rows = await response.json();
          if (!Array.isArray(rows)) return;
          const local = current();
          // A picker, send or deletion raced this read. The next tick has a fresh snapshot.
          if (before.length !== local.length || before.some((id, i) => id !== local[i].id)) return;
          const known = new Map(local.map(p => [p.id, p]));
          const ordered = rows.filter(p => p?.id && !this.removed.has(p.id)).map(p => known.get(p.id) || p);
          const seen = new Set(ordered.map(p => p.id));
          ordered.push(...local.filter(p => !seen.has(p.id))); // Do not close a local workspace from a poll.
          if (ordered.length !== local.length || ordered.some((p, i) => p.id !== local[i].id)) onOrder(ordered);
          await refreshConversations?.();
        } catch { /* A transient read failure leaves the current sidebar intact. */ }
        finally { pending = false; }
      };
      window.addEventListener("focus", refresh);
      document.addEventListener("visibilitychange", refresh);
      window.setInterval(refresh, 5000);
    }
    el(id) { return document.getElementById(id); }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    init() {
      ["btn-new-project", "btn-welcome-project"].forEach(id => {
        this.el(id).addEventListener("click", () => this.choose());
      });
      ["btn-close-project-folder", "btn-cancel-project-folder"].forEach(id => {
        this.el(id).addEventListener("click", () => this.close());
      });
      this.el("project-folder-form").addEventListener("submit", event => {
        event.preventDefault();
        if (!this.busy) this.submit(this.el("project-folder-path").value.trim());
      });
    }
    close() {
      if (this.busy) return;
      this.options.hideModal("project-folder-modal");
    }
    setBusy(busy) {
      this.busy = busy;
      ["btn-new-project", "btn-welcome-project", "btn-bot-workspace-folder", "btn-open-project-folder", "btn-close-project-folder", "btn-cancel-project-folder", "project-folder-path"].forEach(id => {
        this.el(id).disabled = busy;
      });
      this.el("btn-open-project-folder").setAttribute("aria-busy", String(busy));
      this.el("btn-new-project").setAttribute("aria-busy", String(busy));
    }
    remotePicker(target, onlySSH = false) {
      if (this.busy) return;
      if (!window.BotsTeamRemote) return this.open(target);
      const remote = this.remote || (this.remote = new window.BotsTeamRemote(this.options));
      const captured = target ? { ...target } : null;
      return remote.picker(captured, () => this.open(captured), this.options.openSettings, onlySSH);
    }
    choose(target = null) { return this.remotePicker(target); }
    openRemote(target = null) { return this.remotePicker(target, true); }
    async open(target = null) {
      if (this.busy) return;
      this.target = target ? { ...target } : null;
      target = this.target;
      const bridge = window.webkit?.messageHandlers?.chooseProjectDirectory;
      if (!bridge) {
        this.el("project-folder-error").textContent = "";
        this.el("project-folder-path").removeAttribute("aria-invalid");
        this.options.showModal("project-folder-modal");
        this.el("project-folder-path").focus();
        return;
      }
      this.setBusy(true);
      try {
        const result = await bridge.postMessage({ language: this.options.language() });
        if (!result || result.cancelled) return;
        if (typeof result.path !== "string" || !result.path) throw new Error(this.text("未收到有效的文件夹路径。", "No valid folder path was returned."));
        await this.add(result.path, target);
      } catch (error) {
        this.options.notice(this.text("无法打开项目：", "Could not open project: ") + error.message, true);
      } finally { this.setBusy(false); }
    }
    async submit(path) {
      if (this.busy) return;
      if (!path || !(/^(?:\/|[a-zA-Z]:[\\/]|\\\\)/).test(path)) {
        this.el("project-folder-error").textContent = this.text("请输入本机文件夹的绝对路径。", "Enter an absolute local folder path.");
        this.el("project-folder-path").setAttribute("aria-invalid", "true");
        return;
      }
      this.setBusy(true);
      this.el("project-folder-error").textContent = "";
      this.el("project-folder-path").removeAttribute("aria-invalid");
      try {
        await this.add(path, this.target);
        this.setBusy(false);
        this.close();
      } catch (error) {
        this.el("project-folder-error").textContent = this.text("无法打开文件夹：", "Could not open folder: ") + error.message;
        this.el("project-folder-path").setAttribute("aria-invalid", "true");
      } finally { this.setBusy(false); }
    }
    async remove(project) {
      if (!project?.id || this.deleting.has(project.id)) return false;
      if (this.options.beforeRemove && !this.options.beforeRemove(project)) return false;
      const message=this.text(`删除项目「${project.name || project.id}」及其应用内会话历史、项目专属知识？此操作不可撤销，但不会删除本地或远端工程文件，不会断开 SSH；Bot 跨项目经验和凭据保留。`, `Delete project “${project.name || project.id}”, its in-app conversations and project-specific knowledge? This cannot be undone. Local/remote project files, SSH connections, Bot cross-project experience and credentials are kept.`);
      if (!(this.options.confirm ? this.options.confirm(message) : window.confirm(message))) return false;
      this.deleting.add(project.id); this.options.onDeleteState?.();
      let confirmed=false;
      try {
        const response=await this.options.api(`/api/projects/${encodeURIComponent(project.id)}`,{method:"DELETE"});
        let data;try{data=await response.json();}catch{throw new Error(this.text("删除结果未确认，请刷新核对；不会自动重发。","Deletion outcome unconfirmed. Refresh to verify; the request will not be retried."));}
        if(!response.ok)throw new Error(data?.error||`HTTP ${response.status}`);
        if(data?.ok!==true||data.id!==project.id)throw new Error(this.text("删除结果不匹配，请刷新核对。","Deletion result mismatch. Refresh to verify."));
        confirmed=true;this.removed.add(project.id);await this.options.onRemoved?.(project);return true;
      }catch(error){this.options.notice((confirmed?this.text("项目已删除，界面刷新失败：","Project deleted, but the view could not refresh: "):"")+error.message,true);return false;}
      finally{this.deleting.delete(project.id);this.options.onDeleteState?.();}
    }
    async add(path, target = null) {
      const response = await this.options.api("/api/projects", { method: "POST", body: { root_path: path } });
      const project = await response.json();
      if (!response.ok) throw new Error(project.error || `HTTP ${response.status}`);
      if (!project.id || !project.root_path) throw new Error(this.text("项目响应无效。", "Invalid project response."));
      await this.options.onOpen(project, target);
    }
  }
  window.BotsTeamProjects = Projects;
})();
