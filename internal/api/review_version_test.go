package api

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

func TestReviewVersionPatchJournal(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "history.db"))
	must(err)
	defer db.Close()
	s := &Server{store: db}
	s.services.DataDir = t.TempDir()
	run := permissions.Run{ProjectID: "proj_botsteam", TaskID: "review", RunID: "run", EmployeeID: "bot_frontend"}
	project, err := db.GetProject(ctx, run.ProjectID)
	must(err)
	project.RootPath = t.TempDir()
	must(db.UpsertProject(ctx, project))
	must(db.CreateTask(ctx, &core.Task{ID: run.TaskID, ProjectID: run.ProjectID, Title: "review", AssignedEmployeeID: run.EmployeeID, Mode: core.ModeDirect}))
	must(db.CreateRun(ctx, &core.Run{ID: run.RunID, TaskID: run.TaskID, EmployeeID: run.EmployeeID, Status: core.RunRunning}))
	event := func(id string) {
		t.Helper()
		_, err := db.RecordEvent(ctx, run.TaskID, run.RunID, "tool_execution_end", `{"toolName":"edit","toolCallId":"`+id+`","args":{"path":"file.txt"},"changes":{"added":1,"removed":1}}`)
		must(err)
	}
	version := func() string {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/tasks/review/review", nil)
		req.SetPathValue("id", run.TaskID)
		w := httptest.NewRecorder()
		s.handleTurnReview(w, req)
		if w.Code != 200 || strings.Contains(w.Body.String(), "private content") {
			t.Fatal(w.Code, w.Body.String())
		}
		var out turnReview
		must(json.Unmarshal(w.Body.Bytes(), &out))
		if len(out.Files) != 1 || out.Files[0].Baseline != "write_patch" {
			t.Fatal(out)
		}
		v := out.Files[0].ReviewVersion
		if v == "" && strings.Contains(w.Body.String(), `"review_version"`) {
			t.Fatal("unavailable version must be omitted")
		}
		return v
	}
	patch := newTurnPatch("edit", run, "file.txt", "old\n", "private content\n", true)
	observeFileLines("old\n", "private content\n", &patch)
	event("first")
	if version() != "" {
		t.Fatal("missing journal")
	}
	save := func(p turnPatch) { t.Helper(); s.services.DataDir = t.TempDir(); s.saveTurnPatch(run, "file.txt", p) }
	save(patch)
	first := version()
	if len(first) != 64 || first != version() {
		t.Fatalf("unstable version %q", first)
	}
	patch.Lines[0].Text = "other private content\n"
	save(patch)
	changed := version()
	if len(changed) != 64 || changed == first {
		t.Fatal("same line counts masked a changed receipt")
	}
	for _, reason := range []string{"limit", "private", "expired", "acp", "partial"} {
		p := patch
		switch reason {
		case "expired":
			p.At = time.Now().Add(-patchTTL - time.Second)
		case "acp":
			p.Source = "acp"
		case "partial":
			p.Lines = p.Lines[:1]
		default:
			p.omit(reason)
		}
		save(p)
		if version() != "" {
			t.Fatal("version issued for", reason)
		}
	}
	save(patch)
	s.observeWrite(run, "edit", "file.txt", "private content\n", "another\n", true, true)
	if version() != "" {
		t.Fatal("unmatched receipt accepted")
	}
	event("second")
	if v := version(); len(v) != 64 || v == changed {
		t.Fatal("second write not included", v)
	}
	_, err = db.RecordEvent(ctx, run.TaskID, run.RunID, "tool_execution_start", `{"toolName":"edit","toolCallId":"missing","args":{"path":"file.txt"}}`)
	must(err)
	if version() != "" {
		t.Fatal("unfinished edit retained a version")
	}
	event("missing")
	if version() != "" {
		t.Fatal("missing final receipt accepted")
	}
}

func TestReviewVersionSnapshotModePathAndAvailability(t *testing.T) {
	oid := strings.Repeat("a", 40)
	sizes := map[string]int64{oid: 1}
	blob := gitref.ReviewBlob{Exists: true, Mode: "100644", OID: oid}
	c := gitref.ReviewChange{ChangeSummary: gitref.ChangeSummary{Path: "file"}, Before: blob, After: blob}
	c.After.Mode = "100755"
	a := snapshotReviewVersion(c, sizes)
	c.Before, c.After = c.After, c.Before
	b := snapshotReviewVersion(c, sizes)
	c.Path = "other"
	if a == "" || b == "" || a == b || snapshotReviewVersion(c, sizes) == b || snapshotReviewVersion(c, nil) != "" {
		t.Fatal("metadata not bound to path, mode and available blobs")
	}
}
