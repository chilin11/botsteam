package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// A member's one-sentence headline persists with its handoff, survives a
// restart, is bounded, and an existing database gains the column in place.
func TestHandoffHeadlinePersistsAndMigratesLegacyDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "headline.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"legacy", "member", "toolong"} {
		if err := s.CreateTask(ctx, &core.Task{ID: id, ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveHandoff(ctx, &core.HandoffContract{SourceTaskID: "legacy", SourceEmployeeID: "bot_frontend", Summary: "old delivery"}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// Simulate a database written before the column existed.
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`ALTER TABLE handoffs DROP COLUMN headline`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	if s, err = store.Open(path); err != nil {
		t.Fatal(err)
	}
	legacy, err := s.GetTask(ctx, "legacy")
	if err != nil || legacy.Handoff == nil || legacy.Handoff.Summary != "old delivery" || legacy.Handoff.Headline != "" {
		t.Fatalf("legacy handoff after migration: %+v %v", legacy, err)
	}
	h := &core.HandoffContract{SourceTaskID: "member", SourceEmployeeID: "bot_frontend", Summary: "已加校验。\n\n详细说明……", Headline: "已加 max_rows 校验，超限返回 422"}
	if err := s.FinalizeTaskWithReply(ctx, "member", "", core.TaskCompleted, core.RunSettled, h.Summary, "", h, h.Summary); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{strings.Repeat("长", 121), "two\nlines"} {
		if err := s.SaveHandoff(ctx, &core.HandoffContract{SourceTaskID: "toolong", SourceEmployeeID: "bot_frontend", Summary: "x", Headline: bad}); err == nil {
			t.Fatalf("invalid headline accepted: %q", bad)
		}
	}
	if err := s.SaveHandoff(ctx, &core.HandoffContract{SourceTaskID: "toolong", SourceEmployeeID: "bot_frontend", Summary: "x", Headline: strings.Repeat("长", 120)}); err != nil {
		t.Fatalf("120-rune headline rejected: %v", err)
	}
	s.Close()

	if s, err = store.Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	member, err := s.GetTask(ctx, "member")
	if err != nil || member.Handoff == nil || member.Handoff.Headline != "已加 max_rows 校验，超限返回 422" {
		t.Fatalf("headline lost on restart: %+v %v", member.Handoff, err)
	}
}
