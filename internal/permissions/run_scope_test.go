package permissions_test

import (
	"botsteam/internal/permissions"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestPermissionRunScopeAndRisk(t *testing.T) {
	ctx := t.Context()
	b := permissions.New(3*time.Second, nil)
	r := permissions.Run{RunID: "r", TaskID: "t", ProjectID: "p", Root: t.TempDir()}
	_, cleanup := b.Register(ctx, r)
	defer cleanup()
	ask := func(run permissions.Run, cap, res string) (permissions.Request, <-chan error) {
		t.Helper()
		result := make(chan error, 1)
		go func() { result <- b.Ask(ctx, run, cap, res, "reason") }()
		return pendingRequest(t, b), result
	}
	for _, cap := range []string{"shell", "file_write"} {
		req, result := ask(r, cap, "ordinary")
		raw, _ := json.Marshal(req)
		if !strings.Contains(string(raw), `"run_allowed":true`) || strings.Contains(string(raw), "allowed_scopes") {
			t.Fatal(string(raw))
		}
		if err := b.ResolveScope(req.ID, true, "run"); err != nil {
			t.Fatal(err)
		}
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		if status, err := b.AskStatus(ctx, r, cap, "other", ""); err != nil || status != "allowed_run" {
			t.Fatal(status, err)
		}
	}
	if len(b.Policy(r.ProjectID, r.Root).Capabilities) != 0 {
		t.Fatal("persisted")
	}
	for _, x := range [][2]string{{"shell", strings.Repeat("x", 9000) + "; git push"}, {"shell", strings.Repeat("x", 9000) + "; sudo id"}, {"sudo", "id"}, {"file_write", "dir/.npmrc"}} {
		req, result := ask(r, x[0], x[1])
		if req.RunAllowed || req.AllowedScopes[0] != "once" || len(req.Resource) > 4100 {
			t.Fatal(req.ID)
		}
		for _, scope := range []string{"run", "project"} {
			if b.ResolveScope(req.ID, true, scope) == nil {
				t.Fatal(scope)
			}
		}
		if err := b.Resolve(req.ID, false); err != nil {
			t.Fatal(err)
		}
		if <-result == nil {
			t.Fatal("not denied")
		}
	}
	for _, loop := range []bool{false, true} {
		other := r
		other.RunID = "other"
		other.Unattended = loop
		_, done := b.Register(ctx, other)
		req, result := ask(other, "shell", "echo ok")
		if req.RunAllowed == loop || (loop && b.ResolveScope(req.ID, true, "run") == nil) {
			t.Fatal(req)
		}
		done()
		if <-result == nil {
			t.Fatal("sibling inherited")
		}
	}
	req, result := ask(r, "shell", "git push")
	if err := b.SetPolicy(permissions.Policy{ProjectID: r.ProjectID, Root: r.Root, Capabilities: []string{"shell"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.Resolve(req.ID, false); err != nil {
		t.Fatal(err)
	}
	if <-result == nil {
		t.Fatal("policy released once")
	}
	b.InvalidateProjectBinding(r.ProjectID)
	_, again := b.Register(ctx, r)
	defer again()
	_, result = ask(r, "file_write", "ordinary")
	again()
	if <-result == nil {
		t.Fatal("grant survived relink")
	}
}

func TestApprovalDeadlineAndSingleTerminalAudit(t *testing.T) {
	for _, mode := range []string{"late", "timer", "early", "cleanup", "cancel", "invalidate", "race"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := permissions.Run{RunID: "run", ProjectID: "p", Root: "/"}
				pending := make(chan permissions.Request, 1)
				var final []permissions.Request
				b := permissions.New(0, func(req permissions.Request) {
					if req.Status == "pending" {
						pending <- req
						time.Sleep(90 * time.Second)
					} else {
						final = append(final, req)
					}
				})
				_, cleanup := b.Register(ctx, r)
				defer cleanup()
				result := make(chan error, 1)
				go func() { result <- b.Ask(ctx, r, "shell", "echo", "") }()
				req := <-pending
				if req.ExpiresAt.Sub(req.CreatedAt) != 2*time.Minute {
					t.Fatal(req)
				}
				want := "expired"
				switch mode {
				case "early":
					time.Sleep(119 * time.Second)
					if err := b.ResolveScope(req.ID, true, "run"); err != nil {
						t.Fatal(err)
					}
					want = "allowed"
				case "late":
					time.Sleep(121 * time.Second)
					if b.ResolveScope(req.ID, true, "run") == nil {
						t.Fatal("late grant")
					}
				case "race":
					time.Sleep(120 * time.Second)
					if b.ResolveScope(req.ID, true, "run") == nil {
						t.Fatal("deadline grant")
					}
				case "cleanup":
					cleanup()
					want = "cancelled"
				case "cancel":
					cancel()
					want = "cancelled"
				case "invalidate":
					b.InvalidateProjectBinding("p")
					want = "cancelled"
				}
				err := <-result
				synctest.Wait()
				if (err == nil) != (want == "allowed") || len(final) != 1 || final[0].Status != want || b.List("p")[0].Status != want {
					t.Fatal(err, final)
				}
				if mode == "timer" && !time.Now().Equal(req.ExpiresAt) {
					t.Fatal("audit extended deadline")
				}
			})
		})
	}
}

func TestPermissionRunCannotAuthorizeBoundCallOrLoop(t *testing.T) {
	ctx := t.Context()
	r := permissions.Run{RunID: "one", Root: t.TempDir(), ProjectID: "p"}
	var b *permissions.Broker
	b = permissions.New(time.Second, func(req permissions.Request) {
		if req.Status == "allowed_run" || req.Status == "allowed_policy" {
			t.Fatalf("unexpected standing grant %s", req.Status)
		}
		if req.Status != "pending" {
			return
		}
		if req.RunID == "one" && req.CallID == "" {
			if err := b.ResolveScope(req.ID, true, "run"); err != nil {
				t.Fatal(err)
			}
			return
		}
		if req.RunAllowed || b.ResolveScope(req.ID, true, "run") == nil {
			t.Fatal(req)
		}
		if req.CallID != "" && (req.AllowedScopes[0] != "once" || b.ResolveScope(req.ID, true, "project") == nil) {
			t.Fatal("bound approval not limited")
		}
		if err := b.Resolve(req.ID, false); err != nil {
			t.Fatal(err)
		}
	})
	_, done := b.Register(ctx, r)
	defer done()
	if err := b.Ask(ctx, r, "shell", "echo test", ""); err != nil {
		t.Fatal(err)
	}
	if b.AskOnce(ctx, r, "preview", "shell", "serve", "") == nil {
		t.Fatal("preview inherited")
	}
	r.RunID = "loop"
	r.Unattended = true
	_, cleanup := b.Register(ctx, r)
	defer cleanup()
	for _, cap := range []string{"shell", "file_write"} {
		if b.Ask(ctx, r, cap, "ordinary", "") == nil {
			t.Fatal("loop inherited")
		}
	}
}

func TestPermissionSSHFileDisplayPaths(t *testing.T) {
	for _, root := range []string{`C:\repo\`, `/home/user/repo/`, `/home/.botsteam/credentials/repo/`, `C:\credentials\.botsteam\repo\`} {
		t.Run(root, func(t *testing.T) {
			ctx := t.Context()
			run := permissions.Run{RunID: "ssh", ProjectID: "p", Root: permissions.RemoteRootKey("host", root)}
			var b *permissions.Broker
			var pending int
			b = permissions.New(time.Second, func(req permissions.Request) {
				if req.Status != "pending" {
					return
				}
				pending++
				if req.Resource == root+"main.go" {
					if !req.RunAllowed || req.AllowedScopes[0] != "" {
						t.Fatal("ordinary SSH write limited to once")
					}
					if err := b.ResolveScope(req.ID, true, "run"); err != nil {
						t.Fatal(err)
					}
					return
				}
				if req.RunAllowed || req.AllowedScopes[0] != "once" || b.ResolveScope(req.ID, true, "run") == nil || b.ResolveScope(req.ID, true, "project") == nil {
					t.Fatal("credential accepted standing grant")
				}
				if err := b.Resolve(req.ID, false); err != nil {
					t.Fatal(err)
				}
			})
			_, cleanup := b.Register(ctx, run)
			defer cleanup()
			if err := b.Ask(ctx, run, "file_write", root+"main.go", ""); err != nil {
				t.Fatal(err)
			}
			if status, err := b.AskStatus(ctx, run, "file_write", root+"other.go", ""); err != nil || status != "allowed_run" {
				t.Fatal(status, err)
			}
			if err := b.SetPolicy(permissions.Policy{ProjectID: run.ProjectID, Root: run.Root, Capabilities: []string{"file_write", "file_read"}}); err != nil {
				t.Fatal(err)
			}
			run.RunID = "second"
			_, done := b.Register(ctx, run)
			defer done()
			for _, cap := range []string{"file_read", "file_write"} {
				if status, err := b.AskStatus(ctx, run, cap, root+"other.go", ""); err != nil || status != "allowed_policy" {
					t.Fatal(status, err)
				}
				for _, name := range []string{".env", ".npmrc", "id_ed25519"} {
					if err := b.Ask(ctx, run, cap, root+name, ""); err == nil {
						t.Fatal("credential inherited policy", name)
					}
				}
			}
			if pending != 7 {
				t.Fatalf("pending=%d", pending)
			}
		})
	}
}
