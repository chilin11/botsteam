// BotsTeam Workbench Desktop App Frontend
// Strictly complies with Content-Security-Policy (no inline JS, safe DOM APIs only).

(function () {
  "use strict";

  let csrfToken = "";
  let projects = [];
  let currentProject = null;
  let employees = [], rosterStatus = "loading";
  let availableModels = [];
  let fileEditor = null;
  const taskSnapshot = new window.BotsTeamProjectHistory.Snapshot();
  let taskLoadFailureProject = "";
  let knowledgeManager = null;
  let taskStreams = {};
  let activeTaskIDs = new Set();
  let taskCards = {}; // taskID -> DOM element references
  let streamState = "connecting", statusActiveRuns = 0, statusReachable = true;
  let workspaceLayout = null, deliveryUI = null, turnChangesUI = null, turnUsageUI = null;
  let conversationsUI = null, currentConversationId = "", conversationRail = null, todoDock = null, questionInbox = null;
  let credentialInbox = null;
  let longConversation = null, conversationExport = null, questionDialog = null, permissionSnapshot = [];
  let sessionRenewal = null, chatAttachments = null, reviewComments = null, queuePolish = null, connectionHealth = null;
  // Active View State (PI-Desktop & Codex style dual workspace)
  // type: 'project' | 'bot'
  let currentView = { type: "project", id: null };
  let lastLoadedTasks = [];
  let sidebarSearchQuery = "";
  let configuredProviders = [];
  let settingsManager = null, roles = null;
  let projectManager = null;
  let fileListSequence = 0;
  let dispatchBusy = false;
  const composerDrafts = window.BotsTeamChatState ? new window.BotsTeamChatState.Drafts(localStorage) : new Map();
  const composerHistory = window.BotsTeamChatState?.InputHistory ? new window.BotsTeamChatState.InputHistory(localStorage) : null;
  const restoredView = window.BotsTeamChatState?.readView(localStorage);
  let viewSwitchSequence = 0, workspaceAttachBusy = false;
  let chatNavigation = 0;
  const conversationTargets = new Map();
  try { const saved = JSON.parse(localStorage.getItem("botsteam_conversation_targets") || "{}"); if (saved && typeof saved === "object" && !Array.isArray(saved)) for (const [conversation, bot] of Object.entries(saved).slice(-200)) if (typeof bot === "string") conversationTargets.set(conversation, bot); } catch { /* ignore invalid preferences */ }
  let workbench = null;
  const messageProjection = typeof window !== "undefined" && window.BotsTeamMessageProjection ? new window.BotsTeamMessageProjection() : null;
  const activityProjection = typeof window !== "undefined" && window.BotsTeamActivity ? new window.BotsTeamActivity.Projection() : null;
  const conversationUI = typeof window !== "undefined" && window.BotsTeamConversationUI ? new window.BotsTeamConversationUI() : null;
  let teamBlockUI = null;
  let presenceTimer = null;
  const approvalCards = new Map(), resolvingPermissions = new Set();
  // task_id -> label of its pending permission, shown in that member's team-block row.
  let pendingCapabilities = new Map();
  let permissionPollSequence = 0, taskRefreshTimer = null, timelineRenderPending = false, fileRenderVersion = 0, fileListSignature = "", timelineRendering = false, startupProviderLoad = 0, loadedTaskIndex = {tasks:null, length:0, ids:new Map()};
  const messageNodes = new Map(), messageRefs = new Map(), interruptingTasks = new Set(), interruptingBots = new Set();
  let retryTask = null, retryBusy = false, lastTimelineIDs = new Set();
  let permissionsManager = null;
  let mcpManager = null;
  let composerControls = null, mainContext = null, botFastManager = null;
  let workspaceRefreshTimer = null;
  // --- Bilingual localization: copy lives in i18n.js ---
  let currentLang = localStorage.getItem("botsteam_lang") || (navigator.language.startsWith("zh") ? "zh" : "en");

  const i18n = window.BotsTeamI18n;
  const cleanupPendingTask = task => ["cleanup_unknown","waiting_cleanup"].includes(task?.phase);
  let statusCleanupPending = 0;
  function t(key) {
    const dict = i18n[currentLang] || i18n.zh;
    return dict[key] || key;
  }

  function applyI18n() {
    const dict = i18n[currentLang] || i18n.zh;

    document.querySelectorAll("[data-i18n]").forEach(el => {
      const key = el.getAttribute("data-i18n");
      if (dict[key] !== undefined) {
        el.textContent = dict[key];
      }
    });
    window.BotsTeamLocalize?.apply(document, currentLang);

    const input = document.getElementById("chat-input-text");
    if (input) {
      input.placeholder = dict.inputPlaceholder;
    }

    const hint = document.getElementById("dispatcher-hint-text");
    if (hint) {
      hint.textContent = currentLang === "en" ? "Enter to send · Shift+Enter for newline" : "Enter 发送 · Shift+Enter 换行";
    }

    document.getElementById("sidebar-search-input").placeholder = t("searchPlaceholder");
    const openProjectButton = document.getElementById("btn-new-project");
    openProjectButton.title = t("openProject");
    openProjectButton.setAttribute("aria-label", t("openProject"));
    updateWorkspaceUI();
    if (typeof window !== "undefined") {
      const languageBridge = window.webkit?.messageHandlers?.setAppLanguage;
      if (languageBridge) Promise.resolve(languageBridge.postMessage({ language: currentLang })).catch(() => {});
    }
    roleEditor().localize();

    Object.keys(taskCards).forEach(taskId => {
      const tc = taskCards[taskId];
      if (tc) {
        const employee = employees.find(item => item.id === tc.empId);
        if (employee && tc.authorName) tc.authorName.textContent = employeeDisplayName(employee);
        if (employee && tc.roleTag) tc.roleTag.textContent = roleLabel(employee.role);
        if (tc.userMessage) tc.userMessage.firstElementChild.textContent = t("you");
        if (tc.lastSummary || tc.status === "cancelled") renderMessageBody(tc, stoppedText(tc,tc.lastSummary));
        if (tc.lastStats) updateContextUI(taskId, tc.lastStats);
        if (tc.sumTitle) tc.sumTitle.textContent = tc.title;
        if (tc.compactBtn) tc.compactBtn.title = tc.compactBtn.textContent = t("compactBtn");
        if (tc.badge && tc.card) {
          const status = tc.card.classList.contains("is-running") ? "running" : (tc.badge.dataset.status || "completed");
          renderBadgeContent(tc.badge, status);
        }
      }
    });
    pollStatus();
    renderPermissions(); // also renders the question inbox
    document.documentElement && (document.documentElement.lang = currentLang === "en" ? "en" : "zh-CN");
    renderSidebarProjects();
    renderSidebarBots();
    renderTargetPicker();
    if (settingsManager) {
      document.getElementById("appearance-language").value = currentLang;
      settingsManager.renderPresets();
      settingsManager.renderProtocolHint();
      settingsManager.renderProviders();
      settingsManager.renderModels();
      settingsManager.imageGeneration?.localize(); settingsManager.webSearch?.render();
      if (settingsManager.tab === "permissions") permissionsManager?.localize();
    }
    workbench?.localize();
    loopsManager?.localize();
    window.BotsTeamChoices?.refreshAll(); composerControls?.refresh();
    if (lastLoadedTasks.length) filterAndRenderTimeline();
  }
  function setLanguage(language) {
    currentLang = language === "en" ? "en" : "zh";
    localStorage.setItem("botsteam_lang", currentLang);
    applyI18n();
    if (memoryViewOpen()) loadKnowledgeList();
  }

  const SVG_NS = "http://www.w3.org/2000/svg";
  function svgEl(tag, attrs = {}) {
    const el = document.createElementNS ? document.createElementNS(SVG_NS, tag) : document.createElement(tag);
    for (const [k, v] of Object.entries(attrs)) {
      el.setAttribute(k, v);
    }
    return el;
  }

  const presetRoleKeys = { bot_leader: "leader", bot_architect: "architect", bot_designer: "frontend_junior", bot_backend_senior: "backend_senior", bot_frontend: "frontend", bot_tester: "backend_junior", bot_reviewer: "reviewer" };
  function getBotRoleKey(emp) {
    if (!emp) return "custom";
    const role = emp.role || "", name = (emp.name || "").toLowerCase();
    const junior = emp.task_level ? emp.task_level === "junior" : name.includes("初级") || name.includes("junior");
    if (role === "leader") return "leader";
    if (presetRoleKeys[emp.id]) return presetRoleKeys[emp.id];
    if (role === "architect" || role === "reviewer") return role; if (role === "researcher") return "architect"; if (role === "designer") return "frontend_junior"; if (role === "qa") return "backend_junior";
    if (role === "backend") return junior ? "backend_junior" : "backend_senior";
    if (role === "frontend") return junior ? "frontend_junior" : "frontend";
    return "custom";
  }

  function mountIcon(container, name, size = 18) {
    const appearance = typeof window !== "undefined" && window.BotsTeamAppearance;
    if (appearance) appearance.mountIcon(container, name, size);
    else { container.replaceChildren(); container.textContent = name === "arrow-up" ? "↑" : name === "square" ? "■" : ""; }
  }
  function mountBotAvatar(container, emp, size = 28) {
    if (!container) return;
    container.replaceChildren();
    const roleKey = getBotRoleKey(emp);
    const appearance = typeof window !== "undefined" && window.BotsTeamAppearance;
    if (appearance) appearance.mountAvatar(container, roleKey, size);
    else container.appendChild(svgEl("svg", { viewBox: "0 0 48 48", width: size, height: size, "aria-hidden": "true" }));
  }

  const ROLE_KEYS = { leader: "roleLeader", architect: "roleArchitect", designer: "roleDesigner", researcher: "roleResearcher", backend: "roleBackend", frontend: "roleFrontend", fullstack: "roleFullstack", qa: "roleQA", reviewer: "roleReviewer", operator: "roleOperator" };
  function roleLabel(role) { return Object.hasOwn(ROLE_KEYS, role) ? t(ROLE_KEYS[role]) : role; }

  function employeeDisplayName(employee) {
    if (!employee) return "";
    return window.BotsTeamLocalize?.presetName(employee, currentLang) || employee.name || roleLabel(employee.role);
  }

  function projectDisplayName(project) {
    if (!project) return t("brandTag");
    if (project.id === "proj_botsteam" && project.name === "botsteam (当前工作区)") {
      const root = window.BotsTeamWorkspace.root(project) || "";
      // Windows roots (C:\… or \\server\…) use "\" separators.
      const folder = root.split(/^(?:[A-Za-z]:[\\/]|\\\\)/.test(root) ? /[\\/]/ : "/").filter(Boolean).at(-1);
      return folder && folder !== "Workspace" ? folder : t("brandTag");
    }
    return project.name || project.id;
  }

  function getLeaderEmployee() {
    return employees.find(e => e.id === "bot_leader") || employees.find(e => e.role === "leader") || null;
  }
  function teamEmployee() { return currentProject?.leader_employee_id ? employees.find(e => e.id === currentProject.leader_employee_id) : getLeaderEmployee(); }
  function dispatchEmployee(target = currentView.type === "bot" ? currentView.id : conversationTarget()) { return target === "team" ? teamEmployee() : employees.find(e => e.id === target); }
  const sshMCP = window.BotsTeamTargets.sshMCP(() => window.BotsTeamWorkspace.isRemote(currentProject), () => { renderTargetPicker(); renderHeroTeam(); updateSendStopButton(); });
  const targetAvailable = sshMCP.targetAvailable;
  const dispatchTarget = () => currentView.type === "bot" ? currentView.id : conversationTarget();
  const dispatchAvailable = (target = dispatchTarget()) => target === "team" ? sshMCP.teamAvailable(teamEmployee()) : targetAvailable(dispatchEmployee(target));

  function renewSession() {
    if (!sessionRenewal) sessionRenewal = fetch("/api/session", {method:"POST"}).then(async result => {
      if (!result.ok) { sessionFailure(result); throw new Error("Session unavailable"); }
      const session = await result.json(); csrfToken = session.csrf; if (document.documentElement) { document.documentElement.dataset.remote = String(session.remote === true); settingsManager?.computerPermissions?.contextChanged(); }
      if (currentProject) startSSE();
    }).finally(() => { sessionRenewal = null; });
    return sessionRenewal;
  }

  async function apiFetch(path, opts = {}) {
    opts.headers = opts.headers || {};
    if (opts.body && typeof opts.body === "object" && !(opts.body instanceof FormData) && !(typeof Blob !== "undefined" && opts.body instanceof Blob)) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(opts.body);
    }
    if (csrfToken && opts.method && opts.method !== "GET" && opts.method !== "HEAD") {
      opts.headers["X-Botsteam-CSRF"] = csrfToken;
    }
    let response = await fetch(path, opts);
    const read = !opts.method || opts.method === "GET" || opts.method === "HEAD";
    if (response.status === 401 && read) {
      await renewSession();
      response = await fetch(path, opts);
    } else if (!read && [401, 403].includes(response.status)) {
      // Refresh this page's CSRF too when another tab renewed the shared cookie.
      // The failed write is returned to its caller; it is never automatically replayed.
      try { await renewSession(); } catch { /* preserve the original write failure */ }
    }
    return response;
  }
  function sessionFailure(response) {
    if (![401, 403].includes(response.status)) return;
    showNotice(currentLang === "en" ? "Connection authentication failed. Drafts are kept; reconnect with your Token." : "连接认证失效，草稿已保留；请使用 Token 重新连接。", true);
    const link = document.createElement("a"); link.href = "/remote-login.html"; link.textContent = currentLang === "en" ? " Reconnect" : " 重新连接";
    document.getElementById("workspace-notice-text").appendChild(link);
  }

  let noticeVersion = 0; function showNotice(message, error = false) { noticeVersion++;
    const notice = document.getElementById("workspace-notice");
    document.getElementById("workspace-notice-text").textContent = message;
    notice.hidden = !message;
    notice.classList.toggle("is-error", error);
    notice.setAttribute("role", error ? "alert" : "status"); return noticeVersion;
  }

  const workspaceMissing = window.BotsTeamWorkspaceMissing?.create({ project: () => currentProject, directoryless: () => isDirectoryless(), english: () => currentLang === "en", notice: showNotice, refresh: missing => { composerControls?.refresh(); if (!missing) permissionsManager?.load(); }, api: apiFetch, busy: () => lastLoadedTasks.some(task => ["pending", "running"].includes(task.status)), recheck: () => loadFiles(), reload: async id => { await loadProjects(); const pid = id || currentProject?.id; if (switchProject(pid, pid === currentProject?.id ? currentView : {type:"project", id:pid})) { workspaceMissing?.sync(); loadFiles(); permissionsManager?.load(); } } });
  function isDirectoryless(project = currentProject) { return !!project?.id?.startsWith("direct_") && !window.BotsTeamWorkspace.root(project); }

  function historyMutationBusy() {
    return !!projectManager?.deleting.has(currentProject?.id) || (conversationsUI?.removing?.projectID === currentProject?.id && conversationsUI?.removing?.id === currentConversationId);
  }

  function isLoopConversation() { return currentView.type === "project" && !!conversationsUI?.loopConversations?.has(currentConversationId); }
  function updateWorkspaceUI() {
    const hasProject = !!currentProject;
    questionInbox?.render(); conversationExport?.sync();
    const hasWorkspace = hasProject && !isDirectoryless();
    const input = document.getElementById("chat-input-text");
    input.disabled = !hasProject || workspaceAttachBusy || historyMutationBusy() || isLoopConversation();
    input.placeholder = t(hasProject ? (isSingleBotChat() ? "directPlaceholder" : "inputPlaceholder") : "chooseFolderFirst");
    ["btn-context-files", "btn-attach-files", "btn-sidebar-knowledge"].forEach(id => {
      document.getElementById(id).disabled = !hasWorkspace;
    });
    document.getElementById("dispatch-target-select").disabled = !hasProject || currentView.type === "bot";
    const loopButton = document.getElementById("btn-new-loop"); if (loopButton) loopButton.disabled = !hasWorkspace || currentView.type !== "project" || workspaceAttachBusy || historyMutationBusy();
    document.getElementById("loop-conversation-banner").hidden = !isLoopConversation();
    if (isLoopConversation()) input.placeholder = currentLang === "en" ? "Loop conversation · scheduled runs only" : "Loop 专属会话 · 由计划调度，不能发送普通消息";
    renderBotWorkspaces();
    document.getElementById("btn-welcome-project").hidden = hasProject;
    const heroBot = currentView.type === "bot" ? employees.find(e => e.id === currentView.id) : null;
    const heroBotName = heroBot ? employeeDisplayName(heroBot) : "";
    document.getElementById("hero-title-el").textContent = currentView.type === "bot" && hasProject ? (heroBotName ? (currentLang === "en" ? `Chat with ${heroBotName}` : `和${heroBotName}聊点什么？`) : (currentLang === "en" ? "Start a conversation" : "开始对话")) : t(hasProject ? "heroTitle" : "chooseFolderTitle");
    document.getElementById("hero-desc-el").textContent = currentView.type === "bot" && hasProject ? `${heroBot?.model_id ? heroBot.model_id + " · " : ""}${currentLang === "en" ? "Chat directly, or add a workspace when you need one." : "可以直接聊天，需要时再添加工作目录。"}` : t(hasProject ? "heroDesc" : "chooseFolderDescription");
    renderHeroTeam();
    updateContextBarUI();
    updateSendStopButton();
    getFileEditor().updateState();
    if (permissionsManager && permissionsManager.projectID !== (currentProject?.id || "")) permissionsManager.load();
    composerControls?.refresh();
    window.BotsTeamChatState?.resizeInput(input);
  }

  // Empty-state team lineup: the bots are the product. In a project it picks who
  // handles the next message (same as the composer target); without a project it
  // opens a direct chat. In a single-Bot view the hero shows that Bot instead.
  function renderHeroTeam() {
    const host = document.getElementById("hero-team");
    if (!host) return;
    const mark = document.querySelector?.("#welcome-hero-card .hero-mark");
    const bot = currentView.type === "bot" ? employees.find(e => e.id === currentView.id) : null;
    if (mark) {
      if (bot) { if (mark.dataset.botId !== `${bot.id}:${bot.role}`) { mountBotAvatar(mark, bot, 56); mark.dataset.botId = `${bot.id}:${bot.role}`; mark.classList.add("is-bot"); } }
      else if (mark.dataset.botId) { delete mark.dataset.botId; mark.classList.remove("is-bot"); mountIcon(mark, "mark", 40); }
    }
    const candidates = employees.filter(targetAvailable), teamReady = dispatchAvailable("team");
    host.hidden = currentView.type === "bot" || (!candidates.length && !(currentProject && teamReady));
    if (host.hidden) { host.replaceChildren(); host.dataset.signature = ""; return; }
    const target = currentProject ? (document.getElementById("dispatch-target-select")?.value || "team") : "";
    const signature = JSON.stringify([currentLang, currentProject?.id || "", teamReady, target, candidates.map(e => [e.id, employeeDisplayName(e), e.role, e.model_id || ""])]);
    if (host.dataset.signature === signature) return;
    host.dataset.signature = signature;
    host.setAttribute("aria-label", currentProject ? (currentLang === "en" ? "Choose who handles it" : "选择处理者") : (currentLang === "en" ? "Chat with a Bot" : "直接找 Bot 聊天"));
    const caption = document.createElement("p");
    caption.className = "hero-team-caption";
    caption.textContent = currentProject ? (currentLang === "en" ? "Who should take it?" : "交给谁？") : (currentLang === "en" ? "Or chat with a Bot directly" : "或直接找一位 Bot 聊天");
    const row = document.createElement("div");
    row.className = "hero-team-row";
    const choose = (id, button) => {
      if (!dispatchAvailable(id)) return;
      if (currentProject) {
        const select = document.getElementById("dispatch-target-select");
        select.value = id; select.dispatchEvent(new Event("change", { bubbles: true }));
        focusComposer();
      } else {
        button.disabled = true;
        switchView({ type: "bot", id }).then(changed => { if (changed) focusComposer(); }).finally(() => { button.disabled = false; });
      }
    };
    const make = (id, label, sub, mount) => {
      const button = document.createElement("button"), pod = document.createElement("span"), name = document.createElement("span");
      button.type = "button"; button.className = "hero-team-bot" + (id === "team" ? " is-team" : "");
      button.dataset.target = id; button.title = sub ? `${label} · ${sub}` : label;
      if (currentProject) button.setAttribute("aria-pressed", String(target === id));
      pod.className = "hero-team-pod"; mount(pod);
      name.className = "hero-team-name"; name.textContent = label;
      button.append(pod, name);
      button.addEventListener("click", () => choose(id, button));
      row.appendChild(button);
    };
    const ordered = [...candidates].sort((a, b) => (b.role === "leader") - (a.role === "leader"));
    if (currentProject && teamReady) make("team", currentLang === "en" ? "Team" : "团队协作", t("teamOption"), pod => {
      for (const emp of ordered.slice(0, 3)) { const mini = document.createElement("span"); mini.className = "hero-team-mini"; mountBotAvatar(mini, emp, 24); pod.appendChild(mini); }
    });
    for (const emp of ordered.slice(0, 10)) make(emp.id, employeeDisplayName(emp), emp.model_id || "", pod => mountBotAvatar(pod, emp, 38));
    host.replaceChildren(caption, row);
  }

  // --- Session & Bootstrap (Seamless Desktop Auth) ---

  async function initSession() {
    try {
      const res = await fetch("/api/session", { method: "POST" });
      if (res.ok) {
        const data = await res.json();
        csrfToken = data.csrf;
        if (document.documentElement) document.documentElement.dataset.remote = String(data.remote === true);
        startApp();
        return;
      }
      sessionFailure(res);
    } catch (e) {}

    setTimeout(async () => {
      try {
        const res = await fetch("/api/session");
        if (res.ok) {
          const data = await res.json();
          csrfToken = data.csrf;
          if (document.documentElement) document.documentElement.dataset.remote = String(data.remote === true);
          startApp();
        }
      } catch (err) {}
    }, 400);
  }

  let startupContent = Promise.resolve();
  async function startApp() {
    try {
      setupEventListeners();
      applyI18n();
      const roster = [loadEmployees(), loadAvailableModels()]; Promise.allSettled([loadProviders()]); startupProviderLoad = settingsManager?.sequence; await Promise.allSettled(roster); // provider data no longer gates projects; its first onProviders skips re-reading these two
      await loadProjects();
      projectManager.watchOrder(() => projects, ordered => { projects = ordered; renderSidebarProjects(); },
        () => currentView.type === "project" && conversationsUI?.refreshOrder());
      // sudo prompts only come from SSH workspaces; hidden windows skip ticks and catch up on return.
      window.BotsTeamPolling.start([{every: 3000, run: pollStatus}, {every: 1500, run: pollPermissions}, {every: 1500, run: () => { questionInbox?.refresh();
        if ([currentProject, ...projects].some(window.BotsTeamWorkspace.isRemote)) credentialInbox?.refresh(); }}]);
      await Promise.race([startupContent, new Promise(done => setTimeout(done, 2500))]);
    } finally { window.BotsTeamTheme?.ready(); }
  }
  // --- Projects, Sidebar & Status ---

  async function loadProjects() {
    const navigation = viewSwitchSequence;
    try {
      const res = await apiFetch("/api/projects");
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      projects = Array.isArray(data) ? data.filter(project => !projectManager?.removed.has(project.id)) : [];
      renderSidebarProjects();
      if (!currentProject && navigation === viewSwitchSequence) {
        if (restoredView?.type === "bot" && navigation === 0) {
          const restoreSequence = viewSwitchSequence + 1;
          if (await switchView(restoredView)) return;
          if (viewSwitchSequence !== restoreSequence) return;
        }
        if (currentProject) return;
        const saved = restoredView?.type === "project" && navigation === 0 ? restoredView.id : localStorage.getItem("botsteam_project");
        if (projects.length) switchProject((projects.find(project => project.id === saved) || projects[0]).id);
        else updateWorkspaceUI();
      } else updateWorkspaceUI();
    } catch (error) { showNotice(t("projectLoadError") + error.message, true); }
  }

  function canDeleteProject(project) {
    if (project.id !== currentProject?.id) return true;
    if (dispatchBusy || retryBusy || workspaceAttachBusy || loopsManager?.busy || conversationsUI?.busy || mcpManager?.dirty || mcpManager?.busy || getFileEditor().hasUnsavedChanges()) {
      showNotice(currentLang === "en" ? "Save pending file/settings edits and finish current changes before deleting this project." : "请先保存文件／设置修改，并完成当前操作后再删除项目。", true); return false;
    }
    return true;
  }

  async function projectRemoved(project) {
    projects = projects.filter(item => item.id !== project.id);
    if (currentProject?.id === project.id) {
      viewSwitchSequence++;
      document.getElementById("chat-input-text").value = "";
      const next = projects[0] || null;
      activateProject(next, {type:"project",id:next?.id || ""}, true);
      if (!next) localStorage.removeItem?.("botsteam_last_view");
    }
    for (const key of [...composerDrafts.keys()]) if (key.startsWith(`${project.id}:`)) composerDrafts.delete(key);
    composerDrafts.flush?.();
    composerHistory?.forget(`${project.id}:`, true);
    localStorage.removeItem?.(`botsteam_conversation:${project.id}`);
    localStorage.removeItem?.(`botsteam_dev_url_${project.id}`);
    if (localStorage.getItem("botsteam_project") === project.id) localStorage.removeItem?.("botsteam_project");
    renderSidebarProjects(); updateWorkspaceUI(); await loadProjects();
  }

  let projectRail, recentRail;
  function clearProjectFilter() {
    if (!sidebarSearchQuery) return;
    const input = document.getElementById("sidebar-search-input"); input.value = ""; input.dispatchEvent(new Event("input", {bubbles:true}));
  }
  function renderSidebarProjects() {
    recentRail?.render();
    (projectRail ||= new window.BotsTeamProjectRail()).render({projects, selected: currentView.type === "project" ? currentProject?.id : null,
      manager: projectManager, hasConversations: !!conversationsUI, name: projectDisplayName, icon: mountIcon,
      en: currentLang === "en", query: sidebarSearchQuery, empty: t(sidebarSearchQuery ? "noMatches" : "noProjects"),
      open: id => switchProject(id), rail: node => { conversationRail = node; if (node) renderConversationRail(); },
      fold: () => { if (conversationsUI) conversationsUI.showOlder = false; },
      clearFilter: clearProjectFilter
    });
  }

  // Idle Bots remain reachable by an explicit search, never pinned by an open DM.
  // Runs on every status poll: rebuild only when something visible changed.
  function renderSidebarBots() {
    const list = document.getElementById("sidebar-bot-list");
    if (!list) return;
    const en = currentLang === "en";

    const filtered = employees.filter(emp => {
      if (!sidebarSearchQuery) return true;
      return `${employeeDisplayName(emp)} ${emp.name || ""} ${emp.model_id || ""}`.toLowerCase().includes(sidebarSearchQuery) ||
             (emp.role || "").toLowerCase().includes(sidebarSearchQuery);
    });
    const rows = filtered.map(emp => {
      const activity = statusReachable ? window.BotsTeamProjectLive?.employee?.(emp.id) : {state:"unknown", text:en ? "Status unknown" : "状态未知"};
      const isRunning = activity?.state === "running";
      const isSelected = currentView.type === "bot" && currentView.id === emp.id;
      const time = activity?.text || (isRunning ? (en ? "Active" : "运行中") : window.BotsTeamTargets.available(emp) ? (en ? "Ready" : "就绪") : (en ? "Disabled" : "已停用"));
      return {emp, activity, isRunning, isSelected, time};
    });
    const shown = sidebarSearchQuery ? rows : rows.filter(row => row.isRunning);
    const unknown = !statusReachable || rows.some(row => !row.activity || row.activity.state === "unknown");
    const signature = JSON.stringify([currentLang, sidebarSearchQuery, unknown, !!botFastManager,
      shown.map(({emp, activity, isRunning, isSelected, time}) => [emp.id, getBotRoleKey(emp), employeeDisplayName(emp), emp.role || "", emp.model_id || "", emp.provider_id || "",
        !!emp.fast_mode, emp.fast_mode_supported ?? null, activity?.state || "", time, isRunning, isSelected])]);
    if (list.dataset.signature === signature) { botFastManager?.refresh(); return; }
    list.dataset.signature = signature;
    list.replaceChildren();
    const make = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls; if (text !== undefined) el.textContent = text; return el; };
    if (!shown.length) list.appendChild(make("p", "sidebar-empty", sidebarSearchQuery ? t("noMatches") : unknown ? (en ? "Status unknown" : "状态未知") : (en ? "No Bots running · search to start a chat" : "暂无运行中的 Bot，可搜索成员开聊")));

    shown.forEach(({emp, isRunning, isSelected, time}) => {
      const item = make("button", "sidebar-item sidebar-bot-item" + (isSelected ? " is-active" : "") + (isRunning ? " is-running" : ""));
      item.type = "button";
      item.dataset.botId = emp.id;
      if (isSelected) item.setAttribute("aria-current", "page");

      const avatar = make("span", "sidebar-item-avatar");
      mountBotAvatar(avatar, emp, 28);
      const name = make("span", "sidebar-item-name sidebar-bot-name", employeeDisplayName(emp));
      name.title = name.textContent;
      const topRow = make("div", "sidebar-bot-top-row");
      topRow.append(name, make("span", "sidebar-bot-time", time));
      const sub = make("div", "sidebar-bot-sub", emp.model_id || (en ? "Model not configured" : "未配置模型"));
      sub.title = [emp.provider_id, emp.model_id].filter(Boolean).join(" / ");
      const info = make("div", "sidebar-bot-info");
      info.append(topRow, sub);
      item.append(avatar, info);

      item.addEventListener("click", () => {
        switchView({ type: "bot", id: emp.id }).then(changed => { if (changed) focusComposer(); });
      });
      list.appendChild(botFastManager?.wrap(item, emp) || item);
    });
    botFastManager?.refresh();
  }

  function draftKey(projectID = currentProject?.id, view = currentView, conversation = currentConversationId) { return `${projectID || ""}:${view.type === "bot" ? `bot:${view.id}` : `project:${conversation || ""}`}`; }
  let pendingSendReceipt = null, timelineScroll = null, timelinePosition = null;
  let timelineLoad = null;
  function startTimelineLoad() { return timelineLoad = new window.BotsTeamProjectHistory.LoadState(currentProject.id, !conversationsUI || isDirectoryless() || currentView.type === "bot", filterAndRenderTimeline); }
  function conversationHistoryAPI(path, options) { return apiFetch(path, options); }
  function timelineConversationsLoaded(projectID) {
    const state = timelineLoad;
    if (!state || state.projectID !== projectID) return;
    state.conversations = true; state.listError = false; startSSE(false); state.finish(); filterAndRenderTimeline();
  }
  function timelineConversationsFailed(projectID) {
    const state = timelineLoad;
    if (!state || state.projectID !== projectID || state.status === "ready" || state.conversations) return;
    state.listError = true; state.finish(); filterAndRenderTimeline();
  }
  function loadTimelineConversations(state) {
    if (state.conversations) return null;
    return conversationsUI.load("", {adoptDraft:true});
  }
  function retryTimelineLoad() {
    const state = timelineLoad;
    if (!state || !["error", "slow"].includes(state.status)) return;
    if (state.slow && !state.tasks) cancelTaskRead();
    state.arm(); filterAndRenderTimeline();
    return Promise.allSettled([!state.tasks && loadTasks(), loadTimelineConversations(state)]);
  }
  function timelineKey() { return JSON.stringify([currentProject?.id || "", currentView.type, currentView.type === "bot" ? currentView.id : currentConversationId]); }
  function refreshRemoteTimeline(status) {
    if (!window.BotsTeamWorkspace?.isRemote(currentProject)) return;
    const authority = currentProject.workspace?.authority_id;
    if (status?.authority_id && status.authority_id !== authority) return;
    if (timelineLoad?.projectID === currentProject.id && timelineLoad.status === "error") retryTimelineLoad();
  }
  function setupTimelineScroll() {
    if (!timelineScroll) timelineScroll = new window.BotsTeamChatScroll.FollowController(document.getElementById("chat-timeline"), {jump:document.getElementById("btn-new-messages"), remember:true});
    return timelineScroll;
  }
  function leaveTimeline() { timelineScroll?.leave(); }
  function beginTimelineRender() {
    const scroll = setupTimelineScroll(), entering = scroll.begin(timelineKey());
    timelinePosition = scroll.state;
    if (entering) lastTimelineIDs.clear();
    return entering;
  }
  function browserContext() {
    return { project_id: currentProject?.id || "", conversation_id: currentView.type === "project" ? currentConversationId : undefined, employee_id: currentView.type === "bot" ? currentView.id : undefined, task_id: currentView.type === "project" && !currentConversationId ? lastLoadedTasks.filter(task => !task.parent_id && taskInCurrentView(task)).at(-1)?.id : undefined };
  }

  function conversationRemoved(id, projectID) {
    composerDrafts.delete(draftKey(projectID, {type:"project"}, id)); composerDrafts.flush?.();
    composerHistory?.forget(draftKey(projectID, {type:"project"}, id));
    conversationTargets.delete(id);
    try { localStorage.setItem("botsteam_conversation_targets", JSON.stringify(Object.fromEntries(conversationTargets))); } catch { /* local preference only */ }
    if (currentProject?.id !== projectID) return;
    cancelTaskRead(); loadTasks();
    lastLoadedTasks = lastLoadedTasks.filter(task => task.conversation_id !== id);
    if (currentView.type === "project" && currentConversationId === id) { document.getElementById("chat-input-text").value = ""; currentConversationId = ""; }
    filterAndRenderTimeline(lastLoadedTasks);
  }

  // Selecting a conversation keeps each thread's unsent draft separate.
  function selectConversation(id, { adoptDraft = false, preserveFollow = false, revealProject = false } = {}) {
    if (!preserveFollow) leaveTimeline();
    chatNavigation++; fileEditor?.closeTurn();
    composerHistory?.reset();
    const composer = document.getElementById("chat-input-text");
    const sourceKey = draftKey(), adopt = adoptDraft && currentView.type === "project" && !currentConversationId;
    if (currentProject && currentView.type === "project") composerDrafts.set(draftKey(), composer.value);
    if (adopt && id && conversationTargets.has(sourceKey)) { const target = conversationTargets.get(sourceKey); conversationTargets.delete(sourceKey); rememberConversationTarget(id, target); }
    currentConversationId = id || "";
    startSSE(false);
    if (preserveFollow) timelineScroll?.retarget(timelineKey());
    if (adopt && sourceKey !== draftKey() && !composerDrafts.has(draftKey())) { composerDrafts.set(draftKey(), composer.value); composerDrafts.delete(sourceKey); }
    if (currentView.type === "project") composer.value = isLoopConversation() ? "" : composerDrafts.get(draftKey()) || "";
    if (revealProject && currentView.type === "project" && projectRail) {
      projectRail.collapsed = false;
      if (sidebarSearchQuery) clearProjectFilter(); else renderSidebarProjects();
    }
    renderConversationRail(); syncTargetPickerWithView(); filterAndRenderTimeline(lastLoadedTasks); updateWorkspaceUI();
    window.BotsTeamChatState?.resizeInput(composer);
    focusComposer();
  }

  function renderConversationRail() {
    conversationExport?.sync(); if (!conversationRail || !conversationsUI) return;
    const live = new Set(lastLoadedTasks.filter(task => ["pending", "running"].includes(task.status) && !cleanupPendingTask(task) && task.conversation_id).map(task => task.conversation_id));
    const cleanup = new Set(lastLoadedTasks.filter(task => cleanupPendingTask(task) && task.conversation_id).map(task => task.conversation_id));
    conversationsUI.render(conversationRail, live, cleanup);
    updateContextBarUI(); composerControls?.refresh();
  }

  function rememberConversationTarget(id, bot) {
    conversationTargets.set(id, bot);
    if (conversationTargets.size > 200) conversationTargets.delete(conversationTargets.keys().next().value);
    try { localStorage.setItem?.("botsteam_conversation_targets", JSON.stringify(Object.fromEntries(conversationTargets))); } catch { /* navigation must not depend on storage */ }
  }

  function conversationTarget() {
    if (!currentConversationId) return conversationTargets.get(draftKey()) || "team";
    if (conversationTargets.has(currentConversationId)) return conversationTargets.get(currentConversationId);
    const latest = lastLoadedTasks.filter(task => task.conversation_id === currentConversationId && !task.parent_id).at(-1);
    if (!latest && conversationsUI?.current()?.turn_count > 0) return ""; // historical target not loaded; never dispatch to Team by guessing
    return latest?.mode === "direct" ? latest.assigned_employee_id : "team";
  }
  function isSingleBotChat() {
    if (currentView.type === "bot") return true;
    if (!currentConversationId || !conversationTarget() || conversationTarget() === "team") return false;
    return !lastLoadedTasks.some(task => !task.parent_id && task.conversation_id === currentConversationId && task.mode !== "direct" && ["pending","running"].includes(task.status));
  }

  function saveComposerDraft() {
    const input = document.getElementById("chat-input-text");
    if (currentProject) composerDrafts.set(draftKey(), input.value);
    window.BotsTeamChatState?.resizeInput(input);
    updateSendStopButton();
  }


  function focusComposer() {
    const input = document.getElementById("chat-input-text");
    if (!input.disabled && !activeModals().length && !composerControls?.kind) input.focus?.();
  }

  function setView(view) {
    leaveTimeline();
    chatNavigation++; fileEditor?.closeTurn();
    composerHistory?.reset();
    const composer = document.getElementById("chat-input-text");
    if (currentProject) composerDrafts.set(draftKey(), composer.value);
    currentView = view;
    startSSE(false);
    window.BotsTeamChatState?.rememberView(localStorage, view);
    composer.value = composerDrafts.get(draftKey()) || "";
    renderSidebarProjects(); renderSidebarBots(); updateWorkspaceUI(); syncTargetPickerWithView(); filterAndRenderTimeline(lastLoadedTasks);
  }

  async function switchView(view) {
    if (view.type !== "bot") return switchProject(view.id, view);
    if (retryBusy || workspaceAttachBusy) return false;
    const sequence = ++viewSwitchSequence;
    try {
      const response = await apiFetch("/api/direct", {method:"POST", body:{employee_id:view.id}}), project = await response.json();
      if (sequence !== viewSwitchSequence) return false;
      if (!response.ok) throw new Error(project.error || `HTTP ${response.status}`);
      if (!isDirectoryless(project)) throw new Error("Invalid direct conversation response");
      return activateProject(project, view);
    } catch (error) { if (sequence === viewSwitchSequence) showNotice(error.message, true); return false; }
  }

  function renderBotWorkspaces() {
    const bar = document.getElementById("bot-workspace-bar"), select = document.getElementById("bot-workspace-select");
    bar.hidden = false;
    select.replaceChildren();
    if (!projects.length || isDirectoryless()) { const option = document.createElement("option"); option.textContent = currentLang === "en" ? "No workspace" : "无工作目录"; option.value = ""; select.appendChild(option); }
    for (const project of projects) { const option = document.createElement("option"); option.value = project.id; option.textContent = `${projectDisplayName(project)} · ${window.BotsTeamWorkspace.root(project) || ""}`; select.appendChild(option); }
    select.value = isDirectoryless() ? "" : currentProject?.id || ""; select.title = window.BotsTeamWorkspace.root(currentProject) || ""; select.disabled = !projects.length || workspaceAttachBusy;
  }

  function canLeaveProject() {
    if (mcpManager && !mcpManager.canLeave()) return false;
    return getFileEditor().canLeave();
  }

  async function changeBotWorkspace(projectID) {
    if (currentView.type !== "bot" || !isDirectoryless() || dispatchBusy || workspaceAttachBusy || retryBusy) return false;
    const project = projects.find(item => item.id === projectID);
    if (!project || !canLeaveProject()) return false;
    if (activeTaskIDs.size) { showNotice(currentLang === "en" ? "Wait for this Bot to finish, or stop it before adding a workspace." : "请等待此 Bot 完成，或先停止任务再添加工作目录。", true); return false; }
    if (lastLoadedTasks.some(taskInCurrentView) && !window.confirm(currentLang === "en" ? "Continue this chat in the selected project? Its history may include private references. This does not publish Bot memory; use a new chat for separate history." : "将这段聊天接到所选项目？聊天历史可能包含已出现过的私有参考；此操作不会公开 Bot 记忆。如需隔离历史，请取消并新建会话。")) return false;
    const bot = currentView.id, sourceDraft = draftKey(), input = document.getElementById("chat-input-text"), draft = input.value;
    workspaceAttachBusy = true; updateWorkspaceUI();
    try {
      const response = await apiFetch("/api/direct/attach", {method:"POST", body:{employee_id:bot,project_id:projectID}}), data = await response.json();
      if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
      if (data.project_id !== projectID || !data.conversation_id || data.employee_id !== bot) throw new Error("Invalid conversation move response");
      rememberConversationTarget(data.conversation_id, bot);
      composerDrafts.set(draftKey(projectID, {type:"project"}, data.conversation_id), draft);
      composerDrafts.delete(sourceDraft); input.value = "";
      workspaceAttachBusy = false;
      switchProject(projectID);
      selectConversation(data.conversation_id);
      conversationsUI?.load(data.conversation_id);
      return true;
    } catch (error) { showNotice(error.message, true); return false; }
    finally { workspaceAttachBusy = false; updateWorkspaceUI(); }
  }

  function updateContextBarUI() {
    const avatar = document.getElementById("context-view-avatar");
    const title = document.getElementById("context-view-title");
    const subtitle = document.getElementById("context-view-subtitle");
    const pill = document.getElementById("context-mode-pill");

    if (currentView.type === "bot") {
      const bot = employees.find(e => e.id === currentView.id);
      if (bot) {
        if (avatar) { avatar.hidden = false; mountBotAvatar(avatar, bot, 32); }
        if (title) title.textContent = employeeDisplayName(bot);
        if (subtitle) subtitle.textContent = t("botDirectChat");
        if (pill) { pill.hidden = false; pill.textContent = t("botDirectChat"); }
      }
    } else {
      // Message excerpts stay in the sidebar; the drag surface only carries explicit names.
      const conversation = conversationsUI?.current();
      if (avatar) { avatar.hidden = true; avatar.replaceChildren(); }
      if (title) title.textContent = conversation && (conversation.title_source === "manual" || conversation.loop_id) ? conversationsUI.title(conversation) : projectDisplayName(currentProject);
      if (subtitle) subtitle.textContent = "";
      if (pill) { pill.hidden = true; pill.textContent = ""; }
    }
    if (title) title.removeAttribute("title"); // No native message tooltip over the drag region.
    if (subtitle) subtitle.title = "";
  }

  function syncTargetPickerWithView() { renderTargetPicker(); }

  function switchProject(projectID, view = {type:"project", id:projectID}) {
    if (retryBusy || workspaceAttachBusy) return false;
    const next = projects.find(p => p.id === projectID);
    if (!next) return false;
    viewSwitchSequence++;
    return activateProject(next, view);
  }

  function activateProject(next, view, deleted = false) {
    chatNavigation++; fileEditor?.closeTurn();
    composerHistory?.reset();
    if (next && next.id === currentProject?.id) {
      currentProject = next;
      // Bot clicks never inherit or remember a project directory.
      if (view.type === "project") localStorage.setItem?.("botsteam_project", next.id);
      conversationsUI?.leaveLoop(); loopsManager?.reset();
      setView(view);
      return true;
    }
    if (!deleted && !canLeaveProject()) return false;
    leaveTimeline();
    const composer = document.getElementById("chat-input-text");
    if (currentProject && !deleted) composerDrafts.set(draftKey(), composer.value);
    composer.value = next ? composerDrafts.get(draftKey(next.id, view, "")) || "" : "";
    currentProject = next;
    loopsManager?.reset();
    currentConversationId = "";
    conversationsUI?.reset();
    cancelTaskRead(); streams.reset(); streamState = "connecting"; timelineLoad?.clear(); currentView = view;
    const loading = next ? startTimelineLoad() : (timelineLoad = null);
    const conversationsLoaded = loading ? loadTimelineConversations(loading) : null;
    window.BotsTeamChatState?.rememberView(localStorage, view);
    if (view.type === "project") { if (next) localStorage.setItem?.("botsteam_project", next.id); else localStorage.removeItem?.("botsteam_project"); }

    getFileEditor().reset();
    fileListSequence++;
    lastLoadedTasks = [];
    taskCards = {};
    activeTaskIDs.clear();
    knowledgeManager?.reset();
    if (memoryViewOpen()) loadKnowledgeList();
    taskStreams = {};
    activityProjection?.clear(); approvalCards.clear(); permissionSnapshot = []; permissionPollSequence++;
    questionInbox?.reset();
    questionDialog?.reset(); longConversation?.reset();
    clearTimeout(taskRefreshTimer); taskRefreshTimer = null;
    clearTimeout(workspaceRefreshTimer); workspaceRefreshTimer = null;
    workbench?.reset(next);
    deliveryUI?.reset();
    turnChangesUI?.reset();
    turnUsageUI?.reset();
    messageProjection?.clear(); messageNodes.clear(); messageRefs.clear(); lastTimelineIDs.clear();
    if (settingsManager?.tab === "permissions") { permissionsManager?.load(); settingsManager.computerPermissions?.contextChanged(); }
    if(mcpManager?.projectID){if(mcpManager.dirty||settingsManager?.tab==="mcp"&&document.getElementById("bot-config-modal")?.classList.contains("active"))mcpManager.load();else mcpManager.loaded=false;} // hidden MCP settings reload when shown
    if(settingsManager?.tab==="skills")settingsManager.loadSkills();
    loadEmployees();

    document.getElementById("approval-banner").classList.remove("active");
    document.getElementById("approval-inbox").replaceChildren();
    document.getElementById("file-list").replaceChildren();
    renderSidebarProjects();
    renderSidebarBots();
    syncTargetPickerWithView();
    renderTimeline([]);
    updateWorkspaceUI();
    workspaceMissing?.sync();

    startSSE(false);
    startupContent = Promise.allSettled([loadTasks(), conversationsLoaded]);
    loadFiles();
    return true;
  }

  // Version + build stamp of the running backend (settings sidebar); hidden for an unstamped dev build of an old host.
  function renderAppVersion(data) { const el = document.getElementById("settings-app-version"), version = typeof data?.app_version === "string" ? data.app_version.trim() : "", build = typeof data?.app_build === "string" ? data.app_build.trim() : ""; if (!el) return; el.hidden = !version; el.textContent = version ? `${t("appVersion")} ${version}${build ? ` · ${build}` : ""}` : ""; el.title = el.textContent; }
  async function pollStatus() {
    try {
      const res = await apiFetch("/api/status");
      const data = await res.json();
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      statusReachable = true; renderAppVersion(data);
      sshMCP.setReady(data.acp_ssh_mcp === true);
      if (currentProject && (!streams.main || streams.main.source.readyState === 2)) startSSE(false);
      statusActiveRuns = data.live_runs ?? data.active_runs ?? 0;
      statusCleanupPending = data.cleanup_pending_runs || 0;
      window.BotsTeamProjectLive?.update(data, () => currentLang === "en"); conversationsUI?.loops?.load();
      renderConnectionStatus();
      updateSendStopButton();
      renderSidebarBots();
      recentRail?.refresh();
    } catch (e) { statusReachable = false; window.BotsTeamProjectLive?.update(null); sshMCP.setReady(false); renderConnectionStatus(); renderSidebarBots(); }
  }

  function renderConnectionStatus() {
    const state = !statusReachable ? "reconnecting" : currentProject ? streamState : "connected";
    const labels = { connecting: currentLang === "en" ? "Restoring conversation…" : "正在恢复对话…", reconnecting: currentLang === "en" ? "Reconnecting…" : "连接中断 · 正在重连…" };
    const label = document.getElementById("active-runs-label");
    if (label) label.textContent = labels[state] || (statusActiveRuns ? `${statusActiveRuns} ${t("runsRunning")}` : statusCleanupPending ? (currentLang === "en" ? `${statusCleanupPending} cleanup unconfirmed` : `${statusCleanupPending} 项清理待核验`) : t("ready"));
    const indicator = document.querySelector(".status-indicator");
    if (indicator) { indicator.dataset.connection = state; indicator.classList.toggle("is-busy", state === "connected" && statusActiveRuns > 0); }
  }

  // --- Permission Approvals (Single-use leases) ---

  async function pollPermissions() {
    if (!currentProject) return;
    const projectID = currentProject.id, sequence = ++permissionPollSequence;
    try {
      const res = await apiFetch(`/api/permissions?project_id=${encodeURIComponent(projectID)}`);
      const reqs = await res.json();
      if (res.ok && sequence === permissionPollSequence && projectID === currentProject?.id) renderPermissions(reqs);
    } catch (e) {}
  }

  function capabilityLabel(capability) {
    const labels={file_read:["读取文件","Read files"],file_write:["写入项目文件","Write project files"],shell:["运行终端命令","Run a shell command"],sudo:["SSH sudo 提权（root）","SSH sudo elevation (root)"],plugin_execute:["执行插件","Run a plugin"],network:["访问网络","Access network"],browser_read:["读取浏览器","Observe browser"],browser_control:["操作浏览器","Control browser"],computer_observe:["观察桌面","Observe desktop"],computer_control:["操作桌面","Control desktop"]};
    labels.mcp_execute=["连接 / 调用 MCP","Connect / call MCP"];
    labels.browser_observe=["观察浏览器","Observe browser"];
    return (labels[capability] || ["使用扩展能力","Use an extended capability"])[currentLang==="en"?1:0];
  }

  function renderPermissions(reqs = permissionSnapshot) {
    permissionSnapshot = Array.isArray(reqs) ? reqs : [];
    questionInbox?.render();
    const banner=document.getElementById("approval-banner"),inbox=document.getElementById("approval-inbox");
    const pending=permissionSnapshot.filter(req=>req.status==="pending" && req.project_id===currentProject?.id && lastLoadedTasks.some(task=>task.id===req.task_id && taskInCurrentView(task))),keep=new Set(pending.map(req=>req.id));
    for(const [id,ref]of approvalCards)if(!keep.has(id)){ref.card.remove();approvalCards.delete(id);}
    const capabilities=new Map(pending.filter(req=>req.task_id).map(req=>[req.task_id,capabilityLabel(req.capability)]));
    if([...capabilities].join("\n")!==[...pendingCapabilities].join("\n")){pendingCapabilities=capabilities;scheduleTimelineRender();}
    banner.classList.toggle("active",pending.length>0);
    // Remote projects execute as the SSH account on that host, not this computer's account.
    const tip=banner.querySelector(".approval-tip");
    if(tip)tip.textContent=window.BotsTeamWorkspace?.isRemote(currentProject)?(currentLang==="en"?"Runs as your SSH account on the remote host, not inside a sandbox.":"操作以远端主机上的 SSH 账号执行，不在沙箱中。"):t("approvalTip");
    for(const req of pending){
      let ref=approvalCards.get(req.id);
      if(!ref){
        const card=document.createElement("div"),desc=document.createElement("div"),title=document.createElement("strong"),resource=document.createElement("code"),attribution=document.createElement("small"),error=document.createElement("span"),actions=document.createElement("div");
        card.className="approval-card";card.dataset.requestId=req.id;desc.className="approval-desc";resource.className="approval-resource";attribution.className="approval-attribution";error.className="approval-error";error.setAttribute("role","status");actions.className="approval-action-btns";
        const buttons=(/^computer_(observe|control)$/.test(req.capability)?[true,"run","project",false]:[true,"project",false]).map(choice=>{const button=document.createElement("button");button.type="button";button.className=choice===false?"approval-btn-deny":"approval-btn-allow";button.addEventListener("click",()=>{
          if(req.project_id!==currentProject?.id || resolvingPermissions.has(req.id))return;
          if(choice==="project"&&!confirm(currentLang==="en"?`Allow ${capabilityLabel(req.capability)} for this project until revoked? Shell/plugins run as your OS account, not in a sandbox.`:`持续允许此项目${capabilityLabel(req.capability)}，直到撤销？终端/插件使用你的系统账号执行，并非沙箱。`))return;
          resolvePermission(req.id,choice!==false,typeof choice==="string"?choice:"once",req.project_id);
        });actions.appendChild(button);return button;});
        desc.append(title,resource,attribution,error);card.append(desc,actions);inbox.appendChild(card);ref={card,title,resource,attribution,error,buttons};approvalCards.set(req.id,ref);
      }
      const employee=employees.find(member=>member.id===req.employee_id),task=lastLoadedTasks.find(item=>item.id===req.task_id);
      window.BotsTeamPrompts.describeApproval(ref,req,{capability:capabilityLabel(req.capability),name:employee?employeeDisplayName(employee):req.employee_id,taskTitle:task?.title,root:window.BotsTeamWorkspace.root(currentProject)});
      [t("allowOnce"),...(ref.buttons.length===4?[currentLang==="en"?"Allow for this run":"仅本次运行允许"]:[]),t("allowProject"),t("deny")].forEach((label,index)=>{ref.buttons[index].textContent=label;ref.buttons[index].disabled=resolvingPermissions.has(req.id);});
      ref.card.setAttribute("aria-busy",String(resolvingPermissions.has(req.id)));
    }
  }

  async function resolvePermission(id, allow, scope = "once", projectID = currentProject?.id) {
    if(resolvingPermissions.has(id)||projectID!==currentProject?.id)return;
    resolvingPermissions.add(id);const ref=approvalCards.get(id);if(ref){ref.error.textContent="";for(const button of ref.buttons)button.disabled=true;ref.card.setAttribute("aria-busy","true");}
    try {
      const response=await apiFetch(`/api/permissions/${encodeURIComponent(id)}/resolve`,{method:"POST",body:{allow,scope}});
      if(!response.ok){const data=await response.json();throw new Error(data.error||`HTTP ${response.status}`);}
      if(projectID!==currentProject?.id)return;
      permissionPollSequence++;permissionSnapshot=permissionSnapshot.filter(req=>req.id!==id);ref?.card.remove();approvalCards.delete(id);renderPermissions();
      if(allow&&scope==="project")await permissionsManager?.refreshSaved();
      await pollPermissions();window.BotsTeamNotifications?.sync()?.poll(); // the handled L1 leaves the inbox now, not on the next 5 s round
    } catch(error){if(projectID===currentProject?.id&&ref)ref.error.textContent=error.message;}
    finally{resolvingPermissions.delete(id);if(projectID===currentProject?.id&&approvalCards.get(id)===ref){for(const button of ref.buttons)button.disabled=false;ref.card.setAttribute("aria-busy","false");}}
  }

  // --- Employees & Settings Modal ---

  async function loadEmployees() {
    const projectID=currentProject?.id||"",generation=loadEmployees.generation=(loadEmployees.generation||0)+1; // newest request wins
    const isCurrent = () => projectID === (currentProject?.id || "") && generation === loadEmployees.generation;
    if (rosterStatus === "error") { rosterStatus = "loading"; composerControls?.refresh(); }
    try {
      const res = await apiFetch(`/api/employees?project_id=${encodeURIComponent(projectID)}`);
      const data = res.ok ? await res.json() : null;
      if (!isCurrent()) return;
      if (Array.isArray(data)) { applyRoster(data); return; }
    } catch { /* handled like an invalid response below */ }
    if (isCurrent() && rosterStatus !== "ready") { rosterStatus = "error"; composerControls?.refresh(); }
  }

  function applyRoster(data) {
    employees = data; rosterStatus = "ready";
    renderTargetPicker(); renderSidebarBots(); updateWorkspaceUI();
    roleEditor().renderList();
    if (composerControls?.kind === "target") composerControls.close(false);
    if (document.getElementById("retry-task-modal")?.classList.contains("active")) renderRetryPicker();
    if (document.getElementById("workflows-modal")?.classList.contains("active")) workflowsManager?.render();
    loopsManager?.refreshTargets();
    filterAndRenderTimeline(); // names/avatars of cards rendered before the roster arrived
  }

  function renderTargetPicker() {
    const select = document.getElementById("dispatch-target-select");
    if (!select) return;
    const target = currentView.type === "bot" ? currentView.id : conversationTarget();
    window.BotsTeamTargets.picker(select, employees, target, teamEmployee(), employeeDisplayName, t, currentLang === "en", targetAvailable, dispatchAvailable("team"));
    select.title = t(currentView.type === "bot" ? "directModeHint" : "teamModeHint");
    composerControls?.refresh();

  }

  // The role editor (Settings → Models & roles) lives in roles.js; the roster stays here.
  function roleEditor() {
    if (!roles) roles = new window.BotsTeamRoles({
      api: apiFetch, language: () => currentLang, translate: t,
      employees: () => employees, setEmployees: applyRoster, reloadEmployees: loadEmployees,
      botFast: () => botFastManager,
      providers: () => configuredProviders, models: () => availableModels, leader: getLeaderEmployee,
      employeeName: employeeDisplayName, roleName: roleLabel, avatar: mountBotAvatar,
      resolveModel, formatTokens, onModelsChanged: () => composerControls?.refresh()
    });
    return roles;
  }

  async function loadAvailableModels() {
    try {
      const res = await apiFetch("/api/models");
      const data = await res.json();
      if (res.ok) availableModels = data.models || [];
      roleEditor().refreshModels();
    } catch (e) { /* Manual model IDs remain usable when enumeration is unavailable. */ }
  }

  function modelForEmployee(employee) { return employee ? resolveModel(employee.provider_id, employee.model_id) : undefined; }
  function resolveModel(provider, id) {
    const stored=configuredProviders.find(item=>item.id===provider)?.models?.find(model=>model.id===id),listed=availableModels.find(model=>model.id===id&&model.provider===provider);
    if (!stored && !listed) return undefined;
    const merged={...listed,...stored};
    if (stored && (Object.prototype.hasOwnProperty.call(stored,"reasoning") || stored.thinkingLevelMap)) delete merged.supportedThinkingLevels;
    return merged;
  }
  async function openProjectFromPicker(project, target) {
    const index = projects.findIndex(item => item.id === project.id);
    if (index === -1) projects.unshift(project); else projects[index] = project;
    sidebarSearchQuery = "";
    document.getElementById("sidebar-search-input").value = ""; document.getElementById("sidebar-search-chats").hidden = true;
    renderSidebarProjects();
    if (target?.type === "bot") {
      if (currentView.type !== "bot" || currentView.id !== target.id) return false;
      return await changeBotWorkspace(project.id);
    }
    return switchProject(project.id);
  }

  function getSettings() {
    if (!settingsManager) {
      settingsManager = new window.BotsTeamSettings({
        api: apiFetch, language: () => currentLang, project:()=>currentProject, employees:()=>employees, employeeName: employeeDisplayName,
        roleBusy: () => roleEditor().saving,
        notice: showNotice,
        onRemoteProjectOpen: async (project, target) => {
          if (roleEditor().saving || settingsManager?.busy || permissionsManager?.busy || !roleEditor().canDiscard() || !settingsManager.canDiscard()) return false;
          const opened = await openProjectFromPicker(project, target);
          if (opened !== false) hideModal("bot-config-modal", true);
          return opened;
        },
        onRemoteReady: status => { if (window.BotsTeamWorkspace?.isRemote(currentProject)) { loadFiles(); refreshRemoteTimeline(status); } },
        onProviders: providers => {
          const reload = settingsManager.sequence !== startupProviderLoad;
          configuredProviders = providers; roleEditor().renderProviders(); roleEditor().refreshModels();
          if (reload) loadAvailableModels();
          renderSidebarBots(); composerControls?.refresh(); if (reload) loadEmployees(); updateSendStopButton();
        },
        onLanguage: setLanguage,
        onPermissions: () => permissionsManager?.load(),
        onPermissionDefaults: () => permissionsManager?.refreshSaved(),
        onMCP:()=>mcpManager?.load(),
        onPlugins: loadPluginsList,
        // The memory sub-view may have been left selected under another project.
        onSkills: () => { if (skillsView === "memory") loadKnowledgeList(); }
      });
      settingsManager.init();
    }
    return settingsManager;
  }

  async function loadProviders() { return getSettings().load(); }

  function openBotSettings(targetTab = "providers", botID = "") {
    if (roleEditor().saving || settingsManager?.busy) return;
    if (document.getElementById("bot-config-modal").classList.contains("active") && !roleEditor().canDiscard()) return;
    roleEditor().open(botID);
    if (!getSettings().selectTab(targetTab)) return;
    loadProviders();
    showModal("bot-config-modal");
  }

  // --- Task Dispatching (Unified Send / Stop Button) ---

  function mainContextUI() {
    if (!mainContext && window.BotsTeamContext) mainContext = new window.BotsTeamContext.Context({
      api: apiFetch, language: () => currentLang, notice: showNotice, onDraft: saveComposerDraft, onBusy: updateSendStopButton,
      onContextChange: () => composerControls?.refreshSwitchChoice(),
      state: () => {
        const employee = composerControls?.employee() || dispatchEmployee();
        const chat = currentView.type === "project" ? conversationsUI?.current() : null, model = employee && modelForEmployee(employee);
        const switchReady = !!model && !currentProject?.root_missing && !retryBusy && !activeTaskIDs.size && !historyMutationBusy() && (!timelineLoad || timelineLoad.status === "ready") &&
          (currentView.type === "bot" || (chat?.id === currentConversationId && chat?.project_id === currentProject?.id && !chat?.archived && !chat?.loop_id && !conversationsUI?.busy));
        return { scope: draftKey(), project: currentProject?.id || "", enabled: !!currentProject && !isLoopConversation(), tasks: lastLoadedTasks.filter(task => task.project_id === currentProject?.id && taskInCurrentView(task)), employee, model, switchReady, navigation: chatNavigation, modelRevision: chat?.model_revision, blocked: dispatchBusy || workspaceAttachBusy || isLoopConversation() };
      }
    });
    return mainContext;
  }

  let sendModeMenu;
  function updateSendStopButton() {
    mainContextUI()?.refresh(); chatAttachments?.refresh(); reviewComments?.refresh();
    const el = id => document.getElementById(id), btn = el("btn-send-stop"), icon = el("action-btn-icon"), label = el("action-btn-label");
    if (!btn || !icon || !label) return; const setIcon = (name, size) => { if (icon._mounted === `${name}:${size}` && icon.firstChild) return; mountIcon(icon, name, size); icon._mounted = `${name}:${size}`; };
    const T = (zh,en) => currentLang === "en" ? en : zh, loop = isLoopConversation(), running = activeTaskIDs.size > 0 && !loop;
    const single = isSingleBotChat(), root = running && currentSteerRoot(), teamBusy = running && !single;
    const handover = teamBusy && !!pendingTeamHandover(), acp = !!root?.steer_after_turn && !handover;
    const keepDraft = acp && !sameACPQueueTarget(root);
    const steerLabel = root?.mode === "leader" && root.phase === "waiting_children" ? T("补充当前团队任务", "Guide this team turn") : T("Steer · 引导当前任务", "Steer current task");
    const cleanup = running && lastLoadedTasks.some(task => taskInCurrentView(task) && cleanupPendingTask(task));
    const select = el("send-mode"), wrap = el("send-mode-wrap"), input = el("chat-input-text"), hint = el("dispatcher-hint-text");
    const hasInput = !!(input.value.trim() || chatAttachments?.has() || reviewComments?.has()), showStop = running && !hasInput;
    const scope = root ? JSON.stringify([draftKey(),chatNavigation,root.id,acp,handover]) : "";
    if (select.dataset.scope !== scope) { select.dataset.scope=scope; select.value=acp ? "next" : "steer"; }
    wrap.hidden = !root || cleanup || !hasInput;
    select.disabled = wrap.hidden || dispatchBusy || workspaceAttachBusy || historyMutationBusy() || mainContext?.isBusy();
    select.setAttribute("aria-label",wrap.title=T("运行中发送方式", "Send mode while running"));
    el("send-mode-steer").textContent = acp ? T("Steer · ACP 不支持中途引导","Steer · unavailable for ACP") : handover ? T("交给团队（需确认）","Hand over to Team (confirm)") : steerLabel;
    el("send-mode-next").textContent = T("下一轮","Next round");
    sendModeMenu?.sync(scope, acp);
    const next = running && (acp || select.value === "next"), guiding = running && !next && !handover;
    const teamACP = guiding && teamBusy && lastLoadedTasks.some(task => taskInCurrentView(task) && task.parent_id && task.steer_after_turn && ["pending","running"].includes(task.status));
    btn.setAttribute("aria-busy", String(dispatchBusy));
    if (currentProject) input.placeholder = next ? T("本轮完成后发送…","Send after this turn…") : handover ? T("交给团队协作…","Message for Team…") : teamBusy ? T("补充说明…","Add a note…") : t(single ? "directPlaceholder" : "inputPlaceholder");
    const sshHint = !running && sshMCP.hint(dispatchEmployee(),currentLang === "en",dispatchTarget() === "team");
    hint.hidden = !(loop || cleanup || keepDraft || sshHint);
    hint.textContent = loop ? T("在 Loop 计划中管理或停止此计划","Manage or stop this plan in Loop plans") : cleanup ? T("清理待核验 · 检查 SSH","Cleanup unconfirmed · check SSH") : next ? T("Enter 排队到下一轮","Enter to queue the next turn") : handover ? T("Enter 交给团队","Enter to hand over to Team") : teamACP ? T("Enter 补充给团队 · 不打断 ACP","Enter to guide the team · running ACP is not interrupted") : guiding ? T("Enter 补充","Enter to guide") : sshHint || T("Enter 发送","Enter to send");
    if (showStop) {
      btn.className = "grok-action-btn btn-stop";
      btn.disabled = !currentProject || dispatchBusy || workspaceAttachBusy;
      setIcon("square", 14);
      btn.dataset.action = "stop";
      label.textContent = teamBusy ? T("停止整轮", "Stop turn") : t("stop");
      btn.title = teamBusy ? T("停止此对话的整轮任务，包括全部子 Bot；保留草稿", "Stop this conversation, including all child Bots; keep the draft") : T("停止此会话（含排队中的追问）", "Stop this chat, including queued follow-ups");
      return;
    }
    btn.className = "grok-action-btn btn-send";
    btn.disabled = loop || keepDraft || !currentProject || !hasInput || dispatchBusy || workspaceAttachBusy || historyMutationBusy() || !!mainContext?.isBusy() || (running && (!root || cleanup)) || ((!running || next) && !dispatchAvailable());
    setIcon(next ? "queueNext" : running ? "steer" : "arrow-up", 19);
    btn.dataset.action = next ? "next" : running ? "steer" : "send";
    label.textContent = loop ? T("Loop 专属会话","Loop conversation") : next ? T("排队到下一轮","Queue for next turn") : handover ? T("交给团队","Hand over to Team") : guiding ? steerLabel : t("send");
    if (keepDraft && !cleanup) {
      label.textContent = T("保留草稿", "Keep draft");
      input.placeholder = hint.textContent = T("选中正在运行的团队或 Bot 后再发送", "Select the running team or Bot to send");
    }
    btn.title = keepDraft ? hint.textContent : acp ? T("ACP 不支持中途引导；本轮结束后发送","ACP cannot steer mid-turn; send after this turn") : label.textContent;
  }

  async function handleSendOrStop() {
    if (dispatchBusy || workspaceAttachBusy || isLoopConversation()) return;
    const hasInput = !!(document.getElementById("chat-input-text").value.trim() || chatAttachments?.has() || reviewComments?.has());
    if (activeTaskIDs.size > 0 && !hasInput) return stopCurrentTasks();
    if (historyMutationBusy() || mainContext?.isBusy()) return;
    if (!activeTaskIDs.size) return submitCurrentTask();
    const root=currentSteerRoot();
    if (!root || lastLoadedTasks.some(task => taskInCurrentView(task) && cleanupPendingTask(task))) return;
    if (root.steer_after_turn && !pendingTeamHandover()) return queueACPFollowup(root);
    if (document.getElementById("send-mode").value === "next") return submitCurrentTask(true);
    return submitSteer();
  }

  function sameACPQueueTarget(root) {
    return root.assigned_employee_id === dispatchEmployee()?.id && (root.mode === "leader") === (dispatchTarget() === "team");
  }
  function queueACPFollowup(root) {
    if (sameACPQueueTarget(root)) return submitCurrentTask(true);
    showNotice(currentLang === "en" ? "Select the running team or Bot to queue a follow-up. Draft kept." : "请选中正在运行的团队或 Bot 后再排队发送，草稿已保留。", true);
  }

  function currentSteerRoot() {
    if (!currentProject || isLoopConversation()) return null;
    const roots=lastLoadedTasks.filter(task => task.project_id === currentProject.id && taskInCurrentView(task) && !task.parent_id && !task.loop_id && ["pending","running"].includes(task.status))
      .sort((a,b) => (Date.parse(a.created_at)||0)-(Date.parse(b.created_at)||0) || String(a.id).localeCompare(String(b.id)));
    return roots.find(task => task.phase === "waiting_children" || task.status === "running") || roots[0] || null;
  }

  // Switching a running single-Bot conversation to Team must not steer that
  // frozen direct Run: it was started without delegation tools. The next
  // message is handed to a fresh Leader-mode root instead.
  function pendingTeamHandover() {
    if (currentView.type !== "project" || !currentProject || !currentConversationId || isLoopConversation()) return null;
    if (conversationTarget() !== "team" || !dispatchAvailable("team")) return null;
    const roots = lastLoadedTasks.filter(task => task.project_id === currentProject.id && taskInCurrentView(task) && !task.parent_id && ["pending","running"].includes(task.status));
    return roots.length && roots.every(task => task.mode === "direct" && !task.loop_id && !cleanupPendingTask(task)) ? roots : null;
  }

  async function handoverToTeam() {
    const input = document.getElementById("chat-input-text");
    if (!pendingTeamHandover() || !input.value.trim() || dispatchBusy || workspaceAttachBusy || historyMutationBusy() || mainContext?.isBusy()) return;
    if (!confirm(currentLang === "en" ? "Switch to team collaboration? This stops the current single-Bot run but keeps the conversation and workspace changes. The coordinator will handle this message and can bring in other members." : "交给团队协作？当前单聊会停止，对话和已改文件会保留。协调员将接手这条消息，需要时请其他成员参与。")) return;
    const projectID = currentProject.id, conversationID = currentConversationId, scope = draftKey(), navigation = chatNavigation;
    const current = () => projectID === currentProject?.id && scope === draftKey() && navigation === chatNavigation;
    dispatchBusy = true; updateSendStopButton();
    try {
      const response = await apiFetch("/api/team/stop", { method: "POST", body: { project_id: projectID, conversation_id: conversationID } });
      const data = await response.json().catch(() => ({}));
      if (!response.ok) throw new Error(data.error || `HTTP ${response.status}`);
    } catch (error) { if (current()) showNotice(t("stopError") + error.message, true); return; }
    finally { dispatchBusy = false; updateSendStopButton(); }
    if (!current()) return;
    await loadTasks(true);
    if (!current()) return;
    if (activeTaskIDs.size) { showNotice(currentLang === "en" ? "The single-Bot run is still stopping; your draft is kept. Send again shortly." : "直聊运行仍在停止中，草稿已保留，请稍后再发送。", true); return; }
    await submitCurrentTask();
  }

  async function submitSteer() {
    const input=document.getElementById("chat-input-text"), draft=input.value, reviewSnap=reviewComments?.capture(), message=reviewSnap?reviewComments.formatForPrompt(draft,reviewSnap):draft.trim();
    if ((!message && !chatAttachments?.has()) || !currentProject || dispatchBusy || workspaceAttachBusy || historyMutationBusy() || mainContext?.isBusy() || isLoopConversation() || chatAttachments?.allowSend(message, true) === false) return;
    const projectID=currentProject.id, scope=draftKey(), navigation=chatNavigation;
    if (/^\/(?:[a-z0-9-]+(?:\s|$)|$)/i.test(message)) {
      const handled = await mainContextUI()?.submit(message);
      if (handled !== null && handled !== undefined) return;
      if (projectID !== currentProject?.id || scope !== draftKey() || navigation !== chatNavigation || dispatchBusy || workspaceAttachBusy || historyMutationBusy() || mainContext?.isBusy() || isLoopConversation()) return;
    }
    if (pendingTeamHandover()) return handoverToTeam();
    const root=currentSteerRoot();
    if (root?.steer_after_turn) return queueACPFollowup(root);
    composerDrafts.set(scope,draft);
    if(!root){showNotice(currentLang === "en" ? "No unfinished root task in this conversation; draft kept." : "当前会话没有未结束的根任务；草稿已保留。",true);return;}
    dispatchBusy=true;updateSendStopButton();
    try {
      const response=await apiFetch(`/api/tasks/${encodeURIComponent(root.id)}/steer`,{method:"POST",body:{message,expected_run_id:root.run_id||""}});
      const data=await response.json();
      if(!response.ok)throw new Error(data.error||`HTTP ${response.status}`);
      if(!data || typeof data.id!=="string" || !data.id || data.status!=="queued")throw new Error("Invalid steer receipt");
      reviewComments?.sent(reviewSnap);
      if(projectID===currentProject?.id && scope===draftKey() && navigation===chatNavigation) {
        if(input.value===draft){input.value="";window.BotsTeamChatState?.resizeInput(input);}
        if(composerDrafts.get(scope)===draft)composerDrafts.delete(scope);
        composerHistory?.record(scope,draft);
      }
    } catch(error) {if(projectID===currentProject?.id && scope===draftKey() && navigation===chatNavigation)showNotice(t("sendError")+error.message,true);}
    finally {dispatchBusy=false;updateSendStopButton();}
  }

  async function stopCurrentTasks() {
    if (!currentProject || dispatchBusy || isLoopConversation()) return;
    const projectID = currentProject.id, scope = draftKey(), employeeID = currentView.type === "bot" ? currentView.id : conversationTarget(), conversationID = currentView.type === "project" ? currentConversationId || "" : "";
    const single = isSingleBotChat() && !(conversationID && lastLoadedTasks.some(task => task.conversation_id === conversationID && !task.parent_id && (task.mode !== "direct" || task.loop_id))); // Team/Loop history: backend rejects Direct stop (Android uses the same rule)
    dispatchBusy = true; updateSendStopButton();
    try {
      const response = await apiFetch(single ? "/api/direct/stop" : "/api/team/stop", { method: "POST", body: {project_id:projectID,conversation_id:conversationID || undefined,...(single ? {assigned_employee_id:employeeID} : {})} });
      const data = await response.json();
      if (!response.ok) {
        if (single && data.task_ids?.length) { if (scope === draftKey()) showNotice((currentLang === "en" ? "Stop requested; cleanup is incomplete: " : "已请求停止，但清理尚未完成：") + (data.error || `HTTP ${response.status}`), true); return; }
        throw new Error(data.error || `HTTP ${response.status}`);
      }
    } catch (error) { if (scope === draftKey()) showNotice(t("stopError") + error.message, true); }
    finally {
      dispatchBusy = false;
      updateSendStopButton();
      pollStatus();
      if (projectID === currentProject?.id) loadTasks(true);
    }
  }

  async function submitCurrentTask(queueNext = false) {
    const input = document.getElementById("chat-input-text");
    const draft = input.value, reviewSnap = reviewComments?.capture();
    const desc = reviewSnap ? reviewComments.formatForPrompt(draft, reviewSnap) : (draft.trim() || (chatAttachments?.has() ? (currentLang === "en" ? "Please review the attached files." : "请查看附件。") : ""));
    if (!desc || !currentProject || dispatchBusy || workspaceAttachBusy || historyMutationBusy() || isLoopConversation() || chatAttachments?.allowSend(desc, !queueNext && activeTaskIDs.size > 0) === false || window.BotsTeamModelGate?.blocks()) return;
    if (queueNext && currentView.type === "project" && !currentConversationId) { showNotice(currentLang === "en" ? "Waiting for the active conversation; draft kept." : "正在等待当前会话就绪，草稿已保留。",true); return; }
    if (!dispatchAvailable()) return;
    const project = currentProject, target = currentView.type === "bot" ? currentView.id : conversationTarget();
    const draftID = draftKey(project.id), navigation = chatNavigation;
    composerDrafts.set(draftID, draft);
    const success = /^\/(?:[a-z0-9-]+(?:\s|$)|$)/i.test(desc) ? await mainContextUI()?.submit(desc) : null;
    if (success !== null && success !== undefined) { // null: a /skill-name message is sent normally
      if (success) {
        if (draftID === draftKey() && input.value === draft) { input.value = ""; window.BotsTeamChatState?.resizeInput(input); }
        if (composerDrafts.get(draftID) === draft) composerDrafts.delete(draftID);
      }
      updateSendStopButton();
      return;
    }
    if (!queueNext && !isSingleBotChat() && activeTaskIDs.size > 0) { showNotice(currentLang === "en" ? "This conversation is still working. Choose Queue for next turn; draft kept." : "当前对话仍在执行；可选择排队到下一轮，草稿已保留。", true); return; }
    const replying = dispatchEmployee(target);
    if (mainContext?.isBusy() || navigation !== chatNavigation || !dispatchAvailable(target) || target !== dispatchTarget()) return;
    const botSubmission = currentView.type === "bot", conversationID = botSubmission ? "" : currentConversationId;
    let sendReceipt; dispatchBusy = true; updateSendStopButton();
    try {
      const stillCurrent = () => navigation === chatNavigation && draftID === draftKey() && !historyMutationBusy() && !isLoopConversation() &&
        target === dispatchTarget() && replying?.id === dispatchEmployee(target)?.id && dispatchAvailable(target);
      const attachmentSnapshot = chatAttachments?.hasLocalDrafts?.() ? await chatAttachments.prepareForSend(stillCurrent) : chatAttachments?.capture();
      if (attachmentSnapshot === null || !stillCurrent()) return;
      sendReceipt = conversationUI?.sending(document.getElementById("chat-timeline"), currentLang === "en", {text:desc,name:replying?employeeDisplayName(replying):target,avatar:node=>mountBotAvatar(node,replying,24)});
      pendingSendReceipt = {node:sendReceipt,scope:draftID,navigation}; setupTimelineScroll().resume();
      const response = await apiFetch("/api/tasks", {
        method: "POST", body: {
          project_id: project.id, attachment_ids: attachmentSnapshot?.ids || [],
          assigned_employee_id: replying.id,
          channel: botSubmission ? "direct" : "project", conversation_id: conversationID || undefined, title: desc.slice(0, 60), description: desc, mode: target === "team" ? "leader" : "direct"
        }
      });
      if (!response.ok) {
        const error = await response.json();
        throw new Error(error.error || `HTTP ${response.status}`);
      }
      const created = typeof response.json === "function" ? await response.json() : null;
      if (queueNext && (!created?.id || created.project_id !== project.id || (conversationID && created.conversation_id !== conversationID) || created.assigned_employee_id !== replying.id)) throw new Error(currentLang === "en" ? "Next-turn receipt not confirmed; check the conversation before retrying." : "未确认下一轮回执，请先查看会话再决定是否重发。");
      pendingSendReceipt = null; sendReceipt?.remove?.(); if (created?.id) { chatAttachments?.sent(attachmentSnapshot); reviewComments?.sent(reviewSnap); }
      composerHistory?.record(created?.conversation_id && !botSubmission ? draftKey(project.id, {type:"project"}, created.conversation_id) : draftID, draft);
      if (created?.conversation_id && project.id === currentProject?.id && !botSubmission && navigation === chatNavigation) conversationsUI?.load(created.conversation_id === conversationID ? "" : created.conversation_id, {adoptDraft:!conversationID,preserveFollow:!conversationID});
      if (created?.id && created.project_id === currentProject?.id && !lastLoadedTasks.some(task=>task.id===created.id)) { lastLoadedTasks.push(created); filterAndRenderTimeline(); }
      if (project.id === currentProject?.id && navigation === chatNavigation && draftID === draftKey() && input.value === draft) { input.value = ""; window.BotsTeamChatState?.resizeInput(input); }
      if ((!queueNext || navigation === chatNavigation) && composerDrafts.get(draftID) === draft) composerDrafts.delete(draftID);
      if (queueNext && navigation === chatNavigation && draftID === draftKey()) showNotice(currentLang === "en" ? "Submitted as the next turn." : "已提交为下一轮。");
      if (project.id === currentProject?.id) loadTasks(true);
      const worked = projects.findIndex(item => item.id === (created?.project_id || project.id)); if (worked > 0) { projects.unshift(...projects.splice(worked, 1)); renderSidebarProjects(); } pollStatus(); // latest work leads the sidebar, like the server order
    } catch (error) {
      if (project.id === currentProject?.id && draftID === draftKey() && (!queueNext || navigation === chatNavigation)) {
        showNotice(t("sendError") + error.message, true);
        if (window.BotsTeamWorkspace?.isRemote(project)) sshRecover()?.sendError(error.message, document.getElementById("workspace-notice-text"));
      }
    }
    finally { pendingSendReceipt = null; sendReceipt?.remove?.(); dispatchBusy = false; updateSendStopButton(); }
  }

  // --- Timeline & Context Compaction ---

  function formatTokens(n) {
    if (n == null) return "0";
    if (n >= 1000000) return (n / 1000000).toFixed(1) + "M";
    if (n >= 1000) return (n / 1000).toFixed(1) + "k";
    return String(n);
  }

  function updateContextUI(taskId, stats) {
    const refs = taskCards[taskId];
    if (!stats) return;
    mainContextUI()?.ingest(taskId, stats);
    const usage = stats.contextUsage;
    const tokens = usage?.tokens ?? null;
    const windowSize = usage?.contextWindow || null;
    const pct = usage?.percent ?? (windowSize && tokens !== null ? tokens / windowSize * 100 : null);
    const clampedPct = pct === null ? null : Math.min(100, Math.max(0, Math.round(pct)));

    if (refs) {
      refs.ctxLabel.textContent = tokens === null ? t("usageUnavailable") : `${t("contextLabel")} ${formatTokens(tokens)} / ${windowSize ? formatTokens(windowSize) : t("unknownWindow")}`;
      refs.ctxBar.style.background = `conic-gradient(currentColor ${(clampedPct ?? 0) * 3.6}deg, var(--border-subtle) 0)`;
      refs.ctxBar.title = refs.ctxLabel.textContent;
      refs.ctxBar.setAttribute("aria-label", refs.ctxLabel.textContent);
      if (clampedPct === null) refs.ctxBar.removeAttribute("aria-valuenow"); else refs.ctxBar.setAttribute("aria-valuenow", String(clampedPct));
      refs.ctxPct.textContent = clampedPct === null ? "—" : `${clampedPct}%`;

      refs.ctxBar.classList.remove("warning", "danger");
      if (clampedPct >= 80) {
        refs.ctxBar.classList.add("danger");
      } else if (clampedPct >= 60) {
        refs.ctxBar.classList.add("warning");
      }
    }
    if (refs) { refs.lastStats = stats; refs.ctxBox.hidden = !refs.parentID || refs.status === "cancelled"; }
  }

  async function triggerCompact(taskId, btn, feed) {
    if (!taskId) return;
    try {
      btn.disabled = true;
      btn.textContent = t("compacting");
      const res = await apiFetch(`/api/tasks/${encodeURIComponent(taskId)}/compact`, {
        method: "POST",
        body: { instructions: "Compact context window due to user request" }
      });
      if (res.ok) {
        const data = await res.json();
        btn.textContent = t("compacted");
        feed.textContent = `[${formatTokens(data.tokensBefore)} → ~${formatTokens(data.estimatedTokensAfter)}]`;
        setTimeout(() => {
          btn.disabled = false;
          btn.textContent = t("compactBtn");
        }, 3000);
      } else {
        btn.textContent = t("compactFail");
        btn.disabled = false;
      }
    } catch (e) {
      btn.textContent = t("compactFail");
      btn.disabled = false;
    }
  }

  function cancelTaskRead() { taskSnapshot.reset(); }
  function loadTasks(afterChange = false) {
    if (!currentProject) return;
    const projectID = currentProject.id;
    return taskSnapshot.load((signal, current) => readTaskSnapshot(projectID, signal, current), afterChange === true);
  }
  async function readTaskSnapshot(projectID, signal, current) {
    try {
      const res = await apiFetch(`/api/tasks?project_id=${encodeURIComponent(projectID)}`, {signal});
      const tasks = await res.json();
      if (!current() || projectID !== currentProject?.id) return;
      if (!res.ok || !Array.isArray(tasks)) throw new Error("Task snapshot unavailable");
      taskLoadFailureProject = "";
      lastLoadedTasks = tasks;
      if (timelineLoad?.projectID === projectID) { timelineLoad.tasks = true; timelineLoad.taskError = false; timelineLoad.finish(); }
      if (!timelineLoad || timelineLoad.conversations) conversationsUI?.observe(new Set(tasks.filter(task => task.channel !== "direct").map(task => task.conversation_id)));
      if (currentView.type === "project") syncTargetPickerWithView();
      filterAndRenderTimeline(tasks);
      renderConversationRail();
    } catch {
      if (current() && projectID === currentProject?.id && timelineLoad && !timelineLoad.tasks) {
        timelineLoad.taskError = true; timelineLoad.finish(); filterAndRenderTimeline();
      }
      if (current() && projectID === currentProject?.id && taskLoadFailureProject !== projectID) {
        taskLoadFailureProject = projectID;
        showNotice(currentLang === "en" ? "Could not refresh tasks. The previous snapshot was kept." : "任务状态刷新失败，已保留上一份记录。", true);
      }
    }
  }

  function filterAndRenderTimeline(tasks = lastLoadedTasks) {
    const filtered = tasks.filter(taskInCurrentView);
    activeTaskIDs = new Set(filtered.filter(task => ["pending", "running"].includes(task.status)).map(task => task.id));
    renderTimeline(filtered);
    renderTodoDock(filtered);
    renderPermissions(); // also renders the question inbox
  }

  function renderTodoDock(filtered) {
    if (!todoDock || !window.BotsTeamTodos) return;
    const lists = new Map(filtered.filter(task => taskStreams[task.id]?.todos).map(task => [task.id, taskStreams[task.id].todos]));
    todoDock.render(window.BotsTeamTodos.select(filtered, lists));
  }

  function taskInCurrentView(task) {
    return currentView.type === "bot" ? task.channel === "direct" && task.assigned_employee_id === currentView.id : task.channel !== "direct" && (task.conversation_id || "") === currentConversationId;
  }
  function scheduleTaskRefresh() {
    if(!currentProject || taskRefreshTimer)return;
    const projectID=currentProject.id;
    taskRefreshTimer=setTimeout(()=>{taskRefreshTimer=null;if(projectID===currentProject?.id)loadTasks(true);},25);
  }

  function scheduleTimelineRender() {
    if(typeof window!=="undefined" && typeof window.requestAnimationFrame==="function"){
      if(timelineRenderPending)return;timelineRenderPending=true;
      window.requestAnimationFrame(()=>{timelineRenderPending=false;filterAndRenderTimeline();});
    }else filterAndRenderTimeline();
  }

  function renderActivity(ref) {
    activityProjection?.render(ref.detailsBody,ref.taskId,ref.runID,{...markdownOptions(),english:currentLang==="en",status:cleanupPendingTask(ref.currentTask)?"interrupted":ref.status});
    if (ref.delivery && ref.currentTask) deliveryUI?.show(ref.delivery, ref.currentTask, ref.latest);
  }

  function scheduleWorkspaceRefresh() {
    if (!currentProject || workspaceRefreshTimer) return;
    const projectID = currentProject.id;
    workspaceRefreshTimer = setTimeout(async () => {
      workspaceRefreshTimer = null;
      if (projectID !== currentProject?.id) return;
      await loadFiles();
      // File metadata is not Browser navigation authority. Background tasks and
      // replay must not reload another conversation's page or discard its forms.
    }, 150);
  }

  function markdownOptions() {
    const projectID=currentProject?.id,scope=draftKey(),remote=window.BotsTeamWorkspace.isRemote(currentProject),available=remote||window.BotsTeamWorkspace.has(currentProject);
    const current=()=>projectID===currentProject?.id&&scope===draftKey();
    return {root:window.BotsTeamWorkspace.root(currentProject)||"",artifactMode:window.BotsTeamMessages?.artifactMode?.(currentProject),sshAuthority:remote?currentProject.workspace.authority_id:"",files:workbench?.filesLoaded?workbench.files:null,english:currentLang==="en",version:`${projectID}:${scope}:${fileRenderVersion}`,open:path=>{if(current())workbench?.openArtifact(path);},openWrittenFile:available?path=>{if(current())openFile(path);}:null,download:available?(path,source)=>{if(current())return downloadRemote(path,false,false,source);}:null,openUrl:url=>{if(current())workbench?.navigate(url);},revealBrowser:workbench?.nativeBrowser?()=>{if(current())workbench.revealBrowser();}:null};
  }
  function renderSpeechInto(target,blocks) {
    if(window.BotsTeamMessageProjection?.renderSpeech)window.BotsTeamMessageProjection.renderSpeech(target,blocks,markdownOptions());
    else target.textContent=blocks.map(block=>block.text).join("\n\n");
  }
  const foldReply=(ref,node,suffix="")=>window.BotsTeamReplyFold?.apply(node,{key:ref.taskId+suffix,settled:["completed","failed","cancelled","interrupted"].includes(ref.status),english:currentLang==="en"}); function renderMessageBody(ref, text) {
    if(!ref.speech||ref.control?.blocked_by){renderMarkdownInto(ref,"renderedMessage",ref.sumTextNode,text);foldReply(ref,ref.sumTextNode);return;}
    let blocks=ref.speech;
    if(ref.status==="cancelled")blocks=[{id:`${ref.taskId}:unverified`,start:0,text:t("stoppedUnverified")},...blocks.map(block=>({...block,text:block.text.replace(/^\[WIP[^\n]*\]\s*\n?/,"")}))];
    renderSpeechInto(ref.sumTextNode,blocks);foldReply(ref,ref.sumTextNode);
  }
  function renderMarkdownInto(ref, stampKey, target, text) {
    const stamp=`${currentLang}:${currentProject?.id}:${fileRenderVersion}:${text}`;
    if(ref[stampKey]===stamp&&!target._speechActive)return;ref[stampKey]=stamp;
    target._speechActive=false;
    if (typeof window !== "undefined" && window.BotsTeamMessages) {
      window.BotsTeamMessages.render(target, text, markdownOptions());
    } else target.textContent = text;
  }

  function createUserMessage(task, animate = true) {
    const message = document.createElement("div"), author = document.createElement("span"), body = document.createElement("div");
    message.className = "chat-user-message"; message.dataset.taskId = task.id;
    author.className = "chat-user-author"; author.textContent = t("you");
    body.className = "chat-user-bubble";
    const raw = task.description || task.title;
    body.textContent = raw.includes("\n\nUser continued:\n") ? raw.split("\n\nUser continued:\n").slice(1).join("\n\nUser continued:\n") : raw;
    message.append(author, body); window.BotsTeamAttachments?.renderMessage(message, task, currentLang === "en"); if(animate)window.BotsTeamMotion?.enter(message, "user"); return message;
  }

  function stoppedText(ref, text) {
    if (ref.control?.blocked_by) return t("blockedUpstream");
    if (ref.status !== "cancelled") return text || "";
    const partial = String(text || "").replace(/^\[WIP[^\n]*\]\s*\n?/, "");
    return t("stoppedUnverified") + (partial ? `\n\n${partial}` : "");
  }

  function focusTask(taskID) {
    if (workbench) {
      workbench.inspectMember(taskID);
      const ref = taskCards[taskID];
      if (ref?.card) {
        ref.card.classList.add("is-located");
        clearTimeout(ref.locateTimer);
        ref.locateTimer = setTimeout(() => ref.card.classList.remove("is-located"), 1400);
      }
      return;
    }
    const ref = taskCards[taskID]; if (!ref) return;
    if (ref.details.hidden) ref.detailsHeader.click ? ref.detailsHeader.click() : (ref.details.hidden=false, renderActivity(ref));
    timelineUserIntent();
    ref.card.scrollIntoView?.({block:"center",behavior:"smooth"}); ref.card.focus?.();
    ref.card.classList.add("is-located"); clearTimeout(ref.locateTimer); ref.locateTimer=setTimeout(()=>ref.card.classList.remove("is-located"),1400);
  }

  function updateTaskActions(ref) {
    if (!ref.actions) return;
    const live = ["running","pending"].includes(ref.status), recover = ref.latest && ref.latestRoot && !cleanupPendingTask(ref.currentTask) && !ref.currentTask?.loop_id && !isLoopConversation() && !ref.control?.replacement_task_id && (["failed","interrupted"].includes(ref.status) || (ref.status === "cancelled" && ref.control?.user_interrupted));
    ref.interruptBtn.hidden = !ref.latest || !live || isLoopConversation();
    ref.interruptBtn.disabled = interruptingTasks.has(ref.taskId) || !!ref.control?.user_interrupted;
    const stopLabel = ref.interruptBtn.disabled ? t("interrupting") : t("interruptTask");
    if (ref.interruptLabel) ref.interruptLabel.textContent = stopLabel;
    ref.interruptBtn.title = stopLabel;
    ref.interruptBtn.setAttribute("aria-label", stopLabel);
    ref.interruptBtn.setAttribute("aria-busy", String(interruptingTasks.has(ref.taskId)));
    ref.continueBtn.hidden = ref.adjustBtn.hidden = !recover;
    ref.continueBtn.disabled = !retryTargetAvailable(ref.currentTask, employees.find(e => e.id === ref.empId));
    ref.continueBtn.textContent=t("continueNew"); ref.adjustBtn.textContent=t("adjustRetry");
    if (ref.sshRow?.update(recover && !!window.BotsTeamWorkspace?.isRemote(currentProject) && window.BotsTeamSSHRecovery.isOffline(ref.lastSummary || ref.currentTask?.result_summary))) ref.continueBtn.hidden = true;
    ref.recoveryActions.hidden = ref.continueBtn.hidden && ref.adjustBtn.hidden; ref.acpRow?.update(recover && !ref.continueBtn.disabled, ref);
    ref.phaseLabel.textContent = cleanupPendingTask(ref.currentTask) ? t(`phase_${ref.phase}`) : ref.control?.dispatch_paused ? t("dispatchPaused") : ref.control?.blocked_by ? t("blockedUpstream") : live && ref.phase ? t(`phase_${ref.phase}`) : "";
    ref.detailsHeader.textContent = t(ref.details.hidden ? "expandDetails" : "collapseDetails");
  }

  async function interruptTask(ref) {
    if (isLoopConversation()) { openLoopTask(); return; }
    if (!ref || interruptingTasks.has(ref.taskId)) return;
    const projectID=currentProject?.id; interruptingTasks.add(ref.taskId); updateTaskActions(ref);
    try {
      const response=await apiFetch(`/api/tasks/${encodeURIComponent(ref.taskId)}/cancel`,{method:"POST",body:{expected_run_id:ref.runID||"",reason:"User interrupted this task; no automatic redispatch"}}), task=await response.json();
      if (!response.ok) throw new Error(task.error||`HTTP ${response.status}`);
      if (projectID===currentProject?.id) { const index=lastLoadedTasks.findIndex(item=>item.id===task.id); if(index>=0)lastLoadedTasks[index]=task; filterAndRenderTimeline(); }
    } catch(error) { showNotice(error.message,true); }
    finally { interruptingTasks.delete(ref.taskId); updateTaskActions(ref); if(projectID===currentProject?.id)loadTasks(true); }
  }

  async function interruptBot(rootID, employeeID) {
    if (isLoopConversation()) { openLoopTask(); return; }
    const projectID=currentProject?.id, key=`${rootID}\0${employeeID}`;
    if(!projectID||interruptingBots.has(key))return;
    const own=lastLoadedTasks.filter(task=>task.project_id===projectID && task.parent_id===rootID && task.assigned_employee_id===employeeID && ["running","pending"].includes(task.status));
    const refs=own.map(task=>taskCards[task.id]).filter(Boolean),targets=own.map(task=>({id:task.id,runID:taskCards[task.id]?.runID||task.run_id||""}));
    if(!targets.length)return;
    interruptingBots.add(key);scheduleTimelineRender();
    for(const ref of refs){interruptingTasks.add(ref.taskId);updateTaskActions(ref);}
    try {
      const results=await Promise.allSettled(targets.map(async target=>{
        const response=await apiFetch(`/api/tasks/${encodeURIComponent(target.id)}/cancel`,{method:"POST",body:{expected_run_id:target.runID,reason:"User stopped this Bot's unfinished work in this turn; no automatic redispatch"}}),task=await response.json();
        if(!response.ok)throw new Error(task.error||`HTTP ${response.status}`);
        return task;
      }));
      if(projectID===currentProject?.id){
        for(const result of results)if(result.status==="fulfilled"){const index=lastLoadedTasks.findIndex(task=>task.id===result.value.id);if(index>=0)lastLoadedTasks[index]=result.value;}
        const failures=results.filter(result=>result.status==="rejected");
        if(failures.length)showNotice(`${currentLang==="en"?"Some Bot tasks could not be stopped":"部分 Bot 任务未能停止"}: ${failures.map(result=>result.reason?.message||String(result.reason)).join("; ")}`,true);
      }
    } finally {
      interruptingBots.delete(key);
      for(const ref of refs){interruptingTasks.delete(ref.taskId);updateTaskActions(ref);}
      if(projectID===currentProject?.id)loadTasks(true);
    }
  }

  function retryTargetAvailable(source, emp) {
    return source?.mode === "leader" && source.assigned_employee_id === emp?.id ? sshMCP.teamAvailable(emp) : targetAvailable(emp);
  }
  function openRetry(ref) {
    if (isLoopConversation()) return;
    retryTask={id:ref.taskId,projectID:currentProject.id,revision:ref.control?.revision||0};
    renderRetryPicker(ref.empId); document.getElementById("retry-task-instructions").value="";document.getElementById("retry-task-error").textContent="";showModal("retry-task-modal");
  }
  function renderRetryPicker(selected) {
    const select=document.getElementById("retry-task-bot");
    const source = lastLoadedTasks.find(task => task.id === retryTask?.id);
    window.BotsTeamTargets.workerPicker(select, employees.filter(emp => retryTargetAvailable(source, emp)), selected ?? select.value, employeeDisplayName, currentLang==="en");
  }
  function acpSwitch(){return acpSwitch.ui||(acpSwitch.ui=window.BotsTeamACPSwitch?.create({api:apiFetch,english:()=>currentLang==="en",employee:id=>employees.find(e=>e.id===id),project:()=>currentProject&&{name:projectDisplayName(currentProject),root:window.BotsTeamWorkspace?.root(currentProject)||""},notice:showNotice}));}function sshRecover(){return sshRecover.ui||(sshRecover.ui=window.BotsTeamSSHRecovery?.create({api:apiFetch,english:()=>currentLang==="en",projectID:()=>currentProject?.id,notice:showNotice,openSettings:tab=>openBotSettings(tab),remote:()=>settingsManager?.remoteSSH,onReady:()=>loadFiles()}));}
  async function continueTask(ref, adjusted=false, note="") {
    if(retryBusy || isLoopConversation())return;
    const source=adjusted?retryTask:{id:ref.taskId,projectID:currentProject.id,revision:ref.control?.revision||0};if(!source||source.projectID!==currentProject?.id)return;
    let posted=false,accepted=false; retryBusy=true;document.getElementById("btn-confirm-retry").disabled=true;
    try {
      const body={revision:source.revision,assigned_employee_id:adjusted?document.getElementById("retry-task-bot").value:ref.empId,instructions:adjusted?document.getElementById("retry-task-instructions").value:note};
      if(!retryTargetAvailable(lastLoadedTasks.find(task => task.id === source.id), employees.find(e=>e.id===body.assigned_employee_id)))throw new Error(currentLang==="en"?"Choose an available Bot.":"请选择可用的 Bot。");
      posted=true;const response=await apiFetch(`/api/tasks/${encodeURIComponent(source.id)}/retry`,{method:"POST",body}),data=await response.json();if(!response.ok)throw new Error(data.error||`HTTP ${response.status}`);
      accepted=true;
    }catch(error){if(adjusted)document.getElementById("retry-task-error").textContent=error.message;else showNotice(error.message,true);}
    finally{try{if(posted && source.projectID===currentProject?.id)await loadTasks(true);}finally{retryBusy=false;document.getElementById("btn-confirm-retry").disabled=false;if(accepted&&adjusted)hideModal("retry-task-modal");}}
  }

  function applyTaskState(ref, status, summary) {
    ref.status = status;
    const cleanup = cleanupPendingTask(ref.currentTask), running = status === "running" && !cleanup;
    ref.card.classList.toggle("is-running", running);
    ref.typingCursor.style.display = "none";
    const terminal = ["completed", "failed", "cancelled", "interrupted"].includes(status);
    if (terminal && !ref.completionUnconfirmed) ref.sumContent.dataset.final = "true"; else delete ref.sumContent.dataset.final;
    const badgeStatus = cleanup ? "interrupted" : ref.completionUnconfirmed ? "completion_unconfirmed" : status;
    if (ref.badge.dataset.status !== badgeStatus || ref.completionUnconfirmed) renderBadgeContent(ref.badge, badgeStatus);
    if (cleanup) ref.badge.textContent = t(`phase_${ref.phase}`);
    ref.badge.hidden = !terminal && !cleanup;
    if (summary) {
      ref.lastSummary = summary;
      renderMessageBody(ref, stoppedText(ref, summary));
    }
    ref.compactBtn.hidden = true;
    if (status === "cancelled") { ref.ctxBox.hidden = true; renderMessageBody(ref, stoppedText(ref, summary || ref.lastSummary)); }
    if (["pending", "running"].includes(status) && taskInCurrentView(ref.currentTask || {channel:ref.channel, assigned_employee_id:ref.empId})) activeTaskIDs.add(ref.taskId);
    else activeTaskIDs.delete(ref.taskId);
    if (ref.copyBtn) { ref.copyBtn.hidden = !terminal || !ref.lastSummary; ref.copyBtn.title = currentLang === "en" ? "Copy reply" : "复制回复"; ref.copyBtn.setAttribute("aria-label", ref.copyBtn.title); }
    if (!timelineRendering) updateSendStopButton(); // renderTimeline refreshes it once after all replies
    updateTaskActions(ref);
  }

  // Shared member rendering, with one pipeline at each real delegation point.
  function teamBlock() {
    if (!teamBlockUI && typeof window !== "undefined" && window.BotsTeamTeamBlock) teamBlockUI = new window.BotsTeamTeamBlock.UI({
      employee: id => employees.find(member => member.id === id), name: employeeDisplayName, avatar: (container, emp, size) => mountBotAvatar(container, emp, size),
      focus: focusTask, locate:id=>longConversation?.revealTask(id), refresh: scheduleTimelineRender, interrupt: interruptBot, interrupting: (rootID,employeeID) => interruptingBots.has(`${rootID}\0${employeeID}`),
      continue: id => { const ref = taskRef(id); if (ref) continueTask(ref); }, retry: id => { const ref = taskRef(id); if (ref) openRetry(ref); },
      runs: id => messageProjection ? [...messageProjection.state(id).runs.values()] : [], todos: id => taskStreams[id]?.todos, capability: id => pendingCapabilities.get(id) || "",
      markdownOptions, version: () => fileRenderVersion,
      handoff: (task, fetch) => deliveryUI?.peek(task, fetch ? scheduleTimelineRender : null), path: path => window.BotsTeamMessages?.localPath(path, window.BotsTeamWorkspace.root(currentProject) || "") || path
    });
    return teamBlockUI;
  }
  // Same result as lastLoadedTasks.find(id): every hit is re-validated; a replaced or grown array rebuilds the index.
  function loadedTask(id) { let index = loadedTaskIndex.ids.get(id); if (loadedTaskIndex.tasks !== lastLoadedTasks || (index === undefined ? loadedTaskIndex.length !== lastLoadedTasks.length : lastLoadedTasks[index]?.id !== id)) { const ids = new Map(); lastLoadedTasks.forEach((task, i) => { if (!ids.has(task?.id)) ids.set(task?.id, i); }); loadedTaskIndex = {tasks:lastLoadedTasks, length:lastLoadedTasks.length, ids}; index = ids.get(id); } return index === undefined ? undefined : lastLoadedTasks[index]; }
  function taskRef(id) { const task = lastLoadedTasks.find(item => item.id === id); return task ? {taskId:task.id, control:task.control, empId:task.assigned_employee_id} : null; }
  // The Run's authoritative final reply (the task's result_summary is a bounded copy).
  function finalReply(taskID) {
    const run = messageProjection && [...messageProjection.state(taskID).runs.values()].at(-1);
    return run?.terminal && run.savedReply?.trim() ? run.savedReply : undefined;
  }
  // Later dispatches keep their own pipeline at their actual place in the chat.
  function teamBoard(plan, node, rootID, view) {
    const block = teamBlock(), entries = plansFor(rootID, true), children = view.tasks.filter(task => task.parent_id === rootID);
    const batch = block ? window.BotsTeamTeamBlock.batch(plan, entries, children) : null;
    if (!node) node = block ? block.create() : document.createElement("section");
    block?.update(node, {plan: batch.plan, tasksByID: view.tasksByID, rootID, latest: rootID === view.latest && (!entries.length || entries.at(-1).id === plan.id), startedAt: plan.time, english: currentLang === "en",
      extra: batch.extra, batchID:plan.id, title:batch.plan.summary, batchNumber: batch.number, stopTasks: children});
    longConversation?.register(node);
    messageNodes.set(plan.id, node); return node;
  }
  function plansFor(rootID, entries = false) {
    const plans = messageProjection ? [...messageProjection.state(rootID).plans.values()] : (taskStreams[rootID]?.plans || []);
    return entries ? plans.filter(entry => entry.plan) : plans.map(entry => entry.plan).filter(Boolean);
  }

  function renderTimeline(tasks) {
    const timeline=document.getElementById("chat-timeline"),hero=timeline.firstElementChild;
    const entering = beginTimelineRender(timeline);
    longConversation?.begin(timelineKey(), tasks);
    const restoring = timelineLoad && timelineLoad.projectID === currentProject?.id && timelineLoad.status !== "ready";
    if (restoring) {
      const status = document.createElement("div"); status.className = "workbench-empty timeline-load-state"; status.setAttribute("role", "status");
      status.textContent = timelineLoad.status === "error" ? (currentLang === "en" ? "Could not load this conversation. Your draft is kept. " : "未能载入目标对话，草稿已保留。 ") : (currentLang === "en" ? "Loading conversation…" : "正在载入目标对话…");
      if (timelineLoad.status === "slow") status.textContent = currentLang === "en" ? "Still loading this conversation… " : "仍在载入对话，请稍候… ";
      if (["error", "slow"].includes(timelineLoad.status)) {
        const retry = document.createElement("button"); retry.type = "button"; retry.className = "text-btn"; retry.textContent = currentLang === "en" ? "Retry" : "重试";
        retry.addEventListener("click", retryTimelineLoad); status.appendChild(retry);
      }
      timeline.replaceChildren(...[hero, status].filter(Boolean)); if (hero) hero.style.display = "none";
      longConversation?.finish(); timelineScroll.end(false); updateSendStopButton(); return;
    }
    const single = isSingleBotChat();
    timeline.dataset.view = single ? "bot" : currentView.type;
    const tasksByID=new Map(tasks.map(task=>[task.id,task]));
    const entries=messageProjection ? messageProjection.project(tasks) : tasks.filter(task=>task.title!=="[Pivot] User requested task stop.").flatMap(task=>[...(!task.parent_id?[{id:`user:${task.id}`,kind:"user",task}]:[]),...(taskStreams[task.id]?.plans||[]).map((event,index)=>({id:`plan:${task.id}:${index}`,kind:"plan",plan:event.plan,task})),{id:`reply:${task.id}:legacy`,kind:"reply",task,status:task.status,text:task.result_summary||taskStreams[task.id]?.text||"",latest:true}]);
    // Initial mounting compacts settled earlier batches; live updates never fold
    // a batch merely because it ended or another dispatch arrived.
    const parents=new Set(single?[]:tasks.map(task=>task.parent_id).filter(Boolean)),planless=entry=>entry.kind==="reply"&&entry.latest&&!entry.task.parent_id&&parents.has(entry.task.id)&&!plansFor(entry.task.id).length;
    const teamView={tasks,tasksByID,latest:[...entries].reverse().find(entry=>!entry.task.parent_id)?.task.id};
    timelineRendering=true;let nodes;try{nodes=entries.map(entry=>{
      const task=entry.task;let node=messageNodes.get(entry.id);
      if(entry.kind==="user" || entry.kind==="steer") {
        if(!node)node=createUserMessage(entry.kind==="steer"?{...task,description:entry.text,attachments:[]}:task,!entering&&["pending","running"].includes(task.status)); if(entry.kind==="user")window.BotsTeamAttachments?.renderMessage(node,task,currentLang==="en");
        node.firstElementChild.textContent=t("you");
        if(entry.kind==="steer") {
          if(!node._steerStatus){node._steerStatus=document.createElement("small");node._steerStatus.setAttribute("role","status");node.appendChild(node._steerStatus);}
          const statuses={queued:currentLang==="en"?"Queued · not yet delivered":"已排队 · 尚未送达",delivered:currentLang==="en"?"Delivered to Bot context":"已送达 Bot 上下文",failed:currentLang==="en"?"Delivery unconfirmed · not automatically resent":"送达未确认 · 不会自动重发"};
          const recipients=entry.recipients||[];
          const recipientStatus=recipients.map(recipient=>{const member=employees.find(e=>e.id===recipient.employeeID);return `${member?employeeDisplayName(member):recipient.employeeID}: ${statuses[recipient.status]||""}`;});
          node._steerStatus.textContent=recipients.length ? `${t("roleLeader")}: ${statuses[entry.status]||""} · ${recipientStatus.join(" · ")}` : statuses[entry.status]||"";
          const restoreAvailable=entry.status==="failed" || recipients.some(recipient=>recipient.status==="failed");
          if(!node._steerRestore){
            const button=document.createElement("button");button.type="button";button.className="text-btn";
            button.addEventListener("click",()=>{
              const item=node._steerEntry;
              if(!item || !(item.status==="failed" || item.recipients?.some(recipient=>recipient.status==="failed")) || !currentProject || node._steerScope!==draftKey() || !taskInCurrentView(item.task)) return;
              const input=document.getElementById("chat-input-text");
              if(input.value){showNotice(currentLang==="en"?"Your draft was kept. Clear it before restoring this message.":"已保留现有草稿，请先清空输入框再恢复此消息。",true);return;}
              input.value=item.text;composerHistory?.reset();saveComposerDraft();focusComposer();
              showNotice(currentLang==="en"?"Restored to draft; delivery was unconfirmed. Review before sending.":"已恢复到草稿；送达未确认，请检查后再发送。");
            });
            node._steerRestore=button;node.appendChild(button);
          }
          node._steerEntry=entry;node._steerScope=draftKey();node._steerRestore.hidden=!restoreAvailable;
          node._steerRestore.textContent=currentLang==="en"?"Restore to draft":"恢复到草稿";
        }
      }
      else if(entry.kind==="plan") node=teamBoard(entry,node,task.id,teamView);
      else {
        let ref=messageRefs.get(entry.id);
        if(!ref){node=createChatCard(task,entry.id,!entering&&entry.latest&&["pending","running"].includes(entry.status));ref=taskCards[task.id];messageRefs.set(entry.id,ref);}else node=ref.card;
        ref.latest=entry.latest;ref.latestRoot=!task.parent_id && teamView.latest===task.id;ref.control=task.control;ref.phase=task.phase;ref.runID=entry.runID||task.run_id||"";
        ref.currentTask = task;
        if (ref.delivery && !entry.latest) ref.delivery.hidden = true;
        if(entry.latest)taskCards[task.id]=ref;
        const member=employees.find(e=>e.id===task.assigned_employee_id);
        if(member&&ref.namedAs!==`${member.id}:${member.name}:${member.role}`){ref.namedAs=`${member.id}:${member.name}:${member.role}`;ref.nameNode.textContent=employeeDisplayName(member);mountBotAvatar(ref.avatarNode,member,24);}
        node.dataset.messageId=entry.id;node.dataset.taskId=task.id;node.dataset.side="left";
        // Children without a persisted plan (legacy/direct delegation) still get a block.
        const plans = planless(entry) ? [{id:`plan:children:${task.id}`,plan:{tasks:[]},time:task.created_at}] : Array.isArray(entry.plans) ? entry.plans : [];
        // In the team view the team block sits inside the Leader's words, at the
        // point where it delegated: opening text, team block, then what followed.
        const words=entry.speech||[{id:entry.id,start:0,text:entry.text,time:entry.time}],range=window.BotsTeamMessageProjection?.speechRange;
        const split=plans.length&&Number.isInteger(entry.planAt)&&range?{headSpeech:range(words,0,entry.planAt),tailSpeech:range(words,entry.planAt)}:null;
        if(split){split.head=split.headSpeech.map(block=>block.text).join("");split.tail=split.tailSpeech.map(block=>block.text).join("");}
        ref.speech=split?split.headSpeech:words;
        ref.lastSummary=entry.text; ref.completionUnconfirmed=entry.outcome==="completion_unconfirmed";
        applyTaskState(ref,entry.status,entry.text);
        if(!entry.text)renderMessageBody(ref,stoppedText(ref,entry.text));
        if(!entry.text&&["pending","running"].includes(entry.status))renderMessageBody(ref, "");
        // Keep the main Bot visible from receipt through real work and speech.
        // Full tool/thinking content still belongs in the explicit inspector.
        conversationUI?.update(ref,entry,currentLang==="en",true);window.BotsTeamMemoryBar?.attach(ref,entry.latest?activityProjection?.memory(task.id):null,{taskID:task.id,english:currentLang==="en"});
        ref.card.classList.add("speech-only");
        ref.actions.hidden = ref.details.hidden = true;
        // The Leader's plan is part of the message that created it: its team block
        // sits right under that Run's words, not pinned to the top of the turn.
        let boardCount = 0;
        if (plans.length || ref.planSlot) {
          if (!ref.planSlot) { ref.planSlot = document.createElement("div"); ref.planSlot.className = "chat-card-pipelines"; }
          if (ref.planSlot.parentElement !== ref.card) { const at = Array.from(ref.card.children).indexOf(ref.sumContent?.parentElement); ref.card.insertBefore(ref.planSlot, ref.card.children[at >= 0 ? at + 1 : 1] || null); }
          const boards = plans.map(plan => teamBoard(plan, messageNodes.get(plan.id), task.id, teamView)).filter(Boolean); boardCount = boards.length;
          if (longConversation) longConversation.placeBoards(ref.planSlot, boards);
          else if (boards.length !== ref.planSlot.children.length || boards.some((board, index) => ref.planSlot.children[index] !== board)) ref.planSlot.replaceChildren(...boards);
          ref.planSlot.hidden = !boards.length;
        }
        if (split?.tail || ref.planTail) {
          if (!ref.planTail) { ref.planTail = document.createElement("div"); ref.planTail.className = "chat-summary-box chat-plan-tail"; const body = document.createElement("div"); body.className = "message-markdown"; ref.planTail.appendChild(body); ref.planTailBody = body; }
          const slotAt = Array.from(ref.card.children).indexOf(ref.planSlot); if (slotAt >= 0 && ref.card.children[slotAt + 1] !== ref.planTail) ref.card.insertBefore(ref.planTail, ref.card.children[slotAt + 1] || null);
          renderSpeechInto(ref.planTailBody,split?.tailSpeech||[]);foldReply(ref,ref.planTailBody,":tail");
          ref.planTail.hidden = !split?.tail;
          if (split?.tail) ref.typingCursor.style.display = "none";
        }
        const hasContent = words.some(block=>String(block.text||"").trim()) || entry.images?.length || entry.pendingImages?.length;
        const mainPresence = !task.parent_id && (!!entry.activity || !!entry.outcome);
        ref.card.classList.toggle("plan-only", !hasContent && boardCount > 0 && !mainPresence);
        ref.card.classList.toggle("plan-first", !!split && !split.head);
        ref.card.hidden = !hasContent && !boardCount && !mainPresence && ref.recoveryActions.hidden;
      }
      messageNodes.set(entry.id,node);return node;
    });}finally{timelineRendering=false;}
    const grouped = !single && currentView.type === "project" && conversationUI && timeline.insertBefore;
    // A single-Bot view never delegates, so any member reply here belongs to an
    // earlier team turn of this conversation, already shown as a team-block row.
    const placed = grouped ? nodes : nodes.map((node,index)=>entries[index].kind==="reply"&&tasksByID.has(entries[index].task.parent_id)?null:node);
    const layout = grouped ? conversationUI.layout(entries,nodes,tasks,currentProject?.id||"",currentLang==="en") : turnUsageUI && messageProjection ? turnUsageUI.layout(messageProjection.group(entries,tasks),entries,placed,group=>turnChangesUI?.card(group)) : placed;
    const receipt = pendingSendReceipt?.scope===draftKey() && pendingSendReceipt.navigation===chatNavigation ? pendingSendReceipt.node : null;
    const desired=[hero,...layout,receipt].filter(Boolean);
    if(timeline.insertBefore){for(let i=0;i<desired.length;i++){if(timeline.children[i]!==desired[i])timeline.insertBefore(desired[i],timeline.children[i]||null);}const keep=new Set(desired);for(const child of Array.from(timeline.children))if(!keep.has(child))child.remove();}
    else timeline.replaceChildren(...desired);
    lastTimelineIDs = new Set(entries.map(entry=>entry.id));
    if(hero)hero.style.display=tasks.length?"none":"";
    longConversation?.finish();
    timelineScroll.end(tasks.length > 0);
    updateSendStopButton();
    workbench?.syncBrowserContext?.();
    if(workbench?.inspectedTaskID)workbench.refreshMember?.(workbench.inspectedTaskID);
  }

  function renderBadgeContent(badge, status) {
    badge.className = `card-status-badge badge-${status}`;
    badge.dataset.status = status;
    badge.replaceChildren();
    if (status === "running") {
      const soundwaves = document.createElement("span");
      soundwaves.className = "working-soundwaves";
      for (let i = 0; i < 3; i++) {
        const bar = document.createElement("span");
        bar.className = "wave-bar";
        soundwaves.appendChild(bar);
      }
      const label = document.createElement("span");
      label.textContent = t("statusRunning");
      badge.appendChild(soundwaves);
      badge.appendChild(label);
    } else {
      const label = document.createElement("span");
      label.textContent = status === "completion_unconfirmed" ? window.BotsTeamMessageProjection.completionUnconfirmedLabel(currentLang==="en") : status === "cancelled" ? t("stopped") : (t(`status_${status}`) || status);
      badge.appendChild(label);
    }
  }

  async function copyReply(ref) {
    if (!ref?.lastSummary || !["completed", "failed", "cancelled", "interrupted"].includes(ref.status) || ref.copyBtn.disabled) return;
    const button = ref.copyBtn; button.disabled = true;
    try {
      if (!navigator.clipboard?.writeText) throw new Error("Clipboard unavailable");
      await navigator.clipboard.writeText(ref.lastSummary);
      button.textContent = currentLang === "en" ? "Copied" : "已复制";
      setTimeout(() => mountIcon(button, "copy", 14), 1500);
    } catch { showNotice(currentLang === "en" ? "Could not copy. Select the reply text and copy it manually." : "复制失败，请选中回复文本手动复制。", true); }
    finally { button.disabled = false; }
  }

  function createChatCard(task, messageID = task.id, animate = true) {
    const card = document.createElement("div");
    const emp = employees.find(e => e.id === task.assigned_employee_id);
    const role = emp ? emp.role : "backend";
    const isRunning = task.status === "running";
    card.className = `chat-card ${role}` + (isRunning ? " is-running" : "");
    card.id = `chat-card-${encodeURIComponent(messageID)}`;
    if(animate)window.BotsTeamMotion?.enter(card);
    card.tabIndex=-1;

    const header = document.createElement("div");
    header.className = "chat-card-header";

    const author = document.createElement("button");
    author.type = "button"; author.title = t("inspectDetailsHint");
    author.className = "chat-author";
    author.addEventListener("click", () => focusTask(task.id));

    const avatarWrap = document.createElement("div");
    avatarWrap.className = "chat-author-avatar-wrapper";
    const halo = document.createElement("span");
    halo.className = "avatar-working-halo";
    const avatar = document.createElement("span");
    avatar.className = "chat-avatar";
    mountBotAvatar(avatar, emp, 24);
    avatarWrap.appendChild(halo);
    avatarWrap.appendChild(avatar);

    const authorInfo = document.createElement("div");
    authorInfo.className = "chat-author-info";

    const name = document.createElement("span");
    name.className = "chat-author-name";
    name.textContent = emp ? employeeDisplayName(emp) : task.assigned_employee_id;

    const roleTag = document.createElement("span");
    roleTag.className = "chat-author-role";
    roleTag.textContent = roleLabel(role);

    authorInfo.appendChild(name);

    author.appendChild(avatarWrap);
    author.appendChild(authorInfo);

    const meta = document.createElement("div");
    meta.className = "chat-meta";

    const badge = document.createElement("span");
    renderBadgeContent(badge, task.status);

    meta.appendChild(badge);
    const copyBtn = document.createElement("button"); copyBtn.type = "button"; copyBtn.className = "task-message-button copy-reply-button"; copyBtn.hidden = true;
    mountIcon(copyBtn, "copy", 14); meta.appendChild(copyBtn);
    copyBtn.addEventListener("click", () => copyReply(messageRefs.get(messageID) || taskCards[task.id]));

    header.appendChild(author);
    header.appendChild(meta);

    const summaryBox = document.createElement("div");
    summaryBox.className = "chat-summary-box";

    const sumTitle = document.createElement("div");
    sumTitle.className = "chat-task-title";
    sumTitle.textContent = task.title;
    sumTitle.hidden = false;

    const sumContent = document.createElement("div");
    sumContent.className = "chat-summary-content";
    sumContent.id = `sum-text-${encodeURIComponent(messageID)}`;
    const sumTextNode = document.createElement("div");
    sumTextNode.className = "message-markdown";
    sumTextNode.textContent = task.result_summary || "";
    sumContent.appendChild(sumTextNode);

    const typingCursor = document.createElement("span");
    typingCursor.className = "typing-cursor";
    typingCursor.style.display = isRunning ? "inline-block" : "none";
    sumContent.appendChild(typingCursor);

    summaryBox.appendChild(sumContent);

    // Context Window Compaction & Usage Section
    const contextBox = document.createElement("div");
    contextBox.className = "chat-card-context-box";
    contextBox.hidden = !task.parent_id;

    const meterWrapper = document.createElement("div");
    meterWrapper.className = "context-meter-wrapper";

    const meterLabel = document.createElement("span");
    meterLabel.className = "context-meter-label";
    meterLabel.textContent = t("usageUnavailable");

    const meterTrack = document.createElement("div");
    meterTrack.className = "context-ring-track";

    const progressBar = document.createElement("div");
    progressBar.className = "context-ring";
    progressBar.setAttribute("role", "meter"); progressBar.setAttribute("aria-valuemin", "0"); progressBar.setAttribute("aria-valuemax", "100");
    meterTrack.appendChild(progressBar);

    const percentText = document.createElement("span");
    percentText.className = "context-meter-percent";
    percentText.textContent = "—";

    meterWrapper.appendChild(meterLabel);
    meterWrapper.appendChild(meterTrack);
    progressBar.appendChild(percentText);

    const contextActions = document.createElement("div");
    contextActions.style.display = "flex";
    contextActions.style.alignItems = "center";
    contextActions.style.gap = "6px";

    const feedbackSpan = document.createElement("span");
    feedbackSpan.className = "compact-feedback";

    const compactBtn = document.createElement("button");
    compactBtn.className = "btn-compact";
    compactBtn.title = t("compactBtn");
    compactBtn.textContent = t("compactBtn");
    compactBtn.addEventListener("click", () => triggerCompact(task.id, compactBtn, feedbackSpan));

    contextActions.appendChild(feedbackSpan);
    contextActions.appendChild(compactBtn);

    contextBox.appendChild(meterWrapper);
    contextBox.appendChild(contextActions);

    // One keyboard-accessible disclosure; its sibling Stop never toggles details.
    const details = document.createElement("section");
    details.className = "bot-details";
    details.id = `details-${encodeURIComponent(messageID)}`;
    details.hidden = true;
    const summaryHeader = document.createElement("button");
    summaryHeader.type = "button";
    summaryHeader.className = "task-message-button details-toggle";
    summaryHeader.id = `disclosure-${encodeURIComponent(messageID)}`;
    summaryHeader.textContent = t(details.hidden ? "expandDetails" : "collapseDetails");
    summaryHeader.setAttribute("aria-expanded", String(!details.hidden));
    summaryHeader.setAttribute("aria-controls", details.id);
    details.setAttribute("aria-labelledby", summaryHeader.id);
    const detailsBody = document.createElement("div");
    detailsBody.className = "details-body activity-list";
    const lastActivityLabel=document.createElement("p");lastActivityLabel.className="task-last-activity";
    const phaseLabel=document.createElement("span");phaseLabel.className="task-phase";
    const detailsMeta=document.createElement("div");detailsMeta.className="task-details-meta";
    detailsMeta.append(sumTitle,roleTag,phaseLabel,lastActivityLabel);
    if (task.parent_id) {
      const inspectBtn = document.createElement("button");
      inspectBtn.type = "button";
      inspectBtn.className = "task-message-button inspect-task-button";
      inspectBtn.textContent = t("inspectDetails");
      inspectBtn.title = t("inspectDetailsHint");
      inspectBtn.addEventListener("click", (e) => { e.stopPropagation(); focusTask(task.id); });
      detailsMeta.appendChild(inspectBtn);
    }
    const delivery=document.createElement("section");delivery.className="task-delivery";delivery.hidden=true;
    const recoveryActions=document.createElement("div");recoveryActions.className="task-recovery-actions";recoveryActions.hidden=true;
    const actions=document.createElement("div");actions.className="task-message-actions";
    const interruptBtn=document.createElement("button"),continueBtn=document.createElement("button"),adjustBtn=document.createElement("button");
    for(const button of [interruptBtn,continueBtn,adjustBtn]){button.type="button";button.className="task-message-button";}
    interruptBtn.classList.add("interrupt-task-button");const interruptIcon=document.createElement("span"),interruptLabel=document.createElement("span");interruptIcon.className="interrupt-task-icon";interruptLabel.className="interrupt-task-label";interruptLabel.textContent=t("interruptTask");mountIcon(interruptIcon,"square",12);interruptBtn.append(interruptIcon,interruptLabel);continueBtn.classList.add("continue-task-button");adjustBtn.classList.add("adjust-task-button");
    actions.append(summaryHeader,interruptBtn);recoveryActions.append(continueBtn,adjustBtn);
    details.append(detailsMeta,contextBox,delivery,detailsBody);
    summaryHeader.addEventListener("click",()=>{
      details.dataset.userToggled="true";
      details.hidden=!details.hidden;summaryHeader.setAttribute("aria-expanded",String(!details.hidden));
      summaryHeader.textContent=t(details.hidden?"expandDetails":"collapseDetails");
      const ref=messageRefs.get(messageID)||taskCards[task.id];if(!details.hidden&&ref)renderActivity(ref);
      // Member context stats only show inside these details; read them when first opened.
      if(!details.hidden&&task.parent_id&&!ref?.lastStats)apiFetch(`/api/tasks/${encodeURIComponent(task.id)}/stats`).then(res=>res.ok?res.json():null).then(stats=>{if(stats)updateContextUI(task.id,stats);}).catch(()=>{});
    });
    interruptBtn.addEventListener("click",()=>interruptTask(taskCards[task.id]));continueBtn.addEventListener("click",()=>continueTask(taskCards[task.id]));adjustBtn.addEventListener("click",()=>openRetry(taskCards[task.id]));
    const sshRow=sshRecover()?.row(()=>continueTask(taskCards[task.id])),acpRow=acpSwitch()?.row(note=>continueTask(taskCards[task.id],false,note));card.append(header,summaryBox,...(sshRow?[sshRow.el]:[]),...(acpRow?[acpRow.el]:[]),recoveryActions,actions,details);

    taskCards[task.id] = {
      card: card,
      sshRow,acpRow,actions,recoveryActions,phaseLabel,lastActivityLabel,interruptBtn,interruptLabel,continueBtn,adjustBtn,copyBtn,latest:true,runID:task.run_id,control:task.control,phase:task.phase,
      details,delivery,currentTask:task,detailsHeader:summaryHeader,authorInfo,nameNode:name,avatarNode:avatar,namedAs:emp?emp.id:"",
      empId: task.assigned_employee_id,
      taskId: task.id,
      channel: task.channel || "project",
      parentID: task.parent_id,
      title: task.title,
      sumTitle: sumTitle,
      authorName: name,
      roleTag: roleTag,
      badge: badge,
      sumContent: sumContent,
      sumTextNode: sumTextNode,
      typingCursor: typingCursor,
      detailsBody: detailsBody,
      ctxBox: contextBox,
      ctxLabel: meterLabel,
      ctxBar: progressBar,
      ctxPct: percentText,
      ctxFeed: feedbackSpan,
      compactBtn: compactBtn
    };

    return card;
  }

  // --- SSE Event Stream ---

  const streams = new window.BotsTeamProjectHistory.Streams({project:()=>currentProject?.id, event:handleStreamEvent,
    connect:cached=>{ timelineLoad?.scope(cached); streamState = "connecting"; renderConnectionStatus(); },
    disconnected:()=>{ streamState = "reconnecting"; renderConnectionStatus(); },
    ready:catchUp=>{ streamState = "connected"; statusReachable = true; renderConnectionStatus(); timelineLoad?.replayed(); if (catchUp || timelineLoad?.taskError) loadTasks(true); pollPermissions(); questionInbox?.refresh(); },
    update:()=>{ scheduleTaskRefresh(); pollPermissions(); questionInbox?.refresh(); scheduleWorkspaceRefresh(); }
  });
  function startSSE(force = true) {
    if (!currentProject) return;
    const ordinary = currentView.type === "project" && conversationsUI && !isDirectoryless() && !isLoopConversation();
    if (ordinary && !currentConversationId && !timelineLoad?.conversations) return; // Wait for the actual selection (or confirmed legacy empty).
    streams.select(currentProject.id, ordinary ? currentConversationId : "", force);
    syncMemberStream();
  }
  function syncMemberStream(task) {
    const id = workbench?.tab === "member" && workspaceLayout?.opened && workbench.inspectedTaskID;
    const inspected = id && (task?.id === id ? task : lastLoadedTasks.find(row => row.id === id));
    streams.inspect(currentProject?.id, inspected?.project_id === currentProject?.id ? inspected?.conversation_id || "" : "");
  }

  function handleStreamEvent(ev, replay = false, memberOnly = false) {
    const stream = taskStreams[ev.task_id] || (taskStreams[ev.task_id] = { text: "", lastID: 0 });
    const steerEvent=ev.type.startsWith("steer_");
    if (ev.id && ev.id <= stream.lastID && !steerEvent) return;
    if (!steerEvent) stream.lastID = Math.max(stream.lastID,ev.id || 0);
    messageProjection?.ingest(ev);
    if (!steerEvent) activityProjection?.ingest(ev);
    if (!memberOnly && ev.type.startsWith("permission_") && !replay) pollPermissions();
    if (!memberOnly) questionInbox?.event(ev,replay);
    if (ev.type === "team_plan") {
      try {
        const plan = JSON.parse(ev.payload);
        if (Array.isArray(plan.tasks) && plan.tasks.length <= 9 && plan.tasks.every(work => work && typeof work.title === "string" && (!work.depends_on || Array.isArray(work.depends_on)))) (stream.plans ||= []).push({plan, created_at:ev.created_at});
      } catch { /* invalid historical events do not become markup */ }
    }
    if (ev.type === "todo_update") { const todos = window.BotsTeamTodos?.parse(ev.payload); if (todos) stream.todos = todos; }
    if (ev.type === "text_delta") stream.text += ev.payload;
    if(ev.type==="text_delta"){clearTimeout(presenceTimer);presenceTimer=setTimeout(()=>scheduleTimelineRender(),1650);}
    if (stream.text.length > 1024 * 1024) stream.text = stream.text.slice(-900000);
    const taskRefs = taskCards[ev.task_id];
    if(taskRefs && ev.run_id && ev.type!=="image_generated" && !ev.type.startsWith("steer_"))taskRefs.runID=ev.run_id;
    if(ev.type==="task_phase"&&taskRefs){try{taskRefs.phase=JSON.parse(ev.payload).phase;updateTaskActions(taskRefs);}catch{}}
    const record=loadedTask(ev.task_id);
    if(record && ev.type==="task_phase"){try{record.phase=JSON.parse(ev.payload).phase;}catch{}}
    if (record && ev.type === "remote_execution" && (!record.run_id || !ev.run_id || record.run_id === ev.run_id)) {
      try { if (JSON.parse(ev.payload).state === "unknown") { record.phase="cleanup_unknown"; if(taskRefs) {taskRefs.phase=record.phase;taskRefs.currentTask=record;applyTaskState(taskRefs,record.status,"");} } } catch {}
    }
    if(record && ["task_completed","task_failed","task_cancelled","task_interrupted"].includes(ev.type) && !["completed","failed","cancelled","interrupted"].includes(record.status)){
      record.status=ev.type.slice(5);try{record.result_summary=JSON.parse(ev.payload).summary||"";}catch{}
    }
    if(taskRefs&&["task_completed","task_failed","task_cancelled","task_interrupted"].includes(ev.type)){
      let summary="";try{const data=JSON.parse(ev.payload);summary=typeof data.reply==="string"?data.reply:data.summary||"";taskRefs.piFailure=ev.type==="task_failed"&&data.pi_failure?{code:String(data.pi_failure.code||"")}:null;}catch{}
      applyTaskState(taskRefs,ev.type.slice(5),summary);
    }

    if (ev.type === "context_usage") {
      try {
        const stats = JSON.parse(ev.payload);
        updateContextUI(ev.task_id, stats);
      } catch (e) {}
    } else if (ev.type === "compaction_summary" || ev.type === "context_compacted") { // the timeline bar shows details; only a completed compaction resets the ring
      let legacy = null; if (ev.type === "context_compacted") try { legacy = JSON.parse(ev.payload); } catch { /* not a receipt */ }
      const data = legacy ? null : window.BotsTeamCompactionSummary?.parse(ev.payload);
      if (legacy || data?.state === "completed") mainContextUI()?.compacted(ev.task_id, legacy || {estimatedTokensAfter:data.after});
    }

    const employee = employees.find(member => member.id === taskRefs?.empId);
    workbench?.event(ev, employee ? employeeDisplayName(employee) : "", replay);
    if (memberOnly) return; // The inspector consumes history, not navigation or project invalidations.
    const terminal=["task_completed","task_failed","task_cancelled","task_interrupted"].includes(ev.type);
    const changesTasks = !record || ev.type.startsWith("question_") || ["team_plan","task_created","run_starting","task_phase","task_interrupt_requested","dispatch_paused","task_retry_requested","remote_execution","remote_cleanup_confirmed","remote_cleanup_external"].includes(ev.type) || terminal;
    if (!replay && changesTasks) scheduleTaskRefresh();
    let mutatesFiles=false;
    if(ev.type==="tool_execution_end"){try{mutatesFiles=["write","edit","bash"].includes(JSON.parse(ev.payload).toolName);}catch{}}
    if(terminal||mutatesFiles)scheduleWorkspaceRefresh();
    if(steerEvent || ["auto_retry_start","auto_retry_end","image_generated","run_starting","startup_phase","run_ready","text_delta","thinking_delta","assistant_message_start","assistant_message_end","team_plan","todo_update","tool_execution_start","tool_execution_end","task_phase","loop_round","remote_execution","remote_cleanup_confirmed","remote_cleanup_external","compaction_summary"].includes(ev.type)||ev.run_id&&["context_usage","model_observation"].includes(ev.type)||ev.type.startsWith("permission_")||ev.type.startsWith("question_")||ev.type.startsWith("memory_")||terminal)scheduleTimelineRender();
    return replay && changesTasks; // One catch-up at the boundary, not one per historical event.
  }

  // --- Workspace Files & Editor (Retained IDE Experience) ---

  async function loadFiles() {
    if (!currentProject || isDirectoryless()) return;
    const projectID = currentProject.id, sequence = ++fileListSequence;
    try {
      const res = await apiFetch(`/api/files?project_id=${encodeURIComponent(projectID)}`);
      const files = await res.json();
      if (sequence !== fileListSequence || projectID !== currentProject?.id) return;
      if (res.status === 503 && window.BotsTeamWorkspace?.isRemote(currentProject)) {
        // An offline SSH project is a state, not an error: no local fallback, show how to reconnect.
        renderFileList([]);
        const empty = document.querySelector("#file-list .empty-state");
        if (empty) { empty.textContent = currentLang === "en" ? "SSH not connected. " : "SSH 未连接。"; const reconnect = sshRecover()?.button("text-btn"); if (reconnect) empty.appendChild(reconnect); }
        return;
      }
      if (workspaceMissing?.files(res.ok, res.status, files)) { renderFileList([]); const empty = document.querySelector("#file-list .empty-state"); if (empty) empty.textContent = workspaceMissing.emptyText(); return; }
      if (!res.ok) throw new Error(files.error || `HTTP ${res.status}`);
      renderFileList(Array.isArray(files) ? files : []);
    } catch (error) {
      if (sequence === fileListSequence && projectID === currentProject?.id) showNotice(t("filesLoadError") + error.message, true);
    }
  }

  function renderFileList(files) {
    const list = document.getElementById("file-list"), remote = !!window.BotsTeamWorkspace?.isRemote(currentProject);
    const projectDownload = document.getElementById("btn-download-project");
    if (projectDownload) projectDownload.hidden = !remote;
    // An unchanged list skips the link version bump, reply re-render and list rebuild; empty/error lists always render.
    const signature = files?.length ? JSON.stringify([currentProject?.id, remote, currentLang, window.BotsTeamWorkspace?.root(currentProject) || "", getFileEditor().path, files]) : "";
    if (signature && signature === fileListSignature && list.firstElementChild && workbench?.filesLoaded !== false) return; fileListSignature = signature; fileRenderVersion++;
    workbench?.setFiles(files || []);
    Object.values(taskCards).forEach(ref => { if (ref.lastSummary) renderMessageBody(ref, stoppedText(ref,ref.lastSummary)); });
    list.replaceChildren();
    if (!files?.length) {
      const empty = document.createElement("p");
      empty.className = "empty-state";
      empty.textContent = currentLang === "en" ? "No files in this folder yet" : "此文件夹暂无文件";
      list.appendChild(empty);
      return;
    }
    files.forEach(file => {
      const f = typeof file === "string" ? { path: file, name: file } : file;
      const item = document.createElement("button");
      item.type = "button";
      item.className = "file-item" + (f.path === getFileEditor().path ? " active" : "");
      item.dataset.filePath = f.path;
      item.title = f.path;
      const icon = document.createElement("span");
      icon.className = "file-icon";
      mountIcon(icon, f.is_dir ? "folder" : "file", 16);
      const name = document.createElement("span");
      name.className = "file-name";
      name.textContent = f.name || f.path;
      item.appendChild(icon);
      item.appendChild(name);
      if (!f.is_dir) item.addEventListener("click", () => workbench ? workbench.openProjectFile(f.path) : openFile(f.path));
      if (remote && !f.is_dir) {
        // SSH files can be copied to this device to test or run them locally.
        const row = document.createElement("div"), download = document.createElement("button");
        row.className = "file-row";
        download.type = "button"; download.className = "icon-btn file-download";
        download.title = `${t("download")} · ${f.path}`; download.setAttribute("aria-label", download.title);
        mountIcon(download, "download", 14);
        download.addEventListener("click", () => downloadRemote(f.path));
        row.append(item, download);
        list.appendChild(row);
      } else list.appendChild(item);
    });
  }

  function getFileEditor() {
    if (!fileEditor) fileEditor = new window.BotsTeamFileEditor({
      api: apiFetch, project: () => currentProject, language: () => currentLang,
      translate: t, notice: showNotice, workbench: () => workbench,
      markdownOptions, download: downloadRemote, employeeName: id => { const emp = employees.find(e=>e.id===id); return emp && employeeDisplayName(emp); },
      viewOnly: true, // files and turn changes are for reading; no in-app Save
      reviewComments: () => reviewComments, latestTaskID: () => lastLoadedTasks.filter(t => taskInCurrentView(t) && !t.parent_id).at(-1)?.id || "",
      readOnly: () => !!projectManager?.deleting.has(currentProject?.id)
    });
    return fileEditor;
  }

  // Navigation and desktop quit share one editor-owned dirty/saving contract.
  function hasUnsavedChanges() { return getFileEditor().hasUnsavedChanges() || roleEditor().saving || roleEditor().hasChanges() || settingsManager?.dirty || settingsManager?.busy || workflowsManager?.dirty || workflowsManager?.busy; }
  function handleBeforeUnload(event) { if (hasUnsavedChanges()) { event.preventDefault(); event.returnValue = ""; } }
  window.BotsTeamHasUnsavedChanges = hasUnsavedChanges;
  function openFile(path, mode = "source", line = 0) { return getFileEditor().open(path, mode, line); }
  function saveCurrentFile() { return getFileEditor().save(); }

  // Workspace downloads share preflight and saving. Desktop-local files are
  // already on this computer, so reveal them through the restricted host bridge.
  let downloadBusy = false; const downloadStatus = window.BotsTeamDownloadStatus.create({notice:showNotice, isCurrent:version=>version===noticeVersion, scope:()=>draftKey(), english:()=>currentLang==="en", desktop:()=>!!window.webkit?.messageHandlers?.appUIReady});
  function formatBytes(value) {
    const n = Number(value) || 0;
    return n >= 1 << 30 ? `${(n / (1 << 30)).toFixed(1)} GB` : n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : n >= 1024 ? `${Math.round(n / 1024)} KB` : `${n} B`;
  }
  async function downloadRemote(filePath, folder = false, notEditable = false, source = null) {
    if (downloadBusy) return {error:currentLang === "en" ? "Another download is being checked." : "正在检查另一个下载，请稍候。"}; if (!currentProject || !(window.BotsTeamWorkspace?.isRemote(currentProject)||window.BotsTeamWorkspace?.has(currentProject))) return;
    const english = currentLang === "en", projectID = currentProject.id, scope = draftKey(), remote = window.BotsTeamWorkspace.isRemote(currentProject);
    const query = `project_id=${encodeURIComponent(projectID)}&path=${encodeURIComponent(filePath || "")}${folder ? "&folder=1" : ""}`;
    downloadBusy = true; let checkNotice = showNotice(english ? "Checking download…" : "正在检查下载…");
    try {
      if (source && !remote) throw new Error(english ? "SCP sources require an SSH project." : "SCP 来源只能用于 SSH 项目。");
      if (!remote && !folder && window.BotsTeamMessages?.artifactMode?.(currentProject) === "reveal") return await workbench.revealFile(filePath);
      let res = await apiFetch(`/api/files/download?${query}&check=1`), data = await res.json();
      if (projectID !== currentProject?.id || scope !== draftKey()) return;
      if (remote && !res.ok && data.error === "remote connection offline" && window.BotsTeamSSHRecovery?.reconnect) { checkNotice = showNotice(english ? "Connecting to SSH…" : "正在连接 SSH…"); const connection = await window.BotsTeamSSHRecovery.reconnect(projectID, {api:apiFetch}); if (projectID !== currentProject?.id || scope !== draftKey()) return; if (connection.status !== "ready") throw new Error(["needs_decision", "needs_credential"].includes(connection.status) ? "SSH not connected" : connection.error || "remote connection offline"); res = await apiFetch(`/api/files/download?${query}&check=1`); data = await res.json(); }
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`); if (projectID !== currentProject?.id || scope !== draftKey()) return;
      if (source) {
        const response = await apiFetch("/api/ssh/connections"), connections = await response.json();
        if (projectID !== currentProject?.id || scope !== draftKey()) return;
        if (!response.ok || !Array.isArray(connections)) throw new Error(english ? "Could not verify the SCP source host. Try again." : "无法核对 SCP 来源主机，请重试。");
        const connection = connections.find(row => row.stage === "ready" && row.authority_id === currentProject.workspace.authority_id);
        if (!connection || !window.BotsTeamMessages?.matchesSSHSource(source, connection)) throw new Error(english ? "The SCP source does not match this project's connected SSH host. Use a direct project file link." : "SCP 来源与当前项目连接的 SSH 主机不匹配，请使用项目文件的直接链接。");
      }
      const size = formatBytes(data.bytes), what = folder ? (english ? `${data.name} (${data.files} files, ${size})` : `${data.name}（${data.files} 个文件，${size}）`) : `${data.name}（${size}）`;
      const intro = notEditable ? (english ? "This file is binary or too large to edit here.\n\n" : "该文件是二进制或过大，无法在此编辑。\n\n") : "";
      const note = folder ? (english ? "\n\nSecrets (.env, keys, .git) and dependency folders (node_modules, .venv, .gradle…) are not included." : "\n\n不含密钥类文件（.env、密钥、.git）与依赖目录（node_modules、.venv、.gradle 等）。") : "";
      const question = remote ? (english ? `Download ${what} from the SSH host to this device?` : `从 SSH 主机下载 ${what} 到本机？`) : (english ? `Download ${what} to this device?` : `下载 ${what} 到此设备？`);
      if (!confirm(`${intro}${question}${note}`)) return;
      const id = downloadStatus.start(data.name || filePath), link = document.createElement("a"); link.href = `/api/files/download?${query}${id ? `&bt_download_id=${id}` : ""}`; link.download = data.name || ""; link.rel = "noopener"; link.hidden = true;
      document.body.appendChild(link); link.click(); link.remove(); return {status:"started"};
    } catch (error) {
      const raw = error.message || String(error), offline = remote && /remote connection offline|SSH not connected|credential storage unavailable/i.test(raw), vault = remote && /Safe Storage|keychain|credential storage unavailable/i.test(raw), message = vault ? (english ? "Saved SSH credentials are unavailable. Check that the system secure storage allows BotsTeam (BotsTeam Safe Storage in Keychain on macOS), then reconnect SSH." : "无法读取已保存的 SSH 凭据。请确认系统安全存储允许 BotsTeam 访问（macOS 上为钥匙串中的 BotsTeam Safe Storage），再重新连接 SSH。") : offline ? (english ? "SSH is not connected. Reconnect SSH, then try downloading again." : "SSH 未连接，请重新连接后再下载。") : raw;
      if (projectID === currentProject?.id && scope === draftKey()) { showNotice((english ? "Download unavailable: " : "无法下载：") + message, true); if (offline) sshRecover()?.sendError("remote connection offline", document.getElementById("workspace-notice-text")); } return {error:message};
    } finally { if (noticeVersion === checkNotice) showNotice(""); downloadBusy = false; }
  }


  // --- Modals & Drawer Management ---
  let workflowsManager = null, loopsManager = null;
  const workflowView = {api: apiFetch, language: () => currentLang, employees: () => employees, name: employeeDisplayName, avatar: mountBotAvatar, project: () => currentProject, projectName: () => projectDisplayName(currentProject)};
  function getWorkflows() { if (!workflowsManager && window.BotsTeamWorkflows) workflowsManager = new window.BotsTeamWorkflows.Manager({...workflowView, onChange: list => loopsManager?.picker.setList(list)}); return workflowsManager; }
  function getLoops() {
    if (!loopsManager && window.BotsTeamLoops) loopsManager = new window.BotsTeamLoops.Manager({...workflowView, show:showModal, hide:hideModal, available:()=>!!currentProject && !isDirectoryless() && currentView.type === "project" && !historyMutationBusy(), viewConversation:job=>{ if (!conversationsUI?.selectLoop(job)) return false; loadTasks(); return true; }});
    return loopsManager;
  }
  function openLoopTask() { getLoops()?.open(); }


  const modalFocus = new Map();
  function activeModals() { return Array.from(document.querySelectorAll(".grok-modal-overlay.active")); }

  function syncModalState() {
    const viewport = document.querySelector(".app-viewport");
    if (viewport) viewport.inert = activeModals().length > 0;
  }

  function showModal(id) {
    const modal = document.getElementById(id);
    if (!modal) return;
    if (!modal.classList.contains("active")) modalFocus.set(id, document.activeElement);
    modal.classList.add("active");
    syncModalState();
    modal.querySelector?.('[role="dialog"]')?.focus();
  }

  function hideModal(id, discardConfirmed = false) {
    if ((id === "bot-config-modal" && (roleEditor().saving || settingsManager?.busy || (!discardConfirmed && permissionsManager?.busy))) || (id === "workflows-modal" && (workflowsManager?.busy || (!discardConfirmed && workflowsManager && !workflowsManager.canDiscard()))) || (id === "project-folder-modal" && projectManager?.busy)) return;
    if (id === "bot-config-modal") {
      if (!discardConfirmed && (!roleEditor().canDiscard() || (settingsManager && !settingsManager.canDiscard()))) return;
      roleEditor().discard();
      settingsManager?.hide();
      if (settingsManager?.dirty) settingsManager.edit(settingsManager.providers.find(provider => provider.id === settingsManager.selected) || null, true);
    }
    if ((id === "loop-task-modal" || id === "loops-modal") && loopsManager && !loopsManager.canClose(id)) return;
    if (id === "workflows-modal") workflowsManager?.revert(); // discard already confirmed above
    if(id==="retry-task-modal"&&retryBusy)return;
    document.getElementById(id)?.classList.remove("active");
    syncModalState();
    modalFocus.get(id)?.focus?.();
    modalFocus.delete(id);
    if (id === "loop-task-modal" || id === "loops-modal") loopsManager?.closed(id);
  }

  function setAttachMenu(open) {
    document.getElementById("quick-attach-menu").style.display = open ? "flex" : "none";
    document.getElementById("btn-quick-attach").setAttribute("aria-expanded", String(open));
  }

  function toggleFilesDrawer() {
    if (!currentProject) return;
    const drawer = document.getElementById("files-drawer");
    const open = !drawer.classList.contains("open");
    if (workspaceLayout) workspaceLayout.setOpen(open);
    else { drawer.classList.toggle("open", open); document.getElementById("btn-context-files").setAttribute("aria-expanded", String(open)); }
    syncMemberStream();
    if (open) { loadFiles(); document.getElementById("btn-close-files").focus?.(); }
    else document.getElementById("btn-context-files").focus?.();
  }

  function handleWorkspaceKeydown(event) {
    // Native SSH dialogs own their focus trap and cancel action above Settings.
    if (document.querySelector?.("dialog[open]")) return;
    const modal = activeModals().at(-1);
    if (modal) {
      if (event.key === "Escape") { event.preventDefault(); hideModal(modal.id); }
      if (event.key === "Tab") {
        const focusable = Array.from(modal.querySelectorAll('button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex="0"]')).filter(el => el.getClientRects().length);
        const first = focusable[0], last = focusable.at(-1);
        if (!first) { event.preventDefault(); return; }
        if (event.shiftKey && (document.activeElement === first || !focusable.includes(document.activeElement))) { event.preventDefault(); last.focus(); }
        else if (!event.shiftKey && (document.activeElement === last || !focusable.includes(document.activeElement))) { event.preventDefault(); first.focus(); }
      }
      return;
    }
    if (event.key === "Escape" && document.getElementById("quick-attach-menu").style.display !== "none") {
      setAttachMenu(false); document.getElementById("btn-quick-attach").focus();
    } else if (event.key === "Escape" && document.getElementById("files-drawer").classList.contains("open")) toggleFilesDrawer();
  }

  function handleComposerKeydown(event) {
    if (mainContextUI()?.keydown(event)) return;
    if (currentProject && !isLoopConversation() && composerHistory?.keydown(event, document.getElementById("chat-input-text"), draftKey())) { saveComposerDraft(); return; }
    if (event.key === "Enter" && !event.shiftKey && !event.isComposing && event.keyCode !== 229) {
      event.preventDefault();
      if (document.getElementById("chat-input-text").value.trim() || chatAttachments?.has()) handleSendOrStop();
    }
  }

  let pluginsUI;
  function pluginSettings() {
    return pluginsUI ||= new window.BotsTeamPlugins({api:apiFetch, language:()=>currentLang, notice:showNotice, capability:capabilityLabel, translate:t});
  }
  function loadPluginsList() { return pluginSettings().load(); }
  function renderPluginsTable(plugins) { return pluginSettings().render(plugins); }

  // Settings → Skills & memory has two sub-views; memory is loaded only while it is shown.
  let skillsView = "skills";
  function showSkillsView(view) {
    skillsView = view === "memory" ? "memory" : "skills";
    for (const key of ["skills", "memory"]) {
      const active = key === skillsView, tab = document.getElementById(`btn-subnav-${key}`), pane = document.getElementById(`subpane-${key}-content`);
      tab?.classList.toggle("active", active); tab?.setAttribute("aria-selected", String(active));
      if (pane) pane.style.display = active ? "flex" : "none";
    }
    if (skillsView === "memory") loadKnowledgeList();
  }
  function memoryViewOpen() {
    return skillsView === "memory" && settingsManager?.tab === "skills" && document.getElementById("bot-config-modal").classList.contains("active");
  }

  function reloadPlugins() { return pluginSettings().reload(); }

  function loadKnowledgeList() {
    if (!knowledgeManager) {
      knowledgeManager = new window.BotsTeamKnowledge(apiFetch, () => currentProject, () => employees, () => currentLang, employeeDisplayName);
    }
    knowledgeManager.refresh();
  }

  // --- Event Listeners Attachment ---

  function setupEventListeners() {
    window.BotsTeamMemoryBar?.configure({api:apiFetch,project:()=>currentProject?.id||"",employeeName:id=>{const member=employees.find(e=>e.id===id);return member?employeeDisplayName(member):"";}}); window.addEventListener("botsteam-open-memory", event => {
      const ref = event.detail;
      if (!ref || typeof ref.id !== "string" || !Number.isInteger(ref.revision)) return;
      openBotSettings("skills");
      if (settingsManager?.tab !== "skills" || !document.getElementById("bot-config-modal").classList.contains("active")) return;
      showSkillsView("memory"); knowledgeManager?.showReference(ref.id, ref.revision, ref.intent);
    });
    workspaceLayout = new window.BotsTeamLayout(); workspaceLayout.init();
    const openTurn = (...args) => getFileEditor().openTurn(...args);
    deliveryUI = new window.BotsTeamDelivery({api:apiFetch,project:()=>currentProject,language:()=>currentLang,open:openTurn});
    if (window.BotsTeamTodos) todoDock = new window.BotsTeamTodos.TodoDock(document.getElementById("todo-dock"), {language:()=>currentLang,name:id=>{const member=employees.find(e=>e.id===id);return member?employeeDisplayName(member):"";}});
    if(window.BotsTeamQuestions)questionInbox=new window.BotsTeamQuestions.Inbox(document.getElementById("question-stack"),{language:()=>currentLang,project:()=>currentProject?.id||"",fetch:apiFetch,visible:q=>taskInCurrentView({channel:q.channel,assigned_employee_id:q.employee_id,conversation_id:q.conversation_id}),name:id=>{const member=employees.find(e=>e.id===id);return member?employeeDisplayName(member):"";},notice:showNotice,changed:()=>{questionDialog?.refresh();window.BotsTeamLoops?.syncAttention({loops:conversationsUI?.loopConversations,questions:[...questionInbox?.items?.values()||[]],permissions:permissionSnapshot,tasks:lastLoadedTasks,english:currentLang==="en"});}});
    if(window.BotsTeamPrompts)questionDialog=new window.BotsTeamPrompts.QuestionDialog(document.getElementById("question-dialog"),document.getElementById("question-stack"),{language:()=>currentLang,scope:timelineKey,pending:id=>questionInbox?.items.get(id)});
    if(window.BotsTeamLongConversation)longConversation=new window.BotsTeamLongConversation(document.getElementById("batch-navigation"),{english:()=>currentLang==="en",timeline:()=>document.getElementById("chat-timeline"),scroll:()=>timelineScroll,cards:()=>taskCards,todos:id=>taskStreams[id]?.todos,name:id=>{const member=employees.find(e=>e.id===id);return member?employeeDisplayName(member):id;},focus:focusTask});
    if(window.BotsTeamCredentials)credentialInbox=new window.BotsTeamCredentials({api:apiFetch,language:()=>currentLang,notice:showNotice});
    if (window.BotsTeamConversations) conversationsUI = new window.BotsTeamConversations({api:conversationHistoryAPI,project:()=>isDirectoryless()?null:currentProject,language:()=>currentLang,icon:mountIcon,onSelect:selectConversation,onRemoved:conversationRemoved,onDeleteState:updateWorkspaceUI,onLoaded:timelineConversationsLoaded,onLoadFailure:timelineConversationsFailed,notice:showNotice,rerender:renderConversationRail,onLoopOpen:loadTasks});
    const historyOptions = {api:apiFetch, language:()=>currentLang, navigation:()=>chatNavigation, busy:()=>dispatchBusy||retryBusy||workspaceAttachBusy||conversationsUI?.busy, canLeave:canLeaveProject, project:()=>currentProject, activateProject:(project,view)=>{viewSwitchSequence++;return activateProject(project,view);}, conversations:()=>conversationsUI, loadTasks, focusTask, ready:()=>!timelineLoad||timelineLoad.status==="ready", locate:node=>timelineScroll?.hold(node)}; window.BotsTeamHistoryNavigation?.init(historyOptions); window.BotsTeamNotifications?.init({api:apiFetch, language:()=>currentLang, notice:showNotice, showModal, hideModal, navigate:window.BotsTeamHistoryNavigation?.(historyOptions), projectName:id=>{const p=projects.find(x=>x.id===id);return p?projectDisplayName(p):"";}, employeeName:id=>{const m=employees.find(e=>e.id===id);return m?employeeDisplayName(m):"";}, viewing:()=>currentProject&&!activeModals().length?{project_id:currentProject.id,conversation_id:currentView.type==="project"?currentConversationId:"",employee_id:currentView.type==="bot"?currentView.id:""}:null, refreshActions:()=>Promise.allSettled([pollPermissions(),questionInbox?.refresh()]), openCredential:async id=>{await credentialInbox?.refresh();return credentialInbox?.current?.id===id;}, openLoops:()=>{openLoopTask();return !!document.getElementById("loops-modal")?.classList.contains("active");}});
    if (window.BotsTeamRecentRail) recentRail = new window.BotsTeamRecentRail({...historyOptions, navigation:()=>`${viewSwitchSequence}:${chatNavigation}`, query:()=>sidebarSearchQuery, name:id=>{const emp=employees.find(e=>e.id===id); return emp && employeeDisplayName(emp);}, selected:r=>currentProject?.id===r.project_id && (r.channel==="direct" ? currentView.type==="bot" && currentView.id===r.employee_id : currentView.type==="project" && currentConversationId===r.conversation_id), notice:msg=>showNotice(msg,true)});
    if(window.BotsTeamAttachments)chatAttachments=new window.BotsTeamAttachments.Attachments({api:apiFetch,language:()=>currentLang,notice:showNotice,change:updateSendStopButton,running:()=>activeTaskIDs.size>0,disabled:()=>dispatchBusy||workspaceAttachBusy||historyMutationBusy()||isLoopConversation(),allowLargePaste:()=>!(window.BotsTeamWorkspace?.isRemote?.(currentProject)&&!window.BotsTeamCapabilities?.supports?.(dispatchEmployee(),"attachments_remote")),scope:()=>({key:draftKey(),project_id:currentProject?.id||"",conversation_id:currentView.type==="bot"?"":currentConversationId,channel:currentView.type==="bot"?"direct":"project",employee_id:currentView.type==="bot"?currentView.id:conversationTarget()==="team"?currentProject?.leader_employee_id:conversationTarget()})});
    if(window.BotsTeamReviewComments)reviewComments=new window.BotsTeamReviewComments.ReviewComments({language:()=>currentLang,scope:()=>draftKey(),change:updateSendStopButton,notice:showNotice,open:(p,m,l)=>openFile(p,m,l)});
    if(window.BotsTeamQueuePolish)queuePolish=new window.BotsTeamQueuePolish.QueuePolish({api:apiFetch,language:()=>currentLang,scope:()=>draftKey(),notice:showNotice,tasks:()=>lastLoadedTasks.filter(taskInCurrentView),runningRoot:currentSteerRoot,onDraftChanged:updateSendStopButton,refreshTasks:()=>loadTasks(true)});
    if(window.BotsTeamConnectionHealth){connectionHealth=new window.BotsTeamConnectionHealth.ConnectionHealth({isStreamOpen:()=>streams?.main?.source?.readyState===1,reconnect:()=>startSSE(false)});connectionHealth.bind();}
    if (window.BotsTeamTurnChanges) turnChangesUI = new window.BotsTeamTurnChanges({api:apiFetch,project:()=>currentProject,language:()=>currentLang,open:openTurn,name:id=>{const member=employees.find(e=>e.id===id);return member?employeeDisplayName(member):"";}});
    if (window.BotsTeamTurnUsage) turnUsageUI = new window.BotsTeamTurnUsage({api:apiFetch,project:()=>currentProject,scope:()=>draftKey(),language:()=>currentLang,name:id=>{const member=employees.find(e=>e.id===id);return member?employeeDisplayName(member):"";}});
    if (conversationUI) conversationUI.footer = (group,latest) => window.BotsTeamTurnChanges.footer(group,[turnChangesUI?.card(group,latest),turnUsageUI?.card(group)]);
    workbench = new window.BotsTeamWorkbench({
      api: apiFetch, project: () => currentProject, language: () => currentLang, refreshFiles: loadFiles, openFile, openTurn, notice: showNotice, layout: workspaceLayout,
      download: (path, source) => downloadRemote(path, false, false, source),
      recoverRemote: () => openBotSettings("remote-ssh"),
      browserContext, activity: () => activityProjection, syncMemberStream,
      task: (id) => lastLoadedTasks.find(t => t.id === id) || taskCards[id]?.currentTask, tasks: () => lastLoadedTasks,
      employee: (id) => employees.find(e => e.id === id),
      employeeDisplayName, roleLabel,
      delivery: () => deliveryUI,
      avatar: (container, emp, size) => mountBotAvatar(container, emp, size),
      planWork: (taskID) => {
        const task = lastLoadedTasks.find(t => t.id === taskID) || taskCards[taskID]?.currentTask;
        const rootID = task?.parent_id || taskID;
        for (const [index, entry] of plansFor(rootID,true).entries()) {
          const work = (entry.plan.tasks || []).find(w => w.task_id === taskID || w.key === taskID);
          if (work) return {...work,batch:{id:entry.id,number:index+1,title:entry.plan.summary||""}};
        }
        return null;
      },
      interrupt: (taskID) => { const ref = taskCards[taskID]; if (ref) return ref.currentTask?.parent_id ? interruptBot(ref.currentTask.parent_id,ref.empId) : interruptTask(ref); },
      continue: (taskID) => { const ref = taskCards[taskID] || taskRef(taskID); if (ref) continueTask(ref); },
      retry: (taskID) => { const ref = taskCards[taskID] || taskRef(taskID); if (ref) openRetry(ref); },
      // Member detail: the Run's full final reply and the member's own checklist.
      reply: finalReply, todos: taskID => taskStreams[taskID]?.todos
    });
    workbench.init();
    window.workbench = workbench;
    permissionsManager = new window.BotsTeamPermissions({ api: apiFetch, project: () => isDirectoryless()?null:currentProject, language: () => currentLang, onChange: pollPermissions, onState: () => composerControls?.refresh() });
    permissionsManager.init();
    if(window.BotsTeamMCP){mcpManager=new window.BotsTeamMCP({api:apiFetch,project:()=>currentProject,language:()=>currentLang});mcpManager.init();}
    if (window.BotsTeamBotFast) botFastManager = new window.BotsTeamBotFast({
      api: apiFetch, employees: () => employees, providers: () => configuredProviders, language: () => currentLang, name: employeeDisplayName, notice: showNotice,
      onRefresh: () => roles?.renderFallbackFast(),
      onSaved: saved => { employees = employees.map(employee => employee.id === saved.id ? { ...employee, fast_mode: !!saved.fast_mode, fast_mode_supported: !!saved.fast_mode_supported } : employee); renderSidebarBots(); }
    });
    composerControls = new window.BotsTeamComposer({
      project: () => currentProject, projects: () => projects, view: () => currentView, language: () => currentLang, conversations: () => currentView.type === "project" ? conversationsUI : null,
      employees: () => employees.filter(targetAvailable), teamReady: () => dispatchAvailable("team"), providers: () => configuredProviders, permissions: () => permissionsManager,
      target: () => currentView.type === "bot" ? currentView.id : conversationTarget(), employee: () => dispatchEmployee(),
      rosterStatus: () => rosterStatus, retryRoster: loadEmployees,
      employeeName: employeeDisplayName, projectName: projectDisplayName, model: modelForEmployee,
      context: mainContextUI, navigation: () => chatNavigation,
      setTarget: id => { if (!dispatchAvailable(id)) return; const select=document.getElementById("dispatch-target-select");select.value=id;select.dispatchEvent(new Event("change",{bubbles:true})); },
      changeWorkspace: async id => currentView.type === "bot" ? changeBotWorkspace(id) : switchProject(id),
      workspaceBusy: () => workspaceAttachBusy,
      addWorkspace: () => projectManager?.open(currentView.type === "bot" ? {...currentView} : undefined), openSettings: openBotSettings, notice: showNotice,
      addRemoteWorkspace: () => projectManager?.openRemote(currentView.type === "bot" ? {...currentView} : undefined),
      saveModel: async (employee,provider,model,thinking) => {
        if(currentView.type==="project"){await conversationsUI.saveModel(employee.id,{provider_id:provider,model_id:model.id,thinking_level:thinking});return;}
        const response=await apiFetch(`/api/employees/${encodeURIComponent(employee.id)}`,{method:"POST",body:{provider_id:provider,model_id:model.id,thinking_level:thinking}}),data=await response.json();
        if(!response.ok)throw new Error(data?.error||`HTTP ${response.status}`);
        if(data?.id!==employee.id || data.provider_id!==provider || data.model_id!==model.id)throw new Error(currentLang === "en" ? "Bot model change not confirmed." : "未确认 Bot 模型变更。");
        await loadEmployees();
      }, resetModel: employee => conversationsUI.saveModel(employee.id,null), conversationScoped: () => currentView.type === "project"
    });
    composerControls.init();
    setupTimelineScroll();
    document.getElementById("btn-close-retry").addEventListener("click",()=>hideModal("retry-task-modal"));
    document.getElementById("btn-new-loop").addEventListener("click", openLoopTask);
    document.getElementById("btn-sidebar-workflows").addEventListener("click", () => { const manager = getWorkflows(); if (!manager) return; manager.mount(document.getElementById("workflows-settings-root")); manager.load(); showModal("workflows-modal"); });
    document.getElementById("btn-close-workflows-x").addEventListener("click", () => hideModal("workflows-modal"));
    document.getElementById("btn-loop-manage").addEventListener("click", openLoopTask);
    document.getElementById("btn-loop-leave").addEventListener("click", () => conversationsUI?.leaveLoop());
    document.getElementById("retry-task-form").addEventListener("submit",event=>{event.preventDefault();continueTask(null,true);});
    document.getElementById("bot-workspace-select").addEventListener("change", event => changeBotWorkspace(event.target.value));
    document.getElementById("btn-bot-workspace-folder").addEventListener("click", () => { composerControls?.close(false); projectManager?.open(currentView.type === "bot" ? {...currentView} : undefined); });
    // Top Bar Actions
    document.getElementById("btn-close-files").addEventListener("click", toggleFilesDrawer);
    document.getElementById("btn-context-files")?.addEventListener("click", toggleFilesDrawer);
    getFileEditor().bind();
    document.getElementById("btn-download-project")?.addEventListener("click", () => downloadRemote("", true));
    document.getElementById("btn-dismiss-notice").addEventListener("click", () => showNotice(""));
    document.addEventListener("keydown", handleWorkspaceKeydown);
    document.querySelectorAll(".grok-modal-overlay").forEach(modal => {
      modal.addEventListener("click", event => { if (event.target === modal) hideModal(modal.id); });
    });

    // Sidebar Actions
    projectManager = new window.BotsTeamProjects({
      api: apiFetch, language: () => currentLang, showModal, hideModal, notice: showNotice, openSettings: openBotSettings,
      onOpen: openProjectFromPicker,
      beforeRemove: canDeleteProject, onRemoved: projectRemoved,
      onDeleteState: () => { renderSidebarProjects(); updateWorkspaceUI(); },
      // A remote host became ready again: refresh the current remote project's files.
      onReady: status => { if (window.BotsTeamWorkspace?.isRemote(currentProject)) { loadFiles(); loadTasks(); pollStatus(); refreshRemoteTimeline(status); } }
    });
    projectManager.init();

    document.getElementById("btn-sidebar-cfg-bots").addEventListener("click", () => openBotSettings("bots"));
    // Skills and memory live in one place: Settings → Skills & memory.
    document.getElementById("btn-sidebar-knowledge").addEventListener("click", () => openBotSettings("skills"));
    document.getElementById("btn-sidebar-settings").addEventListener("click", () => openBotSettings("providers"));

    // Settings Modal
    document.getElementById("btn-cancel-bot-cfg").addEventListener("click", () => hideModal("bot-config-modal"));

    getSettings();
    window.BotsTeamChoices?.init();
    roleEditor().init();
    window.addEventListener("beforeunload", handleBeforeUnload);

    // Quick Attach Menu
    const attachBtn = document.getElementById("btn-quick-attach");
    const attachMenu = document.getElementById("quick-attach-menu");
    conversationExport = window.BotsTeamConversationExport?.mount({api:apiFetch, language:()=>currentLang, notice:showNotice, projectName:projectDisplayName,
      view:()=>({project:currentProject, employee:currentView.type==="bot"?currentView.id:"", conversation:currentConversationId, chat:conversationsUI?.current(), navigation:chatNavigation, mayRead:!historyMutationBusy(), legacy:isDirectoryless()||!!timelineLoad?.conversations}),
      botName:id=>{const bot=employees.find(member=>member.id===id);return bot?employeeDisplayName(bot):"";}, clearNotice:version=>{if(noticeVersion===version)showNotice("");}, closeMenu:()=>{setAttachMenu(false);attachBtn?.focus?.({preventScroll:true});}});
    attachBtn?.addEventListener("click", e => {
      e.stopPropagation(); // the document handler below would close it again
      const open = attachMenu?.style.display === "none";
      if (open) composerControls?.close(false); // one composer overlay at a time
      setAttachMenu(open);
    });
    document.addEventListener("click", () => {
      setAttachMenu(false);
    });
    document.getElementById("btn-attach-imagegen")?.addEventListener("click", () => { setAttachMenu(false); openBotSettings("image-generation"); });
    document.getElementById("btn-attach-files")?.addEventListener("click", () => {
      workbench?.open(); workbench?.select("files"); loadFiles();
    });
    document.getElementById("btn-attach-knowledge")?.addEventListener("click", () => { setAttachMenu(false); openBotSettings("skills"); });

    // Sidebar Search input
    document.getElementById("sidebar-search-input")?.addEventListener("input", e => {
      sidebarSearchQuery = e.target.value.toLowerCase().trim();
      renderSidebarBots();
      renderSidebarProjects();
    });
    document.getElementById("btn-subnav-skills")?.addEventListener("click", () => showSkillsView("skills"));
    document.getElementById("btn-subnav-memory")?.addEventListener("click", () => showSkillsView("memory"));

    document.getElementById("btn-add-project-skill")?.addEventListener("click", () => {
      const drawer = document.getElementById("skill-editor-drawer");
      if (drawer) {
        drawer.open = true;
        document.getElementById("skill-name-input")?.focus();
      }
    });

    document.getElementById("btn-cancel-skill")?.addEventListener("click", () => {
      const drawer = document.getElementById("skill-editor-drawer");
      if (drawer) drawer.open = false;
    });
    // Plugins (Settings → Plugins)
    document.getElementById("btn-reload-plugins").addEventListener("click", reloadPlugins);

    // Sending and stopping are separate; a mode selection alone cannot dispatch.
    document.getElementById("btn-send-stop").addEventListener("click", handleSendOrStop);
    sendModeMenu = new window.BotsTeamSendModeMenu(document.getElementById("send-mode-wrap"), () => { updateSendStopButton(); focusComposer(); });
    document.getElementById("chat-input-text").addEventListener("input", () => { composerHistory?.reset(); saveComposerDraft(); });
    window.addEventListener("pagehide", () => { if (currentProject) composerDrafts.set(draftKey(), document.getElementById("chat-input-text").value); composerDrafts.flush?.(); });
    document.getElementById("dispatch-target-select").addEventListener("change", event => {
      if (!dispatchAvailable(event.target.value)) { renderTargetPicker(); return; }
      if (currentView.type === "project" && currentConversationId && lastLoadedTasks.some(taskInCurrentView)) showNotice(currentLang === "en" ? "This Bot continues the conversation history, which may contain earlier private references. Use a new conversation for separate history." : "此 Bot 将继续使用本对话历史，其中可能已有私有参考。需要隔离历史时请新建对话。");
      if (currentView.type === "project") rememberConversationTarget(currentConversationId || draftKey(), event.target.value);
      composerControls?.refresh();
      filterAndRenderTimeline(); updateWorkspaceUI();
    });

    // Enter key dispatching
    document.getElementById("chat-input-text").addEventListener("keydown", handleComposerKeydown);
  }

  // --- Self Bootstrapping ---
  initSession();
})();
