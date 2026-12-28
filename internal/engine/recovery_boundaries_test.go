package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func TestCompactionHistoryAfterTimeout(t *testing.T) {
	for _, mode := range []string{"partial", "header", "truncated", "complete"} {
		for _, tc := range []struct {
			name, bot string
			private   bool
		}{
			{"bot_frontend", "bot_frontend", false}, {"bot_leader", "bot_leader", false}, {"MemoryOff", "bot_frontend", true},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				bot := tc.bot
				ctx := context.Background()
				e, s, trace := contextFixture(t, nil)
				e.thresholdTimeout = 300 * time.Millisecond
				req := SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "first"}
				if tc.private {
					if _, err := s.SetProjectMemoryPolicy(ctx, req.ProjectID, store.MemoryOff, 0); err != nil {
						t.Fatal(err)
					}
				}
				emp, err := s.GetEmployee(ctx, req.AssignedEmployeeID)
				if err != nil {
					t.Fatal(err)
				}
				emp.AutoCompact, emp.CompactThreshold = true, 80
				if err = s.UpsertEmployee(ctx, emp); err != nil {
					t.Fatal(err)
				}
				first := contextTurn(t, e, s, req)
				req.ConversationID, req.Title = first.ConversationID, "second"
				second := contextTurn(t, e, s, req)
				file := contextTrace(t, trace)[0]["file"].(string)
				raw, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
				if len(lines) != 3 {
					t.Fatalf("expected two turns: %d", len(lines))
				}
				lines[1] = append([]byte(`{"id":"a",`), lines[1][1:]...)
				lines[2] = append([]byte(`{"id":"b","parentId":"a",`), lines[2][1:]...)
				original := append(bytes.Join(lines, []byte("\n")), '\n')
				if err = os.WriteFile(file, original, 0600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("BOTSTEAM_CONTEXT_TOKENS", "90000")
				t.Setenv("BOTSTEAM_CONTEXT_BARRIER", filepath.Join(t.TempDir(), "block"))
				t.Setenv("BOTSTEAM_COMPACT_MUTATION", mode)
				req.Title = "compact and hang"
				failed := failedContextTurn(t, e, s, req)
				_, terminal := compactionRows(t, s, failed.ID)
				if len(terminal) != 1 || !strings.Contains(terminal[0].Payload, "compaction_timeout") {
					t.Fatalf("not a timeout: %s", failed.ResultSummary)
				}
				after, err := os.ReadFile(file)
				if err != nil || bytes.Equal(after, original) {
					t.Fatalf("no mutation %v", err)
				}
				safe, proof, err := s.UnsentTurn(ctx, failed.ID)
				if err != nil || safe != (mode == "complete") || safe && proof.PreviousTask != second.ID {
					t.Fatalf("unsafe compact recovery: %v %+v %v", safe, proof, err)
				}
				t.Setenv("BOTSTEAM_CONTEXT_BARRIER", "")
				t.Setenv("BOTSTEAM_COMPACT_MUTATION", "")
				t.Setenv("BOTSTEAM_CONTEXT_TOKENS", "8000")
				if tc.private {
					other := req
					other.AssignedEmployeeID, other.Mode, other.Title = "bot_leader", core.ModeLeader, "separate private turn"
					contextTurn(t, e, s, other)
					var otherFile string
					for _, row := range contextTrace(t, trace) {
						if row["launch"] == true {
							otherFile = row["file"].(string)
						}
					}
					log, err := os.ReadFile(otherFile)
					if err != nil || otherFile == file || bytes.Count(log, []byte("\n")) != 2 {
						t.Fatalf("private history crossed Bot boundary: %v", err)
					}
				}
				req.Title, req.AssignedEmployeeID = "retry", bot
				if bot == "bot_leader" {
					req.Mode = core.ModeLeader
				}
				if safe {
					contextTurn(t, e, s, req)
					if tc.private {
						resumed, err := os.ReadFile(file)
						if err != nil || !bytes.HasPrefix(resumed, after) || len(resumed) <= len(after) {
							t.Fatalf("private checkpoint was not continued: %v", err)
						}
					}
					return
				}
				blocked := failedContextTurn(t, e, s, req)
				run, err := s.GetLatestRunByTask(ctx, blocked.ID)
				if err != nil || run != nil || !strings.Contains(blocked.ResultSummary, "start a new conversation") {
					t.Fatalf("corrupt history resumed: %v %s", err, blocked.ResultSummary)
				}
			})
		}
	}
}

func TestPiRecoveredSessionIdentityMismatch(t *testing.T) {
	for _, bot := range []string{"bot_frontend", "bot_leader"} {
		t.Run(bot, func(t *testing.T) {
			e, s, trace := contextFixture(t, nil)
			req := SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "first"}
			first := contextTurn(t, e, s, req)
			req.ConversationID, req.Title = first.ConversationID, "reject"
			t.Setenv("BOTSTEAM_CONTEXT_REJECTION", "same")
			failedContextTurn(t, e, s, req)
			t.Setenv("BOTSTEAM_CONTEXT_REJECTION", "")
			t.Setenv("BOTSTEAM_CONTEXT_WRONG_RESUME_ID", "1")
			req.Title, req.AssignedEmployeeID = "never send", bot
			if bot == "bot_leader" {
				req.Mode = core.ModeLeader
			}
			n := len(contextTrace(t, trace))
			bad := failedContextTurn(t, e, s, req)
			if !strings.Contains(bad.ResultSummary, "session identity mismatch") {
				t.Fatal(bad.ResultSummary)
			}
			for _, row := range contextTrace(t, trace)[n:] {
				if row["type"] == "prompt" || row["type"] == "compact" {
					t.Fatalf("used mismatched session: %v", row["type"])
				}
			}
		})
	}
}

type delayedSessionClose struct {
	waiting, release chan struct{}
	final            error
	calls            int
}

func (c *delayedSessionClose) Close() error {
	c.calls++
	if c.calls == 1 {
		return piruntime.ErrCleanupUnknown
	}
	return c.final
}
func (c *delayedSessionClose) WaitClosed(context.Context) error {
	close(c.waiting)
	<-c.release
	return c.final
}

func TestLocalCleanupFence(t *testing.T) {
	for _, mode := range []string{"confirmed", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			s, err := store.Open(filepath.Join(dir, "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			configureTestRoster(t, s)
			p, err := s.GetProject(ctx, "proj_botsteam")
			if err != nil {
				t.Fatal(err)
			}
			p.RootPath = dir
			if err = s.UpsertProject(ctx, p); err != nil {
				t.Fatal(err)
			}
			e := NewEngine(s, Options{MaxConcurrentRuns: 1, PiPath: fakePiScript(t, dir, "BOTSTEAM_TEST_PROTOCOL_HELPER", "TestPiProtocolHelper"), AgentDir: filepath.Join(dir, "agent")})
			c := &delayedSessionClose{waiting: make(chan struct{}), release: make(chan struct{})}
			if mode == "unknown" {
				c.final = piruntime.ErrCleanupUnknown
			}
			defer func() {
				select {
				case <-c.release:
				default:
					close(c.release)
				}
				if err := e.Close(ctx); !errors.Is(err, c.final) {
					t.Errorf("close receipt: %v", err)
				}
			}()
			one, err := s.CreateConversation(ctx, p.ID, "one")
			if err != nil {
				t.Fatal(err)
			}
			two, err := s.CreateConversation(ctx, p.ID, "two")
			if err != nil {
				t.Fatal(err)
			}
			lane, err := e.acquireLane(ctx, dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			a := &attemptRun{e: e, t: &core.Task{ID: "task_pending", ProjectID: p.ID, ConversationID: one.ID, Channel: core.ChannelProject}, releaseLane: lane, plan: sessionPlan{dir: t.TempDir(), taskScope: true}}
			result := make(chan error, 1)
			go func() { result <- a.closeSessionClient(c) }()
			select {
			case <-c.waiting:
			case <-time.After(2 * time.Second):
				t.Fatal("no join")
			}
			req := SubmitTaskRequest{ProjectID: p.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "isolated", ConversationID: one.ID}
			if _, err := e.SubmitTask(ctx, req); !errors.Is(err, ErrContextBusy) {
				t.Fatalf("chat reopened during cleanup: %v", err)
			}
			other := req
			other.ConversationID = two.ID
			contextTurn(t, e, s, other)
			close(c.release)
			if err := <-result; !errors.Is(err, c.final) {
				t.Fatalf("final receipt: %v", err)
			}
			a.removeTerminalSession()
			_, statErr := os.Stat(a.plan.dir)
			if mode == "confirmed" {
				if !os.IsNotExist(statErr) {
					t.Fatalf("task directory remained: %v", statErr)
				}
				contextTurn(t, e, s, req)
				return
			}
			if statErr != nil || !a.retainSession {
				t.Fatal("uncertain session removed", statErr)
			}
			if _, err := e.SubmitTask(ctx, req); !errors.Is(err, ErrContextBusy) {
				t.Fatalf("unknown cleanup released: %v", err)
			}
			contextTurn(t, e, s, other)
		})
	}
}

func TestPreRunClassificationAfterYield(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cause   store.PreRunFailure
		failure error
	}{
		{"handover", store.PreRunUnknown, errMainHandover}, {"busy", store.PreRunUnknown, ErrContextBusy}, {"runtime", store.PreRunRuntimeCheck, errors.New("blocked")}, {"prompt", store.PreRunUnknown, errPromptPreparation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			e, s := offlineEngine(t, nil)
			task := &core.Task{ID: "task_yield", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Title: "fixture", Mode: core.ModeLeader}
			if err := s.CreateTask(ctx, task); err != nil {
				t.Fatal(err)
			}
			if err := s.CreateRun(ctx, &core.Run{ID: "run_prior", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunStarting}); err != nil {
				t.Fatal(err)
			}
			if err := s.FinishRun(ctx, "run_prior", core.RunAborted, 130, "leader yielded"); err != nil {
				t.Fatal(err)
			}
			if err := e.finishExecution(&job{ctx: ctx}, task, tc.cause, tc.failure); !errors.Is(err, tc.failure) {
				t.Fatal(err)
			}
			got, err := s.GetTask(ctx, task.ID)
			if err != nil || got.Handoff == nil || got.Handoff.Summary != got.ResultSummary || !strings.HasPrefix(got.ResultSummary, "Could not continue the task:") {
				t.Fatalf("inconsistent task/hand-off: %+v %v", got, err)
			}
			events, err := s.ListEvents(ctx, task.ID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			for _, ev := range events {
				if ev.Type == "task_failed" {
					var payload map[string]any
					if json.Unmarshal([]byte(ev.Payload), &payload) != nil || payload["summary"] != got.ResultSummary || payload["pre_run_failure"] != nil {
						t.Fatal(ev.Payload)
					}
					return
				}
			}
			t.Fatal("missing terminal event")
		})
	}
}
