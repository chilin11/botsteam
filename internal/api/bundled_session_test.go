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

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

type sessionProbe struct {
	role, cacheKey, messages, affinity string
	tools                              []string
}

// Real bundled Pi + engine: the Leader delegates (turn ends via terminate, no
// extra model call), the member works, then the Leader resumes the SAME persisted
// session with only a delegation update. Every run uses a stable per-member
// prompt_cache_key, and members never receive Leader-only tool schemas.
func TestBundledLeaderResumesSameSessionWithStableCacheKey(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled platform Pi is unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control.ts")
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	agent := filepath.Join(dir, "private/agent")
	sessions := filepath.Join(dir, "private/sessions")
	os.MkdirAll(root, 0o700)
	os.MkdirAll(agent, 0o700)
	var mu sync.Mutex
	var probes []sessionProbe
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages       json.RawMessage                            `json:"messages"`
			Tools          []struct{ Function struct{ Name string } } `json:"tools"`
			PromptCacheKey string                                     `json:"prompt_cache_key"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad request", 400)
			return
		}
		msgs := string(body.Messages)
		role := "worker"
		if strings.Contains(msgs, "=== Team coordination ===") {
			role = "leader"
		}
		names := []string{}
		for _, tool := range body.Tools {
			names = append(names, tool.Function.Name)
		}
		mu.Lock()
		probes = append(probes, sessionProbe{role, body.PromptCacheKey, msgs, r.Header.Get("X-Session-Affinity"), names})
		workerCalls := 0
		for _, p := range probes {
			if p.role == "worker" {
				workerCalls++
			}
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			chunk := map[string]any{"id": "x", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}}
			if reason != nil {
				chunk["usage"] = map[string]any{"prompt_tokens": 100, "completion_tokens": 10, "total_tokens": 110, "prompt_tokens_details": map[string]int{"cached_tokens": 60}}
			}
			raw, _ := json.Marshal(chunk)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		// A single buffered burst is deliberately not a generation-speed sample.
		// Flush the first real output and leave a measurable window for this
		// end-to-end assertion; the observer's unit tests cover fast bursts.
		finishStream := func(reason string) {
			w.(http.Flusher).Flush()
			time.Sleep(180 * time.Millisecond)
			emit(map[string]any{}, reason)
		}
		call := func(id, name string, args any) {
			raw, _ := json.Marshal(args)
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)}}}}, nil)
			finishStream("tool_calls")
		}
		final := func(text string) {
			emit(map[string]any{"role": "assistant", "content": text}, nil)
			finishStream("stop")
		}
		switch {
		case role == "worker" && workerCalls == 1:
			call("w1", "write", map[string]any{"path": "page.html", "content": "<h1>ok</h1>"})
		case role == "worker" && strings.Contains(msgs, "Continue page in round three"):
			final("Continued page.html using earlier decisions and check evidence.")
		case role == "worker" && strings.Contains(msgs, "Rework page in same round"):
			final("Reworked page.html in the same round.")
		case role == "worker":
			final("Wrote page.html.")
		case strings.Contains(msgs, "Third user request"):
			if strings.Contains(msgs, "Continued page.html using earlier decisions") {
				final("Integrated the third-turn continuation.")
			} else {
				call("d2", "delegate_task", map[string]any{"assigned_employee_id": "bot_frontend", "assessment": map[string]any{"work_class": "routine", "selection_reason": "Same frontend Bot continues its own existing page"}, "title": "Continue page in round three", "description": "Use earlier page.html decisions; change only its heading, one focused existing check."})
			}
		case strings.Contains(msgs, "Second user question"):
			final("Answered the follow-up from memory.")
		case strings.Contains(msgs, "Delegated work has settled"):
			if strings.Contains(msgs, "Reworked page.html in the same round.") {
				final("Integrated the member delivery.")
			} else {
				call("d-rework", "delegate_task", map[string]any{"assigned_employee_id": "bot_frontend", "assessment": map[string]any{"work_class": "routine", "selection_reason": "Focused rework on the same specified heading"}, "title": "Rework page in same round", "description": "Fix the heading to satisfy the original acceptance."})
			}
		default:
			call("d1", "delegate_task", map[string]any{"assigned_employee_id": "bot_frontend", "assessment": map[string]any{"work_class": "routine", "selection_reason": "Explicit frontend fixture for the specified page"}, "title": "Write page", "description": "Create page.html"})
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "test", "models": []any{map[string]any{"id": "m", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096, "compat": map[string]any{"supportsLongCacheRetention": true}}}}}}
	raw, _ := json.Marshal(models)
	os.WriteFile(filepath.Join(agent, "models.json"), raw, 0o600)
	os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0o600)
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath = root
	p.Mode = core.ModeLeader
	db.UpsertProject(ctx, p)
	for _, id := range []string{"bot_leader", "bot_frontend"} {
		emp, _ := db.GetEmployee(ctx, id)
		emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = "offline", "m", "off", false
		db.UpsertEmployee(ctx, emp)
	}
	broker := permissions.New(time.Second, nil)
	broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: root, Capabilities: []string{"file_write"}})
	bridgeURL := ""
	eng := engine.NewEngine(db, engine.Options{PiPath: piPath, AgentDir: agent, MaxConcurrentRuns: 1, SessionDir: sessions, PrepareRun: func(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID, Root: root})
		// PI_CACHE_RETENTION=long makes Pi emit its default per-session prompt_cache_key for this fixture.
		return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0", "PI_CACHE_RETENTION": "long"}, Cleanup: cleanup}, nil
	}})
	defer eng.Close(context.Background())
	srv := api.NewServer(db, eng, nil, root)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL
	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeLeader, Title: "Have the frontend write a page"})
	if err != nil {
		t.Fatal(err)
	}
	for ctx.Err() == nil {
		latest, _ := db.GetTask(ctx, task.ID)
		if latest != nil && store.Terminal(latest.Status) {
			task = latest
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if task.Status != core.TaskCompleted || task.ResultSummary != "Integrated the member delivery." {
		t.Fatalf("leader turn: %s %q", task.Status, task.ResultSummary)
	}
	usageFor := func(id string) *core.TurnUsage {
		t.Helper()
		for ctx.Err() == nil {
			u, err := eng.GetTurnUsage(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if u.Ready {
				return u
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("usage never finished cleanup")
		return nil
	}
	firstUsage := usageFor(task.ID)
	if !firstUsage.Complete || firstUsage.KnownRuns != 5 || len(firstUsage.Bots) != 2 || firstUsage.Tokens == nil || *firstUsage.Tokens != (core.TokenUsage{Input: 240, Output: 60, CacheRead: 360, Total: 660}) {
		t.Fatalf("delegated turn with rework usage (6 requests, 5 runs): %+v", firstUsage)
	}
	if s := firstUsage.Speed; s == nil || s.OutputTokens != 60 || s.MeasuredCalls != 6 || s.DurationMS <= 0 {
		t.Fatalf("missing request-matched output speed for delegated turn: %+v", s)
	}
	// Second user turn in the same conversation continues the same Pi session.
	followUp, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeLeader, Title: "Second user question", ConversationID: task.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	for ctx.Err() == nil {
		latest, _ := db.GetTask(ctx, followUp.ID)
		if latest != nil && store.Terminal(latest.Status) {
			followUp = latest
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if followUp.Status != core.TaskCompleted || followUp.ResultSummary != "Answered the follow-up from memory." {
		t.Fatalf("follow-up: %s %q", followUp.Status, followUp.ResultSummary)
	}
	nextUsage := usageFor(followUp.ID)
	if !nextUsage.Complete || nextUsage.Tokens == nil || *nextUsage.Tokens != (core.TokenUsage{Input: 40, Output: 10, CacheRead: 60, Total: 110}) {
		t.Fatalf("follow-up must exclude every earlier request: %+v", nextUsage)
	}
	if s := nextUsage.Speed; s == nil || s.OutputTokens != 10 || s.MeasuredCalls != 1 || s.DurationMS <= 0 {
		t.Fatalf("follow-up speed includes missing or historical observations: %+v", s)
	}
	third, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeLeader, Title: "Third user request", ConversationID: task.ConversationID})
	if err != nil {
		t.Fatal(err)
	}
	for ctx.Err() == nil {
		latest, _ := db.GetTask(ctx, third.ID)
		if latest != nil && store.Terminal(latest.Status) {
			third = latest
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if third.Status != core.TaskCompleted || third.ResultSummary != "Integrated the third-turn continuation." {
		t.Fatalf("third turn: %+v", third)
	}
	thirdUsage := usageFor(third.ID)
	if !thirdUsage.Complete || thirdUsage.Tokens == nil || *thirdUsage.Tokens != (core.TokenUsage{Input: 120, Output: 30, CacheRead: 180, Total: 330}) {
		t.Fatalf("new-round member usage must exclude prior turns: %+v", thirdUsage)
	}
	mu.Lock()
	defer mu.Unlock()
	var leader, worker []sessionProbe
	for _, probe := range probes {
		if probe.role == "worker" {
			worker = append(worker, probe)
		}
	}
	for _, probe := range probes {
		if probe.role == "leader" {
			leader = append(leader, probe)
		}
	}
	if len(leader) != 6 {
		t.Fatalf("leader model calls = %d, want 6 across three user turns and same-round rework", len(leader))
	}
	first, resumed, next := leader[0], leader[2], leader[3]
	if !strings.HasPrefix(next.messages, resumed.messages[:len(resumed.messages)-1]) || !strings.Contains(next.messages, "New user request in this same conversation") || !strings.Contains(next.messages, "Integrated the member delivery.") {
		t.Fatal("follow-up turn must extend the whole earlier conversation byte-for-byte")
	}
	if strings.Count(next.messages, "Task goal: Have the frontend write a page") != 1 || strings.Count(next.messages, `team_directory\":[`) != 1 {
		t.Fatal("follow-up must not resend the original task context or an unchanged team directory")
	}
	if first.affinity == "" || first.affinity != resumed.affinity || first.affinity != next.affinity || worker[0].affinity == "" || worker[0].affinity == first.affinity || worker[0].affinity != worker[1].affinity {
		t.Fatalf("x-session-affinity must be stable per conversation and separate for members: %q %q %q / %q %q", first.affinity, resumed.affinity, next.affinity, worker[0].affinity, worker[1].affinity)
	}
	if !strings.Contains(resumed.messages, `team_directory`) || !strings.Contains(resumed.messages, "delegate_task") || !strings.Contains(resumed.messages, "Delegated work has settled") || !strings.Contains(resumed.messages, "Wrote page.html.") {
		t.Fatalf("resumed Leader did not continue its own session with the delivery: %s", resumed.messages)
	}
	if strings.Count(resumed.messages, "Task goal: Have the frontend write a page") != 1 || strings.Contains(resumed.messages, "Unexpected end of JSON") {
		t.Fatal("resume must not repeat the task context or carry an aborted delegate call")
	}
	if !strings.HasPrefix(resumed.messages, first.messages[:len(first.messages)-1]) {
		t.Fatal("resumed request must extend the first request's message prefix byte-for-byte (prompt cache)")
	}
	if first.cacheKey == "" || !strings.HasPrefix(first.cacheKey, "bt-") || first.cacheKey != resumed.cacheKey {
		t.Fatalf("leader cache keys %q / %q must be one stable BotsTeam key", first.cacheKey, resumed.cacheKey)
	}
	if len(worker) != 4 || worker[0].cacheKey != worker[1].cacheKey || worker[0].cacheKey != worker[2].cacheKey || worker[0].cacheKey != worker[3].cacheKey || !strings.HasPrefix(worker[0].cacheKey, "bt-") || worker[0].cacheKey == first.cacheKey {
		t.Fatalf("worker cache keys: %+v", worker)
	}
	if !strings.HasPrefix(worker[2].messages, worker[1].messages[:len(worker[1].messages)-1]) || !strings.Contains(worker[2].messages, "New delegated assignment in this Bot's same project-conversation session") || !strings.Contains(worker[2].messages, "Wrote page.html.") || strings.Count(worker[2].messages, "Task goal: Write page") != 1 {
		t.Fatal("same-round rework must append to the earlier prefix without resending initial context")
	}
	if worker[2].affinity != worker[0].affinity || strings.Join(worker[2].tools, ",") != strings.Join(worker[0].tools, ",") {
		t.Fatal("member continuation changed its affinity/toolset")
	}
	// A later Leader round seconds later finds the member's cache warm: it
	// continues the same conversation session byte-for-byte and only appends the
	// new assignment (cold caches start fresh; see engine cache_window tests).
	if worker[3].affinity != worker[0].affinity || !strings.HasPrefix(worker[3].messages, worker[2].messages[:len(worker[2].messages)-1]) || strings.Count(worker[3].messages, "Task goal: Write page") != 1 || !strings.Contains(worker[3].messages, "New delegated assignment") || !strings.Contains(worker[3].messages, "Task goal: Continue page in round three") {
		t.Fatal("a later round with a warm cache must extend the member's conversation session, not restart or resend it")
	}
	if strings.Join(worker[3].tools, ",") != strings.Join(worker[0].tools, ",") {
		t.Fatal("a continued member session must keep the stable tool schemas")
	}
	has := func(names []string, n string) bool {
		for _, name := range names {
			if name == n {
				return true
			}
		}
		return false
	}
	if !has(first.tools, "delegate_task") || !has(first.tools, "team_list") {
		t.Fatalf("leader tools %v", first.tools)
	}
	for _, n := range []string{"delegate_task", "delegate_tasks", "team_list"} {
		if has(worker[0].tools, n) {
			t.Fatalf("member received Leader-only tool %s", n)
		}
	}
	if !has(first.tools, "task_result") || !has(worker[0].tools, "task_result") {
		t.Fatal("Leader and member must both be able to retrieve full teammate replies")
	}
	all, _ := os.ReadDir(sessions)
	var entries []os.DirEntry
	for _, entry := range all {
		if entry.IsDir() {
			entries = append(entries, entry)
		}
	}
	if len(entries) != 2 || !strings.HasPrefix(entries[0].Name(), "c-") || !strings.HasPrefix(entries[1].Name(), "w-") {
		t.Fatalf("one Leader session and one member session per conversation expected, got %v", entries)
	}
}
