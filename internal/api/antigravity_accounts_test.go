package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"botsteam/internal/acp"
	"botsteam/internal/api"
)

func TestAntigravityAccountEndpoints(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	srv.ConfigureServices(api.Services{Antigravity: acp.NewManager(t.TempDir())})
	call := func(path, body, expected string) *httptest.ResponseRecorder {
		method := "POST"
		if path == "" {
			method = "GET"
		}
		r := request(method, "/api/antigravity"+path, strings.NewReader(body))
		if expected != "" {
			r.Header.Set("X-BotsTeam-ACP-Account", expected)
		}
		return serve(srv, r)
	}
	status := func(w *httptest.ResponseRecorder, active string) []acp.Account {
		t.Helper()
		var view struct {
			Supported *bool         `json:"supported"`
			Models    []acp.Model   `json:"models"`
			Active    string        `json:"active_account"`
			Accounts  []acp.Account `json:"accounts"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Supported == nil || view.Models == nil || view.Active != active {
			t.Fatalf("unexpected status: %d %s", w.Code, w.Body)
		}
		return view.Accounts
	}
	if a := status(call("", "", ""), "local"); len(a) != 1 || a[0].ID != "local" {
		t.Fatalf("unexpected default pool: %+v", a)
	}
	status(call("/login/cancel", "{}", ""), "local") // compatibility for the original local account
	for _, bad := range []string{`{}`, `{"name":"\n"}`, `{"name":"ok","token":"bad"}`, `{"name":"ok"}{}`, `{"name":"` + strings.Repeat("a", 49) + `"}`, `{"name":"ok"}` + strings.Repeat(" ", 2048)} {
		if w := call("/accounts", bad, ""); w.Code != 400 {
			t.Fatalf("invalid creation: %d %s", w.Code, w.Body)
		}
	}
	if w := call("/accounts/select", `{"id":"../local"}`, ""); w.Code != 400 {
		t.Fatalf("invalid selection: %d", w.Code)
	}
	if w := call("/login/cancel", `{}`, "local,other"); w.Code != 400 {
		t.Fatalf("ambiguous expected account: %d", w.Code)
	}
	if runtime.GOOS != "darwin" {
		return
	} // Only macOS permits account creation without an approved installed runtime.
	a := status(call("/accounts", `{"name":"  Work  "}`, ""), "local")
	if len(a) != 2 || a[1].Name != "Work" || a[1].ID == "local" {
		t.Fatalf("unexpected pool: %+v", a)
	}
	id := a[1].ID
	body, _ := json.Marshal(map[string]string{"id": id})
	status(call("/accounts/select", string(body), ""), id)
	for _, endpoint := range []string{"/login", "/refresh", "/login/cancel", "/clear-suspension"} {
		for _, expected := range []string{"", "local"} {
			if w := call(endpoint, "{}", expected); w.Code != 409 || !strings.Contains(w.Body.String(), "account selection changed") {
				t.Fatalf("stale %s: %d %s", endpoint, w.Code, w.Body)
			}
		}
	}
	status(call("/login/cancel", "{}", id), id)
	status(call("/accounts/select", `{"id":"local"}`, ""), "local")
	// "Add and switch": the new account becomes active in one request and the
	// pool reports isolation per account without starting agy.
	var pool struct {
		Active   string               `json:"active_account"`
		Accounts []acp.AccountSummary `json:"accounts"`
	}
	w := call("/accounts", `{"name":"Spare","select":true}`, "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &pool) != nil || len(pool.Accounts) != 3 {
		t.Fatalf("add and switch: %d %s", w.Code, w.Body)
	}
	spare := pool.Accounts[2]
	if pool.Active != spare.ID || spare.Name != "Spare" || !spare.Isolated || pool.Accounts[0].Isolated || spare.Email != "" || spare.CheckedAt != nil {
		t.Fatalf("unexpected pool after add and switch: %+v", pool)
	}
	// One-click sign-in cannot start without the runtime: nothing is left behind.
	if w := call("/accounts/new", `{}`, ""); w.Code != 409 {
		t.Fatalf("new account without runtime: %d %s", w.Code, w.Body)
	}
	if w := call("/accounts/delete", `{"id":"local"}`, ""); w.Code != 409 {
		t.Fatalf("deleted local: %d %s", w.Code, w.Body)
	}
	body, _ = json.Marshal(map[string]string{"id": spare.ID})
	w = call("/accounts/delete", string(body), "")
	pool.Accounts = nil
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &pool) != nil || len(pool.Accounts) != 2 || pool.Active != id {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
}

func TestAntigravityAccountManagementLocalOnly(t *testing.T) {
	srv, m, local := remoteFixture(t)
	view := enableRemote(t, m)
	bootstrap := local("POST", "/api/session", nil)
	bootstrap.Header.Del("Authorization")
	cookie := serve(srv, bootstrap).Result().Cookies()[0]
	for path, body := range map[string]string{"/api/antigravity/quota": `{}`, "/api/antigravity/isolation/check": `{}`, "/api/antigravity/accounts": `{"name":"Work"}`, "/api/antigravity/accounts/select": `{"id":"local"}`, "/api/antigravity/login/code": `{"account":"local","flow":"fake","code":"synthetic"}`, "/api/antigravity/logout": `{}`, "/api/antigravity/accounts/new": `{}`, "/api/antigravity/accounts/delete": `{"id":"local"}`} {
		r := local("POST", path, strings.NewReader(body))
		r.Header.Del("Authorization")
		r.AddCookie(cookie)
		if w := serve(srv, r); w.Code != 403 {
			t.Fatalf("missing CSRF accepted at %s: %d", path, w.Code)
		}
		r = remoteRequest("POST", path, body)
		r.Header.Set("Authorization", "Bearer "+view.Token)
		if w := serve(srv, r); w.Code != 403 {
			t.Fatalf("remote account route exposed at %s: %d", path, w.Code)
		}
	}
}
