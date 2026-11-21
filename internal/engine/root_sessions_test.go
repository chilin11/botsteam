package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

type rootSessionFixture struct {
	ctx context.Context
	db  *store.Store
	e   *Engine
}

func newRootSessionFixture(t *testing.T) *rootSessionFixture {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	e := NewEngine(db, Options{PiPath: "/nonexistent/offline-pi", SessionDir: t.TempDir()})
	t.Cleanup(func() { e.Close(ctx) })
	return &rootSessionFixture{ctx: ctx, db: db, e: e}
}

func (f *rootSessionFixture) employee(t *testing.T, id, provider, model string) *core.Employee {
	t.Helper()
	emp, err := f.db.GetEmployee(f.ctx, id)
	if err != nil || emp == nil {
		t.Fatalf("employee %s: %v", id, err)
	}
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel = provider, model, "off"
	if err = f.db.UpsertEmployee(f.ctx, emp); err != nil {
		t.Fatal(err)
	}
	return emp
}

// settledTurn records a completed root turn whose Run used `models`, with its Pi
// history checkpointed under each legacy model-scoped key (oldest first).
func (f *rootSessionFixture) settledTurn(t *testing.T, task *core.Task, p *core.Project, provider string, models []string, cwd string) map[string]sessionPlan {
	t.Helper()
	if err := f.db.CreateTask(f.ctx, task); err != nil {
		t.Fatal(err)
	}
	out := map[string]sessionPlan{}
	for i, model := range models {
		plan := f.e.loadPlan(legacyRootSessionKey(task, p, task.AssignedEmployeeID, provider, model), false, task, false)
		if err := os.MkdirAll(plan.dir, 0o700); err != nil {
			t.Fatal(err)
		}
		header, _ := json.Marshal(map[string]any{"type": "session", "id": plan.id, "cwd": cwd, "version": 3})
		body := append(append(header, '\n'), []byte(`{"type":"message","text":"HISTORY-`+model+`"}`+"\n")...)
		file := filepath.Join(plan.dir, "history_"+plan.id+".jsonl")
		if err := os.WriteFile(file, body, 0o600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		_ = os.Chtimes(file, old, old)
		if err := plan.writeMarker(sessionMarker{TaskID: task.ID}); err != nil {
			t.Fatal(err)
		}
		plan.file = file
		out[model] = plan
		run := &core.Run{ID: task.ID + "_run_" + model, TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, ModelID: model, EffectiveModel: model, Status: core.RunSettled, StartedAt: task.CreatedAt.Add(time.Duration(i) * time.Millisecond)}
		if err := f.db.CreateRun(f.ctx, run); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond) // distinct checkpoint times
	}
	if err := f.db.FinalizeTask(f.ctx, task.ID, "", core.TaskCompleted, core.RunSettled, "done", "", nil); err != nil {
		t.Fatal(err)
	}
	return out
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The production failure: a project conversation's Leader switched model, so a
// model-scoped lookup missed the previous turn's history and the turn failed.
func TestRootHistoryFollowsBotAcrossModelSwitch(t *testing.T) {
	for _, channel := range []string{core.ChannelProject, core.ChannelDirect} {
		t.Run(channel, func(t *testing.T) {
			f := newRootSessionFixture(t)
			p, _ := f.db.GetProject(f.ctx, "proj_botsteam")
			botID, mode := "bot_leader", core.ModeLeader
			if channel == core.ChannelDirect {
				botID, mode = "bot_frontend", core.ModeDirect
			}
			emp := f.employee(t, botID, "offline", "old-model")
			conversation := ""
			if channel == core.ChannelProject {
				conv, err := f.db.CreateConversation(f.ctx, p.ID, "model switch")
				if err != nil {
					t.Fatal(err)
				}
				conversation = conv.ID
			}
			now := time.Now()
			first := &core.Task{ID: "task_first", ProjectID: p.ID, ConversationID: conversation, AssignedEmployeeID: emp.ID, Mode: mode, Channel: channel, Title: "first", CreatedAt: now.Add(-time.Minute)}
			legacy := f.settledTurn(t, first, p, "offline", []string{"old-model"}, "/fixture")["old-model"]
			legacyBytes := readFile(t, legacy.file)

			emp = f.employee(t, botID, "offline", "new-model")
			next := &core.Task{ID: "task_next", ProjectID: p.ID, ConversationID: conversation, AssignedEmployeeID: emp.ID, Mode: mode, Channel: channel, Title: "next", CreatedAt: now}
			if err := f.db.CreateTask(f.ctx, next); err != nil {
				t.Fatal(err)
			}
			plan := f.e.planSession(f.ctx, next, emp)
			if plan.kind != sessionFresh || filepath.Base(plan.dir) != rootSessionKey(next, p, emp.ID) {
				t.Fatalf("expected an empty Bot-scoped location before migration: %+v", plan)
			}
			got, err := f.e.prepareMainHandover(f.ctx, next, p, emp, plan, "")
			if err != nil {
				t.Fatalf("model switch lost the Bot history: %v", err)
			}
			if got.kind != sessionNewTurn || got.marker.TaskID != first.ID || got.dir != plan.dir || got.file == "" {
				t.Fatalf("history not continued from the previous turn: %+v", got)
			}
			if !bytes.Contains(readFile(t, got.file), []byte("HISTORY-old-model")) {
				t.Fatal("migrated history lost the previous turn's content")
			}
			if !bytes.Equal(readFile(t, legacy.file), legacyBytes) {
				t.Fatal("legacy history must be left untouched")
			}

			// After migration, any further switch stays in the same Bot history
			// without needing a handover.
			emp = f.employee(t, botID, "other-provider", "third-model")
			again := f.e.planSession(f.ctx, next, emp)
			if again.dir != got.dir || again.id != got.id || again.kind != sessionNewTurn {
				t.Fatalf("second model switch left the Bot history: %+v", again)
			}
			if same, err := f.e.prepareMainHandover(f.ctx, next, p, emp, again, ""); err != nil || same.id != got.id {
				t.Fatalf("unexpected handover after migration: %v %+v", err, same)
			}
		})
	}
}

// A yielded turn resumed after a model change may leave two legacy checkpoints
// for one task. The most recently written one is the current history.
func TestRootHistoryPrefersNewestLegacyCheckpoint(t *testing.T) {
	f := newRootSessionFixture(t)
	p, _ := f.db.GetProject(f.ctx, "proj_botsteam")
	emp := f.employee(t, "bot_leader", "offline", "model-a")
	conv, err := f.db.CreateConversation(f.ctx, p.ID, "two legacy")
	if err != nil {
		t.Fatal(err)
	}
	first := &core.Task{ID: "task_two", ProjectID: p.ID, ConversationID: conv.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeLeader, Channel: core.ChannelProject, Title: "first", CreatedAt: time.Now().Add(-time.Minute)}
	f.settledTurn(t, first, p, "offline", []string{"model-a", "model-b"}, "/fixture")
	emp = f.employee(t, "bot_leader", "offline", "model-c")
	found, ok, err := f.e.findRootHistory(f.ctx, "", first, p, emp)
	if err != nil || !ok {
		t.Fatalf("legacy history not found: %v", err)
	}
	if !bytes.Contains(readFile(t, found.file), []byte("HISTORY-model-b")) {
		t.Fatalf("picked an older checkpoint: %s", found.file)
	}
}

// Idle compaction of the latest turn must work before migration, compacting the
// legacy history in place regardless of the Bot's currently selected model.
func TestIdleCompactionFindsLegacyModelScopedHistory(t *testing.T) {
	f := newRootSessionFixture(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &core.Project{ID: "proj_legacy_compact", Name: "Legacy", RootPath: root, Mode: core.ModeLeader, DefaultEmployeeID: "bot_leader", LeaderEmployeeID: "bot_leader", SettingsJSON: "{}"}
	if err = f.db.UpsertProject(f.ctx, p); err != nil {
		t.Fatal(err)
	}
	emp := f.employee(t, "bot_leader", "offline", "old-model")
	conv, err := f.db.CreateConversation(f.ctx, p.ID, "compact")
	if err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "task_compact", ProjectID: p.ID, ConversationID: conv.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeLeader, Channel: core.ChannelProject, Title: "turn", CreatedAt: time.Now().Add(-time.Minute)}
	legacy := f.settledTurn(t, task, p, "offline", []string{"old-model"}, root)["old-model"]
	f.employee(t, "bot_leader", "offline", "new-model")
	f.e.mu.Lock()
	_, _, _, plan, _, err := f.e.idleContextLocked(f.ctx, task.ID)
	f.e.mu.Unlock()
	if err != nil {
		t.Fatalf("legacy history unavailable for compaction: %v", err)
	}
	if plan.dir != legacy.dir || plan.id != legacy.id || !strings.HasSuffix(plan.file, "_"+legacy.id+".jsonl") {
		t.Fatalf("compaction targeted the wrong history: %+v", plan)
	}
}
