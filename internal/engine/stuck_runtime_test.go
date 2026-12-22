package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestStuckPiHelper(t *testing.T) {
	if os.Getenv("BOTSTEAM_STUCK_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(nil, 1<<20)
	send := func(v any) { b, _ := json.Marshal(v); fmt.Println(string(b)) }
	model := map[string]any{"id": "offline-model", "provider": "offline"}
	thinking := "off"
	compact := false
	calls := func(from, to int) {
		for i := from; i <= to; i++ {
			fmt.Printf(`{"type":"tool_execution_start","toolName":"read","toolCallId":"c%d","args":{"path":"a"}}`+"\n", i)
			fmt.Printf(`{"type":"tool_execution_end","toolName":"read","toolCallId":"c%d","result":{"content":[{"type":"text","text":"PRIVATE"}]}}`+"\n", i)
		}
	}
	for scanner.Scan() {
		var req map[string]any
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(2)
		}
		data := map[string]any{}
		switch req["type"] {
		case "set_model":
			model = map[string]any{"id": req["modelId"], "provider": req["provider"]}
			data = model
		case "set_thinking_level":
			thinking, _ = req["level"].(string)
		case "get_available_thinking_levels":
			data["levels"] = []string{"off", "high"}
		case "get_state":
			data = map[string]any{"model": model, "thinkingLevel": thinking, "autoCompactionEnabled": compact}
		case "set_auto_compaction":
			compact, _ = req["enabled"].(bool)
		case "prompt":
			data["disposition"] = "accepted"
		case "steer":
			data["disposition"] = "queued"
		}
		send(map[string]any{"type": "response", "id": req["id"], "command": req["type"], "success": true, "data": data})
		switch req["type"] {
		case "prompt":
			time.Sleep(50 * time.Millisecond) // a real model never calls tools before its prompt is confirmed
			calls(1, 4)
		case "steer":
			wire := req["message"].(string)
			unconfirmed := os.Getenv("BOTSTEAM_STUCK_UNCONFIRMED") == "1"
			if unconfirmed {
				wire += "!"
			}
			send(map[string]any{"type": "message_end", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": wire}}}})
			calls(5, 6)
			if unconfirmed {
				fmt.Println(`{"type":"agent_end","messages":[{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"finished"}]}]}`)
				fmt.Println(`{"type":"agent_settled"}`)
			}
		case "abort":
			fmt.Println(`{"type":"agent_settled","aborted":true}`)
		}
	}
	os.Exit(0)
}
func TestStuckAttemptAndSlotRelease(t *testing.T) {
	for _, confirmed := range []bool{true, false} {
		t.Run(fmt.Sprint(confirmed), func(t *testing.T) {
			e, s := offlineEngine(t, nil)
			e.opts.PiPath = fakePiScript(t, t.TempDir(), "BOTSTEAM_STUCK_HELPER", "TestStuckPiHelper")
			if !confirmed {
				t.Setenv("BOTSTEAM_STUCK_UNCONFIRMED", "1")
			}
			ctx := context.Background()
			task, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "stuck task", Mode: core.ModeDirect})
			if err != nil {
				t.Fatal(err)
			}
			result := awaitTask(t, s, task.ID)
			for deadline := time.Now().Add(time.Second); e.SchedulerStats().Active != 0 && time.Now().Before(deadline); {
				time.Sleep(time.Millisecond)
			}
			if e.SchedulerStats().Active != 0 {
				t.Fatal("slot retained")
			}
			run, err := s.GetLatestRunByTask(ctx, task.ID)
			if err != nil || run == nil {
				t.Fatal(err)
			}
			events, err := s.ListEvents(ctx, task.ID, 0, 200)
			if err != nil {
				t.Fatal(err)
			}
			var phases []string
			for _, ev := range events {
				if strings.Contains(ev.Payload, "PRIVATE") || strings.Contains(ev.Payload, "[BotsTeam internal") || strings.HasPrefix(ev.Type, "steer_") {
					t.Fatalf("leaked: %s", ev.Type)
				}
				if strings.HasPrefix(ev.Type, "stuck_") {
					phases = append(phases, ev.Type)
				}
			}
			if confirmed {
				if result.Status != core.TaskFailed || run.Status != core.RunFailed || run.ErrorMessage != "stuck_detected" || strings.Join(phases, ",") != "stuck_nudge,stuck_nudge_delivered,stuck_detected" {
					t.Fatalf("%+v %+v %v", result, run, phases)
				}
			} else if result.Status != core.TaskCompleted || result.ResultSummary != "finished" || strings.Join(phases, ",") != "stuck_nudge" {
				t.Fatalf("unconfirmed: %+v %v", result, phases)
			}
		})
	}
}

func TestStuckUserCancellationWins(t *testing.T) {
	e, s := offlineEngine(t, nil)
	ctx := context.Background()
	task := &core.Task{ID: "task_stuck_cancel", ProjectID: "proj_botsteam", Title: "cancel", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	status, run, err := e.persistAttemptOutcome(ctx, task, attemptOutcome{employeeID: task.AssignedEmployeeID, err: errStuckDetected, contextErr: context.Canceled, observed: newObservedChanges("")})
	if err != nil || status != core.TaskCancelled || run != core.RunAborted {
		t.Fatalf("%v %v %v", status, run, err)
	}
}
