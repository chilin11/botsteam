package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

func relinkTestProject(id, root string) core.Project {
	return core.Project{ID: id, Name: id, RootPath: root, Mode: core.ModeLeader,
		LeaderEmployeeID: "bot_leader", DefaultEmployeeID: "bot_backend_senior", SettingsJSON: "{}"}
}

func relinkTestLocal(t *testing.T, p core.Project, next string, rev int64) ProjectRelinkRequest {
	t.Helper()
	next, err := filepath.EvalSymlinks(next)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(next)
	if err != nil {
		t.Fatal(err)
	}
	return ProjectRelinkRequest{Source: p, Target: ProjectRelinkTarget{RootPath: next, LocalIdentity: info},
		ExpectedBindingRevision: rev, VerifyTarget: func() error { return nil }}
}

func TestProjectRelinkRollbackRestartAndReturn(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dsn, legacy := filepath.Join(dir, "state.db"), filepath.Join(dir, "grants.json")
	db, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = db.MigrateProjectRelink(ctx); err != nil {
		t.Fatal(err)
	}
	source := relinkTestProject("proj_relink_src", t.TempDir())
	source.RootPath = relinkTestLocal(t, source, source.RootPath, 0).Target.RootPath
	source.SettingsJSON = `{"chosen":"keep"}`
	if err = db.UpsertProject(ctx, &source); err != nil {
		t.Fatal(err)
	}
	history := &core.Task{ID: "task_relink_keep", ProjectID: source.ID, Title: "keep history", Mode: core.ModeLeader,
		AssignedEmployeeID: source.LeaderEmployeeID}
	if err = db.CreateTask(ctx, history); err != nil {
		t.Fatal(err)
	}
	if err = db.FinalizeTask(ctx, history.ID, "", core.TaskCompleted, core.RunSettled, "keep result", "", nil); err != nil {
		t.Fatal(err)
	}
	req := relinkTestLocal(t, source, t.TempDir(), 0)
	other := relinkTestProject("proj_relink_shell", req.Target.RootPath)
	if err = db.CreateProjectRelinkPlaceholder(ctx, &other); err != nil {
		t.Fatal(err)
	}
	req.AbsorbableProjectID = other.ID
	grant := permissions.Policy{ProjectID: source.ID, Root: source.RootPath, Capabilities: []string{"shell"}}
	legacyBytes, _ := json.Marshal(map[string]permissions.Policy{source.ID: grant})
	if err = os.WriteFile(legacy, legacyBytes, 0600); err != nil {
		t.Fatal(err)
	}
	load := func() *permissions.Broker {
		t.Helper()
		b := permissions.New(time.Second, nil)
		if err := b.LoadPolicies(legacy, db); err != nil {
			t.Fatal(err)
		}
		if err := b.SetDefaultMode("trusted"); err != nil {
			t.Fatal(err)
		}
		return b
	}
	broker := load()
	assertRoot := func(id, root string) *core.Project {
		t.Helper()
		p, err := db.GetProject(ctx, id)
		if err != nil || p == nil || p.RootPath != root {
			t.Fatalf("project %q: %+v %v", id, p, err)
		}
		return p
	}
	assertExplicitEmpty := func(b *permissions.Broker, p core.Project, rev int64) {
		t.Helper()
		state := b.PolicyState(p.ID, p.RootPath)
		if state.InheritsDefault || len(state.Capabilities) != 0 || state.BindingRevision != rev {
			t.Fatalf("binding %d did not explicitly deny prior grants: %+v", rev, state)
		}
	}
	// Fail after revoke, optional shell deletion, and path update have occurred.
	if _, err = db.db.Exec(`CREATE TRIGGER relink_force_rollback BEFORE INSERT ON project_path_changes BEGIN SELECT RAISE(ABORT,'forced relink failure'); END`); err != nil {
		t.Fatal(err)
	}
	if got, err := db.RelinkProject(ctx, req); err == nil || got != nil {
		t.Fatalf("expected rollback, got %+v, %v", got, err)
	}
	assertRoot(source.ID, source.RootPath)
	assertRoot(other.ID, other.RootPath)
	if state := broker.PolicyState(source.ID, source.RootPath); state.BindingRevision != 0 || !slices.Equal(state.Capabilities, grant.Capabilities) {
		t.Fatalf("rollback revoked the original grant: %+v", state)
	}
	if change, err := db.LatestProjectPathChange(ctx, source.ID, 0); err != nil || change != nil {
		t.Fatalf("rolled back event is visible: %+v %v", change, err)
	}
	if _, err = db.db.Exec(`DROP TRIGGER relink_force_rollback`); err != nil {
		t.Fatal(err)
	}

	got, err := db.RelinkProject(ctx, req)
	if err != nil || got.AbsorbedProjectID != other.ID || got.BindingRevision != 1 {
		t.Fatalf("relink: %+v %v", got, err)
	}
	if p, err := db.GetProject(ctx, other.ID); err != nil || p != nil {
		t.Fatalf("placeholder survived: %+v %v", p, err)
	}
	if p := assertRoot(source.ID, req.Target.RootPath); p.SettingsJSON != source.SettingsJSON || p.Name != source.Name || !p.CreatedAt.Equal(source.CreatedAt) {
		t.Fatalf("source metadata changed: %+v", p)
	}
	if kept, err := db.GetTask(ctx, history.ID); err != nil || kept == nil || kept.Title != history.Title || kept.ProjectID != source.ID {
		t.Fatalf("source history changed: %+v %v", kept, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	// Simulate a process exiting without any broker invalidation or follow-up job.
	// The persisted new binding and explicit empty policy must already be safe.
	db, err = Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	broker = load() // the old grant is still on disk in legacy JSON
	assertExplicitEmpty(broker, got.Project, 1)
	if change, err := db.LatestProjectPathChange(ctx, source.ID, 0); err != nil || change == nil || change.BindingRevision != 1 || change.AbsorbedProjectID != other.ID {
		t.Fatalf("committed event missing after restart: %+v %v", change, err)
	}
	back, err := db.RelinkProject(ctx, relinkTestLocal(t, got.Project, source.RootPath, 1))
	if err != nil || back.BindingRevision != 2 {
		t.Fatalf("relocating back: %+v %v", back, err)
	}
	assertExplicitEmpty(broker, back.Project, 2)
	oldRevision := int64(0)
	if err = broker.SetPolicyAt(grant, &oldRevision); !errors.Is(err, permissions.ErrPolicyBindingChanged) {
		t.Fatalf("expired grant succeeded on the same root: %v", err)
	}
}

func TestProjectRelinkRejectsOccupiedTarget(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.MigrateProjectRelink(ctx); err != nil {
		t.Fatal(err)
	}
	source := relinkTestProject("proj_relink_src", t.TempDir())
	if err = db.UpsertProject(ctx, &source); err != nil {
		t.Fatal(err)
	}
	req := relinkTestLocal(t, source, t.TempDir(), 0)
	for _, scenario := range []struct {
		name string
		mark bool
		add  string
	}{
		{"legacy unmarked", false, ""},
		{"draft attachment", true, `INSERT INTO attachments(id,project_id,conversation_id,channel,employee_id,name,mime_type,size,kind,extracted_text,digest,created_at) VALUES('draft',?,'','project','','draft','text/plain',0,'text','','',CURRENT_TIMESTAMP)`},
		{"explicit memory policy", true, `INSERT INTO project_memory_policy VALUES(?,'off',1,CURRENT_TIMESTAMP)`},
		{"independent permission", true, `INSERT INTO project_permissions(project_id,root,capabilities,explicit) VALUES(?,'/fixture','[]',1)`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			other := relinkTestProject(core.NewID("proj"), req.Target.RootPath)
			if scenario.mark {
				err = db.CreateProjectRelinkPlaceholder(ctx, &other)
			} else {
				err = db.UpsertProject(ctx, &other)
			}
			if err != nil {
				t.Fatal(err)
			}
			if scenario.add != "" {
				if _, err = db.db.Exec(scenario.add, other.ID); err != nil {
					t.Fatal(err)
				}
			}
			req.AbsorbableProjectID = other.ID // even an external proof is insufficient
			_, err := db.RelinkProject(ctx, req)
			var conflict *RelinkConflict
			if !errors.As(err, &conflict) || conflict.ProjectID != other.ID || conflict.Name != other.Name {
				t.Fatalf("conflict metadata: %+v %v", conflict, err)
			}
			if current, err := db.GetProject(ctx, other.ID); err != nil || current == nil || !current.UpdatedAt.Equal(other.UpdatedAt) {
				t.Fatalf("conflict modified target: %+v %v", current, err)
			}
			if current, err := db.GetProject(ctx, source.ID); err != nil || current == nil || current.RootPath != source.RootPath || !current.UpdatedAt.Equal(source.UpdatedAt) {
				t.Fatalf("conflict modified source: %+v %v", current, err)
			}
			if _, err := db.db.Exec(`DELETE FROM projects WHERE id=?`, other.ID); err != nil {
				t.Fatal(err)
			}
		})
	}
}
