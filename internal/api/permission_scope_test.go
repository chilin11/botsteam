package api

import (
	"botsteam/internal/permissions"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPermissionLongShellTailClassifiedBeforeDisplay(t *testing.T) {
	s := &Server{}
	run := permissions.Run{RunID: "r", ProjectID: "p", Root: t.TempDir()}
	ctx := t.Context()
	for _, tail := range []string{"git push", "sudo id"} {
		raw := strings.Repeat("x", 9000) + "; " + tail
		input, _ := json.Marshal(map[string]string{"command": raw})
		cap, res, reason, err := s.builtinPermission(run, "bash", input)
		if err != nil || res != raw {
			t.Fatal("truncated command", err)
		}
		var b *permissions.Broker
		b = permissions.New(time.Second, func(req permissions.Request) {
			if req.Status != "pending" {
				return
			}
			if req.AllowedScopes[0] != "once" || req.RunAllowed || len(req.Resource) > 4100 || b.ResolveScope(req.ID, true, "run") == nil {
				t.Fatal("unsafe scope")
			}
			if err := b.Resolve(req.ID, false); err != nil {
				t.Fatal(err)
			}
		})
		_, cleanup := b.Register(ctx, run)
		if b.Ask(ctx, run, cap, res, reason) == nil {
			t.Fatal("allowed")
		}
		cleanup()
	}
}

func TestPermissionSSHRelativeCredentialScope(t *testing.T) {
	ctx := t.Context()
	root := "/home/.botsteam/repo"
	run := permissions.Run{RunID: "r", ProjectID: "p", Root: permissions.RemoteRootKey("host", root)}
	s := &Server{}
	var pending int
	b := permissions.New(time.Second, func(req permissions.Request) {
		if req.Status != "pending" {
			return
		}
		pending++
		if req.CallID != "edit-call" || req.RunAllowed || req.AllowedScopes[0] != "once" {
			t.Fatal("missing bound once approval")
		}
		if err := s.services.Permissions.Resolve(req.ID, true); err != nil {
			t.Fatal(err)
		}
	})
	s.services.Permissions = b
	_, done := b.Register(ctx, run)
	defer done()
	if err := b.SetDefaultMode("trusted"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".env", "dir/.env.local", "credentials/config"} {
		if _, err := sshRelative(root, root+"/"+name, false); err == nil {
			t.Fatal("protected path accepted", name)
		}
	}
	clean, err := sshRelative(root, "config/.npmrc", false)
	if err != nil {
		t.Fatal(err)
	}
	resource := remoteResource(root, clean)
	edit := func(version string) error {
		return s.authorizeFileOperation(ctx, run, "edit-call", "edit", resource, version, "", "file_write", permissions.ClassifyPath(clean))
	}
	if err := edit(""); err != nil || pending != 1 {
		t.Fatal("credential pre-read bypassed approval", err)
	}
	if err := b.BindCredentialEditSnapshot(run, "edit-call", resource, "v1"); err != nil {
		t.Fatal(err)
	}
	if edit("v2") == nil || edit("v1") != nil || edit("v1") == nil || pending != 1 {
		t.Fatal("SSH credential snapshot changed or replayed")
	}
}
