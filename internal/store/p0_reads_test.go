package store

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"botsteam/internal/core"
)

// With no idle connection, each independent SQL call against the file DB
// closes one connection. These projections never use a transaction.
func countReadCalls(t *testing.T, s *Store, want int, read func()) {
	t.Helper()
	s.db.SetMaxIdleConns(0)
	defer s.db.SetMaxIdleConns(1)
	before := s.db.Stats().MaxIdleClosed
	read()
	if got := s.db.Stats().MaxIdleClosed - before; got != int64(want) {
		t.Fatalf("read calls=%d want=%d", got, want)
	}
}
func TestAuditPinsBoundedReads(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "scope", "proj_botsteam", "bot_frontend")
	project, bot := task.ProjectID, task.AssignedEmployeeID
	ids := make([]string, 128)
	for i := range ids {
		ids[i] = putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: project, Verification: core.VerificationValidated}).ID
	}
	for _, n := range []int{0, 1, 24, 25, 127, 128} {
		countReadCalls(t, s, min(n, 1), func() {
			got, err := s.AuditTaskMemoryPins(ctx, project, bot, task.ID, ids[:n])
			if err != nil || len(got) != n {
				t.Fatalf("pins %d: %d %v", n, len(got), err)
			}
			for _, id := range ids[:n] {
				if got[id] != (MemoryPinState{id, 1, core.VerificationValidated}) {
					t.Fatal(got[id])
				}
			}
		})
	}
	if _, err := s.AuditTaskMemoryPins(ctx, project, bot, task.ID, append(ids, "x")); err == nil {
		t.Fatal("accepted 129")
	}
	foreign := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: "bot_leader", Verification: core.VerificationValidated})
	if _, err := s.ReviewMemory(ctx, ids[0], project, 1, core.VerificationStale, ""); err != nil {
		t.Fatal(err)
	}
	got, err := s.AuditTaskMemoryPins(ctx, project, bot, task.ID, []string{ids[0], ids[0], foreign.ID, "missing"})
	if err != nil || len(got) != 1 || got[ids[0]].Revision != 2 || got[ids[0]].Verification != core.VerificationStale {
		t.Fatalf("%v %v", got, err)
	}
	countReadCalls(t, s, 2, func() {
		if _, err := s.SearchTaskMemories(ctx, project, bot, task.ID, "needle", 5); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := s.db.Exec(`UPDATE tasks SET assigned_employee_id='bot_leader',read_only=1 WHERE id=?`, task.ID); err != nil {
		t.Fatal(err)
	}
	for _, owner := range [][3]string{{project, bot, task.ID}, {project, "bot_leader", "deleted"}, {"other", "bot_leader", task.ID}} {
		if got, err := s.AuditTaskMemoryPins(ctx, owner[0], owner[1], owner[2], ids); err != nil || len(got) != 0 {
			t.Fatalf("spoof: %d %v", len(got), err)
		}
	}
	identity, err := s.GetTaskIdentity(ctx, task.ID)
	if err != nil || !identity.ReadOnly || identity.AssignedEmployeeID != "bot_leader" {
		t.Fatalf("stale identity: %+v %v", identity, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.AuditTaskMemoryPins(canceled, project, bot, task.ID, ids); err == nil {
		t.Fatal("query error ignored")
	}
}

func TestProjectBindingsSingleRead(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	if _, err := s.db.Exec(`DELETE FROM project_permissions;DELETE FROM projects`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= 500; i++ {
		if i > 0 {
			id := fmt.Sprintf("project-%d", i)
			if err := s.UpsertProject(ctx, &core.Project{ID: id, Name: id, RootPath: "/missing/" + id, Mode: core.ModeDirect}); err != nil {
				t.Fatal(err)
			}
			if i%2 == 0 {
				if _, err := s.db.Exec(`INSERT INTO project_permissions(project_id,root,capabilities,explicit,binding_revision) VALUES(?, '', '[]', 0, ?)`, id, i); err != nil {
					t.Fatal(err)
				}
			}
		}
		if i != 0 && i != 1 && i != 100 && i != 500 {
			continue
		}
		want, err := s.ListProjects(ctx)
		if err != nil {
			t.Fatal(err)
		}
		countReadCalls(t, s, 1, func() {
			got, revs, err := s.ListProjectsWithBindings(ctx)
			if err != nil || len(got) != i || len(revs) != i || !reflect.DeepEqual(want, got) {
				t.Fatalf("list %d %v", i, err)
			}
			for j := 1; j <= i; j++ {
				if revs[fmt.Sprintf("project-%d", j)] != int64(j*(1-j%2)) {
					t.Fatalf("revision %d", j)
				}
			}
		})
	}
}

func TestLegacySnapshotOnlyMissingCurrent(t *testing.T) {
	s, path := memoryStore(t)
	if err := s.snapshotLegacyMemories(); err != nil {
		t.Fatal(err)
	}
	put := func() *core.MemoryEntry {
		return putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: "proj_botsteam", Verification: core.VerificationValidated})
	}
	a, b := put(), put()
	if _, err := s.ReviewMemory(context.Background(), b.ID, b.ProjectID, 1, core.VerificationStale, ""); err != nil {
		t.Fatal(err)
	}
	snapshot := func(db *Store, id string, rev int) string {
		var raw string
		if err := db.db.QueryRow(`SELECT snapshot_json FROM memory_revisions WHERE memory_id=? AND revision=?`, id, rev).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	old, current := snapshot(s, b.ID, 1), snapshot(s, b.ID, 2)
	if _, err := s.db.Exec(`DELETE FROM memory_revisions WHERE memory_id=? AND revision=2`, b.ID); err != nil {
		t.Fatal(err)
	}
	// An already snapshotted row must not even be deserialized.
	if _, err := s.db.Exec(`UPDATE memories SET aliases_json='invalid' WHERE id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.snapshotLegacyMemories(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET aliases_json='[]' WHERE id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	countReadCalls(t, s, 1, func() {
		if err := s.snapshotLegacyMemories(); err != nil {
			t.Fatal(err)
		}
	})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if snapshot(again, b.ID, 1) != old || snapshot(again, b.ID, 2) != current {
		t.Fatal("snapshot bytes changed")
	}
}

func TestSkillCatalogProjectionBytes(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	const project, bot = "proj_botsteam", "bot_frontend"
	for i := range 23 {
		k := core.Skill{Name: fmt.Sprintf("demo-%02d", i), Description: "a <中>", Body: strings.Repeat("x", 8192), Active: i != 22}
		if err := s.SaveSkill(ctx, &k); err != nil {
			t.Fatal(err)
		}
	}
	k := core.Skill{ProjectID: project, EmployeeID: bot, Name: "demo-00", Description: "override", Body: "body", Active: true}
	if err := s.SaveSkill(ctx, &k); err != nil {
		t.Fatal(err)
	}
	rows, err := s.visibleSkills(ctx, project, bot, true)
	if err != nil || len(rows) != 22 || rows[0].Body != "body" {
		t.Fatalf("full rows %d %v", len(rows), err)
	}
	items := []SkillMetadata{}
	for _, row := range rows {
		items = append(items, metadata(row))
	}
	raw, _ := json.Marshal(items[:20])
	for _, budget := range []int{4096, len(raw), len(raw) - 1} {
		want, cut := boundedMetadata(items, 20, budget)
		got, truncated, err := s.SkillCatalog(ctx, project, bot, 20, budget)
		a, _ := json.Marshal(want)
		b, _ := json.Marshal(got)
		if err != nil || string(a) != string(b) || truncated != cut {
			t.Fatalf("catalog %d %v", budget, err)
		}
	}
}
func TestCompiledMemoryQueryStable(t *testing.T) {
	m := core.MemoryEntry{Title: "Electron clipboard permission", Aliases: []string{"浏览器 登录", "C++ C#"}, Content: "不要保存 clipboard"}
	for _, query := range []string{"Electron clipboard permission", "C++ C#", "浏览器 登录 保存", "不要保存", strings.Repeat("browser login ", 40) + "Electron clipboard permission"} {
		q := compileMemoryQuery(query)
		want, score := ExplainMemoryMatch(m, query)
		for range 3 {
			got, n := q.match(m)
			if !reflect.DeepEqual(got, want) || n != score {
				t.Fatalf("%q: %v %d", query, got, n)
			}
		}
	}
}
func BenchmarkMemoryQueryReuse(b *testing.B) {
	const query = "Electron clipboard permission 浏览器 登录 保存"
	m := core.MemoryEntry{Title: query, Content: "clipboard"}
	q := compileMemoryQuery(query)
	b.Run("per-row", func(b *testing.B) {
		for b.Loop() {
			ExplainMemoryMatch(m, query)
		}
	})
	b.Run("compiled", func(b *testing.B) {
		for b.Loop() {
			q.match(m)
		}
	})
}
