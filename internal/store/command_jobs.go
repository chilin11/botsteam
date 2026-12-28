package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrCommandJobNotFound = errors.New("command job not found")
	ErrCommandJobConflict = errors.New("command job state or revision changed")
)

const CommandJobTailLimit = 32 << 10

// CommandJobOwner is derived from authenticated host state, never tool JSON.
type CommandJobOwner struct {
	ProjectID, SessionKey, EmployeeID string
}

type CommandJob struct {
	ID              string
	Owner           CommandJobOwner
	TaskID          string
	RunID           string
	ToolCallID      string
	BindingRevision int64
	State           string
	StartedAt       *time.Time
	EndedAt         *time.Time
	ExitCode        *int
	Background      bool
	NotifyOnExit    bool
	Revision        int64
	Reason          string
	Tail            CommandJobTail
}

type CommandJobTail struct {
	Output    string
	Truncated bool
	Bytes     int
}

// MigrateCommandJobs runs during Store startup, before workers can register jobs.
func (s *Store) MigrateCommandJobs(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS command_jobs (
 id TEXT PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 session_key TEXT NOT NULL,
 employee_id TEXT NOT NULL,
 task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
 run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
 tool_call_id TEXT NOT NULL,
 binding_revision INTEGER NOT NULL,
 state TEXT NOT NULL CHECK (state IN ('foreground','background','exited','failed','stopped','unknown')),
 started_at DATETIME,
 ended_at DATETIME,
 exit_code INTEGER,
 background INTEGER NOT NULL DEFAULT 0,
 notify_on_exit INTEGER NOT NULL DEFAULT 0,
 revision INTEGER NOT NULL DEFAULT 1,
 reason TEXT NOT NULL DEFAULT '',
 output_tail TEXT NOT NULL DEFAULT '' CHECK (length(CAST(output_tail AS BLOB)) <= 32768),
 output_truncated INTEGER NOT NULL DEFAULT 0,
 output_bytes INTEGER NOT NULL DEFAULT 0,
 origin_ready INTEGER NOT NULL DEFAULT 0,
 origin_revoked INTEGER NOT NULL DEFAULT 0,
 UNIQUE(run_id,tool_call_id)
);
CREATE INDEX IF NOT EXISTS ix_command_jobs_output ON command_jobs(task_id,tool_call_id);
CREATE INDEX IF NOT EXISTS ix_command_jobs_project ON command_jobs(project_id,state);
CREATE INDEX IF NOT EXISTS ix_command_jobs_active ON command_jobs(task_id) WHERE state IN ('foreground','background');
CREATE TABLE IF NOT EXISTS command_job_cleanup_acks (
 job_id TEXT PRIMARY KEY REFERENCES command_jobs(id) ON DELETE CASCADE,
 acknowledged_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS command_job_deliveries (
 job_id TEXT NOT NULL REFERENCES command_jobs(id) ON DELETE CASCADE,
 exit_revision INTEGER NOT NULL,
 state TEXT NOT NULL CHECK (state IN ('pending','claimed','sending','delivered','delivery_unknown','cancelled')),
 continuation_id TEXT UNIQUE,
 PRIMARY KEY(job_id,exit_revision)
);
CREATE INDEX IF NOT EXISTS ix_command_job_delivery_pending ON command_job_deliveries(state,job_id);`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

const commandJobFields = `id,project_id,session_key,employee_id,task_id,run_id,tool_call_id,binding_revision,state,
started_at,ended_at,exit_code,background,notify_on_exit,revision,reason,output_tail,output_truncated,output_bytes`

func scanCommandJob(row interface{ Scan(...any) error }) (CommandJob, error) {
	var j CommandJob
	err := row.Scan(&j.ID, &j.Owner.ProjectID, &j.Owner.SessionKey, &j.Owner.EmployeeID, &j.TaskID, &j.RunID, &j.ToolCallID,
		&j.BindingRevision, &j.State, &j.StartedAt, &j.EndedAt, &j.ExitCode, &j.Background, &j.NotifyOnExit,
		&j.Revision, &j.Reason, &j.Tail.Output, &j.Tail.Truncated, &j.Tail.Bytes)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrCommandJobNotFound
	}
	return j, err
}

func (s *Store) CommandJob(ctx context.Context, id string, owner CommandJobOwner) (CommandJob, error) {
	return scanCommandJob(s.db.QueryRowContext(ctx, `SELECT `+commandJobFields+` FROM command_jobs
WHERE id=? AND project_id=? AND session_key=? AND employee_id=?`, id, owner.ProjectID, owner.SessionKey, owner.EmployeeID))
}

// CommandJobForTask is for authenticated workbench routes after task authorization.
func (s *Store) CommandJobForTask(ctx context.Context, taskID, jobID string) (CommandJob, error) {
	return scanCommandJob(s.db.QueryRowContext(ctx, `SELECT `+commandJobFields+` FROM command_jobs WHERE task_id=? AND id=?`, taskID, jobID))
}

func (s *Store) CommandJobForOutput(ctx context.Context, taskID, toolCallID string) (CommandJob, error) {
	return scanCommandJob(s.db.QueryRowContext(ctx, `SELECT `+commandJobFields+` FROM command_jobs
WHERE task_id=? AND tool_call_id=? ORDER BY started_at DESC,id DESC LIMIT 1`, taskID, toolCallID))
}

// ReserveCommandJob prevents a replay of a call from launching a second OS process.
// A crash before StartedAt is written cannot prove that the child never started.
func (s *Store) ReserveCommandJob(ctx context.Context, j CommandJob) error {
	if j.ID == "" || j.Owner.SessionKey == "" || j.ToolCallID == "" {
		return ErrCommandJobConflict
	}
	return oneCommandJob(s.db.ExecContext(ctx, `INSERT INTO command_jobs
(id,project_id,session_key,employee_id,task_id,run_id,tool_call_id,binding_revision,state)
SELECT ?,t.project_id,?,r.employee_id,t.id,r.id,?,?,'foreground' FROM tasks t JOIN runs r ON r.task_id=t.id
WHERE t.id=? AND t.project_id=? AND r.id=? AND r.employee_id=? AND r.status IN ('starting','running')
AND NOT EXISTS(SELECT 1 FROM task_controls c WHERE c.task_id=t.id AND c.user_interrupted=1)
AND ?=COALESCE((SELECT p.binding_revision FROM project_permissions p WHERE p.project_id=t.project_id),0)
ON CONFLICT(run_id,tool_call_id) DO NOTHING`, j.ID, j.Owner.SessionKey, j.ToolCallID, j.BindingRevision, j.TaskID, j.Owner.ProjectID, j.RunID, j.Owner.EmployeeID, j.BindingRevision))
}

func oneCommandJob(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrCommandJobConflict
	}
	return nil
}

func (s *Store) StartCommandJob(ctx context.Context, id string, started time.Time) error {
	return oneCommandJob(s.db.ExecContext(ctx, `UPDATE command_jobs SET started_at=? WHERE id=? AND state='foreground' AND started_at IS NULL`, started.UTC(), id))
}

func (s *Store) updateCommandJob(ctx context.Context, query string, args ...any) (CommandJob, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CommandJob{}, err
	}
	defer tx.Rollback()
	j, err := scanCommandJob(tx.QueryRowContext(ctx, query, args...))
	if err == nil {
		err = tx.Commit()
	}
	return j, err
}

func (s *Store) DetachCommandJob(ctx context.Context, id string) (CommandJob, error) {
	return s.updateCommandJob(ctx, `UPDATE command_jobs SET state='background',background=1,revision=revision+1
WHERE id=? AND state='foreground' AND started_at IS NOT NULL AND `+commandJobOriginValid+` RETURNING `+commandJobFields, id)
}

func (s *Store) CheckpointCommandJob(ctx context.Context, id string, tail CommandJobTail) error {
	return oneCommandJob(s.db.ExecContext(ctx, `UPDATE command_jobs SET output_tail=?,output_truncated=?,output_bytes=?
WHERE id=? AND state IN ('foreground','background')`, tail.Output, tail.Truncated, tail.Bytes, id))
}

func commandJobFinalState(st string) bool {
	return st == "exited" || st == "failed" || st == "stopped" || st == "unknown"
}

// Current durable stop and workspace fences are checked at enqueue, claim and
// send. Readiness additionally requires the engine's post-cleanup hook.
const commandJobOriginValid = `origin_revoked=0
AND NOT EXISTS(SELECT 1 FROM task_controls c WHERE c.task_id=command_jobs.task_id AND c.user_interrupted=1)
AND NOT EXISTS(SELECT 1 FROM tasks t WHERE t.id=command_jobs.task_id AND t.status IN ('cancelled','interrupted'))
AND binding_revision=COALESCE((SELECT p.binding_revision FROM project_permissions p WHERE p.project_id=command_jobs.project_id),0)`

func (s *Store) FinishCommandJob(ctx context.Context, id, state, reason string, code *int, tail CommandJobTail, natural bool) (CommandJob, error) {
	if !commandJobFinalState(state) || (natural && (state != "exited" && state != "failed" || code == nil)) || (!natural && code != nil) {
		return CommandJob{}, ErrCommandJobConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CommandJob{}, err
	}
	defer tx.Rollback()
	j, err := scanCommandJob(tx.QueryRowContext(ctx, `UPDATE command_jobs SET state=?,reason=?,ended_at=?,exit_code=?,
output_tail=?,output_truncated=?,output_bytes=?,revision=revision+1 WHERE id=? AND state IN ('foreground','background')
RETURNING `+commandJobFields, state, reason, time.Now().UTC(), code, tail.Output, tail.Truncated, tail.Bytes, id))
	if err != nil {
		return CommandJob{}, err
	}
	if natural && j.NotifyOnExit && j.Background {
		_, err = tx.ExecContext(ctx, `INSERT INTO command_job_deliveries(job_id,exit_revision,state)
SELECT id,revision,'pending' FROM command_jobs WHERE id=? AND `+commandJobOriginValid, id)
		if err != nil {
			return CommandJob{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return CommandJob{}, err
	}
	return j, nil
}

// CompareSetCommandJobNotify is an internal primitive; the API must also check
// that the target runtime supports verified host-tool-result continuation.
func (s *Store) CompareSetCommandJobNotify(ctx context.Context, id string, owner CommandJobOwner, revision int64, value bool) (CommandJob, error) {
	j, err := s.updateCommandJob(ctx, `UPDATE command_jobs SET notify_on_exit=?,revision=revision+1
WHERE id=? AND project_id=? AND session_key=? AND employee_id=? AND state='background' AND revision=? AND `+commandJobOriginValid+`
RETURNING `+commandJobFields, value, id, owner.ProjectID, owner.SessionKey, owner.EmployeeID, revision)
	if errors.Is(err, ErrCommandJobNotFound) {
		if _, lookupErr := s.CommandJob(ctx, id, owner); lookupErr != nil {
			return CommandJob{}, lookupErr
		}
		return CommandJob{}, ErrCommandJobConflict
	}
	return j, err
}

// AcknowledgeCommandJobCleanup clears only the quarantine, not the unknown
// execution outcome. The externally verified acknowledgement and its event
// commit together; no PID is signalled and no exit code or replay is invented.
func (s *Store) AcknowledgeCommandJobCleanup(ctx context.Context, taskID, jobID string, revision int64) (CommandJob, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CommandJob{}, err
	}
	defer tx.Rollback()
	job, err := scanCommandJob(tx.QueryRowContext(ctx, `UPDATE command_jobs SET revision=revision+1,origin_revoked=1
WHERE task_id=? AND id=? AND revision=? AND state='unknown' AND ended_at IS NOT NULL
AND NOT EXISTS(SELECT 1 FROM command_job_cleanup_acks WHERE job_id=command_jobs.id)
AND EXISTS(SELECT 1 FROM runs r WHERE r.id=command_jobs.run_id AND r.finished_at IS NOT NULL)
AND EXISTS(SELECT 1 FROM tasks t WHERE t.id=command_jobs.task_id AND t.status IN ('completed','failed','cancelled','interrupted'))
RETURNING `+commandJobFields, taskID, jobID, revision))
	if errors.Is(err, ErrCommandJobNotFound) {
		return CommandJob{}, ErrCommandJobConflict
	}
	if err != nil {
		return CommandJob{}, err
	}
	now := time.Now().UTC()
	if _, err = tx.ExecContext(ctx, `INSERT INTO command_job_cleanup_acks(job_id,acknowledged_at) VALUES(?,?)`, job.ID, now); err != nil {
		return CommandJob{}, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE command_job_deliveries SET state='cancelled' WHERE job_id=? AND state IN ('pending','claimed')`, job.ID); err != nil {
		return CommandJob{}, err
	}
	payload, _ := json.Marshal(map[string]any{"job_id": job.ID, "revision": job.Revision, "state": job.State, "cleanup": "externally_acknowledged", "engine_verified": false})
	if _, err = tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,?,'command_job_cleanup_acknowledged',?,?)`, job.TaskID, job.RunID, string(payload), now); err != nil {
		return CommandJob{}, err
	}
	return job, s.commitEvents(ctx, tx, job.TaskID)
}

const commandJobNeedsCleanupAck = `j.state='unknown' AND NOT EXISTS(SELECT 1 FROM command_job_cleanup_acks WHERE job_id=j.id)`

// CommandJobCleanupRef exposes only what the workbench needs to identify an
// unresolved job, including when the crash happened before any tool receipt.
// Do not return command arguments or output on this project-level route.
type CommandJobCleanupRef struct {
	JobID    string `json:"job_id"`
	TaskID   string `json:"task_id"`
	Revision int64  `json:"revision"`
	Reason   string `json:"reason"`
}

func (s *Store) CommandJobsAwaitingCleanup(ctx context.Context, projectID string) ([]CommandJobCleanupRef, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT j.id,j.task_id,j.revision,j.reason FROM command_jobs j WHERE j.project_id=? AND `+commandJobNeedsCleanupAck+` ORDER BY j.ended_at,j.id LIMIT 100`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CommandJobCleanupRef{}
	for rows.Next() {
		var job CommandJobCleanupRef
		if err := rows.Scan(&job.JobID, &job.TaskID, &job.Revision, &job.Reason); err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

// HasActiveCommandJobs is for the rebind fence: a lost supervisor still blocks
// until the user verifies cleanup, but an acknowledged job never blocks again.
func (s *Store) HasActiveCommandJobs(ctx context.Context, projectID string) (bool, error) {
	var live bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM command_jobs j WHERE j.project_id=? AND
(j.state IN ('foreground','background') OR (`+commandJobNeedsCleanupAck+`)))`, projectID).Scan(&live)
	return live, err
}

// CommandLogActive rechecks a transient log's durable origin without loading
// the command tail, input prompt, or any log reference into SQLite.
func (s *Store) CommandLogActive(ctx context.Context, jobID, taskID, runID, projectID, employeeID, conversationID string, revision int64) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM command_jobs j JOIN tasks t ON t.id=j.task_id JOIN runs r ON r.id=j.run_id AND r.task_id=t.id
 WHERE j.id=? AND j.task_id=? AND j.run_id=? AND j.project_id=? AND j.employee_id=? AND t.conversation_id=? AND j.binding_revision=?
 AND t.project_id=j.project_id AND r.employee_id=j.employee_id AND t.assigned_employee_id=j.employee_id
 AND t.status='running' AND r.status IN ('starting','running') AND r.finished_at IS NULL
 AND j.origin_revoked=0 AND j.tool_call_id<>'' AND j.ended_at IS NOT NULL AND j.state IN ('exited','failed','stopped')
 AND j.binding_revision=COALESCE((SELECT binding_revision FROM project_permissions WHERE project_id=j.project_id),0)
 AND r.id=(SELECT id FROM runs WHERE task_id=t.id ORDER BY started_at DESC,id DESC LIMIT 1)
 AND NOT EXISTS (SELECT 1 FROM task_controls c WHERE c.task_id=t.id AND c.user_interrupted=1))`, jobID, taskID, runID, projectID, employeeID, conversationID, revision).Scan(&ok)
	return ok, err
}
