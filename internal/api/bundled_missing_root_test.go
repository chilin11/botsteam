package api_test

import (
	"bufio"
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

// Real bundled Pi + engine: a project folder deleted between turns must not fail
// the chat. The turn completes, the model is told the folder is missing, every
// workspace tool is refused with that reason, history stays one session bound
// to the original folder, and the next turn after restoring it continues it.
func TestBundledMissingProjectFolderKeepsChatting(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control.ts")
	dir := t.TempDir()
	root, agent, sessions := filepath.Join(dir, "workspace"), filepath.Join(dir, "agent"), filepath.Join(dir, "sessions")
	for _, path := range []string{root, agent} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	root, _ = filepath.EvalSymlinks(root)
	var mu sync.Mutex
	var bodies []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages json.RawMessage `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		bodies = append(bodies, string(body.Messages))
		n := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": "x", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		switch n {
		case 2: // folder deleted: try to read a file
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "read-1", "type": "function", "function": map[string]any{"name": "read", "arguments": `{"path":"README.md"}`}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		default:
			emit(map[string]any{"role": "assistant", "content": fmt.Sprintf("reply-%d", n)}, nil)
			emit(map[string]any{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "fixture", "models": []any{map[string]any{"id": "m", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 1024}}}}}
	raw, _ := json.Marshal(models)
	_ = os.WriteFile(filepath.Join(agent, "models.json"), raw, 0o600)
	_ = os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0o600)
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p, err := db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = root
	if err := db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	emp, err := db.GetEmployee(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = "offline", "m", "off", false
	if err := db.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, nil)
	bridgeURL := ""
	var missingSeen []string
	eng := engine.NewEngine(db, engine.Options{PiPath: pi, AgentDir: agent, MaxConcurrentRuns: 1, SessionDir: sessions, PrepareRun: func(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		missing := engine.MissingWorkspace(ctx) // mirrors main.go
		mu.Lock()
		missingSeen = append(missingSeen, missing)
		mu.Unlock()
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID, Root: project.RootPath, WorkspaceMissing: missing})
		return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
	}})
	defer eng.Close(context.Background())
	srv := api.NewServer(db, eng, nil, root)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL

	turn := func(title string) *core.Task {
		t.Helper()
		task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Channel: core.ChannelDirect, Mode: core.ModeDirect, AssignedEmployeeID: emp.ID, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		for ctx.Err() == nil {
			latest, err := db.GetTask(ctx, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if store.Terminal(latest.Status) {
				return latest
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s timed out", title)
		return nil
	}
	sessionFiles := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		_ = filepath.WalkDir(sessions, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(path, ".jsonl") {
				f, _ := os.Open(path)
				defer f.Close()
				line, _ := bufio.NewReader(f).ReadString('\n')
				var header struct{ Cwd string }
				_ = json.Unmarshal([]byte(line), &header)
				out[path] = header.Cwd
			}
			return nil
		})
		return out
	}

	if got := turn("first turn"); got.Status != core.TaskCompleted {
		t.Fatalf("first turn: %s %s", got.Status, got.ResultSummary)
	}
	before := sessionFiles()
	if len(before) != 1 {
		t.Fatalf("expected one chat session, got %v", before)
	}

	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if got := turn("second turn"); got.Status != core.TaskCompleted {
		t.Fatalf("missing folder must not fail the chat: %s %s", got.Status, got.ResultSummary)
	}
	mu.Lock()
	second, toolResult := bodies[1], bodies[2]
	mu.Unlock()
	if !strings.Contains(second, "no longer exists") || !strings.Contains(second, "reply-1") {
		t.Fatalf("second turn must continue history and carry the missing-folder note: %s", second)
	}
	if !strings.Contains(toolResult, "Project directory no longer exists") {
		t.Fatalf("workspace tool must be refused with the reason: %s", toolResult)
	}
	// Rebinding runs after Pi closes, which can trail terminal persistence under load.
	after := sessionFiles()
	for deadline := time.Now().Add(5 * time.Second); (len(after) != 1 || after[firstKey(before)] != root) && time.Now().Before(deadline); after = sessionFiles() {
		time.Sleep(20 * time.Millisecond)
	}
	if len(after) != 1 || after[firstKey(before)] != root {
		t.Fatalf("session must stay single and bound to the project folder: before=%v after=%v", before, after)
	}

	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := turn("third turn"); got.Status != core.TaskCompleted {
		t.Fatalf("restored folder turn: %s %s", got.Status, got.ResultSummary)
	}
	mu.Lock()
	third := bodies[len(bodies)-1]
	seen := append([]string(nil), missingSeen...)
	mu.Unlock()
	if !strings.Contains(third, "reply-1") || !strings.Contains(third, "reply-3") || !strings.Contains(third, "available again") {
		t.Fatalf("restored turn must continue the same history and announce the folder: %s", third)
	}
	if final := sessionFiles(); len(final) != 1 || final[firstKey(before)] != root {
		t.Fatalf("restored turn must reuse the original session: %v", final)
	}
	if len(seen) != 3 || seen[0] != "" || seen[1] != root || seen[2] != "" {
		t.Fatalf("host must see the missing folder only on the second run: %q", seen)
	}
}

func firstKey(m map[string]string) string {
	for k := range m {
		return k
	}
	return ""
}
