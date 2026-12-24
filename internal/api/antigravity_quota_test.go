package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"botsteam/internal/acp"
	"botsteam/internal/api"
)

func TestAntigravityQuotaEndpoint(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	data := t.TempDir()
	m := acp.NewManager(data)
	srv.ConfigureServices(api.Services{Antigravity: m})
	post := func(body string, ids ...string) *httptest.ResponseRecorder {
		r := request("POST", "/api/antigravity/quota", strings.NewReader(body))
		for _, id := range ids {
			r.Header.Add("X-BotsTeam-ACP-Account", id)
		}
		return serve(srv, r)
	}
	for _, w := range []*httptest.ResponseRecorder{
		post(`{}`), post(`{}`, "local", "local"), post(`{}`, "a/b"), post(`{"force":"yes"}`, "local"), post(`{"extra":true}`, "local"),
		post(`{"via_acp":true}`, "local"), post(`{"via_acp":true,"force":false}`, "local"),
	} {
		if w.Code != 400 {
			t.Fatalf("malformed request accepted: %d %s", w.Code, w.Body)
		}
	}
	if w := post(`{}`, "a-unselected"); w.Code != 409 {
		t.Fatalf("stale account request: %d %s", w.Code, w.Body)
	}
	if runtime.GOOS != "darwin" {
		return // macOS allows creating an isolated account without an approved image.
	}
	a, err := m.CreateAccount("Quota")
	if err != nil || m.SelectAccount(a.ID) != nil {
		t.Fatal("could not create account fixture", err)
	}
	root := filepath.Join(data, "antigravity")
	version := "1.5.20"
	installed := filepath.Join(root, "versions", version, "antigravity")
	if err := os.MkdirAll(filepath.Dir(installed), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installed, []byte("not executable"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "active.json"), []byte(`{"version":"1.5.20","path":"antigravity","bytes":14}`), 0600); err != nil {
		t.Fatal(err)
	}
	w := post(``, a.ID)
	var response struct {
		AccountID string            `json:"account_id"`
		Quota     acp.QuotaSnapshot `json:"quota"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.AccountID != a.ID || response.Quota.Status != "unsupported" || response.Quota.ReasonCode != "runtime_too_old" {
		t.Fatalf("unsupported response: %d %s", w.Code, w.Body)
	}
	accountDir := filepath.Join(root, "accounts", a.ID)
	if _, err := os.Stat(accountDir); !os.IsNotExist(err) {
		t.Fatalf("old runtime touched account storage: %v", err)
	}
	if err := os.MkdirAll(accountDir, 0700); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	cache, err := json.Marshal(acp.QuotaSnapshot{Status: "ok", Version: "1.5.22", CheckedAt: at, LastAttemptAt: at, Groups: []acp.QuotaGroup{{Name: "All Models"}}})
	if err != nil || os.WriteFile(filepath.Join(accountDir, "quota.json"), cache, 0600) != nil {
		t.Fatal("write cache fixture", err)
	}
	w = serve(srv, request("GET", "/api/antigravity", nil))
	var view struct {
		Quota    *acp.QuotaSnapshot   `json:"quota"`
		Accounts []acp.AccountSummary `json:"accounts"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Quota == nil || view.Quota.Groups[0].Name != "All Models" || len(view.Accounts) != 2 || view.Accounts[0].Quota != nil || view.Accounts[1].Quota == nil {
		t.Fatalf("cached status response: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(accountDir, ".mounted")); !os.IsNotExist(err) {
		t.Fatalf("GET touched mount point: %v", err)
	}
}
