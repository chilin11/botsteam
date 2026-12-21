package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/store"
)

// Isolated handlers: integration with the existing auth/CSRF wrapper is owned by server routing.
func TestTeamTemplateRoutes(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "api-templates.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{store: db, mux: http.NewServeMux()}
	s.registerTeamTemplateRoutes()
	leader, err := db.GetEmployee(t.Context(), "bot_leader")
	if err != nil {
		t.Fatal(err)
	}
	leader.ProviderID, leader.ModelID, leader.ThinkingLevel = "antigravity-acp", "test", "high"
	if err = db.UpsertEmployee(t.Context(), leader); err != nil {
		t.Fatal(err)
	}
	call := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
		return w
	}
	raw := `{"format":"botsteam.team","version":1,"roles":[{"name":"API Template","role":"reviewer","task_level":"senior","avatar":"🤖","instructions":"Review all changes.\nDo not run anything automatically.","tool_capabilities":["review"]}]}`
	before, _ := db.ListEmployees(context.Background())
	w := call("/api/team-templates/preview", raw)
	if w.Code != 200 {
		t.Fatalf("preview: %d %s", w.Code, w.Body.String())
	}
	var preview struct {
		Template store.TeamTemplate         `json:"template"`
		Defaults store.TeamTemplateDefaults `json:"defaults"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || len(preview.Template.Roles) != 1 || preview.Defaults.ThinkingLevel != "off" {
		t.Fatalf("preview body: %v %s", err, w.Body.String())
	}
	after, _ := db.ListEmployees(context.Background())
	if len(after) != len(before) {
		t.Fatal("preview created Bots")
	}
	for _, endpoint := range []string{"preview", "import"} {
		path := "/api/team-templates/" + endpoint
		for _, bad := range []string{strings.Replace(raw, `"role":"reviewer"`, `"role":"leader"`, 1), strings.Replace(raw, `"name":`, `"permissions":["all"],"name":`, 1), strings.Replace(raw, `"version":1`, `"version":1,"version":2`, 1), raw + "{}"} {
			if w := call(path, bad); w.Code != 400 {
				t.Fatalf("invalid accepted: %s %d %s", endpoint, w.Code, w.Body.String())
			}
		}
		if w := call(path, strings.Repeat(" ", store.TeamTemplateMaxBytes+1)); w.Code != 413 {
			t.Fatalf("limit: %d", w.Code)
		}
	}
	w = call("/api/team-templates/import", raw)
	if w.Code != 201 {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
	var result struct {
		IDs []string `json:"created_ids"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.IDs) != 1 {
		t.Fatalf("result: %s %v", w.Body.String(), err)
	}
	for _, endpoint := range []string{"preview", "import"} {
		if w := call("/api/team-templates/"+endpoint, raw); w.Code != 409 {
			t.Fatalf("expected conflict: %d %s", w.Code, w.Body.String())
		}
	}
	created, err := db.GetEmployee(t.Context(), result.IDs[0])
	if err != nil || created.ThinkingLevel != "off" {
		t.Fatal(created, err)
	}
	after, _ = db.ListEmployees(context.Background())
	if len(after) != len(before)+1 {
		t.Fatal("unexpected rows")
	}
}
