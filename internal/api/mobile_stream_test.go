package api

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

type mobileStreamWriter struct {
	*httptest.ResponseRecorder
	onFlush func(string)
}

func (w *mobileStreamWriter) Flush() { w.ResponseRecorder.Flush(); w.onFlush(w.Body.String()) }

func TestMobileStreamScopeBarriersAndReset(t *testing.T) {
	s, db, _ := newNotificationFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	a := mobileTestTask(t, db, "a", "bot_frontend")
	b := mobileTestTask(t, db, "b", "bot_reviewer")
	project := &core.Task{ID: "project", ProjectID: a.ProjectID, Title: "project", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
	notificationMust(t, db.CreateTask(ctx, project))
	notificationMust(t, db.UpdateTaskStatus(ctx, project.ID, core.TaskCompleted))
	h, err := db.MobileHistory(ctx)
	notificationMust(t, err)
	add := func(id, kind, text string) int64 {
		ev, err := db.RecordEvent(ctx, id, "run", kind, text)
		notificationMust(t, err)
		return ev.ID
	}
	add(b.ID, "text_delta", "private")
	cursor := add(a.ID, "text_delta", "already")
	bound := add(a.ID, "text_delta", "replay")
	path := "/api/mobile/events?" + mobileTestScope + "&project_updates=1&history_epoch=" + h.HistoryEpoch + "&after_id="
	for _, tc := range []struct {
		path, header, code string
		status             int
	}{{path + "0", "1", "cursor_mismatch", 400}, {path + "999999", "", "cursor_ahead", 409}, {strings.Replace(path, h.HistoryEpoch, "expired", 1) + "0", "", "history_epoch_changed", 409}} {
		r := httptest.NewRequest("GET", tc.path, nil)
		if tc.header != "" {
			r.Header.Set("Last-Event-ID", tc.header)
		}
		w := httptest.NewRecorder()
		s.handleMobileEvents(w, r)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest("GET", path+fmt.Sprint(cursor), nil).WithContext(ctx)
	r.Header.Set("Last-Event-ID", fmt.Sprint(cursor))
	r.Header.Set("Accept-Encoding", "gzip")
	step := 0
	var checkpoint int64
	w := &mobileStreamWriter{httptest.NewRecorder(), func(body string) {
		switch step {
		case 0:
			if !strings.Contains(body, "event: sync_open") {
				t.Fatal(body)
			}
			add(a.ID, "text_delta", "live")
			checkpoint = add(b.ID, "task_completed", "secret")
			step++
		case 1:
			if !strings.Contains(body, fmt.Sprintf("event: stream_ready\ndata: {\"after_id\":%d}", bound)) || strings.Contains(body, "live") {
				t.Fatal(body)
			}
			step++
		case 2:
			if !strings.Contains(body, fmt.Sprintf("event: checkpoint\ndata: {\"after_id\":%d}", checkpoint)) {
				t.Fatal(body)
			}
			notificationMust(t, db.DeleteHistory(ctx, project.ProjectID, project.ConversationID))
			step++
		case 3:
			if !strings.Contains(body, "event: sync_reset") {
				t.Fatal(body)
			}
			step++
		}
	}}
	s.handleMobileEvents(w, r)
	body := w.Body.String()
	if step != 4 || w.Header().Get("Content-Encoding") != "" || !strings.Contains(body, "event: project_update") || !strings.Contains(body, "replay") || !strings.Contains(body, "live") {
		t.Fatal(step, body)
	}
	for _, absent := range []string{"already", "private", "secret", "post-reset"} {
		if strings.Contains(body, absent) {
			t.Fatal(body)
		}
	}
}
