package store_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestDependencyReadsSeparateWaitAndDelivery(t *testing.T) {
	ctx := t.Context()
	s, err := store.Open(filepath.Join(t.TempDir(), "batch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	create := func(id, parent string) *core.Task {
		t.Helper()
		task := &core.Task{ID: id, ParentID: parent, ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Title: id, Mode: core.ModeDirect, Description: "private brief"}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		return task
	}
	root := create("root", "")
	consumer := create("consumer", root.ID)
	const count = 8
	for i := range count {
		d := create(fmt.Sprintf("dep%d", i), root.ID)
		consumer.DependencyTaskIDs = append([]string{d.ID}, consumer.DependencyTaskIDs...)
		if i == count-1 {
			continue
		}
		h := &core.HandoffContract{SourceEmployeeID: d.AssignedEmployeeID, Summary: "summary", TestEvidence: "reported"}
		if err := s.FinalizeTaskWithReply(ctx, d.ID, "", core.TaskCompleted, core.RunSettled, "done", "", h, strings.Repeat(d.ID, 6000)); err != nil {
			t.Fatal(err)
		}
	}
	states, err := s.DependencyStates(ctx, consumer)
	if err != nil || len(states) != count {
		t.Fatal(err, states)
	}
	for i, d := range states {
		if d.ID != consumer.DependencyTaskIDs[i] || d.Control == nil || d.Handoff != nil || d.ResultSummary != "" || d.Description != "" || d.Attachments != nil {
			t.Fatalf("unexpected wait projection: %+v", d)
		}
	}
	if _, _, err = s.DependencyDeliveries(ctx, consumer, true); err == nil {
		t.Fatal("nonterminal source admitted")
	}
	if err := s.FinalizeTask(ctx, "dep7", "", core.TaskCompleted, core.RunSettled, "summary only", "", nil); err != nil {
		t.Fatal(err)
	}
	deps, replies, err := s.DependencyDeliveries(ctx, consumer, true)
	if err != nil || len(deps) != count || deps[1].Handoff.TestEvidence != "reported" || replies["dep7"].Text != "" || replies["dep1"].Text != strings.Repeat("dep1", 6000) || replies["dep1"].EventID == 0 {
		t.Fatal("batch lost reply, metadata or order", err)
	}
	if _, r, err := s.DependencyDeliveries(ctx, consumer, false); err != nil || r != nil {
		t.Fatal("review preflight loaded replies", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.DependencyStates(cancelled, consumer); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	other := create("other", "")
	create("foreign", other.ID)
	consumer.DependencyTaskIDs = []string{"foreign"}
	if _, err := s.DependencyStates(ctx, consumer); err == nil {
		t.Fatal("foreign dependency admitted")
	}
	if _, _, err := s.DependencyDeliveries(ctx, consumer, true); err == nil {
		t.Fatal("foreign delivery admitted")
	}
}
