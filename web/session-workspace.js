// 会话级独立工作区（阶段二）：每个项目会话可以在「主目录」和一个由 BotsTeam
// 创建、登记的独立 Git 工作树之间选择，并在结束时「合并回主目录 / 转为分支 /
// 丢弃工作区」三选一。服务端状态与 actions 是唯一权威：这里不根据路径或标签
// 推断能力，不在失败时改用主目录，不自动重发任何变更请求。回执丢失时只按
// 请求 ID 或操作 ID 查询回执，或由用户明确点击「对账核实」。
(function () {
  "use strict";
  const { node } = window.BotsTeamDom;
  const LIVE = new Set(["preparing", "ready", "leased", "retained", "removing", "quarantined"]);
  const DISK = new Set(["insufficient_disk_space", "disk_space_unknown"]);
  const UNKNOWN = new Set(["operation_status_unknown", "reconciliation_required"]);
  const ACTIONS = ["merge", "branch", "discard"];
  const STORE = "botsteam_workspace_pending:";
  const STATUS_TTL = 15000, CONFLICT_LIMIT = 200;

  const REASONS = {
    managed_broker_unavailable: ["当前版本尚未开放受管执行（工具权限代理未就绪），暂不能创建或续用独立工作区。", "Managed execution is not available in this build yet (the tool permission broker is not ready); separate workspaces cannot be created or resumed."],
    acp_isolation_unsupported: ["此会话的协调员或成员使用 ACP 运行时（含备用模型），ACP 不支持独立工作区。", "This conversation’s coordinator or a member uses an ACP runtime (including fallbacks); ACP does not support separate workspaces."],
    remote_isolation_unsupported: ["远端（SSH）项目不支持独立工作区。", "Remote (SSH) projects do not support separate workspaces."],
    not_git_repository: ["项目目录不是 Git 仓库，不支持独立工作区。", "The project folder is not a Git repository; separate workspaces are unavailable."],
    repository_root_required: ["项目目录不是 Git 仓库的顶层目录，不支持独立工作区。", "The project folder is not the top level of its Git repository; separate workspaces are unavailable."],
    missing_base_commit: ["仓库还没有任何提交，无法确定独立工作区的起点。", "The repository has no commit yet, so a separate workspace has no starting point."],
    unsupported_git_state: ["仓库处于未完成的 Git 操作或特殊状态（合并、变基、冲突、特殊暂存等），暂不能操作。", "The repository has an unfinished Git operation or special state (merge, rebase, conflicts, special index); nothing was done."],
    unsafe_content_conversion: ["仓库配置了会改变文件内容的 Git 过滤器或转换，无法安全处理。", "The repository uses Git filters or conversions that change file content; this cannot be done safely."],
    unsupported_workspace: ["此会话或项目不支持独立工作区（无目录、已归档或目录不可用）。", "This conversation or project cannot use a separate workspace (no folder, archived or unavailable)."],
    workspace_inaccessible: ["工作区目录当前无法访问。", "The workspace folder cannot be accessed right now."],
    unattended_operation_forbidden: ["Loop 会话由计划调度，不能切换或收尾工作区。", "Loop conversations are scheduled; their workspace cannot be switched or finished."],
    workspace_exists: ["已有原独立工作区，请选择「继续原独立工作区」，或先收尾。", "A previous separate workspace exists; resume it or finish it first."],
    workspace_not_found: ["没有可继续的原独立工作区。", "There is no previous separate workspace to resume."],
    workspace_not_selected: ["当前未选用独立工作区。", "No separate workspace is selected."],
    already_selected: ["当前已在使用此独立工作区。", "This separate workspace is already in use."],
    already_shared: ["当前已在使用主目录。", "The main folder is already in use."],
    workspace_binding_changed: ["工作区绑定已变化或身份核验未通过，请刷新后重试。", "The workspace binding changed or failed verification; refresh and try again."],
    task_workspace_changed: ["该任务所在的工作区已切换或移除。", "The workspace of this task was switched or removed."],
    stale_selection: ["工作区选择已被其他操作更新，没有执行；请刷新后重试。", "The workspace selection was changed elsewhere; nothing was done. Refresh and try again."],
    stale_lease: ["工作区使用权已变化，没有执行；请刷新后重试。", "The workspace lease changed; nothing was done. Refresh and try again."],
    conversation_busy: ["会话仍有任务在运行或排队，空闲后再操作。", "The conversation still has running or queued work; try again when it is idle."],
    workspace_busy: ["工作区有未完成的操作或正在使用，稍后再试。", "The workspace has an unfinished operation or is in use; try again later."],
    active_command_jobs: ["仍有后台命令在运行，结束后再操作。", "Background commands are still running; try again after they finish."],
    preview_service_running: ["预览服务仍在运行，请先在工作台停止。", "A preview service is still running; stop it in the workbench first."],
    restore_in_progress: ["有还原操作尚未结束或待核实，请先核实。", "A restore has not finished or needs verification; check it first."],
    repository_operation_busy: ["仓库正在执行其他工作区管理操作，没有执行；稍后再试。", "Another workspace operation is using the repository; nothing was done. Try again later."],
    workspace_quarantined: ["工作区状态异常，已隔离待核验；不会改用主目录。", "The workspace is in an abnormal state and isolated for verification; the main folder is never used instead."],
    workspace_removed: ["独立工作区已移除。", "The separate workspace was removed."],
    main_workspace_dirty: ["主目录有未提交的改动（已暂存、未暂存或未跟踪的文件），为避免覆盖不会合并。请先在主目录自行提交或清理后重新预检，或改为「转为分支」。", "The main folder has uncommitted changes (staged, unstaged or untracked files). To avoid overwriting them nothing is merged. Commit or clean them in the main folder yourself and preview again, or turn the work into a branch."],
    target_branch_changed: ["主目录已切换分支，没有执行；请重新预检。", "The main folder switched branches; nothing was done. Preview again."],
    target_head_changed: ["主目录分支在预检后有新提交，没有执行；请重新预检。", "The main branch got new commits after the preview; nothing was done. Preview again."],
    merge_conflict: ["与主目录当前内容有冲突，不能合并。主目录没有任何改动。", "The work conflicts with the main folder’s current content and cannot be merged. The main folder was not changed."],
    invalid_branch_name: ["分支名不合法。", "The branch name is not valid."],
    branch_exists: ["已存在同名分支，不会覆盖；请换一个名称。", "A branch with this name already exists and will not be overwritten; choose another name."],
    preview_stale: ["预检之后现场已变化或预检已过期（5 分钟内有效），没有执行；请重新预检。", "The workspace changed after the preview or the preview expired (valid for 5 minutes); nothing was done. Preview again."],
    discard_confirmation_mismatch: ["确认的文件数量与服务端清单不一致，没有丢弃；请重新预检。", "The confirmed file counts do not match the server’s list; nothing was discarded. Preview again."],
    recovery_points_protected: ["工作区里有受保护的恢复点（安全还原），暂不能丢弃。", "The workspace has protected recovery points (safe restore); it cannot be discarded now."],
    request_id_reused: ["请求编号冲突，没有执行；请刷新核实。", "Request ID conflict; nothing was done. Refresh to check."],
    insufficient_disk_space: ["磁盘可用空间可能不足以创建独立工作区。", "There may not be enough disk space to create a separate workspace."],
    disk_space_unknown: ["无法确认磁盘可用空间。", "The available disk space could not be determined."],
    script_approval_required: ["setup 脚本需要你批准后才会运行。", "The setup script runs only after you approve it."],
    reconciliation_required: ["操作结果需要对账核实，工作区已隔离；不会自动重试。", "The outcome needs reconciliation and the workspace is isolated; nothing is retried automatically."],
    operation_status_unknown: ["操作状态未知，请先核实；不会自动重试。", "Operation state unknown; check it first. Nothing is retried automatically."],
    operation_not_found: ["服务端没有这次操作的记录：它没有执行。", "The server has no record of this operation: it did not run."],
    workspace_storage_unavailable: ["工作区状态存储暂不可用。", "Workspace state storage is unavailable."],
    git_unavailable: ["Git 暂不可用。", "Git is unavailable."],
    invalid_request: ["请求无效，没有执行。", "Invalid request; nothing was done."],
    user_confirmation_required: ["需要你明确确认后才会执行。", "Your explicit confirmation is required."],
    csrf_required: ["登录校验已失效，没有执行；请刷新页面后再试。", "The session check expired and nothing ran; reload the page and try again."],
    conversation_not_found: ["找不到这个会话。", "Conversation not found."],
    status_unavailable: ["无法读取当前会话的工作区状态；为避免误读主目录，已暂停读取文件。", "The workspace state of this conversation could not be read. Files are not read to avoid showing the main folder by mistake."],
    closed: ["此会话的独立工作区已收尾；发送或查看当前文件前，请先选择主目录或新建独立工作区。历史审阅仍可查看。", "This conversation’s separate workspace was finished. Choose the main folder or a new separate workspace before sending or viewing current files. Past reviews stay readable."],
    preparing: ["独立工作区正在准备，完成后才能发送。", "The separate workspace is being prepared; sending is available when it is ready."],
    staged_content_retained: ["工作区另有独立的暂存版本，已保留，没有删除。", "The workspace has a separately staged version and was kept, not deleted."],
    ignored_files_present: ["工作区含被忽略的文件，已保留，没有删除。", "The workspace contains ignored files and was kept, not deleted."],
    cleanup_failed: ["清理没有完成，原工作区仍保留。", "Cleanup did not finish; the workspace is still there."],
    setup_failed: ["setup 脚本执行失败，工作区保留现场。", "The setup script failed; the workspace is kept as is."],
    status_unavailable_managed: ["此会话上次确认的是独立工作区，但最新状态读取失败；为避免被当作主目录任务执行，已暂停发送。请稍后重试或重新打开工作区菜单读取状态。", "This conversation last used a separate workspace, but its latest state could not be read. Sending is paused so the task is never run as a main-folder task. Retry shortly or reopen the workspace menu."],
    externally_verified: ["已按你的外部核验结果完成对账。", "Reconciled using your external verification."],
    verify_creation_intent: ["无法自动确认创建是否完成：请在外部核对工作树目录与 Git 登记后再对账；在此之前保持隔离。", "Whether creation finished cannot be confirmed automatically: check the worktree folder and its Git registration yourself before reconciling. It stays isolated until then."],
    verify_checkout_or_remove_externally: ["无法自动确认检出状态：请在外部核对或移除该工作树后再对账；在此之前保持隔离。", "The checkout cannot be confirmed automatically: check or remove the worktree yourself before reconciling. It stays isolated until then."],
    verify_setup_process_stopped_and_files: ["无法自动确认 setup 脚本已停止及其文件影响：请先在外部确认进程已结束、文件状态可接受后再对账。", "It cannot be confirmed that the setup script stopped and what it changed: confirm the process ended and the files are acceptable before reconciling."],
    verify_delivery_and_cleanup: ["无法自动确认交付结果与清理：请在外部核对目标分支和工作树后再对账；不会重新合并、建分支或删除。", "Delivery and cleanup cannot be confirmed automatically: check the target branch and worktree yourself before reconciling. Nothing is merged, branched or deleted again."],
    stale: ["会话已切换，没有读取。", "The conversation changed; nothing was read."],
    status_pending: ["正在确认会话的工作区，请稍后再试。", "Checking this conversation’s workspace; try again in a moment."],
    pending_operation: ["工作区操作状态未知，请先核实。", "A workspace operation has an unknown outcome; check it first."],
    no_conversation: ["新会话需要先创建（点侧栏 ＋ 或发送第一条消息）后，才能选择独立工作区。", "Create the conversation first (sidebar ＋ or send a first message) before choosing a separate workspace."],
    loop_active: ["Loop 正在运行，收尾入口已禁用；结束后再由你操作。", "A Loop is running; finishing is disabled until it ends."],
    task_running: ["会话仍有任务在运行或排队，空闲后再操作。", "The conversation still has running or queued work; try again when it is idle."],
    desktop_selector_unavailable: ["独立工作区中的文件暂不能在系统中显示、打开或下载（桌面端尚未传递工作区选择），以免误用主目录同名文件。", "Files in a separate workspace cannot be shown, opened or downloaded through the system yet (the desktop bridge does not pass the workspace selection), to avoid using the main folder’s file by mistake."]
  };
  const CLEANUP = {
    removed: ["工作区已移除。", "The workspace was removed."],
    retained_protected: ["工作区因恢复保护暂时保留。", "The workspace is kept for now because of recovery protection."],
    retained_ignored: ["工作区因含被忽略的文件暂时保留。", "The workspace is kept for now because it contains ignored files."],
    retained_staged: ["工作区另有独立的暂存版本，已保留。", "The workspace has a separately staged version and is kept."],
    retained_cleanup_failed: ["清理没有完成，原工作区仍保留。", "Cleanup did not finish; the workspace is still there."],
    retained: ["工作区保留。", "The workspace is kept."]
  };
  const DONE = { merge: ["已合并回主目录", "Merged into the main folder"], branch: ["已转为分支", "Turned into a branch"], discard: ["已丢弃工作区", "Workspace discarded"] };
  const TITLES = { merge: ["合并回主目录", "Merge into main folder"], branch: ["转为分支", "Turn into a branch"], discard: ["丢弃工作区", "Discard workspace"] };

  function reasonText(code, english) {
    const pair = REASONS[code];
    if (pair) return pair[english ? 1 : 0];
    return english ? `Not available (reason: ${code || "unknown"}).` : `暂不可用（原因码：${code || "未知"}）。`;
  }
  function requestID(prefix) {
    const bytes = new Uint8Array(12);
    if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(bytes); else for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
    return `${prefix}_${Date.now().toString(36)}_${[...bytes].map(b => b.toString(16).padStart(2, "0")).join("")}`;
  }
  function formatBytes(value) {
    const n = Number(value);
    if (!Number.isFinite(n) || n < 0) return "?";
    return n >= 1 << 30 ? `${(n / (1 << 30)).toFixed(1)} GB` : n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : n >= 1024 ? `${Math.round(n / 1024)} KB` : `${n} B`;
  }
  const short = oid => typeof oid === "string" ? oid.slice(0, 10) : "";
  const count = value => Number.isInteger(value) && value >= 0 ? value : null;
  const list = value => Array.isArray(value) ? value.filter(item => typeof item === "string") : [];
  // Mirrors `git check-ref-format --branch`; the server stays authoritative.
  function branchError(name) {
    const value = String(name || "");
    if (!value || value.length > 200 || value === "@" || value === "HEAD" || value.startsWith("-") || value.startsWith("/") || value.endsWith("/") || value.endsWith(".") || value.endsWith(".lock")) return "invalid_branch_name";
    if (/[\x00-\x20\x7f~^:?*[\\]/.test(value) || value.includes("..") || value.includes("//") || value.includes("@{")) return "invalid_branch_name";
    if (value.split("/").some(part => part.startsWith(".") || part.endsWith(".lock"))) return "invalid_branch_name";
    return "";
  }

  class SessionWorkspace {
    // options: api, project(), conversation() -> {id, loop_id, archived}|null (project view only), language(),
    // notice(text, error), canLeave() -> bool (existing leave guards), busy() -> bool (current conversation has
    // active work), loopActive() -> bool, onViewChange(view), onChange(), openPicker(), storage
    constructor(options) {
      this.o = options; this.entries = new Map(); this.scopeKey = ""; this.projectID = ""; this.viewKey = ""; this.version = 0; this.dialog = null; this.view = null;
    }
    english() { return this.o.language() === "en"; }
    text(zh, en) { return this.english() ? en : zh; }
    reason(code) { return reasonText(code, this.english()); }
    storage() { try { return this.o.storage === undefined ? globalThis.localStorage : this.o.storage; } catch { return null; } }

    scope() {
      const project = this.o.project?.();
      if (!project?.id) return null;
      const conversation = this.o.conversation?.() || null;
      return { projectID: project.id, conversationID: conversation?.id || "", conversation, project };
    }
    key(scope) { return scope ? `${scope.projectID}:${scope.conversationID}` : ""; }
    entry(key) {
      let e = this.entries.get(key);
      if (!e) {
        e = { status: null, error: "", absent: false, loading: null, seq: 0, readAt: 0, op: null, unknown: this.readLock(key), verifying: false };
        this.entries.set(key, e);
      }
      return e;
    }
    current() { const s = this.scope(); return s?.conversationID ? this.entry(this.key(s)) : null; }
    readLock(key) {
      try { const raw = this.storage()?.getItem?.(STORE + key); const data = raw ? JSON.parse(raw) : null; return data && (data.operation_id || data.request_id) ? data : null; } catch { return null; }
    }
    writeLock(key, lock) {
      const e = this.entry(key); e.unknown = lock;
      try { if (lock) this.storage()?.setItem?.(STORE + key, JSON.stringify(lock)); else this.storage()?.removeItem?.(STORE + key); } catch { /* the in-memory lock still holds */ }
    }

    // Called on every project / conversation navigation. Cheap when nothing changed.
    sync() {
      const s = this.scope(), key = this.key(s), project = s?.projectID || "";
      if (key === this.scopeKey) return;
      const projectChanged = project !== this.projectID;
      this.scopeKey = key; this.projectID = project;
      this.closeDialog();
      if (s?.conversationID) {
        const e = this.entry(key);
        if (!e.loading && (!e.status && !e.absent || Date.now() - e.readAt > STATUS_TTL || e.error)) this.load();
      }
      this.updateView(projectChanged);
    }

    async load(force = false) {
      const s = this.scope();
      if (!s?.conversationID) return null;
      const key = this.key(s), e = this.entry(key);
      if (e.loading && !force) return e.loading;
      const seq = ++e.seq;
      e.loading = (async () => {
        let response = null, data = null;
        try {
          response = await this.o.api(`/api/conversations/${encodeURIComponent(s.conversationID)}/workspace?project_id=${encodeURIComponent(s.projectID)}`);
          try { data = await response.json(); } catch { data = null; }
        } catch { response = null; }
        if (seq !== e.seq) return;
        e.readAt = Date.now();
        if (response?.ok && data && data.project_id === s.projectID && data.conversation_id === s.conversationID && typeof data.mode === "string") {
          e.status = data; e.error = ""; e.absent = false;
        } else if (response && response.status === 404 && (!data || data.code === undefined)) {
          // A backend without session workspaces: the old shared path, unchanged.
          e.status = null; e.error = ""; e.absent = true;
        } else {
          e.error = data?.code || data?.reason || (response ? `http_${response.status}` : "network");
        }
      })();
      try { await e.loading; } finally { if (seq === e.seq) e.loading = null; }
      if (seq !== e.seq) return e.loading;
      if (e.unknown && !e.verifying) this.verify(key, true);
      if (this.key(this.scope()) === key) this.updateView(false);
      else this.o.onChange?.();
      return e;
    }
    // A turn ended: counts and lease state of a live separate workspace may have changed.
    refreshIfLive() {
      const e = this.current(), st = e?.status;
      if (!e?.loading && st?.binding && LIVE.has(st.binding.state)) this.load(true);
    }
    // After a stream reconnect: re-read the selection; a pending lock is checked again by receipt (GET only).
    reconnected() { if (this.current()) this.load(true); }
    // A confirmed selection change (switch, create, resume, finish, setup) makes every status GET already
    // in flight stale: a late reply from before the change must never write the old selection back.
    invalidate(e) { e.seq++; e.loading = null; }
    // Reads files/diff/preview only after the selection of this conversation is known. The view carries the
    // project and conversation it was resolved for; `stale` means the user moved to another conversation
    // meanwhile and `pending` that it is still unresolved. Callers use neither (see unusable()).
    async ready() {
      const s = this.scope(), key = this.key(s);
      for (let tries = 0; tries < 3 && key && this.key(this.scope()) === key; tries++) {
        const e = this.entries.get(key);
        if (!s.conversationID || !e || !(e.error || !e.status && !e.absent)) break;
        // Unknown or unreadable: read (again) before any file is listed, never guess the main folder.
        const retry = !!e.error;
        await (e.loading || this.load());
        if (retry && e.error) break;
      }
      const stale = this.key(this.scope()) !== key, view = stale ? { key: `stale:${key}`, selector: null, blocked: "" } : this.viewState();
      return { ...view, projectID: s?.projectID || "", conversationID: s?.conversationID || "", ...(stale ? { stale: true } : {}) };
    }
    // Why a view from ready() must not be used for reading files: "" when usable.
    unusable(view) { return !view ? "" : view.stale ? "stale" : view.pending ? "status_pending" : view.blocked || ""; }

    // The execution target that workbench reads must use. `blocked` never falls back to the main folder.
    viewState() {
      const s = this.scope();
      if (!s) return { key: "", selector: null, blocked: "" };
      const legacy = { key: `legacy:${s.projectID}`, selector: null, blocked: "" };
      if (!s.conversationID) return legacy;
      const key = this.key(s), e = this.entry(key);
      if (!e.status && !e.error && !e.absent) return { key: `pending:${key}`, selector: null, blocked: "", pending: true };
      if (e.error) return { key: `blocked:${key}:status`, selector: null, blocked: "status_unavailable" };
      const st = e.status;
      if (!st) return legacy;
      if (st.mode === "closed") return { key: `blocked:${key}:closed`, selector: null, blocked: "closed" };
      if (st.mode !== "managed_worktree") return legacy;
      const b = st.binding;
      if (!b || !LIVE.has(b.state)) return { key: `blocked:${key}:removed`, selector: null, blocked: "workspace_removed" };
      if (b.state === "preparing") return { key: `blocked:${key}:preparing`, selector: null, blocked: "preparing" };
      if (b.state === "quarantined") return { key: `blocked:${key}:quarantined`, selector: null, blocked: "workspace_quarantined" };
      const selector = { conversation_id: s.conversationID, binding_id: String(b.id), generation: Number(b.generation), selection_revision: Number(st.selection_revision) };
      return { key: `wt:${key}:${selector.binding_id}:${selector.generation}:${selector.selection_revision}`, selector, blocked: "" };
    }
    selector() { return this.viewState().selector; }
    managed() { return !!this.selector(); }
    // Stale-response fence: any selection, generation or scope change gives a new token.
    token() { return `${this.viewState().key}#${this.version}`; }
    // Workspace content caches: project + conversation + binding + generation + path.
    cacheKey(path = "") {
      const s = this.scope(), sel = this.selector();
      return JSON.stringify([s?.projectID || "", sel ? s.conversationID : "", sel?.binding_id || "", sel?.generation || 0, String(path)]);
    }
    static query(selector) {
      if (!selector) return "";
      return `&conversation_id=${encodeURIComponent(selector.conversation_id)}&binding_id=${encodeURIComponent(selector.binding_id)}&generation=${encodeURIComponent(selector.generation)}&selection_revision=${encodeURIComponent(selector.selection_revision)}`;
    }
    query() { return SessionWorkspace.query(this.selector()); }
    body() { const sel = this.selector(); return sel ? { ...sel } : {}; }
    blockedText(view = this.viewState()) { return view.blocked ? this.reason(view.blocked) : ""; }

    updateView(silent) {
      const s = this.scope(), view = this.viewState();
      // While the first status read is in flight, keep the old shared view of this project instead of
      // flashing an empty workbench; every read still waits for ready().
      // A project switch resets the workbench itself and lists the shared folder first.
      if (silent && view.pending) { this.viewKey = `legacy:${s?.projectID || ""}`; this.o.onChange?.(); return; }
      const keepShared = view.pending && this.viewKey === `legacy:${s?.projectID || ""}`;
      if (!keepShared && view.key !== this.viewKey) {
        this.viewKey = view.key; this.version++;
        if (!silent) this.o.onViewChange?.(view);
      }
      this.o.onChange?.();
    }

    // Sending a new task. Shared conversations are never blocked here.
    submitBlock() {
      const e = this.current();
      if (!e) return "";
      if (e.op) return e.op.kind === "create" ? this.text("正在创建独立工作区，完成后再发送。", "Creating the separate workspace; send when it is ready.") : this.text("正在切换或收尾工作区，完成后再发送。", "The workspace is switching or finishing; send when it is done.");
      if (e.unknown) return this.reason("pending_operation");
      const st = e.status;
      if (!st) return "";
      // The last confirmed selection was a separate (or finished) workspace and the latest read failed:
      // never send without the isolation expectation and let the server treat it as a shared task.
      if (e.error && (st.mode === "managed_worktree" || st.mode === "closed")) return this.reason("status_unavailable_managed");
      if (st.mode === "closed") return this.reason("closed");
      if (st.mode === "managed_worktree") {
        const state = st.binding?.state;
        if (state === "preparing") return this.reason("preparing");
        if (state === "quarantined") return this.reason("workspace_quarantined");
        if (!LIVE.has(state)) return this.reason("workspace_removed");
      }
      return "";
    }
    // Optional server re-check for POST /api/tasks; absent for shared conversations (old request body).
    expectation() {
      let sel = this.selector();
      // An unreadable refresh never erases the last confirmed separate workspace from what is sent.
      const e = this.current(), st = e?.status, b = st?.binding;
      if (!sel && e?.error && st?.mode === "managed_worktree" && b && LIVE.has(b.state)) sel = { binding_id: String(b.id), generation: Number(b.generation), selection_revision: Number(st.selection_revision) };
      return sel ? { mode: "managed_worktree", binding_id: sel.binding_id, generation: sel.generation, selection_revision: sel.selection_revision } : undefined;
    }
    // Frozen at the start of a send; matches() re-checks it after every asynchronous step before the POST.
    snapshot() {
      const s = this.scope();
      return { key: this.key(s), block: this.submitBlock(), expectation: this.expectation() };
    }
    matches(snapshot) {
      if (!snapshot) return true;
      const now = this.snapshot();
      // Same conversation, still sendable and the same isolation expectation (binding, generation, selection
      // revision). A shared conversation whose first read was still pending stays sendable when it resolves shared.
      return now.key === snapshot.key && !now.block && !snapshot.block && JSON.stringify(now.expectation ?? null) === JSON.stringify(snapshot.expectation ?? null);
    }

    // Lightweight sidebar label, from the conversation row's optional workspace_summary or a status this
    // session already read. Never triggers a Git scan per row.
    summary(conversationID, row = null) {
      const projectID = this.o.project?.()?.id || "";
      const e = this.entries.get(`${projectID}:${conversationID}`);
      let mode = "", state = "", unknown = !!e?.unknown;
      if (e?.status) { mode = e.status.mode; state = e.status.binding?.state || ""; if (e.status.operation_id && e.status.binding?.state === "quarantined") unknown = true; }
      else if (row?.workspace_summary && typeof row.workspace_summary === "object") { mode = row.workspace_summary.mode || ""; state = row.workspace_summary.state || ""; }
      if (e?.op?.kind === "create") return { kind: "preparing", text: this.text("准备中", "Preparing"), title: this.text("正在创建独立工作区", "Creating a separate workspace") };
      if (unknown || state === "quarantined") return { kind: "verify", text: this.text("待核验", "Verify"), title: this.reason(unknown ? "pending_operation" : "workspace_quarantined") };
      if (mode === "closed") return { kind: "removed", text: this.text("已移除", "Removed"), title: this.reason("closed") };
      if (mode !== "managed_worktree") return null;
      if (state === "preparing") return { kind: "preparing", text: this.text("准备中", "Preparing"), title: this.reason("preparing") };
      if (!LIVE.has(state)) return { kind: "removed", text: this.text("已移除", "Removed"), title: this.reason("workspace_removed") };
      const branch = e?.status?.binding?.base_branch;
      return { kind: "isolated", text: this.text("⑂ 独立", "⑂ Separate"), title: this.text(`独立工作区${branch ? ` · 起点分支 ${branch}` : ""}`, `Separate workspace${branch ? ` · based on ${branch}` : ""}`) };
    }
    composerLabel() {
      const e = this.current();
      if (!e) return "";
      if (e.op?.kind === "create") return this.text("创建独立工作区…", "Creating workspace…");
      if (e.op) return this.text("处理中…", "Working…");
      const tag = this.summary(this.scope().conversationID);
      return tag ? tag.text : "";
    }
    // Re-render stamp for open popovers.
    stamp() {
      const e = this.current();
      return JSON.stringify([this.scopeKey, this.o.language(), e?.status, e?.error, !!e?.loading, e?.op?.kind || "", e?.unknown, !!this.o.busy?.(), !!this.o.loopActive?.()]);
    }

    // ---- 输入区：主目录 / 独立工作区（新）/ 继续原独立工作区 ----
    applies() { const s = this.scope(); return !!s && !!this.o.conversationView?.(); }
    renderChoices() {
      const t = (zh, en) => this.text(zh, en), s = this.scope(), section = node("section", "ws-choices");
      section.setAttribute("aria-label", t("本会话执行位置", "Where this conversation runs"));
      section.dataset.stamp = this.stamp();
      section.appendChild(node("p", "ws-choices-title", t("本会话执行位置", "Where this conversation runs")));
      if (!s?.conversationID) { section.appendChild(node("p", "composer-popover-note", this.reason("no_conversation"))); return section; }
      const e = this.entry(this.key(s)), st = e.status;
      if (e.loading && !st) { section.appendChild(node("p", "composer-popover-note", t("正在读取工作区状态…", "Reading workspace state…"))); return section; }
      if (e.absent) { section.appendChild(node("p", "composer-popover-note", t("当前服务不支持会话独立工作区，继续使用主目录。", "This server does not support separate workspaces; the main folder is used as before."))); return section; }
      if (e.error || !st) {
        section.appendChild(node("p", "ws-reason is-warning", `${this.reason("status_unavailable")}（${e.error || "?"}）`));
        const retry = node("button", "text-btn", t("重新读取", "Retry")); retry.type = "button";
        retry.addEventListener("click", () => this.load(true));
        section.appendChild(retry); return section;
      }
      this.renderLock(section, e);
      const actions = st.actions || {}, b = st.binding, live = !!b && LIVE.has(b.state) && b.state !== "removing";
      const gate = this.switchGate(e), mode = st.mode;
      const option = (id, title, detail, selected, action, why) => {
        const button = node("button", "composer-option ws-option" + (selected ? " is-selected" : "")); button.type = "button"; button.dataset.workspaceChoice = id;
        button.setAttribute("aria-pressed", String(!!selected));
        button.append(node("strong", "", title), node("small", "", why && !selected ? `${detail ? `${detail} · ` : ""}${this.reason(why)}` : detail || ""));
        button.disabled = selected || !!why;
        if (!selected && !why) button.addEventListener("click", action);
        return button;
      };
      const allowed = name => actions[name]?.allowed === true ? "" : actions[name]?.reason || "unsupported_workspace";
      const sharedWhy = gate || (mode === "shared" ? "" : allowed("switch_shared"));
      section.appendChild(option("shared", t("主目录", "Main folder"), mode === "shared" ? t("当前 · 与其他会话共享项目目录", "Current · shared project folder") : t("切回主目录；原独立工作区保留，不会删除", "Switch back; the separate workspace is kept, not deleted"), mode === "shared", () => this.switchTo("shared"), sharedWhy));
      if (live) {
        const counts = this.countsText(b);
        section.appendChild(option("resume", mode === "managed_worktree" ? t("独立工作区（当前）", "Separate workspace (current)") : t("继续原独立工作区", "Resume previous separate workspace"), counts, mode === "managed_worktree", () => this.switchTo("resume"), gate || allowed("resume")));
      }
      section.appendChild(option("create", t("独立工作区（新）", "New separate workspace"), t("从主目录当前提交新建独立 Git 工作树；同一会话的协调员与成员共用", "A new Git worktree from the main folder’s current commit, shared by this conversation’s coordinator and members"), false, () => this.switchTo("create"), gate || allowed("create")));
      if (!st.supported && st.reason && allowed("create") !== st.reason) section.appendChild(node("p", "ws-reason", t("独立工作区不可用：", "Separate workspace unavailable: ") + this.reason(st.reason)));
      if (mode === "shared" && live) section.appendChild(node("p", "ws-reason", t("原独立工作区仍保留，尚未收尾（合并、转分支或丢弃）。", "The previous separate workspace is kept and not finished yet (merge, branch or discard).")));
      if (mode === "closed") section.appendChild(node("p", "ws-reason is-warning", this.reason("closed")));
      if (!st.idle && st.idle_reason) section.appendChild(node("p", "ws-reason", t("仅空闲时可切换：", "Switching only while idle: ") + this.reason(st.idle_reason)));
      if (live && mode === "managed_worktree") {
        this.renderSetup(section, e);
        const finish = node("div", "ws-finish-row");
        finish.appendChild(node("span", "ws-finish-label", t("收尾：", "Finish: ")));
        this.finishButtons(finish);
        section.appendChild(finish);
      }
      section.appendChild(node("p", "composer-popover-note", t("切换只改变本会话之后的执行位置；聊天、任务、草稿和证据记录都保留。这不是系统沙箱。", "Switching only changes where this conversation runs next; chats, tasks, drafts and evidence stay. This is not an OS sandbox.")));
      return section;
    }
    countsText(b) {
      const t = (zh, en) => this.text(zh, en), changed = count(b?.changed_files), unmerged = count(b?.unmerged_files);
      if (changed === null && unmerged === null) return t("改动数量未知", "change count unknown");
      return t(`${changed ?? "?"} 个文件有改动 · ${unmerged ?? "?"} 个未合并`, `${changed ?? "?"} changed · ${unmerged ?? "?"} unmerged`);
    }
    // Only an idle conversation may switch; the server re-checks.
    switchGate(e) {
      if (e.op) return "workspace_busy";
      if (e.unknown) return "pending_operation";
      const conversation = this.scope()?.conversation;
      if (conversation?.loop_id) return "unattended_operation_forbidden";
      if (this.o.busy?.()) return "task_running";
      if (e.status && !e.status.idle) return e.status.idle_reason || "workspace_busy";
      return "";
    }
    renderLock(section, e) {
      const lock = e.unknown || (e.status?.operation_id && e.status.binding?.state === "quarantined" ? { operation_id: e.status.operation_id, server: true } : null);
      if (!lock) return;
      const t = (zh, en) => this.text(zh, en), box = node("div", "ws-lock"); box.setAttribute("role", "alert");
      box.appendChild(node("p", "ws-reason is-warning", lock.needsReconcile ? this.reason("reconciliation_required") : t("操作状态未知，请先核实；不会自动重试。", "Operation state unknown; check it first. Nothing is retried automatically.")));
      const verify = node("button", "text-btn", e.verifying ? t("正在核实…", "Checking…") : t("刷新核实", "Refresh to check")); verify.type = "button"; verify.disabled = e.verifying;
      verify.addEventListener("click", () => { if (lock.server && !e.unknown) this.writeLock(this.key(this.scope()), { project_id: this.scope().projectID, operation_id: lock.operation_id, action: "", at: Date.now() }); this.verify(this.key(this.scope())); });
      box.appendChild(verify);
      if (lock.needsReconcile && lock.operation_id) {
        const reconcile = node("button", "text-btn", t("对账核实…", "Reconcile…")); reconcile.type = "button"; reconcile.disabled = e.verifying;
        reconcile.addEventListener("click", () => this.reconcile(this.key(this.scope())));
        box.appendChild(reconcile);
      }
      section.appendChild(box);
    }

    async switchTo(kind, disk = null) {
      const s = this.scope(); if (!s?.conversationID) return false;
      const key = this.key(s), e = this.entry(key), st = e.status;
      if (!st || this.switchGate(e)) return false;
      const b = st.binding, action = kind === "shared" ? "switch_shared" : kind;
      if (!disk && actions(st)[action]?.allowed !== true) return false;
      if (!disk && !(await this.o.canLeave?.() ?? true)) return false;
      if (this.key(this.scope()) !== key || e.op) return false;
      const body = { project_id: s.projectID, expected_selection_revision: Number(st.selection_revision) || 0, request_id: requestID("ws") };
      if (kind === "create") Object.assign(body, { mode: "managed_worktree", strategy: "create", allow_low_disk_space: !!disk, ...(disk ? { disk_confirmation: disk } : {}) });
      else if (kind === "resume") Object.assign(body, { mode: "managed_worktree", strategy: "resume", binding_id: b.id, generation: b.generation });
      else Object.assign(body, { mode: "shared", binding_id: b?.id || "", generation: b?.generation || 0 });
      e.op = { kind: kind === "create" ? "create" : "switch", request_id: body.request_id };
      this.invalidate(e);
      this.updateView(false);
      let response = null, data = null;
      try {
        response = await this.o.api(`/api/conversations/${encodeURIComponent(s.conversationID)}/workspace/switch`, { method: "POST", body });
        try { data = await response.json(); } catch { data = null; }
      } catch { response = null; }
      e.op = null;
      // A status GET started while the switch was in flight may have read the state before the commit.
      this.invalidate(e);
      const code = data?.code || data?.reason || "";
      if (!response || !data || response.ok && (data.state !== "committed" || data.conversation_id !== s.conversationID || data.project_id !== s.projectID)) {
        this.writeLock(key, { project_id: s.projectID, request_id: body.request_id, operation_id: data?.operation_id || "", action: "switch", at: Date.now() });
        this.o.notice?.(this.reason("operation_status_unknown"), true);
        await this.load(true);
        return false;
      }
      if (response.status === 507 && DISK.has(code)) { this.updateView(false); this.diskDialog(data); return false; }
      if (!response.ok) {
        if (UNKNOWN.has(code)) this.writeLock(key, { project_id: s.projectID, request_id: body.request_id, operation_id: data.operation_id || "", action: "switch", at: Date.now(), needsReconcile: code === "reconciliation_required" });
        this.o.notice?.(this.reason(code), true);
        await this.load(true);
        return false;
      }
      e.status = data; e.error = ""; e.absent = false; e.readAt = Date.now();
      const skipped = list((data.skipped_includes || []).map?.(item => item?.path));
      this.o.notice?.(kind === "create" ? this.text(`独立工作区已创建。${skipped.length ? `${skipped.length} 个 include 文件出于安全原因未复制。` : ""}${data.binding?.script_sha && !data.binding.script_approved ? "仓库声明了 setup 脚本，需你批准后才会运行。" : ""}`, `Separate workspace created.${skipped.length ? ` ${skipped.length} include file(s) were not copied for safety.` : ""}${data.binding?.script_sha && !data.binding.script_approved ? " The repository declares a setup script; it runs only after you approve it." : ""}`) : kind === "resume" ? this.text("已继续原独立工作区。", "Resumed the separate workspace.") : this.text("已切回主目录；原独立工作区保留。", "Back on the main folder; the separate workspace is kept."));
      if (this.key(this.scope()) === key) this.updateView(false); else this.o.onChange?.();
      return true;
    }
    diskDialog(data) {
      const t = (zh, en) => this.text(zh, en), d = data.details || {}, code = data.code || data.reason;
      const view = this.openDialog(t("磁盘空间确认", "Disk space check"));
      if (!view) return;
      const rows = node("ul", "turn-restore-files ws-disk");
      const row = (label, value) => { const item = node("li", "turn-restore-file"); item.append(node("span", "turn-restore-file-path", label), node("span", "turn-restore-file-meta", value)); rows.appendChild(item); };
      row(t("预计需要", "Estimated need"), formatBytes(d.required_bytes));
      row(t("当前可用", "Available"), code === "disk_space_unknown" ? t("未知", "unknown") : formatBytes(d.available_bytes));
      if (d.estimated_bytes !== undefined) row(t("检出估算", "Checkout estimate"), formatBytes(d.estimated_bytes));
      view.body.append(node("p", "turn-restore-empty", this.reason(code)), rows, node("p", "turn-restore-note", t("「仍然创建」只跳过容量预警；路径、权限、归属核验照常进行，真实写满时会失败并保留现场。", "“Create anyway” only skips the capacity warning; path, permission and ownership checks still apply, and a real out-of-space error fails and keeps the scene.")));
      const override = d.can_override === true && typeof data.disk_confirmation === "string" && !!data.disk_confirmation;
      view.setActions([
        [t("取消", "Cancel"), () => this.closeDialog(), "subtle"],
        override ? [t("仍然创建", "Create anyway"), () => { this.closeDialog(); this.switchTo("create", data.disk_confirmation); }, "primary"] : null
      ]);
    }

    // ---- setup 脚本：沿用审批卡，显式点击才运行 ----
    renderSetup(section, e) {
      const b = e.status?.binding;
      if (!b?.script_sha) return;
      const t = (zh, en) => this.text(zh, en), card = node("div", "approval-card ws-setup-card"), desc = node("div", "approval-desc"), buttons = node("div", "approval-action-btns");
      desc.append(node("strong", "", t("仓库声明了 setup 脚本", "Repository setup script")), node("code", "approval-resource", `SHA ${short(b.script_sha)}`), node("small", "approval-attribution", b.script_approved ? t("已批准此版本；需要时手动运行。以你的系统账号执行，不在沙箱中。", "This version is approved; run it when needed. Runs as your OS account, not in a sandbox.") : t("不会自动运行。批准后以你的系统账号在此工作区执行，不在沙箱中。", "It never runs automatically. Once approved it runs in this workspace as your OS account, not in a sandbox.")));
      const run = node("button", "approval-btn-allow", b.script_approved ? t("运行 setup", "Run setup") : t("批准并运行", "Approve and run")); run.type = "button";
      run.disabled = !!this.switchGate(e);
      run.addEventListener("click", () => this.runSetup());
      buttons.appendChild(run); card.append(desc, buttons); section.appendChild(card);
    }
    async runSetup() {
      const s = this.scope(); if (!s?.conversationID) return false;
      const key = this.key(s), e = this.entry(key), st = e.status, b = st?.binding;
      if (!b?.script_sha || this.switchGate(e) || st.mode !== "managed_worktree") return false;
      const t = (zh, en) => this.text(zh, en);
      if (!(globalThis.confirm?.(t(`运行仓库声明的 setup 脚本（SHA ${short(b.script_sha)}）？它会以你的系统账号在此独立工作区执行，不在沙箱中。`, `Run the repository setup script (SHA ${short(b.script_sha)})? It runs in this separate workspace as your OS account, not in a sandbox.`)) ?? false)) return false;
      e.op = { kind: "setup" }; this.invalidate(e); this.updateView(false);
      const request_id = requestID("wss");
      let response = null, data = null;
      try {
        if (!b.script_approved) {
          const approval = await this.o.api(`/api/projects/${encodeURIComponent(s.projectID)}/worktrees/approve-script`, { method: "POST", body: { script_sha: b.script_sha } });
          let approved = null; try { approved = await approval.json(); } catch { approved = null; }
          if (!approval.ok || approved?.approved !== true || approved.script_sha !== b.script_sha) { e.op = null; this.o.notice?.(t("setup 脚本未获批准（脚本可能已变化），没有运行。", "The setup script was not approved (it may have changed); nothing ran.") + (approved?.error ? ` ${approved.error}` : ""), true); await this.load(true); return false; }
        }
        response = await this.o.api(`/api/conversations/${encodeURIComponent(s.conversationID)}/workspace/setup`, { method: "POST", body: { project_id: s.projectID, binding_id: b.id, generation: b.generation, expected_selection_revision: Number(st.selection_revision) || 0, request_id, script_sha: b.script_sha, confirm: true } });
        try { data = await response.json(); } catch { data = null; }
      } catch { response = null; }
      e.op = null;
      const code = data?.code || data?.reason || "";
      if (!response || !data || response.ok && data.state !== "committed" || UNKNOWN.has(code)) {
        this.writeLock(key, { project_id: s.projectID, request_id, operation_id: data?.operation_id || "", action: "setup", at: Date.now(), needsReconcile: code === "reconciliation_required" });
        this.o.notice?.(this.reason("operation_status_unknown"), true);
      } else if (!response.ok) this.o.notice?.(this.reason(code), true);
      else if (data.success === true) this.o.notice?.(t("setup 脚本已运行完成。", "The setup script finished."));
      else this.o.notice?.(t("setup 脚本执行失败，工作区保留现场，没有重试。", "The setup script failed; the workspace is kept as is and nothing was retried."), true);
      await this.load(true);
      return response?.ok === true && data?.success === true;
    }

    // ---- 收尾三选一（审阅头部 + 会话菜单） ----
    finishGate(action) {
      const e = this.current(), st = e?.status;
      if (!st) return "workspace_not_found";
      if (this.o.loopActive?.()) return "loop_active";
      const gate = this.switchGate(e);
      if (gate) return gate;
      if (st.mode !== "managed_worktree") return st.mode === "closed" ? "workspace_removed" : "workspace_not_selected";
      return actions(st)[action]?.allowed === true ? "" : actions(st)[action]?.reason || "unsupported_workspace";
    }
    finishable() { const st = this.current()?.status; return st?.mode === "managed_worktree" && !!st.binding && LIVE.has(st.binding.state); }
    finishButtons(container, className = "text-btn ws-finish") {
      for (const action of ACTIONS) {
        const why = this.finishGate(action), button = node("button", `${className} is-${action}`, this.text(...TITLES[action])); button.type = "button";
        button.dataset.workspaceFinish = action; button.disabled = !!why;
        if (why) button.title = this.reason(why);
        button.addEventListener("click", () => this.finish(action));
        container.appendChild(button);
      }
      return container;
    }
    // Review head of a turn in this conversation: the same three actions, never on another conversation.
    renderReview(container, task) {
      container.replaceChildren();
      const s = this.scope();
      container.hidden = !this.finishable() || !task || task.project_id !== s?.projectID || task.conversation_id !== s?.conversationID;
      if (container.hidden) return;
      const loop = this.o.loopActive?.();
      container.appendChild(node("span", "ws-review-label", this.text("⑂ 独立工作区 · 收尾：", "⑂ Separate workspace · finish: ")));
      this.finishButtons(container, "text-btn ws-finish");
      if (loop) container.appendChild(node("span", "ws-review-why", this.reason("loop_active")));
      else if (this.current()?.unknown) container.appendChild(node("span", "ws-review-why", this.reason("pending_operation")));
    }
    // Conversation row menu: the three actions plus the location picker.
    openMenu() {
      if (!this.finishable()) { this.o.openPicker?.(); return; }
      const t = (zh, en) => this.text(zh, en), view = this.openDialog(t("独立工作区", "Separate workspace"));
      if (!view) return;
      const b = this.current().status.binding;
      view.body.appendChild(node("p", "turn-restore-count", this.countsText(b)));
      const actionsBox = node("div", "ws-menu-actions");
      for (const action of ACTIONS) {
        const why = this.finishGate(action), button = node("button", "composer-option ws-option", ""); button.type = "button"; button.dataset.workspaceFinish = action;
        button.append(node("strong", "", this.text(...TITLES[action])), node("small", "", why ? this.reason(why) : { merge: t("预检主目录是否干净、是否有冲突，再由你确认合入（仅快进，不推送）", "Checks the main folder is clean and conflict-free, then you confirm (fast-forward only, no push)"), branch: t("创建本地分支，不切换主目录、不推送", "Creates a local branch; the main folder is not switched and nothing is pushed"), discard: t("二次确认未合并的改动后移除工作区", "Removes the workspace after a second confirmation of unmerged changes") }[action]));
        button.disabled = !!why;
        button.addEventListener("click", () => { this.closeDialog(); this.finish(action); });
        actionsBox.appendChild(button);
      }
      view.body.appendChild(actionsBox);
      view.setActions([[t("选择执行位置…", "Choose location…"), () => { this.closeDialog(); this.o.openPicker?.(); }, "subtle"], [t("关闭", "Close"), () => this.closeDialog(), "subtle"]]);
    }

    finish(action, branch = "") {
      if (!ACTIONS.includes(action) || this.dialog) return false;
      const why = this.finishGate(action);
      if (why) { this.o.notice?.(this.reason(why), true); return false; }
      const s = this.scope(), st = this.current().status;
      const request = { action, projectID: s.projectID, conversationID: s.conversationID, key: this.key(s), bindingID: st.binding.id, generation: st.binding.generation, revision: Number(st.selection_revision) || 0, branch };
      const view = this.openDialog(this.text(...TITLES[action]));
      if (!view) return false;
      view.request = request;
      if (action === "branch" && !branch) this.branchForm(view, "");
      else this.preview(view);
      return true;
    }
    // A request belongs to the dialog that made it and to the same conversation and binding.
    live(view) {
      const r = view.request, st = this.entries.get(r.key)?.status;
      return this.view === view && this.key(this.scope()) === r.key && st?.binding?.id === r.bindingID && st.binding.generation === r.generation;
    }
    branchForm(view, value, error = "") {
      const t = (zh, en) => this.text(zh, en);
      view.title.textContent = this.text(...TITLES.branch);
      view.request.action = "branch";
      const label = node("label", "ws-branch-label", t("新分支名", "New branch name")), input = node("input", "grok-input ws-branch-input"), hint = node("p", "turn-restore-note", t("只创建本地分支指向本会话的完整改动，不切换主目录、不推送；在外部 IDE 或 git branch 中可见。", "Only creates a local branch pointing at this conversation’s full changes; the main folder is not switched and nothing is pushed. It shows up in your IDE or `git branch`.")), err = node("p", "turn-restore-empty ws-branch-error");
      const id = `ws-branch-${Math.random().toString(36).slice(2, 10)}`; input.id = id; label.setAttribute("for", id);
      input.type = "text"; input.value = value || ""; input.maxLength = 200; input.setAttribute("autocomplete", "off"); input.setAttribute("spellcheck", "false");
      err.hidden = !error; err.textContent = error ? this.reason(error) : ""; if (error) input.setAttribute("aria-invalid", "true");
      const submit = () => {
        const name = String(input.value || "").trim(), bad = branchError(name);
        if (bad) { err.hidden = false; err.textContent = this.reason(bad); input.setAttribute("aria-invalid", "true"); input.focus?.(); return; }
        view.request.branch = name; this.preview(view);
      };
      input.addEventListener("keydown", event => { if (event.key === "Enter" && !event.isComposing) { event.preventDefault(); submit(); } });
      view.body.replaceChildren(label, input, err, hint);
      view.setActions([[t("取消", "Cancel"), () => this.closeDialog(), "subtle"], [t("预检", "Preview"), submit, "primary"]]);
      input.focus?.();
      view.input = input;
    }
    async preview(view) {
      const t = (zh, en) => this.text(zh, en), r = view.request;
      view.body.replaceChildren(node("p", "turn-restore-note", t("正在预检…（不会修改任何文件）", "Previewing… (nothing is changed)")));
      view.setActions([[t("取消", "Cancel"), () => this.closeDialog(), "subtle"]]);
      const body = { project_id: r.projectID, binding_id: r.bindingID, generation: r.generation, expected_selection_revision: r.revision, action: r.action, ...(r.action === "branch" ? { branch_name: r.branch } : {}) };
      let response = null, data = null;
      try {
        response = await this.o.api(`/api/conversations/${encodeURIComponent(r.conversationID)}/workspace/finish-preview`, { method: "POST", body });
        try { data = await response.json(); } catch { data = null; }
      } catch { response = null; }
      if (!this.live(view)) return;
      const code = data?.code || data?.reason || "";
      if (!response) return this.previewFailed(view, t("预检请求失败（没有修改任何文件），可以重新预检。", "The preview request failed (nothing changed); you can preview again."));
      if (!response.ok) {
        if (code === "merge_conflict") return this.conflicts(view, list(data.conflicts?.length ? data.conflicts : data.details?.conflicts));
        if (r.action === "branch" && (code === "invalid_branch_name" || code === "branch_exists")) return this.branchForm(view, r.branch, code);
        return this.previewFailed(view, this.reason(code || `http_${response.status}`), code === "main_workspace_dirty");
      }
      if (!data || typeof data.preview_id !== "string" || !data.preview_id || data.action !== r.action || data.allowed !== true || r.action === "branch" && data.branch_name !== r.branch) return this.previewFailed(view, t("预检回执与本次操作不符，没有执行。", "The preview does not match this operation; nothing was done."));
      view.preview = data;
      this.renderPreview(view, data);
    }
    previewFailed(view, text, offerBranch = false) {
      const t = (zh, en) => this.text(zh, en);
      view.body.replaceChildren(node("p", "turn-restore-empty", text));
      view.setActions([
        offerBranch && this.finishGate("branch") === "" ? [t("改为转为分支", "Turn into a branch instead"), () => this.branchForm(view, ""), "subtle"] : null,
        [t("关闭", "Close"), () => this.closeDialog(), "subtle"]
      ]);
    }
    conflicts(view, paths) {
      const t = (zh, en) => this.text(zh, en), box = node("ul", "turn-restore-files ws-conflicts");
      for (const path of paths.slice(0, CONFLICT_LIMIT)) { const item = node("li", "turn-restore-file"); item.appendChild(node("span", "turn-restore-file-path", path)); box.appendChild(item); }
      view.body.replaceChildren(node("p", "turn-restore-empty", this.reason("merge_conflict")), node("p", "turn-restore-count", t(`冲突文件 ${paths.length} 个${paths.length > CONFLICT_LIMIT ? `（显示前 ${CONFLICT_LIMIT} 个）` : ""}：`, `${paths.length} conflicting file${paths.length === 1 ? "" : "s"}${paths.length > CONFLICT_LIMIT ? ` (first ${CONFLICT_LIMIT} shown)` : ""}:`)), box, node("p", "turn-restore-note", t("不会自动解决冲突。可以先转为分支，稍后在你的 IDE 中处理。", "Conflicts are never resolved automatically. Turn the work into a branch and handle it later in your IDE.")));
      view.setActions([[t("关闭", "Close"), () => this.closeDialog(), "subtle"], this.finishGate("branch") === "" ? [t("转为分支稍后处理", "Turn into a branch to handle later"), () => this.branchForm(view, ""), "primary"] : null]);
    }
    renderPreview(view, data) {
      const t = (zh, en) => this.text(zh, en), action = view.request.action, rows = node("ul", "turn-restore-files ws-preview");
      const row = (label, value) => { const item = node("li", "turn-restore-file"); item.append(node("span", "turn-restore-file-path", label), node("span", "turn-restore-file-meta", value)); rows.appendChild(item); };
      const n = value => count(value) === null ? t("未知", "unknown") : String(value);
      row(t("净改动文件", "Changed files"), n(data.changed_files));
      row(t("未合并文件", "Unmerged files"), n(data.unmerged_files));
      row(t("未跟踪文件", "Untracked files"), n(data.untracked_files));
      row(t("被忽略的文件", "Ignored files"), n(data.ignored_files));
      if (count(data.excluded_files)) row(t("未纳入的暂存版本", "Separately staged files"), n(data.excluded_files));
      const parts = [];
      if (action === "merge") parts.push(node("p", "turn-restore-compare", t(`将把本会话自起点 ${short(data.base_commit)} 以来的全部净改动，以快进方式合入主目录分支「${data.target_branch || "?"}」（当前 ${short(data.target_head)}）。不推送、不改其他分支。`, `All net changes since ${short(data.base_commit)} are fast-forwarded into the main folder’s branch “${data.target_branch || "?"}” (now ${short(data.target_head)}). Nothing is pushed and no other branch changes.`)));
      if (action === "branch") parts.push(node("p", "turn-restore-compare", t(`将创建本地分支「${data.branch_name}」指向候选提交 ${short(data.candidate_commit)}。主目录不切换、不推送。`, `A local branch “${data.branch_name}” will point at candidate commit ${short(data.candidate_commit)}. The main folder is not switched and nothing is pushed.`)));
      if (action === "discard") parts.push(node("p", "turn-restore-empty", t("丢弃会移除这个独立工作区及其中所有未合并的改动；聊天、任务、审阅和证据记录都会保留，主目录和已有分支不受影响。", "Discarding removes this separate workspace and every unmerged change in it. Chats, tasks, reviews and evidence stay; the main folder and existing branches are untouched.")));
      parts.push(rows);
      const paths = [...list(data.untracked_paths).map(p => [p, t("未跟踪", "untracked")]), ...list(data.ignored_paths).map(p => [p, t("被忽略", "ignored")]), ...list(data.excluded_paths).map(p => [p, t("暂存版本", "staged")])];
      if (paths.length) {
        const more = node("ul", "turn-restore-files ws-paths");
        for (const [path, kind] of paths.slice(0, CONFLICT_LIMIT)) { const item = node("li", "turn-restore-file"); item.append(node("span", "turn-restore-file-path", path), node("span", "turn-restore-file-meta", kind)); more.appendChild(item); }
        parts.push(more);
      }
      if (action !== "discard" && data.cleanup_allowed === false) parts.push(node("p", "turn-restore-note", data.recovery_protected ? t("完成后工作区会因恢复保护暂时保留。", "The workspace will be kept for now because of recovery protection.") : t("完成后工作区会因含被忽略或独立暂存的文件而保留，不会删除这些文件。", "The workspace will be kept because it has ignored or separately staged files; they are not deleted.")));
      parts.push(node("p", "turn-restore-note", t("预检 5 分钟内有效；确认时服务端会重新核对，任何变化都不会执行。", "The preview is valid for 5 minutes; the server re-checks on confirm and does nothing if anything changed.")));
      view.body.replaceChildren(...parts);
      if (action === "discard" && data.requires_second_confirmation !== false) {
        view.setActions([[t("取消", "Cancel"), () => this.closeDialog(), "subtle"], [t("继续…", "Continue…"), () => this.secondConfirm(view, data), "danger"]]);
        return;
      }
      view.setActions([[t("取消", "Cancel"), () => this.closeDialog(), "subtle"], [action === "merge" ? t("确认合并", "Merge") : action === "branch" ? t("确认创建分支", "Create branch") : t("确认丢弃", "Discard"), () => this.execute(view), action === "discard" ? "danger" : "primary"]]);
    }
    secondConfirm(view, data) {
      const t = (zh, en) => this.text(zh, en), counts = [data.unmerged_files, data.untracked_files, data.ignored_files, data.excluded_files ?? 0].map(count);
      if (counts.some(value => value === null)) return this.previewFailed(view, t("会丢失的文件数量无法确认，不能丢弃。", "The number of files that would be lost cannot be confirmed; nothing is discarded."));
      const [unmerged, untracked, ignored, excluded] = counts, other = untracked + ignored + excluded;
      const ack = node("label", "turn-reconcile-ack ws-discard-ack"), box = node("input", "");
      box.type = "checkbox"; ack.append(box, node("span", "", t("我已了解这些内容将永久丢失", "I understand these will be lost permanently")));
      view.body.replaceChildren(node("p", "turn-restore-empty ws-discard-summary", t(`将永久丢失：${unmerged} 个未合并的净改动文件，以及其他 ${other} 个文件（未跟踪 ${untracked}、被忽略 ${ignored}${excluded ? `、暂存版本 ${excluded}` : ""}）。`, `Lost permanently: ${unmerged} unmerged changed file${unmerged === 1 ? "" : "s"} and ${other} other file${other === 1 ? "" : "s"} (untracked ${untracked}, ignored ${ignored}${excluded ? `, staged ${excluded}` : ""}).`)), ack);
      view.setActions([[t("取消", "Cancel"), () => this.closeDialog(), "subtle"], [t("丢弃工作区", "Discard workspace"), () => { if (box.checked) this.execute(view); }, "danger"]]);
      const confirm = view.buttons.at(-1); confirm.disabled = true;
      box.addEventListener("change", () => { confirm.disabled = !box.checked || !!view.submitted; });
      view.confirm = { unmerged, untracked, ignored, excluded };
    }
    // Exactly one request per confirmation; a lost reply locks the workspace until verified.
    async execute(view) {
      if (view.submitted || !this.live(view)) return;
      const t = (zh, en) => this.text(zh, en), r = view.request, data = view.preview, e = this.entry(r.key);
      if (this.finishGate(r.action)) { this.previewFailed(view, this.reason(this.finishGate(r.action))); return; }
      view.submitted = true; for (const button of view.buttons) button.disabled = true;
      const request_id = requestID("wsf");
      const body = { project_id: r.projectID, binding_id: r.bindingID, generation: r.generation, expected_selection_revision: r.revision, action: r.action, preview_id: data.preview_id, request_id, confirm: true, ...(r.action === "branch" ? { branch_name: r.branch } : {}) };
      if (r.action === "discard") Object.assign(body, { confirm_unmerged_files: view.confirm.unmerged, confirm_ignored_files: view.confirm.ignored, confirm_untracked_files: view.confirm.untracked, confirm_excluded_files: view.confirm.excluded });
      view.status.hidden = false; view.status.textContent = t("正在执行…请勿关闭；不会自动重试。", "Working… nothing is retried automatically.");
      e.op = { kind: "finish", request_id }; this.invalidate(e); this.updateView(false);
      let response = null, receipt = null;
      try {
        response = await this.o.api(`/api/conversations/${encodeURIComponent(r.conversationID)}/workspace/finish`, { method: "POST", body });
        try { receipt = await response.json(); } catch { receipt = null; }
      } catch { response = null; }
      e.op = null;
      const code = receipt?.code || receipt?.reason || "";
      const valid = response?.ok && receipt && typeof receipt.operation_id === "string" && receipt.operation_id && receipt.action === r.action && typeof receipt.state === "string";
      if (!response || !receipt || response.ok && !valid || UNKNOWN.has(code)) {
        this.writeLock(r.key, { project_id: r.projectID, request_id, operation_id: receipt?.operation_id || "", action: r.action, at: Date.now(), needsReconcile: code === "reconciliation_required" });
        this.showOutcome(view, t("操作状态未知，请先核实。没有自动重试；在核实前不能再次收尾。", "Operation state unknown; check it first. Nothing was retried, and finishing stays locked until verified."), "unknown");
        await this.load(true);
        return;
      }
      if (!response.ok) {
        this.showOutcome(view, this.reason(code || `http_${response.status}`), "error");
        await this.load(true);
        return;
      }
      this.showOutcome(view, this.receiptText(receipt), receipt.cleanup_state === "removed" ? "done" : "kept");
      this.o.notice?.(this.receiptText(receipt));
      await this.load(true);
    }
    receiptText(receipt) {
      const t = (zh, en) => this.text(zh, en), action = receipt.action;
      if (receipt.state !== "committed") return this.reason(receipt.reason || receipt.state);
      const done = this.text(...(DONE[action] || ["已完成", "Done"]));
      const branch = action === "branch" && receipt.branch_name ? t(`（分支「${receipt.branch_name}」${receipt.result_commit ? ` → ${short(receipt.result_commit)}` : ""}，可在外部 IDE 中看到）`, ` (branch “${receipt.branch_name}”${receipt.result_commit ? ` → ${short(receipt.result_commit)}` : ""}, visible in your IDE)`) : action === "merge" && receipt.result_commit ? t(`（${short(receipt.result_commit)}）`, ` (${short(receipt.result_commit)})`) : "";
      const cleanup = CLEANUP[receipt.cleanup_state] ? this.text(...CLEANUP[receipt.cleanup_state]) : "";
      if (action !== "discard" && receipt.cleanup_state && receipt.cleanup_state !== "removed") return t(`${done}${branch}，${cleanup}`, `${done}${branch}. ${cleanup}`);
      const reverify = receipt.needs_reverify ? t(" 合并后的结果尚未验证，原证据只证明原轮次。", " The merged result is not verified yet; earlier evidence only covers the original turns.") : "";
      return t(`${done}${branch}。${cleanup}${reverify}`, `${done}${branch}. ${cleanup}${reverify}`);
    }
    showOutcome(view, text, kind) {
      if (this.view !== view) { this.o.notice?.(text, kind === "unknown" || kind === "error"); return; }
      const t = (zh, en) => this.text(zh, en);
      view.status.hidden = false; view.status.textContent = text; view.status.dataset.kind = kind;
      view.status.setAttribute("role", kind === "unknown" || kind === "error" ? "alert" : "status");
      view.setActions([kind === "unknown" ? [t("刷新核实", "Refresh to check"), () => { this.closeDialog(); this.verify(view.request.key); }, "subtle"] : null, [t("关闭", "Close"), () => this.closeDialog(), "subtle"]]);
    }

    // GET receipts only. Never repeats the original POST.
    async verify(key, automatic = false) {
      const e = this.entries.get(key), lock = e?.unknown;
      if (!lock || e.verifying) return;
      const projectID = lock.project_id || "";
      e.verifying = true; this.o.onChange?.();
      let response = null, data = null;
      try {
        response = await this.o.api(lock.operation_id ? `/api/workspace-operations/${encodeURIComponent(lock.operation_id)}` : `/api/workspace-operations/by-request/${encodeURIComponent(lock.request_id)}`);
        try { data = await response.json(); } catch { data = null; }
      } catch { response = null; }
      e.verifying = false;
      const t = (zh, en) => this.text(zh, en), code = data?.code || data?.reason || "";
      if (response?.status === 404 && code === "operation_not_found") {
        // Only an explicit check lifts the lock on "no record": a background read right after a los
        // reply could race the request itself.
        if (!automatic) { this.writeLock(key, null); this.o.notice?.(this.reason("operation_not_found")); }
      } else if (response?.ok && data && (!projectID || data.project_id === undefined || data.project_id === projectID)) {
        if (data.state === "committed") { this.writeLock(key, null); this.o.notice?.(this.receiptText(data)); }
        else if (data.state === "rejected") { this.writeLock(key, null); if (!automatic) this.o.notice?.(t("该操作没有执行成功：", "The operation did not complete: ") + this.reason(data.reason || "")); }
        else if (data.state === "needs_reconciliation") { this.writeLock(key, { ...lock, operation_id: data.operation_id || lock.operation_id, needsReconcile: true }); if (!automatic) this.o.notice?.(this.reason("reconciliation_required"), true); }
        else if (!automatic) this.o.notice?.(t("操作仍在进行，稍后再核实。", "The operation is still running; check again later."));
      } else if (!automatic) this.o.notice?.(t("暂时无法核实，锁定保持不变。", "Could not check right now; the lock stays."), true);
      this.o.onChange?.();
      if (this.key(this.scope()) === key && !automatic) await this.load(true);
    }
    // Explicit user click only: the server verifies refs and folder identity, never re-publishes or re-deletes.
    async reconcile(key) {
      const e = this.entries.get(key), lock = e?.unknown;
      if (!lock?.operation_id || e.verifying) return;
      const t = (zh, en) => this.text(zh, en);
      if (!(globalThis.confirm?.(t("对账只核对保护引用、交付目标和目录身份，不会重新合并、创建分支或删除。继续？", "Reconciliation only checks protection refs, the delivery target and folder identity; it never merges, branches or deletes again. Continue?")) ?? false)) return;
      const projectID = lock.project_id || "";
      if (!projectID) return;
      e.verifying = true; this.o.onChange?.();
      let response = null, data = null;
      try {
        response = await this.o.api(`/api/workspace-operations/${encodeURIComponent(lock.operation_id)}/reconcile`, { method: "POST", body: { project_id: projectID, confirm: true } });
        try { data = await response.json(); } catch { data = null; }
      } catch { response = null; }
      e.verifying = false;
      if (response?.ok && data?.state === "committed") { this.writeLock(key, null); this.o.notice?.(this.receiptText(data)); }
      else this.o.notice?.(this.reason(data?.manual_verification_required && data.reason ? data.reason : data?.code || data?.reason || "reconciliation_required"), true);
      this.o.onChange?.();
      if (this.key(this.scope()) === key) await this.load(true);
    }

    // ---- 对话框 ----
    openDialog(title) {
      if (this.dialog) return null;
      const dialog = node("dialog", "turn-restore-dialog ws-dialog"), id = `ws-dialog-${Math.random().toString(36).slice(2, 10)}`;
      dialog.setAttribute("aria-labelledby", id);
      const heading = node("h2", "turn-restore-title", title); heading.id = id;
      const body = node("div", "turn-restore-preview ws-dialog-body"), status = node("p", "turn-restore-status"), actionsBox = node("div", "turn-restore-actions");
      status.setAttribute("role", "status"); status.hidden = true;
      dialog.append(heading, body, status, actionsBox);
      const view = { dialog, title: heading, body, status, actions: actionsBox, buttons: [], request: null, returnFocus: globalThis.document?.activeElement || null };
      view.setActions = items => {
        actionsBox.replaceChildren(); view.buttons = [];
        for (const item of items) {
          if (!item) continue;
          const [label, fn, kind] = item, button = node("button", `grok-btn ${kind === "primary" ? "grok-btn-primary" : kind === "danger" ? "grok-btn-danger" : "grok-btn-subtle"}`, label); button.type = "button";
          button.addEventListener("click", fn); actionsBox.appendChild(button); view.buttons.push(button);
        }
      };
      dialog.addEventListener("cancel", event => { event.preventDefault(); if (!this.current()?.op) this.closeDialog(); });
      (globalThis.document?.body || globalThis.document?.documentElement)?.appendChild(dialog);
      if (typeof dialog.showModal === "function") dialog.showModal(); else { dialog.open = true; dialog.setAttribute("open", ""); }
      this.dialog = dialog; this.view = view;
      return view;
    }
    closeDialog() {
      const dialog = this.dialog, back = this.view?.returnFocus; this.dialog = null; this.view = null;
      if (!dialog) return;
      if (typeof dialog.close === "function") dialog.close(); else dialog.open = false;
      dialog.remove?.();
      if (back?.isConnected) back.focus?.();
    }
  }
  function actions(status) { return status?.actions && typeof status.actions === "object" ? status.actions : {}; }

  window.BotsTeamSessionWorkspace = SessionWorkspace;
  window.BotsTeamSessionWorkspaceInternals = Object.freeze({ reasonText, branchError, formatBytes, REASONS });
})();
