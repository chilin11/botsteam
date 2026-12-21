package store

import (
	"botsteam/internal/core"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func execOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func executionFixture(t *testing.T) (*Store, core.ExecutionBinding, string) {
	t.Helper()
	dir := t.TempDir()
	db := filepath.Join(dir, "execution.db")
	s, err := Open(db)
	execOK(t, err)
	t.Cleanup(func() { s.Close() })
	ctx := t.Context()
	execOK(t, s.migrateExecutionBindings(ctx))
	project := "proj_botsteam"
	dir, err = filepath.EvalSymlinks(dir)
	execOK(t, err)
	_, err = s.db.ExecContext(ctx, `UPDATE projects SET root_path=? WHERE id=?`, dir, project)
	execOK(t, err)
	conv, err := s.CreateConversation(ctx, project, "Workspace")
	execOK(t, err)
	rev, err := s.ProjectBindingRevision(ctx, project)
	execOK(t, err)
	b := core.ExecutionBinding{ID: "wb_test", ProjectID: project, ConversationID: conv.ID, Scope: "bt_scope", Kind: core.BindingManaged, Generation: 1, ProjectBindingRevision: rev, RepositoryIdentity: "repo", RepositoryRoot: dir, CommonDir: filepath.Join(dir, ".git"), CanonicalRoot: filepath.Join(dir, "worktrees", project, "bt_scope"), BaseCommit: strings.Repeat("a", 40), BaseTree: strings.Repeat("b", 40)}
	b, err = s.CreateExecutionBinding(ctx, b)
	execOK(t, err)
	if b.State != core.BindingPreparing || b.Revision != 1 {
		t.Fatal(b)
	}
	execOK(t, s.ReadyExecutionBinding(ctx, b, "tree", b.BaseCommit))
	b, err = s.ExecutionBinding(ctx, b.ID)
	execOK(t, err)
	if b.State != core.BindingReady || b.WorktreeIdentity != "tree" || b.ObservedHead != b.BaseCommit {
		t.Fatal(b)
	}
	return s, b, db
}
func TestExecutionLeaseCASAndRecovery(t *testing.T) {
	s, b, path := executionFixture(t)
	ctx := t.Context()
	second, err := Open(path)
	execOK(t, err)
	defer second.Close()
	start := make(chan struct{})
	type answer struct {
		b   core.ExecutionBinding
		err error
	}
	ch := make(chan answer, 2)
	for owner, db := range map[string]*Store{"one": s, "two": second} {
		go func() {
			<-start
			lease, err := db.AcquireExecutionLease(ctx, b, owner, "execute", time.Minute)
			ch <- answer{lease, err}
		}()
	}
	close(start)
	first, other := <-ch, <-ch
	if first.err != nil {
		first, other = other, first
	}
	execOK(t, first.err)
	if !errors.Is(other.err, ErrExecutionLease) {
		t.Fatal("expected single lease winner", other)
	}
	lease := first.b
	renewed, err := s.RenewExecutionLease(ctx, lease, time.Minute)
	execOK(t, err)
	if renewed.LeaseEpoch != lease.LeaseEpoch || renewed.WorkspaceRev != 0 || renewed.Revision != lease.Revision+1 {
		t.Fatal(renewed)
	}
	if err = s.ReleaseExecutionLease(ctx, lease, b.BaseCommit); !errors.Is(err, ErrExecutionLease) {
		t.Fatal(err)
	}
	execOK(t, s.ReleaseExecutionLease(ctx, renewed, b.BaseCommit))
	b, err = s.ExecutionBinding(ctx, b.ID)
	execOK(t, err)
	if b.WorkspaceRev != 1 || b.State != core.BindingRetained || b.ProjectBindingRevision != lease.ProjectBindingRevision {
		t.Fatal(b)
	}
	next, err := s.AcquireExecutionLease(ctx, b, lease.LeaseOwner, "execute", time.Minute)
	execOK(t, err)
	if next.LeaseEpoch != lease.LeaseEpoch+1 {
		t.Fatal(next)
	}
	stale := next
	stale.LeaseEpoch = lease.LeaseEpoch
	if s.ValidateExecutionLease(ctx, stale) == nil || s.ReleaseExecutionLease(ctx, stale, b.BaseCommit) == nil {
		t.Fatal("stale epoch accepted")
	}
	_, err = s.db.ExecContext(ctx, `UPDATE execution_bindings SET lease_expires_at=1 WHERE id=?`, b.ID)
	execOK(t, err)
	if _, err = s.RenewExecutionLease(ctx, next, time.Minute); err == nil {
		t.Fatal("expired lease renewed")
	}
	if _, err = s.AcquireExecutionLease(ctx, next, "new", "execute", time.Minute); err == nil {
		t.Fatal("lease stolen")
	}
	live, err := second.LiveExecutionBindings(ctx)
	execOK(t, err)
	if len(live) != 1 || live[0].State != core.BindingLeased {
		t.Fatal(live)
	}
	execOK(t, s.TransitionExecutionBinding(ctx, next, core.BindingQuarantined, "process_unknown"))
	q, err := s.ExecutionBinding(ctx, b.ID)
	execOK(t, err)
	if s.ReconcileExecutionBinding(ctx, q, "wrong", b.BaseCommit) == nil {
		t.Fatal("adopted different tree")
	}
	execOK(t, s.ReconcileExecutionBinding(ctx, q, "tree", b.BaseCommit))
}
func TestExecutionSelectionAndFrozenRuns(t *testing.T) {
	s, b, _ := executionFixture(t)
	ctx := t.Context()
	x, err := s.ConversationExecution(ctx, b.ProjectID, b.ConversationID)
	execOK(t, err)
	if x.Mode != "shared" || x.Ref != (core.ExecutionRef{}) {
		t.Fatal(x)
	}
	ref := core.ExecutionRef{BindingID: b.ID, Generation: b.Generation, ProjectBindingRevision: b.ProjectBindingRevision}
	execOK(t, s.SelectExecution(ctx, b.ProjectID, b.ConversationID, ref))
	if s.SelectExecution(ctx, b.ProjectID, b.ConversationID, ref) == nil {
		t.Fatal("stale selection accepted")
	}
	ref.SelectionRevision++
	x, err = s.ConversationExecution(ctx, b.ProjectID, b.ConversationID)
	execOK(t, err)
	if x.Ref != ref {
		t.Fatal(x)
	}
	_, err = s.db.ExecContext(ctx, `UPDATE employees SET provider_id='fixture',model_id='pi' WHERE id IN ('bot_frontend','bot_leader')`)
	execOK(t, err)
	root := &core.Task{ID: "root", ProjectID: b.ProjectID, ConversationID: b.ConversationID, Title: "root", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader}
	child := &core.Task{ID: "child", ParentID: root.ID, ProjectID: b.ProjectID, Title: "child", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect}
	execOK(t, s.CreateExecutionTasks(ctx, []*core.Task{root}, "", ref))
	stale := ref
	stale.Generation++
	if err = s.CreateExecutionTasks(ctx, []*core.Task{child}, "", stale); !errors.Is(err, ErrExecutionTask) {
		t.Fatal(err)
	}
	if task, _ := s.GetTask(ctx, child.ID); task != nil {
		t.Fatal("partial task")
	}
	execOK(t, s.CreateExecutionTasks(ctx, []*core.Task{child}, "", ref))
	if err = s.SelectExecution(ctx, b.ProjectID, b.ConversationID, core.ExecutionRef{SelectionRevision: 1}); !errors.Is(err, ErrExecutionBusy) {
		t.Fatal(err)
	}
	lease, err := s.AcquireExecutionLease(ctx, b, "owner", "execute", time.Minute)
	execOK(t, err)
	for _, task := range []*core.Task{root, child} {
		frozen, err := s.TaskExecution(ctx, task.ID)
		execOK(t, err)
		if frozen != ref {
			t.Fatal(frozen)
		}
		run := &core.Run{ID: "run-" + task.ID, TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunStarting}
		wrong := lease
		wrong.LeaseEpoch++
		if s.CreateExecutionRun(ctx, run, wrong) == nil {
			t.Fatal("bad epoch accepted")
		}
		execOK(t, s.CreateExecutionRun(ctx, run, lease))
		holder, err := s.RunExecution(ctx, run.ID)
		execOK(t, err)
		if holder.LeaseEpoch != lease.LeaseEpoch || holder.BindingID != lease.ID {
			t.Fatal(holder)
		}
	}
	holders, err := s.ActiveExecutionRuns(ctx, b.ID)
	execOK(t, err)
	if len(holders) != 2 {
		t.Fatal(holders)
	}
	for _, h := range holders {
		if s.ReleaseExecutionLease(ctx, lease, b.BaseCommit) == nil {
			t.Fatal("released with live runs")
		}
		execOK(t, s.ReleaseExecutionRun(ctx, h.RunID, lease))
		execOK(t, s.UpdateTaskStatus(ctx, h.TaskID, core.TaskCompleted))
	}
	execOK(t, s.ReleaseExecutionLease(ctx, lease, b.BaseCommit))
	b, err = s.ExecutionBinding(ctx, b.ID)
	execOK(t, err)
	execOK(t, s.TransitionExecutionBinding(ctx, b, core.BindingRemoving, ""))
	b, err = s.ExecutionBinding(ctx, b.ID)
	execOK(t, err)
	execOK(t, s.TransitionExecutionBinding(ctx, b, core.BindingRemoved, ""))
	x, err = s.ConversationExecution(ctx, b.ProjectID, b.ConversationID)
	execOK(t, err)
	if x.Mode != "closed" || x.Ref.SelectionRevision != 2 || x.Ref.BindingID != "" {
		t.Fatal(x)
	}
	if frozen, err := s.TaskExecution(ctx, root.ID); err != nil || frozen != ref {
		t.Fatal(frozen, err)
	}
}
func TestExecutionOperationIdempotencyAndEpoch(t *testing.T) {
	s, b, _ := executionFixture(t)
	ctx := t.Context()
	b, err := s.AcquireExecutionLease(ctx, b, "instance", "branch", time.Minute)
	execOK(t, err)
	intent := ExecutionOperation{ID: "op", RequestID: "req", State: "preparing", Action: "branch", RequestDigest: "digest", ManifestJSON: "{}"}
	op, fresh, err := s.BeginExecutionOperation(ctx, b, intent)
	execOK(t, err)
	if !fresh {
		t.Fatal(op)
	}
	replay, fresh, err := s.BeginExecutionOperation(ctx, b, intent)
	execOK(t, err)
	if fresh || replay.ID != op.ID {
		t.Fatal(replay)
	}
	intent.RequestDigest = "different"
	if _, _, err = s.BeginExecutionOperation(ctx, b, intent); !errors.Is(err, ErrExecutionRequest) {
		t.Fatal(err)
	}
	l, err := s.AcquireRepositoryLease(ctx, op.ID, time.Minute)
	execOK(t, err)
	if _, err = s.AcquireRepositoryLease(ctx, op.ID, time.Minute); !errors.Is(err, ErrExecutionBusy) {
		t.Fatal(err)
	}
	if s.ReleaseRepositoryLease(ctx, l) == nil {
		t.Fatal("unresolved repository lease released")
	}
	execOK(t, s.AdvanceExecutionOperation(ctx, b, op, "applying", "", ""))
	ops, err := s.PendingExecutionOperations(ctx)
	execOK(t, err)
	if len(ops) != 1 {
		t.Fatal(ops)
	}
	op = ops[0]
	wrong := b
	wrong.LeaseEpoch++
	if s.AdvanceExecutionOperation(ctx, wrong, op, "committed", "{}", "") == nil {
		t.Fatal("cross epoch publication")
	}
	execOK(t, s.AdvanceExecutionOperation(ctx, b, op, "committed", "{}", ""))
	execOK(t, s.ReleaseRepositoryLease(ctx, l))
	execOK(t, s.ReleaseExecutionLease(ctx, b, b.BaseCommit))
	if _, _, err = s.BeginExecutionOperation(ctx, b, ExecutionOperation{ID: "stale", Action: "merge", State: "preview", RequestDigest: "stale", ManifestJSON: "{}", ExpiresAt: 1}); err == nil {
		t.Fatal("expired preview")
	}
}
func TestExecutionSharedNoFreeze(t *testing.T) {
	s, b, _ := executionFixture(t)
	ctx := context.Background()
	task := &core.Task{ID: "old", ProjectID: b.ProjectID, Title: "legacy", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
	execOK(t, s.CreateTask(ctx, task))
	ref, err := s.TaskExecution(ctx, task.ID)
	execOK(t, err)
	if ref != (core.ExecutionRef{}) {
		t.Fatal(ref)
	}
	execOK(t, s.CreateExecutionRun(ctx, &core.Run{TaskID: task.ID, ID: "old-run", EmployeeID: task.AssignedEmployeeID, Status: core.RunStarting}, core.ExecutionBinding{}))
	h, err := s.RunExecution(ctx, "old-run")
	execOK(t, err)
	if h.BindingID != "" {
		t.Fatal(h)
	}
}

func TestExecutionReadyRegistrationAndGeneration(t *testing.T) {
	s, b, _ := executionFixture(t)
	ctx := t.Context()
	owner, scope, err := s.ManagedRoot(ctx, b.WorktreeIdentity)
	execOK(t, err)
	if owner != b.ProjectID || scope != b.Scope {
		t.Fatal(owner, scope)
	}
	other, err := s.CreateConversation(ctx, b.ProjectID, "Other")
	execOK(t, err)
	if err = s.SelectExecution(ctx, b.ProjectID, other.ID, core.ExecutionRef{BindingID: b.ID, Generation: b.Generation, ProjectBindingRevision: b.ProjectBindingRevision}); !errors.Is(err, ErrExecutionSelection) {
		t.Fatalf("cross-conversation selection: %v", err)
	}
	candidate := b
	candidate.ID = "wb_next"
	candidate.Scope = "bt_next"
	candidate.Generation++
	candidate.CanonicalRoot = filepath.Join(filepath.Dir(b.CanonicalRoot), candidate.Scope)
	if _, err = s.CreateExecutionBinding(ctx, candidate); err == nil {
		t.Fatal("duplicate live conversation")
	}
	execOK(t, s.TransitionExecutionBinding(ctx, b, core.BindingRetained, ""))
	b, err = s.ExecutionBinding(ctx, b.ID)
	execOK(t, err)
	execOK(t, s.TransitionExecutionBinding(ctx, b, core.BindingRemoving, ""))
	b, err = s.ExecutionBinding(ctx, b.ID)
	execOK(t, err)
	execOK(t, s.TransitionExecutionBinding(ctx, b, core.BindingRemoved, ""))
	candidate.Generation = 1
	if _, err = s.CreateExecutionBinding(ctx, candidate); err == nil {
		t.Fatal("generation reused")
	}
	candidate.Generation++
	pending, err := s.CreateExecutionBinding(ctx, candidate)
	execOK(t, err)
	if err = s.ReadyExecutionBinding(ctx, pending, b.WorktreeIdentity, b.BaseCommit); err == nil {
		t.Fatal("old identity adopted")
	}
	observed, err := s.ExecutionBinding(ctx, pending.ID)
	execOK(t, err)
	if observed.State != core.BindingPreparing || observed.WorktreeIdentity != "" || observed.Revision != 1 {
		t.Fatal("failed registration did not roll back", observed)
	}
	execOK(t, s.ReadyExecutionBinding(ctx, pending, "next-identity", b.BaseCommit))
}

func TestExecutionPreviewReceiptRecovery(t *testing.T) {
	s, b, path := executionFixture(t)
	ctx := t.Context()
	preview := ExecutionOperation{ID: "op_preview", State: "preview", Action: "merge", ManifestJSON: `{"v":1}`, RequestDigest: "merge-digest", ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	op, fresh, err := s.BeginExecutionOperation(ctx, b, preview)
	execOK(t, err)
	if !fresh {
		t.Fatal(op)
	}
	lease, err := s.AcquireExecutionLease(ctx, b, "owner", "merge", time.Minute)
	execOK(t, err)
	op.RequestID = "merge-request"
	execOK(t, s.AdvanceExecutionOperation(ctx, lease, op, "preparing", "", ""))
	op, err = s.ExecutionOperation(ctx, op.RequestID, true)
	execOK(t, err)
	if op.LeaseEpoch != lease.LeaseEpoch || op.State != "preparing" {
		t.Fatal(op)
	}
	repoLease, err := s.AcquireRepositoryLease(ctx, op.ID, time.Minute)
	execOK(t, err)
	execOK(t, s.AdvanceExecutionOperation(ctx, lease, op, "applying", "", ""))
	op, err = s.ExecutionOperation(ctx, op.ID, false)
	execOK(t, err)
	_, err = s.db.ExecContext(ctx, `UPDATE execution_repository_leases SET expires_at=1 WHERE repository_identity=?`, repoLease.RepositoryIdentity)
	execOK(t, err)
	if s.AdvanceExecutionOperation(ctx, lease, op, "committed", "{}", "") == nil {
		t.Fatal("expired repository publication accepted")
	}
	next, err := Open(path)
	execOK(t, err)
	defer next.Close()
	pending, err := next.PendingExecutionOperations(ctx)
	execOK(t, err)
	if len(pending) != 1 || pending[0].State != "applying" {
		t.Fatal(pending)
	}
	if _, err = next.AcquireRepositoryLease(ctx, op.ID, time.Minute); err == nil {
		t.Fatal("stole expired operation")
	}
	execOK(t, next.AdvanceExecutionOperation(ctx, lease, op, "needs_reconciliation", "", "uncertain"))
	op, err = next.ExecutionOperation(ctx, op.ID, false)
	execOK(t, err)
	execOK(t, next.AdvanceExecutionOperation(ctx, lease, op, "rejected", "{}", "confirmed_no_change"))
	execOK(t, next.ReleaseRepositoryLease(ctx, repoLease))
}
