//go:build darwin || linux

package api

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/store"
	"golang.org/x/sys/unix"
)

func checkNativeFallback(t *testing.T, f *restoreFixture, retained int) {
	t.Helper()
	chains, err := f.db.NativePublications(t.Context(), "restore-task")
	f.must(err)
	if chain := chains["app.txt"]; len(chain) != 1 || chain[0].Published {
		t.Fatal(chains)
	}
	dir, err := f.db.RecoveryDataDir(t.Context())
	f.must(err)
	db, err := sql.Open("sqlite3", filepath.Join(dir, "workbench.db"))
	f.must(err)
	defer db.Close()
	var count int
	f.must(db.QueryRow("SELECT count(*) FROM retained_files").Scan(&count))
	if count != retained {
		t.Fatalf("retained %d, want %d", count, retained)
	}
	objects, err := filepath.Glob(filepath.Join(dir, vaultName, "native-*"))
	f.must(err)
	if len(objects) != retained {
		t.Fatal(objects)
	}
	tmp, err := filepath.Glob(filepath.Join(f.root, ".botsteam-write-*"))
	f.must(err)
	if len(tmp) != 0 {
		t.Fatal(tmp)
	}
}

func TestNativeCheckpointFallback(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    os.FileMode
		failure error
	}{
		{name: "nested"}, {name: "unavailable"}, {name: "hardlink"},
		{name: "setuid", mode: os.ModeSetuid}, {name: "setgid", mode: os.ModeSetgid}, {name: "sticky", mode: os.ModeSticky},
		{name: "cross-volume", failure: unix.EXDEV}, {name: "enosys", failure: unix.ENOSYS}, {name: "einval", failure: unix.EINVAL}, {name: "enotsup", failure: unix.ENOTSUP}, {name: "eopnotsupp", failure: unix.EOPNOTSUPP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupRestore(t, false)
			path := filepath.Join(f.root, "app.txt")
			switch tc.name {
			case "nested":
				f.s.services.DataDir = filepath.Join(f.root, ".botsteam")
				f.must(os.Mkdir(f.s.services.DataDir, 0700))
			case "unavailable":
				f.s.services.DataDir = t.TempDir()
				f.must(os.WriteFile(filepath.Join(f.s.services.DataDir, vaultName), nil, 0600))
			case "hardlink":
				f.must(os.Link(path, filepath.Join(f.root, "alias")))
			}
			if tc.mode != 0 {
				if tc.mode == os.ModeSetgid {
					// Darwin silently clears setgid for an inherited group outside our groups.
					f.must(os.Chown(path, -1, os.Getegid()))
				}
				f.must(os.Chmod(path, 0644|tc.mode))
				st, err := os.Stat(path)
				f.must(err)
				if st.Mode()&tc.mode == 0 {
					t.Fatalf("fixture mode %v missing from %v", tc.mode, st.Mode())
				}
			}
			failed := false
			if tc.failure != nil {
				f.s.nativeRename = func(fd int, from string, dest int, to string, swap bool) error {
					if swap || tc.failure == unix.EXDEV {
						failed = true
						return tc.failure
					}
					return restoreRename(fd, from, dest, to, swap)
				}
			}
			if tc.name == "nested" {
				f.call("POST", "/api/runtime/file", f.token, false, map[string]any{"name": "edit", "call_id": "edit-app", "args": map[string]string{"path": "app.txt", "content": "after\n", "expected_version": fileVersion([]byte("before\n"))}}, 200)
			} else {
				f.write("app.txt", "after\n")
			}
			if tc.failure != nil && !failed {
				t.Fatal("rename failure not exercised")
			}
			if f.read("app.txt") != "after\n" || tc.name == "hardlink" && f.read("alias") != "before\n" {
				t.Fatal("wrong replacement")
			}
			checkNativeFallback(t, f, 0)
			if tc.name != "nested" {
				return
			}
			f.finish()
			if v := f.post("restore-preview", map[string]string{"scope": "file", "path": "app.txt"}, 409); v["reason"] != "untracked_or_external_edits" {
				t.Fatal(v)
			}
			review := f.call("GET", "/api/tasks/restore-task/review?project_id="+f.project, f.s.LoginToken(), false, nil, 200)
			if len(review["files"].([]any)) != 1 {
				t.Fatal(review)
			}
			r := httptest.NewRequest("GET", "http://localhost:8099/api/conversations/recent?include_status=1", nil)
			r.RemoteAddr = "127.0.0.1:1234"
			r.Header.Set("Authorization", "Bearer "+f.s.LoginToken())
			w := httptest.NewRecorder()
			f.s.ServeHTTP(w, r)
			var rows []store.RecentStatus
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 1 || rows[0].Status != "idle" {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
}

func TestNativeFallbackRejectsConcurrentChanges(t *testing.T) {
	for _, change := range []string{"content", "deleted", "mode", "displaced"} {
		t.Run(change, func(t *testing.T) {
			f := setupRestore(t, false)
			path := filepath.Join(f.root, "app.txt")
			f.s.nativeRename = func(fd int, from string, dest int, to string, swap bool) error {
				if !swap {
					return restoreRename(fd, from, dest, to, false)
				}
				switch change {
				case "content":
					f.put("app.txt", "external")
				case "deleted":
					f.must(os.Remove(path))
				case "mode":
					f.must(os.Chmod(path, 0400))
				case "displaced":
					f.must(restoreRename(fd, from, dest, to, true))
					f.put("app.txt", "external")
					return nil
				}
				return unix.EINVAL
			}
			f.call("POST", "/api/runtime/file", f.token, false, map[string]any{"name": "write", "call_id": "write-app", "args": map[string]string{"path": "app.txt", "content": "after"}}, 409)
			st, err := os.Stat(path)
			switch change {
			case "deleted":
				if !os.IsNotExist(err) {
					t.Fatal(err)
				}
			case "mode":
				if err != nil || st.Mode().Perm() != 0400 || f.read("app.txt") != "before\n" {
					t.Fatal(st, err)
				}
			default:
				if f.read("app.txt") != "external" {
					t.Fatal("concurrent write overwritten")
				}
			}
			retained := 0
			if change == "displaced" {
				retained = 1
			}
			checkNativeFallback(t, f, retained)
		})
	}
}

func TestNativeFallbackBlocksWholeTurnOutsideDiff(t *testing.T) {
	f := setupRestore(t, true)
	f.must(os.Link(filepath.Join(f.root, "app.txt"), filepath.Join(t.TempDir(), "link")))
	f.write("app.txt", "before\n")
	f.write("created.txt", "new\n")
	f.finish()
	if v := f.post("restore-preview", map[string]string{"scope": "turn"}, 409); v["reason"] != "untracked_or_external_edits" {
		t.Fatal(v)
	}
	f.post("restore-preview", map[string]string{"scope": "file", "path": "created.txt"}, 200)
}
