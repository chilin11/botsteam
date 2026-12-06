package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Turn 1 (Bot A) and turn 2 (Leader B) each wrote real Pi history. Turn 2's
// latest Run then failed before startup confirmation. Whether turn 2 is skipped
// for handover must depend on ALL of its Runs, never only the latest one.
func TestMainHandoverSkipsOnlyTurnsThatNeverStartedPi(t *testing.T) {
	for _, tc := range []struct {
		name          string
		earlierRun    bool // turn 2 also has an earlier Run that confirmed startup
		wantSourceIdx int
	}{
		{"yielded turn with history is still the source", true, 1},
		{"turn that never started Pi is skipped", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			e := NewEngine(db, Options{PiPath: "/nonexistent/offline-pi", SessionDir: t.TempDir()})
			defer e.Close(ctx)
			p, _ := db.GetProject(ctx, "proj_botsteam")
			a, _ := db.GetEmployee(ctx, "bot_frontend")
			b, _ := db.GetEmployee(ctx, "bot_leader")
			for _, emp := range []*core.Employee{a, b} {
				emp.ProviderID, emp.ModelID, emp.ThinkingLevel = "offline", "m", "off"
				if err := db.UpsertEmployee(ctx, emp); err != nil {
					t.Fatal(err)
				}
			}
			conv, err := db.CreateConversation(ctx, p.ID, "handover")
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			tasks := []*core.Task{
				{ID: "task_h1", ProjectID: p.ID, ConversationID: conv.ID, AssignedEmployeeID: a.ID, Mode: core.ModeDirect, Channel: core.ChannelProject, Title: "ALPHA", CreatedAt: now.Add(-3 * time.Second)},
				{ID: "task_h2", ProjectID: p.ID, ConversationID: conv.ID, AssignedEmployeeID: b.ID, Mode: core.ModeLeader, Channel: core.ChannelProject, Title: "BETA", CreatedAt: now.Add(-2 * time.Second)},
				{ID: "task_h3", ProjectID: p.ID, ConversationID: conv.ID, AssignedEmployeeID: a.ID, Mode: core.ModeDirect, Channel: core.ChannelProject, Title: "What changed?", CreatedAt: now.Add(-time.Second)},
			}
			for i, task := range tasks {
				if err := db.CreateTask(ctx, task); err != nil {
					t.Fatal(err)
				}
				if i == 2 {
					break
				}
				emp := a
				if i == 1 {
					emp = b
				}
				if i == 0 || tc.earlierRun {
					plan := e.planSession(ctx, task, emp)
					if err := os.MkdirAll(plan.dir, 0o700); err != nil {
						t.Fatal(err)
					}
					data := fmt.Sprintf("{\"type\":\"session\",\"id\":%q}\n{\"text\":%q}\n", plan.id, task.Title)
					if err := os.WriteFile(filepath.Join(plan.dir, "history_"+plan.id+".jsonl"), []byte(data), 0o600); err != nil {
						t.Fatal(err)
					}
					if err := plan.writeMarker(sessionMarker{TaskID: task.ID}); err != nil {
						t.Fatal(err)
					}
					status := core.RunSettled
					if i == 1 {
						status = core.RunAborted // yielded, then resumed below
					}
					if err := db.CreateRun(ctx, &core.Run{ID: fmt.Sprintf("run_h%d", i), TaskID: task.ID, EmployeeID: emp.ID, ModelID: "m", EffectiveModel: "m", Status: status, StartedAt: now.Add(-2 * time.Second)}); err != nil {
						t.Fatal(err)
					}
				}
				status := core.TaskCompleted
				if i == 1 {
					// Latest Run failed before startup confirmation (no effective model).
					if err := db.CreateRun(ctx, &core.Run{ID: "run_h_resume", TaskID: task.ID, EmployeeID: emp.ID, ModelID: "m", Status: core.RunFailed, StartedAt: now.Add(-time.Second)}); err != nil {
						t.Fatal(err)
					}
					status = core.TaskFailed
				}
				if err := db.FinalizeTask(ctx, task.ID, "", status, core.RunFailed, "fixture", "", nil); err != nil {
					t.Fatal(err)
				}
			}
			// Transferring to an enabled Bot must still inherit the former Bot's
			// settled history after that Bot is disabled.
			revokeTestBot(t, db, b.ID, true)
			next := tasks[2]
			got, err := e.prepareMainHandover(ctx, next, p, a, e.planSession(ctx, next, a), "")
			if err != nil {
				t.Fatal(err)
			}
			if want := tasks[tc.wantSourceIdx].ID; got.marker.TaskID != want {
				t.Fatalf("handover source %s, want %s (reason %q)", got.marker.TaskID, want, got.reason)
			}
		})
	}
}

// Turn 2 confirmed Pi startup but was stopped before its prompt was sent (e.g.
// during pre-prompt threshold compaction): it has no checkpoint and no history.
// The next turn must continue turn 1 instead of failing every later message.
func TestMainHandoverSkipsStartedTurnThatNeverSentPrompt(t *testing.T) {
	for _, tc := range []struct {
		name       string
		nextLeader bool // next turn switches to another Bot
		promptSent bool // turn 2 recorded run_prompt_input but its history is gone
		wantErr    bool
		readOnly   bool // isolated continuation did not participate in the main session
	}{
		{"same Bot continues the earlier turn", false, false, false, false},
		{"switched Bot inherits the earlier turn", true, false, false, false},
		{"prompted turn with lost history still fails closed", true, true, true, false},
		{"read-only continuation has no history to inherit", true, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			e := NewEngine(db, Options{PiPath: "/nonexistent/offline-pi", SessionDir: t.TempDir()})
			defer e.Close(ctx)
			p, _ := db.GetProject(ctx, "proj_botsteam")
			a, _ := db.GetEmployee(ctx, "bot_frontend")
			b, _ := db.GetEmployee(ctx, "bot_leader")
			for _, emp := range []*core.Employee{a, b} {
				emp.ProviderID, emp.ModelID, emp.ThinkingLevel = "offline", "m", "off"
				if err := db.UpsertEmployee(ctx, emp); err != nil {
					t.Fatal(err)
				}
			}
			conv, err := db.CreateConversation(ctx, p.ID, "compaction stop")
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			done := &core.Task{ID: "task_c1", ProjectID: p.ID, ConversationID: conv.ID, AssignedEmployeeID: a.ID, Mode: core.ModeDirect, Channel: core.ChannelProject, Title: "ALPHA", CreatedAt: now.Add(-3 * time.Second)}
			stopped := &core.Task{ID: "task_c2", ProjectID: p.ID, ConversationID: conv.ID, AssignedEmployeeID: a.ID, Mode: core.ModeDirect, Channel: core.ChannelProject, Title: "publish", CreatedAt: now.Add(-2 * time.Second)}
			stopped.ReadOnly = tc.readOnly
			nextEmp := a
			mode := core.ModeDirect
			if tc.nextLeader {
				nextEmp, mode = b, core.ModeLeader
			}
			next := &core.Task{ID: "task_c3", ProjectID: p.ID, ConversationID: conv.ID, AssignedEmployeeID: nextEmp.ID, Mode: mode, Channel: core.ChannelProject, Title: "hello", CreatedAt: now.Add(-time.Second)}
			for _, task := range []*core.Task{done, stopped, next} {
				if err := db.CreateTask(ctx, task); err != nil {
					t.Fatal(err)
				}
			}
			plan := e.planSession(ctx, done, a)
			if err := os.MkdirAll(plan.dir, 0o700); err != nil {
				t.Fatal(err)
			}
			data := fmt.Sprintf("{\"type\":\"session\",\"id\":%q}\n{\"text\":\"ALPHA\"}\n", plan.id)
			if err := os.WriteFile(filepath.Join(plan.dir, "history_"+plan.id+".jsonl"), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := plan.writeMarker(sessionMarker{TaskID: done.ID}); err != nil {
				t.Fatal(err)
			}
			if err := db.CreateRun(ctx, &core.Run{ID: "run_c1", TaskID: done.ID, EmployeeID: a.ID, ModelID: "m", EffectiveModel: "m", Status: core.RunSettled, StartedAt: now.Add(-3 * time.Second)}); err != nil {
				t.Fatal(err)
			}
			if err := db.FinalizeTask(ctx, done.ID, "", core.TaskCompleted, core.RunSettled, "fixture", "", nil); err != nil {
				t.Fatal(err)
			}
			if tc.readOnly {
				isolated, err := e.prepareMainHandover(ctx, stopped, p, a, e.planSession(ctx, stopped, a), "")
				if err != nil || isolated.dir != "" || isolated.kind != sessionFresh {
					t.Fatalf("read-only continuation must start without main history: %+v, %v", isolated, err)
				}
			}
			// Pi startup confirmed (effective model) and then the user stopped it.
			if err := db.CreateRun(ctx, &core.Run{ID: "run_c2", TaskID: stopped.ID, EmployeeID: a.ID, ModelID: "m", EffectiveModel: "m", Status: core.RunAborted, StartedAt: now.Add(-2 * time.Second)}); err != nil {
				t.Fatal(err)
			}
			if tc.promptSent {
				if _, err := db.RecordEvent(ctx, stopped.ID, "run_c2", "run_prompt_input", `{"round":1}`); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.FinalizeTask(ctx, stopped.ID, "run_c2", core.TaskCancelled, core.RunAborted, "fixture", "", nil); err != nil {
				t.Fatal(err)
			}
			got, err := e.prepareMainHandover(ctx, next, p, nextEmp, e.planSession(ctx, next, nextEmp), "")
			if tc.wantErr {
				if err == nil {
					t.Fatalf("handover from a prompted turn without history succeeded (source %s)", got.marker.TaskID)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.marker.TaskID != done.ID || got.file == "" {
				t.Fatalf("handover source %q file %q, want %s with history", got.marker.TaskID, got.file, done.ID)
			}
		})
	}
}
