//go:build linux || darwin

package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func commandJobFixture(t *testing.T) (*CommandJobs, CommandBash) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	db, err := store.Open(filepath.Join(root, "jobs.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	m := newCommandJobs(db, newCommandOutputHub())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := m.Close(ctx); err != nil {
			t.Error(err)
		}
		_ = db.Close()
	})
	const employeeID = "bot_backend_senior"
	for _, err := range []error{db.MigrateCommandJobs(ctx),
		db.UpsertProject(ctx, &core.Project{ID: "cmd-project", Name: "command fixture", RootPath: root, Mode: core.ModeDirect}),
		db.CreateTask(ctx, &core.Task{ID: "cmd-task", ProjectID: "cmd-project", Title: "command fixture", AssignedEmployeeID: employeeID, Mode: core.ModeDirect, Channel: core.ChannelDirect}),
		db.CreateRun(ctx, &core.Run{ID: "cmd-run", TaskID: "cmd-task", EmployeeID: employeeID, Status: core.RunRunning})} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return m, CommandBash{Owner: store.CommandJobOwner{ProjectID: "cmd-project", SessionKey: "cmd-session", EmployeeID: employeeID},
		TaskID: "cmd-task", RunID: "cmd-run", ToolCallID: "cmd-call", Root: root}
}

func TestCommandJobProcessOnlyEvidenceDoesNotSkipReruns(t *testing.T) {
	m, bash := commandJobFixture(t)
	ctx := t.Context()
	if err := m.store.UpdateTaskStatus(ctx, bash.TaskID, core.TaskRunning); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"go.mod": "module example.com/receipt\n\ngo 1.24\n",
		".env":   "private fixture",
		"run_test.go": `package receipt
import ("os"; "testing")
func TestRun(t *testing.T) {
 f, err := os.OpenFile("runs", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
 if err != nil { t.Fatal(err) }
 defer f.Close()
 if _, err := f.WriteString("x"); err != nil { t.Fatal(err) }
}`,
	} {
		if err := os.WriteFile(filepath.Join(bash.Root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	jobs := make(map[string]string)
	for _, call := range []string{"first", "call_again|fc_2", "failed"} {
		bash.ToolCallID, bash.Command = call, "go test -count=1 ."
		if call == "failed" {
			bash.Command = "go test ./missing"
		}
		got, err := m.RunBash(ctx, bash)
		if err != nil || got.ExitCode == nil || (*got.ExitCode != 0) != (call == "failed") {
			t.Fatal(got, err)
		}
		jobs[got.JobID] = call
	}
	if data, err := os.ReadFile(filepath.Join(bash.Root, "runs")); err != nil || string(data) != "xx" {
		t.Fatalf("expected two real executions: %q, %v", data, err)
	}
	h := BuildHandoff(bash.TaskID, bash.Owner.EmployeeID, "", "done", "", nil, "", "", 1)
	if err := m.store.FinalizeDelivery(ctx, bash.TaskID, bash.RunID, core.TaskCompleted, core.RunSettled, "done", "", h, "done", nil, store.DeliveryVersion{}); err != nil {
		t.Fatal(err)
	}
	items, err := m.store.VerificationEvidence(ctx, bash.Owner.ProjectID, []string{bash.TaskID}, false)
	if err != nil || len(items) != 3 {
		t.Fatalf("process receipts: %d, %v", len(items), err)
	}
	for _, item := range items {
		want := "external_state"
		if jobs[item.CommandJobID] == "failed" {
			want = "process_failed"
		}
		if item.CallID != "" || jobs[item.CommandJobID] == "" {
			t.Fatal("missing or unsafe job binding")
		}
		delete(jobs, item.CommandJobID)
		if item.Reusable || item.InvalidationReason != want || item.ScopeDigest != "" || item.PostInputDigest != "" || !item.CleanupConfirmed {
			t.Fatal(item)
		}
	}
}

func TestCommandJobDetachesAfterTenSecondsAndStopIsIdempotent(t *testing.T) {
	m, bash := commandJobFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// A fixed fixture executable cannot write to the shared project. No
	// production arbitrary-Bash sandbox is implied by this injected launcher.
	bash.Command, bash.IsolatedCommand = "sleep 30", exec.Command("/bin/sleep", "30")
	got, err := m.RunBash(ctx, bash)
	if err != nil || got.State != "running" || !got.Background || got.NotifyOnExit || got.ExitCode != nil {
		t.Fatalf("detach receipt: %+v, %v", got, err)
	}
	job, err := m.store.CommandJob(ctx, got.JobID, bash.Owner)
	if err != nil || job.StartedAt == nil || time.Since(*job.StartedAt) < 10*time.Second {
		t.Fatalf("detached before actual launch +10s: %+v, %v", job, err)
	}
	cancel() // the original tool HTTP/Run context can now be released
	ctx = context.Background()
	m.hub.Finish(bash.TaskID, bash.ToolCallID) // Pi tool_execution_end
	snap, sub, unsub := m.hub.Subscribe(bash.TaskID, bash.ToolCallID)
	defer unsub()
	if snap.Done || sub == nil {
		t.Fatal("Pi tool end incorrectly closed the supervised stream")
	}
	observed, err := m.Wait(ctx, got.JobID, bash.Owner, 20*time.Millisecond)
	if err != nil || observed.State != "running" {
		t.Fatalf("bounded wait stopped or closed the command: %+v %v", observed, err)
	}
	waitCtx, cancelWait := context.WithCancel(ctx)
	cancelWait()
	if _, err := m.Wait(waitCtx, got.JobID, bash.Owner, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled observation: %v", err)
	}
	wrong := bash.Owner
	wrong.SessionKey = "another-session"
	if _, err := m.Stop(ctx, got.JobID, wrong); !errors.Is(err, store.ErrCommandJobNotFound) {
		t.Fatalf("foreign session could stop: %v", err)
	}
	if _, err := m.SetNotifyOnExit(ctx, got.JobID, bash.Owner, got.Revision, true); !errors.Is(err, ErrCommandNotifyDisabled) {
		t.Fatalf("unverified runtime offered continuation: %v", err)
	}
	var stops sync.WaitGroup
	for i := 0; i < 2; i++ {
		stops.Go(func() {
			stopped, err := m.Stop(ctx, got.JobID, bash.Owner)
			if err != nil || stopped.State != "stopped" || stopped.ExitCode != nil {
				t.Errorf("idempotent stop: %+v, %v", stopped, err)
			}
		})
	}
	stops.Wait()
	if _, open := <-sub; open {
		t.Fatal("supervisor did not close output on cleanup")
	}
}

func TestCommandJobForegroundFallbackCancellationAndTimeout(t *testing.T) {
	m, bash := commandJobFixture(t)
	m.backgroundAfter = 35 * time.Millisecond // the fixture need not wait 10s on each path
	ctx := context.Background()
	bash.Command = "sleep .12; printf 'done\\n'"
	got, err := m.RunBash(ctx, bash)
	if err != nil || got.Background || got.State != "exited" || got.Reason != "write_isolation_unverified" || got.ExitCode == nil || *got.ExitCode != 0 {
		t.Fatalf("shared workspace escaped to background: %+v %v", got, err)
	}
	bash.ToolCallID, bash.Command = "cancel-call", "sleep 30 & wait"
	cancelCtx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(100*time.Millisecond, cancel)
	defer timer.Stop()
	got, err = m.RunBash(cancelCtx, bash)
	if err != nil || got.State != "stopped" || got.Background {
		t.Fatalf("foreground cancellation did not stop tree: %+v %v", got, err)
	}
	bash.ToolCallID, bash.Command = "timeout-call", "sleep 30"
	bash.Timeout, bash.IsolatedCommand = 240*time.Millisecond, exec.Command("/bin/sleep", "30")
	m.backgroundAfter = 70 * time.Millisecond
	got, err = m.RunBash(ctx, bash)
	if err != nil || !got.Background || got.State != "running" {
		t.Fatalf("timed detach: %+v %v", got, err)
	}
	got, err = m.Wait(ctx, got.JobID, bash.Owner, time.Second)
	if err != nil || got.State != "failed" || got.Reason != "execution_timeout" || got.ExitCode != nil {
		t.Fatalf("original timeout not kept: %+v %v", got, err)
	}
}

func TestCommandJobRedactedTailReplayAndRecovery(t *testing.T) {
	m, bash := commandJobFixture(t)
	ctx := context.Background()
	bash.Command = `printf 'Cookie: a=COOKIE_ONE; b=COOKIE_TWO\n  COOKIE_FOLD\n-----BEGIN RSA PRIVATE KEY-----\nPEM_BODY\n-----END RSA PRIVATE KEY-----\n{"private_key": "JSON_SECRET"}\n'; printf '%s\n' '{' ' "p\u0072ivate_key":' ' "JSON_MULTILINE_SECRET"' '}'; for ((i=0;i<4000;i++)); do printf '%s\n' 'bounded normal output line'; done; printf '尾部保留\n'`
	got, err := m.RunBash(ctx, bash)
	if err != nil || !got.Truncated || len(got.Output) > store.CommandJobTailLimit || !strings.HasSuffix(got.Output, "尾部保留\n") {
		t.Fatalf("tail len=%d truncated=%v err=%v", len(got.Output), got.Truncated, err)
	}
	hub := newCommandOutputHub()
	e := &Engine{store: m.store, commandHub: hub}
	if err := e.RestoreCommandOutput(ctx, bash.TaskID, bash.ToolCallID); err != nil {
		t.Fatal(err)
	}
	snap, ok := hub.Snapshot(bash.TaskID, bash.ToolCallID)
	if !ok || !snap.Done || !snap.Truncated || snap.Output != got.Output {
		t.Fatal("persisted replay differs from terminal tail")
	}
	// A short receipt keeps redactions inside the durable tail; a long one
	// alone could accidentally pass because the unsafe prefix was cropped.
	bash.ToolCallID = "short-call"
	bash.Command = strings.Split(bash.Command, "; for")[0] + `; printf 'survives\n'`
	got, err = m.RunBash(ctx, bash)
	if err != nil || !strings.Contains(got.Output, "survives") || !strings.Contains(got.Output, "[redacted") {
		t.Fatalf("redaction tail: %q, %v", got.Output, err)
	}
	for _, secret := range []string{"COOKIE_ONE", "COOKIE_TWO", "COOKIE_FOLD", "PEM_BODY", "JSON_SECRET", "JSON_MULTILINE_SECRET"} {
		if strings.Contains(got.Output, secret) {
			t.Errorf("secret %s made it into durable output", secret)
		}
	}
	lost := store.CommandJob{ID: "lost", Owner: bash.Owner, TaskID: bash.TaskID, RunID: bash.RunID, ToolCallID: "lost-call"}
	if err = m.store.ReserveCommandJob(ctx, lost); err != nil {
		t.Fatal(err)
	}
	if err = m.store.RecoverCommandJobs(ctx); err != nil {
		t.Fatal(err)
	}
	got, err = m.Wait(ctx, lost.ID, bash.Owner, 0)
	if err != nil || got.State != "unknown" || got.ExitCode != nil {
		t.Fatalf("recovery reinterpreted lost process: %+v, %v", got, err)
	}
}

func TestCommandJobContinuationCompetesRevokesAndRecovers(t *testing.T) {
	m, b := commandJobFixture(t)
	ctx := context.Background()
	mk := func(id string) store.CommandJob {
		t.Helper()
		j := store.CommandJob{ID: id, Owner: b.Owner, RunID: b.RunID, TaskID: b.TaskID, ToolCallID: id}
		if err := m.store.ReserveCommandJob(ctx, j); err != nil {
			t.Fatal(err)
		}
		if err := m.store.StartCommandJob(ctx, j.ID, time.Now()); err != nil {
			t.Fatal(err)
		}
		j, err := m.store.DetachCommandJob(ctx, j.ID)
		if err != nil || j.NotifyOnExit {
			t.Fatalf("detach: %+v %v", j, err)
		}
		j, err = m.store.CompareSetCommandJobNotify(ctx, j.ID, j.Owner, j.Revision, true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = m.store.CompareSetCommandJobNotify(ctx, j.ID, j.Owner, j.Revision-1, false); !errors.Is(err, store.ErrCommandJobConflict) {
			t.Fatalf("stale toggle accepted: %v", err)
		}
		return j
	}
	first, revoked := mk("first"), mk("revoked")
	nonzero := 7
	first, err := m.store.FinishCommandJob(ctx, first.ID, "failed", "nonzero_exit", &nonzero, store.CommandJobTail{}, true)
	if err != nil {
		t.Fatal(err)
	}
	revoked, err = m.store.FinishCommandJob(ctx, revoked.ID, "failed", "nonzero_exit", &nonzero, store.CommandJobTail{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.store.ClaimCommandContinuation(ctx, first.ID, first.Revision); !errors.Is(err, store.ErrCommandJobConflict) {
		t.Fatalf("unsettled Run could be claimed: %v", err)
	}
	if err = m.store.FinishRun(ctx, b.RunID, core.RunSettled, 0, ""); err != nil {
		t.Fatal(err)
	}
	if err = m.store.MarkCommandJobOriginReady(ctx, b.RunID); err != nil {
		t.Fatal(err)
	}
	e := &Engine{store: m.store, jobs: map[string]*job{"user-queued": {projectID: b.Owner.ProjectID}}}
	candidate := store.CommandContinuation{JobID: first.ID, ExitRevision: first.Revision}
	reserve := func(store.CommandContinuation, *core.Task) error {
		t.Error("queued user work lost priority")
		return nil
	}
	if admitted, err := e.admitCommandContinuation(ctx, candidate, first, reserve); err != nil || admitted {
		t.Fatalf("queued user work did not fence admission: %t %v", admitted, err)
	}
	delete(e.jobs, "user-queued")
	two := make(chan store.CommandContinuation, 2)
	var compete sync.WaitGroup
	for i := 0; i < 2; i++ {
		compete.Go(func() {
			_, err := e.admitCommandContinuation(ctx, candidate, first, func(c store.CommandContinuation, _ *core.Task) error {
				two <- c
				return nil
			})
			if err != nil && !errors.Is(err, store.ErrCommandJobConflict) {
				t.Errorf("unexpected claim error %v", err)
			}
		})
	}
	compete.Wait()
	if len(two) != 1 {
		t.Fatalf("wanted exactly one logical claim; got %d", len(two))
	}
	c := <-two
	if err = m.store.RecoverCommandJobs(ctx); err != nil {
		t.Fatal(err)
	}
	if resumed, err := m.store.ResumeCommandContinuation(ctx, c); err != nil || resumed.ID != c.ID {
		t.Fatalf("unsent claim did not retain identity: %+v, %v", resumed, err)
	}
	if err = m.store.FenceCommandContinuationSend(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err = m.store.RecoverCommandJobs(ctx); err != nil {
		t.Fatal(err)
	}
	if err = m.store.FenceCommandContinuationSend(ctx, c); !errors.Is(err, store.ErrCommandJobConflict) {
		t.Fatalf("possibly sent claim could be re-sent: %v", err)
	}
	unsent, err := m.store.ClaimCommandContinuation(ctx, revoked.ID, revoked.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.store.RevokeCommandJobOrigin(ctx, revoked.RunID); err != nil {
		t.Fatal(err)
	}
	if err = m.store.FenceCommandContinuationSend(ctx, unsent); !errors.Is(err, store.ErrCommandJobConflict) {
		t.Fatalf("revoked claim reached send fence: %v", err)
	}
}
