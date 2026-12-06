package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/gitref"
	"botsteam/internal/store"
)

func TestTransferBudgetCommandHubWindowAndDiffSources(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "app.go")
	runGit("commit", "-m", "initial")

	db, err := store.Open(filepath.Join(tmp, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	eng := engine.NewEngine(db, engine.Options{SessionDir: filepath.Join(tmp, "sessions"), MaxConcurrentRuns: 1})
	defer eng.Close(ctx)
	srv := NewServer(db, eng, nil, tmp)

	p := &core.Project{ID: "proj_budget", Name: "Budget", RootPath: repo, Mode: core.ModeDirect, DefaultEmployeeID: "bot_leader"}
	if err := db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{
		ID: "task_budget_1", ProjectID: p.ID, Channel: core.ChannelDirect,
		Mode: core.ModeDirect, AssignedEmployeeID: "bot_leader",
		Title: "budget test", Description: "budget test", Status: core.TaskPending,
	}
	if err := db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}

	localGet := func(target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8099"+target, nil)
		req.Host = "127.0.0.1:8099"
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Authorization", "Bearer "+srv.LoginToken())
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. Transfer budget on /api/events/window: seed 160 events, request window around #80.
	var targetID int64
	for i := 1; i <= 160; i++ {
		ev, err := db.RecordEvent(ctx, task.ID, "run_1", "text_delta", fmt.Sprintf("chunk-%03d %s", i, strings.Repeat("x", 120)))
		if err != nil {
			t.Fatal(err)
		}
		if i == 80 {
			targetID = ev.ID
		}
	}
	w := localGet(fmt.Sprintf("/api/events/window?project_id=%s&around_id=%d&radius=15", p.ID, targetID))
	if w.Code != http.StatusOK {
		t.Fatalf("events/window status=%d body=%s", w.Code, w.Body.String())
	}
	var win store.EventWindow
	if err := json.Unmarshal(w.Body.Bytes(), &win); err != nil {
		t.Fatal(err)
	}
	if len(win.Events) > 31 || win.GapBefore <= 0 || win.GapAfter <= 0 || win.TotalBytes > store.MaxWindowBytes {
		t.Fatalf("window violated transfer budget or gap contract: count=%d before=%d after=%d bytes=%d", len(win.Events), win.GapBefore, win.GapAfter, win.TotalBytes)
	}

	// 2. CommandOutputHub bypasses SQLite: live stdout deltas never appear in DB events.
	beforeCount := len(win.Events) + win.GapBefore + win.GapAfter
	eng.CommandOutput().Publish(task.ID, "call_live", "stdout line 1\nstdout line 2\n")
	w2 := localGet(fmt.Sprintf("/api/tasks/%s/command-output?tool_call_id=call_live", task.ID))
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), "stdout line 2") {
		t.Fatalf("command-output failed: %d %s", w2.Code, w2.Body.String())
	}
	afterEvents, err := db.ListEvents(ctx, task.ID, 0, 1000)
	if err != nil || len(afterEvents) != beforeCount {
		t.Fatalf("CommandOutputHub leaked rows into SQLite: before=%d after=%d err=%v", beforeCount, len(afterEvents), err)
	}

	// 3. Hidden Git Ref turn snapshot + multi-source diff + workspace safety gate.
	if _, err := gitref.CaptureTurnRef(ctx, repo, task.ID, "before"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\nfunc A() { println(1) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := gitref.CaptureTurnRef(ctx, repo, task.ID, "after"); err != nil {
		t.Fatal(err)
	}
	w3 := localGet(fmt.Sprintf("/api/diff/sources?project_id=%s&task_id=%s", p.ID, task.ID))
	if w3.Code != http.StatusOK || !strings.Contains(w3.Body.String(), `"has_turn_ref":true`) {
		t.Fatalf("diff/sources failed: %d %s", w3.Code, w3.Body.String())
	}
	w4 := localGet(fmt.Sprintf("/api/diff?project_id=%s&path=app.go&source=turn&task_id=%s", p.ID, task.ID))
	if w4.Code != http.StatusOK || !strings.Contains(w4.Body.String(), `"baseline":"turn_snapshot"`) || !strings.Contains(w4.Body.String(), "println(1)") {
		t.Fatalf("turn diff failed: %d %s", w4.Code, w4.Body.String())
	}
	w5 := localGet(fmt.Sprintf("/api/projects/%s/workspace-safety", p.ID))
	if w5.Code != http.StatusOK || !strings.Contains(w5.Body.String(), `"safe_to_rollback":false`) {
		t.Fatalf("workspace-safety must block rollback on non-worktree shared dir: %d %s", w5.Code, w5.Body.String())
	}

	// 4. RuntimeCapabilities exposed on /api/employees.
	w6 := localGet("/api/employees")
	if w6.Code != http.StatusOK || !strings.Contains(w6.Body.String(), `"capabilities"`) {
		t.Fatalf("employees missing capabilities contract: %d %s", w6.Code, w6.Body.String())
	}

	// 5. Strict transfer budget & zero internal holes under large 18 KiB payloads and 600 KiB target.
	convBig, err := db.CreateConversation(ctx, p.ID, "big window")
	if err != nil {
		t.Fatal(err)
	}
	bigTask := &core.Task{
		ID: "task_budget_big", ProjectID: p.ID, Channel: core.ChannelProject, ConversationID: convBig.ID,
		Mode: core.ModeDirect, AssignedEmployeeID: "bot_leader",
		Title: "big window", Description: "big window", Status: core.TaskPending,
	}
	if err := db.CreateTask(ctx, bigTask); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateTaskStatus(ctx, bigTask.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	var midID, giantID int64
	payload18k := strings.Repeat("a", 18000)
	for i := 1; i <= 160; i++ {
		ev, err := db.RecordEvent(ctx, bigTask.ID, "run_big", "text_delta", payload18k)
		if err != nil {
			t.Fatal(err)
		}
		if i == 80 {
			midID = ev.ID
		}
	}
	wBig := localGet(fmt.Sprintf("/api/events/window?project_id=%s&conversation_id=%s&around_id=%d&radius=60", p.ID, convBig.ID, midID))
	if wBig.Code != http.StatusOK {
		t.Fatalf("big window status=%d", wBig.Code)
	}
	if wBig.Body.Len() > store.MaxWindowBytes {
		t.Fatalf("big window response %d exceeded MaxWindowBytes %d", wBig.Body.Len(), store.MaxWindowBytes)
	}
	var bigWin store.EventWindow
	if err := json.Unmarshal(wBig.Body.Bytes(), &bigWin); err != nil {
		t.Fatal(err)
	}
	if bigWin.GapBefore+len(bigWin.Events)+bigWin.GapAfter != 160 {
		t.Fatalf("internal holes detected: before=%d len=%d after=%d (sum=%d != 160)", bigWin.GapBefore, len(bigWin.Events), bigWin.GapAfter, bigWin.GapBefore+len(bigWin.Events)+bigWin.GapAfter)
	}
	// Single 600 KiB event must still respect the 512 KiB budget.
	giantEv, err := db.RecordEvent(ctx, bigTask.ID, "run_big", "text_delta", strings.Repeat("Z", 600000))
	if err != nil {
		t.Fatal(err)
	}
	giantID = giantEv.ID
	wGiant := localGet(fmt.Sprintf("/api/events/window?project_id=%s&conversation_id=%s&around_id=%d&radius=10", p.ID, convBig.ID, giantID))
	if wGiant.Code != http.StatusOK || wGiant.Body.Len() > store.MaxWindowBytes {
		t.Fatalf("giant event breached 512 KiB budget: status=%d bytes=%d", wGiant.Code, wGiant.Body.Len())
	}

	// 6. CommandOutputHub SSE: completed task unknown toolCallID closes immediately with done:true; live stream receives delta + done.
	wDoneSSE := localGet(fmt.Sprintf("/api/tasks/%s/command-output?tool_call_id=unknown_call&stream=1", task.ID))
	if wDoneSSE.Code != http.StatusOK || !strings.Contains(wDoneSSE.Body.String(), `"done":true`) || !strings.Contains(wDoneSSE.Body.String(), "event: done") {
		t.Fatalf("terminal unknown tool SSE did not close cleanly: %d %s", wDoneSSE.Code, wDoneSSE.Body.String())
	}
	liveTask := &core.Task{
		ID: "task_live_cmd", ProjectID: p.ID, Channel: core.ChannelDirect,
		Mode: core.ModeDirect, AssignedEmployeeID: "bot_leader",
		Title: "live cmd", Description: "live cmd", Status: core.TaskPending,
	}
	if err := db.CreateTask(ctx, liveTask); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateTaskStatus(ctx, liveTask.ID, core.TaskRunning); err != nil {
		t.Fatal(err)
	}
	eng.CommandOutput().Publish(liveTask.ID, "call_stream", "first line\n")
	go func() {
		eng.CommandOutput().Publish(liveTask.ID, "call_stream", "second delta\n")
		eng.CommandOutput().Finish(liveTask.ID, "call_stream")
	}()
	wLiveSSE := localGet(fmt.Sprintf("/api/tasks/%s/command-output?tool_call_id=call_stream&stream=1", liveTask.ID))
	if wLiveSSE.Code != http.StatusOK || !strings.Contains(wLiveSSE.Body.String(), "first line") || !strings.Contains(wLiveSSE.Body.String(), "event: done") {
		t.Fatalf("live command SSE failed: %d %s", wLiveSSE.Code, wLiveSSE.Body.String())
	}
}
