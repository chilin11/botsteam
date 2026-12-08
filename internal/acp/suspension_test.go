package acp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

func TestOfficialRPCSuspensionStopsLifecycle(t *testing.T) {
	for _, tc := range []struct {
		method, invoked string
		refresh         bool
	}{
		{"initialize", "initialize", false},
		{"session/new", "initialize session/new", false},
		{"session/resume", "initialize session/resume", false},
		{"session/set_model", "initialize session/new session/set_model", false},
		{"session/prompt", "initialize session/new session/set_model session/prompt", false},
		{"initialize", "initialize", true},
		{"session/new", "initialize session/new", true},
	} {
		name := tc.method
		if tc.refresh {
			name = "refresh/" + name
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("ACPTEST_SUSPEND_AT", tc.method)
			m, cfg, _, log := fakeManager(t, true)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if tc.method == "session/resume" {
				if err := piruntime.EnsureSessionDirectory(cfg.SessionDir); err != nil {
					t.Fatal(err)
				}
				cfg.SessionFile = filepath.Join(cfg.SessionDir, "chat.jsonl")
				if err := os.WriteFile(cfg.SessionFile+".acp.json", []byte(mustJSON(sessionSidecar{SessionID: "sess-1", CWD: cfg.WorkDir})), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			switch {
			case tc.refresh:
				var status Status
				status, err = m.Refresh(ctx)
				if status.Suspended == nil {
					t.Fatalf("refresh lost suspension: %v", err)
				}
			case tc.method == "session/set_model":
				c, e := piruntime.NewClient(cfg)
				if e != nil {
					t.Fatal(e)
				}
				defer c.Close()
				if e = c.Start(ctx); e != nil {
					t.Fatal(e)
				}
				_, err = c.ConfirmStartup(ctx)
			case tc.method == "session/prompt":
				_, err, _ = runTurn(t, cfg, "hello")
			default:
				_, err = m.open(ctx, cfg, nil)
			}
			if err == nil {
				t.Fatal("missing suspension error")
			}
			if tc.method == "session/set_model" || tc.method == "session/prompt" {
				var failure *piruntime.Failure
				if !errors.As(err, &failure) || failure.Code != "account_suspended" {
					t.Fatalf("lost suspension diagnosis: %v (%+v)", err, failure)
				}
			} else if !errors.Is(err, ErrSuspended) {
				t.Fatalf("wrong error: %v", err)
			}
			// A fresh Manager must refuse to probe or launch before consulting the agent.
			restarted := NewManager(filepath.Dir(m.dir))
			if _, err := restarted.Refresh(ctx); !errors.Is(err, ErrSuspended) {
				t.Fatalf("restart: %v", err)
			}
			raw, e := os.ReadFile(log + ".methods")
			if e != nil {
				t.Fatal(e)
			}
			got := strings.TrimSuffix(strings.Join(strings.Fields(string(raw)), " "), " session/cancel")
			if got != tc.invoked {
				t.Fatalf("RPC sequence: %q, want %q", got, tc.invoked)
			}
		})
	}
}

func TestSuspensionRequiresOfficialReason(t *testing.T) {
	for _, tc := range []struct {
		msg, data string
		want      bool
	}{
		{"TOS_VIOLATION", "", true}, {"error 403 reason:TOS_VIOLATION", "", true},
		{"failure", `"TOS_VIOLATION"`, true}, {"failure", `{"error":{"details":[{"reason":"TOS\u005fVIOLATION"}]}}`, true},
		{"error 403 PERMISSION_DENIED", `{"reason":"VALIDATION_REQUIRED"}`, false},
		{"file NOT_TOS_VIOLATION could not be opened", `{"reason":"TOS_VIOLATION_TEST"}`, false},
		{"input mentions violation of terms", `{"params":{"reason":"TOS_VIOLATION"},"prompt":"TOS_VIOLATION"}`, false},
	} {
		if got := tosRPC(&RPCError{Message: tc.msg, Data: json.RawMessage(tc.data)}); got != tc.want {
			t.Errorf("%q %s: %t", tc.msg, tc.data, got)
		}
	}
}

func TestSuspensionWriteFailureLatchesUntilCleared(t *testing.T) {
	m := NewManager(t.TempDir())
	path := filepath.Join(m.dir, "suspended.json")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.suspend(); !errors.Is(err, ErrSuspended) || !strings.Contains(err.Error(), "could not save") {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Acquire(); !errors.Is(err, ErrSuspended) {
		t.Fatalf("lost latch: %v", err)
	}
	if err := m.ClearSuspension(); err != nil {
		t.Fatal(err)
	}
	release, err := m.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	release()
}
