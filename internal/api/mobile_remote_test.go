package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMobileRemoteSessionAndRevocation(t *testing.T) {
	srv, m, _ := remoteFixture(t)
	view := enableRemote(t, m)
	cookie, _ := loginRemote(t, srv, view.Token)
	r := remoteRequest("GET", "/api/session", "")
	r.AddCookie(cookie)
	r.Header.Set("Accept-Encoding", "gzip")
	w := serve(srv, r)
	var session struct {
		Mobile struct {
			Epoch string `json:"history_epoch"`
		} `json:"mobile_sync"`
	}
	if json.Unmarshal(w.Body.Bytes(), &session) != nil || session.Mobile.Epoch == "" || w.Header().Get("Content-Encoding") != "" {
		t.Fatal(w.Code)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	r = remoteRequest("GET", "/api/mobile/events?v=1&project_id=proj_botsteam&channel=direct&conversation_id=&direct_employee_id=bot_frontend&history_epoch="+session.Mobile.Epoch+"&after_id=0", "").WithContext(ctx)
	r.AddCookie(cookie)
	recorder := &streamRecorder{ResponseRecorder: httptest.NewRecorder(), ready: make(chan struct{}, 2)}
	done := make(chan struct{})
	go func() { srv.ServeHTTP(recorder, r); close(done) }()
	for range 2 {
		select {
		case <-recorder.ready:
		case <-done:
			t.Fatal(recorder.Code, recorder.Body.String())
		case <-ctx.Done():
			t.Fatal("stream not ready")
		}
	}
	if _, err := m.Update(view.Revision, nil, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("mobile stream not revoked")
	}
}
