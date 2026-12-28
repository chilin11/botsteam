package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

// Test subprocess only: a Pi whose primary model fails with a fixed provider
// error after its own retries; any other model answers. No network.
func TestModelFallbackPiHelper(t *testing.T) {
	if os.Getenv("BOTSTEAM_FALLBACK_HELPER") != "1" {
		return
	}
	model := map[string]any{"id": "offline-model", "provider": "offline"}
	for i, arg := range os.Args[:len(os.Args)-1] {
		switch arg {
		case "--provider":
			model["provider"] = os.Args[i+1]
		case "--model":
			model["id"] = os.Args[i+1]
		}
	}
	thinking, autoCompact := "off", false
	trace := func(v any) {
		f, _ := os.OpenFile(os.Getenv("BOTSTEAM_FALLBACK_TRACE"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if f != nil {
			_ = json.NewEncoder(f).Encode(v)
			_ = f.Close()
		}
	}
	send := func(v any) { b, _ := json.Marshal(v); fmt.Println(string(b)) }
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	prompts := 0
	for scanner.Scan() {
		var req map[string]any
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(2)
		}
		data := any(map[string]any{})
		switch req["type"] {
		case "set_model":
			model = map[string]any{"id": req["modelId"], "provider": req["provider"]}
			data = model
		case "set_thinking_level":
			thinking, _ = req["level"].(string)
		case "get_available_thinking_levels":
			data = map[string]any{"levels": []string{"off", "low", "medium", "high"}}
		case "get_state":
			data = map[string]any{"model": model, "thinkingLevel": thinking, "autoCompactionEnabled": autoCompact}
		case "prompt":
			data = map[string]any{"disposition": "accepted"}
		case "get_session_stats":
			data = map[string]any{"tokens": map[string]int{"input": 100, "output": 23, "total": 123}}
		case "set_auto_compaction":
			autoCompact, _ = req["enabled"].(bool)
		}
		send(map[string]any{"id": req["id"], "type": "response", "command": req["type"], "success": true, "data": data})
		if req["type"] != "prompt" {
			continue
		}
		id, _ := model["id"].(string)
		trace(map[string]any{"model": id, "thinking": thinking, "fast": os.Getenv("BOTSTEAM_FAST_MODE"), "prompt": req["message"]})
		prompts++
		if replies := os.Getenv("BOTSTEAM_TEST_PERSIST_REPLIES"); replies != "" {
			steps := strings.Split(replies, "|")
			text := steps[min(prompts, len(steps))-1]
			send(map[string]any{"type": "agent_end", "messages": []any{map[string]any{"role": "assistant", "stopReason": "stop", "content": []any{map[string]any{"type": "text", "text": text}}}}})
			send(map[string]any{"type": "agent_settled"})
			continue
		}
		if os.Getenv("BOTSTEAM_TEST_LOOP_CONTINUE") == "1" && prompts == 1 && id == os.Getenv("BOTSTEAM_FALLBACK_FAIL") {
			send(map[string]any{"type": "agent_end", "messages": []any{map[string]any{"role": "assistant", "stopReason": "stop", "content": []any{map[string]any{"type": "text", "text": "LOOP_STATUS: CONTINUE"}}}}})
			send(map[string]any{"type": "agent_settled"})
			continue
		}
		if id == os.Getenv("BOTSTEAM_FALLBACK_FAIL") || os.Getenv("BOTSTEAM_FALLBACK_FAIL") == "*" {
			send(map[string]any{"type": "tool_execution_start", "toolName": "write", "toolCallId": "w-" + id, "args": map[string]any{"path": "partial-" + id + ".txt"}})
			send(map[string]any{"type": "tool_execution_end", "toolName": "write", "toolCallId": "w-" + id, "result": map[string]any{"content": []any{}}})
			message := map[string]any{"role": "assistant", "stopReason": "error", "errorMessage": os.Getenv("BOTSTEAM_FALLBACK_ERROR"), "content": []any{}}
			if denial := os.Getenv("BOTSTEAM_FALLBACK_DENIAL"); denial != "" {
				message["botsteamAcpToolDenial"] = denial
			}
			send(map[string]any{"type": "agent_end", "messages": []any{message}})
		} else {
			send(map[string]any{"type": "agent_end", "messages": []any{map[string]any{"role": "assistant", "stopReason": "stop", "content": []any{map[string]any{"type": "text", "text": "DONE ON " + id}}}}})
		}
		send(map[string]any{"type": "agent_settled"})
	}
	os.Exit(0)
}

type fallbackRun struct {
	Model, Thinking, Fast, Prompt string
}

func fallbackFixture(t *testing.T, fail, providerError string) (*Engine, *store.Store, *core.Employee, func() []fallbackRun) {
	t.Helper()
	e, s := offlineEngine(t, nil)
	dir := t.TempDir()
	e.opts.PiPath = fakePiScript(t, dir, "BOTSTEAM_FALLBACK_HELPER", "TestModelFallbackPiHelper")
	trace := filepath.Join(dir, "trace.jsonl")
	t.Setenv("BOTSTEAM_FALLBACK_TRACE", trace)
	t.Setenv("BOTSTEAM_FALLBACK_FAIL", fail)
	t.Setenv("BOTSTEAM_FALLBACK_ERROR", providerError)
	if err := os.MkdirAll(e.opts.AgentDir, 0700); err != nil {
		t.Fatal(err)
	}
	models := `{"providers":{"offline":{"api":"openai-responses","baseUrl":"http://127.0.0.1:1","models":[{"id":"offline-model","reasoning":true},{"id":"gpt-backup","reasoning":true}]}}}`
	if err := os.WriteFile(filepath.Join(e.opts.AgentDir, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p, _ := s.GetProject(ctx, "proj_botsteam")
	emp, _ := s.GetEmployee(ctx, p.DefaultEmployeeID)
	emp.ThinkingLevel, emp.FallbackProviderID, emp.FallbackModelID, emp.FallbackFastMode = "high", "offline", "gpt-backup", true
	if err := s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	runs := func() []fallbackRun {
		raw, _ := os.ReadFile(trace)
		var out []fallbackRun
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var r fallbackRun
			if line != "" && json.Unmarshal([]byte(line), &r) == nil {
				out = append(out, r)
			}
		}
		return out
	}
	// Terminal persistence precedes job exit. Don't let offlineEngine.Close
	// race the last few teardown statements and re-report an expected failure.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		e.mu.Lock()
		var jobs []*job
		for _, j := range e.jobs {
			jobs = append(jobs, j)
		}
		e.mu.Unlock()
		for _, j := range jobs {
			select {
			case <-j.done:
			case <-ctx.Done():
				t.Errorf("fallback fixture job did not exit: %s", j.taskID)
				return
			}
		}
	})
	return e, s, emp, runs
}

func fallbackEvents(t *testing.T, s *store.Store, taskID string) (switched []modelFallback, skipped int, runIDs []string) {
	t.Helper()
	events, err := s.ListEvents(context.Background(), taskID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		switch ev.Type {
		case "model_fallback":
			var f modelFallback
			if err := json.Unmarshal([]byte(ev.Payload), &f); err != nil {
				t.Fatal(err)
			}
			switched = append(switched, f)
		case "model_fallback_skipped":
			skipped++
		case "run_starting":
			if !slices.Contains(runIDs, ev.RunID) {
				runIDs = append(runIDs, ev.RunID)
			}
		}
	}
	return switched, skipped, runIDs
}

func TestModelFallbackContinuesSameTaskOnceOnSameBot(t *testing.T) {
	e, s, emp, runs := fallbackFixture(t, "offline-model", `429 {"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`)
	ctx := context.Background()
	task, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "fallback task", Mode: core.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	result := awaitTask(t, s, task.ID)
	if result.Status != core.TaskCompleted || result.ResultSummary != "DONE ON gpt-backup" || result.AssignedEmployeeID != emp.ID {
		t.Fatalf("fallback did not complete the same task on the same Bot: %+v", result)
	}
	switched, skipped, runIDs := fallbackEvents(t, s, task.ID)
	if len(switched) != 1 || skipped != 0 || len(runIDs) != 2 {
		t.Fatalf("want one switch over two Runs: %+v skipped=%d runs=%v", switched, skipped, runIDs)
	}
	if f := switched[0]; f.FromProvider != "offline" || f.FromModel != "offline-model" || f.ToProvider != "offline" || f.ToModel != "gpt-backup" || f.Code != "rate_limit" || f.Status != 429 || f.FailedRunID != runIDs[0] {
		t.Fatalf("switch event: %+v", f)
	}
	got := runs()
	if len(got) != 2 || got[0].Model != "offline-model" || got[1].Model != "gpt-backup" {
		t.Fatalf("model sequence: %+v", got)
	}
	// The backup uses its own default even when it also supports the primary level.
	if got[0].Fast != "" || got[1].Fast != "priority" || got[0].Thinking != "high" || got[1].Thinking != "medium" {
		t.Fatalf("fallback settings: %+v", got)
	}
	if !strings.Contains(got[1].Prompt, "Model fallback: the previous attempt of this same task on offline/offline-model failed (rate_limit)") || !strings.Contains(got[1].Prompt, "inspect the current state before continuing") {
		t.Fatalf("fallback prompt lacks the switch notice: %q", got[1].Prompt)
	}
	if models, _ := s.TaskRunModels(ctx, task.ID); !slices.Equal(models, []string{"offline-model", "gpt-backup"}) {
		t.Fatalf("Run history: %v", models)
	}
	full, _ := s.GetTask(ctx, task.ID)
	if full.Handoff == nil || !slices.Contains(full.Handoff.ChangedFiles, "partial-offline-model.txt") {
		t.Fatalf("failed Run's observed changes lost: %+v", full.Handoff)
	}
}

func TestModelFallbackRestoresOnlyConfirmedInputsInOrder(t *testing.T) {
	e, s, _, runs := fallbackFixture(t, "offline-model", "429 rate limit")
	e.opts.PrepareRun = func(ctx context.Context, task *core.Task, _ *core.Project, emp *core.Employee, run string) (RunSetup, error) {
		if emp.ModelID != "offline-model" {
			return RunSetup{}, nil
		}
		if _, err := s.QueueSteer(ctx, "steer_confirmed", task.ID, run, "保留已有文件"); err != nil {
			return RunSetup{}, err
		}
		m, err := s.ClaimSteer(ctx, task.ID, run)
		if err != nil || m == nil {
			return RunSetup{}, fmt.Errorf("claim: %v", err)
		}
		if err = e.observeSteerText(task.ID, run, liveSteerWire(m)); err != nil {
			return RunSetup{}, err
		}
		q, err := e.CreateQuestion(ctx, task.ID, run, "choose", QuestionInput{Question: "如何交付？", Options: []QuestionOption{{Label: "仅本机", Description: "不上传远端"}, {Label: "UNSELECTED"}}})
		if err != nil {
			return RunSetup{}, err
		}
		choice := 0
		if _, err = e.ResolveQuestion(ctx, q.ID, task.ID, run, QuestionAnswer{ChoiceIndex: &choice}); err != nil {
			return RunSetup{}, err
		}
		if _, err = s.QueueSteer(ctx, "steer_uncertain", task.ID, run, "UNCERTAIN"); err != nil {
			return RunSetup{}, err
		}
		if _, err = s.ClaimSteer(ctx, task.ID, run); err != nil {
			return RunSetup{}, err
		}
		_, err = s.QueueSteer(ctx, "steer_latest", task.ID, run, "先只做检查")
		return RunSetup{}, err
	}
	ctx := t.Context()
	task, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Mode: core.ModeDirect, Title: "打包应用"})
	if err != nil {
		t.Fatal(err)
	}
	final := awaitTask(t, s, task.ID)
	got := runs()
	if final.Status != core.TaskCompleted || len(got) != 2 {
		t.Fatal(final.ResultSummary, len(got))
	}
	prompt := got[1].Prompt
	at := strings.Index(prompt, "打包应用")
	if at < 0 {
		t.Fatal("missing original request")
	}
	for _, want := range []string{"保留已有文件", "如何交付？", "仅本机", "不上传远端", "先只做检查"} {
		if strings.Count(prompt, want) != 1 || strings.Index(prompt, want) <= at {
			t.Fatalf("missing, repeated or misplaced %q: %s", want, prompt)
		}
		at = strings.Index(prompt, want)
	}
	for _, unwanted := range []string{"steer_confirmed", "UNCERTAIN", "UNSELECTED"} {
		if strings.Contains(prompt, unwanted) {
			t.Fatal("unexpected restored input:", unwanted)
		}
	}
	if m, err := s.GetSteer(ctx, "steer_confirmed"); err != nil || m == nil || m.Status != "delivered" {
		t.Fatal("confirmed message replayed", m, err)
	}
}

func TestModelFallbackNeverChains(t *testing.T) {
	e, s, emp, runs := fallbackFixture(t, "*", `503 {"type":"error","error":{"type":"overloaded_error"}}`)
	emp.FallbackThinkingLevel = "low"
	if err := s.UpsertEmployee(t.Context(), emp); err != nil {
		t.Fatal(err)
	}
	task, err := e.SubmitTask(context.Background(), SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "fallback task", Mode: core.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	if result := awaitTask(t, s, task.ID); result.Status != core.TaskFailed {
		t.Fatalf("second failure must end the task: %+v", result)
	}
	switched, _, runIDs := fallbackEvents(t, s, task.ID)
	if len(switched) != 1 || len(runIDs) != 2 || len(runs()) != 2 || runs()[1].Thinking != "low" || switched[0].Code != "unavailable" {
		t.Fatalf("chained: %+v runs=%v", switched, runIDs)
	}
}

func TestModelFallbackIneligibleFailuresDoNotSwitch(t *testing.T) {
	for name, tc := range map[string]struct{ message, denial string }{
		"authentication":  {message: `401 {"type":"error","error":{"type":"authentication_error"}}`},
		"tos_violation":   {message: "403 TOS_VIOLATION: Antigravity disabled this account for a Terms of Service violation"},
		"invalid_request": {message: `400 {"type":"error","error":{"type":"invalid_request_error"}}`},
		"tool_denial":     {message: "denied", denial: "denied"},
		"unknown":         {message: "something odd"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("BOTSTEAM_FALLBACK_DENIAL", tc.denial)
			e, s, _, runs := fallbackFixture(t, "offline-model", tc.message)
			task, err := e.SubmitTask(context.Background(), SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "fallback task", Mode: core.ModeDirect})
			if err != nil {
				t.Fatal(err)
			}
			if result := awaitTask(t, s, task.ID); result.Status != core.TaskFailed {
				t.Fatalf("%+v", result)
			}
			if switched, skipped, runIDs := fallbackEvents(t, s, task.ID); len(switched) != 0 || skipped != 0 || len(runIDs) != 1 || len(runs()) != 1 {
				t.Fatalf("switched on %s: %+v runs=%v", name, switched, runIDs)
			}
		})
	}
}

func TestModelFallbackSkipsUnavailableFallbackModel(t *testing.T) {
	e, s, emp, runs := fallbackFixture(t, "offline-model", "429 rate limit")
	emp.FallbackModelID = "deleted-model" // no longer in the catalog
	if err := s.UpsertEmployee(context.Background(), emp); err != nil {
		t.Fatal(err)
	}
	task, err := e.SubmitTask(context.Background(), SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "fallback task", Mode: core.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	if result := awaitTask(t, s, task.ID); result.Status != core.TaskFailed {
		t.Fatalf("%+v", result)
	}
	if switched, skipped, _ := fallbackEvents(t, s, task.ID); len(switched) != 0 || skipped != 1 || len(runs()) != 1 {
		t.Fatalf("unavailable fallback used: %+v skipped=%d", switched, skipped)
	}
}

func TestModelFallbackDecisionGuards(t *testing.T) {
	codes := map[string]bool{"rate_limit": true, "quota": true, "unavailable": true, "network": true, "not_found": true,
		"authentication": false, "permission": false, "account_suspended": false, "invalid_request": false, "image_invalid": false,
		"image_parameter": false, "tool_permission_denied": false, "unknown": false, "process_exit": false}
	for code, want := range codes {
		if got := fallbackFailure(&piruntime.Failure{Source: "model", Code: code}); got != want {
			t.Errorf("%s: got %t", code, got)
		}
	}
	if !fallbackFailure(&piruntime.Failure{Source: "process", Code: "model_unavailable"}) || fallbackFailure(&piruntime.Failure{Source: "process", Code: "rate_limit"}) || fallbackFailure(nil) {
		t.Fatal("process failures")
	}
	e, s := offlineEngine(t, nil)
	ctx := context.Background()
	p, _ := s.GetProject(ctx, "proj_botsteam")
	emp := &core.Employee{ID: "bot", Role: "backend", ProviderID: "offline", ModelID: "a", FallbackProviderID: "offline", FallbackModelID: "b"}
	task := &core.Task{ID: "task_missing", Mode: core.ModeDirect}
	failure := &piruntime.Failure{Source: "model", Code: "quota"}
	live := &job{ctx: ctx}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for name, j := range map[string]*job{"stopped": {ctx: cancelled}, "already switched": {ctx: ctx, fallback: &modelFallback{}}} {
		if e.fallbackAfter(ctx, j, task, p, emp, "run", failure, true) != nil {
			t.Fatal(name)
		}
	}
	if e.fallbackAfter(ctx, live, task, p, emp, "run", failure, false) != nil {
		t.Fatal("unconfirmed cleanup / remote unknown / yield switched")
	}
	same := *emp
	same.FallbackModelID = "a" // e.g. a chat override already selected the fallback
	if e.fallbackAfter(ctx, live, task, p, &same, "run", failure, true) != nil {
		t.Fatal("fallback equal to the effective primary")
	}
	if reason := e.fallbackAdmission(live, task, p, &core.Employee{ID: "bot", Role: "leader", ProviderID: core.ACPProviderID, ModelID: "m"}); reason != "antigravity_not_allowed" {
		t.Fatalf("ACP fallback without an interactive grant: %q", reason)
	}
}

func TestPausedCoordinatorDoesNotSwitchModelOrAccount(t *testing.T) {
	e, s, emp, _ := fallbackFixture(t, "", "")
	ctx := t.Context()
	p, err := s.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	root := &core.Task{ID: "coordinator", ProjectID: p.ID, AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "Coordinate"}
	if err := s.CreateTask(ctx, root); err != nil {
		t.Fatal(err)
	}
	child := &core.Task{ID: "member", ParentID: root.ID, ProjectID: p.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "Implement"}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	j := &job{ctx: ctx}
	failure := &piruntime.Failure{Source: "model", Code: "quota"}
	if e.fallbackAfter(ctx, j, root, p, emp, "run", failure, true) == nil {
		t.Fatal("fixture has no eligible fallback")
	}
	if _, err := s.InterruptControl(ctx, child.ID, "", "stop"); err != nil {
		t.Fatal(err)
	}
	if e.fallbackAfter(ctx, j, root, p, emp, "run", failure, true) != nil {
		t.Fatal("model fallback after user pause")
	}
	e.opts.ACPRotateAccount = func(string, string, []string) (string, string, string, error) {
		t.Fatal("account switch invoked after user pause")
		return "", "", "", nil
	}
	if e.acpRotationAfter(ctx, j, root, &core.Employee{ProviderID: core.ACPProviderID}, "", "", failure, true) != nil {
		t.Fatal("account rotation after user pause")
	}
}

func TestModelFallbackNoticeOnlyOncePerConfirmedHistory(t *testing.T) {
	e, _, root, j := planFixture(t)
	j.fallback = &modelFallback{FromProvider: core.ACPProviderID, ToProvider: "pi"}
	plan := sessionPlan{kind: sessionDelegated, id: "continued", marker: sessionMarker{TaskID: root.ID}}
	const delta = "DELIVERY_UPDATE\nLATEST_STEER"
	for _, tc := range []struct{ accepted, fresh, wantNotice bool }{{false, false, true}, {true, false, false}, {true, true, true}} {
		j.fallback.accepted = tc.accepted
		a := attemptRun{e: e, j: j, t: root, plan: plan, leaderTurn: true, effective: &piruntime.EffectiveSettings{SessionID: plan.id}, briefEnd: len("DELIVERY_UPDATE")}
		if tc.fresh {
			a.plan.kind = sessionFresh
		}
		a.prompt.full = delta
		if err := a.restoreSwitchedInputs(); err != nil || strings.Contains(a.prompt.full, "Model fallback:") != tc.wantNotice || !strings.HasSuffix(a.prompt.full, "LATEST_STEER") || strings.Count(a.prompt.full, "DELIVERY_UPDATE") != 1 {
			t.Fatal(tc, a.prompt.full, err)
		}
	}
}

func TestFallbackTurnPromptUsesHistoryWhenShared(t *testing.T) {
	e := &Engine{}
	task := &core.Task{ID: "t1"}
	j := &job{ctx: context.Background(), fallback: &modelFallback{FromProvider: "p", FromModel: "a", ToProvider: "q", ToModel: "b", Code: "quota"}}
	continued := sessionPlan{kind: sessionNewTurn, marker: sessionMarker{TaskID: "t1"}}
	if got := e.fallbackTurnPrompt(j, task, continued, false, "FULL"); strings.Contains(got, "FULL") || !strings.Contains(got, "Continue the same request from the conversation above") {
		t.Fatalf("continued history resent the request: %q", got)
	}
	for _, plan := range []sessionPlan{{kind: sessionFresh}, {kind: sessionNewTurn, marker: sessionMarker{TaskID: "older"}}} {
		if got := e.fallbackTurnPrompt(j, task, plan, false, "FULL"); !strings.HasPrefix(got, "FULL\n\nModel fallback:") {
			t.Fatalf("no shared history: %q", got)
		}
	}
	j.fallback.ToProvider = core.ACPProviderID // Antigravity keeps separate history
	if got := e.fallbackTurnPrompt(j, task, continued, false, "FULL"); !strings.HasPrefix(got, "FULL\n\n") {
		t.Fatalf("cross-runtime switch assumed shared history: %q", got)
	}
	if got := e.fallbackTurnPrompt(&job{}, task, continued, false, "FULL"); got != "FULL" {
		t.Fatal("primary attempt changed")
	}
}
