package api

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

func TestRuntimeProjectSingleRequest(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{store: db}
	ctx := context.Background()
	run := permissions.Run{ProjectID: "proj_botsteam"}
	first := s.withRuntimeProject(ctx, run.ProjectID)
	p, err := s.runtimeProject(first, run.ProjectID)
	if err != nil || p == nil {
		t.Fatal(err)
	}
	changed := *p
	changed.Name = "new project name"
	if err := db.UpsertProject(ctx, &changed); err != nil {
		t.Fatal(err)
	}
	again, err := s.runtimeProject(first, run.ProjectID)
	if err != nil || again != p {
		t.Fatal("snapshot not reused", err)
	}
	next := s.withRuntimeProject(ctx, run.ProjectID)
	fresh, err := s.runtimeProject(next, run.ProjectID)
	if err != nil || fresh.Name != changed.Name || fresh == p {
		t.Fatal("snapshot crossed requests", err)
	}
	canceled, cancel := context.WithCancel(next)
	cancel()
	if _, _, _, err := s.builtinPermissionContext(canceled, run, "bash", []byte(`{"command":"pwd"}`)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	run.ProjectID = "gone"
	run.Root = permissions.RemoteRootKey("authority", "root")
	if !s.runtimeIsSSH(first, run) {
		t.Fatal("missing remote must not fall back to local")
	}
}
func TestProjectBindingVisibility(t *testing.T) {
	projects := []core.Project{{ID: core.DirectorylessProjectID("bot"), DefaultEmployeeID: "bot", Mode: core.ModeDirect}, {ID: "missing", RootPath: filepath.Join(t.TempDir(), "absent")}, {ID: "ssh", Workspace: &core.WorkspaceRef{Kind: core.WorkspaceSSH}}}
	got := listProjectBindings(projects, map[string]int64{"ssh": 9})
	if len(got) != 2 || got[0].ID != "missing" || got[0].BindingRevision != 0 || !got[0].RootMissing || got[1].ID != "ssh" || got[1].BindingRevision != 9 || got[1].RootMissing {
		t.Fatalf("%+v", got)
	}
}
