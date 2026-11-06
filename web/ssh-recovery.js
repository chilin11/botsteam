// One-click SSH recovery for remote projects. Go decides everything: this only
// asks it to reconnect with what it already has (pinned host key, app key or a
// saved password) and routes any human decision to the existing Settings
// dialogs. Nothing here approves a host key, an install or stores a secret.
(function () {
  "use strict";
  const OFFLINE = /^\s*(?:SSH not connected\b|\[WIP\] The remote connection was lost\b)/;

  async function reconnect(projectID, options) {
    const response = await options.api("/api/ssh/reconnect", { method: "POST", body: { project_id: projectID } });
    let data = null;
    try { data = await response.json(); } catch { data = null; }
    if (response.ok && data?.status === "ready") return { status: "ready" };
    return { status: data?.status || "offline", error: data?.error || `HTTP ${response.status}`, profileID: data?.profile_id || "", connectionID: data?.connection_id || "", stage: data?.stage || "" };
  }

  // create(options) wires the outcome to the app:
  //   options.api, english(), projectID(), notice(text, isError),
  //   openSettings(tab), remote() -> BotsTeamRemote instance, onReady().
  function create(options) {
    const text = (zh, en) => options.english() ? en : zh;
    const outcomes = {
      ready() {
        options.notice(text("SSH 已重新连接。点任务上的「继续」接着做；新发的消息会直接在远端执行。", "SSH reconnected. Press Continue on the task to resume; new messages run on the remote host."));
        options.onReady?.();
      },
      credential(profileID, error) {
        options.notice(text("需要重新输入 SSH 密码（保存的密码已删除或失效）。", "Enter the SSH password again (the saved one was removed or rejected)."), true);
        options.openSettings("remote-ssh");
        if (profileID) options.remote()?.reconnectProfile(profileID);
        else if (error) options.notice(error, true);
      },
      decision(connectionID) {
        // Host key or helper changed: show it to the user, never approve it here.
        options.notice(text("主机指纹或远端 helper 需要你确认，已打开 SSH 设置。", "The host key or remote helper needs your confirmation; SSH settings are open."), true);
        options.openSettings("remote-ssh");
        if (connectionID) options.remote()?.manageConnection({ id: connectionID });
      },
      failed(error) {
        options.notice(text("SSH 仍无法连接：", "SSH still cannot connect: ") + (error || ""), true);
      },
    };
    return {
      button(className) {
        const button = document.createElement("button");
        button.type = "button";
        button.className = className || "task-message-button ssh-reconnect-button";
        const label = () => text("重新连接 SSH", "Reconnect SSH");
        button.textContent = label();
        button.addEventListener("click", async event => {
          event.stopPropagation();
          const projectID = options.projectID();
          if (button.disabled || !projectID) return;
          button.disabled = true; button.setAttribute("aria-busy", "true");
          button.textContent = text("正在重新连接…", "Reconnecting…");
          try {
            const result = await reconnect(projectID, options);
            if (result.status === "ready") outcomes.ready();
            else if (result.status === "needs_credential") outcomes.credential(result.profileID, result.error);
            else if (result.status === "needs_decision") outcomes.decision(result.connectionID, result.stage);
            else outcomes.failed(result.error);
          } catch (error) {
            outcomes.failed(error.message);
          } finally {
            button.disabled = false; button.removeAttribute("aria-busy"); button.textContent = label();
          }
        });
        return button;
      },
      // sendError(message, container) adds the matching recovery action after a
      // failed send: reconnect when the host is offline, otherwise open the SSH
      // execution recovery settings (quarantine / cleanup review).
      sendError(message, container) {
        if (!container) return;
        if (/remote connection offline|SSH not connected/i.test(message || "")) { container.appendChild(this.button("text-btn")); return; }
        if (!/quarantin|remote cleanup|SSH connection/i.test(message || "")) return;
        const recover = document.createElement("button");
        recover.type = "button"; recover.className = "text-btn";
        recover.textContent = text("检查 SSH 与执行恢复…", "Check SSH & execution recovery…");
        recover.addEventListener("click", () => options.openSettings("remote-ssh"));
        container.appendChild(recover);
      },
      // row(onContinue) is the always-visible strip under an offline task card:
      // [Reconnect SSH] [Continue]. Hidden until update(visible) says otherwise.
      row(onContinue) {
        const el = document.createElement("div");
        el.className = "ssh-recovery-row"; el.hidden = true;
        const cont = document.createElement("button");
        cont.type = "button"; cont.className = "task-message-button continue-task-button";
        cont.addEventListener("click", event => { event.stopPropagation(); onContinue(); });
        const reconnectButton = this.button();
        el.append(reconnectButton, cont);
        return {
          el,
          update(visible) {
            el.hidden = !visible;
            reconnectButton.textContent = reconnectButton.disabled ? reconnectButton.textContent : text("重新连接 SSH", "Reconnect SSH");
            cont.textContent = text("继续", "Continue");
            return !!visible;
          },
        };
      },
    };
  }

  window.BotsTeamSSHRecovery = Object.freeze({
    isOffline: summary => OFFLINE.test(summary || ""),
    reconnect,
    create,
  });
})();
