package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// An Agent edit after the editor loaded the file is merged on save when the
// lines differ; a same-line edit is refused and the disk is left untouched.
func TestSaveFileMergesOutsideChange(t *testing.T) {
	srv, s, newReq := setupTestServer(t)
	defer s.Close()
	call := func(body map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, newReq("POST", "/api/file", bytes.NewReader(raw)))
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	read := func() (string, string) {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, newReq("GET", "/api/file?project_id=proj_botsteam&path=merge.txt", nil))
		var out struct{ Content, Version string }
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out.Content, out.Version
	}
	base := "title\nbody\nfooter\n"
	if code, out := call(map[string]any{"project_id": "proj_botsteam", "path": "merge.txt", "content": base, "version": "new"}); code != http.StatusOK {
		t.Fatalf("create: %d %v", code, out)
	}
	_, loaded := read()
	// Another writer (an Agent) changes the last line.
	if code, out := call(map[string]any{"project_id": "proj_botsteam", "path": "merge.txt", "content": "title\nbody\nFOOTER\n", "version": loaded}); code != http.StatusOK {
		t.Fatalf("agent write: %d %v", code, out)
	}
	code, out := call(map[string]any{"project_id": "proj_botsteam", "path": "merge.txt", "content": "TITLE\nbody\nfooter\n", "expected_version": loaded, "base": base})
	if code != http.StatusOK || out["merged"] != true || out["content"] != "TITLE\nbody\nFOOTER\n" {
		t.Fatalf("merge save: %d %v", code, out)
	}
	if content, _ := read(); content != "TITLE\nbody\nFOOTER\n" {
		t.Fatalf("disk after merge: %q", content)
	}
	// Without base the old refusal is unchanged.
	if code, _ := call(map[string]any{"project_id": "proj_botsteam", "path": "merge.txt", "content": "x\n", "expected_version": loaded}); code != http.StatusConflict {
		t.Fatalf("stale save without base: %d", code)
	}
	// Same line edited on both sides: refused, nothing written.
	code, out = call(map[string]any{"project_id": "proj_botsteam", "path": "merge.txt", "content": "title\nmine\nfooter\n", "expected_version": loaded, "base": base})
	if code != http.StatusConflict || out["conflict"] != true {
		t.Fatalf("conflicting save: %d %v", code, out)
	}
	if content, _ := read(); content != "TITLE\nbody\nFOOTER\n" {
		t.Fatalf("conflict changed disk: %q", content)
	}
}
