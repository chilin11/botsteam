package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

func loopJobStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "loops.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	loopJobSQL(t, s, `UPDATE employees SET provider_id='offline',model_id='fixture'`)
	return s, path
}

func loopJobPlan() *core.LoopJob {
	return &core.LoopJob{
		ProjectID: "proj_botsteam", Goal: "Ship the requested change", Criteria: "All checks pass",
		EmployeeID: "bot_frontend", RunMode: core.ModeDirect, Mode: "count", MaxRuns: 137,
		Status: "active", RootPath: "/frozen/project", NextRunAt: time.Now().UTC().Add(-time.Minute),
	}
}

func loopJobCreate(t *testing.T, s *Store, j *core.LoopJob) *core.LoopJob {
	t.Helper()
	if err := s.CreateLoopJob(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	return j
}

func loopJobGet(t *testing.T, s *Store, id string) *core.LoopJob {
	t.Helper()
	j, err := s.GetLoopJob(context.Background(), id)
	if err != nil || j == nil {
		t.Fatalf("get loop %s: %+v %v", id, j, err)
	}
	return j
}

func loopJobSQL(t *testing.T, s *Store, query string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func loopJobCount(t *testing.T, s *Store, table string, want int) {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != want {
		t.Fatalf("%s count=%d want=%d: %v", table, n, want, err)
	}
}

func TestLoopJobValidation(t *testing.T) {
	const maxSeconds = int64(1<<63-1) / int64(time.Second)
	for _, runs := range []int{4, 137, int(^uint(0) >> 1)} {
		j := loopJobPlan()
		j.MaxRuns = runs
		if err := ValidateLoopJob(j); err != nil {
			t.Fatalf("positive count %d rejected: %v", runs, err)
		}
	}
	for _, seconds := range []int{60, 3600, int(maxSeconds)} {
		j := loopJobPlan()
		j.Mode, j.MaxRuns, j.IntervalSeconds = "interval", 0, seconds
		if err := ValidateLoopJob(j); err != nil || j.Interval() != time.Duration(seconds)*time.Second {
			t.Fatalf("interval %d: %v, duration %s", seconds, err, j.Interval())
		}
	}
	for _, criteria := range []string{"", " \n "} {
		j := loopJobPlan()
		j.Criteria = criteria
		if err := ValidateLoopJob(j); err != nil {
			t.Fatalf("optional criteria %q rejected: %v", criteria, err)
		}
	}
	invalid := map[string]func(*core.LoopJob){
		"zero count":     func(j *core.LoopJob) { j.MaxRuns = 0 },
		"negative count": func(j *core.LoopJob) { j.MaxRuns = -1 },
		"short interval": func(j *core.LoopJob) { j.Mode, j.MaxRuns, j.IntervalSeconds = "interval", 0, 59 },
		"zero interval":  func(j *core.LoopJob) { j.Mode, j.MaxRuns = "interval", 0 },
		"overflow":       func(j *core.LoopJob) { j.Mode, j.MaxRuns, j.IntervalSeconds = "interval", 0, int(maxSeconds+1) },
		"max int":        func(j *core.LoopJob) { j.Mode, j.MaxRuns, j.IntervalSeconds = "interval", 0, int(^uint(0)>>1) },
		"negative time":  func(j *core.LoopJob) { j.IntervalSeconds = -60 },
		"mode":           func(j *core.LoopJob) { j.Mode = "forever" },
		"run mode":       func(j *core.LoopJob) { j.RunMode = core.ModeLeader },
		"empty goal":     func(j *core.LoopJob) { j.Goal = " \n " },
		"long criteria":  func(j *core.LoopJob) { j.Criteria = strings.Repeat("x", 4097) },
		"status":         func(j *core.LoopJob) { j.Status = "running" },
		"no snapshot":    func(j *core.LoopJob) { j.WorkflowID = "wf_missing" },
	}
	if err := ValidateLoopJob(nil); err == nil {
		t.Fatal("nil plan accepted")
	}
	for name, mutate := range invalid {
		t.Run(name, func(t *testing.T) {
			j := loopJobPlan()
			mutate(j)
			if err := ValidateLoopJob(j); err == nil {
				t.Fatal("invalid plan accepted")
			}
			if (name == "overflow" || name == "max int") && j.Interval() != 0 {
				t.Fatal("overflow was converted to a duration")
			}
		})
	}
}

func TestLoopJobCreationRoundTripAndAtomicity(t *testing.T) {
	s, path := loopJobStore(t)
	ctx := context.Background()
	j := loopJobPlan()
	j.ConversationID, j.Runs, j.Revision, j.CurrentTaskID = "untrusted", 99, 999, "untrusted"
	loopJobCreate(t, s, j)
	if j.ID == "" || j.ConversationID == "untrusted" || j.ConversationID == "" || j.Revision != 1 || j.Runs != 0 || j.CurrentTaskID != "" || j.Title != ConversationTitle(j.Goal) || j.CreatedAt.IsZero() || j.UpdatedAt != j.CreatedAt {
		t.Fatalf("creation fields: %+v", j)
	}
	if got := loopJobGet(t, s, j.ID); !reflect.DeepEqual(got, j) || got.MaxRuns != 137 {
		t.Fatalf("round trip: %+v != %+v", got, j)
	}
	for _, project := range []string{"", j.ProjectID} {
		jobs, err := s.ListLoopJobs(ctx, project)
		if err != nil || len(jobs) != 1 || jobs[0].ID != j.ID {
			t.Fatalf("list %q: %+v %v", project, jobs, err)
		}
	}
	if jobs, err := s.ListLoopJobs(ctx, "other"); err != nil || len(jobs) != 0 {
		t.Fatalf("project filter: %+v %v", jobs, err)
	}
	if got, err := s.GetLoopJob(ctx, "missing"); err != nil || got != nil {
		t.Fatalf("missing: %+v %v", got, err)
	}
	if got, err := s.LoopJobForConversation(ctx, j.ConversationID); err != nil || got == nil || got.ID != j.ID {
		t.Fatalf("conversation lookup: %+v %v", got, err)
	}
	if got, err := s.LoopJobForConversation(ctx, "missing"); err != nil || got != nil {
		t.Fatalf("missing conversation: %+v %v", got, err)
	}
	// Duplicate IDs fail after creating the tentative conversation: both roll back.
	duplicate := loopJobPlan()
	duplicate.ID = j.ID
	if err := s.CreateLoopJob(ctx, duplicate); err == nil || duplicate.ConversationID != "" {
		t.Fatalf("duplicate accepted/mutated: %+v %v", duplicate, err)
	}
	loopJobCount(t, s, "conversations", 1)
	loopJobCount(t, s, "loop_jobs", 1)
	// Verify the additive migration leaves legacy positional INSERTs valid.
	loopJobSQL(t, s, `INSERT INTO tasks(id,project_id,title,assigned_employee_id,mode,status,created_at,updated_at) VALUES('legacy','proj_botsteam','legacy','bot_frontend','direct','completed',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`)
	loopJobSQL(t, s, `INSERT INTO task_loops VALUES('legacy','done',41)`)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := loopJobGet(t, reopened, j.ID); !reflect.DeepEqual(got, j) {
		t.Fatalf("reopen changed plan: %+v", got)
	}
	legacy, err := reopened.GetTask(ctx, "legacy")
	if err != nil || legacy == nil || legacy.Loop == nil || legacy.Loop.MaxRounds != 41 || legacy.Loop.JobID != "" || legacy.ConversationID == j.ConversationID {
		t.Fatalf("legacy migration: %+v %v", legacy, err)
	}
}

func TestLoopJobCreationChecksProjectBotsAndWorkflow(t *testing.T) {
	s, _ := loopJobStore(t)
	ctx := context.Background()
	directID := core.DirectorylessProjectID("bot_frontend")
	loopJobSQL(t, s, `INSERT INTO projects(id,name,root_path,mode,default_employee_id,created_at,updated_at) VALUES(?,'Chat','','direct','bot_frontend',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, directID)
	flow := func() *core.Workflow {
		return &core.Workflow{ID: "wf_0123456789abcdef", Name: "Check", Steps: []core.WorkflowStep{{Key: "check", EmployeeID: "bot_reviewer", Title: "Check"}}}
	}
	for name, mutate := range map[string]func(*core.LoopJob){
		"missing project": func(j *core.LoopJob) { j.ProjectID = "missing" },
		"directoryless":   func(j *core.LoopJob) { j.ProjectID = directID },
		"missing bot":     func(j *core.LoopJob) { j.EmployeeID = "missing" },
		"member gone": func(j *core.LoopJob) {
			j.RunMode, j.Workflow = core.ModeLeader, flow()
			j.Workflow.Steps[0].EmployeeID = "missing"
		},
		"leader member": func(j *core.LoopJob) {
			j.RunMode, j.Workflow = core.ModeLeader, flow()
			j.Workflow.Steps[0].EmployeeID = "bot_leader"
		},
		"bad DAG": func(j *core.LoopJob) {
			j.RunMode, j.Workflow = core.ModeLeader, flow()
			j.Workflow.Steps[0].DependsOn = []string{"missing"}
		},
		"mode mismatch": func(j *core.LoopJob) { j.Workflow = flow() },
		"ID mismatch": func(j *core.LoopJob) {
			j.RunMode, j.Workflow, j.WorkflowID = core.ModeLeader, flow(), "wf_other"
		},
	} {
		t.Run(name, func(t *testing.T) {
			j := loopJobPlan()
			mutate(j)
			if err := s.CreateLoopJob(ctx, j); err == nil {
				t.Fatal("invalid creation accepted")
			}
			loopJobCount(t, s, "loop_jobs", 0)
			loopJobCount(t, s, "conversations", 0)
		})
	}
}

func TestLoopJobPrivateConversationsAndLegacyPositiveRounds(t *testing.T) {
	s, _ := loopJobStore(t)
	ctx := context.Background()
	first := loopJobCreate(t, s, loopJobPlan())
	second := loopJobCreate(t, s, loopJobPlan())
	if first.ConversationID == second.ConversationID {
		t.Fatal("loops share a conversation")
	}
	c, err := s.GetConversation(ctx, first.ConversationID)
	if err != nil || c == nil || c.LoopID != first.ID || c.TitleSource != core.TitleSourceManual || !strings.HasPrefix(c.Title, "Loop · ") {
		t.Fatalf("private conversation: %+v %v", c, err)
	}
	conversations, err := s.ListConversations(ctx, first.ProjectID, false)
	if err != nil || len(conversations) != 2 || conversations[0].LoopID == "" || conversations[1].LoopID == "" {
		t.Fatalf("list lacks loop IDs: %+v %v", conversations, err)
	}
	newTask := func() *core.Task {
		return &core.Task{ID: core.NewID("task"), ProjectID: first.ProjectID, Title: "ordinary", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect}
	}
	ordinary := newTask()
	ordinary.Loop = &core.LoopConfig{Criteria: "done", MaxRounds: 17}
	if err := s.CreateTask(ctx, ordinary); err != nil {
		t.Fatal(err)
	}
	if ordinary.ConversationID == first.ConversationID || ordinary.ConversationID == second.ConversationID {
		t.Fatal("default latest selected a loop conversation")
	}
	loopJobSQL(t, s, `UPDATE conversations SET updated_at=? WHERE id=?`, time.Now().UTC().Add(time.Hour), second.ConversationID)
	latest := newTask()
	if err := s.CreateTask(ctx, latest); err != nil || latest.ConversationID != ordinary.ConversationID {
		t.Fatalf("default latest mixed with Loop: %+v %v", latest, err)
	}
	for _, jobID := range []string{"", second.ID} {
		bad := newTask()
		bad.ConversationID = first.ConversationID
		if jobID != "" {
			bad.Loop = &core.LoopConfig{Criteria: "done", MaxRounds: 1, JobID: jobID}
		}
		if err := s.CreateTask(ctx, bad); err == nil {
			t.Fatal("ordinary/mismatched root wrote into loop conversation")
		}
	}
	iteration := &core.Task{}
	if err := s.StartLoopIteration(ctx, first, iteration, time.Now()); err != nil {
		t.Fatal(err)
	}
	child := newTask()
	child.ParentID = iteration.ID
	if err := s.CreateTask(ctx, child); err != nil || child.ConversationID != first.ConversationID {
		t.Fatalf("child failed to inherit: %+v %v", child, err)
	}
	loaded, err := s.GetTask(ctx, ordinary.ID)
	if err != nil || loaded.Loop == nil || loaded.Loop.MaxRounds != 17 {
		t.Fatalf("legacy rounds: %+v %v", loaded, err)
	}
}

func TestLoopJobStartCASSerialRunsAndFrozenConfig(t *testing.T) {
	s, _ := loopJobStore(t)
	ctx := context.Background()
	j := loopJobPlan()
	j.MaxRuns = 5
	loopJobCreate(t, s, j)
	original := *j
	now := time.Now().UTC()
	type result struct {
		job  core.LoopJob
		task core.Task
		err  error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func(i int) {
			copy := original
			copy.Goal, copy.EmployeeID, copy.MaxRuns = "untrusted", "missing", 0
			task := core.Task{ID: fmt.Sprintf("race-%d", i), ProjectID: "missing", ParentID: "missing", Title: "untrusted", Status: core.TaskCompleted, Loop: &core.LoopConfig{Criteria: "untrusted", MaxRounds: 999}}
			err := s.StartLoopIteration(ctx, &copy, &task, now)
			results <- result{copy, task, err}
		}(i)
	}
	wins, conflicts := 0, 0
	for i := 0; i < 2; i++ {
		r := <-results
		if r.err == nil {
			wins++
			*j = r.job
			if r.task.Description != original.Goal || r.task.Title != original.Title || r.task.ProjectID != original.ProjectID || r.task.ParentID != "" || r.task.AssignedEmployeeID != original.EmployeeID || r.task.Status != core.TaskPending || r.task.Loop.MaxRounds != 1 || r.task.Loop.JobID != j.ID || r.task.Loop.Iteration != 1 {
				t.Fatalf("caller config was trusted: %+v", r.task)
			}
		} else if errors.Is(r.err, ErrLoopConflict) {
			conflicts++
		} else {
			t.Fatal(r.err)
		}
	}
	if wins != 1 || conflicts != 1 || j.Runs != 1 || j.Revision != 2 || !j.NextRunAt.IsZero() || j.CurrentTaskID == "" {
		t.Fatalf("admission: wins=%d conflicts=%d job=%+v", wins, conflicts, j)
	}
	loopJobCount(t, s, "tasks", 1)
	loopJobCount(t, s, "loop_job_runs", 1)
	loopJobCount(t, s, "events WHERE type='task_created'", 1)
	if err := s.StartLoopIteration(ctx, j, &core.Task{}, now); !errors.Is(err, ErrLoopConflict) {
		t.Fatalf("overlap accepted: %v", err)
	}
	if err := s.UpdateLoopJob(ctx, &original); !errors.Is(err, ErrLoopConflict) {
		t.Fatalf("stale update accepted: %v", err)
	}
	for iteration := 1; iteration <= 5; iteration++ {
		loaded, err := s.GetTask(ctx, j.CurrentTaskID)
		if err != nil || loaded.Loop == nil || loaded.ConversationID != j.ConversationID || loaded.Loop.JobID != j.ID || loaded.Loop.Iteration != iteration || loaded.Loop.MaxRounds != 1 {
			t.Fatalf("iteration %d: %+v %v", iteration, loaded, err)
		}
		if err := s.UpdateTaskStatus(ctx, loaded.ID, core.TaskCompleted); err != nil {
			t.Fatal(err)
		}
		j.LastTaskID, j.CurrentTaskID, j.LastOutcome, j.NextRunAt = loaded.ID, "", "CONTINUE", now
		if err := s.UpdateLoopJob(ctx, j); err != nil {
			t.Fatal(err)
		}
		if iteration < 5 {
			if err := s.StartLoopIteration(ctx, j, &core.Task{}, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.StartLoopIteration(ctx, j, &core.Task{}, now); !errors.Is(err, ErrLoopConflict) {
		t.Fatalf("count limit not enforced: %v", err)
	}
	if stored := loopJobGet(t, s, j.ID); stored.Runs != 5 || j.Runs != stored.Runs {
		t.Fatalf("runs not synchronized: %+v", stored)
	}
	loopJobCount(t, s, "tasks", 5)
	loopJobCount(t, s, "loop_job_runs", 5)
	loopJobCount(t, s, "events WHERE type='task_created'", 5)
	tasks, err := s.ListTasksByProject(ctx, j.ProjectID)
	if err != nil || len(tasks) != 5 {
		t.Fatalf("tasks: %+v %v", tasks, err)
	}
	for _, task := range tasks {
		if task.Loop == nil || task.Loop.JobID != j.ID || task.Loop.Iteration < 1 {
			t.Fatalf("list omitted association: %+v", task)
		}
	}
}

func TestLoopJobUpdateOnlySchedulingState(t *testing.T) {
	s, _ := loopJobStore(t)
	ctx := context.Background()
	j := loopJobCreate(t, s, loopJobPlan())
	before := *j
	j.ProjectID, j.ConversationID, j.Title, j.Goal, j.Criteria, j.EmployeeID = "wrong", "wrong", "wrong", "wrong", "wrong", "wrong"
	j.Mode, j.RunMode, j.MaxRuns, j.Runs, j.RootPath = "interval", core.ModeLeader, 1, 88, "wrong"
	j.Workflow = &core.Workflow{Name: "not frozen"}
	j.Status, j.LastTaskID, j.LastOutcome, j.LastError = "paused", "last", "BLOCKED", "diagnostic"
	j.NextRunAt = time.Now().UTC().Add(time.Minute)
	if err := s.UpdateLoopJob(ctx, j); err != nil || j.Revision != 2 {
		t.Fatalf("update: %+v %v", j, err)
	}
	got := loopJobGet(t, s, j.ID)
	if got.ProjectID != before.ProjectID || got.ConversationID != before.ConversationID || got.Goal != before.Goal || got.Criteria != before.Criteria || got.Title != before.Title || got.EmployeeID != before.EmployeeID || got.Mode != before.Mode || got.RunMode != before.RunMode || got.MaxRuns != before.MaxRuns || got.Runs != 0 || got.RootPath != before.RootPath || got.Workflow != nil || !got.CreatedAt.Equal(before.CreatedAt) {
		t.Fatalf("immutable config changed: %+v", got)
	}
	if got.Status != "paused" || got.LastOutcome != "BLOCKED" || got.LastError != "diagnostic" || got.LastTaskID != "last" || !got.NextRunAt.Equal(j.NextRunAt) {
		t.Fatalf("state not updated: %+v", got)
	}
	if err := s.UpdateLoopJob(ctx, &before); !errors.Is(err, ErrLoopConflict) {
		t.Fatalf("stale CAS: %v", err)
	}
	if err := s.UpdateLoopJob(ctx, &core.LoopJob{ID: "missing", Status: "active", Revision: 1}); !errors.Is(err, ErrLoopNotFound) {
		t.Fatalf("missing update: %v", err)
	}
	if err := s.StartLoopIteration(ctx, &core.LoopJob{ID: "missing"}, &core.Task{}, time.Now()); !errors.Is(err, ErrLoopNotFound) {
		t.Fatalf("missing start: %v", err)
	}
}

func TestLoopJobStartRollbackAndDueChecks(t *testing.T) {
	s, _ := loopJobStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	j := loopJobPlan()
	j.NextRunAt = now.Add(time.Hour)
	loopJobCreate(t, s, j)
	if err := s.StartLoopIteration(ctx, j, &core.Task{}, now); !errors.Is(err, ErrLoopConflict) {
		t.Fatalf("future admitted: %v", err)
	}
	j.NextRunAt, j.Status = now, "paused"
	if err := s.UpdateLoopJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	if err := s.StartLoopIteration(ctx, j, &core.Task{}, now); !errors.Is(err, ErrLoopConflict) {
		t.Fatalf("paused admitted: %v", err)
	}
	j.Status = "active"
	if err := s.UpdateLoopJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	before := *j
	task := core.Task{ID: "rollback", Title: "caller value"}
	loopJobSQL(t, s, `CREATE TRIGGER fail_loop_audit BEFORE INSERT ON events WHEN NEW.type='task_created' BEGIN SELECT RAISE(ABORT,'audit failed'); END`)
	if err := s.StartLoopIteration(ctx, j, &task, now); err == nil {
		t.Fatal("injected audit failure did not roll back")
	}
	if !reflect.DeepEqual(*j, before) || task.Title != "caller value" || task.Loop != nil {
		t.Fatalf("failed transaction mutated objects: %+v %+v", j, task)
	}
	if got := loopJobGet(t, s, j.ID); !reflect.DeepEqual(got, &before) {
		t.Fatalf("failed transaction mutated state: %+v", got)
	}
	loopJobCount(t, s, "tasks", 0)
	loopJobCount(t, s, "task_loops", 0)
	loopJobCount(t, s, "loop_job_runs", 0)
	loopJobCount(t, s, "events", 0)
}

func TestLoopJobFrozenWorkflowAndWorkspace(t *testing.T) {
	s, _ := loopJobStore(t)
	ctx := context.Background()
	flow := &core.Workflow{Name: "Release", Steps: []core.WorkflowStep{{Key: "check", EmployeeID: "bot_reviewer", Title: "Original checks"}}}
	if err := s.SaveWorkflow(ctx, flow, 0); err != nil {
		t.Fatal(err)
	}
	workspace := &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "host", CanonicalRoot: "/srv/app", RootIdentity: "device:inode", OS: "linux", Arch: "arm64"}
	project := &core.Project{ID: "remote-loop", Name: "Remote", Mode: core.ModeLeader, LeaderEmployeeID: "bot_leader", Workspace: workspace}
	if err := s.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	j := loopJobPlan()
	j.ProjectID, j.RootPath, j.Workspace = project.ID, "", workspace
	j.RunMode, j.EmployeeID, j.WorkflowID, j.Workflow = core.ModeLeader, "bot_leader", flow.ID, flow
	loopJobCreate(t, s, j)
	if j.Workflow == flow || j.Workspace == workspace {
		t.Fatal("creation did not detach frozen pointers")
	}
	flow.Steps[0].Title = "Edited template"
	if err := s.SaveWorkflow(ctx, flow, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWorkflow(ctx, flow.ID, 2); err != nil {
		t.Fatal(err)
	}
	j.Workflow.Steps[0].Title = "Caller tampering"
	task := &core.Task{}
	if err := s.StartLoopIteration(ctx, j, task, time.Now()); err != nil {
		t.Fatal(err)
	}
	if task.Mode != core.ModeLeader || task.Loop.WorkflowID != flow.ID || task.Loop.Workflow.Steps[0].Title != "Original checks" || j.Workflow.Steps[0].Title != "Original checks" {
		t.Fatalf("snapshot not frozen: %+v", task.Loop)
	}
	loaded, err := s.GetTask(ctx, task.ID)
	if err != nil || loaded.Loop.Workflow == nil || loaded.Loop.Workflow.Steps[0].Title != "Original checks" {
		t.Fatalf("task snapshot: %+v %v", loaded, err)
	}
	target, err := s.TaskWorkspace(ctx, task.ID)
	if err != nil || !workspace.SameTarget(target) {
		t.Fatalf("per-iteration workspace not frozen: %+v %v", target, err)
	}
}

func TestLoopJobOutcomeLatestRawEnum(t *testing.T) {
	s, _ := loopJobStore(t)
	ctx := context.Background()
	if got, err := s.LoopTaskOutcome(ctx, "task"); err != nil || got != "" {
		t.Fatalf("missing outcome: %q %v", got, err)
	}
	for _, outcome := range []string{"COMPLETE", "CONTINUE", "BLOCKED", "INVALID"} {
		if _, err := s.RecordEvent(ctx, "task", "", "loop_outcome", outcome); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RecordEvent(ctx, "other", "", "loop_outcome", "COMPLETE"); err != nil {
			t.Fatal(err)
		}
		if got, err := s.LoopTaskOutcome(ctx, "task"); err != nil || got != outcome {
			t.Fatalf("latest raw outcome: %q want %q: %v", got, outcome, err)
		}
	}
}

func TestLoopJobDeleteAndArchiveProtection(t *testing.T) {
	for _, scope := range []string{"conversation", "project"} {
		for _, status := range []string{"paused", "completed", "exhausted"} {
			t.Run(scope+"/"+status, func(t *testing.T) {
				s, _ := loopJobStore(t)
				ctx := context.Background()
				j := loopJobCreate(t, s, loopJobPlan())
				conversationID := j.ConversationID
				if scope == "project" {
					conversationID = ""
				}
				if err := s.DeleteHistory(ctx, j.ProjectID, conversationID); !errors.Is(err, ErrHistoryBusy) {
					t.Fatalf("active idle loop deletable: %v", err)
				}
				archived := true
				if _, err := s.UpdateConversation(ctx, j.ConversationID, j.ProjectID, nil, &archived); !errors.Is(err, ErrHistoryBusy) {
					t.Fatalf("active idle loop archivable: %v", err)
				}
				task := &core.Task{}
				if err := s.StartLoopIteration(ctx, j, task, time.Now()); err != nil {
					t.Fatal(err)
				}
				if err := s.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted); err != nil {
					t.Fatal(err)
				}
				j.Status, j.CurrentTaskID = status, ""
				if err := s.UpdateLoopJob(ctx, j); err != nil {
					t.Fatal(err)
				}
				if err := s.DeleteHistory(ctx, j.ProjectID, conversationID); err != nil {
					t.Fatal(err)
				}
				for _, table := range []string{"loop_job_runs", "loop_jobs", "tasks", "task_loops", "conversations", "events"} {
					loopJobCount(t, s, table, 0)
				}
				loopJobCount(t, s, "pragma_foreign_key_check", 0)
			})
		}
	}
}

func TestLoopJobRestartRebaseOnlyDueIdleIntervals(t *testing.T) {
	s, path := loopJobStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	before := map[string]core.LoopJob{}
	for _, name := range []string{"due", "equal", "zero", "future", "in-flight", "paused", "completed", "count"} {
		j := loopJobPlan()
		j.Title, j.Mode, j.MaxRuns, j.IntervalSeconds, j.NextRunAt = name, "interval", 0, 120, now.Add(-time.Hour)
		switch name {
		case "equal":
			j.NextRunAt = now
		case "zero":
			j.NextRunAt = time.Time{}
		case "future":
			j.NextRunAt = now.Add(time.Hour)
		case "paused", "completed":
			j.Status = name
		case "count":
			j.Mode, j.MaxRuns, j.IntervalSeconds = "count", 137, 0
		}
		loopJobCreate(t, s, j)
		if name == "in-flight" {
			if err := s.StartLoopIteration(ctx, j, &core.Task{}, now); err != nil {
				t.Fatal(err)
			}
		}
		before[j.ID] = *j
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.RecoverInterruptedRuns(ctx); err != nil {
		t.Fatal(err)
	}
	if err := reopened.RebaseLoopSchedules(ctx, now); err != nil {
		t.Fatal(err)
	}
	for id, old := range before {
		got := loopJobGet(t, reopened, id)
		if old.Title == "due" || old.Title == "equal" || old.Title == "zero" {
			if !got.NextRunAt.Equal(now.Add(120*time.Second)) || got.Revision != old.Revision+1 || got.Runs != old.Runs {
				t.Fatalf("due schedule not rebased: %+v", got)
			}
			// A second startup at the same instant does not keep delaying it.
			if err := reopened.RebaseLoopSchedules(ctx, now); err != nil {
				t.Fatal(err)
			}
			if again := loopJobGet(t, reopened, id); !reflect.DeepEqual(again, got) {
				t.Fatalf("future schedule rebased again: %+v", again)
			}
		} else if !reflect.DeepEqual(got, &old) {
			t.Fatalf("non-due/in-flight plan changed: %+v -> %+v", old, got)
		}
	}
}

func TestLoopJobJSONFields(t *testing.T) {
	raw, err := json.Marshal(&core.LoopJob{RunMode: core.ModeDirect, Workspace: &core.WorkspaceRef{}, Workflow: &core.Workflow{}})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"id", "project_id", "conversation_id", "employee_id", "run_mode", "max_runs", "interval_seconds", "current_task_id", "last_task_id", "last_outcome", "last_error", "next_run_at", "created_at", "updated_at", "root_path", "workspace", "workflow_id", "workflow", "revision"} {
		if _, ok := fields[field]; !ok {
			t.Errorf("missing JSON field %s", field)
		}
	}
}

func TestLoopJobIntervalKeepsRunningAfterComplete(t *testing.T) {
	s, _ := loopJobStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	j := loopJobPlan()
	// max_runs is irrelevant to interval plans, even if present in the input.
	j.Mode, j.MaxRuns, j.IntervalSeconds = "interval", 1, 60
	loopJobCreate(t, s, j)
	for iteration := 1; iteration <= 4; iteration++ {
		task := &core.Task{}
		if err := s.StartLoopIteration(ctx, j, task, now); err != nil {
			t.Fatalf("interval iteration %d: %v", iteration, err)
		}
		if err := s.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RecordEvent(ctx, task.ID, "", "loop_outcome", "COMPLETE"); err != nil {
			t.Fatal(err)
		}
		outcome, err := s.LoopTaskOutcome(ctx, task.ID)
		if err != nil || outcome != "COMPLETE" {
			t.Fatalf("outcome: %q %v", outcome, err)
		}
		j.CurrentTaskID, j.LastTaskID, j.LastOutcome = "", task.ID, outcome
		j.NextRunAt = now.Add(j.Interval())
		if err := s.UpdateLoopJob(ctx, j); err != nil {
			t.Fatal(err)
		}
		if j.Status != "active" || j.Runs != iteration {
			t.Fatalf("single-iteration completion stopped the plan: %+v", j)
		}
		if err := s.StartLoopIteration(ctx, j, &core.Task{}, now); !errors.Is(err, ErrLoopConflict) {
			t.Fatalf("interval gap ignored: %v", err)
		}
		now = j.NextRunAt
	}
}

func TestLoopJobsGainUsageColumnInExistingDatabase(t *testing.T) {
	ctx := context.Background()
	s, path := loopJobStore(t)
	job := loopJobCreate(t, s, loopJobPlan())
	loopJobSQL(t, s, `ALTER TABLE loop_jobs DROP COLUMN tokens_used`)
	s.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old, err := s.GetLoopJob(ctx, job.ID)
	if err != nil || old == nil || old.Status != "active" || old.MaxTokens != 0 || old.TokensUsed != 0 || old.OverUsage() {
		t.Fatalf("upgraded plan: %+v %v", old, err)
	}
}
