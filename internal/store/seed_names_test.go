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
	for id, old := range map[string]string{
		"bot_leader":   "协调团队交付：理解需求，按成员职责拆分任务并安排交接，核对跨模块接口契约，完成最终验收。",
		"bot_designer": "负责需求规划与界面设计：澄清范围和验收标准，设计用户流程、页面布局、视觉样式与交互状态。\n\n需求模糊时先查看现状，写出简短方案（范围、流程、验收标准）；界面工作直接修改分配给你的标记与样式文件。不负责业务逻辑、数据和接口。",
		"bot_tester":   "负责验证：复现问题、运行现有测试与构建，或检查跨模块和浏览器流程；只报告结果，不修改项目代码。\n\n报告失败时写明复现步骤、实际错误，以及有证据支持的出错位置。临时脚本和数据放在系统临时目录并清理，不安装新的测试框架。",
	} {
		t.Run(id, func(t *testing.T) { checkPresetUpgrade(t, id, old) })
	}
}

func TestDesignAndArchitecturePresetUpgradePreservesOverrides(t *testing.T) {
	checkPresetUpgrade(t, "bot_architect", "负责技术方案：技术选型、模块边界、跨模块接口契约、数据模型与迁移设计。\n\n先给出简短可执行的方案或契约（涉及的文件、接口、数据结构），让前端、后端据此并行实现；只有被明确分派时才写实现代码。")
	checkPresetUpgrade(t, "bot_designer", "流程、信息层级或交互状态未定时给出设计与验收标准；可直接交付视觉改动，状态逻辑和数据对接归前端。\n\n只要方案时，给出影响实现的具体决定。需要视觉成品时，直接修改分配的标记与样式，用实际界面核对效果；不替开发实现业务逻辑和接口。")
}

func checkPresetUpgrade(t *testing.T, id, old string) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "copy.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	bot, err := s.GetEmployee(ctx, id)
	if err != nil || bot == nil {
		t.Fatal("preset missing", err)
	}
	current := bot.Instructions
	if current == old {
		t.Fatal("expected a new factory instruction")
	}
	bot.Disabled, bot.DispatchFocus = id == "bot_designer", "My custom routing brief"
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
			t.Fatal("preset missing after restart", err)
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

func TestUpgradePreservesCoordinatorAndExecutorOnlyTeam(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "custom-team.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	removed := []string{"bot_researcher", "bot_architect", "bot_designer", "bot_frontend", "bot_backend_senior", "bot_tester", "bot_reviewer"}
	for _, id := range removed {
		if err := s.DeleteEmployee(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	custom := core.Employee{ID: "my-executor", Name: "Executor", Role: "generalist", ProviderID: "my-provider", ModelID: "my-model", DispatchFocus: "Own research, implementation and tests end to end.", ToolCapabilities: []string{"files", "shell"}}
	if err := s.UpsertEmployee(ctx, &custom); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// Simulate an older roster that never had the new preset (no deletion marker).
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`DELETE FROM retired_seed_employees WHERE id = 'bot_researcher'`)
	raw.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, id := range removed {
		if got, err := s.GetEmployee(ctx, id); got != nil || err != nil {
			t.Fatalf("deleted role %s returned: %+v %v", id, got, err)
		}
	}
	if got, err := s.GetEmployee(ctx, custom.ID); got == nil || err != nil || got.Name != custom.Name || got.Role != custom.Role || got.ProviderID != custom.ProviderID || got.ModelID != custom.ModelID || got.DispatchFocus != custom.DispatchFocus || !reflect.DeepEqual(got.ToolCapabilities, custom.ToolCapabilities) || !got.IsEnabled() {
		t.Fatalf("custom role changed: %+v %v", got, err)
	}
}
