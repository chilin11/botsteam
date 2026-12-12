package engine

import (
	"context"
	"testing"

	"botsteam/internal/core"
)

// project_core is always provided to a new context, re-sent only when it
// changes or after a recheck, and never repeated among ordinary references.
func TestProjectCoreFactsBlock(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := context.Background()
	p := &core.Project{ID: task.ProjectID, RootPath: t.TempDir()}
	task.Title = "构建 发布 流程"
	j := &job{taskID: task.ID, runID: "core-run"}
	e.jobs[task.ID] = j
	defer delete(e.jobs, task.ID)
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	coreFact := &core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Kind: "core", Title: "构建与发布流程", Content: "用 make release 构建发布；源码在仓库根目录。", Verification: core.VerificationValidated, SourceEnvironment: memoryEnvironment(p)}
	botCore := &core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Kind: "core", Title: "Bot 自称核心", Content: "unconfirmed", Source: "bot", SourceTaskID: task.ID, Verification: core.VerificationRecorded}
	for _, m := range []*core.MemoryEntry{coreFact, botCore} {
		if err := s.SaveMemory(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	first, err := e.prepareMemoryBoundary(ctx, j, task, p, true)
	if err != nil || len(first.Core) != 1 || first.Core[0].ID != coreFact.ID {
		t.Fatalf("core block: %+v %v", first, err)
	}
	for _, row := range first.References {
		if row.ID == coreFact.ID {
			t.Fatal("core fact repeated as an ordinary reference")
		}
	}
	e.acceptMemoryBoundary(j, first)
	if next, _ := e.prepareMemoryBoundary(ctx, j, task, p, true); len(next.Core) != 0 {
		t.Fatalf("unchanged core re-sent on a new turn: %+v", next.Core)
	}
	e.markMemoryRefresh(task.ID, j.runID)
	if after, _ := e.prepareMemoryBoundary(ctx, j, task, p, false); len(after.Core) != 1 {
		t.Fatal("core facts not re-sent after compaction")
	}
	e.acceptMemoryBoundary(j, first)
	added := &core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Kind: "core", Title: "代码风格", Content: "遵守 docs/CODE_STYLE.md。", Verification: core.VerificationValidated}
	if err := s.SaveMemory(ctx, added); err != nil {
		t.Fatal(err)
	}
	if changed, _ := e.prepareMemoryBoundary(ctx, j, task, p, false); len(changed.Core) != 2 {
		t.Fatalf("changed core block not re-sent: %+v", changed.Core)
	}
}

// A strong hit from the Bot's other project is offered as a summary card with
// its origin and applicability, never as full text.
func TestStartupOffersCrossProjectCards(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := context.Background()
	p := &core.Project{ID: task.ProjectID, RootPath: t.TempDir()}
	if _, err := s.SetProjectMemoryPolicy(ctx, p.ID, "summary", 0); err != nil {
		t.Fatal(err)
	}
	task.Title = "Electron clipboard permission prompt"
	other := &core.Project{ID: "proj_other_cards", Name: "Other app", RootPath: t.TempDir(), Mode: core.ModeDirect, DefaultEmployeeID: task.AssignedEmployeeID, LeaderEmployeeID: "bot_leader"}
	if err := s.UpsertProject(ctx, other); err != nil {
		t.Fatal(err)
	}
	j := &job{taskID: task.ID, runID: "cards-run"}
	e.jobs[task.ID] = j
	defer delete(e.jobs, task.ID)
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	cross := &core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: other.ID, EmployeeID: task.AssignedEmployeeID, Title: "Electron clipboard permission prompt fix", Content: "Grant clipboard-sanitized-write in the session permission handler; the prompt then disappears.", Verification: core.VerificationValidated, SourceEnvironment: memoryEnvironment(other)}
	weak := &core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: other.ID, EmployeeID: task.AssignedEmployeeID, Title: "Electron menus", Content: "clipboard menu labels", Verification: core.VerificationValidated, SourceEnvironment: memoryEnvironment(other)}
	for _, m := range []*core.MemoryEntry{cross, weak} {
		if err := s.SaveMemory(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	packet, err := e.prepareMemoryBoundary(ctx, j, task, p, true)
	if err != nil || len(packet.References) != 1 {
		t.Fatalf("cross-project offer: %+v %v", packet, err)
	}
	card := packet.References[0]
	if card.ID != cross.ID || card.Representation != memoryCardRepresentation || card.LearnedIn != "Other app" || card.Applicability == "same execution identity; not fact verification" || len(packet.inputReferences()) != 0 {
		t.Fatalf("card = %+v", card)
	}
}
