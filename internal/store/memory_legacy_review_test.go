package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
)

func TestLegacyProjectMemoryReviewKeepsUnavailableOrigin(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	origin := &core.Task{ID: "legacy-memory-origin", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeDirect, Title: "original task"}
	if err := s.CreateTask(ctx, origin); err != nil {
		t.Fatal(err)
	}
	memory := &core.MemoryEntry{Scope: core.ScopeProject, ProjectID: origin.ProjectID, Source: "bot", SourceTaskID: origin.ID,
		Title: "Legacy project convention", Content: "Keep the release port pinned.", Evidence: "original work", Verification: core.VerificationRecorded}
	if err := s.SaveMemory(ctx, memory); err != nil {
		t.Fatal(err)
	}
	// Older histories could delete the source task and preserve the project
	// fact. Recreate that persisted shape without using today's deletion code.
	if _, err := s.db.ExecContext(ctx, `DELETE FROM tasks WHERE id=?`, origin.ID); err != nil {
		t.Fatal(err)
	}
	forged := *memory
	forged.ID, forged.Title, forged.Content = "", "Different fact", "Must not acquire a missing source on creation."
	if err := s.SaveMemory(ctx, &forged); err == nil {
		t.Fatal("new project fact accepted unavailable provenance")
	}
	forged = *memory
	forged.Title, forged.Content, forged.Source = "Different fact", "Do not infer a source through ordinary saves.", "user_review"
	if err := s.SaveMemory(ctx, &forged); err == nil {
		t.Fatal("ordinary update obtained the review exemption")
	}
	if _, err := s.ReviewMemory(ctx, memory.ID, "another-project", memory.Revision, core.VerificationValidated, ""); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatalf("wrong owner review: %v", err)
	}
	confirmed, err := s.ReviewMemory(ctx, memory.ID, origin.ProjectID, memory.Revision, core.VerificationValidated, "user independently checked")
	if err != nil {
		t.Fatalf("legacy project fact could not be confirmed: %v", err)
	}
	if confirmed.Revision != memory.Revision+1 || confirmed.SourceTaskID != origin.ID || confirmed.ProjectID != memory.ProjectID || confirmed.Content != memory.Content {
		t.Fatal("confirmation altered ownership, old provenance, or body")
	}
	if _, err := s.ReviewMemory(ctx, memory.ID, origin.ProjectID, memory.Revision, core.VerificationStale, ""); !errors.Is(err, ErrMemoryConflict) {
		t.Fatalf("stale review did not fail CAS: %v", err)
	}
	archived, err := s.ReviewMemory(ctx, memory.ID, origin.ProjectID, confirmed.Revision, core.VerificationStale, "")
	if err != nil || archived.Verification != core.VerificationStale || archived.Revision != confirmed.Revision+1 || archived.SourceTaskID != origin.ID {
		t.Fatalf("archive did not preserve the legacy reference: %v", err)
	}
	first, err := s.GetMemoryRevision(ctx, memory.ID, memory.Revision)
	if err != nil || first.Source != "bot" || first.Evidence != memory.Evidence || first.SourceTaskID != origin.ID || first.Verification != core.VerificationRecorded {
		t.Fatalf("original immutable snapshot changed: %v", err)
	}
}
