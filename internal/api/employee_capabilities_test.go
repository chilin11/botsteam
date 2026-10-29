package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestRoleCapabilitiesPersistAndPartialUpdates(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	call := func(id, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", "/api/employees/"+id, strings.NewReader(body)))
		return w
	}
	get := func(id string) core.Employee {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("GET", "/api/employees", nil))
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		var all []core.Employee
		if err := json.Unmarshal(w.Body.Bytes(), &all); err != nil {
			t.Fatal(err)
		}
		for _, e := range all {
			if e.ID == id {
				return e
			}
		}
		t.Fatal("role missing")
		return core.Employee{}
	}
	if w := call("bot_frontend", `{"tool_capabilities":["files","browser"],"auto_compact":true,"instructions":"keep"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w := call("bot_frontend", `{"model_id":"changed"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	role := get("bot_frontend")
	if len(role.ToolCapabilities) != 2 || role.ToolCapabilities[0] != "files" || !role.AutoCompact || role.Instructions != "keep" {
		t.Fatalf("partial update lost fields: %+v", role)
	}
	for _, bad := range []string{`{"tool_capabilities":["files","files"]}`, `{"tool_capabilities":["unknown"]}`} {
		if w := call("bot_frontend", bad); w.Code != 400 {
			t.Fatalf("invalid capabilities accepted: %d %s", w.Code, w.Body.String())
		}
	}
	if w := call("bot_frontend", `{"tool_capabilities":[],"instructions":""}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	role = get("bot_frontend")
	if role.ToolCapabilities == nil || len(role.ToolCapabilities) != 0 || role.Instructions != "" {
		t.Fatalf("empty configuration lost: %+v", role)
	}
	if other := get("bot_backend_senior"); other.ToolCapabilities != nil {
		t.Fatalf("other role changed: %+v", other.ToolCapabilities)
	}
	if w := call("bot_frontend", `{"tool_capabilities":null}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if get("bot_frontend").ToolCapabilities != nil {
		t.Fatal("legacy null not restored")
	}
}
