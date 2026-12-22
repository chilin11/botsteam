package permissions_test

import (
	"botsteam/internal/permissions"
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
		"gh pr -R o/r merge 12", "gh pr --repo o/r merge 12", "gh workflow run deploy.yml", "glab mr accept 3", "glab ci run",
		"gh api -X PUT repos/o/r/pulls/1/merge", "gh api repos/o/r/pulls/1/merge --method=PUT", "gh api -XPUT 'repos/o/r/pulls/1/merge'",
		"gh api \\\n  --method PUT \\\n  repos/$R/pulls/$N/merge", `sh -c "gh api -X PUT repos/o/r/pulls/1/merge"`,
		"gh api repos/o/r/releases -f tag_name=v1", "gh api repos/o/r/actions/workflows/1/dispatches -f ref=main",
		"gh api repos/o/r/releases && gh api -X PATCH repos/o/r/git/refs/heads/main -f sha=1",
		"gh api graphql -f query='mutation { mergePullRequest(input: {pullRequestId: \"x\"}) { clientMutationId } }'",
		"glab api -X PUT projects/1/merge_requests/2/merge", "glab api projects/1/pipeline -f ref=main",
	} {
		if !permissions.PublishCommand(command) {
			t.Errorf("not treated as publishing: %q", command)
		}
	}
	for _, command := range []string{"git status", "git commit -m push", "git pull", "npm install", "gh pr view 1", "git log | grep fix",
		"gh workflow list", "gh workflow view run", "gh api repos/o/r/releases", "gh api -X GET repos/o/r/releases -f per_page=5",
		"gh api repos/o/r/issues/1/comments -f body=done", "gh api graphql -f query='query { viewer { login } }'",
		"gh api repos/o/r/releases; gh api repos/o/r/issues/1/comments -f body=done", "gh api repos/o/r/pulls/1", "glab ci status",
	} {
		if permissions.PublishCommand(command) {
			t.Errorf("ordinary command treated as publishing: %q", command)
		}
	}
}

func TestAutoApproveRunNeverWaitsButKeepsRoleLimits(t *testing.T) {
	var audit []permissions.Request
	b := permissions.New(50*time.Millisecond, func(r permissions.Request) { audit = append(audit, r) })
	ctx := t.Context()
	root := t.TempDir()
	auto := permissions.Run{RunID: "loop", ProjectID: "p", Root: root, AutoApprove: true}
	chat := permissions.Run{RunID: "chat", ProjectID: "p", Root: root}
	readOnly := permissions.Run{RunID: "ro", ProjectID: "p", Root: root, AutoApprove: true, ReadOnly: true}
	noShell := permissions.Run{RunID: "role", ProjectID: "p", Root: root, AutoApprove: true, ToolCapabilities: []string{"files"}}
	for _, run := range []permissions.Run{auto, chat, readOnly, noShell} {
		_, done := b.Register(ctx, run)
		defer done()
	}
	for _, x := range [][2]string{{"shell", "git push --force"}, {"shell", "sudo id"}, {"sudo", "id"}, {"shell", "kubectl apply -f x"}, {"file_write", filepath.Join(root, ".npmrc")},
		{"computer_control", "click"}, {"plugin_execute", "x"}, {"mcp_execute", "x"}, {"network", "x"}, {"browser_control", "x"}} {
		if status, err := b.AskStatus(ctx, auto, x[0], x[1], "why"); err != nil || status != "allowed_policy" {
			t.Fatalf("%v: %s %v", x, status, err)
		}
		if last := audit[len(audit)-1]; last.Status != "allowed_policy" || !strings.HasPrefix(last.Reason, "Approved automatically") {
			t.Fatalf("audit does not explain the grant: %+v", last)
		}
	}
	if err := b.AskOnce(ctx, auto, "call", "shell", "npm run dev", ""); err != nil {
		t.Fatal(err)
	}
	if err := b.AskFileOnce(ctx, auto, "env", "read", filepath.Join(root, ".env")); err != nil {
		t.Fatal(err)
	}
	if len(b.PendingRuns()) != 0 {
		t.Fatal("automatic run left an approval card")
	}
	for _, run := range []permissions.Run{readOnly, noShell} {
		if err := b.Ask(ctx, run, "shell", "echo x", ""); !errors.Is(err, permissions.ErrDenied) {
			t.Fatal("automatic approval widened the role:", run.RunID, err)
		}
	}
	chat.AutoApprove = true // the caller's copy is not authority; only registration is
	if err := b.Ask(ctx, chat, "shell", "echo x", ""); !errors.Is(err, permissions.ErrDenied) {
		t.Fatal("ordinary chat inherited automatic approval:", err)
	}
}
