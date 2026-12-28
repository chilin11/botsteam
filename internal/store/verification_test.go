package store

import (
	"testing"
	"time"

	"botsteam/internal/verification"
)

func verificationReceipt() verification.Evidence {
	now := time.Now().UTC()
	code := 0
	e := verification.Evidence{ID: "ev", ProjectID: "proj_botsteam", TaskID: "root", RunID: "run", CallID: "call", StartedAt: now, FinishedAt: now.Add(time.Second), CleanupConfirmed: true, ExitCode: &code}
	in := verification.Inputs{Identity: "local", Command: "go vet ./...", CWD: ".", Environment: map[string]string{"GOARCH": "arm64", "TOKEN": "secret"}, Toolchain: "go", ClosedInputs: true, Offline: true, Deterministic: true, WriteEpoch: "epoch"}
	s := verification.Fingerprint(in, verification.Digest("tree"), verification.Digest("deps"))
	return verification.Finalize(e, s, s)
}

func TestVerificationMigrationAndIsolation(t *testing.T) {
	ctx := t.Context()
	s, _ := historyFixture(t)
	e := verificationReceipt()
	save := func(e verification.Evidence) {
		t.Helper()
		if err := s.SaveVerificationEvidence(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	query := func(project string, tasks []string, reuse bool, want int) []verification.Evidence {
		t.Helper()
		got, err := s.VerificationEvidence(ctx, project, tasks, reuse)
		if err != nil || len(got) != want {
			t.Fatalf("got %d, want %d, err %v", len(got), want, err)
		}
		return got
	}
	tasks := []string{"root", "other-task"}
	save(e)
	query(e.ProjectID, tasks, false, 0)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = BindVerificationRevision(ctx, tx, "root", "run", 1); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = s.migrate(); err != nil {
		t.Fatal(err)
	}
	got := query(e.ProjectID, tasks, true, 1)[0]
	if got.ID != e.ID || got.ExitCode == nil || *got.ExitCode != 0 || got.HandoffRevision != 1 || !got.FinishedAt.Equal(e.FinishedAt) || got.InputDigest != e.InputDigest {
		t.Fatal(got)
	}
	query("other", tasks, false, 0)
	query(e.ProjectID, nil, false, 0)
	query(e.ProjectID, []string{"keep"}, true, 0)
	historySQL(t, s, `UPDATE tasks SET status='running' WHERE id='root'`)
	query(e.ProjectID, tasks, false, 0)
	historySQL(t, s, `UPDATE tasks SET status='completed' WHERE id='root'`)
	e.HandoffRevision = 1
	e.ID = "new"
	e.CallID = "next"
	e.FinishedAt = e.FinishedAt.Add(time.Second)
	save(e)
	if got := query(e.ProjectID, tasks, true, 1)[0]; got.ID != "new" {
		t.Fatal("not latest")
	}
	query(e.ProjectID, tasks, false, 2)
	if err = s.InvalidateVerificationEvidence(ctx, "other", "root", e.ID); err != nil {
		t.Fatal(err)
	}
	query(e.ProjectID, tasks, true, 1)
	if err = s.InvalidateVerificationEvidence(ctx, e.ProjectID, "root", e.ID); err != nil {
		t.Fatal(err)
	}
	query(e.ProjectID, tasks, true, 0)
	if err = s.DeleteVerificationEvidence(ctx, "other", "root", e.ID); err != nil {
		t.Fatal(err)
	}
	query(e.ProjectID, tasks, false, 2)
	if err = s.DeleteVerificationEvidence(ctx, e.ProjectID, "root", e.ID); err != nil {
		t.Fatal(err)
	}
	query(e.ProjectID, tasks, false, 1)
	historySQL(t, s, `UPDATE handoffs SET revision=2 WHERE task_id='root'`)
	query(e.ProjectID, tasks, true, 0)
	historySQL(t, s, `DELETE FROM remote_executions WHERE run_id='run'`)
	historySQL(t, s, `DELETE FROM runs WHERE id='run'`)
	historyCount(t, s, `SELECT count(*) FROM verification_evidence`, 0)
}

func TestVerificationRejectInvalid(t *testing.T) {
	s, _ := historyFixture(t)
	ctx := t.Context()
	for i, mutate := range []func(*verification.Evidence){
		func(e *verification.Evidence) { e.ProjectID = "other" }, func(e *verification.Evidence) { e.TaskID = "keep" }, func(e *verification.Evidence) { e.RunID = "missing" }, func(e *verification.Evidence) { e.HandoffRevision = 2 },
		func(e *verification.Evidence) { e.CallID = "btlog://handle" }, func(e *verification.Evidence) { e.EnvironmentDigest = "TOKEN=secret" }, func(e *verification.Evidence) { e.ScopeDigest = "raw output" }, func(e *verification.Evidence) { e.Outcome = "passed" }, func(e *verification.Evidence) { e.CleanupConfirmed = false }, func(e *verification.Evidence) { e.PostInputDigest = verification.Digest("changed") }, func(e *verification.Evidence) {
			e.Reusable = false
			e.Outcome = verification.RecheckRequired
			e.InvalidationReason = "raw error"
		},
	} {
		e := verificationReceipt()
		mutate(&e)
		if err := s.SaveVerificationEvidence(ctx, e); err == nil {
			t.Errorf("accepted invalid receipt %d", i)
		}
	}
	historyCount(t, s, `SELECT count(*) FROM verification_evidence`, 0)
	e := verificationReceipt()
	e.HandoffRevision = 1
	e.ExitCode = nil
	e = verification.Finalize(e, verification.Snapshot{}, verification.Snapshot{})
	if err := s.SaveVerificationEvidence(ctx, e); err != nil {
		t.Fatal(err)
	}
	got, err := s.VerificationEvidence(ctx, e.ProjectID, []string{e.TaskID}, false)
	if err != nil || len(got) != 1 || got[0].ExitCode != nil || got[0].Reusable || got[0].InvalidationReason != "exit_unknown" {
		t.Fatal(got, err)
	}
}
