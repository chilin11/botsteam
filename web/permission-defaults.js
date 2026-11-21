// Workbench-owned default grants. Never persisted in browser storage or exposed to runtime tools.
(function () {
  "use strict";
  const modes = ["ask", "files", "trusted"];
  class PermissionDefaults {
    constructor(options) { this.options = options; this.mode = ""; this.loaded = false; this.busy = false; this.dirty = false; }
    el(id) { return document.getElementById(id); }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    mount() {
      this.el("permission-default-mode").addEventListener("change", () => { this.dirty = this.el("permission-default-mode").value !== this.mode; this.el("permission-default-feedback").textContent = this.dirty ? this.text("尚未保存，点击“保存默认模式”后生效。", "Not saved. Click Save default mode to apply.") : ""; });
      this.el("btn-save-permission-default").addEventListener("click", () => this.save());
      this.el("btn-reload-permission-default").addEventListener("click", () => this.load(true));
      this.render();
    }
    render() {
      this.el("permission-default-mode").disabled = this.busy || !this.loaded;
      this.el("btn-save-permission-default").disabled = this.busy || !this.loaded;
      this.el("btn-reload-permission-default").disabled = this.busy;
      if (!this.dirty && this.loaded) {
        if (window.BotsTeamChoices) window.BotsTeamChoices.setValue("permission-default-mode", this.mode);
        else this.el("permission-default-mode").value = this.mode;
      }
      window.BotsTeamChoices?.refresh("permission-default-mode");
    }
    async load(force = false) {
      if (this.busy || (this.dirty && !force)) return;
      if (this.dirty && !confirm(this.text("放弃未保存的默认权限草稿并重新读取？", "Discard the unsaved default permission draft and reload?"))) return;
      this.dirty = false;
      this.busy = true; this.render(); this.el("permission-default-feedback").textContent = "";
      try {
        const response = await this.options.api("/api/permission-default"), data = await response.json();
        if (!response.ok) throw Error(data.error || `HTTP ${response.status}`);
        if (!modes.includes(data.mode)) throw Error(this.text("默认权限配置无效", "Invalid default permission mode"));
        this.mode = data.mode; this.loaded = true;
      } catch (error) { this.loaded = false; this.el("permission-default-feedback").textContent = error.message; }
      finally { this.busy = false; this.render(); }
    }
    async save() {
      if (this.busy || !this.loaded) return false;
      const mode = this.el("permission-default-mode").value;
      if (!modes.includes(mode)) return false;
      if (mode !== "ask" && mode !== this.mode && !confirm(this.text("此默认授权会用于所有未单独设置权限的本地和 SSH 工作区及其会话。终端和插件使用宿主账号，不是沙箱；sudo 和桌面控制仍需单独授权。继续？", "This default grants access in every local and SSH workspace and conversation without an override. Shell and plugins use the host account, not a sandbox; sudo and desktop control remain separately approved. Continue?"))) return false;
      this.busy = true; this.render(); this.el("permission-default-feedback").textContent = "";
      let saved = false;
      try {
        const response = await this.options.api("/api/permission-default", {method: "POST", body: {mode}}), data = await response.json();
        if (!response.ok) throw Error(data.error || `HTTP ${response.status}`);
        if (!modes.includes(data.mode)) throw Error(this.text("未收到有效的权限确认", "No valid permission confirmation received"));
        this.mode = data.mode; this.dirty = false; saved = true;
        this.el("permission-default-feedback").textContent = this.text("默认权限已保存。未单独配置的工作区和会话将自动沿用；已弹出的审批仍需单独处理。", "Default permissions saved. Workspaces and conversations without an override inherit them; existing approval prompts still need a decision.");
        this.options.onChange?.();
      } catch (error) { this.el("permission-default-feedback").textContent = error.message; }
      finally { this.busy = false; this.render(); }
      return saved;
    }
  }
  window.BotsTeamPermissionDefaults = PermissionDefaults;
})();
