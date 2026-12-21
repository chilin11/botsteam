package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/store"
)

func reviewFixture(t *testing.T) (*Engine, *store.Store, *core.Task) {
	t.Helper()
	ctx := t.Context()
	s, err := store.Open(filepath.Join(t.TempDir(), "review.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	configureTestRoster(t, s)
	p, _ := s.GetProject(ctx, "proj_botsteam")
	p.RootPath = evalSymlinks(t, t.TempDir())
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	parent := &core.Task{ID: "parent", ProjectID: p.ID, AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "parent"}
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", ReviewProbe: func(ctx context.Context, _ *core.Task, _ string, visit func() error) error {
		ProvideReviewRenderer(ctx, func(root, path string, a, b []byte) (string, string) {
			if path == ".env" {
				return "", "private"
			}
			if a == nil && b == nil {
				return "", ""
			}
			return "@@ -0 +1 @@\n+" + string(b), ""
		})
		return visit()
	}})
	t.Cleanup(func() {
		if err := e.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if err := s.CreateTask(ctx, parent); err != nil {
		t.Fatal(err)
	}
	return e, s, parent
}
func reviewTestScope(t *testing.T, e *Engine, gate *core.Task, scope string) {
	t.Helper()
	raw := reviewJSON(PlanReceipt{ID: "gate", Tasks: []PlanNode{{TaskID: gate.ID, EmployeeID: gate.AssignedEmployeeID, Kind: core.TaskKindReview, ReviewScope: scope, ReadOnly: true}}})
	if _, err := e.store.RecordEvent(t.Context(), gate.ParentID, "", "team_plan", string(raw)); err != nil {
		t.Fatal(err)
	}
}
func TestReviewFirstCandidate(t *testing.T) {
	for _, which := range []string{"idle", "external", "content", "ambiguous", "writer", "shell", "missing fence", "syntax", "syntax disabled", "syntax clean", "syntax stale"} {
		t.Run(which, func(t *testing.T) {
			e, s, parent := reviewFixture(t)
			ctx := t.Context()

			p, _ := s.GetProject(ctx, parent.ProjectID)
			for _, argv := range [][]string{{"init", "-q"}, {"-c", "user.name=fixture", "-c", "user.email=a@example.org", "commit", "-qm", "baseline", "--allow-empty"}} {
				cmd := exec.Command("git", argv...)
				cmd.Dir = p.RootPath
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatal(err, string(out))
				}
			}
			if err := captureBoundary(ctx, s, parent, p.RootPath, "before"); err != nil {
				t.Fatal(err)
			}
			dep := &core.Task{ID: "impl", ProjectID: p.ID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Impl"}
			if err := s.CreateTask(ctx, dep); err != nil {
				t.Fatal(err)
			}
			obs := newObservedChanges(p.RootPath)
			runID := ""
			if strings.HasPrefix(which, "syntax") {
				e.opts.ReviewChecks = which != "syntax disabled"
				runID = "run-impl"
				if err := s.UpdateTaskStatus(ctx, dep.ID, core.TaskRunning); err != nil {
					t.Fatal(err)
				}
				if err := s.CreateRun(ctx, &core.Run{ID: runID, TaskID: dep.ID, EmployeeID: dep.AssignedEmployeeID, Status: core.RunRunning}); err != nil {
					t.Fatal(err)
				}
				raw := []byte("package ex\nfunc f(\n")
				if which == "syntax clean" {
					raw = []byte("package ex\n")
				}
				seq, err := s.BeginNativePublication(ctx, p.ID, dep.AssignedEmployeeID, store.NativePublication{TaskID: dep.ID, RunID: runID, Path: "new.go", BeforeRawSHA256: fmt.Sprintf("%x", sha256.Sum256(nil)), AfterRawSHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), AfterExists: true, Mode: 0644})
				if err != nil {
					t.Fatal(err)
				}
				file := filepath.Join(p.RootPath, "new.go")
				if err := os.WriteFile(file, raw, 0644); err != nil {
					t.Fatal(err)
				}
				if err := s.ConfirmNativePublication(ctx, seq); err != nil {
					t.Fatal(err)
				}
				obs.add("new.go")
				if which == "syntax stale" {
					if err := os.WriteFile(file, []byte("package stale\nfunc broken(\n"), 0644); err != nil {
						t.Fatal(err)
					}
				}
			}
			h := BuildHandoff(dep.ID, dep.AssignedEmployeeID, "", "done", "", obs.files, obs.evidence(), "", 1)
			if err := s.FinalizeDelivery(ctx, dep.ID, runID, core.TaskCompleted, core.RunSettled, "done", "", h, "full upstream reply", nil, obs.version()); err != nil {
				t.Fatal(err)
			}
			gate := &core.Task{ID: "review", ProjectID: p.ID, ParentID: parent.ID, AssignedEmployeeID: "bot_reviewer", Mode: core.ModeDirect, Title: "Review", Kind: core.TaskKindReview, ReadOnly: true, DependencyTaskIDs: []string{dep.ID}}
			if err := s.CreateTask(ctx, gate); err != nil {
				t.Fatal(err)
			}
			scope := "changes"
			switch which {
			case "content":
				scope = "content"
			case "ambiguous":
				scope = ""
			case "external":
				if err := os.WriteFile(filepath.Join(p.RootPath, ".env"), []byte("do-not-forward"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(p.RootPath, "new.txt"), []byte("external\n"), 0600); err != nil {
					t.Fatal(err)
				}
			case "writer":
				release, err := e.acquire(ctx, p.RootPath)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
			case "shell":
				if _, err := s.RecordEvent(ctx, parent.ID, "", "tool_execution_start", `{"toolName":"bash"}`); err != nil {
					t.Fatal(err)
				}
			case "missing fence":
				e.opts.ReviewProbe = nil
			}
			reviewTestScope(t, e, gate, scope)
			if which == "idle" || which == "syntax" {
				if err := e.ExecuteTask(ctx, gate.ID); err != nil {
					t.Fatal(err)
				}
				if run, err := s.GetLatestRunByTask(ctx, gate.ID); err != nil || run != nil {
					t.Fatal("reviewer unexpectedly started", err)
				}
			} else if skipped, err := e.skipIdleReview(ctx, gate); err != nil || skipped {
				t.Fatal(skipped, err)
			}
			if _, _, err := gitref.ReviewTrees(ctx, p.RootPath, parent.ID); err == nil {
				t.Fatal("published after")
			}
			if _, _, err := s.TurnBoundaries(ctx, parent.ID); err == nil {
				t.Fatal("saved after")
			}
			if which == "syntax" {
				latest, _ := s.GetTask(ctx, gate.ID)
				if latest.Status != core.TaskFailed || !strings.Contains(latest.ResultSummary, "new.go:") || strings.Contains(latest.ResultSummary, "CHANGES_REQUESTED") {
					t.Fatal(latest)
				}
			}
			if which == "idle" {
				latest, _ := s.GetTask(ctx, gate.ID)
				if latest.Status != core.TaskCompleted || !strings.HasPrefix(latest.ResultSummary, reviewSkippedPrefix) || strings.Contains(latest.ResultSummary, "APPROVE") {
					t.Fatal(latest)
				}
			}
			if which == "external" {
				emp, _ := s.GetEmployee(ctx, gate.AssignedEmployeeID)
				gate, err := s.GetTask(ctx, gate.ID)
				if err != nil {
					t.Fatal(err)
				}
				prompt, _, _, err := e.assemble(ctx, gate, p, emp, p.RootPath)
				if err != nil || !strings.Contains(prompt.full, `"review_packet"`) || !strings.Contains(prompt.full, "full upstream reply") || !strings.Contains(prompt.full, `"attribution":"unknown"`) || strings.Contains(prompt.system, `"review_packet"`) || strings.Contains(prompt.full, "do-not-forward") || !strings.Contains(prompt.full, `"withheld_paths":1`) {
					t.Fatal(err, prompt.full)
				}
			}
		})
	}
}
func TestReviewPacketBudget(t *testing.T) {
	for _, n := range []int{12, 1200} {
		changes := make([]gitref.ReviewChange, n)
		for i := range changes {
			changes[i].Path = fmt.Sprintf("src/<路径>-%04d.go", i)
			changes[i].Status = "added"
		}
		first := changes[n-1].Path
		v := &reviewEvidence{Direct: map[string]store.FileObservation{first: {}}}
		raw := packReview(t.Context(), v, changes, func(string) bool { return true }, func(string) (string, string) {
			return strings.Repeat("@@ -1 +2 @@\n+"+strings.Repeat("<界>", 200)+"\n", 10), ""
		})
		var body struct {
			Packet reviewPacket `json:"review_packet"`
		}
		if err := json.Unmarshal(raw, &body); err != nil || len(raw) > reviewPacketLimit {
			t.Fatal(len(raw), err)
		}
		p := body.Packet
		if !p.Truncated || p.PathsComplete != (n == 12) || p.Omitted != n-len(p.Files) || p.Files[0].Path != first {
			t.Fatal(len(p.Files), p.Omitted, p.PathsComplete)
		}
		for _, f := range p.Files {
			if len(reviewJSON(f.Diff)) > reviewDiffLimit || f.Diff != "" && !strings.HasSuffix(f.Diff, ">\n") {
				t.Fatal(f.Path)
			}
		}
		if n == 12 && p.Files[0].Diff == "" {
			t.Fatal("lost complete hunks")
		}
	}
}

func TestDelegatePlanReviewScopeValidation(t *testing.T) {
	p := implementationOnlyPlan("scope")
	p.ReviewScope = "content"
	if _, err := orderPlan(p); err == nil {
		t.Fatal("scope without review")
	}
	p.Review = true
	p.ReviewScope = "unknown"
	if _, err := orderPlan(p); err == nil {
		t.Fatal("unknown scope")
	}
	p.ReviewScope = "content"
	if _, err := orderPlan(p); err != nil {
		t.Fatal(err)
	}
}
