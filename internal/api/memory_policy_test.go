package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestProjectMemoryPolicyAndBoundaryAPI(t *testing.T) {
	srv, s, req := setupTestServer(t)
	defer s.Close()
	ctx := context.Background()
	const project = "proj_botsteam"
	const base = "/api/projects/" + project + "/memory-"
	call := func(method, path, body string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req(method, base+path, strings.NewReader(body)))
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %d: %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	var policy store.MemoryPolicy
	if json.Unmarshal([]byte(call("GET", "policy", "", 200)), &policy) != nil || !policy.Defaulted || policy.Revision != 0 || policy.CrossProject != "ref_only" {
		t.Fatal(policy)
	}
	for _, bad := range []string{`{"cross_project":"off"}`, `{"cross_project":"other","expected_revision":0}`, `{"cross_project":"off","expected_revision":-1}`} {
		call("PUT", "policy", bad, 400)
	}
	body := `{"cross_project":"off","expected_revision":0}`
	if json.Unmarshal([]byte(call("PUT", "policy", body, 200)), &policy) != nil || policy.Defaulted || policy.Revision != 1 || policy.CrossProject != "off" {
		t.Fatal(policy)
	}
	call("PUT", "policy", body, 409)
	task := core.Task{ID: "core-event", ProjectID: project, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "status"}
	if err := s.CreateTask(ctx, &task); err != nil {
		t.Fatal(err)
	}
	m := core.MemoryEntry{Scope: core.ScopeProject, ProjectID: project, Kind: "core", Title: "title", Content: "SENTINEL_BODY", Verification: core.VerificationValidated}
	if err := s.SaveMemory(ctx, &m); err != nil {
		t.Fatal(err)
	}
	call("GET", "core?task_id=unknown", "", 404)
	status := func(path string) store.MemoryCoreStatus {
		t.Helper()
		raw := call("GET", path, "", 200)
		var out store.MemoryCoreStatus
		if strings.Contains(raw, "SENTINEL_BODY") || json.Unmarshal([]byte(raw), &out) != nil || len(out.Items) != 1 || out.MaxItems != 8 || out.BudgetBytes != 2048 || out.ActiveCount != 1 {
			t.Fatal(raw)
		}
		return out
	}
	payload := fmt.Sprintf(`{"round":1,"packed_bytes":300,"core":[{"id":%q,"revision":1,"representation":"full"}]}`, m.ID)
	for _, kind := range []string{"run_prompt_input", "memory_boundary"} {
		if _, err := s.RecordEvent(ctx, task.ID, "run", kind, payload); err != nil {
			t.Fatal(err)
		}
		out := status("core?task_id=" + task.ID)
		if kind == "run_prompt_input" {
			if out.LastBoundary != nil || out.Items[0].Delivery != "unknown" {
				t.Fatal(out)
			}
		} else if out.LastBoundary == nil || out.LastBoundary.RunID != "run" || out.Items[0].Delivery != "full" {
			t.Fatal(out)
		}
	}
	m.Title = "changed"
	if err := s.SaveMemory(ctx, &m); err != nil {
		t.Fatal(err)
	}
	out := status("core")
	if out.Items[0].Delivery != "pending" || out.Items[0].ProvidedRevision != 1 {
		t.Fatal(out)
	}
}
