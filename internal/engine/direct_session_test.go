package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestDirectorylessRebaseOnlyChangesSessionHeader(t *testing.T) {
	file := filepath.Join(t.TempDir(), "chat.jsonl")
	tail := []byte("{\"type\":\"message\", \"keep\": \"exact bytes\"}\n{\"type\":\"message\",\"unicode\":\"中文\"}\n")
	original := append([]byte("{\"type\":\"session\",\"id\":\"stable-id\",\"version\":3,\"cwd\":\"/removed/private/cwd\"}\n"), tail...)
	if err := os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := rebaseDirectorylessSession(file, root); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitN(raw, []byte("\n"), 2)
	var header struct {
		ID, Type, Cwd string
		Version       int
	}
	if json.Unmarshal(lines[0], &header) != nil || header.ID != "stable-id" || header.Type != "session" || header.Version != 3 || header.Cwd != root || !bytes.Equal(lines[1], tail) {
		t.Fatalf("rebase changed history: %s", raw)
	}
	if err := os.WriteFile(file, []byte("{\"type\":\"message\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rebaseDirectorylessSession(file, root); err == nil {
		t.Fatal("invalid session identity accepted")
	}
}

func TestDirectorylessSubmitAndAttachAreSerialized(t *testing.T) {
	for i := 0; i < 8; i++ {
		t.Run(core.NewID("race"), func(t *testing.T) {
			ctx := context.Background()
			s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			configureTestRoster(t, s)
			p, err := s.ResolveDirectorylessProject(ctx, "bot_frontend")
			if err != nil {
				t.Fatal(err)
			}
			target := &core.Project{ID: "target", RootPath: t.TempDir(), Mode: core.ModeDirect}
			if err = s.UpsertProject(ctx, target); err != nil {
				t.Fatal(err)
			}
			e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", MaxConcurrentRuns: 1})
			defer e.Close(ctx)
			e.sem <- struct{}{} // keep the run queued; no subprocess/model call
			start := make(chan struct{})
			sent := make(chan error, 1)
			type attachment struct {
				result *store.DirectAttachment
				err    error
			}
			attached := make(chan attachment, 1)
			go func() {
				<-start
				_, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: p.ID, AssignedEmployeeID: p.DefaultEmployeeID, Channel: core.ChannelDirect, Title: "Concurrent send"})
				sent <- err
			}()
			go func() {
				<-start
				result, err := e.AttachDirectorylessChat(ctx, p.DefaultEmployeeID, target.ID)
				attached <- attachment{result, err}
			}()
			close(start)
			if err = <-sent; err != nil {
				t.Fatal(err)
			}
			moved := <-attached
			if moved.err != nil && !errors.Is(moved.err, store.ErrDirectActive) {
				t.Fatalf("unexpected race error: %v", moved.err)
			}
			sourceRows, _ := s.ListTasksByProject(ctx, p.ID)
			targetRows, _ := s.ListTasksByProject(ctx, target.ID)
			if len(sourceRows)+len(targetRows) != 1 {
				t.Fatal("concurrent send was lost or duplicated")
			}
			if moved.err != nil && len(targetRows) != 0 {
				t.Fatal("conflicting attach partially moved history")
			}
			if len(targetRows) != 0 && (moved.result == nil || targetRows[0].ConversationID != moved.result.ConversationID || targetRows[0].Channel != core.ChannelProject || !store.Terminal(targetRows[0].Status)) {
				t.Fatal("attach moved live/unbound work")
			}
			if len(sourceRows) != 0 && sourceRows[0].Channel != core.ChannelDirect {
				t.Fatal("concurrent send got a project channel in a rootless chat")
			}
		})
	}
}
