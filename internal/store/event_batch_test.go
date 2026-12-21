package store

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestDeltaBatchCommitRollbackOrderAndMetrics(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "batch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var writes EventWriteWindow
	ctx := writes.Context(t.Context())
	task := &core.Task{ID: "batch", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "batch"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	wake, stop := s.SubscribeEventWake(task.ProjectID)
	defer stop()
	now := time.Now().UTC()
	rows := []Delta{{"thinking_delta", "first", now}, {"text_delta", "second", now.Add(time.Millisecond)}, {"thinking_delta", "third", now.Add(2 * time.Millisecond)}}
	if _, err = s.db.Exec(`CREATE TRIGGER middle_failure BEFORE INSERT ON events WHEN NEW.payload='second' BEGIN SELECT RAISE(ABORT,'middle failure');END`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.RecordDeltaBatch(ctx, task.ID, "run", rows); err == nil || len(got) != 0 || len(wake) != 0 {
		t.Fatal("failed transaction published", got, err)
	}
	if got, err := s.ListEvents(ctx, task.ID, 0, 10); err != nil || len(got) != 0 {
		t.Fatal("partial batch", got, err)
	}
	if _, err = s.db.Exec(`DROP TRIGGER middle_failure`); err != nil {
		t.Fatal(err)
	}
	got, err := s.RecordDeltaBatch(ctx, task.ID, "run", rows)
	if err != nil || len(got) != len(rows) || len(wake) != 1 {
		t.Fatal(got, err, len(wake))
	}
	<-wake
	saved, err := s.ListEvents(ctx, task.ID, 0, 10)
	if err != nil || len(saved) != len(rows) {
		t.Fatal(saved, err)
	}
	for i, row := range saved {
		if row.ID != got[i].ID || row.ID <= 0 || i > 0 && row.ID <= saved[i-1].ID || row.RunID != "run" || row.TaskID != task.ID || row.Type != rows[i].Type || row.Payload != rows[i].Payload || !row.CreatedAt.Equal(rows[i].CreatedAt) {
			t.Fatal(i, row, got[i])
		}
	}
	for _, bad := range [][]Delta{nil, {{Type: "question_pending"}}, make([]Delta, MaxDeltaRows+1), {{Type: "text_delta", Payload: strings.Repeat("a", MaxDeltaBytes)}, rows[0]}} {
		if _, err = s.RecordDeltaBatch(ctx, task.ID, "run", bad); err == nil || len(wake) != 0 {
			t.Fatal("invalid batch committed")
		}
	}
	large := Delta{"text_delta", strings.Repeat("b", MaxDeltaBytes+1), now}
	if single, err := s.RecordDeltaBatch(ctx, task.ID, "run", []Delta{large}); err != nil || len(single) != 1 || single[0].Payload != large.Payload || !single[0].CreatedAt.Equal(now) {
		t.Fatal("large singleton lost", err)
	}
	if _, err = s.RecordEvent(ctx, task.ID, "run", "question_pending", "{}"); err != nil {
		t.Fatal(err)
	}
	samples := writes.Snapshot()
	if len(samples) != 4 || !samples[0].Failed || samples[1].Failed || samples[1].Rows != 3 || samples[2].Rows != 1 || samples[3].Rows != 1 {
		t.Fatal(samples)
	}
	for _, sample := range samples {
		// Windows may report a sub-resolution transaction as exactly 0ns;
		// negative durations still indicate a broken monotonic measurement.
		if sample.LockWait < 0 || sample.Transaction < 0 {
			t.Fatal(sample)
		}
	}
}
