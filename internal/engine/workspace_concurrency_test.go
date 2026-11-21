package engine

import (
	"context"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestDifferentConversationsReachExecutionInSameWorkspace(t *testing.T) {
	entered := make(chan string, 2)
	e, s := offlineEngine(t, func(ctx context.Context, task *core.Task, _ *core.Project, _ *core.Employee, _ string) (RunSetup, error) {
		entered <- task.ConversationID
		<-ctx.Done()
		return RunSetup{}, ctx.Err()
	})
	ctx := context.Background()
	for _, name := range []string{"first", "second"} {
		conv, err := s.CreateConversation(ctx, "proj_botsteam", name)
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", ConversationID: conv.ID, Title: name, Mode: core.ModeLeader, AssignedEmployeeID: "bot_leader"})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-entered:
			if got != conv.ID {
				t.Fatalf("wrong conversation entered: %s", got)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("conversation %s did not enter while the other was running", name)
		}
	}
}
