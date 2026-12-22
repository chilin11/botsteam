package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/browserhost"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

// End-to-end local fixture: actual bundled Pi -> Go auth/broker -> Electron CDP
// -> AX UID/fill/click/JPEG -> Pi image content. No paid model or formal app data.
func TestBundledBrowserUsesRealChromiumAndDoesNotPersistPageData(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS desktop integration")
	}
	repo, _ := filepath.Abs("../..")
	pi := filepath.Join(repo, "resources/pi-engine/pi")
	electron := filepath.Join(repo, "node_modules/electron/dist/Electron.app/Contents/MacOS/Electron")
	for _, path := range []string{pi, electron} {
		if _, err := os.Stat(path); err != nil {
			t.Skip("bundled Pi/Electron unavailable; run npm ci")
		}
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	agent := filepath.Join(dir, "agent")
	os.MkdirAll(root, 0700)
	os.MkdirAll(agent, 0700)
	page := `<!doctype html><html><head><title>Real scoped fixture</title></head><body><label>Name <input aria-label="Name" id="name"></label><button onclick="document.getElementById('result').textContent='Submitted: '+document.getElementById('name').value;console.log('fixture clicked')">Apply</button><p id="result">Waiting</p></body></html>`
	if err := os.WriteFile(filepath.Join(root, "fixture.html"), []byte(page), 0600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	step := 0
	modelError := ""
	imageSeen := false
	latestTree, latestID := "", ""
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad request", 400)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, message := range body.Messages {
			if strings.Contains(string(message.Content), "image/jpeg") {
				imageSeen = true
			}
			if message.Role != "tool" {
				continue
			}
			var text string
			if json.Unmarshal(message.Content, &text) != nil {
				continue
			}
			var result struct {
				Tree       string `json:"tree"`
				SnapshotID string `json:"snapshot_id"`
			}
			if json.Unmarshal([]byte(text), &result) == nil && result.SnapshotID != "" {
				latestTree, latestID = result.Tree, result.SnapshotID
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			chunk := map[string]any{"id": "fixture", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}}
			if reason != nil {
				chunk["usage"] = map[string]int{"prompt_tokens": 100, "completion_tokens": 10, "total_tokens": 110}
			}
			raw, _ := json.Marshal(chunk)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		call := func(name string, args any) {
			raw, _ := json.Marshal(args)
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call-%d", step), "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		}
		uid := func(role, label string) string {
			m := regexp.MustCompile(`(?m)- (e[0-9]+) ` + role + ` "` + label + `"`).FindStringSubmatch(latestTree)
			if len(m) < 2 {
				modelError = "missing AX UID for " + role + " " + label
				return "e999999"
			}
			return m[1]
		}
		switch step {
		case 0:
			call("BrowserPreview", map[string]any{"path": "fixture.html"})
		case 1, 3, 5:
			call("Browser", map[string]any{"action": "snapshot"})
		case 2:
			call("Browser", map[string]any{"action": "fill", "uid": uid("textbox", "Name"), "snapshot_id": latestID, "text": "SCOPED_PRIVATE_FIELD"})
		case 4:
			call("Browser", map[string]any{"action": "click", "uid": uid("button", "Apply"), "snapshot_id": latestID})
		case 6:
			if !strings.Contains(latestTree, "Submitted: SCOPED_PRIVATE_FIELD") {
				modelError = "click/fill not reflected in the real AX tree"
			}
			call("Browser", map[string]any{"action": "screenshot", "fullPage": false})
		case 7:
			call("Browser", map[string]any{"action": "console", "limit": 20})
		case 8:
			call("Browser", map[string]any{"action": "evaluate", "expression": "document.getElementById('result').textContent"})
		default:
			emit(map[string]any{"role": "assistant", "content": "Real browser fixture done."}, nil)
			emit(map[string]any{}, "stop")
		}
		step++
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	models := map[string]any{"providers": map[string]any{"offline": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "offline-fixture", "models": []any{map[string]any{"id": "m", "input": []string{"text", "image"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
	raw, _ := json.Marshal(models)
	os.WriteFile(filepath.Join(agent, "models.json"), raw, 0600)
	os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600)
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	project, _ := db.GetProject(ctx, "proj_botsteam")
	project.RootPath = root
	if err := db.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	employee, _ := db.GetEmployee(ctx, "bot_frontend")
	employee.ProviderID, employee.ModelID, employee.ThinkingLevel, employee.AutoCompact = "offline", "m", "off", false
	if err := db.UpsertEmployee(ctx, employee); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, nil)
	broker.SetPolicy(permissions.Policy{ProjectID: project.ID, Root: root, Capabilities: []string{"browser_control", "browser_observe"}})
	host := browserhost.New(browserHostToken)
	bridgeURL := ""
	eng := engine.NewEngine(db, engine.Options{PiPath: pi, AgentDir: agent, PrepareRun: func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: p.ID, EmployeeID: emp.ID, Root: root})
		return engine.RunSetup{ExtensionPath: filepath.Join(repo, "resources/extensions/control-entry.ts"), Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
	}})
	defer eng.Close(context.Background())
	srv := api.NewServer(db, eng, nil, root)
	srv.ConfigureServices(api.Services{Permissions: broker, Browser: host})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL
	log, err := os.Create(filepath.Join(dir, "electron.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command(electron, filepath.Join(repo, "scripts/browser-integration-host.cjs"))
	cmd.Env = append(os.Environ(), "BOTSTEAM_TEST_BROWSER_HOME="+filepath.Join(dir, "desktop"), "BOTSTEAM_TEST_BROWSER_URL="+bridgeURL, "BOTSTEAM_TEST_BROWSER_TOKEN="+browserHostToken, "ELECTRON_DISABLE_SECURITY_WARNINGS=1")
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() {
		cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
			<-done
		}
	}()
	for !host.Available() && ctx.Err() == nil {
		select {
		case err := <-done:
			done <- err
			t.Fatalf("Electron exited before its private poll: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !host.Available() {
		t.Fatal("Chromium host did not connect")
	}
	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, AssignedEmployeeID: employee.ID, Channel: core.ChannelDirect, Mode: core.ModeDirect, Title: "Exercise the local real browser fixture"})
	if err != nil {
		t.Fatal(err)
	}
	for ctx.Err() == nil {
		latest, _ := db.GetTask(ctx, task.ID)
		if latest != nil && store.Terminal(latest.Status) {
			task = latest
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if task.Status != core.TaskCompleted || task.ResultSummary != "Real browser fixture done." {
		t.Fatalf("real Browser task: %s %s", task.Status, task.ResultSummary)
	}
	mu.Lock()
	calls, issue, sawImage := step, modelError, imageSeen
	mu.Unlock()
	if issue != "" || calls != 10 || !sawImage {
		t.Fatalf("real Browser evidence: calls=%d image=%t issue=%s", calls, sawImage, issue)
	}
	events, err := db.ListEvents(ctx, task.ID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	eventsJSON, _ := json.Marshal(events)
	for _, private := range []string{"SCOPED_PRIVATE_FIELD", "image_base64", "document.getElementById", browserHostToken} {
		if strings.Contains(string(eventsJSON), private) {
			t.Fatalf("private Browser data persisted: %s", private)
		}
	}
}
