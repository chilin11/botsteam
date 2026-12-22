package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"botsteam/internal/core"
)

var (
	ErrLoopConflict = errors.New("loop changed or is not ready; reload before scheduling")
	ErrLoopNotFound = errors.New("loop job not found")
)

func (s *Store) migrateLoopJobs() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`
CREATE TABLE IF NOT EXISTS loop_jobs (
 id TEXT PRIMARY KEY,
 project_id TEXT NOT NULL REFERENCES projects(id),
 conversation_id TEXT NOT NULL UNIQUE REFERENCES conversations(id),
 config_json TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('active','paused','completed','exhausted')),
 runs INTEGER NOT NULL DEFAULT 0 CHECK(runs>=0),
 current_task_id TEXT NOT NULL DEFAULT '',
 last_task_id TEXT NOT NULL DEFAULT '',
 last_outcome TEXT NOT NULL DEFAULT '',
 last_error TEXT NOT NULL DEFAULT '',
 attention_task_id TEXT NOT NULL DEFAULT '',
 next_run_at DATETIME NOT NULL,
 created_at DATETIME NOT NULL,
 updated_at DATETIME NOT NULL,
 revision INTEGER NOT NULL CHECK(revision>0)
);
CREATE INDEX IF NOT EXISTS ix_loop_jobs_project ON loop_jobs(project_id,created_at);
CREATE INDEX IF NOT EXISTS ix_loop_jobs_schedule ON loop_jobs(status,current_task_id,next_run_at);
CREATE TABLE IF NOT EXISTS loop_job_runs (
 loop_id TEXT NOT NULL REFERENCES loop_jobs(id),
 task_id TEXT NOT NULL UNIQUE REFERENCES tasks(id),
 iteration INTEGER NOT NULL CHECK(iteration>0),
 PRIMARY KEY(loop_id,iteration)
);`)
	if err != nil {
		return err
	}
	var exists int
	if err := tx.QueryRow(`SELECT count(*) FROM pragma_table_info('loop_jobs') WHERE name='attention_task_id'`).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		if _, err := tx.Exec(`ALTER TABLE loop_jobs ADD COLUMN attention_task_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if err := tx.QueryRow(`SELECT count(*) FROM pragma_table_info('loop_jobs') WHERE name='tokens_used'`).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		if _, err := tx.Exec(`ALTER TABLE loop_jobs ADD COLUMN tokens_used INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func validLoopStatus(status string) bool {
	return status == "active" || status == "paused" || status == "completed" || status == "exhausted"
}

// ValidateLoopJob validates configuration, not live project/roster availability.
// Count has no arbitrary upper bound; interval is bounded only by Duration's
// representation, so seconds cannot wrap when converted to nanoseconds.
func ValidateLoopJob(j *core.LoopJob) error {
	if j == nil || j.ProjectID == "" || j.EmployeeID == "" {
		return errors.New("loop project and Bot required")
	}
	if strings.TrimSpace(j.Goal) == "" || len(j.Goal) > 256*1024 || len(j.Criteria) > 4096 || len(j.Title) > 4096 {
		return errors.New("loop requires a task and bounded optional completion criteria")
	}
	switch j.Mode {
	case "count":
		if j.MaxRuns < 1 || j.IntervalSeconds < 0 {
			return errors.New("count loop requires positive max_runs and nonnegative interval_seconds")
		}
	case "interval":
		if j.MaxRuns < 0 || j.Interval() == 0 {
			return errors.New("interval loop requires nonnegative max_runs and representable interval_seconds >= 60")
		}
	default:
		return errors.New("loop mode must be count or interval")
	}
	if j.EndsAt != nil && j.EndsAt.IsZero() || len(j.CreatedByTaskID) > 128 {
		return errors.New("invalid loop end time or creator")
	}
	if j.MaxTokens < 0 || j.MaxTokens > core.MaxLoopTokens {
		return errors.New("loop usage limit must be a positive number of tokens, or 0 for none")
	}
	if j.Status != "" && !validLoopStatus(j.Status) {
		return errors.New("invalid loop status")
	}
	wantMode := core.ModeDirect
	if j.Workflow != nil {
		wantMode = core.ModeLeader
		if err := ValidateWorkflow(j.Workflow); err != nil {
			return err
		}
		if j.WorkflowID != "" && j.WorkflowID != j.Workflow.ID {
			return errors.New("loop workflow ID does not match its snapshot")
		}
	} else if j.WorkflowID != "" {
		return errors.New("loop workflow requires a frozen snapshot")
	}
	if j.RunMode != wantMode {
		return errors.New("loop execution mode must match its frozen workflow")
	}
	return j.Workspace.Validate()
}

const loopJobColumns = `id,project_id,conversation_id,config_json,status,runs,current_task_id,last_task_id,last_outcome,last_error,attention_task_id,next_run_at,created_at,updated_at,revision,tokens_used`

func scanLoopJob(row scanner) (*core.LoopJob, error) {
	var j, config core.LoopJob
	var raw string
	if err := row.Scan(&j.ID, &j.ProjectID, &j.ConversationID, &raw, &j.Status, &j.Runs, &j.CurrentTaskID, &j.LastTaskID, &j.LastOutcome, &j.LastError, &j.AttentionTaskID, &j.NextRunAt, &j.CreatedAt, &j.UpdatedAt, &j.Revision, &j.TokensUsed); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		return nil, fmt.Errorf("loop configuration: %w", err)
	}
	// Only configuration comes from JSON. Scheduling state always comes from
	// the transactionally updated columns, never the creation-time snapshot.
	j.Title, j.Goal, j.Criteria, j.EmployeeID = config.Title, config.Goal, config.Criteria, config.EmployeeID
	j.RunMode, j.Mode, j.MaxRuns, j.IntervalSeconds = config.RunMode, config.Mode, config.MaxRuns, config.IntervalSeconds
	j.RootPath, j.Workspace = config.RootPath, config.Workspace
	j.WorkflowID, j.Workflow = config.WorkflowID, config.Workflow
	j.EndsAt, j.MaxTokens, j.CreatedByTaskID = config.EndsAt, config.MaxTokens, config.CreatedByTaskID
	return &j, nil
}

func loopJobAt(ctx context.Context, q rowQuerier, id string) (*core.LoopJob, error) {
	j, err := scanLoopJob(q.QueryRowContext(ctx, `SELECT `+loopJobColumns+` FROM loop_jobs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return j, err
}

// CreateLoopJob atomically creates a private, manually titled conversation and
// an immutable plan. Caller-provided conversation IDs and scheduling counters
// are never accepted. The caller supplies the already-frozen execution target.
func (s *Store) CreateLoopJob(ctx context.Context, job *core.LoopJob) error {
	if err := ValidateLoopJob(job); err != nil {
		return err
	}
	j := *job
	if j.ID == "" {
		j.ID = core.NewID("loop")
	}
	if strings.TrimSpace(j.Title) == "" {
		j.Title = ConversationTitle(j.Goal)
	}
	if j.Status == "" {
		j.Status = "active"
	}
	if j.Workflow != nil {
		j.WorkflowID = j.Workflow.ID
	}
	j.CreatedAt = time.Now().UTC()
	j.UpdatedAt, j.Revision, j.Runs, j.TokensUsed = j.CreatedAt, 1, 0, 0
	j.CurrentTaskID, j.LastTaskID, j.LastOutcome, j.LastError, j.AttentionTaskID = "", "", "", "", ""

	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var project core.Project
	project.ID = j.ProjectID
	if err = tx.QueryRowContext(ctx, `SELECT root_path,mode,default_employee_id FROM projects WHERE id=?`, j.ProjectID).Scan(&project.RootPath, &project.Mode, &project.DefaultEmployeeID); err != nil {
		return fmt.Errorf("loop project: %w", err)
	}
	if core.IsDirectorylessProject(&project) {
		return errors.New("loop requires a project workspace")
	}
	if j.CreatedByTaskID != "" {
		if err := checkDispatchOwner(ctx, tx, j.CreatedByTaskID, j.ProjectID); err != nil {
			return err
		}
	}
	if err := checkLoopTargets(ctx, tx, &j); err != nil {
		return err
	}
	j.ConversationID, err = newConversationTx(ctx, tx, j.ProjectID, "Loop · "+ConversationTitle(j.Title), core.TitleSourceManual, j.CreatedAt)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(&j)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO loop_jobs (`+loopJobColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, j.ID, j.ProjectID, j.ConversationID, string(raw), j.Status, j.Runs, j.CurrentTaskID, j.LastTaskID, j.LastOutcome, j.LastError, j.AttentionTaskID, j.NextRunAt, j.CreatedAt, j.UpdatedAt, j.Revision, j.TokensUsed); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// Decode into a fresh object to detach caller-owned workspace/workflow pointers.
	var frozen core.LoopJob
	if err = json.Unmarshal(raw, &frozen); err != nil {
		return err
	}
	*job = frozen
	return nil
}

func (s *Store) GetLoopJob(ctx context.Context, id string) (*core.LoopJob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return loopJobAt(ctx, s.db, id)
}

func (s *Store) ListLoopJobs(ctx context.Context, projectID string) ([]core.LoopJob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+loopJobColumns+` FROM loop_jobs WHERE (?='' OR project_id=?) ORDER BY created_at,id`, projectID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []core.LoopJob{}
	for rows.Next() {
		j, err := scanLoopJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, *j)
	}
	return jobs, rows.Err()
}

func (s *Store) LoopJobForConversation(ctx context.Context, conversationID string) (*core.LoopJob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	j, err := scanLoopJob(s.db.QueryRowContext(ctx, `SELECT `+loopJobColumns+` FROM loop_jobs WHERE conversation_id=?`, conversationID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return j, err
}

// UpdateLoopJob is a CAS of scheduling state only. Runs advance exclusively in
// StartLoopIteration; configuration stays frozen for the lifetime of the plan.
func (s *Store) UpdateLoopJob(ctx context.Context, job *core.LoopJob) error {
	if job == nil || job.ID == "" {
		return ErrLoopNotFound
	}
	if !validLoopStatus(job.Status) {
		return errors.New("invalid loop status")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	old, err := loopJobAt(ctx, tx, job.ID)
	if err != nil {
		return err
	}
	if old == nil {
		return ErrLoopNotFound
	}
	if old.Revision != job.Revision {
		return ErrLoopConflict
	}
	// Only resume is a new admission; settlement of live work must never
	// depend on the current roster. Always use the persisted targets.
	if old.Status == "paused" && job.Status == "active" {
		if err := checkLoopTargets(ctx, tx, old); err != nil {
			return err
		}
	}
	attention := job.AttentionTaskID
	if job.Status != "paused" {
		attention = ""
	}
	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx, `UPDATE loop_jobs SET status=?,current_task_id=?,last_task_id=?,last_outcome=?,last_error=?,attention_task_id=?,next_run_at=?,tokens_used=?,updated_at=?,revision=revision+1 WHERE id=? AND revision=?`, job.Status, job.CurrentTaskID, job.LastTaskID, job.LastOutcome, job.LastError, attention, job.NextRunAt, job.TokensUsed, now, job.ID, job.Revision)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrLoopConflict
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	job.Revision++
	job.UpdatedAt, job.AttentionTaskID = now, attention
	return nil
}

func checkLoopTargets(ctx context.Context, q rowQuerier, j *core.LoopJob) error {
	return checkExecutionTarget(ctx, q, j.ProjectID, j.RunMode, j.EmployeeID, j.Workflow)
}

// StartLoopIteration admits exactly one fresh root task using persisted config,
// then commits its audit receipt, run association and CAS together. Failed calls
// leave both caller objects and the database unchanged.
func (s *Store) StartLoopIteration(ctx context.Context, job *core.LoopJob, task *core.Task, now time.Time) error {
	if job == nil || job.ID == "" {
		return ErrLoopNotFound
	}
	if task == nil {
		return errors.New("loop task required")
	}
	now = now.UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	j, err := loopJobAt(ctx, tx, job.ID)
	if err != nil {
		return err
	}
	if j == nil {
		return ErrLoopNotFound
	}
	if j.Revision != job.Revision || j.Status != "active" || j.CurrentTaskID != "" || j.NextRunAt.After(now) || (j.Mode == "count" && j.Runs >= j.MaxRuns) || j.Runs == int(^uint(0)>>1) {
		return ErrLoopConflict
	}
	id := task.ID
	if id == "" {
		id = core.NewID("task")
	}
	t := core.Task{
		ID: id, ProjectID: j.ProjectID, Title: j.Title, Description: j.Goal,
		AssignedEmployeeID: j.EmployeeID, Mode: j.RunMode, Channel: core.ChannelProject,
		ConversationID: j.ConversationID, Status: core.TaskPending, CreatedAt: now,
		Loop: &core.LoopConfig{Criteria: j.Criteria, MaxRounds: 1, WorkflowID: j.WorkflowID, Workflow: j.Workflow, JobID: j.ID, Iteration: j.Runs + 1},
	}
	if err = checkLoopTargets(ctx, tx, j); err != nil {
		return err
	}
	if err = insertPendingTask(ctx, tx, &t, true); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO loop_job_runs(loop_id,task_id,iteration) VALUES(?,?,?)`, j.ID, t.ID, t.Loop.Iteration); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,'','task_created',?,?)`, t.ID, t.Title, now); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE loop_jobs SET runs=runs+1,current_task_id=?,next_run_at=?,updated_at=?,revision=revision+1 WHERE id=? AND revision=? AND status='active' AND current_task_id=''`, t.ID, time.Time{}, now, j.ID, j.Revision)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrLoopConflict
	}
	if err = s.commitEvents(ctx, tx, t.ID); err != nil {
		return err
	}
	j.Runs++
	j.CurrentTaskID, j.NextRunAt, j.UpdatedAt, j.Revision = t.ID, time.Time{}, now, j.Revision+1
	*job, *task = *j, t
	return nil
}

// LoopTaskOutcome returns the latest raw engine-written enum, without deriving
// success from task status or parsing a model reply.
func (s *Store) LoopTaskOutcome(ctx context.Context, taskID string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var outcome string
	err := s.db.QueryRowContext(ctx, `SELECT payload FROM events WHERE task_id=? AND type='loop_outcome' ORDER BY id DESC LIMIT 1`, taskID).Scan(&outcome)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return outcome, err
}

// RebaseLoopSchedules skips downtime rather than catching up missed interval
// runs. Count plans, future schedules and in-flight iterations are unchanged.
func (s *Store) RebaseLoopSchedules(ctx context.Context, now time.Time) error {
	now = now.UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT `+loopJobColumns+` FROM loop_jobs WHERE status='active' AND current_task_id=''`)
	if err != nil {
		return err
	}
	var due []core.LoopJob
	for rows.Next() {
		j, err := scanLoopJob(rows)
		if err != nil {
			rows.Close()
			return err
		}
		if j.Mode == "interval" && !j.NextRunAt.After(now) {
			if j.Interval() == 0 {
				rows.Close()
				return errors.New("invalid persisted loop interval")
			}
			due = append(due, *j)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, j := range due {
		if _, err = tx.ExecContext(ctx, `UPDATE loop_jobs SET next_run_at=?,updated_at=?,revision=revision+1 WHERE id=? AND revision=?`, now.Add(j.Interval()), now, j.ID, j.Revision); err != nil {
			return err
		}
	}
	return tx.Commit()
}
