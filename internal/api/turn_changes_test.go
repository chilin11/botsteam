package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"botsteam/internal/core"
)

func TestTurnChangesSummarizesDurableChildDeliveries(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	parent := &core.Task{ID: "turn", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Title: "Turn", Mode: core.ModeLeader}
	if err := db.CreateTask(ctx, parent); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"api", "page"} {
		child := &core.Task{ID: id, ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Title: id, Mode: core.ModeDirect}
		if err := db.CreateTask(ctx, child); err != nil {
			t.Fatal(err)
		}
	}
	observed := &core.HandoffContract{SourceTaskID: "api", SourceEmployeeID: "bot_frontend", Summary: "done", ChangedFiles: []string{"server/api.go"}, TestEvidence: "Engine observed successful write/edit of the listed changed_files. Shell commands ran; any file effects from shell are not tracked."}
	if err := db.FinalizeTask(ctx, "api", "", core.TaskCompleted, core.RunSettled, "done", "", observed); err != nil {
		t.Fatal(err)
	}
	if err := db.FinalizeTask(ctx, "page", "", core.TaskFailed, core.RunFailed, "boom", "boom", nil); err != nil {
		t.Fatal(err)
	}
	other := &core.Task{ID: "other", ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Title: "Unrelated", Mode: core.ModeDirect}
	if err := db.CreateTask(ctx, other); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request(http.MethodGet, "/api/tasks/turn/changes", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		TaskID    string `json:"task_id"`
		ProjectID string `json:"project_id"`
		Members   []struct {
			TaskID       string   `json:"task_id"`
			Status       string   `json:"status"`
			Revision     int      `json:"revision"`
			ChangedFiles []string `json:"changed_files"`
			Observed     bool     `json:"observed"`
			Shell        bool     `json:"shell"`
		} `json:"members"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.TaskID != "turn" || body.ProjectID != "proj_botsteam" || len(body.Members) != 2 {
		t.Fatalf("unexpected turn summary: %+v", body)
	}
	api, page := body.Members[0], body.Members[1]
	if api.TaskID != "api" || api.Revision != 1 || len(api.ChangedFiles) != 1 || api.ChangedFiles[0] != "server/api.go" || !api.Observed || !api.Shell {
		t.Fatalf("observed delivery not reported: %+v", api)
	}
	if page.TaskID != "page" || page.Status != "failed" || page.ChangedFiles == nil || len(page.ChangedFiles) != 0 || page.Observed {
		t.Fatalf("member without delivery must be explicit and empty: %+v", page)
	}

	w = httptest.NewRecorder()
	srv.ServeHTTP(w, request(http.MethodGet, "/api/tasks/missing/changes", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing parent returned %d", w.Code)
	}
}
