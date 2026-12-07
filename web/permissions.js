// User-managed capability grants. Runtime/model tools cannot edit this policy.
(function () {
  "use strict";
  const capabilities = [
    ["file_write", "文件写入", "File writes", "仅管理 BotsTeam 工具；Antigravity ACP 原生工具不适用此处权限", "Applies to BotsTeam tools only; native Antigravity ACP tools are not governed here"],
    ["shell", "终端命令", "Shell commands", "使用系统账号，可访问项目以外的文件和网络", "Host account access, including files and network outside the project"],
    ["sudo", "SSH sudo 提权", "SSH sudo elevation", "以 root 执行；独立于普通终端授权，保存密码不等于授权", "Run as root; separate from Shell approval. Saving a password does not grant this permission"],
    ["plugin_execute", "执行已启用插件", "Run enabled plugins", "插件仍须手动启用；还需要授予其声明的能力", "Plugins must still be enabled and their declared capabilities granted"],
    ["mcp_execute", "连接和调用已启用 MCP", "Connect and call enabled MCP", "stdio 使用系统账号，HTTP 会联网；仅限当前任务的配置快照", "Stdio uses your OS account; HTTP uses the network. Only the run's explicit configuration snapshot"],
    ["network", "插件联网", "Plugin network access", "允许声明联网能力的插件", "For plugins declaring network access"],
    ["browser_read", "旧插件浏览器读取", "Legacy plugin browser read", "保留旧插件声明的读取授权；不自动升级为新的 Browser 工具权限", "Retains old plugin grants; does not silently grant the new Browser tools"],
    ["browser_observe", "浏览器观察", "Browser observation", "Chromium 页面快照、截图和日志，页面数据可能发给模型", "Chromium snapshots, screenshots and logs; page data may be sent to the model"],
    ["browser_control", "浏览器操作", "Browser control", "允许已接入工具导航、点击或输入", "For connected navigation, click and input tools"],
    ["computer_observe", "桌面观察", "Desktop observation", "仅 macOS：Computer Use 截屏（含其他应用画面，会发给模型），需屏幕录制权限；在其他系统上授权不会提供桌面工具", "macOS only: Computer Use screenshots (other apps included, sent to the model); needs Screen Recording. On other systems this grant provides no desktop tools"],
    ["computer_control", "桌面控制", "Desktop control", "仅 macOS，高权限：Computer Use 真实鼠标键盘输入与打开应用，需辅助功能权限；在其他系统上授权不会提供桌面工具", "macOS only, high privilege: real mouse/keyboard input and app launching; needs Accessibility. On other systems this grant provides no desktop tools"]
  ];
  const presets = {ask:[], files:["file_write"], trusted:["file_write", "shell", "plugin_execute", "mcp_execute", "network", "browser_read", "browser_observe", "browser_control"]};
  const modeFor = values => Object.keys(presets).find(key => presets[key].length === values.length && presets[key].every(value => values.includes(value))) || "custom";
  class Permissions {
    constructor(options) { this.options = options; this.sequence = 0; this.projectID = ""; this.saved = []; this.busy = false; this.loaded = false; this.dirty = false; }
    el(id) { return document.getElementById(id); }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    init() {
      this.el("btn-save-permission-policy").addEventListener("click", () => this.save());
      this.el("btn-revoke-permissions").addEventListener("click", () => this.save([]));
      this.el("btn-inherit-permissions")?.addEventListener("click", () => this.save(undefined, true));
      this.el("permission-capability-list").addEventListener("change", () => { this.dirty = true; this.el("permission-preset").value = modeFor(this.values()); window.BotsTeamChoices?.refresh("permission-preset"); });
      this.el("permission-preset").addEventListener("change", event => {
        if (this.busy || !this.loaded) return;
        if (!presets[event.target.value]) return;
        this.dirty = true; this.render(presets[event.target.value]);
      });
    }
    mode() { return this.loaded ? modeFor(this.saved) : "unknown"; }
    async applyMode(mode) {
      if (!presets[mode] || this.busy || !this.loaded) return false;
      if (this.dirty && !confirm(this.text("切换模式将放弃设置中未保存的权限草稿，继续？", "Changing mode discards unsaved permission edits. Continue?"))) return false;
      return this.save(presets[mode]);
    }
    values() { return [...this.el("permission-capability-list").querySelectorAll("input:checked")].map(el => el.value); }
    localize() { this.render(this.loaded ? this.values() : this.saved); }
    render(values = this.saved) {
      const list = this.el("permission-capability-list"); list.replaceChildren();
      for (const [id, zh, en, zhHint, enHint] of capabilities) {
        const row = document.createElement("label"); row.className = "permission-capability-row";
        const checkbox = document.createElement("input"); checkbox.type = "checkbox"; checkbox.value = id; checkbox.checked = values.includes(id); checkbox.disabled = this.busy || !this.loaded;
        const info = document.createElement("span"), title = document.createElement("strong"), hint = document.createElement("small");
        title.textContent = this.text(zh, en); hint.textContent = this.text(zhHint, enHint); info.append(title, hint); row.append(checkbox, info); list.appendChild(row);
      }
      this.el("permission-preset").value = modeFor(values);
      const disabled = this.busy || !this.loaded || !this.projectID;
      this.el("permission-preset").disabled = disabled;
      this.el("btn-save-permission-policy").disabled = disabled;
      this.el("btn-revoke-permissions").disabled = disabled;
      const inherit = this.el("btn-inherit-permissions"); if (inherit) inherit.disabled = disabled || (this.inherited && !this.dirty);
      const source = this.el("permission-policy-source"); if (source) source.textContent = this.loaded ? (this.inherited ? this.text("继承全局默认权限模式", "Inheriting the global default permission mode") : this.text("此工作区使用单独设置", "This workspace uses its own policy")) : "";
      window.BotsTeamChoices?.refresh("permission-preset");
      this.options.onState?.();
    }
    async load() {
      const project = this.options.project();
      if (project?.id === this.projectID && this.loaded && this.dirty) { this.localize(); return; }
      const sequence = ++this.sequence; this.projectID = project?.id || ""; this.saved = []; this.loaded = false; this.dirty = false; this.busy = !!project;
      this.el("permission-project-root").textContent = window.BotsTeamWorkspace.root(project) || this.text("先选择一个项目", "Select a project first");
      this.el("permission-policy-feedback").textContent = ""; this.el("permission-preset").value = "custom"; this.render();
      if (!project) return;
      const missingText = this.text("工作目录不存在（已删除或移动），恢复该文件夹后才能管理权限。", "The working folder no longer exists (deleted or moved). Restore it to manage permissions.");
      if (project.root_missing) { this.busy = false; this.el("permission-policy-feedback").textContent = missingText; this.render(); return; }
      try {
        const response = await this.options.api(`/api/permission-policy?project_id=${encodeURIComponent(project.id)}`), data = await response.json();
        if (sequence !== this.sequence || project.id !== this.options.project()?.id) return;
        if (response.status === 409 && data?.code === "workspace_missing") { project.root_missing = true; this.el("permission-policy-feedback").textContent = missingText; this.options.onState?.(); return; }
        if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
        this.saved = data.capabilities || []; this.inherited = data.inherits_default === true; this.loaded = true;
      } catch (error) { if (sequence === this.sequence) this.el("permission-policy-feedback").textContent = error.message; }
      finally { if (sequence === this.sequence) { this.busy = false; this.render(); } }
    }
    async refreshSaved() {
      const projectID=this.projectID,sequence=this.sequence;
      if(!projectID||this.busy||projectID!==this.options.project()?.id)return;
      try{
        const response=await this.options.api(`/api/permission-policy?project_id=${encodeURIComponent(projectID)}`),data=await response.json();
        if(!response.ok||sequence!==this.sequence||projectID!==this.options.project()?.id)return;
        this.saved=data.capabilities||[];this.inherited=data.inherits_default===true;this.loaded=true;
        if(!this.dirty)this.render();else this.options.onState?.();
      }catch{/* Keep the last authoritative policy; never optimistically grant. */}
    }
    async save(explicit, inheritDefault = false) {
      if (this.busy || !this.loaded || !this.projectID || this.projectID !== this.options.project()?.id) return;
      const values = explicit || this.values();
      if (inheritDefault) {
        if (!confirm(this.text("放弃此工作区的单独权限设置和未保存草稿，改为继承全局默认？默认授权可能比当前更宽，终端/插件并非沙箱。", "Discard this workspace's own policy and unsaved draft, and inherit the global default? It may grant more access; shell/plugins are not sandboxed."))) return false;
      } else if (values.some(value => !this.saved.includes(value)) && !confirm(this.text("持续授权只应用于此项目，但终端/插件可使用你的系统账号访问项目外资源，并非沙箱。授权将保存在本机，直到你撤销。继续？", "This persistent grant applies to this project, but shell/plugins can access resources outside it as your OS account, not a sandbox. It is saved locally until revoked. Continue?"))) return;
      const projectID = this.projectID, sequence = ++this.sequence; this.busy = true; this.render(values); let succeeded = false;
      try {
        const body = inheritDefault ? {project_id:projectID, inherit_default:true} : {project_id:projectID, capabilities:values};
        const response = await this.options.api("/api/permission-policy", {method:"POST", body}), data = await response.json();
        if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
        if (sequence !== this.sequence || projectID !== this.options.project()?.id) return;
        this.saved = data.capabilities || []; this.inherited = data.inherits_default === true; this.dirty = false; succeeded = true;
        this.el("permission-policy-feedback").textContent = this.text("已保存，立即用于后续工具调用。撤销不会回滚已执行操作。", "Saved. Applies to subsequent tool calls immediately. Revocation does not undo completed actions.");
        this.options.onChange?.();
      } catch (error) { if (sequence === this.sequence) this.el("permission-policy-feedback").textContent = error.message; }
      finally { if (sequence === this.sequence) { this.busy = false; this.render(succeeded ? this.saved : values); } }
      return succeeded;
    }
  }
  window.BotsTeamPermissions = Permissions;
})();
