package store

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"botsteam/internal/core"
)

func pinnedInput(body string, tier core.MemoryPinTier) ManagedMemoryInput {
	title := "personal"
	return ManagedMemoryInput{Scope: core.ScopeEmployee, EmployeeID: "bot_frontend", Content: body, MemoryMetadata: MemoryMetadata{Title: &title, PinTier: &tier}}
}
func requireEmployeeLimit(t *testing.T, err error, tier string, count int) {
	t.Helper()
	var c *MemoryConflict
	if !errors.As(err, &c) || c.Reason != "employee_core_limit" || c.Tier != tier || c.Count != count || c.Limit != count {
		t.Fatalf("unexpected capacity error: %#v %v", c, err)
	}
}
func TestEmployeeCoreConcurrentLastSlot(t *testing.T) {
	ctx := context.Background()
	s, _ := memoryStore(t)
	for i := range 3 {
		in := pinnedInput(fmt.Sprint(i), core.MemoryPinSummary)
		if i == 0 {
			in.ProjectID = "proj_botsteam"
		}
		if _, err := s.SaveManagedMemory(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	errs := make(chan error, 2)
	for i := range 2 {
		go func() {
			<-start
			_, err := s.SaveManagedMemory(ctx, pinnedInput(fmt.Sprintf("contender %d", i), core.MemoryPinSummary))
			errs <- err
		}()
	}
	close(start)
	wins := 0
	for range 2 {
		if err := <-errs; err == nil {
			wins++
		} else {
			requireEmployeeLimit(t, err, "summary", 4)
		}
	}
	tier := core.MemoryPinSummary
	rows, err := s.ListMemories(ctx, MemoryFilter{Scope: core.ScopeEmployee, EmployeeID: "bot_frontend", AllEmployeeProjects: true, PinTier: &tier})
	if err != nil || wins != 1 || len(rows) != 4 {
		t.Fatal(err, wins, len(rows))
	}
}
func TestEmployeeCoreCapacitySwapAndRelease(t *testing.T) {
	ctx := context.Background()
	s, _ := memoryStore(t)
	var last MemoryWriteResult
	var err error
	for i := range 8 {
		last, err = s.SaveManagedMemory(ctx, pinnedInput(fmt.Sprintf("title%d", i), core.MemoryPinTitle))
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = s.SaveManagedMemory(ctx, pinnedInput("extra", core.MemoryPinTitle))
	requireEmployeeLimit(t, err, "title", 8)
	for i := range 4 {
		if _, err = s.SaveManagedMemory(ctx, pinnedInput(fmt.Sprintf("summary%d", i), core.MemoryPinSummary)); err != nil {
			t.Fatal(err)
		}
	}
	extra := pinnedInput("extra", core.MemoryPinTitle)
	_, err = s.SaveManagedMemory(ctx, extra)
	requireEmployeeLimit(t, err, "total", 12)
	other := extra
	other.EmployeeID = "bot_reviewer"
	if _, err = s.SaveManagedMemory(ctx, other); err != nil {
		t.Fatal(err)
	}
	replacement := pinnedInput("changed", core.MemoryPinSummary)
	replacement.ReplacesID = last.ID
	replacement.ExpectedRevision = 1
	_, err = s.SaveManagedMemory(ctx, replacement)
	requireEmployeeLimit(t, err, "summary", 4)
	old, err := s.GetMemory(ctx, last.ID)
	if err != nil || old.PinTier != core.MemoryPinTitle || old.Revision != 1 {
		t.Fatal(old, err)
	}
	replacement.PinTier = nil
	next, err := s.SaveManagedMemory(ctx, replacement)
	if err != nil || next.ID == last.ID || next.PinTier != core.MemoryPinTitle || next.Revision != 1 {
		t.Fatal(next, err)
	}
	archived, err := s.GetMemoryRevision(ctx, last.ID, 2)
	if err != nil || archived.PinTier != "" || archived.Verification != core.VerificationStale {
		t.Fatal(archived, err)
	}
	rejected, err := s.ReviewMemory(ctx, next.ID, "", 1, core.VerificationRejected, "")
	if err != nil || rejected.PinTier != "" {
		t.Fatal(rejected, err)
	}
	added, err := s.SaveManagedMemory(ctx, extra)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := s.ReviewMemory(ctx, added.ID, "", 1, core.VerificationStale, "")
	if err != nil || stale.PinTier != "" {
		t.Fatal(stale, err)
	}
	if _, err = s.SaveManagedMemory(ctx, pinnedInput("released", core.MemoryPinTitle)); err != nil {
		t.Fatal(err)
	}
}

func personalBotMemory(task *core.Task) core.MemoryEntry {
	return core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: task.AssignedEmployeeID, SourceTaskID: task.ID, Source: "bot", ProjectID: task.ProjectID, Title: "title", Content: "personal body", Kind: "lesson"}
}
func TestEmployeeCoreBotMetadataCAS(t *testing.T) {
	ctx := context.Background()
	s, _ := memoryStore(t)
	task := memoryTask(t, s, "pin", "proj_botsteam", "bot_frontend")
	m := personalBotMemory(task)
	first, err := s.SaveBotMemory(ctx, task, m)
	if err != nil {
		t.Fatal(err)
	}
	title, summary, none := core.MemoryPinTitle, core.MemoryPinSummary, core.MemoryPinNone
	text := "summary fact"
	opts := BotMemoryOptions{Summary: &text, PinTier: &title}
	dup, err := s.SaveBotMemoryForRun(ctx, task, "", m, opts)
	if err != nil || dup.Changed || dup.PinTier != "" || dup.Summary != "" {
		t.Fatal(dup, err)
	}
	m.ReplacesID, m.ExpectedRevision, m.Content, m.Kind = first.ID, 1, "personal   body", "forged"
	updated, err := s.SaveBotMemoryForRun(ctx, task, "", m, opts)
	if err != nil || updated.Revision != 2 || updated.ID != first.ID || updated.PinTier != title || updated.Kind != "lesson" || updated.Summary != text || updated.ChangeType != "metadata" || updated.Event == nil || updated.Previous.Revision != 1 {
		t.Fatal(updated, err)
	}
	if _, err = s.SaveBotMemoryForRun(ctx, task, "", m, opts); !errors.Is(err, ErrMemoryConflict) {
		t.Fatal(err)
	}
	m.ExpectedRevision = 2
	same, err := s.SaveBotMemoryForRun(ctx, task, "", m, opts)
	if err != nil || same.Changed || same.Revision != 2 || same.Event != nil {
		t.Fatal(same, err)
	}
	other := memoryTask(t, s, "foreign", task.ProjectID, "bot_reviewer")
	foreign := personalBotMemory(other)
	foreign.ReplacesID, foreign.ExpectedRevision = first.ID, 2
	if _, err = s.SaveBotMemoryForRun(ctx, other, "", foreign, opts); !errors.Is(err, ErrMemoryNotFound) && !errors.Is(err, ErrMemoryDenied) {
		t.Fatal(err)
	}
	for _, update := range []string{`read_only=1`, `read_only=0,kind='review'`} {
		if _, err = s.db.Exec(`UPDATE tasks SET `+update+` WHERE id=?`, task.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = s.SaveBotMemoryForRun(ctx, task, "", m, opts); !errors.Is(err, ErrMemoryDenied) {
			t.Fatal(err)
		}
	}
	if _, err = s.db.Exec(`UPDATE tasks SET read_only=0,kind='' WHERE id=?`, task.ID); err != nil {
		t.Fatal(err)
	}
	patch := MemoryMetadata{ExpectedRevision: 2, ProjectID: m.ProjectID, PinTier: &summary, Confirm: true}
	if _, err = s.UpdateMemoryMetadata(ctx, first.ID, patch); !errors.Is(err, ErrMemoryInput) {
		t.Fatal(err)
	}
	patch.Confirm = false
	promoted, err := s.UpdateMemoryMetadata(ctx, first.ID, patch)
	if err != nil || promoted.Source != "bot" || promoted.Verification != core.VerificationRecorded || promoted.PinTier != summary {
		t.Fatal(promoted, err)
	}
	m.ExpectedRevision = 3
	unpinned, err := s.SaveBotMemoryForRun(ctx, task, "", m, BotMemoryOptions{PinTier: &none})
	if err != nil || unpinned.PinTier != "" || unpinned.Revision != 4 || unpinned.Summary != text {
		t.Fatal(unpinned, err)
	}
	locked, err := s.UpdateMemoryMetadata(ctx, first.ID, MemoryMetadata{ProjectID: m.ProjectID, ExpectedRevision: 4, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	m.ExpectedRevision = locked.Revision
	if _, err = s.SaveBotMemoryForRun(ctx, task, "", m, opts); !errors.Is(err, ErrMemoryDenied) {
		t.Fatal(err)
	}
}

func TestEmployeeCoreBotReplacementRollback(t *testing.T) {
	ctx := context.Background()
	s, _ := memoryStore(t)
	task := memoryTask(t, s, "rollback", "proj_botsteam", "bot_frontend")
	m := personalBotMemory(task)
	m.PinTier = core.MemoryPinTitle
	m.Summary = "stored"
	first, err := s.SaveBotMemory(ctx, task, m)
	if err != nil {
		t.Fatal(err)
	}
	m.PinTier, m.Summary, m.ReplacesID, m.ExpectedRevision, m.Content = "", "", first.ID, 1, "different"
	if _, err = s.SaveBotMemory(ctx, task, m); !errors.Is(err, ErrMemoryInput) {
		t.Fatal(err)
	}
	opts := BotMemoryOptions{SummaryConfirmed: true}
	for _, table := range []string{"memory_revisions", "events"} {
		if _, err = s.db.Exec(`CREATE TRIGGER fail_write BEFORE INSERT ON ` + table + ` BEGIN SELECT RAISE(ABORT,'forced'); END`); err != nil {
			t.Fatal(err)
		}
		if _, err = s.SaveBotMemoryForRun(ctx, task, "", m, opts); err == nil {
			t.Fatal("expected rollback", table)
		}
		if _, err = s.db.Exec(`DROP TRIGGER fail_write`); err != nil {
			t.Fatal(err)
		}
		old, err := s.GetMemory(ctx, first.ID)
		if err != nil || old.Revision != 1 || old.PinTier != core.MemoryPinTitle || old.Verification != core.VerificationRecorded {
			t.Fatal(old, err)
		}
	}
	next, err := s.SaveBotMemoryForRun(ctx, task, "", m, opts)
	if err != nil || next.ID == first.ID || next.Summary != "stored" || next.PinTier != core.MemoryPinTitle || next.Verification != core.VerificationRecorded {
		t.Fatal(next, err)
	}
	gone, err := s.ForgetBotMemoryForRun(ctx, task, "", next.ID, 1)
	if err != nil || gone.PinTier != "" || gone.Event == nil {
		t.Fatal(gone, err)
	}
	archived, err := s.GetMemoryRevision(ctx, next.ID, 2)
	if err != nil || archived.PinTier != "" {
		t.Fatal(archived, err)
	}
}

func TestEmployeeCoreCandidateInheritsOnlyOnApproval(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	base := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: "bot_frontend", PinTier: core.MemoryPinTitle, Verification: core.VerificationValidated})
	proposal := putMemory(t, s, core.MemoryEntry{Scope: base.Scope, EmployeeID: base.EmployeeID, ReplacesID: base.ID, ExpectedRevision: 1})
	if proposal.PinTier != "" {
		t.Fatal(proposal)
	}
	approved, err := s.ReviewMemory(ctx, proposal.ID, "", 1, core.VerificationValidated, "")
	if err != nil || approved.PinTier != base.PinTier {
		t.Fatal(approved, err)
	}
	old, err := s.GetMemory(ctx, base.ID)
	if err != nil || old.PinTier != "" || old.Verification != core.VerificationStale {
		t.Fatal(old, err)
	}
}
