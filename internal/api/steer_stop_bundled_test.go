package api_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
)

func TestBundledSteerStopPreservesUnconfirmedText(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	f := newScheduledFixture(t, func(_ scheduledModelRequest, n int) scheduledReply {
		if n == 1 {
			close(started)
			select {
			case <-release:
			case <-time.After(20 * time.Second):
			}
		}
		return scheduledReply{Text: "fixture reply"}
	})
	conv, err := f.db.CreateConversation(f.ctx, "proj_botsteam", "stop steer")
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.eng.SubmitTask(f.ctx, engine.SubmitTaskRequest{ProjectID: "proj_botsteam", ConversationID: conv.ID, Title: "test", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	receipt, err := f.eng.SteerTask(f.ctx, task.ID, engine.SteerRequest{Message: "keep this instruction"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		m, err := f.db.GetSteer(f.ctx, receipt.ID)
		if err != nil {
			t.Fatal(err)
		}
		if m.Status == "sent" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err = f.eng.StopConversation(f.ctx, "proj_botsteam", conv.ID); err != nil {
		t.Fatal(err)
	}
	releaseOnce.Do(func() { close(release) })
	m, err := f.db.GetSteer(f.ctx, receipt.ID)
	if err != nil || m == nil || m.Message != "keep this instruction" || m.Status != "failed" {
		t.Fatalf("lost or misclassified steer: %+v %v", m, err)
	}
	events, err := f.db.ListEvents(f.ctx, task.ID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	queued, failed := false, false
	for _, event := range events {
		var payload map[string]string
		if json.Unmarshal([]byte(event.Payload), &payload) != nil || payload["id"] != receipt.ID {
			continue
		}
		if event.Type == "steer_queued" && strings.Contains(payload["message"], "keep this instruction") {
			queued = true
		}
		if event.Type == "steer_failed" {
			failed = true
		}
	}
	if !queued || !failed {
		t.Fatalf("missing replayable user instruction or status: queued=%v failed=%v", queued, failed)
	}
}
