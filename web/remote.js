// Go owns SSH identity, trust, install, runtime and quarantine. This view only
// renders real API state and sends explicit user decisions; it never executes a
// shell, stores credentials, or simulates connection progress.
(function () {
  "use strict";
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls || ""; if (text !== undefined) el.textContent = text; return el; };
  const remote = p => p?.workspace?.kind === "ssh";
  const root = p => remote(p) ? p.workspace.canonical_root : (p?.root_path || "");
  const TERMINAL = ["error", "blocked", "disconnected", "lost"];
  const homeFor = (user, os) => !/^[a-zA-Z0-9_][a-zA-Z0-9_.-]*\$?$/.test(user) || os === "windows" ? "" : user === "root" ? (os === "darwin" ? "/var/root" : "/root") : `${os === "darwin" ? "/Users" : "/home"}/${user}`;
  const cleanPath = path => (path || "").replace(/[\\/]+$/, "");
  const knownHome = path => /^(?:\/home\/[^/]+|\/Users\/[^/]+|\/root|\/var\/root)$/.test(cleanPath(path)) ? cleanPath(path) : "";
  const ipv6 = host => {
    const parts = host.split("%");
    if (parts.length > 2 || (parts.length === 2 && !/^[a-zA-Z0-9_.~-]+$/.test(parts[1]))) return false;
    let value = parts[0];
    if (value.includes(".")) {
      const tail = value.slice(value.lastIndexOf(":") + 1);
      if (!/^(?:\d{1,3}\.){3}\d{1,3}$/.test(tail) || tail.split(".").some(n => Number(n) > 255)) return false;
      value = value.slice(0, -tail.length) + "0:0";
    }
    const halves = value.split("::"), groups = halves.flatMap(part => part ? part.split(":") : []);
    return halves.length <= 2 && groups.every(part => /^[a-fA-F0-9]{1,4}$/.test(part)) && (halves.length === 2 ? groups.length < 8 : groups.length === 8);
  };

  class Remote {
    constructor(options) { this.options = options; this.seq = 0; this.connection = null; this.timer = null; this.busy = false; this.managerSeq = 0; this.receiptChecks = new Map(); }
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
      this.clearSecret?.(); this.clearSecret = null;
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
      catch (error) { if (this.actionToken === token) { this.clearSecret?.(); this.clearSecret = null; const box = this.error || this.managerError; if (box) box.textContent = error.message; else this.options.notice?.(error.message, true); } }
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
      this.hideManager(); this.managerRoot = container; this.target = null;
      container.replaceChildren();
      const heading = node("div", "ssh-manager-heading"), title = node("div");
      title.append(node("h3", "", "Remote SSH"), node("p", "ssh-note", this.text("连接主机无需选择文件夹。新建或打开工程时再选择目录；关闭窗口不会断开 SSH。", "Connect without choosing a folder. Choose one later when creating or opening a project; closing this window keeps SSH connected.")));
      heading.append(title, this.button(this.text("＋ 添加主机", "＋ Add host"), () => this.manageProfile(null), true));
      this.managerError = node("p", "ssh-error"); this.managerError.setAttribute("role", "alert");
      this.managerList = node("div", "ssh-hosts");
      const toolbar = node("div", "ssh-manager-toolbar");
      this.managerState = node("p", "ssh-note"); this.managerState.setAttribute("role", "status");
      toolbar.append(this.managerState, this.button(this.text("刷新状态", "Refresh status"), () => this.refreshManager()));
      container.append(heading, toolbar, this.managerError, this.managerList, node("p", "ssh-note", this.text("认证成功后自动安全保存密码与口令；系统保险库不可用时仅保留当前 App 会话。导入的私钥文件不复制；“免密登录”使用 App 自己生成并加密保存的专用密钥。主机信任与安装需单独同意，模型调用与 Provider 密钥留在当前 App。", "Passwords and passphrases are saved securely after authentication; if secure storage is unavailable they stay in this App session only. Imported private keys are not copied; passwordless login uses an App-owned key stored encrypted. Host trust and installation require approval. Model calls stay in this App; Provider keys are not sent to the SSH host.")));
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
    address(record) { const p = record?.config; return p ? `${p.user || ""}@${p.hostname?.includes(":") ? `[${p.hostname}]` : p.hostname || ""}:${p.port || 22}` : ""; }
    parseAddress(value) {
      const match = /^([a-zA-Z0-9_][a-zA-Z0-9_.-]*\$?)@(\[[^\]]+\]|[a-zA-Z0-9][a-zA-Z0-9.-]*)(?::([0-9]+))?$/.exec(value.trim());
      const host = match?.[2], port = match?.[3] === undefined ? 22 : Number(match[3]);
      const validHost = host?.startsWith("[") ? ipv6(host.slice(1, -1)) : host && host.length <= 253 && host.split(".").every(part => /^[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?$/.test(part) && part.length <= 63) && (!/^[0-9.]+$/.test(host) || /^(?:\d{1,3}\.){3}\d{1,3}$/.test(host) && host.split(".").every(n => Number(n) <= 255));
      if (!match || !validHost || !Number.isInteger(port) || port < 1 || port > 65535) throw new Error(this.text("请输入 user@host:port（端口默认 22；IPv6 使用 user@[地址]:port）。", "Enter user@host:port (default port 22; use user@[address]:port for IPv6)."));
      return { user: match[1], hostname: host.startsWith("[") ? host.slice(1, -1) : host, port };
    }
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
        empty.append(node("strong", "", this.text("还没有 SSH 主机", "No SSH hosts yet")), node("p", "ssh-note", picker ? this.text("在设置中保存主机并连接，然后回到这里为工程选择目录。", "Save a host and connect in Settings, then return here to choose a project folder.") : this.text("添加主机即可连接，无需现在选择工程目录。", "Add a host to connect; no project folder is needed now.")));
        container.appendChild(empty);
      }
      for (const { c, record } of rows) {
        const address = active.includes(c) ? c.profile_label || c.validation_target || c.platform || c.id : this.address(record) || c?.profile_label || "";
        const row = this.hostRow(record?.config.label || c?.profile_label || record?.id || c?.profile_id, address, c?.stage || "saved"), actions = node("div", "ssh-host-actions");
        if (c?.stage === "ready") {
          if (picker) actions.appendChild(this.button(this.text("选择目录 →", "Choose folder →"), () => this.browse(c), true));
          else actions.appendChild(this.button(this.text("连接详情", "Connection details"), () => this.manageConnection(c)));
        } else actions.appendChild(this.button(picker ? this.text("前往设置连接 ↗", "Connect in Settings ↗") : active.includes(c) ? this.text("继续连接", "Continue setup") : this.text("连接…", "Connect…"), () => picker ? this.manageFromPicker() : active.includes(c) ? this.manageConnection(c) : record ? this.reconnect(record) : this.manageProfile(null)));
        if (!picker && record) actions.appendChild(this.button(this.text("编辑", "Edit"), () => this.manageProfile(record)));
        if (!picker && record) actions.appendChild(this.button(this.text("删除密码…", "Forget passwords…"), async () => {
          if (!window.confirm(this.text("删除此主机账号保存的全部密码与口令？现有连接保持。", "Forget all saved passwords and passphrases for this host account? Existing connections remain."))) return;
          await this.api(`/api/ssh/profiles/${encodeURIComponent(record.id)}/forget-credentials`, { method: "POST", body: {} });
          this.options.notice?.(this.text("已删除保存的凭据。", "Saved credentials deleted."));
        }));
        if (!picker && c && !active.includes(c)) actions.appendChild(this.button(this.text("连接详情", "Connection details"), () => this.manageConnection(c)));
        if (!picker && c && !["disconnected", "error", "blocked"].includes(c.stage)) actions.appendChild(this.button(this.text("断开…", "Disconnect…"), () => { this.manageConnection(c, false); return this.disconnect(c); }));
        row.dataset.hostKey = c?.id || record?.id || "";
        row.appendChild(actions); container.appendChild(row);
      }
    }
    manageProfile(record) {
      this.returnFocus = document.activeElement;
      this.makeDialog(this.text(record ? "编辑 SSH 主机" : "添加 SSH 主机", record ? "Edit SSH host" : "Add SSH host"));
      this.form(record);
    }
    reconnect(record) {
      this.returnFocus = document.activeElement;
      this.makeDialog(this.text("连接 SSH 主机", "Connect to SSH host"));
      const generation = ++this.seq, p = record.config;
      this.profile = record;
      const form = node("form", "ssh-form");
      form.appendChild(node("code", "ssh-fingerprint ssh-wide", this.address(record)));
      if (p.auth_method !== "password") form.appendChild(node("p", "ssh-note", this.text(`使用已保存的本机私钥：${p.identity_file}`, `Saved local identity file: ${p.identity_file}`)));
      const credential = this.field(form, p.auth_method === "password" ? this.text("登录密码", "Login password") : this.text("私钥口令（不是登录密码）", "Key passphrase (not the login password)"), "credential", "", "password");
      const credentialRow = credential.closest("label"); credentialRow.classList.add("ssh-wide");
      let manualCredential = false;
      credential.required = false; credential.disabled = true; credentialRow.hidden = true;
      form.appendChild(node("p", "ssh-note", this.text("默认从系统保险库读取已保存凭据，本地更新 App 后仍可复用。App 专用私钥的随机口令无需手动输入。", "Saved credentials are read from secure storage and reused after local App updates. App-managed keys do not need their random passphrase entered manually.")));
      const home = knownHome(p.install_path);
      if (home) this.runtimeWarning(form, home, () => this.form(record, true));
      form.appendChild(node("p", "ssh-note", this.text("本次只认证，不重新保存主机配置。需要修改主机、私钥或运行目录时请选择编辑。", "Authenticate only; this does not re-save the host profile. Use Edit to change the host, identity file or runtime directory.")));
      const actions = node("div", "ssh-actions"), submit = node("button", "ssh-primary", this.text("使用已保存凭据连接", "Connect with saved credentials")); submit.type = "submit"; submit.disabled = !!home;
      const override = node("button", "text-btn", this.text("改用其他凭据", "Use different credentials")); override.type = "button";
      override.addEventListener("click", () => {
        if (this.busy) return;
        manualCredential = !manualCredential; credential.value = ""; credential.disabled = !manualCredential; credentialRow.hidden = !manualCredential;
        override.textContent = manualCredential ? this.text("改用已保存凭据", "Use saved credentials") : this.text("改用其他凭据", "Use different credentials");
        submit.textContent = manualCredential ? this.text("使用输入的凭据连接", "Connect with entered credentials") : this.text("使用已保存凭据连接", "Connect with saved credentials");
        if (manualCredential) credential.focus(); else submit.focus();
      });
      actions.append(submit, override, this.button(this.text("编辑主机设置", "Edit host settings"), () => this.form(record)), this.button(this.text("返回", "Back"), () => this.back())); form.appendChild(actions);
      form.addEventListener("submit", event => {
        event.preventDefault();
        if (generation !== this.seq || home) return;
        this.action(async () => {
          let secret = manualCredential ? credential.value : ""; credential.value = "";
          this.clearSecret = () => { secret = ""; };
          await this.connect(record, secret);
        });
      });
      this.body.appendChild(form); submit.focus();
    }
    runtimeHome(status, record) {
      const native = cleanPath(status.install?.native_path);
      return native ? knownHome(native.slice(0, native.lastIndexOf("/"))) : knownHome(record?.config.install_path);
    }
    async findProfile(status) {
      const profiles = await this.api("/api/ssh/profiles");
      return (profiles || []).find(p => p.id === status.profile_id) || null;
    }
    runtimeWarning(container, home, edit) {
      const box = node("div", "ssh-warning ssh-wide"); box.setAttribute("role", "status");
      box.appendChild(node("p", "ssh-note", this.text(`运行目录设为整个家目录 ${home}，会使 HOME 全部成为私有区域，无法选择项目。请改用 ${home}/.botsteam-remote。不会自动保存、移动或删除文件，也不会断开或重连当前连接。`, `Using the entire account home ${home} as the runtime directory makes all of HOME private, blocking project selection. Use ${home}/.botsteam-remote instead. Nothing is saved, moved or deleted automatically; the current connection is not disconnected or reconnected.`)));
      if (edit) box.appendChild(this.button(this.text("编辑运行目录", "Edit runtime directory"), edit));
      container.appendChild(box); return box;
    }
    showRuntimeWarning(status, record, home) {
      this.body.replaceChildren(); this.error.textContent = "";
      this.runtimeWarning(this.body, home, async () => {
        const generation = this.seq, current = record || await this.findProfile(status);
        if (generation !== this.seq) return;
        if (!current) throw new Error(this.text("无法读取原主机配置，请在设置中刷新后编辑。", "The original host profile is unavailable. Refresh in Settings to edit it."));
        this.form(current, true);
      });
      this.body.appendChild(this.button(this.text("返回主机列表", "Back to hosts"), () => this.locationConfig ? this.locations() : this.back()));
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
        this.body.appendChild(node("p", "ssh-note", this.text("连接主机无需选择文件夹，新建或打开工程时再选择目录。密码与口令认证成功后自动安全保存，私钥内容不保存。", "Connect without choosing a folder; choose one later when creating or opening a project. Passwords and passphrases are saved securely after authentication; private key contents are not saved.")));
        const unknown = data.executions.filter(x => x.state === "unknown" || (x.state === "cleaned" && x.local_unsettled));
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
      const box = this.section(this.text("待核验与收尾的远端 Run", "Remote Runs awaiting reconciliation"), this.text("SSH 是否连接与旧 Run 是否已清理是两件事。清理未确认时主机会保持隔离；只核验匹配的清理回执，不重放旧命令。若回执仍缺失，可稍后重试，或在远端亲自核实后明确记录人工确认。文件与命令副作用不会回滚。", "SSH connectivity and old Run cleanup are separate. Unconfirmed cleanup keeps the host quarantined. Only matching cleanup receipts are checked; old commands are never replayed. If proof is missing, retry later or explicitly record your own verification on the host. File and command side effects are not rolled back."));
      for (const row of rows) {
        const item = node("div", "ssh-row");
        item.appendChild(node("code", "ssh-fingerprint", `${row.run_id} · ${row.workspace?.canonical_root || ""}`));
        const ready = connections.some(c => c.stage === "ready" && c.authority_id === row.authority_id);
        const reconcile = this.button(this.text("读取清理回执", "Read cleanup receipt"), async () => { await this.api(`/api/ssh/executions/${encodeURIComponent(row.run_id)}/reconcile`, { method: "POST", body: {} }); if (generation === this.seq) await this.open(this.target); }, true);
        reconcile.disabled = !ready;
        reconcile.title = ready ? "" : this.text("请先重新连接同一主机", "Reconnect the same host first");
        item.appendChild(reconcile);
        if (row.state === "cleaned") {
          item.appendChild(node("p", "ssh-note", this.text("远端已有清理记录，本地 Run 尚未收尾；需重新核验回执。", "Remote cleanup was recorded, but the local Run is unfinished; revalidate its receipt.")));
          box.appendChild(item);
          continue;
        }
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
    form(record, editRuntime = false) {
      clearTimeout(this.timer); const generation = ++this.seq;
      this.clearSecret?.(); this.clearSecret = null;
      for (const input of this.body.querySelectorAll('input[type="password"]')) input.value = "";
      const p = record?.config || {}; let currentRecord = record;
      this.body.replaceChildren(); this.error.textContent = "";
      const form = node("form", "ssh-form"), address = this.field(form, this.text("SSH 地址", "SSH address"), "address", record ? this.address(record) : "");
      address.closest("label").classList.add("ssh-wide"); address.placeholder = "user@host.example.com:22"; address.required = true;
      const details = node("details", "ssh-disclosure"), advanced = node("div", "ssh-form");
      details.open = !!editRuntime;
      advanced.addEventListener("invalid", () => { details.open = true; }, true);
      details.append(node("summary", "", this.text("高级：名称、地址、系统与运行目录", "Advanced: label, address, system & runtime paths")), advanced);
      const label = this.field(advanced, this.text("名称（可选）", "Label (optional)"), "label", p.label), hostname = this.field(advanced, this.text("主机", "Host"), "hostname", p.hostname);
      const user = this.field(advanced, this.text("用户", "User"), "user", p.user), port = this.field(advanced, this.text("端口", "Port"), "port", String(p.port || 22), "number");
      port.min = "1"; port.max = "65535"; port.required = hostname.required = user.required = true;
      const auth = this.choice(form, this.text("认证方式", "Authentication"), "auth_method", [["key", this.text("私钥文件", "Private key file")], ["password", this.text("密码", "Password")]], p.auth_method || "key");
      const credential = this.field(form, this.text("口令 / 密码（认证成功后自动安全保存；可留空使用已保存项）", "Passphrase / password (saved securely after authentication; blank uses saved)"), "credential", "", "password");
      const identity = this.field(form, this.text("本机私钥绝对路径", "Absolute local private key path"), "identity_file", p.identity_file);
      const pick = this.button(this.text("选择私钥文件…", "Choose private key…"), async () => {
        const bridge = window.webkit?.messageHandlers?.chooseSSHIdentityFile;
        if (!bridge) throw new Error(this.text("当前环境没有原生文件选择器，请手动输入本机绝对路径。", "No native file picker here; enter the absolute local path."));
        const result = await bridge.postMessage({});
        if (generation === this.seq && !result?.cancelled && result?.path) identity.value = result.path;
      });
      pick.classList.add("ssh-pick"); form.appendChild(pick);
      const syncAuth = () => { const key = auth.value === "key"; identity.closest("label").hidden = !key; identity.required = key; pick.hidden = !key; credential.required = false; credential.value = ""; };
      auth.addEventListener("change", syncAuth); syncAuth();
      let compactEdited = false;
      address.addEventListener("input", () => {
        compactEdited = true;
        try { const parsed = this.parseAddress(address.value); user.value = parsed.user; hostname.value = parsed.hostname; port.value = String(parsed.port); updatePaths(); } catch { /* Validate the complete address on submit. */ }
      });
      for (const input of [user, hostname, port]) input.addEventListener("input", () => { address.value = this.address({ config: { user: user.value.trim(), hostname: hostname.value.trim(), port: port.value } }); compactEdited = false; });
      const os = this.choice(advanced, this.text("远端系统（连接后核验）", "Remote OS (verified after connect)"), "os", [["linux", "Linux"], ["darwin", "macOS"], ["windows", "Windows"]], p.os || "linux");
      const arch = this.choice(advanced, this.text("远端架构", "Remote architecture"), "arch", [["amd64", "x64 / amd64"], ["arm64", "arm64"]], p.arch || "amd64");
      const shell = this.choice(advanced, this.text("服务端默认 Shell", "Server default shell"), "shell", [["posix", "POSIX"], ["powershell", "PowerShell"], ["cmd", "Windows cmd"]], p.shell || "posix");
      os.addEventListener("change", () => { shell.value = os.value === "windows" ? "powershell" : "posix"; updatePaths(); });
      const installBox = node("fieldset", "ssh-advanced");
      installBox.appendChild(node("legend", "", this.text("远端工具安装目录（非工程目录，批准后自动创建）", "Remote tool installation directory (not a project folder; created after approval)")));
      const install = this.field(installBox, this.text("原生绝对路径", "Native absolute path"), "install_path", p.install_path);
      const sftp = this.field(installBox, this.text("同一目录的 SFTP 路径", "SFTP path of the same directory"), "sftp_path", p.sftp_path);
      install.required = sftp.required = true;
      let automaticInstall = !p.install_path, automaticSFTP = !p.sftp_path;
      const homeHint = node("p", "ssh-note");
      const updatePaths = () => {
        const home = homeFor(user.value.trim(), os.value);
        const value = home ? `${home}/.botsteam-remote` : "";
        if (automaticInstall) install.value = value;
        if (automaticSFTP) sftp.value = install.value;
        install.placeholder = sftp.placeholder = value;
        homeHint.textContent = home ? this.text("连接主机无需选择工程目录。高级设置中的路径仅用于安装远端工具；新建或打开工程时再选择文件夹。", "No project folder is needed to connect. Paths in Advanced are only for installing remote tools; choose a folder later when creating or opening a project.") : this.text("填写登录用户名后自动设置工具安装目录，无需选择工程目录。", "Enter the login user to fill the tool installation directory; no project folder is needed.");
        updateHomeWarning();
      };
      const warning = node("div", "ssh-wide");
      const updateHomeWarning = () => {
        warning.replaceChildren();
        const home = knownHome(install.value);
        if (!home) return;
        const box = this.runtimeWarning(warning, home);
        box.appendChild(this.button(this.text(`仅将表单改为 ${home}/.botsteam-remote`, `Update form only to ${home}/.botsteam-remote`), () => {
          install.value = `${home}/.botsteam-remote`;
          sftp.value = `${cleanPath(sftp.value) || home}/.botsteam-remote`;
          automaticInstall = automaticSFTP = false; updateHomeWarning();
        }, true));
      };
      user.addEventListener("input", updatePaths);
      install.addEventListener("input", () => { automaticInstall = !install.value.trim(); if (automaticSFTP && os.value !== "windows") sftp.value = install.value; updateHomeWarning(); });
      sftp.addEventListener("input", () => { automaticSFTP = !sftp.value.trim(); });
      updatePaths(); form.append(homeHint, warning);
      advanced.append(installBox, node("p", "ssh-note", this.text("内置 Go SSH/SFTP，不依赖本机 OpenSSH、WSL 或 Node。主要支持 Linux amd64 / arm64，服务端需启用 exec、SFTP 并允许私有目录执行；Windows 远端执行暂不支持。", "Built-in Go SSH/SFTP; no local OpenSSH, WSL or Node. Linux amd64 / arm64 is the main target, requiring exec, SFTP and an executable private directory. Remote Windows execution is not yet supported.")));
      form.append(details, node("p", "ssh-note", this.text("不扫描 ~/.ssh，不读取 ssh_config 或 agent。认证成功后自动保存密码；安全存储不可用时仅当前会话使用。主机指纹变化时不会发送保存的密码。", "No ~/.ssh scanning, ssh_config or agent. Successful passwords are saved automatically; unavailable secure storage falls back to this session only. Saved passwords are not sent if the host key changes.")));
      const feedback = node("p", "ssh-note"); feedback.setAttribute("role", "status"); form.appendChild(feedback);
      const actions = node("div", "ssh-actions"), submit = node("button", "ssh-primary", this.text("保存并连接", "Save & connect")), save = node("button", "text-btn", this.text("仅保存", "Save only"));
      submit.type = save.type = "submit"; submit.value = "connect"; save.value = "save";
      actions.append(submit, save, this.button(this.text("返回", "Back"), () => this.back())); form.appendChild(actions);
      form.addEventListener("submit", event => {
        event.preventDefault();
        if (generation !== this.seq) return;
        const shouldConnect = event.submitter?.value !== "save";
        let parsed;
        try { parsed = this.parseAddress(compactEdited || address.value.trim() ? address.value : this.address({ config: { user: user.value.trim(), hostname: hostname.value.trim(), port: port.value } })); }
        catch (error) { this.error.textContent = error.message; return; }
        user.value = parsed.user; hostname.value = parsed.hostname; port.value = String(parsed.port); updatePaths();
        if (knownHome(install.value)) { details.open = true; this.error.textContent = this.text("请先将运行目录改为 HOME 下的 .botsteam-remote 子目录。", "First change the runtime directory to the .botsteam-remote subdirectory of HOME."); return; }
        this.action(async () => {
          const config = { label: label.value.trim() || this.address({ config: parsed }), hostname: hostname.value.trim(), user: user.value.trim(), port: Number(port.value), os: os.value, arch: arch.value, shell: shell.value, auth_method: auth.value, identity_file: auth.value === "key" ? identity.value.trim() : "", install_path: install.value.trim(), sftp_path: sftp.value.trim() };
          let secret = credential.value; credential.value = "";
          this.clearSecret = () => { secret = ""; };
          const saved = await this.api("/api/ssh/profiles", { method: "POST", body: { id: currentRecord?.id || "", revision: currentRecord?.revision || 0, config } });
          if (generation !== this.seq) return;
          currentRecord = saved; this.profile = saved;
          feedback.textContent = this.text("主机配置已保存。", "Host settings saved.");
          if (!shouldConnect) { this.clearSecret?.(); this.clearSecret = null; return; }
          const connections = await this.api("/api/ssh/connections");
          if (generation !== this.seq) return;
          const active = (connections || []).find(c => c.profile_id === saved.id && ![...TERMINAL, "lost"].includes(c.stage));
          if (active) { this.clearSecret?.(); this.clearSecret = null; this.watch(active); return; }
          await this.connect(saved, secret);
        });
      });
      this.body.appendChild(form); address.focus();
    }
    async connect(saved, secret) {
      const generation = this.seq;
      const request = this.api("/api/ssh/connections", { method: "POST", body: { profile_id: saved.id, profile_revision: saved.revision, credential: secret } });
      secret = ""; this.clearSecret?.(); this.clearSecret = null;
      const status = await request;
      if (generation !== this.seq) return;
      this.profile = saved;
      this.watch(status);
    }
    watch(status) {
      clearTimeout(this.timer); this.connection = status; this.renderStatus(status);
      if (!TERMINAL.includes(status.stage) && status.stage !== "ready") this.poll(this.seq, status.id);
    }
    async approve(status, route, body) {
      clearTimeout(this.timer); const generation = ++this.seq;
      try {
        await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/${route}`, { method: "POST", body });
        if (generation !== this.seq) return;
        const current = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}`);
        if (generation === this.seq) this.watch(current);
      } catch (error) { if (generation === this.seq) this.poll(generation, status.id); throw error; }
    }
    poll(generation, id) {
      clearTimeout(this.timer);
      this.timer = setTimeout(async () => {
        try {
          const status = await this.api(`/api/ssh/connections/${encodeURIComponent(id)}`);
          if (generation !== this.seq) return;
          const changed = JSON.stringify({ ...status, install: status.install?.manifest_hash }) !== JSON.stringify({ ...this.connection, install: this.connection?.install?.manifest_hash });
          this.connection = status;
          if (changed) { this.watch(status); return; }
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
      if (status.credential_state) this.body.appendChild(node("p", "ssh-note", status.credential_state === "saved" ? this.text("凭据已安全保存。", "Credential saved securely.") : status.credential_state === "forgotten" ? this.text("凭据已删除，本次认证不会重新保存。", "Credentials were forgotten; this authentication will not save them again.") : this.text("安全存储不可用：凭据仅保留当前 App 会话。", "Secure storage unavailable: credential retained for this App session only.")));
      if (status.challenge && status.stage === "awaiting_host_key") {
        const c = status.challenge, box = this.section(this.text("核对主机指纹", "Verify the host key"), this.text("请通过可信渠道（例如主机管理员或控制台）核对完整指纹。SSH 登录成功不等于信任项目。", "Compare the full fingerprint through a trusted channel (host admin or console). SSH login is not project trust."));
        box.append(node("p", "ssh-note", `${c.target} · ${c.algorithm}`), node("code", "ssh-fingerprint", c.fingerprint));
        box.appendChild(this.button(this.text("我已通过可信渠道核对完整指纹，信任并继续", "I verified the full fingerprint through a trusted channel — trust & continue"), () => this.approve(status, "trust", { attempt_id: c.attempt_id, challenge_id: c.challenge_id, fingerprint: c.fingerprint, accept: true }), true));
      }
      if (status.stage === "blocked") this.body.appendChild(node("p", "ssh-note", this.text("主机指纹与已信任记录不一致或已被撤销。这里不提供绕过；请独立核实主机后在信任记录中处理。", "The host key differs from the pinned record or was revoked. No bypass is offered here; verify the host independently and manage the trust record.")));
      if (status.stage === "awaiting_install" && status.install) {
        const plan = status.install, box = this.section(this.text("安装远端工具 helper", "Install remote tool helper"), this.text("确认后只在下列私有目录安装并回读校验小型 helper。Pi、模型调用与 Provider 密钥留在当前 App，不下载或安装远端 Pi。缺失的最后一级目录会自动创建；不修改已有权限、不安装项目依赖。同版本以后连接直接复用。", "Installs and verifies only the small helper in this private directory. Pi, model calls and Provider keys stay in this App; no remote Pi download or installation. A missing final directory is created automatically; existing permissions and project dependencies are unchanged. Later connections reuse this release."));
        box.append(node("p", "ssh-note", plan.native_path));
        const details = node("details", "ssh-disclosure");
        details.append(node("summary", "", this.text("平台与校验详情", "Platform & verification details")), node("code", "ssh-fingerprint", `${plan.platform}\nhelper SHA256 ${plan.helper_sha256}`)); box.appendChild(details);
        box.appendChild(this.button(this.text("同意此安装计划", "Approve this install plan"), () => this.approve(status, "install", { manifest_hash: plan.manifest_hash, platform: plan.platform }), true));
      }
      if (status.stage === "ready") this.renderReady(status);
      if (["lost", "error", "blocked"].includes(status.stage)) {
        this.body.appendChild(node("p", "ssh-note", this.text("聊天、草稿与历史仍保留。重连不会重放旧任务；清理未确认的 Run 继续隔离。", "Chats, drafts and history remain. Reconnecting never replays work; Runs without confirmed cleanup stay quarantined.")));
        const detected = /remote_platform_mismatch: host reports (linux|darwin)\/(amd64|arm64)/.exec(status.reason || "");
        if (detected) {
          const name = `${detected[1] === "darwin" ? "macOS" : "Linux"} ${detected[2] === "amd64" ? "x64" : "arm64"}`;
          this.body.appendChild(node("p", "ssh-note", this.text(`远端实际是 ${name}，与主机配置的系统/架构不一致，未安装任何文件。`, `The host is actually ${name}, which differs from the configured OS/architecture. Nothing was installed.`)));
          this.body.appendChild(this.button(this.text(`改为 ${name} 并编辑`, `Switch to ${name} and edit`), async () => {
            const generation = this.seq, record = await this.findProfile(status);
            if (generation !== this.seq) return;
            if (!record) throw new Error(this.text("无法读取原主机配置，请在设置中刷新后编辑。", "The original host profile is unavailable. Refresh in Settings to edit it."));
            const config = { ...record.config, os: detected[1], arch: detected[2] };
            // A path that was only the old OS default is recomputed for the new OS.
            const oldDefault = `${homeFor(record.config.user || "", record.config.os)}/.botsteam-remote`;
            if (cleanPath(config.install_path) === oldDefault) config.install_path = "";
            if (cleanPath(config.sftp_path) === oldDefault) config.sftp_path = "";
            this.form({ ...record, config }, true);
          }, true));
        }
        if (/private_install_base_is_account_home/.test(status.reason || "")) this.body.appendChild(this.button(this.text("编辑运行目录", "Edit runtime directory"), async () => {
          const generation = this.seq, record = await this.findProfile(status);
          if (generation !== this.seq) return;
          if (!record) throw new Error(this.text("无法读取原主机配置，请在设置中刷新后编辑。", "The original host profile is unavailable. Refresh in Settings to edit it."));
          this.form(record, true);
        }));
        this.body.appendChild(this.button(this.text("返回连接列表", "Back to connections"), () => this.back()));
      }
      if (status.stage === "disconnected") this.body.appendChild(this.button(this.text("返回连接列表", "Back to connections"), () => this.back()));
      if (!["disconnected", "error", "blocked"].includes(status.stage)) this.body.appendChild(this.button(this.text("断开连接…", "Disconnect…"), () => this.disconnect(status)));
      if (status.stage === "ready") this.body.append(this.button(this.text("完成", "Done"), () => this.close(), true), this.button(this.text("返回连接列表", "Back to connections"), () => this.back()));
    }
    renderReady(status) {
      const generation = this.seq;
      try { this.options.onReady?.(status); } catch { /* view refresh only */ }
      this.body.appendChild(node("p", "ssh-note", this.text("SSH 已连接，无需现在选择文件夹。新建或打开工程时再选择远端目录；关闭窗口不会断开连接。", "SSH connected. No folder is needed now. Choose a remote folder later when creating or opening a project; closing this window keeps the connection alive.")));
      this.body.appendChild(node("p", "ssh-note", this.text("SSH 就绪不等于信任项目：远端文件与 Shell 仍按项目权限逐项授权；这不是操作系统沙箱。", "SSH ready is not project trust: remote file and shell actions still follow project permissions. This is not an OS sandbox.")));
      this.body.appendChild(node("p", "ssh-note", this.text("模型调用留在当前 App，Provider 密钥不发送到 SSH 主机；仅项目文件操作与命令在远端执行。", "Model calls stay in this App; Provider keys are not sent to the SSH host. Only project file operations and commands run remotely.")));
      this.body.appendChild(this.button(this.text("删除此主机已保存的密码…", "Forget saved passwords for this host…"), async () => {
        if (!window.confirm(this.text("删除登录密码、sudo 密码和当前私钥口令？不会断开现有 SSH 连接。若已设置免密登录，之后需要改回密码登录。", "Forget the login password, sudo password and current key passphrase? The live SSH connection will remain. If passwordless login is set up, switch the host back to password login afterwards."))) return;
        await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/forget-credentials`, { method: "POST", body: {} });
        this.options.notice?.(this.text("已删除保存的凭据。", "Saved credentials deleted."));
      }));
      const keySlot = node("div", "ssh-slot"); this.body.appendChild(keySlot);
      this.offerKeySetup(status, generation, keySlot).catch(() => { /* optional offer only */ });
      // A reconnect is when a quarantined Run's cleanup receipt becomes readable.
      const slot = node("div", "ssh-slot"); this.body.appendChild(slot);
      this.reconcileReady(status, generation, slot).catch(error => { if (generation === this.seq) this.error.textContent = error.message; });
    }
    // Passwordless login, like ssh-copy-id but with an app-owned key: Go adds one
    // public-key line on the host, proves a key-only login, then switches the
    // profile. Only offered for password profiles on a live connection.
    async offerKeySetup(status, generation, slot) {
      const record = this.profile?.id === status.profile_id ? this.profile : await this.findProfile(status);
      if (generation !== this.seq || !record || record.config?.auth_method !== "password") return;
      const box = node("section", "ssh-section");
      box.append(node("h3", "", this.text("免密登录（推荐）", "Passwordless login (recommended)")), node("p", "ssh-note", this.text("在远端 ~/.ssh/authorized_keys 添加一行本 App 专用公钥（ed25519）。之后断线重连、任务自动重连都不再需要密码，保存的 SSH 密码会被删除。私钥只保存在本机 App 数据目录，并用保存在系统安全存储（macOS 钥匙串或 Windows 系统凭据保护）中的随机口令加密；安全存储不可用时不会创建私钥。撤销：删除远端以 botsteam- 结尾的那一行。", "Adds one App-only public key (ed25519) to ~/.ssh/authorized_keys on the host. Reconnects and automatic task reconnects then need no password, and the saved SSH password is deleted. The private key stays in this App's data folder, encrypted with a random passphrase kept in the system's secure storage (Keychain on macOS, the system credential protection on Windows); no key is created if secure storage is unavailable. To revoke, delete the line ending in botsteam-… on the host.")));
      box.appendChild(this.button(this.text("设置免密登录", "Set up passwordless login"), async () => {
        const result = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/setup-key`, { method: "POST", body: { profile_id: record.id, profile_revision: record.revision } });
        if (generation !== this.seq) return;
        if (result?.profile) this.profile = result.profile;
        const done = [node("p", "ssh-note", this.text(`免密登录已启用并验证（${result?.authorized_keys === "present" ? "远端已有此公钥" : "已写入远端公钥"}）。密钥指纹：${result?.key_fingerprint || ""}`, `Passwordless login is enabled and verified (${result?.authorized_keys === "present" ? "key already on host" : "key added on host"}). Key fingerprint: ${result?.key_fingerprint || ""}`))];
        if (result && !result.key_encrypted) done.push(node("p", "ssh-error", this.text("沿用了此前已存在的未加密兼容私钥（仅本机账号可读）。新创建的私钥始终加密。", "Reused an existing unencrypted compatible key (readable only by your account on this computer). Newly created keys are always encrypted.")));
        slot.replaceChildren(...done);
        this.options.notice?.(this.text("已设置 SSH 免密登录。", "SSH passwordless login set up."));
      }, true));
      slot.appendChild(box);
    }
    async reconnectProfile(id) {
      const record = ((await this.api("/api/ssh/profiles")) || []).find(p => p.id === id);
      if (!record) { this.options.notice?.(this.text("找不到对应的 SSH 主机，请在设置中检查。", "The SSH host for this project was not found; check Settings."), true); return; }
      this.reconnect(record);
    }
    async reconcileReady(status, generation, slot) {
      if (!status.authority_id) return;
      const connectionKey = JSON.stringify([status.id, status.epoch]);
      if (this.receiptConnection !== connectionKey) { this.receiptConnection = connectionKey; this.receiptChecks.clear(); }
      const rows = await this.api("/api/ssh/executions");
      const pending = (rows || []).filter(x => (x.state === "unknown" || (x.state === "cleaned" && x.local_unsettled)) && x.authority_id === status.authority_id);
      if (generation !== this.seq || !pending.length) return;
      const liveKeys = new Set(pending.map(row => JSON.stringify([status.id, status.epoch, row.run_id, row.epoch])));
      for (const key of this.receiptChecks.keys()) if (!liveKeys.has(key)) this.receiptChecks.delete(key);
      slot.appendChild(node("p", "ssh-note", this.text("SSH 已连接，正在核验旧 Run 的清理回执；不会重放命令…", "SSH connected; checking old Run cleanup receipts without replaying commands…")));
      const unresolved = []; let recovered = 0;
      for (const row of pending) {
        if (generation !== this.seq) return;
        const key = JSON.stringify([status.id, status.epoch, row.run_id, row.epoch]);
        let check = this.receiptChecks.get(key);
        // One automatic attempt per current fenced connection/Run; discard
        // settled rows instead of imposing a cumulative retry/usage quota.
        if (!check) {
          check = this.api(`/api/ssh/executions/${encodeURIComponent(row.run_id)}/reconcile`, { method: "POST", body: {} }).then(data => data?.status === "engine_verified_receipt", () => false);
          this.receiptChecks.set(key, check);
        }
        if (check && await check) recovered++; else unresolved.push(row);
      }
      if (generation !== this.seq) return;
      slot.replaceChildren();
      if (recovered) {
        slot.appendChild(node("p", "ssh-note", this.text(`已核验并收尾 ${recovered} 个旧 Run；未重放命令，也未验证原任务结果。`, `${recovered} old Run(s) reconciled; commands were not replayed and original results remain unverified.`)));
        try { this.options.onReady?.(status); } catch { /* view refresh only */ }
      }
      if (unresolved.length) {
        const body = this.body; this.body = slot;
        try { this.renderUnknown(unresolved, [status]); } finally { this.body = body; }
      }
    }
    async directories(status, path) {
      clearTimeout(this.timer); const generation = ++this.seq;
      const target = this.target ? { ...this.target } : null;
      const back = () => this.locationConfig ? this.locations() : this.back();
      this.body.replaceChildren(node("p", "ssh-note", this.text("正在读取远端目录…", "Loading remote folders…")));
      this.error.textContent = "";
      let record = null;
      try { record = await this.findProfile(status); } catch { /* Status may still identify an invalid runtime when profiles are unavailable. */ }
      if (generation !== this.seq) return;
      const home = this.runtimeHome(status, record);
      if (home) { this.showRuntimeWarning(status, record, home); return; }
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
