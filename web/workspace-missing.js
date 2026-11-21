// A deleted/moved local project folder is a state, not an error: the chat keeps
// working while files, commands and previews wait for the folder to return.
(function () {
  "use strict";
  // options: project(), directoryless(), english(), notice(text), refresh(missing)
  function create(options) {
    let shown = "";
    const text = project => {
      const path = window.BotsTeamWorkspace.root(project) || "";
      return options.english()
        ? `Working folder not found: ${path} (deleted or moved). You can keep chatting; files, commands and previews are unavailable until you restore it or choose another folder below.`
        : `工作目录不存在：${path}（已删除或移动）。仍可继续对话，但文件、命令和预览不可用；恢复该文件夹或在下方选择其他目录即可。`;
    };
    function sync() {
      const project = options.project();
      if (project?.root_missing && !options.directoryless()) { shown = project.id; options.notice(text(project)); }
      else if (shown) { shown = ""; options.notice(""); }
    }
    // Applies one /api/files answer to the current project. Returns true when the
    // server reported the folder missing; other failures never change the state.
    function files(ok, status, data) {
      const project = options.project();
      const missing = status === 409 && data?.code === "workspace_missing";
      if (!project || (!ok && !missing) || missing === !!project.root_missing) return missing;
      project.root_missing = missing;
      sync();
      options.refresh(missing);
      return missing;
    }
    const emptyText = () => options.english() ? "Working folder not found" : "工作目录不存在";
    return { sync, files, emptyText };
  }
  window.BotsTeamWorkspaceMissing = Object.freeze({ create });
})();
