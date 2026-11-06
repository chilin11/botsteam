package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"botsteam/internal/store"
)

// Earlier releases seeded long, inconsistent preset names. Untouched rows move to
// the short Senior/Junior names on the next start; user edits are preserved.
func TestSeedRenamesOnlyUntouchedLegacyPresetBots(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "seed.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()

	raw, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`UPDATE employees SET name='前端工程师', instructions='你是敏捷前端工程师。基于后端提供的 API 规范与数据格式，实现优雅易用的用户交互与页面展示。' WHERE id='bot_frontend'`,
		`UPDATE employees SET name='Leader (团队主管)' WHERE id='bot_leader'`,
		`UPDATE employees SET name='我的后端', instructions='自定义指令' WHERE id='bot_backend_senior'`,
		`UPDATE employees SET name='初级后端工程师', instructions='自定义初级指令' WHERE id='bot_backend_junior'`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()

	s, err = store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	want := map[string][2]string{
		"bot_frontend":        {"高级前端", "你是高级前端工程师。"},
		"bot_leader":          {"Leader", ""},
		"bot_backend_senior":  {"我的后端", "自定义指令"},
		"bot_backend_junior":  {"初级后端", "自定义初级指令"},
		"bot_frontend_junior": {"初级前端", "你是初级前端工程师。负责常规前端工作"},
		"bot_reviewer":        {"代码审查", "你是代码审查员。"},
	}
	list, err := s.ListEmployees(ctx)
	if err != nil || len(list) < 7 {
		t.Fatalf("ListEmployees: %v (%d)", err, len(list))
	}
	order := []string{"bot_leader", "bot_architect", "bot_backend_senior", "bot_backend_junior", "bot_frontend", "bot_frontend_junior", "bot_reviewer"}
	for i, id := range order {
		if list[i].ID != id {
			t.Fatalf("team order[%d] = %s, want %s", i, list[i].ID, id)
		}
	}
	for id, w := range want {
		emp, err := s.GetEmployee(ctx, id)
		if err != nil || emp == nil {
			t.Fatalf("%s: %v", id, err)
		}
		if emp.Name != w[0] {
			t.Errorf("%s name = %q, want %q", id, emp.Name, w[0])
		}
		if w[1] != "" && (len(emp.Instructions) < len(w[1]) || emp.Instructions[:len(w[1])] != w[1]) {
			t.Errorf("%s instructions = %q, want prefix %q", id, emp.Instructions, w[1])
		}
	}
}
