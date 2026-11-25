// BotsTeam's own portable format. Preview is server-validated; no execution or grants.
(function () {
  "use strict";
  const MAX_BYTES = 256 * 1024;
  const CAPS = ["files", "shell", "browser", "computer", "review", "planning"];
  const FIELDS = ["name", "role", "task_level", "avatar", "instructions", "tool_capabilities"];
  const bytes = value => new TextEncoder().encode(value).length;
  const issue = (zh, en) => Object.assign(new Error(en), { zh });
  const tooLarge = () => issue("模板超过 256 KiB。", "Template exceeds 256 KiB.");
  function fields(value, keys) {
    if (!value || typeof value !== "object" || Array.isArray(value) || Object.keys(value).length !== keys.length || keys.some(key => !Object.hasOwn(value, key))) throw issue("模板缺少必填字段或含有额外字段。", "Unexpected or missing template fields.");
  }
  // Fast local feedback only. Send the original JSON to the server so its decoder
  // can also reject duplicate keys, which JSON.parse cannot detect.
  function validate(template) {
    fields(template, ["format", "version", "roles"]);
    if (template.format !== "botsteam.team" || template.version !== 1) throw issue("仅支持 botsteam.team 第 1 版。", "Expected botsteam.team version 1.");
    if (!Array.isArray(template.roles) || template.roles.length < 1 || template.roles.length > 32) throw issue("请选择 1 至 32 个角色。", "Select 1–32 roles.");
    const names = new Set();
    for (const role of template.roles) {
      fields(role, FIELDS);
      for (const key of FIELDS.filter(key => key !== "tool_capabilities")) if (typeof role[key] !== "string") throw issue(`字段 ${key} 必须为文本。`, `Field ${key} must be text.`);
      if (!role.name || bytes(role.name) > 128 || role.name.trim() !== role.name || /[\u0000-\u001f\u007f-\u009f]/u.test(role.name)) throw issue("显示名须为 1 至 128 个 UTF-8 字节，不能含控制字符或首尾空白。", "Display name must be 1–128 UTF-8 bytes, without controls or surrounding whitespace.");
      const name = role.name.toLowerCase();
      if (names.has(name)) throw issue(`显示名重复：${role.name}`, `Duplicate display name: ${role.name}`);
      names.add(name);
      if (role.role === "leader") throw issue("不能导入协调员职责。", "The Coordinator responsibility cannot be imported.");
      if (!/^[a-z][a-z0-9_-]{0,47}$/.test(role.role)) throw issue("协作职责标识无效。", "Invalid responsibility identifier.");
      if (!["principal", "senior", "mid", "junior"].includes(role.task_level)) throw issue("任务级别无效。", "Invalid task level.");
      if (bytes(role.avatar) > 256 || bytes(role.instructions) > 32768 || role.instructions.includes("\0")) throw issue("头像或角色指令过长，或含无效字符。", "Avatar or instructions are too long or invalid.");
      if (!Array.isArray(role.tool_capabilities) || role.tool_capabilities.some(cap => !CAPS.includes(cap)) || new Set(role.tool_capabilities).size !== role.tool_capabilities.length) throw issue("工具与协作能力必须为列表，不能含未知项或重复项。", "Capabilities must be a list without unknown or duplicate entries.");
    }
    if (bytes(JSON.stringify(template)) > MAX_BYTES) throw tooLarge();
    return template;
  }
  function exportTemplate(employees) {
    return validate({ format: "botsteam.team", version: 1, roles: employees.map(e => ({
      name: e.name, role: e.role === "leader" || e.id === "bot_leader" ? "architect" : e.role,
      task_level: e.task_level || "senior", avatar: e.avatar || "🤖", instructions: e.instructions || "",
      tool_capabilities: Array.isArray(e.tool_capabilities) ? [...e.tool_capabilities] : [...CAPS]
    })) });
  }
  function serverIssue(response, data) {
    const detail = data?.error || `HTTP ${response.status}`;
    if (/^local (Leader|Coordinator) configuration is unavailable$/i.test(detail)) return issue("本机协调员的配置不可用。", "Local Coordinator settings are unavailable.");
    if (detail === "duplicate or invalid JSON key") return issue("JSON 字段重复或无效。", "Duplicate or invalid JSON key.");
    if (detail === "template nesting too deep") return issue("模板的嵌套层数过多。", "Template nesting is too deep.");
    if (detail === "template exceeds 256 KiB") return tooLarge();
    if (detail.startsWith("team template name conflict: ")) {
      const name = detail.slice("team template name conflict: ".length).replace(/ \(entire batch rejected\)$/, "");
      return issue(`显示名冲突：${name}`, `Display name conflict: ${name}`);
    }
    return issue(`服务器拒绝了请求：${detail}`, `Server rejected the request: ${detail}`);
  }
  function node(tag, text, className) {
    const element = document.createElement(tag);
    if (text !== undefined) element.textContent = text;
    if (className) element.className = className;
    return element;
  }
  class TeamTemplates {
    constructor(roles) { this.roles = roles; this.o = roles.o; this.pending = null; this.blocked = false; this.labels = []; this.choices = []; }
    text(zh, en) { return this.roles.text(zh, en); }
    label(tag, zh, en, className) {
      const element = node(tag, this.text(zh, en), className);
      this.labels.push({element, zh, en}); return element;
    }
    notice(zh, en) { this.statusPair = [zh, en]; this.status.textContent = this.text(zh, en); }
    report(error, zh = "", en = "") {
      this.notice((error.zh || `操作失败：${error.message}`) + zh, error.message + en);
    }
    selectionName(employee) {
      const name = this.o.employeeName?.(employee) || employee.name;
      return name + (this.roles.isLeader(employee) ? this.text(" → 架构设计", " → Architecture design") : "");
    }
    localize() {
      for (const {element, zh, en} of this.labels) element.textContent = this.text(zh, en);
      this.file.setAttribute("aria-label", this.text("选择模板 JSON（最多 256 KiB）", "Choose template JSON (up to 256 KiB)"));
      for (const {employee, caption} of this.choices) caption.textContent = this.selectionName(employee);
      if (this.pending && this.defaults) this.renderPreview();
      if (this.statusPair) this.notice(...this.statusPair);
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
      this.panel.append(this.label("p", "仅导出已保存的原始名称和设置，不改变草稿。第 1 版模板不含派工说明；新成员默认沿用角色指令首段。角色指令可能包含个人信息或密钥，分享前请检查。协调员默认不选；若选中，其职责将以架构设计导出，不会创建第二个协调员。", "Exports stored names and settings only; drafts are untouched. Version 1 templates omit the delegation note; new members use the first paragraph of their instructions by default. Check instructions for personal information or secrets before sharing. The Coordinator is not selected by default; if included, its responsibility is exported as architecture design, not as a second Coordinator."));
      this.selection = node("div", undefined, "team-template-selection");
      this.download = this.button("导出所选 JSON", "Export selected JSON", () => this.exportSelected());
      this.file = node("input"); this.file.type = "file"; this.file.accept = ".json,application/json";
      this.file.addEventListener("change", () => this.previewFile());
      this.status = node("p"); this.status.setAttribute("role", "status"); this.status.setAttribute("aria-live", "polite");
      this.preview = node("div", undefined, "team-template-preview");
      this.approval = node("input"); this.approval.type = "checkbox";
      this.approval.addEventListener("change", () => this.sync());
      const approvalLabel = node("label", undefined, "team-template-approval");
      approvalLabel.append(this.approval, this.label("span", "我已检查各成员的职责、完整指令和工具能力，确认创建新成员（不含协调员）。", "I reviewed each member’s responsibility, full instructions and capabilities, and confirm creating new members (no Coordinator)."));
      this.confirm = this.button("确认导入", "Confirm import", () => this.importPending());
      this.refresh = this.button("刷新名单核实结果", "Refresh roster to verify", () => this.refreshRoster());
      this.panel.append(this.selection, this.download, node("hr"), this.label("p", "选择文件并完整预览后，勾选确认。同名（忽略大小写）会拒绝整批，不覆盖已有成员。新成员使用确认时本机协调员的模型、推理和压缩设置。导入不会运行、授权或安装任何内容；工具能力不等于项目权限。仅支持 BotsTeam 格式。", "Choose a file, review the preview, then confirm. Duplicate names (case-insensitive) reject the whole batch; existing members are never overwritten. New members use the local Coordinator’s model, reasoning and compaction settings at confirmation. Import does not run, grant or install anything. Tool capabilities are not project permissions. BotsTeam format only."), this.file, this.status, this.preview, approvalLabel, this.confirm, this.refresh);
      this.root.append(this.toggle, this.panel);
      document.getElementById("pane-bots").appendChild(this.root);
      this.localize(); this.sync();
    }
    sync() {
      this.confirm.disabled = this.roles.saving || this.blocked || !this.pending || !this.approval.checked;
      this.approval.disabled = this.roles.saving || this.blocked || !this.pending;
      this.file.disabled = this.roles.saving || this.blocked;
    }
    renderSelection() {
      this.selection.replaceChildren(); this.choices = [];
      for (const employee of this.o.employees()) {
        const label = node("label"), input = node("input"), caption = node("span", this.selectionName(employee));
        input.type = "checkbox"; input.checked = !this.roles.isLeader(employee);
        label.append(input, caption); this.selection.appendChild(label); this.choices.push({ input, employee, caption });
      }
    }
    exportSelected() {
      if (this.roles.saving) return;
      try {
        const template = exportTemplate(this.choices.filter(choice => choice.input.checked).map(choice => choice.employee));
        if (bytes(JSON.stringify(template, null, 2)) > MAX_BYTES) throw tooLarge();
        if (!window.confirm(this.text("角色指令可能含个人信息或密钥。确定导出？分享前请检查 JSON。", "Instructions may contain personal information or secrets. Export? Inspect the JSON before sharing."))) return;
        const query = new URLSearchParams();
        for (const choice of this.choices) if (choice.input.checked) query.append("employee_id", choice.employee.id);
        const link = node("a"); link.href = `/api/team-templates/export?${query}`; link.download = "botsteam-team-v1.json";
        document.body.appendChild(link); link.click(); link.remove();
        this.notice("已请求下载；请确认浏览器或系统保存结果。", "Download requested; check the browser or native save result.");
      } catch (error) { this.report(error); }
    }
    resetPreview() { this.pending = null; this.defaults = null; this.approval.checked = false; this.preview.replaceChildren(); this.sync(); }
    renderPreview() {
      const d = this.defaults, reasoning = window.BotsTeamModelCapabilities?.label(d.thinking_level, this.o.language() === "en") || d.thinking_level;
      const compact = d.auto_compact ? this.text("开", "On") : this.text("关", "Off");
      this.preview.replaceChildren(node("p", this.text(
        `本机协调员的设置（确认时重新读取）：${d.provider_id} / ${d.model_id} · 思考深度：${reasoning} · 自动压缩：${compact} · 阈值：${d.compact_threshold}%`,
        `Local Coordinator settings (read again at confirmation): ${d.provider_id} / ${d.model_id} · Thinking depth: ${reasoning} · Auto-compact: ${compact} · Threshold: ${d.compact_threshold}%`)));
      for (const role of JSON.parse(this.pending).roles) {
        const card = node("article"), duty = this.o.roleName?.(role.role) || role.role, level = this.roles.levelName?.(role.task_level) || role.task_level;
        const tools = role.tool_capabilities.map(key => this.roles.capName?.(key) || key).join(", ") || this.text("无", "None");
        card.append(node("h4", role.name), node("p", this.text(`协作职责：${duty} · 任务级别：${level} · 头像：${role.avatar}`, `Responsibility: ${duty} · Task level: ${level} · Avatar: ${role.avatar}`)), node("p", this.text(`工具与协作能力：${tools}`, `Tools & collaboration capabilities: ${tools}`)), node("pre", role.instructions || this.text("（无指令）", "(No instructions)")));
        this.preview.appendChild(card);
      }
    }
    async previewFile() {
      if (this.roles.saving || this.blocked) return;
      const file = this.file.files?.[0]; this.resetPreview(); if (!file) return;
      this.roles.setBusy(true); this.notice("正在验证预览…", "Validating preview…");
      try {
        if (file.size > MAX_BYTES) throw tooLarge();
        const buffer = await file.arrayBuffer();
        let raw, parsed;
        try { raw = new TextDecoder("utf-8", { fatal: true }).decode(buffer); parsed = JSON.parse(raw); }
        catch { throw issue("文件必须是有效的 UTF-8 JSON。", "File must contain valid UTF-8 JSON."); }
        validate(parsed);
        const response = await this.o.api("/api/team-templates/preview", { method: "POST", headers: { "Content-Type": "application/json" }, body: raw });
        const data = await response.json();
        if (!response.ok) throw serverIssue(response, data);
        validate(data.template);
        if (!data.defaults || typeof data.defaults.model_id !== "string") throw issue("预览响应无效。", "Invalid preview response.");
        this.defaults = data.defaults; this.pending = JSON.stringify(data.template); this.renderPreview();
        this.notice(`预览 ${data.template.roles.length} 个角色；尚未创建成员。请完整检查后确认。`, `Previewing ${data.template.roles.length} roles; no members created. Review everything before confirming.`);
      } catch (error) { this.resetPreview(); this.report(error); }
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
        if (!response.ok) { uncertain = response.status >= 500; throw serverIssue(response, data); }
        if (response.status !== 201 || !Array.isArray(data.created_ids) || data.created_ids.length !== expected || data.created_ids.some(id => typeof id !== "string" || !id.startsWith("bot_")) || new Set(data.created_ids).size !== expected) throw issue("导入响应无效。", "Invalid import response.");
        this.resetPreview();
        await this.reloadVerified();
        this.notice(`已创建 ${expected} 个新成员；未运行、授权或安装。编辑草稿保持不变。`, `Created ${expected} new members; nothing executed, granted or installed. Editor drafts are unchanged.`);
        this.renderSelection();
      } catch (error) {
        this.resetPreview(); this.blocked = uncertain;
        this.report(error, uncertain ? " · 响应或刷新结果不确定，请先刷新名单核实，切勿直接重复导入。" : " · 整批未导入，请修正后重新预览。", uncertain ? " · Response or refresh outcome is uncertain. Refresh and verify the roster before attempting another import." : " · Batch not imported. Correct it and preview again.");
      } finally { this.roles.setBusy(false); this.sync(); }
    }
    async reloadVerified() {
      // A successful reload replaces the array; do not unlock an uncertain write on a failed read.
      const previous = this.o.employees();
      await this.o.reloadEmployees();
      if (this.o.employees() === previous) throw issue("名单刷新未得到确认，请保持当前状态并再次刷新核实。", "Roster refresh was not confirmed; keep the current state and refresh again to verify.");
    }
    async refreshRoster() {
      if (this.roles.saving) return;
      this.roles.setBusy(true);
      try {
        await this.reloadVerified(); this.blocked = false; this.resetPreview(); this.renderSelection();
        this.notice("名单已刷新，请核实是否已经创建成员；如需再导入，请重新选择文件预览。", "Roster refreshed. Verify whether members were created; select the file again if another import is needed.");
      } catch (error) { this.report(error); }
      finally { this.roles.setBusy(false); this.sync(); }
    }
  }
  window.BotsTeamTemplates = { init(roles) { const instance = new TeamTemplates(roles); instance.init(); return instance; }, validate, exportTemplate, TeamTemplates };
})();
