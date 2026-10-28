// BotsTeam Workbench Desktop App Frontend
// Strictly complies with Content-Security-Policy (no inline JS, safe DOM APIs only).

(function () {
  "use strict";

  let csrfToken = "";
  let projects = [];
  let currentProject = null;
  let employees = [];
  let availableModels = [];
  let currentFile = "";
  let currentFileVersion = "";
  let currentFileProject = "";
  let currentFileContent = "";
  let fileOpenSequence = 0;
  let taskLoadSequence = 0;
  let knowledgeManager = null;
  let taskStreams = {};
  let editingBotId = null; // null represents "new bot" mode
  let activeTaskIDs = new Set();
  let taskCards = {}; // taskID -> DOM element references
  let eventSource = null;

  // Active View State (PI-Desktop & Codex style dual workspace)
  // type: 'project' | 'bot'
  let currentView = { type: "project", id: null };
  let lastLoadedTasks = [];
  let sidebarSearchQuery = "";
  let configuredProviders = [];
  let settingsManager = null;
  let projectManager = null;
  let fileListSequence = 0;
  let dispatchBusy = false;
  let fileSaveBusy = false;
  const composerDrafts = new Map();
  // --- Bilingual Localization (i18n) ---\n
  let currentLang = localStorage.getItem("botsteam_lang") || (navigator.language.startsWith("zh") ? "zh" : "en");

  const i18n = {
    zh: {
      brandTag: "本地工作空间", runsRunning: "个任务运行中", files: "文件", knowledge: "记忆与技能", plugins: "插件", settings: "设置", langSwitch: "EN",
      sidebarProjects: "项目", sidebarBots: "你的团队", dispatchTarget: "交给", send: "发送", stop: "停止", sendTip: "发送 · Enter", stopTip: "停止当前任务", teamOption: "团队 · Leader",
      projectMode: "团队协作", botDirectChat: "直接对话", botSub: "此项目中的任务与对话", newProject: "新建项目", newProjectPrompt: "项目名称：",
      heroTitle: "想一起做点什么？", heroSubtitle: "从一个想法开始，与你的 AI 团队一起完成。", heroDesc: "选择一位 Bot 直接开始，或交给 Leader 协调团队。",
      heroFeat1: "设计一个界面", heroFeat2: "梳理项目结构", heroFeat3: "排查一个问题", heroFeat4: "审查代码",
      drawerTitle: "工作区文件", save: "保存", saved: "已保存", codePlaceholder: "// 编辑文件…", assignBot: "交给", pivotBtn: "停止并重排", soloBtn: "独立执行", teamBtn: "团队执行", inputPlaceholder: "描述你的想法，或交给团队一个任务…",
      approvalTitle: "需要你的授权", approvalTip: "此操作使用你的系统账号执行，并非沙箱。", allowOnce: "仅允许这一次", deny: "拒绝",
      contextLabel: "上下文", compactBtn: "压缩上下文", compacting: "压缩中…", compacted: "已压缩", compactFail: "压缩失败", expandDetails: "执行记录",
      cfgTitle: "设置", cfgSwitchBot: "选择角色", addBot: "添加角色", cfgAvatar: "角色形象", cfgName: "名称", cfgRole: "职责", cfgProvider: "服务商", cfgModel: "模型", syncLeaderModel: "与 Leader 一致", cfgThinking: "思考深度", cfgAutoCompact: "自动压缩上下文", cfgAutoCompactTip: "达到阈值后使用 Pi 原生压缩，保留任务所需信息。", cfgCompactThreshold: "压缩阈值", cfgInstructions: "角色指令", done: "完成", saveApply: "保存角色",
      pluginsTitle: "插件", pluginsTip: "从 .botsteam/plugins/ 发现本地插件。启用后，敏感操作仍需单次授权。", pluginName: "名称", pluginDesc: "说明", pluginDigest: "指纹", pluginStatus: "状态", pluginReload: "重新扫描", pluginClose: "关闭", pluginEnable: "启用", pluginDisable: "停用",
      knowledgeTitle: "记忆与技能", skillsLabel: "项目技能", skillsEmpty: "暂无项目技能。", memoriesLabel: "项目记忆", memoriesEmpty: "暂无项目记忆。", botWorking: "运行中", statusRunning: "进行中", status_running: "进行中", status_completed: "已完成", status_failed: "失败", status_aborted: "已中止", status_cancelled: "已取消", status_interrupted: "已打断", status_pending: "等待中"
    },
    en: {
      brandTag: "Local workspace", runsRunning: "tasks running", files: "Files", knowledge: "Memory & skills", plugins: "Plugins", settings: "Settings", langSwitch: "中",
      sidebarProjects: "Projects", sidebarBots: "Your team", dispatchTarget: "Assign to", send: "Send", stop: "Stop", sendTip: "Send · Enter", stopTip: "Stop current tasks", teamOption: "Team · Leader",
      projectMode: "Team workspace", botDirectChat: "Direct conversation", botSub: "Tasks and conversations in this project", newProject: "New project", newProjectPrompt: "Project name:",
      heroTitle: "What shall we build?", heroSubtitle: "Start with an idea. Make it happen with your AI team.", heroDesc: "Talk directly to a bot, or let Leader coordinate your team.",
      heroFeat1: "Design an interface", heroFeat2: "Explore a codebase", heroFeat3: "Investigate a bug", heroFeat4: "Review code",
      drawerTitle: "Workspace files", save: "Save", saved: "Saved", codePlaceholder: "// Edit file…", assignBot: "Assign to", pivotBtn: "Stop & replan", soloBtn: "Solo run", teamBtn: "Team run", inputPlaceholder: "Share an idea, or give your team a task…",
      approvalTitle: "Your approval is needed", approvalTip: "This runs with your system account, not inside a sandbox.", allowOnce: "Allow once", deny: "Deny",
      contextLabel: "Context", compactBtn: "Compact context", compacting: "Compacting…", compacted: "Compacted", compactFail: "Compaction failed", expandDetails: "Execution log",
      cfgTitle: "Settings", cfgSwitchBot: "Select a role", addBot: "Add role", cfgAvatar: "Persona", cfgName: "Name", cfgRole: "Role", cfgProvider: "Provider", cfgModel: "Model", syncLeaderModel: "Match Leader", cfgThinking: "Thinking depth", cfgAutoCompact: "Auto-compact context", cfgAutoCompactTip: "Use Pi native compaction at the threshold, retaining essential task context.", cfgCompactThreshold: "Compaction threshold", cfgInstructions: "Role instructions", done: "Done", saveApply: "Save role",
      pluginsTitle: "Plugins", pluginsTip: "Local plugins are discovered in .botsteam/plugins/. Sensitive operations still require single-use approval.", pluginName: "Name", pluginDesc: "Description", pluginDigest: "Fingerprint", pluginStatus: "Status", pluginReload: "Rescan", pluginClose: "Close", pluginEnable: "Enable", pluginDisable: "Disable",
      knowledgeTitle: "Memory & skills", skillsLabel: "Project skills", skillsEmpty: "No project skills yet.", memoriesLabel: "Project memories", memoriesEmpty: "No project memories yet.", botWorking: "Working", statusRunning: "In progress", status_running: "In progress", status_completed: "Completed", status_failed: "Failed", status_aborted: "Aborted", status_cancelled: "Cancelled", status_interrupted: "Interrupted", status_pending: "Pending"
    }
  };
  Object.assign(i18n.zh, {
    taskInputLabel: "消息或任务目标", composerNote: "重要操作会先请求授权。请检查 AI 的输出。",
    settingsProviders: "服务商", settingsBots: "模型与角色", settingsSkills: "技能与插件", settingsAppearance: "外观",
    providersDescription: "连接模型服务，再为团队分配可用模型。", providersSaved: "已保存", providerPreset: "服务预设", providerCustom: "自定义", providerID: "服务商标识", providerProtocol: "API 协议",
    providerKeyHint: "密钥仅存于本机配置。编辑已有连接时，留空保留原密钥。", providerModels: "可用模型", providerFetchModels: "获取模型", providerAddModel: "添加", delete: "删除",
    botsDescription: "选择成员的模型、思考深度和工作指令。", avatarAutomatic: "统一机器人形象，随角色自动匹配。",
    skillsDescription: "查看团队知识，管理需要授权的扩展工具。", knowledgeDescription: "记忆按需检索；自动记录不代表已独立验证。", pluginsDescription: "查看本地插件，按需启用并逐次授权。", manage: "管理",
    imageGeneration: "图像生成", imageUnavailableDescription: "尚未接入图像模型，不会生成演示结果。", notConnected: "尚未接入",
    appearanceDescription: "让工作区适合你的习惯。", appearanceTheme: "主题", appearanceThemeHint: "选择浅色、深色，或跟随系统。", appearanceLanguage: "语言", appearanceLanguageHint: "工作区的显示语言。", themeDark: "深色", themeLight: "浅色", themeSystem: "跟随系统", settingsNextTaskHint: "服务商与角色变更仅用于后续任务。"
  });
  Object.assign(i18n.en, {
    taskInputLabel: "Message or task goal", composerNote: "Important operations require approval. Check AI-generated output.",
    settingsProviders: "Providers", settingsBots: "Models & roles", settingsSkills: "Skills & plugins", settingsAppearance: "Appearance",
    providersDescription: "Connect a model service, then assign models to your team.", providersSaved: "Saved", providerPreset: "Service preset", providerCustom: "Custom", providerID: "Provider ID", providerProtocol: "API protocol",
    providerKeyHint: "Keys stay in local configuration. Leave blank to keep an existing key.", providerModels: "Available models", providerFetchModels: "Fetch models", providerAddModel: "Add", delete: "Delete",
    botsDescription: "Choose each member's model, thinking depth and working instructions.", avatarAutomatic: "A consistent robot persona, matched automatically to the role.",
    skillsDescription: "Team knowledge and optional tools that require your approval.", knowledgeDescription: "Memories are recalled on demand. Automatic records are not independently verified.", pluginsDescription: "Manage local plugins with explicit enablement and single-use approval.", manage: "Manage",
    imageGeneration: "Image generation", imageUnavailableDescription: "No image model is connected. No demo results are generated.", notConnected: "Not connected",
    appearanceDescription: "Make the workspace feel right for you.", appearanceTheme: "Theme", appearanceThemeHint: "Choose light, dark, or match your system.", appearanceLanguage: "Language", appearanceLanguageHint: "The workspace display language.", themeDark: "Dark", themeLight: "Light", themeSystem: "System", settingsNextTaskHint: "Provider and role changes apply to subsequent tasks."
  });
  Object.assign(i18n.zh, {
    openLocalFolder: "打开本地文件夹", openProject: "打开项目", localFolderPath: "本地文件夹路径", cancel: "取消",
    folderBrowserHint: "浏览器不能读取本地文件夹的绝对路径。请填写本机路径，或使用桌面 App 的系统文件夹选择器。文件不会上传或复制。",
    folderNameHint: "使用文件夹名称作为项目名；已添加的文件夹会直接打开。", chooseFolderTitle: "从本地项目开始", chooseFolderDescription: "打开一个本地文件夹，或在系统选择器中新建文件夹。团队将在这里读取文件和完成任务。",
    chooseFolderFirst: "先打开本地文件夹，再开始对话…", noProjects: "还没有项目，点击 + 打开文件夹。", noMatches: "没有匹配结果", searchPlaceholder: "搜索项目或成员", ready: "就绪",
    projectLoadError: "无法加载项目：", filesLoadError: "无法加载文件：", sendError: "发送失败，草稿已保留：", stopError: "停止失败：", saveError: "保存失败，修改已保留：", fileOpenError: "无法打开文件：", unsaved: "未保存"
  });
  Object.assign(i18n.en, {
    openLocalFolder: "Open local folder", openProject: "Open project", localFolderPath: "Local folder path", cancel: "Cancel",
    folderBrowserHint: "Browsers cannot provide an absolute local folder path. Enter a path on this computer, or use the desktop app's system folder picker. Files are not uploaded or copied.",
    folderNameHint: "The folder name becomes the project name. Existing folders open without duplicates.", chooseFolderTitle: "Start with a local project", chooseFolderDescription: "Open a local folder, or create one in the system picker. Your team will read files and work in that folder.",
    chooseFolderFirst: "Open a local folder to start a conversation…", noProjects: "No projects yet. Click + to open a folder.", noMatches: "No matching results", searchPlaceholder: "Search projects or team", ready: "Ready",
    projectLoadError: "Could not load projects: ", filesLoadError: "Could not load files: ", sendError: "Send failed; your draft was kept: ", stopError: "Could not stop tasks: ", saveError: "Save failed; your edits were kept: ", fileOpenError: "Could not open file: ", unsaved: "Unsaved"
  });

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

    const langLabel = document.getElementById("lang-label");
    if (langLabel) {
      langLabel.textContent = dict.langSwitch;
    }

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
    openProjectButton.title = t("openLocalFolder");
    openProjectButton.setAttribute("aria-label", t("openLocalFolder"));
    updateWorkspaceUI();

    Object.keys(taskCards).forEach(taskId => {
      const tc = taskCards[taskId];
      if (tc) {
        if (tc.runningPill) tc.runningPill.textContent = t("botWorking");
        if (tc.badge && tc.card) {
          const status = tc.card.classList.contains("is-running") ? "running" : (tc.badge.dataset.status || "completed");
          renderBadgeContent(tc.badge, status);
        }
      }
    });
    pollStatus();
    document.documentElement && (document.documentElement.lang = currentLang === "en" ? "en" : "zh-CN");
    renderSidebarProjects();
    renderSidebarBots();
    renderTargetPicker();
    if (settingsManager) {
      document.getElementById("appearance-language").value = currentLang;
      settingsManager.renderProviders();
      settingsManager.renderModels();
    }
  }

  function setLanguage(language) {
    currentLang = language === "en" ? "en" : "zh";
    localStorage.setItem("botsteam_lang", currentLang);
    applyI18n();
    if (document.getElementById("knowledge-modal").classList.contains("active")) loadKnowledgeList();
  }

  const SVG_NS = "http://www.w3.org/2000/svg";
  function svgEl(tag, attrs = {}) {
    const el = document.createElementNS ? document.createElementNS(SVG_NS, tag) : document.createElement(tag);
    for (const [k, v] of Object.entries(attrs)) {
      el.setAttribute(k, v);
    }
    return el;
  }

  function getBotRoleKey(emp) {
    if (!emp) return "custom";
    const id = emp.id || "";
    const role = emp.role || "";
    if (id === "bot_leader" || role === "leader") return "leader";
    if (id === "bot_architect" || role === "architect") return "architect";
    if (id === "bot_backend_senior" || (role === "backend" && (emp.name || "").includes("高级"))) return "backend_senior";
    if (id === "bot_backend_junior" || (role === "backend" && (emp.name || "").includes("初级"))) return "backend_junior";
    if (id === "bot_frontend" || (role === "frontend" && !(emp.name || "").includes("初级"))) return "frontend";
    if (id === "bot_frontend_junior" || (role === "frontend" && (emp.name || "").includes("初级"))) return "frontend_junior";
    if (id === "bot_reviewer" || role === "reviewer") return "reviewer";
    if (role === "backend") return "backend_senior";
    if (role === "frontend") return "frontend";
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

  function roleLabel(role) {
    const zh = { leader: "团队主管", architect: "架构师", backend: "后端工程师", frontend: "前端工程师", reviewer: "代码审查" };
    const en = { leader: "Team lead", architect: "Architect", backend: "Backend engineer", frontend: "Frontend engineer", reviewer: "Code reviewer" };
    return (currentLang === "en" ? en : zh)[role] || role;
  }

  function getLeaderEmployee() {
    return employees.find(e => e.role === "leader") || employees[0] || null;
  }

  async function apiFetch(path, opts = {}) {
    opts.headers = opts.headers || {};
    if (opts.body && typeof opts.body === "object" && !(opts.body instanceof FormData)) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(opts.body);
    }
    if (csrfToken && opts.method && opts.method !== "GET" && opts.method !== "HEAD") {
      opts.headers["X-Botsteam-CSRF"] = csrfToken;
    }
    return await fetch(path, opts);
  }

  function showNotice(message, error = false) {
    const notice = document.getElementById("workspace-notice");
    document.getElementById("workspace-notice-text").textContent = message;
    notice.hidden = !message;
    notice.classList.toggle("is-error", error);
    notice.setAttribute("role", error ? "alert" : "status");
  }

  function updateWorkspaceUI() {
    const hasProject = !!currentProject;
    const input = document.getElementById("chat-input-text");
    input.disabled = !hasProject;
    input.placeholder = t(hasProject ? "inputPlaceholder" : "chooseFolderFirst");
    ["dispatch-target-select", "btn-context-files", "btn-attach-files", "btn-sidebar-knowledge"].forEach(id => {
      document.getElementById(id).disabled = !hasProject;
    });
    document.getElementById("btn-welcome-project").hidden = hasProject;
    document.getElementById("hero-title-el").textContent = t(hasProject ? "heroTitle" : "chooseFolderTitle");
    document.getElementById("hero-desc-el").textContent = t(hasProject ? "heroDesc" : "chooseFolderDescription");
    updateContextBarUI();
    updateSendStopButton();
    updateEditorState();
  }

  // --- Session & Bootstrap (Seamless Desktop Auth) ---

  async function initSession() {
    try {
      const res = await fetch("/api/session", { method: "POST" });
      if (res.ok) {
        const data = await res.json();
        csrfToken = data.csrf;
        startApp();
        return;
      }
    } catch (e) {}

    setTimeout(async () => {
      try {
        const res = await fetch("/api/session");
        if (res.ok) {
          const data = await res.json();
          csrfToken = data.csrf;
          startApp();
        }
      } catch (err) {}
    }, 400);
  }

  function startApp() {
    setupEventListeners();
    applyI18n();
    loadProjects();
    loadEmployees();
    loadAvailableModels();
    loadProviders();
    setInterval(pollStatus, 3000);
    setInterval(pollPermissions, 1500);
  }

  // --- Projects, Sidebar & Status ---

  async function loadProjects() {
    try {
      const res = await apiFetch("/api/projects");
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      projects = Array.isArray(data) ? data : [];
      const legacySelect = document.getElementById("project-select");
      if (legacySelect) {
        legacySelect.replaceChildren();
        projects.forEach(p => {
          const opt = document.createElement("option");
          opt.value = p.id;
          opt.textContent = p.name || p.id;
          legacySelect.appendChild(opt);
        });
      }
      renderSidebarProjects();
      if (projects.length && !currentProject) {
        const saved = localStorage.getItem("botsteam_project");
        switchProject((projects.find(project => project.id === saved) || projects[0]).id);
      } else updateWorkspaceUI();
    } catch (error) { showNotice(t("projectLoadError") + error.message, true); }
  }

  function renderSidebarProjects() {
    const list = document.getElementById("sidebar-project-list");
    if (!list) return;
    list.replaceChildren();

    const filtered = projects.filter(p => {
      if (!sidebarSearchQuery) return true;
      return `${p.name || p.id || ""} ${p.root_path || ""}`.toLowerCase().includes(sidebarSearchQuery);
    });
    if (!filtered.length) {
      const empty = document.createElement("p");
      empty.className = "sidebar-empty";
      empty.textContent = t(sidebarSearchQuery ? "noMatches" : "noProjects");
      list.appendChild(empty);
    }

    filtered.forEach(p => {
      const item = document.createElement("button");
      item.type = "button";
      const isSelected = (currentView.type === "project" && currentProject?.id === p.id);
      item.className = "sidebar-item" + (isSelected ? " is-active" : "");
      item.dataset.projectId = p.id;
      item.title = p.root_path || p.name || p.id;
      if (isSelected) item.setAttribute("aria-current", "page");

      const avatar = document.createElement("span");
      avatar.className = "sidebar-item-avatar";
      mountIcon(avatar, "folder", 18);

      const name = document.createElement("span");
      name.className = "sidebar-item-name";
      name.textContent = p.name || p.id;

      const info = document.createElement("span");
      info.className = "project-item-info";
      info.appendChild(name);
      if (p.root_path) {
        const path = document.createElement("span");
        path.className = "sidebar-project-path";
        path.textContent = p.root_path;
        info.appendChild(path);
      }
      item.appendChild(avatar);
      item.appendChild(info);
      item.addEventListener("click", () => switchProject(p.id));
      list.appendChild(item);
    });
  }

  function renderSidebarBots() {
    const list = document.getElementById("sidebar-bot-list");
    if (!list) return;
    list.replaceChildren();

    const filtered = employees.filter(emp => {
      if (!sidebarSearchQuery) return true;
      return (emp.name || "").toLowerCase().includes(sidebarSearchQuery) ||
             (emp.role || "").toLowerCase().includes(sidebarSearchQuery);
    });
    if (!filtered.length) {
      const empty = document.createElement("p");
      empty.className = "sidebar-empty";
      empty.textContent = t("noMatches");
      list.appendChild(empty);
    }

    filtered.forEach(emp => {
      const item = document.createElement("button");
      item.type = "button";
      const isSelected = (currentView.type === "bot" && currentView.id === emp.id);
      const isRunning = isEmployeeRunning(emp.id);

      item.className = "sidebar-item sidebar-bot-item" + (isSelected ? " is-active" : "") + (isRunning ? " is-running" : "");
      item.dataset.botId = emp.id;
      if (isSelected) item.setAttribute("aria-current", "page");

      const avatar = document.createElement("span");
      avatar.className = "sidebar-item-avatar";
      mountBotAvatar(avatar, emp, 28);

      const info = document.createElement("div");
      info.className = "sidebar-bot-info";

      const topRow = document.createElement("div");
      topRow.className = "sidebar-bot-top-row";

      const name = document.createElement("span");
      name.className = "sidebar-item-name sidebar-bot-name";
      name.textContent = emp.name;

      const time = document.createElement("span");
      time.className = "sidebar-bot-time";
      time.textContent = isRunning ? (currentLang === "en" ? "Active" : "运行中") : (currentLang === "en" ? "Ready" : "就绪");

      topRow.appendChild(name);
      topRow.appendChild(time);

      const sub = document.createElement("div");
      sub.className = "sidebar-bot-sub";
      sub.textContent = roleLabel(emp.role);

      info.appendChild(topRow);
      info.appendChild(sub);

      const dot = document.createElement("span");
      dot.className = "sidebar-item-dot" + (isRunning ? " sidebar-bot-dot" : "");

      item.appendChild(avatar);
      item.appendChild(info);
      item.appendChild(dot);

      item.addEventListener("click", () => {
        switchView({ type: "bot", id: emp.id });
      });

      list.appendChild(item);
    });
  }

  function isEmployeeRunning(empId) {
    return Array.from(activeTaskIDs).some(taskId => {
      const card = taskCards[taskId];
      return card && card.card && card.card.classList.contains("is-running") && card.empId === empId;
    });
  }

  function switchView(view) {
    currentView = view;
    renderSidebarProjects();
    renderSidebarBots();
    updateWorkspaceUI();
    syncTargetPickerWithView();
    filterAndRenderTimeline(lastLoadedTasks);
  }

  function updateContextBarUI() {
    const avatar = document.getElementById("context-view-avatar");
    const title = document.getElementById("context-view-title");
    const subtitle = document.getElementById("context-view-subtitle");
    const pill = document.getElementById("context-mode-pill");

    if (currentView.type === "bot") {
      const bot = employees.find(e => e.id === currentView.id);
      if (bot) {
        if (avatar) mountBotAvatar(avatar, bot, 32);
        if (title) title.textContent = bot.name;
        if (subtitle) subtitle.textContent = `${roleLabel(bot.role)} · ${currentProject?.name || t("chooseFolderFirst")}`;
        if (pill) pill.textContent = t("botDirectChat");
      }
    } else {
      if (avatar) mountIcon(avatar, "folder", 22);
      if (title) title.textContent = currentProject ? (currentProject.name || currentProject.id) : t("brandTag");
      if (subtitle) subtitle.textContent = currentProject?.root_path || t("chooseFolderFirst");
      if (pill) pill.textContent = t("projectMode");
    }
    if (subtitle) subtitle.title = currentProject?.root_path || "";
  }

  function syncTargetPickerWithView() {
    const targetSelect = document.getElementById("dispatch-target-select");
    const legacySelect = document.getElementById("assign-bot-select");

    if (currentView.type === "bot") {
      if (targetSelect) targetSelect.value = currentView.id;
      if (legacySelect) legacySelect.value = currentView.id;
    } else {
      if (targetSelect) targetSelect.value = "team";
    }
  }

  function switchProject(projectID) {
    const next = projects.find(p => p.id === projectID);
    if (!next) return false;
    if (next.id === currentProject?.id) {
      currentProject = next;
      switchView({ type: "project", id: next.id });
      return true;
    }
    if (currentFile && document.getElementById("code-content").value !== currentFileContent &&
        !confirm(currentLang === "zh" ? "有未保存的文件修改，丢弃并切换项目？" : "Discard unsaved edits and switch project?")) {
      const legacySelect = document.getElementById("project-select");
      if (legacySelect && currentProject) legacySelect.value = currentProject.id;
      return false;
    }
    const composer = document.getElementById("chat-input-text");
    if (currentProject) composerDrafts.set(currentProject.id, composer.value);
    composer.value = composerDrafts.get(next.id) || "";
    currentProject = next;
    currentView = { type: "project", id: next.id };
    localStorage.setItem?.("botsteam_project", next.id);

    const legacySelect = document.getElementById("project-select");
    if (legacySelect) legacySelect.value = next.id;

    fileOpenSequence++;
    currentFile = currentFileVersion = currentFileProject = currentFileContent = "";
    fileListSequence++;
    taskLoadSequence++;
    lastLoadedTasks = [];
    document.getElementById("code-content").value = "";
    document.getElementById("editor-current-path").textContent = "";
    document.getElementById("editor-pane").style.display = "none";
    taskCards = {};
    activeTaskIDs.clear();
    knowledgeManager?.reset();
    if (document.getElementById("knowledge-modal").classList.contains("active")) loadKnowledgeList();
    taskStreams = {};

    document.getElementById("approval-banner").classList.remove("active");
    document.getElementById("approval-inbox").replaceChildren();
    document.getElementById("file-list").replaceChildren();
    renderSidebarProjects();
    renderSidebarBots();
    renderTargetPicker();
    renderTimeline([]);
    updateWorkspaceUI();

    startSSE();
    loadTasks();
    loadFiles();
    return true;
  }

  async function pollStatus() {
    try {
      const res = await apiFetch("/api/status");
      const data = await res.json();
      const label = document.getElementById("active-runs-label");
      const activeCount = data.active_runs || 0;
      if (label) {
        label.textContent = activeCount ? `${activeCount} ${t("runsRunning")}` : t("ready");
      }
      const indicator = document.querySelector(".status-indicator");
      if (indicator) {
        if (activeCount > 0) {
          indicator.classList.add("is-busy");
        } else {
          indicator.classList.remove("is-busy");
        }
      }
      updateSendStopButton();
      renderSidebarBots();
    } catch (e) {}
  }

  // --- Permission Approvals (Single-use leases) ---

  async function pollPermissions() {
    if (!currentProject) return;
    const projectID = currentProject.id;
    try {
      const res = await apiFetch(`/api/permissions?project_id=${encodeURIComponent(projectID)}`);
      const reqs = await res.json();
      if (res.ok && projectID === currentProject?.id) renderPermissions(reqs);
    } catch (e) {}
  }

  function renderPermissions(reqs) {
    const banner = document.getElementById("approval-banner");
    const inbox = document.getElementById("approval-inbox");
    inbox.replaceChildren();

    const pending = (reqs || []).filter(r => r.status === "pending");
    if (pending.length === 0) {
      banner.classList.remove("active");
      return;
    }

    banner.classList.add("active");

    pending.forEach(req => {
      const card = document.createElement("div");
      card.className = "approval-card";

      const desc = document.createElement("div");
      desc.className = "approval-desc";
      const icon = req.capability === "shell" ? "💻" : (req.capability === "plugin_execute" ? "🔌" : "📝");
      desc.textContent = `${icon} [${req.capability}] ${req.resource} — ${req.reason}`;

      const actions = document.createElement("div");
      actions.className = "approval-action-btns";

      const allowBtn = document.createElement("button");
      allowBtn.className = "approval-btn-allow";
      allowBtn.textContent = t("allowOnce");
      allowBtn.addEventListener("click", () => resolvePermission(req.id, true));

      const denyBtn = document.createElement("button");
      denyBtn.className = "approval-btn-deny";
      denyBtn.textContent = t("deny");
      denyBtn.addEventListener("click", () => resolvePermission(req.id, false));

      actions.appendChild(allowBtn);
      actions.appendChild(denyBtn);

      card.appendChild(desc);
      card.appendChild(actions);
      inbox.appendChild(card);
    });
  }

  async function resolvePermission(id, allow) {
    try {
      await apiFetch(`/api/permissions/${encodeURIComponent(id)}/resolve`, {
        method: "POST",
        body: { allow: allow }
      });
      pollPermissions();
    } catch (e) {}
  }

  // --- Employees & Settings Modal ---

  async function loadEmployees() {
    try {
      const res = await apiFetch("/api/employees");
      employees = await res.json();
      renderAssignSelect();
      renderTargetPicker();
      renderSidebarBots();
      renderBotSwitcher();
    } catch (e) {}
  }

  function renderAssignSelect() {
    const select = document.getElementById("assign-bot-select");
    if (!select) return;
    select.replaceChildren();

    employees.forEach(emp => {
      const opt = document.createElement("option");
      opt.value = emp.id;
      opt.textContent = emp.name;
      select.appendChild(opt);
    });
  }

  function renderTargetPicker() {
    const select = document.getElementById("dispatch-target-select");
    if (!select) return;
    const previous = select.value;
    select.replaceChildren();

    // 1. Team (Leader) Option
    const teamOpt = document.createElement("option");
    teamOpt.value = "team";
    teamOpt.textContent = t("teamOption");
    select.appendChild(teamOpt);


    // 2. Individual Specialists
    employees.forEach(emp => {
      const opt = document.createElement("option");
      opt.value = emp.id;
      opt.textContent = emp.name;
      select.appendChild(opt);
    });

    if (currentView.type === "bot") {
      select.value = currentView.id;
    } else if (previous && Array.from(select.options).some(o => o.value === previous)) {
      select.value = previous;
    } else {
      select.value = "team";
    }

  }

  function renderBotSwitcher() {
    const switcher = document.getElementById("cfg-bot-switcher");
    if (!switcher) return;
    switcher.replaceChildren();

    employees.forEach(emp => {
      const opt = document.createElement("option");
      opt.value = emp.id;
      opt.textContent = emp.name;
      switcher.appendChild(opt);
    });

    if (employees.length > 0) {
      if (!editingBotId || !employees.some(e => e.id === editingBotId)) {
        editingBotId = employees[0].id;
      }
      loadBotConfigIntoForm(editingBotId);
    }
  }

  async function loadAvailableModels() {
    try {
      const res = await apiFetch("/api/models");
      const data = await res.json();
      if (res.ok) availableModels = data.models || [];
      updateModelSuggestions();
    } catch (e) { /* Manual model IDs remain usable when enumeration is unavailable. */ }
  }

  function updateModelContextTip() {
    const tip = document.getElementById("cfg-model-context-tip");
    const model = document.getElementById("cfg-model").value.trim();
    const provider = document.getElementById("cfg-provider").value;
    const matched = availableModels.find(item => item.id === model && item.provider === provider);
    const windowSize = matched?.contextWindow;
    tip.textContent = windowSize
      ? (currentLang === "en" ? `Context window · ${formatTokens(windowSize)} tokens` : `上下文窗口 · ${formatTokens(windowSize)} tokens`)
      : (currentLang === "en" ? "Select a configured model or enter its exact ID. Context size depends on the provider." : "选择已配置模型，或填写准确的模型 ID。上下文规格以服务商为准。");
  }

  function getSettings() {
    if (!settingsManager) {
      settingsManager = new window.BotsTeamSettings({
        api: apiFetch, language: () => currentLang,
        onProviders: providers => {
          configuredProviders = providers;
          renderProviderSelect();
          updateModelSuggestions();
          loadAvailableModels();
        },
        onLanguage: setLanguage,
        openKnowledge: () => { loadKnowledgeList(); showModal("knowledge-modal"); },
        openPlugins: () => { loadPluginsList(); showModal("plugins-modal"); }
      });
      settingsManager.init();
    }
    return settingsManager;
  }

  async function loadProviders() { return getSettings().load(); }

  function renderProviderSelect(selected) {
    const select = document.getElementById("cfg-provider");
    const previous = selected || select.value;
    const ids = new Set(configuredProviders.map(provider => provider.id));
    employees.forEach(employee => { if (employee.provider_id) ids.add(employee.provider_id); });
    if (previous) ids.add(previous);
    select.replaceChildren();
    for (const id of ids) {
      const option = document.createElement("option");
      option.value = id;
      option.textContent = id;
      select.appendChild(option);
    }
    select.value = previous || configuredProviders[0]?.id || "";
  }

  function updateModelSuggestions() {
    const datalist = document.getElementById("model-suggestions");
    datalist.replaceChildren();
    const provider = document.getElementById("cfg-provider").value;
    const all = availableModels.filter(model => model.provider === provider);
    for (const model of configuredProviders.find(item => item.id === provider)?.models || []) {
      if (!all.some(item => item.id === model.id)) all.push({ ...model, provider });
    }
    for (const model of all) {
      const option = document.createElement("option");
      option.value = model.id;
      option.label = model.name || model.id;
      datalist.appendChild(option);
    }
    updateModelContextTip();
  }

  function tryRenderAssetCard(container, text) {
    if (!container || !text) return;
    if (typeof container.querySelector === "function" && container.querySelector(".chat-rich-asset-card")) return;
    if (Array.from(container.children || []).some(c => c.className === "chat-rich-asset-card")) return;
    const match = text.match(/(?:assets\/|generated_asset_)[^\s"'`)]+\.(?:svg|png|jpg|pdf)/i);
    if (match) {
      const filePath = match[0];
      const isSvg = filePath.endsWith(".svg");
      const card = document.createElement("div");
      card.className = "chat-rich-asset-card";

      const left = document.createElement("div");
      left.className = "asset-card-left";

      const icon = document.createElement("span");
      icon.className = "asset-card-icon";
      mountIcon(icon, isSvg ? "image" : "file", 20);

      const details = document.createElement("div");
      details.className = "asset-card-details";

      const title = document.createElement("div");
      title.className = "asset-card-title";
      title.textContent = filePath.split("/").pop();

      const meta = document.createElement("div");
      meta.className = "asset-card-meta";
      meta.textContent = isSvg ? "SVG" : filePath.split(".").pop().toUpperCase();

      details.appendChild(title);
      details.appendChild(meta);
      left.appendChild(icon);
      left.appendChild(details);

      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "asset-card-action-btn";
      btn.textContent = currentLang === "en" ? "View" : "查看";
      btn.addEventListener("click", () => {
        const drawer = document.getElementById("files-drawer");
        if (!drawer.classList.contains("open")) toggleFilesDrawer();
        openFile(filePath);
      });

      card.appendChild(left);
      card.appendChild(btn);
      container.appendChild(card);
    }
  }

  function openBotSettings(targetTab = "providers") {
    if (employees.length > 0 && !editingBotId) editingBotId = employees[0].id;
    loadBotConfigIntoForm(editingBotId);
    getSettings().selectTab(targetTab);
    loadProviders();
    showModal("bot-config-modal");
  }

  function loadBotConfigIntoForm(botId) {
    if (!botId) {
      // New Bot mode
      editingBotId = null;
      const leader = getLeaderEmployee();
      document.getElementById("cfg-name").value = currentLang === "en" ? "Custom Specialist" : "定制工程师";
      document.getElementById("cfg-role").value = "backend";
      document.getElementById("cfg-avatar-input").value = "🤖";
      mountBotAvatar(document.getElementById("avatar-preview"), { role: "backend" }, 56);
      renderProviderSelect(leader?.provider_id || configuredProviders[0]?.id || "");
      document.getElementById("cfg-model").value = leader?.model_id || "";
      document.getElementById("cfg-thinking").value = leader ? leader.thinking_level : "off";
      document.getElementById("cfg-auto-compact").checked = true;
      document.getElementById("cfg-compact-threshold").value = 75;
      document.getElementById("cfg-threshold-val").textContent = "75%";
      document.getElementById("cfg-instructions").value = "";
      updateModelSuggestions();
      return;
    }

    const emp = employees.find(e => e.id === botId);
    if (!emp) return;

    editingBotId = botId;
    document.getElementById("cfg-name").value = emp.name;
    document.getElementById("cfg-role").value = emp.role;
    document.getElementById("cfg-avatar-input").value = emp.avatar || "🤖";
    mountBotAvatar(document.getElementById("avatar-preview"), emp, 56);
    renderProviderSelect(emp.provider_id || "");
    document.getElementById("cfg-model").value = emp.model_id || "";
    document.getElementById("cfg-thinking").value = emp.thinking_level || "off";
    document.getElementById("cfg-auto-compact").checked = emp.auto_compact !== false;
    document.getElementById("cfg-compact-threshold").value = emp.compact_threshold || 75;
    document.getElementById("cfg-threshold-val").textContent = `${emp.compact_threshold || 75}%`;
    document.getElementById("cfg-instructions").value = emp.instructions || "";
    document.getElementById("cfg-bot-switcher").value = botId;
    updateModelSuggestions();
  }

  async function saveBotConfiguration() {
    const name = document.getElementById("cfg-name").value.trim();
    const role = document.getElementById("cfg-role").value;
    const avatar = document.getElementById("cfg-avatar-input").value.trim() || "🤖";
    const provider = document.getElementById("cfg-provider").value.trim();
    const model = document.getElementById("cfg-model").value.trim();
    const thinking = document.getElementById("cfg-thinking").value;
    const autoCompact = document.getElementById("cfg-auto-compact").checked;
    const threshold = parseInt(document.getElementById("cfg-compact-threshold").value, 10) || 75;
    const instructions = document.getElementById("cfg-instructions").value.trim();

    const button = document.getElementById("btn-save-bot-cfg");
    let feedback = document.getElementById("bot-save-feedback");
    if (!feedback) {
      feedback = document.createElement("p");
      feedback.id = "bot-save-feedback";
      feedback.className = "settings-feedback";
      feedback.setAttribute("role", "status");
      button.parentNode.prepend(feedback);
    }
    if (!name || !provider || !model) {
      feedback.textContent = currentLang === "en" ? "Name, provider and model are required." : "请填写名称、服务商和模型。";
      return;
    }
    button.disabled = true;

    const payload = {
      name: name,
      role: role,
      avatar: avatar,
      provider_id: provider,
      model_id: model,
      thinking_level: thinking,
      instructions: instructions,
      auto_compact: autoCompact,
      compact_threshold: threshold
    };

    try {
      const res = await apiFetch(editingBotId ? `/api/employees/${encodeURIComponent(editingBotId)}` : "/api/employees", {
        method: "POST", body: editingBotId ? payload : { ...payload, task_level: "senior" }
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      if (!editingBotId) editingBotId = data.id;
      await loadEmployees();
      feedback.textContent = currentLang === "en" ? "Saved. Applies to subsequent tasks." : "已保存，用于后续任务。";
    } catch (error) {
      feedback.textContent = error.message;
    } finally { button.disabled = false; }
  }

  // --- Task Dispatching (Unified Send / Stop Button) ---

  function updateSendStopButton() {
    const btn = document.getElementById("btn-send-stop");
    const icon = document.getElementById("action-btn-icon");
    const label = document.getElementById("action-btn-label");
    if (!btn || !icon || !label) return;

    const isRunning = activeTaskIDs.size > 0;
    btn.disabled = !currentProject || dispatchBusy || (!isRunning && !document.getElementById("chat-input-text").value.trim());
    btn.setAttribute("aria-busy", String(dispatchBusy));
    btn.classList.toggle("btn-stop", isRunning);
    btn.classList.toggle("btn-send", !isRunning);
    if (isRunning) {
      btn.className = "grok-action-btn btn-stop";
      mountIcon(icon, "square", 16);
      label.textContent = t("stop");
      btn.title = t("stopTip");
    } else {
      btn.className = "grok-action-btn btn-send";
      mountIcon(icon, "arrow-up", 19);
      label.textContent = t("send");
      btn.title = t("sendTip");
    }
  }

  async function handleSendOrStop() {
    if (dispatchBusy) return;
    if (activeTaskIDs.size > 0) {
      await stopCurrentTasks();
    } else {
      await submitCurrentTask();
    }
  }

  async function stopCurrentTasks() {
    if (!currentProject || dispatchBusy) return;
    const projectID = currentProject.id;
    dispatchBusy = true;
    updateSendStopButton();
    try {
      const responses = await Promise.all(Array.from(activeTaskIDs).map(id => apiFetch(`/api/tasks/${encodeURIComponent(id)}/cancel`, { method: "POST" })));
      const response = await apiFetch("/api/team/pivot", {
        method: "POST", body: { project_id: projectID, new_goal: "User requested task stop." }
      });
      if (!response.ok || responses.some(res => !res.ok)) throw new Error(`HTTP ${response.status}`);
    } catch (error) { showNotice(t("stopError") + error.message, true); }
    finally {
      dispatchBusy = false;
      updateSendStopButton();
      pollStatus();
      if (projectID === currentProject?.id) loadTasks();
    }
  }

  async function submitCurrentTask() {
    const input = document.getElementById("chat-input-text");
    const draft = input.value;
    const desc = draft.trim();
    if (!desc || !currentProject || dispatchBusy) return;
    const project = currentProject;
    const selected = document.getElementById("dispatch-target-select").value || "team";
    const target = currentView.type === "bot" ? currentView.id : selected;
    let taskDesc = desc;
    if (target !== "team" && currentView.type === "bot") {
      const prevTask = lastLoadedTasks.slice().reverse().find(task => task.assigned_employee_id === target && task.status === "completed");
      if (prevTask?.result_summary) taskDesc = `[Context from previous dialogue: "${prevTask.title}" -> "${prevTask.result_summary.slice(0, 300)}"]\n\nUser continued:\n${desc}`;
    }
    dispatchBusy = true;
    updateSendStopButton();
    try {
      const response = await apiFetch("/api/tasks", {
        method: "POST", body: {
          project_id: project.id,
          assigned_employee_id: target === "team" ? (project.leader_employee_id || "bot_leader") : target,
          title: desc.slice(0, 60), description: taskDesc, mode: target === "team" ? "leader" : "direct"
        }
      });
      if (!response.ok) {
        const error = await response.json();
        throw new Error(error.error || `HTTP ${response.status}`);
      }
      if (project.id === currentProject?.id && input.value === draft) input.value = "";
      if (composerDrafts.get(project.id) === draft) composerDrafts.delete(project.id);
      if (project.id === currentProject?.id) loadTasks();
      pollStatus();
    } catch (error) { showNotice(t("sendError") + error.message, true); }
    finally { dispatchBusy = false; updateSendStopButton(); }
  }

  // Backwards compatible functions for existing tests
  async function submitSoloTask() {
    await submitCurrentTask();
  }

  async function submitTeamTask() {
    const targetSelect = document.getElementById("dispatch-target-select");
    if (targetSelect) targetSelect.value = "team";
    await submitCurrentTask();
  }

  async function triggerEmergencyPivot() {
    await stopCurrentTasks();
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
    const usage = stats.contextUsage;
    const tokens = (usage && usage.tokens != null) ? usage.tokens : (stats.tokens ? stats.tokens.total : 0);
    const windowSize = (usage && usage.contextWindow) ? usage.contextWindow : 200000;
    const pct = (usage && usage.percent != null) ? usage.percent : (windowSize > 0 ? (tokens / windowSize * 100) : 0);
    const clampedPct = Math.min(100, Math.max(0, Math.round(pct)));

    if (refs) {
      refs.ctxLabel.textContent = `${t("contextLabel")} ${formatTokens(tokens)} / ${formatTokens(windowSize)}`;
      refs.ctxBar.style.width = `${clampedPct}%`;
      refs.ctxPct.textContent = `${clampedPct}%`;

      refs.ctxBar.classList.remove("warning", "danger");
      if (clampedPct >= 80) {
        refs.ctxBar.classList.add("danger");
      } else if (clampedPct >= 60) {
        refs.ctxBar.classList.add("warning");
      }
    }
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

  async function loadTasks() {
    if (!currentProject) return;
    const projectID = currentProject.id, sequence = ++taskLoadSequence;
    try {
      const res = await apiFetch(`/api/tasks?project_id=${encodeURIComponent(projectID)}`);
      const tasks = await res.json();
      if (res.ok && sequence === taskLoadSequence && projectID === currentProject?.id) {
        lastLoadedTasks = tasks;
        filterAndRenderTimeline(tasks);
      }
    } catch (e) {}
  }

  function filterAndRenderTimeline(tasks) {
    if (!tasks) tasks = lastLoadedTasks;
    let filtered = tasks;

    // If in Bot Direct View, filter for that bot's persistent dialog
    if (currentView.type === "bot" && currentView.id) {
      filtered = tasks.filter(t => t.assigned_employee_id === currentView.id);
    }

    renderTimeline(filtered);
  }

  function applyTaskState(ref, status, summary) {
    ref.status = status;
    const running = status === "running";
    ref.card.classList.toggle("is-running", running);
    ref.typingCursor.style.display = running ? "inline-block" : "none";
    const terminal = ["completed", "failed", "cancelled", "interrupted"].includes(status);
    if (terminal) ref.sumContent.dataset.final = "true";
    else delete ref.sumContent.dataset.final;
    if (ref.badge.dataset.status !== status) renderBadgeContent(ref.badge, status);
    if (summary) {
      ref.sumTextNode.textContent = summary;
      tryRenderAssetCard(ref.sumContent, summary);
    }
    if (running) activeTaskIDs.add(ref.taskId);
    else activeTaskIDs.delete(ref.taskId);
    updateSendStopButton();
  }

  function renderTimeline(tasks) {
    const timeline = document.getElementById("chat-timeline");
    const atBottom = timeline.scrollHeight - timeline.scrollTop - timeline.clientHeight < 80;
    const hero = timeline.firstElementChild;
    const cards = tasks.map(task => {
      const card = taskCards[task.id]?.card || createChatCard(task);
      const ref = taskCards[task.id];
      applyTaskState(ref, task.status, task.result_summary);
      const stream = taskStreams[task.id];
      if (stream) ref.detailsBody.textContent = task.description + "\n\n" + stream.body;
      return card;
    });
    timeline.replaceChildren(hero, ...cards);
    if (hero) hero.style.display = tasks.length ? "none" : "";
    if (atBottom) timeline.scrollTop = timeline.scrollHeight;
    updateSendStopButton();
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
      label.textContent = t(`status_${status}`) || status;
      badge.appendChild(label);
    }
  }

  function createChatCard(task) {
    const card = document.createElement("div");
    const emp = employees.find(e => e.id === task.assigned_employee_id);
    const role = emp ? emp.role : "backend";
    const isRunning = task.status === "running";
    card.className = `chat-card ${role}` + (isRunning ? " is-running" : "");
    card.id = `chat-card-${task.id}`;

    const header = document.createElement("div");
    header.className = "chat-card-header";

    const author = document.createElement("div");
    author.className = "chat-author";

    const avatarWrap = document.createElement("div");
    avatarWrap.className = "chat-author-avatar-wrapper";
    const halo = document.createElement("span");
    halo.className = "avatar-working-halo";
    const avatar = document.createElement("span");
    avatar.className = "chat-avatar";
    mountBotAvatar(avatar, emp, 38);
    avatarWrap.appendChild(halo);
    avatarWrap.appendChild(avatar);

    const authorInfo = document.createElement("div");
    authorInfo.className = "chat-author-info";

    const name = document.createElement("span");
    name.className = "chat-author-name";
    name.textContent = emp ? emp.name : task.assigned_employee_id;

    const roleTag = document.createElement("span");
    roleTag.className = "chat-author-role";
    roleTag.textContent = role;

    authorInfo.appendChild(name);
    authorInfo.appendChild(roleTag);

    author.appendChild(avatarWrap);
    author.appendChild(authorInfo);

    const meta = document.createElement("div");
    meta.className = "chat-meta";

    const runningPill = document.createElement("span");
    runningPill.className = "chat-running-pill";
    runningPill.textContent = t("botWorking");

    const badge = document.createElement("span");
    renderBadgeContent(badge, task.status);

    meta.appendChild(runningPill);
    meta.appendChild(badge);

    header.appendChild(author);
    header.appendChild(meta);

    const summaryBox = document.createElement("div");
    summaryBox.className = "chat-summary-box";

    const sumTitle = document.createElement("div");
    sumTitle.className = "chat-task-title";
    sumTitle.textContent = task.title;

    const sumContent = document.createElement("div");
    sumContent.className = "chat-summary-content";
    sumContent.id = `sum-text-${task.id}`;
    const sumTextNode = document.createElement("span");
    sumTextNode.textContent = task.result_summary || (isRunning ? task.description : "");
    sumContent.appendChild(sumTextNode);

    const typingCursor = document.createElement("span");
    typingCursor.className = "typing-cursor";
    typingCursor.style.display = isRunning ? "inline-block" : "none";
    sumContent.appendChild(typingCursor);

    summaryBox.appendChild(sumTitle);
    summaryBox.appendChild(sumContent);

    // Context Window Compaction & Usage Section
    const contextBox = document.createElement("div");
    contextBox.className = "chat-card-context-box";

    const meterWrapper = document.createElement("div");
    meterWrapper.className = "context-meter-wrapper";

    const meterLabel = document.createElement("span");
    meterLabel.className = "context-meter-label";
    meterLabel.textContent = `${t("contextLabel")} 0 / 200k`;

    const meterTrack = document.createElement("div");
    meterTrack.className = "context-meter-track";

    const progressBar = document.createElement("div");
    progressBar.className = "context-meter-fill";
    progressBar.style.width = "0%";
    meterTrack.appendChild(progressBar);

    const percentText = document.createElement("span");
    percentText.className = "context-meter-percent";
    percentText.textContent = "0%";

    meterWrapper.appendChild(meterLabel);
    meterWrapper.appendChild(meterTrack);
    meterWrapper.appendChild(percentText);

    const contextActions = document.createElement("div");
    contextActions.style.display = "flex";
    contextActions.style.alignItems = "center";
    contextActions.style.gap = "6px";

    const feedbackSpan = document.createElement("span");
    feedbackSpan.className = "compact-feedback";

    const compactBtn = document.createElement("button");
    compactBtn.className = "btn-compact";
    compactBtn.title = "Pi native context compaction";
    compactBtn.textContent = t("compactBtn");
    compactBtn.addEventListener("click", () => triggerCompact(task.id, compactBtn, feedbackSpan));

    contextActions.appendChild(feedbackSpan);
    contextActions.appendChild(compactBtn);

    contextBox.appendChild(meterWrapper);
    contextBox.appendChild(contextActions);

    const details = document.createElement("details");
    details.className = "bot-details";
    const summaryHeader = document.createElement("summary");
    summaryHeader.textContent = t("expandDetails");
    const detailsBody = document.createElement("div");
    detailsBody.className = "details-body";
    detailsBody.id = `details-${task.id}`;
    detailsBody.textContent = task.description;

    details.appendChild(summaryHeader);
    details.appendChild(detailsBody);

    card.appendChild(header);
    card.appendChild(summaryBox);
    card.appendChild(contextBox);
    card.appendChild(details);

    taskCards[task.id] = {
      card: card,
      empId: task.assigned_employee_id,
      taskId: task.id,
      badge: badge,
      sumContent: sumContent,
      sumTextNode: sumTextNode,
      typingCursor: typingCursor,
      runningPill: runningPill,
      detailsBody: detailsBody,
      ctxBox: contextBox,
      ctxLabel: meterLabel,
      ctxBar: progressBar,
      ctxPct: percentText,
      ctxFeed: feedbackSpan,
      compactBtn: compactBtn
    };

    apiFetch(`/api/tasks/${encodeURIComponent(task.id)}/stats`)
      .then(res => res.ok ? res.json() : null)
      .then(stats => { if (stats) updateContextUI(task.id, stats); })
      .catch(() => {});

    return card;
  }

  // --- SSE Event Stream ---

  function startSSE() {
    if (!currentProject) return;
    if (eventSource) {
      eventSource.close();
    }

    const projectID = currentProject.id;
    const source = new EventSource(`/api/events?project_id=${encodeURIComponent(projectID)}`);
    eventSource = source;
    source.onmessage = e => {
      if (projectID !== currentProject?.id || source !== eventSource) return;
      try {
        const ev = JSON.parse(e.data);
        handleStreamEvent(ev);
      } catch (err) {}
    };
  }

  function handleStreamEvent(ev) {
    const stream = taskStreams[ev.task_id] || (taskStreams[ev.task_id] = { text: "", body: "", lastID: 0 });
    if (ev.id && ev.id <= stream.lastID) return;
    stream.lastID = ev.id || stream.lastID;
    if (ev.type === "text_delta") { stream.text += ev.payload; stream.body += ev.payload; }
    if (ev.type === "tool_execution_start" || ev.type === "tool_execution_end") stream.body += `\n[${ev.type}] ${ev.payload}\n`;
    if (stream.body.length > 1024 * 1024) stream.body = "[earlier output omitted; persisted in task events]\n" + stream.body.slice(-900000);
    if (stream.text.length > 1024 * 1024) stream.text = stream.text.slice(-900000);
    const taskRefs = taskCards[ev.task_id];
    if (taskRefs) {
      if (["text_delta", "tool_execution_start", "tool_execution_end"].includes(ev.type)) {
        taskRefs.detailsBody.textContent = stream.body;
        if (!taskRefs.sumContent.dataset.final) {
          applyTaskState(taskRefs, "running");
          taskRefs.sumTextNode.textContent = stream.text.slice(-600);
        }
      } else if (ev.type === "run_starting" && !taskRefs.sumContent.dataset.final) {
        applyTaskState(taskRefs, "running");
      } else if (["task_completed", "task_failed", "task_cancelled", "task_interrupted"].includes(ev.type)) {
        let summary = "";
        try { summary = JSON.parse(ev.payload).summary || ""; } catch (_) {}
        applyTaskState(taskRefs, ev.type.slice(5), summary);
      }
    }

    if (ev.type === "context_usage") {
      try {
        const stats = JSON.parse(ev.payload);
        updateContextUI(ev.task_id, stats);
      } catch (e) {}
    } else if (ev.type === "context_compacted") {
      try {
        const data = JSON.parse(ev.payload);
        if (taskRefs && taskRefs.ctxFeed) {
          taskRefs.ctxFeed.textContent = `[${t("compacted")}: ${formatTokens(data.tokensBefore)} → ~${formatTokens(data.estimatedTokensAfter)}]`;
        }
      } catch (e) {}
    }

    updateSendStopButton();
  }

  // --- Workspace Files & Editor (Retained IDE Experience) ---

  async function loadFiles() {
    if (!currentProject) return;
    const projectID = currentProject.id, sequence = ++fileListSequence;
    try {
      const res = await apiFetch(`/api/files?project_id=${encodeURIComponent(projectID)}`);
      const files = await res.json();
      if (sequence !== fileListSequence || projectID !== currentProject?.id) return;
      if (!res.ok) throw new Error(files.error || `HTTP ${res.status}`);
      renderFileList(Array.isArray(files) ? files : []);
    } catch (error) {
      if (sequence === fileListSequence && projectID === currentProject?.id) showNotice(t("filesLoadError") + error.message, true);
    }
  }

  function renderFileList(files) {
    const list = document.getElementById("file-list");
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
      item.className = "file-item" + (f.path === currentFile ? " active" : "");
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
      if (!f.is_dir) item.addEventListener("click", () => openFile(f.path));
      list.appendChild(item);
    });
  }

  function updateEditorState() {
    const dirty = !!currentFile && document.getElementById("code-content").value !== currentFileContent;
    document.getElementById("editor-save-status").textContent = dirty ? t("unsaved") : "";
    const save = document.getElementById("btn-save-file");
    save.disabled = !currentFile || fileSaveBusy;
    save.setAttribute("aria-busy", String(fileSaveBusy));
  }

  async function openFile(filePath) {
    if (!currentProject || !filePath || filePath === currentFile) return;
    if (currentFile && document.getElementById("code-content").value !== currentFileContent &&
        !confirm(currentLang === "en" ? "Discard unsaved edits and open another file?" : "丢弃未保存的修改并打开其他文件？")) return;
    const reqProject = currentProject.id, reqSeq = ++fileOpenSequence;
    try {
      const res = await apiFetch(`/api/file?project_id=${encodeURIComponent(reqProject)}&path=${encodeURIComponent(filePath)}`);
      const data = await res.json();
      if (reqSeq !== fileOpenSequence || reqProject !== currentProject?.id) return;
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      currentFile = filePath;
      currentFileVersion = data.version;
      currentFileProject = reqProject;
      currentFileContent = data.content;
      document.getElementById("editor-current-path").textContent = filePath;
      document.getElementById("code-content").value = data.content;
      document.getElementById("editor-pane").style.display = "flex";
      document.getElementById("btn-save-file").textContent = t("save");
      document.querySelectorAll("[data-file-path]").forEach(item => item.classList.toggle("active", item.dataset.filePath === filePath));
      updateEditorState();
    } catch (error) {
      if (reqSeq === fileOpenSequence && reqProject === currentProject?.id) showNotice(t("fileOpenError") + error.message, true);
    }
  }

  async function saveCurrentFile() {
    if (!currentFile || !currentFileProject || fileSaveBusy) return;
    const projectID = currentFileProject, path = currentFile, sequence = fileOpenSequence;
    const content = document.getElementById("code-content").value, version = currentFileVersion;
    fileSaveBusy = true;
    updateEditorState();
    try {
      const res = await apiFetch("/api/file", { method: "POST", body: { project_id: projectID, path, content, expected_version: version } });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      if (sequence !== fileOpenSequence || path !== currentFile || projectID !== currentFileProject) return;
      currentFileVersion = data.version;
      currentFileContent = content;
      const btn = document.getElementById("btn-save-file");
      btn.textContent = t("saved");
      setTimeout(() => { if (sequence === fileOpenSequence) btn.textContent = t("save"); }, 2000);
    } catch (error) { showNotice(t("saveError") + error.message, true); }
    finally { fileSaveBusy = false; updateEditorState(); }
  }

  // --- Modals & Drawer Management ---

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

  function hideModal(id) {
    if ((id === "bot-config-modal" && settingsManager?.busy) || (id === "project-folder-modal" && projectManager?.busy)) return;
    document.getElementById(id)?.classList.remove("active");
    syncModalState();
    modalFocus.get(id)?.focus?.();
    modalFocus.delete(id);
  }

  function setAttachMenu(open) {
    document.getElementById("quick-attach-menu").style.display = open ? "flex" : "none";
    document.getElementById("btn-quick-attach").setAttribute("aria-expanded", String(open));
  }

  function toggleFilesDrawer() {
    if (!currentProject) return;
    const drawer = document.getElementById("files-drawer");
    const open = !drawer.classList.contains("open");
    drawer.classList.toggle("open", open);
    document.getElementById("btn-context-files").setAttribute("aria-expanded", String(open));
    if (open) { loadFiles(); document.getElementById("btn-close-files").focus?.(); }
    else document.getElementById("btn-context-files").focus?.();
  }

  function handleWorkspaceKeydown(event) {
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
    if (event.key === "Enter" && !event.shiftKey && !event.isComposing && event.keyCode !== 229) {
      event.preventDefault();
      handleSendOrStop();
    }
  }

  async function loadPluginsList() {
    try {
      const res = await apiFetch("/api/plugins");
      const plugins = await res.json();
      renderPluginsTable(plugins);
    } catch (e) {}
  }

  function renderPluginsTable(plugins) {
    const tbody = document.getElementById("plugins-table-body");
    tbody.replaceChildren();

    if (!plugins || plugins.length === 0) {
      const row = document.createElement("tr");
      const cell = document.createElement("td");
      cell.colSpan = 4;
      cell.textContent = currentLang === "en" ? "No native plugins discovered in .botsteam/plugins/" : "未在 .botsteam/plugins/ 目录下发现插件";
      cell.style.color = "var(--text-dim)";
      cell.style.textAlign = "center";
      cell.style.padding = "16px";
      row.appendChild(cell);
      tbody.appendChild(row);
      return;
    }

    plugins.forEach(p => {
      const tr = document.createElement("tr");

      const tdName = document.createElement("td");
      tdName.textContent = p.name || p.id;

      const tdDesc = document.createElement("td");
      tdDesc.textContent = p.description || "";

      const tdDigest = document.createElement("td");
      tdDigest.style.fontFamily = "var(--font-mono)";
      tdDigest.style.fontSize = "10.5px";
      tdDigest.textContent = (p.digest || "").slice(0, 12);

      const tdAction = document.createElement("td");
      const toggleBtn = document.createElement("button");
      toggleBtn.className = "grok-btn " + (p.enabled ? "grok-btn-danger" : "grok-btn-primary");
      toggleBtn.textContent = p.enabled ? t("pluginDisable") : t("pluginEnable");
      toggleBtn.addEventListener("click", async () => {
        await apiFetch(`/api/plugins/${encodeURIComponent(p.id)}/enable`, {
          method: "POST",
          body: { enabled: !p.enabled }
        });
        loadPluginsList();
      });

      tdAction.appendChild(toggleBtn);
      tr.appendChild(tdName);
      tr.appendChild(tdDesc);
      tr.appendChild(tdDigest);
      tr.appendChild(tdAction);
      tbody.appendChild(tr);
    });
  }

  function loadKnowledgeList() {
    if (!knowledgeManager) {
      knowledgeManager = new window.BotsTeamKnowledge(apiFetch, () => currentProject, () => employees, () => currentLang);
    }
    knowledgeManager.refresh();
  }

  // --- Event Listeners Attachment ---

  function setupEventListeners() {
    // Top Bar Actions
    document.getElementById("btn-toggle-files").addEventListener("click", toggleFilesDrawer);
    document.getElementById("btn-close-files").addEventListener("click", toggleFilesDrawer);
    document.getElementById("btn-context-files")?.addEventListener("click", toggleFilesDrawer);
    document.getElementById("btn-save-file").addEventListener("click", saveCurrentFile);
    document.getElementById("code-content").addEventListener("input", updateEditorState);
    document.getElementById("btn-dismiss-notice").addEventListener("click", () => showNotice(""));
    document.addEventListener("keydown", handleWorkspaceKeydown);
    document.querySelectorAll(".grok-modal-overlay").forEach(modal => {
      modal.addEventListener("click", event => { if (event.target === modal) hideModal(modal.id); });
    });

    // Language Toggle
    document.getElementById("btn-toggle-lang").addEventListener("click", () => setLanguage(currentLang === "zh" ? "en" : "zh"));

    // Sidebar Actions
    projectManager = new window.BotsTeamProjects({
      api: apiFetch, language: () => currentLang, showModal, hideModal, notice: showNotice,
      onOpen: project => {
        const index = projects.findIndex(item => item.id === project.id);
        if (index === -1) projects.unshift(project); else projects[index] = project;
        sidebarSearchQuery = "";
        document.getElementById("sidebar-search-input").value = "";
        renderSidebarProjects();
        switchProject(project.id);
      }
    });
    projectManager.init();

    document.getElementById("btn-sidebar-cfg-bots").addEventListener("click", () => openBotSettings("bots"));
    document.getElementById("btn-sidebar-knowledge").addEventListener("click", () => {
      loadKnowledgeList();
      showModal("knowledge-modal");
    });
    document.getElementById("btn-sidebar-plugins").addEventListener("click", () => {
      loadPluginsList();
      showModal("plugins-modal");
    });
    document.getElementById("btn-sidebar-settings").addEventListener("click", () => openBotSettings("providers"));

    // Settings Modal
    document.getElementById("btn-open-settings").addEventListener("click", () => openBotSettings("providers"));
    document.getElementById("btn-close-bot-modal").addEventListener("click", () => hideModal("bot-config-modal"));
    document.getElementById("btn-cancel-bot-cfg").addEventListener("click", () => hideModal("bot-config-modal"));
    document.getElementById("btn-save-bot-cfg").addEventListener("click", saveBotConfiguration);

    getSettings();
    document.getElementById("cfg-provider").addEventListener("change", updateModelSuggestions);
    document.getElementById("cfg-role").addEventListener("change", () => {
      mountBotAvatar(document.getElementById("avatar-preview"), { role: document.getElementById("cfg-role").value }, 56);
    });

    // Quick Attach Menu
    const attachBtn = document.getElementById("btn-quick-attach");
    const attachMenu = document.getElementById("quick-attach-menu");
    attachBtn?.addEventListener("click", e => {
      e.stopPropagation();
      setAttachMenu(attachMenu?.style.display === "none");
    });
    document.addEventListener("click", () => {
      setAttachMenu(false);
    });
    document.getElementById("btn-attach-imagegen")?.addEventListener("click", () => openBotSettings("skills"));
    document.getElementById("btn-attach-files")?.addEventListener("click", () => {
      toggleFilesDrawer();
    });
    document.getElementById("btn-attach-knowledge")?.addEventListener("click", () => {
      loadKnowledgeList();
      showModal("knowledge-modal");
    });

    // Sidebar Search input
    document.getElementById("sidebar-search-input")?.addEventListener("input", e => {
      sidebarSearchQuery = e.target.value.toLowerCase().trim();
      renderSidebarBots();
      renderSidebarProjects();
    });


    document.getElementById("cfg-bot-switcher").addEventListener("change", e => {
      loadBotConfigIntoForm(e.target.value);
    });

    document.getElementById("btn-add-new-bot").addEventListener("click", () => {
      loadBotConfigIntoForm(null);
    });


    document.getElementById("btn-sync-leader-model").addEventListener("click", () => {
      const leader = getLeaderEmployee();
      if (leader) {
        document.getElementById("cfg-model").value = leader.model_id || "";
        renderProviderSelect(leader.provider_id || "");
        updateModelSuggestions();
      }
    });

    document.getElementById("cfg-model").addEventListener("input", updateModelContextTip);

    document.getElementById("cfg-compact-threshold").addEventListener("input", e => {
      document.getElementById("cfg-threshold-val").textContent = `${e.target.value}%`;
    });

    // Plugins Modal
    document.getElementById("btn-open-plugins").addEventListener("click", () => {
      loadPluginsList();
      showModal("plugins-modal");
    });
    document.getElementById("btn-close-plugins").addEventListener("click", () => hideModal("plugins-modal"));
    document.getElementById("btn-close-plugins-x").addEventListener("click", () => hideModal("plugins-modal"));
    document.getElementById("btn-reload-plugins").addEventListener("click", async () => {
      await apiFetch("/api/plugins/reload", { method: "POST" });
      loadPluginsList();
    });

    // Knowledge Modal
    document.getElementById("btn-open-knowledge").addEventListener("click", () => {
      loadKnowledgeList();
      showModal("knowledge-modal");
    });
    document.getElementById("btn-close-knowledge").addEventListener("click", () => hideModal("knowledge-modal"));
    document.getElementById("btn-close-knowledge-x").addEventListener("click", () => hideModal("knowledge-modal"));

    // Unified Send / Stop Action Button
    document.getElementById("btn-send-stop").addEventListener("click", handleSendOrStop);
    document.getElementById("chat-input-text").addEventListener("input", updateSendStopButton);
    document.getElementById("dispatch-target-select").addEventListener("change", event => {
      switchView(event.target.value === "team" ? { type: "project", id: currentProject?.id } : { type: "bot", id: event.target.value });
    });

    // Enter key dispatching
    document.getElementById("chat-input-text").addEventListener("keydown", handleComposerKeydown);

    // Hidden backward-compatibility elements listeners
    document.getElementById("btn-solo-dispatch")?.addEventListener("click", submitSoloTask);
    document.getElementById("btn-team-dispatch")?.addEventListener("click", submitTeamTask);
    document.getElementById("btn-emergency-pivot")?.addEventListener("click", triggerEmergencyPivot);
  }

  // --- Self Bootstrapping ---
  initSession();
})();
