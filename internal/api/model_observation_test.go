package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

func modelObservationBody(call int) string {
	gap := "null"
	if call > 1 {
		gap = "25"
	}
	return fmt.Sprintf(`{"call":%d,"protocol":"anthropic-messages","system_sha256":"%s","tools_sha256":"","system_bytes":12,"tools_bytes":null,"gap_ms":%s,"first_stream_event_ms":7,"requested_cache_policy":"ephemeral_5m","breakpoint_count":2,"tokens":{"input":10,"output":2,"cacheRead":30},"settled":true,"stop_reason":"stop"}`, call, strings.Repeat("a", 64), gap)
}

func TestModelObservationIdentityValidationAndLifetime(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{DataDir: t.TempDir(), Permissions: broker})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := &core.Task{ID: "observed", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "fixture"}
	if err := db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateTaskStatus(ctx, task.ID, core.TaskRunning); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRun(ctx, &core.Run{ID: "observation-run", TaskID: task.ID, EmployeeID: "bot_frontend", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	token, release := broker.Register(ctx, permissions.Run{RunID: "observation-run", TaskID: task.ID, ProjectID: task.ProjectID, EmployeeID: "bot_frontend"})
	defer release()
	send := func(method, auth, body string) *httptest.ResponseRecorder {
		r := request(method, "/api/runtime/model-observation", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+auth)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	body := strings.Replace(modelObservationBody(1), `"call":1`, `"call":1,"response_duration_ms":250,"delivery_saved_bytes":2468`, 1)
	for _, auth := range []string{srv.LoginToken(), "wrong", ""} {
		if w := send("POST", auth, body); w.Code != 401 {
			t.Fatalf("non-Run identity: %d", w.Code)
		}
	}
	if w := send("GET", token, body); w.Code != 405 {
		t.Fatal(w.Code)
	}
	bad := []string{`{}`, `null`, body + ` {}`, strings.Repeat(" ", 8193) + body, strings.Replace(body, `"call":1`, `"call":129`, 1), strings.Replace(body, `"call":1`, `"call":0`, 1), strings.Replace(body, `"gap_ms":null`, `"gap_ms":0`, 1), strings.Replace(body, `"settled":true`, `"settled":null`, 1), strings.Replace(body, `"settled":true`, `"settled":false`, 1), strings.Replace(body, `"input":10`, `"input":-1`, 1), strings.Replace(body, `"input":10`, `"input":1000000001`, 1), strings.Replace(body, `"breakpoint_count":2`, `"breakpoint_count":1025`, 1), strings.Replace(body, `"first_stream_event_ms":7`, `"first_stream_event_ms":604800001`, 1), strings.Replace(body, strings.Repeat("a", 64), strings.Repeat("A", 64), 1), strings.Replace(body, `"system_bytes":12`, `"system_bytes":null`, 1), strings.Replace(body, `"protocol":"anthropic-messages"`, `"protocol":"https://secret.invalid"`, 1), strings.Replace(body, `"ephemeral_5m"`, `"1h-secret"`, 1), strings.Replace(body, `"tokens":{`, `"tokens":{"prompt":"SECRET",`, 1)}
	for _, invalid := range []string{"0", "-1", "604800001", "0.5"} {
		bad = append(bad, strings.Replace(body, `"response_duration_ms":250`, `"response_duration_ms":`+invalid, 1))
	}
	for _, invalid := range []string{"-1", "0", "1.5", "33554433", `"SECRET"`} {
		bad = append(bad, strings.Replace(body, `"delivery_saved_bytes":2468`, `"delivery_saved_bytes":`+invalid, 1))
	}
	bad = append(bad, strings.Replace(modelObservationBody(2), `"call":2`, `"call":2,"delivery_saved_bytes":1`, 1))
	bad = append(bad, strings.Replace(body, `"output":2`, `"output":0`, 1))
	for _, field := range []string{"task_id", "run_id", "headers", "url", "prompt", "messages", "System_SHA256", "run_speed"} {
		bad = append(bad, strings.TrimSuffix(body, "}")+`,"`+field+`":"SECRET"}`)
	}
	for i, raw := range bad {
		if w := send("POST", token, raw); w.Code != 400 {
			t.Fatalf("bad[%d] accepted: %d %s", i, w.Code, w.Body.String())
		}
	}
	if w := send("POST", token, strings.Repeat(" ", 8192-len(body))+body); w.Code != 200 {
		t.Fatalf("inclusive 8 KiB boundary: %d %s", w.Code, w.Body.String())
	}
	if w := send("POST", token, body); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := send("POST", token, strings.Replace(body, `"cacheRead":30`, `"cacheRead":999`, 1)); w.Code != 200 {
		t.Fatal(w.Code)
	}
	events, _ := db.ListEvents(ctx, task.ID, 0, 100)
	if len(events) != 1 || events[0].Type != "model_observation" || events[0].RunID != "observation-run" || strings.Contains(events[0].Payload, "999") || strings.Contains(events[0].Payload, "SECRET") {
		t.Fatalf("identity/dedupe/privacy: %+v", events)
	}
	var saved map[string]any
	json.Unmarshal([]byte(events[0].Payload), &saved)
	if saved["delivery_saved_bytes"] != float64(2468) {
		t.Fatal("missing first-request delivery metric")
	}
	if _, ok := saved["tokens"].(map[string]any)["cacheWrite"]; ok {
		t.Fatal("unknown converted to zero")
	}
	// Duplicates were ignored. A missing call creates a partial sample, and
	// a delayed measured call fills the gap without averaging per-call rates.
	for _, call := range []int{3, 2} {
		b := strings.Replace(modelObservationBody(call), `"first_stream_event_ms":7`, `"response_duration_ms":2000`, 1)
		if w := send("POST", token, b); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		events, _ := db.ListEvents(ctx, task.ID, 0, 100)
		var saved struct {
			Speed core.ResponseSpeed `json:"run_speed"`
		}
		if err := json.Unmarshal([]byte(events[len(events)-1].Payload), &saved); err != nil {
			t.Fatal(err)
		}
		n := int64(len(events))
		if saved.Speed.MeasuredCalls != int(n) || saved.Speed.OutputTokens != 2*n || saved.Speed.DurationMS != 250+2000*(n-1) || saved.Speed.Partial != (call == 3) {
			t.Fatal(saved.Speed)
		}
	}
	if err := db.FinishRun(ctx, "observation-run", core.RunSettled, 0, ""); err != nil {
		t.Fatal(err)
	}
	if w := send("POST", token, modelObservationBody(2)); w.Code != 409 {
		t.Fatalf("terminal run: %d", w.Code)
	}
	cancel()
	if w := send("POST", token, body); w.Code != 401 {
		t.Fatalf("cancelled Run token: %d", w.Code)
	}
}

func TestModelObservationBoundedOutOfOrderConcurrentAndRunIsolation(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{DataDir: t.TempDir(), Permissions: broker})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tokens := make([]string, 2)
	for i := range tokens {
		id := fmt.Sprintf("observation-%d", i)
		if err := db.CreateTask(ctx, &core.Task{ID: id, ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: id}); err != nil {
			t.Fatal(err)
		}
		if err := db.UpdateTaskStatus(ctx, id, core.TaskRunning); err != nil {
			t.Fatal(err)
		}
		if err := db.CreateRun(ctx, &core.Run{ID: id, TaskID: id, EmployeeID: "bot_frontend", Status: core.RunRunning}); err != nil {
			t.Fatal(err)
		}
		token, release := broker.Register(ctx, permissions.Run{RunID: id, TaskID: id, ProjectID: "proj_botsteam"})
		defer release()
		tokens[i] = token
	}
	send := func(token, body string) int {
		r := request("POST", "/api/runtime/model-observation", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w.Code
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code := send(tokens[0], modelObservationBody(128)); code != 200 {
				t.Errorf("concurrent POST %d", code)
			}
		}()
	}
	wg.Wait()
	for call := 127; call >= 1; call-- {
		if code := send(tokens[0], modelObservationBody(call)); code != 200 {
			t.Fatal(call, code)
		}
	}
	if code := send(tokens[0], modelObservationBody(129)); code != 400 {
		t.Fatal("overflow", code)
	}
	partial := strings.Replace(modelObservationBody(1), `"tokens":{"input":10,"output":2,"cacheRead":30},"settled":true,"stop_reason":"stop"`, `"tokens":{},"settled":false,"stop_reason":"unknown"`, 1)
	if code := send(tokens[1], partial); code != 200 {
		t.Fatal("partial", code)
	}
	if code := send(tokens[1], modelObservationBody(1)); code != 200 {
		t.Fatal(code)
	}
	for i, want := range []int{128, 1} {
		events, _ := db.ListEvents(ctx, fmt.Sprintf("observation-%d", i), 0, 200)
		if len(events) != want {
			t.Fatalf("run %d records=%d want %d", i, len(events), want)
		}
		for _, event := range events {
			if event.Type != "model_observation" {
				t.Fatal("modified accounting", event.Type)
			}
		}
		if i == 1 && strings.Contains(events[0].Payload, `"input"`) {
			t.Fatal("partial overwritten")
		}
	}
	if err := db.CreateRun(ctx, &core.Run{ID: "observation-retry", TaskID: "observation-0", EmployeeID: "bot_frontend", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	retry, releaseRetry := broker.Register(ctx, permissions.Run{RunID: "observation-retry", TaskID: "observation-0", ProjectID: "proj_botsteam"})
	defer releaseRetry()
	if code := send(tokens[0], modelObservationBody(1)); code != 409 {
		t.Fatal("superseded Run", code)
	}
	if code := send(retry, modelObservationBody(1)); code != 200 {
		t.Fatal("same-task retry", code)
	}
	retryEvents, _ := db.ListEvents(ctx, "observation-0", 0, 200)
	if len(retryEvents) != 129 || retryEvents[128].RunID != "observation-retry" {
		t.Fatal("Run ledger crossed retry boundary")
	}
	if err := db.UpdateTaskStatus(ctx, "observation-1", core.TaskCancelled); err != nil {
		t.Fatal(err)
	}
	if code := send(tokens[1], modelObservationBody(2)); code != 409 {
		t.Fatal("cancelled task", code)
	}
	unknown, release := broker.Register(ctx, permissions.Run{RunID: "missing", TaskID: "observation-0", ProjectID: "proj_botsteam"})
	defer release()
	if code := send(unknown, modelObservationBody(1)); code != 409 {
		t.Fatal("forged run snapshot", code)
	}
}
