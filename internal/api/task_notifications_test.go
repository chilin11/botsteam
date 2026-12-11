package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"botsteam/internal/store"
)

// Exercise route installation directly, independently of composition-root wiring.
func TestTaskNotificationsRoute(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "notifications.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.InitTaskNotifications(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := &Server{store: db, mux: http.NewServeMux()}
	s.registerTaskNotificationRoutes()
	for _, tc := range []struct {
		path string
		code int
	}{
		{"/api/task-notifications", 200},
		{"/api/task-notifications?cursor=oops", 400},
		{"/api/task-notifications?project_id=current", 400},
		{"/api/task-notifications?cursor=&cursor=", 400},
	} {
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != tc.code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
		if w.Code == 200 {
			var page store.TaskNotificationPage
			if json.Unmarshal(w.Body.Bytes(), &page) != nil || !page.Reset || len(page.Items) != 0 || page.Cursor == "" {
				t.Fatal(w.Body.String())
			}
		}
	}
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/task-notifications", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatal(w.Code)
	}
}
