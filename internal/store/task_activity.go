package store

import "database/sql"

// Only durable work moves a chat. Recompute on deletion and reassignment too:
// a monotonic high-water mark would retain activity from removed work.
const derivedTaskActivity = `max(tasks.created_at,tasks.updated_at,
 coalesce((SELECT max(coalesce(r.finished_at,r.started_at)) FROM runs r WHERE r.task_id=tasks.id),''),
 coalesce((SELECT max(m.created_at) FROM steer_messages m WHERE m.task_id=tasks.id),''))`

func migrateTaskActivity(tx *sql.Tx) error {
	_, err := tx.Exec(`
 CREATE TRIGGER IF NOT EXISTS activity_task_insert AFTER INSERT ON tasks BEGIN
 UPDATE tasks SET activity_at=` + derivedTaskActivity + ` WHERE id=NEW.id; END;
 CREATE TRIGGER IF NOT EXISTS activity_task_update AFTER UPDATE OF created_at,updated_at ON tasks BEGIN
 UPDATE tasks SET activity_at=` + derivedTaskActivity + ` WHERE id=NEW.id; END;
 UPDATE tasks SET activity_at=` + derivedTaskActivity + ` WHERE activity_at='';
 CREATE INDEX IF NOT EXISTS ix_tasks_activity ON tasks(conversation_id,activity_at DESC,project_id,channel);
 CREATE INDEX IF NOT EXISTS ix_tasks_direct_activity ON tasks(project_id,assigned_employee_id,activity_at DESC)
 WHERE channel='direct' AND parent_id='' AND conversation_id='' AND mode='direct';`)
	if err != nil {
		return err
	}
	for table, columns := range map[string]string{"runs": "task_id,started_at,finished_at", "steer_messages": "task_id,created_at"} {
		prefix := "CREATE TRIGGER IF NOT EXISTS activity_" + table
		refresh := ` BEGIN UPDATE tasks SET activity_at=` + derivedTaskActivity + ` WHERE id`
		_, err = tx.Exec(prefix + `_insert AFTER INSERT ON ` + table + refresh + `=NEW.task_id; END;` +
			prefix + `_update AFTER UPDATE OF ` + columns + ` ON ` + table + refresh + ` IN (OLD.task_id,NEW.task_id); END;` +
			prefix + `_delete AFTER DELETE ON ` + table + refresh + `=OLD.task_id; END;`)
		if err != nil {
			return err
		}
	}
	return nil
}
