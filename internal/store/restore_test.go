package store

import (
	"path/filepath"
	"testing"
)

func TestRestoreIntentSurvivesRestartWithoutReplay(t *testing.T) {
	ctx := t.Context()
	db, err := Open(filepath.Join(t.TempDir(), "restore.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	o := RestoreOperation{ID: "one", RequestID: "request1", TaskID: "root", ProjectID: "project", Identity: "workspace", Manifest: `{"files":[{"path":"a"},{"path":"b"}]}`}
	if err := db.SaveRestorePreview(ctx, o); err != nil {
		t.Fatal(err)
	}
	if err := db.ClaimRestore(ctx, o); err != nil {
		t.Fatal(err)
	}
	if err := db.ClaimRestore(ctx, o); err == nil {
		t.Fatal("double claim")
	}
	o.State = "prepared"
	if err := db.AdvanceRestore(ctx, o, "preparing", nil); err != nil {
		t.Fatal(err)
	}
	o.State = "applying"
	o.Applied = 1
	if err := db.AdvanceRestore(ctx, o, "prepared", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.RecoverInterruptedRuns(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := db.RestoreOperation(ctx, o.RequestID, true)
	if err != nil || got.State != "needs_reconciliation" || got.Applied != 1 || got.Manifest != o.Manifest {
		t.Fatal(got, err)
	}
	o.ID = "two"
	o.RequestID = "request2"
	if err := db.SaveRestorePreview(ctx, o); err != nil {
		t.Fatal(err)
	}
	if err := db.ClaimRestore(ctx, o); err == nil {
		t.Fatal("uncertain workspace admitted second operation")
	}
}
