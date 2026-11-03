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
  let currentEditorMode = "source";
  let currentFileMissing = false; // deleted from the working tree: diff only, nothing to save
  let diffSequence = 0;
  let taskLoadSequence = 0;
  let taskLoadFailureProject = "";
  let knowledgeManager = null;
  let taskStreams = {};
  let editingBotId = null; // null represents "new bot" mode
  let activeTaskIDs = new Set();
  let taskCards = {}; // taskID -> DOM element references
  let eventSource = null;
  let streamState = "connecting", statusActiveRuns = 0, statusReachable = true;
  let workspaceLayout = null, deliveryUI = null, turnChangesUI = null, turnUsageUI = null;
  let conversationsUI = null, currentConversationId = "", conversationRail = null, todoDock = null, questionInbox = null;
  let credentialInbox = null;
  let sessionRenewal = null;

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
  const composerDrafts = window.BotsTeamChatState ? new window.BotsTeamChatState.Drafts(localStorage) : new Map();
  const restoredView = window.BotsTeamChatState?.readView(localStorage);
  let viewSwitchSequence = 0, workspaceAttachBusy = false;
  const conversationTargets = new Map();
  try { const saved = JSON.parse(localStorage.getItem("botsteam_conversation_targets") || "{}"); if (saved && typeof saved === "object" && !Array.isArray(saved)) for (const [conversation, bot] of Object.entries(saved).slice(-200)) if (typeof bot === "string") conversationTargets.set(conversation, bot); } catch { /* ignore invalid preferences */ }
  let workbench = null;
  const messageProjection = typeof window !== "undefined" && window.BotsTeamMessageProjection ? new window.BotsTeamMessageProjection() : null;
  const activityProjection = typeof window !== "undefined" && window.BotsTeamActivity ? new window.BotsTeamActivity.Projection() : null;
  const conversationUI = typeof window !== "undefined" && window.BotsTeamConversationUI ? new window.BotsTeamConversationUI() : null;
  let pipelineUI = null, teamRail = null;
  let presenceTimer = null;
  const approvalCards = new Map(), resolvingPermissions = new Set();
  let permissionPollSequence = 0, taskRefreshTimer = null, timelineRenderPending = false, fileRenderVersion = 0;
  const messageNodes = new Map(), messageRefs = new Map(), interruptingTasks = new Set(), interruptingBots = new Set();
  let retryTask = null, retryBusy = false, lastTimelineIDs = new Set();
  let permissionsManager = null;
  let mcpManager = null;
  let composerControls = null, mainContext = null, botFastManager = null;
  let workspaceRefreshTimer = null;
  // --- Bilingual Localization (i18n) ---\n
  let currentLang = localStorage.getItem("botsteam_lang") || (navigator.language.startsWith("zh") ? "zh" : "en");

  const i18n = {
    zh: {
      brandTag: "本地工作空间", runsRunning: "个任务运行中", files: "文件", knowledge: "记忆与技能", plugins: "插件", settings: "设置", langSwitch: "EN",
      sidebarProjects: "项目", sidebarBots: "你的团队", dispatchTarget: "交给", send: "发送", stop: "停止", sendTip: "发送 · Enter", stopTip: "停止当前任务", teamOption: "团队 · Leader",
      projectMode: "团队协作", botDirectChat: "直接对话", botSub: "此项目中的任务与对话", newProject: "新建项目", newProjectPrompt: "项目名称：",
      heroTitle: "想一起做点什么？", heroSubtitle: "从一个想法开始，与你的 AI 团队一起完成。", heroDesc: "选择一位 Bot 直接开始，或交给 Leader 协调团队。",
      heroFeat1: "设计一个界面", heroFeat2: "梳理项目结构", heroFeat3: "排查一个问题", heroFeat4: "审查代码",
      drawerTitle: "工作区文件", editorSource: "代码", editorDiff: "改动对比", save: "保存", download: "下载", saved: "已保存", codePlaceholder: "// 编辑文件…", assignBot: "交给", pivotBtn: "停止并重排", soloBtn: "独立执行", teamBtn: "团队执行", inputPlaceholder: "描述你的想法，或交给团队一个任务…",
      approvalTitle: "需要你的授权", approvalTip: "此操作使用你的系统账号执行，并非沙箱。", allowOnce: "仅允许这一次", deny: "拒绝",
      contextLabel: "上下文", compactBtn: "压缩上下文", compacting: "压缩中…", compacted: "已压缩", compactFail: "压缩失败", expandDetails: "展开详情", collapseDetails: "收起详情", replyExpand: "展开全文", replyCollapse: "收起",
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
      drawerTitle: "Workspace files", editorSource: "Source", editorDiff: "Diff", save: "Save", download: "Download", saved: "Saved", codePlaceholder: "// Edit file…", assignBot: "Assign to", pivotBtn: "Stop & replan", soloBtn: "Solo run", teamBtn: "Team run", inputPlaceholder: "Share an idea, or give your team a task…",
      approvalTitle: "Your approval is needed", approvalTip: "This runs with your system account, not inside a sandbox.", allowOnce: "Allow once", deny: "Deny",
      contextLabel: "Context", compactBtn: "Compact context", compacting: "Compacting…", compacted: "Compacted", compactFail: "Compaction failed", expandDetails: "Expand for details", collapseDetails: "Collapse details", replyExpand: "Show full reply", replyCollapse: "Show less",
      cfgTitle: "Settings", cfgSwitchBot: "Select a role", addBot: "Add role", cfgAvatar: "Persona", cfgName: "Name", cfgRole: "Role", cfgProvider: "Provider", cfgModel: "Model", syncLeaderModel: "Match Leader", cfgThinking: "Thinking depth", cfgAutoCompact: "Auto-compact context", cfgAutoCompactTip: "Use Pi native compaction at the threshold, retaining essential task context.", cfgCompactThreshold: "Compaction threshold", cfgInstructions: "Role instructions", done: "Done", saveApply: "Save role",
      pluginsTitle: "Plugins", pluginsTip: "Local plugins are discovered in .botsteam/plugins/. Sensitive operations still require single-use approval.", pluginName: "Name", pluginDesc: "Description", pluginDigest: "Fingerprint", pluginStatus: "Status", pluginReload: "Rescan", pluginClose: "Close", pluginEnable: "Enable", pluginDisable: "Disable",
      knowledgeTitle: "Memory & skills", skillsLabel: "Project skills", skillsEmpty: "No project skills yet.", memoriesLabel: "Project memories", memoriesEmpty: "No project memories yet.", botWorking: "Working", statusRunning: "In progress", status_running: "In progress", status_completed: "Completed", status_failed: "Failed", status_aborted: "Aborted", status_cancelled: "Cancelled", status_interrupted: "Interrupted", status_pending: "Pending"
    }
  };
  Object.assign(i18n.zh, {
    taskInputLabel: "消息或任务目标", composerNote: "重要操作会先请求授权。请检查 AI 的输出。",
    settingsRemoteAccess: "远程访问", remoteAccessDescription: "本地无需登录；手机使用 HTTPS 地址与 Token 连接同一个工作台。",
    settingsProviders: "服务商", settingsBots: "模型与角色", settingsSkills: "Skills", workflowsNav: "工作流", settingsAppearance: "外观",
    providersDescription: "连接模型服务，再为团队分配可用模型。", providersSaved: "已保存", providerPreset: "服务预设", providerCustom: "自定义", providerID: "服务商标识", providerProtocol: "API 协议",
    providerKeyHint: "密钥仅存于本机配置。编辑已有连接时，留空保留原密钥。", providerModels: "可用模型", providerFetchModels: "获取模型", providerAddModel: "添加", delete: "删除",
    botsDescription: "选择成员的模型、思考深度和工作指令。", avatarAutomatic: "统一机器人形象，随角色自动匹配。",
    skillsDescription: "项目技能按需读取，成员自动学习保存；不自动注入完整技能库。", knowledgeDescription: "记忆按需检索；自动记录不代表已独立验证。", pluginsDescription: "管理本地插件的启用状态、指纹与权限。", manage: "管理", mcpDescription:"明确配置的项目服务，支持 stdio 与 Streamable HTTP。不自动安装或加载项目 .pi/mcp.json，暂不支持 OAuth。",
    imageGeneration: "图像生成", imageUnavailableDescription: "尚未接入图像模型，不会生成演示结果。", notConnected: "尚未接入",
    appearanceDescription: "让工作区适合你的习惯。", appearanceTheme: "主题", appearanceThemeHint: "选择浅色、深色，或跟随系统。", appearanceLanguage: "语言", appearanceLanguageHint: "工作区的显示语言。", themeDark: "深色", themeLight: "浅色", themeSystem: "跟随系统", settingsNextTaskHint: "服务商与角色变更仅用于后续任务。"
  });
  Object.assign(i18n.en, {
    taskInputLabel: "Message or task goal", composerNote: "Important operations require approval. Check AI-generated output.",
    settingsRemoteAccess: "Remote access", remoteAccessDescription: "Local access stays password-free; connect your phone with an HTTPS URL and Token.",
    settingsProviders: "Providers", settingsBots: "Models & roles", settingsSkills: "Skills", workflowsNav: "Workflows", settingsAppearance: "Appearance",
    providersDescription: "Connect a model service, then assign models to your team.", providersSaved: "Saved", providerPreset: "Service preset", providerCustom: "Custom", providerID: "Provider ID", providerProtocol: "API protocol",
    providerKeyHint: "Keys stay in local configuration. Leave blank to keep an existing key.", providerModels: "Available models", providerFetchModels: "Fetch models", providerAddModel: "Add", delete: "Delete",
    botsDescription: "Choose each member's model, thinking depth and working instructions.", avatarAutomatic: "A consistent robot persona, matched automatically to the role.",
    skillsDescription: "Project skills are learned, saved and loaded on demand, not injected as a full catalog.", knowledgeDescription: "Memories are recalled on demand. Automatic records are not independently verified.", pluginsDescription: "Manage native plugin enablement, fingerprints and permissions.", manage: "Manage", mcpDescription:"Explicit project servers: stdio and Streamable HTTP. No auto-installation or implicit project .pi/mcp.json. OAuth is not included yet.",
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

  Object.assign(i18n.zh, {
    teamOption: "团队协作 · 自动分工", directGroup: "成员直聊", directShort: "直聊", teamModeHint: "由当前项目的主管协调团队，不是额外的 Leader。", directModeHint: "只交给选中的成员，不进行团队委派。",
    heroDesc: "交给团队自动分工，或选择一位成员直接处理。", syncLeaderModel: "与主管一致", providerAuth: "认证方式", authAnthropic: "Anthropic 标准 · x-api-key", authBearer: "兼容网关 · Bearer",
    selectAll: "全选", selectNone: "全不选", invertSelection: "反选", selectionFilterHint: "仅作用于当前搜索结果", modelConfigNote: "只保存勾选模型。新获取的模型默认不勾选；可单独设置上下文和思考等级，实际支持以 Pi 回读为准。",
    botModelDefaultNote: "选择模型时使用其默认思考等级；当前角色可以单独调整，已有角色不会被模型设置自动覆盖。", roleLeader: "团队主管", roleArchitect: "架构师", roleBackend: "后端工程师", roleFrontend: "前端工程师", roleReviewer: "代码审查", roleOperator: "桌面操作员 · Computer Use", usageUnavailable: "等待上下文统计", unknownWindow: "窗口未指定", status_waiting_approval: "等待授权", status_delegating: "委派中",
    teamRoles: "团队成员", duplicateRole: "复制", deleteRole: "删除", skillsAndMemory: "技能与记忆", skillsMemoryDesc: "项目技能与工程经验按需检索与激活，支持自主沉淀与主动修正。", addSkill: "新建技能", skillEditorTitle: "编写项目技能", skillName: "技能名称", skillEmployee: "归属成员", skillDesc: "简短说明", skillBody: "技能正文与指引", roleCapabilities: "工具与能力分配", capFiles: "代码与文件", capShell: "终端命令", capBrowser: "内置浏览器", capComputer: "桌面自动化 (Computer Use)", capReview: "代码审查门", capPlanning: "统筹与派发"
  });
  Object.assign(i18n.en, {
    teamOption: "Team collaboration · Auto-delegate", directGroup: "Direct conversation", directShort: "Direct", teamModeHint: "The project's team lead coordinates the team. This is not a second Leader.", directModeHint: "Only the selected member handles this task, without team delegation.",
    heroDesc: "Let the team delegate work, or choose a member to handle it directly.", syncLeaderModel: "Match team lead", providerAuth: "Authentication", authAnthropic: "Anthropic standard · x-api-key", authBearer: "Compatible gateway · Bearer",
    selectAll: "Select all", selectNone: "Select none", invertSelection: "Invert selection", selectionFilterHint: "Applies to current search results", modelConfigNote: "Only selected models are saved. Newly fetched models stay unselected. Configure each model's context and thinking levels; Pi runtime readback remains authoritative.",
    botModelDefaultNote: "Selecting a model applies its default thinking level. Each role can override it; existing roles are not changed automatically.", roleLeader: "Team lead", roleArchitect: "Architect", roleBackend: "Backend engineer", roleFrontend: "Frontend engineer", roleReviewer: "Code reviewer", roleOperator: "Computer Use Operator", usageUnavailable: "Context usage not available yet", unknownWindow: "window unspecified", status_waiting_approval: "Awaiting approval", status_delegating: "Delegating",
    teamRoles: "Subagents & Roles", duplicateRole: "Duplicate", deleteRole: "Delete", skillsAndMemory: "Skills & Memory", skillsMemoryDesc: "Project skills and long-term memory indexed on demand, with self-learning and user review.", addSkill: "New Skill", skillEditorTitle: "Author Project Skill", skillName: "Skill name", skillEmployee: "Assigned member", skillDesc: "Description", skillBody: "Skill instructions and body", roleCapabilities: "Tool Capabilities Grant", capFiles: "Files & Code", capShell: "Terminal & Shell", capBrowser: "Browser", capComputer: "Computer Use", capReview: "Review Gate", capPlanning: "Lead & Delegate"
  });
  Object.assign(i18n.zh, { workbench: "工作台", inspectDetails: "在工作台查看", inspectDetailsHint: "在右侧工作台查看任务目标、验收标准与执行工具", settingsPermissions: "权限", permissionsDescription: "为当前项目设置持续授权，避免每次点击 Allow once。随时可以撤销。", permissionPreset: "授权预设", permissionCustom: "自定义权限", permissionAsk: "全部逐次询问", permissionFiles: "允许项目文件写入", permissionTrusted: "信任项目 · 文件、终端、已启用工具", permissionWarning: "应用授权不是系统沙箱。终端/插件使用你的系统账号。授权只用于此项目并保存在本机，直到撤销；不会安装或启用未接入的工具。", revokePermissions: "撤销全部授权", savePermissions: "保存项目权限", allowProject: "此项目始终允许", stopped: "已停止", you: "你", projectMode: "项目群聊", composerNote: "成员在同一个项目中协作 · 可在权限设置中持续授权", pluginsDescription: "手动启用本地插件；按项目权限执行。", pluginsTip: "从 .botsteam/plugins/ 发现本地插件。执行能力由项目权限管理。" });
  Object.assign(i18n.en, { workbench: "Workbench", inspectDetails: "Inspect", inspectDetailsHint: "Inspect task brief, acceptance and tools in workbench", settingsPermissions: "Permissions", permissionsDescription: "Grant capabilities for this project instead of approving each call. Revoke at any time.", permissionPreset: "Permission preset", permissionCustom: "Custom capabilities", permissionAsk: "Ask for every call", permissionFiles: "Allow project file writes", permissionTrusted: "Trust project · files, shell, enabled tools", permissionWarning: "App authorization is not an OS sandbox. Shell/plugins use your OS account. Grants are local to this project until revoked; they do not install or enable disconnected tools.", revokePermissions: "Revoke all grants", savePermissions: "Save project permissions", allowProject: "Always allow for project", stopped: "Stopped", you: "You", projectMode: "Project group chat", composerNote: "A shared project with your team · manage persistent grants in Permissions", pluginsDescription: "Enable local plugins explicitly; project permissions apply.", pluginsTip: "Plugins are discovered in .botsteam/plugins/. Project permission settings govern execution." });
  Object.assign(i18n.zh, { botWorkspace: "工作区", chooseBotWorkspace: "选择文件夹", directComposerNote: "独立单聊 · 未添加工作目录 · 添加后会话归入该项目", directPlaceholder: "给这位 Bot 发消息或安排任务…" });
  Object.assign(i18n.en, { botWorkspace: "Workspace", chooseBotWorkspace: "Choose folder", directComposerNote: "Direct chat · no workspace · add a folder to move this conversation into the project", directPlaceholder: "Message this Bot or assign a task…" });
  Object.assign(i18n.zh, {cfgLevel:"级别",levelPrincipal:"专家",levelSenior:"高级",levelMid:"中级",levelJunior:"初级",roleFullstack:"全栈工程师",roleQA:"测试工程师",delegationHint:"Leader 按职责、级别和角色指令第一段分派任务，第一段请写清专长。团队有「代码审查」成员时，Leader 会为较复杂或有风险的改动在实现完成后排入审查（小改动不审查）；上游没有改动则跳过，不消耗 token。"});
  Object.assign(i18n.en, {cfgLevel:"Level",levelPrincipal:"Principal",levelSenior:"Senior",levelMid:"Mid",levelJunior:"Junior",roleFullstack:"Full-stack engineer",roleQA:"QA engineer",delegationHint:"The Leader assigns work by role, level and the first paragraph of these instructions, so state the specialty there. With a Code reviewer on the team, the Leader queues a review after implementation for non-trivial or risky changes (not for small edits); it is skipped at no token cost when nothing changed."});
  Object.assign(i18n.zh, {stopTeam:"停止团队",newMessages:"有新消息 ↓",interruptTask:"停止",interrupting:"停止中…",continueNew:"继续（新请求）",adjustRetry:"调整 / 改派",retryNote:"新请求将检查当前文件和未验证的 WIP，不会撤销已写入的文件。",retryInstructions:"补充要求",stoppedUnverified:"已停止 · 未完成 / 未验证",blockedUpstream:"未执行：上游被用户打断",dispatchPaused:"自动派工已暂停 · 等待你明确继续",phase_waiting_dependency:"等待依赖",phase_workspace_queue:"工作区排队",phase_run_slot_queue:"等待执行位",phase_waiting_children:"等待成员",phase_running:"执行中",phase_starting:"启动中",phase_queued:"排队中",phase_waiting_approval:"等待授权"});
  Object.assign(i18n.en, {stopTeam:"Stop team",newMessages:"New messages ↓",interruptTask:"Stop",interrupting:"Stopping…",continueNew:"Continue (new request)",adjustRetry:"Adjust / reassign",retryNote:"A new request checks current files and unverified WIP. It does not undo existing writes.",retryInstructions:"Additional instructions",stoppedUnverified:"Stopped · incomplete / unverified",blockedUpstream:"Not executed: upstream interrupted by user",dispatchPaused:"Auto-dispatch paused · explicit continuation required",phase_waiting_dependency:"Waiting for dependency",phase_workspace_queue:"Workspace queue",phase_run_slot_queue:"Waiting for a run slot",phase_waiting_children:"Waiting for members",phase_running:"Working",phase_starting:"Starting",phase_queued:"Queued",phase_waiting_approval:"Awaiting approval"});
  Object.assign(i18n.zh,{phase_waiting_input:"等待选择",status_waiting_input:"等待选择"});
  Object.assign(i18n.en,{phase_waiting_input:"Waiting for your choice",status_waiting_input:"Waiting for your choice"});
  Object.assign(i18n.zh, {phase_conversation_queue:"等待前一条回复"});
  Object.assign(i18n.en, {phase_conversation_queue:"Waiting for the previous response"});
  Object.assign(i18n.zh,{phase_cleanup_unknown:"已中断 · 清理待核验",phase_waiting_cleanup:"等待远端清理"});
  Object.assign(i18n.en,{phase_cleanup_unknown:"Interrupted · cleanup unconfirmed",phase_waiting_cleanup:"Waiting for remote cleanup"});
  const cleanupPendingTask = task => ["cleanup_unknown","waiting_cleanup"].includes(task?.phase);
  let statusCleanupPending = 0;
  Object.assign(i18n.zh, {loopTasks:"Loop 任务"});
  Object.assign(i18n.en, {loopTasks:"Loop task"});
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
    openProjectButton.title = t("openProject");
    openProjectButton.setAttribute("aria-label", t("openProject"));
    updateWorkspaceUI();
    const teamStop = document.getElementById("btn-stop-team");
    teamStop.title = t("stopTeam");
    teamStop.setAttribute("aria-label", t("stopTeam"));
    if (typeof window !== "undefined") {
      const languageBridge = window.webkit?.messageHandlers?.setAppLanguage;
      if (languageBridge) Promise.resolve(languageBridge.postMessage({ language: currentLang })).catch(() => {});
    }
    renderAssignSelect();
    renderBotSwitcher(false);
    updateModelContextTip();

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
        if (tc.compactBtn) tc.compactBtn.textContent = t("compactBtn");
        if (tc.badge && tc.card) {
          const status = tc.card.classList.contains("is-running") ? "running" : (tc.badge.dataset.status || "completed");
          renderBadgeContent(tc.badge, status);
        }
      }
    });
    pollStatus();
    questionInbox?.render();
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
      if (settingsManager.tab === "permissions") permissionsManager?.localize();
    }
    workbench?.localize();
    window.BotsTeamChoices?.refreshAll(); composerControls?.refresh();
    if (lastLoadedTasks.length) filterAndRenderTimeline();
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
    const zh = { leader: "团队主管", architect: "架构师", backend: "后端工程师", frontend: "前端工程师", fullstack: "全栈工程师", qa: "测试工程师", reviewer: "代码审查" };
    const en = { leader: "Team lead", architect: "Architect", backend: "Backend engineer", frontend: "Frontend engineer", fullstack: "Full-stack engineer", qa: "QA engineer", reviewer: "Code reviewer" };
    return (currentLang === "en" ? en : zh)[role] || role;
  }

  function employeeDisplayName(employee) {
    if (!employee) return "";
    const names = {
      bot_leader: ["Leader (团队主管)", "团队主管", "Team lead"], bot_architect: ["系统架构师", "架构师", "Architect"],
      bot_backend_senior: ["高级后端工程师", "高级后端工程师", "Senior backend engineer"], bot_backend_junior: ["初级后端工程师", "初级后端工程师", "Junior backend engineer"],
      bot_frontend: ["前端工程师", "前端工程师", "Frontend engineer"], bot_frontend_junior: ["初级前端工程师", "初级前端工程师", "Junior frontend engineer"], bot_reviewer: ["代码审查员", "代码审查", "Code reviewer"]
    };
    const preset = names[employee.id];
    return preset && employee.name === preset[0] ? preset[currentLang === "en" ? 2 : 1] : (employee.name || roleLabel(employee.role));
  }

  function projectDisplayName(project) {
    if (!project) return t("brandTag");
    if (project.id === "proj_botsteam" && project.name === "botsteam (当前工作区)") {
      const folder = (window.BotsTeamWorkspace.root(project) || "").split("/").filter(Boolean).at(-1);
      return folder && folder !== "Workspace" ? folder : t("brandTag");
    }
    return project.name || project.id;
  }

  function getLeaderEmployee() {
    return employees.find(e => e.role === "leader") || employees[0] || null;
  }

  function renewSession() {
    if (!sessionRenewal) sessionRenewal = fetch("/api/session", {method:"POST"}).then(async result => {
      if (!result.ok) { sessionFailure(result); throw new Error("Session unavailable"); }
      const session = await result.json(); csrfToken = session.csrf; if (document.documentElement) document.documentElement.dataset.remote = String(session.remote === true);
      if (currentProject) startSSE();
    }).finally(() => { sessionRenewal = null; });
    return sessionRenewal;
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

  function showNotice(message, error = false) {
    const notice = document.getElementById("workspace-notice");
    document.getElementById("workspace-notice-text").textContent = message;
    notice.hidden = !message;
    notice.classList.toggle("is-error", error);
    notice.setAttribute("role", error ? "alert" : "status");
  }

  function isDirectoryless(project = currentProject) { return !!project?.id?.startsWith("direct_") && !window.BotsTeamWorkspace.root(project); }

  function historyMutationBusy() {
    return !!projectManager?.deleting.has(currentProject?.id) || (conversationsUI?.removing?.projectID === currentProject?.id && conversationsUI?.removing?.id === currentConversationId);
  }

  function updateWorkspaceUI() {
    const hasProject = !!currentProject;
    questionInbox?.render();
    const hasWorkspace = hasProject && !isDirectoryless();
    const input = document.getElementById("chat-input-text");
    input.disabled = !hasProject || workspaceAttachBusy || historyMutationBusy();
    document.getElementById("code-content").readOnly = !!projectManager?.deleting.has(currentProject?.id);
    input.placeholder = t(hasProject ? (isSingleBotChat() ? "directPlaceholder" : "inputPlaceholder") : "chooseFolderFirst");
    ["btn-context-files", "btn-attach-files", "btn-sidebar-knowledge"].forEach(id => {
      document.getElementById(id).disabled = !hasWorkspace;
    });
    document.getElementById("dispatch-target-select").disabled = !hasProject || currentView.type === "bot";
    const loopButton = document.getElementById("btn-new-loop"); if (loopButton) loopButton.disabled = !hasWorkspace || currentView.type !== "project" || workspaceAttachBusy || historyMutationBusy();
    document.getElementById("composer-note").textContent = isSingleBotChat() && !isDirectoryless() ? (currentLang === "en" ? "Direct chat · this Bot only · workspace permissions apply" : "独立单聊 · 仅此 Bot 执行 · 使用当前工作目录权限") : t(currentView.type === "bot" ? "directComposerNote" : "composerNote");
    renderBotWorkspaces();
    document.getElementById("btn-welcome-project").hidden = hasProject;
    const heroBot = currentView.type === "bot" ? employees.find(e => e.id === currentView.id) : null;
    const heroBotName = heroBot ? employeeDisplayName(heroBot) : "";
    document.getElementById("hero-title-el").textContent = currentView.type === "bot" && hasProject ? (heroBotName ? (currentLang === "en" ? `Chat with ${heroBotName}` : `和${heroBotName}聊点什么？`) : (currentLang === "en" ? "Start a conversation" : "开始对话")) : t(hasProject ? "heroTitle" : "chooseFolderTitle");
    document.getElementById("hero-desc-el").textContent = currentView.type === "bot" && hasProject ? `${heroBot?.model_id ? heroBot.model_id + " · " : ""}${currentLang === "en" ? "Chat directly, or add a workspace when you need one." : "可以直接聊天，需要时再添加工作目录。"}` : t(hasProject ? "heroDesc" : "chooseFolderDescription");
    renderHeroTeam();
    updateContextBarUI();
    updateSendStopButton();
    updateEditorState();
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
    host.hidden = !!bot || !employees.length;
    if (host.hidden) { host.replaceChildren(); host.dataset.signature = ""; return; }
    const target = currentProject ? (document.getElementById("dispatch-target-select")?.value || "team") : "";
    const signature = JSON.stringify([currentLang, currentProject?.id || "", target, employees.map(e => [e.id, employeeDisplayName(e), e.role, e.model_id || ""])]);
    if (host.dataset.signature === signature) return;
    host.dataset.signature = signature;
    host.setAttribute("aria-label", currentProject ? (currentLang === "en" ? "Choose who handles it" : "选择处理者") : (currentLang === "en" ? "Chat with a Bot" : "直接找 Bot 聊天"));
    const caption = document.createElement("p");
    caption.className = "hero-team-caption";
    caption.textContent = currentProject ? (currentLang === "en" ? "Who should take it?" : "交给谁？") : (currentLang === "en" ? "Or chat with a Bot directly" : "或直接找一位 Bot 聊天");
    const row = document.createElement("div");
    row.className = "hero-team-row";
    const choose = (id, button) => {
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
    const ordered = [...employees].sort((a, b) => (b.role === "leader") - (a.role === "leader"));
    if (currentProject) make("team", currentLang === "en" ? "Team" : "团队协作", t("teamOption"), pod => {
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

  function startApp() {
    setupEventListeners();
    applyI18n();
    loadProjects();
    loadEmployees();
    loadAvailableModels();
    loadProviders();
    setInterval(pollStatus, 3000);
    setInterval(pollPermissions, 1500);
    setInterval(()=>questionInbox?.refresh(),1500);
    setInterval(()=>credentialInbox?.refresh(),1500);
  }

  // --- Projects, Sidebar & Status ---

  async function loadProjects() {
    const navigation = viewSwitchSequence;
    try {
      const res = await apiFetch("/api/projects");
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      projects = Array.isArray(data) ? data.filter(project => !projectManager?.removed.has(project.id)) : [];
      const legacySelect = document.getElementById("project-select");
      if (legacySelect) {
        legacySelect.replaceChildren();
        projects.forEach(p => {
          const opt = document.createElement("option");
          opt.value = p.id;
          opt.textContent = projectDisplayName(p);
          legacySelect.appendChild(opt);
        });
      }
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
    if (dispatchBusy || retryBusy || workspaceAttachBusy || loopSubmitting || conversationsUI?.busy || mcpManager?.dirty || mcpManager?.busy || (currentFile && document.getElementById("code-content").value !== currentFileContent)) {
      showNotice(currentLang === "en" ? "Save pending file/settings edits and finish current changes before deleting this project." : "请先保存文件／设置修改，并完成当前操作后再删除项目。", true); return false;
    }
    return true;
  }

  async function projectRemoved(project) {
    projects = projects.filter(item => item.id !== project.id);
    if (currentProject?.id === project.id) {
      viewSwitchSequence++;
      eventSource?.close(); eventSource = null;
      document.getElementById("chat-input-text").value = "";
      const next = projects[0] || null;
      activateProject(next, {type:"project",id:next?.id || ""}, true);
      if (!next) localStorage.removeItem?.("botsteam_last_view");
    }
    for (const key of [...composerDrafts.keys()]) if (key.startsWith(`${project.id}:`)) composerDrafts.delete(key);
    composerDrafts.flush?.();
    localStorage.removeItem?.(`botsteam_conversation:${project.id}`);
    localStorage.removeItem?.(`botsteam_dev_url_${project.id}`);
    if (localStorage.getItem("botsteam_project") === project.id) localStorage.removeItem?.("botsteam_project");
    renderSidebarProjects(); updateWorkspaceUI(); await loadProjects();
  }

  function renderSidebarProjects() {
    const list = document.getElementById("sidebar-project-list");
    if (!list) return;
    list.replaceChildren();
    conversationRail = null;

    const filtered = projects.filter(p => {
      if (!sidebarSearchQuery) return true;
      return `${projectDisplayName(p)} ${window.BotsTeamWorkspace.root(p) || ""}`.toLowerCase().includes(sidebarSearchQuery);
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
      const remoteProject = window.BotsTeamWorkspace.isRemote(p);
      item.title = remoteProject ? `SSH · ${p.name || ""}\n${window.BotsTeamWorkspace.root(p)}` : (window.BotsTeamWorkspace.root(p) || p.name || p.id);
      if (isSelected) item.setAttribute("aria-current", "page");

      const avatar = document.createElement("span");
      avatar.className = "sidebar-item-avatar";
      mountIcon(avatar, remoteProject ? "globe" : "folder", 18);

      const name = document.createElement("span");
      name.className = "sidebar-item-name";
      name.textContent = projectDisplayName(p);

      const info = document.createElement("span");
      info.className = "project-item-info";
      info.appendChild(name);
      // Paths repeat the composer footer; show one only to tell same-named folders apart.
      if (window.BotsTeamWorkspace.root(p) && filtered.some(other => other !== p && projectDisplayName(other) === projectDisplayName(p))) {
        const path = document.createElement("span");
        path.className = "sidebar-project-path";
        path.textContent = window.BotsTeamWorkspace.root(p);
        info.appendChild(path);
      }
      item.appendChild(avatar);
      item.appendChild(info);
      item.addEventListener("click", () => { if (switchProject(p.id)) focusComposer(); });
      const row = document.createElement("div"); row.className = "sidebar-project-row";
      const remove = document.createElement("button"); remove.type = "button"; remove.className = "sidebar-project-delete";
      remove.title = currentLang === "en" ? "Delete project (keep files)" : "删除项目（保留工程文件）"; remove.setAttribute("aria-label", remove.title); mountIcon(remove, "trash", 14);
      remove.disabled = !!projectManager?.deleting.has(p.id); remove.setAttribute("aria-busy", String(remove.disabled));
      remove.addEventListener("click", event => { event.stopPropagation(); projectManager?.remove(p); });
      row.append(item, remove); list.appendChild(row);
      if (isSelected && conversationsUI) {
        conversationRail = document.createElement("div");
        list.appendChild(conversationRail);
        renderConversationRail();
      }
    });
  }

  function renderSidebarBots() {
    const list = document.getElementById("sidebar-bot-list");
    if (!list) return;
    list.replaceChildren();

    const filtered = employees.filter(emp => {
      if (!sidebarSearchQuery) return true;
      return `${employeeDisplayName(emp)} ${emp.name || ""} ${emp.model_id || ""}`.toLowerCase().includes(sidebarSearchQuery) ||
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
      name.textContent = employeeDisplayName(emp);
      name.title = name.textContent;

      const time = document.createElement("span");
      time.className = "sidebar-bot-time";
      time.textContent = isRunning ? (currentLang === "en" ? "Active" : "运行中") : (currentLang === "en" ? "Ready" : "就绪");
      if (isRunning) window.BotsTeamResources?.apply(time, emp.id);

      topRow.appendChild(name);
      topRow.appendChild(time);

      const sub = document.createElement("div");
      sub.className = "sidebar-bot-sub";
      sub.textContent = emp.model_id || (currentLang === "en" ? "Model not configured" : "未配置模型");
      sub.title = [emp.provider_id, emp.model_id].filter(Boolean).join(" / ");

      info.appendChild(topRow);
      info.appendChild(sub);

      const dot = document.createElement("span");
      dot.className = "sidebar-item-dot" + (isRunning ? " sidebar-bot-dot" : "");

      item.appendChild(avatar);
      item.appendChild(info);
      item.appendChild(dot);

      item.addEventListener("click", () => {
        switchView({ type: "bot", id: emp.id }).then(changed => { if (changed) focusComposer(); });
      });

      list.appendChild(botFastManager?.wrap(item, emp) || item);
    });
    botFastManager?.refresh();
  }

  function isEmployeeRunning(empId) {
    return Array.from(activeTaskIDs).some(taskId => {
      const card = taskCards[taskId];
      return card && card.card && card.card.classList.contains("is-running") && card.empId === empId;
    });
  }

  function draftKey(projectID = currentProject?.id, view = currentView, conversation = currentConversationId) { return `${projectID || ""}:${view.type === "bot" ? `bot:${view.id}` : `project:${conversation || ""}`}`; }
  function browserContext() {
    return { project_id: currentProject?.id || "", conversation_id: currentView.type === "project" ? currentConversationId : undefined, employee_id: currentView.type === "bot" ? currentView.id : undefined, task_id: currentView.type === "project" && !currentConversationId ? lastLoadedTasks.filter(task => !task.parent_id && taskInCurrentView(task)).at(-1)?.id : undefined };
  }

  function conversationRemoved(id, projectID) {
    composerDrafts.delete(draftKey(projectID, {type:"project"}, id)); composerDrafts.flush?.();
    conversationTargets.delete(id);
    try { localStorage.setItem("botsteam_conversation_targets", JSON.stringify(Object.fromEntries(conversationTargets))); } catch { /* local preference only */ }
    if (currentProject?.id !== projectID) return;
    taskLoadSequence++;
    lastLoadedTasks = lastLoadedTasks.filter(task => task.conversation_id !== id);
    if (currentView.type === "project" && currentConversationId === id) { document.getElementById("chat-input-text").value = ""; currentConversationId = ""; }
    filterAndRenderTimeline(lastLoadedTasks);
  }

  // Selecting a conversation keeps each thread's unsent draft separate.
  function selectConversation(id) {
    const composer = document.getElementById("chat-input-text");
    if (currentProject && currentView.type === "project") composerDrafts.set(draftKey(), composer.value);
    currentConversationId = id || "";
    if (currentView.type === "project") composer.value = composerDrafts.get(draftKey()) || "";
    renderConversationRail(); updateContextBarUI(); syncTargetPickerWithView(); filterAndRenderTimeline(lastLoadedTasks); updateSendStopButton();
    window.BotsTeamChatState?.resizeInput(composer);
    focusComposer();
  }

  function renderConversationRail() {
    if (!conversationRail || !conversationsUI) return;
    const live = new Set(lastLoadedTasks.filter(task => ["pending", "running"].includes(task.status) && !cleanupPendingTask(task) && task.conversation_id).map(task => task.conversation_id));
    const cleanup = new Set(lastLoadedTasks.filter(task => cleanupPendingTask(task) && task.conversation_id).map(task => task.conversation_id));
    conversationsUI.render(conversationRail, live, cleanup);
    updateContextBarUI();
  }

  function rememberConversationTarget(id, bot) {
    conversationTargets.set(id, bot);
    if (conversationTargets.size > 200) conversationTargets.delete(conversationTargets.keys().next().value);
    try { localStorage.setItem?.("botsteam_conversation_targets", JSON.stringify(Object.fromEntries(conversationTargets))); } catch { /* navigation must not depend on storage */ }
  }

  function conversationTarget() {
    if (!currentConversationId) return "team";
    if (conversationTargets.has(currentConversationId)) return conversationTargets.get(currentConversationId);
    const latest = lastLoadedTasks.filter(task => task.conversation_id === currentConversationId && !task.parent_id).at(-1);
    return latest?.mode === "direct" ? latest.assigned_employee_id : "team";
  }
  function isSingleBotChat() {
    if (currentView.type === "bot") return true;
    if (!currentConversationId || conversationTarget() === "team") return false;
    return !lastLoadedTasks.some(task => !task.parent_id && task.conversation_id === currentConversationId && task.mode !== "direct");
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
    const composer = document.getElementById("chat-input-text");
    if (currentProject) composerDrafts.set(draftKey(), composer.value);
    currentView = view;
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
    return !currentFile || document.getElementById("code-content").value === currentFileContent || confirm(currentLang === "zh" ? "有未保存的文件修改，丢弃并切换项目？" : "Discard unsaved edits and switch project?");
  }

  async function changeBotWorkspace(projectID) {
    if (currentView.type !== "bot" || !isDirectoryless() || dispatchBusy || workspaceAttachBusy || retryBusy) return false;
    const project = projects.find(item => item.id === projectID);
    if (!project || !canLeaveProject()) return false;
    if (activeTaskIDs.size) { showNotice(currentLang === "en" ? "Wait for this Bot to finish, or stop it before adding a workspace." : "请等待此 Bot 完成，或先停止任务再添加工作目录。", true); return false; }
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
        if (title) { title.textContent = employeeDisplayName(bot); title.title = title.textContent; }
        if (subtitle) subtitle.textContent = t("botDirectChat");
        if (pill) { pill.hidden = false; pill.textContent = t("botDirectChat"); }
      }
    } else {
      // The composer footer already names the project folder and path; the header carries the
      // thread being read, like a session title, instead of repeating the working directory.
      const conversation = conversationsUI?.current();
      if (avatar) { avatar.hidden = true; avatar.replaceChildren(); }
      if (title) { title.textContent = conversation ? conversationsUI.title(conversation) : (currentProject ? (currentLang === "en" ? "New conversation" : "新对话") : projectDisplayName(currentProject)); title.title = title.textContent; }
      if (subtitle) subtitle.textContent = "";
      if (pill) { pill.hidden = true; pill.textContent = ""; }
    }
    if (subtitle) subtitle.title = "";
  }

  function syncTargetPickerWithView() {
    const targetSelect = document.getElementById("dispatch-target-select");
    const legacySelect = document.getElementById("assign-bot-select");

    if (currentView.type === "bot") {
      if (targetSelect) targetSelect.value = currentView.id;
      if (legacySelect) legacySelect.value = currentView.id;
    } else {
      if (targetSelect) targetSelect.value = conversationTarget();
    }
    composerControls?.refresh();
  }

  function switchProject(projectID, view = {type:"project", id:projectID}) {
    if (retryBusy || workspaceAttachBusy) return false;
    const next = projects.find(p => p.id === projectID);
    if (!next) return false;
    viewSwitchSequence++;
    return activateProject(next, view);
  }

  function activateProject(next, view, deleted = false) {
    if (next && next.id === currentProject?.id) {
      currentProject = next;
      // Bot clicks never inherit or remember a project directory.
      if (view.type === "project") localStorage.setItem?.("botsteam_project", next.id);
      setView(view);
      return true;
    }
    if (!deleted && !canLeaveProject()) return false;
    const composer = document.getElementById("chat-input-text");
    if (currentProject && !deleted) composerDrafts.set(draftKey(), composer.value);
    composer.value = next ? composerDrafts.get(draftKey(next.id, view, "")) || "" : "";
    currentProject = next;
    currentConversationId = "";
    conversationsUI?.reset();
    if (next && !isDirectoryless(next)) conversationsUI?.load();
    currentView = view;
    window.BotsTeamChatState?.rememberView(localStorage, view);
    if (view.type === "project") { if (next) localStorage.setItem?.("botsteam_project", next.id); else localStorage.removeItem?.("botsteam_project"); }

    const legacySelect = document.getElementById("project-select");
    if (legacySelect) legacySelect.value = next?.id || "";

    fileOpenSequence++;
    currentFile = currentFileVersion = currentFileProject = currentFileContent = "";
    currentFileMissing = false;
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
    activityProjection?.clear(); approvalCards.clear(); permissionPollSequence++;
    questionInbox?.reset();
    clearTimeout(taskRefreshTimer); taskRefreshTimer = null;
    clearTimeout(workspaceRefreshTimer); workspaceRefreshTimer = null;
    workbench?.reset(next);
    deliveryUI?.reset();
    turnChangesUI?.reset();
    turnUsageUI?.reset();
    messageProjection?.clear(); messageNodes.clear(); messageRefs.clear(); lastTimelineIDs.clear();
    if (settingsManager?.tab === "permissions") permissionsManager?.load();
    if(mcpManager?.projectID)mcpManager.load();
    if(settingsManager?.tab==="skills")settingsManager.loadSkills();
    loadEmployees();

    document.getElementById("approval-banner").classList.remove("active");
    document.getElementById("approval-inbox").replaceChildren();
    document.getElementById("file-list").replaceChildren();
    renderSidebarProjects();
    renderSidebarBots();
    renderTargetPicker();
    syncTargetPickerWithView();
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
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      statusReachable = true;
      if (currentProject && (!eventSource || eventSource.readyState === 2)) startSSE();
      statusActiveRuns = data.live_runs ?? data.active_runs ?? 0;
      statusCleanupPending = data.cleanup_pending_runs || 0;
      renderConnectionStatus();
      updateSendStopButton();
      renderSidebarBots();
    } catch (e) { statusReachable = false; renderConnectionStatus(); }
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

  function renderPermissions(reqs) {
    const banner=document.getElementById("approval-banner"),inbox=document.getElementById("approval-inbox");
    const pending=(Array.isArray(reqs)?reqs:[]).filter(req=>req.status==="pending" && req.project_id===currentProject?.id),keep=new Set(pending.map(req=>req.id));
    for(const [id,ref]of approvalCards)if(!keep.has(id)){ref.card.remove();approvalCards.delete(id);}
    banner.classList.toggle("active",pending.length>0);
    // Remote projects execute as the SSH account on that host, not this Mac's account.
    const tip=banner.querySelector(".approval-tip");
    if(tip)tip.textContent=window.BotsTeamWorkspace?.isRemote(currentProject)?(currentLang==="en"?"Runs as your SSH account on the remote host, not inside a sandbox.":"操作以远端主机上的 SSH 账号执行，不在沙箱中。"):t("approvalTip");
    for(const req of pending){
      let ref=approvalCards.get(req.id);
      if(!ref){
        const card=document.createElement("div"),desc=document.createElement("div"),title=document.createElement("strong"),resource=document.createElement("code"),attribution=document.createElement("small"),error=document.createElement("span"),actions=document.createElement("div");
        card.className="approval-card";card.dataset.requestId=req.id;desc.className="approval-desc";resource.className="approval-resource";attribution.className="approval-attribution";error.className="approval-error";error.setAttribute("role","status");actions.className="approval-action-btns";
        const buttons=[true,"project",false].map(choice=>{const button=document.createElement("button");button.type="button";button.className=choice===false?"approval-btn-deny":"approval-btn-allow";button.addEventListener("click",()=>{
          if(req.project_id!==currentProject?.id || resolvingPermissions.has(req.id))return;
          if(choice==="project"&&!confirm(currentLang==="en"?`Allow ${capabilityLabel(req.capability)} for this project until revoked? Shell/plugins run as your OS account, not in a sandbox.`:`持续允许此项目${capabilityLabel(req.capability)}，直到撤销？终端/插件使用你的系统账号执行，并非沙箱。`))return;
          resolvePermission(req.id,choice!==false,choice==="project"?"project":"once",req.project_id);
        });actions.appendChild(button);return button;});
        desc.append(title,resource,attribution,error);card.append(desc,actions);inbox.appendChild(card);ref={card,title,resource,attribution,error,buttons};approvalCards.set(req.id,ref);
      }
      const employee=employees.find(member=>member.id===req.employee_id),task=lastLoadedTasks.find(item=>item.id===req.task_id);
      ref.title.textContent=capabilityLabel(req.capability);
      const safeResource=window.BotsTeamActivity?.redact(req.resource)||String(req.resource||"").slice(0,2000);
      const root=(window.BotsTeamWorkspace.root(currentProject)||"").replace(/\/$/,"");
      ref.resource.textContent=["file_read","file_write"].includes(req.capability)&&root&&safeResource.startsWith(root+"/")?safeResource.slice(root.length+1):safeResource;
      ref.resource.title=safeResource;
      ref.attribution.textContent=[employee?employeeDisplayName(employee):req.employee_id,task?.title||""].filter(Boolean).join(" · ").slice(0,300);
      ref.attribution.title=window.BotsTeamActivity?.redact(req.reason)||String(req.reason||"").slice(0,500);
      [t("allowOnce"),t("allowProject"),t("deny")].forEach((label,index)=>{ref.buttons[index].textContent=label;ref.buttons[index].disabled=resolvingPermissions.has(req.id);});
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
      permissionPollSequence++;ref?.card.remove();approvalCards.delete(id);
      if(allow&&scope==="project")await permissionsManager?.refreshSaved();
      await pollPermissions();
    } catch(error){if(projectID===currentProject?.id&&ref)ref.error.textContent=error.message;}
    finally{resolvingPermissions.delete(id);if(projectID===currentProject?.id&&approvalCards.get(id)===ref){for(const button of ref.buttons)button.disabled=false;ref.card.setAttribute("aria-busy","false");}}
  }

  // --- Employees & Settings Modal ---

  async function loadEmployees() {
    try {
      const projectID=currentProject?.id||"";
      const res = await apiFetch(`/api/employees?project_id=${encodeURIComponent(projectID)}`);
      const data=await res.json();if(projectID!==(currentProject?.id||""))return;
      if(!res.ok||!Array.isArray(data))return; // keep the last valid roster on API errors
      employees=data;
      renderAssignSelect();
      renderTargetPicker();
      renderSidebarBots();
      updateWorkspaceUI(); // hero title/lineup and composer use the roster
      renderBotSwitcher();
      composerControls?.refresh();
      filterAndRenderTimeline(); // names/avatars of cards rendered before the roster arrived
    } catch (e) {}
  }

  function renderAssignSelect() {
    const select = document.getElementById("assign-bot-select");
    if (!select) return;
    select.replaceChildren();

    employees.forEach(emp => {
      const opt = document.createElement("option");
      opt.value = emp.id;
      opt.textContent = employeeDisplayName(emp);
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

    const direct = document.createElement("optgroup");
    direct.label = t("directGroup");
    employees.forEach(emp => {
      const opt = document.createElement("option");
      opt.value = emp.id;
      opt.textContent = employeeDisplayName(emp) + (emp.role === "leader" ? ` · ${t("directShort")}` : "");
      direct.appendChild(opt);
    });
    select.appendChild(direct);

    if (currentView.type === "bot") {
      select.value = currentView.id;
    } else if (currentConversationId) {
      select.value = conversationTarget();
    } else if (previous && Array.from(select.options).some(o => o.value === previous)) {
      select.value = previous;
    } else {
      select.value = "team";
    }
    select.title = t(currentView.type === "bot" ? "directModeHint" : "teamModeHint");
    composerControls?.refresh();

  }

  function roleTitle(role) {
    const map = {
      leader: t("roleLeader"), architect: t("roleArchitect"), backend: t("roleBackend"),
      frontend: t("roleFrontend"), fullstack: t("roleFullstack"), qa: t("roleQA"),
      reviewer: t("roleReviewer"), operator: t("roleOperator")
    };
    return map[role] || role;
  }
  function levelTitle(lvl) {
    const map = { principal: t("levelPrincipal"), senior: t("levelSenior"), mid: t("levelMid"), junior: t("levelJunior") };
    return map[lvl] || lvl;
  }
  // Keep legacy/custom roles intact instead of silently blanking the select.
  function setRoleSelect(role) {
    const select = document.getElementById("cfg-role");
    if (role && !Array.from(select.options || []).some(option => option.value === role)) {
      const option = document.createElement("option");
      option.value = role; option.textContent = roleTitle(role); option.dataset.legacy = "true";
      select.appendChild(option);
    }
    select.value = role;
  }
  const roleCapabilityKeys = ["files", "shell", "browser", "computer", "review", "planning"];
  let roleBaseline = "", roleNewDraft = false, roleSaving = false;
  const roleDisabledControls = new Map();
  function selectedRoleCapabilities() {
    return Array.from(document.querySelectorAll("#role-capabilities-chips input:checked"), input => input.value);
  }
  function roleFormSnapshot() {
    return JSON.stringify([...["cfg-name", "cfg-role", "cfg-level", "cfg-avatar-input", "cfg-provider", "cfg-model", "cfg-thinking", "cfg-service-tier", "cfg-instructions", "cfg-compact-threshold"].map(id => document.getElementById(id)?.value || ""), document.getElementById("cfg-auto-compact")?.checked, selectedRoleCapabilities()]);
  }
  function roleHasChanges() { return roleNewDraft || !!roleBaseline && roleBaseline !== roleFormSnapshot(); }
  function canDiscardRole() {
    return !roleSaving && (!roleHasChanges() || confirm(currentLang === "en" ? "Discard unsaved role changes?" : "放弃尚未保存的角色修改？"));
  }
  function roleDraftChanged() {
    const dirty = roleHasChanges();
    document.querySelector("#pane-bots .settings-save-bar")?.classList.toggle("is-dirty", dirty);
    if (!roleSaving) document.getElementById("bot-save-feedback").textContent = dirty ? (currentLang === "en" ? "Unsaved changes" : "有未保存的修改") : "";
  }
  function markRoleLoaded(isNew = false) {
    roleNewDraft = isNew;
    roleBaseline = roleFormSnapshot();
    document.getElementById("role-editing-label").textContent = document.getElementById("cfg-name").value;
    roleDraftChanged();
  }
  function setRoleBusy(busy) {
    roleSaving = busy;
    const pane = document.getElementById("pane-bots");
    pane.setAttribute("aria-busy", String(busy));
    if (busy) pane.querySelectorAll("input, select, textarea, button").forEach(el => { roleDisabledControls.set(el, el.disabled); el.disabled = true; });
    else { roleDisabledControls.forEach((disabled, el) => { el.disabled = disabled; }); roleDisabledControls.clear(); }
    window.BotsTeamChoices?.refreshAll();
    renderRolesCardsList();
    // Controls rebuilt while busy (model options, capability chips) were never captured above.
    if (!busy) {
      renderRoleModelPicker();
      document.querySelectorAll("#role-capabilities-chips input").forEach(input => { input.disabled = false; });
    }
  }
  // One-shot confirmation pulse; restarts cleanly on repeated saves.
  function flashSaved(el) {
    if (!el) return;
    el.classList.remove("is-flash");
    void el.offsetWidth;
    el.classList.add("is-flash");
  }
  function selectRole(botId) {
    if (botId && botId === editingBotId) return !roleSaving;
    if (!canDiscardRole()) {
      document.getElementById("cfg-bot-switcher").value = editingBotId || "";
      return false;
    }
    loadBotConfigIntoForm(botId);
    return true;
  }
  function renderRoleCapabilities(value) {
    const container = document.getElementById("role-capabilities-chips");
    if (!container) return;
    const selected = new Set(Array.isArray(value) ? value : roleCapabilityKeys);
    container.replaceChildren();
    for (const key of roleCapabilityKeys) {
      const chip = document.createElement("label"), input = document.createElement("input"), label = document.createElement("span");
      chip.className = "role-cap-chip";
      input.type = "checkbox"; input.value = key; input.checked = selected.has(key); input.disabled = roleSaving;
      label.textContent = t(`cap${key[0].toUpperCase()}${key.slice(1)}`);
      input.addEventListener("change", roleDraftChanged);
      chip.append(input, label); container.appendChild(chip);
    }
    document.getElementById("role-capabilities-hint").textContent = currentLang === "en" ? "Future runs only; project permissions are separate. Planning requires the actual Leader's team root task. Review controls automatic review eligibility." : "仅后续 Run 生效，项目授权独立。统筹仅真实 Leader 的团队根任务可用；审查控制自动审查资格。";
  }
  function renderRolesCardsList() {
    const list = document.getElementById("roles-cards-list");
    if (!list) return;
    list.replaceChildren();
    employees.forEach(emp => {
      const card = document.createElement("button");
      card.type = "button"; card.disabled = roleSaving;
      card.className = "role-nav-card" + (emp.id === editingBotId ? " active" : "");
      card.dataset.employeeId = emp.id;
      card.setAttribute("aria-pressed", String(emp.id === editingBotId));
      card.setAttribute("aria-label", employeeDisplayName(emp));
      const avatarBox = document.createElement("div");
      avatarBox.className = "avatar-preview-box";
      mountBotAvatar(avatarBox, emp, 26);
      // One compact row per member: name, duty · level, and the model it runs on,
      // so the whole team's setup can be scanned without opening each role.
      const info = document.createElement("div");
      info.className = "role-nav-card-info";
      const name = document.createElement("div");
      name.className = "role-nav-card-name";
      name.textContent = employeeDisplayName(emp);
      const sub = document.createElement("div");
      sub.className = "role-nav-card-sub";
      sub.textContent = `${roleTitle(emp.role)} · ${levelTitle(emp.task_level || "senior")}`;
      const model = document.createElement("div");
      model.className = "role-nav-card-model";
      const thinking = emp.thinking_level && window.BotsTeamModelCapabilities ? window.BotsTeamModelCapabilities.label(emp.thinking_level, currentLang === "en") : "";
      model.textContent = [emp.model_id || (currentLang === "en" ? "No model" : "未选模型"), thinking].filter(Boolean).join(" · ");
      card.title = `${name.textContent}\n${sub.textContent}\n${emp.provider_id ? `${emp.provider_id} / ` : ""}${model.textContent}`;
      info.append(name, sub, model);
      card.append(avatarBox, info);
      card.addEventListener("click", () => selectRole(emp.id));
      list.appendChild(card);
    });
  }
  function renderBotSwitcher(refreshForm = true) {
    const preserveDraft = roleSaving || roleHasChanges();
    const switcher = document.getElementById("cfg-bot-switcher");
    if (switcher) {
      switcher.replaceChildren();
      employees.forEach(emp => {
        const opt = document.createElement("option");
        opt.value = emp.id;
        opt.textContent = employeeDisplayName(emp);
        switcher.appendChild(opt);
      });
    }
    if (employees.length > 0) {
      if (!preserveDraft && (!editingBotId || !employees.some(e => e.id === editingBotId))) {
        editingBotId = employees[0].id;
      }
      if (switcher) switcher.value = editingBotId;
    }
    renderRolesCardsList();
    if (refreshForm && editingBotId && !preserveDraft) loadBotConfigIntoForm(editingBotId);
  }

  async function loadAvailableModels() {
    try {
      const res = await apiFetch("/api/models");
      const data = await res.json();
      if (res.ok) availableModels = data.models || [];
      updateModelSuggestions();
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
  function selectedRoleModel() { return resolveModel(document.getElementById("cfg-provider").value,document.getElementById("cfg-model").value.trim()); }

  function declaredThinkingLevels(model) {
    if (model?.supportedThinkingLevels) return model.supportedThinkingLevels;
    if (model && typeof window !== "undefined" && window.BotsTeamModelCapabilities) return window.BotsTeamModelCapabilities.supported(model);
    return ["off", "minimal", "low", "medium", "high", "xhigh", "max"];
  }

  function updateModelContextTip(applyDefault = false, savedThinking) {
    const tip = document.getElementById("cfg-model-context-tip"), model = selectedRoleModel();
    const select = document.getElementById("cfg-thinking"), previous = savedThinking ?? (select.value || "off");
    const supported = declaredThinkingLevels(model);
    const defaultLevel = window.BotsTeamModelCapabilities?.defaultThinking(model) || model?.botsteam?.thinkingLevel || model?.defaultThinkingLevel || "";
    const preferred = applyDefault ? (defaultLevel || (supported.includes(previous) ? previous : supported[0])) : previous;
    select.replaceChildren();
    for (const level of supported) {
      const option = document.createElement("option"); option.value = level;
      option.textContent = typeof window !== "undefined" && window.BotsTeamModelCapabilities ? window.BotsTeamModelCapabilities.label(level, currentLang === "en") : level;
      select.appendChild(option);
    }
    if (preferred && !supported.includes(preferred)) {
      const option = document.createElement("option"); option.value = preferred; option.disabled = true;
      option.textContent = `${preferred} · ${currentLang === "en" ? "not supported by this model" : "不在此模型支持列表中"}`; select.appendChild(option);
    }
    select.value = preferred || "off";
    const effective = model && window.BotsTeamModelCapabilities ? window.BotsTeamModelCapabilities.effective(model) : model;
    const context = effective?.contextWindow ? `${formatTokens(effective.contextWindow)} tokens` : t("unknownWindow");
    const output = effective?.maxTokens ? ` · ${currentLang === "en" ? "Max output" : "最大输出"} ${formatTokens(effective.maxTokens)}` : "";
    const source = model && !model.contextWindow ? (currentLang === "en" ? " · Pi custom-model default" : " · Pi 自定义模型默认") : "";
    tip.textContent = `${t("contextLabel")} · ${context}${output}${source}`;
    window.BotsTeamChoices?.refresh("cfg-thinking");
  }

  async function openProjectFromPicker(project, target) {
    const index = projects.findIndex(item => item.id === project.id);
    if (index === -1) projects.unshift(project); else projects[index] = project;
    sidebarSearchQuery = "";
    document.getElementById("sidebar-search-input").value = "";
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
        api: apiFetch, language: () => currentLang, project:()=>currentProject, employees:()=>employees,
        roleBusy: () => roleSaving,
        notice: showNotice,
        onRemoteProjectOpen: async (project, target) => {
          if (roleSaving || settingsManager?.busy || permissionsManager?.busy || !canDiscardRole() || !settingsManager.canDiscard()) return false;
          const opened = await openProjectFromPicker(project, target);
          if (opened !== false) hideModal("bot-config-modal", true);
          return opened;
        },
        onRemoteReady: () => { if (window.BotsTeamWorkspace?.isRemote(currentProject)) loadFiles(); },
        onProviders: providers => {
          configuredProviders = providers;
          renderProviderSelect();
          updateModelSuggestions();
          loadAvailableModels();
          renderSidebarBots(); composerControls?.refresh();
        },
        onLanguage: setLanguage,
        onPermissions: () => permissionsManager?.load(),
        onMCP:()=>mcpManager?.load(),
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
    window.BotsTeamChoices?.refresh("cfg-provider");
  }

  function roleProviderModels() {
    const provider = document.getElementById("cfg-provider").value;
    const all = availableModels.filter(model => model.provider === provider);
    for (const model of configuredProviders.find(item => item.id === provider)?.models || []) {
      const index = all.findIndex(item => item.id === model.id);
      if (index < 0) all.push({ ...model, provider }); else all[index] = { ...all[index], ...model };
    }
    return all;
  }
  function renderRoleServiceTier(value) {
    const api=configuredProviders.find(p=>p.id===document.getElementById("cfg-provider").value)?.api;
    const model=selectedRoleModel() || {id:document.getElementById("cfg-model").value.trim()};
    window.BotsTeamServiceTier?.renderBot(model,api,currentLang==="en",value,roleSaving);
  }
  function renderRoleModelPicker() {
    const list = document.getElementById("role-model-options"), selected = document.getElementById("cfg-model").value.trim();
    const provider = document.getElementById("cfg-provider").value, all = roleProviderModels();
    const model = all.find(item => item.id === selected), summary = document.getElementById("role-model-selected");
    summary.textContent = selected ? `${model?.name && model.name !== selected ? model.name + " · " : ""}${selected}${model ? "" : (currentLang === "en" ? " · manual / unlisted" : " · 手动 / 未列出")}` : (currentLang === "en" ? `Browse models · ${provider || "No provider"}` : `浏览模型 · ${provider || "未选服务商"}`);
    renderRoleServiceTier();
    const query = document.getElementById("role-model-search").value.trim().toLowerCase();
    const filtered = all.filter(item => `${item.name || ""} ${item.id}`.toLowerCase().includes(query));
    list.replaceChildren();
    for (const item of filtered) {
      const button = document.createElement("button"), name = document.createElement("span"), id = document.createElement("small");
      button.type = "button"; button.className = "role-model-option"; button.disabled = roleSaving;
      button.setAttribute("aria-pressed", String(item.id === selected));
      name.textContent = item.name || item.id; id.textContent = item.id;
      button.append(name, id);
      button.addEventListener("click", () => {
        if (roleSaving) return;
        document.getElementById("cfg-model").value = item.id;
        document.getElementById("role-model-picker").open = false;
        updateModelSuggestions(); roleDraftChanged(); summary.focus();
      });
      list.appendChild(button);
    }
    if (!filtered.length) {
      const empty = document.createElement("p"); empty.className = "settings-empty";
      empty.textContent = currentLang === "en" ? "No matching enabled models. Enter an exact model ID below, or configure this provider." : "无匹配的已启用模型。可在下方手动输入 ID，或配置此服务商。";
      list.appendChild(empty);
    }
  }
  function changeRoleProvider() {
    // Keep only a model actually listed by the new provider. Manual IDs must
    // be explicitly entered again; never mutate another role's configuration.
    const input = document.getElementById("cfg-model");
    if (!roleProviderModels().some(model => model.id === input.value.trim())) input.value = "";
    document.getElementById("role-model-search").value = "";
    updateModelSuggestions(); roleDraftChanged();
  }
  function updateModelSuggestions() {
    renderRoleModelPicker();
    updateModelContextTip();
    window.BotsTeamChoices?.refreshAll(); composerControls?.refresh();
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

  function openBotSettings(targetTab = "providers", botID = "") {
    if (roleSaving || settingsManager?.busy) return;
    if (document.getElementById("bot-config-modal").classList.contains("active") && !canDiscardRole()) return;
    if (botID && employees.some(employee => employee.id === botID)) editingBotId = botID;
    if (employees.length > 0 && !editingBotId) editingBotId = employees[0].id;
    loadBotConfigIntoForm(editingBotId);
    getSettings().selectTab(targetTab);
    loadProviders();
    showModal("bot-config-modal");
  }

  function loadBotConfigIntoForm(botId) {
    document.getElementById("role-model-search").value = "";
    document.getElementById("role-model-picker").open = false;
    const heading = document.getElementById("role-display-heading");
    const badge = document.getElementById("role-display-badge");
    const delBtn = document.getElementById("btn-delete-bot");
    if (!botId) {
      editingBotId = null;
      const leader = getLeaderEmployee();
      if (heading) heading.textContent = currentLang === "en" ? "Custom Specialist" : "定制工程师";
      if (badge) badge.textContent = currentLang === "en" ? "Unsaved draft" : "未保存的草稿";
      if (delBtn) delBtn.style.display = "none";
      document.getElementById("cfg-name").value = currentLang === "en" ? "Custom Specialist" : "定制工程师";
      document.getElementById("cfg-role").value = "backend";
      document.getElementById("cfg-level").value = "mid";
      document.getElementById("cfg-avatar-input").value = "🤖";
      mountBotAvatar(document.getElementById("avatar-preview"), { role: "backend" }, 52);
      document.getElementById("btn-sync-leader-model").hidden = false;
      renderProviderSelect(leader?.provider_id || configuredProviders[0]?.id || "");
      document.getElementById("cfg-model").value = leader?.model_id || "";
      updateModelContextTip(false, leader?.thinking_level || "off");
      renderRoleServiceTier("auto"); // a new Bot never inherits the Leader's paid preference
      document.getElementById("cfg-auto-compact").checked = true;
      document.getElementById("cfg-compact-threshold").value = 75;
      document.getElementById("cfg-threshold-val").textContent = "75%";
      document.getElementById("cfg-instructions").value = "";
      renderRoleCapabilities(null);
      updateModelSuggestions();
      markRoleLoaded(true);
      const list = document.getElementById("roles-cards-list");
      if (list) Array.from(list.children || []).forEach(el => el.classList.remove("active"));
      return;
    }
    const emp = employees.find(e => e.id === botId);
    if (!emp) return;
    editingBotId = botId;
    if (heading) heading.textContent = emp.name;
    if (badge) badge.textContent = `${roleTitle(emp.role)} · ${levelTitle(emp.task_level || "senior")}`;
    if (delBtn) delBtn.style.display = (emp.role === "leader" || emp.id === "bot_leader") ? "none" : "inline-flex";
    document.getElementById("btn-sync-leader-model").hidden = emp.id === getLeaderEmployee()?.id;
    document.getElementById("cfg-name").value = emp.name;
    setRoleSelect(emp.role);
    document.getElementById("cfg-level").value = emp.task_level || "senior";
    document.getElementById("cfg-avatar-input").value = emp.avatar || "🤖";
    mountBotAvatar(document.getElementById("avatar-preview"), emp, 52);
    renderProviderSelect(emp.provider_id || "");
    document.getElementById("cfg-model").value = emp.model_id || "";
    updateModelContextTip(false, emp.thinking_level || "off");
    renderRoleServiceTier(emp.service_tier||"auto");
    document.getElementById("cfg-auto-compact").checked = emp.auto_compact !== false;
    document.getElementById("cfg-compact-threshold").value = emp.compact_threshold || 75;
    document.getElementById("cfg-threshold-val").textContent = `${emp.compact_threshold || 75}%`;
    document.getElementById("cfg-instructions").value = emp.instructions || "";
    const switcher = document.getElementById("cfg-bot-switcher");
    if (switcher) switcher.value = botId;
    renderRoleCapabilities(emp.tool_capabilities);
    updateModelSuggestions();
    markRoleLoaded();
    const list = document.getElementById("roles-cards-list");
    if (list) {
      Array.from(list.children || []).forEach(el => {
        el.classList.toggle("active", el.dataset?.employeeId === emp.id);
      });
    }
  }
  function duplicateCurrentBot() {
    if (!canDiscardRole()) return;
    const source = editingBotId ? employees.find(e => e.id === editingBotId) : null;
    loadBotConfigIntoForm(null);
    if (source) {
      document.getElementById("cfg-name").value = `${source.name} (${currentLang === "en" ? "Copy" : "副本"})`;
      setRoleSelect(source.role);
      document.getElementById("cfg-level").value = source.task_level || "senior";
      document.getElementById("cfg-avatar-input").value = source.avatar || "🤖";
      mountBotAvatar(document.getElementById("avatar-preview"), source, 52);
      renderProviderSelect(source.provider_id || "");
      document.getElementById("cfg-model").value = source.model_id || "";
      updateModelContextTip(false, source.thinking_level || "off");
      renderRoleServiceTier("auto"); // cloning role/model is not consent to paid Fast
      document.getElementById("cfg-auto-compact").checked = source.auto_compact !== false;
      document.getElementById("cfg-compact-threshold").value = source.compact_threshold || 75;
      document.getElementById("cfg-threshold-val").textContent = `${source.compact_threshold || 75}%`;
      document.getElementById("cfg-instructions").value = source.instructions || "";
      renderRoleCapabilities(source.tool_capabilities);
    }
    const heading = document.getElementById("role-display-heading");
    const badge = document.getElementById("role-display-badge");
    if (heading) heading.textContent = currentLang === "en" ? "New Custom Role" : "定制新角色";
    if (badge) badge.textContent = currentLang === "en" ? "Derived copy" : "衍生副本";
    updateModelSuggestions(); markRoleLoaded(true);
  }
  async function deleteCurrentBot() {
    if (roleSaving || !editingBotId || !canDiscardRole()) return;
    const emp = employees.find(e => e.id === editingBotId);
    if (!emp || emp.role === "leader" || emp.id === "bot_leader") return;
    if (!confirm(currentLang === "en" ? `Delete role "${emp.name}"?` : `确定删除角色「${emp.name}」？`)) return;
    const targetID = editingBotId;
    setRoleBusy(true);
    try {
      const res = await apiFetch(`/api/employees/${encodeURIComponent(targetID)}`, { method: "DELETE" });
      if (!res.ok) {
        const data = await res.json();
        throw new Error(data.error || `HTTP ${res.status}`);
      }
      editingBotId = employees.find(e => e.id !== targetID)?.id || null;
      await loadEmployees();
      loadBotConfigIntoForm(editingBotId);
    } catch (err) {
      alert((currentLang === "en" ? "Delete failed: " : "删除失败：") + err.message);
    } finally { setRoleBusy(false); }
  }

  async function saveBotConfiguration() {
    if (roleSaving) return;
    const targetID = editingBotId;
    const name = document.getElementById("cfg-name").value.trim();
    const role = document.getElementById("cfg-role").value;
    const level = document.getElementById("cfg-level").value || "mid";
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
    if (selectedRoleModel() && !declaredThinkingLevels(selectedRoleModel()).includes(thinking)) {
      feedback.textContent = currentLang === "en" ? "Choose a thinking level supported by this model, or update the model's capabilities first." : "请选择此模型支持的思考等级，或先在服务商中配置模型能力。";
      return;
    }
    setRoleBusy(true);
    feedback.textContent = currentLang === "en" ? "Saving…" : "正在保存…";

    const payload = {
      name: name,
      role: role,
      task_level: level,
      avatar: avatar,
      provider_id: provider,
      model_id: model,
      thinking_level: thinking,
      service_tier: document.getElementById("cfg-service-tier")?.value || "auto",
      instructions: instructions,
      auto_compact: autoCompact,
      compact_threshold: threshold,
      tool_capabilities: selectedRoleCapabilities()
    };

    let saved = false;
    try {
      const res = await apiFetch(targetID ? `/api/employees/${encodeURIComponent(targetID)}` : "/api/employees", {
        method: "POST", body: payload
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      editingBotId = targetID || data.id;
      const savedRole = {...payload, id: editingBotId};
      employees = targetID ? employees.map(emp => emp.id === targetID ? {...emp, ...savedRole} : emp) : [...employees, savedRole];
      await loadEmployees();
      saved = true;
    } catch (error) {
      feedback.textContent = error.message;
    } finally { setRoleBusy(false); }
    if (saved) {
      // Refresh heading/badge/delete action from the saved role (new roles were "Unsaved draft").
      loadBotConfigIntoForm(editingBotId);
      feedback.textContent = currentLang === "en" ? "Saved. Applies to subsequent tasks." : "已保存，用于后续任务。";
      flashSaved(feedback);
    }
  }

  // --- Task Dispatching (Unified Send / Stop Button) ---

  function mainContextUI() {
    if (!mainContext && window.BotsTeamContext) mainContext = new window.BotsTeamContext.Context({
      api: apiFetch, language: () => currentLang, notice: showNotice, onDraft: saveComposerDraft, onBusy: updateSendStopButton,
      state: () => {
        const target = document.getElementById("dispatch-target-select").value || "team";
        const employee = currentView.type === "bot" ? employees.find(member => member.id === currentView.id) : target === "team" ? employees.find(member => member.id === currentProject?.leader_employee_id) || getLeaderEmployee() : employees.find(member => member.id === target);
        return { scope: draftKey(), enabled: !!currentProject, tasks: lastLoadedTasks.filter(taskInCurrentView), employee, model: employee ? modelForEmployee(employee) : null, blocked: dispatchBusy || workspaceAttachBusy };
      }
    });
    return mainContext;
  }

  function updateSendStopButton() {
    mainContextUI()?.refresh();
    const btn = document.getElementById("btn-send-stop");
    const icon = document.getElementById("action-btn-icon");
    const label = document.getElementById("action-btn-label");
    if (!btn || !icon || !label) return;

    const single = isSingleBotChat(), isRunning = activeTaskIDs.size > 0;
    const teamBusy = !single && isRunning, waitingMembers = teamBusy && lastLoadedTasks.some(task => taskInCurrentView(task) && task.phase === "waiting_children" && ["pending","running"].includes(task.status));
    const waitingCleanup = teamBusy && lastLoadedTasks.some(task => taskInCurrentView(task) && cleanupPendingTask(task));
    const hasText = !!document.getElementById("chat-input-text").value.trim(), stopOnly = isRunning && (teamBusy || !hasText);
    btn.disabled = !currentProject || dispatchBusy || workspaceAttachBusy || historyMutationBusy() || mainContext?.isBusy() || (!isRunning && !hasText);
    btn.setAttribute("aria-busy", String(dispatchBusy));
    const stop = document.getElementById("btn-stop-current");
    stop.hidden = !isRunning || stopOnly; stop.disabled = dispatchBusy || workspaceAttachBusy;
    stop.title = currentLang === "en" ? "Stop this chat, including queued follow-ups" : "停止此会话（含排队中的追问）"; stop.setAttribute("aria-label", stop.title);
    document.getElementById("team-control-bar").hidden = single || activeTaskIDs.size === 0;
    document.getElementById("btn-stop-team").disabled = !currentProject || dispatchBusy || activeTaskIDs.size === 0;
    document.getElementById("team-active-count").textContent = activeTaskIDs.size ? `${activeTaskIDs.size} ${currentLang === "en" ? "unfinished tasks" : "项任务未结束"}` : "";
    document.getElementById("dispatcher-hint-text").textContent = waitingCleanup ? (currentLang === "en" ? "Execution interrupted · cleanup unconfirmed; check SSH recovery" : "执行已中断 · 清理待核验；请检查 SSH 恢复") : teamBusy ? (currentLang === "en" ? `${waitingMembers ? "Leader waiting for members" : "Team working"} · square stops this conversation and its Bots` : `${waitingMembers ? "Leader 等待成员中" : "团队执行中"} · 方形按钮停止此对话及子 Bot`) : isRunning ? (currentLang === "en" ? "Enter to queue · square to stop" : "Enter 排队 · 方形按钮停止") : (currentLang === "en" ? "Enter to send · Shift+Enter for newline" : "Enter 发送 · Shift+Enter 换行");
    btn.classList.toggle("btn-stop", stopOnly);
    btn.classList.toggle("btn-send", !stopOnly);
    if (stopOnly) {
      btn.className = "grok-action-btn btn-stop";
      mountIcon(icon, "square", 16);
      label.textContent = teamBusy ? (currentLang === "en" ? "Stop conversation" : "停止整轮") : t("stop");
      btn.title = teamBusy ? (currentLang === "en" ? "Stop this conversation, including all child Bots; keep the draft" : "停止此对话的整轮任务，包括全部子 Bot；保留草稿") : t("stopTip");
    } else {
      btn.className = "grok-action-btn btn-send";
      mountIcon(icon, "arrow-up", 19);
      label.textContent = isRunning ? (currentLang === "en" ? "Queue follow-up" : "排队追问") : t("send");
      btn.title = isRunning ? (currentLang === "en" ? "Send after the current response; does not interrupt it" : "在当前回复后发送，不打断正在进行的任务") : t("sendTip");
    }
  }

  async function handleSendOrStop() {
    if (dispatchBusy) return;
    if (activeTaskIDs.size > 0 && (!isSingleBotChat() || !document.getElementById("chat-input-text").value.trim())) {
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
      const paths = isSingleBotChat() ? [...activeTaskIDs].map(id => `/api/tasks/${encodeURIComponent(id)}/cancel`) : ["/api/team/stop"];
      for (const path of paths) {
        const ref = Object.values(taskCards).find(item => path === `/api/tasks/${encodeURIComponent(item.taskId)}/cancel`);
        const response = await apiFetch(path, { method: "POST", body: path === "/api/team/stop" ? {project_id:projectID,conversation_id:currentConversationId||undefined} : {expected_run_id:ref?.runID || "",reason:"User stopped this direct conversation"} });
        if (!response.ok) { const data = await response.json(); throw new Error(data.error || `HTTP ${response.status}`); }
      }
      if (projectID === currentProject?.id) showNotice(t("stopped"));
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
    if (!desc || !currentProject || dispatchBusy || workspaceAttachBusy || historyMutationBusy()) return;
    const project = currentProject;
    const draftID = draftKey(project.id);
    composerDrafts.set(draftID, draft);
    if (/^\/(?:[a-z-]+(?:\s|$)|$)/i.test(desc)) {
      const success = await mainContextUI()?.submit(desc);
      if (success) {
        if (draftID === draftKey() && input.value === draft) { input.value = ""; window.BotsTeamChatState?.resizeInput(input); }
        if (composerDrafts.get(draftID) === draft) composerDrafts.delete(draftID);
      }
      updateSendStopButton();
      return;
    }
    if (!isSingleBotChat() && activeTaskIDs.size > 0) { showNotice(currentLang === "en" ? "This conversation is still working or waiting for members. Stop it first, or wait; your draft is kept." : "此对话仍在执行或等待成员，请先停止整轮或等待完成；草稿会保留。", true); return; }
    if (mainContext?.isBusy()) return;
    const selected = document.getElementById("dispatch-target-select").value || "team";
    const target = currentView.type === "bot" ? currentView.id : selected;
    // Earlier turns of this conversation reach the Bot as a bounded server-side recap.
    const taskDesc = desc;
    const conversationID = currentView.type === "bot" ? "" : currentConversationId;
    dispatchBusy = true;
    updateSendStopButton();
    const sendReceipt = conversationUI?.sending(document.getElementById("chat-timeline"), currentLang === "en");
    try {
      const response = await apiFetch("/api/tasks", {
        method: "POST", body: {
          project_id: project.id,
          assigned_employee_id: target === "team" ? (project.leader_employee_id || "bot_leader") : target,
          channel: currentView.type === "bot" ? "direct" : "project", conversation_id: conversationID || undefined, title: desc.slice(0, 60), description: taskDesc, mode: target === "team" ? "leader" : "direct"
        }
      });
      if (!response.ok) {
        const error = await response.json();
        throw new Error(error.error || `HTTP ${response.status}`);
      }
      const created = typeof response.json === "function" ? await response.json() : null;
      if (created?.conversation_id && project.id === currentProject?.id) conversationsUI?.load(created.conversation_id === conversationID ? "" : created.conversation_id);
      if (created?.id && created.project_id === currentProject?.id && !lastLoadedTasks.some(task=>task.id===created.id)) { lastLoadedTasks.push(created); filterAndRenderTimeline(); }
      if (project.id === currentProject?.id && draftID === draftKey() && input.value === draft) { input.value = ""; window.BotsTeamChatState?.resizeInput(input); }
      if (composerDrafts.get(draftID) === draft) composerDrafts.delete(draftID);
      if (project.id === currentProject?.id) loadTasks();
      pollStatus();
    } catch (error) {
      if (project.id === currentProject?.id && draftID === draftKey()) {
        showNotice(t("sendError") + error.message, true);
        if (window.BotsTeamWorkspace?.isRemote(project) && /quarantin|remote connection offline|remote cleanup|SSH connection/i.test(error.message)) {
          const recover = document.createElement("button"); recover.type = "button"; recover.className = "text-btn";
          recover.textContent = currentLang === "en" ? "Check SSH & execution recovery…" : "检查 SSH 与执行恢复…";
          recover.addEventListener("click", () => { if (project.id === currentProject?.id) openBotSettings("remote-ssh"); });
          document.getElementById("workspace-notice-text").appendChild(recover);
        }
      }
    }
    finally { sendReceipt?.remove?.(); dispatchBusy = false; updateSendStopButton(); }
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

  async function loadTasks() {
    if (!currentProject) return;
    const projectID = currentProject.id, sequence = ++taskLoadSequence;
    try {
      const res = await apiFetch(`/api/tasks?project_id=${encodeURIComponent(projectID)}`);
      const tasks = await res.json();
      if (sequence !== taskLoadSequence || projectID !== currentProject?.id) return;
      if (!res.ok || !Array.isArray(tasks)) throw new Error("Task snapshot unavailable");
      taskLoadFailureProject = "";
      lastLoadedTasks = tasks;
      conversationsUI?.observe(new Set(tasks.filter(task => task.channel !== "direct").map(task => task.conversation_id)));
      if (currentView.type === "project") syncTargetPickerWithView();
      filterAndRenderTimeline(tasks);
      renderConversationRail();
    } catch {
      if (sequence === taskLoadSequence && projectID === currentProject?.id && taskLoadFailureProject !== projectID) {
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
    questionInbox?.render();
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
    taskRefreshTimer=setTimeout(()=>{taskRefreshTimer=null;if(projectID===currentProject?.id)loadTasks();},25);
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
    const projectID=currentProject?.id;
    const scope=draftKey(),current=()=>projectID===currentProject?.id&&scope===draftKey();
    return {root:window.BotsTeamWorkspace.root(currentProject)||"",files:workbench?.filesLoaded?workbench.files:null,english:currentLang==="en",version:`${projectID}:${fileRenderVersion}`,open:path=>{if(current())workbench?.openArtifact(path);},download:window.BotsTeamWorkspace.isRemote(currentProject)?path=>{if(current())downloadRemote(path);}:null,openUrl:url=>{if(current())workbench?.navigate(url);}};
  }
  function renderSpeechInto(target,blocks) {
    if(window.BotsTeamMessageProjection?.renderSpeech)window.BotsTeamMessageProjection.renderSpeech(target,blocks,markdownOptions());
    else target.textContent=blocks.map(block=>block.text).join("\n\n");
  }
  function renderMessageBody(ref, text) {
    if(!ref.speech||ref.control?.blocked_by){renderMarkdownInto(ref,"renderedMessage",ref.sumTextNode,text);return;}
    let blocks=ref.speech;
    if(ref.status==="cancelled")blocks=[{id:`${ref.taskId}:unverified`,start:0,text:t("stoppedUnverified")},...blocks.map(block=>({...block,text:block.text.replace(/^\[WIP[^\n]*\]\s*\n?/,"")}))];
    renderSpeechInto(ref.sumTextNode,blocks);
  }
  function renderMarkdownInto(ref, stampKey, target, text) {
    const stamp=`${currentLang}:${currentProject?.id}:${fileRenderVersion}:${text}`;
    if(ref[stampKey]===stamp&&!target._speechActive)return;ref[stampKey]=stamp;
    target._speechActive=false;
    if (typeof window !== "undefined" && window.BotsTeamMessages) {
      window.BotsTeamMessages.render(target, text, markdownOptions());
    } else target.textContent = text;
  }

  function createUserMessage(task) {
    const message = document.createElement("div"), author = document.createElement("span"), body = document.createElement("div");
    message.className = "chat-user-message"; message.dataset.taskId = task.id;
    author.className = "chat-user-author"; author.textContent = t("you");
    body.className = "chat-user-bubble";
    const raw = task.description || task.title;
    body.textContent = raw.includes("\n\nUser continued:\n") ? raw.split("\n\nUser continued:\n").slice(1).join("\n\nUser continued:\n") : raw;
    message.append(author, body); window.BotsTeamMotion?.enter(message, "user"); return message;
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
    for (let parent=ref.card.parentElement;parent;parent=parent.parentElement) if(parent.classList?.contains("team-call-group"))parent.open=true;
    if (ref.details.hidden) ref.detailsHeader.click ? ref.detailsHeader.click() : (ref.details.hidden=false, renderActivity(ref));
    ref.card.scrollIntoView?.({block:"center",behavior:"smooth"}); ref.card.focus?.();
    ref.card.classList.add("is-located"); clearTimeout(ref.locateTimer); ref.locateTimer=setTimeout(()=>ref.card.classList.remove("is-located"),1400);
  }

  function updateTaskActions(ref) {
    if (!ref.actions) return;
    const live = ["running","pending"].includes(ref.status), stopped = (ref.control?.user_interrupted || ref.status === "interrupted") && !live;
    ref.interruptBtn.hidden = !ref.latest || !live;
    ref.interruptBtn.disabled = interruptingTasks.has(ref.taskId) || !!ref.control?.user_interrupted;
    const stopLabel = ref.interruptBtn.disabled ? t("interrupting") : t("interruptTask");
    if (ref.interruptLabel) ref.interruptLabel.textContent = stopLabel;
    ref.interruptBtn.title = stopLabel;
    ref.interruptBtn.setAttribute("aria-label", stopLabel);
    ref.interruptBtn.setAttribute("aria-busy", String(interruptingTasks.has(ref.taskId)));
    ref.continueBtn.hidden = ref.adjustBtn.hidden = !ref.latest || !stopped || !!ref.control?.replacement_task_id;
    ref.continueBtn.textContent=t("continueNew"); ref.adjustBtn.textContent=t("adjustRetry");
    ref.recoveryActions.hidden = ref.continueBtn.hidden && ref.adjustBtn.hidden;
    ref.phaseLabel.textContent = cleanupPendingTask(ref.currentTask) ? t(`phase_${ref.phase}`) : ref.control?.dispatch_paused ? t("dispatchPaused") : ref.control?.blocked_by ? t("blockedUpstream") : live && ref.phase ? t(`phase_${ref.phase}`) : "";
    ref.detailsHeader.textContent = t(ref.details.hidden ? "expandDetails" : "collapseDetails");
  }

  async function interruptTask(ref) {
    if (!ref || interruptingTasks.has(ref.taskId)) return;
    const projectID=currentProject?.id; interruptingTasks.add(ref.taskId); updateTaskActions(ref);
    try {
      const response=await apiFetch(`/api/tasks/${encodeURIComponent(ref.taskId)}/cancel`,{method:"POST",body:{expected_run_id:ref.runID||"",reason:"User interrupted this task; no automatic redispatch"}}), task=await response.json();
      if (!response.ok) throw new Error(task.error||`HTTP ${response.status}`);
      if (projectID===currentProject?.id) { const index=lastLoadedTasks.findIndex(item=>item.id===task.id); if(index>=0)lastLoadedTasks[index]=task; filterAndRenderTimeline(); }
    } catch(error) { showNotice(error.message,true); }
    finally { interruptingTasks.delete(ref.taskId); updateTaskActions(ref); if(projectID===currentProject?.id)loadTasks(); }
  }

  async function interruptBot(rootID, employeeID) {
    const projectID=currentProject?.id, key=`${rootID}\0${employeeID}`;
    if(!projectID||interruptingBots.has(key))return;
    const refs=Object.values(taskCards).filter(ref=>ref.latest && ref.currentTask?.project_id===projectID && ref.currentTask?.parent_id===rootID && ref.empId===employeeID && ["running","pending"].includes(ref.status));
    const targets=refs.map(ref=>({id:ref.taskId,runID:ref.runID||ref.currentTask?.run_id||""}));
    if(!targets.length)return;
    interruptingBots.add(key);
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
      if(projectID===currentProject?.id)loadTasks();
    }
  }

  function openRetry(ref) {
    retryTask={id:ref.taskId,projectID:currentProject.id,revision:ref.control?.revision||0};
    const select=document.getElementById("retry-task-bot");select.replaceChildren();
    for(const employee of employees){const option=document.createElement("option");option.value=employee.id;option.textContent=employeeDisplayName(employee);select.appendChild(option);}
    select.value=ref.empId;document.getElementById("retry-task-instructions").value="";document.getElementById("retry-task-error").textContent="";showModal("retry-task-modal");
  }
  async function continueTask(ref, adjusted=false) {
    if(retryBusy)return;
    const source=adjusted?retryTask:{id:ref.taskId,projectID:currentProject.id,revision:ref.control?.revision||0};if(!source||source.projectID!==currentProject?.id)return;
    retryBusy=true;document.getElementById("btn-confirm-retry").disabled=true;
    try {
      const body={revision:source.revision,assigned_employee_id:adjusted?document.getElementById("retry-task-bot").value:ref.empId,instructions:adjusted?document.getElementById("retry-task-instructions").value:""};
      const response=await apiFetch(`/api/tasks/${encodeURIComponent(source.id)}/retry`,{method:"POST",body}),data=await response.json();if(!response.ok)throw new Error(data.error||`HTTP ${response.status}`);
      retryBusy=false;if(adjusted)hideModal("retry-task-modal");await loadTasks();
    }catch(error){if(adjusted)document.getElementById("retry-task-error").textContent=error.message;else showNotice(error.message,true);}
    finally{retryBusy=false;document.getElementById("btn-confirm-retry").disabled=false;}
  }

  function applyTaskState(ref, status, summary) {
    ref.status = status;
    const cleanup = cleanupPendingTask(ref.currentTask), running = status === "running" && !cleanup;
    ref.card.classList.toggle("is-running", running);
    ref.typingCursor.style.display = "none";
    const terminal = ["completed", "failed", "cancelled", "interrupted"].includes(status);
    if (terminal) ref.sumContent.dataset.final = "true";
    else delete ref.sumContent.dataset.final;
    const badgeStatus = cleanup ? "interrupted" : status;
    if (ref.badge.dataset.status !== badgeStatus) renderBadgeContent(ref.badge, badgeStatus);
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
    updateSendStopButton();
    updateTaskActions(ref);
  }

  // Live pipeline from the persisted plan; statuses come from the current task list.
  function teamPipeline() {
    if (!pipelineUI && typeof window !== "undefined" && window.BotsTeamPipeline) pipelineUI = new window.BotsTeamPipeline.UI({
      employee: id => employees.find(member => member.id === id), name: employeeDisplayName,
      avatar: (container, emp, size) => mountBotAvatar(container, emp, size), focus: focusTask
    });
    return pipelineUI;
  }

  // Codex-style member rail: sub-Bots of the current team turn, beside the chat and
  // independent of the workbench. Only the project group chat has team members.
  function plansFor(rootID) {
    const plans = messageProjection ? [...messageProjection.state(rootID).plans.values()].map(entry => entry.plan) : (taskStreams[rootID]?.plans || []).map(entry => entry.plan);
    return plans.filter(Boolean);
  }
  function updateTeamRail(tasks) {
    if (typeof window === "undefined" || !window.BotsTeamRail || !window.BotsTeamPipeline) return;
    if (!teamRail) {
      let collapsed = true;
      try { collapsed = localStorage.getItem("botsteam_rail_collapsed") !== "0"; } catch { /* default compact */ }
      teamRail = new window.BotsTeamRail.Rail({ root: document.getElementById("team-rail"), collapsed,
        employee: id => employees.find(member => member.id === id), name: employeeDisplayName,
        avatar: (container, emp, size) => mountBotAvatar(container, emp, size), focus: focusTask,
        activity: taskID => { const ref = taskCards[taskID]; return ref?.presence && !ref.presence.hidden ? ref.presenceLabel?.textContent || "" : ""; },
        interrupt: interruptBot,
        interrupting: (rootID,employeeID) => interruptingBots.has(`${rootID}\0${employeeID}`),
        onCollapse: value => { try { localStorage.setItem("botsteam_rail_collapsed", value ? "1" : "0"); } catch { /* preference only */ } } });
    }
    teamRail.update(tasks, plansFor, currentLang === "en", currentView.type === "project" && !!currentProject && !isSingleBotChat());
    workspaceLayout?.apply();
  }

  function renderTimeline(tasks) {
    const timeline=document.getElementById("chat-timeline"),hero=timeline.firstElementChild;
    const atBottom=timeline.scrollHeight-timeline.scrollTop-timeline.clientHeight<80, oldTop=timeline.scrollTop;
    const single = isSingleBotChat();
    timeline.dataset.view = single ? "bot" : currentView.type;
    const tasksByID=new Map(tasks.map(task=>[task.id,task]));
    const entries=messageProjection ? messageProjection.project(tasks) : tasks.filter(task=>task.title!=="[Pivot] User requested task stop.").flatMap(task=>[...(!task.parent_id?[{id:`user:${task.id}`,kind:"user",task}]:[]),...(taskStreams[task.id]?.plans||[]).map((event,index)=>({id:`plan:${task.id}:${index}`,kind:"plan",plan:event.plan,task})),{id:`reply:${task.id}:legacy`,kind:"reply",task,status:task.status,text:task.result_summary||taskStreams[task.id]?.text||"",latest:true}]);
    const nodes=entries.map(entry=>{
      const task=entry.task;let node=messageNodes.get(entry.id);
      if(entry.kind==="user") { if(!node)node=createUserMessage(task);node.firstElementChild.textContent=t("you"); }
      else if(entry.kind==="plan") { const pipeline=teamPipeline();if(!node)node=pipeline?pipeline.create():document.createElement("section");pipeline?.update(node,entry.plan,tasksByID,currentLang==="en"); }
      else {
        let ref=messageRefs.get(entry.id);
        if(!ref){node=createChatCard(task,entry.id);ref=taskCards[task.id];messageRefs.set(entry.id,ref);}else node=ref.card;
        ref.latest=entry.latest;ref.control=task.control;ref.phase=task.phase;ref.runID=entry.runID||task.run_id||"";
        ref.currentTask = task;
        if (ref.delivery && !entry.latest) ref.delivery.hidden = true;
        if(entry.latest)taskCards[task.id]=ref;
        const member=employees.find(e=>e.id===task.assigned_employee_id);
        if(member&&ref.namedAs!==`${member.id}:${member.name}:${member.role}`){ref.namedAs=`${member.id}:${member.name}:${member.role}`;ref.nameNode.textContent=employeeDisplayName(member);mountBotAvatar(ref.avatarNode,member,24);}
        node.dataset.messageId=entry.id;node.dataset.taskId=task.id;node.dataset.side=single||task.mode==="leader"||employees.find(e=>e.id===task.assigned_employee_id)?.role==="leader"?"left":"right";
        const speechOnly = !single && currentView.type === "project";
        const plans = Array.isArray(entry.plans) ? entry.plans : [];
        // In the team view the pipeline sits inside the Leader's words, at the
        // point where it delegated: opening text, pipeline, then what followed.
        const words=entry.speech||[{id:entry.id,start:0,text:entry.text,time:entry.time}],range=window.BotsTeamMessageProjection?.speechRange;
        const split=speechOnly&&plans.length&&Number.isInteger(entry.planAt)&&range?{headSpeech:range(words,0,entry.planAt),tailSpeech:range(words,entry.planAt)}:null;
        if(split){split.head=split.headSpeech.map(block=>block.text).join("");split.tail=split.tailSpeech.map(block=>block.text).join("");}
        ref.speech=split?split.headSpeech:words;
        ref.lastSummary=entry.text;
        applyTaskState(ref,entry.status,entry.text);
        if(!entry.text)renderMessageBody(ref,stoppedText(ref,entry.text));
        if(ref.serviceTierStatus){const label=window.BotsTeamServiceTier?.runLabel(taskStreams[task.id]?.tiers?.[ref.runID],currentLang==="en")||"";ref.serviceTierStatus.textContent=label;ref.serviceTierStatus.hidden=!label;ref.serviceTierStatus.title=`Run ${ref.runID}`;}
        if(!entry.text&&["pending","running"].includes(entry.status))renderMessageBody(ref, "");
        // Member replies carry their pipeline stage so processing order reads at a glance.
        const stage = speechOnly && task.parent_id && window.BotsTeamPipeline?.stageLabel ? plansFor(task.parent_id).map(plan => window.BotsTeamPipeline.stageLabel(plan, task.id, currentLang === "en")).find(Boolean) || "" : "";
        if (stage || ref.stepTag) {
          if (!ref.stepTag) { ref.stepTag = document.createElement("span"); ref.stepTag.className = "chat-step-tag"; ref.authorInfo.insertBefore(ref.stepTag, ref.authorInfo.children[1] || null); }
          ref.stepTag.textContent = stage; ref.stepTag.hidden = !stage;
        }
        conversationUI?.update(ref,entry,currentLang==="en",speechOnly);
        ref.card.classList.toggle("speech-only",speechOnly);
        // No process, metadata or duplicate stop controls below a team reply.
        ref.actions.hidden = speechOnly;
        ref.details.hidden = speechOnly;
        // A working Leader may call tools before saying anything; keep its
        // presence visible (avatar + state) instead of hiding the whole card.
        // The Leader is the user's conversation partner: its reasoning for each Run
        // sits above that Run's words as one collapsed line (open for the full text).
        const leaderThought = speechOnly && task.mode === "leader" && !task.parent_id && entry.thinking ? entry.thinking : "";
        if (leaderThought && window.BotsTeamActivity?.renderThinking) {
          if (!ref.thinkingRow) { ref.thinkingRow = document.createElement("div"); ref.thinkingRow.className = "activity-row activity-thinking chat-thinking"; ref.card.insertBefore(ref.thinkingRow, ref.card.children[1] || null); }
          const streaming = !!entry.activity && entry.lastStream === "thinking";
          const version = `${entry.thinkingVersion}:${streaming}:${currentLang}`;
          if (ref.thinkingRow._version !== version) { window.BotsTeamActivity.renderThinking(ref.thinkingRow, {text: leaderThought}, {english: currentLang === "en", streaming}); ref.thinkingRow._version = version; }
        }
        if (ref.thinkingRow) ref.thinkingRow.hidden = !leaderThought;
        // The Leader's plan is part of the message that created it: its pipeline
        // sits right under that Run's words, not pinned to the top of the turn.
        if (plans.length || ref.planSlot) {
          if (!ref.planSlot) { ref.planSlot = document.createElement("div"); ref.planSlot.className = "chat-card-pipelines"; }
          if (ref.planSlot.parentElement !== ref.card) { const at = Array.from(ref.card.children).indexOf(ref.sumContent?.parentElement); ref.card.insertBefore(ref.planSlot, ref.card.children[at >= 0 ? at + 1 : 1] || null); }
          const pipeline = teamPipeline(), boards = plans.map(plan => {
            let board = messageNodes.get(plan.id);
            if (!board) { board = pipeline ? pipeline.create() : document.createElement("section"); messageNodes.set(plan.id, board); }
            pipeline?.update(board, plan.plan, tasksByID, currentLang === "en");
            return board;
          });
          if (boards.length !== ref.planSlot.children.length || boards.some((board, index) => ref.planSlot.children[index] !== board)) ref.planSlot.replaceChildren(...boards);
          ref.planSlot.hidden = !boards.length;
        }
        if (split?.tail || ref.planTail) {
          if (!ref.planTail) { ref.planTail = document.createElement("div"); ref.planTail.className = "chat-summary-box chat-plan-tail"; const body = document.createElement("div"); body.className = "message-markdown"; ref.planTail.appendChild(body); ref.planTailBody = body; }
          const slotAt = Array.from(ref.card.children).indexOf(ref.planSlot); if (slotAt >= 0 && ref.card.children[slotAt + 1] !== ref.planTail) ref.card.insertBefore(ref.planTail, ref.card.children[slotAt + 1] || null);
          renderSpeechInto(ref.planTailBody,split?.tailSpeech||[]);
          ref.planTail.hidden = !split?.tail;
          if (split?.tail) ref.typingCursor.style.display = "none";
        }
        // Long member replies stay in the conversation but read as a preview;
        // the Leader's words and Bot chats are never clamped.
        setReplyClamp(ref, speechOnly && !!task.parent_id);
        const statusOnly = speechOnly && !entry.text && !!entry.activity;
        ref.card.classList.toggle("status-only", statusOnly);
        ref.card.classList.toggle("thought-only", speechOnly && !entry.text && !entry.activity && !!leaderThought);
        ref.card.classList.toggle("plan-only", speechOnly && !entry.text && !!plans.length);
        ref.card.classList.toggle("plan-first", !!split && !split.head);
        ref.card.hidden = speechOnly && !entry.text && !entry.activity && !leaderThought && !plans.length;
        if(!speechOnly){
          if(ref.details.dataset.userToggled!=="true")ref.details.hidden=false;
          ref.detailsHeader.setAttribute("aria-expanded",String(!ref.details.hidden));
          ref.detailsHeader.textContent=t(ref.details.hidden ? "expandDetails" : "collapseDetails");
          if(!ref.details.hidden)renderActivity(ref);
        }
      }
      messageNodes.set(entry.id,node);return node;
    });
    const grouped = !single && currentView.type === "project" && conversationUI && timeline.insertBefore;
    const layout = grouped ? conversationUI.layout(entries,nodes,tasks,currentProject?.id||"",currentLang==="en") : turnUsageUI && messageProjection ? turnUsageUI.layout(messageProjection.group(entries,tasks),entries,nodes) : nodes;
    const desired=[hero,...layout].filter(Boolean);
    if(timeline.insertBefore){for(let i=0;i<desired.length;i++){if(timeline.children[i]!==desired[i])timeline.insertBefore(desired[i],timeline.children[i]||null);}const keep=new Set(desired);for(const child of Array.from(timeline.children))if(!keep.has(child))child.remove();}
    else timeline.replaceChildren(...desired);
    const newIDs=new Set(entries.map(entry=>entry.id)),hasNew=[...newIDs].some(id=>!lastTimelineIDs.has(id));lastTimelineIDs=newIDs;
    if(hero)hero.style.display=tasks.length?"none":"";
    if(atBottom)timeline.scrollTop=timeline.scrollHeight;else timeline.scrollTop=oldTop;
    if(hasNew&&!atBottom)document.getElementById("btn-new-messages").hidden=false;
    if(atBottom)document.getElementById("btn-new-messages").hidden=true;
    updateTeamRail(tasks);
    updateSendStopButton();
    workbench?.syncBrowserContext?.();
    if(workbench?.inspectedTaskID)workbench.refreshMember?.(workbench.inspectedTaskID);
  }

  // Clamp only real overflow: natural height above CLAMP+SLACK, so a reply is
  // never hidden for a line or two. ResizeObserver follows streaming and width.
  const REPLY_CLAMP_PX = 360, REPLY_CLAMP_SLACK = 96;
  function setReplyClamp(ref, on) {
    if (!on && !ref.clamp) return;
    if (!ref.clamp) {
      const toggle = document.createElement("button"), box = ref.sumContent.parentElement;
      toggle.type = "button"; toggle.className = "reply-clamp-toggle"; toggle.hidden = true;
      toggle.setAttribute("aria-controls", ref.sumContent.id || "");
      toggle.addEventListener("click", () => { ref.clamp.expanded = !ref.clamp.expanded; syncReplyClamp(ref, true); });
      const at = box ? Array.from(box.children).indexOf(ref.sumContent) : -1;
      box?.insertBefore(toggle, at >= 0 ? box.children[at + 1] || null : null);
      ref.clamp = {on: false, expanded: false, overflow: false, toggle};
      if (typeof ResizeObserver !== "undefined") { ref.clamp.observer = new ResizeObserver(() => measureReplyClamp(ref)); ref.clamp.observer.observe(ref.sumTextNode); }
    }
    if (ref.clamp.on !== on) { ref.clamp.on = on; measureReplyClamp(ref); } else syncReplyClamp(ref);
  }
  function measureReplyClamp(ref) {
    const clamp = ref.clamp; if (!clamp) return;
    clamp.overflow = clamp.on && (ref.sumTextNode.offsetHeight || 0) > REPLY_CLAMP_PX + REPLY_CLAMP_SLACK;
    syncReplyClamp(ref);
  }
  function syncReplyClamp(ref, user = false) {
    const clamp = ref.clamp, clamped = clamp.overflow && !clamp.expanded;
    ref.card.classList.toggle("reply-clamped", clamped);
    ref.card.classList.toggle("reply-expanded", clamp.overflow && clamp.expanded);
    clamp.toggle.hidden = !clamp.overflow;
    const label = t(clamp.expanded ? "replyCollapse" : "replyExpand");
    if (clamp.toggle.textContent !== label) clamp.toggle.textContent = label;
    clamp.toggle.setAttribute("aria-expanded", String(!!clamp.expanded));
    // Collapsing a long reply must not strand the reader far below its card.
    if (user && !clamp.expanded) {
      const card = ref.card.getBoundingClientRect?.(), view = document.getElementById("chat-timeline")?.getBoundingClientRect?.();
      if (card && view && card.top < view.top) ref.card.scrollIntoView?.({block: "start"});
    }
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
      label.textContent = status === "cancelled" ? t("stopped") : (t(`status_${status}`) || status);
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

  function createChatCard(task, messageID = task.id) {
    const card = document.createElement("div");
    const emp = employees.find(e => e.id === task.assigned_employee_id);
    const role = emp ? emp.role : "backend";
    const isRunning = task.status === "running";
    card.className = `chat-card ${role}` + (isRunning ? " is-running" : "");
    card.id = `chat-card-${encodeURIComponent(messageID)}`;
    window.BotsTeamMotion?.enter(card);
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
    if (task.parent_id) {
      author.style.cursor = "pointer";
      author.title = t("inspectDetailsHint");
      author.addEventListener("click", () => focusTask(task.id));
    }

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
    const serviceTierStatus=document.createElement("p");serviceTierStatus.className="service-tier-run-status";serviceTierStatus.hidden=true;summaryBox.appendChild(serviceTierStatus);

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
    compactBtn.title = "Pi native context compaction";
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
    const isSubtask = !!task.parent_id;
    details.hidden = !isSubtask;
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
    details.append(detailsMeta,contextBox,recoveryActions,delivery,detailsBody);
    summaryHeader.addEventListener("click",()=>{
      details.dataset.userToggled="true";
      details.hidden=!details.hidden;summaryHeader.setAttribute("aria-expanded",String(!details.hidden));
      summaryHeader.textContent=t(details.hidden?"expandDetails":"collapseDetails");
      const ref=messageRefs.get(messageID)||taskCards[task.id];if(!details.hidden&&ref)renderActivity(ref);
    });
    interruptBtn.addEventListener("click",()=>interruptTask(taskCards[task.id]));continueBtn.addEventListener("click",()=>continueTask(taskCards[task.id]));adjustBtn.addEventListener("click",()=>openRetry(taskCards[task.id]));
    card.append(header,summaryBox,actions,details);

    taskCards[task.id] = {
      card: card,
      actions,recoveryActions,phaseLabel,lastActivityLabel,interruptBtn,interruptLabel,continueBtn,adjustBtn,copyBtn,latest:true,runID:task.run_id,control:task.control,phase:task.phase,
      details,delivery,currentTask:task,detailsHeader:summaryHeader,authorInfo,nameNode:name,avatarNode:avatar,namedAs:emp?emp.id:"",
      serviceTierStatus,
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

    if (task.parent_id) apiFetch(`/api/tasks/${encodeURIComponent(task.id)}/stats`)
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
    let replay = true;
    streamState = "connecting"; renderConnectionStatus();
    const afterID = Object.values(taskStreams).reduce((last, stream) => Math.max(last, stream.lastID || 0), 0);
    const source = new EventSource(`/api/events?project_id=${encodeURIComponent(projectID)}&after_id=${afterID}`);
    eventSource = source;
    const current = () => projectID === currentProject?.id && source === eventSource;
    source.onerror = () => { if (current()) { replay = true; streamState = "reconnecting"; renderConnectionStatus(); } };
    source.addEventListener?.("stream_ready", () => {
      if (!current()) return;
      replay = false; streamState = "connected"; statusReachable = true; renderConnectionStatus();
      loadTasks(); pollPermissions();
      questionInbox?.refresh();
    });
    source.onmessage = e => {
      if (!current()) return;
      try { handleStreamEvent(JSON.parse(e.data), replay); } catch { /* ignore malformed historical events */ }
    };
  }

  function handleStreamEvent(ev, replay = false) {
    const stream = taskStreams[ev.task_id] || (taskStreams[ev.task_id] = { text: "", lastID: 0 });
    if (ev.id && ev.id <= stream.lastID) return;
    stream.lastID = ev.id || stream.lastID;
    messageProjection?.ingest(ev);
    activityProjection?.ingest(ev);
    if(ev.type.startsWith("service_tier_"))stream.tiers=window.BotsTeamServiceTier?.ingest(stream.tiers,ev);
    if(ev.type.startsWith("permission_"))pollPermissions();
    questionInbox?.event(ev,replay);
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
    if(taskRefs && ev.run_id)taskRefs.runID=ev.run_id;
    if(ev.type==="task_phase"&&taskRefs){try{taskRefs.phase=JSON.parse(ev.payload).phase;updateTaskActions(taskRefs);}catch{}}
    const record=lastLoadedTasks.find(task=>task.id===ev.task_id);
    if(record && ev.type==="task_phase"){try{record.phase=JSON.parse(ev.payload).phase;}catch{}}
    if (record && ev.type === "remote_execution" && (!record.run_id || !ev.run_id || record.run_id === ev.run_id)) {
      try { if (JSON.parse(ev.payload).state === "unknown") { record.phase="cleanup_unknown"; if(taskRefs) {taskRefs.phase=record.phase;taskRefs.currentTask=record;applyTaskState(taskRefs,record.status,"");} } } catch {}
    }
    if(record && ["task_completed","task_failed","task_cancelled","task_interrupted"].includes(ev.type) && !["completed","failed","cancelled","interrupted"].includes(record.status)){
      record.status=ev.type.slice(5);try{record.result_summary=JSON.parse(ev.payload).summary||"";}catch{}
    }
    if(taskRefs&&["task_completed","task_failed","task_cancelled","task_interrupted"].includes(ev.type)){
      let summary="";try{const data=JSON.parse(ev.payload);summary=typeof data.reply==="string"?data.reply:data.summary||"";}catch{}
      applyTaskState(taskRefs,ev.type.slice(5),summary);
    }

    if (ev.type === "context_usage") {
      try {
        const stats = JSON.parse(ev.payload);
        updateContextUI(ev.task_id, stats);
      } catch (e) {}
    } else if (ev.type === "context_compacted") {
      try {
        const data = JSON.parse(ev.payload);
        mainContextUI()?.compacted(ev.task_id, data);
        if (taskRefs && taskRefs.ctxFeed) {
          taskRefs.ctxFeed.textContent = `[${t("compacted")}: ${formatTokens(data.tokensBefore)} → ~${formatTokens(data.estimatedTokensAfter)}]`;
        }
      } catch (e) {}
    }

    const employee = employees.find(member => member.id === taskRefs?.empId);
    workbench?.event(ev, employee ? employeeDisplayName(employee) : "", replay);
    const terminal=["task_completed","task_failed","task_cancelled","task_interrupted"].includes(ev.type);
    if(!record || ev.type.startsWith("question_") || ["team_plan","task_created","run_starting","task_phase","task_interrupt_requested","dispatch_paused","task_retry_requested","remote_execution","remote_cleanup_confirmed","remote_cleanup_external"].includes(ev.type) || terminal)scheduleTaskRefresh();
    let mutatesFiles=false;
    if(ev.type==="tool_execution_end"){try{mutatesFiles=["write","edit","bash"].includes(JSON.parse(ev.payload).toolName);}catch{}}
    if(terminal||mutatesFiles)scheduleWorkspaceRefresh();
    if(["run_starting","run_ready","text_delta","assistant_message_start","assistant_message_end","team_plan","todo_update","tool_execution_start","tool_execution_end","task_phase","loop_round","remote_execution","remote_cleanup_confirmed","remote_cleanup_external"].includes(ev.type)||ev.type.startsWith("permission_")||ev.type.startsWith("question_")||ev.type.startsWith("service_tier_")||terminal)scheduleTimelineRender();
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
        if (empty) empty.textContent = currentLang === "en" ? "SSH not connected. Reconnect from the workspace menu → SSH connection & approvals…" : "SSH 未连接。请在工作区菜单「SSH 连接与授权…」中重新连接。";
        return;
      }
      if (!res.ok) throw new Error(files.error || `HTTP ${res.status}`);
      renderFileList(Array.isArray(files) ? files : []);
    } catch (error) {
      if (sequence === fileListSequence && projectID === currentProject?.id) showNotice(t("filesLoadError") + error.message, true);
    }
  }

  function renderFileList(files) {
    fileRenderVersion++;
    const list = document.getElementById("file-list"), remote = !!window.BotsTeamWorkspace?.isRemote(currentProject);
    const projectDownload = document.getElementById("btn-download-project");
    if (projectDownload) projectDownload.hidden = !remote;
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

  function updateEditorState() {
    const dirty = !!currentFile && document.getElementById("code-content").value !== currentFileContent;
    document.getElementById("editor-save-status").textContent = dirty ? t("unsaved") : "";
    const save = document.getElementById("btn-save-file");
    save.disabled = !currentFile || currentFileMissing || fileSaveBusy;
    save.setAttribute("aria-busy", String(fileSaveBusy));
  }


  function setEditorMode(mode) {
    currentEditorMode = mode === "diff" || currentFileMissing ? "diff" : "source";
    const diff = currentEditorMode === "diff";
    const btnSource = document.getElementById("btn-editor-mode-source");
    const btnDiff = document.getElementById("btn-editor-mode-diff");
    btnDiff?.classList.toggle("active", diff);
    btnSource?.classList.toggle("active", !diff);
    if (btnSource) btnSource.disabled = currentFileMissing;
    document.getElementById("code-content").style.display = diff ? "none" : "block";
    document.getElementById("diff-viewer").style.display = diff ? "flex" : "none";
    document.getElementById("btn-save-file").style.display = diff ? "none" : "";
    if (diff) loadDiff(currentFile);
    else { diffSequence++; updateEditorState(); }
  }

  function diffNotice(viewer, text, error = false) {
    const notice = document.createElement("div");
    notice.className = "diff-empty-notice" + (error ? " is-error" : "");
    notice.textContent = text; // server/model-influenced text is never parsed as HTML
    viewer.replaceChildren(notice);
  }

  async function loadDiff(filePath) {
    const viewer = document.getElementById("diff-viewer");
    if (!viewer || !currentProject || !filePath) return;
    const projectID = currentProject.id, sequence = ++diffSequence, english = currentLang === "en";
    const stale = () => sequence !== diffSequence || projectID !== currentProject?.id || filePath !== currentFile || currentEditorMode !== "diff";
    diffNotice(viewer, english ? "Loading diff…" : "正在读取改动对比…");
    try {
      const res = await apiFetch(`/api/diff?project_id=${encodeURIComponent(projectID)}&path=${encodeURIComponent(filePath)}`);
      const data = await res.json();
      if (stale()) return;
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      renderDiffViewer(viewer, data, english);
    } catch (err) {
      if (!stale()) diffNotice(viewer, err.message || String(err), true);
    }
  }

  function renderDiffViewer(viewer, data, english) {
    const el = (tag, cls, text) => { const node = document.createElement(tag); node.className = cls; if (text !== undefined) node.textContent = text; return node; };
    const status = ["modified", "added", "deleted", "unchanged"].includes(data.status) ? data.status : "modified";
    const labels = { modified: ["已修改", "Modified"], added: ["新增", "Added"], deleted: ["已删除", "Deleted"], unchanged: ["无改动", "Unchanged"] };
    const metaBar = el("div", "diff-meta-bar"), metaLeft = el("div", "diff-meta-left");
    const counts = el("span", "diff-counts");
    counts.append(el("span", "diff-add-count", `+${Number(data.additions) || 0}`), el("span", "diff-del-count", `-${Number(data.deletions) || 0}`));
    const baseline = el("span", "diff-baseline", data.baseline === "git_head" ? (english ? "vs Git HEAD" : "对比 Git HEAD") : (english ? "No Git baseline" : "无 Git 基线"));
    metaLeft.append(el("span", `diff-status-pill ${status}`, labels[status][english ? 1 : 0]), counts, baseline);
    const copyBtn = el("button", "diff-copy-btn", english ? "Copy diff" : "复制 Diff");
    copyBtn.type = "button";
    copyBtn.disabled = !data.diff;
    copyBtn.addEventListener("click", () => {
      navigator.clipboard?.writeText(data.diff).then(() => {
        copyBtn.textContent = english ? "Copied" : "已复制";
        setTimeout(() => { copyBtn.textContent = english ? "Copy diff" : "复制 Diff"; }, 1800);
      }).catch(() => {});
    });
    metaBar.append(metaLeft, copyBtn);
    const content = el("div", "diff-content");
    viewer.replaceChildren(metaBar, content);
    const note = text => content.appendChild(el("div", "diff-empty-notice", text));
    if (data.truncated) return note(english ? "File or change is too large to display line by line (512 KiB / 2000 edits)." : "文件或改动过大，无法逐行展示（上限 512 KiB / 2000 处编辑）。");
    if (data.binary) return note(english ? "Binary file changed; no line diff." : "二进制文件有变化，无法逐行对比。");
    if (status === "unchanged" || !data.diff) return note(english ? "Matches Git HEAD · no uncommitted changes." : "与 Git HEAD 一致 · 没有未提交改动。");
    let hunk = null;
    for (const line of String(data.diff).split("\n")) {
      if (line.startsWith("@@")) {
        hunk = el("div", "diff-hunk");
        hunk.appendChild(el("div", "diff-hunk-header", line));
        content.appendChild(hunk);
        continue;
      }
      if (!hunk || !line) continue;
      const kind = line[0] === "+" ? "add" : line[0] === "-" ? "del" : "context";
      const row = el("div", `diff-line ${kind}`);
      row.append(el("span", "diff-line-gutter", kind === "add" ? "+" : kind === "del" ? "−" : " "), el("span", "diff-line-text", line.slice(1)));
      hunk.appendChild(row);
    }
  }

  async function openFile(filePath, mode = "source") {
    workbench?.open?.();
    workbench?.select("files");
    if (!currentProject || !filePath) return;
    if (filePath === currentFile) {
      if (mode && mode !== currentEditorMode) setEditorMode(mode);
      return;
    }
    if (currentFile && !currentFileMissing && document.getElementById("code-content").value !== currentFileContent &&
        !confirm(currentLang === "en" ? "Discard unsaved edits and open another file?" : "丢弃未保存的修改并打开其他文件？")) return;
    const reqProject = currentProject.id, reqSeq = ++fileOpenSequence;
    try {
      const res = await apiFetch(`/api/file?project_id=${encodeURIComponent(reqProject)}&path=${encodeURIComponent(filePath)}`);
      const data = await res.json();
      if (reqSeq !== fileOpenSequence || reqProject !== currentProject?.id) return;
      // A file deleted this turn has no source, but its removal is still reviewable.
      const missing = !res.ok && res.status === 404 && mode === "diff";
      if (!res.ok && !missing) throw new Error(data.error || `HTTP ${res.status}`);
      currentFile = filePath;
      currentFileMissing = missing;
      currentFileVersion = missing ? "" : data.version;
      currentFileProject = reqProject;
      currentFileContent = missing ? "" : data.content;
      document.getElementById("editor-current-path").textContent = filePath;
      document.getElementById("code-content").value = currentFileContent;
      document.getElementById("editor-pane").style.display = "flex";
      document.getElementById("btn-save-file").textContent = t("save");
      const fileDownload = document.getElementById("btn-download-file");
      if (fileDownload) fileDownload.hidden = missing || !window.BotsTeamWorkspace?.isRemote(currentProject);
      document.querySelectorAll("[data-file-path]").forEach(item => item.classList.toggle("active", item.dataset.filePath === filePath));
      setEditorMode(mode || "source");
    } catch (error) {
      if (reqSeq !== fileOpenSequence || reqProject !== currentProject?.id) return;
      // Binary or large SSH files cannot be edited here; offer to download them instead.
      if (window.BotsTeamWorkspace?.isRemote(currentProject) && /512 KiB|not UTF-8|oversized/i.test(error.message || "")) {
        downloadRemote(filePath, false, true);
        return;
      }
      showNotice(t("fileOpenError") + error.message, true);
    }
  }

  // Remote (SSH) files and folders are copied to this device on request. A
  // preflight reports errors in the app and shows exactly what will be saved.
  let downloadBusy = false;
  function formatBytes(value) {
    const n = Number(value) || 0;
    return n >= 1 << 30 ? `${(n / (1 << 30)).toFixed(1)} GB` : n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : n >= 1024 ? `${Math.round(n / 1024)} KB` : `${n} B`;
  }
  async function downloadRemote(filePath, folder = false, notEditable = false) {
    if (downloadBusy || !currentProject || !window.BotsTeamWorkspace?.isRemote(currentProject)) return;
    const english = currentLang === "en", projectID = currentProject.id, scope = draftKey();
    const query = `project_id=${encodeURIComponent(projectID)}&path=${encodeURIComponent(filePath || "")}${folder ? "&folder=1" : ""}`;
    downloadBusy = true;
    try {
      const res = await apiFetch(`/api/files/download?${query}&check=1`), data = await res.json();
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      if (projectID !== currentProject?.id || scope !== draftKey()) return;
      const size = formatBytes(data.bytes), what = folder ? (english ? `${data.name} (${data.files} files, ${size})` : `${data.name}（${data.files} 个文件，${size}）`) : `${data.name}（${size}）`;
      const intro = notEditable ? (english ? "This file is binary or too large to edit here.\n\n" : "该文件是二进制或过大，无法在此编辑。\n\n") : "";
      const note = folder ? (english ? "\n\nSecrets (.env, keys, .git) and dependency folders (node_modules, .venv, .gradle…) are not included." : "\n\n不含密钥类文件（.env、密钥、.git）与依赖目录（node_modules、.venv、.gradle 等）。") : "";
      if (!confirm(`${intro}${english ? `Download ${what} from the SSH host to this device?` : `从 SSH 主机下载 ${what} 到本机？`}${note}`)) return;
      const link = document.createElement("a");
      link.href = `/api/files/download?${query}`; link.download = data.name || ""; link.rel = "noopener"; link.hidden = true;
      document.body.appendChild(link); link.click(); link.remove();
      showNotice(english ? `Downloading ${data.name}…` : `正在下载 ${data.name}…`);
    } catch (error) {
      if (projectID === currentProject?.id && scope === draftKey()) showNotice((english ? "Download unavailable: " : "无法下载：") + (error.message || String(error)), true);
    } finally { downloadBusy = false; }
  }

  async function saveCurrentFile() {
    if (!currentFile || !currentFileProject || fileSaveBusy) return;
    const projectID = currentFileProject, path = currentFile, sequence = fileOpenSequence;
    const editor = document.getElementById("code-content"), content = editor.value, version = currentFileVersion;
    fileSaveBusy = true;
    editor.readOnly = true; // a merged result must not overwrite typing that happened during the save
    updateEditorState();
    try {
      // base lets the server merge an Agent's edit to other lines instead of refusing the save.
      const res = await apiFetch("/api/file", { method: "POST", body: { project_id: projectID, path, content, expected_version: version, base: currentFileContent } });
      const data = await res.json();
      if (!res.ok) throw new Error(data.conflict ? (currentLang === "en" ? "the file was changed on the same lines meanwhile; copy your edits, then reopen it" : "文件在同一处已被修改，请复制你的修改后重新打开文件") : data.error || `HTTP ${res.status}`);
      if (sequence !== fileOpenSequence || path !== currentFile || projectID !== currentFileProject) return;
      currentFileVersion = data.version;
      currentFileContent = data.merged ? data.content : content;
      if (data.merged) { editor.value = data.content; showNotice(currentLang === "en" ? "Saved and merged with changes made meanwhile." : "已保存，并合并了期间其他人的修改。"); }
      if (workbench?.previewPath === path) workbench.previewFile(path, false);
      const btn = document.getElementById("btn-save-file");
      btn.textContent = t("saved");
      setTimeout(() => { if (sequence === fileOpenSequence) btn.textContent = t("save"); }, 2000);
    } catch (error) { showNotice(t("saveError") + error.message, true); }
    finally { fileSaveBusy = false; editor.readOnly = !!projectManager?.deleting.has(currentProject?.id); updateEditorState(); }
  }

  // --- Modals & Drawer Management ---
  let loopSubmitting = false, loopScope = "", loopConversation = "", loopUncertain = false, workflowsManager = null, loopPickerInstance = null;
  const workflowView = {api: apiFetch, language: () => currentLang, employees: () => employees, name: employeeDisplayName, avatar: mountBotAvatar, project: () => currentProject};
  function getWorkflows() { if (!workflowsManager && window.BotsTeamWorkflows) workflowsManager = new window.BotsTeamWorkflows.Manager({...workflowView, onChange: list => loopPicker()?.setList(list)}); return workflowsManager; }
  function loopPicker() { if (!loopPickerInstance && window.BotsTeamWorkflows) loopPickerInstance = new window.BotsTeamWorkflows.LoopPicker(workflowView); return loopPickerInstance; }
  function openLoopTask() {
    if (historyMutationBusy()) return;
    if (!currentProject || isDirectoryless() || currentView.type !== "project") { showNotice(currentLang === "en" ? "Open a project first to start a Loop." : "请先打开项目，再创建 Loop 任务。", true); return; }
    const project = currentProject, select = document.getElementById("loop-task-bot");
    loopScope = project.id; loopConversation = ""; loopUncertain = false;
    select.replaceChildren();
    const placeholder = document.createElement("option"); placeholder.value = ""; placeholder.textContent = currentLang === "en" ? "Choose one Bot" : "选择一个 Bot"; select.appendChild(placeholder);
    for (const employee of employees) { const option = document.createElement("option"); option.value = employee.id; option.textContent = employeeDisplayName(employee); select.appendChild(option); }
    select.value = "";
    document.getElementById("loop-task-goal").value = ""; document.getElementById("loop-task-criteria").value = "";
    document.getElementById("loop-task-rounds").value = "3";
    document.getElementById("loop-task-error").textContent = ""; document.getElementById("btn-start-loop").disabled = false;
    loopPicker()?.open(); showModal("loop-task-modal");
  }
  async function submitLoopTask() {
    if (loopSubmitting || loopUncertain || historyMutationBusy() || !currentProject || currentProject.id !== loopScope || currentView.type !== "project") return;
    const picker = loopPicker(), workflowMode = picker?.mode === "workflow", bot = document.getElementById("loop-task-bot").value, workflowID = document.getElementById("loop-task-workflow").value, goal = document.getElementById("loop-task-goal").value.trim(), criteria = document.getElementById("loop-task-criteria").value.trim(), rounds = Number(document.getElementById("loop-task-rounds").value), error = document.getElementById("loop-task-error"), button = document.getElementById("btn-start-loop"), en = currentLang === "en";
    const flow = picker?.list.find(item => item.id === workflowID), leader = picker?.leader();
    if (workflowMode ? (!flow || !leader) : !employees.some(employee => employee.id === bot)) { error.textContent = workflowMode ? (!leader ? (en ? "This project has no team Leader configured." : "当前项目没有配置团队 Leader。") : (en ? "Choose a saved workflow." : "请选择一个工作流。")) : (en ? "Choose a Bot." : "请选择 Bot。"); return; }
    if (!goal || !criteria || new TextEncoder().encode(criteria).length > 4096 || !Number.isInteger(rounds) || rounds < 1 || rounds > 3) { error.textContent = en ? "Enter a goal and criteria, and set 1–3 rounds." : "请填写目标和完成条件（最多 4096 字节），并设置 1–3 轮。"; return; }
    loopSubmitting = true; button.disabled = true; error.textContent = "";
    const fields = ["loop-task-bot", "loop-task-workflow", "loop-task-goal", "loop-task-criteria", "loop-task-rounds"].map(id => document.getElementById(id)).concat(Array.from(document.querySelectorAll("#loop-task-mode button"))); fields.forEach(field => { field.disabled = true; });
    let sentTask = false;
    try {
      if (!loopConversation) {
        const response = await apiFetch("/api/conversations", {method:"POST", body:{project_id:loopScope, title:`Loop · ${goal.slice(0, 80)}`}}), data = await response.json();
        if (!response.ok || !data.id || data.project_id !== loopScope) throw new Error(data.error || `HTTP ${response.status}`);
        loopConversation = data.id;
      }
      if (currentProject?.id !== loopScope || currentView.type !== "project") throw new Error(en ? "Project changed; Loop was not started." : "项目已切换，Loop 未启动。");
      sentTask = true;
      const body = workflowMode
        ? {project_id:loopScope, conversation_id:loopConversation, channel:"project", mode:"leader", title:goal.slice(0,60), description:goal, loop:{criteria,max_rounds:rounds,workflow_id:flow.id}}
        : {project_id:loopScope, conversation_id:loopConversation, channel:"project", assigned_employee_id:bot, mode:"direct", title:goal.slice(0,60), description:goal, loop:{criteria,max_rounds:rounds}};
      const response = await apiFetch("/api/tasks", {method:"POST", body});
      if (!response.ok) { if (response.status >= 400 && response.status < 500 && ![408, 425, 429].includes(response.status)) sentTask = false; const data = await response.json(); throw new Error(data.error || `HTTP ${response.status}`); }
      const created = await response.json();
      if (!created.id || created.project_id !== loopScope || created.conversation_id !== loopConversation || (workflowMode && created.loop?.workflow_id !== flow.id)) throw new Error("Invalid task receipt");
      sentTask = false;
      rememberConversationTarget(loopConversation, workflowMode ? leader.id : bot);
      loopSubmitting = false; hideModal("loop-task-modal");
      if (currentProject?.id === loopScope && currentView.type === "project") { conversationsUI?.load(loopConversation); loadTasks(); pollStatus(); }
    } catch (err) {
      if (sentTask) { loopUncertain = true; error.textContent = en ? "Submission may have succeeded. Check the new conversation before retrying; it will not be resent automatically." : "提交结果未知，可能已启动。请先检查新对话，系统不会自动重发。"; conversationsUI?.load(loopConversation); }
      else error.textContent = err.message;
    } finally { loopSubmitting = false; fields.forEach(field => { field.disabled = false; }); button.disabled = loopUncertain; }
  }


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
    if ((id === "bot-config-modal" && (roleSaving || settingsManager?.busy || (!discardConfirmed && permissionsManager?.busy))) || (id === "workflows-modal" && (workflowsManager?.busy || (!discardConfirmed && workflowsManager && !workflowsManager.canDiscard()))) || (id === "project-folder-modal" && projectManager?.busy)) return;
    if (id === "bot-config-modal") {
      if (!discardConfirmed && (!canDiscardRole() || (settingsManager && !settingsManager.canDiscard()))) return;
      roleBaseline = ""; roleNewDraft = false;
      settingsManager?.hide();
      if (settingsManager?.dirty) settingsManager.edit(settingsManager.providers.find(provider => provider.id === settingsManager.selected) || null, true);
    }
    if(id==="loop-task-modal"&&loopSubmitting)return;
    if (id === "workflows-modal") workflowsManager?.revert(); // discard already confirmed above
    if(id==="retry-task-modal"&&retryBusy)return;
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
    if (workspaceLayout) workspaceLayout.setOpen(open);
    else { drawer.classList.toggle("open", open); document.getElementById("btn-context-files").setAttribute("aria-expanded", String(open)); }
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
    if (event.key === "Enter" && !event.shiftKey && !event.isComposing && event.keyCode !== 229) {
      event.preventDefault();
      if (document.getElementById("chat-input-text").value.trim()) submitCurrentTask();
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
    window.BotsTeamResources?.start(apiFetch, () => currentLang === "en");
    if (window.BotsTeamBotFast) botFastManager = new window.BotsTeamBotFast({
      api: apiFetch, employees: () => employees, providers: () => configuredProviders, model: modelForEmployee,
      language: () => currentLang, name: employeeDisplayName, notice: showNotice,
      onBusy: () => composerControls?.refresh(),
      onSaved: saved => {
        employees = employees.map(employee => employee.id === saved.id ? { ...employee, service_tier: saved.service_tier } : employee);
        renderSidebarBots(); composerControls?.refresh();
      }
    });
    workspaceLayout = new window.BotsTeamLayout(); workspaceLayout.init();
    deliveryUI = new window.BotsTeamDelivery({api:apiFetch,project:()=>currentProject,language:()=>currentLang,open:path=>workbench?.openArtifact(path)});
    if (window.BotsTeamTodos) todoDock = new window.BotsTeamTodos.TodoDock(document.getElementById("todo-dock"), {language:()=>currentLang,name:id=>{const member=employees.find(e=>e.id===id);return member?employeeDisplayName(member):"";}});
    if(window.BotsTeamQuestions)questionInbox=new window.BotsTeamQuestions.Inbox(document.getElementById("question-stack"),{language:()=>currentLang,project:()=>currentProject?.id||"",fetch:apiFetch,visible:q=>taskInCurrentView({channel:q.channel,assigned_employee_id:q.employee_id,conversation_id:q.conversation_id}),name:id=>{const member=employees.find(e=>e.id===id);return member?employeeDisplayName(member):"";},notice:showNotice});
    if(window.BotsTeamCredentials)credentialInbox=new window.BotsTeamCredentials({api:apiFetch,language:()=>currentLang,notice:showNotice});
    if (window.BotsTeamConversations) conversationsUI = new window.BotsTeamConversations({api:apiFetch,project:()=>isDirectoryless()?null:currentProject,language:()=>currentLang,icon:mountIcon,onSelect:selectConversation,onRemoved:conversationRemoved,onDeleteState:updateWorkspaceUI,notice:showNotice,rerender:renderConversationRail});
    if (window.BotsTeamTurnChanges) turnChangesUI = new window.BotsTeamTurnChanges({api:apiFetch,project:()=>currentProject,language:()=>currentLang,open:(path,mode)=>mode==="diff"?openFile(path,"diff"):workbench?.openArtifact(path),name:id=>{const member=employees.find(e=>e.id===id);return member?employeeDisplayName(member):"";}});
    if (window.BotsTeamTurnUsage) turnUsageUI = new window.BotsTeamTurnUsage({api:apiFetch,project:()=>currentProject,scope:()=>draftKey(),language:()=>currentLang,name:id=>{const member=employees.find(e=>e.id===id);return member?employeeDisplayName(member):"";}});
    if (conversationUI) conversationUI.footer = (group,latest) => [turnChangesUI?.card(group,latest),turnUsageUI?.card(group)].filter(Boolean);
    workbench = new window.BotsTeamWorkbench({
      api: apiFetch, project: () => currentProject, language: () => currentLang, refreshFiles: loadFiles, openFile, notice: showNotice, layout: workspaceLayout,
      download: path => downloadRemote(path),
      recoverRemote: () => openBotSettings("remote-ssh"),
      browserContext, activity: () => activityProjection,
      task: (id) => lastLoadedTasks.find(t => t.id === id) || taskCards[id]?.currentTask,
      employee: (id) => employees.find(e => e.id === id),
      employeeDisplayName: (emp) => employeeDisplayName(emp),
      delivery: () => deliveryUI,
      avatar: (container, emp, size) => mountBotAvatar(container, emp, size),
      planWork: (taskID) => {
        const task = lastLoadedTasks.find(t => t.id === taskID) || taskCards[taskID]?.currentTask;
        const rootID = task?.parent_id || taskID;
        for (const plan of plansFor(rootID)) {
          const work = (plan.tasks || []).find(w => w.task_id === taskID || w.key === taskID);
          if (work) return work;
        }
        return null;
      },
      interrupt: (taskID) => { const ref = taskCards[taskID]; if (ref) return ref.currentTask?.parent_id ? interruptBot(ref.currentTask.parent_id,ref.empId) : interruptTask(ref); },
      continue: (taskID) => { const ref = taskCards[taskID]; if (ref) continueTask(ref); },
      retry: (taskID) => { const ref = taskCards[taskID]; if (ref) openRetry(ref); }
    });
    workbench.init();
    window.workbench = workbench;
    permissionsManager = new window.BotsTeamPermissions({ api: apiFetch, project: () => isDirectoryless()?null:currentProject, language: () => currentLang, onChange: pollPermissions, onState: () => composerControls?.refresh() });
    permissionsManager.init();
    if(window.BotsTeamMCP){mcpManager=new window.BotsTeamMCP({api:apiFetch,project:()=>currentProject,language:()=>currentLang});mcpManager.init();}
    composerControls = new window.BotsTeamComposer({
      project: () => currentProject, projects: () => projects, view: () => currentView, language: () => currentLang,
      employees: () => employees, providers: () => configuredProviders, permissions: () => permissionsManager,
      target: () => document.getElementById("dispatch-target-select").value,
      employee: () => currentView.type === "bot" ? employees.find(employee => employee.id === currentView.id) : document.getElementById("dispatch-target-select").value === "team" ? getLeaderEmployee() : employees.find(employee => employee.id === document.getElementById("dispatch-target-select").value),
      employeeName: employee => employee ? employeeDisplayName(employee) : t("teamOption"), model: modelForEmployee,
      setTarget: id => { const select=document.getElementById("dispatch-target-select");select.value=id;select.dispatchEvent(new Event("change",{bubbles:true})); },
      changeWorkspace: async id => currentView.type === "bot" ? changeBotWorkspace(id) : switchProject(id),
      workspaceBusy: () => workspaceAttachBusy,
      addWorkspace: () => projectManager?.open(currentView.type === "bot" ? {...currentView} : undefined), openSettings: openBotSettings, notice: showNotice,
      addRemoteWorkspace: () => projectManager?.openRemote(currentView.type === "bot" ? {...currentView} : undefined),
      serviceTierBusy: id => !!botFastManager?.isBusy(id),
      saveServiceTier: (employee, value) => botFastManager.save(employee, value),
      saveModel: async (employee,provider,model,thinking) => {
        const supported=declaredThinkingLevels(model),same=employee.provider_id===provider&&employee.model_id===model.id;
        const preferred=thinking || (same&&supported.includes(employee.thinking_level)?employee.thinking_level:window.BotsTeamModelCapabilities.defaultThinking(model));
        if (!supported.includes(preferred)) throw new Error(currentLang === "en" ? "This reasoning level is not supported by the model." : "此模型不支持该推理等级。");
        const response=await apiFetch(`/api/employees/${encodeURIComponent(employee.id)}`,{method:"POST",body:{provider_id:provider,model_id:model.id,thinking_level:preferred,auto_compact:employee.auto_compact!==false,compact_threshold:employee.compact_threshold}}),data=await response.json();
        if(!response.ok)throw new Error(data.error||`HTTP ${response.status}`);await loadEmployees();
      }
    });
    composerControls.init();
    document.getElementById("btn-stop-team").addEventListener("click",stopCurrentTasks);
    document.getElementById("btn-new-messages").addEventListener("click",()=>{const timeline=document.getElementById("chat-timeline");timeline.scrollTop=timeline.scrollHeight;document.getElementById("btn-new-messages").hidden=true;});
    document.getElementById("chat-timeline").addEventListener("scroll",()=>{const timeline=document.getElementById("chat-timeline");if(timeline.scrollHeight-timeline.scrollTop-timeline.clientHeight<80)document.getElementById("btn-new-messages").hidden=true;});
    document.getElementById("btn-close-retry").addEventListener("click",()=>hideModal("retry-task-modal"));
    document.getElementById("btn-new-loop").addEventListener("click", openLoopTask);
    document.getElementById("btn-sidebar-workflows").addEventListener("click", () => { const manager = getWorkflows(); if (!manager) return; manager.mount(document.getElementById("workflows-settings-root")); manager.load(); showModal("workflows-modal"); });
    document.getElementById("btn-close-workflows-x").addEventListener("click", () => hideModal("workflows-modal"));
    document.getElementById("btn-close-loop").addEventListener("click",()=>hideModal("loop-task-modal"));
    document.getElementById("btn-cancel-loop").addEventListener("click",()=>hideModal("loop-task-modal"));
    document.getElementById("loop-task-form").addEventListener("submit",event=>{event.preventDefault();submitLoopTask();});
    document.getElementById("retry-task-form").addEventListener("submit",event=>{event.preventDefault();continueTask(null,true);});
    document.getElementById("bot-workspace-select").addEventListener("change", event => changeBotWorkspace(event.target.value));
    document.getElementById("btn-bot-workspace-folder").addEventListener("click", () => { composerControls?.close(false); projectManager?.open(currentView.type === "bot" ? {...currentView} : undefined); });
    // Top Bar Actions
    document.getElementById("btn-toggle-files").addEventListener("click", toggleFilesDrawer);
    document.getElementById("btn-close-files").addEventListener("click", toggleFilesDrawer);
    document.getElementById("btn-context-files")?.addEventListener("click", toggleFilesDrawer);
    document.getElementById("btn-save-file").addEventListener("click", saveCurrentFile);
    document.getElementById("btn-download-file")?.addEventListener("click", () => { if (currentFile) downloadRemote(currentFile); });
    document.getElementById("btn-download-project")?.addEventListener("click", () => downloadRemote("", true));
    document.getElementById("btn-editor-mode-source")?.addEventListener("click", () => setEditorMode("source"));
    document.getElementById("btn-editor-mode-diff")?.addEventListener("click", () => setEditorMode("diff"));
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
      api: apiFetch, language: () => currentLang, showModal, hideModal, notice: showNotice, openSettings: openBotSettings,
      onOpen: openProjectFromPicker,
      beforeRemove: canDeleteProject, onRemoved: projectRemoved,
      onDeleteState: () => { renderSidebarProjects(); updateWorkspaceUI(); },
      // A remote host became ready again: refresh the current remote project's files.
      onReady: () => { if (window.BotsTeamWorkspace?.isRemote(currentProject)) { loadFiles(); loadTasks(); pollStatus(); } }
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
    window.BotsTeamChoices?.init();
    document.getElementById("cfg-provider").addEventListener("change", changeRoleProvider);
    document.getElementById("role-model-search").addEventListener("input", renderRoleModelPicker);
    for (const event of ["input", "change"]) document.getElementById("pane-bots").addEventListener(event, roleDraftChanged);
    window.addEventListener("beforeunload", event => { if (roleSaving || roleHasChanges() || settingsManager?.dirty || settingsManager?.busy || workflowsManager?.dirty || workflowsManager?.busy) { event.preventDefault(); event.returnValue = ""; } });
    document.getElementById("cfg-role").addEventListener("change", () => {
      mountBotAvatar(document.getElementById("avatar-preview"), { role: document.getElementById("cfg-role").value }, 52);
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
      workbench?.open(); workbench?.select("files"); loadFiles();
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
      selectRole(e.target.value);
    });

    document.getElementById("btn-add-new-bot").addEventListener("click", () => {
      selectRole(null);
    });
    document.getElementById("btn-duplicate-bot")?.addEventListener("click", duplicateCurrentBot);
    document.getElementById("btn-delete-bot")?.addEventListener("click", deleteCurrentBot);

    const subnavSkills = document.getElementById("btn-subnav-skills");
    const subnavMemory = document.getElementById("btn-subnav-memory");
    const paneSkillsContent = document.getElementById("subpane-skills-content");
    const paneMemoryContent = document.getElementById("subpane-memory-content");

    subnavSkills?.addEventListener("click", () => {
      subnavSkills.classList.add("active"); subnavSkills.setAttribute("aria-selected", "true");
      subnavMemory?.classList.remove("active"); subnavMemory?.setAttribute("aria-selected", "false");
      if (paneSkillsContent) paneSkillsContent.style.display = "flex";
      if (paneMemoryContent) paneMemoryContent.style.display = "none";
    });

    subnavMemory?.addEventListener("click", () => {
      subnavMemory.classList.add("active"); subnavMemory.setAttribute("aria-selected", "true");
      subnavSkills?.classList.remove("active"); subnavSkills?.setAttribute("aria-selected", "false");
      if (paneSkillsContent) paneSkillsContent.style.display = "none";
      if (paneMemoryContent) {
        paneMemoryContent.style.display = "flex";
        loadKnowledgeList();
      }
    });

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

    document.getElementById("skill-editor-form")?.addEventListener("submit", async event => {
      event.preventDefault();
      const feedback = document.getElementById("skill-save-feedback");
      if (!currentProject) {
        if (feedback) feedback.textContent = currentLang === "en" ? "Select a project first." : "请先选择项目。";
        return;
      }
      const name = document.getElementById("skill-name-input").value.trim();
      const empId = document.getElementById("skill-employee-select")?.value || "";
      const desc = document.getElementById("skill-desc-input").value.trim();
      const body = document.getElementById("skill-body-input").value.trim();
      if (!name || !desc || !body) return;
      try {
        const res = await apiFetch("/api/skills", {
          method: "POST",
          body: { project_id: currentProject.id, employee_id: empId, name, description: desc, body }
        });
        const data = await res.json();
        if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
        if (feedback) feedback.textContent = currentLang === "en" ? "Skill saved." : "技能已保存。";
        document.getElementById("skill-name-input").value = "";
        document.getElementById("skill-desc-input").value = "";
        document.getElementById("skill-body-input").value = "";
        setTimeout(() => {
          const drawer = document.getElementById("skill-editor-drawer");
          if (drawer) drawer.open = false;
          if (feedback) feedback.textContent = "";
        }, 800);
        settingsManager?.loadSkills();
      } catch (err) {
        if (feedback) feedback.textContent = err.message;
      }
    });


    document.getElementById("btn-sync-leader-model").addEventListener("click", () => {
      if (roleSaving) return;
      const leader = getLeaderEmployee();
      if (leader) {
        document.getElementById("cfg-model").value = leader.model_id || "";
        renderProviderSelect(leader.provider_id || "");
        updateModelSuggestions();
        roleDraftChanged();
      }
    });

    document.getElementById("cfg-model").addEventListener("input", () => { renderRoleModelPicker(); updateModelContextTip(); });
    document.getElementById("cfg-model").addEventListener("change", () => updateModelContextTip());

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
    document.getElementById("chat-input-text").addEventListener("input", saveComposerDraft);
    document.getElementById("btn-stop-current").addEventListener("click", stopCurrentTasks);
    window.addEventListener("pagehide", () => { if (currentProject) composerDrafts.set(draftKey(), document.getElementById("chat-input-text").value); composerDrafts.flush?.(); });
    document.getElementById("dispatch-target-select").addEventListener("change", event => {
      if (currentView.type === "project" && currentConversationId) rememberConversationTarget(currentConversationId, event.target.value);
      composerControls?.refresh();
      filterAndRenderTimeline(); updateWorkspaceUI();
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
