//go:build darwin || linux

package api

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func (f *workspaceFixture) reconcileOperation(id string, manual bool, code int) map[string]any {
	f.t.Helper()
	return f.call("POST", "/api/workspace-operations/"+id+"/reconcile", f.s.LoginToken(), true, map[string]any{"project_id": f.project, "confirm": true, "verified_externally": manual}, code)
}
func TestWorkspaceObserveCreation(t *testing.T) {
	for _, stage := range []string{"absent", "partial", "witness", "registered"} {
		t.Run(stage, func(t *testing.T) {
			ctx := t.Context()
			f := workspaceTest(t, true)
			m := f.s.worktreeManager()
			x, err := m.PlanCreate(ctx, f.project, f.root, "new")
			f.must(err)
			b, op, err := f.db.ReserveWorkspaceCreation(ctx, core.ExecutionBinding{ID: "wb_new", Kind: core.BindingManaged, ConversationID: f.conv, ProjectID: f.project, Generation: 1, Scope: "new", RepositoryRoot: x.RepositoryRoot, RepositoryIdentity: x.RepositoryIdentity, CommonDir: x.CommonDir, CanonicalRoot: x.CanonicalRoot, BaseTree: x.BaseTree, BaseCommit: x.BaseCommit}, store.ExecutionOperation{Action: "create", RequestID: "request", ID: "create", RequestDigest: "digest", ManifestJSON: jsonString(map[string]any{"base_commit": x.BaseCommit, "selection_revision": 0})}, 0)
			f.must(err)
			if stage != "absent" {
				info, err := m.Ensure(ctx, f.project, f.root, b.Scope)
				f.must(err)
				if stage == "registered" {
					f.must(f.db.ReadyExecutionBinding(ctx, b, info.WorktreeIdentity, info.HeadSHA))
					b, err = f.db.ExecutionBinding(ctx, b.ID)
					f.must(err)
				}
				if stage == "witness" {
					hash, err := worktree.CreationWitness(ctx, b.CanonicalRoot)
					f.must(err)
					f.must(f.db.WitnessCreation(ctx, b, op, jsonString(map[string]any{"base_commit": x.BaseCommit, "selection_revision": 0, "identity": info.WorktreeIdentity, "checkout_digest": hash})))
				}
			}
			f.must(f.db.QuarantineWorkspaceOperation(ctx, b, op))
			if stage == "partial" {
				v := f.reconcileOperation(op.ID, true, 409)
				if v["manual_verification_required"] != true {
					t.Fatal(v)
				}
				if _, err = f.db.RepositoryLease(ctx, b.RepositoryIdentity); err != nil {
					t.Fatal("uncertain creation unlocked")
				}
				return
			}
			result := f.reconcileOperation(op.ID, false, 200)
			current, err := f.db.ExecutionBinding(ctx, b.ID)
			f.must(err)
			if stage == "absent" {
				if result["state"] != "rejected" || current.State != core.BindingRemoved {
					t.Fatal(result, current)
				}
				if _, err = os.Stat(b.CanonicalRoot); !os.IsNotExist(err) {
					t.Fatal("creation replayed")
				}
			} else {
				if current.State != core.BindingRetained || result["state"] != "committed" {
					t.Fatal(current, result)
				}
				owner, scope, err := f.db.ManagedRoot(ctx, current.WorktreeIdentity)
				f.must(err)
				if owner != b.ProjectID || scope != b.Scope {
					t.Fatal(owner, scope)
				}
			}
			if _, err = f.db.RepositoryLease(ctx, b.RepositoryIdentity); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("repository still held", err)
			}
			sel, err := f.db.ConversationExecution(ctx, f.project, f.conv)
			f.must(err)
			if sel.Mode != "shared" {
				t.Fatal("reconciliation switched workspace")
			}
		})
	}
}
func TestWorkspaceObserveSetup(t *testing.T) {
	for _, started := range []bool{false, true} {
		ctx := t.Context()
		f := workspaceTest(t, true)
		f.create()
		b, err := f.db.AcquireExecutionLease(ctx, f.b, "engine", "setup", time.Minute)
		f.must(err)
		op, _, err := f.db.BeginExecutionOperation(ctx, b, store.ExecutionOperation{ID: "setup", RequestID: "run", RequestDigest: "setup-digest", Action: "setup", State: "preparing", ManifestJSON: `{"script_sha":"test"}`})
		f.must(err)
		if started {
			f.must(f.db.AdvanceExecutionOperation(ctx, b, op, "applying", "", ""))
			op.State = "applying"
		}
		f.must(f.db.QuarantineWorkspaceOperation(ctx, b, op))
		if started {
			if x := f.reconcileOperation(op.ID, false, 409); x["manual_verification_required"] != true {
				t.Fatal(x)
			}
		}
		res := f.reconcileOperation(op.ID, started, 200)
		if res["state"] != "rejected" || res["verified_externally"] != started || res["replayed"] != false {
			t.Fatal(res)
		}
		current, err := f.db.ExecutionBinding(ctx, b.ID)
		f.must(err)
		if current.State != core.BindingRetained || current.LeaseOwner != "" {
			t.Fatal(current)
		}
	}
}
func TestWorkspaceObserveUnpublishedFinish(t *testing.T) {
	f := workspaceTest(t, true)
	f.create()
	ctx := t.Context()
	p := f.preview("branch", "not-created")
	op, err := f.db.ExecutionOperation(ctx, p["preview_id"].(string), false)
	f.must(err)
	b, err := f.db.AcquireExecutionLease(ctx, f.b, "engine", "branch", time.Minute)
	f.must(err)
	f.must(f.db.ClaimWorkspaceFinish(ctx, b, op, 1, "request", "digest"))
	op, err = f.db.ExecutionOperation(ctx, op.ID, false)
	f.must(err)
	_, err = f.db.AcquireRepositoryLease(ctx, op.ID, time.Minute)
	f.must(err)
	f.must(f.db.AdvanceExecutionOperation(ctx, b, op, "applying", "", ""))
	op.State = "applying"
	f.must(f.db.QuarantineWorkspaceOperation(ctx, b, op))
	res := f.reconcileOperation(op.ID, false, 200)
	if res["state"] != "rejected" || res["reason"] != "not_applied" {
		t.Fatal(res)
	}
	if f.git("branch", "--list", "not-created") != "" {
		t.Fatal("branch replay")
	}
	if _, err = os.Stat(filepath.Join(b.CanonicalRoot, "app.txt")); err != nil {
		t.Fatal(err)
	}
}
