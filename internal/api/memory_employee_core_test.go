package api_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

const employeeCorePath = "/api/projects/proj_botsteam/employees/bot_frontend/memory-core"
const employeeCoreAlias = "/api/projects/proj_botsteam/memory-employee-core?employee_id=bot_frontend"

func memoryAPI(t *testing.T) (*store.Store, func(method, path, body string, status int) string) {
	t.Helper()
	srv, s, req := setupTestServer(t)
	t.Cleanup(func() { _ = s.Close() })
	return s, func(method, path, body string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req(method, path, strings.NewReader(body)))
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || !json.Valid(w.Body.Bytes()) {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
}
func memoryObject(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(raw, err)
	}
	return out
}

func TestEmployeeCoreStatusHTTP(t *testing.T) {
	s, call := memoryAPI(t)
	ctx := t.Context()
	project, err := s.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	project.RootPath = t.TempDir()
	if err := s.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	task := core.Task{ID: "reader", ProjectID: project.ID, AssignedEmployeeID: "bot_frontend", Title: "test", Mode: core.ModeDirect}
	peer := task
	peer.ID, peer.AssignedEmployeeID = "peer", "bot_reviewer"
	for _, owner := range []*core.Task{&task, &peer} {
		if err := s.CreateTask(ctx, owner); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateRun(ctx, &core.Run{ID: "run-" + owner.ID, TaskID: owner.ID, EmployeeID: owner.AssignedEmployeeID, Status: core.RunRunning}); err != nil {
			t.Fatal(err)
		}
	}
	saved := memoryObject(t, call("POST", "/api/memories", `{"project_id":"proj_botsteam","scope":"employee","employee_id":"bot_frontend","pin_tier":"summary","title":"note","summary":"Check docs/missing.md first.","content":"PRIVATE_BODY"}`, 201))
	id := saved["id"].(string)
	raw := call("GET", employeeCorePath, "", 200)
	if raw != call("GET", employeeCoreAlias, "", 200) || !strings.Contains(raw, `"last_boundary":null`) || strings.Contains(raw, "PRIVATE_BODY") || !strings.Contains(raw, `"missing_paths":["docs/missing.md"]`) {
		t.Fatal(raw)
	}
	var status store.EmployeeCoreStatus
	if err := json.Unmarshal([]byte(raw), &status); err != nil || status.Counts.Total != 1 || status.Counts.Summary != 1 || status.Limits.Total != 12 || status.Limits.Title != 8 || status.Limits.Summary != 4 || status.BudgetBytes != 1024 || !status.Policy.Defaulted || status.Items[0].Delivery != "unknown" || status.Items[0].EffectiveSummary != saved["summary"] {
		t.Fatal(err, raw)
	}
	for _, path := range []string{employeeCorePath + "?task_id=peer", employeeCoreAlias + "&task_id=unknown", strings.Replace(employeeCorePath, "bot_frontend", "missing", 1), strings.Replace(employeeCorePath, "proj_botsteam", "unknown", 1)} {
		obj := memoryObject(t, call("GET", path, "", 404))
		if obj["reason"] != "memory_not_found" || len(obj) != 3 {
			t.Fatal(obj)
		}
	}
	for _, path := range []string{employeeCorePath + "?employee_id=other", employeeCoreAlias + "&employee_id=other", employeeCorePath + "?task_id=reader&task_id=peer", "/api/projects/proj_botsteam/memory-employee-core"} {
		call("GET", path, "", 400)
	}
	record := func(owner core.Task, kind string, round int) {
		t.Helper()
		payload := fmt.Sprintf(`{"round":%d,"employee_core_version":1,"employee_policy_revision":0,"employee_packed_bytes":170,"employee_budget_bytes":1024,"employee_max_items":12,"employee_core":[{"id":%q,"revision":1,"pin_tier":"summary","representation":"title","reason":"byte_budget"}],"employee_overflow":[]}`, round, id)
		if _, err := s.RecordEvent(ctx, owner.ID, "run-"+owner.ID, kind, payload); err != nil {
			t.Fatal(err)
		}
	}
	record(task, "run_prompt_input", 1)
	record(peer, "memory_boundary", 2)
	if raw := call("GET", employeeCorePath, "", 200); !strings.Contains(raw, `"last_boundary":null`) {
		t.Fatal(raw)
	}
	record(task, "memory_boundary", 3)
	record(peer, "memory_boundary", 4)
	for _, path := range []string{employeeCorePath, employeeCoreAlias + "&task_id=reader"} {
		raw = call("GET", path, "", 200)
		if err := json.Unmarshal([]byte(raw), &status); err != nil || status.LastBoundary == nil || status.LastBoundary.Round != 3 || status.LastBoundary.PackedBytes != 170 || status.Items[0].Delivery != "title" || status.Items[0].Reason != "byte_budget" || status.Items[0].ProvidedRevision != 1 {
			t.Fatal(err, raw)
		}
	}
}

func TestMemorySummaryWriteFilterAndLimitHTTP(t *testing.T) {
	_, call := memoryAPI(t)
	const base = `"scope":"employee","employee_id":"bot_frontend","project_id":"proj_botsteam","title":"lesson"`
	create := func(extra string, status int) map[string]any {
		return memoryObject(t, call("POST", "/api/memories", `{`+base+`,`+extra+`}`, status))
	}
	saved := create(`"content":"first sentence. next.","summary":"  My conclusion.  ","pin_tier":"summary"`, 201)
	if saved["summary"] != "My conclusion." || saved["effective_summary"] != saved["summary"] || saved["summary_source"] != "authored" || saved["pin_tier"] != "summary" {
		t.Fatal(saved)
	}
	id := saved["id"].(string)
	path := "/api/memories/" + id
	for _, tc := range []struct{ extra, reason, field string }{
		{`"summary":"bad\nline"`, "summary_invalid", "summary"}, {`"summary":"` + strings.Repeat("字", 121) + `"`, "summary_too_long", "summary"}, {`"summary":"sk-` + strings.Repeat("a", 38) + `"`, "possible_credential", "summary"}, {`"pin_tier":"wrong"`, "invalid_pin_tier", "pin_tier"}, {`"confirm":true,"pin_tier":"title"`, "invalid_pin_transition", "pin_tier"}, {`"pin_tier":null`, "invalid_request", "pin_tier"},
	} {
		raw := call("PATCH", path+"/metadata", `{"project_id":"proj_botsteam","expected_revision":1,`+tc.extra+`}`, 400)
		obj := memoryObject(t, raw)
		if obj["code"] != "invalid_input" || obj["reason"] != tc.reason || obj["field"] != tc.field || strings.Contains(raw, strings.Repeat("a", 20)) {
			t.Fatal(raw)
		}
	}
	replace := fmt.Sprintf(`"content":"revised body. remainder.","replaces_id":%q,"expected_revision":1`, id)
	if bad := create(replace, 400); bad["reason"] != "summary_sync_required" || bad["field"] != "summary" {
		t.Fatal(bad)
	}
	next := create(replace+`,"summary_confirmed":true`, 201)
	if next["pin_tier"] != "summary" || next["summary"] != saved["summary"] || next["id"] == id || next["summary_confirmed"] != nil {
		t.Fatal(next)
	}
	old := memoryObject(t, call("GET", path+"/revisions/1?project_id=proj_botsteam", "", 200))
	if old["summary"] != saved["summary"] || old["pin_tier"] != "summary" {
		t.Fatal(old)
	}
	nextID := next["id"].(string)
	patch := "/api/memories/" + nextID + "/metadata"
	updated := memoryObject(t, call("PATCH", patch, `{"project_id":"proj_botsteam","expected_revision":1,"summary":"","pin_tier":"title"}`, 200))
	if updated["summary"] != "" || updated["effective_summary"] != "revised body." || updated["summary_source"] != "content_excerpt" || updated["pin_tier"] != "title" {
		t.Fatal(updated)
	}
	list := "/api/memories?scope=employee&employee_id=bot_frontend&all_projects=true&view_project_id=proj_botsteam&pin_tier="
	for _, tier := range []string{"title", "summary", "none"} {
		raw := call("GET", list+tier, "", 200)
		var rows []core.MemoryEntry
		if err := json.Unmarshal([]byte(raw), &rows); err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, row := range rows {
			seen[row.ID] = true
		}
		if seen[nextID] != (tier == "title") || seen[id] != (tier == "none") {
			t.Fatal(raw)
		}
	}
	if raw := call("GET", list+"title", "", 200); !strings.Contains(raw, `"effective_summary":"revised body."`) {
		t.Fatal(raw)
	}
	call("GET", list+"bad", "", 400)
	call("GET", "/api/memories?scope=project&project_id=proj_botsteam&pin_tier=title", "", 400)
	for i := range 4 {
		create(fmt.Sprintf(`"pin_tier":"summary","content":"slot %d"`, i), 201)
	}
	errBody := memoryObject(t, call("PATCH", patch, `{"project_id":"proj_botsteam","expected_revision":2,"pin_tier":"summary"}`, 409))
	if errBody["code"] != "conflict" || errBody["reason"] != "employee_core_limit" || errBody["tier"] != "summary" || errBody["count"] != float64(4) || errBody["limit"] != float64(4) || errBody["current_revision"] != float64(2) {
		t.Fatal(errBody)
	}
	if dup := create(`"pin_tier":"summary","content":"fifth"`, 409); dup["current_revision"] != nil || dup["editor"] != nil {
		t.Fatal(dup)
	}
}

func TestMemoryEmployeeCoreAuthAndFailure(t *testing.T) {
	srv, s, req := setupTestServer(t)
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: t.TempDir()})
	token, cleanup := broker.Register(t.Context(), permissions.Run{RunID: "run-private", TaskID: "task-private", ProjectID: "proj_botsteam", EmployeeID: "bot_frontend", Root: t.TempDir()})
	defer cleanup()
	for _, path := range []string{employeeCorePath, employeeCoreAlias} {
		r := req("GET", path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{employeeCorePath, "/api/memories?scope=global", "/api/projects/proj_botsteam/memory-core"} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req("GET", path, nil))
		obj := memoryObject(t, w.Body.String())
		if w.Code != 503 || obj["code"] != "unavailable" || obj["reason"] != "memory_unavailable" || strings.Contains(w.Body.String(), "sql:") {
			t.Fatal(w.Code, obj)
		}
	}
}

func TestMemoryEmployeeCoreHistoricalResolveHTTP(t *testing.T) {
	s, call := memoryAPI(t)
	ctx := t.Context()
	task := &core.Task{ID: "history", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "history"}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	source, err := s.ResolveDirectorylessProject(ctx, task.AssignedEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	save := func(title string, tier core.MemoryPinTier) core.MemoryEntry {
		t.Helper()
		m := core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: source.ID, EmployeeID: task.AssignedEmployeeID, Title: title, Content: title + " body", Summary: title + " conclusion", PinTier: tier, Verification: core.VerificationValidated}
		if err := s.SaveMemory(ctx, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	opaque := save("opaque", core.MemoryPinTitle)
	label := save("title only", core.MemoryPinTitle)
	summary := save("summary only", core.MemoryPinSummary)
	if _, err = s.RecordEvent(ctx, task.ID, "run", "memory_boundary", fmt.Sprintf(`{"employee_core":[{"id":%q,"revision":1,"representation":"ref_only"}]}`, opaque.ID)); err != nil {
		t.Fatal(err)
	}
	call("PUT", "/api/projects/proj_botsteam/memory-policy", `{"cross_project":"summary","expected_revision":0}`, 200)
	if _, err = s.RecordEvent(ctx, task.ID, "run", "memory_boundary", fmt.Sprintf(`{"employee_core":[{"id":%q,"revision":1,"representation":"title"},{"id":%q,"revision":1,"representation":"summary"}]}`, label.ID, summary.ID)); err != nil {
		t.Fatal(err)
	}
	call("PATCH", "/api/memories/"+summary.ID+"/metadata", fmt.Sprintf(`{"project_id":%q,"expected_revision":1,"summary":"latest conclusion"}`, source.ID), 200)
	refs := fmt.Sprintf(`{"project_id":"proj_botsteam","task_id":"history","refs":[{"id":%q,"revision":1},{"id":%q,"revision":1},{"id":%q,"revision":1},{"id":"missing","revision":1}]}`, opaque.ID, label.ID, summary.ID)
	resolve := func() []map[string]any {
		t.Helper()
		raw := call("POST", "/api/memories/resolve", refs, 200)
		var out struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out.Items) != 4 {
			t.Fatal(raw, err)
		}
		return out.Items
	}
	items := resolve()
	if len(items[0]) != 3 || items[0]["state"] != "restricted" || items[1]["title"] != label.Title || items[1]["summary"] != nil || items[1]["effective_summary"] != nil || items[2]["title"] != nil || items[2]["summary"] != summary.Summary || items[2]["effective_summary"] != summary.Summary || items[2]["summary_source"] != "authored" || items[2]["pin_tier"] != "summary" || items[2]["state"] != "changed" || len(items[3]) != 3 || items[3]["state"] != "unavailable" {
		t.Fatal(items)
	}
	call("PUT", "/api/projects/proj_botsteam/memory-policy", `{"cross_project":"off","expected_revision":1}`, 200)
	for _, row := range resolve() {
		if len(row) != 3 || row["state"] != "unavailable" {
			t.Fatal(row)
		}
	}
	raw := call("GET", employeeCorePath, "", 200)
	if strings.Count(raw, `"delivery":"blocked"`) != 3 || !strings.Contains(raw, `"reason":"policy_off"`) || !strings.Contains(raw, `"source_project_name":"no-workspace"`) {
		t.Fatal(raw)
	}
}

func TestMemoryEmployeeCoreConfirmSeparationHTTP(t *testing.T) {
	s, call := memoryAPI(t)
	ctx := t.Context()
	task := core.Task{ID: "writer", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "writer"}
	if err := s.CreateTask(ctx, &task); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []core.MemoryScope{core.ScopeEmployee, core.ScopeProject} {
		m := core.MemoryEntry{Scope: scope, ProjectID: task.ProjectID, Title: "original", Content: "First sentence. Remains private.", Source: "bot", SourceTaskID: task.ID}
		if scope == core.ScopeEmployee {
			m.EmployeeID = task.AssignedEmployeeID
		}
		if err := s.SaveMemory(ctx, &m); err != nil {
			t.Fatal(err)
		}
		path := "/api/memories/" + m.ID + "/metadata"
		if scope == core.ScopeEmployee {
			updated := memoryObject(t, call("PATCH", path, `{"project_id":"proj_botsteam","expected_revision":1,"pin_tier":"title"}`, 200))
			if updated["verification"] != "recorded" || updated["source"] != "bot" || updated["pin_tier"] != "title" {
				t.Fatal(updated)
			}
			call("PATCH", path, `{"project_id":"proj_botsteam","expected_revision":2,"confirm":true}`, 200)
		} else {
			call("PATCH", path, `{"project_id":"proj_botsteam","expected_revision":1,"kind":"core","confirm":true}`, 200)
			raw := call("GET", "/api/projects/proj_botsteam/memory-core", "", 200)
			obj := memoryObject(t, raw)
			item := obj["items"].([]any)[0].(map[string]any)
			if item["pin_tier"] != "" || item["summary"] != "" || item["effective_summary"] != "First sentence." || item["summary_source"] != "content_excerpt" || strings.Contains(raw, "Remains private") {
				t.Fatal(raw)
			}
		}
	}
}
