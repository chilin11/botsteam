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
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestDirectorylessSessionGenerationAndCleanupFence(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := s.ResolveDirectorylessProject(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", SessionDir: t.TempDir()})
	defer e.Close(ctx)
	emp, _ := s.GetEmployee(ctx, p.DefaultEmployeeID)
	target := &core.Project{ID: "real_target", RootPath: t.TempDir(), Mode: core.ModeDirect}
	if err = s.UpsertProject(ctx, target); err != nil {
		t.Fatal(err)
	}
	first := &core.Task{ID: "first", ProjectID: p.ID, AssignedEmployeeID: emp.ID, Title: "First request", Mode: core.ModeDirect, Channel: core.ChannelDirect}
	if err = s.CreateTask(ctx, first); err != nil {
		t.Fatal(err)
	}
	prompt, _, _, err := e.assemble(ctx, first, p, emp, "/nonexistent/random-private-cwd")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt.full, "No workspace directory is selected") || strings.Contains(prompt.full, "/nonexistent/random-private-cwd") || !strings.Contains(prompt.context, `"workspace":""`) {
		t.Fatalf("untruthful directoryless context: %s", prompt.context)
	}
	bound, _, _, err := e.assemble(ctx, first, target, emp, target.RootPath)
	if err != nil || bound.system != prompt.system {
		t.Fatal("directoryless execution changed the fixed system prompt")
	}
	plan := e.planSession(ctx, first, emp)
	if !safeSessionName(plan.id) || !strings.HasPrefix(filepath.Base(plan.dir), "d-") {
		t.Fatalf("unsafe session: %+v", plan)
	}
	if err = os.MkdirAll(plan.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(plan.dir, "private_"+plan.id+".jsonl"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	plan.writeMarker(sessionMarker{TaskID: first.ID})
	if err = s.UpdateTaskStatus(ctx, first.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	second := *first
	second.ID = "second"
	continued := e.planSession(ctx, &second, emp)
	if continued.dir != plan.dir || continued.kind != sessionNewTurn {
		t.Fatalf("directoryless session drift: %+v", continued)
	}
	// A terminal row can precede Engine.run's final job removal/temp cleanup.
	e.mu.Lock()
	e.jobs[first.ID] = &job{projectID: p.ID}
	e.mu.Unlock()
	if _, err = e.AttachDirectorylessChat(ctx, emp.ID, target.ID); !errors.Is(err, store.ErrDirectActive) {
		t.Fatalf("cleanup race accepted: %v", err)
	}
	pAfter, _ := s.GetProject(ctx, p.ID)
	if pAfter.SettingsJSON != p.SettingsJSON {
		t.Fatal("rejected attachment reset session")
	}
	e.mu.Lock()
	delete(e.jobs, first.ID)
	e.mu.Unlock()
	if _, err = e.AttachDirectorylessChat(ctx, emp.ID, target.ID); err != nil {
		t.Fatal(err)
	}
	fresh := e.planSession(ctx, &second, emp)
	if fresh.dir == plan.dir || fresh.kind != sessionFresh {
		t.Fatal("moved conversation resurrected from old session")
	}
	// The reset is durable across engine recreation and model switches.
	e2 := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", SessionDir: e.opts.SessionDir})
	defer e2.Close(ctx)
	if next := e2.planSession(ctx, &second, emp); next.dir != fresh.dir || next.kind != sessionFresh {
		t.Fatal("reset did not survive restart")
	}
	otherModel := *emp
	otherModel.ModelID = "different"
	// History is Bot-scoped: a model switch keeps the reset generation's location
	// and still never resurrects the pre-attachment history.
	if next := e2.planSession(ctx, &second, &otherModel); next.dir == plan.dir || next.dir != fresh.dir {
		t.Fatal("model switch must keep the Bot's generation-fenced direct session")
	}
}

// Real bundled Pi, only a loopback HTTP fixture: no external/paid model calls.
func TestDirectorylessBundledExecutionStableSessionAndPrivateCWD(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled platform Pi unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	dir := t.TempDir()
	agent := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agent, 0700); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var messages, affinities, roots []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runtime/model-observation" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"ok":true}`)
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "unexpected fixture route", http.StatusNotFound)
			return
		}
		var body struct {
			Messages json.RawMessage `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad fixture request", 400)
			return
		}
		mu.Lock()
		messages = append(messages, string(body.Messages))
		affinities = append(affinities, r.Header.Get("X-Session-Affinity"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, choice := range []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": "Local fixture answer"}, "finish_reason": nil}, map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}} {
			raw, _ := json.Marshal(map[string]any{"id": "local", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{choice}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "test", "models": []any{map[string]any{"id": "m", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
	raw, _ := json.Marshal(models)
	if err := os.WriteFile(filepath.Join(agent, "models.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	emp, _ := s.GetEmployee(ctx, "bot_frontend")
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = "offline", "m", "off", false
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	p, err := s.ResolveDirectorylessProject(ctx, emp.ID)
	if err != nil {
		t.Fatal(err)
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	setupStarted := make(chan struct{}, 1)
	e := NewEngine(s, Options{PiPath: pi, AgentDir: agent, SessionDir: filepath.Join(dir, "sessions"), PrepareRun: func(runCtx context.Context, task *core.Task, runtimeProject *core.Project, _ *core.Employee, _ string) (RunSetup, error) {
		entries, err := os.ReadDir(runtimeProject.RootPath)
		if err != nil || len(entries) != 0 || runtimeProject.RootPath == "" || !filepath.IsAbs(runtimeProject.RootPath) {
			return RunSetup{}, fmt.Errorf("not a private empty CWD: %q: %v", runtimeProject.RootPath, err)
		}
		st, err := os.Stat(runtimeProject.RootPath)
		if err != nil || st.Mode().Perm() != 0700 {
			return RunSetup{}, errors.New("CWD is not private")
		}
		mu.Lock()
		roots = append(roots, runtimeProject.RootPath)
		mu.Unlock()
		if strings.Contains(task.Title, "startup failure") {
			return RunSetup{}, errors.New("injected startup failure")
		}
		if strings.Contains(task.Title, "cancel during setup") {
			setupStarted <- struct{}{}
			<-runCtx.Done()
			return RunSetup{}, runCtx.Err()
		}
		return RunSetup{ExtensionPath: extension, Env: map[string]string{"PI_OFFLINE": "1", "PI_TELEMETRY": "0", "BOTSTEAM_BRIDGE_URL": upstream.URL + "/runtime", "BOTSTEAM_RUN_TOKEN": "local-fixture-only"}}, nil
	}})
	defer e.Close(context.Background())
	run := func(title string, want core.TaskStatus) *core.Task {
		t.Helper()
		task, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: p.ID, AssignedEmployeeID: emp.ID, Channel: core.ChannelDirect, Mode: core.ModeDirect, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		for ctx.Err() == nil {
			e.mu.Lock()
			_, busy := e.jobs[task.ID]
			e.mu.Unlock()
			if !busy {
				final, err := s.GetTask(ctx, task.ID)
				if err != nil || final.Status != want {
					t.Fatalf("execution: %+v %v", final, err)
				}
				return final
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("directoryless run timed out")
		return nil
	}
	first := run("First private question", core.TaskCompleted)
	run("Second private question", core.TaskCompleted)
	target := &core.Project{ID: "target", RootPath: t.TempDir(), Mode: core.ModeDirect}
	if err = s.UpsertProject(ctx, target); err != nil {
		t.Fatal(err)
	}
	if _, err = e.AttachDirectorylessChat(ctx, emp.ID, target.ID); err != nil {
		t.Fatal(err)
	}
	run("New chat after selecting a directory", core.TaskCompleted)
	run("Injected startup failure", core.TaskFailed)
	cancelled, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: p.ID, AssignedEmployeeID: emp.ID, Channel: core.ChannelDirect, Title: "cancel during setup"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-setupStarted:
	case <-ctx.Done():
		t.Fatal("cancellation setup timed out")
	}
	if _, err = e.AttachDirectorylessChat(ctx, emp.ID, target.ID); !errors.Is(err, store.ErrDirectActive) {
		t.Fatalf("active setup attached: %v", err)
	}
	if cancelled, err = e.InterruptTask(ctx, cancelled.ID, InterruptRequest{}); err != nil || cancelled.Status != core.TaskCancelled {
		t.Fatalf("cancellation failed: %+v %v", cancelled, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(messages) != 3 || len(roots) != 5 {
		t.Fatalf("fixture calls=%d roots=%d", len(messages), len(roots))
	}
	if affinities[0] == "" || affinities[0] != affinities[1] || affinities[0] == affinities[2] {
		t.Fatalf("session drift/reset: %v", affinities)
	}
	if !strings.Contains(messages[1], "First private question") || !strings.Contains(messages[1], "Local fixture answer") || !strings.Contains(messages[1], "New user request in this same conversation") || strings.Count(messages[1], "No workspace directory is selected") != 1 {
		t.Fatalf("successive turns did not continue stable context: %s", messages[1])
	}
	if !strings.HasPrefix(messages[1], messages[0][:len(messages[0])-1]) {
		t.Fatal("temporary CWD/session reload changed the earlier message prefix")
	}
	if strings.Contains(messages[2], first.ID) || strings.Contains(messages[2], "First private question") {
		t.Fatal("moved conversation resurrected")
	}
	for _, root := range roots {
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatalf("private CWD leaked after success/failure: %s %v", root, err)
		}
		for _, message := range messages {
			if strings.Contains(message, root) {
				t.Fatal("temporary CWD contaminated stable model context")
			}
		}
	}
	stored, _ := s.GetProject(ctx, p.ID)
	if !core.IsDirectorylessProject(stored) {
		t.Fatal("execution changed the stored project root")
	}
}
