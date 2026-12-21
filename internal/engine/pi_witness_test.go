package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/safefile"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPiWitnessRejectsOldUserAndTruncatedTurn(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := t.Context()
	dir, err := safefile.CreatePrivateDir(t.TempDir(), "pi")
	if err != nil {
		t.Fatal(err)
	}
	plan := sessionPlan{dir: dir, id: "session", file: filepath.Join(dir, "history_session.jsonl"), kind: sessionNewTurn, marker: sessionMarker{SessionID: "session", TaskID: parent.ID}}
	header, _ := json.Marshal(map[string]string{"type": "session", "id": "session", "cwd": dir})
	prior := string(header) + "\n" + `{"type":"message","message":{"role":"user","content":"old turn"}}` + "\n"
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(plan.file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(prior)
	input := plan.piInput("actual turn")
	if plan.witnessAccepted(parent.ID, input) != nil {
		t.Fatal("previous input credited")
	}
	current := prior + `{"type":"message","message":{"role":"user","content":[{"type":"text","text":"actual turn"}]}}` + "\n"
	full := current + `{"type":"message","message":{"role":"assistant","content":"delegated work"}}` + "\n"
	write(full)
	plan.marker.PiWitness = plan.witnessAccepted(parent.ID, input)
	plan.kind = sessionDelegated
	if !plan.hasPiHistory() {
		t.Fatal("valid turn not confirmed")
	}
	if _, err := s.QueueSteer(ctx, "decision", parent.ID, "previous", "keep original contract"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimSteer(ctx, parent.ID, "previous"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeliverSteer(ctx, parent.ID, "previous", "decision", "keep original contract"); err != nil {
		t.Fatal(err)
	}
	project, _ := s.GetProject(ctx, parent.ProjectID)
	emp, _ := s.GetEmployee(ctx, parent.AssignedEmployeeID)
	for _, data := range []string{prior, current, strings.Replace(full, "actual turn", "forged turn", 1), full} {
		candidate := plan
		write(data)
		if data == full {
			candidate.marker.PiWitness = nil
		}
		candidate.confirmPiResume(parent.ID)
		if candidate.kind != sessionFresh || candidate.file != "" {
			t.Fatal("incomplete history resumed")
		}
		prep, err := e.prepareAttemptPrompt(ctx, "", parent, project, emp, project.RootPath, candidate, true, false, false)
		if err != nil || !strings.Contains(prep.prompt.full, "keep original contract") || !strings.Contains(prep.prompt.full, parent.Title) {
			t.Fatal("missing cold reconstruction", err)
		}
	}
}

func TestPiStartupMismatchRebuildsBeforeSending(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	attempts := make(chan int, 4)
	e, s, trace := contextFixture(t, func(run context.Context, task *core.Task, _ *core.Project, _ *core.Employee, _ string) (RunSetup, error) {
		if task.Mode == core.ModeLeader {
			attempts <- 1
			if len(attempts) == 1 {
				close(entered)
				select {
				case <-release:
				case <-run.Done():
					return RunSetup{}, run.Err()
				}
			}
			return RunSetup{Env: map[string]string{"BOTSTEAM_CONTEXT_WRONG_RESUME_ID": "1"}}, nil
		}
		return RunSetup{}, nil
	})
	parent, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Mode: core.ModeLeader, Title: "must rebuild this goal"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err = e.DelegateSubtask(ctx, parent.ID, "bot_frontend", "member", "", nil); err != nil {
		t.Fatal(err)
	}
	close(release)
	if done := awaitTask(t, s, parent.ID); done.Status != core.TaskCompleted || len(attempts) != 3 {
		t.Fatal("mismatch not isolated", done.Status, len(attempts), done.ResultSummary)
	}
	goals := 0
	for _, row := range contextTrace(t, trace) {
		if msg, _ := row["message"].(string); strings.Contains(msg, parent.Title) {
			goals++
		} else if strings.Contains(msg, "Delegation update (JSON):") {
			t.Fatal("sent delta to wrong session")
		}
	}
	if goals != 2 {
		t.Fatal("expected initial and cold full goal", goals)
	}
}

func TestPiYieldedLeaderRejectsPreviousTurnMarker(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	entered, release := make(chan string, 1), make(chan struct{})
	const goal = "current root requiring reconstruction"
	var marker string
	var prior []byte
	e, s, trace := contextFixture(t, func(run context.Context, task *core.Task, _ *core.Project, _ *core.Employee, runID string) (RunSetup, error) {
		if task.Title == goal {
			select {
			case <-release:
				return RunSetup{}, nil
			default:
			}
			entered <- runID
			select {
			case <-release:
			case <-run.Done():
				return RunSetup{}, run.Err()
			}
			return RunSetup{Cleanup: func() {
				data, err := os.ReadFile(marker)
				var checkpoint sessionMarker
				if err != nil || json.Unmarshal(data, &checkpoint) != nil || checkpoint.TaskID != task.ID {
					t.Error("missing current checkpoint before rollback", err)
				}
				if err := os.WriteFile(marker, prior, 0600); err != nil {
					t.Error(err)
				}
			}}, nil
		}
		return RunSetup{}, nil
	})
	req := SubmitTaskRequest{ProjectID: "proj_botsteam", Mode: core.ModeLeader, Title: "prior root"}
	first := contextTurn(t, e, s, req)
	emp, err := s.GetEmployee(ctx, first.AssignedEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	old := e.planSession(ctx, first, emp)
	if !old.hasPiHistory() {
		t.Fatal("missing valid prior history")
	}
	marker = filepath.Join(old.dir, markerFile)
	prior, err = os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	req.Title, req.ConversationID = goal, first.ConversationID
	parent, err := e.SubmitTask(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	var runID string
	select {
	case runID = <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	const correction = "keep the approved contract unchanged"
	if _, err = s.QueueSteer(ctx, "decision", parent.ID, runID, correction); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ClaimSteer(ctx, parent.ID, runID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DeliverSteer(ctx, parent.ID, runID, "decision", correction); err != nil {
		t.Fatal(err)
	}
	child, err := e.DelegateSubtask(ctx, parent.ID, "bot_frontend", "current child", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	if done := awaitTask(t, s, parent.ID); done.Status != core.TaskCompleted {
		t.Fatal(done.Status, done.ResultSummary)
	}
	if newPlan := e.planSession(ctx, parent, emp); newPlan.id == old.id || newPlan.marker.TaskID != parent.ID {
		t.Fatal("did not rebuild Pi session")
	}
	for _, row := range contextTrace(t, trace) {
		msg, _ := row["message"].(string)
		if strings.Contains(msg, goal) && strings.Contains(msg, correction) && strings.Contains(msg, child.ID) && strings.Contains(msg, "fixture done") {
			return
		}
	}
	t.Fatal("missing goal, child delivery or confirmed correction")
}
