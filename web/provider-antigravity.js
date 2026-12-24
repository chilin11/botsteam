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
  const OS_NAMES = { darwin: "macOS", windows: "Windows", linux: "Linux" };
  // Host snapshot from GET /api/antigravity (not a promise for every Run). Older
  // backends omit it: they are the original isolated-account macOS build.
  const capabilities = info => {
    const caps = info?.capabilities && typeof info.capabilities === "object" ? info.capabilities : null;
    return { ...(caps || {}), known: !!caps, account_mode: caps?.account_mode || "isolated" };
  };
  // Windows separate-profile accounts (docs/design/antigravity-acp-windows-accounts.md
  // §5.1): "consent" lists the local default account last, behind its consent gate;
  // isolated rows depend on the per-agy-version isolation check. Older backends omit
  // isolation_state: treat that as ready, as before.
  const consentList = caps => caps.local_account === "consent";
  const isolationReady = caps => !caps.isolation_state || caps.isolation_state === "ready";
  // Account maintenance (install/update, sign-in, check, delete, consent…) is exclusive on
  // the backend: every account or runtime action is rejected (409) until it ends. This
  // differs from an ordinary Run, which still allows switching the account for new runs.
  const maintaining = info => !!info?.account_maintenance;
  // Subscription quota (docs/design/antigravity-acp.md「订阅额度」): the official
  // `agy usage --json` needs agy >= 1.5.22. GET only returns each account's cached
  // snapshot; the panel posts /quota solely when the user clicks refresh.
  const MIN_QUOTA_VERSION = "1.5.22";
  const versionParts = value => (String(value || "").match(/(\d+)\.(\d+)\.(\d+)/) || []).slice(1).map(Number);
  const versionBelow = (version, min) => {
    const have = versionParts(version), need = versionParts(min);
    if (have.length !== 3) return false; // unknown builds are left to the backend
    for (let i = 0; i < 3; i++) if (have[i] !== need[i]) return have[i] < need[i];
    return false;
  };
  const quotaTime = value => { const at = Date.parse(value || ""); return Number.isFinite(at) && at > 0 ? at : 0; };
  const quotaPercent = value => Math.max(0, Math.min(100, Math.floor(Number(value) || 0)));
  const quotaWeekly = bucket => bucket?.window === "weekly" || bucket?.window_mins === 10080;
  const quotaFiveHour = bucket => bucket?.window === "5h" || bucket?.window_mins === 300;
  const quotaGroups = quota => quota && quota.status === "ok" && Array.isArray(quota.groups)
    ? quota.groups.filter(group => group && Array.isArray(group.buckets) && group.buckets.length) : [];
  const quotaLevel = percent => percent >= 50 ? "high" : percent >= 20 ? "medium" : "low";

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
      // A running isolation check also polls, so the banner settles on its result by itself.
      const installingOrSigningIn = status => status?.install?.state === "running" || status?.login?.state === "running" || status?.capabilities?.isolation_state === "checking";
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
      // A new account/runtime action supersedes an earlier quota refresh failure (it may
      // update agy, re-check the account or sign out); the reloaded cache is authoritative.
      panel.busy = path; panel.error = ""; panel.quotaFailure = null; this.renderAntigravity();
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
    antigravityDuration(ms) {
      const mins = Math.max(1, Math.round(ms / 60000));
      if (mins < 60) return this.text(`${mins} 分钟`, `${mins} min`);
      const hours = Math.floor(mins / 60), rest = mins % 60;
      if (hours < 24) return rest ? this.text(`${hours} 小时 ${rest} 分钟`, `${hours} h ${rest} min`) : this.text(`${hours} 小时`, `${hours} h`);
      const days = Math.floor(hours / 24), left = hours % 24;
      return left ? this.text(`${days} 天 ${left} 小时`, `${days} d ${left} h`) : this.text(`${days} 天`, `${days} d`);
    },
    antigravityAgo(at) {
      const diff = Date.now() - at;
      return diff < 60000 ? this.text("刚刚", "just now") : this.text(`${this.antigravityDuration(diff)}前`, `${this.antigravityDuration(diff)} ago`);
    },
    antigravityResetIn(at) {
      const diff = at - Date.now();
      return diff <= 0 ? this.text("已到重置时间，刷新后更新", "Reset time has passed; refresh to update")
        : this.text(`${this.antigravityDuration(diff)}后重置`, `Resets in ${this.antigravityDuration(diff)}`);
    },
    // Fixed backend reason codes, localized; the backend's English message is only a fallback.
    antigravityQuotaReason(error, version) {
      switch (error?.reason_code) {
        case "runtime_too_old": return this.text(`查询订阅额度需要 Antigravity ${MIN_QUOTA_VERSION} 或更新版本${version ? `（当前 ${version}）` : ""}，请点「更新」。`, `Checking subscription quota needs Antigravity ${MIN_QUOTA_VERSION} or newer${version ? ` (now ${version})` : ""}; click Update.`);
        case "not_signed_in": return this.text("请先登录这个 Google 账号，再查询订阅额度。", "Sign in to this Google account first, then check its quota.");
        case "native_profile_required": return this.text("暂不能直接查询这个隔离登录。请在官方 Antigravity CLI 用同一个账号运行 agy usage。", "This isolated sign-in cannot be checked directly yet. Use agy usage in the official Antigravity CLI with the same account.");
        case "network": return this.text("agy 连不上 Google，请检查网络或代理后重试。", "agy could not reach Google. Check your network or proxy, then try again.");
        case "no_metered_quota": return this.text("Google 没有返回这个账号的计量额度（部分套餐没有）。", "Google reported no metered quota for this account; some plans have none.");
        case "unexpected_output": return this.text("BotsTeam 无法识别这个 Antigravity 版本返回的额度格式。", "BotsTeam does not recognize the quota format from this Antigravity version.");
        case "probe_failed": return this.text("Antigravity 没有返回订阅额度，请稍后重试。", "Antigravity did not report the subscription quota. Try again later.");
        case "timeout": return this.text("查询订阅额度超时，请稍后重试。", "The quota check timed out. Try again later.");
        case "acp_usage_unavailable": return this.text("当前会话没有提供 /usage，未发送查询。", "This session did not offer /usage. No query was sent.");
      }
      return error?.message || this.text("查询订阅额度失败。", "The quota check failed.");
    },
    // Compact pool tag, e.g. "Gemini 5h 82% · wk 43%"; empty without a successful cache.
    antigravityQuotaTag(quota) {
      const shortName = name => /gemini/i.test(name) ? "Gemini" : /claude|gpt/i.test(name) ? "Claude/GPT" : /^all models$/i.test(name) ? this.text("全部模型", "All models") : name;
      return quotaGroups(quota).map(group => {
        const parts = group.buckets.map(bucket => {
          const value = bucket.disabled ? this.text("暂停", "paused") : quotaPercent(bucket.remaining_percent) + "%";
          const label = quotaFiveHour(bucket) ? "5h" : quotaWeekly(bucket) ? this.text("周", "wk") : group.buckets.length > 1 ? (bucket.name || bucket.id) : "";
          return label ? `${label} ${value}` : value;
        });
        return `${shortName(group.name)} ${parts.join(" · ")}`;
      }).join(" ｜ ");
    },
    antigravityPoolQuota(main, quota) {
      const tag = this.antigravityQuotaTag(quota);
      if (!tag) return;
      const stale = !!quota.last_error, el = node("span", "antigravity-pool-quota" + (stale ? " is-stale" : ""), tag);
      const at = quotaTime(quota.checked_at);
      el.title = this.text("订阅额度剩余", "Subscription quota left") + (at ? this.text(" · 更新于 ", " · updated ") + this.antigravityAgo(at) : "") + (stale ? this.text(" · 上次刷新失败", " · last refresh failed") : "");
      main.appendChild(el);
    },
    // Only a click reaches here: opening the panel or polling GET never probes quota.
    async antigravityRefreshQuota(panel, expected, viaACP = false) {
      if (this.antigravityPanel !== panel || panel.quotaBusy || (this.antigravityInfo?.active_account || "local") !== expected) return;
      if (viaACP && !this.antigravityInfo?.acp_quota_retry) return;
      panel.quotaBusy = expected; panel.quotaViaACP = viaACP; panel.quotaFailure = null; this.renderAntigravity();
      try {
        const body = viaACP ? { force: true, via_acp: true } : { force: true };
        const res = await this.json("/api/antigravity/quota", { method: "POST", headers: { "X-BotsTeam-ACP-Account": expected }, body });
        const info = this.antigravityInfo, quota = res?.quota;
        // A response for an account that is no longer selected is dropped, never shown on another row.
        if (this.antigravityPanel !== panel || !info || (info.active_account || "local") !== expected || res?.account_id !== expected || !quota || typeof quota !== "object") return;
        if (quota.status !== "ok" && quota.reason_code !== "not_signed_in" && quotaGroups(info.quota).length) {
          // e.g. runtime_too_old does not overwrite the cache: keep the old data, marked stale.
          panel.quotaFailure = { account: expected, status: quota.status, reason_code: quota.reason_code, message: quota.message };
          this.antigravityInfo = { ...info, acp_quota_retry: res.acp_quota_retry === true };
        } else {
          this.antigravityRead = (this.antigravityRead || 0) + 1; // an older GET must not roll this back
          const accounts = Array.isArray(info.accounts) ? info.accounts.map(account => account.id === expected ? { ...account, quota } : account) : info.accounts;
          this.antigravityInfo = { ...info, quota, accounts, acp_quota_retry: res.acp_quota_retry === true };
        }
      } catch (error) {
        if (this.antigravityPanel !== panel) return;
        panel.quotaFailure = { account: expected, message: error.message };
        await this.loadAntigravity(); // a 409 may mean another window switched the account
      } finally {
        if (this.antigravityPanel === panel) { panel.quotaBusy = ""; panel.quotaViaACP = false; this.renderAntigravity(); }
      }
    },
    antigravityQuota(info, panel, active, locked, lockedReason) {
      if (info.native_quota === false && active !== "local") {
        const section = node("section", "antigravity-quota");
        section.append(node("strong", "", this.text("订阅额度", "Subscription quota")),
          node("p", "field-hint antigravity-quota-note", info.native_quota_new_accounts
            ? this.text("旧登录和历史已保留。要在 BotsTeam 查额度，请点「添加 Google 账号」重新授权，可以用同一个 Google 账号。", "Your previous sign-in and history are unchanged. To see quota in BotsTeam, choose Add Google account and authorize again. You can use the same Google account.")
            : this.antigravityQuotaReason({ reason_code: "native_profile_required" }, info.version)));
        return section;
      }
      const quota = info.quota && typeof info.quota === "object" ? info.quota : null;
      const failure = panel.quotaFailure?.account === active ? panel.quotaFailure : null;
      const groups = quotaGroups(quota), tooOld = versionBelow(info.version, MIN_QUOTA_VERSION);
      const lastError = groups.length ? failure || quota.last_error || null : null;
      const section = node("section", "antigravity-quota" + (lastError ? " is-stale" : ""));
      const head = node("div", "antigravity-quota-head"), title = node("div", "antigravity-quota-title");
      title.appendChild(node("strong", "", this.text("订阅额度", "Subscription quota")));
      const checked = quotaTime(quota?.checked_at), attempted = quotaTime(quota?.last_attempt_at);
      let when = this.text("尚未查询", "Not checked yet");
      if (groups.length && checked) when = (lastError ? this.text("上次数据 · 刷新失败 · ", "Last data · refresh failed · ") : "") + this.text("更新于 ", "Updated ") + this.antigravityAgo(checked);
      else if (attempted) when = this.text("上次尝试 ", "Last tried ") + this.antigravityAgo(attempted);
      title.appendChild(node("span", "field-hint antigravity-quota-time", when));
      const busy = panel.quotaBusy === active;
      const loading = panel.quotaViaACP ? this.text("正在通过 ACP 查询…", "Checking via ACP…") : this.text("正在刷新…", "Refreshing…");
      const refresh = node("button", "grok-btn grok-btn-subtle antigravity-quota-refresh", busy ? loading : this.text("刷新额度", "Refresh quota"));
      refresh.type = "button"; refresh.disabled = !!(panel.quotaBusy || locked || tooOld);
      if (tooOld) refresh.title = this.antigravityQuotaReason({ reason_code: "runtime_too_old" }, info.version);
      else if (locked && lockedReason) refresh.title = lockedReason;
      const run = () => this.antigravityRefreshQuota(panel, active);
      refresh.addEventListener("click", run);
      head.append(title, refresh);
      section.appendChild(head);
      const retryRow = (className, text) => {
        const row = node("div", className); row.appendChild(node("span", "", text));
        if (!tooOld) {
          const retry = node("button", "text-btn antigravity-quota-retry", this.text("重试", "Retry"));
          retry.type = "button"; retry.disabled = refresh.disabled; retry.addEventListener("click", run);
          row.appendChild(retry);
          if (info.acp_quota_retry === true && active !== "local" && !info.suspended && !quota?.last_via_acp) {
            const acp = node("button", "text-btn antigravity-quota-acp", this.text("改用 ACP 查询", "Check via ACP"));
            acp.type = "button"; acp.disabled = refresh.disabled;
            acp.title = this.text("在独立会话中执行 /usage，不向当前对话发送消息。", "Use /usage in a separate session without messaging this chat.");
            acp.addEventListener("click", () => this.antigravityRefreshQuota(panel, active, true));
            row.appendChild(acp);
          }
        }
        section.appendChild(row);
      };
      const tooOldError = tooOld || [quota, lastError, failure].some(e => e?.reason_code === "runtime_too_old");
      if (tooOldError) section.appendChild(node("p", "subscription-warning antigravity-quota-upgrade", this.antigravityQuotaReason({ reason_code: "runtime_too_old" }, info.version)));
      if (lastError) {
        if (lastError.reason_code !== "runtime_too_old") retryRow("antigravity-quota-note is-stale", this.text("上次数据 · 刷新失败：", "Last data · refresh failed: ") + this.antigravityQuotaReason(lastError, info.version));
      } else if (!groups.length) {
        const error = failure || (quota && quota.status !== "ok" ? quota : null);
        if (error && ["not_signed_in", "native_profile_required"].includes(error.reason_code)) section.appendChild(node("p", "field-hint antigravity-quota-note", this.antigravityQuotaReason(error, info.version)));
        else if (error && error.reason_code !== "runtime_too_old") retryRow("antigravity-quota-note subscription-login-error", this.antigravityQuotaReason(error, info.version));
        else if (!error && !tooOld) section.appendChild(node("p", "field-hint antigravity-quota-note", this.text("还没有额度数据。点「刷新额度」由官方 agy 在本机查询，不消耗模型 Token。", "No quota data yet. Refresh quota asks the official agy on this computer; it uses no model tokens.")));
      }
      for (const group of groups) {
        const box = node("div", "antigravity-quota-group");
        box.appendChild(node("div", "antigravity-quota-group-name", group.name));
        // A disabled 5h bucket resumes with the weekly window of the same group.
        const weeklyReset = quotaTime(group.buckets.find(bucket => quotaWeekly(bucket) && !bucket.disabled && bucket.resets_at)?.resets_at);
        for (const bucket of group.buckets) {
          const percent = bucket.disabled ? 0 : quotaPercent(bucket.remaining_percent);
          const row = node("div", "antigravity-quota-bucket" + (bucket.disabled ? " is-disabled" : ""));
          if (bucket.description) row.title = bucket.description;
          const label = quotaFiveHour(bucket) ? this.text("5 小时窗口", "5-hour window") : quotaWeekly(bucket) ? this.text("每周", "Weekly") : (bucket.name || bucket.id || group.name);
          const line = node("div", "antigravity-quota-line");
          line.append(node("span", "antigravity-quota-label", label), node("span", "antigravity-quota-value", bucket.disabled ? this.text("已暂停", "Paused") : this.text(`剩余 ${percent}%`, `${percent}% left`)));
          const bar = node("div", "antigravity-quota-bar"), fill = node("span", "antigravity-quota-fill");
          bar.setAttribute?.("role", "progressbar"); bar.setAttribute?.("aria-valuemin", "0"); bar.setAttribute?.("aria-valuemax", "100"); bar.setAttribute?.("aria-valuenow", String(percent));
          bar.setAttribute?.("aria-label", `${group.name} · ${label}`);
          fill.dataset.level = bucket.disabled ? "empty" : quotaLevel(percent);
          fill.style.width = percent + "%";
          bar.appendChild(fill);
          row.append(line, bar);
          if (bucket.disabled) {
            let text = quotaFiveHour(bucket)
              ? this.text("本周额度已用尽（5 小时窗口暂停）", "Weekly quota used up (5-hour window paused)")
              : this.text("当前周期额度已暂停", "Quota window paused");
            if (quotaFiveHour(bucket)) {
              const wait = weeklyReset - Date.now(), at = weeklyReset ? new Date(weeklyReset).toLocaleString() : "";
              if (weeklyReset && wait > 0) text += this.text(`，预计 ${this.antigravityDuration(wait)}后随周限恢复（${at}）`, ` · resumes with the weekly reset in ${this.antigravityDuration(wait)} (${at})`);
              else if (weeklyReset) text += this.text("，周限重置时间已到，刷新后更新", " · the weekly reset time has passed; refresh to update");
            }
            row.appendChild(node("p", "antigravity-quota-meta is-paused", text));
          } else if (quotaTime(bucket.resets_at)) {
            const meta = node("p", "antigravity-quota-meta", this.antigravityResetIn(quotaTime(bucket.resets_at)));
            meta.title = new Date(quotaTime(bucket.resets_at)).toLocaleString();
            row.appendChild(meta);
          }
          box.appendChild(row);
        }
        section.appendChild(box);
      }
      section.appendChild(node("p", "field-hint", this.text(
        "显示订阅窗口的剩余百分比，不代表订阅等级、AI Credits 或即时限流。仅在手动查询额度或检查登录与模型时更新，不会自动轮询。",
        "Shows the remaining share of each subscription window, not the plan tier, AI Credits or instant rate limits. Updated only on manual quota or sign-in checks; never polled.")));
      return section;
    },
    // Reason codes from the isolation check (§5.1), localized; English backend text as a fallback.
    antigravityIsolationReason(caps) {
      const code = caps.isolation_reason_code;
      if (code === "runtime_too_old") {
        const min = caps.isolation_min_version;
        return min ? this.text(`需要 Antigravity ${min} 或更新版本，请点“更新”`, `Antigravity ${min} or newer is required; click Update`)
          : this.text("Antigravity 版本过旧，请更新", "Antigravity is too old; click Update");
      }
      if (code === "build_unverified") return this.text("此版本尚未通过独立账号验证，请使用已验证的兼容版", "this build has not been verified for separate accounts; use a verified build");
      if (code === "image_mismatch") return this.text("运行时文件与安装记录不一致，请重新安装", "the runtime differs from its installation record; reinstall Antigravity");
      if (code === "architecture_mismatch") return this.text("运行时不是适用于本机架构的 Windows 程序，请重新安装", "the runtime is not a compatible Windows executable; reinstall Antigravity");
      if (code === "check_failed") return this.text("这个 agy 版本没有确认会把登录单独保存", "this agy version did not confirm that it stores sign-ins separately");
      if (code === "check_timeout") return this.text("检查超时", "the check timed out");
      return caps.isolation_reason || this.text("隔离检查未通过", "the isolation check did not pass");
    },
    antigravityRotation(info, panel, act, disabled) {
      const auto = node("label", "antigravity-pool-auto"), box = node("input", "");
      box.type = "checkbox"; box.checked = !!info.auto_rotate; box.disabled = !!(panel.busy || this.busy || maintaining(info) || disabled);
      box.addEventListener("change", () => {
        const on = box.checked;
        if (on && !confirm(this.text(
          "开启后，使用中的账号因额度或限流停下时，BotsTeam 换到列表里下一个已登录的账号继续同一任务，之后就一直用它，直到它也停下再换下一个（到底回到第一个）。同一任务里所有账号都停下时才改用 Bot 的备用模型。Google 官方 FAQ 写明消费方案不支持自动轮换账号，账号可能被停用，风险由你承担。继续开启？",
          "When on, if the account in use stops on quota or a rate limit, BotsTeam moves to the next signed-in account in the list and continues the same task; that account then stays in use until it stops too (wrapping to the first). The Bot's fallback model is used only when every account has stopped for that task. Google's FAQ says automated account rotation is not supported on consumer plans and accounts may be suspended; you accept that risk. Turn it on?"))) { box.checked = false; return; }
        act("rotation", { enabled: on });
      });
      auto.append(box, node("span", "", this.text("额度用完或被限流时自动换到下一个号继续（自担风险）", "Move to the next account automatically on quota or rate limits (your risk)")));
      return auto;
    },
    // Windows (local_account "consent"): one list — separate-profile accounts in
    // registry order, then the local default account behind its consent gate.
    antigravityWindowsPool(info, panel, active, caps, act) {
      const pool = node("section", "antigravity-pool antigravity-windows");
      const head = node("div", "antigravity-pool-head");
      head.append(node("strong", "", this.text("Google 账号", "Google accounts")),
        node("span", "field-hint", this.text(
          "每个独立账号的登录单独保存在 BotsTeam 数据目录里，只有你的 Windows 用户能访问，不使用也不改动本机默认登录（官方 IDE/CLI）。Windows 上没有 macOS 那样的加密卷和进程沙箱：以你的 Windows 用户身份运行的程序，包括 Antigravity 执行的命令，技术上能读取这些登录文件。",
          "Each separate account's sign-in is stored on its own in the BotsTeam data folder, accessible only to your Windows user. It never uses or changes this computer's default sign-in (official IDE/CLI). Windows has no encrypted volume or process sandbox like macOS: programs running as your Windows user, including commands Antigravity runs, can technically read these sign-in files.")));
      if (info.running && !info.account_maintenance) head.appendChild(node("span", "field-hint", this.text("正在运行的任务继续用原账号，切换仅对新启动的 Run 生效。", "Running tasks keep their original account. Switching applies to new runs.")));
      pool.appendChild(head);
      const state = caps.isolation_state, ready = isolationReady(caps);
      if (state === "checking") pool.appendChild(node("p", "field-hint antigravity-isolation", this.text("正在检查此版本 agy 能否单独保存每个账号的登录…", "Checking whether this agy version can store each account's sign-in separately…")));
      else if (!ready && state !== "not_installed") {
        const banner = node("div", "subscription-warning antigravity-isolation");
        banner.appendChild(node("p", "", this.text("独立账号暂不可用：", "Separate accounts are unavailable: ") + this.antigravityIsolationReason(caps) + this.text("。本机默认账号不受影响。", ". The default account is unaffected.")));
        const recheck = node("button", "grok-btn grok-btn-subtle", panel.busy === "isolation/check" ? this.text("正在检查…", "Checking…") : this.text("重新检查", "Check again"));
        recheck.type = "button"; recheck.disabled = !!(panel.busy || this.busy || maintaining(info) || info.install?.state === "running");
        recheck.addEventListener("click", () => act("isolation/check", {}));
        const row = node("div", "subscription-login-actions"); row.appendChild(recheck); banner.appendChild(row);
        pool.appendChild(banner);
      }
      const signing = info.login?.state === "running";
      const selectionLocked = !!(panel.busy || this.busy || info.account_maintenance || signing);
      const consentLocked = !!(panel.busy || this.busy || info.account_maintenance || signing || info.running);
      const accounts = (info.accounts || []).filter(account => account.id !== "local");
      const list = node("ul", "antigravity-pool-list");
      const defaultTag = title => title.appendChild(node("span", "subscription-status is-on", this.text("默认账号", "Default account")));
      for (const account of accounts) {
        const on = account.id === active, row = node("li", "antigravity-pool-row" + (on ? " is-active" : ""));
        const main = node("div", "antigravity-pool-main"), title = node("div", "antigravity-pool-title");
        title.appendChild(node("span", "antigravity-pool-name", account.email || account.name));
        if (on) defaultTag(title);
        main.appendChild(title);
        if (!account.email) main.appendChild(node("span", "field-hint", on && signing
          ? this.text("正在等待 Google 登录…", "Waiting for Google sign-in…")
          : account.signed_in === false ? this.text("未登录", "Not signed in") : this.text("尚未登录或检查", "Not signed in or checked yet")));
        if (state === "unverified") main.appendChild(node("span", "field-hint", this.text("此 agy 版本未通过隔离检查，暂停使用", "This agy version has not passed the isolation check; paused")));
        this.antigravityPoolQuota(main, account.quota || (on ? info.quota : null));
        row.appendChild(main);
        const tools = node("div", "antigravity-pool-tools");
        if (!on) {
          const use = node("button", "grok-btn grok-btn-subtle", this.text("切换", "Switch"));
          use.type = "button"; use.disabled = selectionLocked || !ready;
          if (!ready) use.title = this.antigravityIsolationReason(caps);
          use.addEventListener("click", () => act("accounts/select", { id: account.id }));
          tools.appendChild(use);
        }
        const remove = node("button", "grok-btn grok-btn-danger", this.text("删除", "Delete"));
        remove.type = "button"; remove.disabled = selectionLocked || !!info.running;
        remove.addEventListener("click", () => act("accounts/delete", { id: account.id }, this.text(
          `删除 ${account.email || account.name}？会清除它在这台电脑上的登录和 Antigravity 会话，不影响 Google 账号本身。`,
          `Delete ${account.email || account.name}? This removes its sign-in and Antigravity sessions on this computer; the Google account itself is unaffected.`)));
        tools.appendChild(remove);
        row.appendChild(tools);
        list.appendChild(row);
      }
      // The local default account: always last, never rotated, usable only after consent.
      const consent = !!caps.local_account_consent, local = (info.accounts || []).find(account => account.id === "local") || {};
      const localOn = active === "local", row = node("li", "antigravity-pool-row antigravity-local" + (localOn ? " is-active" : ""));
      const main = node("div", "antigravity-pool-main"), title = node("div", "antigravity-pool-title");
      title.append(node("span", "antigravity-pool-name", this.text("本机默认账号", "Default account on this computer")),
        node("span", "subscription-status antigravity-shared-tag", this.text("与官方 IDE/CLI 共用", "Shared with the official IDE/CLI")));
      if (localOn) defaultTag(title);
      main.appendChild(title);
      const email = consent ? (localOn && info.account) || local.email : "";
      if (!consent) main.appendChild(node("span", "field-hint", this.text("未同意前，BotsTeam 不会检查这份登录、启动 Antigravity Run，也不沿用以前的检查结果。", "Until you agree, BotsTeam does not check this sign-in, start Antigravity runs or reuse earlier check results.")));
      else if (email) main.appendChild(node("span", "field-hint", email));
      else main.appendChild(node("span", "field-hint", localOn && signing ? this.text("正在等待 Google 登录…", "Waiting for Google sign-in…")
        : local.signed_in === false || (localOn && info.signed_in === false) ? this.text("未登录", "Not signed in") : this.text("尚未登录或检查", "Not signed in or checked yet")));
      if (consent) this.antigravityPoolQuota(main, local.quota || (localOn ? info.quota : null));
      row.appendChild(main);
      const tools = node("div", "antigravity-pool-tools");
      if (!consent) {
        const allow = node("button", "grok-btn grok-btn-subtle", this.text("授权使用…", "Authorize…"));
        allow.type = "button"; allow.disabled = consentLocked;
        allow.addEventListener("click", () => act("consent", { consented: true }, this.text(
          "允许 BotsTeam 使用这台电脑上 agy 的默认 Google 登录？它可能与官方 Antigravity IDE 或 CLI 是同一个身份，BotsTeam 不能为它单独加密或隔离。之后可随时在这里撤销。",
          "Allow BotsTeam to use agy's default Google sign-in on this computer? It may be the same identity as the official Antigravity IDE or CLI, and BotsTeam cannot encrypt or isolate it separately. You can withdraw this here at any time.")));
        tools.appendChild(allow);
      } else {
        if (!localOn) {
          const use = node("button", "grok-btn grok-btn-subtle", this.text("切换", "Switch"));
          use.type = "button"; use.disabled = selectionLocked;
          use.addEventListener("click", () => act("accounts/select", { id: "local" }));
          tools.appendChild(use);
        }
        const revoke = node("button", "text-btn", this.text("撤销授权", "Withdraw consent"));
        revoke.type = "button"; revoke.disabled = consentLocked;
        revoke.addEventListener("click", () => act("consent", { consented: false }));
        tools.appendChild(revoke);
      }
      row.appendChild(tools);
      list.appendChild(row);
      pool.appendChild(list);
      if (accounts.length) {
        pool.appendChild(this.antigravityRotation(info, panel, act, !ready));
        pool.appendChild(node("p", "field-hint", this.text("只在独立账号之间切换，本机默认账号不参与。", "Switches only between separate accounts; the default account is never used.")));
      }
      return pool;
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
        this.antigravityPoolQuota(main, account.quota || (on ? info.quota : null));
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
          `删除 ${account.email || account.name}？会清除它在这台电脑上的登录和 Antigravity 会话，不影响 Google 账号本身。`,
          `Delete ${account.email || account.name}? This removes its sign-in and Antigravity sessions on this computer; the Google account itself is unaffected.`)));
        tools.appendChild(remove);
        row.appendChild(tools);
        list.appendChild(row);
      }
      if (accounts.length) pool.appendChild(list);
      if (accounts.length) pool.appendChild(this.antigravityRotation(info, panel, act));
      else pool.appendChild(node("p", "field-hint", this.text("还没有账号。点「+ 添加 Google 账号」，用 Google 登录即可添加。", "No accounts yet. Use + Add Google account to sign in with Google.")));
      return pool;
    },
    // Hosts without isolated accounts (Windows first release): agy's own default
    // sign-in on this computer, used only after explicit consent. No pool, no
    // add/switch/delete/rotation; the backend rejects those as well.
    antigravityLocalAccount(info, panel, caps, act) {
      const box = node("section", "antigravity-pool antigravity-local"), head = node("div", "antigravity-pool-head");
      const consent = !!caps.local_account_consent;
      head.append(node("strong", "", this.text("本机默认 Google 账号", "This computer's default Google account")),
        node("span", "field-hint", this.text(
          "这里使用 agy 在这台电脑上的默认登录，可能与官方 Antigravity IDE 或 CLI 共用同一个 Google 身份。它不是独立加密的账号：同一系统用户下的其他程序也能使用这份登录。不支持添加、切换、删除账号或自动换号。",
          "This uses agy's default sign-in on this computer, which may share the same Google identity as the official Antigravity IDE or CLI. It is not a separately encrypted account: other programs running as the same OS user can use this sign-in. Adding, switching, deleting accounts and automatic switching are unavailable.")));
      box.appendChild(head);
      const local = (info.accounts || []).find(account => account.id === "local") || {};
      const row = node("div", "antigravity-pool-row is-active"), main = node("div", "antigravity-pool-main");
      main.appendChild(node("span", "antigravity-pool-name", consent && (info.account || local.email) ? (info.account || local.email) : this.text("本机默认账号", "Default account")));
      if (!consent) main.appendChild(node("span", "field-hint", this.text("未同意前，BotsTeam 不会检查这份登录、启动 Antigravity Run，也不沿用以前的检查结果。", "Until you agree, BotsTeam does not check this sign-in, start Antigravity runs or reuse earlier check results.")));
      else if (!info.signed_in) main.appendChild(node("span", "field-hint", info.login?.state === "running" ? this.text("正在等待 Google 登录…", "Waiting for Google sign-in…") : this.text("未登录", "Not signed in")));
      row.appendChild(main); box.appendChild(row);
      const label = node("label", "antigravity-pool-auto antigravity-consent"), check = node("input", "");
      check.type = "checkbox"; check.checked = consent;
      check.disabled = !!(panel.busy || this.busy || maintaining(info) || info.running || info.login?.state === "running");
      check.addEventListener("change", () => {
        const on = check.checked;
        if (on && !confirm(this.text(
          "允许 BotsTeam 使用这台电脑上 agy 的默认 Google 登录？它可能与官方 Antigravity IDE 或 CLI 是同一个身份，BotsTeam 不能为它单独加密或隔离。之后可随时在这里撤销。",
          "Allow BotsTeam to use agy's default Google sign-in on this computer? It may be the same identity as the official Antigravity IDE or CLI, and BotsTeam cannot encrypt or isolate it separately. You can withdraw this here at any time."))) { check.checked = false; return; }
        act("consent", { consented: on });
      });
      label.append(check, node("span", "", this.text("我同意 BotsTeam 使用本机默认 Google 账号", "I agree to let BotsTeam use this computer's default Google account")));
      box.appendChild(label);
      return box;
    },
    // The right-side panel is preferred; headless is only a fallback. A missing
    // fallback is not a main failure while the panel is available.
    antigravityBrowser(info, caps) {
      const out = [], hint = text => out.push(node("p", "field-hint", text));
      if (!caps.known) {
        hint(this.text(
          "仅 Antigravity ACP 模型自动使用无界面浏览器，无需开关。首次运行会准备官方工具；Chrome 仅在需要浏览时启动，不使用日常档案或保留登录。需要本机 Chrome 和 Node.js/npm。",
          "Headless browsing is automatic only for Antigravity ACP models. The first run prepares the official tool; Chrome starts when needed, without your regular profile or saved sign-ins. Requires local Chrome and Node.js/npm."));
        if (info.headless_browser_error) out.push(node("p", "subscription-login-error", info.headless_browser_error));
        return out;
      }
      const reason = caps.headless_reason || info.headless_browser_error || "", state = caps.headless_state;
      const visible = this.text("右侧浏览器面板：你能看到页面和每一步操作。", "Right-side Browser panel: you can see the page and every step.");
      const hidden = this.text("无界面临时浏览器：页面不可见，使用临时档案，不使用你的日常浏览器档案或已保存的登录。需要 Chrome 或 Edge 与 Node.js，首次准备官方工具时还需要 npm。", "Headless temporary browser: the page is not visible; it uses a temporary profile, never your regular browser profile or saved sign-ins. Needs Chrome or Edge and Node.js; npm only for the first preparation of the official tool.");
      const note = this.text("这是本机当前状态，每个 Run 启动时会重新判断；SSH 项目、无浏览器权限的角色或没有工作目录时不提供浏览器。", "This is the computer's current state; each run decides again when it starts. SSH projects, roles without Browser and runs without a working folder get no browser.");
      if (caps.browser_preferred === "panel") {
        hint(this.text("本地 Antigravity Run 需要浏览器时优先使用右侧面板，无需 Chrome、Node.js 或 npm；面板启动前离线时才改用无界面临时浏览器。", "Local Antigravity runs use the right-side Browser panel when they need a browser; no Chrome, Node.js or npm is needed. The headless browser is used only if the panel is offline when a run starts."));
        hint(visible + " " + hidden);
        if (state === "unavailable") hint(this.text("备用无界面浏览器暂不可用", "The headless fallback is unavailable") + (reason ? this.text("：", ": ") + reason : "") + this.text("。右侧面板在线时不影响使用。", ". This does not matter while the panel is online."));
      } else if (caps.browser_preferred === "headless") {
        hint(this.text("右侧面板当前不可用，本地 Antigravity Run 需要浏览器时改用无界面临时浏览器。", "The right-side panel is unavailable now, so local Antigravity runs use the headless browser when they need one."));
        hint(hidden);
        if (state === "preparable") hint(this.text("首次需要浏览器时会准备官方工具。", "The official tool is prepared the first time a browser is needed."));
        if (state === "unavailable") out.push(node("p", "subscription-login-error", reason || this.text("无界面浏览器不可用。", "The headless browser is unavailable.")));
      } else {
        hint(this.text("当前没有可供 Antigravity Run 使用的浏览器。普通文字任务不受影响。", "No browser is available to Antigravity runs right now. Text tasks are not affected."));
        if (reason) hint(this.text("无界面浏览器：", "Headless browser: ") + reason);
      }
      hint(note);
      return out;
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
      const caps = capabilities(info), isolated = caps.account_mode === "isolated", localMode = caps.account_mode === "local_default";
      const noAccount = caps.account_mode === "unavailable", waitingConsent = localMode && !caps.local_account_consent;
      // Windows merged list (§6.1): consent gates `local`; the isolation check gates separate accounts.
      const windowsList = isolated && consentList(caps), ready = isolationReady(caps);
      const localWaiting = windowsList && active === "local" && !caps.local_account_consent;
      const separatePaused = windowsList && active !== "local" && !ready;
      const head = node("header", "subscription-head");
      let status = this.text("未安装", "Not installed"), on = false;
      if (info?.suspended) status = this.text("已停用（账号被 Google 限制）", "Stopped (account restricted by Google)");
      else if (info?.installed && noAccount) status = this.text("此系统暂无可用账号方式", "No account mode on this system");
      else if (info?.installed && localWaiting) status = this.text("请添加 Google 账号或授权本机默认账号", "Add a Google account or authorize the default account");
      else if (info?.installed && separatePaused) status = this.text("独立账号暂停使用", "Separate accounts paused");
      else if (info?.installed && waitingConsent) status = this.text("需要你同意使用本机账号", "Needs your consent to use the local account");
      else if (info?.installed && isolated && info.needs_account) status = this.text("请添加 Google 账号", "Add a Google account");
      else if (info?.installed && info.signed_in) { status = this.text("已登录", "Signed in") + (info.account ? " · " + info.account : ""); on = true; }
      else if (info?.installed) status = this.text("已安装 · 未登录", "Installed · not signed in");
      head.append(node("h4", "", NAME), node("span", "subscription-status" + (on ? " is-on" : ""), status));
      box.appendChild(head);
      if (panel.error) box.appendChild(node("p", "subscription-login-error", panel.error));
      box.appendChild(node("p", "field-hint", this.text(
        "BotsTeam 通过 ACP 运行 Google 官方 agy。请在 Google 页面授权；如果 agy 要求一次性授权码，只在下方登录框提交，不要发到聊天。BotsTeam 不读取或解析账号令牌，额度由官方 agy CLI 本地查询返回。",
        "BotsTeam runs Google's official agy over ACP. Authorize on Google's page. If agy asks for a one-time code, submit it only in the sign-in form below, never in chat. BotsTeam does not read or parse account tokens; quota is reported locally by the official agy CLI.")));
      if (info?.installed && windowsList) box.appendChild(this.antigravityWindowsPool(info, panel, active, caps, act));
      else if (info?.installed && isolated && Array.isArray(info.accounts)) box.appendChild(this.antigravityPool(info, panel, active, act));
      else if (info?.installed && localMode) box.appendChild(this.antigravityLocalAccount(info, panel, caps, act));
      else if (info?.installed && noAccount) box.appendChild(node("p", "subscription-login-error", this.text(
        "这台电脑上没有可用的 Antigravity 账号方式：BotsTeam 不会改用 IDE 的登录，也不能在此系统上创建独立账号。",
        "No Antigravity account mode is available on this computer: BotsTeam will not fall back to the IDE sign-in and cannot create separate accounts on this system.")));
      // On Windows the status line and isolation banner already explain a missing consent or check.
      if (info?.installed && caps.known && caps.local_acp === false && !(windowsList && (!caps.local_account_consent || !ready))) box.appendChild(node("p", "field-hint", this.text("这台电脑暂不支持运行本地 Antigravity Run。", "Local Antigravity runs are not available on this computer yet.")));
      const actions = node("div", "subscription-actions");
      // Main and runtime actions (add, sign in, check, sign out, update, remove) are all
      // maintenance operations; the sign-in cancel and code form are built separately.
      const button = (label, kind, onClick, disabled) => {
        const b = node("button", "grok-btn " + kind, label); b.type = "button"; b.disabled = !!(disabled || panel.busy || this.busy || maintaining(info));
        b.addEventListener("click", onClick); actions.appendChild(b); return b;
      };
      const installing = info?.install?.state === "running", signing = info?.login?.state === "running";
      const runtime = node("div", "subscription-actions antigravity-runtime");
      const compat = info.compatible_runtime || "";
      const installLabel = installing ? this.text("正在安装…", "Installing…") : compat
        ? this.text(`安装 Antigravity ${compat}（独立账号兼容版）`, `Install Antigravity ${compat} (separate-account build)`)
        : this.text("安装 Antigravity（约 90 MB）", "Install Antigravity (~90 MB)");
      const updateLabel = installing ? this.text("正在更新…", "Updating…") : compat
        ? (info.version === compat ? this.text(`重装 ${compat}`, `Reinstall ${compat}`)
          : this.text(`安装兼容版 ${compat}`, `Install compatible build ${compat}`))
        : this.text("更新", "Update");
      const installRuntime = () => act("install", undefined, info.installed && compat && info.version !== compat
        ? this.text(`将 BotsTeam 管理的 Antigravity 换成已验证的官方 ${compat}。不会更改系统安装的 agy、你的登录或会话。继续？`,
          `Replace BotsTeam's managed Antigravity with the verified official ${compat} build? System agy, sign-ins, and conversations are unchanged.`)
        : undefined);
      const runtimeButton = (label, kind, onClick, disabled) => {
        const b = node("button", "grok-btn " + kind, label); b.type = "button"; b.disabled = !!(disabled || panel.busy || this.busy || maintaining(info));
        b.addEventListener("click", onClick); runtime.appendChild(b); return b;
      };
      const runtimeMaintenance = () => {
        runtimeButton(updateLabel, "grok-btn-subtle", installRuntime, installing || info.running);
        runtimeButton(this.text("删除运行时", "Remove runtime"), "grok-btn-danger", () => act("uninstall", {}, this.text("删除已下载的 Antigravity 运行时？登录和对话记录会保留。", "Remove the downloaded Antigravity runtime? Sign-in and conversations are kept.")), info.running);
      };
      // Windows: the first separate account needs an informed confirmation (§6.3-B); cancel sends nothing.
      const firstSeparate = windowsList && !(info.accounts || []).some(account => account.id !== "local");
      const addAccount = () => {
        const b = button(panel.busy === "accounts/new" ? this.text("正在打开 Google 登录…", "Opening Google sign-in…") : this.text("+ 添加 Google 账号", "+ Add Google account"),
          info.needs_account ? "grok-btn-primary" : "grok-btn-subtle", () => act("accounts/new", {}, firstSeparate ? this.text(
            "在 Windows 上添加独立 Google 账号：官方 agy 会把登录保存为这台电脑上一个单独的登录文件，不写入 Windows 凭据管理器，也不影响官方 IDE/CLI 的登录。它没有额外的加密卷或进程沙箱，同一 Windows 用户下的程序（包括 Antigravity 执行的命令）技术上可以读取。继续并打开 Google 登录？",
            "Add a separate Google account on Windows: the official agy saves its sign-in as its own file on this computer, not in Windows Credential Manager, and the official IDE/CLI sign-in is unaffected. There is no extra encrypted volume or process sandbox, so programs running as the same Windows user (including commands Antigravity runs) can technically read it. Continue and open Google sign-in?") : undefined),
          signing || !!info.running || !!info.suspended || (windowsList && !ready));
        if (windowsList && !ready) b.title = caps.isolation_state === "checking" ? this.text("正在检查隔离…", "Isolation check in progress…") : this.antigravityIsolationReason(caps);
        return b;
      };
      if (!info?.supported) box.appendChild(node("p", "field-hint", this.text("这个系统没有 Antigravity CLI 发行版。", "Antigravity CLI has no release for this system.")));
      else if (!info?.installed) button(installLabel, "grok-btn-primary", installRuntime, installing || info.running);
      else if (noAccount || waitingConsent) {
        runtimeMaintenance();
      } else if (isolated && info.needs_account) {
        addAccount();
        runtimeMaintenance();
      } else {
        // A paused separate account (Windows, isolation not ready) is rejected by the backend: disable its maintenance.
        button(signing ? this.text("等待浏览器登录…", "Waiting for browser sign-in…") : info.signed_in ? this.text("重新登录当前账号", "Sign in again to this account") : this.text("用 Google 登录", "Sign in with Google"), info.signed_in ? "grok-btn-subtle" : "grok-btn-primary", () => act("login"), signing || !!info.running || !!info.suspended || separatePaused);
        button(panel.busy === "refresh" ? this.text("正在检查…", "Checking…") : this.text("检查登录与模型", "Check sign-in and models"), "grok-btn-subtle", () => act("refresh"), signing || info.running || separatePaused);
        if (isolated && active !== "local" && info.signed_in) button(this.text("退出当前独立账号", "Sign out of this account"), "grok-btn-subtle", () => act("logout", {}, this.text("只退出当前独立账号，保留其会话。继续？", "Sign out of this named account only and keep its conversations?")), signing || info.running || separatePaused);
        if (isolated) addAccount();
        runtimeMaintenance();
      }
      box.appendChild(actions);
      if (info?.install?.state === "running") box.appendChild(node("p", "field-hint", { manifest: this.text("读取官方发行清单…", "Reading the official release manifest…"), downloading: this.text("下载并校验官方发行文件…", "Downloading and verifying the official release…"), extracting: this.text("解压中…", "Extracting…") }[info.install.phase] || ""));
      if (info?.install?.state === "failed") box.appendChild(node("p", "subscription-login-error", info.install.phase === "isolation_protected"
        ? this.text("新版本尚未通过独立账号验证，已保留当前版本。", "The update is not verified for separate accounts. The current version was kept.") : info.install.error));
      if (signing) {
        const login = node("div", "subscription-login"); login.dataset.status = "running";
        const manual = info.login.phase === "code";
        login.appendChild(node("strong", "subscription-login-title", manual
          ? this.text("打开 Google 授权页面，将显示的一次性授权码贴到下方。", "Open Google's sign-in page and paste its one-time authorization code below.")
          : this.text("请在这台电脑打开的浏览器中完成 Google 登录", "Finish Google sign-in in the browser on this computer")));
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
      // Quota for the selected account: between the pool/actions and the model list. A Run in
      // progress does not lock it; sign-in and account maintenance (the backend rejects) do.
      if (info?.installed && !noAccount && !waitingConsent && !localWaiting && !(isolated && info.needs_account)) {
        const lockedReason = signing ? this.text("登录进行中", "Sign-in in progress")
          : maintaining(info) || panel.busy ? this.text("账号维护中", "Account maintenance in progress")
          : separatePaused ? this.antigravityIsolationReason(caps) : "";
        box.appendChild(this.antigravityQuota(info, panel, active, !!lockedReason, lockedReason));
      }
      if (info?.suspended) {
        const s = node("div", "subscription-warning");
        s.append(node("strong", "", this.text("Google 报告这个账号违反了 Antigravity 条款，BotsTeam 已停止使用。", "Google reported this account for an Antigravity Terms violation; BotsTeam stopped using it.")),
          node("p", "", this.text("先在浏览器撤销第三方授权（myaccount.google.com/permissions），再按官方流程申诉；每个账号只有一次恢复机会。", "Revoke third-party access at myaccount.google.com/permissions, then appeal through Google's form; each account gets a single reinstatement.")));
        const row = node("div", "subscription-login-actions"), appeal = node("a", "grok-btn grok-btn-subtle", this.text("打开申诉表", "Open the appeal form"));
        appeal.href = "https://forms.gle/hGzM9MEUv2azZsrb9"; appeal.rel = "noopener noreferrer"; appeal.target = "_blank";
        appeal.addEventListener("click", event => { event.preventDefault(); external(appeal.href); });
        const clear = node("button", "grok-btn grok-btn-danger", this.text("申诉已恢复，解除停用", "Appeal succeeded — clear")); clear.type = "button";
        clear.disabled = !!panel.busy || maintaining(info); clear.addEventListener("click", () => act("clear-suspension", {}, this.text("确认 Google 已恢复这个账号？解除后 BotsTeam 会再次使用它。", "Confirm Google reinstated this account? BotsTeam will use it again.")));
        row.append(appeal, clear); s.appendChild(row); box.appendChild(s);
      }
      const rules = node("div", "subscription-warning");
      rules.appendChild(node("strong", "", this.text("BotsTeam 使用范围", "How BotsTeam uses Antigravity")));
      const list = node("ul", "antigravity-rules"), osName = OS_NAMES[caps.host_os] || "";
      const ssh = caps.known && caps.ssh_acp === false
        ? ["SSH 项目暂不支持 Antigravity" + (caps.ssh_reason ? "：" + caps.ssh_reason : "。") + "SSH 项目仍可使用 Pi 模型。", "Antigravity is not available for SSH projects" + (caps.ssh_reason ? ": " + caps.ssh_reason : ".") + " SSH projects can still use Pi models."]
        : null;
      for (const [zh, en] of [
        ["可从桌面 App、已登录的手机或网页直聊，也可让协调在本轮派工和续改。agy 始终在运行 BotsTeam 的这台电脑上运行。", "Chat from the desktop app or a signed-in mobile or web client. The coordinator can assign work and follow-up changes in the same turn. agy always runs on the computer running BotsTeam."],
        ssh || ["SSH 直聊和交互式团队派工共用 Remote SSH 工具和审批，不支持附件、图片读取、浏览器或本机工具。ACP 可接交互式团队的自动审查，SSH 审查只使用只读文件工具。工作流步骤和 Loop 不使用 Antigravity。", "SSH chats and interactive assignments share Remote SSH tools and approvals; attachments, image reads, browsers, and local tools are unavailable. ACP supports automatic review in interactive teams; SSH review uses read-only file tools. Workflow steps and Loops do not use Antigravity."],
        ["Antigravity 任务与其他任务共用 BotsTeam 的并发 Run 名额。", "Antigravity runs share BotsTeam's concurrent run slots with other runs."],
        ...(isolated ? [["自动换号默认关闭；Google 官方 FAQ 写明消费方案不支持自动轮换账号，开启即表示你接受账号被停用的风险。不要让它挂着过夜跑无人值守的任务。", "Automatic account switching is off by default; Google's FAQ says automated account rotation is not supported on consumer plans, so turning it on means you accept the risk of suspension. Do not leave unattended overnight tasks running."]] : []),
        [`在本地项目中，agy 以你的${osName ? ` ${osName} ` : "系统"}用户身份运行原生工具，包括访问项目外文件；Antigravity 与${osName ? ` ${osName} ` : "操作系统"}决定原生权限。`, `On local projects, agy runs native tools as your ${osName || "OS"} user, including outside the project. Antigravity and ${osName || "the operating system"} govern native access.`],
        ["本地项目可让调研角色查资料、读开源源码和比较方案；需要浏览器交互时，优先使用右侧浏览器面板，备用为隔离的无界面浏览器。", "On local projects, the Researcher can look up sources, read open-source code and compare solutions. Browser interaction uses the right-side Browser panel, with an isolated headless browser as the fallback."],
        ...(windowsList ? [["卸载 BotsTeam 不会自动删除独立账号的登录文件。要清除，请先在这里删除账号，或删除数据目录中的 antigravity\\accounts 文件夹。", "Uninstalling BotsTeam does not remove separate accounts' sign-in files. Delete the accounts here first, or delete the antigravity\\accounts folder in the data folder."]] : []),
        ["如果 Google 报告账号违反条款，BotsTeam 会立即停用、不重试；申诉恢复后再在这里解除。", "If Google reports a Terms violation, BotsTeam stops at once without retrying; clear it here after a successful appeal."]
      ]) list.appendChild(node("li", "", this.text(zh, en)));
      rules.appendChild(list);
      box.appendChild(rules);
      if (info?.installed) box.append(...this.antigravityBrowser(info, caps));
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
