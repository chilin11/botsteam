package remotessh

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRelinkSSHAttestationDoesNotReuseRenamedCachedRoot(t *testing.T) {
	base := t.TempDir()
	old, next, private := filepath.Join(base, "old"), filepath.Join(base, "next"), filepath.Join(base, "private")
	for _, path := range []string{old, private} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	opened, err := OpenFileWorkspace(old, private)
	if errors.Is(err, ErrUnsupported) {
		t.Skip("native workspace identities unavailable")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	before := opened.Ref()
	helper := helperServer{private: private, workspaces: map[string]*FileWorkspace{resolvedWorkspaceKey(before): opened}}
	if err = os.Rename(old, next); err != nil {
		t.Fatal(err)
	}
	input, _ := json.Marshal(map[string]string{"path": next})
	out, err := helper.handleRelinkResolve(frame{Kind: relinkResolveKind, Body: input})
	if err != nil {
		t.Fatal(err)
	}
	var after WorkspaceRef
	canonical, err := filepath.EvalSymlinks(next)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(out, &after); err != nil || after.CanonicalRoot != canonical || after.RootIdentity != before.RootIdentity || after.AuthorityID != "" {
		t.Fatalf("fresh path attestation: %+v %v", after, err)
	}
	if len(helper.workspaces) != 1 || opened.Ref() != before || resolvedWorkspaceKey(before) == resolvedWorkspaceKey(after) {
		t.Fatal("attestation rewrote an existing frozen workspace")
	}
	if _, err = helper.handleRelinkResolve(frame{Body: input, Run: "model-run"}); !errors.Is(err, ErrEscape) {
		t.Fatalf("accepted attestation from a Run frame: %v", err)
	}
}

func TestRelinkPathUsesRemoteOS(t *testing.T) {
	for _, tc := range []struct {
		os, path string
		ok       bool
	}{
		{"linux", `C:\work`, false}, {"linux", "/work", true},
		{"windows", "/work", false}, {"windows", `C:\work`, true}, {"windows", "c:/work", true},
		{"windows", `C:work`, false}, {"windows", `\\host\share\work`, false},
	} {
		if got := CheckRelinkPath(tc.os, tc.path) == nil; got != tc.ok {
			t.Errorf("CheckRelinkPath(%q, %q) accepted = %v", tc.os, tc.path, got)
		}
	}
}
