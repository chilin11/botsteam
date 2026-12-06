package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestTeamMemoryIsolationAcrossDelegationAndResume(t *testing.T) {
	const (
		leaderID      = "bot_leader"
		memberID      = "bot_frontend"
		leaderPrivate = "LEADER_PRIVATE_AMBER"
		memberPrivate = "MEMBER_PRIVATE_VIOLET"
		shared        = "PROJECT_SHARED_INDIGO"
	)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Hold each real attempt at setup so the test can issue the corresponding
	// runtime tool calls without racing the offline Pi's immediate final reply.
	type turn struct {
		taskID, trace string
		proceed       chan struct{}
	}
	started := make(chan turn, 3)
	dir := t.TempDir()
	e, s, _ := contextFixture(t, func(runCtx context.Context, task *core.Task, _ *core.Project, _ *core.Employee, runID string) (RunSetup, error) {
		r := turn{task.ID, filepath.Join(dir, runID+".jsonl"), make(chan struct{})}
		select {
		case started <- r:
		case <-runCtx.Done():
			return RunSetup{}, runCtx.Err()
		}
		select {
		case <-r.proceed:
			return RunSetup{Env: map[string]string{"BOTSTEAM_CONTEXT_TRACE": r.trace}}, nil
		case <-runCtx.Done():
			return RunSetup{}, runCtx.Err()
		}
	})
	next := func(taskID string) turn {
		t.Helper()
		select {
		case r := <-started:
			if r.taskID != taskID {
				t.Fatalf("unexpected attempt for %s, want %s", r.taskID, taskID)
			}
			return r
		case <-ctx.Done():
			t.Fatalf("waiting for attempt for %s: %v", taskID, ctx.Err())
			return turn{}
		}
	}
	p, err := s.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	// All three notes deliberately match the same task and search term. An
	// absent foreign marker must be an ownership decision, not a lexical miss.
	for _, m := range []core.MemoryEntry{
		{Scope: core.ScopeEmployee, EmployeeID: leaderID, Content: leaderPrivate},
		{Scope: core.ScopeEmployee, EmployeeID: memberID, Content: memberPrivate},
		{Scope: core.ScopeProject, Content: shared},
	} {
		m.ProjectID, m.Title = p.ID, "Paletteprobe contrast check"
		m.SourceEnvironment, m.Verification = memoryEnvironment(p), core.VerificationValidated
		if err := s.SaveMemory(ctx, &m); err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(taskID, tool, args string) any {
		t.Helper()
		v, err := e.RuntimeTool(ctx, taskID, tool, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s for %s: %v", tool, taskID, err)
		}
		return v
	}
	checkSearch := func(taskID, ownerMarker string) {
		t.Helper()
		rows := invoke(taskID, "memory_search", `{"query":"Paletteprobe"}`).([]recalledMemory)
		found := map[string]bool{}
		for _, row := range rows {
			found[row.Content] = true
		}
		if len(rows) != 2 || !found[ownerMarker] || !found[shared] {
			t.Errorf("search for %s should return only its private note and the project note: %v", taskID, found)
		}
	}

	root, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: p.ID, AssignedEmployeeID: leaderID, Mode: core.ModeLeader, Title: "Review Paletteprobe contrast check"})
	if err != nil {
		t.Fatal(err)
	}
	first := next(root.ID)
	roster, err := json.Marshal(invoke(root.ID, "team_list", `{}`))
	if err != nil {
		t.Fatal(err)
	}
	if text := string(roster); !strings.Contains(text, `"id":"bot_frontend"`) || strings.Contains(text, leaderPrivate) || strings.Contains(text, memberPrivate) {
		t.Fatalf("public roster missing target or exposing private memory: %s", text)
	}
	checkSearch(root.ID, leaderPrivate)
	dispatch := invoke(root.ID, "delegate_task", `{"assigned_employee_id":"bot_frontend","title":"Paletteprobe contrast check","description":"Verify Paletteprobe toolbar contrast."}`).(map[string]any)
	childID := dispatch["task_id"].(string)
	close(first.proceed)
	worker := next(childID)
	checkSearch(childID, memberPrivate)
	close(worker.proceed)
	resumed := next(root.ID)
	close(resumed.proceed)
	if result := awaitTask(t, s, root.ID); result.Status != core.TaskCompleted {
		t.Fatalf("Leader did not complete: %+v", result)
	}
	child, err := s.GetTask(ctx, childID)
	if err != nil || child == nil || child.ParentID != root.ID || child.AssignedEmployeeID != memberID || child.Status != core.TaskCompleted || child.ResultSummary != "fixture done" {
		t.Fatalf("missing settled member delivery: %+v (%v)", child, err)
	}

	// Read what Pi actually received, including the fixed system prompt; do
	// not rebuild the prompt or mistake a redacted audit record for delivery.
	prompt := func(r turn, forbidden string) string {
		t.Helper()
		var message string
		for _, row := range contextTrace(t, r.trace) {
			if system, ok := row["system"].(string); ok && strings.Contains(system, forbidden) {
				t.Fatalf("%s system prompt exposed %s", r.taskID, forbidden)
			}
			if row["type"] == "prompt" {
				if message != "" {
					t.Fatalf("unexpected second prompt for attempt %s", r.trace)
				}
				message, _ = row["message"].(string)
			}
		}
		if message == "" || strings.Contains(message, forbidden) {
			t.Fatalf("%s prompt missing or exposed %s", r.taskID, forbidden)
		}
		return message
	}
	if text := prompt(first, memberPrivate); !strings.Contains(text, `"team_directory"`) || !strings.Contains(text, leaderPrivate) {
		t.Error("initial Leader did not receive its roster and own matching memory")
	}
	memberPrompt := prompt(worker, leaderPrivate)
	for _, want := range []string{`"parent_task_id":"` + root.ID + `"`, "Verify Paletteprobe toolbar contrast.", memberPrivate} {
		if !strings.Contains(memberPrompt, want) {
			t.Errorf("member prompt missing %q", want)
		}
	}
	text := prompt(resumed, memberPrivate)
	_, update, ok := strings.Cut(text, "Delegation update (JSON):\n")
	var packet struct {
		Deliveries []childDelivery `json:"ready_child_deliveries"`
	}
	if !ok || json.NewDecoder(strings.NewReader(update)).Decode(&packet) != nil || len(packet.Deliveries) != 1 {
		t.Fatal("resumed Leader did not receive a delegation update with one delivery")
	}
	if d := packet.Deliveries[0]; d.TaskID != child.ID || d.Status != child.Status || d.Summary != child.ResultSummary {
		t.Fatalf("resumed Leader received the wrong member outcome: %+v", d)
	}
}
