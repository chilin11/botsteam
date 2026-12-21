//go:build linux || darwin

package process

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSupervisorTermGrace(t *testing.T) {
	prevGrace := termGrace
	termGrace = 600 * time.Millisecond
	t.Cleanup(func() { termGrace = prevGrace })

	for _, tc := range []struct {
		name, script string
		stubborn     bool
	}{
		{"responsive", `trap 'sleep 0.03; exit 0' TERM; sleep 30 & : > "$1"; wait`, false},
		{"stubborn-child", `trap '' TERM; sleep 30 & trap 'exit 0' TERM; : > "$1"; wait`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ready := filepath.Join(t.TempDir(), "ready")
			s, err := Start(exec.Command("/bin/sh", "-c", tc.script, "sh", ready))
			if err != nil {
				t.Fatal(err)
			}
			defer s.RequestStop()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				} else if !os.IsNotExist(err) || ctx.Err() != nil {
					t.Fatalf("shell not ready: %v", err)
				}
				time.Sleep(time.Millisecond)
			}
			start := time.Now()
			if err := s.Stop(ctx); err != nil {
				t.Fatalf("group cleanup not confirmed: %v", err)
			}
			elapsed := time.Since(start)
			t.Logf("group stop: %v", elapsed)
			if err := s.Wait(); err != nil {
				t.Fatalf("leader did not exit gracefully: %v", err)
			}
			if tc.stubborn && elapsed < termGrace {
				t.Fatal("ignored SIGTERM in child did not hold group through grace period")
			}
			if !tc.stubborn && elapsed >= termGrace/2 {
				t.Fatal("empty group did not end grace period early")
			}
		})
	}
}

// Natural exit and explicit stop must both be POSITIVELY confirmed, including
// descendants in the pinned group; a confirmed result is never assumed.
func TestSupervisorConfirmsNaturalExitAndGroupStop(t *testing.T) {
	natural, err := Start(exec.Command("/bin/sh", "-c", "exit 0"))
	if err != nil {
		t.Fatal(err)
	}
	if err = natural.Wait(); err != nil || natural.CleanupError() != nil {
		t.Fatalf("natural exit not confirmed: wait=%v cleanup=%v", err, natural.CleanupError())
	}
	tree, err := Start(exec.Command("/bin/sh", "-c", "sleep 30 & sleep 30"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = tree.Stop(ctx); err != nil {
		t.Fatalf("group stop not confirmed: %v", err)
	}
}
