package permissions_test

import (
	"botsteam/internal/permissions"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPublishCommandMatchesShippingSpellings(t *testing.T) {
	for _, command := range []string{
		"git push origin main", "git -C repo push", `sh -c "git push --force"`, "cd x && git push",
		"gh pr merge 12 --squash", "gh release create v1", "glab mr merge 3", "npm publish", "pnpm publish --access public",
		"yarn npm publish", "cargo publish", "twine upload dist/*", "gem push x.gem", "docker push img:1", "uv publish",
	} {
		if !permissions.PublishCommand(command) {
			t.Errorf("not treated as publishing: %q", command)
		}
	}
	for _, command := range []string{"git status", "git commit -m push", "git pull", "npm install", "gh pr view 1", "git log | grep fix"} {
		if permissions.PublishCommand(command) {
			t.Errorf("ordinary command treated as publishing: %q", command)
		}
	}
}

func TestUnattendedPublishAlwaysAsksOnceDespiteTrustedDefault(t *testing.T) {
	b := permissions.New(time.Second, nil)
	if err := b.LoadPolicies(filepath.Join(t.TempDir(), "permissions.json")); err != nil {
		t.Fatal(err)
	}
	if err := b.SetDefaultMode("trusted"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root := t.TempDir()
	attended := permissions.Run{RunID: "chat", ProjectID: "p", Root: root}
	loop := permissions.Run{RunID: "loop", ProjectID: "p", Root: root, Unattended: true}
	for _, run := range []permissions.Run{attended, loop} {
		_, done := b.Register(ctx, run)
		defer done()
	}
	if err := b.Ask(ctx, attended, "shell", "git push origin main", "fixture"); err != nil {
		t.Fatal("attended trusted run must keep its grant:", err)
	}
	if err := b.Ask(ctx, loop, "shell", "go test ./...", "fixture"); err != nil {
		t.Fatal("ordinary Loop command must keep its grant:", err)
	}

	result := make(chan error, 1)
	go func() { result <- b.Ask(ctx, loop, "shell", "git -C repo push", "fixture") }()
	var pending permissions.Request
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline) && pending.ID == ""; time.Sleep(5 * time.Millisecond) {
		for _, request := range b.List("p") {
			if request.RunID == "loop" && request.Status == "pending" {
				pending = request
			}
		}
	}
	if pending.ID == "" {
		t.Fatal("Loop push was not held for approval")
	}
	if pending.AllowedScopes[0] != "once" || !strings.Contains(pending.Reason, "Unattended Loop") {
		t.Fatalf("Loop push approval must be one-time and explain why: %+v", pending)
	}
	if err := b.ResolveScope(pending.ID, true, "project"); err == nil {
		t.Fatal("Loop push approval accepted a project-wide grant")
	}
	if err := b.Resolve(pending.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, permissions.ErrDenied) {
		t.Fatal("denied Loop push must fail:", err)
	}
}
