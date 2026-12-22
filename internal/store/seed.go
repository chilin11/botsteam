package store

import (
	"context"
	"time"

	"botsteam/internal/core"
	_ "github.com/mattn/go-sqlite3"
)

func (s *Store) seedDefaults() error {
	now := time.Now().UTC()
	// Optional starter profiles; the live roster and dispatch focus govern ordinary assignments.
	seed := func(id, name, role, avatar, level, thinking string) core.Employee {
		return core.Employee{ID: id, Name: name, Role: role, Avatar: avatar, TaskLevel: level, ThinkingLevel: thinking, Instructions: roleCopy[id].Instructions.ZH, CreatedAt: now, UpdatedAt: now}
	}
	defaultEmployees := []core.Employee{
		seed("bot_leader", "协调", "leader", "👑", "senior", "high"),
		seed("bot_architect", "架构", "architect", "🏛️", "principal", "high"),
		seed("bot_designer", "设计", "designer", "✏️", "senior", "medium"),
		seed("bot_frontend", "前端", "frontend", "🎨", "senior", "medium"),
		seed("bot_backend_senior", "后端", "backend", "🛠️", "senior", "high"),
		seed("bot_tester", "测试", "qa", "🧪", "senior", "medium"),
		seed("bot_reviewer", "审查", "reviewer", "🔍", "senior", "medium"),
	}
	// Existing teams may deliberately use just the Coordinator and a general executor.
	// Add Researcher only to a fresh roster, never as a new seat on upgrade.
	var existing bool
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM employees)`).Scan(&existing); err != nil {
		return err
	}
	if !existing {
		researcher := seed("bot_researcher", "调研", "researcher", "🧭", "senior", "off")
		researcher.ProviderID = core.ACPProviderID // users choose a model before dispatch
		defaultEmployees = append(defaultEmployees, researcher)
	}

	for _, emp := range defaultEmployees {
		_, err := s.db.Exec(`
			INSERT OR IGNORE INTO employees (id, name, role, avatar, task_level, provider_id, model_id, thinking_level, instructions, auto_compact, compact_threshold, created_at, updated_at)
			SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, 75, ?, ?
			WHERE NOT EXISTS (SELECT 1 FROM retired_seed_employees WHERE id = ?)
		`, emp.ID, emp.Name, emp.Role, emp.Avatar, emp.TaskLevel, emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.Instructions, emp.CreatedAt, emp.UpdatedAt, emp.ID)
		if err != nil {
			return err
		}
	}
	// Computer Use is now a built-in skill available to every Bot, not a role.
	// Delete only the exact unconfigured, unreferenced profile; a user-edited
	// operator (even one with its original name) is an ordinary custom Bot.
	if _, err := s.db.Exec(`DELETE FROM employees WHERE id = 'bot_operator' AND role = 'operator'
		AND name = '桌面自动化操作员' AND avatar = '🖥️' AND task_level = 'senior' AND thinking_level = 'medium'
		AND instructions = '你是桌面自动化与系统操作专家。负责使用系统级观察（截图/AX/窗口）、模拟输入、桌面 GUI 联动与系统工具完成端到端自动化测试与桌面应用操作。'
		AND ` + untouchedSeedSettings + ` AND ` + noSavedSeedReferences + `
		AND NOT EXISTS (SELECT 1 FROM tasks WHERE assigned_employee_id = 'bot_operator')
		AND NOT EXISTS (SELECT 1 FROM skills WHERE employee_id = 'bot_operator')
		AND NOT EXISTS (SELECT 1 FROM memories WHERE employee_id = 'bot_operator')
		AND NOT EXISTS (SELECT 1 FROM projects WHERE default_employee_id = 'bot_operator' OR leader_employee_id = 'bot_operator')`); err != nil {
		return err
	}
	if err := s.renameLegacySeedEmployees(defaultEmployees); err != nil {
		return err
	}
	if err := s.retireMergedSeedEmployees(); err != nil {
		return err
	}

	// Default project
	_, err := s.db.Exec(`
		INSERT OR IGNORE INTO projects (id, name, root_path, mode, default_employee_id, leader_employee_id, settings_json, created_at, updated_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM deleted_projects WHERE id=?)
	`, "proj_botsteam", "botsteam (当前工作区)", ".", string(core.ModeLeader), "bot_backend_senior", "bot_leader", "{}", now, now, "proj_botsteam")
	if err != nil {
		return err
	}
	var retired int
	if err := s.db.QueryRow(`SELECT count(*) FROM deleted_projects WHERE id='proj_botsteam'`).Scan(&retired); err != nil {
		return err
	}
	if retired != 0 {
		return nil // Do not resurrect project-scoped seed memories either.
	}

	defaultMemories := []core.MemoryEntry{
		{
			ID:           "mem_global_arch",
			Scope:        core.ScopeProject,
			ProjectID:    "proj_botsteam",
			Kind:         "arch_rule",
			Title:        "工程设计与跨项目架构规范",
			Content:      "独立精简Go+SQLite WAL控制面，直连嵌入式官方独立Pi RPC；严禁双层编排与无上限会话历史累积；下游Bot一律通过版本化HandoffContract交接（Commit SHA、API规范、测试证据）。",
			Verification: core.VerificationValidated,
			CreatedAt:    now,
			UpdatedAt:    now,
		},

		{
			ID:           "mem_role_backend",
			EmployeeID:   "bot_backend_senior",
			ProjectID:    "proj_botsteam",
			Scope:        core.ScopeEmployee,
			Kind:         "role_guideline",
			Title:        "后端开发核心知识库",
			Content:      "遵循Go标准库HTTP REST与JSON序列化规范；SQLite启用WAL模式与busy_timeout；接口必须包含明确的Request/Response字段、状态码与单元测试覆盖。",
			Verification: core.VerificationValidated,
			CreatedAt:    now,
			UpdatedAt:    now,
		},
		{
			ID:           "mem_role_frontend",
			EmployeeID:   "bot_frontend",
			ProjectID:    "proj_botsteam",
			Scope:        core.ScopeEmployee,
			Kind:         "role_guideline",
			Title:        "前端开发核心知识库",
			Content:      "严格基于后端HandoffContract中的APISpec进行数据绑定；保持黑曜石深色现代科技感，错误与加载状态具备显式UI反馈；避免硬编码虚假字段。",
			Verification: core.VerificationValidated,
			CreatedAt:    now,
			UpdatedAt:    now,
		},
		{
			ID:           "mem_role_reviewer",
			EmployeeID:   "bot_reviewer",
			ProjectID:    "proj_botsteam",
			Scope:        core.ScopeEmployee,
			Kind:         "role_guideline",
			Title:        "代码审查与安全验收知识库",
			Content:      "严格审查路径穿越风险（filepath.Rel）、数据并发竞态（go test -race）、子进程资源回收（cmd.Wait）、错误传播与自动化测试通过证据。",
			Verification: core.VerificationValidated,
			CreatedAt:    now,
			UpdatedAt:    now,
		},
	}
	for _, m := range defaultMemories {
		_, err := s.db.Exec(`
			INSERT OR IGNORE INTO memories (id, employee_id, project_id, scope, kind, title, content, verification, revision, created_at, updated_at, evidence, source)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'user supplied project defaults', 'seed')
		`, m.ID, m.EmployeeID, m.ProjectID, string(m.Scope), m.Kind, m.Title, m.Content, string(m.Verification), 1, m.CreatedAt, m.UpdatedAt)
		if err != nil {
			return err
		}
	}
	return s.retireMacHostSeed()
}

func (s *Store) UpdateDefaultBotProviders(ctx context.Context, providerID, modelID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		UPDATE employees SET provider_id = ?, model_id = ?, thinking_level = '' WHERE provider_id = 'default'
	`, providerID, modelID)
	return err
}
