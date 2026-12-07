// Desktop-local artifacts stay on this computer; browsers save a copy instead.
(function () {
  "use strict";
  function mode(project) {
    if (window.BotsTeamWorkspace.isRemote(project)) return "ssh";
    return window.webkit?.messageHandlers?.fileAction?.postMessage ? "reveal" : "device";
  }
  const manager = english => { const platform = document.documentElement?.dataset?.desktopPlatform; return platform === "darwin" ? "Finder" : platform === "win32" ? (english ? "File Explorer" : "资源管理器") : (english ? "folder" : "文件夹"); };
  async function reveal(owner, path) {
    const project = owner.options.project(), bridge = window.webkit?.messageHandlers?.fileAction;
    if (!path || !project?.id || window.BotsTeamWorkspace.isRemote(project) || !bridge?.postMessage) return {error:owner.text("无法显示本地文件。", "Cannot reveal this local file.")};
    const context = JSON.stringify(owner.options.browserContext?.() || {});
    const current = () => project.id === owner.options.project()?.id && context === JSON.stringify(owner.options.browserContext?.() || {});
    try {
      await bridge.postMessage({project_id:project.id, path, action:"reveal", remote:false});
      if (!current()) return;
      owner.options.notice(owner.text(`已在 ${manager(false)} 中显示：${path}`, `Shown in ${manager(true)}: ${path}`));
      return {status:"revealed"};
    } catch (error) {
      if (!current()) return;
      const message = owner.fileActionError(error); owner.options.notice(message, true);
      return {error:message};
    }
  }
  window.BotsTeamFileActions = Object.freeze({mode, manager, reveal});
})();
