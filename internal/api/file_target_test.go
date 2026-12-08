package api_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFileTargetIsHostOnlyAndConfinedToProjectFiles(t *testing.T) {
	f := newBrowserFixture(t)
	p, _ := f.db.GetProject(context.Background(), "proj_botsteam")
	root := p.RootPath
	write := func(name string, mode os.FileMode) {
		os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755)
		if err := os.WriteFile(filepath.Join(root, name), []byte("x\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("docs/guide.md", 0o644)
	write("scripts/run.sh", 0o644)
	write("bin/tool", 0o755)
	write(".env", 0o600)
	write("tools/setup.hta", 0o644)
	write("tools/panel.cpl", 0o644)
	refused := []string{"scripts/run.sh", "bin/tool"}
	if runtime.GOOS == "windows" {
		// Windows has no executable bit (an extensionless file is never run),
		// but ShellExecute runs Windows-only launcher types.
		refused = []string{"scripts/run.sh", "tools/setup.hta", "tools/panel.cpl"}
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkErr := os.Symlink(outside, filepath.Join(root, "hosts-link"))
	body := func(path, action string) string {
		raw, _ := json.Marshal(map[string]string{"project_id": p.ID, "path": path, "action": action})
		return string(raw)
	}
	ctx := context.Background()
	const endpoint = "/api/browser-host/file-target"

	if w := f.request(ctx, "POST", endpoint, "", body("docs/guide.md", "open")); w.Code < 400 {
		t.Fatalf("anonymous file target: %d", w.Code)
	}
	if w := f.request(ctx, "POST", endpoint, f.srv.LoginToken(), body("docs/guide.md", "open")); w.Code < 400 {
		t.Fatalf("UI token must not reach OS file actions: %d", w.Code)
	}
	for _, action := range []string{"reveal", "open"} {
		w := f.request(ctx, "POST", endpoint, browserHostToken, body("docs/guide.md", action))
		var out struct {
			Path   string `json:"path"`
			Remote bool   `json:"remote"`
			Bytes  int64  `json:"bytes"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Path != filepath.Join(root, "docs", "guide.md") || out.Remote || out.Bytes != 2 {
			t.Fatalf("%s guide: %d %s", action, w.Code, w.Body.String())
		}
	}
	for _, name := range refused {
		if w := f.request(ctx, "POST", endpoint, browserHostToken, body(name, "open")); w.Code != 403 || !strings.Contains(w.Body.String(), "file manager") {
			t.Fatalf("open %s must be refused: %d %s", name, w.Code, w.Body.String())
		}
		if w := f.request(ctx, "POST", endpoint, browserHostToken, body(name, "reveal")); w.Code != 200 {
			t.Fatalf("reveal %s: %d %s", name, w.Code, w.Body.String())
		}
	}
	refusedReveal := []string{"../outside.txt", "/etc/hosts", ".env", ".git/config", ""}
	if linkErr == nil {
		refusedReveal = append(refusedReveal, "hosts-link")
	} else if runtime.GOOS != "windows" {
		t.Fatal(linkErr)
	} else {
		t.Logf("symbolic link test unavailable: %v", linkErr)
	}
	for _, name := range refusedReveal {
		if w := f.request(ctx, "POST", endpoint, browserHostToken, body(name, "reveal")); w.Code != 403 && w.Code != 400 {
			t.Fatalf("%q must be refused: %d %s", name, w.Code, w.Body.String())
		}
	}
	if w := f.request(ctx, "POST", endpoint, browserHostToken, body("docs", "reveal")); w.Code != 404 {
		t.Fatalf("directories are not file targets: %d", w.Code)
	}
	if w := f.request(ctx, "POST", endpoint, browserHostToken, body("missing.md", "reveal")); w.Code != 404 {
		t.Fatalf("missing file: %d", w.Code)
	}
	if w := f.request(ctx, "POST", endpoint, browserHostToken, body("docs/guide.md", "delete")); w.Code != 400 {
		t.Fatalf("unknown action: %d", w.Code)
	}
}
