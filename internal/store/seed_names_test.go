package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// A fresh database and all previous generations must converge on the same
// names, in the same order, without replacing the employee records.
func TestSeedRenamesOnlyUntouchedLegacyPresetBots(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seed.db")
	presets := []struct{ id, name, oldest, previous, interim string }{
		{"bot_leader", "协调", "Leader (团队主管)", "Leader", "协调员"},
		{"bot_architect", "架构", "系统架构师", "架构师", "架构师"},
		{"bot_designer", "设计", "设计", "设计", "设计"},
		{"bot_frontend", "前端", "前端工程师", "高级前端", "进阶前端"},
		{"bot_backend_senior", "后端", "高级后端工程师", "高级后端", "进阶后端"},
		{"bot_tester", "测试", "测试", "测试", "测试"},
		{"bot_reviewer", "审查", "代码审查员", "代码审查", "代码审查"},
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
	backend.Avatar = "🤖" // valid user choice, not a missing preset icon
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
	backend.Name, backend.UpdatedAt = "后端", got.UpdatedAt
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

// Former routine presets fold into the single frontend/backend Bot once: the
// untouched seed row is removed and its own experience and project default
// move over; a renamed row is the user's Bot and stays; history is untouched.
func TestSeedFoldsFormerRoutinePresetsOnce(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "merge.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, e := range []core.Employee{
		{ID: "bot_frontend_junior", Name: "前端开发", Role: "frontend", Avatar: "📱", TaskLevel: "junior", ThinkingLevel: "low", AutoCompact: true, Instructions: "负责常规前端开发：按既定设计和 API 实现页面与组件、调整样式并完成小范围修复。", CreatedAt: now, UpdatedAt: now},
		{ID: "bot_backend_junior", Name: "Leader", Role: "backend", TaskLevel: "junior", CreatedAt: now, UpdatedAt: now},
	} {
		e := e
		if err := s.UpsertEmployee(ctx, &e); err != nil {
			t.Fatal(err)
		}
	}
	mem := &core.MemoryEntry{ID: "mem_junior", EmployeeID: "bot_frontend_junior", Scope: core.ScopeEmployee, Kind: "fact", Title: "vite", Content: "npm run dev serves :5173", Verification: core.VerificationRecorded, CreatedAt: now, UpdatedAt: now}
	if err := s.SaveMemory(ctx, mem); err != nil {
		t.Fatal(err)
	}
	history := &core.Task{ID: "junior_history", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend_junior", Mode: core.ModeDirect, Title: "旧任务"}
	if err := s.CreateTask(ctx, history); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTaskStatus(ctx, history.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	s.Close()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a database from before the merge: nothing retired yet, and a
	// project whose single Bot is the former routine frontend preset.
	if _, err = raw.Exec(`DELETE FROM retired_seed_employees; UPDATE projects SET default_employee_id='bot_frontend_junior' WHERE id='proj_botsteam'`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	for generation := 0; generation < 2; generation++ {
		s, err = store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if e, _ := s.GetEmployee(ctx, "bot_frontend_junior"); e != nil {
			t.Fatalf("generation %d: untouched routine preset still present: %+v", generation, e)
		}
		if e, _ := s.GetEmployee(ctx, "bot_backend_junior"); e == nil || e.Name != "Leader" {
			t.Fatalf("generation %d: renamed Bot must stay the user's own: %+v", generation, e)
		}
		if m, _ := s.GetMemory(ctx, mem.ID); m == nil || m.EmployeeID != "bot_frontend" || m.Content != mem.Content {
			t.Fatalf("generation %d: experience not moved to the frontend Bot: %+v", generation, m)
		}
		if p, _ := s.GetProject(ctx, "proj_botsteam"); p == nil || p.DefaultEmployeeID != "bot_frontend" {
			t.Fatalf("generation %d: project default not moved: %+v", generation, p)
		}
		if task, _ := s.GetTask(ctx, history.ID); task == nil || task.AssignedEmployeeID != "bot_frontend_junior" {
			t.Fatalf("generation %d: task history rewritten: %+v", generation, task)
		}
		s.Close()
	}
}

func TestSeedKeepsConfiguredFormerPresets(t *testing.T) {
	for _, edit := range []string{"instructions", "dispatch_focus", "model", "thinking", "tools", "disabled", "compaction", "workflow", "active task", "skill clash"} {
		t.Run(edit, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "legacy.db")
			s, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			emp := &core.Employee{ID: "bot_backend_junior", Name: "后端开发", Role: "backend", Avatar: "⚙️", TaskLevel: "junior", ThinkingLevel: "low", AutoCompact: true, Instructions: "负责常规后端开发：实现简单 API 与数据校验、编写工具脚本、补充单元测试和小范围修复。"}
			switch edit {
			case "instructions":
				emp.Instructions += " "
			case "dispatch_focus":
				emp.DispatchFocus = "面向旧服务的数据迁移"
			case "model":
				emp.ProviderID, emp.ModelID = "p", "m"
			case "thinking":
				emp.ThinkingLevel = "high"
			case "tools":
				emp.ToolCapabilities = []string{}
			case "disabled":
				emp.Disabled = true
			case "compaction":
				emp.AutoCompact = false
			}
			if err := s.UpsertEmployee(ctx, emp); err != nil {
				t.Fatal(err)
			}
			if edit == "active task" {
				if err := s.CreateTask(ctx, &core.Task{ID: "pending", ProjectID: "proj_botsteam", AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "queued"}); err != nil {
					t.Fatal(err)
				}
			}
			if edit == "skill clash" {
				for _, id := range []string{emp.ID, "bot_backend_senior"} {
					if err := s.SaveSkill(ctx, &core.Skill{ProjectID: "proj_botsteam", EmployeeID: id, Name: "same-name", Description: "notes", Body: "private to " + id, Active: true}); err != nil {
						t.Fatal(err)
					}
				}
			}
			s.Close()
			raw, err := sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := raw.Exec(`DELETE FROM retired_seed_employees`); err != nil {
				t.Fatal(err)
			}
			if edit == "workflow" {
				if _, err := raw.Exec(`INSERT INTO workflows(id,name,steps_json,revision,created_at,updated_at) VALUES('wf_legacy','Saved','[{"employee_id":"bot_backend_junior"}]',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`); err != nil {
					t.Fatal(err)
				}
			}
			raw.Close()
			s, err = store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			got, err := s.GetEmployee(ctx, emp.ID)
			if err != nil || !reflect.DeepEqual(emp, got) {
				t.Fatalf("custom Bot changed: %+v, %v", got, err)
			}
		})
	}
}

func TestRecentPresetInstructionsMigrateExactly(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "copy.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	const old = "协调团队交付：理解需求，按成员职责拆分任务并安排交接，核对跨模块接口契约，完成最终验收。"
	bot, err := s.GetEmployee(ctx, "bot_leader")
	if err != nil || bot == nil {
		t.Fatal("coordinator missing", err)
	}
	current := bot.Instructions
	bot.Name, bot.ModelID, bot.ProviderID, bot.ThinkingLevel, bot.ToolCapabilities = "阿宁", "m", "p", "xhigh", []string{"browser"}
	for _, text := range []string{old, old + "\n"} {
		bot.Instructions = text
		if err := s.UpsertEmployee(ctx, bot); err != nil {
			t.Fatal(err)
		}
		s.Close()
		s, err = store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.GetEmployee(ctx, bot.ID)
		if err != nil || got == nil {
			t.Fatal("coordinator missing", err)
		}
		if text == old {
			bot.Instructions, bot.UpdatedAt = current, got.UpdatedAt
		}
		if !reflect.DeepEqual(bot, got) {
			t.Fatalf("upgrade changed non-factory data: %+v", got)
		}
	}
	s.Close()
}
