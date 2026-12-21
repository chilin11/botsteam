package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"botsteam/internal/api"
	"botsteam/internal/core"
)

func TestConversationModelAPIIsScopedValidatedAndRevisionChecked(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	data := t.TempDir()
	agent := filepath.Join(data, "agent")
	if err := os.Mkdir(agent, 0700); err != nil {
		t.Fatal(err)
	}
	models := `{"providers":{"fixture":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","models":[{"id":"chat-model","reasoning":true,"thinkingLevelMap":{"off":"off","minimal":null,"low":null,"medium":null,"high":"high","xhigh":null,"max":null}}]}}}`
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{DataDir: data})
	ctx := context.Background()
	before, _ := db.GetEmployee(ctx, "bot_leader")
	before.ProviderID, before.ModelID = "fixture", "profile"
	if err := db.UpsertEmployee(ctx, before); err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConversation(ctx, "proj_botsteam", "model API")
	if err != nil {
		t.Fatal(err)
	}
	post := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", "/api/conversations/"+c.ID+"/model", strings.NewReader(body)))
		return w
	}
	body := func(project string, revision int, selection any) string {
		b, _ := json.Marshal(map[string]any{"project_id": project, "employee_id": before.ID, "revision": revision, "selection": selection})
		return string(b)
	}
	selected := core.ModelSelection{ProviderID: "fixture", ModelID: "chat-model", ThinkingLevel: "high"}
	for _, test := range []struct {
		body   string
		status int
	}{
		{body("wrong-project", 0, selected), 404},
		{body(c.ProjectID, 0, core.ModelSelection{ProviderID: "fixture", ModelID: "chat-model", ThinkingLevel: "high", FastMode: new(true)}), 400},
		{body(c.ProjectID, 0, core.ModelSelection{ProviderID: core.ACPProviderID, ModelID: "gemini", ThinkingLevel: "off"}), 400},
		{body(c.ProjectID, 0, core.ModelSelection{ProviderID: "fixture", ModelID: "missing", ThinkingLevel: "high"}), 400},
		{body(c.ProjectID, 0, core.ModelSelection{ProviderID: "fixture", ModelID: "chat-model", ThinkingLevel: "xhigh"}), 400},
		{`{"project_id":"` + c.ProjectID + `","employee_id":"bot_leader","revision":0}`, 400},
		{body(c.ProjectID, 0, selected), 200},
		{body(c.ProjectID, 0, nil), 409},
	} {
		w := post(test.body)
		if w.Code != test.status {
			t.Fatalf("status %d want %d: %s", w.Code, test.status, w.Body)
		}
	}
	stored, _ := db.GetConversation(ctx, c.ID)
	if stored.ModelRevision != 1 || stored.ModelOverrides[before.ID] != selected {
		t.Fatalf("stored: %+v", stored)
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request("GET", "/api/conversations?project_id="+c.ProjectID, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"model_overrides"`) || !strings.Contains(w.Body.String(), `"chat-model"`) {
		t.Fatal(w.Code, w.Body)
	}
	if w = post(body(c.ProjectID, 1, nil)); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	after, _ := db.GetEmployee(ctx, before.ID)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("conversation API rewrote global Leader")
	}
	stored, _ = db.GetConversation(ctx, c.ID)
	if len(stored.ModelOverrides) != 0 || stored.ModelRevision != 2 {
		t.Fatalf("reset: %+v", stored)
	}
}
