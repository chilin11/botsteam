package api

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/runlog"
	"botsteam/internal/store"
)

func TestRunLogCommandJobRuntime(t *testing.T) {
	if !engine.LocalBashCommandJobsAvailable() {
		t.Skip("POSIX Bash required")
	}
	s, b, root := newWiredAPI(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	task := &core.Task{ID: "log-task", ProjectID: "proj_botsteam", Mode: core.ModeDirect, Channel: core.ChannelDirect, AssignedEmployeeID: "bot_frontend", Title: "Log"}
	must(s.store.CreateTask(ctx, task))
	must(s.store.UpdateTaskStatus(ctx, task.ID, core.TaskRunning))
	run := permissions.Run{RunID: "log-run", TaskID: task.ID, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Root: root, Context: ctx}
	must(s.store.CreateRun(ctx, &core.Run{ID: run.RunID, TaskID: run.TaskID, EmployeeID: run.EmployeeID, Status: core.RunRunning}))
	must(b.SetPolicy(permissions.Policy{ProjectID: task.ProjectID, Root: root, Capabilities: []string{"shell"}}))
	token, done := b.Register(ctx, run)
	defer done()
	cmd := `for ((i=1;i<=5000;i++)); do if ((i==3000)); then printf 'AssertionError: middle failure\n'; else printf '%0105d\n' "$i"; fi; done; exit 3`
	raw, _ := json.Marshal(map[string]any{"name": "bash", "call_id": "call", "args": map[string]string{"command": cmd}})
	w := wiredRuntimeRequest(s, token, "command-job", string(raw))
	var receipt struct {
		runlog.Report
		Job  string `json:"job_id"`
		Exit int    `json:"exit_code"`
	}
	must(json.Unmarshal(w.Body.Bytes(), &receipt))
	if w.Code != 200 || receipt.Exit != 3 || receipt.Bytes < 500<<10 || !receipt.Truncated || !receipt.Complete || !strings.HasPrefix(receipt.LogRef, runlog.Prefix) || strings.Count(receipt.Output, "AssertionError: middle failure") != 1 || w.Body.Len() > runlog.SummaryLimit {
		t.Fatal(w.Code, receipt.Exit, receipt.Bytes, receipt.Truncated, receipt.Complete, w.Body.Len())
	}
	job, err := s.store.CommandJobForTask(ctx, task.ID, receipt.Job)
	must(err)
	if len(job.Tail.Output) > store.CommandJobTailLimit || !job.Tail.Truncated || strings.Contains(job.Tail.Output, "AssertionError") || strings.Contains(job.Tail.Output, runlog.Prefix) {
		t.Fatal("SQLite tail replaced by summary")
	}
	read := func(auth permissions.Run, tool string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"name":%q,"call_id":"lookup","args":{"path":%q,"offset":3000,"limit":1,"pattern":"AssertionError","glob":"","context":0}}`, tool, receipt.LogRef)
		out := httptest.NewRecorder()
		request := httptest.NewRequest("POST", "/api/runtime/run-log", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		s.ServeRuntimeRunLog(ctx, out, request, auth)
		return out
	}
	for _, tool := range []string{"grep", "read"} {
		if got := read(run, tool); got.Code != 200 || !strings.Contains(got.Body.String(), "middle failure") {
			t.Fatal(tool, got.Code, got.Body.String())
		}
	}
	restricted := run
	restricted.ToolCapabilities = []string{"shell"}
	if read(restricted, "grep").Code != 403 || read(run, "write").Code != 403 {
		t.Fatal("file authority widened")
	}
	other := run
	other.RunID = "other"
	otherToken, release := b.Register(ctx, other)
	defer release()
	wait := fmt.Sprintf(`{"name":"task_wait","call_id":"wait","args":{"job_id":%q}}`, receipt.Job)
	if got := wiredRuntimeRequest(s, otherToken, "command-job", wait); got.Code != 200 || strings.Contains(got.Body.String(), runlog.Prefix) {
		t.Fatal("later Run inherited handle", got.Code)
	}
	if read(other, "read").Code != 403 {
		t.Fatal("cross-Run read")
	}
	done()
	if read(run, "read").Code != 403 {
		t.Fatal("broker cleanup did not deny lookup")
	}
	must(s.engine.RevokeRunLogs(run.RunID))
	logs := s.engine.CommandJobs().RunLogManager(s.services.DataDir)
	if logs.Origin(logOwner(run, task), receipt.LogRef) != "" {
		t.Fatal("engine cleanup retained reference")
	}
	if read(run, "read").Code != 403 {
		t.Fatal("revoked handle still readable")
	}
}
