package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/search"
	"botsteam/internal/store"
)

func setupEfficiencyServer(t *testing.T, readOnly, reviewOnly, autoApprove bool) (*Server, string, string, string) {
	t.Helper()
	dataDir := t.TempDir()
	db, err := store.Open(filepath.Join(dataDir, "botsteam.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/eff\n\ngo 1.24\n",
		"pkg/a.go": `package pkg

func Alpha(x int) int {
	return Beta(x)
}

func Beta(x int) int {
	return x + 1
}
`,
		"pkg/a_test.go": `package pkg

import "testing"

func TestAlpha(t *testing.T) {
	if Alpha(1) != 2 {
		t.Fatal("bad")
	}
}
`,
		"pkg/del.txt": "to be deleted\n",
		"pkg/mov.txt": "move me\n",
		".env":        "TOP_SECRET=do-not-expose\n",
	}
	for rel, body := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	proj := &core.Project{ID: "proj_eff", Name: "eff", RootPath: realRoot}
	if err := db.UpsertProject(context.Background(), proj); err != nil {
		t.Fatal(err)
	}
	b := permissions.New(2*time.Second, nil)
	srv := NewServer(db, nil, nil, realRoot)
	srv.services.DataDir = dataDir
	srv.services.Permissions = b
	t.Cleanup(func() { srv.Close() })

	run := permissions.Run{
		RunID:       "run_eff",
		TaskID:      "task_eff",
		ProjectID:   proj.ID,
		EmployeeID:  "bot_backend_senior",
		Root:        realRoot,
		ReadOnly:    readOnly,
		ReviewOnly:  reviewOnly,
		AutoApprove: autoApprove,
		Context:     context.Background(),
	}
	tok, unregister := b.Register(context.Background(), run)
	t.Cleanup(unregister)
	return srv, tok, realRoot, proj.ID
}

func callRuntimeEndpoint(t *testing.T, srv *Server, tok, endpoint string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+endpoint, bytes.NewReader(raw))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	return w
}

func TestBundledPiOffersReadToolsAfterSearch(t *testing.T) {
	runBundledEfficiency(t, "search")
}

func TestBundledPiPostWriteImpactAndStalePatch(t *testing.T) {
	runBundledEfficiency(t, "write")
}

func TestBundledPiCachePrefixAcrossOverlapAndResume(t *testing.T) {
	for _, protocol := range []string{"openai-completions", "openai-responses"} {
		t.Run(protocol, func(t *testing.T) { runBundledEfficiency(t, protocol) })
	}
}

// Neither operation can finish alone: the batch is served after the test starts,
// and the test exits only once the real read handler has returned.
func pairedCheckBridge(t *testing.T, srv *Server, root string, pairing *atomic.Bool) http.Handler {
	t.Helper()
	const barrier = `package pkg
import ("testing"; "time"; "os")
func TestPair(t *testing.T) {
  if err:=os.WriteFile("../check-started",nil,0600); err!=nil {t.Fatal(err)}
  for deadline:=time.Now().Add(5*time.Second); time.Now().Before(deadline); {
    if _,err:=os.Stat("../read-returned"); err==nil {return}
    time.Sleep(10*time.Millisecond)
  }
  t.Fatal("no concurrent read")
}`
	if err := os.WriteFile(filepath.Join(root, "pkg", "pair_test.go"), []byte(barrier), 0600); err != nil {
		t.Fatal(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/runtime/tool" || !pairing.CompareAndSwap(true, false) {
			srv.ServeHTTP(w, r)
			return
		}
		for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); {
			if _, err := os.Stat(filepath.Join(root, "check-started")); err == nil {
				srv.ServeHTTP(w, r)
				if err := os.WriteFile(filepath.Join(root, "read-returned"), nil, 0600); err != nil {
					t.Error(err)
				}
				return
			}
			if r.Context().Err() != nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		http.Error(w, "no concurrent test", 500)
	})
}

func runBundledEfficiency(t *testing.T, mode string) {
	t.Helper()
	writing, cache := mode == "write", strings.HasPrefix(mode, "openai-")
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	srv, tok, root, _ := setupEfficiencyServer(t, false, false, true)
	managed := (cache || writing) && engine.LocalBashCommandJobsAvailable()
	if managed {
		srv.engine = engine.NewEngine(srv.store, engine.Options{})
		t.Cleanup(func() { _ = srv.engine.Close(context.Background()) })
		task := &core.Task{ID: "task_eff", ProjectID: "proj_eff", AssignedEmployeeID: "bot_backend_senior", Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "cache fixture"}
		if err := srv.store.CreateTask(t.Context(), task); err != nil {
			t.Fatal(err)
		}
		if err := srv.store.CreateRun(t.Context(), &core.Run{ID: "run_eff", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunRunning}); err != nil {
			t.Fatal(err)
		}
	}
	var pairing atomic.Bool
	var handler http.Handler = srv
	if writing && managed {
		handler = pairedCheckBridge(t, srv, root, &pairing)
	}
	bridge := httptest.NewServer(handler)
	defer bridge.Close()
	callers := 4
	if mode == "search" {
		callers = 12
	}
	for i := range callers {
		file := filepath.Join(root, "pkg", fmt.Sprintf("call%d.go", i))
		if err := os.WriteFile(file, []byte(fmt.Sprintf("package pkg\nfunc call%d() int { return Alpha(%d) }\n", i, i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if cache {
		var source strings.Builder
		source.WriteString("package pkg\nvar results = []int{\n")
		for i := range 24 {
			fmt.Fprintf(&source, "\tAlpha(%d), // case %02d\n", i, i)
		}
		source.WriteString("}\n")
		if err := os.WriteFile(filepath.Join(root, "pkg", "cases.go"), []byte(source.String()), 0600); err != nil {
			t.Fatal(err)
		}
		native := "head\n" + strings.Repeat("native-shared-text\r\n", 100) + "old-center\n" + strings.Repeat("native-shared-text\r\n", 100) + "native-tail\nnext"
		if err := os.WriteFile(filepath.Join(root, "native.txt"), []byte(native), 0600); err != nil {
			t.Fatal(err)
		}
		text := "start\n" + strings.Repeat("reusable-source-line\r\n", 200) + "new-tail"
		if err := os.WriteFile(filepath.Join(root, "window.txt"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	type request struct {
		CacheKey     string `json:"prompt_cache_key"`
		Affinity     string `json:"-"`
		Tools        json.RawMessage
		Messages     json.RawMessage
		Input        json.RawMessage
		Instructions json.RawMessage
	}
	var mu sync.Mutex
	var requests []request
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body request
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "invalid request", 400)
			return
		}
		if mode == "openai-responses" {
			body.Messages = body.Input
		}
		body.Affinity = r.Header.Get("X-Session-Affinity")
		mu.Lock()
		requests = append(requests, body)
		n := len(requests)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, finish any) {
			chunk, _ := json.Marshal(map[string]any{"id": "fixture", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		tool := func(i int, name, args string) any {
			return map[string]any{"index": i, "id": fmt.Sprintf("call%d-%d", n, i), "type": "function", "function": map[string]string{"name": name, "arguments": args}}
		}
		var calls []any
		switch n {
		case 1:
			args := `{"pattern":"Alpha","path":"pkg","context":2}`
			if mode == "search" {
				args = `{"pattern":"return Alpha","path":"pkg"}`
			}
			calls = []any{tool(0, "grep", args)}
		case 2:
			calls = []any{tool(0, "read_batch", `{"files":[{"path":"pkg/a.go"},{"path":"pkg/a_test.go"}]}`), tool(1, "code_context", `{"query":"Alpha","path":"pkg"}`)}
			if cache {
				calls = []any{tool(0, "read_batch", `{"files":[{"path":"window.txt","ranges":[[1,201]]}]}`)}
			}
			if writing {
				calls[1] = tool(1, "tool_search", `{"query":"apply_patch","limit":1}`)
			}
		case 3, 5:
			if cache && n == 5 {
				path := filepath.Join(root, "native.txt")
				before, err := os.ReadFile(path)
				if err != nil || os.WriteFile(path, bytes.Replace(before, []byte("old-center"), []byte("changed-center"), 1), 0600) != nil {
					t.Error("failed to update native.txt")
				}
				calls = []any{tool(0, "read", `{"path":"native.txt","offset":2,"limit":202}`)}
			}
			if cache && n == 3 {
				calls = []any{tool(0, "read_batch", `{"files":[{"path":"window.txt","ranges":[[2,202]]}]}`)}
			}
			if writing {
				var messages []struct {
					Role    string
					Content json.RawMessage
				}
				if err := json.Unmarshal(body.Messages, &messages); err != nil {
					t.Error(err)
					break
				}
				var versions []map[string]string
				for _, msg := range messages {
					var batch struct {
						Items []struct{ Path, Version string }
					}
					var text string
					if msg.Role == "tool" && json.Unmarshal(msg.Content, &text) == nil && json.Unmarshal([]byte(text), &batch) == nil {
						for _, item := range batch.Items {
							versions = append(versions, map[string]string{"path": item.Path, "version": item.Version})
						}
					}
				}
				if len(versions) != 2 {
					t.Error("expected two delivered versions")
					break
				}
				patch := "*** Begin Patch\n*** Update File: pkg/a.go\n@@\n-\treturn x + 1\n+\treturn x + 2\n*** Update File: pkg/a_test.go\n@@\n-\tif Alpha(1) != 2 {\n+\tif Alpha(1) != 3 {\n*** End Patch"
				args, _ := json.Marshal(map[string]any{"patch": patch, "expected_versions": versions})
				calls = []any{tool(0, "apply_patch", string(args))}
			}
		case 7:
			if writing && managed {
				if !bytes.Contains(body.Messages, []byte("same_turn")) {
					t.Error("missing same-turn check advice")
					break
				}
				pairing.Store(true)
				calls = []any{tool(0, "bash", `{"command":"go test -count=1 ./pkg"}`), tool(1, "read_batch", `{"files":[{"path":"pkg/mov.txt"}]}`)}
			}
		case 6:
			if cache && managed {
				calls = []any{tool(0, "bash", `{"command":"grep -nH Alpha pkg/cases.go"}`)}
			}
			if writing {
				var messages []struct{ Content json.RawMessage }
				var text string
				var receipt struct {
					Paths   []string        `json:"recheck_paths"`
					Request json.RawMessage `json:"suggested_read_batch"`
				}
				if json.Unmarshal(body.Messages, &messages) != nil || len(messages) == 0 || json.Unmarshal(messages[len(messages)-1].Content, &text) != nil || json.Unmarshal([]byte(text), &receipt) != nil || strings.Join(receipt.Paths, ",") != "pkg/a.go,pkg/a_test.go" || !bytes.Contains(receipt.Request, []byte(`"force":true`)) || strings.Contains(text, "return x") || strings.Contains(text, `"version"`) {
					t.Errorf("expected two stale paths and a bounded recheck without source or versions: %.600s", text)
					break
				}
				calls = []any{tool(0, "read_batch", string(receipt.Request))}
			}
		case 4:
			if cache {
				calls = []any{tool(0, "read", `{"path":"native.txt","offset":1,"limit":202}`)}
			}
			if writing {
				calls = []any{tool(0, "edit", `{"path":"pkg/call1.go","edits":[{"oldText":"return Alpha(1)","newText":"return Alpha(11)"}]}`)}
			}
		}
		if mode == "openai-responses" {
			emitCacheResponse(w, n, calls)
			return
		}
		if len(calls) > 0 {
			emit(map[string]any{"role": "assistant", "tool_calls": calls}, nil)
			emit(map[string]any{}, "tool_calls")
		} else {
			emit(map[string]any{"role": "assistant", "content": "Done."}, nil)
			emit(map[string]any{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()
	agent := t.TempDir()
	models := fmt.Sprintf(`{"providers":{"fixture":{"api":"openai-completions","baseUrl":%q,"apiKey":"offline","models":[{"id":"m","contextWindow":32768,"maxTokens":1024}]}}}`, model.URL+"/v1")
	if cache {
		models = strings.Replace(models, "openai-completions", mode, 1)
		models = strings.Replace(models, `"id":"m"`, `"id":"m","compat":{"promptCacheKeyMode":"enabled"}`, 1)
	}
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := piruntime.Config{PiPath: pi, AgentDir: agent, ExtensionPath: extension, WorkDir: root, ProviderID: "fixture", ModelID: "m", ThinkingLevel: "off", SystemPrompt: "fixture", Env: map[string]string{
		"BOTSTEAM_BRIDGE_URL": bridge.URL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": tok, "BOTSTEAM_DEFER_TOOLS": "1", "BOTSTEAM_TOOL_CAPABILITIES": `["files"]`, "PI_OFFLINE": "1",
	}}
	if cache {
		cfg.SessionDir, cfg.SessionID = filepath.Join(t.TempDir(), "sessions"), "cache-read-session"
		cfg.Env["BOTSTEAM_CACHE_KEY"] = "fixture-cache-key"
		cfg.Codemode = true
		cfg.Env["BOTSTEAM_SESSION_AFFINITY"] = "fixture-affinity"
	}
	if managed {
		cfg.Env["BOTSTEAM_MANAGED_BASH"] = "1"
		cfg.Env["BOTSTEAM_TOOL_CAPABILITIES"] = `["files","shell"]`
	}
	client, err := piruntime.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	events := make(chan piruntime.EventRecord, 128)
	client.SubscribeEvents(events)
	defer client.UnsubscribeEvents(events)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Prompt(ctx, "inspect Alpha"); err != nil {
		t.Fatal(err)
	}
	if err = client.WaitSettled(ctx); err != nil {
		t.Fatal(err)
	}
	if cache {
		if err = client.Close(); err != nil {
			t.Fatal(err)
		}
		resumed, err := piruntime.NewClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer resumed.Close()
		if err := resumed.Start(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := resumed.Prompt(ctx, "continue"); err != nil {
			t.Fatal(err)
		}
		if err := resumed.WaitSettled(ctx); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		want := 7
		if managed {
			want++
		}
		if len(requests) != want {
			t.Fatalf("expected %d calls including one resumed request, got %d", want, len(requests))
		}
		var rawSearch, rawBash string
		var rawReads []string
		for len(events) > 0 {
			e := <-events
			if e.Type != "tool_execution_end" {
				continue
			}
			var event struct {
				ToolName string
				Result   struct{ Content []struct{ Text string } }
			}
			if err := json.Unmarshal(e.Raw, &event); err != nil {
				t.Fatal(err)
			}
			if len(event.Result.Content) == 1 {
				switch event.ToolName {
				case "read":
					rawReads = append(rawReads, event.Result.Content[0].Text)
				case "grep":
					rawSearch = event.Result.Content[0].Text
				case "bash":
					rawBash = event.Result.Content[0].Text
				}
			}
		}
		if len(rawReads) != 2 || strings.Count(rawReads[0], "native-shared-text") != 200 || strings.Count(rawReads[1], "native-shared-text") != 200 || !strings.Contains(rawReads[1], "changed-center") {
			t.Fatal("expected both original tool events, including the disk change")
		}
		var prefix []json.RawMessage
		for _, name := range []string{"read_batch", "code_context", "codemode"} {
			if !bytes.Contains(requests[0].Tools, []byte(`"name":"`+name+`"`)) {
				t.Fatalf("missing initial declaration: %s", name)
			}
		}
		for i, req := range requests {
			if !bytes.Equal(req.Instructions, requests[0].Instructions) {
				t.Fatalf("request %d rewrote instructions", i+1)
			}
			if req.CacheKey != "fixture-cache-key" || req.Affinity != "fixture-affinity" || !bytes.Equal(req.Tools, requests[0].Tools) {
				t.Fatalf("request %d: key=%q affinity=%q schema bytes=%d vs %d", i+1, req.CacheKey, req.Affinity, len(req.Tools), len(requests[0].Tools))
			}
			var messages []json.RawMessage
			if json.Unmarshal(req.Messages, &messages) != nil || len(messages) <= len(prefix) {
				t.Fatalf("request %d missing new messages", i+1)
			}
			if i == 1 {
				checkGrepProjection(t, rawSearch, messages[len(messages)-1])
			}
			if i == 5 {
				var result struct{ Content, Output string }
				if err := json.Unmarshal(messages[len(messages)-1], &result); err != nil {
					t.Fatal(err)
				}
				text := result.Content + result.Output
				want := "[Lines 2-101 identical to the previous read of this file.]\nchanged-center\n[Lines 103-201 identical to the previous read of this file.]\nnative-shared-text\r\nnative-tail\n\n[1 more lines in file. Use offset=204 to continue.]"
				if text != want || bytes.Count(req.Messages, []byte("native-shared-text")) != 201 {
					t.Fatalf("native window changed: %.300q", text)
				}
				t.Logf("native read: %d -> %d bytes; changed line, boundary and continuation retained", len(rawReads[1]), len(text))
			}
			if managed && i == 6 {
				checkBashProjection(t, rawBash, messages[len(messages)-1])
			}
			for j, old := range prefix {
				if !bytes.Equal(old, messages[j]) {
					t.Fatalf("request %d rewrote message %d", i+1, j)
				}
			}
			if i >= 3 && (bytes.Count(req.Messages, []byte("reusable-source-line")) != 200 || !bytes.Contains(req.Messages, []byte("identical_to_earlier_range")) || !bytes.Contains(req.Messages, []byte("new-tail"))) {
				t.Fatalf("request %d duplicate or lost window", i+1)
			}
			t.Logf("request %d: tools=%d bytes, preserved messages=%d, last message=%d bytes", i+1, len(req.Tools), len(prefix), len(messages[len(messages)-1]))
			prefix = messages
		}
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if writing {
		want := 7
		if managed {
			want++
		}
		if len(requests) != want {
			t.Fatalf("provider requests = %d", len(requests))
		}
		if managed {
			var messages []struct {
				Role    string
				Content json.RawMessage
			}
			if json.Unmarshal(requests[7].Messages, &messages) != nil || len(messages) < 2 {
				t.Fatal("missing paired receipts")
			}
			results := messages[len(messages)-2:]
			var job engine.CommandJobResult
			var text string
			if results[0].Role != "tool" || json.Unmarshal(results[0].Content, &text) != nil || json.Unmarshal([]byte(text), &job) != nil ||
				job.State != "exited" || job.ExitCode == nil || *job.ExitCode != 0 || job.Background || !strings.Contains(job.Output, "passed=1 skipped=0 failed=0") ||
				results[1].Role != "tool" || !bytes.Contains(results[1].Content, []byte("move me")) {
				t.Fatalf("expected paired receipts: %.400s, %.400s", results[0].Content, results[1].Content)
			}
			t.Log("a foreground go test was running during the independent batch read; both receipts arrived in one request")
		}
		var impactIDs []string
		var delivered, rejected, suggested, matched int
		for len(events) > 0 {
			e := <-events
			if e.Type != "tool_execution_end" {
				continue
			}
			var event struct {
				ToolName, ToolCallID string
				IsError              bool
				Result               struct {
					Details           struct{ ImpactSuggested, RecheckSuggested, RecheckMatched bool }
					StructuredContent struct{ Status, Error string }
				}
			}
			if err := json.Unmarshal(e.Raw, &event); err != nil {
				t.Fatal(err)
			}
			if event.ToolName == "test_impact" && !event.IsError {
				impactIDs = append(impactIDs, event.ToolCallID)
			}
			if event.Result.Details.ImpactSuggested && !event.IsError {
				delivered++
			}
			if event.ToolName == "apply_patch" && event.IsError && event.Result.StructuredContent.Status == "rejected" && event.Result.StructuredContent.Error == "version_mismatch" {
				rejected++
				if event.Result.Details.RecheckSuggested {
					suggested++
				}
			}
			if event.ToolName == "read_batch" && !event.IsError && event.Result.Details.RecheckMatched {
				matched++
			}
		}
		if suggested != 1 || matched != 1 {
			t.Fatalf("recheck suggestions=%d, matched=%d", suggested, matched)
		}
		if delivered != 2 || rejected != 1 {
			t.Fatalf("delivered=%d, rejected=%d", delivered, rejected)
		}
		for _, i := range []int{3, 4} {
			var messages []struct{ Content json.RawMessage }
			if err := json.Unmarshal(requests[i].Messages, &messages); err != nil || len(messages) == 0 {
				t.Fatalf("request %d messages: %v", i+1, err)
			}
			text := string(messages[len(messages)-1].Content)
			if strings.Contains(text, "same_turn") != (managed && i == 3) {
				t.Fatalf("unexpected pairing advice in request %d", i+1)
			}
			if !strings.Contains(text, "suggested_not_run") || !strings.Contains(text, "./pkg") || strings.Contains(text, "TOP_SECRET") {
				t.Fatalf("request %d missing targeted suggestions: %.400s", i+1, text)
			}
		}
		if len(impactIDs) != 2 || !strings.HasPrefix(impactIDs[0], "call3-0/") || !strings.HasPrefix(impactIDs[1], "call4-0/") {
			t.Fatalf("unexpected nested impact calls %v", impactIDs)
		}
		last := string(requests[5].Messages)
		if !strings.Contains(last, "version_mismatch") || !strings.Contains(last, "recheck_path") || !strings.Contains(last, "reconcile changes") {
			t.Fatal("missing stale patch recovery advice")
		}
		var reread []struct{ Content json.RawMessage }
		if json.Unmarshal(requests[6].Messages, &reread) != nil || len(reread) == 0 {
			t.Fatal("missing recheck result")
		}
		var text string
		var fresh struct {
			Items []struct{ Path, Version, Status string }
		}
		if json.Unmarshal(reread[len(reread)-1].Content, &text) != nil || json.Unmarshal([]byte(text), &fresh) != nil || len(fresh.Items) != 2 || !strings.Contains(text, "return x + 2") || !strings.Contains(text, "if Alpha(1) != 3") {
			t.Fatalf("incomplete current windows: %.400s", text)
		}
		for i, item := range fresh.Items {
			path := []string{"pkg/a.go", "pkg/a_test.go"}[i]
			data, err := os.ReadFile(filepath.Join(root, path))
			if err != nil || item.Path != path || item.Status != "ok" || item.Version != fmt.Sprintf("%x", sha256.Sum256(data)) {
				t.Fatal(item)
			}
		}
		for path, want := range map[string]string{"pkg/a.go": "return x + 2", "pkg/a_test.go": "if Alpha(1) != 3", "pkg/call1.go": "return Alpha(11)"} {
			if data, err := os.ReadFile(filepath.Join(root, path)); err != nil || !bytes.Contains(data, []byte(want)) {
				t.Fatalf("missing actual edit: %s %v", path, err)
			}
		}
		return
	}
	if len(requests) != 3 {
		t.Fatalf("provider requests: %d", len(requests))
	}
	for i, req := range requests {
		var tools []struct{ Function struct{ Name string } }
		if err := json.Unmarshal(req.Tools, &tools); err != nil {
			t.Fatal(err)
		}
		t.Logf("request %d: %d tool schema bytes", i+1, len(req.Tools))
		names := map[string]int{}
		for _, tool := range tools {
			names[tool.Function.Name]++
		}
		want := 1
		if i == 0 {
			want = 0
		}
		if names["grep"] != 1 || names["tool_search"] != 1 || names["read_batch"] != want || names["code_context"] != want || names["apply_patch"] != 0 || names["git_inspect"] != 0 {
			t.Fatalf("request %d: unexpected tools %v", i+1, names)
		}
	}
	var results []json.RawMessage
	if err := json.Unmarshal(requests[1].Messages, &results); err != nil || len(results) == 0 {
		t.Fatalf("missing search response: %v", err)
	}
	var result struct{ Content string }
	if err := json.Unmarshal(results[len(results)-1], &result); err != nil {
		t.Fatal(err)
	}
	var flat struct {
		Columns [3]string
		Matches [][]any
	}
	if err := json.Unmarshal([]byte(result.Content), &flat); err != nil || flat.Columns != [3]string{"path", "line", "text"} || len(flat.Matches) != callers {
		t.Fatalf("missing projected matches: %v, count=%d", err, len(flat.Matches))
	}
	if extra := len(requests[1].Tools) - len(requests[0].Tools); extra <= 0 || extra > 2048 {
		t.Fatalf("unexpected two-tool schema growth: %d bytes", extra)
	}
	last := string(requests[2].Messages)
	if !strings.Contains(last, "total_lines") || !strings.Contains(last, "budget_used") || strings.Contains(last, "TOP_SECRET") {
		t.Fatal("missing or unsafe read results")
	}
}

func checkBashProjection(t *testing.T, raw string, message json.RawMessage) {
	t.Helper()
	var cmd engine.CommandJobResult
	if err := json.Unmarshal([]byte(raw), &cmd); err != nil || cmd.JobID == "" || cmd.ExitCode == nil || *cmd.ExitCode != 0 || strings.Count(cmd.Output, "pkg/cases.go:") != 24 {
		t.Fatalf("missing real Bash output: %v, %.200s", err, raw)
	}
	var wire struct{ Content, Output string }
	if err := json.Unmarshal(message, &wire); err != nil {
		t.Fatal(err)
	}
	text := wire.Output
	if text == "" {
		text = wire.Content
	}
	var view struct {
		engine.CommandJobResult
		Parts []struct {
			Prefix string `json:"line_prefix"`
			Text   string
		} `json:"output_parts"`
	}
	if err := json.Unmarshal([]byte(text), &view); err != nil || len(view.Parts) != 1 || view.State != "exited" || view.ExitCode == nil || *view.ExitCode != 0 || view.JobID != cmd.JobID || view.Output != "" || len(text)+128 > len(raw) {
		t.Fatalf("invalid Bash projection: %v, %.200s", err, text)
	}
	p := view.Parts[0]
	if p.Prefix != "pkg/cases.go:" || p.Prefix+strings.ReplaceAll(strings.TrimSuffix(p.Text, "\n"), "\n", "\n"+p.Prefix)+"\n" != cmd.Output {
		t.Fatal("Bash lines changed")
	}
	t.Logf("managed Bash: %d -> %d bytes, 24 lines reconstructed", len(raw), len(text))
}

func checkGrepProjection(t *testing.T, raw string, message json.RawMessage) {
	t.Helper()
	var original search.GrepResult
	if err := json.Unmarshal([]byte(raw), &original); err != nil || len(original.Matches) < 24 {
		t.Fatalf("missing original grep receipt: %v, matches=%d", err, len(original.Matches))
	}
	var wire struct{ Content, Output string }
	if err := json.Unmarshal(message, &wire); err != nil {
		t.Fatal(err)
	}
	text := wire.Output
	if text == "" {
		text = wire.Content
	}
	var view struct {
		FilesSearched int `json:"files_searched"`
		Truncated     bool
		Files         []struct {
			Path  string
			Lines [][]any
		}
	}
	if err := json.Unmarshal([]byte(text), &view); err != nil || view.FilesSearched != original.FilesSearched || view.Truncated != original.Truncated || len(text) >= len(raw)/2 {
		t.Fatalf("invalid grep projection: %v, %d -> %d bytes", err, len(raw), len(text))
	}
	type position struct {
		path string
		line int
	}
	want := map[position]string{}
	hits := map[position]bool{}
	for _, m := range original.Matches {
		hits[position{m.Path, m.Line}] = true
		for i, line := range append(append(m.Before, m.Text), m.After...) {
			want[position{m.Path, m.Line - len(m.Before) + i}] = line
		}
	}
	t.Logf("grep: %d matches, %d unique lines, %d -> %d bytes of tool text", len(original.Matches), len(want), len(raw), len(text))
	for _, file := range view.Files {
		for _, row := range file.Lines {
			if len(row) != 3 {
				t.Fatalf("bad grep row %v", row)
			}
			line, ok := row[0].(float64)
			p := position{file.Path, int(line)}
			kind := "context"
			if hits[p] {
				kind = "match"
			}
			if value, found := want[p]; !ok || !found || row[1] != kind || row[2] != value {
				t.Fatalf("unexpected row %s %v", file.Path, row)
			}
			delete(want, p)
		}
	}
	if len(want) != 0 {
		t.Fatalf("lost %d grep lines", len(want))
	}
}

func emitCacheResponse(w http.ResponseWriter, n int, calls []any) {
	emit := func(kind string, fields map[string]any) {
		fields["type"] = kind
		raw, _ := json.Marshal(fields)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw)
	}
	id := fmt.Sprintf("resp_%d", n)
	emit("response.created", map[string]any{"response": map[string]any{"id": id, "status": "in_progress", "output": []any{}}})
	item := map[string]any{"id": fmt.Sprintf("msg_%d", n), "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}}
	if len(calls) > 0 {
		fn := calls[0].(map[string]any)["function"].(map[string]string)
		item = map[string]any{"id": fmt.Sprintf("fc_%d", n), "type": "function_call", "call_id": fmt.Sprintf("call_%d", n), "name": fn["name"], "arguments": "", "status": "in_progress"}
		emit("response.output_item.added", map[string]any{"output_index": 0, "item": item})
		emit("response.function_call_arguments.delta", map[string]any{"output_index": 0, "item_id": item["id"], "delta": fn["arguments"]})
		item["arguments"] = fn["arguments"]
	} else {
		emit("response.output_item.added", map[string]any{"output_index": 0, "item": item})
		emit("response.content_part.added", map[string]any{"output_index": 0, "item_id": item["id"], "content_index": 0, "part": map[string]string{"type": "output_text", "text": ""}})
		emit("response.output_text.delta", map[string]any{"output_index": 0, "item_id": item["id"], "content_index": 0, "delta": "Done."})
		item["content"] = []any{map[string]string{"type": "output_text", "text": "Done."}}
	}
	item["status"] = "completed"
	emit("response.output_item.done", map[string]any{"output_index": 0, "item": item})
	emit("response.completed", map[string]any{"response": map[string]any{"id": id, "status": "completed", "output": []any{item}, "usage": map[string]int{"input_tokens": 10, "output_tokens": 1, "total_tokens": 11}}})
}

func TestPatchMoveKeepsPublishedDestinationOnDeleteFailure(t *testing.T) {
	srv, tok, root, _ := setupEfficiencyServer(t, false, false, true)
	dir := filepath.Join(root, "pkg")
	if err := os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0755)
	if err := os.Remove(filepath.Join(dir, "del.txt")); err == nil {
		t.Skip("filesystem does not enforce directory permissions")
	}
	w := callRuntimeEndpoint(t, srv, tok, "/api/runtime/tool", map[string]any{
		"name": "apply_patch", "call_id": "move", "args": map[string]any{
			"patch":             "*** Begin Patch\n*** Update File: pkg/mov.txt\n*** Move to: destination.txt\n*** End Patch",
			"expected_versions": []map[string]string{{"path": "pkg/mov.txt", "version": fileVersion([]byte("move me\n"))}, {"path": "destination.txt", "version": "missing"}},
		},
	})
	var result applyPatchResponse
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || w.Code != 200 || result.Status != "partial" || len(result.Applied) != 0 || len(result.Failed) != 1 || len(result.ChangedPaths) != 1 || result.ChangedPaths[0] != "destination.txt" {
		t.Fatalf("incorrect partial move: %d %s", w.Code, w.Body.String())
	}
	for _, name := range []string{"pkg/mov.txt", "destination.txt"} {
		if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != "move me\n" {
			t.Fatal(name, err)
		}
	}
}

func TestToolEfficiencyEndToEndAndNegativeGates(t *testing.T) {
	srv, tok, root, _ := setupEfficiencyServer(t, false, false, true)

	// 1. read_batch: overlapping ranges merged, .env denied independently without failing normal files.
	w := callRuntimeEndpoint(t, srv, tok, "/api/runtime/tool", map[string]any{
		"name":    "read_batch",
		"call_id": "rb1",
		"args": map[string]any{
			"files": []map[string]any{
				{"path": "pkg/a.go", "ranges": [][]int{{1, 5}, {4, 9}}},
				{"path": ".env"},
				{"path": "pkg/missing.go"},
			},
		},
	})
	if w.Code != 200 || strings.Contains(w.Body.String(), "TOP_SECRET") {
		t.Fatalf("read_batch failed or leaked secret: %d %s", w.Code, w.Body.String())
	}
	var rbResp struct {
		Items []struct {
			Path    string `json:"path"`
			Status  string `json:"status"`
			Version string `json:"version"`
		} `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &rbResp); err != nil || len(rbResp.Items) != 3 {
		t.Fatalf("bad read_batch payload: %v %s", err, w.Body.String())
	}
	if rbResp.Items[0].Status != "ok" || rbResp.Items[0].Version == "" || rbResp.Items[1].Status == "ok" || rbResp.Items[2].Status == "ok" {
		t.Fatalf("unexpected read_batch item statuses: %+v", rbResp.Items)
	}
	aVersion := rbResp.Items[0].Version

	// 2. read_version_check: returns unchanged when retained, falls back when not retained.
	w = callRuntimeEndpoint(t, srv, tok, "/api/runtime/read-version", map[string]any{
		"path":              "pkg/a.go",
		"ranges":            [][]int{{1, 9}},
		"retained_call_ids": []string{"rb1"},
		"call_id":           "rv1",
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"unchanged"`) {
		t.Fatalf("expected unchanged read version, got %d %s", w.Code, w.Body.String())
	}
	w = callRuntimeEndpoint(t, srv, tok, "/api/runtime/read-version", map[string]any{
		"path":              "pkg/a.go",
		"ranges":            [][]int{{1, 9}},
		"retained_call_ids": []string{},
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"ok"`) {
		t.Fatalf("expected full read fallback after context eviction, got %d %s", w.Code, w.Body.String())
	}

	// 3. code_query read_symbol (built-in AST, no mcp_execute needed).
	w = callRuntimeEndpoint(t, srv, tok, "/api/runtime/tool", map[string]any{
		"name":    "code_query",
		"call_id": "cq1",
		"args": map[string]any{
			"operation": "read_symbol",
			"args": map[string]any{
				"file":            "pkg/a.go",
				"symbols":         []string{"Alpha"},
				"include_callers": true,
				"include_callees": true,
			},
		},
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"Alpha"`) || !strings.Contains(w.Body.String(), `"Beta"`) {
		t.Fatalf("read_symbol failed: %d %s", w.Code, w.Body.String())
	}

	// 4. code_context & test_impact.
	w = callRuntimeEndpoint(t, srv, tok, "/api/runtime/tool", map[string]any{
		"name":    "code_context",
		"call_id": "cc1",
		"args":    map[string]any{"query": "Alpha", "budget_tokens": 1500},
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "pkg/a.go") || strings.Contains(w.Body.String(), "TOP_SECRET") {
		t.Fatalf("code_context failed: %d %s", w.Code, w.Body.String())
	}
	w = callRuntimeEndpoint(t, srv, tok, "/api/runtime/tool", map[string]any{
		"name":    "test_impact",
		"call_id": "ti1",
		"args":    map[string]any{"files": []string{"pkg/a.go"}},
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "pkg/a_test.go") {
		t.Fatalf("test_impact failed: %d %s", w.Code, w.Body.String())
	}

	// 5. apply_patch negative: second file has bad version => ZERO writes (first file untouched).
	badPatch := strings.Join([]string{
		"*** Begin Patch",
		"*** Update File: pkg/a.go",
		"@@",
		"-func Beta(x int) int {",
		"-	return x + 1",
		"+func Beta(x int) int {",
		"+	return x + 2",
		"*** Delete File: pkg/del.txt",
		"*** End Patch",
	}, "\n")
	w = callRuntimeEndpoint(t, srv, tok, "/api/runtime/tool", map[string]any{
		"name":    "apply_patch",
		"call_id": "ap_bad",
		"args": map[string]any{
			"patch": badPatch,
			"expected_versions": []map[string]string{
				{"path": "pkg/a.go", "version": aVersion},
				{"path": "pkg/del.txt", "version": strings.Repeat("0", 64)},
			},
		},
	})
	if w.Code != 409 {
		t.Fatalf("expected 409 conflict on mismatched second file, got %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"recheck_path":"pkg/del.txt"`) || strings.Contains(w.Body.String(), "delete me") {
		t.Fatalf("expected only the mismatched path: %s", w.Body.String())
	}
	afterBad, _ := os.ReadFile(filepath.Join(root, "pkg", "a.go"))
	if !strings.Contains(string(afterBad), "return x + 1") {
		t.Fatal("first file was modified despite second-file preflight failure")
	}

	// 6. apply_patch positive: Add + Update + Delete + Move in one call.
	delBytes, _ := os.ReadFile(filepath.Join(root, "pkg", "del.txt"))
	movBytes, _ := os.ReadFile(filepath.Join(root, "pkg", "mov.txt"))
	goodPatch := strings.Join([]string{
		"*** Begin Patch",
		"*** Add File: pkg/new.txt",
		"+hello new",
		"*** Update File: pkg/a.go",
		"@@",
		"-	return x + 1",
		"+	return x + 10",
		"*** Delete File: pkg/del.txt",
		"*** Update File: pkg/mov.txt",
		"*** Move to: pkg/moved.txt",
		"@@",
		"-move me",
		"+moved ok",
		"*** End Patch",
	}, "\n")
	w = callRuntimeEndpoint(t, srv, tok, "/api/runtime/tool", map[string]any{
		"name":    "apply_patch",
		"call_id": "ap_ok",
		"args": map[string]any{
			"patch": goodPatch,
			"expected_versions": []map[string]string{
				{"path": "pkg/new.txt", "version": "missing"},
				{"path": "pkg/a.go", "version": aVersion},
				{"path": "pkg/del.txt", "version": fileVersion(delBytes)},
				{"path": "pkg/mov.txt", "version": fileVersion(movBytes)},
				{"path": "pkg/moved.txt", "version": "missing"},
			},
		},
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"complete"`) {
		t.Fatalf("apply_patch failed: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "pkg", "del.txt")); !os.IsNotExist(err) {
		t.Fatal("deleted file still exists")
	}
	if data, err := os.ReadFile(filepath.Join(root, "pkg", "moved.txt")); err != nil || !strings.Contains(string(data), "moved ok") {
		t.Fatalf("moved file missing or wrong: %v %q", err, string(data))
	}

	// 7. Cache invalidation after apply_patch: pkg/a.go must no longer return unchanged.
	w = callRuntimeEndpoint(t, srv, tok, "/api/runtime/read-version", map[string]any{
		"path":              "pkg/a.go",
		"ranges":            [][]int{{1, 9}},
		"retained_call_ids": []string{"rb1", "rv1"},
	})
	if w.Code != 200 || strings.Contains(w.Body.String(), `"status":"unchanged"`) {
		t.Fatalf("stale unchanged after apply_patch: %d %s", w.Code, w.Body.String())
	}

	// 8. git_inspect inside an initialized repo.
	if gitPath, err := exec.LookPath("git"); err == nil {
		cmd := exec.Command(gitPath, "init")
		cmd.Dir = root
		if err := cmd.Run(); err == nil {
			w = callRuntimeEndpoint(t, srv, tok, "/api/runtime/tool", map[string]any{
				"name":    "git_inspect",
				"call_id": "gi1",
				"args":    map[string]any{"include": []string{"branch", "status", "untracked"}},
			})
			if w.Code != 200 || strings.Contains(w.Body.String(), ".env") {
				t.Fatalf("git_inspect failed or exposed .env: %d %s", w.Code, w.Body.String())
			}
		}
	}

	// 9. Negative permission gates: read_only & review_only cannot call apply_patch or git_inspect.
	roSrv, roTok, _, _ := setupEfficiencyServer(t, true, false, true)
	for _, blocked := range []string{"apply_patch", "git_inspect"} {
		w := callRuntimeEndpoint(t, roSrv, roTok, "/api/runtime/tool", map[string]any{"name": blocked, "call_id": "ro1", "args": map[string]any{}})
		if w.Code != 403 {
			t.Fatalf("read_only allowed %s: %d %s", blocked, w.Code, w.Body.String())
		}
	}
	revSrv, revTok, _, _ := setupEfficiencyServer(t, true, true, true)
	for _, blocked := range []string{"apply_patch", "git_inspect", "read_batch", "code_context", "test_impact", "code_query"} {
		w := callRuntimeEndpoint(t, revSrv, revTok, "/api/runtime/tool", map[string]any{"name": blocked, "call_id": "rev1", "args": map[string]any{}})
		if w.Code != 403 {
			t.Fatalf("review_only allowed %s: %d %s", blocked, w.Code, w.Body.String())
		}
	}
}
