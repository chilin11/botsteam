package store_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestBuiltinComputerUseSkillIsDiscoverableReadableAndReserved(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	for _, query := range []string{"computer use", "desktop screenshot click", "桌面"} {
		found, err := s.SearchSkills(ctx, "proj_botsteam", "bot_frontend", query)
		present := false
		for _, skill := range found {
			if skill.Name == "computer-use" && skill.Builtin {
				present = true
			}
		}
		if err != nil || !present {
			t.Fatalf("query %q: every bot must discover the built-in skill, got %+v %v", query, found, err)
		}
	}
	if found, _ := s.SearchSkills(ctx, "proj_botsteam", "bot_frontend", "database migration"); len(found) != 0 {
		t.Fatalf("unrelated query must not return the built-in skill: %+v", found)
	}
	for _, key := range []string{"computer-use", "builtin_computer_use"} {
		k, err := s.GetSkill(ctx, "proj_botsteam", "bot_reviewer", key)
		if err != nil || k == nil || !k.Builtin || !strings.Contains(k.Body, "computer_screenshot") {
			t.Fatalf("skill_read %q = %+v %v", key, k, err)
		}
	}
	err = s.SaveSkill(ctx, &core.Skill{ProjectID: "proj_botsteam", EmployeeID: "bot_frontend", Name: "computer-use", Description: "shadow", Body: "x", Active: true})
	if err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("built-in name must be reserved, got %v", err)
	}
	listed, err := s.ListProjectSkills(ctx, "proj_botsteam")
	if err != nil || len(listed) != len(store.BuiltinSkills()) || !listed[0].Builtin || listed[0].Body == "" {
		t.Fatalf("UI listing must include the built-in skill with its static body: %+v %v", listed, err)
	}
}

func TestLegacyOperatorRoleRemovedOnlyWhenUnreferenced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	ctx := context.Background()
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if emp, _ := s.GetEmployee(ctx, "bot_operator"); emp != nil {
		t.Fatal("new installs must not seed the operator role")
	}
	operator := &core.Employee{ID: "bot_operator", Name: "桌面自动化操作员", Role: "operator", TaskLevel: "senior", ThinkingLevel: "medium", Avatar: "🖥️", AutoCompact: true, Instructions: "你是桌面自动化与系统操作专家。负责使用系统级观察（截图/AX/窗口）、模拟输入、桌面 GUI 联动与系统工具完成端到端自动化测试与桌面应用操作。"}
	if err = s.UpsertEmployee(ctx, operator); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = store.Open(path); err != nil {
		t.Fatal(err)
	}
	if emp, _ := s.GetEmployee(ctx, "bot_operator"); emp != nil {
		t.Fatal("unreferenced legacy operator should be removed on upgrade")
	}
	operator.DispatchFocus = "Legacy desktop tasks only."
	if err = s.UpsertEmployee(ctx, operator); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = store.Open(path); err != nil {
		t.Fatal(err)
	}
	if emp, err := s.GetEmployee(ctx, operator.ID); err != nil || emp == nil || emp.DispatchFocus != operator.DispatchFocus {
		t.Fatalf("operator with only a custom dispatch focus was not preserved: %+v, %v", emp, err)
	}
	operator.DispatchFocus = "" // a private skill alone must still protect it
	if err = s.UpsertEmployee(ctx, operator); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveSkill(ctx, &core.Skill{ProjectID: "proj_botsteam", EmployeeID: "bot_operator", Name: "gui-notes", Description: "kept", Body: "notes", Active: true}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = store.Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if emp, _ := s.GetEmployee(ctx, "bot_operator"); emp == nil {
		t.Fatal("an operator with user data must be preserved")
	}
}

func TestDeletedPresetRoleIsNotReseeded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.db")
	ctx := context.Background()
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteEmployee(ctx, "bot_frontend_junior"); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteEmployee(ctx, "bot_leader"); err == nil {
		t.Fatal("leader must stay protected")
	}
	s.Close()
	if s, err = store.Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if emp, _ := s.GetEmployee(ctx, "bot_frontend_junior"); emp != nil {
		t.Fatal("a deleted preset role came back after restart")
	}
	if emp, _ := s.GetEmployee(ctx, "bot_frontend"); emp == nil {
		t.Fatal("other presets must still be seeded")
	}
}

func TestBuiltinBrowserUseSkillIsOnDemandAndReserved(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "browser.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	for _, employee := range []string{"bot_frontend", "bot_reviewer"} {
		for _, query := range []string{"browser", "浏览器", "AX snapshot"} {
			found, err := s.SearchSkills(ctx, "proj_botsteam", employee, query)
			present := false
			for _, skill := range found {
				if skill.ID == "builtin_browser_use" && skill.Builtin {
					present = true
				}
			}
			if err != nil || !present {
				t.Fatalf("browser skill missing for %s / %s: %+v %v", employee, query, found, err)
			}
		}
		for _, key := range []string{"browser-use", "builtin_browser_use"} {
			skill, err := s.GetSkill(ctx, "proj_botsteam", employee, key)
			if err != nil || skill == nil || !skill.Builtin || !strings.Contains(skill.Body, "snapshot_id") || !strings.Contains(skill.Body, "browser_observe") {
				t.Fatalf("invalid browser skill: %+v %v", skill, err)
			}
		}
	}
	if err := s.SaveSkill(ctx, &core.Skill{ProjectID: "proj_botsteam", EmployeeID: "bot_frontend", Name: "browser-use", Description: "shadow", Body: "x", Active: true}); err == nil {
		t.Fatal("browser built-in can be shadowed")
	}
}
