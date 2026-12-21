package store

import "context"

// ReviewBefore is independent of the formal after snapshot, which cannot
// exist yet when the coordinator first yields to its delegated tasks.
func (s *Store) ReviewBefore(ctx context.Context, id string) (TurnBoundary, error) {
	var b TurnBoundary
	err := s.db.QueryRowContext(ctx, `SELECT tree_oid,binding,identity,head,idx FROM turn_boundaries WHERE task_id=? AND stage='before'`, id).Scan(&b.Tree, &b.Binding, &b.Identity, &b.Head, &b.Index)
	return b, err
}

// Include attempted and unconfirmed writes even when no delivery was emitted
// (notably the yielding parent). A live sibling is not a settled receipt.
func (s *Store) ReviewActivity(ctx context.Context, project, parent, gate string) (busy, writes bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE project_id=? AND id NOT IN (?,?) AND status IN ('pending','running')) OR
 EXISTS(SELECT 1 FROM runs r JOIN tasks t ON r.task_id=t.id WHERE t.project_id=? AND t.id<>? AND r.finished_at IS NULL AND r.status IN ('starting','running')) OR
 EXISTS(SELECT 1 FROM command_jobs j WHERE j.state IN ('foreground','background') OR (`+commandJobNeedsCleanupAck+`)),
 EXISTS(SELECT 1 FROM native_publications WHERE root_id=?) OR EXISTS(
 SELECT 1 FROM tasks t JOIN events e ON t.id=e.task_id WHERE (t.id=? OR t.parent_id=?) AND
 e.type IN ('tool_execution_start','tool_execution_end') AND CASE WHEN json_valid(e.payload) THEN
 lower(json_extract(e.payload,'$.toolName')) IN ('write','edit','shell','bash','powershell','plugin_call') OR json_extract(e.payload,'$.outcomeUnconfirmed')=1 ELSE 1 END)`, project, parent, gate, project, gate, parent, parent, parent).Scan(&busy, &writes)
	return
}
