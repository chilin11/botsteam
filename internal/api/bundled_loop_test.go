package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

// Real bundled Pi, isolated database and a local fake model: no external calls.
func TestBundledLoopRounds(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	cases := []struct {
		name    string
		replies []string
		want    core.TaskStatus
		summary string
	}{
		{"correction", []string{"First check failed.\nLOOP_STATUS: CONTINUE", "Corrected and checked.\nLOOP_STATUS: COMPLETE"}, core.TaskCompleted, "not independently verified"},
		{"blocked", []string{"Need access.\nLOOP_STATUS: BLOCKED"}, core.TaskFailed, "Loop blocked"},
		{"limit", []string{"Still working.\nLOOP_STATUS: CONTINUE", "Still working.\nLOOP_STATUS: CONTINUE", "Still working.\nLOOP_STATUS: CONTINUE"}, core.TaskFailed, "round limit"},
		{"invalid marker", []string{"No marker", "No marker", "No marker"}, core.TaskFailed, "round limit"},
		{"cancel", []string{"First check failed.\nLOOP_STATUS: CONTINUE", "unused"}, core.TaskCancelled, "unverified"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var requests []string
			secondStarted := make(chan struct{})
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				requests = append(requests, string(body))
				n := len(requests)
				mu.Unlock()
				if tc.name == "cancel" && n == 2 {
					close(secondStarted)
					select {
					case <-r.Context().Done():
					case <-time.After(15 * time.Second):
					}
					return
				}
				if n > len(tc.replies) {
					t.Errorf("unexpected model request %d", n)
					n = len(tc.replies)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				emit := func(delta any, reason any) {
					raw, _ := json.Marshal(map[string]any{"id": "x", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
					fmt.Fprintf(w, "data: %s\n\n", raw)
				}
				emit(map[string]any{"role": "assistant", "content": tc.replies[n-1]}, nil)
				emit(map[string]any{}, "stop")
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer model.Close()
			dir := t.TempDir()
			root := filepath.Join(dir, "root")
			agent := filepath.Join(dir, "agent")
			os.MkdirAll(root, 0700)
			os.MkdirAll(agent, 0700)
			models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": model.URL + "/v1", "apiKey": "test", "models": []any{map[string]any{"id": "m", "reasoning": false, "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
			raw, _ := json.Marshal(models)
			os.WriteFile(filepath.Join(agent, "models.json"), raw, 0600)
			os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600)
			db, err := store.Open(filepath.Join(dir, "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			p, _ := db.GetProject(ctx, "proj_botsteam")
			p.RootPath = root
			if err = db.UpsertProject(ctx, p); err != nil {
				t.Fatal(err)
			}
			emp, _ := db.GetEmployee(ctx, "bot_frontend")
			emp.ProviderID = "offline"
			emp.ModelID = "m"
			emp.AutoCompact = false
			if err = db.UpsertEmployee(ctx, emp); err != nil {
				t.Fatal(err)
			}
			eng := engine.NewEngine(db, engine.Options{PiPath: pi, AgentDir: agent, MaxConcurrentRuns: 1, SessionDir: filepath.Join(dir, "sessions")})
			defer eng.Close(context.Background())
			task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeDirect, AssignedEmployeeID: emp.ID, Title: "Loop goal", Description: "Fix the thing", Loop: &core.LoopConfig{Criteria: "Tests pass", MaxRounds: 3}})
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "cancel" {
				select {
				case <-secondStarted:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if err = eng.CancelTask(ctx, task.ID); err != nil {
					t.Fatal(err)
				}
			}
			for ctx.Err() == nil {
				latest, e := db.GetTask(ctx, task.ID)
				if e != nil {
					t.Fatal(e)
				}
				if store.Terminal(latest.Status) {
					task = latest
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if task.Status != tc.want || !strings.Contains(task.ResultSummary, tc.summary) {
				t.Fatalf("task=%s summary=%q ctx=%v", task.Status, task.ResultSummary, ctx.Err())
			}
			if task.Loop == nil || task.Loop.Criteria != "Tests pass" {
				t.Fatalf("lost config: %+v", task.Loop)
			}
			events, err := db.ListEvents(ctx, task.ID, 0, 1000)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			runs := map[string]bool{}
			for _, ev := range events {
				if ev.Type == "loop_round" {
					count++
					runs[ev.RunID] = true
				}
				if tc.name == "cancel" && ev.Type == "task_cancelled" && strings.Contains(ev.Payload, `"reply":"First check failed`) {
					t.Fatal("previous round was presented as final reply")
				}
			}
			if tc.name == "correction" {
				var firstTextID, secondRoundID int64
				for _, ev := range events {
					if ev.Type == "text_delta" && strings.Contains(ev.Payload, "First check failed") {
						firstTextID = ev.ID
					}
					if ev.Type == "loop_round" && strings.Contains(ev.Payload, `"round":2`) {
						secondRoundID = ev.ID
					}
				}
				if firstTextID == 0 || secondRoundID <= firstTextID {
					t.Fatalf("round event overtook previous stream: text=%d round2=%d", firstTextID, secondRoundID)
				}
			}
			if count != len(tc.replies) || len(runs) != 1 {
				t.Fatalf("round events=%d runs=%v", count, runs)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(requests) != len(tc.replies) {
				t.Fatalf("model requests=%d", len(requests))
			}
			if len(requests) > 1 && !strings.Contains(requests[1], "First check failed") && tc.name == "correction" {
				t.Fatal("subsequent turn did not retain prior session")
			}
		})
	}
}
