// Go owns SSH identity, trust, install, runtime and quarantine. This view only
// renders real API state and sends explicit user decisions; it never executes a
// shell, stores credentials, or simulates connection progress.
(function () {
  "use strict";
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls || ""; if (text !== undefined) el.textContent = text; return el; };
  const remote = p => p?.workspace?.kind === "ssh";
  const root = p => remote(p) ? p.workspace.canonical_root : (p?.root_path || "");
  const mb = bytes => `${(bytes / 1048576).toFixed(1)} MB`;
  const TERMINAL = ["error", "blocked", "disconnected"];

  class Remote {
    constructor(options) { this.options = options; this.seq = 0; this.connection = null; this.timer = null; this.busy = false; }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    async api(path, options) {
      const response = await this.options.api(path, options);
      let data = null;
      try { data = await response.json(); } catch { data = null; }
      if (!response.ok) throw new Error(data?.error || `HTTP ${response.status}`);
      return data;
    }
    makeDialog(title) {
      this.close(false);
      const generation = ++this.seq;
      this.dialog = node("dialog", "ssh-dialog");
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
      clearTimeout(this.timer); this.timer = null; this.seq++;
      if (this.dialog) {
        for (const input of this.dialog.querySelectorAll('input[type="password"]')) input.value = "";
        this.dialog.remove(); this.dialog = null;
      }
      this.busy = false;
      if (restore) this.returnFocus?.focus?.();
    }
    button(label, action, primary = false) {
      const b = node("button", primary ? "ssh-primary" : "text-btn", label);
      b.type = "button"; b.addEventListener("click", () => this.action(action));
      return b;
    }
    entry(label, action) { const b = this.button(label, action); b.classList.add("ssh-entry"); return b; }
    async action(fn) {
      if (this.busy) return;
      this.busy = true;
      if (this.dialog) this.dialog.setAttribute("aria-busy", "true");
      if (this.error) this.error.textContent = "";
      try { await fn(); }
      catch (error) { if (this.error) this.error.textContent = error.message; else this.options.notice(error.message, true); }
      finally { this.busy = false; this.dialog?.removeAttribute("aria-busy"); }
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

    // ---------- entry ----------
    async open(target = null) {
      this.target = target; this.returnFocus = document.activeElement;
      const generation = this.makeDialog(this.text("SSH 工作区", "SSH workspaces"));
      this.body.appendChild(node("p", "ssh-note", this.text("macOS / Windows / Linux 客户端均使用内置 Go SSH/SFTP，不依赖本机 OpenSSH、WSL 或 Node。主要支持 Linux VPS（amd64 / arm64，POSIX）；服务端需启用 exec、SFTP，并允许私有目录执行。Windows 远端执行暂不支持。", "macOS / Windows / Linux clients use built-in Go SSH/SFTP: no local OpenSSH, WSL or Node. Linux VPS (amd64 / arm64, POSIX) is the main target; the server needs exec, SFTP and an executable private directory. Remote Windows execution is not yet supported.")));
      try {
        const [connections, executions, profiles] = await Promise.all([this.api("/api/ssh/connections"), this.api("/api/ssh/executions"), this.api("/api/ssh/profiles")]);
        if (generation !== this.seq) return;
        const unknown = (executions || []).filter(x => x.state === "unknown");
        if (unknown.length) this.renderUnknown(unknown, connections || []);
        if ((connections || []).length) {
          const box = this.section(this.text("当前连接", "Active connections"));
          for (const c of connections) box.appendChild(this.entry(`${c.profile_label || c.profile_id} · ${this.stageLabel(c.stage)}`, () => this.watch(c)));
        }
        const box = this.section(this.text("已保存的连接", "Saved connections"), this.text("只保存主机、用户、端口、私钥路径与安装路径；口令、密码、私钥内容从不保存。", "Only host, user, port, key path and install paths are saved. Passphrases, passwords and key contents never are."));
        for (const record of profiles || []) {
          const p = record.config;
          box.appendChild(this.entry(`${p.label || record.id} · ${p.user}@${p.hostname}:${p.port || 22}`, () => this.form(record)));
        }
        box.appendChild(this.button(this.text("＋ 新建连接", "＋ New connection"), () => this.form(null), true));
        this.hasEntries = !!((profiles || []).length || (connections || []).length || unknown.length);
        if (!this.hasEntries) this.form(null);
      } catch (error) { if (generation === this.seq) this.error.textContent = error.message; }
    }
    stageLabel(stage) {
      return ({ verifying: this.text("验证主机", "Verifying"), awaiting_host_key: this.text("待核对指纹", "Fingerprint check"), authenticating: this.text("认证中", "Authenticating"), checking: this.text("核验环境", "Checking"),
        awaiting_install: this.text("待同意安装", "Install approval"), installing: this.text("安装与校验", "Installing"), ready: this.text("就绪", "Ready"), lost: this.text("连接中断", "Connection lost"),
        error: this.text("失败", "Failed"), blocked: this.text("安全阻断", "Blocked"), disconnected: this.text("已断开", "Disconnected") })[stage] || stage;
    }
    renderUnknown(rows, connections) {
      const box = this.section(this.text("清理未确认的远端 Run", "Remote Runs with unconfirmed cleanup"), this.text("连接中断后无法证明远端进程已停止。该主机已隔离：不能新建远端任务。重连后可读取 helper 的清理回执；只有回执确认或你在主机上亲自核实后才解除。文件与命令副作用不会回滚。", "After a lost connection, remote process exit is unproven. The host is quarantined: no new remote tasks. After reconnecting, the helper's cleanup receipt can be read; only a confirmed receipt or your own verification on the host clears it. File and command side effects are not rolled back."));
      for (const row of rows) {
        const item = node("div", "ssh-row");
        item.appendChild(node("code", "ssh-fingerprint", `${row.run_id} · ${row.workspace?.canonical_root || ""}`));
        const ready = connections.some(c => c.stage === "ready" && c.authority_id === row.authority_id);
        const reconcile = this.button(this.text("读取清理回执", "Read cleanup receipt"), async () => { await this.api(`/api/ssh/executions/${encodeURIComponent(row.run_id)}/reconcile`, { method: "POST", body: {} }); await this.open(this.target); }, true);
        reconcile.disabled = !ready;
        reconcile.title = ready ? "" : this.text("请先重新连接同一主机", "Reconnect the same host first");
        item.appendChild(reconcile);
        this.confirmButton(item, this.text("我已在远端主机上亲自确认该 Run 的进程已全部结束（记录为人工确认，不是引擎验证）", "I personally verified on the host that this Run's processes have exited (recorded as manual, not engine-verified)"), this.text("人工确认已清理", "Acknowledge manual cleanup"), async () => {
          await this.api(`/api/ssh/executions/${encodeURIComponent(row.run_id)}/acknowledge-cleanup`, { method: "POST", body: { epoch: row.epoch, verified_externally: true } });
          await this.open(this.target);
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
      clearTimeout(this.timer);
      const p = record?.config || {};
      this.body.replaceChildren(); this.error.textContent = "";
      const form = node("form", "ssh-form");
      const label = this.field(form, this.text("名称", "Label"), "label", p.label), hostname = this.field(form, this.text("主机", "Host"), "hostname", p.hostname);
      const user = this.field(form, this.text("用户", "User"), "user", p.user), port = this.field(form, this.text("端口", "Port"), "port", String(p.port || 22), "number");
      port.min = "1"; port.max = "65535"; hostname.required = user.required = true;
      const os = this.choice(form, this.text("远端系统（连接后核验）", "Remote OS (verified after connect)"), "os", [["linux", "Linux"], ["darwin", "macOS"], ["windows", "Windows"]], p.os || "linux");
      const arch = this.choice(form, this.text("远端架构", "Remote architecture"), "arch", [["amd64", "x64 / amd64"], ["arm64", "arm64"]], p.arch || "amd64");
      const shell = this.choice(form, this.text("服务端默认 Shell", "Server default shell"), "shell", [["posix", "POSIX"], ["powershell", "PowerShell"], ["cmd", "Windows cmd"]], p.shell || "posix");
      os.addEventListener("change", () => { shell.value = os.value === "windows" ? "powershell" : "posix"; });
      const auth = this.choice(form, this.text("认证方式", "Authentication"), "auth_method", [["key", this.text("私钥文件", "Private key file")], ["password", this.text("密码（仅本次内存）", "Password (memory only)")]], p.auth_method || "key");
      const identity = this.field(form, this.text("本机私钥绝对路径（只在本机读取）", "Local private key path (read locally only)"), "identity_file", p.identity_file);
      const pick = this.button(this.text("选择私钥文件…", "Choose private key…"), async () => {
        const bridge = window.webkit?.messageHandlers?.chooseSSHIdentityFile;
        if (!bridge) throw new Error(this.text("当前环境没有原生文件选择器，请手动输入本机绝对路径。", "No native file picker here; enter the absolute local path."));
        const result = await bridge.postMessage({});
        if (!result?.cancelled && result?.path) identity.value = result.path;
      });
      pick.classList.add("ssh-pick"); form.appendChild(pick);
      const credential = this.field(form, this.text("私钥口令 / 登录密码（不保存）", "Key passphrase / login password (not saved)"), "credential", "", "password");
      const syncAuth = () => { const key = auth.value === "key"; identity.closest("label").hidden = !key; pick.hidden = !key; };
      auth.addEventListener("change", syncAuth); syncAuth();
      const advanced = node("fieldset", "ssh-advanced");
      advanced.appendChild(node("legend", "", this.text("远端私有安装目录（须已存在且仅本账号可访问）", "Remote private install directory (must exist, owner-only)")));
      const install = this.field(advanced, this.text("原生绝对路径", "Native absolute path"), "install_path", p.install_path);
      const sftp = this.field(advanced, this.text("同一目录的 SFTP 路径", "SFTP path of the same directory"), "sftp_path", p.sftp_path);
      install.placeholder = "/home/me/.botsteam-remote"; sftp.placeholder = "/home/me/.botsteam-remote";
      install.addEventListener("input", () => { if (!sftp.dataset.touched && os.value !== "windows") sftp.value = install.value; });
      sftp.addEventListener("input", () => { sftp.dataset.touched = "1"; });
      form.appendChild(advanced);
      form.appendChild(node("p", "ssh-note", this.text("不扫描 ~/.ssh、不读取 ssh_config 或 agent。口令/密码只在本次连接内存中；同账号进程或管理员仍可能读取进程内存。", "No ~/.ssh scanning, ssh_config or agent. Passphrases/passwords live only in this connection's memory; same-account processes or administrators can still read process memory.")));
      const actions = node("div", "ssh-actions"), submit = node("button", "ssh-primary", this.text("保存并连接", "Save & connect"));
      submit.type = "submit"; actions.appendChild(submit);
      if (this.hasEntries) actions.appendChild(this.button(this.text("返回", "Back"), () => this.open(this.target)));
      form.appendChild(actions);
      form.addEventListener("submit", event => {
        event.preventDefault();
        this.action(async () => {
          const generation = this.seq;
          const config = { label: label.value.trim(), hostname: hostname.value.trim(), user: user.value.trim(), port: Number(port.value), os: os.value, arch: arch.value, shell: shell.value, auth_method: auth.value, identity_file: auth.value === "key" ? identity.value.trim() : "", install_path: install.value.trim(), sftp_path: sftp.value.trim() };
          const saved = await this.api("/api/ssh/profiles", { method: "POST", body: { id: record?.id || "", revision: record?.revision || 0, config } });
          if (generation !== this.seq) return;
          // Kept only in this closure (memory) until the user continues or closes
          // the dialog; ensurePi may wait for an explicit download decision first.
          const secret = credential.value; credential.value = "";
          await this.ensurePi(`${config.os}/${config.arch}`, () => this.connect(saved, secret));
        });
      });
      this.body.appendChild(form);
      hostname.focus();
    }
    // The official archive is downloaded only after an explicit decision.
    async ensurePi(platform, next) {
      const archives = await this.api("/api/ssh/pi-archives"), asset = archives.assets.find(a => a.platform === platform);
      if (!asset) throw new Error(this.text("没有此平台的官方 Pi 资产。", "No official Pi asset for this platform."));
      if (asset.cached) return next();
      this.body.replaceChildren();
      const box = this.section(this.text(`下载官方 Pi v${archives.version}`, `Download official Pi v${archives.version}`), this.text("远端需要官方独立 Pi。只下载下列固定发布资产，大小与 SHA256 校验通过才会使用；不会从镜像或其它版本下载。", "The host needs the official standalone Pi. Only this pinned release asset is downloaded and used after size and SHA256 verification; no mirrors or other versions."));
      box.append(node("code", "ssh-fingerprint", `${asset.url}\n${mb(asset.bytes)} · SHA256 ${asset.sha256}`));
      box.appendChild(this.button(this.text(`下载并校验（${mb(asset.bytes)}）`, `Download & verify (${mb(asset.bytes)})`), async () => {
        box.setAttribute("aria-busy", "true");
        await this.api("/api/ssh/pi-archives", { method: "POST", body: { platform, confirm_download: true } });
        box.removeAttribute("aria-busy");
        await next();
      }, true));
      box.appendChild(this.button(this.text("返回", "Back"), () => this.open(this.target)));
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
      if (!TERMINAL.includes(status.stage)) this.poll(this.seq, status.id);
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
          if (!TERMINAL.includes(status.stage) && status.stage !== "ready") this.poll(generation, id);
        } catch (error) { if (generation === this.seq) { this.error.textContent = error.message; this.poll(generation, id); } }
      }, 700);
    }

    // ---------- connection state ----------
    renderStatus(status) {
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
        const plan = status.install, box = this.section(this.text("同意远端安装", "Approve remote installation"), this.text("只上传应用自带的 helper 与官方独立 Pi，并逐字节回读校验；不安装项目依赖，不发送 Provider 密钥。同一版本以后连接会复用。", "Uploads only the bundled helper and the official standalone Pi, verified by readback. No project dependencies or Provider credentials. Later connections reuse the same release."));
        box.append(node("code", "ssh-fingerprint", `${plan.platform}\n${plan.native_path}\nPi SHA256 ${plan.pi_sha256}\nhelper SHA256 ${plan.helper_sha256}`));
        box.appendChild(this.button(this.text("同意此安装计划", "Approve this install plan"), async () => {
          await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/install`, { method: "POST", body: { manifest_hash: plan.manifest_hash, platform: plan.platform } });
        }, true));
      }
      if (status.stage === "ready") this.renderReady(status);
      if (["lost", "error", "blocked"].includes(status.stage)) {
        this.body.appendChild(node("p", "ssh-note", this.text("聊天、草稿与历史仍保留。重连不会重放旧任务；清理未确认的 Run 继续隔离。", "Chats, drafts and history remain. Reconnecting never replays work; Runs without confirmed cleanup stay quarantined.")));
        if (/official_pi_archive_unavailable/.test(status.reason || "") && this.profile) this.body.appendChild(this.button(this.text("下载官方 Pi 后重连…", "Download official Pi & reconnect…"), () => this.form(this.profile), true));
        this.body.appendChild(this.button(this.text("返回连接列表", "Back to connections"), () => this.open(this.target)));
      }
      if (status.stage === "disconnected") this.body.appendChild(this.button(this.text("返回连接列表", "Back to connections"), () => this.open(this.target)));
      if (!["disconnected", "error", "blocked"].includes(status.stage)) this.body.appendChild(this.button(this.text("断开连接…", "Disconnect…"), () => this.disconnect(status)));
      if (status.stage === "ready") this.body.appendChild(this.button(this.text("返回连接列表", "Back to connections"), () => this.open(this.target)));
    }
    async renderReady(status) {
      const generation = this.seq;
      try { this.options.onReady?.(status); } catch { /* view refresh only */ }
      this.body.appendChild(node("p", "ssh-note", this.text("SSH 就绪不等于信任项目：远端文件与 Shell 仍按项目权限逐项授权；这不是操作系统沙箱。", "SSH ready is not project trust: remote file and shell actions still follow project permissions. This is not an OS sandbox.")));
      this.body.appendChild(this.button(this.text("选择远端工作目录…", "Choose remote workspace…"), () => this.directories(status, ""), true));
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
            this.renderStatus(this.connection);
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
      const generation = this.seq;
      const data = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/directories`, { method: "POST", body: { path } });
      if (generation !== this.seq) return;
      clearTimeout(this.timer);
      this.body.replaceChildren(); this.error.textContent = "";
      const form = node("form", "ssh-directory-form"), input = this.field(form, this.text("远端原生绝对路径", "Native absolute remote path"), "path", data.path || path);
      const go = node("button", "text-btn", this.text("前往", "Go")); go.type = "submit"; form.appendChild(go);
      form.addEventListener("submit", event => { event.preventDefault(); this.action(() => this.directories(status, input.value.trim())); });
      this.body.append(form, node("p", "ssh-note", this.text("目录在远端解析为规范路径；只有“新建文件夹”会创建目录，不复制文件。链接目录、UNC/网络路径与 helper 私有目录不能作为工作区。", "Resolved remotely to a canonical path; only “New folder” creates anything and nothing is copied. Linked directories, UNC/network paths and the helper's private directory cannot be workspaces.")));
      const list = node("div", "ssh-directory-list");
      if (data.parent) list.appendChild(this.button(this.text("↑ 上级目录", "↑ Parent directory"), () => this.directories(status, data.parent)));
      for (const entry of data.entries || []) list.appendChild(this.button(`📁 ${entry.name}`, () => this.directories(status, entry.path)));
      if (!(data.entries || []).length) list.appendChild(node("p", "ssh-note", this.text("没有子目录。", "No subdirectories.")));
      this.body.appendChild(list);
      // Like the local system picker's "New Folder": one child of the current directory.
      const create = node("form", "ssh-directory-form ssh-mkdir-form"), folder = this.field(create, this.text("新建文件夹", "New folder"), "folder", "");
      folder.placeholder = this.text("文件夹名称", "Folder name");
      const make = node("button", "text-btn", this.text("创建", "Create")); make.type = "submit"; create.appendChild(make);
      create.addEventListener("submit", event => {
        event.preventDefault();
        const name = folder.value.trim();
        if (!name) return;
        this.action(async () => {
          const made = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/directories/create`, { method: "POST", body: { path: data.path, name } });
          if (generation === this.seq) await this.directories(status, made.path);
        });
      });
      this.body.appendChild(create);
      const leaf = (data.path || "").split(/[\\/]/).filter(Boolean).at(-1) || data.path || "";
      this.body.appendChild(this.button(this.text(`打开远端目录「${leaf}」`, `Open remote directory “${leaf}”`), async () => {
        const project = await this.api("/api/projects/open-remote", { method: "POST", body: { connection_id: status.id, path: data.path } });
        await this.options.onOpen(project, this.target);
        this.close();
      }, true));
      this.body.appendChild(this.button(this.text("返回", "Back"), () => this.renderStatus(this.connection || status)));
    }
    async disconnect(status) {
      const active = status.stage === "ready" ? await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/activity`) : { active_count: 0, unknown_count: 0 };
      this.body.replaceChildren(); this.error.textContent = "";
      const box = this.section(this.text("断开连接", "Disconnect"), this.text(`${active.active_count} 个运行/排队任务，${active.unknown_count} 个清理未确认。仅关闭连接不能证明远端进程已停止。`, `${active.active_count} running/queued, ${active.unknown_count} with unconfirmed cleanup. Closing the transport alone does not prove remote processes stopped.`));
      box.appendChild(this.button(this.text("停止任务并断开", "Stop tasks & disconnect"), async () => {
        const result = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/disconnect`, { method: "POST", body: { expected_epoch: status.epoch, mode: "stop" } });
        this.connection = result; this.renderStatus(result);
      }, true));
      if (active.active_count || active.unknown_count) this.confirmButton(box, this.text("我了解远端进程可能仍在运行，需要另行核实清理", "I understand remote processes may keep running and need separate cleanup verification"), this.text("仅关闭连接（不声明已停止）", "Close transport only (not confirmed stopped)"), async () => {
        const result = await this.api(`/api/ssh/connections/${encodeURIComponent(status.id)}/disconnect`, { method: "POST", body: { expected_epoch: status.epoch, mode: "transport_only", acknowledge_unknown: true } });
        this.connection = result; this.renderStatus(result);
      }, false);
      box.appendChild(this.button(this.text("取消", "Cancel"), () => this.renderStatus(status)));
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
