package store_test

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// A fresh database and all previous generations must converge on the same
// names, in the same order, without replacing the employee records.
func TestSeedRenamesOnlyUntouchedLegacyPresetBots(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seed.db")
	presets := []struct{ id, name, oldest, previous, interim string }{
		{"bot_leader", "协调员", "Leader (团队主管)", "Leader", "协调员"},
		{"bot_architect", "架构师", "系统架构师", "架构师", "架构师"},
		{"bot_backend_senior", "进阶后端", "高级后端工程师", "高级后端", "后端开发"},
		{"bot_backend_junior", "后端开发", "初级后端工程师", "初级后端", "后端支持"},
		{"bot_frontend", "进阶前端", "前端工程师", "高级前端", "前端开发"},
		{"bot_frontend_junior", "前端开发", "初级前端工程师", "初级前端", "前端支持"},
		{"bot_reviewer", "代码审查", "代码审查员", "代码审查", "代码审查"},
	}
	for generation := 0; generation < 4; generation++ {
		s, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		list, err := s.ListEmployees(ctx)
		if err != nil || len(list) < len(presets) {
			t.Fatalf("ListEmployees: %v (%d)", err, len(list))
		}
		for i, want := range presets {
			emp := list[i]
			if emp.ID != want.id || emp.Name != want.name {
				t.Fatalf("generation %d, row %d: got %s %q, want %s %q", generation, i, emp.ID, emp.Name, want.id, want.name)
			}
			if generation < 3 {
				emp.Name = []string{want.oldest, want.previous, want.interim}[generation]
				if err = s.UpsertEmployee(ctx, &emp); err != nil {
					t.Fatal(err)
				}
			}
		}
		s.Close()
	}
}

func TestSeedMatchesNameAndInstructionsIndependently(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "custom.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	backend, err := s.GetEmployee(ctx, "bot_backend_senior")
	if err != nil || backend == nil {
		t.Fatalf("GetEmployee: %v", err)
	}
	backend.Name = "高级后端"
	backend.Instructions = "你是高级后端工程师。请遵守我的自定义指令。"
	backend.ProviderID, backend.ModelID, backend.ThinkingLevel, backend.TaskLevel = "my-provider", "my-model", "low", "mid"
	backend.ToolCapabilities = []string{"files"}
	backend.Disabled = true
	if err := s.UpsertEmployee(ctx, backend); err != nil {
		t.Fatal(err)
	}
	frontend, err := s.GetEmployee(ctx, "bot_frontend")
	if err != nil || frontend == nil {
		t.Fatalf("GetEmployee: %v", err)
	}
	defaultInstructions := frontend.Instructions
	frontend.Name = "初级后端" // Exact old preset name, but for a different ID.
	frontend.Instructions = "你是高级前端工程师。负责前端架构、复杂交互、状态管理与性能优化，基于后端 API 规范实现完整页面。"
	if err := s.UpsertEmployee(ctx, frontend); err != nil {
		t.Fatal(err)
	}
	history := &core.Task{ID: "old_handoff", ProjectID: "proj_botsteam", AssignedEmployeeID: backend.ID, Mode: core.ModeDirect, Title: "高级后端的既有任务"}
	if err := s.CreateTask(ctx, history); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.GetEmployee(ctx, backend.ID)
	if err != nil || got == nil {
		t.Fatalf("GetEmployee: %v", err)
	}
	backend.Name, backend.UpdatedAt = "进阶后端", got.UpdatedAt
	if !reflect.DeepEqual(got, backend) {
		t.Errorf("rename changed other settings: got %+v, want %+v", got, backend)
	}
	got, err = s.GetEmployee(ctx, frontend.ID)
	if err != nil || got == nil || got.Name != frontend.Name || got.Instructions != defaultInstructions {
		t.Errorf("expected only official instructions updated: %+v (%v)", got, err)
	}
	task, err := s.GetTask(ctx, history.ID)
	if err != nil || task == nil || task.AssignedEmployeeID != history.AssignedEmployeeID || task.Title != history.Title {
		t.Fatalf("migration changed task history: %+v (%v)", task, err)
	}
}
