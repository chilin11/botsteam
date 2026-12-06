package api

import (
	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLocalFileLockBlocksRealHandlersAndReclaimsAliases(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err = os.Symlink(root, alias); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		t.Logf("symlink privilege unavailable; exercising real handlers without a root alias: %v", err)
		alias = root
	}
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath = root
	if err = db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	base := "one\ntwo\nthree\n"
	path := filepath.Join(root, "file.txt")
	if err = os.WriteFile(path, []byte(base), 0600); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, nil)
	if err = broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: root, Capabilities: []string{"file_write"}}); err != nil {
		t.Fatal(err)
	}
	s := NewServer(db, nil, nil)
	s.ConfigureServices(Services{Permissions: broker})
	run := permissions.Run{RunID: "barrier", TaskID: "writer", ProjectID: p.ID, Root: root}
	token, cleanup := broker.Register(ctx, run)
	defer cleanup()
	run, err = broker.Lookup(token)
	if err != nil {
		t.Fatal(err)
	}
	version := fileVersion([]byte(base))
	editor, _ := json.Marshal(map[string]any{"project_id": p.ID, "path": "file.txt", "version": version, "base": base, "content": "ONE\ntwo\nthree\n"})
	bot, _ := json.Marshal(map[string]any{"name": "edit", "call_id": "publish", "args": map[string]any{"path": "file.txt", "expected_version": version, "content": "one\ntwo\nTHREE\n"}})
	lockName := "./file.txt"
	if st, err := os.Stat(filepath.Join(root, "FILE.TXT")); err == nil && st.Mode().IsRegular() {
		lockName = "./FILE.TXT" // editor and runtime must wait even under different casing
	}
	unlock := lockLocalFile(alias, lockName)
	released := false
	defer func() {
		if !released {
			unlock()
		}
	}()
	done := make(chan *httptest.ResponseRecorder, 2)
	go func() {
		w := httptest.NewRecorder()
		s.handleSaveFile(w, httptest.NewRequest("POST", "/api/file", strings.NewReader(string(editor))))
		done <- w
	}()
	go func() {
		w := httptest.NewRecorder()
		s.serveRuntimeFile(ctx, w, httptest.NewRequest("POST", "/api/runtime/file", strings.NewReader(string(bot))), run)
		done <- w
	}()
	canonical := evalSymlinks(t, filepath.Join(alias, lockName))
	deadline := time.After(3 * time.Second)
	for {
		localFileLocks.Lock()
		l := localFileLocks.paths[canonical]
		refs := 0
		if l != nil {
			refs = l.refs
		}
		localFileLocks.Unlock()
		if refs == 3 {
			break
		}
		select {
		case w := <-done:
			t.Fatalf("handler escaped lock: %d %s", w.Code, w.Body.String())
		case <-deadline:
			t.Fatal("handlers did not reach shared lock")
		case <-time.After(time.Millisecond):
		}
	}
	if raw, _ := os.ReadFile(path); string(raw) != base {
		t.Fatal("published while locked")
	}
	unlock()
	released = true
	a, b := <-done, <-done
	for _, w := range []*httptest.ResponseRecorder{a, b} {
		if w.Code != 200 && w.Code != 409 {
			t.Fatalf("handler %d %s", w.Code, w.Body.String())
		}
	}
	if a.Code == 200 && b.Code == 200 {
		raw, _ := os.ReadFile(path)
		if string(raw) != "ONE\ntwo\nTHREE\n" {
			t.Fatalf("silent overwrite %q", raw)
		}
	}
	localFileLocks.Lock()
	_, exists := localFileLocks.paths[canonical]
	localFileLocks.Unlock()
	if exists {
		t.Fatal("lock entry not reclaimed")
	}
}
