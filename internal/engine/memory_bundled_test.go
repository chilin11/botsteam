package engine

import (
	"context"
	"crypto/sha256"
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
	"botsteam/internal/store"
)

func TestBundledMemoryPromptReceiptCorrectionAndCompaction(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	dir := t.TempDir()
	agent := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agent, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, _ := s.GetProject(ctx, "proj_botsteam")
	p.RootPath = t.TempDir()
	p.Mode = core.ModeDirect
	if err = s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	emp, _ := s.GetEmployee(ctx, "bot_backend_senior")
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = "offline", "m", "off", false
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	auto := &core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: p.ID, EmployeeID: emp.ID, Title: "Electron clipboard permission", Content: "AUTO_PRIVATE_CANARY clipboard permission reference", Verification: core.VerificationValidated, SourceEnvironment: memoryEnvironment(p)}
	manual := &core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: p.ID, EmployeeID: emp.ID, Title: "manualreference private title", Content: "MANUAL_PRIVATE_CANARY check applicability. NeverReturnRemainder.", Verification: core.VerificationValidated}
	pin := &core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: emp.ID, Title: "Pinned lesson", Summary: "Verify the current settings.", Content: "NeverReturnPinBody", PinTier: core.MemoryPinSummary, Verification: core.VerificationValidated}
	for _, m := range []*core.MemoryEntry{auto, manual, pin} {
		if err = s.SaveMemory(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	const restart = "Resume fixture: inspect src/clipboard.ts:37. Check pending, not passed."
	var bodies [][]struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	var e *Engine
	routes := map[string]string{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/model-observation") {
			fmt.Fprint(w, `{"ok":true}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/tool") {
			var req struct {
				Name string          `json:"name"`
				Args json.RawMessage `json:"args"`
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil {
				http.Error(w, "bad tool", 400)
				return
			}
			mu.Lock()
			taskID := routes[strings.TrimSuffix(r.URL.Path, "/tool")]
			mu.Unlock()
			result, toolErr := e.RuntimeTool(r.Context(), taskID, req.Name, req.Args)
			w.Header().Set("Content-Type", "application/json")
			if toolErr != nil {
				w.WriteHeader(400)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": toolErr.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(result)
			return
		}
		var body struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad model route", 400)
			return
		}
		mu.Lock()
		bodies = append(bodies, body.Messages)
		index := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			b, _ := json.Marshal(map[string]any{"id": "offline", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		if index == 1 {
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "manual-call", "type": "function", "function": map[string]any{"name": "memory_search", "arguments": `{"query":"manualreference"}`}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		} else {
			answer := "Offline fixture completed; historical references require rechecking."
			for _, msg := range body.Messages {
				if strings.Contains(memoryFixtureText(msg.Content), defaultCompactionFocus) {
					answer = restart
				}
			}
			emit(map[string]any{"role": "assistant", "content": answer}, nil)
			emit(map[string]any{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "offline-only", "models": []any{map[string]any{"id": "m", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
	b, _ := json.Marshal(models)
	if err = os.WriteFile(filepath.Join(agent, "models.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false,"compaction":{"keepRecentTokens":1,"reserveTokens":1024}}`), 0600); err != nil {
		t.Fatal(err)
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	e = NewEngine(s, Options{PiPath: pi, AgentDir: agent, SessionDir: filepath.Join(dir, "sessions"), PrepareRun: func(_ context.Context, task *core.Task, _ *core.Project, _ *core.Employee, runID string) (RunSetup, error) {
		route := "/runtime/" + runID
		mu.Lock()
		routes[route] = task.ID
		mu.Unlock()
		return RunSetup{ExtensionPath: extension, Env: map[string]string{"PI_OFFLINE": "1", "PI_TELEMETRY": "0", "BOTSTEAM_BRIDGE_URL": upstream.URL + route, "BOTSTEAM_RUN_TOKEN": "offline-only"}}, nil
	}})
	defer e.Close(context.Background())
	conv, err := s.CreateConversation(ctx, p.ID, "memory context")
	if err != nil {
		t.Fatal(err)
	}
	run := func(title string) *core.Task {
		t.Helper()
		task, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: p.ID, ConversationID: conv.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		for ctx.Err() == nil {
			e.mu.Lock()
			_, busy := e.jobs[task.ID]
			e.mu.Unlock()
			if !busy {
				task, err = s.GetTask(ctx, task.ID)
				if err != nil || task.Status != core.TaskCompleted {
					t.Fatalf("task: %+v %v", task, err)
				}
				return task
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("memory task timeout")
		return nil
	}
	first := run("Fix Electron clipboard permission")
	plan := e.planSession(ctx, first, emp)
	if plan.marker.Memory == nil || plan.marker.Memory.Pins[auto.ID] != 1 || plan.marker.Memory.Pins[manual.ID] != 1 || plan.marker.Memory.Pins[pin.ID] != 1 || len(plan.marker.Memory.EmployeeCoreProvided) != 1 {
		t.Fatalf("actual prompt/tool receipt not pinned: %+v", plan.marker.Memory)
	}
	mu.Lock()
	firstBodies := append([]byte(nil), mustJSON(bodies)...)
	firstPrompt := memoryFixtureText(bodies[0][len(bodies[0])-1].Content)
	mu.Unlock()
	if !strings.Contains(string(firstBodies), "AUTO_PRIVATE_CANARY") || !strings.Contains(string(firstBodies), "MANUAL_PRIVATE_CANARY") {
		t.Fatal("Pi did not receive actual reference bodies")
	}
	if !strings.Contains(firstPrompt, pin.Summary) || strings.Contains(string(firstBodies), "NeverReturn") {
		t.Fatal("wrong employee or L2 projection")
	}
	for _, id := range []string{pin.ID, manual.ID} {
		if m, err := s.GetMemory(ctx, id); err != nil || m.AccessCount != 0 {
			t.Fatal("card counted as full", id, err)
		}
	}
	latest, _ := s.GetLatestRunByTask(ctx, first.ID)
	var input struct {
		SHA   string                `json:"task_sha256"`
		Bytes int                   `json:"prompt_bytes"`
		Refs  []core.InputReference `json:"references"`
	}
	_ = json.Unmarshal([]byte(latest.InputPrompt), &input)
	if input.SHA != fmt.Sprintf("%x", sha256.Sum256([]byte(firstPrompt))) || input.Bytes != len(firstPrompt) || len(input.Refs) != 1 || input.Refs[0].ID != auto.ID {
		t.Fatalf("input metadata differs from real prompt: %+v", input)
	}
	events, _ := s.ListEvents(ctx, first.ID, 0, 1000)
	sawReceipt := false
	for _, event := range events {
		if strings.Contains(event.Payload, "PRIVATE_CANARY") || strings.Contains(event.Payload, "manualreference private title") {
			t.Fatalf("private memory leaked through %s", event.Type)
		}
		if event.Type == "memory_recalled" && strings.Contains(event.Payload, manual.ID) && strings.Contains(event.Payload, `"representation":"card"`) {
			sawReceipt = true
		}
	}
	if !sawReceipt {
		t.Fatal("actual Pi tool result not observed")
	}
	if _, err = s.ReviewMemory(ctx, auto.ID, p.ID, 1, core.VerificationStale, ""); err != nil {
		t.Fatal(err)
	}
	second := run("Continue")
	mu.Lock()
	nextPrompt := ""
	last := bodies[len(bodies)-1]
	nextPrompt = memoryFixtureText(last[len(last)-1].Content)
	mu.Unlock()
	if !strings.Contains(nextPrompt, `"invalidated"`) || !strings.Contains(nextPrompt, auto.ID) || strings.Contains(nextPrompt, "AUTO_PRIVATE_CANARY") || strings.Contains(nextPrompt, pin.ID) {
		t.Fatalf("next Go prompt did not revoke old reference: %s", nextPrompt)
	}
	if _, err = e.CompactTask(ctx, second.ID, ""); err != nil {
		t.Fatalf("actual compact: %v", err)
	}
	run("Continue")
	mu.Lock()
	last = bodies[len(bodies)-1]
	refreshed := memoryFixtureText(last[len(last)-1].Content)
	resumed := string(mustJSON(last))
	calls := len(bodies)
	mu.Unlock()
	if !strings.Contains(resumed, restart) || strings.Contains(resumed, defaultCompactionFocus) || strings.Contains(string(firstBodies), defaultCompactionFocus) {
		t.Fatal("restart guidance must reach the summarizer only; its summary must reach the next request")
	}
	if !strings.Contains(refreshed, `"recheck_earlier_references":true`) || !strings.Contains(refreshed, "ALL memory claims") || strings.Contains(refreshed, "PRIVATE_CANARY") || !strings.Contains(refreshed, pin.Summary) {
		t.Fatalf("compaction lost generic refresh: %s", refreshed)
	}
	t.Logf("actual bundled Pi: %d local requests, prompt hash/receipt/privacy/revocation/compact refresh verified", calls)
}

func mustJSON(value any) []byte { b, _ := json.Marshal(value); return b }

func memoryFixtureText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	for _, part := range parts {
		if part.Type == "text" {
			text += part.Text
		}
	}
	return text
}
