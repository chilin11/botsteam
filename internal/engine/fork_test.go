package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func TestForkFirstProviderRequestAfterRestartStopsAtExactReply(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pi := os.Getenv("BOTSTEAM_PI_PATH")
	if pi == "" {
		if runtime.GOOS == "windows" {
			t.Skip("set BOTSTEAM_PI_PATH to the Windows Pi executable")
		}
		pi, _ = filepath.Abs("../../resources/pi-engine/pi")
	}
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	t.Setenv("PI_OFFLINE", "1")
	const beforeUser = "anchor-user-sentinel"
	const beforeReply = "exact-anchor-reply-sentinel"
	const afterUser = "AFTER-ANCHOR-USER-MUST-NOT-COPY"
	const afterReply = "AFTER-ANCHOR-REPLY-MUST-NOT-COPY"
	var m sync.Mutex
	var bodies []string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages json.RawMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(400)
			return
		}
		m.Lock()
		bodies = append(bodies, string(req.Messages))
		n := len(bodies)
		m.Unlock()
		reply := "branch continued"
		if n == 1 {
			reply = beforeReply
		} else if n == 2 {
			reply = afterReply
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range []map[string]any{{"role": "assistant", "content": reply}, {}} {
			var reason any
			if len(chunk) == 0 {
				reason = "stop"
			}
			b, _ := json.Marshal(map[string]any{"id": "fork-wire", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": chunk, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()
	dir := t.TempDir()
	work := filepath.Join(dir, "project")
	agent := filepath.Join(dir, "agent")
	sessions := filepath.Join(dir, "sessions")
	for _, p := range []string{work, agent, sessions} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	config := fmt.Sprintf(`{"providers":{"fixture":{"api":"openai-completions","baseUrl":%q,"apiKey":"local-fake-token","models":[{"id":"m","contextWindow":32768,"maxTokens":2048}]}}}`, model.URL+"/v1")
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off"}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err = db.MigrateFork(); err != nil {
		t.Fatal(err)
	}
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath = work
	if err = db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	emp, _ := db.GetEmployee(ctx, "bot_frontend")
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = "fixture", "m", "off", false
	if err = db.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	source, _ := db.CreateConversation(ctx, p.ID, "Source chat")
	options := Options{PiPath: pi, AgentDir: agent, SessionDir: sessions}
	e := NewEngine(db, options)
	defer func() { _ = e.Close(ctx) }()
	original := &core.Task{ID: "task_fork_source", ProjectID: p.ID, ConversationID: source.ID, Channel: core.ChannelProject, Mode: core.ModeDirect, AssignedEmployeeID: emp.ID, Title: "visible first request"}
	if err = db.CreateTask(ctx, original); err != nil {
		t.Fatal(err)
	}
	run := &core.Run{ID: "run_fork_source", TaskID: original.ID, EmployeeID: emp.ID, ModelID: "m", ThinkingLevel: "off", Status: core.RunRunning}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	nativeDir := filepath.Join(sessions, conversationSessionKey(source.ID, emp.ID))
	native, err := piruntime.NewClient(piruntime.Config{PiPath: pi, WorkDir: work, AgentDir: agent, SessionDir: nativeDir, SessionID: "bt-original", ProviderID: "fixture", ModelID: "m", ThinkingLevel: "off"})
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	ch := make(chan piruntime.EventRecord, 128)
	native.SubscribeEventsReliable(ch)
	if err = native.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for i, user := range []string{beforeUser, afterUser} {
		if _, err = native.Prompt(ctx, user); err != nil {
			t.Fatal(err)
		}
		if err = native.WaitSettled(ctx); err != nil {
			t.Fatal(err)
		}
		matched := false
		for !matched {
			select {
			case rec := <-ch:
				if rec.Type == "message_end" {
					if _, ok := native.ForkWitness(sessions, rec.Raw); ok {
						if err = e.emitForkableAssistantEnd(ctx, native, original.ID, run.ID, i+1, rec.Raw); err != nil {
							t.Fatal(err)
						}
						matched = true
					}
				}
			case <-ctx.Done():
				t.Fatal("no assistant witness", ctx.Err())
			}
		}
	}
	if err = native.Close(); err != nil {
		t.Fatal(err)
	}
	if err = db.FinalizeTaskWithReply(ctx, original.ID, run.ID, core.TaskCompleted, core.RunSettled, afterReply, "", nil, afterReply); err != nil {
		t.Fatal(err)
	}
	events, err := db.ListEvents(ctx, original.ID, 0, 30)
	if err != nil {
		t.Fatal(err)
	}
	var anchors []int64
	for _, ev := range events {
		if ev.Type == "assistant_message_end" {
			anchors = append(anchors, ev.ID)
		}
	}
	if len(anchors) != 2 {
		t.Fatalf("expected two assistant boundaries, got %d", len(anchors))
	}
	files, err := filepath.Glob(filepath.Join(nativeDir, "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatal("missing original session")
	}
	previous, err := os.ReadFile(files[0])
	if err != nil || !strings.Contains(string(previous), afterReply) {
		t.Fatal("source after-anchor reply missing", err)
	}
	result, err := e.ForkConversation(ctx, original.ID, anchors[0], "retry-key")
	if err != nil {
		t.Fatal(err)
	}
	same, err := e.ForkConversation(ctx, original.ID, anchors[0], "retry-key")
	if err != nil || *same != *result {
		t.Fatal("not idempotent", err)
	}
	if _, err = e.ForkConversation(ctx, original.ID, anchors[1], "retry-key"); !errors.Is(err, store.ErrForkConflict) {
		t.Fatal("changed idempotency anchor", err)
	}
	if inspected, err := os.ReadFile(files[0]); err != nil || string(inspected) != string(previous) {
		t.Fatal("source Pi history changed", err)
	}
	if err = e.DeleteHistory(ctx, p.ID, source.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.MigrateFork(); err != nil {
		t.Fatal(err)
	}
	e = NewEngine(db, options)
	branchEvents, err := db.ListConversationEvents(ctx, p.ID, result.ConversationID, 0, 30)
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(branchEvents)
	if !strings.Contains(string(wire), beforeReply) || strings.Contains(string(wire), afterReply) || strings.Contains(string(wire), run.ID) {
		t.Fatalf("unsafe visible projection: %s", wire)
	}
	replay, err := e.ForkConversation(ctx, original.ID, anchors[0], "retry-key")
	if err != nil || *replay != *result {
		t.Fatal("deleting source broke retry", err)
	}
	next, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: p.ID, ConversationID: result.ConversationID, Channel: core.ChannelProject, Mode: core.ModeDirect, AssignedEmployeeID: emp.ID, Title: "branch next request"})
	if err != nil {
		t.Fatal(err)
	}
	if terminal := awaitTask(t, db, next.ID); terminal.Status != core.TaskCompleted {
		t.Fatalf("branch run failed: %s", terminal.ResultSummary)
	}
	m.Lock()
	defer m.Unlock()
	if len(bodies) != 3 {
		t.Fatalf("unexpected model requests: %d", len(bodies))
	}
	first := bodies[2]
	if !strings.Contains(first, beforeUser) || !strings.Contains(first, beforeReply) || !strings.Contains(first, "branch next request") || strings.Contains(first, afterUser) || strings.Contains(first, afterReply) {
		t.Fatalf("branch request did not stop at exact anchor: %s", first)
	}
}
