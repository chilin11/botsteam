package api_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"botsteam/internal/acp"
	"botsteam/internal/api"
)

func TestAntigravityIsolationCheckContract(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	data := t.TempDir()
	srv.ConfigureServices(api.Services{Antigravity: acp.NewManager(data)})
	const base = "/api/antigravity"
	r := request("POST", base+"/isolation/check", strings.NewReader(`{}`))
	w := serve(srv, r)
	if runtime.GOOS != "windows" {
		if w.Code != 409 {
			t.Fatalf("non-Windows isolation check: %d %s", w.Code, w.Body)
		}
		return
	}
	var status acp.Status
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.Capabilities.IsolationState != "not_installed" || !status.NeedsAccount {
		t.Fatalf("not installed: %d %s", w.Code, w.Body)
	}
	dir := filepath.Join(data, "antigravity")
	bin := filepath.Join(dir, "versions", "1.5.26", "agy.exe")
	if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	meta := `{"version":"1.5.26","path":"agy.exe","bytes":7,"sha512":"` + strings.Repeat("a", 128) + `"}`
	if err := os.WriteFile(filepath.Join(dir, "active.json"), []byte(meta), 0600); err != nil {
		t.Fatal(err)
	}
	w = serve(srv, request("POST", base+"/isolation/check", strings.NewReader(`{}`)))
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.Capabilities.IsolationState != "checking" || status.Capabilities.LocalACP {
		t.Fatalf("offline check response: %d %s", w.Code, w.Body)
	}
	for _, tc := range []struct{ endpoint, body, message string }{
		{"/accounts/new", `{}`, acp.ErrIsolationUnverified.Error()},
		{"/accounts/select", `{"id":"local"}`, acp.ErrLocalAccountConsent.Error()},
	} {
		w = serve(srv, request("POST", base+tc.endpoint, strings.NewReader(tc.body)))
		if w.Code != 409 || !strings.Contains(w.Body.String(), tc.message) {
			t.Fatalf("%s: %d %s", tc.endpoint, w.Code, w.Body)
		}
	}
}
