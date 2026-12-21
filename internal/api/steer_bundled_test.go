package api_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

// Exercise the actual bundled Pi + engine + persistent chat events against a
// local fake model. A queue acknowledgement is not delivery confirmation.
func TestBundledSteerInSameTaskAndChatEvents(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	seen := make(chan string, 4)
	f := newScheduledFixture(t, func(body scheduledModelRequest, n int) scheduledReply {
		raw, _ := json.Marshal(body)
		seen <- string(raw)
		if n == 1 {
			close(started)
			select {
			case <-release:
			case <-time.After(15 * time.Second):
			}
		}
		return scheduledReply{Text: "reply"}
	})
	conv, err := f.db.CreateConversation(f.ctx, "proj_botsteam", "steer fixture")
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.eng.SubmitTask(f.ctx, engine.SubmitTaskRequest{ProjectID: "proj_botsteam", ConversationID: conv.ID, Title: "original", Description: "original request", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	active, _ := f.db.GetTask(f.ctx, task.ID)
	f.eng.TaskView(active)
	if active.RunID == "" {
		t.Fatal("run ID not exposed")
	}
	if _, err = f.eng.SteerTask(f.ctx, task.ID, engine.SteerRequest{Message: "wrong", ExpectedRunID: "old-run"}); err == nil {
		t.Fatal("stale run accepted")
	}
	receipt, err := f.eng.SteerTask(f.ctx, task.ID, engine.SteerRequest{Message: "change direction", ExpectedRunID: active.RunID})
	if err != nil || receipt.Status != "queued" {
		t.Fatalf("receipt=%+v err=%v", receipt, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		m, e := f.db.GetSteer(f.ctx, receipt.ID)
		if e != nil {
			t.Fatal(e)
		}
		if m != nil && m.Status == "sent" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("steer not forwarded: %+v", m)
		}
		time.Sleep(20 * time.Millisecond)
	}
	once.Do(func() { close(release) })
	for {
		m, e := f.db.GetSteer(f.ctx, receipt.ID)
		if e != nil {
			t.Fatal(e)
		}
		if m != nil && m.Status == "delivered" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("steer not confirmed by Pi: %+v", m)
		}
		time.Sleep(20 * time.Millisecond)
	}
	first, second := <-seen, <-seen
	if strings.Contains(first, "change direction") || !strings.Contains(second, "change direction") {
		t.Fatalf("unexpected model input: %s / %s", first, second)
	}
	events, err := f.db.ListEvents(f.ctx, task.ID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var queued, delivered int
	for _, ev := range events {
		if ev.Type == "steer_queued" && strings.Contains(ev.Payload, receipt.ID) {
			queued++
		}
		if ev.Type == "steer_delivered" && strings.Contains(ev.Payload, receipt.ID) {
			delivered++
			if ev.RunID != active.RunID {
				t.Fatal("steer moved to a different run")
			}
		}
	}
	if queued != 1 || delivered != 1 {
		t.Fatalf("chat events queued=%d delivered=%d", queued, delivered)
	}
}

func TestBundledSteerWaitsForLeaderResumption(t *testing.T) {
	childStarted, release := make(chan struct{}), make(chan struct{})
	var childOnce, releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	resumed := make(chan string, 1)
	childSteered := make(chan string, 1)
	f := newScheduledFixture(t, func(body scheduledModelRequest, n int) scheduledReply {
		system, _, _ := body.text()
		raw, _ := json.Marshal(body)
		text := string(raw)
		if strings.Contains(system, "=== Team coordination ===") {
			if strings.Contains(text, "Delegated work has settled") {
				select {
				case resumed <- text:
				default:
				}
				return scheduledReply{Text: "leader finished"}
			}
			if n == 1 {
				return scheduledReply{Tool: "delegate_task", Args: map[string]any{"assigned_employee_id": "bot_frontend", "title": "Child marker", "description": "fixture child", "assessment": map[string]any{"work_class": "routine", "selection_reason": "fixture"}}}
			}
			return scheduledReply{Text: "delegating"}
		}
		if strings.Contains(text, "Use the new direction") {
			select {
			case childSteered <- text:
			default:
			}
			if _, tail, ok := strings.Cut(text, "[BotsTeam steer "); ok {
				id, _, _ := strings.Cut(tail, " ")
				return scheduledReply{Text: "child finished\n[" + id + " applied] checked fixture scope"}
			}
		}
		childOnce.Do(func() { close(childStarted) })
		select {
		case <-release:
		case <-time.After(20 * time.Second):
		}
		return scheduledReply{Text: "child finished"}
	})
	conv, err := f.db.CreateConversation(f.ctx, "proj_botsteam", "team steer")
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.eng.SubmitTask(f.ctx, engine.SubmitTaskRequest{ProjectID: "proj_botsteam", ConversationID: conv.ID, Title: "Team work", Description: "delegate fixture", Mode: core.ModeLeader, AssignedEmployeeID: "bot_leader"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-childStarted:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	deadline := time.Now().Add(20 * time.Second)
	var root *core.Task
	for time.Now().Before(deadline) {
		root, _ = f.db.GetTask(f.ctx, task.ID)
		f.eng.TaskView(root)
		if root.Phase == "waiting_children" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if root == nil || root.Phase != "waiting_children" {
		t.Fatalf("not waiting for child: %+v", root)
	}
	receipt, err := f.eng.SteerTask(f.ctx, task.ID, engine.SteerRequest{Message: "Use the new direction", ExpectedRunID: root.RunID})
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.db.GetSteer(f.ctx, receipt.ID)
	if err != nil || m.Status != "queued" {
		t.Fatalf("steer while waiting: %+v %v", m, err)
	}
	// Do not release the model until the child's Pi has actually accepted the
	// separate steer; merely seeing the root queue event proves neither.
	var recipientID string
	for time.Now().Before(deadline) {
		events, eventErr := f.db.ListEvents(f.ctx, task.ID, 0, 1000)
		if eventErr != nil {
			t.Fatal(eventErr)
		}
		for _, event := range events {
			if event.Type != "steer_recipient_queued" {
				continue
			}
			var payload struct {
				ID          string `json:"id"`
				RecipientID string `json:"recipient_steer_id"`
			}
			if json.Unmarshal([]byte(event.Payload), &payload) == nil && payload.ID == receipt.ID {
				recipientID = payload.RecipientID
			}
		}
		if recipientID != "" {
			child, getErr := f.db.GetSteer(f.ctx, recipientID)
			if getErr != nil {
				t.Fatal(getErr)
			}
			if child != nil && child.Status == "sent" {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	child, getErr := f.db.GetSteer(f.ctx, recipientID)
	if getErr != nil || child == nil || child.Status != "sent" {
		t.Fatalf("child steer not accepted: %+v %v", child, getErr)
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case request := <-childSteered:
		if !strings.Contains(request, "["+recipientID+" applied]") {
			t.Fatal("member missing scope-specific report instruction")
		}
	case <-f.ctx.Done():
		t.Fatal("active child did not receive steering")
	}
	select {
	case request := <-resumed:
		if !strings.Contains(request, "Use the new direction") {
			t.Fatalf("leader resumed without queued steer: %s", request)
		}
		if !strings.Contains(request, `\"member_report\":\"applied\"`) || !strings.Contains(request, `\"transport\":\"delivered\"`) || !strings.Contains(request, "checked fixture scope") {
			t.Fatal("coordinator did not receive the separate transport and member evidence")
		}
		events, err := f.db.ListEvents(f.ctx, child.TaskID, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Reports map[string]string `json:"steer_reports"`
		}
		for _, event := range events {
			if event.Type == "task_completed" && event.RunID == child.RunID {
				if err := json.Unmarshal([]byte(event.Payload), &result); err != nil {
					t.Fatal(err)
				}
			}
		}
		if len(result.Reports) != 1 || result.Reports[recipientID] != "applied" {
			t.Fatalf("missing mobile receipt: %v", result.Reports)
		}
	case <-f.ctx.Done():
		t.Fatal("leader did not resume")
	}
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		m, err = f.db.GetSteer(f.ctx, receipt.ID)
		if err != nil {
			t.Fatal(err)
		}
		if m.Status == "delivered" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("leader input was not confirmed: %+v", m)
}

// The UI may still hold the yielded Run ID while the resumed Leader Run is
// already active. That stale ID of the same root must still steer the new Run.
func TestBundledSteerWithStaleRunIDAfterLeaderResumes(t *testing.T) {
	childStarted, releaseChild := make(chan struct{}), make(chan struct{})
	resumedStarted, releaseResume := make(chan struct{}), make(chan struct{})
	var childOnce, childRelease, resumedOnce, resumeRelease sync.Once
	defer childRelease.Do(func() { close(releaseChild) })
	defer resumeRelease.Do(func() { close(releaseResume) })
	f := newScheduledFixture(t, func(body scheduledModelRequest, n int) scheduledReply {
		system, _, _ := body.text()
		raw, _ := json.Marshal(body)
		if strings.Contains(system, "=== Team coordination ===") {
			if strings.Contains(string(raw), "Delegated work has settled") {
				resumedOnce.Do(func() { close(resumedStarted) })
				select {
				case <-releaseResume:
				case <-time.After(20 * time.Second):
				}
				return scheduledReply{Text: "leader finished"}
			}
			if n == 1 {
				return scheduledReply{Tool: "delegate_task", Args: map[string]any{"assigned_employee_id": "bot_frontend", "title": "Child marker", "description": "fixture child", "assessment": map[string]any{"work_class": "routine", "selection_reason": "fixture"}}}
			}
			return scheduledReply{Text: "delegating"}
		}
		childOnce.Do(func() { close(childStarted) })
		select {
		case <-releaseChild:
		case <-time.After(20 * time.Second):
		}
		return scheduledReply{Text: "child finished"}
	})
	conv, err := f.db.CreateConversation(f.ctx, "proj_botsteam", "stale run steer")
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.eng.SubmitTask(f.ctx, engine.SubmitTaskRequest{ProjectID: "proj_botsteam", ConversationID: conv.ID, Title: "Team work", Description: "delegate fixture", Mode: core.ModeLeader, AssignedEmployeeID: "bot_leader"})
	if err != nil {
		t.Fatal(err)
	}
	view := func() *core.Task {
		root, err := f.db.GetTask(f.ctx, task.ID)
		if err != nil || root == nil {
			t.Fatalf("root %+v %v", root, err)
		}
		f.eng.TaskView(root)
		return root
	}
	select {
	case <-childStarted:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	var stale string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if root := view(); root.Phase == "waiting_children" {
			stale = root.RunID
			break
		}
	}
	if stale == "" {
		t.Fatal("leader never waited for its child")
	}
	childRelease.Do(func() { close(releaseChild) })
	select {
	case <-resumedStarted:
	case <-f.ctx.Done():
		t.Fatal("leader did not resume")
	}
	if root := view(); root.RunID == stale || root.Phase != "running" {
		t.Fatalf("resumed run not active: %+v", root)
	}
	if _, err = f.eng.SteerTask(f.ctx, task.ID, engine.SteerRequest{Message: "ignored", ExpectedRunID: "run_not_this_task"}); err == nil {
		t.Fatal("a run outside this root was accepted")
	}
	receipt, err := f.eng.SteerTask(f.ctx, task.ID, engine.SteerRequest{Message: "Late direction", ExpectedRunID: stale})
	if err != nil {
		t.Fatalf("stale run of the same root rejected: %v", err)
	}
	var m *store.SteerMessage
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if m, err = f.db.GetSteer(f.ctx, receipt.ID); err != nil {
			t.Fatal(err)
		}
		if m.Status != "queued" {
			break
		}
	}
	if m.Status != "sent" || m.RunID == stale {
		t.Fatalf("steer not sent to the resumed run: %+v", m)
	}
	resumeRelease.Do(func() { close(releaseResume) })
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if m, err = f.db.GetSteer(f.ctx, receipt.ID); err != nil {
			t.Fatal(err)
		}
		if m.Status == "delivered" {
			return
		}
	}
	t.Fatalf("steer into resumed run not confirmed: %+v", m)
}
