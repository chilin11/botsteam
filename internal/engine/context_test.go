package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Test subprocess only: real JSONL RPC pipes, private fake history, no network.
func TestContextPiHelper(t *testing.T) {
	if os.Getenv("BOTSTEAM_CONTEXT_HELPER") != "1" {
		return
	}
	args := map[string]string{}
	for i, arg := range os.Args[:len(os.Args)-1] {
		if strings.HasPrefix(arg, "--") {
			args[arg] = os.Args[i+1]
		}
	}
	file, id := args["--session"], args["--session-id"]
	if file == "" {
		file = filepath.Join(args["--session-dir"], "fixture_"+id+".jsonl")
		if _, err := os.Stat(file); os.IsNotExist(err) {
			header, _ := json.Marshal(map[string]any{"type": "session", "id": id, "cwd": mustCWD(), "version": 3})
			_ = os.WriteFile(file, append(header, '\n'), 0600)
		}
	} else {
		raw, _ := os.ReadFile(file)
		var header struct{ ID string }
		_ = json.Unmarshal(bytes.SplitN(raw, []byte("\n"), 2)[0], &header)
		id = header.ID
		if os.Getenv("BOTSTEAM_CONTEXT_WRONG_RESUME_ID") == "1" {
			id = "other-session"
		}
	}
	trace := func(v any) {
		f, _ := os.OpenFile(os.Getenv("BOTSTEAM_CONTEXT_TRACE"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if f != nil {
			_ = json.NewEncoder(f).Encode(v)
			_ = f.Close()
		}
	}
	trace(map[string]any{"launch": true, "fast": os.Getenv("BOTSTEAM_FAST_MODE"), "file": file, "id": id, "cwd": mustCWD(), "system": os.Getenv("BOTSTEAM_SYSTEM_PROMPT"), "caps": os.Getenv("BOTSTEAM_TOOL_CAPABILITIES"), "toolset": os.Getenv("BOTSTEAM_TOOLSET"), "affinity": os.Getenv("BOTSTEAM_SESSION_AFFINITY"), "cache": os.Getenv("BOTSTEAM_CACHE_KEY")})
	appendEntry := func(kind, content string) {
		f, _ := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0600)
		if f != nil {
			entry := map[string]any{"type": kind}
			if kind == "message" {
				entry["message"] = map[string]string{"role": "user", "content": content}
			}
			_ = json.NewEncoder(f).Encode(entry)
			_ = f.Close()
		}
	}
	model := map[string]any{"id": "offline-model", "provider": "offline"}
	thinking := "off"
	auto := false
	var out sync.Mutex
	send := func(v any) { out.Lock(); defer out.Unlock(); _ = json.NewEncoder(os.Stdout).Encode(v) }
	// Like real Pi, compact() first aborts an in-flight agent turn.
	var turnMu sync.Mutex
	var inflight chan struct{}
	waitBarrier := func(key string) {
		if barrier := os.Getenv(key); barrier != "" {
			_ = os.WriteFile(barrier+".entered", []byte("entered"), 0600)
			for {
				if _, err := os.Stat(barrier + ".release"); err == nil {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
	}
	toolTurn := os.Getenv("BOTSTEAM_CONTEXT_TOOL_TURN") == "1"
	fullTokens := 8000
	if raw := os.Getenv("BOTSTEAM_CONTEXT_TOKENS"); raw != "" {
		_, _ = fmt.Sscan(raw, &fullTokens)
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	for scanner.Scan() {
		var req map[string]any
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(2)
		}
		trace(req)
		data := any(map[string]any{})
		var afterResponse map[string]any
		switch req["type"] {
		case "set_model":
			model = map[string]any{"id": req["modelId"], "provider": req["provider"]}
			data = model
		case "set_thinking_level":
			thinking, _ = req["level"].(string)
		case "set_auto_compaction":
			auto, _ = req["enabled"].(bool)
		case "get_available_thinking_levels":
			data = map[string]any{"levels": []string{"off", "high"}}
		case "get_state":
			waitBarrier("BOTSTEAM_CONTEXT_STATE_BARRIER")
			data = map[string]any{"sessionId": id, "model": model, "thinkingLevel": thinking, "autoCompactionEnabled": auto}
		case "prompt":
			message, _ := req["message"].(string)
			if mode := os.Getenv("BOTSTEAM_CONTEXT_REJECTION"); mode != "" {
				if mode == "agent_settled" {
					send(map[string]any{"type": mode, "aborted": false})
				}
				if mode == "thinking_delta" {
					send(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]string{"type": mode, "delta": "test"}})
				}
				if mode == "auto_retry_start" || mode == "auto_retry_end" {
					send(map[string]any{"type": mode, "attempt": 1, "maxAttempts": 2, "success": false})
				}
				if mode == "side-effect" {
					send(map[string]any{"type": "tool_execution_start", "toolCallId": "call-preflight", "toolName": "read", "args": map[string]any{}})
				}
				if mode == "written" {
					appendEntry("message", message)
				}
				if mode == "lost" {
					os.Exit(1)
				}
				send(map[string]any{"id": req["id"], "type": "response", "command": "prompt", "success": false, "error": "preflight failed"})
				continue
			}
			appendEntry("message", message)
			data = map[string]any{"disposition": "accepted"}
		case "compact":
			turnMu.Lock()
			if inflight != nil {
				close(inflight)
				inflight = nil
				trace(map[string]any{"compact_during_turn": true})
			}
			turnMu.Unlock()
			if mutation := os.Getenv("BOTSTEAM_COMPACT_MUTATION"); mutation != "" {
				raw, err := os.ReadFile(file)
				if err != nil {
					os.Exit(3)
				}
				switch mutation {
				case "partial":
					raw = append(raw, `{"type":"compaction"`...)
				case "header":
					raw = raw[:bytes.IndexByte(raw, '\n')+1]
				case "truncated":
					raw = raw[:bytes.LastIndexByte(raw[:len(raw)-1], '\n')+1]
				case "complete":
					raw = append(raw, `{"type":"compaction","id":"c","parentId":"b","firstKeptEntryId":"a","timestamp":"2026-12-26T00:00:00Z","summary":"retained","tokensBefore":90000}`+"\n"...)
				}
				if err = os.WriteFile(file, raw, 0600); err != nil {
					os.Exit(4)
				}
			}
			waitBarrier("BOTSTEAM_CONTEXT_BARRIER")
			mode := os.Getenv("BOTSTEAM_CONTEXT_COMPACT_FRAMES")
			if mode == "failed" || mode == "aborted" {
				send(map[string]any{"type": "compaction_end", "reason": "manual", "aborted": mode == "aborted", "errorMessage": "private-native-error-marker"})
				send(map[string]any{"id": req["id"], "type": "response", "command": "compact", "success": false, "error": "private-native-error-marker"})
				continue
			}
			appendEntry("compaction", "")
			result := map[string]any{"summary": "retained history summary", "firstKeptEntryId": "entry-1", "tokensBefore": 8000, "estimatedTokensAfter": 800}
			if mode == "dual-before" || mode == "dual-after" {
				result["summary"] = "API_KEY=private-summary-value\nCookie: first=private-cookie-first; second=private-cookie-second\n-----BEGIN PRIVATE KEY-----\nprivate-key-head\nprivate-key-tail\n-----END PRIVATE KEY-----\n" + strings.Repeat("历史", 2000)
				result["details"] = map[string]any{"ignored": "private-native-details"}
				send(map[string]any{"type": "compaction_start", "reason": "manual"})
				event := map[string]any{"type": "compaction_end", "reason": "manual", "result": result}
				if mode == "dual-before" {
					send(event)
				} else {
					afterResponse = event
				}
			}
			data = result
		case "get_session_stats":
			raw, _ := os.ReadFile(file)
			contextTokens := fullTokens
			if bytes.Contains(raw, []byte(`"compaction"`)) {
				contextTokens = 800
			}
			data = map[string]any{"sessionId": id, "tokens": map[string]int{"input": 900000, "output": 100, "cacheRead": 200, "cacheWrite": 0, "total": 900300}, "contextUsage": map[string]any{"tokens": contextTokens, "contextWindow": 100000, "percent": float64(contextTokens) / 1000}}
		}
		send(map[string]any{"id": req["id"], "type": "response", "command": req["type"], "success": true, "data": data})
		if afterResponse != nil {
			send(afterResponse)
		}
		if req["type"] == "prompt" && toolTurn {
			abort := make(chan struct{})
			turnMu.Lock()
			inflight = abort
			turnMu.Unlock()
			go func() {
				send(map[string]any{"type": "tool_execution_start", "toolCallId": "call-1", "toolName": "read", "args": map[string]any{"path": "a.txt"}})
				send(map[string]any{"type": "tool_execution_end", "toolCallId": "call-1", "toolName": "read", "result": map[string]any{"content": []any{}}, "isError": false})
				select {
				case <-abort:
					send(map[string]any{"type": "agent_end", "messages": []any{map[string]any{"role": "assistant", "stopReason": "aborted", "errorMessage": "Request aborted", "content": []any{}}}})
				case <-time.After(600 * time.Millisecond):
					turnMu.Lock()
					inflight = nil
					turnMu.Unlock()
					send(map[string]any{"type": "agent_end", "messages": []any{map[string]any{"role": "assistant", "stopReason": "stop", "content": []any{map[string]any{"type": "text", "text": "fixture done"}}}}})
				}
				send(map[string]any{"type": "agent_settled"})
			}()
		} else if req["type"] == "prompt" {
			if os.Getenv("BOTSTEAM_CONTEXT_NATIVE_COMPACT") == "1" {
				send(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]string{"type": "text_delta", "delta": "before compact"}})
				send(map[string]any{"type": "compaction_start", "reason": "overflow"})
				send(map[string]any{"type": "auto_compaction_end", "reason": "overflow", "result": map[string]any{"summary": "retained boundary", "details": map[string]string{"private": "HIDDEN_DETAIL"}}})
				send(map[string]any{"type": "compaction_start", "reason": "threshold"})
			}
			send(map[string]any{"type": "agent_end", "messages": []any{map[string]any{"role": "assistant", "stopReason": "stop", "content": []any{map[string]any{"type": "text", "text": "fixture done"}}}}})
			send(map[string]any{"type": "agent_settled"})
		}
	}
	os.Exit(0)
}

func mustCWD() string { cwd, _ := os.Getwd(); return cwd }

func contextFixture(t *testing.T, prepare func(context.Context, *core.Task, *core.Project, *core.Employee, string) (RunSetup, error)) (*Engine, *store.Store, string) {
	t.Helper()
	e, s := offlineEngine(t, prepare)
	dir := t.TempDir()
	script := fakePiScript(t, dir, "BOTSTEAM_CONTEXT_HELPER", "TestContextPiHelper")
	e.opts.PiPath, e.opts.SessionDir = script, filepath.Join(dir, "sessions")
	trace := filepath.Join(dir, "trace.jsonl")
	t.Setenv("BOTSTEAM_CONTEXT_TRACE", trace)
	return e, s, trace
}

func contextTurn(t *testing.T, e *Engine, s *store.Store, req SubmitTaskRequest) *core.Task {
	t.Helper()
	task, err := e.SubmitTask(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	task = awaitTask(t, s, task.ID)
	if task.Status != core.TaskCompleted {
		t.Fatalf("turn failed: %+v", task)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		e.mu.Lock()
		live := e.jobs[task.ID] != nil
		e.mu.Unlock()
		if !live {
			return task
		}
	}
	t.Fatal("job cleanup did not finish")
	return nil
}

func contextTrace(t *testing.T, file string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var row map[string]any
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	return rows
}

func TestContextIdleCompactionPreservesSessionAndAccounting(t *testing.T) {
	for _, kind := range []string{"conversation", "leader", "direct", "directoryless"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			e, s, trace := contextFixture(t, nil)
			req := SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Original root question"}
			if kind == "conversation" {
				if err := os.MkdirAll(e.opts.AgentDir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(e.opts.AgentDir, "models.json"), []byte(`{"providers":{"offline":{"api":"openai-responses","models":[{"id":"gpt-test"}]}}}`), 0600); err != nil {
					t.Fatal(err)
				}
				emp, err := s.GetEmployee(ctx, req.AssignedEmployeeID)
				if err != nil {
					t.Fatal(err)
				}
				emp.ModelID, emp.FastMode = "gpt-test", true
				if err = s.UpsertEmployee(ctx, emp); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "leader" {
				req.AssignedEmployeeID, req.Mode = "bot_leader", core.ModeLeader
			}
			if kind == "direct" || kind == "directoryless" {
				req.Channel = core.ChannelDirect
			}
			if kind == "directoryless" {
				p, err := s.ResolveDirectorylessProject(ctx, req.AssignedEmployeeID)
				if err != nil {
					t.Fatal(err)
				}
				req.ProjectID = p.ID
			}
			first := contextTurn(t, e, s, req)
			req.ConversationID, req.Title = first.ConversationID, "Follow-up question"
			task := contextTurn(t, e, s, req)
			stats, err := e.GetTaskSessionStats(ctx, task.ID)
			if err != nil || stats.ContextUsage == nil || *stats.ContextUsage.Tokens != 8000 || stats.Tokens.Total == *stats.ContextUsage.Tokens {
				t.Fatalf("idle context vs cumulative usage: %+v %v", stats, err)
			}
			beforeTrace := contextTrace(t, trace)
			// Read-only meter is independent of even a missing Pi executable.
			pi := e.opts.PiPath
			e.opts.PiPath = "/nonexistent/pi"
			if _, err = e.GetTaskSessionStats(ctx, task.ID); err != nil {
				t.Fatal(err)
			}
			e.opts.PiPath = pi
			if !reflect.DeepEqual(beforeTrace, contextTrace(t, trace)) {
				t.Fatal("stats launched Pi")
			}
			emp, _ := s.GetEmployee(ctx, task.AssignedEmployeeID)
			plan := e.planSession(ctx, task, emp)
			// Upgrade fixture: the persisted marker predates runtime fingerprints.
			// Older markers also omitted session_id; the original deterministic ID
			// must still resolve to this exact JSONL, without a new normal turn.
			legacy := map[string]any{"task_id": task.ID, "team_sha": plan.marker.TeamSHA, "rules_sha": plan.marker.RulesSHA, "updated_at": plan.marker.UpdatedAt}
			if kind == "direct" || kind == "directoryless" {
				legacy["session_id"] = plan.id
			}
			raw, err := json.Marshal(legacy)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(plan.dir, markerFile), raw, 0600); err != nil {
				t.Fatal(err)
			}
			original, err := os.ReadFile(plan.file)
			if err != nil {
				t.Fatal(err)
			}
			run, _ := s.GetLatestRunByTask(ctx, task.ID)
			usage, _ := e.GetTurnUsage(ctx, task.ID)
			res, err := e.CompactTask(ctx, task.ID, "Keep implementation decisions")
			if err != nil || res.TokensBefore != 8000 {
				t.Fatalf("compact: %+v %v", res, err)
			}
			after, _ := os.ReadFile(plan.file)
			if kind == "directoryless" {
				original = bytes.SplitN(original, []byte("\n"), 2)[1]
				after = bytes.SplitN(after, []byte("\n"), 2)[1]
			}
			if !bytes.HasPrefix(after, original) || !bytes.Contains(after, []byte(`"compaction"`)) {
				t.Fatal("compaction destroyed or replaced history")
			}
			checkpoint := e.planSession(ctx, task, emp)
			if checkpoint.file != plan.file || checkpoint.id != plan.id || checkpoint.marker.TaskID != task.ID || checkpoint.marker.TeamSHA != plan.marker.TeamSHA || checkpoint.marker.RulesSHA != plan.marker.RulesSHA {
				t.Fatal("marker identity/context hashes changed")
			}
			stats, err = e.GetTaskSessionStats(ctx, task.ID)
			if err != nil || stats.SessionID != plan.id || *stats.ContextUsage.Tokens != 800 {
				t.Fatalf("post compact meter: %+v %v", stats, err)
			}
			newRun, _ := s.GetLatestRunByTask(ctx, task.ID)
			newUsage, _ := e.GetTurnUsage(ctx, task.ID)
			if !reflect.DeepEqual(run, newRun) || !reflect.DeepEqual(usage, newUsage) {
				t.Fatal("manual compact changed completed turn accounting")
			}
			rows, _ := s.ListTasksByProject(ctx, task.ProjectID)
			if len(rows) != 2 {
				t.Fatal("manual compact created a task")
			}
			events, _ := s.ListEvents(ctx, task.ID, 0, 100)
			last := events[len(events)-2:]
			if last[0].Type != "compaction_summary" || last[1].Type != "context_usage" || last[0].RunID != "" || last[1].RunID != "" {
				t.Fatalf("idle events: %+v", last)
			}
			all := contextTrace(t, trace)
			var launches []map[string]any
			compactCalls := 0
			for _, row := range all {
				if row["launch"] == true {
					launches = append(launches, row)
				}
				if row["type"] == "compact" {
					compactCalls++
					if row["customInstructions"] != "Keep implementation decisions" {
						t.Fatal("instructions not forwarded natively")
					}
				}
			}
			if len(launches) != 3 || compactCalls != 1 {
				t.Fatalf("launches=%d compact RPCs=%d", len(launches), compactCalls)
			}
			if kind == "directoryless" {
				delete(launches[1], "cwd") // each directoryless process uses a fresh private temp CWD
				delete(launches[2], "cwd")
			}
			if kind == "conversation" && launches[2]["fast"] != "priority" {
				t.Fatalf("manual compaction lost Fast mode: %+v", launches[2])
			}
			if !reflect.DeepEqual(launches[1], launches[2]) {
				t.Fatalf("resumed runtime/cache semantics changed: %v / %v", launches[1], launches[2])
			}
			for _, row := range all[len(beforeTrace):] {
				if row["type"] == "prompt" {
					t.Fatal("ordinary prompt used for compaction")
				}
			}
			if _, err = e.CompactTask(ctx, first.ID, ""); !errors.Is(err, ErrContextUnavailable) {
				t.Fatalf("stale task: %v", err)
			}
			// A normal next turn still resumes the compacted exact session.
			req.Title = "Continue after compaction"
			next := contextTurn(t, e, s, req)
			if e.planSession(ctx, next, emp).id != plan.id {
				t.Fatal("normal follow-up lost the compacted session")
			}
		})
	}
}

func TestContextStatsUsesLatestPersistedSnapshotWithoutInventingContext(t *testing.T) {
	e, s, _ := contextFixture(t, nil)
	ctx := context.Background()
	for _, payload := range []string{
		`{"tokens":{"total":900000},"contextUsage":{"tokens":8000,"contextWindow":100000,"percent":8}}`,
		`{"tokens":{"total":950000},"contextUsage":{"tokens":null,"contextWindow":100000,"percent":null}}`,
	} {
		if _, err := s.RecordEvent(ctx, "idle-task", "", "context_usage", payload); err != nil {
			t.Fatal(err)
		}
	}
	stats, err := e.GetTaskSessionStats(ctx, "idle-task")
	if err != nil || stats.ContextUsage.Tokens != nil || stats.ContextUsage.Percent != nil || stats.Tokens.Total != 950000 {
		t.Fatalf("latest/unknown context was fabricated: %+v %v", stats, err)
	}
	if _, err = e.GetTaskSessionStats(ctx, "missing"); !errors.Is(err, ErrContextUnavailable) {
		t.Fatal(err)
	}
	if _, err = s.RecordEvent(ctx, "idle-task", "", "context_usage", `{"tokens":{"total":999999}}`); err != nil {
		t.Fatal(err)
	}
	stats, err = e.GetTaskSessionStats(ctx, "idle-task")
	if err != nil || stats.ContextUsage != nil {
		t.Fatal("cumulative tokens became context")
	}
}

func TestContextCompactionFencesSendRetryExecutionAndCleanup(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	e, s, _ := contextFixture(t, func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (RunSetup, error) {
		if runID != "" {
			return RunSetup{}, nil
		}
		return RunSetup{Cleanup: func() { close(entered); <-release }}, nil
	})
	ctx := context.Background()
	req := SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Root"}
	task := contextTurn(t, e, s, req)
	req.ConversationID = task.ConversationID
	done := make(chan error, 1)
	go func() { _, err := e.CompactTask(ctx, task.ID, ""); done <- err }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("compaction did not reach cleanup")
	}
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	if _, err := e.CompactTask(ctx, task.ID, ""); !errors.Is(err, ErrContextBusy) {
		t.Fatalf("parallel compact: %v", err)
	}
	if _, err := e.SubmitTask(ctx, req); !errors.Is(err, ErrContextBusy) {
		t.Fatalf("send during cleanup: %v", err)
	}
	if _, err := e.RetryTask(ctx, task.ID, RetryRequest{}); !errors.Is(err, ErrContextBusy) {
		t.Fatalf("retry during cleanup: %v", err)
	}
	pending := &core.Task{ID: "task_external_pending", ProjectID: task.ProjectID, AssignedEmployeeID: task.AssignedEmployeeID, Mode: task.Mode, ConversationID: task.ConversationID, Title: "Externally persisted queued turn"}
	if err := s.CreateTask(ctx, pending); err != nil {
		t.Fatal(err)
	}
	if err := e.ExecuteTask(ctx, pending.ID); !errors.Is(err, ErrContextBusy) {
		t.Fatalf("execution startup ignored fence: %v", err)
	}
	if err := s.UpdateTaskStatus(ctx, pending.ID, core.TaskCancelled); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	contextTurn(t, e, s, req)
}

func TestContextCompactionRejectsQueuedCleanupAndSessionMismatch(t *testing.T) {
	e, s, trace := contextFixture(t, nil)
	ctx := context.Background()
	req := SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Root"}
	task := contextTurn(t, e, s, req)
	before := contextTrace(t, trace)
	// Terminal persistence is not cleanup proof; a registered job stays busy.
	e.mu.Lock()
	j := e.newJobLocked(ctx, task)
	e.mu.Unlock()
	if _, err := e.CompactTask(ctx, task.ID, ""); !errors.Is(err, ErrContextBusy) {
		t.Fatal(err)
	}
	e.mu.Lock()
	delete(e.jobs, task.ID)
	j.cancel()
	close(j.done)
	e.mu.Unlock()
	queued := &core.Task{ID: "task_other_bot", ProjectID: task.ProjectID, AssignedEmployeeID: "bot_backend_senior", Mode: core.ModeDirect, ConversationID: task.ConversationID, Title: "Queued other Bot in same conversation"}
	if err := s.CreateTask(ctx, queued); err != nil {
		t.Fatal(err)
	}
	if _, err := e.CompactTask(ctx, task.ID, ""); !errors.Is(err, ErrContextBusy) {
		t.Fatalf("same-conversation queue: %v", err)
	}
	if err := s.UpdateTaskStatus(ctx, queued.ID, core.TaskCancelled); err != nil {
		t.Fatal(err)
	}
	// A different Bot cannot compact this Bot's persisted session.
	if _, err := e.CompactTask(ctx, queued.ID, ""); !errors.Is(err, ErrContextUnavailable) {
		t.Fatalf("Bot session mismatch: %v", err)
	}
	emp, _ := s.GetEmployee(ctx, task.AssignedEmployeeID)
	original := *emp
	targetPlan := func() (sessionPlan, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		_, _, _, plan, _, err := e.idleContextLocked(ctx, task.ID)
		return plan, err
	}
	current, err := targetPlan()
	if err != nil {
		t.Fatal(err)
	}
	// History is Bot-scoped: after a provider/model change, compaction still
	// targets this Bot's own session (it then runs with the current selection).
	for _, mismatch := range []string{"provider", "model"} {
		*emp = original
		switch mismatch {
		case "provider":
			emp.ProviderID = "changed"
		case "model":
			emp.ModelID = "changed"
		}
		if err := s.UpsertEmployee(ctx, emp); err != nil {
			t.Fatal(err)
		}
		if plan, err := targetPlan(); err != nil || plan.dir != current.dir || plan.id != current.id {
			t.Fatalf("%s change left the Bot's session: %v %+v", mismatch, err, plan)
		}
	}
	if err := s.UpsertEmployee(ctx, &original); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, contextTrace(t, trace)) {
		t.Fatal("rejected compaction started Pi")
	}
}

func TestContextCloseCancelsCompactionAndWaitsForCleanup(t *testing.T) {
	cleanupEntered, release := make(chan struct{}), make(chan struct{})
	e, s, _ := contextFixture(t, func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (RunSetup, error) {
		if runID != "" {
			return RunSetup{}, nil
		}
		return RunSetup{Cleanup: func() { close(cleanupEntered); <-release }}, nil
	})
	task := contextTurn(t, e, s, SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Root"})
	barrier := filepath.Join(t.TempDir(), "compact")
	t.Setenv("BOTSTEAM_CONTEXT_BARRIER", barrier)
	done := make(chan error, 1)
	go func() { _, err := e.CompactTask(context.Background(), task.ID, ""); done <- err }()
	defer close(release)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(barrier + ".entered"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("native compact never started")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := e.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close did not wait for compact cleanup: %v", err)
	}
	select {
	case <-cleanupEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not cancel compact subprocess")
	}
	if _, err := s.GetTask(context.Background(), task.ID); err != nil {
		t.Fatal("store closed before compaction cleanup", err)
	}
	e.mu.Lock()
	fenced := len(e.compactions) == 1
	e.mu.Unlock()
	if !fenced {
		t.Fatal("chat fence released before cleanup completed")
	}
	// The deferred release runs before the fixture's Close waits for SQLite.
}

func TestContextCompactionUsesCurrentRoleAndTools(t *testing.T) {
	e, s, trace := contextFixture(t, nil)
	ctx := context.Background()
	req := SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Original root"}
	task := contextTurn(t, e, s, req)
	emp, err := s.GetEmployee(ctx, task.AssignedEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	plan := e.planSession(ctx, task, emp)
	before := contextTrace(t, trace)
	emp.Role = "backend"
	emp.Instructions = "CURRENT_ROLE_INSTRUCTIONS"
	emp.ToolCapabilities = []string{}
	if err := s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	if _, err := e.CompactTask(ctx, task.ID, "Keep earlier decisions"); err != nil {
		t.Fatalf("current role/tool configuration must be allowed: %v", err)
	}
	var compactLaunch map[string]any
	compactCalls := 0
	for _, row := range contextTrace(t, trace)[len(before):] {
		if row["launch"] == true {
			if compactLaunch != nil {
				t.Fatal("compaction launched more than one Pi process")
			}
			compactLaunch = row
		}
		if row["type"] == "compact" {
			compactCalls++
		}
		if row["type"] == "prompt" {
			t.Fatal("settings changes caused an ordinary prompt during compaction")
		}
	}
	if compactCalls != 1 || compactLaunch["file"] != plan.file || compactLaunch["id"] != plan.id || compactLaunch["affinity"] != plan.id {
		t.Fatalf("current settings lost the persisted session: %v", compactLaunch)
	}
	if compactLaunch["system"] != systemPrompt(emp, false) || compactLaunch["caps"] != "[]" || compactLaunch["cache"] != promptCacheKey(emp, systemPrompt(emp, false)) {
		t.Fatalf("compaction did not use current role/tool/cache configuration: %v", compactLaunch)
	}
	// A normal continuation uses precisely the same updated configuration.
	req.ConversationID, req.Title = task.ConversationID, "Normal continuation"
	next := contextTurn(t, e, s, req)
	if nextPlan := e.planSession(ctx, next, emp); nextPlan.file != plan.file || nextPlan.id != plan.id {
		t.Fatal("normal continuation lost the compacted session")
	}
	var continuationLaunch map[string]any
	for _, row := range contextTrace(t, trace) {
		if row["launch"] == true {
			continuationLaunch = row
		}
	}
	if !reflect.DeepEqual(compactLaunch, continuationLaunch) {
		t.Fatalf("compaction and normal continuation used different settings: %v / %v", compactLaunch, continuationLaunch)
	}
}

// Regression (conv stuck at ~80%): a Bot over its auto-compact threshold must
// never compact while a turn is in flight, because Pi's compact aborts the model
// request that follows a tool result and fails the Run as "aborted". The next
// resumed turn compacts at the boundary, before its prompt and usage baseline.
func TestProductionRunPumpProjectsCompactionAndAbortsOpenReceipt(t *testing.T) {
	t.Setenv("BOTSTEAM_CONTEXT_NATIVE_COMPACT", "1")
	e, s, _ := contextFixture(t, nil)
	task := contextTurn(t, e, s, SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Compaction pump"})
	events, err := s.ListEvents(t.Context(), task.ID, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	textIndex := -1
	var states []string
	for i, ev := range events {
		if ev.Type == "text_delta" && strings.Contains(ev.Payload, "before compact") {
			textIndex = i
		}
		if ev.Type == "compaction_summary" {
			if textIndex < 0 || textIndex >= i || strings.Contains(ev.Payload, "HIDDEN_DETAIL") {
				t.Fatalf("unsafe compaction order or payload: %d %s", i, ev.Payload)
			}
			states = append(states, decodeCompaction(t, ev).State)
		}
	}
	if len(states) != 2 || states[0] != "completed" || states[1] != "aborted" {
		t.Fatalf("missing native pump receipts: %v", states)
	}
}

func TestThresholdCompactionRunsBetweenTurnsNotMidTurn(t *testing.T) {
	t.Setenv("BOTSTEAM_CONTEXT_TOKENS", "90000")
	t.Setenv("BOTSTEAM_CONTEXT_TOOL_TURN", "1")
	ctx := context.Background()
	e, s, trace := contextFixture(t, nil)
	emp, err := s.GetEmployee(ctx, "bot_frontend")
	if err != nil || emp == nil {
		t.Fatal(err)
	}
	emp.AutoCompact, emp.CompactThreshold = true, 80
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	req := SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Long running work"}
	first := contextTurn(t, e, s, req) // previously failed: aborted by mid-turn compact
	req.ConversationID, req.Title = first.ConversationID, "Continue the work"
	second := contextTurn(t, e, s, req)
	launches, compacts, prompted := 0, 0, false
	for _, row := range contextTrace(t, trace) {
		if row["compact_during_turn"] == true {
			t.Fatal("compacted while a turn was in flight")
		}
		if row["launch"] == true {
			launches++
			prompted = false
		}
		switch row["type"] {
		case "prompt":
			prompted = true
		case "compact":
			compacts++
			if row["customInstructions"] != defaultCompactionFocus {
				t.Fatal("threshold compaction lost restart guidance")
			}
			if launches != 2 || prompted {
				t.Fatalf("threshold compaction must precede the resumed turn's prompt (launch=%d prompted=%v)", launches, prompted)
			}
		}
	}
	if launches != 2 || compacts != 1 {
		t.Fatalf("launches=%d compacts=%d", launches, compacts)
	}
	run, err := s.GetLatestRunByTask(ctx, second.ID)
	if err != nil || run == nil {
		t.Fatal(err)
	}
	events, _ := s.ListEvents(ctx, second.ID, 0, 200)
	compacted, session := -1, -1
	for i, ev := range events {
		if ev.Type == "compaction_summary" && ev.RunID == run.ID {
			compacted = i
		}
		if ev.Type == "session_context" {
			session = i
		}
	}
	if compacted < 0 || session < compacted {
		t.Fatalf("compaction event %d must precede session_context %d", compacted, session)
	}
	stats, err := e.GetTaskSessionStats(ctx, second.ID)
	if err != nil || stats.ContextUsage == nil || *stats.ContextUsage.Tokens != 800 {
		t.Fatalf("post-compaction context: %+v %v", stats, err)
	}
}

// SSH chats keep Pi and its JSONL locally, so idle /compact works without any
// SSH run setup, connection or remote fallback, in the private local CWD only.
func TestContextIdleCompactionSupportsLocalSSHHistory(t *testing.T) {
	ctx := context.Background()
	e, s, trace := contextFixture(t, func(context.Context, *core.Task, *core.Project, *core.Employee, string) (RunSetup, error) {
		return RunSetup{}, errors.New("SSH run setup must not be used for idle compaction")
	})
	remote := &core.Project{ID: "proj_ssh_context", Name: "Remote", Mode: core.ModeDirect, DefaultEmployeeID: "bot_frontend", LeaderEmployeeID: "bot_leader", SettingsJSON: "{}", Workspace: &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture", CanonicalRoot: "/srv/fixture", RootIdentity: "device:inode", OS: "linux", Arch: "amd64", PathFlavor: "posix"}}
	if err := s.UpsertProject(ctx, remote); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "ssh-context-root", ProjectID: remote.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "Remote chat"}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	task, _ = s.GetTask(ctx, task.ID)
	emp, _ := s.GetEmployee(ctx, task.AssignedEmployeeID)
	emp, err := e.resolveConversationEmployeeModel(ctx, remote, emp, task.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	plan := e.planLocalSSHSession(ctx, task, emp)
	cwd := filepath.Join(t.TempDir(), "ssh-agent-cwd", remote.ID)
	if err = os.MkdirAll(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(plan.dir, 0700); err != nil {
		t.Fatal(err)
	}
	header, _ := json.Marshal(map[string]any{"type": "session", "id": plan.id, "cwd": cwd, "version": 3})
	file := filepath.Join(plan.dir, "history_"+plan.id+".jsonl")
	original := append(append(header, '\n'), []byte("{\"type\":\"message\"}\n")...)
	if err = os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err = plan.writeMarker(sessionMarker{TaskID: task.ID}); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(cwd, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = e.CompactTask(ctx, task.ID, ""); !errors.Is(err, ErrContextUnavailable) {
		t.Fatalf("shared CWD must be refused: %v", err)
	}
	if err = os.Chmod(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	res, err := e.CompactTask(ctx, task.ID, "")
	if err != nil || res == nil {
		t.Fatalf("ssh compact: %+v %v", res, err)
	}
	after, _ := os.ReadFile(file)
	if !bytes.HasPrefix(after, original) || !bytes.Contains(after, []byte(`"compaction"`)) {
		t.Fatal("ssh compaction destroyed or missed the local history")
	}
	var launch map[string]any
	for _, row := range contextTrace(t, trace) {
		if row["launch"] == true {
			launch = row
		}
	}
	want := evalSymlinks(t, cwd)
	got := evalSymlinks(t, fmt.Sprint(launch["cwd"]))
	if launch == nil || got != want || launch["file"] != file {
		t.Fatalf("compaction launched outside the private SSH agent CWD: %v", launch)
	}
}
