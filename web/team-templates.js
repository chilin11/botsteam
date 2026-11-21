// BotsTeam's own portable format. Preview is server-validated; no execution or grants.
(function () {
  "use strict";
  const MAX_BYTES = 256 * 1024;
  const CAPS = ["files", "shell", "browser", "computer", "review", "planning"];
  const FIELDS = ["name", "role", "task_level", "avatar", "instructions", "tool_capabilities"];
  const bytes = value => new TextEncoder().encode(value).length;
  function fields(value, keys) {
    if (!value || typeof value !== "object" || Array.isArray(value) || Object.keys(value).length !== keys.length || keys.some(key => !Object.hasOwn(value, key))) throw new Error("Unexpected or missing template fields");
  }
  // Fast local feedback only; the same Go decoder validates both server endpoints,
  // including duplicate JSON keys (send original text, not JSON.parse's lossy result).
  function validate(template) {
    fields(template, ["format", "version", "roles"]);
    if (template.format !== "botsteam.team" || template.version !== 1) throw new Error("Expected botsteam.team version 1");
    if (!Array.isArray(template.roles) || template.roles.length < 1 || template.roles.length > 32) throw new Error("Select 1–32 roles");
    const names = new Set();
    for (const role of template.roles) {
      fields(role, FIELDS);
      for (const key of FIELDS.filter(key => key !== "tool_capabilities")) if (typeof role[key] !== "string") throw new Error(`Invalid ${key}`);
      if (!role.name || bytes(role.name) > 128 || role.name.trim() !== role.name || /[\u0000-\u001f\u007f-\u009f]/u.test(role.name)) throw new Error("Invalid name: 1–128 UTF-8 bytes, no surrounding whitespace or controls");
      const name = role.name.toLowerCase();
      if (names.has(name)) throw new Error(`Duplicate name: ${role.name}`);
      names.add(name);
      if (!/^[a-z][a-z0-9_-]{0,47}$/.test(role.role) || role.role === "leader") throw new Error("Invalid duty: Leader cannot be imported");
      if (!["principal", "senior", "mid", "junior"].includes(role.task_level)) throw new Error("Invalid task_level");
      if (bytes(role.avatar) > 256 || bytes(role.instructions) > 32768 || role.instructions.includes("\0")) throw new Error("Avatar/instructions too long or invalid");
      if (!Array.isArray(role.tool_capabilities) || role.tool_capabilities.some(cap => !CAPS.includes(cap)) || new Set(role.tool_capabilities).size !== role.tool_capabilities.length) throw new Error("Invalid tool_capabilities");
    }
    if (bytes(JSON.stringify(template)) > MAX_BYTES) throw new Error("Template exceeds 256 KiB");
    return template;
  }
  function exportTemplate(employees) {
    return validate({ format: "botsteam.team", version: 1, roles: employees.map(e => ({
      name: e.name, role: e.role === "leader" || e.id === "bot_leader" ? "architect" : e.role,
      task_level: e.task_level || "senior", avatar: e.avatar || "🤖", instructions: e.instructions || "",
      tool_capabilities: Array.isArray(e.tool_capabilities) ? [...e.tool_capabilities] : [...CAPS]
    })) });
  }
  function node(tag, text, className) {
    const element = document.createElement(tag);
    if (text !== undefined) element.textContent = text;
    if (className) element.className = className;
    return element;
  }
  class TeamTemplates {
    constructor(roles) { this.roles = roles; this.o = roles.o; this.pending = null; this.blocked = false; this.labels = []; }
    text(zh, en) { return this.roles.text(zh, en); }
    label(tag, zh, en, className) {
      const element = node(tag, this.text(zh, en), className);
      this.labels.push({element, zh, en}); return element;
    }
    localize() {
      for (const {element, zh, en} of this.labels) element.textContent = this.text(zh, en);
      this.file?.setAttribute("aria-label", this.text("选择模板 JSON（最多 256 KiB）", "Choose template JSON (up to 256 KiB)"));
    }
    button(zh, en, handler) {
      const button = this.label("button", zh, en, "grok-btn grok-btn-subtle");
      button.type = "button"; button.addEventListener("click", handler); return button;
    }
    init() {
      this.root = node("section", undefined, "team-templates");
      this.toggle = this.button("团队角色模板 · 导出 / 导入", "Team templates · Export / Import", () => {
        if (this.roles.saving) return;
        this.panel.hidden = !this.panel.hidden; this.toggle.setAttribute("aria-expanded", String(!this.panel.hidden));
        if (!this.panel.hidden) this.renderSelection();
      });
      this.toggle.setAttribute("aria-expanded", "false");
      this.panel = node("div"); this.panel.hidden = true; this.panel.id = "team-templates-panel";
      this.toggle.setAttribute("aria-controls", this.panel.id);
      this.panel.append(this.label("p", "仅导出已保存角色，编辑草稿保持不变。角色指令可能含个人信息或秘密，分享前请检查。Leader 默认不选；若选中，将以普通 architect 职责导出，不会创建第二个 Leader。", "Exports saved roles only; editor drafts stay untouched. Instructions may contain personal information or secrets: inspect before sharing. Leader is unselected by default; if selected, exports as an ordinary architect, never a second Leader."));
      this.selection = node("div", undefined, "team-template-selection");
      this.download = this.button("导出所选 JSON", "Export selected JSON", () => this.exportSelected());
      this.file = node("input"); this.file.type = "file"; this.file.accept = ".json,application/json";
      this.file.setAttribute("aria-label", this.text("选择模板 JSON（最多 256 KiB）", "Choose template JSON (up to 256 KiB)"));
      this.file.addEventListener("change", () => this.previewFile());
      this.status = node("p"); this.status.setAttribute("role", "status"); this.status.setAttribute("aria-live", "polite");
      this.preview = node("div", undefined, "team-template-preview");
      this.approval = node("input"); this.approval.type = "checkbox";
      this.approval.addEventListener("change", () => this.sync());
      const approvalLabel = node("label", undefined, "team-template-approval");
      approvalLabel.append(this.approval, this.label("span", "我已检查全部角色、完整指令和能力，确认创建全新非 Leader Bot。", "I reviewed every role, full instructions and capabilities, and confirm creating new non-Leader Bots."));
      this.confirm = this.button("确认导入", "Confirm import", () => this.importPending());
      this.refresh = this.button("刷新名单核实结果", "Refresh roster to verify", () => this.refreshRoster());
      this.panel.append(this.selection, this.download, node("hr"), this.label("p", "先选择文件并完整预览，再勾选确认。同名（忽略大小写）拒绝整批，不覆盖现有 Bot。使用导入时本机 Leader 的模型、推理和压缩设置；不自动运行、授权或安装。工具能力不等于项目权限。仅支持 BotsTeam 自有格式。", "Choose a file, preview everything, then confirm. Name conflicts (case-insensitive) reject the whole batch; existing Bots are never overwritten. Uses the local Leader's model, reasoning and compaction settings at import time. No execution, grants or installation. Tool capabilities are not project permissions. BotsTeam format only."), this.file, this.status, this.preview, approvalLabel, this.confirm, this.refresh);
      this.root.append(this.toggle, this.panel);
      document.getElementById("pane-bots").appendChild(this.root);
      this.sync();
    }
    sync() {
      this.confirm.disabled = this.roles.saving || this.blocked || !this.pending || !this.approval.checked;
      this.approval.disabled = this.roles.saving || this.blocked || !this.pending;
      this.file.disabled = this.roles.saving || this.blocked;
    }
    renderSelection() {
      this.selection.replaceChildren(); this.choices = [];
      for (const employee of this.o.employees()) {
        const label = node("label"), input = node("input"); input.type = "checkbox"; input.checked = !this.roles.isLeader(employee);
        label.append(input, node("span", employee.name + (this.roles.isLeader(employee) ? " → architect" : "")));
        this.selection.appendChild(label); this.choices.push({ input, employee });
      }
    }
    exportSelected() {
      if (this.roles.saving) return;
      try {
        const template = exportTemplate(this.choices.filter(choice => choice.input.checked).map(choice => choice.employee));
        const text = JSON.stringify(template, null, 2);
        if (bytes(text) > MAX_BYTES) throw new Error("Template exceeds 256 KiB");
        if (!window.confirm(this.text("instructions 可能含个人信息或秘密。确定导出？分享前请检查 JSON。", "Instructions may contain personal information or secrets. Export? Inspect the JSON before sharing."))) return;
        const query = new URLSearchParams();
        for (const choice of this.choices) if (choice.input.checked) query.append("employee_id", choice.employee.id);
        const link = node("a"); link.href = `/api/team-templates/export?${query}`; link.download = "botsteam-team-v1.json";
        document.body.appendChild(link); link.click(); link.remove();
        this.status.textContent = this.text("已请求下载；请确认浏览器或系统保存结果。", "Download requested; check the browser or native save result.");
      } catch (error) { this.status.textContent = error.message; }
    }
    resetPreview() { this.pending = null; this.approval.checked = false; this.preview.replaceChildren(); this.sync(); }
    async previewFile() {
      if (this.roles.saving || this.blocked) return;
      const file = this.file.files?.[0]; this.resetPreview(); if (!file) return;
      this.roles.setBusy(true); this.status.textContent = this.text("正在验证预览…", "Validating preview…");
      try {
        if (file.size > MAX_BYTES) throw new Error("Template exceeds 256 KiB");
        const raw = new TextDecoder("utf-8", { fatal: true }).decode(await file.arrayBuffer());
        validate(JSON.parse(raw));
        const response = await this.o.api("/api/team-templates/preview", { method: "POST", headers: { "Content-Type": "application/json" }, body: raw });
        const data = await response.json();
        if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
        validate(data.template);
        this.pending = JSON.stringify(data.template);
        const defaults = data.defaults;
        if (!defaults || typeof defaults.model_id !== "string") throw new Error("Invalid preview response");
        this.preview.append(node("p", this.text("本机 Leader 当前设置（确认时重新读取）：", "Current local Leader settings (read again at confirmation): ") + `${defaults.provider_id} / ${defaults.model_id} · ${defaults.thinking_level} · auto_compact=${defaults.auto_compact} · ${defaults.compact_threshold}%`));
        for (const role of data.template.roles) {
          const card = node("article");
          card.append(node("h4", role.name), node("p", `role: ${role.role} · task_level: ${role.task_level} · avatar: ${role.avatar}`), node("p", `tool_capabilities: ${role.tool_capabilities.join(", ") || "[]"}`), node("pre", role.instructions || this.text("（无指令）", "(No instructions)")));
          this.preview.appendChild(card);
        }
        this.status.textContent = this.text(`预览 ${data.template.roles.length} 个角色；尚未创建任何 Bot。请完整检查后确认。`, `Previewing ${data.template.roles.length} roles; no Bots created. Review everything before confirming.`);
      } catch (error) { this.resetPreview(); this.status.textContent = error.message; }
      finally { this.file.value = ""; this.roles.setBusy(false); this.sync(); }
    }
    async importPending() {
      if (this.roles.saving || this.blocked || !this.pending || !this.approval.checked) return;
      const raw = this.pending, expected = JSON.parse(raw).roles.length;
      this.roles.setBusy(true);
      let uncertain = true;
      try {
        const response = await this.o.api("/api/team-templates/import", { method: "POST", headers: { "Content-Type": "application/json" }, body: raw });
        const data = await response.json();
        if (!response.ok) {
          uncertain = response.status >= 500;
          throw new Error(data.error || `HTTP ${response.status}`);
        }
        if (response.status !== 201 || !Array.isArray(data.created_ids) || data.created_ids.length !== expected || data.created_ids.some(id => typeof id !== "string" || !id.startsWith("bot_")) || new Set(data.created_ids).size !== expected) throw new Error("Invalid import response");
        this.resetPreview();
        await this.reloadVerified();
        this.status.textContent = this.text(`已创建 ${expected} 个新 Bot；未运行、授权或安装。编辑草稿保持不变。`, `Created ${expected} new Bots; nothing executed, granted or installed. Editor drafts are unchanged.`);
        this.renderSelection();
      } catch (error) {
        this.resetPreview(); this.blocked = uncertain;
        this.status.textContent = error.message + (uncertain ? this.text(" · 响应或刷新结果不确定，请先刷新名单核实，切勿直接重复导入。", " · Response or refresh outcome is uncertain. Refresh and verify the roster before attempting another import.") : this.text(" · 整批未导入，请修正后重新预览。", " · Batch not imported. Correct it and preview again."));
      } finally { this.roles.setBusy(false); this.sync(); }
    }
    async reloadVerified() {
      // app.js deliberately swallows read errors and keeps the previous array.
      // A successful reload replaces that array; do not unlock an uncertain write on a failed read.
      const previous = this.o.employees();
      await this.o.reloadEmployees();
      if (this.o.employees() === previous) throw new Error(this.text("名单刷新未得到确认，请保持当前状态并再次刷新核实。", "Roster refresh was not confirmed; keep the current state and refresh again to verify."));
    }
    async refreshRoster() {
      if (this.roles.saving) return;
      this.roles.setBusy(true);
      try {
        await this.reloadVerified(); this.blocked = false; this.resetPreview(); this.renderSelection();
        this.status.textContent = this.text("名单已刷新，请核实是否已经创建；如需再导入，请重新选择文件预览。", "Roster refreshed. Verify whether Bots were created; select the file again if another import is needed.");
      } catch (error) { this.status.textContent = error.message; }
      finally { this.roles.setBusy(false); this.sync(); }
    }
  }
  window.BotsTeamTemplates = { init(roles) { const instance = new TeamTemplates(roles); instance.init(); return instance; }, validate, exportTemplate, TeamTemplates };
})();
