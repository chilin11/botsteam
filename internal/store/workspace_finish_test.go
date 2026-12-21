package store

import (
	"botsteam/internal/core"
	"errors"
	"path/filepath"
	"testing"
)

func TestWorkspaceCreationFenceCompetition(t *testing.T) {
	s, b, path := executionFixture(t)
	ctx := t.Context()
	other, err := Open(path)
	execOK(t, err)
	defer other.Close()
	type result struct {
		binding core.ExecutionBinding
		err     error
	}
	ch := make(chan result, 2)
	start := make(chan struct{})
	for k, db := range map[string]*Store{"first": s, "second": other} {
		c, err := s.CreateConversation(ctx, b.ProjectID, k)
		execOK(t, err)
		x := b
		x.ID = "wb_" + k
		x.ConversationID = c.ID
		x.Scope = k
		x.CanonicalRoot = filepath.Join(filepath.Dir(b.CanonicalRoot), k)
		go func() {
			<-start
			created, _, err := db.ReserveWorkspaceCreation(ctx, x, ExecutionOperation{ID: "op_" + k, RequestID: k, Action: "create", ManifestJSON: "{}", RequestDigest: "digest"}, 0)
			ch <- result{created, err}
		}()
	}
	close(start)
	a, z := <-ch, <-ch
	if a.err != nil {
		a, z = z, a
	}
	execOK(t, a.err)
	if !errors.Is(z.err, ErrExecutionBusy) {
		t.Fatal(z.err)
	}
	live, err := s.LiveExecutionBindings(ctx)
	execOK(t, err)
	if len(live) != 2 {
		t.Fatal("lost creator left a binding", live)
	}
	task := &core.Task{ID: "racing", Title: "race", ConversationID: a.binding.ConversationID, ProjectID: b.ProjectID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect}
	if err = s.CreateTask(ctx, task); !errors.Is(err, ErrExecutionBusy) {
		t.Fatal("admitted shared task while creating", err)
	}
}
