package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmployeeAPIEnabledUsesStoredConfiguration(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	const collection = "/api/employees"
	const custom = collection + "/custom"
	post := func(path, body string, status int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", path, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("POST %s %s: %d %s", path, body, w.Code, w.Body.String())
		}
		var row map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	list := func() map[string]map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("GET", collection+"?project_id=proj_botsteam", nil))
		var rows []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || w.Code != 200 {
			t.Fatalf("GET employees: %d %s", w.Code, w.Body.String())
		}
		byID := map[string]map[string]any{}
		for _, row := range rows {
			if _, ok := row["enabled"].(bool); !ok || row["disabled"] != nil {
				t.Fatalf("expected effective enabled only: %v", row)
			}
			byID[row["id"].(string)] = row
		}
		return byID
	}
	check := func(row map[string]any, enabled bool, provider, model string) {
		t.Helper()
		if row["enabled"] != enabled || row["provider_id"] != provider || row["model_id"] != model {
			t.Fatalf("want enabled=%t, stored %q/%q, got %v", enabled, provider, model, row)
		}
	}
	leader := collection + "/bot_leader"
	check(post(leader, `{"provider_id":"local","model_id":"leader-model","enabled":true}`, 200), true, "local", "leader-model")
	check(post(collection+"/bot_frontend", `{"provider_id":"","model_id":""}`, 200), false, "", "")
	check(post(collection, `{"id":"custom","provider_id":"default","model_id":"claude-sonnet-4"}`, 201), false, "default", "claude-sonnet-4")
	rows := list()
	check(rows["bot_frontend"], false, "", "") // must not inherit from the configured coordinator
	check(rows["custom"], false, "default", "claude-sonnet-4")
	post(custom, `{"enabled":true}`, 400)
	check(post(leader, `{"enabled":false}`, 200), false, "local", "leader-model")
	check(list()["bot_leader"], false, "local", "leader-model")

	// The legacy default pair alone is special; explicit choices of either half are valid.
	check(post(custom, `{"provider_id":"my-provider"}`, 200), true, "my-provider", "claude-sonnet-4")
	check(post(custom, `{"enabled":false}`, 200), false, "my-provider", "claude-sonnet-4")
	check(post(custom, `{"name":"renamed","disabled":false}`, 200), false, "my-provider", "claude-sonnet-4")
	check(post(collection, `{"id":"custom","provider_id":"default","model_id":"my-model"}`, 201), false, "default", "my-model")
	post(custom, `{"model_id":"   ","enabled":true}`, 400)
	check(list()["custom"], false, "default", "my-model") // no partial write on rejection
	check(post(custom, `{"enabled":true}`, 200), true, "default", "my-model")
	check(post(custom, `{"model_id":""}`, 200), false, "default", "")
	check(post(custom, `{"provider_id":"","model_id":"my-model"}`, 200), false, "", "my-model")
	check(post(custom, `{"provider_id":"back"}`, 200), true, "back", "my-model")

	post(collection, `{"id":"bad","enabled":true}`, 400)
	post(collection, `{"id":"bad","provider_id":" \t","model_id":"m","enabled":true}`, 400)
	post(collection, `{"id":"bad","enabled":"false"}`, 400)
	if _, found := list()["bad"]; found {
		t.Fatal("rejected creation inserted a role")
	}
	check(post(collection, `{"id":"paused","enabled":false}`, 201), false, "", "")
	check(post(collection, `{"id":"paused","provider_id":"p","model_id":"m"}`, 201), false, "p", "m")
}
