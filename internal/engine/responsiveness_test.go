package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestStreamBatchingKeepsExactTextOrderAndOmitsFileBody(t *testing.T) {
	e, s := offlineEngine(t, func(context.Context, *core.Task, *core.Project, *core.Employee, string) (RunSetup, error) {
		return RunSetup{Env: map[string]string{"BOTSTEAM_TEST_STREAM_ACTIVITY": "1"}}, nil
	})
	task, err := e.SubmitTask(context.Background(), SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "Stream fixture", Mode: core.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	if result := awaitTask(t, s, task.ID); result.Status != core.TaskCompleted {
		t.Fatal(result.ResultSummary)
	}
	events, err := s.ListEvents(context.Background(), task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	text, ready, tools := "", 0, 0
	for _, event := range events {
		switch event.Type {
		case "text_delta":
			text += event.Payload
		case "run_ready":
			ready++
			var timing map[string]int64
			if json.Unmarshal([]byte(event.Payload), &timing) != nil || timing["total_ms"] < 0 {
				t.Fatal(event.Payload)
			}
		case "tool_execution_start", "tool_execution_end":
			if text != "preview differs from final" {
				t.Fatalf("tool overtook text: %q", text)
			}
			tools++
			if strings.Contains(event.Payload, "PRIVATE FILE BODY") {
				t.Fatal("file body leaked into activity")
			}
		case "task_completed":
			if tools != 2 {
				t.Fatal("terminal overtook tool activity")
			}
		}
	}
	if ready != 1 || tools != 2 || text != "preview differs from final" {
		t.Fatalf("events lost: ready=%d tools=%d text=%q", ready, tools, text)
	}
}

func TestHostPermissionEventPersistsAndPublishesExactlyOnce(t *testing.T) {
	e, s := offlineEngine(t, nil)
	events := make(chan core.Event, 2)
	e.SubscribeEvents(events)
	defer e.UnsubscribeEvents(events)
	if err := e.RecordHostEvent(context.Background(), "host-task", "host-run", "permission_pending", `{"status":"pending"}`); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		if event.Type != "permission_pending" {
			t.Fatal(event)
		}
	default:
		t.Fatal("host event was not published")
	}
	saved, err := s.ListEvents(context.Background(), "host-task", 0, 10)
	if err != nil || len(saved) != 1 {
		t.Fatalf("expected exactly one audit event: %v %v", saved, err)
	}
}

func TestVerificationPolicyHasOneOwnerAndNoDuplicateSweeps(t *testing.T) {
	for _, rule := range []string{"most relevant existing check", "Skip full-suite runs", "reuse earlier evidence for unchanged files"} {
		if !strings.Contains(basePolicy, rule) {
			t.Fatalf("missing worker check boundary: %s", rule)
		}
	}
	for _, rule := range []string{"independent verifier only when requested", "dependency_task_ids for completed children of this coordinator root", "completed deliverables from earlier settled turns in this conversation", "Review is optional"} {
		if !strings.Contains(leaderPolicy, rule) {
			t.Fatalf("missing coordination boundary: %s", rule)
		}
	}
	if !strings.Contains(reviewGateBrief, "do not rerun their tests") {
		t.Fatal("review must consume implementation evidence, not repeat it")
	}
}
