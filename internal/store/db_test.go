package store_test

import (
	"context"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestStore_MigrationsAndDefaults(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_botsteam.db")

	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()

	ctx := context.Background()

	// Verify seeded employees
	employees, err := s.ListEmployees(ctx)
	if err != nil {
		t.Fatalf("ListEmployees failed: %v", err)
	}
	if len(employees) < 4 {
		t.Fatalf("expected at least 4 seeded employees, got %d", len(employees))
	}

	// Verify leader exists
	leader, err := s.GetEmployee(ctx, "bot_leader")
	if err != nil || leader == nil {
		t.Fatalf("expected bot_leader, got %v (err: %v)", leader, err)
	}
	if leader.Role != "leader" {
		t.Errorf("expected role leader, got %s", leader.Role)
	}

	// Verify default project
	projects, err := s.ListProjects(ctx)
	if err != nil || len(projects) == 0 {
		t.Fatalf("ListProjects failed: %v (count: %d)", err, len(projects))
	}
	if projects[0].Mode != core.ModeLeader {
		t.Errorf("expected default project mode leader (teamwork), got %s", projects[0].Mode)
	}

	// Test task creation & handoff
	task := &core.Task{
		ID:                 core.NewID("task"),
		ProjectID:          projects[0].ID,
		Title:              "构建用户认证模块",
		Description:        "实现 JWT 登录和数据库查询",
		AssignedEmployeeID: "bot_backend_senior",
		Mode:               core.ModeDirect,
		Status:             core.TaskPending,
	}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}

	fetched, err := s.GetTask(ctx, task.ID)
	if err != nil || fetched == nil {
		t.Fatalf("GetTask failed: %v", err)
	}
	if fetched.Title != task.Title {
		t.Errorf("task title mismatch: %s vs %s", fetched.Title, task.Title)
	}

	// Save handoff contract
	handoff := &core.HandoffContract{
		SourceTaskID:     task.ID,
		SourceEmployeeID: "bot_backend_senior",
		CommitSHA:        "a1b2c3d4",
		Summary:          "完成 POST /api/auth/login 接口",
		APISpec:          "POST /api/auth/login { username, password } -> { token }",
		ChangedFiles:     []string{"internal/auth/handler.go", "internal/auth/jwt.go"},
		TestEvidence:     "go test ./internal/auth/... PASS",
		Revision:         1,
	}
	if err := s.SaveHandoff(ctx, handoff); err != nil {
		t.Fatalf("SaveHandoff failed: %v", err)
	}

	fetchedWithHandoff, err := s.GetTask(ctx, task.ID)
	if err != nil || fetchedWithHandoff.Handoff == nil {
		t.Fatalf("expected handoff populated on task, got nil")
	}
	if fetchedWithHandoff.Handoff.CommitSHA != "a1b2c3d4" {
		t.Errorf("handoff commit sha mismatch: %s", fetchedWithHandoff.Handoff.CommitSHA)
	}
	if len(fetchedWithHandoff.Handoff.ChangedFiles) != 2 {
		t.Errorf("handoff changed files count mismatch: %d", len(fetchedWithHandoff.Handoff.ChangedFiles))
	}

	// Test Memory Search
	mem := &core.MemoryEntry{
		ID:           core.NewID("mem"),
		EmployeeID:   "bot_backend_senior",
		Scope:        core.ScopeEmployee,
		Kind:         "pattern",
		Title:        "Go Gin 路由优雅关停",
		Content:      "使用 context.WithTimeout 配合 srv.Shutdown 避免长连接中断",
		Verification: core.VerificationValidated,
		Revision:     1,
	}
	if err := s.SaveMemory(ctx, mem); err != nil {
		t.Fatalf("SaveMemory failed: %v", err)
	}

	found, err := s.SearchMemories(ctx, core.ScopeEmployee, "bot_backend_senior", "优雅关停", 5)
	if err != nil {
		t.Fatalf("SearchMemories failed: %v", err)
	}
	if len(found) != 1 || found[0].Title != mem.Title {
		t.Fatalf("SearchMemories result mismatch: %+v", found)
	}

	// Event recording
	ev, err := s.RecordEvent(ctx, task.ID, "run_1", "test_event", `{"ok":true}`)
	if err != nil || ev == nil {
		t.Fatalf("RecordEvent failed: %v", err)
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("ListEvents failed: %v (len: %d)", err, len(events))
	}
}
