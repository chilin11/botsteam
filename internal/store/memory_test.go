package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"botsteam/internal/core"
)

func memoryStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}
func memoryTask(t *testing.T, s *Store, id, project, employee string) *core.Task {
	t.Helper()
	task := &core.Task{ID: id, ProjectID: project, AssignedEmployeeID: employee, Title: "memory needle", Mode: core.ModeDirect}
	if err := s.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	return task
}
func putMemory(t *testing.T, s *Store, m core.MemoryEntry) *core.MemoryEntry {
	t.Helper()
	if m.Title == "" {
		m.Title = "memory needle"
	}
	if m.Content == "" {
		m.Content = "needle " + core.NewID("fact")
	}
	if err := s.SaveMemory(context.Background(), &m); err != nil {
		t.Fatal(err)
	}
	return &m
}
func hasMemory(list []core.MemoryEntry, id string) bool {
	for _, m := range list {
		if m.ID == id {
			return true
		}
	}
	return false
}

func TestMemoryReviewLifecycleAndRevisions(t *testing.T) {
	s, path := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "task", "proj_botsteam", "bot_backend_senior")
	m := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: task.AssignedEmployeeID, ProjectID: task.ProjectID, SourceTaskID: task.ID, Source: "bot", Content: "needle preserve provenance", Evidence: "model says tests passed"})
	found, err := s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "needle", 100)
	if err != nil {
		t.Fatal(err)
	}
	if m.Verification != core.VerificationRecorded || !hasMemory(found, m.ID) {
		t.Fatal("Bot-recorded fact was not immediately recalled")
	}
	reviewed, err := s.ReviewMemory(ctx, m.ID, task.ProjectID, 1, core.VerificationValidated, "")
	if err != nil {
		t.Fatal(err)
	}
	if reviewed.Revision != 2 || reviewed.SourceTaskID != task.ID || reviewed.Source != "user_review" || strings.Contains(reviewed.Evidence, "tests passed") {
		t.Fatalf("bad review provenance: %+v", reviewed)
	}
	original, err := s.GetMemoryRevision(ctx, m.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if original.Verification != core.VerificationRecorded || original.Evidence != m.Evidence {
		t.Fatal("original record was rewritten")
	}
	if _, err = s.ReviewMemory(ctx, m.ID, task.ProjectID, 1, core.VerificationStale, ""); !errors.Is(err, ErrMemoryConflict) {
		t.Fatalf("stale review: %v", err)
	}
	if _, err = s.ReviewMemory(ctx, m.ID, "other-project", 2, core.VerificationStale, ""); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatalf("cross-project review: %v", err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	found, err = reopened.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "needle", 100)
	if err != nil || !hasMemory(found, m.ID) {
		t.Fatalf("fact lost on restart: %v %+v", err, found)
	}
	if _, err = reopened.ReviewMemory(ctx, m.ID, task.ProjectID, 2, core.VerificationStale, ""); err != nil {
		t.Fatal(err)
	}
	found, _ = reopened.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "needle", 100)
	if hasMemory(found, m.ID) {
		t.Fatal("archived fact recalled")
	}
}

func TestMemoryOwnershipMatrix(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	if err := s.UpsertProject(ctx, &core.Project{ID: "other", Name: "Other", RootPath: t.TempDir(), Mode: core.ModeDirect}); err != nil {
		t.Fatal(err)
	}
	current := memoryTask(t, s, "current", "proj_botsteam", "bot_backend_senior")
	memoryTask(t, s, "sibling", "proj_botsteam", "bot_frontend")
	memoryTask(t, s, "foreign", "other", "bot_backend_senior")
	rows := []struct {
		scope                   core.MemoryScope
		project, employee, task string
		visible                 bool
	}{
		{core.ScopeGlobal, "", "", "", true},
		{core.ScopeEmployee, "", "bot_backend_senior", "", true},
		{core.ScopeEmployee, "", "bot_leader", "", false},
		{core.ScopeProject, "proj_botsteam", "", "", true},
		{core.ScopeEmployee, "proj_botsteam", "bot_backend_senior", "", true},
		{core.ScopeEmployee, "proj_botsteam", "bot_frontend", "", false},
		{core.ScopeTask, "proj_botsteam", "", "current", true},
		{core.ScopeTask, "proj_botsteam", "", "sibling", false},
		{core.ScopeProject, "other", "", "", false},
		{core.ScopeEmployee, "other", "bot_backend_senior", "", true}, // own experience follows the Bot
		{core.ScopeEmployee, "other", "bot_frontend", "", false},      // another Bot's experience stays private
	}
	for _, row := range rows {
		m := putMemory(t, s, core.MemoryEntry{Scope: row.scope, ProjectID: row.project, EmployeeID: row.employee, TaskID: row.task, Verification: core.VerificationValidated})
		found, err := s.SearchTaskMemories(ctx, current.ProjectID, current.AssignedEmployeeID, current.ID, "needle", 100)
		if err != nil {
			t.Fatal(err)
		}
		if hasMemory(found, m.ID) != row.visible {
			t.Fatalf("visibility mismatch for %+v", row)
		}
	}
	if _, err := s.SearchTaskMemories(ctx, "other", current.AssignedEmployeeID, current.ID, "needle", 100); err == nil {
		t.Fatal("spoofed project accepted")
	}
	if _, err := s.SearchTaskMemories(ctx, current.ProjectID, "bot_frontend", current.ID, "needle", 100); err == nil {
		t.Fatal("spoofed bot accepted")
	}
	generic, err := s.SearchMemories(ctx, core.ScopeEmployee, current.AssignedEmployeeID, "needle", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range generic {
		if m.ProjectID != "" {
			t.Fatal("legacy role query leaked private fact")
		}
	}
}

func TestMemoryDuplicateDoesNotOverrideReviewOrCase(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "source", "proj_botsteam", "bot_backend_senior")
	base := core.MemoryEntry{Title: "memory needle", Scope: core.ScopeProject, ProjectID: task.ProjectID, Source: "bot", SourceTaskID: task.ID, Content: "needle use API_KEY environment variable"}
	first := putMemory(t, s, base)
	duplicate := base
	duplicate.Content = " needle   use API_KEY environment variable "
	if err := s.SaveMemory(ctx, &duplicate); err != nil {
		t.Fatal(err)
	}
	if duplicate.ID != first.ID || duplicate.Revision != 1 {
		t.Fatal("duplicate created a new revision")
	}
	if _, err := s.ReviewMemory(ctx, first.ID, task.ProjectID, 1, core.VerificationStale, ""); err != nil {
		t.Fatal(err)
	}
	duplicate = base
	if err := s.SaveMemory(ctx, &duplicate); err != nil {
		t.Fatal(err)
	}
	if duplicate.Verification != core.VerificationStale || duplicate.Revision != 2 {
		t.Fatal("duplicate resurrected archived fact")
	}
	distinct := base
	distinct.Content = "needle use api_key environment variable"
	if err := s.SaveMemory(ctx, &distinct); err != nil {
		t.Fatal(err)
	}
	if distinct.ID == first.ID {
		t.Fatal("case-sensitive code facts were merged")
	}
}

func TestMemoryCompareAndSwapAndReplacement(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	old := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: "proj_botsteam", Content: "needle old port 8000", Verification: core.VerificationValidated})
	stale := *old
	update := *old
	update.Content = "needle old port 8001"
	if err := s.SaveMemory(ctx, &update); err != nil {
		t.Fatal(err)
	}
	stale.Content = "needle lost update"
	if err := s.SaveMemory(ctx, &stale); !errors.Is(err, ErrMemoryConflict) {
		t.Fatalf("unprotected lost update: %v", err)
	}
	next := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: old.ProjectID, Content: "needle correct port 9000", ReplacesID: old.ID, ExpectedRevision: update.Revision})
	before, _ := s.GetMemory(ctx, old.ID)
	if before.Verification != core.VerificationValidated {
		t.Fatal("candidate obsoleted confirmed fact")
	}
	if _, err := s.ReviewMemory(ctx, next.ID, old.ProjectID, 1, core.VerificationValidated, "user checked configuration"); err != nil {
		t.Fatal(err)
	}
	before, _ = s.GetMemory(ctx, old.ID)
	if before.Verification != core.VerificationStale || before.Revision != 3 {
		t.Fatalf("replacement not atomic: %+v", before)
	}
	original, _ := s.GetMemoryRevision(ctx, old.ID, 1)
	if original.Content != old.Content {
		t.Fatal("revision rewritten")
	}
}

func TestMemoryConcurrentReviewOnlyOneWins(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	m := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: "proj_botsteam"})
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, status := range []core.VerificationStatus{core.VerificationValidated, core.VerificationRejected} {
		wg.Add(1)
		go func(status core.VerificationStatus) {
			defer wg.Done()
			_, err := s.ReviewMemory(ctx, m.ID, m.ProjectID, 1, status, "")
			results <- err
		}(status)
	}
	wg.Wait()
	close(results)
	success, conflicts := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, ErrMemoryConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatalf("success=%d conflicts=%d", success, conflicts)
	}
}

func TestMemoryValidationFailsClosed(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	memoryTask(t, s, "source", "proj_botsteam", "bot_backend_senior")
	tests := []struct {
		name   string
		mutate func(*core.MemoryEntry)
	}{
		{"oversize", func(m *core.MemoryEntry) { m.Content = strings.Repeat("界", 2001) }},
		{"secret content", func(m *core.MemoryEntry) { m.Content = "token sk-abcdefghijklmnopqrstuvwxy" }},
		{"secret evidence", func(m *core.MemoryEntry) { m.Evidence = "Authorization: Bearer abcdefghijklmnopqrstuvwxyz" }},
		{"nul", func(m *core.MemoryEntry) { m.Content = "bad\x00text" }},
		{"bot validates itself", func(m *core.MemoryEntry) {
			m.Source = "bot"
			m.SourceTaskID = "source"
			m.Verification = core.VerificationValidated
		}},
		{"wrong employee source", func(m *core.MemoryEntry) {
			m.Scope = core.ScopeEmployee
			m.EmployeeID = "bot_frontend"
			m.Source = "bot"
			m.SourceTaskID = "source"
		}},
		{"wrong task owner", func(m *core.MemoryEntry) { m.TaskID = "source" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			m := core.MemoryEntry{Scope: core.ScopeProject, ProjectID: "proj_botsteam", Title: "fact", Content: "safe fact"}
			test.mutate(&m)
			if err := s.SaveMemory(ctx, &m); err == nil {
				t.Fatal("unsafe memory accepted")
			}
			if m.ID != "" || m.Revision != 0 {
				t.Fatal("failed save mutated caller")
			}
		})
	}
}

func TestMemorySearchRankingAndManagement(t *testing.T) {
	if RelevanceScore("engineering", "", "gin") != 0 {
		t.Fatal("substring false-positive")
	}
	if RelevanceScore("SQLite数据库迁移", "", "SQLite迁移") == 0 {
		t.Fatal("mixed Chinese/English failed")
	}
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "search", "proj_botsteam", "bot_backend_senior")
	rule := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Kind: "rule", Title: "unrelated architecture", Content: "irrelevant mandatory rule", Verification: core.VerificationValidated})
	lesson := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Content: "needle useful lesson", Verification: core.VerificationValidated})
	candidate := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID})
	found, err := s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "needle", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].ID != lesson.ID || hasMemory(found, rule.ID) || hasMemory(found, candidate.ID) {
		t.Fatal("irrelevant rule or untrusted candidate bypassed recall relevance")
	}
	list, err := s.ListMemories(ctx, MemoryFilter{ProjectID: task.ProjectID, Verification: core.VerificationCandidate, Query: "needle"})
	if err != nil || len(list) != 1 || list[0].ID != candidate.ID {
		t.Fatalf("candidate invisible in management: %v %+v", err, list)
	}
	if _, err = s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, " ", 10); err == nil {
		t.Fatal("blank recall dumped history")
	}
}

func TestTaskHistoryIsScopedBoundedAndUnverified(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	current := memoryTask(t, s, "current", "proj_botsteam", "bot_backend_senior")
	for i := 0; i < 8; i++ {
		task := memoryTask(t, s, core.NewID("task"), current.ProjectID, current.AssignedEmployeeID)
		if err := s.FinalizeTask(ctx, task.ID, "", core.TaskCompleted, core.RunSettled, "needle "+strings.Repeat("结果", 1200), "", nil); err != nil {
			t.Fatal(err)
		}
	}
	history, err := s.SearchTaskHistory(ctx, current.ProjectID, current.ID, "needle")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(history)
	if len(history) == 0 || len(history) > 5 || len(b) > 4096 {
		t.Fatalf("unbounded/empty history: %d %d", len(history), len(b))
	}
	for _, entry := range history {
		if !strings.Contains(entry.Trust, "unverified") {
			t.Fatal("model report promoted to fact")
		}
	}
	if _, err = s.SearchTaskHistory(ctx, "other", current.ID, "needle"); err == nil {
		t.Fatal("cross-project history")
	}
	memories, _ := s.ListMemories(ctx, MemoryFilter{ProjectID: current.ProjectID})
	for _, m := range memories {
		if m.SourceTaskID != "" {
			t.Fatal("task completion auto-promoted memory")
		}
	}
}

func TestSkillReadsByIDAndNameWithoutCrossingOwners(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	k := &core.Skill{ProjectID: "proj_botsteam", EmployeeID: "bot_backend_senior", Name: "memory-check", Description: "Safe metadata", Body: "full skill body", Active: true}
	if err := s.SaveSkill(ctx, k); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{k.ID, k.Name} {
		got, err := s.GetSkill(ctx, k.ProjectID, k.EmployeeID, key)
		if err != nil || got == nil || got.Body != k.Body {
			t.Fatalf("cannot read skill by %s: %v", key, err)
		}
	}
	got, err := s.GetSkill(ctx, k.ProjectID, "bot_frontend", k.ID)
	if err != nil || got != nil {
		t.Fatal("skill crossed role boundary")
	}
	k.Active = false
	if err = s.SaveSkill(ctx, k); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetSkill(ctx, k.ProjectID, k.EmployeeID, k.ID)
	if err != nil || got != nil {
		t.Fatal("disabled skill was read")
	}
}

func TestReplacementApprovalRejectsChangedOriginal(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	old := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: "proj_botsteam", Content: "needle port 8000", Verification: core.VerificationValidated})
	proposal := putMemory(t, s, core.MemoryEntry{Scope: old.Scope, ProjectID: old.ProjectID, Content: "needle port 9000", ReplacesID: old.ID, ExpectedRevision: old.Revision})
	old.Content = "needle port 8080 (new user edit)"
	if err := s.SaveMemory(ctx, old); err != nil {
		t.Fatal(err)
	}
	// Force the equal-tick case on every OS, not just a coarse Windows clock.
	if _, err := s.db.Exec(`UPDATE memories SET updated_at=? WHERE id=?`, proposal.CreatedAt, old.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReviewMemory(ctx, proposal.ID, proposal.ProjectID, proposal.Revision, core.VerificationValidated, ""); !errors.Is(err, ErrMemoryConflict) {
		t.Fatalf("replacement clobbered newer original: %v", err)
	}
	latest, _ := s.GetMemory(ctx, old.ID)
	if latest.Verification != core.VerificationValidated || latest.Content != old.Content {
		t.Fatal("failed replacement changed old fact")
	}
}

// Simulate an existing database written by the old candidate-only Bot workflow.
func legacyBotMemory(t *testing.T, s *Store, m core.MemoryEntry) *core.MemoryEntry {
	t.Helper()
	m.Source, m.Verification = "", core.VerificationCandidate
	saved := putMemory(t, s, m)
	saved.Source = "bot"
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE memories SET source='bot' WHERE id=?`, saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE memory_revisions SET snapshot_json=? WHERE memory_id=? AND revision=1`, string(data), saved.ID); err != nil {
		t.Fatal(err)
	}
	return saved
}

func TestLegacyCandidatesRemainUnrecalledAndUnchangedOnRestart(t *testing.T) {
	s, path := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "legacy-source", "proj_botsteam", "bot_backend_senior")
	m := legacyBotMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, SourceTaskID: task.ID, Content: "needle legacy unverified fact"})
	before, _ := json.Marshal(m)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	found, err := reopened.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "needle", 100)
	if err != nil || hasMemory(found, m.ID) {
		t.Fatalf("legacy candidate recalled: %v %+v", err, found)
	}
	duplicate := *m
	duplicate.ID, duplicate.Revision, duplicate.Verification = "", 0, core.VerificationRecorded
	if err = reopened.SaveMemory(ctx, &duplicate); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(duplicate)
	if string(after) != string(before) {
		t.Fatal("duplicate save silently promoted or rewrote legacy candidate")
	}
	original, _ := reopened.GetMemoryRevision(ctx, m.ID, 1)
	data, _ := json.Marshal(original)
	if string(data) != string(before) {
		t.Fatal("restart changed immutable legacy revision")
	}
}

func TestBotReplacementAndForgetRespectTrustAndOwners(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	current := memoryTask(t, s, "bot-source", "proj_botsteam", "bot_backend_senior")
	peer := memoryTask(t, s, "peer-source", current.ProjectID, "bot_frontend")
	if err := s.UpsertProject(ctx, &core.Project{ID: "foreign", Name: "Foreign", RootPath: t.TempDir(), Mode: core.ModeDirect}); err != nil {
		t.Fatal(err)
	}
	foreign := memoryTask(t, s, "foreign-source", "foreign", current.AssignedEmployeeID)
	base := core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: current.ProjectID, EmployeeID: current.AssignedEmployeeID, Source: "bot", SourceTaskID: current.ID}
	old := putMemory(t, s, base)
	next := base
	next.Title, next.Content, next.ReplacesID = "corrected", "needle corrected durable fact", old.ID
	next.ExpectedRevision = old.Revision
	if err := s.SaveMemory(ctx, &next); err != nil {
		t.Fatal(err)
	}
	archived, _ := s.GetMemory(ctx, old.ID)
	original, _ := s.GetMemoryRevision(ctx, old.ID, 1)
	if archived.Verification != core.VerificationStale || archived.Revision != 2 || original.Verification != core.VerificationRecorded || next.Verification != core.VerificationRecorded {
		t.Fatalf("bad replacement states: old=%+v new=%+v original=%+v", archived, next, original)
	}
	legacy := legacyBotMemory(t, s, core.MemoryEntry{Scope: base.Scope, ProjectID: base.ProjectID, EmployeeID: base.EmployeeID, SourceTaskID: current.ID})
	legacyNext := base
	legacyNext.Title, legacyNext.Content, legacyNext.ReplacesID = "legacy correction", "needle legacy corrected", legacy.ID
	legacyNext.ExpectedRevision = legacy.Revision
	if err := s.SaveMemory(ctx, &legacyNext); err != nil {
		t.Fatal(err)
	}
	legacyArchived, _ := s.GetMemory(ctx, legacy.ID)
	if legacyArchived.Verification != core.VerificationStale || legacyArchived.Revision != 2 {
		t.Fatal("eligible legacy Bot candidate not archived by correction")
	}
	protected := []*core.MemoryEntry{
		putMemory(t, s, core.MemoryEntry{Scope: base.Scope, ProjectID: base.ProjectID, EmployeeID: base.EmployeeID, Source: "user", Verification: core.VerificationValidated}),
		putMemory(t, s, core.MemoryEntry{Scope: base.Scope, ProjectID: base.ProjectID, EmployeeID: base.EmployeeID, Source: "user"}),
		putMemory(t, s, core.MemoryEntry{Scope: base.Scope, ProjectID: base.ProjectID, EmployeeID: peer.AssignedEmployeeID, Source: "bot", SourceTaskID: peer.ID}),
		putMemory(t, s, core.MemoryEntry{Scope: core.ScopeGlobal, Verification: core.VerificationValidated}),
		archived,
	}
	// The Bot's own experience recorded in another project can be corrected here.
	ownElsewhere := putMemory(t, s, core.MemoryEntry{Scope: base.Scope, ProjectID: foreign.ProjectID, EmployeeID: base.EmployeeID, Source: "bot", SourceTaskID: foreign.ID})
	if _, err := s.ForgetBotMemory(ctx, current.ProjectID, current.AssignedEmployeeID, current.ID, ownElsewhere.ID, ownElsewhere.Revision); err != nil {
		t.Fatalf("Bot could not archive its own experience from another project: %v", err)
	}
	staleElsewhere := putMemory(t, s, core.MemoryEntry{Scope: base.Scope, ProjectID: foreign.ProjectID, EmployeeID: base.EmployeeID, Source: "bot", SourceTaskID: foreign.ID})
	fix := base
	fix.Title, fix.Content, fix.ReplacesID = "corrected tool path", "needle corrected elsewhere", staleElsewhere.ID
	fix.ExpectedRevision = staleElsewhere.Revision
	if err := s.SaveMemory(ctx, &fix); err != nil {
		t.Fatalf("Bot could not correct its own experience from another project: %v", err)
	}
	if old, _ := s.GetMemory(ctx, staleElsewhere.ID); old.Verification != core.VerificationStale {
		t.Fatal("corrected cross-project experience must be archived")
	}
	confirmedBot := putMemory(t, s, base)
	confirmedBot, _ = s.ReviewMemory(ctx, confirmedBot.ID, base.ProjectID, 1, core.VerificationValidated, "user checked")
	protected = append(protected, confirmedBot)
	for _, target := range protected {
		before, _ := json.Marshal(target)
		correction := base
		correction.Title, correction.Content, correction.ReplacesID = "unsafe correction", "needle blocked "+target.ID, target.ID
		correction.ExpectedRevision = target.Revision
		if err := s.SaveMemory(ctx, &correction); err == nil {
			t.Fatalf("Bot replaced protected memory %+v", target)
		}
		if correction.ID != "" || correction.Revision != 0 {
			t.Fatal("failed replacement mutated caller")
		}
		if _, err := s.ForgetBotMemory(ctx, current.ProjectID, current.AssignedEmployeeID, current.ID, target.ID, target.Revision); err == nil {
			t.Fatalf("Bot forgot protected memory %+v", target)
		}
		after, _ := s.GetMemory(ctx, target.ID)
		data, _ := json.Marshal(after)
		if string(data) != string(before) {
			t.Fatalf("protected fact changed: %s", target.ID)
		}
	}
	if _, err := s.ForgetBotMemory(ctx, current.ProjectID, peer.AssignedEmployeeID, current.ID, next.ID, 1); err == nil {
		t.Fatal("forget accepted spoofed caller")
	}
	if _, err := s.ForgetBotMemory(ctx, current.ProjectID, current.AssignedEmployeeID, current.ID, next.ID, 0); !errors.Is(err, ErrMemoryConflict) {
		t.Fatalf("forget accepted missing revision: %v", err)
	}
	forgotten, err := s.ForgetBotMemory(ctx, current.ProjectID, current.AssignedEmployeeID, current.ID, next.ID, 1)
	if err != nil || forgotten.Verification != core.VerificationStale || forgotten.Revision != 2 || forgotten.SourceTaskID != current.ID {
		t.Fatalf("forget failed: %v %+v", err, forgotten)
	}
	if _, err = s.ForgetBotMemory(ctx, current.ProjectID, current.AssignedEmployeeID, current.ID, next.ID, 1); !errors.Is(err, ErrMemoryConflict) {
		t.Fatalf("forget stale revision accepted: %v", err)
	}
	found, _ := s.SearchTaskMemories(ctx, current.ProjectID, current.AssignedEmployeeID, current.ID, "corrected", 100)
	if hasMemory(found, next.ID) {
		t.Fatal("forgotten memory recalled")
	}
	confirmed, err := s.ReviewMemory(ctx, legacyNext.ID, base.ProjectID, 1, core.VerificationValidated, "optional user check of an autonomous correction")
	if err != nil || confirmed.Verification != core.VerificationValidated || confirmed.Revision != 2 {
		t.Fatalf("optional confirmation retried an already-completed replacement: %v %+v", err, confirmed)
	}
	legacyArchived, _ = s.GetMemory(ctx, legacy.ID)
	if legacyArchived.Revision != 2 || legacyArchived.Verification != core.VerificationStale {
		t.Fatal("optional confirmation changed already-archived original")
	}
}

func TestBotCorrectionAndForgetRollbackTogetherWithSnapshots(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "rollback-source", "proj_botsteam", "bot_backend_senior")
	old := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Source: "bot", SourceTaskID: task.ID})
	failForget := putMemory(t, s, core.MemoryEntry{Scope: old.Scope, ProjectID: old.ProjectID, Source: "bot", SourceTaskID: task.ID})
	if _, err := s.db.Exec(`CREATE TRIGGER fail_snapshot BEFORE INSERT ON memory_revisions WHEN NEW.memory_id='rollback-next' OR (NEW.memory_id='` + failForget.ID + `' AND NEW.revision=2) BEGIN SELECT RAISE(ABORT,'fixture failure'); END`); err != nil {
		t.Fatal(err)
	}
	correction := core.MemoryEntry{ID: "rollback-next", Scope: old.Scope, ProjectID: old.ProjectID, Source: "bot", SourceTaskID: task.ID, Title: "correction", Content: "needle rollback corrected", ReplacesID: old.ID, ExpectedRevision: old.Revision}
	if err := s.SaveMemory(ctx, &correction); err == nil {
		t.Fatal("fixture failed to reject snapshot")
	}
	latest, _ := s.GetMemory(ctx, old.ID)
	if latest.Verification != core.VerificationRecorded || latest.Revision != 1 {
		t.Fatal("failed correction archived original")
	}
	if _, err := s.GetMemory(ctx, correction.ID); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatal("failed correction was partially inserted")
	}
	if _, err := s.GetMemoryRevision(ctx, old.ID, 2); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatal("failed correction left an archival snapshot")
	}
	if _, err := s.ForgetBotMemory(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, failForget.ID, 1); err == nil {
		t.Fatal("fixture failed to reject forget snapshot")
	}
	latest, _ = s.GetMemory(ctx, failForget.ID)
	if latest.Revision != 1 || latest.Verification != core.VerificationRecorded {
		t.Fatal("failed forget partially archived memory")
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.ForgetBotMemory(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, old.ID, 1)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	wins, conflicts := 0, 0
	for err := range results {
		if err == nil {
			wins++
		} else if errors.Is(err, ErrMemoryConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("forget wins=%d conflicts=%d", wins, conflicts)
	}
	// An explicit legacy candidate can also be forgotten without being promoted.
	legacy := legacyBotMemory(t, s, core.MemoryEntry{Scope: old.Scope, ProjectID: old.ProjectID, SourceTaskID: task.ID})
	if _, err := s.ForgetBotMemory(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, legacy.ID, 1); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryRecallPreservesDifferentTrustProvenanceForSameText(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "trust-source", "proj_botsteam", "bot_backend_senior")
	text := "needle identical text with different trust"
	confirmed := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Content: text, Verification: core.VerificationValidated, Source: "user"})
	recorded := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Content: text, Source: "bot", SourceTaskID: task.ID})
	found, err := s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "needle", 100)
	if err != nil || !hasMemory(found, confirmed.ID) || !hasMemory(found, recorded.ID) {
		t.Fatalf("different provenance was merged: %v %+v", err, found)
	}
}

func TestReplacementApprovalAcceptsUnchangedOriginalWithEqualTimes(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	old := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: "proj_botsteam", Content: "needle port 8000", Verification: core.VerificationValidated})
	proposal := putMemory(t, s, core.MemoryEntry{Scope: old.Scope, ProjectID: old.ProjectID, Content: "needle port 9000", ReplacesID: old.ID, ExpectedRevision: old.Revision})
	if _, err := s.db.Exec(`UPDATE memories SET updated_at=? WHERE id=?`, proposal.CreatedAt, old.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReviewMemory(ctx, proposal.ID, proposal.ProjectID, proposal.Revision, core.VerificationValidated, ""); err != nil {
		t.Fatalf("unchanged target must not conflict just because timestamps tie: %v", err)
	}
	latest, err := s.GetMemory(ctx, old.ID)
	if err != nil || latest.Verification != core.VerificationStale {
		t.Fatalf("original was not archived: %+v %v", latest, err)
	}
}
