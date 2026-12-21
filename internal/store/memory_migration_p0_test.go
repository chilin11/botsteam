package store

import (
	"context"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestMemoryP0MigrationLegacyReopen(t *testing.T) {
	ctx := context.Background()
	s, path := memoryStore(t)
	row := putMemory(t, s, core.MemoryEntry{ProjectID: "proj_botsteam", Scope: core.ScopeProject, Kind: CoreMemoryKind, Verification: core.VerificationValidated, Content: "migrationneedle", AccessCount: 7, HelpfulCount: 2})
	var initialVersion int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&initialVersion); err != nil {
		t.Fatal(err)
	}
	// Simulate a database and immutable snapshot predating both fields.
	if _, err := s.db.Exec(`DROP INDEX ix_memories_employee_core; ALTER TABLE memories DROP COLUMN pin_tier; ALTER TABLE memories DROP COLUMN summary; UPDATE memory_revisions SET snapshot_json=json_remove(snapshot_json,'$.pin_tier','$.summary')`); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		var raw string
		if err := s.db.QueryRow(`SELECT snapshot_json FROM memory_revisions WHERE memory_id=? AND revision=1`, row.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	original := snapshot()
	for range 2 {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		var err error
		s, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		var version, partial int
		if err = s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != initialVersion {
			t.Fatal(version, err)
		}
		if err = s.db.QueryRow(`SELECT partial FROM pragma_index_list('memories') WHERE name='ix_memories_employee_core'`).Scan(&partial); err != nil || partial != 1 {
			t.Fatal(partial, err)
		}
		if snapshot() != original {
			t.Fatal("legacy snapshot changed")
		}
		prior, err := s.GetMemoryRevision(ctx, row.ID, 1)
		if err != nil || prior.Summary != "" || prior.PinTier != "" {
			t.Fatal(prior, err)
		}
		m, err := s.GetMemory(ctx, row.ID)
		if err != nil || m.Revision != 1 || m.AccessCount != 7 || m.HelpfulCount != 2 || m.PinTier != "" || m.Summary != "" {
			t.Fatal(m, err)
		}
		coreRows, err := s.CoreProjectMemories(ctx, row.ProjectID)
		if err != nil || !hasMemory(coreRows, row.ID) {
			t.Fatal(coreRows, err)
		}
		hits, err := s.SearchMemories(ctx, row.Scope, row.ProjectID, row.Content, 5)
		if err != nil || !hasMemory(hits, row.ID) {
			t.Fatal(hits, err)
		}
		if _, err = s.db.Exec(`UPDATE memories SET pin_tier='title' WHERE id=?`, row.ID); err == nil {
			t.Fatal("project pin accepted")
		}
		if _, err = s.db.Exec(`UPDATE memories SET summary=? WHERE id=?`, strings.Repeat("字", 121), row.ID); err == nil {
			t.Fatal("oversize accepted")
		}
	}
}
