// Host privacy permissions, independent of the project's saved capability policy.
(function () {
  "use strict";
  const endpoint = "/api/computer-use/permissions";
  const fields = { screen: "screen_recording", accessibility: "accessibility" };
  const el = id => document.getElementById(id);

  class ComputerPermissions {
    constructor(options) { this.options = options; this.sequence = 0; }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    scope() {
      if (document.documentElement.dataset.remote !== "false") return "remote";
      return window.BotsTeamWorkspace.isRemote(this.options.project?.()) ? "ssh" : "local";
    }
    mount() {
      el("computer-permissions-refresh").addEventListener("click", () => this.check());
      for (const kind of Object.keys(fields)) el(`computer-${kind}-request`).addEventListener("click", () => this.check(kind));
      // Some hosts deliver both events on return from System Settings. Never open it from here.
      const onReturn = () => {
        if (!this.active || document.hidden) return;
        clearTimeout(this.timer);
        this.timer = setTimeout(() => {
          if (!this.active || document.hidden) return;
          if (this.busy) this.checkOnReturn = true; else this.check();
        }, 80);
      };
      window.addEventListener("focus", onReturn);
      document.addEventListener("visibilitychange", onReturn);
      window.addEventListener("botsteam-language", () => { if (this.active) this.render(); });
    }
    show() {
      this.active = true;
      return this.check();
    }
    hide() {
      this.active = false; this.sequence++; this.busy = false; this.checkOnReturn = false;
      clearTimeout(this.timer);
      this.state = null; this.error = "";
      el("computer-permissions").hidden = true;
    }
    contextChanged() {
      if (this.active && this.scope() !== this.lastScope) { this.hide(); return this.show(); }
    }
    async check(kind) {
      if (!this.active) return;
      const scope = this.scope();
      this.lastScope = scope;
      if (scope !== "local") { this.state = null; this.render(); return; }
      if (this.busy || (kind !== undefined && (!Object.hasOwn(fields, kind) || !this.state?.supported || this.state[fields[kind]] !== false))) return;
      const sequence = ++this.sequence;
      this.busy = true; this.state = null; this.error = "";
      this.render();
      try {
        const res = await this.options.api(endpoint, kind ? { method: "POST", body: {kind} } : { cache: "no-store" });
        if (!res.ok) throw Error(`HTTP ${res.status}`);
        const data = await res.json();
        if (typeof data?.supported !== "boolean" || (data.supported && !Object.values(fields).every(key => typeof data[key] === "boolean"))) throw Error();
        if (sequence === this.sequence && this.scope() === "local") this.state = data;
      } catch (error) {
        if (sequence === this.sequence) {
          this.error = kind ? "request" : "read";
          this.detail = /^HTTP \d{3}$/.test(error?.message) ? ` (${error.message})` : "";
        }
      } finally {
        if (sequence === this.sequence) {
          this.busy = false; this.render();
          if (this.checkOnReturn) { this.checkOnReturn = false; this.check(); }
        }
      }
    }
    render() {
      const scope = this.scope(), supported = this.state?.supported;
      const local = scope === "local", available = local && supported !== false;
      const refresh = el("computer-permissions-refresh");
      el("computer-permissions").hidden = !this.active;
      el("computer-permissions-rows").hidden = el("computer-permissions-scope").hidden = refresh.hidden = !available;
      refresh.disabled = !available || this.busy;
      for (const [kind, key] of Object.entries(fields)) {
        const value = local && supported ? this.state[key] : undefined;
        const status = el(`computer-${kind}-status`);
        status.textContent = value === true ? this.text("已允许", "Allowed") : value === false ? this.text("未允许", "Not allowed") : this.text("未知", "Unknown");
        status.dataset.state = value === true ? "allowed" : value === false ? "missing" : "unknown";
        el(`computer-${kind}-request`).disabled = value !== false || this.busy;
      }
      let message;
      if (!local) message = scope === "ssh" ? this.text("SSH 工作区不支持 Computer Use。切换到本地工作区后可查看本机权限。", "Computer Use is unavailable in SSH workspaces. Switch to a local workspace to check permissions.") : this.text("请在电脑本机的 BotsTeam 设置中查看或更改系统权限。", "View or change system permissions in BotsTeam Settings on the local computer.");
      else if (supported === false) message = this.text("此系统不支持 Computer Use。目前仅支持 macOS；已保存的桌面观察/控制授权在这里不会提供桌面工具。", "Computer Use is not supported on this system. It is available only on macOS; saved Desktop observation/control grants provide no desktop tools here.");
      else if (this.busy) message = this.text("正在核对系统权限…", "Checking system permissions…");
      else if (this.error === "request") message = this.text("未能确认权限请求", "Could not confirm the permission request") + this.detail + this.text("。请在系统设置 → 隐私与安全性中查看，然后刷新状态。", ". Check System Settings → Privacy & Security, then refresh the status.");
      else if (this.error) message = this.text("无法读取系统权限", "Could not read system permissions") + this.detail + this.text("。请确认本机 BotsTeam 正在运行，再刷新状态。", ". Check that BotsTeam is running locally, then refresh the status.");
      else if (this.state?.screen_recording && this.state.accessibility) message = this.text("两项系统权限均已允许。", "Both system permissions are allowed.");
      else message = this.text("在系统设置 → 隐私与安全性中为 BotsTeam 打开所需权限。更改屏幕录制权限后可能需要重启 BotsTeam。", "Enable the permission for BotsTeam in System Settings → Privacy & Security. You may need to restart BotsTeam after changing Screen Recording.");
      el("computer-permissions-feedback").textContent = message;
    }
  }
  window.BotsTeamComputerPermissions = ComputerPermissions;
})();
