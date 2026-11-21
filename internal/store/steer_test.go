package store

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"botsteam/internal/core"
)

func TestSteerQueueConfirmationYieldAndRestart(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "steer.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	task := &core.Task{ID: "task_steer", ProjectID: "proj_botsteam", Title: "steer", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, err = s.QueueSteer(ctx, "steer_one", task.ID, "run_1", "first"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.QueueSteer(ctx, "steer_two", task.ID, "run_1", "second"); err != nil {
		t.Fatal(err)
	}
	m, err := s.ClaimSteer(ctx, task.ID, "run_1")
	if err != nil || m == nil || m.ID != "steer_one" {
		t.Fatalf("claim %+v %v", m, err)
	}
	if ev, err := s.DeliverSteer(ctx, task.ID, "run_wrong", m.ID, m.Message); err != nil || ev != nil {
		t.Fatalf("wrong run accepted %v %v", ev, err)
	}
	if ev, err := s.DeliverSteer(ctx, task.ID, "run_1", m.ID, "wrong"); err != nil || ev != nil {
		t.Fatalf("wrong text accepted %v %v", ev, err)
	}
	if events, err := s.FinishSteers(ctx, task.ID, "run_1", true, false); err != nil || len(events) != 0 {
		t.Fatalf("yield %v %v", events, err)
	}
	m, err = s.ClaimSteer(ctx, task.ID, "run_2")
	if err != nil || m.ID != "steer_one" {
		t.Fatalf("yield lost order %+v %v", m, err)
	}
	if ev, err := s.DeliverSteer(ctx, task.ID, "run_2", m.ID, m.Message); err != nil || ev == nil || ev.Type != "steer_delivered" {
		t.Fatalf("delivery %v %v", ev, err)
	}
	if ev, err := s.DeliverSteer(ctx, task.ID, "run_2", m.ID, m.Message); err != nil || ev != nil {
		t.Fatalf("duplicate confirmation %v %v", ev, err)
	}
	m, err = s.ClaimSteer(ctx, task.ID, "run_2")
	if err != nil || m.ID != "steer_two" {
		t.Fatalf("second %+v %v", m, err)
	}
	if err = s.FailRecoveredSteers(ctx); err != nil {
		t.Fatal(err)
	}
	m, err = s.GetSteer(ctx, "steer_two")
	if err != nil || m.Status != "failed" {
		t.Fatalf("restart replay %+v %v", m, err)
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	other := &core.Task{ID: "task_other", ProjectID: "proj_botsteam", Title: "other", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
	if err = s.CreateTask(ctx, other); err != nil {
		t.Fatal(err)
	}
	for _, run := range []*core.Run{{ID: "run_old", TaskID: task.ID}, {ID: "run_other", TaskID: other.ID}} {
		run.EmployeeID, run.Status = "bot_frontend", core.RunStarting
		if err = s.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		run  string
		want bool
	}{{"run_old", true}, {"run_other", false}, {"run_missing", false}} {
		if got, err := s.RunBelongsToTask(ctx, c.run, task.ID); err != nil || got != c.want {
			t.Fatalf("run ownership %s = %v %v", c.run, got, err)
		}
	}
	want := []string{"steer_queued", "steer_queued", "steer_delivered", "steer_failed"}
	if len(events) != len(want) {
		t.Fatalf("events %+v", events)
	}
	for i, event := range events {
		if event.Type != want[i] {
			t.Fatalf("events %+v", events)
		}
	}
}

func steerFanoutFixture(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fanout.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	for _, item := range []struct{ id, parent, employee string }{
		{"root", "", "bot_frontend"}, {"a", "root", "bot_frontend"},
		{"b", "a", "bot_backend_senior"}, {"other", "", "bot_frontend"},
		{"foreign", "other", "bot_backend_senior"}, {"done", "root", "bot_backend_senior"},
	} {
		task := &core.Task{ID: item.id, ParentID: item.parent, ProjectID: "proj_botsteam", Title: item.id, Mode: core.ModeDirect, AssignedEmployeeID: item.employee}
		if err := s.CreateTask(context.Background(), task); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`UPDATE tasks SET status='completed' WHERE id='done'`); err != nil {
		t.Fatal(err)
	}
	return s, path
}

func assertSteerRecipientEvent(t *testing.T, event core.Event, typ, task, run string) {
	t.Helper()
	var payload map[string]string
	if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"id": "root_msg", "recipient_task_id": task, "recipient_steer_id": task + "_msg", "employee_id": map[string]string{"a": "bot_frontend", "b": "bot_backend_senior"}[task]}
	if event.TaskID != "root" || event.Type != typ || event.RunID != run || !reflect.DeepEqual(payload, want) {
		t.Fatalf("recipient event = %+v payload=%v want=%v run=%q", event, payload, want, run)
	}
}

func TestSteerFanoutIndependentAndRecovery(t *testing.T) {
	ctx := context.Background()
	s, path := steerFanoutFixture(t)
	if err := s.CreateRun(ctx, &core.Run{ID: "ar", TaskID: "a", EmployeeID: "bot_frontend", Status: core.RunRunning}); err != nil {
		t.Fatal(err)
	}
	events, err := s.QueueSteerFanout(ctx, "root_msg", "root", "root_run", "private instruction", []SteerRecipient{{"a_msg", "a", "bot_frontend"}, {"b_msg", "b", "bot_backend_senior"}})
	if err != nil || len(events) != 3 {
		t.Fatalf("queue: %+v %v", events, err)
	}
	if events[0].Type != "steer_queued" || events[0].RunID != "root_run" || events[0].TaskID != "root" {
		t.Fatalf("root event: %+v", events[0])
	}
	assertSteerRecipientEvent(t, events[1], "steer_recipient_queued", "a", "ar")
	assertSteerRecipientEvent(t, events[2], "steer_recipient_queued", "b", "")
	for _, tc := range []struct{ task, id, run string }{{"root", "root_msg", "r"}, {"a", "a_msg", "ar"}, {"b", "b_msg", "br"}} {
		m, err := s.ClaimSteer(ctx, tc.task, tc.run)
		if err != nil || m == nil || m.ID != tc.id || m.Message != "private instruction" {
			t.Fatalf("claim %s: %+v %v", tc.task, m, err)
		}
	}
	for _, tc := range []struct{ task, run, id, text string }{{"a", "wrong", "a_msg", "private instruction"}, {"a", "ar", "b_msg", "private instruction"}, {"a", "ar", "a_msg", "wrong"}, {"b", "br", "a_msg", "private instruction"}} {
		if ev, err := s.DeliverSteer(ctx, tc.task, tc.run, tc.id, tc.text); err != nil || ev != nil {
			t.Fatalf("mismatch accepted: %+v %v", ev, err)
		}
	}
	ev, err := s.DeliverSteer(ctx, "a", "ar", "a_msg", "private instruction")
	if err != nil || ev == nil {
		t.Fatalf("deliver: %+v %v", ev, err)
	}
	assertSteerRecipientEvent(t, *ev, "steer_recipient_delivered", "a", "ar")
	if ev, err := s.DeliverSteer(ctx, "root", "r", "root_msg", "private instruction"); err != nil || ev == nil || ev.Type != "steer_delivered" {
		t.Fatalf("root deliver: %+v %v", ev, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if err := s2.FailRecoveredSteers(ctx); err != nil {
		t.Fatal(err)
	}
	m, err := s2.GetSteer(ctx, "b_msg")
	if err != nil || m == nil || m.Status != "failed" {
		t.Fatalf("recovery: %+v %v", m, err)
	}
	for _, tc := range []struct{ id, status string }{{"root_msg", "delivered"}, {"a_msg", "delivered"}} {
		m, err := s2.GetSteer(ctx, tc.id)
		if err != nil || m == nil || m.Status != tc.status {
			t.Fatalf("status: %+v %v", m, err)
		}
	}
	all, err := s2.ListEvents(ctx, "root", 0, 100)
	if err != nil || len(all) != 6 {
		t.Fatalf("root replay: %+v %v", all, err)
	}
	assertSteerRecipientEvent(t, all[5], "steer_recipient_failed", "b", "br")
	for _, id := range []string{"a", "b", "other", "foreign"} {
		events, err := s2.ListEvents(ctx, id, 0, 100)
		if err != nil || len(events) != 0 {
			t.Fatalf("event leak to %s: %+v %v", id, events, err)
		}
	}
}

func TestSteerFanoutRejectAndRollback(t *testing.T) {
	ctx := context.Background()
	s, _ := steerFanoutFixture(t)
	good := SteerRecipient{"a_msg", "a", "bot_frontend"}
	for name, recipients := range map[string][]SteerRecipient{
		"foreign":        {good, {"x", "foreign", "bot_backend_senior"}},
		"root":           {good, {"x", "root", "bot_frontend"}},
		"employee":       {good, {"x", "b", "bot_frontend"}},
		"inactive":       {good, {"x", "done", "bot_backend_senior"}},
		"missing":        {good, {"x", "missing", "bot_backend_senior"}},
		"duplicate ID":   {good, {"a_msg", "b", "bot_backend_senior"}},
		"duplicate task": {good, {"x", "a", "bot_frontend"}},
		"root ID":        {good, {"root_msg", "b", "bot_backend_senior"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := s.QueueSteerFanout(ctx, "root_msg", "root", "", "secret", recipients); err == nil {
				t.Fatal("accepted invalid recipient")
			}
			for _, id := range []string{"root_msg", "a_msg", "x"} {
				m, err := s.GetSteer(ctx, id)
				if err != nil || m != nil {
					t.Fatalf("rollback %s: %+v %v", id, m, err)
				}
			}
			events, err := s.ListEvents(ctx, "root", 0, 100)
			if err != nil || len(events) != 0 {
				t.Fatalf("rollback events: %+v %v", events, err)
			}
		})
	}
	if _, err := s.QueueSteerFanout(ctx, "root_msg", "a", "", "secret", nil); err == nil {
		t.Fatal("accepted child root")
	}
	// A conflicting preexisting child ID fails after the root and first child were inserted.
	if _, err := s.QueueSteer(ctx, "used", "other", "", "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.QueueSteerFanout(ctx, "root_msg", "root", "", "secret", []SteerRecipient{good, {"used", "b", "bot_backend_senior"}}); err == nil {
		t.Fatal("accepted existing ID")
	}
	if m, _ := s.GetSteer(ctx, "root_msg"); m != nil {
		t.Fatal("root not rolled back")
	}
	if m, _ := s.GetSteer(ctx, "a_msg"); m != nil {
		t.Fatal("child not rolled back")
	}
	if events, _ := s.ListEvents(ctx, "root", 0, 100); len(events) != 0 {
		t.Fatalf("events not rolled back: %+v", events)
	}
	for i := 0; i < 20; i++ {
		_, err := s.db.Exec(`INSERT INTO steer_messages(id,task_id,message,status,created_at,updated_at) VALUES(?, 'b', 'x', 'queued', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`, fmt.Sprintf("full_%d", i))
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.QueueSteerFanout(ctx, "root_msg", "root", "", "secret", []SteerRecipient{good, {"b_msg", "b", "bot_backend_senior"}}); err == nil {
		t.Fatal("accepted full child queue")
	}
	if m, _ := s.GetSteer(ctx, "root_msg"); m != nil {
		t.Fatal("capacity failure did not roll back")
	}
}

func TestSteerFanoutFinishRequeueAndFail(t *testing.T) {
	ctx := context.Background()
	s, _ := steerFanoutFixture(t)
	_, err := s.QueueSteerFanout(ctx, "root_msg", "root", "", "text", []SteerRecipient{{"a_msg", "a", "bot_frontend"}, {"b_msg", "b", "bot_backend_senior"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ClaimSteer(ctx, "a", "run1"); err != nil {
		t.Fatal(err)
	}
	if ev, err := s.FinishSteers(ctx, "a", "run1", true, false); err != nil || len(ev) != 0 {
		t.Fatalf("requeue: %+v %v", ev, err)
	}
	if m, err := s.ClaimSteer(ctx, "a", "run2"); err != nil || m == nil || m.ID != "a_msg" {
		t.Fatalf("reclaim: %+v %v", m, err)
	}
	ev, err := s.FinishSteers(ctx, "a", "run2", false, false)
	if err != nil || len(ev) != 1 {
		t.Fatalf("finish: %+v %v", ev, err)
	}
	assertSteerRecipientEvent(t, ev[0], "steer_recipient_failed", "a", "run2")
	ev, err = s.FinishSteers(ctx, "b", "", false, true)
	if err != nil || len(ev) != 1 {
		t.Fatalf("finish queued: %+v %v", ev, err)
	}
	assertSteerRecipientEvent(t, ev[0], "steer_recipient_failed", "b", "")
}
