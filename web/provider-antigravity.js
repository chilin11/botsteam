// Antigravity (Settings → Providers): Google's official agy runs as an ACP
// agent for local chat or Leader-delegated work. This panel installs the official
// runtime, starts agy's own Google sign-in, shows the account and models agy
// reports, and states the usage rules. BotsTeam never handles the tokens.
(function () {
  "use strict";
  const node = (tag, className, text) => {
    const el = document.createElement(tag);
    el.className = className || "";
    if (text !== undefined) el.textContent = text;
    return el;
  };
  const POLL_MS = 1200;
  const NAME = "Antigravity";
  const accountActions = new Set(["login", "login/code", "login/cancel", "logout", "refresh", "clear-suspension"]);
  const external = url => (window.BotsTeamProviderSubscriptions?.openExternal || (u => window.open(u, "_blank", "noopener")))(url);

  const methods = {
    async loadAntigravity() {
      const ticket = this.antigravityRead = (this.antigravityRead || 0) + 1;
      let info;
      try { info = await this.json("/api/antigravity"); }
      catch { info = null; }
      // A slow poll from before a switch/close must not resurrect its login URL or models.
      if (ticket === this.antigravityRead && JSON.stringify(this.antigravityInfo) !== JSON.stringify(info)) {
        this.antigravityInfo = info;
        if (this.antigravityPanel) { this.renderAntigravity(); this.pollAntigravity(); }
      }
      return this.antigravityInfo;
    },
    antigravityTiles(box, query, tile) {
      if (!this.antigravityInfo?.supported) return 0;
      if (query && !"antigravity google gemini agy acp 反重力".includes(query) && !query.split(/\s+/).some(word => "antigravity google gemini agy acp 反重力".includes(word))) return 0;
      const section = node("section", "provider-chooser-group is-subscription"), grid = node("div", "provider-chooser-grid");
      section.appendChild(node("h5", "", this.text("Google 官方 agy（ACP）· 本机直聊与委派", "Google’s agy (ACP) · local chat and delegation")));
      const info = this.antigravityInfo;
      const detail = info.installed ? (info.signed_in ? this.text("已登录 · ", "Signed in · ") + (info.account || "Google") : this.text("已安装 · 未登录", "Installed · not signed in")) : this.text("Antigravity 订阅 · 官方 agy 运行", "Antigravity plan · runs the official agy");
      grid.appendChild(tile(NAME, detail, () => this.openAntigravity(), " is-subscription"));
      section.appendChild(grid); box.appendChild(section);
      return 1;
    },
    openAntigravity(force = false) {
      if (this.busy || !this.edit(null, force)) return false;
      this.closeChooser?.();
      const pane = this.el("pane-providers");
      pane.classList.add("is-subscription");
      pane.querySelector?.(".provider-detail")?.classList.add("is-subscription");
      this.el("provider-subscription").hidden = false;
      this.setProviderView?.("editor");
      this.selected = this.antigravityInfo?.installed ? "antigravity-acp" : null;
      this.antigravityPanel = { busy: "" };
      this.el("provider-editing-label").textContent = NAME;
      this.renderProviders();
      this.renderAntigravity();
      this.pollAntigravity();
      this.loadAntigravity();
      return true;
    },
    antigravityOpen() { return !!this.antigravityPanel && this.el("provider-subscription")?.hidden === false; },
    closeAntigravity() {
      if (!this.antigravityPanel) return;
      clearTimeout(this.antigravityTimer);
      this.antigravityRead = (this.antigravityRead || 0) + 1;
      this.antigravityPanel = null;
    },
    pollAntigravity() {
      clearTimeout(this.antigravityTimer);
      const panel = this.antigravityPanel, info = this.antigravityInfo;
      const installingOrSigningIn = status => status?.install?.state === "running" || status?.login?.state === "running";
      if (!panel || panel.busy || !(info?.running || installingOrSigningIn(info))) return;
      this.antigravityTimer = setTimeout(async () => {
        if (this.antigravityPanel !== panel || panel.busy) return;
        const now = await this.loadAntigravity();
        if (this.antigravityPanel !== panel || panel.busy) return;
        if (now && installingOrSigningIn(info) && !installingOrSigningIn(now)) await this.load();
        if (this.antigravityPanel !== panel) return;
        this.pollAntigravity();
      }, POLL_MS);
    },
    async antigravityAction(path, panel, expected, body = {}, confirmText) {
      if (this.antigravityPanel !== panel || panel.busy || (confirmText && !confirm(confirmText))) return;
      clearTimeout(this.antigravityTimer);
      this.antigravityRead = (this.antigravityRead || 0) + 1;
      panel.busy = path; panel.error = ""; this.renderAntigravity();
      try {
        const headers = accountActions.has(path) ? { "X-BotsTeam-ACP-Account": expected } : {};
        // The POST snapshot may be stale on arrival (another window can switch).
        // Do not apply it, or replay a rejected POST against the new active account.
        await this.json(`/api/antigravity/${path}`, { method: "POST", headers, body });
        if (this.antigravityPanel === panel) await this.load();
        else if (this.antigravityPanel) await this.loadAntigravity();
      } catch (error) {
        if (this.antigravityPanel === panel) {
          const now = await this.loadAntigravity();
          panel.error = now && (now.active_account || "local") !== expected
            ? this.text("当前账号已变更。请核对后再操作。", "The active account changed. Check the selection before continuing.") : error.message;
        }
      } finally {
        if (this.antigravityPanel === panel) { panel.busy = ""; this.renderAntigravity(); this.pollAntigravity(); }
      }
    },
    // Account pool: isolated Google accounts only. Adding one opens Google's
    // OAuth right away; the row shows the address agy reports after sign-in.
    antigravityPool(info, panel, active, act) {
      const pool = node("section", "antigravity-pool");
      const head = node("div", "antigravity-pool-head");
      head.append(node("strong", "", this.text("Google 账号", "Google accounts")),
        node("span", "field-hint", this.text("每个账号的登录独立加密保存，不使用 IDE 登录。选中的默认账号用于之后启动的 Antigravity Run。", "Sign-ins are encrypted separately and never use the IDE sign-in. The default account is used for newly started Antigravity runs.")));
      if (info.running && !info.account_maintenance) head.appendChild(node("span", "field-hint", this.text("正在运行的任务继续用原账号，切换仅对新启动的 Run 生效。", "Running tasks keep their original account. Switching applies to new runs.")));
      pool.appendChild(head);
      const selectionLocked = !!(panel.busy || this.busy || info.account_maintenance || info.login?.state === "running");
      const accounts = (info.accounts || []).filter(account => account.id !== "local");
      const list = node("ul", "antigravity-pool-list");
      for (const account of accounts) {
        const on = account.id === active, row = node("li", "antigravity-pool-row" + (on ? " is-active" : ""));
        const main = node("div", "antigravity-pool-main"), title = node("div", "antigravity-pool-title");
        title.appendChild(node("span", "antigravity-pool-name", account.email || account.name));
        if (on) title.appendChild(node("span", "subscription-status is-on", this.text("默认账号", "Default account")));
        main.appendChild(title);
        if (!account.email) main.appendChild(node("span", "field-hint", on && info.login?.state === "running"
          ? this.text("正在等待 Google 登录…", "Waiting for Google sign-in…")
          : account.signed_in === false ? this.text("未登录", "Not signed in") : this.text("尚未登录或检查", "Not signed in or checked yet")));
        row.appendChild(main);
        const tools = node("div", "antigravity-pool-tools");
        if (!on) {
          const use = node("button", "grok-btn grok-btn-subtle", this.text("切换", "Switch"));
          use.type = "button"; use.disabled = selectionLocked;
          use.addEventListener("click", () => act("accounts/select", { id: account.id }));
          tools.appendChild(use);
        }
        const remove = node("button", "grok-btn grok-btn-danger", this.text("删除", "Delete"));
        remove.type = "button"; remove.disabled = selectionLocked || !!info.running;
        remove.addEventListener("click", () => act("accounts/delete", { id: account.id }, this.text(
          `删除 ${account.email || account.name}？会清除它在这台 Mac 上的登录和 Antigravity 会话，不影响 Google 账号本身。`,
          `Delete ${account.email || account.name}? This removes its sign-in and Antigravity sessions on this Mac; the Google account itself is unaffected.`)));
        tools.appendChild(remove);
        row.appendChild(tools);
        list.appendChild(row);
      }
      if (accounts.length) pool.appendChild(list);
      if (accounts.length) {
        const auto = node("label", "antigravity-pool-auto"), box = node("input", "");
        box.type = "checkbox"; box.checked = !!info.auto_rotate; box.disabled = !!(panel.busy || this.busy);
        box.addEventListener("change", () => {
          const on = box.checked;
          if (on && !confirm(this.text(
            "开启后，使用中的账号因额度或限流停下时，BotsTeam 换到列表里下一个已登录的账号继续同一任务，之后就一直用它，直到它也停下再换下一个（到底回到第一个）。同一任务里所有账号都停下时才改用 Bot 的备用模型。Google 官方 FAQ 写明消费方案不支持自动轮换账号，账号可能被停用，风险由你承担。继续开启？",
            "When on, if the account in use stops on quota or a rate limit, BotsTeam moves to the next signed-in account in the list and continues the same task; that account then stays in use until it stops too (wrapping to the first). The Bot's fallback model is used only when every account has stopped for that task. Google's FAQ says automated account rotation is not supported on consumer plans and accounts may be suspended; you accept that risk. Turn it on?"))) { box.checked = false; return; }
          act("rotation", { enabled: on });
        });
        auto.append(box, node("span", "", this.text("额度用完或被限流时自动换到下一个号继续（自担风险）", "Move to the next account automatically on quota or rate limits (your risk)")));
        pool.appendChild(auto);
      }
      else pool.appendChild(node("p", "field-hint", this.text("还没有账号。点「+ 添加 Google 账号」，用 Google 登录即可添加。", "No accounts yet. Use + Add Google account to sign in with Google.")));
      return pool;
    },
    renderAntigravity() {
      const box = this.el("provider-subscription"), panel = this.antigravityPanel, info = this.antigravityInfo;
      if (!box || !panel) return;
      box.replaceChildren();
      if (!info) {
        const retry = node("button", "grok-btn grok-btn-subtle", this.text("重新读取 Antigravity 状态", "Reload Antigravity status"));
        retry.type = "button"; retry.addEventListener("click", () => this.loadAntigravity());
        box.append(node("p", "field-hint", this.text("暂时无法读取账号状态。", "Account status is unavailable.")), retry); return;
      }
      const active = info?.active_account || "local";
      const current = () => this.antigravityPanel === panel && this.antigravityInfo === info;
      const act = (path, body, confirmText) => current() && this.antigravityAction(path, panel, active, body, confirmText);
      const head = node("header", "subscription-head");
      let status = this.text("未安装", "Not installed"), on = false;
      if (info?.suspended) status = this.text("已停用（账号被 Google 限制）", "Stopped (account restricted by Google)");
      else if (info?.installed && info.needs_account) status = this.text("请添加 Google 账号", "Add a Google account");
      else if (info?.installed && info.signed_in) { status = this.text("已登录", "Signed in") + (info.account ? " · " + info.account : ""); on = true; }
      else if (info?.installed) status = this.text("已安装 · 未登录", "Installed · not signed in");
      head.append(node("h4", "", NAME), node("span", "subscription-status" + (on ? " is-on" : ""), status));
      box.appendChild(head);
      if (panel.error) box.appendChild(node("p", "subscription-login-error", panel.error));
      box.appendChild(node("p", "field-hint", this.text(
        "BotsTeam 通过 ACP 运行 Google 官方 agy。请在 Google 页面授权；如果 agy 要求一次性授权码，只在下方登录框提交，不要发到聊天。BotsTeam 不读取账号令牌，也不查询额度。",
        "BotsTeam runs Google's official agy over ACP. Authorize on Google's page. If agy asks for a one-time code, submit it only in the sign-in form below, never in chat. BotsTeam does not read account tokens or check quotas.")));
      if (info?.installed && Array.isArray(info.accounts)) box.appendChild(this.antigravityPool(info, panel, active, act));
      const actions = node("div", "subscription-actions");
      const button = (label, kind, onClick, disabled) => {
        const b = node("button", "grok-btn " + kind, label); b.type = "button"; b.disabled = !!(disabled || panel.busy || this.busy);
        b.addEventListener("click", onClick); actions.appendChild(b); return b;
      };
      const installing = info?.install?.state === "running", signing = info?.login?.state === "running";
      const runtime = node("div", "subscription-actions antigravity-runtime");
      const runtimeButton = (label, kind, onClick, disabled) => {
        const b = node("button", "grok-btn " + kind, label); b.type = "button"; b.disabled = !!(disabled || panel.busy || this.busy);
        b.addEventListener("click", onClick); runtime.appendChild(b); return b;
      };
      const addAccount = () => button(panel.busy === "accounts/new" ? this.text("正在打开 Google 登录…", "Opening Google sign-in…") : this.text("+ 添加 Google 账号", "+ Add Google account"),
        info.needs_account ? "grok-btn-primary" : "grok-btn-subtle", () => act("accounts/new", {}), signing || !!info.running || !!info.suspended);
      if (!info?.supported) box.appendChild(node("p", "field-hint", this.text("这个系统没有 Antigravity CLI 发行版。", "Antigravity CLI has no release for this system.")));
      else if (!info?.installed) button(installing ? this.text("正在安装…", "Installing…") : this.text("安装 Antigravity（约 90 MB）", "Install Antigravity (~90 MB)"), "grok-btn-primary", () => act("install"), installing || info.running);
      else if (info.needs_account) {
        addAccount();
        runtimeButton(installing ? this.text("正在更新…", "Updating…") : this.text("更新", "Update"), "grok-btn-subtle", () => act("install"), installing || info.running);
        runtimeButton(this.text("删除运行时", "Remove runtime"), "grok-btn-danger", () => act("uninstall", {}, this.text("删除已下载的 Antigravity 运行时？登录和对话记录会保留。", "Remove the downloaded Antigravity runtime? Sign-in and conversations are kept.")), info.running);
      } else {
        button(signing ? this.text("等待浏览器登录…", "Waiting for browser sign-in…") : info.signed_in ? this.text("重新登录当前账号", "Sign in again to this account") : this.text("用 Google 登录", "Sign in with Google"), info.signed_in ? "grok-btn-subtle" : "grok-btn-primary", () => act("login"), signing || !!info.running || !!info.suspended);
        button(panel.busy === "refresh" ? this.text("正在检查…", "Checking…") : this.text("检查登录与模型", "Check sign-in and models"), "grok-btn-subtle", () => act("refresh"), signing || info.running);
        if (active !== "local" && info.signed_in) button(this.text("退出当前独立账号", "Sign out of this account"), "grok-btn-subtle", () => act("logout", {}, this.text("只退出当前独立账号，保留其会话。继续？", "Sign out of this named account only and keep its conversations?")), signing || info.running);
        addAccount();
        runtimeButton(installing ? this.text("正在更新…", "Updating…") : this.text("更新", "Update"), "grok-btn-subtle", () => act("install"), installing || info.running);
        runtimeButton(this.text("删除运行时", "Remove runtime"), "grok-btn-danger", () => act("uninstall", {}, this.text("删除已下载的 Antigravity 运行时？登录和对话记录会保留。", "Remove the downloaded Antigravity runtime? Sign-in and conversations are kept.")), info.running);
      }
      box.appendChild(actions);
      if (info?.install?.state === "running") box.appendChild(node("p", "field-hint", { manifest: this.text("读取官方发行清单…", "Reading the official release manifest…"), downloading: this.text("下载中（校验 SHA-512）…", "Downloading (SHA-512 verified)…"), extracting: this.text("解压中…", "Extracting…") }[info.install.phase] || ""));
      if (info?.install?.state === "failed") box.appendChild(node("p", "subscription-login-error", info.install.error));
      if (signing) {
        const login = node("div", "subscription-login"); login.dataset.status = "running";
        const manual = info.login.phase === "code";
        login.appendChild(node("strong", "subscription-login-title", manual
          ? this.text("打开 Google 授权页面，将显示的一次性授权码贴到下方。", "Open Google's sign-in page and paste its one-time authorization code below.")
          : this.text("请在这台 Mac 打开的浏览器中完成 Google 登录", "Finish Google sign-in in the browser on this Mac")));
        if (info.login.url && info.login.phase !== "checking") {
          const row = node("div", "subscription-login-actions"), open = node("a", "grok-btn grok-btn-subtle", this.text("打开 Google 授权页面", "Open Google sign-in page"));
          open.href = info.login.url; open.rel = "noopener noreferrer"; open.target = "_blank";
          open.addEventListener("click", event => { event.preventDefault(); if (current() && !panel.busy) external(info.login.url); });
          row.appendChild(open); login.appendChild(row);
        }
        if (manual && info.login.flow) {
          const form = node("form", "subscription-login-actions"), label = node("label", "", this.text("一次性授权码", "One-time authorization code")), code = node("input", "grok-input"), send = node("button", "grok-btn grok-btn-primary", this.text("提交给 agy", "Submit to agy"));
          code.type = "password"; code.autocomplete = "off"; code.spellcheck = false; code.maxLength = 2048; code.disabled = !!panel.busy;
          send.type = "submit"; send.disabled = true; code.addEventListener("input", () => { send.disabled = !!panel.busy || !code.value.trim(); });
          form.addEventListener("submit", event => { event.preventDefault(); if (!current() || panel.busy || !code.value.trim()) return; const value = code.value.trim(); code.value = ""; send.disabled = true; return act("login/code", { account: active, flow: info.login.flow, code: value }); });
          label.appendChild(code); form.append(label, send); login.appendChild(form);
        }
        const cancel = node("button", "text-btn", this.text("取消登录", "Cancel sign-in")); cancel.type = "button";
        cancel.disabled = !!panel.busy; cancel.addEventListener("click", () => act("login/cancel"));
        login.appendChild(cancel); box.appendChild(login);
      }
      if (info?.login?.state === "failed") box.appendChild(node("p", "subscription-login-error", info.login.error));
      if (info?.check_error) box.appendChild(node("p", "subscription-login-error", info.check_error));
      if (info?.suspended) {
        const s = node("div", "subscription-warning");
        s.append(node("strong", "", this.text("Google 报告这个账号违反了 Antigravity 条款，BotsTeam 已停止使用。", "Google reported this account for an Antigravity Terms violation; BotsTeam stopped using it.")),
          node("p", "", this.text("先在浏览器撤销第三方授权（myaccount.google.com/permissions），再按官方流程申诉；每个账号只有一次恢复机会。", "Revoke third-party access at myaccount.google.com/permissions, then appeal through Google's form; each account gets a single reinstatement.")));
        const row = node("div", "subscription-login-actions"), appeal = node("a", "grok-btn grok-btn-subtle", this.text("打开申诉表", "Open the appeal form"));
        appeal.href = "https://forms.gle/hGzM9MEUv2azZsrb9"; appeal.rel = "noopener noreferrer"; appeal.target = "_blank";
        appeal.addEventListener("click", event => { event.preventDefault(); external(appeal.href); });
        const clear = node("button", "grok-btn grok-btn-danger", this.text("申诉已恢复，解除停用", "Appeal succeeded — clear")); clear.type = "button";
        clear.disabled = !!panel.busy; clear.addEventListener("click", () => act("clear-suspension", {}, this.text("确认 Google 已恢复这个账号？解除后 BotsTeam 会再次使用它。", "Confirm Google reinstated this account? BotsTeam will use it again.")));
        row.append(appeal, clear); s.appendChild(row); box.appendChild(s);
      }
      const rules = node("div", "subscription-warning");
      rules.appendChild(node("strong", "", this.text("BotsTeam 使用范围", "How BotsTeam uses Antigravity")));
      const list = node("ul", "antigravity-rules");
      for (const [zh, en] of [
        ["可从 Mac App、已登录的手机或网页直聊，也可让协调在本轮派工和续改。agy 始终在这台 Mac 上运行。", "Chat from the Mac app or a signed-in mobile or web client. The coordinator can assign work and follow-up changes in the same turn. agy always runs on this Mac."],
        ["SSH 直聊和交互式团队派工共用 Remote SSH 工具和审批，不支持附件、图片读取、浏览器或本机工具。ACP 可接交互式团队的自动审查，SSH 审查只使用只读文件工具。工作流步骤和 Loop 不使用 Antigravity。", "SSH chats and interactive assignments share Remote SSH tools and approvals; attachments, image reads, browsers, and local tools are unavailable. ACP supports automatic review in interactive teams; SSH review uses read-only file tools. Workflow steps and Loops do not use Antigravity."],
        ["同一时间只运行一个 Antigravity 任务。", "One Antigravity run at a time."],
        ["在本地项目中，agy 以你的 macOS 用户身份运行原生工具，包括访问项目外文件；Antigravity 与 macOS 决定原生权限。", "On local projects, agy runs native tools as your macOS user, including outside the project. Antigravity and macOS govern native access."],
        ["本地项目可让调研角色查资料、读开源源码和比较方案；需要浏览器交互时，使用隔离的浏览器 MCP。", "On local projects, the Researcher can look up sources, read open-source code and compare solutions. Browser interaction uses isolated browser MCP tools."],
        ["自动换号默认关闭；Google 官方 FAQ 写明消费方案不支持自动轮换账号，开启即表示你接受账号被停用的风险。不要让它挂着过夜跑无人值守的任务。", "Automatic account switching is off by default; Google's FAQ says automated account rotation is not supported on consumer plans, so turning it on means you accept the risk of suspension. Do not leave unattended overnight tasks running."],
        ["如果 Google 报告账号违反条款，BotsTeam 会立即停用、不重试；申诉恢复后再在这里解除。", "If Google reports a Terms violation, BotsTeam stops at once without retrying; clear it here after a successful appeal."]
      ]) list.appendChild(node("li", "", this.text(zh, en)));
      rules.appendChild(list);
      box.appendChild(rules);
      if (info?.installed) {
        box.appendChild(node("p", "field-hint", this.text(
          "仅 Antigravity ACP 模型自动使用无界面浏览器，无需开关。首次运行会准备官方工具；Chrome 仅在需要浏览时启动，不使用日常档案或保留登录。需要本机 Chrome 和 Node.js/npm。",
          "Headless browsing is automatic only for Antigravity ACP models. The first run prepares the official tool; Chrome starts when needed, without your regular profile or saved sign-ins. Requires local Chrome and Node.js/npm.")));
        if (info.headless_browser_error) box.appendChild(node("p", "subscription-login-error", info.headless_browser_error));
      }
      if (runtime.children.length) box.appendChild(runtime);
      if (info?.installed && info.models?.length) {
        const models = node("section", "subscription-models"), heading = node("div", "provider-model-heading");
        heading.append(node("strong", "", this.text("账号可用的模型", "Models on this account")), node("span", "field-hint", String(info.models.length)));
        models.appendChild(heading);
        const list = node("div", "model-catalog-list");
        for (const model of info.models) {
          const card = node("div", "model-catalog-card"), row = node("div", "model-catalog-row"), identity = node("span", "model-catalog-identity");
          identity.appendChild(node("span", "model-catalog-id", model.id));
          if (model.name && model.name !== model.id) identity.appendChild(node("span", "model-catalog-name", model.name));
          row.appendChild(identity); card.appendChild(row); list.appendChild(card);
        }
        models.append(list, node("p", "field-hint", this.text("在「设置 → Bot」中可将 Antigravity 设为协调员或成员的默认模型。协调员需启用「统筹与派发」才能在交互式团队任务中派工，不能通过会话覆盖或备用模型切入 ACP。", "In Settings → Bots, choose Antigravity as the default model for a coordinator or member. Enable Planning & delegation for interactive team turns. The coordinator cannot switch to ACP via a conversation override or automatic fallback.")));
        box.appendChild(models);
      }
    }
  };

  window.BotsTeamProviderAntigravity = Object.freeze({ methods });
})();
