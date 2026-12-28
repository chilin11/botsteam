package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"sync"

	_ "github.com/mattn/go-sqlite3"
)

// Store encapsulates SQLite database operations for botsteam.
type Store struct {
	db          *sql.DB
	mu          sync.RWMutex
	wake        eventWake
	storage     storageMaintenance
	historyBoot string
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
	if err := s.initMobileHistory(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize mobile history: %w", err)
	}
	if err := s.initStorage(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize storage settings: %w", err)
	}
	return s, nil
}

// Close closes the underlying SQLite database.
func (s *Store) Close() error {
	s.stopStorage()
	return s.db.Close()
}

func (s *Store) migrate() error {
	var empty bool
	if err := s.db.QueryRow(`SELECT page_count<=1 AND NOT EXISTS(SELECT 1 FROM sqlite_master) FROM pragma_page_count`).Scan(&empty); err != nil {
		return err
	}
	// The driver has already initialized the WAL header. Rebuild only an
	// empty database; existing databases require explicit offline maintenance.
	if empty {
		if _, err := s.db.Exec(`PRAGMA auto_vacuum=INCREMENTAL; VACUUM`); err != nil {
			return err
		}
	}
	schema := `
	CREATE TABLE IF NOT EXISTS app_settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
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
