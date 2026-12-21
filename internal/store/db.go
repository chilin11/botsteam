package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"botsteam/internal/core"
	_ "github.com/mattn/go-sqlite3"
)

// Store encapsulates SQLite database operations for botsteam.
type Store struct {
	db   *sql.DB
	mu   sync.RWMutex
	wake eventWake
}

// Open initializes SQLite, runs migrations, and seeds default records if empty.
func Open(dsn string) (*Store, error) {
	if dsn == "" {
		dsn = "botsteam.db"
	}
	// Canonicalize SQLite options, including explicit and URI DSNs.
	base, query, _ := strings.Cut(dsn, "?")
	q, err := url.ParseQuery(query)
	if err != nil {
		return nil, fmt.Errorf("sqlite DSN: %w", err)
	}
	q.Set("_journal_mode", "WAL")
	q.Set("_busy_timeout", "5000")
	q.Set("_foreign_keys", "on")
	q.Del("_journal")
	q.Del("_timeout")
	q.Del("_fk")
	dsn = base + "?" + q.Encode()
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	db.SetMaxOpenConns(1) // serialize writes for WAL safely
	db.SetMaxIdleConns(1)

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	if err := s.seedDefaults(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("seed defaults: %w", err)
	}
	if err := s.snapshotLegacyMemories(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("snapshot legacy memories: %w", err)
	}
	if err := s.syncDerived(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("sync conversations and search index: %w", err)
	}
	return s, nil
}

// Close closes the underlying SQLite database.
func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	schema := `
	CREATE TABLE IF NOT EXISTS employees (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		role TEXT NOT NULL,
		avatar TEXT NOT NULL DEFAULT '🤖',
		task_level TEXT NOT NULL,
		provider_id TEXT NOT NULL,
		model_id TEXT NOT NULL,
		disabled INTEGER NOT NULL DEFAULT 0,
		thinking_level TEXT NOT NULL DEFAULT 'off',
		instructions TEXT NOT NULL DEFAULT '',
		dispatch_focus TEXT NOT NULL DEFAULT '',
		auto_compact INTEGER NOT NULL DEFAULT 1,
		compact_threshold INTEGER NOT NULL DEFAULT 75,
		tool_capabilities TEXT NOT NULL DEFAULT 'null',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS projects (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		root_path TEXT NOT NULL,
		mode TEXT NOT NULL DEFAULT 'direct',
		default_employee_id TEXT NOT NULL DEFAULT '',
		leader_employee_id TEXT NOT NULL DEFAULT '',
		settings_json TEXT NOT NULL DEFAULT '{}',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS tasks (
		id TEXT PRIMARY KEY,
		project_id TEXT NOT NULL,
		parent_id TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		assigned_employee_id TEXT NOT NULL,
		mode TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'pending',
		result_summary TEXT NOT NULL DEFAULT '',
		result_commit_sha TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL,
		FOREIGN KEY (project_id) REFERENCES projects(id)
	);
	CREATE INDEX IF NOT EXISTS ix_tasks_project ON tasks(project_id, created_at);
	CREATE INDEX IF NOT EXISTS ix_tasks_parent ON tasks(parent_id);
	CREATE TABLE IF NOT EXISTS task_loops (
		task_id TEXT PRIMARY KEY REFERENCES tasks(id),
		criteria TEXT NOT NULL,
		max_rounds INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS handoffs (
		task_id TEXT PRIMARY KEY,
		source_employee_id TEXT NOT NULL,
		commit_sha TEXT NOT NULL DEFAULT '',
		summary TEXT NOT NULL,
		api_spec TEXT NOT NULL DEFAULT '',
		changed_files_json TEXT NOT NULL DEFAULT '[]',
		test_evidence TEXT NOT NULL DEFAULT '',
		unresolved_issues TEXT NOT NULL DEFAULT '',
		revision INTEGER NOT NULL DEFAULT 1,
		created_at DATETIME NOT NULL,
		FOREIGN KEY (task_id) REFERENCES tasks(id)
	);

	CREATE TABLE IF NOT EXISTS runs (
		id TEXT PRIMARY KEY,
		task_id TEXT NOT NULL,
		employee_id TEXT NOT NULL,
		model_id TEXT NOT NULL,
		thinking_level TEXT NOT NULL,
		effective_model TEXT NOT NULL DEFAULT '',
		effective_thinking TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL,
		input_prompt TEXT NOT NULL,
		error_message TEXT NOT NULL DEFAULT '',
		exit_code INTEGER NOT NULL DEFAULT 0,
		started_at DATETIME NOT NULL,
		finished_at DATETIME,
		FOREIGN KEY (task_id) REFERENCES tasks(id)
	);
	CREATE INDEX IF NOT EXISTS ix_runs_task ON runs(task_id, started_at);

	CREATE TABLE IF NOT EXISTS memories (
		id TEXT PRIMARY KEY,
		employee_id TEXT NOT NULL DEFAULT '',
		project_id TEXT NOT NULL DEFAULT '',
		scope TEXT NOT NULL,
		kind TEXT NOT NULL,
		title TEXT NOT NULL,
		content TEXT NOT NULL,
		verification TEXT NOT NULL DEFAULT 'candidate',
		revision INTEGER NOT NULL DEFAULT 1,
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);
	CREATE INDEX IF NOT EXISTS ix_memories_scope ON memories(scope, verification);
	CREATE INDEX IF NOT EXISTS ix_memories_employee ON memories(employee_id, verification);
	CREATE INDEX IF NOT EXISTS ix_memories_project ON memories(project_id, verification);

	-- Preset roles the user deleted; seeding must not resurrect them.
	CREATE TABLE IF NOT EXISTS retired_seed_employees (id TEXT PRIMARY KEY);
	CREATE TABLE IF NOT EXISTS deleted_projects (id TEXT PRIMARY KEY);

	CREATE TABLE IF NOT EXISTS events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		task_id TEXT NOT NULL DEFAULT '',
		run_id TEXT NOT NULL DEFAULT '',
		type TEXT NOT NULL,
		payload TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL
	);
	CREATE INDEX IF NOT EXISTS ix_events_task ON events(task_id, id);
	-- Latest/any event of one kind for a task (results, outcomes, plans, usage).
	CREATE INDEX IF NOT EXISTS ix_events_task_type ON events(task_id, type, id);
	`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	if err := s.migrateV2(); err != nil {
		return err
	}
	if err := s.migrateFallbackModels(); err != nil {
		return err
	}
	if err := s.migrateRemote(); err != nil {
		return err
	}
	if err := s.migrateWorkflows(); err != nil {
		return err
	}
	if err := s.migrateSkillScopes(); err != nil {
		return err
	}
	if err := s.migrateProjectPermissions(); err != nil {
		return err
	}
	if err := s.migrateLoopJobs(); err != nil {
		return err
	}
	ctx := context.Background()
	for _, migrate := range []func(context.Context) error{s.MigrateProjectRelink, s.MigrateCommandJobs, s.migrateRestore, s.migrateExecutionBindings, s.migratePlans} {
		if err := migrate(ctx); err != nil {
			return err
		}
	}
	return s.MigrateFork()
}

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

// --- Employee Operations ---

const employeeColumns = `id, name, role, avatar, task_level, provider_id, model_id, thinking_level, instructions, auto_compact, compact_threshold, created_at, updated_at, tool_capabilities, disabled, dispatch_focus, service_tier, fallback_provider_id, fallback_model_id, fallback_thinking_level, fallback_fast_mode`

var ErrInvalidDispatchFocus = fmt.Errorf("dispatch_focus must be a valid UTF-8 string of at most %d bytes", core.MaxDispatchFocusBytes)

func (s *Store) GetEmployee(ctx context.Context, id string) (*core.Employee, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	emp, err := scanEmployee(s.db.QueryRowContext(ctx, `SELECT `+employeeColumns+` FROM employees WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return emp, err
}

func (s *Store) ListEmployees(ctx context.Context) ([]core.Employee, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.QueryContext(ctx, `SELECT `+employeeColumns+`
		FROM employees ORDER BY role = 'leader' DESC,
			CASE id WHEN 'bot_leader' THEN 0 WHEN 'bot_architect' THEN 1 WHEN 'bot_designer' THEN 2 WHEN 'bot_frontend' THEN 3
				WHEN 'bot_backend_senior' THEN 4 WHEN 'bot_tester' THEN 5 WHEN 'bot_reviewer' THEN 6 WHEN 'bot_researcher' THEN 7 ELSE 8 END,
			created_at ASC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []core.Employee
	for rows.Next() {
		emp, err := scanEmployee(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *emp)
	}
	return list, rows.Err()
}

func scanEmployee(row scanner) (*core.Employee, error) {
	var emp core.Employee
	var caps, serviceTier string
	if err := row.Scan(&emp.ID, &emp.Name, &emp.Role, &emp.Avatar, &emp.TaskLevel, &emp.ProviderID, &emp.ModelID, &emp.ThinkingLevel, &emp.Instructions, &emp.AutoCompact, &emp.CompactThreshold, &emp.CreatedAt, &emp.UpdatedAt, &caps, &emp.Disabled, &emp.DispatchFocus, &serviceTier, &emp.FallbackProviderID, &emp.FallbackModelID, &emp.FallbackThinkingLevel, &emp.FallbackFastMode); err != nil {
		return nil, err
	}
	emp.FastMode = serviceTier == "fast"
	if err := json.Unmarshal([]byte(caps), &emp.ToolCapabilities); err != nil {
		return nil, fmt.Errorf("employee %s tool capabilities: %w", emp.ID, err)
	}
	if err := core.ValidateToolCapabilities(emp.ToolCapabilities); err != nil {
		return nil, fmt.Errorf("employee %s tool capabilities: %w", emp.ID, err)
	}
	return &emp, nil
}

func (s *Store) UpsertEmployee(ctx context.Context, emp *core.Employee) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := core.ValidateToolCapabilities(emp.ToolCapabilities); err != nil {
		return err
	}
	focus := strings.TrimSpace(emp.DispatchFocus)
	if !utf8.ValidString(focus) || len(focus) > core.MaxDispatchFocusBytes {
		return ErrInvalidDispatchFocus
	}
	emp.DispatchFocus = focus
	if err := normalizeEmployeeFallback(emp); err != nil {
		return err
	}
	caps, err := json.Marshal(emp.ToolCapabilities)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	if emp.CreatedAt.IsZero() {
		emp.CreatedAt = now
	}
	emp.UpdatedAt = now
	if emp.Avatar == "" {
		emp.Avatar = "🤖"
	}
	if emp.CompactThreshold <= 0 {
		emp.CompactThreshold = 75
	}
	serviceTier := "auto"
	if emp.FastMode {
		serviceTier = "fast"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO employees (`+employeeColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			role = excluded.role,
			avatar = excluded.avatar,
			task_level = excluded.task_level,
			provider_id = excluded.provider_id,
			model_id = excluded.model_id,
			disabled = excluded.disabled,
			thinking_level = excluded.thinking_level,
			instructions = excluded.instructions,
			dispatch_focus = excluded.dispatch_focus,
			auto_compact = excluded.auto_compact,
			compact_threshold = excluded.compact_threshold,
			tool_capabilities = excluded.tool_capabilities,
			service_tier = excluded.service_tier,
			fallback_provider_id = excluded.fallback_provider_id,
			fallback_model_id = excluded.fallback_model_id,
			fallback_thinking_level = excluded.fallback_thinking_level,
			fallback_fast_mode = excluded.fallback_fast_mode,
			updated_at = excluded.updated_at
	`, emp.ID, emp.Name, emp.Role, emp.Avatar, emp.TaskLevel, emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.Instructions, emp.AutoCompact, emp.CompactThreshold, emp.CreatedAt, emp.UpdatedAt, string(caps), emp.Disabled, emp.DispatchFocus, serviceTier, emp.FallbackProviderID, emp.FallbackModelID, emp.FallbackThinkingLevel, emp.FallbackFastMode)
	if err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) DeleteEmployee(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var role string
	err := s.db.QueryRowContext(ctx, `SELECT role FROM employees WHERE id = ?`, id).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if role == "leader" || id == "bot_leader" {
		return errors.New("cannot delete the Coordinator")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM employees WHERE id = ?`, id); err != nil {
		return err
	}
	// Remember the deletion so the next start does not re-seed a preset role.
	if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO retired_seed_employees (id) VALUES (?)`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateDefaultBotProviders(ctx context.Context, providerID, modelID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		UPDATE employees SET provider_id = ?, model_id = ?, thinking_level = '' WHERE provider_id = 'default'
	`, providerID, modelID)
	return err
}

// --- Project Operations ---

func (s *Store) GetProject(ctx context.Context, id string) (*core.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var p core.Project
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, root_path, mode, default_employee_id, leader_employee_id, settings_json, created_at, updated_at, workspace_json
		FROM projects WHERE id = ?
	`, id)
	var workspace string
	err := row.Scan(&p.ID, &p.Name, &p.RootPath, &p.Mode, &p.DefaultEmployeeID, &p.LeaderEmployeeID, &p.SettingsJSON, &p.CreatedAt, &p.UpdatedAt, &workspace)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if p.Workspace, err = decodeWorkspace(workspace); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) ListProjects(ctx context.Context) ([]core.Project, error) {
	return s.listProjects(ctx, nil)
}

func (s *Store) ListProjectsWithBindings(ctx context.Context) ([]core.Project, map[string]int64, error) {
	revisions := map[string]int64{}
	projects, err := s.listProjects(ctx, revisions)
	return projects, revisions, err
}

func (s *Store) listProjects(ctx context.Context, revisions map[string]int64) ([]core.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	projection, join := "0", ""
	if revisions != nil {
		projection = "COALESCE(pp.binding_revision,0)"
		join = " LEFT JOIN project_permissions pp ON pp.project_id=p.id"
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, p.name, p.root_path, p.mode, p.default_employee_id, p.leader_employee_id, p.settings_json, p.created_at, p.updated_at, p.workspace_json, `+projection+`
		FROM projects p`+join+`
		ORDER BY max(p.created_at,
			coalesce((SELECT max(c.created_at) FROM conversations c WHERE c.project_id=p.id), ''),
			coalesce((SELECT max(`+taskActivity+`) FROM tasks t WHERE t.project_id=p.id), '')) DESC, p.created_at DESC, p.id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []core.Project
	for rows.Next() {
		var p core.Project
		var workspace string
		var rev int64
		if err := rows.Scan(&p.ID, &p.Name, &p.RootPath, &p.Mode, &p.DefaultEmployeeID, &p.LeaderEmployeeID, &p.SettingsJSON, &p.CreatedAt, &p.UpdatedAt, &workspace, &rev); err != nil {
			return nil, err
		}
		if revisions != nil {
			revisions[p.ID] = rev
		}
		var err error
		if p.Workspace, err = decodeWorkspace(workspace); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *Store) UpsertProject(ctx context.Context, p *core.Project) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var deleted int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM deleted_projects WHERE id=?`, p.ID).Scan(&deleted); err != nil {
		return err
	}
	if deleted != 0 {
		return ErrHistoryNotFound
	}

	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	// A remote target never has a local root fallback, and an existing target is immutable.
	workspace, err := encodeWorkspace(p.Workspace)
	if err != nil {
		return err
	}
	if p.Workspace.IsRemote() && p.RootPath != "" {
		return errors.New("remote project cannot also have a local root")
	}
	var stored string
	switch err = s.db.QueryRowContext(ctx, `SELECT workspace_json FROM projects WHERE id=?`, p.ID).Scan(&stored); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	case stored != workspace:
		return errors.New("project execution target is immutable; open the target as a new project")
	}

	if p.Workspace.IsRemote() {
		// Older builds would treat a remote project as a local empty root.
		if _, err = s.db.ExecContext(ctx, `PRAGMA user_version=3`); err != nil {
			return err
		}
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO projects (id, name, root_path, mode, default_employee_id, leader_employee_id, settings_json, created_at, updated_at, workspace_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			root_path = excluded.root_path,
			mode = excluded.mode,
			default_employee_id = excluded.default_employee_id,
			leader_employee_id = excluded.leader_employee_id,
			settings_json = excluded.settings_json,
			updated_at = excluded.updated_at
	`, p.ID, p.Name, p.RootPath, p.Mode, p.DefaultEmployeeID, p.LeaderEmployeeID, p.SettingsJSON, p.CreatedAt, p.UpdatedAt, workspace)
	return err
}

// --- Task & Handoff Operations ---

// --- Run Operations ---

func (s *Store) CreateRun(ctx context.Context, run *core.Run) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return insertRun(ctx, s.db, run)
}

func insertRun(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, run *core.Run) error {
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now().UTC()
	}

	_, err := db.ExecContext(ctx, `
		INSERT INTO runs (id, task_id, employee_id, model_id, thinking_level, effective_model, effective_thinking, status, input_prompt, error_message, exit_code, started_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, run.ID, run.TaskID, run.EmployeeID, run.ModelID, run.ThinkingLevel, run.EffectiveModel, run.EffectiveThinking, run.Status, run.InputPrompt, run.ErrorMessage, run.ExitCode, run.StartedAt)
	return err
}

func (s *Store) UpdateRunEffectiveState(ctx context.Context, id, model, thinking string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.ExecContext(ctx, `
		UPDATE runs SET effective_model = ?, effective_thinking = ? WHERE id = ?
	`, model, thinking, id)
	return err
}

func (s *Store) FinishRun(ctx context.Context, id string, status core.RunStatus, exitCode int, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx, `
		UPDATE runs SET status = ?, exit_code = ?, error_message = ?, finished_at = ? WHERE id = ? AND finished_at IS NULL
	`, status, exitCode, errMsg, now, id)
	return err
}

func (s *Store) GetLatestRunByTask(ctx context.Context, taskID string) (*core.Run, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var r core.Run
	var finishedAt sql.NullTime
	row := s.db.QueryRowContext(ctx, `
		SELECT id, task_id, employee_id, model_id, thinking_level, effective_model, effective_thinking, status, input_prompt, error_message, exit_code, started_at, finished_at
		FROM runs WHERE task_id = ? ORDER BY started_at DESC LIMIT 1
	`, taskID)
	err := row.Scan(&r.ID, &r.TaskID, &r.EmployeeID, &r.ModelID, &r.ThinkingLevel, &r.EffectiveModel, &r.EffectiveThinking, &r.Status, &r.InputPrompt, &r.ErrorMessage, &r.ExitCode, &r.StartedAt, &finishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if finishedAt.Valid {
		r.FinishedAt = &finishedAt.Time
	}
	return &r, nil
}

// --- Memory Operations ---

// --- Event Operations ---

const insertEventSQL = `INSERT INTO events (task_id, run_id, type, payload, created_at) VALUES (?, ?, ?, ?, ?)`

func (s *Store) RecordEvent(ctx context.Context, taskID, runID, eventType, payload string) (*core.Event, error) {
	return s.recordEvent(ctx, taskID, runID, eventType, payload, time.Time{})
}

// Acquire before the database operation, measure through commit/rollback,
// then release before recording the sample or notifying SSE subscribers.
func (s *Store) beginEventWrite(ctx context.Context, rows int) func(string, error) {
	started := time.Now()
	s.mu.Lock()
	acquired := time.Now()
	return func(project string, err error) {
		transaction := time.Since(acquired)
		s.mu.Unlock()
		ObserveEventWrite(ctx, acquired.Sub(started), transaction, rows, err != nil)
		if err == nil && project != "" {
			s.wake.notify(project)
		}
	}
}

func (s *Store) recordEvent(ctx context.Context, taskID, runID, eventType, payload string, at time.Time) (event *core.Event, err error) {
	var committedProject string
	finish := s.beginEventWrite(ctx, 1)
	defer func() { finish(committedProject, err) }()
	project, err := eventProject(ctx, s.db, taskID)
	if err != nil {
		return nil, err
	}
	now := at.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	res, err := s.db.ExecContext(ctx, insertEventSQL, taskID, runID, eventType, payload, now)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, errors.Join(errors.New("event not inserted"), err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	committedProject = project
	return &core.Event{
		ID:        id,
		TaskID:    taskID,
		RunID:     runID,
		Type:      eventType,
		Payload:   payload,
		CreatedAt: now,
	}, nil
}

func (s *Store) ListEvents(ctx context.Context, taskID string, afterID int64, limit int) ([]core.Event, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var sb strings.Builder
	sb.WriteString("SELECT id, task_id, run_id, type, payload, created_at FROM events WHERE id > ?")
	args := []any{afterID}

	if taskID != "" {
		sb.WriteString(" AND task_id = ?")
		args = append(args, taskID)
	}
	sb.WriteString(" ORDER BY id ASC LIMIT ?")
	if limit <= 0 {
		limit = 100
	}
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, sb.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []core.Event
	for rows.Next() {
		var ev core.Event
		if err := rows.Scan(&ev.ID, &ev.TaskID, &ev.RunID, &ev.Type, &ev.Payload, &ev.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, ev)
	}
	return list, rows.Err()
}
