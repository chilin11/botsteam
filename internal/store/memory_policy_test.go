package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestMemoryPolicyInvalidFailsClosedAndSurvivesRestart(t *testing.T) {
	s, path := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "policy-task", "proj_botsteam", "bot_frontend")
	p := relinkTestProject("foreign", t.TempDir())
	if err := s.UpsertProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	foreign := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: task.AssignedEmployeeID, ProjectID: p.ID, Verification: core.VerificationValidated})
	global := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeGlobal, Verification: core.VerificationValidated})
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, MemoryOff, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	policy, err := db.ProjectMemoryPolicy(ctx, task.ProjectID)
	if err != nil || policy.Defaulted || policy.CrossProject != MemoryOff || policy.Revision != 1 {
		t.Fatal(policy, err)
	}
	if _, err = db.db.Exec(`PRAGMA ignore_check_constraints=ON; UPDATE project_memory_policy SET cross_project='invalid'; PRAGMA ignore_check_constraints=OFF;`); err != nil {
		t.Fatal(err)
	}
	if policy, err = db.ProjectMemoryPolicy(ctx, task.ProjectID); err == nil || policy.CrossProject != MemoryOff {
		t.Fatal("invalid policy opened", policy, err)
	}
	found, err := db.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "needle", 20)
	if err != nil || hasMemory(found, foreign.ID) || !hasMemory(found, global.ID) {
		t.Fatal("bad candidate scope", err)
	}
}
func TestMemoryCrossEvidence(t *testing.T) {
	check := func(query, title, content string) bool {
		m := core.MemoryEntry{Title: title, Content: content}
		m.Retrieval, _ = ExplainMemoryMatch(m, query)
		match := CrossMemoryEvidence(query)
		return match != nil && match(m)
	}
	for _, q := range []string{"很好，都可以做，尽量不要引入新的 bug", "不能修改其他项目，不要引入问题", "这个项目需要优化一下", "继续，注意不要引入新问题"} {
		if check(q, q, q) {
			t.Fatal("generic match", q)
		}
	}
	for _, q := range []string{"Electron clipboard permission prompt", "SQLite WAL busy_timeout 写锁", "Chromium clipboard-sanitized-write", "数据库连接池"} {
		if !check(q, q, q) {
			t.Fatal("lost strong match", q)
		}
	}
	if check("Electron clipboard permission prompt", "Electron", "clipboard permission prompt") {
		t.Fatal("only one title term")
	}
	words := "aa bb cc dd ee ff gg hh ii jj kk ll mm nn oo pp"
	if !check(words, "oo pp", words) {
		t.Fatal("truncated evidence")
	}
}
func TestCoreCapacityLegacyAndSwap(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	const project = "proj_botsteam"
	fact := func(i int) core.MemoryEntry {
		return core.MemoryEntry{Scope: core.ScopeProject, ProjectID: project, Kind: CoreMemoryKind, Title: "core", Content: fmt.Sprint("fact-", i), Verification: core.VerificationValidated}
	}
	var first *core.MemoryEntry
	for i := range MaxCoreMemories {
		m := putMemory(t, s, fact(i))
		if i == 0 {
			first = m
		}
	}
	ninth := fact(9)
	if err := s.SaveMemory(ctx, &ninth); !errors.Is(err, ErrCoreLimit) {
		t.Fatal(err)
	}
	ninth.ReplacesID, ninth.ExpectedRevision = first.ID, 1
	if err := s.SaveMemory(ctx, &ninth); err != nil {
		t.Fatal(err)
	}
	extra := fact(10)
	extra.Verification = core.VerificationRecorded
	extra.Content += strings.Repeat("字", 100)
	if err := s.SaveMemory(ctx, &extra); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReviewMemory(ctx, extra.ID, project, 1, core.VerificationValidated, ""); !errors.Is(err, ErrCoreLimit) {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET verification='validated' WHERE id=?`, extra.ID); err != nil {
		t.Fatal(err)
	}
	status, err := s.ProjectCoreStatus(ctx, project, "")
	if err != nil || status.ActiveCount != 9 || status.Items[0].Delivery != "unknown" || status.Items[8].ID != extra.ID || status.Items[8].Reason != "slot_limit" {
		t.Fatal(status, err)
	}
	fix := fact(11)
	fix.ReplacesID, fix.ExpectedRevision = extra.ID, extra.Revision
	if err := s.SaveMemory(ctx, &fix); err != nil {
		t.Fatal(err)
	}
	if status, err = s.ProjectCoreStatus(ctx, project, ""); err != nil || status.ActiveCount != 9 {
		t.Fatal(status, err)
	}
	tenth := fact(12)
	var conflict *MemoryConflict
	if err := s.SaveMemory(ctx, &tenth); !errors.As(err, &conflict) || conflict.Reason != "core_limit" {
		t.Fatal(err)
	}
}

func TestLegacySnapshotAfterDefaultProjectDeletion(t *testing.T) {
	s, path := memoryStore(t)
	ctx := t.Context()
	p := relinkTestProject("survivor", t.TempDir())
	if err := s.UpsertProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	m := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: p.ID, Content: "legacy fact"})
	if err := s.DeleteHistory(ctx, "proj_botsteam", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM memory_revisions WHERE memory_id=?`, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got, err := db.GetMemoryRevision(ctx, m.ID, m.Revision); err != nil || got.Content != m.Content {
		t.Fatal(got, err)
	}
	if got, err := db.GetProject(ctx, "proj_botsteam"); err != nil || got != nil {
		t.Fatal(got, err)
	}
}
