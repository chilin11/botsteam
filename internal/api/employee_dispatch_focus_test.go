package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestEmployeeDispatchFocusPartialUpdates(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	const collection = "/api/employees"
	const item = collection + "/custom"
	send := func(method, path, body string, status int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request(method, path, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s %s: want %d, got %d %s", method, path, status, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	create := send("POST", collection, `{"id":"custom","name":"A","role":"data","provider_id":"p","model_id":"m","enabled":false,"thinking_level":"high","instructions":"private","task_level":"mid","avatar":"📋","tool_capabilities":["files"],"auto_compact":true,"compact_threshold":86}`, 201)
	var original map[string]any
	if err := json.Unmarshal(create, &original); err != nil {
		t.Fatal(err)
	}
	if _, present := original["dispatch_focus"]; present {
		t.Fatal("optional field should be omitted for an empty new profile")
	}
	delete(original, "updated_at")
	check := func(data []byte, focus string) {
		t.Helper()
		var got map[string]any
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		value, present := got["dispatch_focus"]
		if present != (focus != "") || (present && value != focus) {
			t.Fatalf("dispatch_focus: got %v (present=%v), want %q", value, present, focus)
		}
		delete(got, "dispatch_focus")
		delete(got, "updated_at")
		if !reflect.DeepEqual(got, original) {
			t.Fatalf("other profile settings changed: got %v, want %v", got, original)
		}
	}
	boundary := strings.Repeat("界", 160)
	check(send("PUT", item, `{"dispatch_focus":"　`+boundary+`\n"}`, 200), boundary)
	check(send("POST", collection, `{"id":"custom"}`, 201), boundary)
	check(send("POST", item, `{}`, 200), boundary)
	check(send("PUT", item, `{}`, 200), boundary)
	for _, invalid := range []string{`"` + boundary + `x"`, `null`, `17`, "\"\xff\""} {
		send("POST", item, `{"name":"must not save","dispatch_focus":`+invalid+`}`, 400)
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(send("GET", collection, "", 200), &rows); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range rows {
		var id struct{ ID string }
		if err := json.Unmarshal(row, &id); err != nil {
			t.Fatal(err)
		}
		if id.ID == "custom" {
			check(row, boundary) // failed writes neither truncate nor change other fields
			found = true
		}
	}
	if !found {
		t.Fatal("saved role missing from list")
	}
	check(send("POST", collection, `{"id":"custom","dispatch_focus":""}`, 201), "")
	check(send("POST", item, `{"dispatch_focus":" 拆分数据任务 "}`, 200), "拆分数据任务")
	check(send("PUT", item, `{"dispatch_focus":" \t "}`, 200), "")
	send("POST", collection, `{"id":"too-long","dispatch_focus":"`+boundary+`x"}`, 400)
	if rejected, err := db.GetEmployee(t.Context(), "too-long"); err != nil || rejected != nil {
		t.Fatalf("rejected creation left a profile: %+v, %v", rejected, err)
	}
	send("POST", collection, `{"id":"new","dispatch_focus":" 迁移校验 "}`, 201)
	if created, err := db.GetEmployee(t.Context(), "new"); err != nil || created == nil || created.DispatchFocus != "迁移校验" {
		t.Fatalf("new role dispatch focus: %+v, %v", created, err)
	}
}
