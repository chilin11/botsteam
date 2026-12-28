package api_test

import (
	"encoding/json"
	"strings"
	"testing"

	"botsteam/internal/store"
)

func TestStorageLocalAPI(t *testing.T) {
	srv, m, local := remoteFixture(t)
	view := enableRemote(t, m)
	cookie, csrf := loginRemote(t, srv, view.Token)
	for _, tc := range []struct{ method, path, body string }{{"GET", "/api/storage", ""}, {"POST", "/api/storage/prune", "{}"}, {"PUT", "/api/storage/settings", `{"auto_prune":true}`}} {
		r := remoteRequest(tc.method, tc.path, tc.body)
		r.AddCookie(cookie)
		r.Header.Set("X-Botsteam-CSRF", csrf)
		if w := serve(srv, r); w.Code != 403 {
			t.Fatalf("remote access %s: %d", tc.path, w.Code)
		}
		r = local(tc.method, tc.path, strings.NewReader(tc.body))
		r.Header.Del("Authorization")
		if w := serve(srv, r); w.Code != 401 {
			t.Fatalf("unauthenticated %s: %d", tc.path, w.Code)
		}
		if tc.method != "GET" {
			session := serve(srv, local("POST", "/api/session", nil))
			r.AddCookie(session.Result().Cookies()[0])
			if w := serve(srv, r); w.Code != 403 {
				t.Fatalf("missing CSRF %s: %d", tc.path, w.Code)
			}
		}
	}
	get := func() store.StorageStatus {
		t.Helper()
		w := serve(srv, local("GET", "/api/storage", nil))
		var status store.StorageStatus
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil {
			t.Fatalf("status: %d %s", w.Code, w.Body)
		}
		return status
	}
	if st := get(); st.AutoPrune || st.LastPrune != nil || st.AutoThresholdBytes != 512<<20 || st.DBBytes <= 0 {
		t.Fatal(st)
	}
	for _, body := range []string{`{}`, `null`, `{"auto_prune":null}`, `{"auto_prune":"true"}`, `{"auto_prune":true,"days":0}`, `{"auto_prune":true}{}`} {
		if w := serve(srv, local("PUT", "/api/storage/settings", strings.NewReader(body))); w.Code != 400 {
			t.Fatal(w.Code, body)
		}
	}
	if w := serve(srv, local("PUT", "/api/storage/settings", strings.NewReader(`{"auto_prune":true}`))); w.Code != 200 || !get().AutoPrune {
		t.Fatal(w.Code, w.Body)
	}
	if w := serve(srv, local("POST", "/api/storage/prune", strings.NewReader(`{"force":true}`))); w.Code != 400 {
		t.Fatal(w.Code)
	}
	w := serve(srv, local("POST", "/api/storage/prune", strings.NewReader(`{}`)))
	var result store.StorageResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Automatic || result.At.IsZero() {
		t.Fatal(w.Code, w.Body)
	}
	if st := get(); st.LastPrune == nil || *st.LastPrune != result {
		t.Fatal(st)
	}
}
