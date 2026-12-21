package api_test

import (
	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEventWakeLivePagesAndMissedSignal(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprint(fallback), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.db")
			db, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			writer := db
			if fallback {
				writer, err = store.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer writer.Close()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			task := &core.Task{ID: "live", ProjectID: "proj_botsteam", Title: "live", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
			if err = db.CreateTask(ctx, task); err != nil {
				t.Fatal(err)
			}
			s := api.NewServer(db, nil, nil)
			req := httptest.NewRequestWithContext(ctx, "GET", "/api/events?project_id="+task.ProjectID, nil)
			req.RemoteAddr = "127.0.0.1:12345"
			req.Host = "127.0.0.1:8099"
			req.Header.Set("Authorization", "Bearer "+s.LoginToken())
			ready := make(chan struct{})
			done := make(chan error, 1)
			n := 405
			if fallback {
				n = 1
			}
			go func() {
				select {
				case <-ready:
				case <-ctx.Done():
					done <- ctx.Err()
					return
				}
				time.Sleep(80 * time.Millisecond)
				for i := 1; i <= n; i++ {
					if _, err := writer.RecordEvent(ctx, task.ID, "r", "text_delta", fmt.Sprintf("live-%04d", i)); err != nil {
						done <- err
						return
					}
				}
				done <- nil
			}()
			w := &replayRecorder{ResponseRecorder: httptest.NewRecorder()}
			started := time.Now()
			sent := false
			w.onFlush = func() {
				body := w.Body.String()
				if !sent && strings.Contains(body, "event: stream_ready") {
					sent = true
					close(ready)
				}
				if strings.Contains(body, fmt.Sprintf("live-%04d", n)) {
					cancel()
				}
			}
			s.ServeHTTP(w, req)
			elapsed := time.Since(started)
			cancel()
			if err = <-done; err != nil {
				t.Fatal(err, w.Code)
			}
			body := w.Body.String()
			if strings.Count(body, "event: stream_ready") != 1 || strings.Count(body, "\nid: ") != n || (fallback && elapsed < 1500*time.Millisecond) || (!fallback && elapsed >= 2*time.Second) {
				t.Fatal(elapsed, w.Code, strings.Count(body, "\nid: "))
			}
			for i := 1; i <= n; i++ {
				_, rest, ok := strings.Cut(body, fmt.Sprintf("\nid: %d\n", i))
				if !ok {
					t.Fatal(i)
				}
				body = rest
			}
		})
	}
}

func TestPermissionExpiredReplayAfterBrokerRefresh(t *testing.T) {
	s, db, request := setupTestServer(t)
	defer db.Close()
	ctx := t.Context()
	task := &core.Task{ID: "expired", ProjectID: "proj_botsteam", Title: "expired", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
	if err := db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	b := permissions.New(15*time.Millisecond, func(r permissions.Request) {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.RecordEvent(ctx, r.TaskID, r.RunID, "permission_"+r.Status, string(raw)); err != nil {
			t.Fatal(err)
		}
	})
	s.ConfigureServices(api.Services{Permissions: b})
	r := permissions.Run{RunID: "r", TaskID: task.ID, ProjectID: task.ProjectID, Root: t.TempDir()}
	_, cleanup := b.Register(ctx, r)
	defer cleanup()
	if b.Ask(ctx, r, "shell", "echo ok", "") == nil {
		t.Fatal("expired allowed")
	}
	id := b.List(task.ProjectID)[0].ID
	if w := serve(s, request("POST", "/api/permissions/"+id+"/resolve", strings.NewReader(`{"allow":true,"scope":"run"}`))); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	s.ConfigureServices(api.Services{Permissions: permissions.New(0, nil)})
	stream, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	w := &replayRecorder{ResponseRecorder: httptest.NewRecorder()}
	w.onFlush = func() {
		if strings.Contains(w.Body.String(), "event: stream_ready") {
			cancel()
		}
	}
	s.ServeHTTP(w, request("GET", "/api/events?project_id="+task.ProjectID, nil).WithContext(stream))
	body := w.Body.String()
	if strings.Count(body, "permission_expired") != 1 || strings.Count(body, id) != 2 || !strings.Contains(body, "expires_at") {
		t.Fatal(body)
	}
}

func TestEventWakeReconnectProjectUpdatePrivacy(t *testing.T) {
	s, db, request := setupTestServer(t)
	defer db.Close()
	ctx := t.Context()
	const project = "proj_botsteam"
	tasks := make([]*core.Task, 2)
	for i, id := range []string{"visible", "hidden"} {
		c, err := db.CreateConversation(ctx, project, id)
		if err != nil {
			t.Fatal(err)
		}
		tasks[i] = &core.Task{ID: id, Title: id, Mode: core.ModeDirect, ProjectID: project, ConversationID: c.ID, AssignedEmployeeID: "bot_frontend"}
		if err = db.CreateTask(ctx, tasks[i]); err != nil {
			t.Fatal(err)
		}
	}
	add := func(i int, payload string) int64 {
		t.Helper()
		ev, err := db.RecordEvent(ctx, tasks[i].ID, "run", "task_completed", payload)
		if err != nil {
			t.Fatal(err)
		}
		return ev.ID
	}
	cursor := add(0, "prior")
	add(1, "hidden-history")
	add(0, "fresh")
	stream, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req := request("GET", "/api/events?project_id="+project+"&conversation_id="+tasks[0].ConversationID+"&project_updates=1&after_id=-1", nil).WithContext(stream)
	req.Header.Set("Last-Event-ID", fmt.Sprint(cursor))
	w := &replayRecorder{ResponseRecorder: httptest.NewRecorder()}
	sent := false
	w.onFlush = func() {
		body := w.Body.String()
		if !sent && strings.Contains(body, "event: stream_ready") {
			sent = true
			for i := 0; i < 201; i++ {
				add(1, "hidden-live")
			}
			add(0, "after-pages")
		}
		if strings.Contains(body, "after-pages") {
			cancel()
		}
	}
	s.ServeHTTP(w, req)
	body := w.Body.String()
	if strings.Contains(body, "hidden") || strings.Contains(body, "prior") || !strings.Contains(body, "fresh") || strings.Count(body, "\nid: ") != 2 || strings.Count(body, "event: project_update\ndata: {}") != 2 || !strings.Contains(body, "after-pages") {
		t.Fatal(body)
	}
}
