package permissions

import (
	"context"
	"testing"
	"time"
)

func TestShellPolicyDoesNotAuthorizeManagedSudo(t *testing.T) {
	broker := New(10*time.Millisecond, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := Run{RunID: "run", ProjectID: "p", Root: t.TempDir(), ToolCapabilities: []string{"shell"}}
	token, done := broker.Register(ctx, run)
	defer done()
	live, _ := broker.Lookup(token)
	if err := broker.SetPolicy(Policy{ProjectID: "p", Root: run.Root, Capabilities: []string{"shell"}}); err != nil {
		t.Fatal(err)
	}
	if err := broker.Ask(ctx, live, "sudo", "fixture", "root"); err == nil {
		t.Fatal("Shell policy authorized sudo")
	}
	if err := broker.SetPolicy(Policy{ProjectID: "p", Root: run.Root, Capabilities: []string{"shell", "sudo"}}); err != nil {
		t.Fatal(err)
	}
	if err := broker.Ask(ctx, live, "sudo", "fixture", "root"); err != nil {
		t.Fatal(err)
	}
	if (Run{ToolCapabilities: []string{}}).AllowsPermission("sudo") {
		t.Fatal("disabled role acquired sudo")
	}
}
