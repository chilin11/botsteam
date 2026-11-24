package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func admissionFixture(t *testing.T) (*Engine, *store.Store, *core.LoopJob, string) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	configureTestRoster(t, s)
	p, _ := s.GetProject(ctx, "proj_botsteam")
	p.RootPath = dir
	if err = s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	e := NewEngine(s, Options{PiPath: "/nonexistent/fixture", MaxConcurrentRuns: 1})
	t.Cleanup(func() { e.Close(ctx) })
	job, err := e.CreateLoopJob(ctx, CreateLoopJobRequest{ProjectID: p.ID, Goal: "fixture", Criteria: "fixture", AssignedEmployeeID: "bot_frontend", Mode: "interval", IntervalSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return e, s, job, root
}

func TestIntervalBusyFireSkipsWithoutQueuingOrConsumingCount(t *testing.T) {
	for _, kind := range []string{"workspace", "all execution slots"} {
		t.Run(kind, func(t *testing.T) {
			e, s, job, root := admissionFixture(t)
			ctx := context.Background()
			lane := root
			var err error
			if kind != "workspace" {
				lane, err = filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				if root == lane {
					t.Fatal("slot-only fixture shares the workspace")
				}
			}
			release, err := e.acquire(ctx, lane)
			if err != nil {
				t.Fatal(err)
			}
			if err = e.DispatchLoops(ctx, job.NextRunAt); err != nil {
				release()
				t.Fatal(err)
			}
			latest, _ := s.GetLoopJob(ctx, job.ID)
			if latest.Runs != 0 || latest.CurrentTaskID != "" || !latest.NextRunAt.After(job.NextRunAt) {
				release()
				t.Fatalf("busy tick queued work: %+v", latest)
			}
			release()
			if err = e.DispatchLoops(ctx, job.NextRunAt.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			latest, _ = s.GetLoopJob(ctx, job.ID)
			if latest.Runs != 0 {
				t.Fatalf("lane release replayed old tick: %+v", latest)
			}
			tasks, _ := s.ListTasksByProject(ctx, job.ProjectID)
			if len(tasks) != 0 {
				t.Fatal("skipped tick left a queued task")
			}
		})
	}
}

func TestIntervalAdmissionSharesWorkspaceWithActiveRun(t *testing.T) {
	e := &Engine{sem: make(chan struct{}, 2), roots: map[string]*rootLease{}, changed: make(chan struct{})}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	release, err := e.acquire(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	admission, err := e.reserveLoopLaneLocked(&core.Project{RootPath: root})
	if err != nil || admission == nil {
		e.mu.Unlock()
		release()
		t.Fatalf("same workspace blocked interval: %v", err)
	}
	e.dropLoopAdmissionLocked(admission)
	remaining := e.roots[root].count
	e.mu.Unlock()
	if remaining != 1 || len(e.sem) != 1 {
		t.Fatal("loop release removed another run's reservation")
	}
	release()
	if len(e.roots) != 0 || len(e.sem) != 0 {
		t.Fatal("reservation leaked")
	}
}

func TestIntervalOverdueIdleAndSleepGapWaitForFutureTick(t *testing.T) {
	e, s, job, _ := admissionFixture(t)
	ctx := context.Background()
	late := job.NextRunAt.Add(10*time.Minute + 17*time.Second)
	if err := e.DispatchLoops(ctx, late); err != nil {
		t.Fatal(err)
	}
	latest, _ := s.GetLoopJob(ctx, job.ID)
	if latest.Runs != 0 || !latest.NextRunAt.After(late) {
		t.Fatalf("overdue idle fire replayed: %+v", latest)
	}
	// A short sleep crossing a due time must also skip it even if less than an
	// entire interval elapsed, without requiring process restart.
	woke := latest.NextRunAt.Add(10 * time.Second)
	if err := e.rebaseAfterSchedulerGap(ctx, woke.Add(-20*time.Second), woke); err != nil {
		t.Fatal(err)
	}
	latest, _ = s.GetLoopJob(ctx, job.ID)
	if latest.Runs != 0 || !latest.NextRunAt.After(woke) {
		t.Fatalf("sleep gap was not rebased: %+v", latest)
	}
	if err := e.DispatchLoops(ctx, woke); err != nil {
		t.Fatal(err)
	}
	latest, _ = s.GetLoopJob(ctx, job.ID)
	if latest.Runs != 0 {
		t.Fatal("wake queued missed execution")
	}
}

func TestIntervalReservationReleasedOnEarlyExecutionFailure(t *testing.T) {
	e, s, job, _ := admissionFixture(t)
	ctx := context.Background()
	if err := e.DispatchLoops(ctx, job.NextRunAt); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		e.mu.Lock()
		live, roots, slots := len(e.jobs), len(e.roots), len(e.sem)
		e.mu.Unlock()
		if live == 0 {
			if roots != 0 || slots != 0 {
				t.Fatalf("early failure leaked roots=%d slots=%d", roots, slots)
			}
			latest, _ := s.GetLoopJob(ctx, job.ID)
			if latest.Runs != 1 {
				t.Fatalf("due fire was not admitted: %+v", latest)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("execution did not finish")
}
