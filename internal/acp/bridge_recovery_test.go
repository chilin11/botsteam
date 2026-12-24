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

func TestBridgeResumeRecovery(t *testing.T) {
	for _, fault := range []string{"timeout", "transient", "catalog", "reject", "always-reject", "auth", "resume-only", "cancel"} {
		t.Run(fault, func(t *testing.T) {
			m, cfg, _, log := fakeManager(t, true)
			m.sessionTimeout = 150 * time.Millisecond
			cfg.SessionFile = filepath.Join(cfg.SessionDir, "chat.jsonl")
			sidecar, err := (&bridge{m: m, cfg: cfg}).sessionFiles()
			if err != nil {
				t.Fatal(err)
			}
			old := mustJSON(sessionSidecar{SessionID: "previous", CWD: cfg.WorkDir})
			if err := os.WriteFile(sidecar, []byte(old), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			t.Setenv("ACPTEST_RESUME_FAULT", fault)
			switch fault {
			case "timeout":
				cfg.ACPCoordinatorSocket = boundCoordinatorSocket(t)
			case "transient":
				t.Setenv("ACPTEST_RESUME_FAULT", "timeout")
			case "resume-only":
				cfg.ACPResumeOnly = true
				t.Setenv("ACPTEST_RESUME_FAULT", "timeout")
			}
			starts := 0
			cfg.OnStartupPhase = func(phase string) {
				if phase == "spawning_process" {
					starts++
					if fault == "transient" && starts == 2 {
						t.Setenv("ACPTEST_RESUME_FAULT", "")
					}
				}
				if phase == "resuming_session" && fault == "cancel" {
					cancel()
				}
			}
			client, err := piruntime.NewClient(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			err = client.Start(ctx)
			wantStarts := 1
			wantPointer := old
			switch fault {
			case "auth":
				if !errors.Is(err, ErrNotSignedIn) {
					t.Fatal(err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case "resume-only":
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "session/resume") {
					t.Fatal(err)
				}
			case "transient":
				wantStarts = 2
				if err != nil {
					t.Fatal(err)
				}
				state, err := client.ConfirmStartup(ctx)
				if err != nil || !state.ACPResumed || state.SessionID != "previous" || state.ModelID != cfg.ModelID {
					t.Fatalf("lost native history after transient timeout: %+v, %v", state, err)
				}
				if err := client.Close(); err != nil {
					t.Fatal(err)
				}
			case "always-reject":
				wantStarts = 2
				var failure *piruntime.Failure
				if err == nil || !errors.As(err, &failure) || failure.Code != "invalid_request" || !strings.Contains(err.Error(), piruntime.ACPModelRejected) || strings.Contains(err.Error(), "sensitive") {
					t.Fatalf("expected structured invalid_request failure, got %v", err)
				}
			default:
				wantStarts = 2
				if fault == "timeout" {
					wantStarts = 3 // both resume attempts stalled; only then start clean
				}
				if err != nil {
					t.Fatal(err)
				}
				state, err := client.ConfirmStartup(ctx)
				if err != nil || state.ACPResumed || state.SessionID != "sess-1" || state.ModelID != cfg.ModelID {
					t.Fatalf("fresh state: %+v, %v", state, err)
				}
				wantPointer = mustJSON(sessionSidecar{SessionID: state.SessionID, CWD: cfg.WorkDir})
				if err := client.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if starts != wantStarts || m.Status().Running {
				t.Fatalf("starts=%d, expected %d and no surviving agent", starts, wantStarts)
			}
			if raw, err := os.ReadFile(sidecar); err != nil || string(raw) != wantPointer {
				t.Fatalf("resume pointer: %q, %v", raw, err)
			}
			if _, err := os.Stat(log + ".session_new"); (wantStarts > 1 && fault != "transient") != (err == nil) {
				t.Fatalf("unexpected session/new trace: %v", err)
			}
		})
	}
}

func TestBridgeNewSessionTimeout(t *testing.T) {
	for _, fault := range []string{"transient", "persistent"} {
		t.Run(fault, func(t *testing.T) {
			m, cfg, _, log := fakeManager(t, true)
			m.sessionTimeout = 200 * time.Millisecond
			t.Setenv("ACPTEST_RESUME_FAULT", "new-timeout")
			t.Setenv("ACPTEST_PROMPT_TRACE", log+".trace")
			starts := 0
			cfg.OnStartupPhase = func(phase string) {
				if phase == "spawning_process" {
					starts++
					if starts == 2 && fault == "transient" {
						t.Setenv("ACPTEST_RESUME_FAULT", "")
					}
				}
			}
			_, err, _ := runTurn(t, cfg, "hello")
			if starts != 2 || m.Status().Running {
				t.Fatalf("unexpected process count or leak: %d", starts)
			}
			trace, readErr := os.ReadFile(log + ".trace")
			if fault == "persistent" {
				if !errors.Is(err, context.DeadlineExceeded) || !os.IsNotExist(readErr) {
					t.Fatalf("expected bounded failure before prompt: %v, %v", err, readErr)
				}
			} else if err != nil || readErr != nil || strings.Count(string(trace), "\n") != 1 {
				t.Fatalf("expected exactly one prompt: %v, %v", err, readErr)
			}
		})
	}
}

func TestBridgeModelFamilyReadback(t *testing.T) {
	var cfg sessionConfig
	if err := json.Unmarshal([]byte(`{"configOptions":[{"id":"model","type":"select","currentValue":"gemini-4-neon"},{"id":"thought_level","type":"select","currentValue":"high"}]}`), &cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.confirmsModel("gemini-4-neon-high") || cfg.confirmsModel("gemini-4-neon-xhigh") || cfg.confirmsModel("gemini-4-helium-high") {
		t.Fatal("family or effort mismatch")
	}
	cfg.ConfigOptions = cfg.ConfigOptions[:1]
	if cfg.confirmsModel("gemini-4-neon-high") {
		t.Fatal("missing effort accepted")
	}
}

func TestBridgeBindsSelectedModelBeforeFirstPrompt(t *testing.T) {
	for _, mode := range []string{"current", "stale", "legacy", "legacy-probe", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			m, cfg, _, log := fakeManager(t, true)
			t.Setenv("ACPTEST_SUSPEND_AT", "record-only")
			method := "session/set_config_option"
			switch mode {
			case "legacy":
				method, cfg.ModelID = "session/set_model", "gemini-a"
			case "legacy-probe":
				method, cfg.ModelID = "session/set_model", "gemini-new"
				m.writeProbe(probeCache{Models: []Model{{ID: cfg.ModelID}}})
			default:
				t.Setenv("ACPTEST_MODEL_OPTION", mode)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			for turn := 0; turn < 2; turn++ {
				c, err := piruntime.NewClient(cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				if err = c.Start(ctx); err != nil {
					t.Fatal(err)
				}
				state, err := c.ConfirmStartup(ctx)
				if mode == "mismatch" {
					if err == nil || err.Error() != piruntime.ACPModelMismatch {
						t.Fatal(err)
					}
					break
				}
				if err != nil || state.ModelID != cfg.ModelID || state.ACPResumed != (turn == 1) {
					t.Fatalf("wrong selection: %+v %v", state, err)
				}
				if _, err := c.Prompt(ctx, "hello"); err != nil {
					t.Fatal(err)
				}
				if _, err := c.FinalResult(ctx); err != nil {
					t.Fatal(err)
				}
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
			}
			trace, err := os.ReadFile(log + ".methods")
			if err != nil {
				t.Fatal(err)
			}
			if mode == "mismatch" {
				if strings.Contains(string(trace), "session/prompt") {
					t.Fatal("prompt after mismatch")
				}
			} else if strings.Count(string(trace), method+"\nsession/prompt\n") != 2 || strings.Count(string(trace), method) != 2 {
				t.Fatalf("expected exactly one bind per turn: %s", trace)
			}
		})
	}
}

func TestBridgeModelFailureDiagnosis(t *testing.T) {
	for _, want := range []string{piruntime.ACPModelMissing, piruntime.ACPModelRejected + ": -32603"} {
		t.Run(want, func(t *testing.T) {
			_, cfg, _, _ := fakeManager(t, true)
			if want == piruntime.ACPModelMissing {
				cfg.ModelID = "unlisted"
			} else {
				t.Setenv("ACPTEST_RESUME_FAULT", "always-reject")
			}
			c, err := piruntime.NewClient(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if err = c.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			_, err = c.ConfirmStartup(t.Context())
			var failure *piruntime.Failure
			if !errors.As(err, &failure) || failure.Code != "invalid_request" || err.Error() != want {
				t.Fatalf("expected fixed model diagnosis, got %v", err)
			}
		})
	}
}
