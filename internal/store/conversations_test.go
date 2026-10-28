package store_test

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestConversationChannelMigrationPreservesHistoryAndWorkspace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	legacy := &core.Task{ID: "legacy", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Legacy project conversation"}
	if err = s.CreateTask(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	p, _ := s.GetProject(ctx, legacy.ProjectID)
	s.Close()
	old, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = old.Exec(`ALTER TABLE tasks DROP COLUMN channel`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	s, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	restored, err := s.GetTask(ctx, legacy.ID)
	if err != nil || restored.Channel != core.ChannelProject || restored.Title != legacy.Title {
		t.Fatal(restored, err)
	}
	after, _ := s.GetProject(ctx, p.ID)
	if after.RootPath != p.RootPath {
		t.Fatal("migration rebound workspace")
	}
	direct := &core.Task{ID: "direct", ProjectID: p.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "Direct chat"}
	if err = s.CreateTask(ctx, direct); err != nil {
		t.Fatal(err)
	}
	saved, _ := s.GetTask(ctx, direct.ID)
	if saved.Channel != core.ChannelDirect {
		t.Fatal("direct channel lost")
	}
	for _, channel := range []string{"unknown", core.ChannelDirect} {
		bad := *direct
		bad.ID = core.NewID("bad")
		bad.Channel = channel
		bad.Mode = core.ModeLeader
		if err = s.CreateTask(ctx, &bad); err == nil {
			t.Fatal("invalid direct conversation accepted")
		}
	}
}
