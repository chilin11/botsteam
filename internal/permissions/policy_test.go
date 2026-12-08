package permissions_test

import (
	"botsteam/internal/permissions"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func pendingRequest(t *testing.T, b *permissions.Broker) permissions.Request {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		for _, r := range b.List("") {
			if r.Status == "pending" {
				return r
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no pending approval")
	return permissions.Request{}
}
func TestProjectPoliciesPersistAndRemainScopedRevocable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "permissions.json")
	root := filepath.Join(dir, "workspace")
	b := permissions.New(time.Second, nil)
	if err := b.LoadPolicies(path); err != nil {
		t.Fatal(err)
	}
	p := permissions.Policy{ProjectID: "p", Root: root, Capabilities: []string{"file_write", "shell"}}
	if err := b.SetPolicy(p); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0600 { // Windows has no POSIX mode bits; the profile ACL keeps it private
		t.Fatal("policy file is not private")
	}
	b = permissions.New(time.Second, nil)
	if err := b.LoadPolicies(path); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := permissions.Run{RunID: "one", ProjectID: "p", Root: root}
	_, cleanup := b.Register(ctx, run)
	defer cleanup()
	for i := 0; i < 2; i++ {
		if err := b.Ask(ctx, run, "shell", "echo fixture", "test"); err != nil {
			t.Fatal(err)
		}
	}
	if len(b.List("p")) != 0 {
		t.Fatal("granted calls still require repeated approvals")
	}
	copy := b.Policy("p", root)
	copy.Capabilities[0] = "computer_control"
	if b.Policy("p", root).Capabilities[0] == "computer_control" {
		t.Fatal("policy exposed mutable state")
	}
	for _, other := range []permissions.Run{{RunID: "otherproject", ProjectID: "q", Root: root}, {RunID: "otherroot", ProjectID: "p", Root: root + "-other"}} {
		_, done := b.Register(ctx, other)
		short, stop := context.WithTimeout(ctx, 10*time.Millisecond)
		err := b.Ask(short, other, "shell", "echo fixture", "test")
		stop()
		done()
		if err == nil {
			t.Fatal("project/root grant leaked")
		}
	}
	if err := b.SetPolicy(permissions.Policy{ProjectID: "p", Root: root, Capabilities: []string{}}); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- b.Ask(ctx, run, "shell", "echo fixture", "test") }()
	req := pendingRequest(t, b)
	if err := b.Resolve(req.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if len(b.Policy("p", root).Capabilities) != 0 {
		t.Fatal("one-shot consent became persistent")
	}
	cancel()
	if err := b.Ask(context.Background(), run, "shell", "echo fixture", "test"); err == nil {
		t.Fatal("cancelled run granted")
	}
}
func TestResolveProjectGrantOnlyForLiveRequest(t *testing.T) {
	b := permissions.New(time.Second, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := permissions.Run{RunID: "r", ProjectID: "p", Root: t.TempDir()}
	_, done := b.Register(ctx, run)
	defer done()
	result := make(chan error, 1)
	go func() { result <- b.Ask(ctx, run, "file_write", "index.html", "test") }()
	req := pendingRequest(t, b)
	if err := b.ResolveScope(req.ID, true, "project"); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := b.Ask(ctx, run, "file_write", "hello.html", "test"); err != nil {
		t.Fatal(err)
	}
	if err := b.ResolveScope(req.ID, true, "project"); err == nil {
		t.Fatal("replayed approval accepted")
	}
	if len(b.Policy("p", run.Root).Capabilities) != 1 {
		t.Fatal("wrong grant")
	}
	if err := b.SetPolicy(permissions.Policy{ProjectID: "p", Root: run.Root, Capabilities: []string{"all"}}); err == nil {
		t.Fatal("unknown capability accepted")
	}
}
func TestPolicyLoadAndPersistenceFailuresFailClosed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "permissions.json")
	os.WriteFile(path, []byte(`{"broken"`), 0600)
	b := permissions.New(time.Second, nil)
	if err := b.LoadPolicies(path); err == nil {
		t.Fatal("corrupt policy accepted")
	}
	os.Remove(path)
	if err := b.LoadPolicies(path); err != nil {
		t.Fatal(err)
	}
	os.Mkdir(path, 0700)
	if err := b.SetPolicy(permissions.Policy{ProjectID: "p", Root: dir, Capabilities: []string{"shell"}}); err == nil {
		t.Fatal("persistence failure ignored")
	}
	if len(b.Policy("p", dir).Capabilities) != 0 {
		t.Fatal("failed save applied grant")
	}
}

func TestPolicyRejectsOversizeSaveWithoutApplyingGrant(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "permissions.json")
	b := permissions.New(time.Second, nil)
	if err := b.LoadPolicies(path); err != nil {
		t.Fatal(err)
	}
	if err := b.SetPolicy(permissions.Policy{ProjectID: "p", Root: dir, Capabilities: []string{"file_write"}}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	if err := b.SetPolicy(permissions.Policy{ProjectID: string(make([]byte, 128*1024)), Root: dir, Capabilities: []string{"shell"}}); err == nil {
		t.Fatal("oversized serialized policy accepted")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || len(b.Policy("p", dir).Capabilities) != 1 {
		t.Fatal("failed save changed policy")
	}
}
