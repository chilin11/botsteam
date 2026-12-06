package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func TestIdleCompactionDisabledByDefaultAndPersistsConfig(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sessDir := filepath.Join(dir, "sessions")
	e := NewEngine(s, Options{SessionDir: sessDir, MaxConcurrentRuns: 1})
	defer e.Close(context.Background())

	if cfg := e.IdleCompactionConfig(); cfg.Enabled || cfg.LeadSeconds != 120 {
		t.Fatalf("unexpected default idle compaction config: %+v", cfg)
	}
	saved, err := e.SetIdleCompactionConfig(IdleCompactionConfig{Enabled: true, LeadSeconds: 90})
	if err != nil || !saved.Enabled || saved.LeadSeconds != 90 {
		t.Fatalf("save idle compaction config: %+v %v", saved, err)
	}
	reloaded := newIdleCompactionState(sessDir).get()
	if !reloaded.Enabled || reloaded.LeadSeconds != 90 {
		t.Fatalf("reloaded idle compaction config mismatch: %+v", reloaded)
	}
}

func TestIdleCompactionGuardsCacheWindowThresholdAndQuestions(t *testing.T) {
	dir := t.TempDir()
	workDir := filepath.Join(dir, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	workDir, _ = filepath.EvalSymlinks(workDir)
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sessDir := filepath.Join(dir, "sessions")
	e := NewEngine(s, Options{SessionDir: sessDir, MaxConcurrentRuns: 1})
	defer e.Close(context.Background())
	ctx := context.Background()

	emp, err := s.GetEmployee(ctx, "bot_leader")
	if err != nil || emp == nil {
		t.Fatal(emp, err)
	}
	emp.ProviderID, emp.ModelID, emp.AutoCompact, emp.CompactThreshold = "openai", "gpt-5", true, 75
	if err := s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	p := &core.Project{ID: "proj_idle", Name: "Idle", RootPath: workDir, Mode: core.ModeDirect, DefaultEmployeeID: emp.ID}
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	task := &core.Task{
		ID:                 "task_idle_1",
		ProjectID:          p.ID,
		Channel:            core.ChannelDirect,
		Mode:               core.ModeDirect,
		AssignedEmployeeID: emp.ID,
		Title:              "settled",
		Description:        "settled",
		Status:             core.TaskPending,
		CreatedAt:          now.Add(-4 * time.Minute),
		UpdatedAt:          now.Add(-4 * time.Minute),
	}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	plan := e.planSession(ctx, task, emp)
	if err := os.MkdirAll(plan.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sessionFile := filepath.Join(plan.dir, "2026-01-01_"+plan.id+".jsonl")
	header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": plan.id, "cwd": workDir})
	if err := os.WriteFile(sessionFile, append(header, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	lastUsed := now.Add(-4 * time.Minute)
	if err := os.Chtimes(sessionFile, lastUsed, lastUsed); err != nil {
		t.Fatal(err)
	}
	plan.file = sessionFile
	if err := plan.writeMarker(sessionMarker{TaskID: task.ID, SessionID: plan.id, UpdatedAt: lastUsed.Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	// Restore exact timestamps because writeMarker sets UpdatedAt to time.Now().
	rawMarker, _ := json.Marshal(sessionMarker{TaskID: task.ID, SessionID: plan.id, UpdatedAt: lastUsed.Format(time.RFC3339Nano)})
	if err := os.WriteFile(filepath.Join(plan.dir, markerFile), rawMarker, 0o600); err != nil {
		t.Fatal(err)
	}
	used, pct := 80000, 80.0
	statsPayload, _ := json.Marshal(&piruntime.SessionStats{
		SessionID:    plan.id,
		ContextUsage: &piruntime.ContextUsage{Tokens: &used, ContextWindow: 100000, Percent: &pct},
	})
	if err := e.emit(ctx, task.ID, "", "context_usage", string(statsPayload)); err != nil {
		t.Fatal(err)
	}

	// Default disabled.
	if due, reason := e.IdleCompactionDue(ctx, task.ID, now); due || reason != "disabled" {
		t.Fatalf("expected disabled, got due=%v reason=%q", due, reason)
	}
	if _, err := e.SetIdleCompactionConfig(IdleCompactionConfig{Enabled: true, LeadSeconds: 120}); err != nil {
		t.Fatal(err)
	}
	// Default cache window is 5m, lead 2m => trigger at [3m, 5m); idleFor is 4m => due.
	if due, reason := e.IdleCompactionDue(ctx, task.ID, now); !due || reason != "due" {
		t.Fatalf("expected due at 4m idle, got due=%v reason=%q", due, reason)
	}
	// Too early (2m idle < 3m trigger).
	if due, reason := e.IdleCompactionDue(ctx, task.ID, lastUsed.Add(2*time.Minute)); due || reason != "too_early" {
		t.Fatalf("expected too_early at 2m idle, got due=%v reason=%q", due, reason)
	}
	// Cache already expired (6m idle >= 5m window).
	if due, reason := e.IdleCompactionDue(ctx, task.ID, lastUsed.Add(6*time.Minute)); due || reason != "cache_expired" {
		t.Fatalf("expected cache_expired at 6m idle, got due=%v reason=%q", due, reason)
	}
	// Pending question blocks idle compaction.
	e.mu.Lock()
	e.questions = map[string]*pendingQuestion{"q1": {}}
	e.mu.Unlock()
	if due, reason := e.IdleCompactionDue(ctx, task.ID, now); due || reason != "pending_questions" {
		t.Fatalf("expected pending_questions, got due=%v reason=%q", due, reason)
	}
}
