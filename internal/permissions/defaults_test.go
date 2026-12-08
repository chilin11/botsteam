package permissions_test

import (
	"botsteam/internal/permissions"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDefaultModePersistsAndAppliesToNewConversations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permissions.json")
	b := permissions.New(time.Second, nil)
	if err := b.LoadPolicies(path); err != nil {
		t.Fatal(err)
	}
	if b.DefaultPolicy().Mode != "ask" {
		t.Fatal("unsafe initial default")
	}
	if err := b.SetDefaultMode("trusted"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path + ".default")
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 { // Windows has no POSIX mode bits; the profile ACL keeps it private
		t.Fatal("default not private", err)
	}
	b = permissions.New(time.Second, nil)
	if err := b.LoadPolicies(path); err != nil {
		t.Fatal(err)
	}
	if b.DefaultPolicy().Mode != "trusted" {
		t.Fatal("default lost on restart")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, run := range []permissions.Run{
		{RunID: "conversation-one", ProjectID: "p", Root: t.TempDir()},
		{RunID: "conversation-two", ProjectID: "p", Root: t.TempDir()},
		{RunID: "new-workspace", ProjectID: "q", Root: t.TempDir()},
		{RunID: "ssh-conversation", ProjectID: "ssh", Root: permissions.RemoteRootKey("host", "root")},
	} {
		_, done := b.Register(ctx, run)
		if err := b.Ask(ctx, run, "shell", "echo test", "fixture"); err != nil {
			t.Fatal(run.RunID, err)
		}
		done()
		state := b.PolicyState(run.ProjectID, run.Root)
		if !state.InheritsDefault || !slices.Contains(state.Capabilities, "file_write") {
			t.Fatal(state)
		}
		for _, cap := range []string{"sudo", "computer_observe", "computer_control"} {
			if slices.Contains(state.Capabilities, cap) {
				t.Fatal("high privilege silently inherited", cap)
			}
		}
	}
	copy := b.DefaultPolicy()
	copy.Capabilities[0] = "sudo"
	if slices.Contains(b.DefaultPolicy().Capabilities, "sudo") {
		t.Fatal("mutable default leaked")
	}
	if err := b.SetDefaultMode("ask"); err != nil {
		t.Fatal(err)
	}
	if len(b.Policy("new", t.TempDir()).Capabilities) != 0 {
		t.Fatal("default revoke ignored")
	}
}

func TestDefaultModePreservesExplicitRevocationAndRootFence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permissions.json")
	root := t.TempDir()
	b := permissions.New(time.Second, nil)
	if err := b.LoadPolicies(path); err != nil {
		t.Fatal(err)
	}
	if err := b.SetPolicy(permissions.Policy{ProjectID: "p", Root: root, Capabilities: []string{}}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	if err := b.SetDefaultMode("trusted"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("default rewrote explicit policies")
	}
	for _, checkedRoot := range []string{root, root + "-moved"} {
		state := b.PolicyState("p", checkedRoot)
		if state.InheritsDefault || len(state.Capabilities) != 0 {
			t.Fatal("revoked/root-mismatched policy widened", state)
		}
	}
	if err := b.ResetPolicy("p", root); err != nil {
		t.Fatal(err)
	}
	if !b.PolicyState("p", root).InheritsDefault || len(b.Policy("p", root).Capabilities) != 8 {
		t.Fatal("reset did not inherit")
	}
	b = permissions.New(time.Second, nil)
	if err := b.LoadPolicies(path); err != nil {
		t.Fatal(err)
	}
	if !b.PolicyState("p", root).InheritsDefault {
		t.Fatal("override returned on restart")
	}
}

func TestDefaultModeRejectsInvalidDataAndSaveFailureWithoutGranting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permissions.json")
	b := permissions.New(time.Second, nil)
	if err := b.LoadPolicies(path); err != nil {
		t.Fatal(err)
	}
	if err := b.SetDefaultMode("files"); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path + ".default")
	for _, mode := range []string{"", "custom", "all", "sudo"} {
		if b.SetDefaultMode(mode) == nil {
			t.Fatal("invalid mode accepted", mode)
		}
	}
	after, _ := os.ReadFile(path + ".default")
	if string(before) != string(after) {
		t.Fatal("invalid mode changed disk")
	}
	if err := os.Remove(path + ".default"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".default", 0700); err != nil {
		t.Fatal(err)
	}
	if b.SetDefaultMode("trusted") == nil || b.DefaultPolicy().Mode != "files" {
		t.Fatal("failed save granted access")
	}
	for _, raw := range []string{`{broken`, `{}`, `{"mode":"all"}`, strings.Repeat(" ", 1025)} {
		dir := t.TempDir()
		file := filepath.Join(dir, "permissions.json")
		if err := os.WriteFile(file+".default", []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		fresh := permissions.New(time.Second, nil)
		if fresh.LoadPolicies(file) == nil || fresh.DefaultPolicy().Mode != "ask" {
			t.Fatal("invalid disk default was accepted")
		}
	}
}

func TestDefaultModeDoesNotAnswerPendingAndProjectGrantPreservesInheritance(t *testing.T) {
	b := permissions.New(time.Second, nil)
	if err := b.SetDefaultMode("files"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := permissions.Run{RunID: "r", ProjectID: "p", Root: t.TempDir()}
	_, done := b.Register(ctx, run)
	defer done()
	result := make(chan error, 1)
	go func() { result <- b.Ask(ctx, run, "shell", "echo test", "fixture") }()
	request := pendingRequest(t, b)
	if err := b.SetDefaultMode("trusted"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		t.Fatal("default answered pending approval", err)
	default:
	}
	if err := b.ResolveScope(request.ID, true, "project"); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	state := b.PolicyState("p", run.Root)
	if state.InheritsDefault || len(state.Capabilities) != 8 {
		t.Fatal("project grant dropped inherited capabilities", state)
	}
}

func TestResetPolicySaveFailureDoesNotRemoveExplicitDenial(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permissions.json")
	root := t.TempDir()
	b := permissions.New(time.Second, nil)
	if err := b.LoadPolicies(path); err != nil {
		t.Fatal(err)
	}
	if err := b.SetDefaultMode("trusted"); err != nil {
		t.Fatal(err)
	}
	if err := b.SetPolicy(permissions.Policy{ProjectID: "p", Root: root, Capabilities: []string{}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if b.ResetPolicy("p", root) == nil {
		t.Fatal("failed reset succeeded")
	}
	state := b.PolicyState("p", root)
	if state.InheritsDefault || len(state.Capabilities) != 0 {
		t.Fatal("failed reset widened access", state)
	}
}
