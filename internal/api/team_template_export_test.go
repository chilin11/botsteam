package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestTeamTemplateExportWhitelist(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	if err := db.UpsertEmployee(context.Background(), &core.Employee{ID: "bot_export", Name: "Export", Role: "backend", TaskLevel: "mid", Disabled: true, ProviderID: "private-provider", ModelID: "private-model", Instructions: "Portable text", ToolCapabilities: []string{}}); err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("GET", path, nil))
		return w
	}
	w := get("/api/team-templates/export?employee_id=bot_export")
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatal(w.Code, w.Body.String())
	}
	var template store.TeamTemplate
	if err := json.Unmarshal(w.Body.Bytes(), &template); err != nil {
		t.Fatal(err)
	}
	if len(template.Roles) != 1 || template.Roles[0].Name != "Export" || template.Roles[0].ToolCapabilities == nil || len(template.Roles[0].ToolCapabilities) != 0 {
		t.Fatalf("%+v", template)
	}
	for _, secret := range []string{"private-provider", "private-model", "bot_export", "provider_id", "model_id", "enabled", "disabled"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatal("nonportable field leaked", secret)
		}
	}
	if _, err := store.DecodeTeamTemplate(w.Body.Bytes()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query  string
		status int
	}{{"", 400}, {"?employee_id=missing", 404}, {"?employee_id=bot_export&employee_id=bot_export", 400}} {
		w := get("/api/team-templates/export" + tc.query)
		if w.Code != tc.status {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
}
