//go:build darwin || linux

package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func boundOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func boundRepo(t *testing.T) (*store.Store, *worktree.Manager, string, string) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	repo := evalSymlinks(t, t.TempDir())
	db, err := store.Open(filepath.Join(dir, "state.db"))
	boundOK(t, err)
	t.Cleanup(func() { db.Close() })
	configureTestRoster(t, db)
	p, err := db.GetProject(ctx, "proj_botsteam")
	boundOK(t, err)
	p.RootPath = repo
	boundOK(t, db.UpsertProject(ctx, p))
	boundOK(t, os.WriteFile(filepath.Join(repo, "identity.txt"), []byte("MAIN"), 0600))
	for _, args := range [][]string{{"init", "-q"}, {"add", "identity.txt"}, {"-c", "user.name=Tester", "-c", "user.email=test@example.com", "commit", "-qm", "base"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		boundOK(t, cmd.Run())
	}
	return db, worktree.NewManager(dir), dir, repo
}
func boundConversation(t *testing.T, db *store.Store, m *worktree.Manager, repo, name string) core.ExecutionBinding {
	t.Helper()
	ctx := t.Context()
	const project = "proj_botsteam"
	c, err := db.CreateConversation(ctx, project, name)
	boundOK(t, err)
	info, err := m.Ensure(ctx, project, repo, name)
	boundOK(t, err)
	b, err := db.CreateExecutionBinding(ctx, core.ExecutionBinding{ID: "wb_" + name, ProjectID: project, ConversationID: c.ID, Generation: 1, Scope: name, Kind: core.BindingManaged, RepositoryRoot: info.RepositoryRoot, RepositoryIdentity: info.RepositoryIdentity, CommonDir: info.CommonDir, CanonicalRoot: info.CanonicalRoot, BaseCommit: info.BaseCommit, BaseTree: info.BaseTree})
	boundOK(t, err)
	boundOK(t, db.ReadyExecutionBinding(ctx, b, info.WorktreeIdentity, info.HeadSHA))
	boundOK(t, db.SelectExecution(ctx, project, c.ID, core.ExecutionRef{BindingID: b.ID, Generation: 1}))
	b, err = db.ExecutionBinding(ctx, b.ID)
	boundOK(t, err)
	return b
}
func TestExecutionManagedPiRoots(t *testing.T) {
	db, m, dir, repo := boundRepo(t)
	ctx := t.Context()
	a := boundConversation(t, db, m, repo, "AAAA")
	b := boundConversation(t, db, m, repo, "BBBB")
	shared, err := db.CreateConversation(ctx, a.ProjectID, "MAIN")
	boundOK(t, err)
	for _, x := range []core.ExecutionBinding{a, b} {
		boundOK(t, os.WriteFile(filepath.Join(x.CanonicalRoot, "identity.txt"), []byte(x.Scope), 0600))
	}
	script := fakePiScript(t, dir, "BOTSTEAM_CONTEXT_HELPER", "TestContextPiHelper")
	trace := filepath.Join(dir, "trace")
	t.Setenv("BOTSTEAM_CONTEXT_TRACE", trace)
	e := NewEngine(db, Options{Worktrees: m, PiPath: script, AgentDir: filepath.Join(dir, "agent"), SessionDir: filepath.Join(dir, "sessions"), PrepareManagedRun: func(ctx context.Context, task *core.Task, p *core.Project, _ *core.Employee, run string, target core.ExecutionTarget) (RunSetup, error) {
		live, err := db.RunExecution(ctx, run)
		if err != nil || live.BindingID != target.Ref.BindingID || live.LeaseEpoch != target.LeaseEpoch || target.PolicyRoot != repo || target.Root != p.RootPath {
			return RunSetup{}, errors.New("unfrozen target")
		}
		data, err := os.ReadFile(filepath.Join(target.Root, "identity.txt"))
		if err != nil || string(data) != task.Title {
			return RunSetup{}, errors.New("wrong workspace")
		}
		return RunSetup{}, nil
	}})
	t.Cleanup(func() { boundOK(t, e.Close(context.Background())) })
	for _, x := range []core.ExecutionBinding{{ConversationID: shared.ID, Scope: "MAIN"}, a, b} {
		task := contextTurn(t, e, db, SubmitTaskRequest{ProjectID: a.ProjectID, ConversationID: x.ConversationID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: x.Scope})
		ref, err := db.TaskExecution(ctx, task.ID)
		boundOK(t, err)
		if ref.BindingID != x.ID {
			t.Fatal(ref)
		}
		if x.ID != "" {
			current, err := db.ExecutionBinding(ctx, x.ID)
			boundOK(t, err)
			if current.State != core.BindingRetained || current.WorkspaceRev != 1 {
				t.Fatal(current)
			}
			before, after, err := db.TurnBoundaries(ctx, task.ID)
			boundOK(t, err)
			if before.Identity != x.WorktreeIdentity || after.Identity != x.WorktreeIdentity {
				t.Fatal(before, after)
			}
		}
	}
	roots := map[string]int{}
	for _, row := range contextTrace(t, trace) {
		if cwd, ok := row["cwd"].(string); ok {
			roots[cwd]++
		}
	}
	if roots[repo] != 1 || roots[a.CanonicalRoot] != 1 || roots[b.CanonicalRoot] != 1 {
		t.Fatal(roots)
	}
}
func TestExecutionNoBrokerAndRecovery(t *testing.T) {
	db, m, dir, repo := boundRepo(t)
	ctx := t.Context()
	a := boundConversation(t, db, m, repo, "ready")
	b := boundConversation(t, db, m, repo, "lost")
	_, err := db.AcquireExecutionLease(ctx, b, "previous", "execute", time.Minute)
	boundOK(t, err)
	orphan := filepath.Join(dir, "worktrees", a.ProjectID, "unregistered")
	boundOK(t, os.Mkdir(orphan, 0700))
	e := NewEngine(db, Options{Worktrees: m, PrepareRun: func(context.Context, *core.Task, *core.Project, *core.Employee, string) (RunSetup, error) {
		t.Error("legacy host reached")
		return RunSetup{}, nil
	}})
	t.Cleanup(func() { e.Close(context.Background()) })
	current, err := db.ExecutionBinding(ctx, b.ID)
	boundOK(t, err)
	if current.State != core.BindingQuarantined || current.LeaseOwner != "previous" {
		t.Fatal(current)
	}
	if _, err = os.Stat(orphan); err != nil {
		t.Fatal(err)
	}
	req := SubmitTaskRequest{ProjectID: a.ProjectID, ConversationID: a.ConversationID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "must not run"}
	if _, err = e.SubmitTask(ctx, req); !errors.Is(err, store.ErrExecutionBroker) {
		t.Fatal(err)
	}
	emp, err := db.GetEmployee(ctx, req.AssignedEmployeeID)
	boundOK(t, err)
	emp.FallbackProviderID = core.ACPProviderID
	emp.FallbackModelID = "model"
	boundOK(t, db.UpsertEmployee(ctx, emp))
	if _, err = e.SubmitTask(ctx, req); !errors.Is(err, store.ErrIsolationACP) {
		t.Fatal(err)
	}
	tasks, err := db.ListConversationTasks(ctx, a.ProjectID, a.ConversationID)
	boundOK(t, err)
	if len(tasks) != 0 {
		t.Fatal("failed admission persisted tasks")
	}
}

func TestExecutionRecoveryNeverReplays(t *testing.T) {
	db, m, _, repo := boundRepo(t)
	ctx := t.Context()
	removed := boundConversation(t, db, m, repo, "gone")
	boundOK(t, db.TransitionExecutionBinding(ctx, removed, core.BindingRetained, ""))
	removed.State = core.BindingRetained
	removed.Revision++
	boundOK(t, db.TransitionExecutionBinding(ctx, removed, core.BindingRemoving, ""))
	boundOK(t, m.Remove(ctx, removed.ProjectID, repo, removed.Scope))
	opBound := boundConversation(t, db, m, repo, "unsettled")
	lease, err := db.AcquireExecutionLease(ctx, opBound, "old", "merge", time.Minute)
	boundOK(t, err)
	op, _, err := db.BeginExecutionOperation(ctx, lease, store.ExecutionOperation{ID: "op", State: "preparing", Action: "merge", RequestID: "intent", RequestDigest: "digest", ManifestJSON: `{}`})
	boundOK(t, err)
	boundOK(t, db.AdvanceExecutionOperation(ctx, lease, op, "applying", "", ""))
	pending := opBound
	pending.ID = "pending"
	pending.Scope = "pending"
	pending.ConversationID = ""
	pending.CanonicalRoot = filepath.Join(filepath.Dir(pending.CanonicalRoot), pending.Scope)
	pending, err = db.CreateExecutionBinding(ctx, pending)
	boundOK(t, err)
	e := NewEngine(db, Options{Worktrees: m})
	t.Cleanup(func() { e.Close(context.Background()) })
	for id, want := range map[string]core.ExecutionBindingState{pending.ID: core.BindingQuarantined, opBound.ID: core.BindingQuarantined, removed.ID: core.BindingRemoved} {
		b, err := db.ExecutionBinding(ctx, id)
		boundOK(t, err)
		if b.State != want {
			t.Fatal(id, b.State, want)
		}
	}
	receipt, err := db.ExecutionOperation(ctx, op.ID, false)
	boundOK(t, err)
	if receipt.State != "needs_reconciliation" {
		t.Fatal(receipt)
	}
	if _, err = os.Stat(pending.CanonicalRoot); !os.IsNotExist(err) {
		t.Fatal("replayed checkout")
	}
	if _, err = os.Stat(opBound.CanonicalRoot); err != nil {
		t.Fatal("removed ambiguous checkout")
	}
}
