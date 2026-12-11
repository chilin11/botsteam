// A download notice belongs to one request and must never overwrite a newer notice.
window.BotsTeamDownloadStatus = {
  create({ notice, isCurrent, scope, english, desktop }) {
    let active = null;
    const current = entry => {
      if (active !== entry || !isCurrent(entry.notice)) return false;
      if (scope() !== entry.scope) { notice(""); active = null; return false; }
      return true;
    };
    const later = (entry, fn, delay) => setTimeout(() => { if (current(entry)) fn(); }, delay);
    const dismissLater = entry => later(entry, () => { entry.notice = notice(""); }, 5000);
    window.addEventListener("botsteam-download-state", event => {
      const entry = active, detail = event.detail;
      // Untracked app downloads (images, attachments, templates) finishing while the
      // window is in front: a generic in-app result instead of a system notification.
      if (detail?.id === "" && (!entry || entry.finished) && ["completed", "interrupted"].includes(detail.state)) {
        const generic = active = { id: "", name: "", scope: scope(), notice: 0, finished: true };
        generic.notice = detail.state === "completed" ? notice(english() ? "Download complete." : "下载完成。")
          : notice(english() ? "Download failed. The file may have changed or the connection dropped." : "下载失败：文件可能已变化或连接中断。", true);
        if (detail.state === "completed") dismissLater(generic); else active = null;
        return;
      }
      if (!entry || entry.finished || !detail || detail.id !== entry.id || !["completed", "cancelled", "interrupted"].includes(detail.state)) return;
      if (!current(entry)) { active = null; return; }
      entry.finished = true;
      if (detail.state === "cancelled") { notice(""); active = null; return; }
      if (detail.state === "interrupted") {
        entry.notice = notice(english() ? `Download failed: ${entry.name}. Check the connection and try again.` : `下载失败：${entry.name}。请检查连接后重试。`, true);
        active = null; return;
      }
      entry.notice = notice(english() ? `Download complete: ${entry.name}.` : `下载完成：${entry.name}。`);
      dismissLater(entry);
    });
    return {
      start(name) {
        const bytes = new Uint8Array(16);
        const tracked = desktop() && !!window.crypto?.getRandomValues;
        const id = tracked ? Array.from(window.crypto.getRandomValues(bytes), b => b.toString(16).padStart(2, "0")).join("") : "";
        const entry = active = { id, name, scope: scope(), notice: 0 };
        entry.notice = notice(tracked ? (english() ? `Downloading ${name}…` : `正在下载 ${name}…`) : (english() ? `Download requested for ${name}. Check your browser downloads.` : `已请求下载 ${name}，请查看浏览器下载列表。`));
        if (tracked) later(entry, () => {
          if (entry.finished) return;
          entry.notice = notice(english() ? `Download requested for ${name}. Check your downloads.` : `已请求下载 ${name}，请查看下载列表。`);
          dismissLater(entry);
        }, 30000);
        else dismissLater(entry);
        return id;
      },
    };
  },
};
