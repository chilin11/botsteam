// Go owns SSH identity, trust, install, runtime and quarantine. This view only
// renders real API state and sends explicit user decisions; it never executes a
// shell, stores credentials, or simulates connection progress.
(function () {
  "use strict";
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls || ""; if (text !== undefined) el.textContent = text; return el; };
  const remote = p => p?.workspace?.kind === "ssh";
  const root = p => remote(p) ? p.workspace.canonical_root : (p?.root_path || "");
  const mb = bytes => `${(bytes / 1048576).toFixed(1)} MB`;
  const TERMINAL = ["error", "blocked", "disconnected", "lost"];

  class Remote {
    constructor(options) { this.options = options; this.seq = 0; this.connection = null; this.timer = null; this.busy = false; this.managerSeq = 0; }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    async api(path, options) {
      const response = await this.options.api(path, options);
      let data = null;
      try { data = await response.json(); } catch { data = null; }
      if (!response.ok) throw new Error(data?.error || `HTTP ${response.status}`);
      return data;
    }
    makeDialog(title) {
      const token = this.busy ? this.actionToken : null;
      this.close(false);
      if (token) { this.actionToken = token; this.busy = true; }
      const generation = ++this.seq;
      this.dialog = node("dialog", "ssh-dialog");
      if (this.busy) this.dialog.setAttribute("aria-busy", "true");
      this.dialog.setAttribute("aria-label", title);
      const header = node("header", "ssh-dialog-header"), heading = node("h2", "", title), close = node("button", "text-btn ssh-close", this.text("关闭", "Close"));
      close.type = "button"; close.addEventListener("click", () => this.close());
      header.append(heading, close);
      this.body = node("div", "ssh-dialog-body");
      this.error = node("p", "ssh-error"); this.error.setAttribute("role", "alert");
      this.dialog.append(header, this.body, this.error);
      this.dialog.addEventListener("cancel", event => { event.preventDefault(); this.close(); });
      document.body.appendChild(this.dialog);
      this.dialog.showModal();
      return generation;
    }
    close(restore = true) {
      clearTimeout(this.timer); this.timer = null; this.seq++; this.actionToken = null;
      if (this.dialog) {
        for (const input of this.dialog.querySelectorAll('input[type="password"]')) input.value = "";
        this.body?.replaceChildren();
        this.dialog.remove(); this.dialog = null;
      }
      this.busy = false; this.body = null; this.error = null; this.locationConfig = null;
      if (restore) { this.returnFocus?.focus?.(); if (this.managerRoot) this.refreshManager(); }
    }
    button(label, action, primary = false) {
      const b = node("button", primary ? "ssh-primary" : "text-btn", label);
      b.type = "button"; b.addEventListener("click", () => { if (!b.disabled && b.isConnected !== false) return this.action(action); });
      return b;
    }
    entry(label, action) { const b = this.button(label, action); b.classList.add("ssh-entry"); return b; }
    async action(fn) {
      if (this.busy) return;
      const token = this.actionToken = {}, dialog = this.dialog, errorBox = this.error || this.managerError;
      this.busy = true;
      dialog?.setAttribute("aria-busy", "true");
      const controls = [...(this.body?.querySelectorAll("input, select, textarea, button") || [])].filter(el => !el.disabled);
      for (const control of controls) control.disabled = true;
      if (errorBox) errorBox.textContent = "";
      try { await fn(); }
      catch (error) { if (this.actionToken === token) { const box = this.error || this.managerError; if (box) box.textContent = error.message; else this.options.notice?.(error.message, true); } }
      finally { if (this.actionToken === token) { this.busy = false; this.dialog?.removeAttribute("aria-busy"); for (const control of controls) control.disabled = false; } }
    }
    section(title, note) {
      const box = node("section", "ssh-section");
      box.appendChild(node("h3", "", title));
      if (note) box.appendChild(node("p", "ssh-note", note));
      this.body.appendChild(box);
      return box;
    }
    confirmButton(box, checkText, label, fn, primary = true) {
      const row = node("label", "ssh-confirm"), check = node("input");
      check.type = "checkbox";
      row.append(check, node("span", "", checkText));
      const action = this.button(label, fn, primary);
      action.disabled = true;
      check.addEventListener("change", () => { action.disabled = !check.checked; });
      box.append(row, action);
      return action;
    }

    // Settings owns this surface, not a project. Closing it never disconnects Go.
    mountManager(container) {
      this.hideManager(); this.managerRoot = container;
      container.replaceChildren();
      const heading = node("div", "ssh-manager-heading"), title = node("div");
      title.append(node("h3", "", "Remote SSH"), node("p", "ssh-note", this.text("一次连接，打开多个项目。关闭窗口不会断开 SSH。", "Connect once, open many projects. Closing this window keeps SSH connected.")));
      heading.append(title, this.button(this.text("＋ 添加主机", "＋ Add host"), () => this.manageProfile(null), true));
      this.managerError = node("p", "ssh-error"); this.managerError.setAttribute("role", "alert");
      this.managerList = node("div", "ssh-hosts");
      const toolbar = node("div", "ssh-manager-toolbar");
      this.managerState = node("p", "ssh-note"); this.managerState.setAttribute("role", "status");
      toolbar.append(this.managerState, this.button(this.text("刷新状态", "Refresh status"), () => this.refreshManager()));
      container.append(heading, toolbar, this.managerError, this.managerList, node("p", "ssh-note", this.text("仅保存主机配置与路径，不保存密码、口令或私钥内容。主机信任、安装与 Provider 投放均需单独同意。", "Only host settings and paths are saved, never passwords, passphrases or key contents. Host trust, installation and Provider disclosure each require approval.")));
      return this.refreshManager();
    }
    hideManager() {
      this.managerSeq++; this.managerRoot = null; this.close(false);
    }
    async snapshot() {
      const [connections, profiles, executions] = await Promise.all([this.api("/api/ssh/connections"), this.api("/api/ssh/profiles"), this.api("/api/ssh/executions")]);
      return { connections: connections || [], profiles: profiles || [], executions: executions || [] };
    }
    hostRow(title, subtitle, stage) {
      const row = node("div", "ssh-host-row"), mark = node("span", "ssh-host-mark", ">_"); mark.setAttribute("aria-hidden", "true");
      const info = node("div", "ssh-host-info");
      info.append(node("strong", "", title), node("span", "ssh-note ssh-host-address", subtitle));
      row.append(mark, info, node("span", `ssh-stage-badge ssh-stage-${stage}`, stage === "saved" ? this.text("未连接", "Not connected") : this.stageLabel(stage)));
      return row;
    }
    address(record) { const p = record?.config; return p ? `${p.user}@${p.hostname}:${p.port || 22}` : ""; }
    async refreshManager() {
      const generation = ++this.managerSeq;
      if (!this.managerRoot) return;
      this.managerRoot.setAttribute("aria-busy", "true"); this.managerState.textContent = this.text("正在读取主机与连接…", "Loading hosts and connections…");
      try {
        const data = await this.snapshot();
        if (generation !== this.managerSeq || !this.managerRoot) return;
        const focused = document.activeElement, focusKey = focused?.closest?.(".ssh-host-row")?.dataset.hostKey, focusText = focused?.textContent;
        this.managerError.textContent = ""; this.managerList.replaceChildren();
        this.renderHosts(this.managerList, data, false);
        if (focusKey) {
          const row = [...this.managerList.children].find(el => el.dataset.hostKey === focusKey);
          ([...(row?.querySelectorAll("button") || [])].find(el => el.textContent === focusText) || row?.querySelector("button"))?.focus();
        }
        const unknown = data.executions.filter(x => x.state === "unknown");
        if (unknown.length) this.managerList.appendChild(this.button(this.text(`${unknown.length} 个 Run 待核实清理 · 查看`, `${unknown.length} Runs with unconfirmed cleanup · Review`), () => this.open()));
        this.managerState.textContent = this.text(`${data.connections.filter(c => c.stage === "ready").length} 个就绪连接 · ${data.profiles.length} 个已保存主机`, `${data.connections.filter(c => c.stage === "ready").length} ready connections · ${data.profiles.length} saved hosts`);
      } catch (error) {
        if (generation === this.managerSeq && this.managerRoot) { this.managerError.textContent = error.message; this.managerState.textContent = this.text("状态读取失败，请刷新重试。", "Could not read current status. Refresh to retry."); this.managerList.replaceChildren(); }
      } finally { if (generation === this.managerSeq) this.managerRoot?.removeAttribute("aria-busy"); }
    }
    renderHosts(container, data, picker) {
      const { connections, profiles } = data;
      const active = connections.filter(c => !["disconnected", "error", "blocked", "lost"].includes(c.stage));
      const rows = [...active.map(c => ({ c, record: profiles.find(p => p.id === c.profile_id) })), ...profiles.filter(p => !active.some(c => c.profile_id === p.id)).map(record => ({ record, c: connections.find(c => c.profile_id === record.id) })), ...connections.filter(c => !active.includes(c) && !profiles.some(p => p.id === c.profile_id)).map(c => ({ c }))];
      if (!rows.length) {
        const empty = node("div", "ssh-empty");
        empty.append(node("strong", "", this.text("还没有 SSH 主机", "No SSH hosts yet")), node("p", "ssh-note", this.text("在设置中保存主机并连接，然后回到这里选目录。", "Save a host and connect in Settings, then choose a folder here.")));
        container.appendChild(empty);
      }
      for (const { c, record } of rows) {
        const address = active.includes(c) ? c.profile_label || c.validation_target || c.platform || c.id : this.address(record) || c?.profile_label || "";
        const row = this.hostRow(record?.config.label || c?.profile_label || record?.id || c?.profile_id, address, c?.stage || "saved"), actions = node("div", "ssh-host-actions");
        if (c?.stage === "ready") {
          actions.appendChild(this.button(this.text("选择目录 →", "Choose folder →"), () => this.browse(c), true));
          if (!picker) actions.appendChild(this.button(this.text("连接详情", "Connection details"), () => this.manageConnection(c)));
        } else actions.appendChild(this.button(picker ? this.text("前往设置连接 ↗", "Connect in Settings ↗") : active.includes(c) ? this.text("继续连接", "Continue setup") : this.text("连接…", "Connect…"), () => picker ? this.manageFromPicker() : active.includes(c) ? this.manageConnection(c) : this.manageProfile(record)));
        if (!picker && record) actions.appendChild(this.button(this.text("编辑", "Edit"), () => this.manageProfile(record)));
        if (!picker && c && !active.includes(c)) actions.appendChild(this.button(this.text("连接详情", "Connection details"), () => this.manageConnection(c)));
        if (!picker && c && !["disconnected", "error", "blocked"].includes(c.stage)) actions.appendChild(this.button(this.text("断开…", "Disconnect…"), () => { this.manageConnection(c, false); return this.disconnect(c); }));
        row.dataset.hostKey = c?.id || record?.id || "";
        row.appendChild(actions); container.appendChild(row);
      }
    }
    manageProfile(record) {
      this.returnFocus = document.activeElement; this.target = null;
      this.makeDialog(this.text(record ? "编辑 SSH 主机" : "添加 SSH 主机", record ? "Edit SSH host" : "Add SSH host"));
      this.form(record);
    }
    async manageConnection(status, load = true) {
      this.returnFocus = document.activeElement;
      const generation = this.makeDialog(status.profile_label || this.text("SSH 连接", "SSH connection"));
      this.body.appendChild(node("p", "ssh-note", this.text("正在读取连接…", "Reading connection…")));
      if (!load) return;
      try { const current = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}`); if (generation === this.seq) this.watch(current); }
      catch (error) { if (generation === this.seq) this.error.textContent = error.message; }
    }
    back() { if (this.managerRoot) this.close(); else return this.open(this.target); }

    // Project entry stays a location/folder picker; authentication lives in Settings.
    picker(target, local, manage, onlySSH = false) {
      if (this.busy) return;
      this.returnFocus = document.activeElement; this.target = target ? { ...target } : null;
      this.makeDialog(this.text("打开项目目录", "Open project folder"));
      this.dialog.classList.add("ssh-location-picker");
      this.locationConfig = { local, manage, onlySSH };
      return this.locations();
    }
    manageFromPicker() {
      const manage = this.locationConfig?.manage;
      this.close();
      return manage ? manage("remote-ssh") : this.open();
    }
    async locations() {
      const generation = ++this.seq; clearTimeout(this.timer);
      this.body.replaceChildren(); this.error.textContent = "";
      if (!this.locationConfig?.onlySSH && this.locationConfig?.local) {
        const section = this.section(this.text("本地 · 这台电脑", "Local · This computer"));
        const row = node("div", "ssh-local-row"), info = node("div");
        info.append(node("strong", "", this.text("打开已有文件夹", "Open an existing folder")), node("p", "ssh-note", this.text("使用系统选择器，或输入绝对路径。", "Use the system picker or enter an absolute path.")));
        row.append(info, this.button(this.text("选择文件夹…", "Choose folder…"), () => { const local = this.locationConfig.local; this.close(); return local(); }, true)); section.appendChild(row);
      }
      const section = this.section("SSH", this.text("复用已连接主机，不重复认证。连接管理在设置中。", "Reuse a connected host, without signing in again. Manage connections in Settings."));
      const list = node("div", "ssh-hosts"); list.setAttribute("aria-live", "polite");
      list.appendChild(node("p", "ssh-note", this.text("正在查询连接…", "Checking live connections…"))); section.appendChild(list);
      const actions = node("div", "ssh-actions"); actions.append(this.button(this.text("管理 SSH 主机 ↗", "Manage SSH hosts ↗"), () => this.manageFromPicker()), this.button(this.text("刷新", "Refresh"), () => this.locations())); section.appendChild(actions);
      this.body.appendChild(node("p", "ssh-note", this.text("打开目录不会创建或复制文件。关闭此窗口不会断开连接。", "Opening a folder does not create or copy files. Closing this window keeps connections alive.")));
      try {
        const [connections, profiles] = await Promise.all([this.api("/api/ssh/connections"), this.api("/api/ssh/profiles")]);
        if (generation !== this.seq) return;
        list.replaceChildren(); this.renderHosts(list, { connections: connections || [], profiles: profiles || [] }, true);
      } catch (error) { if (generation === this.seq) { list.replaceChildren(); this.error.textContent = error.message; } }
    }
    async browse(status) {
      if (!this.dialog) { this.returnFocus = document.activeElement; this.target = null; this.makeDialog(this.text("打开远端目录", "Open remote folder")); }
      const generation = this.seq;
      const current = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}`);
      if (generation !== this.seq) return;
      if (current.stage !== "ready") throw new Error(this.text("此连接已不可用。请刷新列表，前往设置重新连接。", "This connection is no longer ready. Refresh the list and reconnect in Settings."));
      this.connection = current;
      return this.directories(current, "");
    }

    // ---------- entry ----------
    async open(target = null) {
      this.target = target ? { ...target } : null; this.returnFocus = document.activeElement;
      const generation = this.makeDialog(this.text("SSH 主机与连接", "SSH hosts & connections"));
      this.body.appendChild(node("p", "ssh-note", this.text("正在读取主机与连接…", "Loading hosts and connections…")));
      try {
        const data = await this.snapshot();
        if (generation !== this.seq) return;
        this.body.replaceChildren();
        this.body.appendChild(node("p", "ssh-note", this.text("一次连接可打开多个项目。关闭窗口不会断开 SSH；密码、口令与私钥内容从不保存。", "One connection can open many projects. Closing this window keeps SSH alive; passwords, passphrases and key contents are never saved.")));
        const unknown = data.executions.filter(x => x.state === "unknown");
        if (unknown.length) this.renderUnknown(unknown, data.connections);
        const list = node("div", "ssh-hosts"); this.renderHosts(list, data, false); this.body.appendChild(list);
        this.body.appendChild(this.button(this.text("＋ 添加主机", "＋ Add host"), () => this.form(null), true));
        this.hasEntries = !!(data.profiles.length || data.connections.length || unknown.length);
      } catch (error) { if (generation === this.seq) { this.body.replaceChildren(this.button(this.text("重试", "Retry"), () => this.open(this.target))); this.error.textContent = error.message; } }
    }
    stageLabel(stage) {
      return ({ verifying: this.text("验证主机", "Verifying"), awaiting_host_key: this.text("待核对指纹", "Fingerprint check"), authenticating: this.text("认证中", "Authenticating"), checking: this.text("核验环境", "Checking"),
        awaiting_install: this.text("待同意安装", "Install approval"), installing: this.text("安装与校验", "Installing"), ready: this.text("就绪", "Ready"), lost: this.text("连接中断", "Connection lost"),
        error: this.text("失败", "Failed"), blocked: this.text("安全阻断", "Blocked"), disconnected: this.text("已断开", "Disconnected") })[stage] || stage;
    }
    renderUnknown(rows, connections) {
      const generation = this.seq;
      const box = this.section(this.text("清理未确认的远端 Run", "Remote Runs with unconfirmed cleanup"), this.text("连接中断后无法证明远端进程已停止。该主机已隔离：不能新建远端任务。重连后可读取 helper 的清理回执；只有回执确认或你在主机上亲自核实后才解除。文件与命令副作用不会回滚。", "After a lost connection, remote process exit is unproven. The host is quarantined: no new remote tasks. After reconnecting, the helper's cleanup receipt can be read; only a confirmed receipt or your own verification on the host clears it. File and command side effects are not rolled back."));
      for (const row of rows) {
        const item = node("div", "ssh-row");
        item.appendChild(node("code", "ssh-fingerprint", `${row.run_id} · ${row.workspace?.canonical_root || ""}`));
        const ready = connections.some(c => c.stage === "ready" && c.authority_id === row.authority_id);
        const reconcile = this.button(this.text("读取清理回执", "Read cleanup receipt"), async () => { await this.api(`/api/ssh/executions/${encodeURIComponent(row.run_id)}/reconcile`, { method: "POST", body: {} }); if (generation === this.seq) await this.open(this.target); }, true);
        reconcile.disabled = !ready;
        reconcile.title = ready ? "" : this.text("请先重新连接同一主机", "Reconnect the same host first");
        item.appendChild(reconcile);
        this.confirmButton(item, this.text("我已在远端主机上亲自确认该 Run 的进程已全部结束（记录为人工确认，不是引擎验证）", "I personally verified on the host that this Run's processes have exited (recorded as manual, not engine-verified)"), this.text("人工确认已清理", "Acknowledge manual cleanup"), async () => {
          await this.api(`/api/ssh/executions/${encodeURIComponent(row.run_id)}/acknowledge-cleanup`, { method: "POST", body: { epoch: row.epoch, verified_externally: true } });
          if (generation === this.seq) await this.open(this.target);
        }, false);
        box.appendChild(item);
      }
    }

    // ---------- profile form ----------
    field(form, label, name, value, type = "text") {
      const row = node("label", "ssh-field"), caption = node("span", "", label), input = node("input", "grok-input");
      input.name = name; input.type = type; input.value = value || "";
      input.autocomplete = type === "password" ? "new-password" : "off"; input.spellcheck = false;
      row.append(caption, input); form.appendChild(row);
      return input;
    }
    choice(form, label, name, values, value) {
      const row = node("label", "ssh-field"), select = node("select", "grok-input");
      select.name = name;
      for (const [key, text] of values) { const option = node("option", "", text); option.value = key; select.appendChild(option); }
      select.value = value;
      row.append(node("span", "", label), select); form.appendChild(row);
      return select;
    }
    form(record) {
      clearTimeout(this.timer); const generation = ++this.seq;
      const p = record?.config || {}; let currentRecord = record;
      this.body.replaceChildren(); this.error.textContent = "";
      const form = node("form", "ssh-form");
      const label = this.field(form, this.text("名称", "Label"), "label", p.label), hostname = this.field(form, this.text("主机", "Host"), "hostname", p.hostname);
      hostname.placeholder = "host.example.com";
      const user = this.field(form, this.text("用户", "User"), "user", p.user), port = this.field(form, this.text("端口", "Port"), "port", String(p.port || 22), "number");
      port.min = "1"; port.max = "65535"; port.required = hostname.required = user.required = true;
      const auth = this.choice(form, this.text("认证方式", "Authentication"), "auth_method", [["key", this.text("私钥文件", "Private key file")], ["password", this.text("密码（仅本次内存）", "Password (memory only)")]], p.auth_method || "key");
      const credential = this.field(form, this.text("私钥口令 / 登录密码（不保存）", "Key passphrase / password (not saved)"), "credential", "", "password");
      const identity = this.field(form, this.text("本机私钥绝对路径", "Absolute local private key path"), "identity_file", p.identity_file);
      const pick = this.button(this.text("选择私钥文件…", "Choose private key…"), async () => {
        const bridge = window.webkit?.messageHandlers?.chooseSSHIdentityFile;
        if (!bridge) throw new Error(this.text("当前环境没有原生文件选择器，请手动输入本机绝对路径。", "No native file picker here; enter the absolute local path."));
        const result = await bridge.postMessage({});
        if (generation === this.seq && !result?.cancelled && result?.path) identity.value = result.path;
      });
      pick.classList.add("ssh-pick"); form.appendChild(pick);
      const syncAuth = () => { const key = auth.value === "key"; identity.closest("label").hidden = !key; identity.required = key; pick.hidden = !key; credential.value = ""; };
      auth.addEventListener("change", syncAuth); syncAuth();
      const details = node("details", "ssh-disclosure"), advanced = node("div", "ssh-form");
      details.open = false;
      advanced.addEventListener("invalid", () => { details.open = true; }, true);
      details.append(node("summary", "", this.text("高级：系统与安装路径", "Advanced: system & install paths")), advanced);
      const os = this.choice(advanced, this.text("远端系统（连接后核验）", "Remote OS (verified after connect)"), "os", [["linux", "Linux"], ["darwin", "macOS"], ["windows", "Windows"]], p.os || "linux");
      const arch = this.choice(advanced, this.text("远端架构", "Remote architecture"), "arch", [["amd64", "x64 / amd64"], ["arm64", "arm64"]], p.arch || "amd64");
      const shell = this.choice(advanced, this.text("服务端默认 Shell", "Server default shell"), "shell", [["posix", "POSIX"], ["powershell", "PowerShell"], ["cmd", "Windows cmd"]], p.shell || "posix");
      os.addEventListener("change", () => { shell.value = os.value === "windows" ? "powershell" : "posix"; updatePaths(); });
      const installBox = node("fieldset", "ssh-advanced");
      installBox.appendChild(node("legend", "", this.text("远端私有引擎目录（确认安装后自动创建）", "Private runtime directory (created after installation approval)")));
      const install = this.field(installBox, this.text("原生绝对路径", "Native absolute path"), "install_path", p.install_path);
      const sftp = this.field(installBox, this.text("同一目录的 SFTP 路径", "SFTP path of the same directory"), "sftp_path", p.sftp_path);
      install.required = sftp.required = true;
      let automaticInstall = !p.install_path, automaticSFTP = !p.sftp_path;
      const homeHint = node("p", "ssh-note");
      const updatePaths = () => {
        const name = user.value.trim(), safe = /^[a-zA-Z0-9_][a-zA-Z0-9_.-]*\$?$/.test(name) && name !== "." && name !== "..";
        const home = !safe || os.value === "windows" ? "" : name === "root" ? (os.value === "darwin" ? "/var/root" : "/root") : `${os.value === "darwin" ? "/Users" : "/home"}/${name}`;
        const value = home ? `${home}/.botsteam-remote` : "";
        if (automaticInstall) install.value = value;
        if (automaticSFTP) sftp.value = install.value;
        install.placeholder = sftp.placeholder = value;
        homeHint.textContent = home ? this.text(`默认工作目录：${home}；连接后从账号实际家目录开始选择。`, `Default workspace: ${home}; the picker starts in the account's actual home after connecting.`) : this.text("填写登录用户名后自动设置目录。", "Enter the login user to fill the default directory.");
      };
      user.addEventListener("input", updatePaths);
      install.addEventListener("input", () => { automaticInstall = !install.value.trim(); if (automaticSFTP && os.value !== "windows") sftp.value = install.value; });
      sftp.addEventListener("input", () => { automaticSFTP = !sftp.value.trim(); });
      updatePaths(); form.appendChild(homeHint);
      advanced.append(installBox, node("p", "ssh-note", this.text("内置 Go SSH/SFTP，不依赖本机 OpenSSH、WSL 或 Node。主要支持 Linux amd64 / arm64，服务端需启用 exec、SFTP 并允许私有目录执行；Windows 远端执行暂不支持。", "Built-in Go SSH/SFTP; no local OpenSSH, WSL or Node. Linux amd64 / arm64 is the main target, requiring exec, SFTP and an executable private directory. Remote Windows execution is not yet supported.")));
      form.append(details, node("p", "ssh-note", this.text("不扫描 ~/.ssh，不读取 ssh_config 或 agent。密码仅用于本次连接；同账号或管理员仍可能读取进程内存。已连接主机的配置修改在下次重连生效。", "No ~/.ssh scanning, ssh_config or agent. Passwords are used only for this connection; same-account users or administrators may read process memory. Changes to a connected host apply on the next reconnect.")));
      const feedback = node("p", "ssh-note"); feedback.setAttribute("role", "status"); form.appendChild(feedback);
      const actions = node("div", "ssh-actions"), submit = node("button", "ssh-primary", this.text("保存并连接", "Save & connect")), save = node("button", "text-btn", this.text("仅保存", "Save only"));
      submit.type = save.type = "submit"; submit.value = "connect"; save.value = "save";
      actions.append(submit, save, this.button(this.text("返回", "Back"), () => this.back())); form.appendChild(actions);
      form.addEventListener("submit", event => {
        event.preventDefault();
        if (generation !== this.seq) return;
        const shouldConnect = event.submitter?.value !== "save";
        updatePaths();
        this.action(async () => {
          const config = { label: label.value.trim(), hostname: hostname.value.trim(), user: user.value.trim(), port: Number(port.value), os: os.value, arch: arch.value, shell: shell.value, auth_method: auth.value, identity_file: auth.value === "key" ? identity.value.trim() : "", install_path: install.value.trim(), sftp_path: sftp.value.trim() };
          let secret = credential.value; credential.value = "";
          const saved = await this.api("/api/ssh/profiles", { method: "POST", body: { id: currentRecord?.id || "", revision: currentRecord?.revision || 0, config } });
          if (generation !== this.seq) return;
          currentRecord = saved; this.profile = saved;
          feedback.textContent = this.text("主机配置已保存。", "Host settings saved.");
          if (!shouldConnect) { secret = ""; return; }
          const connections = await this.api("/api/ssh/connections");
          if (generation !== this.seq) return;
          const active = (connections || []).find(c => c.profile_id === saved.id && ![...TERMINAL, "lost"].includes(c.stage));
          if (active) { secret = ""; this.watch(active); return; }
          await this.ensurePi(`${config.os}/${config.arch}`, () => this.connect(saved, secret));
        });
      });
      this.body.appendChild(form); hostname.focus();
    }
    // The official archive is downloaded only after an explicit decision.
    async ensurePi(platform, next) {
      const generation = this.seq;
      const archives = await this.api("/api/ssh/pi-archives"), asset = archives.assets.find(a => a.platform === platform);
      if (generation !== this.seq) return;
      if (!asset) throw new Error(this.text("没有此平台的官方 Pi 资产。", "No official Pi asset for this platform."));
      if (asset.cached) return next();
      this.body.replaceChildren();
      const box = this.section(this.text("首次连接：准备远端执行环境", "First connection: prepare the remote runtime"), this.text("Bot 要在这台 SSH 主机上读写文件、执行命令，因此需要安装 Pi 编码引擎（不是手机服务）。这台电脑只下载并校验一次，后续主机共用缓存；远端同版本安装也会复用。不安装 Node 或项目依赖。", "Bots need the Pi coding engine on the SSH host to work with its files and commands — this is not a phone server. This computer downloads and verifies it once for all hosts; verified remote installations are reused. No Node or project dependencies are installed."));
      const details = node("details", "ssh-disclosure");
      details.append(node("summary", "", this.text(`官方 Pi v${archives.version} · ${mb(asset.bytes)} · 下载与校验详情`, `Official Pi v${archives.version} · ${mb(asset.bytes)} · download & verification details`)), node("code", "ssh-fingerprint", `${asset.url}\n${mb(asset.bytes)} · SHA256 ${asset.sha256}`));
      box.appendChild(details);
      box.appendChild(this.button(this.text(`准备并继续（${mb(asset.bytes)}）`, `Prepare & continue (${mb(asset.bytes)})`), async () => {
        box.setAttribute("aria-busy", "true");
        const progress = node("p", "ssh-note", this.text("正在下载并校验，完成后继续连接…", "Downloading and verifying; the connection will continue when ready…")); box.appendChild(progress);
        try { await this.api("/api/ssh/pi-archives", { method: "POST", body: { platform, confirm_download: true } }); }
        finally { box.removeAttribute("aria-busy"); progress.remove(); }
        if (generation === this.seq) await next();
      }, true));
      box.appendChild(this.button(this.text("返回", "Back"), () => this.back()));
    }
    async connect(saved, secret) {
      const generation = this.seq;
      const status = await this.api("/api/ssh/connections", { method: "POST", body: { profile_id: saved.id, profile_revision: saved.revision, credential: secret } });
      if (generation !== this.seq) return;
      this.profile = saved;
      this.watch(status);
    }
    watch(status) {
      this.connection = status; this.renderStatus(status);
      if (!TERMINAL.includes(status.stage) && status.stage !== "ready") this.poll(this.seq, status.id);
    }
    poll(generation, id) {
      clearTimeout(this.timer);
      this.timer = setTimeout(async () => {
        try {
          const status = await this.api(`/api/ssh/connections/${encodeURIComponent(id)}`);
          if (generation !== this.seq) return;
          const changed = JSON.stringify({ ...status, install: status.install?.manifest_hash }) !== JSON.stringify({ ...this.connection, install: this.connection?.install?.manifest_hash });
          this.connection = status;
          if (changed) this.renderStatus(status);
          if (!TERMINAL.includes(status.stage) && status.stage !== "ready") this.poll(this.seq, id);
        } catch (error) { if (generation === this.seq) { this.error.textContent = error.message; this.poll(generation, id); } }
      }, 700);
    }

    // ---------- connection state ----------
    renderStatus(status) {
      clearTimeout(this.timer); ++this.seq; this.connection = status;
      this.body.replaceChildren(); this.error.textContent = "";
      const head = node("div", "ssh-stage");
      head.append(node("span", `ssh-stage-badge ssh-stage-${status.stage}`, this.stageLabel(status.stage)), node("span", "ssh-note", status.validation_target || status.platform || ""));
      this.body.appendChild(head);
      if (status.reason) this.body.appendChild(node("p", "ssh-error", status.reason));
      if (status.challenge && status.stage === "awaiting_host_key") {
        const c = status.challenge, box = this.section(this.text("核对主机指纹", "Verify the host key"), this.text("请通过可信渠道（例如主机管理员或控制台）核对完整指纹。SSH 登录成功不等于信任项目。", "Compare the full fingerprint through a trusted channel (host admin or console). SSH login is not project trust."));
        box.append(node("p", "ssh-note", `${c.target} · ${c.algorithm}`), node("code", "ssh-fingerprint", c.fingerprint));
        this.confirmButton(box, this.text("我已通过可信渠道核对完整指纹", "I verified the full fingerprint through a trusted channel"), this.text("信任此指纹并继续", "Trust this key & continue"), async () => {
          await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/trust`, { method: "POST", body: { attempt_id: c.attempt_id, challenge_id: c.challenge_id, fingerprint: c.fingerprint, accept: true } });
        });
      }
      if (status.stage === "blocked") this.body.appendChild(node("p", "ssh-note", this.text("主机指纹与已信任记录不一致或已被撤销。这里不提供绕过；请独立核实主机后在信任记录中处理。", "The host key differs from the pinned record or was revoked. No bypass is offered here; verify the host independently and manage the trust record.")));
      if (status.stage === "awaiting_install" && status.install) {
        const plan = status.install, box = this.section(this.text("安装远端执行环境", "Install the remote runtime"), this.text("确认后只在下列私有目录安装 helper 与 Pi，并回读校验。缺失的最后一级目录会自动创建；不修改已有目录权限，不安装项目依赖，也不发送 Provider 密钥。同版本以后连接直接复用。", "After approval, installs only the helper and Pi in this private directory, verified by readback. A missing final directory is created automatically; existing permissions are never repaired. No project dependencies or Provider credentials. Later connections reuse this release."));
        box.append(node("p", "ssh-note", plan.native_path));
        const details = node("details", "ssh-disclosure");
        details.append(node("summary", "", this.text("平台与校验详情", "Platform & verification details")), node("code", "ssh-fingerprint", `${plan.platform}\nPi SHA256 ${plan.pi_sha256}\nhelper SHA256 ${plan.helper_sha256}`)); box.appendChild(details);
        box.appendChild(this.button(this.text("同意此安装计划", "Approve this install plan"), async () => {
          await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/install`, { method: "POST", body: { manifest_hash: plan.manifest_hash, platform: plan.platform } });
        }, true));
      }
      if (status.stage === "ready") this.renderReady(status);
      if (["lost", "error", "blocked"].includes(status.stage)) {
        this.body.appendChild(node("p", "ssh-note", this.text("聊天、草稿与历史仍保留。重连不会重放旧任务；清理未确认的 Run 继续隔离。", "Chats, drafts and history remain. Reconnecting never replays work; Runs without confirmed cleanup stay quarantined.")));
        if (/official_pi_archive_unavailable/.test(status.reason || "") && this.profile) this.body.appendChild(this.button(this.text("下载官方 Pi 后重连…", "Download official Pi & reconnect…"), () => this.form(this.profile), true));
        this.body.appendChild(this.button(this.text("返回连接列表", "Back to connections"), () => this.back()));
      }
      if (status.stage === "disconnected") this.body.appendChild(this.button(this.text("返回连接列表", "Back to connections"), () => this.back()));
      if (!["disconnected", "error", "blocked"].includes(status.stage)) this.body.appendChild(this.button(this.text("断开连接…", "Disconnect…"), () => this.disconnect(status)));
      if (status.stage === "ready") this.body.appendChild(this.button(this.text("返回连接列表", "Back to connections"), () => this.back()));
    }
    async renderReady(status) {
      const generation = this.seq;
      try { this.options.onReady?.(status); } catch { /* view refresh only */ }
      this.body.appendChild(node("p", "ssh-note", this.text("SSH 就绪不等于信任项目：远端文件与 Shell 仍按项目权限逐项授权；这不是操作系统沙箱。", "SSH ready is not project trust: remote file and shell actions still follow project permissions. This is not an OS sandbox.")));
      this.body.appendChild(this.button(this.text("选择远端工作目录…", "Choose remote workspace…"), () => this.browse(status), true));
      // A reconnect is when a quarantined Run's cleanup receipt becomes readable.
      const slot = node("div", "ssh-slot"); this.body.appendChild(slot);
      this.api("/api/ssh/executions").then(rows => {
        const unknown = (rows || []).filter(x => x.state === "unknown" && x.authority_id && x.authority_id === status.authority_id);
        if (generation !== this.seq || !unknown.length) return;
        const body = this.body; this.body = slot;
        try { this.renderUnknown(unknown, [status]); } finally { this.body = body; }
      }, error => { if (generation === this.seq) this.error.textContent = error.message; });
      const box = this.section(this.text("Provider 投放（逐项单独同意）", "Provider disclosure (separate approval)"), this.text("远端 Run 需要把所选 Provider 的 endpoint、模型与 API key 发到这台主机。只发送该 Bot 当前使用的那一个，不写文件、不进命令行，Shell 子进程也拿不到；但远端同账号或管理员仍可能读取 Pi 进程内存。同意只对本次连接有效。", "Remote Runs send the selected Provider's endpoint, model and API key to this host — only the one the Bot uses, never to files or argv, and not inherited by shell subprocesses. Same-account users or administrators can still read Pi process memory. Approval lasts for this connection only."));
      try {
        const providers = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/providers`);
        if (generation !== this.seq) return;
        if (!providers.length) box.appendChild(node("p", "ssh-note", this.text("尚未配置 Provider。", "No Providers configured.")));
        for (const provider of providers) {
          const row = node("div", "ssh-row");
          row.appendChild(node("strong", "", provider.provider_id));
          if (!provider.exportable) { row.appendChild(node("p", "ssh-note", provider.reason || this.text("不可投放", "Not exportable"))); box.appendChild(row); continue; }
          row.appendChild(node("code", "ssh-fingerprint", `${provider.base_url} · ${provider.api}${provider.has_secret ? " · API key" : ""}`));
          const set = accept => async () => {
            await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/provider-consent`, { method: "POST", body: { provider_id: provider.provider_id, base_url: provider.base_url, accept, expected_epoch: status.epoch } });
            if (generation === this.seq) this.renderStatus(status);
          };
          if (provider.approved) {
            row.appendChild(node("span", "ssh-stage-badge ssh-stage-ready", this.text("已同意（本次连接）", "Approved (this connection)")));
            row.appendChild(this.button(this.text("撤销", "Revoke"), set(false)));
          } else this.confirmButton(row, this.text(`允许向 ${status.platform} 主机发送 ${provider.provider_id} 的配置${provider.has_secret ? "与 API key" : ""}`, `Allow sending ${provider.provider_id} configuration${provider.has_secret ? " and API key" : ""} to this host`), this.text("同意投放", "Approve disclosure"), set(true), false);
          box.appendChild(row);
        }
      } catch (error) { if (generation === this.seq) box.appendChild(node("p", "ssh-error", error.message)); }
    }
    async directories(status, path) {
      clearTimeout(this.timer); const generation = ++this.seq;
      const target = this.target ? { ...this.target } : null;
      const back = () => this.locationConfig ? this.locations() : this.back();
      this.body.replaceChildren(node("p", "ssh-note", this.text("正在读取远端目录…", "Loading remote folders…")));
      this.error.textContent = "";
      let data;
      try { data = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/directories`, { method: "POST", body: { path } }); }
      catch (error) {
        if (generation !== this.seq) return;
        this.body.replaceChildren(this.button(this.text("重试", "Retry"), () => this.directories(status, path)), this.button(this.text("返回主机列表", "Back to hosts"), back));
        this.error.textContent = error.message; return;
      }
      if (generation !== this.seq) return;
      this.body.replaceChildren();
      const head = node("div", "ssh-selected-host");
      head.append(node("strong", "", `SSH · ${status.profile_label || status.profile_id || status.id}`), node("span", "ssh-stage-badge ssh-stage-ready", this.stageLabel("ready")), this.button(this.text("更换主机", "Change host"), back));
      const form = node("form", "ssh-directory-form"), input = this.field(form, this.text("远端绝对路径", "Absolute remote path"), "path", data.path || path);
      const go = node("button", "text-btn", this.text("前往", "Go")); go.type = "submit"; form.appendChild(go);
      form.addEventListener("submit", event => { event.preventDefault(); if (generation === this.seq && input.value.trim()) this.action(() => this.directories(status, input.value.trim())); });
      this.body.append(head, form);
      const list = node("div", "ssh-directory-list"); list.setAttribute("aria-label", this.text("子目录", "Subdirectories"));
      const filterBox = node("div"), filter = this.field(filterBox, this.text("筛选子目录", "Filter folders"), "filter", "", "search");
      filter.placeholder = this.text("按名称筛选当前目录", "Filter this directory by name");
      const render = () => {
        list.replaceChildren();
        if (data.parent) list.appendChild(this.button(this.text("↑ 上级目录", "↑ Parent directory"), () => this.directories(status, data.parent)));
        const entries = (data.entries || []).filter(entry => entry.name.toLowerCase().includes(filter.value.trim().toLowerCase()));
        for (const entry of entries) list.appendChild(this.button(`▸ ${entry.name}`, () => this.directories(status, entry.path)));
        if (!entries.length) { const note = node("p", "ssh-note", filter.value ? this.text("没有匹配的子目录。", "No matching folders.") : this.text("没有子目录，可以打开当前目录。", "No subdirectories. You can open this folder.")); note.setAttribute("role", "status"); list.appendChild(note); }
      };
      filter.addEventListener("input", render); render(); this.body.append(filterBox, list);
      // Creating a directory is a separate, explicit action, never part of opening it.
      const details = node("details", "ssh-disclosure"), create = node("form", "ssh-directory-form ssh-mkdir-form"), folder = this.field(create, this.text("文件夹名称", "Folder name"), "folder", "");
      details.append(node("summary", "", this.text("＋ 新建文件夹", "＋ New folder")), create);
      folder.placeholder = this.text("在当前目录中创建", "Create inside the current folder");
      const make = node("button", "text-btn", this.text("创建", "Create")); make.type = "submit"; make.disabled = true; create.appendChild(make);
      folder.addEventListener("input", () => { make.disabled = !folder.value.trim(); });
      create.addEventListener("submit", event => {
        event.preventDefault(); const name = folder.value.trim();
        if (!name || generation !== this.seq) return;
        this.action(async () => {
          const made = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/directories/create`, { method: "POST", body: { path: data.path, name } });
          if (generation === this.seq) await this.directories(status, made.path);
        });
      });
      this.body.append(details, node("p", "ssh-note", this.text("打开已有目录不会创建或复制文件。链接目录、网络路径及 helper 私有目录不能作为工作区。", "Opening an existing folder creates or copies no files. Linked directories, network paths and the helper's private directory cannot be workspaces.")));
      const leaf = (data.path || "").split(/[\\/]/).filter(Boolean).at(-1) || data.path || "";
      const footer = node("footer", "ssh-directory-footer"), open = this.button(this.text(`打开远端目录「${leaf}」`, `Open remote directory “${leaf}”`), async () => {
        if (generation !== this.seq) return;
        const project = await this.api("/api/projects/open-remote", { method: "POST", body: { connection_id: status.id, path: data.path } });
        if (generation !== this.seq) return;
        if (!project?.id || !remote(project) || !root(project)) throw new Error(this.text("远端项目响应无效。", "Invalid remote project response."));
        const accepted = await this.options.onOpen(project, target);
        if (generation === this.seq && accepted !== false) this.close();
      }, true);
      open.disabled = !data.path || !this.options.onOpen;
      input.addEventListener("input", () => { open.disabled = !this.options.onOpen || input.value.trim() !== data.path; });
      footer.append(node("span", "ssh-note", this.text("连接将保持可用", "Connection stays available")), open); this.body.appendChild(footer);
      input.focus();
    }
    async disconnect(status) {
      clearTimeout(this.timer); const generation = ++this.seq;
      const active = status.stage === "ready" ? await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/activity`) : { active_count: 0, unknown_count: 0 };
      if (generation !== this.seq) return;
      this.body.replaceChildren(); this.error.textContent = "";
      const box = this.section(this.text("断开连接", "Disconnect"), this.text(`${active.active_count} 个运行/排队任务，${active.unknown_count} 个清理未确认。仅关闭连接不能证明远端进程已停止。`, `${active.active_count} running/queued, ${active.unknown_count} with unconfirmed cleanup. Closing the transport alone does not prove remote processes stopped.`));
      box.appendChild(this.button(this.text("停止任务并断开", "Stop tasks & disconnect"), async () => {
        const result = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/disconnect`, { method: "POST", body: { expected_epoch: status.epoch, mode: "stop" } });
        if (generation === this.seq) { this.connection = result; this.renderStatus(result); }
      }, true));
      if (active.active_count || active.unknown_count) this.confirmButton(box, this.text("我了解远端进程可能仍在运行，需要另行核实清理", "I understand remote processes may keep running and need separate cleanup verification"), this.text("仅关闭连接（不声明已停止）", "Close transport only (not confirmed stopped)"), async () => {
        const result = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/disconnect`, { method: "POST", body: { expected_epoch: status.epoch, mode: "transport_only", acknowledge_unknown: true } });
        if (generation === this.seq) { this.connection = result; this.renderStatus(result); }
      }, false);
      box.appendChild(this.button(this.text("取消", "Cancel"), () => this.watch(status)));
    }
  }
  window.BotsTeamRemote = Remote;
  window.BotsTeamWorkspace = Object.freeze({
    isRemote: remote,
    root,
    label: p => remote(p) ? `SSH · ${p.name || p.workspace.authority_id}` : (root(p).split(/[\\/]/).filter(Boolean).at(-1) || ""),
    has: p => !!root(p),
  });
})();
