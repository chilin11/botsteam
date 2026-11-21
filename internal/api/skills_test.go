package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestSkillAuthoringAndOnDemandManagementDetail(t *testing.T) {
	srv, s, newReq := setupTestServer(t)
	defer s.Close()
	request := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, newReq(method, path, strings.NewReader(body)))
		return w
	}
	body := `{"project_id":"proj_botsteam","employee_id":"bot_backend_senior","name":"authored-workflow","description":"Safe procedure","body":"Private exact steps"}`
	created := request("POST", "/api/skills", body)
	if created.Code != 201 {
		t.Fatalf("authoring failed: %d %s", created.Code, created.Body.String())
	}
	var skill core.Skill
	if err := json.Unmarshal(created.Body.Bytes(), &skill); err != nil {
		t.Fatal(err)
	}
	if skill.ID == "" || skill.Revision != 1 || !skill.Active {
		t.Fatalf("invalid saved skill: %+v", skill)
	}
	if duplicate := request("POST", "/api/skills", body); duplicate.Code != 409 {
		t.Fatalf("duplicate create not rejected: %d %s", duplicate.Code, duplicate.Body.String())
	}
	list := request("GET", "/api/skills?project_id=proj_botsteam", "")
	if list.Code != 200 || strings.Contains(list.Body.String(), "Private exact steps") {
		t.Fatalf("metadata listing leaked body: %d %s", list.Code, list.Body.String())
	}
	detailPath := "/api/skills/" + skill.ID + "?project_id=proj_botsteam&employee_id=bot_backend_senior"
	detail := request("GET", detailPath, "")
	if detail.Code != 200 || !strings.Contains(detail.Body.String(), "Private exact steps") {
		t.Fatalf("detail failed: %d %s", detail.Code, detail.Body.String())
	}
	// Management may preview inactive content, but runtime lookup remains disabled.
	skill.Active = false
	if err := s.SaveSkill(context.Background(), &skill); err != nil {
		t.Fatal(err)
	}
	if inactive := request("GET", detailPath, ""); inactive.Code != 200 {
		t.Fatalf("inactive management preview returned %d", inactive.Code)
	}
	if got, err := s.GetSkill(context.Background(), skill.ProjectID, skill.EmployeeID, skill.ID); err != nil || got != nil {
		t.Fatalf("management detail weakened runtime active gate: %+v %v", got, err)
	}
	for _, invalid := range []string{
		strings.Replace(body, "proj_botsteam", "missing-project", 1),
		strings.Replace(body, "bot_backend_senior", "missing-bot", 1),
		strings.Replace(body, "authored-workflow", "computer-use", 1),
		strings.TrimSuffix(body, "}") + `,"owner":"elsewhere"}`,
	} {
		if response := request("POST", "/api/skills", invalid); response.Code < 400 {
			t.Fatalf("invalid create accepted: %s", invalid)
		}
	}
	// A browser cookie is not enough to perform a mutation without CSRF.
	session := httptest.NewRecorder()
	req := newReq("POST", "/api/session", nil)
	req.Header.Del("Authorization")
	srv.ServeHTTP(session, req)
	req = newReq("POST", "/api/skills", strings.NewReader(strings.Replace(body, "authored-workflow", "csrf-workflow", 1)))
	req.Header.Del("Authorization")
	for _, cookie := range session.Result().Cookies() {
		req.AddCookie(cookie)
	}
	denied := httptest.NewRecorder()
	srv.ServeHTTP(denied, req)
	if denied.Code != 403 {
		t.Fatalf("create without CSRF returned %d", denied.Code)
	}
}

// Scopes, edit and delete through the authenticated management API.
func TestSkillScopesEditAndDelete(t *testing.T) {
	srv, s, newReq := setupTestServer(t)
	defer s.Close()
	request := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, newReq(method, path, strings.NewReader(body)))
		return w
	}
	created := request("POST", "/api/skills", `{"project_id":"","employee_id":"","name":"release-notes","description":"Write release notes","body":"Global steps"}`)
	if created.Code != 201 {
		t.Fatalf("global create: %d %s", created.Code, created.Body.String())
	}
	var skill core.Skill
	_ = json.Unmarshal(created.Body.Bytes(), &skill)
	ctx := context.Background()
	for _, bot := range []string{"bot_frontend", "bot_backend_senior"} {
		if got, err := s.GetSkill(ctx, "proj_botsteam", bot, "release-notes"); err != nil || got == nil || got.Body != "Global steps" {
			t.Fatalf("global skill not visible to %s: %+v %v", bot, got, err)
		}
	}
	// Narrow it to one Bot and disable it in one edit.
	edit := `{"project_id":"proj_botsteam","employee_id":"bot_frontend","name":"release-notes","description":"Write release notes","body":"Frontend steps","active":true,"expected_revision":1}`
	if updated := request("PUT", "/api/skills/"+skill.ID, edit); updated.Code != 200 {
		t.Fatalf("edit: %d %s", updated.Code, updated.Body.String())
	}
	if stale := request("PUT", "/api/skills/"+skill.ID, edit); stale.Code != 409 {
		t.Fatalf("stale edit must conflict, got %d", stale.Code)
	}
	if got, _ := s.GetSkill(ctx, "proj_botsteam", "bot_backend_senior", "release-notes"); got != nil {
		t.Fatal("narrowed skill still visible to another Bot")
	}
	if got, _ := s.GetSkill(ctx, "proj_botsteam", "bot_frontend", "release-notes"); got == nil || got.Body != "Frontend steps" || got.Revision != 2 {
		t.Fatalf("edited skill: %+v", got)
	}
	if missingRev := request("DELETE", "/api/skills/"+skill.ID, ""); missingRev.Code != 400 {
		t.Fatalf("delete without revision: %d", missingRev.Code)
	}
	if stale := request("DELETE", "/api/skills/"+skill.ID+"?expected_revision=1", ""); stale.Code != 409 {
		t.Fatalf("stale delete: %d", stale.Code)
	}
	if deleted := request("DELETE", "/api/skills/"+skill.ID+"?expected_revision=2", ""); deleted.Code != 200 {
		t.Fatalf("delete: %d %s", deleted.Code, deleted.Body.String())
	}
	if gone := request("GET", "/api/skills/"+skill.ID, ""); gone.Code != 404 {
		t.Fatalf("deleted skill still readable: %d", gone.Code)
	}
}
