package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/api"
	"botsteam/internal/piruntime"
)

func TestCacheWarmingSettingsPersistPreserveAndRejectStaleWrites(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	data := t.TempDir()
	srv.ConfigureServices(api.Services{DataDir: data})
	call := func(method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request(method, "/api/pi/cache-warming", strings.NewReader(body)))
		return w
	}
	get := func() piruntime.CacheWarmingSettings {
		w := call("GET", "")
		var config piruntime.CacheWarmingSettings
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &config) != nil || config.Revision == "" || strings.Contains(w.Body.String(), "private-fixture") {
			t.Fatal(w.Code, w.Body.String())
		}
		return config
	}
	if config := get(); config.Mode != "off" {
		t.Fatal("default must not enable paid warming", config)
	}
	agent := filepath.Join(data, "agent")
	if err := os.MkdirAll(agent, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(agent, "settings.json")
	original := `{"defaultModel":"private-fixture","compaction":{"enabled":false},"future":{"keep":true}}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"idle", "streaming", "off"} {
		current := get()
		body, _ := json.Marshal(piruntime.CacheWarmingSettings{Mode: mode, Revision: current.Revision})
		w := call("POST", string(body))
		if w.Code != 200 || get().Mode != mode || strings.Contains(w.Body.String(), "private-fixture") {
			t.Fatal(w.Code, w.Body.String())
		}
		if w := call("POST", string(body)); w.Code != 409 {
			t.Fatal("stale write accepted", w.Code)
		}
		var settings map[string]json.RawMessage
		raw, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(raw, &settings) != nil || string(settings["defaultModel"]) != `"private-fixture"` || string(settings["compaction"]) != `{"enabled":false}` || string(settings["future"]) != `{"keep":true}` {
			t.Fatal("unrelated Pi settings overwritten", string(raw), err)
		}
	}
	before, _ := os.ReadFile(path)
	for _, body := range []string{`{}`, `{"cache_warming":"on","revision":"bad"}`, `{"cache_warming":"idle"}`} {
		if w := call("POST", body); w.Code != 400 {
			t.Fatal("invalid mode/revision accepted", w.Code, body)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("invalid request changed the settings")
	}
	if err := os.WriteFile(path, []byte(`null`), 0600); err != nil {
		t.Fatal(err)
	}
	if w := call("GET", ""); w.Code != 500 {
		t.Fatal("invalid stored settings silently reset", w.Code)
	}
}
