//go:build linux || darwin

package api

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRemoteFileTargetCopiesDataOnlyIntoPrivateCache(t *testing.T) {
	w, apk := downloadFixture(t)
	cache := filepath.Join(t.TempDir(), "remote-open")
	stale := filepath.Join(cache, "stale")
	os.MkdirAll(stale, 0o700)
	old := time.Now().Add(-8 * 24 * time.Hour)
	os.Chtimes(stale, old, old)

	target, size, err := copyRemoteTarget(context.Background(), w, cache, "proj_remote", "build/app.apk")
	if err != nil || size != int64(len(apk)) || filepath.Base(target) != "app.apk" || filepath.Dir(filepath.Dir(target)) != cache {
		t.Fatalf("copy apk: %q %d %v", target, size, err)
	}
	if data, _ := os.ReadFile(target); !bytes.Equal(data, apk) {
		t.Fatal("multi-chunk copy differs from the remote file")
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("week-old cache entries should be pruned")
	}
	again, _, err := copyRemoteTarget(context.Background(), w, cache, "proj_remote", "build/app.apk")
	if err != nil || again != target {
		t.Fatalf("same remote file should reuse its cache slot: %q %v", again, err)
	}
	other, _, _ := copyRemoteTarget(context.Background(), w, cache, "proj_other", "build/app.apk")
	if other == target {
		t.Fatal("projects must not share cache slots")
	}

	script, _, err := copyRemoteTarget(context.Background(), w, cache, "proj_remote", "gradlew")
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(script); st.Mode().Perm() != 0o600 {
		t.Fatalf("remote copies must be owner-only data, got %v", st.Mode())
	}
	if parts, _ := filepath.Glob(filepath.Join(cache, "*", ".partial-*")); len(parts) != 0 {
		t.Fatalf("temporary files left behind: %v", parts)
	}
	for _, name := range []string{".env", "hosts-link", "missing.txt"} {
		if _, _, err := copyRemoteTarget(context.Background(), w, cache, "proj_remote", name); err == nil {
			t.Fatalf("%s must not be copied", name)
		}
	}
}

func TestLaunchableFilesAreRevealOnly(t *testing.T) {
	for name, want := range map[string]bool{"a.md": false, "photo.PNG": false, "run.SH": true, "App.app": true, "x.command": true, "tool.py": true, "setup.exe": true, "link.webloc": true} {
		if got := launchable(name, 0o644); got != want {
			t.Errorf("launchable(%q) = %v", name, got)
		}
	}
	if !launchable("bin/tool", 0o755) {
		t.Error("execute bits make a file launchable")
	}
}
