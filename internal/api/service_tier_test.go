package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
)

func TestServiceTierEmployeeAPIIsPerBotAndPartial(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	dir := t.TempDir()
	srv.ConfigureServices(api.Services{DataDir: dir})
	call := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", path, strings.NewReader(body)))
		return w
	}
	if w := call("/api/providers", `{"id":"p","api":"openai-responses","baseUrl":"http://127.0.0.1:9/v1","apiKey":"fixture","models":[{"id":"gpt-5.4","botsteam":{"serviceTier":{"mode":"priority","verification":"user-tested"}}},{"id":"gpt-5.3","botsteam":{"serviceTier":{"mode":"standard"}}},{"id":"not-gpt-5.4","botsteam":{"serviceTier":{"mode":"fast","verification":"user-tested"}}},{"id":"gpt-5.2","api":"anthropic-messages","botsteam":{"serviceTier":{"mode":"fast","verification":"user-tested"}}},{"id":"gpt-5.5"}]}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	update := func(body string) *httptest.ResponseRecorder { return call("/api/employees/bot_frontend", body) }
	if w := update(`{"provider_id":"p","model_id":"gpt-5.4","thinking_level":"high","service_tier":"fast","instructions":"unchanged","auto_compact":true,"tool_capabilities":["files"]}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w := update(`{"name":"tier fixture"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	emp, err := db.GetEmployee(context.Background(), "bot_frontend")
	if err != nil || emp.ServiceTier != "fast" || emp.ThinkingLevel != "high" || emp.Instructions != "unchanged" || !emp.AutoCompact || len(emp.ToolCapabilities) != 1 {
		t.Fatalf("omission changed Bot: %+v %v", emp, err)
	}
	other, _ := db.GetEmployee(context.Background(), "bot_leader")
	if other.ServiceTier != "auto" {
		t.Fatal("paid preference inherited by another Bot")
	}
	snapshot, err := piruntime.ResolveServiceTier(filepath.Join(dir, "agent"), "p", "gpt-5.4", emp.ServiceTier)
	if err != nil || snapshot.Wire != "priority" {
		t.Fatalf("legacy wire: %+v %v", snapshot, err)
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request("GET", "/api/models/service-tier?provider_id=p&model_id=gpt-5.4", nil))
	var cap piruntime.ServiceTierCapability
	json.Unmarshal(w.Body.Bytes(), &cap)
	if w.Code != 200 || !cap.Supported || cap.State != "user-tested" {
		t.Fatalf("capability: %d %+v", w.Code, cap)
	}
	// Existing IDs accepted by the create/upsert endpoint also preserve an omitted tier.
	if w := call("/api/employees", `{"id":"bot_frontend","name":"preserve","provider_id":"p","model_id":"gpt-5.4"}`); w.Code != 201 {
		t.Fatal(w.Body.String())
	}
	emp, _ = db.GetEmployee(context.Background(), emp.ID)
	if emp.ServiceTier != "fast" {
		t.Fatal("create/upsert reset omitted preference")
	}
	for _, tier := range []string{"default", "auto"} {
		if w := update(`{"service_tier":"` + tier + `"}`); w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		emp, _ = db.GetEmployee(context.Background(), emp.ID)
		snapshot, err = piruntime.ResolveServiceTier(filepath.Join(dir, "agent"), "p", "gpt-5.4", emp.ServiceTier)
		want := ""
		if tier == "default" {
			want = "default"
		}
		if err != nil || snapshot.Wire != want {
			t.Fatalf("explicit off/auto: %+v %v", snapshot, err)
		}
	}
	for _, bad := range []string{`null`, `""`, `false`, `"priority"`, `"FAST"`, `"low"`} {
		if w := update(`{"service_tier":` + bad + `}`); w.Code != 400 {
			t.Fatalf("invalid tier accepted: %s %d", bad, w.Code)
		}
	}
	for _, id := range []string{"gpt-5.3", "not-gpt-5.4", "gpt-5.2"} {
		if w := update(`{"model_id":"` + id + `","service_tier":"fast"}`); w.Code != 400 {
			t.Fatalf("unsupported model accepted: %s %d", id, w.Code)
		}
	}
	// Standard GPT models with no custom declaration are eligible and supported by default
	if w := update(`{"model_id":"gpt-5.5","service_tier":"fast"}`); w.Code != 200 {
		t.Fatalf("standard GPT model should accept fast: %d %s", w.Code, w.Body.String())
	}
	if w := call("/api/employees", `{"name":"legacy new"}`); w.Code != 201 || !strings.Contains(w.Body.String(), `"service_tier":"auto"`) {
		t.Fatalf("legacy create: %d %s", w.Code, w.Body.String())
	}
}

func TestServiceTierPrefixedGPTWithoutDeclarationSavesThreeStates(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	dir := t.TempDir()
	srv.ConfigureServices(api.Services{DataDir: dir})
	call := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", path, strings.NewReader(body)))
		return w
	}
	if w := call("/api/providers", `{"id":"gateway","api":"openai-responses","baseUrl":"http://127.0.0.1:9/v1","apiKey":"fixture","models":[{"id":"gateway/gpt-custom","reasoning":true}]}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	other, _ := db.GetEmployee(context.Background(), "bot_leader")
	for _, preference := range []string{"fast", "default", "auto"} {
		w := call("/api/employees/bot_frontend", `{"provider_id":"gateway","model_id":"gateway/gpt-custom","thinking_level":"xhigh","service_tier":"`+preference+`"}`)
		if w.Code != 200 {
			t.Fatalf("save %s: %d %s", preference, w.Code, w.Body.String())
		}
		emp, _ := db.GetEmployee(context.Background(), "bot_frontend")
		if emp.ServiceTier != preference || emp.ThinkingLevel != "xhigh" || emp.ModelID != "gateway/gpt-custom" {
			t.Fatalf("save mutated Bot: %+v", emp)
		}
		snapshot, err := piruntime.ResolveServiceTier(filepath.Join(dir, "agent"), emp.ProviderID, emp.ModelID, emp.ServiceTier)
		want := preference
		if preference == "auto" {
			want = ""
		}
		if err != nil || snapshot.Wire != want {
			t.Fatalf("%s: %+v %v", preference, snapshot, err)
		}
	}
	after, _ := db.GetEmployee(context.Background(), "bot_leader")
	if other.ServiceTier != after.ServiceTier {
		t.Fatal("Fast leaked to another Bot")
	}
}

func TestServiceTierRuntimeRouteRequiresBrokerAndBoundedEnums(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{DataDir: t.TempDir(), Permissions: broker})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	token, release := broker.Register(ctx, permissions.Run{RunID: "run_fixture", TaskID: "task_fixture", ProjectID: "proj_botsteam", EmployeeID: "bot_frontend", Root: t.TempDir()})
	defer release()
	body := `{"call":1,"phase":"requested","requested":"fast"}`
	send := func(method, auth, body string) *httptest.ResponseRecorder {
		r := request(method, "/api/runtime/service-tier", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+auth)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	if w := send("POST", srv.LoginToken(), body); w.Code != 401 {
		t.Fatalf("UI token accepted as Run identity: %d", w.Code)
	}
	if w := send("POST", token, body); w.Code != 409 {
		t.Fatalf("unknown live snapshot accepted: %d %s", w.Code, w.Body.String())
	}
	for _, bad := range []string{`{"call":1,"phase":"requested","requested":"fast","task_id":"victim"}`, `{"call":130,"phase":"unknown","requested":"fast"}`, `{"call":1,"phase":"confirmed","requested":"fast","actual":"arbitrary-provider-text"}`, body + ` {}`, strings.Repeat("x", 513)} {
		if w := send("POST", token, bad); w.Code != 400 {
			t.Fatalf("unbounded/untrusted observation accepted: %d", w.Code)
		}
	}
	if w := send("GET", token, body); w.Code != 405 {
		t.Fatalf("GET accepted: %d", w.Code)
	}
	cancel()
	if w := send("POST", token, body); w.Code != 401 {
		t.Fatalf("expired Run accepted: %d", w.Code)
	}
}
