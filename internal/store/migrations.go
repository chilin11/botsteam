package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
)

// Version 2 adds only columns/tables. Existing task/run/memory rows are preserved.
func (s *Store) migrateV2() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > 3 {
		return fmt.Errorf("database schema %d is newer than supported schema 3", version)
	}
	// employees.service_tier stores per-Bot GPT Fast mode ("fast" = on;
	// "auto" / "default" = off). Existing column, no schema bump required.
	columns := map[string][]string{
		"tasks":    {"input_handoff_json TEXT NOT NULL DEFAULT 'null'", "input_version INTEGER NOT NULL DEFAULT 1", "dependency_ids_json TEXT NOT NULL DEFAULT '[]'", "channel TEXT NOT NULL DEFAULT 'project'", "kind TEXT NOT NULL DEFAULT ''", "conversation_id TEXT NOT NULL DEFAULT ''", "read_only INTEGER NOT NULL DEFAULT 0", "persist INTEGER NOT NULL DEFAULT 0", "activity_at TEXT NOT NULL DEFAULT ''"},
		"handoffs": {"headline TEXT NOT NULL DEFAULT ''"},
		"memories": {"task_id TEXT NOT NULL DEFAULT ''", "source TEXT NOT NULL DEFAULT ''", "source_task_id TEXT NOT NULL DEFAULT ''", "evidence TEXT NOT NULL DEFAULT ''", "replaces_id TEXT NOT NULL DEFAULT ''", "content_key TEXT NOT NULL DEFAULT ''", "search_text TEXT NOT NULL DEFAULT ''", "conversation_id TEXT NOT NULL DEFAULT ''", "access_count INTEGER NOT NULL DEFAULT 0", "last_accessed_at DATETIME", "aliases_json TEXT NOT NULL DEFAULT '[]'", "source_environment TEXT NOT NULL DEFAULT ''", "helpful_count INTEGER NOT NULL DEFAULT 0",
			`summary TEXT NOT NULL DEFAULT '' CHECK(length(summary)<=120)`,
			`pin_tier TEXT NOT NULL DEFAULT '' CHECK(pin_tier IN ('','title','summary') AND (pin_tier='' OR (scope='employee' AND employee_id<>'' AND verification IN ('recorded','validated'))))`,
		},
		"employees": {"avatar TEXT NOT NULL DEFAULT '🤖'", "auto_compact INTEGER NOT NULL DEFAULT 1", "compact_threshold INTEGER NOT NULL DEFAULT 75", "tool_capabilities TEXT NOT NULL DEFAULT 'null'", "service_tier TEXT NOT NULL DEFAULT 'auto'", "disabled INTEGER NOT NULL DEFAULT 0", "dispatch_focus TEXT NOT NULL DEFAULT ''", "fallback_employee_id TEXT REFERENCES employees(id) ON DELETE SET NULL CHECK (fallback_employee_id <> id)", "fallback_provider_id TEXT NOT NULL DEFAULT ''", "fallback_model_id TEXT NOT NULL DEFAULT ''", "fallback_thinking_level TEXT NOT NULL DEFAULT ''", "fallback_fast_mode INTEGER NOT NULL DEFAULT 0"},
	}
	for table, definitions := range columns {
		rows, e := tx.Query(`PRAGMA table_info(` + table + `)`)
		if e != nil {
			return e
		}
		existing := map[string]bool{}
		for rows.Next() {
			var n int
			var name, typ string
			var notnull, pk int
			var d sql.NullString
			if e = rows.Scan(&n, &name, &typ, &notnull, &d, &pk); e != nil {
				rows.Close()
				return e
			}
			existing[name] = true
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		for _, definition := range definitions {
			var name string
			fmt.Sscan(definition, &name)
			if !existing[name] {
				if _, e = tx.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + definition); e != nil {
					return e
				}
			}
		}
	}
	_, err = tx.Exec(memoryPolicySchema + memoryFeedbackSchema + `
 CREATE INDEX IF NOT EXISTS ix_memory_boundary ON events(id DESC,task_id) WHERE type='memory_boundary';
 CREATE TABLE IF NOT EXISTS memory_revisions (memory_id TEXT NOT NULL, revision INTEGER NOT NULL, snapshot_json TEXT NOT NULL, PRIMARY KEY(memory_id,revision), FOREIGN KEY(memory_id) REFERENCES memories(id));
 CREATE TABLE IF NOT EXISTS memory_editors (
   memory_id TEXT NOT NULL, revision INTEGER NOT NULL, editor_type TEXT NOT NULL CHECK(editor_type IN ('user','bot')), employee_id TEXT NOT NULL,
   PRIMARY KEY(memory_id,revision), FOREIGN KEY(memory_id,revision) REFERENCES memory_revisions(memory_id,revision) ON DELETE CASCADE
 );
 CREATE TABLE IF NOT EXISTS handoff_revisions (task_id TEXT NOT NULL, revision INTEGER NOT NULL, snapshot_json TEXT NOT NULL, PRIMARY KEY(task_id,revision), FOREIGN KEY(task_id) REFERENCES tasks(id));
 CREATE TABLE IF NOT EXISTS skills (id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id), employee_id TEXT NOT NULL REFERENCES employees(id), name TEXT NOT NULL, description TEXT NOT NULL, body TEXT NOT NULL, revision INTEGER NOT NULL, active INTEGER NOT NULL, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL, UNIQUE(project_id,employee_id,name));
 CREATE TABLE IF NOT EXISTS skill_revisions (skill_id TEXT NOT NULL REFERENCES skills(id), revision INTEGER NOT NULL, snapshot_json TEXT NOT NULL, PRIMARY KEY(skill_id,revision));
 CREATE TABLE IF NOT EXISTS task_controls (task_id TEXT PRIMARY KEY REFERENCES tasks(id), revision INTEGER NOT NULL DEFAULT 1, user_interrupted INTEGER NOT NULL DEFAULT 0, dispatch_paused INTEGER NOT NULL DEFAULT 0, reason TEXT NOT NULL DEFAULT '', blocked_by TEXT NOT NULL DEFAULT '', retry_of TEXT NOT NULL DEFAULT '', replacement_task_id TEXT NOT NULL DEFAULT '');
 CREATE INDEX IF NOT EXISTS ix_memories_employee_core ON memories(employee_id,pin_tier,created_at,id)
 WHERE scope='employee' AND verification IN ('recorded','validated') AND pin_tier<>'';
 CREATE INDEX IF NOT EXISTS ix_memory_key ON memories(scope,project_id,employee_id,task_id,content_key);
 CREATE TABLE IF NOT EXISTS conversations (id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id), title TEXT NOT NULL DEFAULT '', title_source TEXT NOT NULL DEFAULT 'default', archived INTEGER NOT NULL DEFAULT 0, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL);
 CREATE INDEX IF NOT EXISTS ix_conversations_project ON conversations(project_id, archived, updated_at);
 CREATE TABLE IF NOT EXISTS conversation_model_settings (conversation_id TEXT PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE, models_json TEXT NOT NULL DEFAULT '{}', revision INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS task_model_snapshots (task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE, selection_json TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS steer_messages (id TEXT PRIMARY KEY, task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE, message TEXT NOT NULL, status TEXT NOT NULL, run_id TEXT NOT NULL DEFAULT '', created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL);
 CREATE TABLE IF NOT EXISTS steer_recipients (root_steer_id TEXT NOT NULL REFERENCES steer_messages(id) ON DELETE CASCADE, child_steer_id TEXT PRIMARY KEY REFERENCES steer_messages(id) ON DELETE CASCADE, task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE, employee_id TEXT NOT NULL, UNIQUE(root_steer_id,task_id));
 CREATE INDEX IF NOT EXISTS ix_steer_recipients_root ON steer_recipients(root_steer_id);
 CREATE INDEX IF NOT EXISTS ix_steer_task_status ON steer_messages(task_id,status,created_at);
 CREATE INDEX IF NOT EXISTS ix_tasks_conversation ON tasks(conversation_id, created_at);
 CREATE INDEX IF NOT EXISTS ix_tasks_active ON tasks(id) WHERE status IN ('pending','running');
 CREATE INDEX IF NOT EXISTS ix_tasks_root_page ON tasks(project_id,conversation_id,channel,created_at,id) WHERE parent_id='';
 `)
	if err != nil {
		return err
	}
	if err = migrateTaskActivity(tx); err != nil {
		return err
	}
	if _, err = tx.Exec(verificationSchema); err != nil {
		return err
	}
	if _, err = tx.Exec(attachmentSchema); err != nil {
		return err
	}
	if err = migrateAttachmentWorkspacePath(tx); err != nil {
		return err
	}
	if version < 2 {
		// Re-scope only the known legacy seeds; never rewrite user content.
		if _, err = tx.Exec(`UPDATE memories SET scope='project', project_id='proj_botsteam', revision=revision+1 WHERE id='mem_global_arch' AND scope='global'; UPDATE memories SET project_id='proj_botsteam', revision=revision+1 WHERE id IN ('mem_role_backend','mem_role_frontend','mem_role_reviewer') AND project_id=''; PRAGMA user_version=2`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) snapshotLegacyMemories() error {
	rows, err := s.db.Query(`SELECT ` + memoryColumns + ` FROM memories WHERE NOT EXISTS (SELECT 1 FROM memory_revisions r WHERE r.memory_id=memories.id AND r.revision=memories.revision)`)
	if err != nil {
		return err
	}
	var all []memorySnapshot
	for rows.Next() {
		m, e := scanMemory(rows)
		if e != nil {
			rows.Close()
			return e
		}
		data, e := json.Marshal(m)
		if e != nil {
			rows.Close()
			return e
		}
		all = append(all, memorySnapshot{m.ID, m.Revision, string(data)})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, m := range all {
		if _, err = s.db.Exec(`INSERT OR IGNORE INTO memory_revisions VALUES(?,?,?)`, m.id, m.revision, m.data); err != nil {
			return err
		}
	}
	return nil
}

type memorySnapshot struct {
	id       string
	revision int
	data     string
}
