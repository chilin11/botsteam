// Browser-panel controls for a project's ONE preview service (a dev server that
// outlives agent Runs; a local Bot may also start it after a one-time approval)
// and, for SSH projects, the remote listening ports. The panel acts only on
// explicit clicks; it never navigates on its own. Server text uses textContent.
(function () {
  "use strict";
  const node = (tag, cls, text) => { const el = document.createElement(tag); if (cls) el.className = cls; if (text !== undefined) el.textContent = text; return el; };
  const storeKey = id => `botsteam_preview_service_${id}`;

  class PreviewServicesPanel {
    // options: api(path, init), project(), isRemote(project), text(zh,en),
    // files() -> Set|null, navigate(url), notice(msg, error), onLayout()
    constructor(options) { this.o = options; this.sequence = 0; this.busy = false; this.timer = null; this.status = null; this.ports = null; }
    mount(container, toggle) {
      this.root = container; this.toggleButton = toggle;
      toggle?.addEventListener("click", () => this.setOpen(this.root.hidden));
      this.render();
    }
    get open() { return !!this.root && !this.root.hidden; }
    setOpen(open) {
      if (!this.root) return;
      this.root.hidden = !open;
      this.toggleButton?.setAttribute("aria-expanded", String(open));
      this.toggleButton?.classList.toggle("active", open);
      this.o.onLayout?.();
      if (open) { this.refresh(); if (this.o.isRemote(this.o.project())) this.loadPorts(); }
      else this.stopPolling();
    }
    reset() {
      this.sequence++; this.status = null; this.ports = null; this.portsError = ""; this.error = ""; this.busy = false; this.portsLoading = false; this.commandInput = this.portInput = null; this.stopPolling();
      if (this.root && !this.root.hidden) { this.render(); this.refresh(); if (this.o.isRemote(this.o.project())) this.loadPorts(); }
      else this.render();
      this.updateBadge();
    }
    saved() {
      const id = this.o.project()?.id; if (!id) return {};
      try { return JSON.parse(localStorage.getItem(storeKey(id)) || "{}") || {}; } catch { return {}; }
    }
    save(command, port) {
      const id = this.o.project()?.id; if (!id) return;
      try { localStorage.setItem(storeKey(id), JSON.stringify({ command, port })); } catch {}
    }
    // The backend reports which shell runs the command: local Windows uses PowerShell
    // ($env:PORT); SSH targets and other hosts use a POSIX shell ($PORT).
    powershell() { return this.status?.shell === "powershell"; }
    portVariable() { return this.powershell() ? "$env:PORT" : "$PORT"; }
    suggestion() {
      const files = this.o.files?.();
      if (files?.has("package.json")) return { command: "npm run dev", port: 5173 };
      return { command: this.powershell() ? "python -m http.server $env:PORT --bind 127.0.0.1" : "python3 -m http.server $PORT --bind 127.0.0.1", port: 8000 };
    }
    stopPolling() { if (this.timer) { clearTimeout(this.timer); this.timer = null; } }
    poll() { this.stopPolling(); if (this.open && this.status?.running) this.timer = setTimeout(() => this.refresh(), 2000); }
    async request(path, init) {
      const response = await this.o.api(path, init);
      let data = {}; try { data = await response.json(); } catch { data = {}; }
      if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
      return data;
    }
    // A separate workspace has its own service; a blocked selection never falls back to the main folder's.
    async workspaceView(sequence) {
      const ws = this.o.workspace?.();
      if (!ws) return { selector: null };
      const project = this.o.project()?.id, view = await ws.ready();
      if (sequence !== this.sequence || view.stale || view.projectID !== project || project !== this.o.project()?.id) return null;
      const unusable = ws.unusable(view);
      if (unusable) throw new Error(ws.reason(unusable));
      return view;
    }
    async refresh() {
      const project = this.o.project(); if (!project?.id) return;
      const sequence = this.sequence;
      try {
        const view = this.o.workspace?.() ? await this.workspaceView(sequence) : { selector: null }; if (!view) return;
        const data = await this.request(`/api/preview-services?project_id=${encodeURIComponent(project.id)}${window.BotsTeamSessionWorkspace?.query(view.selector) || ""}`);
        if (sequence !== this.sequence) return;
        this.status = data.service || {}; this.error = "";
      } catch (error) { if (sequence === this.sequence) this.error = error.message; }
      if (sequence !== this.sequence) return;
      this.render(); this.updateBadge(); this.poll();
    }
    async loadPorts() {
      const project = this.o.project(); if (!project?.id) return;
      const sequence = this.sequence;
      this.portsLoading = true; this.render();
      try {
        const data = await this.request(`/api/remote/ports?project_id=${encodeURIComponent(project.id)}`);
        if (sequence !== this.sequence) return;
        this.ports = Array.isArray(data.ports) ? data.ports : []; this.portsError = "";
      } catch (error) { if (sequence === this.sequence) { this.ports = null; this.portsError = error.message; } }
      if (sequence !== this.sequence) return;
      this.portsLoading = false; this.render();
    }
    async action(kind) {
      const project = this.o.project(); if (!project?.id || this.busy) return;
      const sequence = this.sequence, body = { project_id: project.id, action: kind };
      if (kind === "start") {
        const command = this.commandInput.value.trim(), port = Number(this.portInput.value) || 0;
        if (!command) { this.commandInput.focus(); return; }
        if (port && (port < 1 || port > 65535)) { this.portInput.focus(); return; }
        Object.assign(body, { command, port }); this.save(command, port);
      }
      this.busy = true; this.render();
      try {
        const view = this.o.workspace?.() ? await this.workspaceView(sequence) : { selector: null }; if (!view) return;
        if (view.selector) Object.assign(body, view.selector);
        const data = await this.request("/api/preview-services", { method: "POST", body });
        if (sequence !== this.sequence) return;
        this.status = data.service || {}; this.error = "";
      } catch (error) { if (sequence === this.sequence) { this.error = error.message; this.o.notice?.(error.message, true); } }
      finally { if (sequence === this.sequence) { this.busy = false; this.render(); this.updateBadge(); this.poll(); } }
    }
    updateBadge() { this.toggleButton?.classList.toggle("is-running", !!this.status?.running); }
    stateText() {
      const t = this.o.text, st = this.status || {};
      if (st.running) return t(`运行中${st.port ? ` · 端口 ${st.port}` : ""}`, `Running${st.port ? ` · port ${st.port}` : ""}`);
      if (st.command && st.stopped) return t("已停止", "Stopped");
      if (st.command && st.exit_code !== undefined && st.exit_code !== null) return t(`已退出 · exit ${st.exit_code}`, `Exited · exit ${st.exit_code}`);
      return t("未启动", "Not running");
    }
    render() {
      if (!this.root) return;
      const t = this.o.text, project = this.o.project(), remote = this.o.isRemote(project), st = this.status || {};
      const saved = this.saved(), hint = this.suggestion();
      const previous = this.commandInput ? { command: this.commandInput.value, port: this.portInput.value, focus: document.activeElement } : null;
      this.root.replaceChildren();
      if (!project?.id) { this.root.appendChild(node("p", "preview-services-note", t("请先选择项目。", "Select a project first."))); return; }
      const title = node("div", "preview-services-title");
      title.append(node("strong", "", t("预览服务", "Preview service")), node("span", "preview-services-scope", remote ? t("在 SSH 主机上运行 · 随连接保持", "Runs on the SSH host · lives with the connection") : t("在本机运行 · 随 App 保持", "Runs on this computer · lives with the app")));
      const form = node("form", "preview-services-form");
      this.commandInput = node("input", "preview-services-command"); this.commandInput.type = "text"; this.commandInput.spellcheck = false; this.commandInput.autocomplete = "off";
      this.commandInput.placeholder = hint.command; this.commandInput.setAttribute("aria-label", t("启动命令", "Start command"));
      this.commandInput.value = previous?.command ?? (st.command || saved.command || "");
      this.portInput = node("input", "preview-services-port"); this.portInput.type = "number"; this.portInput.min = "1"; this.portInput.max = "65535";
      this.portInput.placeholder = String(hint.port); this.portInput.setAttribute("aria-label", t("端口", "Port"));
      this.portInput.value = previous?.port ?? String(st.port || saved.port || "");
      const running = !!st.running;
      this.commandInput.disabled = this.portInput.disabled = running || this.busy;
      const main = node("button", "grok-btn " + (running ? "grok-btn-subtle" : "grok-btn-primary"), running ? t("停止", "Stop") : t("启动", "Start"));
      main.type = "submit"; main.disabled = this.busy;
      form.append(this.commandInput, this.portInput, main);
      form.addEventListener("submit", event => {
        event.preventDefault();
        if (running) this.action("stop");
        else { if (!this.commandInput.value.trim()) this.commandInput.value = this.commandInput.placeholder; if (!this.portInput.value) this.portInput.value = this.portInput.placeholder; this.action("start"); }
      });
      const state = node("div", "preview-services-state" + (running ? " is-running" : ""));
      state.append(node("span", "preview-services-dot"), node("span", "", this.stateText()));
      const port = Number(st.port) || Number(this.portInput.value) || 0;
      if (running && port) {
        const openBtn = node("button", "text-btn", t(`打开 localhost:${port}`, `Open localhost:${port}`)); openBtn.type = "button";
        openBtn.addEventListener("click", () => this.o.navigate(`http://localhost:${port}`)); state.appendChild(openBtn);
      }
      this.root.append(title, form, state);
      if (this.error) this.root.appendChild(node("p", "preview-services-error", this.error));
      if (st.output) {
        const details = node("details", "preview-services-output"); details.open = !!this.outputOpen;
        details.addEventListener("toggle", () => { this.outputOpen = details.open; });
        details.append(node("summary", "", t(st.output_truncated ? "输出（最近部分）" : "输出", st.output_truncated ? "Output (recent part)" : "Output")), node("pre", "", st.output));
        this.root.appendChild(details);
      }
      if (remote) {
        const ports = node("div", "preview-services-ports");
        ports.appendChild(node("span", "preview-services-label", t("远端监听端口", "Remote listening ports")));
        if (this.portsLoading) ports.appendChild(node("span", "preview-services-note", t("读取中…", "Loading…")));
        else if (this.portsError) ports.appendChild(node("span", "preview-services-error", this.portsError));
        else if (this.ports && !this.ports.length) ports.appendChild(node("span", "preview-services-note", t("没有可访问的监听端口", "No reachable listening ports")));
        for (const item of this.ports || []) {
          const chip = node("button", "preview-port-chip"); chip.type = "button"; chip.dataset.port = String(item.port);
          chip.append(node("strong", "", String(item.port)), item.process ? node("span", "", item.process) : "");
          chip.title = t(`在浏览器打开远端 localhost:${item.port}（经 SSH 转发）`, `Open remote localhost:${item.port} in Browser (via SSH forward)`);
          chip.addEventListener("click", () => this.o.navigate(`http://localhost:${item.port}`));
          ports.appendChild(chip);
        }
        const refresh = node("button", "text-btn", t("刷新", "Refresh")); refresh.type = "button"; refresh.disabled = !!this.portsLoading;
        refresh.addEventListener("click", () => this.loadPorts()); ports.appendChild(refresh);
        this.root.appendChild(ports);
      }
      const variable = this.portVariable(), shell = this.powershell() ? t("使用 PowerShell 执行，", "Runs in PowerShell; ") : "";
      this.root.appendChild(node("p", "preview-services-note", remote
        ? t(`命令以 SSH 账号在工程目录执行，${shell}可用 ${variable}。断开连接或点停止即结束；不是任务 Run，模型不能启动它。`, `Runs as the SSH account in the project folder. ${shell}${variable} is set. Ends on disconnect or Stop. Not a task Run; models cannot start it.`)
        : t(`命令以你的账号在项目目录执行，${shell}可用 ${variable}。退出 App 或点停止即结束；不是任务 Run，模型不能启动它。`, `Runs as your account in the project folder. ${shell}${variable} is set. Ends when the app quits or on Stop. Not a task Run; models cannot start it.`)));
      if (this.powershell() && /\$PORT\b/.test(this.commandInput.value)) this.root.appendChild(node("p", "preview-services-error", t("PowerShell 中请用 $env:PORT，$PORT 在这里是空值。", "In PowerShell use $env:PORT; $PORT is empty here.")));
      // Re-rendering replaces the inputs; keep keyboard focus where it was.
      if (previous?.focus?.classList?.contains("preview-services-command")) this.commandInput.focus();
      else if (previous?.focus?.classList?.contains("preview-services-port")) this.portInput.focus();
      this.o.onLayout?.();
    }
  }
  window.BotsTeamPreviewServices = PreviewServicesPanel;
})();
