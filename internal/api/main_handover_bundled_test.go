package api_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
)

func TestBundledProjectMainBotHandoverKeepsConversationHistory(t *testing.T) {
	type captured struct{ system, body, tools string }
	requests := make(chan captured, 8)
	f := newScheduledFixture(t, func(body scheduledModelRequest, n int) scheduledReply {
		system, _, _ := body.text()
		raw, _ := json.Marshal(body)
		requests <- captured{system, string(raw), string(body.Tools)}
		return scheduledReply{Text: fmt.Sprintf("real-answer-%d", n)}
	})
	conv, err := f.db.CreateConversation(f.ctx, "proj_botsteam", "handover")
	if err != nil {
		t.Fatal(err)
	}
	run := func(bot string, mode core.ExecutionMode, title string) captured {
		t.Helper()
		task, err := f.eng.SubmitTask(f.ctx, engine.SubmitTaskRequest{ProjectID: "proj_botsteam", ConversationID: conv.ID, AssignedEmployeeID: bot, Mode: mode, Title: title, Description: title})
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			current, e := f.db.GetTask(f.ctx, task.ID)
			if e != nil {
				t.Fatal(e)
			}
			if current.Status == core.TaskFailed {
				t.Fatalf("task failed: %+v", current)
			}
			_, jobs, _ := f.eng.RuntimeActivity()
			if current.Status == core.TaskCompleted && jobs == 0 {
				return <-requests
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("task did not settle")
		return captured{}
	}
	first := run("bot_leader", core.ModeLeader, "first user request")
	// A cancelled queued task never had a Pi Run and must not break continuity.
	cancelled := &core.Task{ID: "cancelled_queued_fixture", ProjectID: "proj_botsteam", ConversationID: conv.ID, AssignedEmployeeID: "bot_frontend", Channel: core.ChannelProject, Mode: core.ModeDirect, Title: "cancelled queued"}
	if err := f.db.CreateTask(f.ctx, cancelled); err != nil {
		t.Fatal(err)
	}
	if err := f.db.UpdateTaskStatus(f.ctx, cancelled.ID, core.TaskCancelled); err != nil {
		t.Fatal(err)
	}
	second := run("bot_frontend", core.ModeDirect, "second user request")
	third := run("bot_frontend", core.ModeDirect, "third user request")
	fourth := run("bot_leader", core.ModeLeader, "fourth user request")
	for _, want := range []string{"first user request", "real-answer-1", "second user request"} {
		if !strings.Contains(second.body, want) {
			t.Fatalf("handover lost %q: %s", want, second.body)
		}
	}
	for _, want := range []string{"first user request", "real-answer-1", "second user request", "real-answer-2", "third user request"} {
		if !strings.Contains(third.body, want) {
			t.Fatalf("continued Bot lost %q", want)
		}
	}
	for _, want := range []string{"first user request", "real-answer-1", "second user request", "real-answer-2", "third user request", "real-answer-3", "fourth user request"} {
		if !strings.Contains(fourth.body, want) {
			t.Fatalf("return to team lost %q", want)
		}
	}
	// History belongs to the Bot, not the model: switching the Leader's model
	// continues the same conversation history with the new model.
	leader, err := f.db.GetEmployee(f.ctx, "bot_leader")
	if err != nil {
		t.Fatal(err)
	}
	leader.ModelID = "fixture-alt"
	if err = f.db.UpsertEmployee(f.ctx, leader); err != nil {
		t.Fatal(err)
	}
	fifth := run("bot_leader", core.ModeLeader, "fifth user request")
	for _, want := range []string{"first user request", "real-answer-1", "third user request", "fourth user request", "real-answer-4", "fifth user request", `"model":"fixture-alt"`} {
		if !strings.Contains(fifth.body, want) {
			t.Fatalf("model switch lost %q", want)
		}
	}
	if !strings.Contains(first.system, "=== Team coordination ===") || strings.Contains(second.system, "=== Team coordination ===") || strings.Contains(third.system, "=== Team coordination ===") || !strings.Contains(fourth.system, "=== Team coordination ===") {
		t.Fatal("the selected Bot's current system role was not applied")
	}
	if !strings.Contains(first.tools, `"delegate_task"`) || strings.Contains(second.tools, `"delegate_task"`) || !strings.Contains(fourth.tools, `"delegate_task"`) {
		t.Fatal("handover did not restore the selected Bot's tool capabilities")
	}
}
