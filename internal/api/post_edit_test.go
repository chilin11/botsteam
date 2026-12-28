package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/diagnostics"
	"botsteam/internal/permissions"
)

func TestPostEditDeltaAndSSHBaseline(t *testing.T) {
	t.Setenv("BOTSTEAM_POST_EDIT_DIAGNOSTICS", "1")
	s := &Server{}
	before := "package p\nvar x = )\n"
	after := "package p\n// moved\nvar x = )\n"
	for _, tc := range []struct {
		name, path, before, after, reason string
		exact                             bool
	}{
		{"shifted", "p.go", before, after, "", true},
		{"unknown ssh CAS", "p.go", before, after, "baseline_unknown", false},
		{"sensitive before", "p.go", before + "// password=hidden", after, "private", true},
		{"sensitive after", "p.go", before, after + "// password=hidden", "private", true},
		{"sensitive path", "secrets/file.go", before, after, "private", true},
		{"credential", ".netrc", before, after, "private", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := publishedEdit{path: tc.path, before: tc.before, after: tc.after, existed: true, exact: tc.exact, result: map[string]any{"ok": true}}
			w := httptest.NewRecorder()
			p.respond(t.Context(), s, w, permissions.Run{Root: permissions.RemoteRootKey("host", "root")}, "call")
			var response struct {
				OK          bool               `json:"ok"`
				ImpactPath  string             `json:"impact_path"`
				Diagnostics diagnostics.Result `json:"diagnostics"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 200 || !response.OK || strings.Contains(w.Body.String(), "hidden") {
				t.Fatal(w.Code, w.Body.String(), err)
			}
			if (tc.reason == "" && response.ImpactPath != tc.path) || (tc.reason != "" && response.ImpactPath != "") {
				t.Fatalf("unexpected impact path %q", response.ImpactPath)
			}
			got := response.Diagnostics
			if got.Reason != tc.reason || len(got.Errors) != 0 || (tc.reason == "") != (got.Status == "checked") {
				t.Fatal(got)
			}
		})
	}
}

func TestPostEditDeadlineDoesNotRollbackPublication(t *testing.T) {
	t.Setenv("BOTSTEAM_POST_EDIT_DIAGNOSTICS", "1")
	dir := t.TempDir()
	p := publishedEdit{path: "file.go", after: "package p\nvar x=)", exact: true, result: map[string]any{"ok": true, "changes": lineChanges{Added: 2}}}
	filename := filepath.Join(dir, p.path)
	if err := os.WriteFile(filename, []byte(p.after), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	w := httptest.NewRecorder()
	p.respond(ctx, &Server{}, w, permissions.Run{Root: dir}, "call")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) || !strings.Contains(w.Body.String(), `"reason":"timeout"`) || !strings.Contains(w.Body.String(), `"added":2`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if content, err := os.ReadFile(filename); err != nil || string(content) != p.after {
		t.Fatal("lost publication", err)
	}
}
