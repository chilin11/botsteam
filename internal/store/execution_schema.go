package store

import "context"

func (s *Store) migrateExecutionBindings(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS execution_bindings (
 id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id),conversation_id TEXT,scope TEXT NOT NULL,
 kind TEXT NOT NULL CHECK(kind='managed_worktree'),generation INTEGER NOT NULL CHECK(generation>0),project_binding_revision INTEGER NOT NULL,
 repository_identity TEXT NOT NULL,repository_root TEXT NOT NULL,common_dir TEXT NOT NULL,canonical_root TEXT NOT NULL,worktree_identity TEXT NOT NULL DEFAULT '',
 base_commit TEXT NOT NULL,base_tree TEXT NOT NULL,base_branch TEXT NOT NULL DEFAULT '',observed_head TEXT NOT NULL DEFAULT '',workspace_rev INTEGER NOT NULL DEFAULT 0,
 state TEXT NOT NULL CHECK(state IN ('preparing','ready','leased','retained','removing','removed','quarantined')),
 lease_owner TEXT NOT NULL DEFAULT '',lease_purpose TEXT NOT NULL DEFAULT '',lease_epoch INTEGER NOT NULL DEFAULT 0,lease_expires_at INTEGER,
 revision INTEGER NOT NULL DEFAULT 1,last_error_code TEXT NOT NULL DEFAULT '',created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL,removed_at INTEGER,
 UNIQUE(project_id,scope),UNIQUE(project_id,conversation_id,generation),UNIQUE(id,generation)
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_execution_live_conversation ON execution_bindings(project_id,conversation_id) WHERE conversation_id IS NOT NULL AND state<>'removed';
CREATE UNIQUE INDEX IF NOT EXISTS ux_execution_live_root ON execution_bindings(canonical_root) WHERE state<>'removed';
CREATE UNIQUE INDEX IF NOT EXISTS ux_execution_live_identity ON execution_bindings(worktree_identity) WHERE worktree_identity<>'' AND state<>'removed';
CREATE INDEX IF NOT EXISTS ix_execution_reconcile ON execution_bindings(state,lease_expires_at);
CREATE TABLE IF NOT EXISTS conversation_execution (
 conversation_id TEXT PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,project_id TEXT NOT NULL REFERENCES projects(id),
 mode TEXT NOT NULL CHECK(mode IN ('shared','managed_worktree','closed')),binding_id TEXT,generation INTEGER NOT NULL DEFAULT 0,
 revision INTEGER NOT NULL DEFAULT 1,updated_at INTEGER NOT NULL,FOREIGN KEY(binding_id,generation) REFERENCES execution_bindings(id,generation),
 CHECK((binding_id IS NOT NULL AND mode='managed_worktree') OR (binding_id IS NULL AND generation=0 AND mode<>'managed_worktree'))
);
CREATE TABLE IF NOT EXISTS task_execution (
 task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,root_task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
 binding_id TEXT NOT NULL,generation INTEGER NOT NULL,selection_revision INTEGER NOT NULL,project_binding_revision INTEGER NOT NULL,
 FOREIGN KEY(binding_id,generation) REFERENCES execution_bindings(id,generation)
);
CREATE INDEX IF NOT EXISTS ix_task_execution_binding ON task_execution(binding_id,generation,root_task_id);
CREATE TABLE IF NOT EXISTS run_execution (
 run_id TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,task_id TEXT NOT NULL REFERENCES task_execution(task_id) ON DELETE CASCADE,
 binding_id TEXT NOT NULL,generation INTEGER NOT NULL,lease_epoch INTEGER NOT NULL,started_at INTEGER NOT NULL,released_at INTEGER,
 FOREIGN KEY(binding_id,generation) REFERENCES execution_bindings(id,generation)
);
CREATE INDEX IF NOT EXISTS ix_run_execution_active ON run_execution(binding_id,lease_epoch) WHERE released_at IS NULL;
CREATE TABLE IF NOT EXISTS execution_operations (
 id TEXT PRIMARY KEY,request_id TEXT UNIQUE,project_id TEXT NOT NULL,conversation_id TEXT,binding_id TEXT NOT NULL,generation INTEGER NOT NULL,
 action TEXT NOT NULL CHECK(action IN ('create','switch','setup','merge','branch','discard','reconcile','restore')),
 state TEXT NOT NULL CHECK(state IN ('preview','preparing','applying','committed','rejected','needs_reconciliation')),
 expected_revision INTEGER NOT NULL,lease_epoch INTEGER NOT NULL,request_digest TEXT NOT NULL,manifest_json TEXT NOT NULL,result_json TEXT NOT NULL DEFAULT '',
 error_code TEXT NOT NULL DEFAULT '',created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL,expires_at INTEGER NOT NULL,
 FOREIGN KEY(binding_id,generation) REFERENCES execution_bindings(id,generation)
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_execution_operation_busy ON execution_operations(binding_id) WHERE state IN ('preparing','applying','needs_reconciliation');
CREATE INDEX IF NOT EXISTS ix_execution_operations ON execution_operations(project_id,conversation_id,created_at);
CREATE TABLE IF NOT EXISTS execution_repository_leases (
 repository_identity TEXT PRIMARY KEY,operation_id TEXT REFERENCES execution_operations(id),lease_epoch INTEGER NOT NULL,revision INTEGER NOT NULL,expires_at INTEGER NOT NULL
);`)
	return err
}
