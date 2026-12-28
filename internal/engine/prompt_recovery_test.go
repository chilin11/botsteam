package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func failedContextTurn(t *testing.T, e *Engine, s *store.Store, req SubmitTaskRequest) *core.Task {
	t.Helper()
	task, err := e.SubmitTask(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	got := awaitTask(t, s, task.ID)
	if got.Status != core.TaskFailed {
		t.Fatalf("expected failure, got %s", got.Status)
	}
	return got
}

func TestPiPromptRecovery(t *testing.T) {
	for _, mode := range []string{"same", "switch", "lost", "written", "side-effect", "agent_settled", "thinking_delta", "auto_retry_start", "auto_retry_end", "changed", "missing"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			e, s, trace := contextFixture(t, nil)
			req := SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "ORIGINAL-CONTEXT"}
			first := contextTurn(t, e, s, req)
			req.ConversationID, req.Title = first.ConversationID, "REJECTED-TURN"
			t.Setenv("BOTSTEAM_CONTEXT_REJECTION", mode)
			failed := failedContextTurn(t, e, s, req)
			if ok, err := s.TaskSentPrompt(ctx, failed.ID); err != nil || ok {
				t.Fatalf("rejection counted as accepted: %v %v", ok, err)
			}
			unsent, proof, err := s.UnsentTurn(ctx, failed.ID)
			safe := mode == "same" || mode == "switch" || mode == "changed" || mode == "missing"
			if mode == "agent_settled" || mode == "thinking_delta" || strings.HasPrefix(mode, "auto_retry_") {
				events, err := s.ListEvents(ctx, failed.ID, 0, 100)
				if err != nil {
					t.Fatal(err)
				}
				kinds := map[string]bool{}
				for _, ev := range events {
					kinds[ev.Type] = true
				}
				if (mode != "agent_settled" && !kinds[mode]) || !kinds["run_execution_started"] || kinds["run_prompt_rejected"] {
					t.Fatalf("execution evidence: %v", kinds)
				}
			}
			if err != nil || unsent != safe || safe && proof.PreviousTask != first.ID {
				t.Fatalf("unsafe recovery decision: %v %+v %v %s", unsent, proof, err, failed.ResultSummary)
			}
			file := contextTrace(t, trace)[0]["file"].(string)
			if mode == "missing" {
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "changed" {
				if err := os.WriteFile(file, []byte("corrupt\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("BOTSTEAM_CONTEXT_REJECTION", "")
			req.Title = "next turn"
			if mode == "switch" {
				req.AssignedEmployeeID = "bot_leader"
				req.Mode = core.ModeLeader
			}
			if mode == "same" || mode == "switch" {
				next := contextTurn(t, e, s, req)
				if ok, err := s.TaskSentPrompt(ctx, next.ID); err != nil || !ok {
					t.Fatal("missing positive receipt", err)
				}
				var path string
				for _, row := range contextTrace(t, trace) {
					if row["launch"] == true {
						path = row["file"].(string)
					}
				}
				data, err := os.ReadFile(path)
				if err != nil || !strings.Contains(string(data), "ORIGINAL-CONTEXT") || (mode == "switch") == (file == path) {
					t.Fatalf("wrong inherited history: %s %v", path, err)
				}
				return
			}
			blocked := failedContextTurn(t, e, s, req)
			events, err := s.ListEvents(ctx, blocked.ID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			for _, ev := range events {
				if ev.Type == "task_failed" && ev.RunID == "" && strings.Contains(ev.Payload, `"stage":"session"`) && strings.Contains(ev.Payload, `"reason":"handover_failed"`) && strings.Contains(blocked.ResultSummary, "start a new conversation") {
					return
				}
			}
			t.Fatalf("missing safe handover notice: %s", blocked.ResultSummary)
		})
	}
}

func TestPiThresholdFailureClosesBeforePrompt(t *testing.T) {
	for _, mode := range []string{"timeout", "failed"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			t.Setenv("BOTSTEAM_CONTEXT_TOKENS", "90000")
			e, s, trace := contextFixture(t, nil)
			e.thresholdTimeout = 300 * time.Millisecond
			emp, err := s.GetEmployee(ctx, "bot_frontend")
			if err != nil {
				t.Fatal(err)
			}
			emp.AutoCompact, emp.CompactThreshold = true, 80
			if err = s.UpsertEmployee(ctx, emp); err != nil {
				t.Fatal(err)
			}
			req := SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "before"}
			first := contextTurn(t, e, s, req)
			req.ConversationID, req.Title = first.ConversationID, "must not reach Pi"
			if mode == "timeout" {
				t.Setenv("BOTSTEAM_CONTEXT_BARRIER", filepath.Join(t.TempDir(), "compact"))
			} else {
				t.Setenv("BOTSTEAM_CONTEXT_COMPACT_FRAMES", mode)
			}
			failed := failedContextTurn(t, e, s, req)
			events, err := s.ListEvents(ctx, failed.ID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			summary := false
			for _, ev := range events {
				if ev.Type == "run_prompt_input" {
					t.Fatal("prompt attempted after failed compact")
				}
				if ev.Type == "compaction_summary" && strings.Contains(ev.Payload, "compaction_"+mode) {
					summary = true
				}
			}
			if !summary {
				t.Fatalf("missing compact failure: %s", failed.ResultSummary)
			}
			rows := contextTrace(t, trace)
			if last := rows[len(rows)-1]["type"]; last != "compact" {
				t.Fatalf("command after failed compact: %v", last)
			}
			t.Setenv("BOTSTEAM_CONTEXT_BARRIER", "")
			t.Setenv("BOTSTEAM_CONTEXT_COMPACT_FRAMES", "")
			req.Title = "retry"
			contextTurn(t, e, s, req)
			launches := 0
			for _, row := range contextTrace(t, trace) {
				if row["launch"] == true {
					launches++
					if row["file"] != rows[0]["file"] {
						t.Fatal("lost session")
					}
				}
			}
			if launches != 3 {
				t.Fatalf("expected fresh process: %d", launches)
			}
		})
	}
}
