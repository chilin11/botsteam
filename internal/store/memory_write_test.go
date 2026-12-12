package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"botsteam/internal/core"
)

func TestMetadataCASProvenanceAndCapacity(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "origin", "proj_botsteam", "bot_frontend")
	m := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, SourceTaskID: task.ID, Source: "bot", Title: "old", Content: "case Sensitive", Aliases: []string{"old-alias"}, Evidence: "old evidence"})
	if _, err := s.MarkMemoryHelpful(ctx, m.ID, m.ProjectID); err != nil {
		t.Fatal(err)
	}
	kind := "core"
	patch := MemoryMetadata{ProjectID: m.ProjectID, ExpectedRevision: 1, Kind: &kind}
	if _, err := s.UpdateMemoryMetadata(ctx, m.ID, patch); !errors.Is(err, ErrMemoryInput) {
		t.Fatal(err)
	}
	patch.Confirm = true
	patch.Aliases = &[]string{"NewAlias", "newalias"}
	r, err := s.UpdateMemoryMetadata(ctx, m.ID, patch)
	if err != nil || r.Revision != 2 || r.Source != "bot" || r.SourceTaskID != task.ID || r.Verification != core.VerificationValidated || r.HelpfulCount != 1 || r.Evidence != m.Evidence || len(r.Aliases) != 1 || r.Content != m.Content {
		t.Fatal(r, err)
	}
	old, err := s.GetMemoryRevision(ctx, m.ID, 1)
	if err != nil || old.Verification != core.VerificationRecorded || old.Aliases[0] != "old-alias" {
		t.Fatal(old, err)
	}
	hits, err := s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "NewAlias", 10)
	if err != nil || !hasMemory(hits, m.ID) {
		t.Fatal("search_text not updated", err)
	}
	for i := range 7 {
		putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Kind: "core", Verification: core.VerificationValidated, Content: fmt.Sprintf("core%d", i)})
	}
	other := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Verification: core.VerificationValidated})
	if _, err := s.UpdateMemoryMetadata(ctx, other.ID, patch); !errors.Is(err, ErrCoreLimit) {
		t.Fatal(err)
	}
	patch.ExpectedRevision = 2
	patch.Aliases = &[]string{}
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, title := range []string{"one", "two"} {
		wg.Go(func() { p := patch; p.Title = &title; _, err := s.UpdateMemoryMetadata(ctx, m.ID, p); results <- err })
	}
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		if err == nil {
			wins++
			continue
		}
		var c *MemoryConflict
		if !errors.As(err, &c) || c.Reason != "revision_mismatch" || c.CurrentRevision != 3 || c.Editor == nil || c.Editor.Type != "user" {
			t.Fatal(err)
		}
	}
	if wins != 1 {
		t.Fatal(wins)
	}
	kind = "lesson"
	patch.ExpectedRevision = 3
	patch.Confirm = false
	patch.Aliases = nil
	r, err = s.UpdateMemoryMetadata(ctx, m.ID, patch)
	if err != nil || r.Revision != 4 || len(r.Aliases) != 0 || r.Verification != core.VerificationValidated || r.HelpfulCount != 1 {
		t.Fatal(r, err)
	}
}

func TestMemoryBotAuthorAndAtomicEvents(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	a := memoryTask(t, s, "a", "proj_botsteam", "bot_frontend")
	b := memoryTask(t, s, "b", a.ProjectID, "bot_backend_senior")
	next := memoryTask(t, s, "next", a.ProjectID, a.AssignedEmployeeID)
	fact := core.MemoryEntry{Scope: core.ScopeProject, ProjectID: a.ProjectID, Source: "bot", SourceTaskID: a.ID, Title: "private-title", Content: "private-body"}
	if err := s.CreateRun(ctx, &core.Run{ID: "other-run", TaskID: next.ID, EmployeeID: next.AssignedEmployeeID, Status: core.RunRunning}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveBotMemoryForRun(ctx, a, "other-run", fact); !errors.Is(err, ErrMemoryDenied) {
		t.Fatal(err)
	}
	saved, err := s.SaveBotMemory(ctx, a, fact)
	if err != nil || saved.Code != "created" || saved.Event == nil || strings.Contains(saved.Event.Payload, "private") {
		t.Fatal(saved, err)
	}
	if _, err := s.ForgetBotMemoryForRun(ctx, a, "other-run", saved.ID, 1); !errors.Is(err, ErrMemoryDenied) {
		t.Fatal(err)
	}
	dup, err := s.SaveBotMemory(ctx, a, fact)
	if err != nil || dup.Changed || dup.Code != "unchanged" || dup.Event != nil {
		t.Fatal(dup, err)
	}
	if _, err := s.ReadTaskMemory(ctx, b.ProjectID, b.AssignedEmployeeID, b.ID, saved.ID, 1); err != nil {
		t.Fatal("shared row not visible", err)
	}
	correction := fact
	correction.ReplacesID = saved.ID
	correction.ExpectedRevision = 1
	correction.Content = "correction"
	deny := func(task *core.Task) {
		t.Helper()
		attempt := correction
		attempt.SourceTaskID = task.ID
		if _, err := s.SaveBotMemory(ctx, task, attempt); !errors.Is(err, ErrMemoryDenied) {
			t.Fatal("incorrect author accepted", err)
		}
		if _, err := s.ForgetBotMemoryWithEvent(ctx, task, saved.ID, 1); !errors.Is(err, ErrMemoryDenied) {
			t.Fatal("incorrect author forget", err)
		}
	}
	deny(b)
	if _, err := s.db.Exec(`CREATE TRIGGER reject_audit BEFORE INSERT ON events WHEN NEW.type IN ('memory_recorded','memory_forgotten') BEGIN SELECT RAISE(ABORT,'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveBotMemory(ctx, a, correction); err == nil {
		t.Fatal("failed audit committed replacement")
	}
	if _, err := s.ForgetBotMemoryWithEvent(ctx, a, saved.ID, 1); err == nil {
		t.Fatal("failed audit committed forget")
	}
	if current, err := s.GetMemory(ctx, saved.ID); err != nil || current.Revision != 1 {
		t.Fatal(current, err)
	}
	if _, err := s.GetMemoryRevision(ctx, saved.ID, 2); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatal("orphaned snapshot", err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM memories WHERE content='correction'`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if _, err := s.db.Exec(`DROP TRIGGER reject_audit`); err != nil {
		t.Fatal(err)
	}
	events, err := s.ListEvents(ctx, a.ID, 0, 100)
	if err != nil || len(events) != 1 || events[0].ID != saved.Event.ID {
		t.Fatal(events, err)
	}
	if _, err := s.db.Exec(`DELETE FROM events WHERE task_id='a';DELETE FROM tasks WHERE id='a'`); err != nil {
		t.Fatal(err)
	}
	deny(next)
}

func TestMemoryResolutionAndFeedbackScope(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "reader", "proj_botsteam", "bot_frontend")
	p := relinkTestProject("foreign", t.TempDir())
	if err := s.UpsertProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	shared := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Source: "bot", SourceTaskID: task.ID, Title: "historical title", Content: "SECRET_BODY", Evidence: "SECRET_EVIDENCE"})
	cross := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: task.AssignedEmployeeID, ProjectID: p.ID, Title: "SECRET_CROSS", Verification: core.VerificationValidated})
	hidden := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: "bot_leader", Title: "SECRET_OWNER", Verification: core.VerificationValidated})
	title := "current title"
	if _, err := s.UpdateMemoryMetadata(ctx, shared.ID, MemoryMetadata{ProjectID: task.ProjectID, ExpectedRevision: 1, Title: &title}); err != nil {
		t.Fatal(err)
	}
	refs := []MemoryRef{{shared.ID, 1}, {hidden.ID, 1}, {cross.ID, 1}, {shared.ID, 2}, {shared.ID, 1}, {shared.ID, 3}, {"missing", 1}}
	resolve := func() []ResolvedMemory {
		t.Helper()
		out, err := s.ResolveMemories(ctx, task.ProjectID, task.ID, refs)
		if err != nil || len(out) != len(refs) {
			t.Fatal(out, err)
		}
		return out
	}
	out := resolve()
	for i, state := range []string{"changed", "unavailable", "restricted", "current", "changed", "unavailable", "unavailable"} {
		if out[i].State != state || out[i].MemoryRef != refs[i] {
			t.Fatal(i, out[i])
		}
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "SECRET") || out[0].Title != "historical title" || out[3].Title != title || out[0].AuthorEmployeeID != task.AssignedEmployeeID || out[2].CurrentRevision != 0 {
		t.Fatal(string(raw))
	}
	if _, err := s.ResolveMemories(ctx, p.ID, task.ID, refs); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatal(err)
	}
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, "summary", 0); err != nil {
		t.Fatal(err)
	}
	if resolve()[2].State != "current" {
		t.Fatal("summary")
	}
	if _, err := s.RecordEvent(ctx, task.ID, "run", "memory_boundary", fmt.Sprintf(`{"references":[{"id":%q,"revision":1,"representation":"ref_only"}]}`, cross.ID)); err != nil {
		t.Fatal(err)
	}
	if resolve()[2].State != "restricted" {
		t.Fatal("restricted history disclosed")
	}
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, "off", 1); err != nil {
		t.Fatal(err)
	}
	if resolve()[2].State != "unavailable" {
		t.Fatal("revocation")
	}
	f := MemoryFeedback{ProjectID: task.ProjectID, TaskID: task.ID, Revision: 1, Type: "helpful", RequestID: "req-1"}
	for _, id := range []string{hidden.ID, cross.ID} {
		if _, err := s.FeedbackMemory(ctx, id, f); !errors.Is(err, ErrMemoryNotFound) {
			t.Fatal(err)
		}
	}
	if _, err := s.FeedbackMemory(ctx, shared.ID, f); !errors.Is(err, ErrMemoryConflict) {
		t.Fatal(err)
	}
	f.Revision = 2
	for i, id := range []string{"req-1", "req-1", "new-click"} {
		f.RequestID = id
		result, err := s.FeedbackMemory(ctx, shared.ID, f)
		if err != nil || result.Applied != (i == 0) || result.HelpfulCount != 1 {
			t.Fatal(result, err)
		}
	}
	for typ, action := range map[string]string{"incorrect": "correct", "outdated": "review_archive", "not_applicable": "none"} {
		f.Type = typ
		f.RequestID = typ
		result, err := s.FeedbackMemory(ctx, shared.ID, f)
		if err != nil || !result.Applied || result.HelpfulCount != 1 || result.NextAction != action {
			t.Fatal(result, err)
		}
	}
	if _, err := s.ReviewMemory(ctx, shared.ID, task.ProjectID, 2, core.VerificationStale, ""); err != nil {
		t.Fatal(err)
	}
	if resolve()[0].State != "archived" {
		t.Fatal("missing archive")
	}
	if _, err := s.db.Exec(`DELETE FROM events WHERE task_id='reader';DELETE FROM tasks WHERE id='reader'`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM memory_feedback`).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestMemoryResolveLimitsAndFeedbackRollback(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := t.Context()
	task := memoryTask(t, s, "limits", "proj_botsteam", "bot_frontend")
	m := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Verification: core.VerificationValidated})
	refs := make([]MemoryRef, 64)
	for i := range refs {
		refs[i] = MemoryRef{m.ID, 1}
	}
	if out, err := s.ResolveMemories(ctx, m.ProjectID, task.ID, refs); err != nil || len(out) != 64 || out[63].State != "current" {
		t.Fatal(err)
	}
	for _, invalid := range [][]MemoryRef{nil, append(refs, refs[0]), {{"", 1}}, {{strings.Repeat("x", 129), 1}}, {{m.ID, 0}}} {
		if _, err := s.ResolveMemories(ctx, m.ProjectID, task.ID, invalid); !errors.Is(err, ErrMemoryInput) {
			t.Fatal("invalid reference accepted", err)
		}
	}
	if _, err := s.db.Exec(`CREATE TRIGGER reject_helpful BEFORE UPDATE OF helpful_count ON memories BEGIN SELECT RAISE(ABORT,'failure'); END`); err != nil {
		t.Fatal(err)
	}
	f := MemoryFeedback{ProjectID: m.ProjectID, TaskID: task.ID, Type: "helpful", Revision: 1, RequestID: "rollback"}
	if _, err := s.FeedbackMemory(ctx, m.ID, f); err == nil {
		t.Fatal("failed counter update succeeded")
	}
	if _, err := s.db.Exec(`DROP TRIGGER reject_helpful`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.FeedbackMemory(ctx, m.ID, f); err != nil || !got.Applied || got.HelpfulCount != 1 {
		t.Fatal(got, err)
	}
	if _, err := s.db.Exec(`DELETE FROM memory_revisions WHERE memory_id=?`, m.ID); err != nil {
		t.Fatal(err)
	}
	if out, err := s.ResolveMemories(ctx, m.ProjectID, task.ID, refs); err != nil || out[0].State != "unavailable" || out[0].Title != "" {
		t.Fatal("missing historical snapshot", err)
	}
}
func TestOffDeniesOwnExperienceMutation(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := t.Context()
	a := memoryTask(t, s, "original", "proj_botsteam", "bot_frontend")
	p := relinkTestProject("receiver", t.TempDir())
	if err := s.UpsertProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	b := memoryTask(t, s, "receiver-task", p.ID, a.AssignedEmployeeID)
	m := putMemory(t, s, core.MemoryEntry{Source: "bot", SourceTaskID: a.ID, EmployeeID: a.AssignedEmployeeID, Scope: core.ScopeEmployee, ProjectID: a.ProjectID})
	if _, err := s.SetProjectMemoryPolicy(ctx, b.ProjectID, MemoryOff, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ForgetBotMemoryWithEvent(ctx, b, m.ID, 1); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatal(err)
	}
	fix := core.MemoryEntry{Title: "correction", Content: "new", Source: "bot", SourceTaskID: b.ID, EmployeeID: b.AssignedEmployeeID, Scope: core.ScopeEmployee, ProjectID: b.ProjectID, ReplacesID: m.ID, ExpectedRevision: 1}
	if _, err := s.SaveBotMemory(ctx, b, fix); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatal(err)
	}
}

func TestResolveMemorySlashTitle(t *testing.T) {
	s, _ := memoryStore(t)
	task := memoryTask(t, s, "reader", "proj_botsteam", "bot_frontend")
	for _, title := range []string{"CI/CD", "POST /api/memories/resolve", `src\main.go`} {
		m := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: title, Verification: core.VerificationValidated})
		got, err := s.ResolveMemories(t.Context(), task.ProjectID, task.ID, []MemoryRef{{m.ID, m.Revision}})
		if err != nil || len(got) != 1 || got[0].State != "current" || got[0].Title != title {
			t.Fatalf("%q: %+v %v", title, got, err)
		}
	}
}

func TestRestrictedMemoryFeedbackBeforeConflict(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := t.Context()
	task := memoryTask(t, s, "reader", "proj_botsteam", "bot_frontend")
	p := relinkTestProject("foreign", t.TempDir())
	if err := s.UpsertProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	m := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: task.AssignedEmployeeID, ProjectID: p.ID, Verification: core.VerificationValidated})
	f := MemoryFeedback{ProjectID: task.ProjectID, TaskID: task.ID, Type: "helpful", RequestID: "restricted"}
	deny := func(revision int) {
		t.Helper()
		f.Revision = revision
		got, err := s.FeedbackMemory(ctx, m.ID, f)
		var conflict *MemoryConflict
		if !errors.Is(err, ErrMemoryNotFound) || errors.As(err, &conflict) || got.Applied {
			t.Errorf("rev %d: %+v %v", revision, got, err)
		}
	}
	deny(1)
	deny(2)
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, MemorySummary, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordEvent(ctx, task.ID, "run", "memory_boundary", fmt.Sprintf(`{"references":[{"id":%q,"revision":1,"representation":"ref_only"}]}`, m.ID)); err != nil {
		t.Fatal(err)
	}
	deny(1)
	deny(2)
	title := "updated"
	if _, err := s.UpdateMemoryMetadata(ctx, m.ID, MemoryMetadata{ProjectID: p.ID, ExpectedRevision: 1, Title: &title}); err != nil {
		t.Fatal(err)
	}
	deny(1) // An old restricted ref must not disclose the new revision or editor.
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM memory_feedback WHERE memory_id=?`, m.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	f.Revision = 2
	if got, err := s.FeedbackMemory(ctx, m.ID, f); err != nil || !got.Applied || got.HelpfulCount != 1 {
		t.Fatal(got, err)
	}
}

func TestConfirmLegacyBotReplacementWithMemoryOff(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := t.Context()
	source := memoryTask(t, s, "origin", "proj_botsteam", "bot_frontend")
	p := relinkTestProject("receiver", t.TempDir())
	if err := s.UpsertProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	task := memoryTask(t, s, "receiver-task", p.ID, source.AssignedEmployeeID)
	old := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: source.ProjectID, EmployeeID: source.AssignedEmployeeID, Source: "bot", SourceTaskID: source.ID})
	proposal := legacyBotMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, SourceTaskID: task.ID, ReplacesID: old.ID, ExpectedRevision: old.Revision})
	// Pin the legacy target explicitly, independent of clock precision.
	if _, err := s.db.Exec(`UPDATE memory_revisions SET snapshot_json=json_set(snapshot_json,'$.replaces_revision',?) WHERE memory_id=? AND revision=1`, old.Revision, proposal.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetProjectMemoryPolicy(ctx, p.ID, MemoryOff, 0); err != nil {
		t.Fatal(err)
	}
	got, err := s.UpdateMemoryMetadata(ctx, proposal.ID, MemoryMetadata{ProjectID: p.ID, ExpectedRevision: 1, Confirm: true})
	if err != nil || got.Revision != 2 || got.Verification != core.VerificationValidated || got.Source != "bot" {
		t.Fatal(got, err)
	}
	if archived, err := s.GetMemory(ctx, old.ID); err != nil || archived.Verification != core.VerificationStale || archived.Revision != 2 {
		t.Fatal(archived, err)
	}
}
