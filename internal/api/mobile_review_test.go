package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestMobileBatchReadDetails(t *testing.T) {
	row := mobilePreview(core.Event{Type: "tool_execution_end", Payload: `{"toolCallId":"b","toolName":"read_batch","batchComplete":1,"batchItems":2,"resultIncomplete":true,"toolItems":[{"path":"src/app.go","lines":"2-5","status":"ok","text":"SECRET"},{"path":".env","status":"error"},{"path":"a.go","status":"SECRET"}]}`})
	if !strings.Contains(row.Payload, "2-5") || !strings.Contains(row.Payload, "batchComplete") || strings.Contains(row.Payload, ".env") || strings.Contains(row.Payload, "SECRET") {
		t.Fatal(row.Payload)
	}
}

func TestMobileToolSafeFields(t *testing.T) {
	args := map[string]string{"content": "hidden-body", "env": "hidden-env", "command": "echo --token hidden-token", "path": "src/demo.go", "pattern": "*.go", "glob": "src/*", "query": "find", "title": strings.Repeat("x", 2048), "action": "edit", "url": "https://example.org", "assigned_employee_id": "bot_frontend", "offset": "1", "limit": "5"}
	payload, err := json.Marshal(map[string]any{"type": "spoof", "toolName": "edit", "toolCallId": "call", "isError": false, "outcomeUnconfirmed": true, "exitCode": 3, "outputTruncated": true, "commandTruncated": true, "summary": "Bearer hidden-summary " + strings.Repeat("a", 5000), "args": args, "changes": map[string]any{"added": 7, "removed": 4, "patch": "hidden-patch"}, "output": "hidden-output", "env": "hidden-env", "result": "hidden-result"})
	notificationMust(t, err)
	for _, kind := range []string{"tool_execution_start", "tool_execution_update", "tool_execution_end"} {
		e := mobilePreview(core.Event{ID: 5, Type: kind, Payload: string(payload)})
		if e.Type != kind || strings.Contains(e.Payload, "hidden-") || strings.Contains(e.Payload, "spoof") {
			t.Fatal(kind, "unsafe preview")
		}
		var got map[string]any
		notificationMust(t, json.Unmarshal([]byte(e.Payload), &got))
		if got["type"] != kind || got["toolName"] != "edit" || got["toolCallId"] != "call" || got["isError"] != false || got["outcomeUnconfirmed"] != true || got["exitCode"] != float64(3) || got["outputTruncated"] != true || got["commandTruncated"] != true {
			t.Fatal(kind, "missing tool metadata")
		}
		for _, k := range []string{"env", "result", "output"} {
			if _, ok := got[k]; ok {
				t.Fatal(k)
			}
		}
		changes := got["changes"].(map[string]any)
		if len(changes) != 2 || changes["added"] != float64(7) || changes["removed"] != float64(4) {
			t.Fatal(changes)
		}
		safe := got["args"].(map[string]any)
		if len(safe) != len(args)-2 || len(safe["title"].(string)) != 1024 || len(got["summary"].(string)) != 4096 || safe["command"] != "echo --token [redacted]" {
			t.Fatal(kind, "incorrect bounds or redaction")
		}
		for _, k := range []string{"path", "pattern", "glob", "query", "action", "url", "assigned_employee_id", "offset", "limit"} {
			if safe[k] != args[k] {
				t.Fatal(kind, k)
			}
		}
	}
}

func TestMobileThinkingAvailabilityMatchesDetail(t *testing.T) {
	s, db, _ := newNotificationFixture(t)
	ctx := t.Context()
	task := mobileTestTask(t, db, "detail", "bot_frontend")
	h, err := db.MobileHistory(ctx)
	notificationMust(t, err)
	for _, tc := range []struct {
		kind, text string
		available  bool
	}{{"thinking_delta", strings.Repeat("<", 45000), false}, {"reasoning_delta", strings.Repeat("&", 40000), true}, {"thinking_delta", strings.Repeat("x", 256<<10-200), false}} {
		e, err := db.RecordEvent(ctx, task.ID, "run", tc.kind, tc.text)
		notificationMust(t, err)
		projected := mobileProjection([]core.Event{*e})[0]
		var summary thinkingSummary
		notificationMust(t, json.Unmarshal([]byte(projected.Payload), &summary))
		path := fmt.Sprintf("/api/mobile/thinking?%s&task_id=detail&run_id=run&history_epoch=%s&first_event_id=%d&last_event_id=%d&after_id=0", mobileTestScope, h.HistoryEpoch, e.ID, e.ID)
		w := notifyLocal(s, "GET", path, "")
		if summary.Available != tc.available || tc.available && w.Code != 200 || !tc.available && (w.Code != 410 || !strings.Contains(w.Body.String(), "thinking_unavailable")) {
			t.Fatal(tc.kind, summary, w.Code)
		}
	}
}

func TestMobileStreamScopeRemoved(t *testing.T) {
	s, db, _ := newNotificationFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	h, err := db.MobileHistory(ctx)
	notificationMust(t, err)
	r := httptest.NewRequest("GET", "/api/mobile/events?"+strings.Replace(mobileTestScope, "bot_frontend", "bot_reviewer", 1)+"&after_id=0&history_epoch="+h.HistoryEpoch, nil).WithContext(ctx)
	w := &mobileStreamWriter{httptest.NewRecorder(), func(body string) {
		if !strings.Contains(body, "sync_reset") {
			notificationMust(t, db.DeleteEmployee(ctx, "bot_reviewer"))
		}
	}}
	s.handleMobileEvents(w, r)
	if !strings.Contains(w.Body.String(), `event: sync_reset`) || !strings.Contains(w.Body.String(), `"code":"scope_not_found"`) || !strings.Contains(w.Body.String(), `"reset":true`) {
		t.Fatal(w.Body.String())
	}
}

func TestMobileStreamRelinkAndReconnect(t *testing.T) {
	s, db, _ := newNotificationFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	source := core.Project{ID: "mobile_relink", Name: "source", Mode: core.ModeLeader, LeaderEmployeeID: "bot_leader", DefaultEmployeeID: "bot_frontend", RootPath: t.TempDir()}
	notificationMust(t, db.UpsertProject(ctx, &source))
	target, err := filepath.EvalSymlinks(t.TempDir())
	notificationMust(t, err)
	info, err := os.Stat(target)
	notificationMust(t, err)
	path := "/api/mobile/events?" + strings.Replace(mobileTestScope, "proj_botsteam", source.ID, 1) + "&after_id=0&history_epoch="
	h, err := db.MobileHistory(ctx)
	notificationMust(t, err)
	changed := false
	w := &mobileStreamWriter{httptest.NewRecorder(), func(body string) {
		if !changed && strings.Contains(body, "stream_ready") {
			changed = true
			_, err := db.RelinkProject(ctx, store.ProjectRelinkRequest{Source: source, Target: store.ProjectRelinkTarget{RootPath: target, LocalIdentity: info}, VerifyTarget: func() error { return nil }})
			notificationMust(t, err)
		}
	}}
	s.handleMobileEvents(w, httptest.NewRequest("GET", path+h.HistoryEpoch, nil).WithContext(ctx))
	body := w.Body.String()
	if strings.Count(body, "event: project_path_changed") != 1 || !strings.Contains(body, `"binding_revision":1`) || strings.Index(body, "event: sync_reset") < strings.Index(body, "event: project_path_changed") {
		t.Fatal(body)
	}
	h, err = db.MobileHistory(ctx)
	notificationMust(t, err)
	for _, rev := range []string{"0", "1"} {
		sub, stop := context.WithCancel(ctx)
		rec := &mobileStreamWriter{httptest.NewRecorder(), func(body string) {
			if strings.Contains(body, "stream_ready") {
				stop()
			}
		}}
		s.handleMobileEvents(rec, httptest.NewRequest("GET", path+h.HistoryEpoch+"&binding_revision="+rev, nil).WithContext(sub))
		stop()
		if !strings.Contains(rec.Body.String(), "stream_ready") || strings.Contains(rec.Body.String(), "project_path_changed") != (rev == "0") {
			t.Fatal(rev, rec.Body.String())
		}
	}
}
