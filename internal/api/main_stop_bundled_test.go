package api_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
)

// Real shipped Pi, isolated database and loopback provider: Stop must end only
// the current execution, not replace the main chat or discard its user history.
func TestBundledMainChatSurvivesStopAndNewTask(t *testing.T) {
	for _, tc := range []struct {
		name, bot, channel string
		mode               core.ExecutionMode
	}{
		{"team", "bot_leader", core.ChannelProject, core.ModeLeader},
		{"project_bot", "bot_frontend", core.ChannelProject, core.ModeDirect},
		{"standalone_bot", "bot_frontend", core.ChannelDirect, core.ModeDirect},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan string, 8)
			f := newScheduledFixture(t, func(body scheduledModelRequest, n int) scheduledReply {
				raw, _ := json.Marshal(body)
				requests <- string(raw)
				if n == 2 {
					return scheduledReply{Tool: "ask_user", Args: map[string]any{"question": "Wait here so this task can be stopped?", "options": []any{map[string]string{"label": "Continue"}, map[string]string{"label": "Cancel"}}}}
				}
				return scheduledReply{Text: fmt.Sprintf("remembered-answer-%d", n)}
			})
			conversation := ""
			if tc.channel == core.ChannelProject {
				conv, err := f.db.CreateConversation(f.ctx, "proj_botsteam", "persistent main chat")
				if err != nil {
					t.Fatal(err)
				}
				conversation = conv.ID
			}
			submit := func(text string) *core.Task {
				t.Helper()
				task, err := f.eng.SubmitTask(f.ctx, engine.SubmitTaskRequest{ProjectID: "proj_botsteam", ConversationID: conversation, Channel: tc.channel, AssignedEmployeeID: tc.bot, Mode: tc.mode, Title: text, Description: text})
				if err != nil {
					t.Fatal(err)
				}
				return task
			}
			wait := func(taskID string, status core.TaskStatus) {
				t.Helper()
				deadline := time.Now().Add(15 * time.Second)
				for time.Now().Before(deadline) {
					current, err := f.db.GetTask(f.ctx, taskID)
					if err != nil {
						t.Fatal(err)
					}
					_, jobs, _ := f.eng.RuntimeActivity()
					if current.Status == status && jobs == 0 {
						return
					}
					if current.Status == core.TaskFailed {
						t.Fatalf("fixture task failed: %+v", current)
					}
					time.Sleep(20 * time.Millisecond)
				}
				t.Fatal("fixture task did not settle")
			}
			history := func() string {
				t.Helper()
				files, err := filepath.Glob(filepath.Join(filepath.Dir(f.root), "sessions", "*", "*.jsonl"))
				if err != nil || len(files) != 1 {
					t.Fatalf("expected one durable main history, files=%v err=%v", files, err)
				}
				return files[0]
			}
			first := submit("original main conversation request")
			wait(first.ID, core.TaskCompleted)
			originalHistory := history()
			<-requests
			stopped := submit("work deliberately stopped by the user")
			deadline := time.Now().Add(15 * time.Second)
			for len(f.eng.PendingQuestions("proj_botsteam")) == 0 && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if len(f.eng.PendingQuestions("proj_botsteam")) != 1 {
				t.Fatal("the real Pi did not reach its cancellable tool wait")
			}
			<-requests
			var err error
			if tc.mode == core.ModeLeader {
				_, err = f.eng.StopConversation(f.ctx, "proj_botsteam", conversation)
			} else {
				_, err = f.eng.StopDirect(f.ctx, engine.DirectStopRequest{ProjectID: "proj_botsteam", EmployeeID: tc.bot, ConversationID: conversation})
			}
			if err != nil {
				t.Fatal(err)
			}
			wait(stopped.ID, core.TaskCancelled)
			next := submit("new work after stop in the same main chat")
			wait(next.ID, core.TaskCompleted)
			if history() != originalHistory {
				t.Fatal("Stop replaced the main Pi session file")
			}
			body := <-requests
			for _, want := range []string{"original main conversation request", "remembered-answer-1", "work deliberately stopped by the user", "new work after stop in the same main chat"} {
				if !strings.Contains(body, want) {
					t.Fatalf("next native model request lost %q", want)
				}
			}
			events, err := f.db.ListEvents(f.ctx, next.ID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			resumed := false
			for _, event := range events {
				if event.Type == "session_context" {
					var data struct{ Mode, Reason, Baseline string }
					if json.Unmarshal([]byte(event.Payload), &data) == nil && data.Mode == "resume" && data.Reason == "same_conversation" && data.Baseline == "known" {
						resumed = true
					}
				}
			}
			if !resumed || f.requests.Load() != 3 {
				t.Fatalf("expected native resume with known baseline and no replay, resumed=%v requests=%d", resumed, f.requests.Load())
			}
			if _, err = os.Stat(originalHistory); err != nil {
				t.Fatal(err)
			}
		})
	}
}
