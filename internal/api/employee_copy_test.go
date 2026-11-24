package api_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"unicode"
)

func TestEmployeePresetCopyIsReadOnlyAndRequiresExactInstructions(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	type row struct {
		ID           string                       `json:"id"`
		Instructions string                       `json:"instructions"`
		Copy         map[string]map[string]string `json:"preset_copy"`
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request("GET", "/api/employees", nil))
	var rows []row
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 7 {
		t.Fatal("expected the seven seeded profiles")
	}
	for _, e := range rows {
		if e.Instructions == "" || e.Copy["instructions"]["zh"] != e.Instructions {
			t.Errorf("%s: the stored seed and Chinese display text disagree", e.ID)
		}
		for _, field := range []string{"summary", "instructions"} {
			pair := e.Copy[field]
			if pair["zh"] == "" || pair["en"] == "" || bytes.ContainsFunc([]byte(pair["en"]), func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
				t.Errorf("%s: missing or untranslated %s", e.ID, field)
			}
		}
	}
	update := func(url string, fields map[string]any, status int) row {
		t.Helper()
		body, _ := json.Marshal(fields)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, request("POST", url, bytes.NewReader(body)))
		var e row
		if rec.Code != status || json.Unmarshal(rec.Body.Bytes(), &e) != nil {
			t.Fatalf("update: HTTP %d", rec.Code)
		}
		return e
	}
	seed := rows[0]
	url := "/api/employees/" + seed.ID
	if e := update(url, map[string]any{"name": "Custom display name"}, 200); e.Copy == nil || e.Instructions != seed.Instructions {
		t.Fatal("renaming changed untouched instructions")
	}
	for _, text := range []string{seed.Instructions + "\n", seed.Copy["instructions"]["en"], "", "自定义 / Custom"} {
		e := update(url, map[string]any{"instructions": text, "preset_copy": seed.Copy}, 200)
		if e.Copy != nil || e.Instructions != text {
			t.Fatal("user instructions were replaced or labeled as a preset")
		}
	}
	if e := update("/api/employees", map[string]any{"name": "Another Bot", "instructions": seed.Instructions}, 201); e.Copy != nil {
		t.Fatal("a custom role was matched just by its text")
	}
}
