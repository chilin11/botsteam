package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestMissingInlineAttachmentDoesNotPoisonNextProjectTurn(t *testing.T) {
	ctx := context.Background()
	e, db := offlineEngine(t, nil)
	e.opts.SessionDir = t.TempDir()
	p, err := db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	c, err := db.CreateConversation(ctx, p.ID, "recovery")
	if err != nil {
		t.Fatal(err)
	}
	a, err := db.CreateAttachment(ctx, core.AttachmentScope{ProjectID: p.ID, ConversationID: c.ID, Channel: core.ChannelProject}, "note.txt", []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(p.RootPath, "state.db.attachments", a.ID)); err != nil {
		t.Fatal(err)
	}
	req := SubmitTaskRequest{ProjectID: p.ID, ConversationID: c.ID, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend", Title: "read attachment", AttachmentIDs: []string{a.ID}}
	first, err := e.SubmitTask(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	failed := awaitTask(t, db, first.ID)
	if failed.Status != core.TaskFailed || !strings.Contains(failed.ResultSummary, "task attachments") {
		t.Fatalf("unexpected first outcome: %+v", failed)
	}
	if sent, err := db.TaskSentPrompt(ctx, first.ID); err != nil || sent {
		t.Fatalf("unsent prompt recorded: %v, %v", sent, err)
	}
	req.AttachmentIDs, req.Title = nil, "plain follow-up"
	next, err := e.SubmitTask(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitTask(t, db, next.ID); got.Status != core.TaskCompleted {
		t.Fatalf("follow-up: %+v", got)
	}
	if sent, err := db.TaskSentPrompt(ctx, next.ID); err != nil || !sent {
		t.Fatalf("actual prompt not recorded: %v, %v", sent, err)
	}
}
