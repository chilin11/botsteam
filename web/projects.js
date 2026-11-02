// Local project folders: native macOS sheet, explicit path fallback in browsers.
(function () {
  "use strict";
  class Projects {
    constructor(options) { this.options = options; this.busy = false; }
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
