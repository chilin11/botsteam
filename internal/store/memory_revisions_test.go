package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestReplacementPinSurvivesProposalEditsRestartAndClockRollback(t *testing.T) {
	s, path := memoryStore(t)
	ctx := context.Background()
	target := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: "proj_botsteam", Content: "needle original", Verification: core.VerificationValidated})
	proposal := putMemory(t, s, core.MemoryEntry{Scope: target.Scope, ProjectID: target.ProjectID, Content: "needle replacement", ReplacesID: target.ID, ExpectedRevision: target.Revision})
	target.Content = "needle newer user fact"
	if err := s.SaveMemory(ctx, target); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET updated_at=? WHERE id=?`, proposal.CreatedAt.Add(-time.Hour), target.ID); err != nil {
		t.Fatal(err)
	}
	proposal.Title = "Edited proposal must not rebase the target pin"
	if err := s.SaveMemory(ctx, proposal); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, err := reopened.ReviewMemory(ctx, proposal.ID, proposal.ProjectID, proposal.Revision, core.VerificationValidated, ""); !errors.Is(err, ErrMemoryConflict) {
		t.Fatalf("initial target revision pin was lost: %v", err)
	}
	latest, err := reopened.GetMemory(ctx, target.ID)
	if err != nil || latest.Revision != target.Revision || latest.Content != target.Content || latest.Verification != core.VerificationValidated {
		t.Fatalf("conflict changed target: %+v %v", latest, err)
	}
}

func TestLegacyReplacementApprovalFailsClosedOnEqualTimes(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	target := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: "proj_botsteam", Content: "needle original", Verification: core.VerificationValidated})
	proposal := putMemory(t, s, core.MemoryEntry{Scope: target.Scope, ProjectID: target.ProjectID, Content: "needle replacement", ReplacesID: target.ID, ExpectedRevision: target.Revision})
	// An older binary wrote plain MemoryEntry snapshots with no target pin.
	raw, err := json.Marshal(proposal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE memory_revisions SET snapshot_json=? WHERE memory_id=? AND revision=1`, string(raw), proposal.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET updated_at=? WHERE id=?`, proposal.CreatedAt, target.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReviewMemory(ctx, proposal.ID, proposal.ProjectID, proposal.Revision, core.VerificationValidated, ""); !errors.Is(err, ErrMemoryConflict) {
		t.Fatalf("ambiguous legacy proposal must fail closed: %v", err)
	}
}
