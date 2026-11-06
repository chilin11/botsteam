package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestDirectFollowupsWaitInOrderThroughCancellationAndCleanup(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline"})
	defer e.Close(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p, err := s.ResolveDirectorylessProject(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	makeTask := func(id string, order int) *core.Task {
		task := &core.Task{ID: id, ProjectID: p.ID, AssignedEmployeeID: p.DefaultEmployeeID, Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: id, CreatedAt: time.Now().UTC().Add(time.Duration(order) * time.Second)}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		return task
	}
	first, middle, last := makeTask("first", -3), makeTask("middle", -2), makeTask("last", -1)
	ready := make(chan struct{}, 4)
	waiting := func() {
		select {
		case ready <- struct{}{}:
		default:
		}
	}
	result := make(chan error, 1)
	go func() { result <- e.waitDirectTurn(ctx, last, waiting) }()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("not queued")
	}
	// A cancelled middle message must not allow the last message to pass first.
	if err := s.UpdateTaskStatus(ctx, middle.ID, core.TaskCancelled); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.signalLocked()
	e.mu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("did not recheck queue")
	}
	select {
	case err := <-result:
		t.Fatalf("passed active first turn: %v", err)
	default:
	}
	// Terminal storage is not sufficient while the real run is still cleaning up.
	e.mu.Lock()
	e.jobs[first.ID] = &job{projectID: p.ID, runID: "cleaning-up"}
	e.mu.Unlock()
	defer func() { e.mu.Lock(); delete(e.jobs, first.ID); e.signalLocked(); e.mu.Unlock() }()
	if err := s.UpdateTaskStatus(ctx, first.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.signalLocked()
	e.mu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("did not wait for cleanup")
	}
	select {
	case err := <-result:
		t.Fatalf("passed unfinished cleanup: %v", err)
	default:
	}
	e.mu.Lock()
	delete(e.jobs, first.ID)
	e.signalLocked()
	e.mu.Unlock()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("queue did not drain")
	}
	// Cancellation of a queued request settles independently, without stopping first.
	makeTask("blocking-before-last", -4)
	queued, stop := context.WithCancel(ctx)
	go func() { result <- e.waitDirectTurn(queued, last, waiting) }()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("not queued for cancellation")
	}
	stop()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("cancel blocked")
	}
}

func TestDirectFollowupOrderIsScopedToConversation(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	p := &core.Project{ID: "workspace", RootPath: t.TempDir(), Mode: core.ModeLeader}
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	c1, err := s.CreateConversation(ctx, p.ID, "First thread")
	if err != nil {
		t.Fatal(err)
	}
	c2, err := s.CreateConversation(ctx, p.ID, "Second thread")
	if err != nil {
		t.Fatal(err)
	}
	makeTask := func(id, channel, conv, bot string, order int) *core.Task {
		task := &core.Task{ID: id, ProjectID: p.ID, AssignedEmployeeID: bot, Mode: core.ModeDirect, Channel: channel, ConversationID: conv, Title: id, CreatedAt: time.Now().UTC().Add(time.Duration(order) * time.Second)}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		return task
	}
	makeTask("other-thread", core.ChannelProject, c2.ID, "bot_frontend", -5)
	makeTask("other-bot", core.ChannelDirect, "", "bot_reviewer", -4)
	prior := makeTask("prior", core.ChannelProject, c1.ID, "bot_frontend", -3)
	current := makeTask("current", core.ChannelProject, c1.ID, "bot_frontend", -2)
	ids, err := s.EarlierDirectTurns(ctx, current, nil)
	if err != nil || len(ids) != 1 || ids[0] != prior.ID {
		t.Fatalf("queue scope: %v %v", ids, err)
	}
	legacy := makeTask("own-legacy", core.ChannelDirect, "", "bot_frontend", -1)
	ids, err = s.EarlierDirectTurns(ctx, legacy, nil)
	if err != nil || len(ids) != 0 {
		t.Fatalf("legacy scope: %v %v", ids, err)
	}
}

func TestProjectDirectTurnWaitsForEarlierTeamAndCleanup(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := &core.Project{ID: "workspace", RootPath: t.TempDir(), Mode: core.ModeLeader}
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	c, err := s.CreateConversation(ctx, p.ID, "handover")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateConversation(ctx, p.ID, "other")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(-time.Minute)
	create := func(id, conv string, mode core.ExecutionMode, bot string, offset time.Duration) *core.Task {
		task := &core.Task{ID: id, ProjectID: p.ID, ConversationID: conv, AssignedEmployeeID: bot, Mode: mode, Channel: core.ChannelProject, Title: id, CreatedAt: base.Add(offset)}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		return task
	}
	team := create("team", c.ID, core.ModeLeader, "bot_leader", 0)
	create("other-team", other.ID, core.ModeLeader, "bot_leader", time.Second)
	next := create("next", c.ID, core.ModeDirect, "bot_frontend", 2*time.Second)
	assertPrior := func(live []string, want bool) {
		t.Helper()
		ids, err := s.EarlierDirectTurns(ctx, next, live)
		if err != nil || (want && (len(ids) != 1 || ids[0] != team.ID)) || (!want && len(ids) != 0) {
			t.Fatalf("prior=%v err=%v want team=%v", ids, err, want)
		}
	}
	assertPrior(nil, true)
	if err := s.UpdateTaskStatus(ctx, team.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	assertPrior([]string{team.ID}, true)
	assertPrior(nil, false)
}
