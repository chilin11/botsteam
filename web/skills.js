// Settings → Skills: scoped skill management mixed into the Settings controller.
// Scope: project_id "" = every project, employee_id "" = every Bot ("*" in the
// owner select; an empty select value still means "choose a Bot").
(function () {
  "use strict";
  const node = (tag, className, text) => {
    const el = document.createElement(tag);
    el.className = className || "";
    if (text !== undefined) el.textContent = text;
    return el;
  };
  const builtinDescriptions = {
    builtin_imagegen: ["使用默认图像生成配置创建图片，并在对话中查看与下载。实际生成可能产生服务商费用。", "Create images using the default image generation configuration, then view and download them in the conversation. Actual generation may incur provider charges."],
    builtin_computer_use: ["仅限 macOS。截屏观察并操作 macOS 应用：点击、拖拽、滚动、输入、按键和打开应用。在其他系统上启用它不会提供桌面工具。", "macOS only. Observe and operate macOS apps with screenshots: click, drag, scroll, type, press keys and open apps. Enabling it on other systems provides no desktop tools."],
    builtin_browser_use: ["会话隔离的后台 Chromium：导航、无障碍快照、点击与填写、网页截图、JavaScript 与控制台。", "Session-isolated background Chromium: navigate, accessibility snapshots, click and fill, page screenshots, JavaScript and console."]
  };

  // Agent Skills SKILL.md: YAML frontmatter (name, description) + Markdown body.
  // Lenient like other clients: quoted values, folded/literal blocks, no frontmatter.
  function parseSkillMarkdown(text) {
    const source = String(text || "").replace(/^\uFEFF/, "").replace(/\r\n?/g, "\n");
    const match = /^---\n([\s\S]*?)\n---[ \t]*(?:\n|$)([\s\S]*)$/.exec(source);
    if (!match) return { name: "", description: "", body: source.trim() };
    const fields = {}, lines = match[1].split("\n");
    for (let i = 0; i < lines.length; i++) {
      const pair = /^([A-Za-z][\w-]*):[ \t]*(.*)$/.exec(lines[i]);
      if (!pair) continue;
      let value = pair[2].trim();
      if (/^[>|][+-]?$/.test(value)) {
        const parts = [];
        while (i + 1 < lines.length && (/^\s+\S/.test(lines[i + 1]) || lines[i + 1].trim() === "")) parts.push(lines[++i].trim());
        value = parts.join(value[0] === ">" ? " " : "\n").trim();
      } else if (/^"(?:[^"\\]|\\.)*"$/.test(value)) {
        try { value = JSON.parse(value); } catch { value = value.slice(1, -1); }
      } else if (/^'.*'$/.test(value)) value = value.slice(1, -1).replace(/''/g, "'");
      fields[pair[1].toLowerCase()] = value;
    }
    return { name: String(fields.name || "").trim(), description: String(fields.description || "").replace(/\s*\n\s*/g, " ").trim(), body: match[2].trim() };
  }
  function formatSkillMarkdown(skill) {
    return `---\nname: ${skill.name}\ndescription: ${JSON.stringify(skill.description || "")}\n---\n\n${String(skill.body || "").trim()}\n`;
  }

  const methods = {
    syncSkillProject() {
      const id = this.options.project?.()?.id || "";
      if (id !== this.skillProjectId) { this.skillProjectId = id; this.skillProjectEpoch++; this.resetSkillEditor(); }
      return id;
    },
    async skillJSON(url, options) {
      const res = await this.options.api(url, options);
      let data;
      try { data = await res.json(); }
      catch { throw new Error(res.ok ? `Invalid JSON response (HTTP ${res.status}).` : `HTTP ${res.status}: ${this.text("请求失败，请重试。", "Request failed. Please retry.")}`); }
      if (!res.ok) throw new Error(`HTTP ${res.status}${typeof data?.error === "string" ? `: ${data.error}` : ""}`);
      return data;
    },
    skillDraft() {
      return {
        employee_id: this.el("skill-employee-select")?.value || "",
        project_scope: this.el("skill-project-scope")?.value === "global" ? "global" : "project",
        name: this.el("skill-name-input").value,
        description: this.el("skill-desc-input").value,
        body: this.el("skill-body-input").value
      };
    },
    // New skill (not editing): clears the edit target, keeps the typed draft.
    resetSkillEditor() {
      this.skillEditing = null;
      const title = this.el("skill-editor-title");
      if (title) title.textContent = this.text("新建技能", "New skill");
    },
    async skillDetail(skill, projectID) {
      const detail = await this.skillJSON(`/api/skills/${encodeURIComponent(skill.id)}?project_id=${encodeURIComponent(projectID)}&employee_id=${encodeURIComponent(skill.employee_id || "")}`);
      if (!detail || typeof detail !== "object" || Array.isArray(detail) || detail.id !== skill.id || typeof detail.body !== "string") throw new Error(this.text("技能正文响应无效，请重试。", "Invalid skill detail response. Please retry."));
      return detail;
    },
    async saveSkill() {
      if (this.skillSaving) return;
      const id = this.syncSkillProject(), feedback = this.el("skill-save-feedback");
      if (!id) { if (feedback) feedback.textContent = this.text("请先选择项目。", "Select a project first."); return; }
      const draft = this.skillDraft(), name = draft.name.trim(), description = draft.description.trim(), text = draft.body.trim(), owner = draft.employee_id.trim();
      if (!owner || !name || !description || !text) { if (feedback) feedback.textContent = this.text("请选择成员并填写技能名称、说明和正文。", "Select a Bot and enter a name, description and instructions."); return; }
      const payload = { project_id: draft.project_scope === "global" ? "" : id, employee_id: owner === "*" ? "" : owner, name, description, body: text };
      const editing = this.skillEditing;
      const projectEpoch = this.skillProjectEpoch, draftEpoch = this.skillDraftEpoch;
      const drawer = this.el("skill-editor-drawer"), wasOpen = drawer?.open;
      const button = this.el("skill-editor-form")?.querySelector?.('button[type="submit"]');
      const pending = this.text("正在保存技能…", "Saving skill…");
      const current = () => id === this.options.project?.()?.id && projectEpoch === this.skillProjectEpoch && editing === this.skillEditing
        && draftEpoch === this.skillDraftEpoch && JSON.stringify(draft) === JSON.stringify(this.skillDraft())
        && drawer?.open === wasOpen && (!feedback || feedback.textContent === pending);
      this.skillSaving = true;
      if (button) button.disabled = true;
      if (feedback) feedback.textContent = pending;
      try {
        const request = editing
          ? { method: "PUT", body: { ...payload, active: editing.active, expected_revision: editing.revision } }
          : { method: "POST", body: payload };
        const skill = await this.skillJSON(editing ? `/api/skills/${encodeURIComponent(editing.id)}` : "/api/skills", request);
        if (!skill || typeof skill.id !== "string" || !skill.id || skill.name !== name || typeof skill.body !== "string") throw new Error(this.text("技能保存响应无效，请刷新列表确认。", "Invalid skill response. Refresh the list to confirm."));
        if (!current()) return;
        for (const field of ["skill-name-input", "skill-desc-input", "skill-body-input"]) this.el(field).value = "";
        this.resetSkillEditor();
        if (feedback) feedback.textContent = this.text("技能已保存。", "Skill saved.");
        if (drawer) drawer.open = false;
        this.loadSkills();
      } catch (error) {
        if (current() && feedback) feedback.textContent = error.message;
      } finally {
        this.skillSaving = false;
        if (button) button.disabled = false;
      }
    },
    // Fills the editor from a skill (edit) or an imported SKILL.md (new).
    fillSkillEditor(skill, editing) {
      this.el("skill-name-input").value = skill.name || "";
      this.el("skill-desc-input").value = skill.description || "";
      this.el("skill-body-input").value = skill.body || "";
      if (editing) {
        const scope = this.el("skill-project-scope"), owner = this.el("skill-employee-select");
        if (scope) scope.value = skill.project_id ? "project" : "global";
        if (owner) owner.value = skill.employee_id || "*";
        this.skillEditing = { id: skill.id, revision: skill.revision, active: skill.active !== false };
        const title = this.el("skill-editor-title");
        if (title) title.textContent = this.text(`编辑技能 · ${skill.name}`, `Edit skill · ${skill.name}`);
      } else this.resetSkillEditor();
      this.skillDraftEpoch++;
      const drawer = this.el("skill-editor-drawer");
      if (drawer) drawer.open = true;
    },
    async importSkillFile(file) {
      const feedback = this.el("skill-save-feedback");
      if (!file) return;
      try {
        if (file.size > 256 * 1024) throw new Error(this.text("文件过大（上限 256 KB）。", "File too large (256 KB max)."));
        const parsed = parseSkillMarkdown(await file.text());
        if (!parsed.body) throw new Error(this.text("没有找到技能正文。", "No skill instructions found."));
        this.fillSkillEditor(parsed, false);
        if (feedback) feedback.textContent = this.text("已从 SKILL.md 读取，确认范围后保存。脚本和附件不会导入。", "Read from SKILL.md. Choose the scope, then save. Scripts and attachments are not imported.");
      } catch (error) { if (feedback) feedback.textContent = error.message; }
    },
    async skillAction(kind, skill, projectID, current) {
      const feedback = this.el("skill-save-feedback");
      try {
        if (kind === "delete") {
          if (!confirm(this.text(`删除技能「${skill.name}」及其修订历史？`, `Delete skill “${skill.name}” and its revision history?`))) return;
          await this.skillJSON(`/api/skills/${encodeURIComponent(skill.id)}?expected_revision=${encodeURIComponent(skill.revision)}`, { method: "DELETE" });
          if (current()) this.loadSkills();
          return;
        }
        const detail = skill.builtin && typeof skill.body === "string" ? skill : await this.skillDetail(skill, projectID);
        if (!current()) return;
        if (kind === "edit") return this.fillSkillEditor(detail, true);
        if (kind === "copy") {
          await navigator.clipboard.writeText(formatSkillMarkdown(detail));
          if (feedback) feedback.textContent = this.text(`已复制 ${skill.name} 的 SKILL.md。`, `Copied ${skill.name} as SKILL.md.`);
          return;
        }
        const body = { project_id: detail.project_id || "", employee_id: detail.employee_id || "", name: detail.name, description: detail.description, body: detail.body, active: detail.active === false, expected_revision: detail.revision };
        await this.skillJSON(`/api/skills/${encodeURIComponent(skill.id)}`, { method: "PUT", body });
        if (current()) this.loadSkills();
      } catch (error) { if (current() && feedback) feedback.textContent = error.message; }
    },
    skillScopeLabel(skill, member) {
      const project = skill.project_id ? this.text("本项目", "This project") : this.text("所有项目", "All projects");
      const owner = skill.employee_id ? ((member && (this.options.employeeName?.(member) || member.name)) || skill.employee_id) : this.text("全体成员", "All Bots");
      return `${project} · ${owner} · r${skill.revision}${skill.active === false ? ` · ${this.text("已停用", "Disabled")}` : ""}`;
    },
    async loadSkills() {
      const previousProject = this.skillProjectId, id = this.syncSkillProject();
      const epoch = ++this.skillsEpoch, view = this.el("settings-skills-list");
      const current = () => epoch === this.skillsEpoch && id === this.options.project?.()?.id;
      if (!view) return;
      if (previousProject !== id) view.replaceChildren();
      const empSelect = this.el("skill-employee-select"), employees = this.options.employees?.() || [];
      if (empSelect) {
        const selected = empSelect.value, initialized = empSelect.children.length > 0;
        empSelect.replaceChildren();
        const all = document.createElement("option");
        all.value = "*"; all.textContent = this.text("全体成员", "All Bots");
        empSelect.appendChild(all);
        employees.forEach(emp => {
          const opt = document.createElement("option");
          opt.value = emp.id;
          opt.textContent = this.options.employeeName?.(emp) || emp.name;
          empSelect.appendChild(opt);
        });
        // A removed owner must require an explicit choice, not silently become another scope.
        empSelect.value = selected === "*" || employees.some(emp => emp.id === selected) ? selected : initialized ? "" : "*";
      }
      if (!id) {
        view.textContent = this.text("先选择项目", "Select a project first");
        return;
      }
      try {
        const skills = await this.skillJSON(`/api/skills?project_id=${encodeURIComponent(id)}`);
        if (!current()) return;
        if (!Array.isArray(skills)) throw new Error(this.text("技能列表响应无效。", "Invalid skills list response."));
        view.replaceChildren();
        if (!skills.length) {
          view.textContent = this.text("暂无技能。可新建、导入 SKILL.md，或由成员按需保存。", "No skills yet. Create one, import a SKILL.md, or let Bots save them as they work.");
          return;
        }
        for (const skill of skills) {
          if (!skill || typeof skill.id !== "string" || !skill.id || typeof skill.name !== "string" || !skill.name) continue;
          const member = employees.find(item => item.id === skill.employee_id);
          const card = node("article", "skill-card" + (skill.active === false ? " is-disabled" : ""));
          const top = node("div", "skill-card-top");
          const title = node("strong", "skill-card-title", skill.name);
          const meta = node("span", "skill-card-meta", skill.builtin ? this.text("全体成员 · 按需加载", "All members · loaded on demand") : this.skillScopeLabel(skill, member));
          if (skill.builtin) { card.className += " is-builtin"; title.appendChild(node("span", "skill-builtin-badge", this.text("内置", "Built-in"))); }
          top.append(title, meta);
          const localized = skill.builtin && (builtinDescriptions[skill.id] || (skill.name === "imagegen" ? builtinDescriptions.builtin_imagegen : null));
          const desc = node("p", "skill-card-desc", localized ? this.text(...localized) : skill.description);
          card.append(top, desc);
          const preview = node("pre", "skill-card-body-preview");
          preview.hidden = true;
          let loaded = !!skill.builtin && typeof skill.body === "string", loading = false;
          if (loaded) preview.textContent = skill.body;
          const toggle = node("button", "text-btn", this.text("展开指令正文 ↓", "View instructions ↓"));
          toggle.type = "button";
          toggle.addEventListener("click", async () => {
            if (loading || !current()) return;
            if (!loaded) {
              loading = true;
              toggle.disabled = true;
              try {
                const detail = await this.skillDetail(skill, id);
                if (!current()) return;
                preview.textContent = detail.body;
                preview.hidden = true;
                loaded = true;
              } catch (error) {
                if (current()) {
                  preview.textContent = error.message;
                  preview.hidden = false;
                  toggle.textContent = this.text("重试加载正文 ↓", "Retry instructions ↓");
                }
                return;
              } finally { loading = false; toggle.disabled = false; }
            }
            preview.hidden = !preview.hidden;
            toggle.textContent = preview.hidden ? this.text("展开指令正文 ↓", "View instructions ↓") : this.text("收起指令正文 ↑", "Collapse instructions ↑");
          });
          const actions = node("div", "skill-card-actions");
          const kinds = skill.builtin ? [["copy", this.text("复制 SKILL.md", "Copy SKILL.md")]]
            : [["edit", this.text("编辑", "Edit")], ["active", skill.active === false ? this.text("启用", "Enable") : this.text("停用", "Disable")], ["copy", this.text("复制 SKILL.md", "Copy SKILL.md")], ["delete", this.text("删除", "Delete")]];
          for (const [kind, label] of kinds) {
            const action = node("button", "text-btn" + (kind === "delete" ? " is-danger" : ""), label);
            action.type = "button";
            action.addEventListener("click", () => this.skillAction(kind, skill, id, current));
            actions.appendChild(action);
          }
          card.append(toggle, preview, actions);
          view.appendChild(card);
        }
      } catch (error) {
        if (current()) view.textContent = error.message;
      }
    },
    bindSkillEditor() {
      const form = this.el("skill-editor-form");
      form?.addEventListener("submit", event => { event.preventDefault(); return this.saveSkill(); });
      for (const event of ["input", "change"]) form?.addEventListener(event, () => { this.skillDraftEpoch++; });
      this.el("btn-add-project-skill")?.addEventListener("click", () => this.resetSkillEditor());
      this.el("btn-cancel-skill")?.addEventListener("click", () => this.resetSkillEditor());
      const file = this.el("skill-import-file");
      this.el("btn-import-skill")?.addEventListener("click", () => file?.click());
      file?.addEventListener("change", () => { const picked = file.files?.[0]; file.value = ""; return this.importSkillFile(picked); });
    }
  };
  window.BotsTeamSkills = Object.freeze({ methods, parseSkillMarkdown, formatSkillMarkdown });
})();
