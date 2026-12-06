package acp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/remoteaccess"
	"botsteam/internal/store"
)

// Each simulated phone pairs, logs in and uses the same signed cookie + CSRF
// request as the Android app. No interactive-task marker is injected by tests.
func acpRemoteSubmitter(t *testing.T, app http.Handler, m *remoteaccess.Manager, project, employee string, lan bool) func(engine.SubmitTaskRequest) *core.Task {
	t.Helper()
	https := "https://bots.example.test"
	enabled := true
	view, err := m.Configure(m.View().Revision, &enabled, &https, false)
	if err != nil {
		t.Fatal(err)
	}
	if lan {
		if _, err = m.ConfigureLAN(view.Revision, true); err != nil {
			t.Fatal(err)
		}
	}
	host, origin, peer := "bots.example.test", https, "127.0.0.1:12345"
	if lan {
		host, peer = "192.168.1.2:8099", "192.168.1.10:12345"
		origin = "http://" + host
	}
	offer, err := m.OpenPairing("Fixture Mac", origin)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := m.Redeem(offer.Code, "Fixture phone")
	if err != nil {
		t.Fatal(err)
	}
	request := func(path string, v any, headers map[string]string, cookie *http.Cookie) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(v)
		r := httptest.NewRequest("POST", path, bytes.NewReader(raw))
		r.Host, r.RemoteAddr = host, peer
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		if !lan {
			r.Header.Set("X-Forwarded-Proto", "https")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		for k, val := range headers {
			r.Header.Set(k, val)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	direct := engine.SubmitTaskRequest{ProjectID: project, AssignedEmployeeID: employee, Mode: core.ModeDirect, Title: "Do not start"}
	if w := request("/api/tasks", direct, nil, nil); w.Code != 401 {
		t.Fatalf("unauthed task: %d %s", w.Code, w.Body.String())
	}
	if !lan {
		if w := request("/api/tasks", direct, map[string]string{"Authorization": "Bearer " + view.Token}, nil); w.Code != 400 || !strings.Contains(w.Body.String(), core.ErrACPSolo.Error()) {
			t.Fatalf("raw bearer task: %d %s", w.Code, w.Body.String())
		}
	}
	w := request("/api/remote-access/login", map[string]string{"token": token}, nil, nil)
	cookies := w.Result().Cookies()
	var session struct {
		CSRF string `json:"csrf"`
	}
	if w.Code != 200 || len(cookies) != 1 || cookies[0].Secure == lan || json.Unmarshal(w.Body.Bytes(), &session) != nil || session.CSRF == "" {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	if w := request("/api/tasks", direct, nil, cookies[0]); w.Code != 403 {
		t.Fatalf("missing CSRF: %d %s", w.Code, w.Body.String())
	}
	headers := map[string]string{"X-Botsteam-CSRF": session.CSRF}
	for _, path := range []string{"/api/antigravity/login", "/api/antigravity/install", "/api/runtime/tool"} {
		if w := request(path, nil, headers, cookies[0]); w.Code != 403 {
			t.Fatalf("management exposed at %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	return func(req engine.SubmitTaskRequest) *core.Task {
		t.Helper()
		w := request("/api/tasks", req, headers, cookies[0])
		var task core.Task
		if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &task) != nil || task.ID == "" {
			t.Fatalf("interactive task: %d %s", w.Code, w.Body.String())
		}
		return &task
	}
}

func assertACPCompleted(t *testing.T, ctx context.Context, s *store.Store, id string) {
	t.Helper()
	for ctx.Err() == nil {
		row, err := s.GetTask(ctx, id)
		if err != nil || row == nil {
			t.Fatal(id, err)
		}
		if store.Terminal(row.Status) {
			if row.Status != core.TaskCompleted || !strings.Contains(row.ResultSummary, "Done: yes |") {
				t.Fatalf("direct chat %s: %s", row.Status, row.ResultSummary)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(ctx.Err())
}
