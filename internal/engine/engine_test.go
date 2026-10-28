package engine_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func TestEngine_DirectAndHandoffFlow(t *testing.T) {
	piPath := piruntime.ResolvePiPath()
	if _, err := os.Stat(piPath); err != nil {
		t.Skipf("pi binary not found at %s", piPath)
	}

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "engine_test.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()
	configureBlockedFixture(t, s, tmpDir)

	eng := engine.NewEngine(s, engine.Options{
		MaxConcurrentRuns: 2,
		PiPath:            piPath,
		PrepareRun:        blockedFixtureRun,
	})

	defer eng.Close(context.Background())
	ctx := context.Background()

	// 1. Verify direct mode task submission to specific bot
	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{
		ProjectID:          "proj_botsteam",
		Title:              "初始化用户表与密码哈希",
		Description:        "创建 user 表，支持 bcrypt 存储密码",
		Mode:               core.ModeDirect,
		AssignedEmployeeID: "bot_backend_senior",
	})
	if err != nil {
		t.Fatalf("SubmitTask (direct) failed: %v", err)
	}
	if task.AssignedEmployeeID != "bot_backend_senior" {
		t.Errorf("expected bot_backend_senior, got %s", task.AssignedEmployeeID)
	}

	// Wait briefly for background execution to pick up task
	time.Sleep(300 * time.Millisecond)

	// 2. Test subtask delegation with handoff from backend to frontend
	backendHandoff := engine.BuildHandoff(
		task.ID,
		"bot_backend_senior",
		"c0ffee12",
		"用户表已创建，提供 /api/v1/users 列表与详情接口",
		"GET /api/v1/users -> [{ id: string, name: string, role: string }]",
		[]string{"schema.sql", "user_handlers.go"},
		"go test -v ./... (5 passed)",
		"分页目前只支持 offset/limit",
		1,
	)

	subtask, err := eng.DelegateSubtask(
		ctx,
		task.ID,
		"bot_frontend_junior",
		"实现用户列表表格组件",
		"基于后端用户接口渲染管理表格",
		backendHandoff,
	)
	if err != nil {
		t.Fatalf("DelegateSubtask failed: %v", err)
	}
	if subtask.ParentID != task.ID {
		t.Errorf("subtask parentID mismatch: %s vs %s", subtask.ParentID, task.ID)
	}

	// Verify handoff format
	formattedHandoff := engine.FormatHandoffContext(backendHandoff)
	if !strings.Contains(formattedHandoff, "c0ffee12") || !strings.Contains(formattedHandoff, "/api/v1/users") {
		t.Errorf("formatted handoff missing commit or spec: %s", formattedHandoff)
	}

	// 3. Test cancellation
	cancelTask, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{
		ProjectID:          "proj_botsteam",
		Title:              "将被取消的长任务",
		Description:        "用于测试主动取消",
		AssignedEmployeeID: "bot_reviewer",
	})
	if err != nil {
		t.Fatalf("SubmitTask for cancel failed: %v", err)
	}

	if err := eng.CancelTask(ctx, cancelTask.ID); err != nil {
		t.Fatalf("CancelTask failed: %v", err)
	}

	time.Sleep(100 * time.Millisecond)
	cancelled, err := s.GetTask(ctx, cancelTask.ID)
	if err != nil || cancelled == nil {
		t.Fatalf("GetTask failed: %v", err)
	}
	if cancelled.Status != core.TaskCancelled {
		t.Errorf("expected status cancelled, got %s", cancelled.Status)
	}
}

func TestEngine_ParallelSubtaskDelegation(t *testing.T) {
	piPath := piruntime.ResolvePiPath()
	if _, err := os.Stat(piPath); err != nil {
		t.Skipf("pi binary not found at %s", piPath)
	}

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "parallel_test.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()
	configureBlockedFixture(t, s, tmpDir)

	// Configure concurrency = 3 to allow multiple bots to work concurrently
	eng := engine.NewEngine(s, engine.Options{
		MaxConcurrentRuns: 3,
		PiPath:            piPath,
		PrepareRun:        blockedFixtureRun,
	})
	defer eng.Close(context.Background())

	if eng.ConcurrencyLimit() != 3 {
		t.Errorf("expected concurrency 3, got %d", eng.ConcurrencyLimit())
	}

	ctx := context.Background()

	// 1. Submit Leader parent task
	leaderTask, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{
		ProjectID:          "proj_botsteam",
		Title:              "开发新一代工作区功能",
		Description:        "Leader 统一规划前后端协同交付",
		Mode:               core.ModeLeader,
		AssignedEmployeeID: "bot_leader",
	})
	if err != nil {
		t.Fatalf("submit leader task: %v", err)
	}

	// 2. Concurrently delegate Backend Subtask
	backendSubtask, err := eng.DelegateSubtask(
		ctx,
		leaderTask.ID,
		"bot_backend_senior",
		"实现工作区存储后端接口",
		"创建 RESTful 端点与数据模型",
		nil,
	)
	if err != nil {
		t.Fatalf("delegate backend subtask: %v", err)
	}

	// 3. Concurrently delegate Frontend Subtask
	frontendSubtask, err := eng.DelegateSubtask(
		ctx,
		leaderTask.ID,
		"bot_frontend_junior",
		"实现工作区侧边栏与文件树",
		"对接工作区文件列表端点并渲染交互树",
		nil,
	)
	if err != nil {
		t.Fatalf("delegate frontend subtask: %v", err)
	}

	// Both subtasks should exist with proper parent linkage
	if backendSubtask.ParentID != leaderTask.ID || frontendSubtask.ParentID != leaderTask.ID {
		t.Errorf("parent ID mismatch on delegated subtasks")
	}

	time.Sleep(250 * time.Millisecond)

	// Verify both subtasks can be queried as children of leaderTask
	subtasks, err := s.ListSubtasks(ctx, leaderTask.ID)
	if err != nil || len(subtasks) != 2 {
		t.Fatalf("expected 2 subtasks, got %d (err: %v)", len(subtasks), err)
	}

	active := eng.ActiveCount()
	t.Logf("Observed %d concurrently active bot runs", active)
}

// Keep host API tests deterministic and entirely offline, without a model loop.
func blockedFixtureRun(ctx context.Context, _ *core.Task, _ *core.Project, _ *core.Employee, _ string) (engine.RunSetup, error) {
	<-ctx.Done()
	return engine.RunSetup{}, ctx.Err()
}
func configureBlockedFixture(t *testing.T, s *store.Store, root string) {
	t.Helper()
	ctx := context.Background()
	p, err := s.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = root
	if err = s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListEmployees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, emp := range rows {
		emp.ProviderID = "offline"
		emp.ModelID = "offline-model"
		if err = s.UpsertEmployee(ctx, &emp); err != nil {
			t.Fatal(err)
		}
	}
}
