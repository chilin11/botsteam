// A deleted/moved local project folder is a state, not an error: the chat keeps
// working while files, commands and previews wait for the folder to return, or the
// project is rebound to another folder in place (PATCH /api/projects/{id}/path).
(function () {
  "use strict";
  const revisions = new Map(); // project ID -> last binding revision this page has applied
  const knownRevision = id => revisions.get(id) || 0;
  const note = project => { if (project?.id && Number.isSafeInteger(project.binding_revision)) revisions.set(project.id, Math.max(knownRevision(project.id), project.binding_revision)); };
  // options: project(), directoryless(), english(), notice(text, error), refresh(missing),
  // and for rebinding: api(path, init), busy(), recheck(), reload(projectID?).
  function create(options) {
    let shown = "", flow = null, renderedBusy = false; // flow: {projectID, step, path, ...}
    const en = () => options.english(), t = (zh, eng) => en() ? eng : zh;
    const node = (tag, cls, text) => { const el = document.createElement(tag); if (cls) el.className = cls; if (text !== undefined) el.textContent = text; return el; };
    const button = (text, fn, title = "") => { const b = node("button", "text-btn workspace-notice-action", text); b.type = "button"; if (title) b.title = title; b.addEventListener("click", fn); return b; };
    const remote = project => !!window.BotsTeamWorkspace?.isRemote?.(project);
    const name = project => project?.name || project?.id || "";
    const missingText = project => {
      const path = window.BotsTeamWorkspace.root(project) || "";
      return t(`工作目录不存在：${path}（已删除或移动）。仍可继续对话，但文件、命令和预览暂不可用。`,
        `Working folder not found: ${path} (deleted or moved). You can keep chatting; files, commands and previews are unavailable until it is restored or relocated.`);
    };
    const ERRORS = {
      stale_binding: ["项目的目录已在别处更新，已重新读取。请重新选择后再确认。", "The project's folder was updated elsewhere and has been reloaded. Choose again and confirm."],
      project_busy: ["项目有任务、命令或文件写入正在进行，结束后再重新定位。项目未改变。", "Tasks, commands or file writes are still running in this project. Relocate after they finish. Nothing changed."],
      invalid_path: ["所选路径不可用：不存在、不是文件夹，或仍是缺失的原路径。项目未改变。", "That path can't be used: it doesn't exist, isn't a folder, or is still the missing path. Nothing changed."],
      inaccessible: ["无法访问所选文件夹（没有权限或无法列出内容）。项目未改变。", "The selected folder isn't accessible (no permission or can't be listed). Nothing changed."],
      relink_unavailable: ["此版本暂不支持重新定位项目目录。", "Relocating a project folder isn't available in this version."],
    };
    // The banner is the existing workspace notice; actions are appended in place (no dialog).
    function paint(message, controls = [], error = false) {
      options.notice(message, error);
      const host = typeof document === "undefined" ? null : document.getElementById("workspace-notice-text");
      if (host && controls.length) { const bar = node("span", "workspace-notice-actions"); bar.append(...controls); host.appendChild(bar); }
    }
    function render() {
      const project = options.project();
      if (!project) return;
      if (typeof document === "undefined") { options.notice(missingText(project)); return; } // headless: text only
      const busy = renderedBusy = !!options.busy?.();
      if (!flow || flow.projectID !== project.id) {
        const relocate = button(t("重新定位文件夹…", "Relocate folder…"), () => choose()), recheck = button(t("重新检测", "Check again"), () => options.recheck?.());
        if (busy) { relocate.disabled = true; relocate.title = t("任务运行中，结束后再重新定位", "A task is running; relocate after it finishes"); }
        paint(missingText(project), options.api ? [relocate, recheck] : [recheck]);
        return;
      }
      if (flow.step === "input") {
        const input = node("input", "grok-input workspace-relink-path"); input.type = "text"; input.spellcheck = false; input.autocomplete = "off";
        input.value = flow.path || ""; input.placeholder = remote(project) ? t("远程主机上的文件夹路径", "Folder path on the remote host") : t("文件夹的完整路径", "Full folder path");
        input.setAttribute("aria-label", input.placeholder);
        const next = button(t("下一步", "Next"), () => { const path = input.value.trim(); if (path) { flow = { ...flow, step: "confirm", path }; render(); } });
        input.addEventListener("keydown", event => { if (event.key === "Enter" && !event.isComposing) { event.preventDefault(); next.click(); } });
        paint(t("输入新的工作目录：", "Enter the new working folder:"), [input, next, button(t("取消", "Cancel"), cancel)]);
        input.focus?.();
        return;
      }
      if (flow.step === "confirm") {
        const confirm = button(t("确认关联", "Link folder"), () => submit());
        if (busy) { confirm.disabled = true; confirm.title = t("任务运行中，结束后再重新定位", "A task is running; relocate after it finishes"); }
        paint(t(`把项目「${name(project)}」的工作目录改为 ${flow.path}？历史对话保留，之后的文件、命令和预览都使用新目录。`,
          `Change project “${name(project)}” to use ${flow.path}? Chat history is kept; later files, commands and previews use the new folder.`), [confirm, button(t("取消", "Cancel"), cancel)]);
        return;
      }
      if (flow.step === "checking") {
        paint(t("正在检查…", "Checking…"));
        if (typeof document !== "undefined") document.getElementById("workspace-notice")?.setAttribute("aria-busy", "true");
        return;
      }
      // Failed: the project is unchanged; nothing is retried automatically.
      const again = button(t("重新选择", "Choose again"), () => choose());
      if (flow.code === "path_in_use") {
        const target = flow.target || {}, label = target.name || target.id || "";
        const controls = target.id ? [button(t(`切换到「${label}」`, `Switch to “${label}”`), () => { const id = target.id; flow = null; options.reload?.(id); })] : [];
        paint(t(`该文件夹已是项目「${label}」的工作目录。可切换到「${label}」，或选择其他文件夹。本项目未改变。`, `That folder is already the working folder of project “${label}”. Switch to it or choose another folder. This project is unchanged.`), [...controls, again], true);
        return;
      }
      const text = ERRORS[flow.code] || [`重新定位失败：${flow.message}。项目未改变。`, `Relocation failed: ${flow.message}. Nothing changed.`];
      paint(text[en() ? 1 : 0], flow.code === "project_busy" ? [button(t("重试", "Retry"), () => submit()), again] : [again, button(t("取消", "Cancel"), cancel)], true);
    }
    function cancel() { flow = null; render(); }
    async function choose() {
      const project = options.project();
      if (!project) return;
      if (options.busy?.()) { render(); return; } // shows the disabled button and its reason
      const picker = window.webkit?.messageHandlers?.chooseProjectDirectory;
      // SSH projects and browsers without the desktop picker type a path in place.
      if (remote(project) || !picker?.postMessage) { flow = { projectID: project.id, step: "input", path: "" }; render(); return; }
      try {
        const result = await picker.postMessage({ language: en() ? "en" : "zh" });
        if (!result || result.cancelled || typeof result.path !== "string" || !result.path) return; // cancelled: nothing changes
        if (options.project()?.id !== project.id) return;
        flow = { projectID: project.id, step: "confirm", path: result.path }; render();
      } catch (error) { flow = { projectID: project.id, step: "failed", code: "", message: error?.message || String(error) }; render(); }
    }
    async function submit() {
      const project = options.project();
      if (!project || !flow || flow.projectID !== project.id || flow.step === "checking") return;
      const path = flow.path, expected = Number.isSafeInteger(project.binding_revision) ? project.binding_revision : knownRevision(project.id);
      flow = { ...flow, step: "checking" }; render();
      let response, data = {};
      try {
        response = await options.api(`/api/projects/${encodeURIComponent(project.id)}/path`, { method: "PATCH", body: { path, expected_binding_revision: expected } });
        data = await response.json().catch(() => ({}));
      } catch (error) { data = { error: error?.message || String(error) }; }
      if (typeof document !== "undefined") document.getElementById("workspace-notice")?.removeAttribute("aria-busy");
      if (options.project()?.id !== project.id) { flow = null; return; }
      if (response?.ok && data?.project?.id === project.id) {
        flow = null; shown = "";
        note({ id: project.id, binding_revision: data.binding_revision });
        const root = window.BotsTeamWorkspace.root(data.project) || path;
        await options.reload?.(project.id);
        options.notice(t(`已重新定位到 ${root}`, `Relocated to ${root}`));
        return;
      }
      flow = { projectID: project.id, step: "failed", path, code: data?.code || "", message: data?.error || (response ? `HTTP ${response.status}` : t("网络错误", "network error")),
        target: data?.code === "path_in_use" ? { id: data.target_project_id || "", name: data.target_project_name || "" } : null };
      if (flow.code === "stale_binding") await options.reload?.(project.id);
      render();
    }
    function sync() {
      const project = options.project();
      note(project);
      if (project?.root_missing && !options.directoryless()) { shown = project.id; render(); }
      else if (shown) { shown = ""; flow = null; options.notice(""); }
    }
    // Applies one /api/files answer to the current project. Returns true when the
    // server reported the folder missing; other failures never change the state.
    function files(ok, status, data) {
      const project = options.project();
      const missing = status === 409 && data?.code === "workspace_missing";
      // Still missing: a finished/started task re-enables/disables the actions in place.
      if (missing && project?.root_missing && shown === project.id && (!flow || flow.step === "confirm") && !!options.busy?.() !== renderedBusy) render();
      if (!project || (!ok && !missing) || missing === !!project.root_missing) return missing;
      project.root_missing = missing;
      sync();
      if (!missing) options.notice(t("工作目录已恢复", "Working folder is back"));
      options.refresh(missing);
      return missing;
    }
    // A committed rebind elsewhere (another window, LAN client) refreshes in place.
    window.addEventListener?.("botsteam-project-path-changed", event => {
      const detail = event.detail || {}, project = options.project();
      if (!project || !Number.isSafeInteger(detail.binding_revision)) return;
      const absorbed = detail.absorbed_project_id && detail.absorbed_project_id === project.id;
      if (detail.project_id !== project.id && !absorbed) return;
      if (!absorbed && detail.binding_revision <= knownRevision(project.id)) return;
      note({ id: detail.project_id, binding_revision: detail.binding_revision });
      flow = null;
      options.reload?.(detail.project_id);
    });
    // Returning to the window re-checks a missing folder the user may have put back.
    window.addEventListener?.("focus", () => { if (shown && !flow) options.recheck?.(); });
    const emptyText = () => en() ? "Working folder not found" : "工作目录不存在";
    return { sync, files, emptyText, relocate: choose };
  }
  window.BotsTeamWorkspaceMissing = Object.freeze({ create, knownRevision });
})();
