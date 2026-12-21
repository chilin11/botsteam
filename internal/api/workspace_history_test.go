//go:build darwin || linux

package api

import (
	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceSealedHistoryOnly(t *testing.T) {
	for _, mode := range []string{"shared", "removed"} {
		t.Run(mode, func(t *testing.T) {
			f := workspaceTest(t, true)
			f.create()
			ctx := t.Context()
			wt := *f.restoreFixture
			wt.root = f.b.CanonicalRoot
			task := &core.Task{ID: "restore-task", ProjectID: f.project, ConversationID: f.conv, AssignedEmployeeID: "bot_frontend", Title: "bound", Mode: core.ModeDirect}
			f.must(f.db.CreateTask(ctx, task))
			wt.snapshot("before")
			wt.put("app.txt", "historical-only\n")
			wt.snapshot("after")
			f.must(f.db.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted))
			if mode == "shared" {
				f.send("switch", map[string]any{"mode": "shared", "request_id": "switch", "expected_selection_revision": 1, "binding_id": f.b.ID, "generation": 1}, 200)
			} else {
				f.send("finish", f.confirm(f.preview("discard", "")), 200)
				if _, err := os.Stat(filepath.Join(wt.root, "app.txt")); !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}
			f.put("app.txt", "MAIN-LIVE\n")
			f.put("leak.txt", "never list me")
			q := "?project_id=" + f.project + "&task_id=" + task.ID
			get := func(path string, status int) map[string]any {
				return f.call("GET", path, f.s.LoginToken(), false, nil, status)
			}
			diff := get("/api/diff"+q+"&source=turn&path=app.txt", 200)
			if diff["baseline"] != "turn_snapshot" || !strings.Contains(jsonString(diff), "historical-only") || strings.Contains(jsonString(diff), "MAIN-LIVE") {
				t.Fatal(diff)
			}
			ov := get("/api/diff/sources"+q, 200)
			if ov["has_turn_ref"] != true || len(ov["turn_changes"].([]any)) != 1 || len(ov["uncommitted"].([]any)) != 0 || strings.Contains(jsonString(ov), "leak.txt") {
				t.Fatal(ov)
			}
			get("/api/file"+q+"&path=app.txt", 400)
			get("/api/diff"+q+"&source=turn&path=app.txt&binding_id=other&generation=1&selection_revision=1", 409)
			f.git("update-ref", "-d", gitref.RefPrefix+task.ID+"/after")
			get("/api/diff"+q+"&source=turn&path=app.txt", 409)
			get("/api/diff/sources"+q, 409)
		})
	}
}
