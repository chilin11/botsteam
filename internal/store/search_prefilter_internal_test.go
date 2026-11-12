package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
)

// The SQL prefilter must never change what memory_search returns or its order.
func TestMemoryPrefilterMatchesFullScan(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.CreateTask(ctx, &core.Task{ID: "cur", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Title: "x", Mode: core.ModeDirect}); err != nil {
		t.Fatal(err)
	}
	texts := []string{"数据库连接池最大20", "Use API_KEY from env", "部署在 server/db.go", "Gin router engineering notes", "ÉCOLE accent Straße", "连接超时 timeout=30s", "React 前端 组件库", "pgx Pool settings", "snake_case_name helper", "规则：所有接口返回 JSON"}
	for i := 0; i < 120; i++ {
		text := texts[i%len(texts)]
		scope, kind, employee := core.ScopeEmployee, "lesson", "bot_frontend"
		if i%7 == 0 {
			scope, kind, employee = core.ScopeProject, "rule", ""
		}
		m := &core.MemoryEntry{ProjectID: "proj_botsteam", EmployeeID: employee, SourceTaskID: "cur", Scope: scope, Kind: kind, Source: "bot", Verification: core.VerificationRecorded, Title: fmt.Sprintf("T%d %s", i, texts[(i+3)%len(texts)]), Content: fmt.Sprintf("%s #%d", text, i)}
		m.Aliases = []string{"粘贴按钮异常", "Clipboard"}
		if err = s.SaveMemory(ctx, m); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Microsecond)
	}
	// A row written by an older binary has no search_text yet; it must still be found.
	if _, err = s.db.Exec(`UPDATE memories SET search_text='' WHERE id=(SELECT id FROM memories WHERE content LIKE '%pgx%' LIMIT 1)`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"连接池", "连接", "api_key", "API", "gin", "server/db.go", "école", "straße", "timeout 部署", "snake_case_name", "x", "规则 前端 react pool", "！！", "粘贴按钮异常", "clipboard", "the please", "C++"} {
		searchPrefilter = false
		want, err1 := s.SearchTaskMemories(ctx, "proj_botsteam", "bot_frontend", "cur", q, 100)
		searchPrefilter = true
		got, err2 := s.SearchTaskMemories(ctx, "proj_botsteam", "bot_frontend", "cur", q, 100)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if len(want) != len(got) {
			t.Fatalf("query %q: full scan %d results, prefilter %d", q, len(want), len(got))
		}
		for i := range want {
			if want[i].ID != got[i].ID {
				t.Fatalf("query %q: result %d differs: %s vs %s", q, i, want[i].ID, got[i].ID)
			}
		}
	}
}

// Content edited by an older binary (search_text not rewritten) is repaired on open.
func TestSearchTextRepairedOnOpen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "r.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.CreateTask(ctx, &core.Task{ID: "cur", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Title: "x", Mode: core.ModeDirect})
	m := &core.MemoryEntry{ProjectID: "proj_botsteam", EmployeeID: "bot_frontend", SourceTaskID: "cur", Scope: core.ScopeEmployee, Kind: "lesson", Source: "bot", Verification: core.VerificationRecorded, Title: "old", Content: "old text"}
	if err = s.SaveMemory(ctx, m); err != nil {
		t.Fatal(err)
	}
	s.db.Exec(`UPDATE memories SET content='Fresh 迁移 content' WHERE id=?`, m.ID) // simulated older writer
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.SearchTaskMemories(ctx, "proj_botsteam", "bot_frontend", "cur", "迁移", 10)
	found := false
	for _, entry := range got {
		found = found || entry.ID == m.ID
	}
	if err != nil || !found {
		t.Fatalf("stale search text was not repaired: %v %v", got, err)
	}
}
