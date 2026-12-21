package worktree

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLinkedCheckoutPathSpelling(t *testing.T) {
	repo := repoWT(t)
	base := filepath.Join(t.TempDir(), "Mixed Case 项目")
	mustWT(t, os.Mkdir(base, 0700))
	mgr := NewManager(base)
	info, err := mgr.Ensure(t.Context(), "project", repo, "Workspace")
	mustWT(t, err)
	dot := filepath.Join(info.CanonicalRoot, ".git")
	raw, err := os.ReadFile(dot)
	mustWT(t, err)
	dir := filepath.FromSlash(strings.TrimPrefix(strings.TrimSpace(string(raw)), "gitdir: "))
	gitPath := func(p string) string {
		p = filepath.ToSlash(p)
		if runtime.GOOS == "windows" {
			p = strings.ToLower(p)
		}
		return p + "\r\n"
	}
	writeWT(t, info.CanonicalRoot, ".git", "gitdir: "+gitPath(dir))
	writeWT(t, dir, "gitdir", gitPath(dot))
	got, err := mgr.Verify(t.Context(), "project", repo, "Workspace")
	mustWT(t, err)
	if got.WorktreeIdentity != info.WorktreeIdentity {
		t.Fatal("identity changed")
	}
}
