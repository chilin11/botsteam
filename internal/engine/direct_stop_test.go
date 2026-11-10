package engine

import (
	"botsteam/internal/core"
	"context"
	"errors"
	"testing"
	"time"
)

func TestDirectStopMarksQueueBeforeCleanup(t *testing.T) {
	for _, channel := range []string{core.ChannelDirect, core.ChannelProject} {
		for _, cleanupErr := range []error{nil, errors.New("cleanup unknown")} {
			t.Run(map[bool]string{true: "cleanup_error", false: "success"}[cleanupErr != nil], func(t *testing.T) {
				e, s, parent, _ := planFixture(t)
				ctx := context.Background()
				a := &core.Task{ID: "direct-a", ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Channel: core.ChannelDirect, Mode: core.ModeDirect, Title: "A"}
				b := &core.Task{ID: "direct-b", ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Channel: core.ChannelDirect, Mode: core.ModeDirect, Title: "B"}
				if channel == core.ChannelProject {
					a.Channel, b.Channel = channel, channel
					conv, err := s.CreateConversation(ctx, parent.ProjectID, "single")
					if err != nil {
						t.Fatal(err)
					}
					a.ConversationID, b.ConversationID = conv.ID, conv.ID
					b.AssignedEmployeeID = "bot_reviewer"
				}
				for _, task := range []*core.Task{a, b} {
					if err := s.CreateTask(ctx, task); err != nil {
						t.Fatal(err)
					}
				}
				e.mu.Lock()
				j := e.newJobLocked(ctx, a)
				e.mu.Unlock()
				result := make(chan error, 1)
				go func() {
					_, err := e.StopDirect(ctx, DirectStopRequest{ProjectID: a.ProjectID, EmployeeID: a.AssignedEmployeeID, ConversationID: a.ConversationID})
					result <- err
				}()
				select {
				case <-j.ctx.Done():
				case <-time.After(3 * time.Second):
					t.Fatal("A not cancelled")
				}
				c, err := s.TaskControl(ctx, b.ID)
				if err != nil || !c.UserInterrupted {
					t.Fatalf("B not durably stopped: %+v %v", c, err)
				}
				latest, _ := s.GetTask(ctx, b.ID)
				if latest.Status != core.TaskCancelled {
					t.Fatalf("B status %s", latest.Status)
				}
				if run, _ := s.GetLatestRunByTask(ctx, b.ID); run != nil {
					t.Fatal("B started")
				}
				select {
				case <-result:
					t.Fatal("returned before cleanup barrier")
				default:
				}
				e.mu.Lock()
				j.err = cleanupErr
				delete(e.jobs, a.ID)
				close(j.done)
				e.mu.Unlock()
				select {
				case err = <-result:
					if !errors.Is(err, cleanupErr) {
						t.Fatal(err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("stop stuck")
				}
				if control, _ := s.TaskControl(ctx, parent.ID); control.UserInterrupted {
					t.Fatal("team affected")
				}
			})
		}
	}
}

func TestDirectStopScopeIsolation(t *testing.T) {
	for _, conversation := range []string{"", "single"} {
		t.Run("scope-"+conversation, func(t *testing.T) {
			e, s, parent, _ := planFixture(t)
			ctx := context.Background()
			convs := map[string]string{"": ""}
			for _, name := range []string{"single", "different", "loop-conv", "team-conv"} {
				c, err := s.CreateConversation(ctx, parent.ProjectID, name)
				if err != nil {
					t.Fatal(err)
				}
				convs[name] = c.ID
			}
			makeTask := func(id, bot, conv, channel string) *core.Task {
				return &core.Task{ID: id, ProjectID: parent.ProjectID, AssignedEmployeeID: bot, ConversationID: convs[conv], Channel: channel, Mode: core.ModeDirect, Title: id}
			}
			target := makeTask("target", "bot_frontend", conversation, core.ChannelDirect)
			otherBot := makeTask("other-bot", "bot_reviewer", conversation, core.ChannelDirect)
			if conversation != "" {
				target.Channel, otherBot.Channel = core.ChannelProject, core.ChannelProject
			}
			otherConv := makeTask("other-conv", "bot_frontend", "different", core.ChannelProject)
			child := makeTask("child", "bot_frontend", conversation, core.ChannelProject)
			child.ParentID = parent.ID
			loop := makeTask("loop", "bot_frontend", "loop-conv", core.ChannelDirect)
			loop.Loop = &core.LoopConfig{Criteria: "done", MaxRounds: 1}
			leader := makeTask("leader", "bot_frontend", "team-conv", core.ChannelProject)
			leader.Mode = core.ModeLeader
			for _, task := range []*core.Task{target, otherBot, otherConv, child, loop, leader} {
				if err := s.CreateTask(ctx, task); err != nil {
					t.Fatal(err)
				}
			}
			ids, err := e.StopDirect(ctx, DirectStopRequest{ProjectID: parent.ProjectID, EmployeeID: "bot_frontend", ConversationID: convs[conversation]})
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if conversation != "" {
				want = 2
			}
			if len(ids) != want {
				t.Fatalf("ids %v", ids)
			}
			for _, task := range []*core.Task{otherConv, child, loop, leader} {
				c, _ := s.TaskControl(ctx, task.ID)
				if c.UserInterrupted {
					t.Fatalf("excluded %s interrupted", task.ID)
				}
			}
			c, _ := s.TaskControl(ctx, otherBot.ID)
			if c.UserInterrupted != (conversation != "") {
				t.Fatal("Bot scope mismatch")
			}
		})
	}
}

func TestDirectStopRejectsMixedConversation(t *testing.T) {
	for _, kind := range []string{"leader", "loop"} {
		t.Run(kind, func(t *testing.T) {
			e, s, parent, _ := planFixture(t)
			ctx := context.Background()
			a := &core.Task{ID: "single", ProjectID: parent.ProjectID, ConversationID: "mixed", AssignedEmployeeID: "bot_frontend", Channel: core.ChannelProject, Mode: core.ModeDirect, Title: "single"}
			conv, err := s.CreateConversation(ctx, parent.ProjectID, "mixed")
			if err != nil {
				t.Fatal(err)
			}
			a.ConversationID = conv.ID
			mixed := *a
			mixed.ID = "mixed"
			if kind == "leader" {
				mixed.Mode = core.ModeLeader
			} else {
				mixed.Loop = &core.LoopConfig{Criteria: "done", MaxRounds: 1}
			}
			for _, task := range []*core.Task{a, &mixed} {
				if err := s.CreateTask(ctx, task); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := e.StopDirect(ctx, DirectStopRequest{ProjectID: a.ProjectID, EmployeeID: a.AssignedEmployeeID, ConversationID: a.ConversationID}); err == nil {
				t.Fatal("mixed scope accepted")
			}
			c, _ := s.TaskControl(ctx, a.ID)
			if c.UserInterrupted {
				t.Fatal("partial stop on rejected scope")
			}
		})
	}
}
