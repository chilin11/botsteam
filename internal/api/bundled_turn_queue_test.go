package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

// Exercise admission through the same authenticated POST as the composer. The
// offline model holds real prompts, not synthetic rows or a single global slot.
func TestBundledSubmitRootsDuringActiveConversation(t *testing.T) {
	for _, tc := range []struct {
		name, channel, bot string
		mode               core.ExecutionMode
	}{
		{"project-direct", core.ChannelProject, "bot_frontend", core.ModeDirect},
		{"standalone-direct", core.ChannelDirect, "bot_frontend", core.ModeDirect},
		{"leader", core.ChannelProject, "bot_leader", core.ModeLeader},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			firstPrompt, releaseFirst, releaseChild := make(chan struct{}), make(chan struct{}), make(chan struct{})
			f := newScheduledFixture(t, func(body scheduledModelRequest, n int) scheduledReply {
				system, _, _ := body.text()
				var gate chan struct{}
				switch {
				case n == 1:
					close(firstPrompt)
					gate = releaseFirst
				case tc.mode == core.ModeLeader && strings.Contains(system, "Selected role: bot_tester"):
					gate = releaseChild
				}
				if gate != nil {
					select {
					case <-gate:
					case <-ctx.Done():
					}
				}
				return scheduledReply{Text: "Fixture turn completed."}
			})
			project, conversation := "proj_botsteam", ""
			if tc.channel == core.ChannelDirect {
				p, err := f.db.ResolveDirectorylessProject(ctx, tc.bot)
				if err != nil {
					t.Fatal(err)
				}
				project = p.ID
			} else {
				c, err := f.db.CreateConversation(ctx, project, "queue fixture")
				if err != nil {
					t.Fatal(err)
				}
				conversation = c.ID
			}
			post := func(path string, body any) core.Task {
				t.Helper()
				data, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				r := httptest.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(data))
				r.Host, r.RemoteAddr = "127.0.0.1:8099", "127.0.0.1:12345"
				r.Header.Set("Authorization", "Bearer "+f.server.LoginToken())
				w := httptest.NewRecorder()
				f.server.ServeHTTP(w, r)
				var task core.Task
				if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &task) != nil || task.ID == "" {
					t.Fatalf("POST %s: %d %s", path, w.Code, w.Body.String())
				}
				return task
			}
			submit := func(title string) core.Task {
				t.Helper()
				return post("/api/tasks", engine.SubmitTaskRequest{ProjectID: project, ConversationID: conversation, AssignedEmployeeID: tc.bot, Channel: tc.channel, Mode: tc.mode, Title: title})
			}
			wait := func(id string, phase string) *core.Task {
				t.Helper()
				for {
					task, err := f.db.GetTask(ctx, id)
					if err != nil || task == nil {
						t.Fatalf("read %s: %v", id, err)
					}
					f.eng.TaskView(task)
					if (phase != "" && task.Phase == phase) || (phase == "" && task.Status == core.TaskCompleted) {
						return task
					}
					if store.Terminal(task.Status) || ctx.Err() != nil {
						t.Fatalf("%s: waiting for %q; got %s/%s: %s", id, phase, task.Status, task.Phase, task.ResultSummary)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			queued := func(root core.Task) {
				t.Helper()
				row := wait(root.ID, "conversation_queue")
				run, err := f.db.GetLatestRunByTask(ctx, row.ID)
				if err != nil || run != nil || row.Status != core.TaskPending || row.ParentID != "" || row.ConversationID != conversation || row.Channel != tc.channel || row.Title != root.Title {
					t.Fatalf("follow-up not persisted as an unstarted root: %+v, run=%v err=%v", row, run, err)
				}
			}

			first := submit("first root")
			select {
			case <-firstPrompt:
			case <-ctx.Done():
				t.Fatal("first prompt did not reach offline model")
			}
			second := submit("second root")
			queued(second)
			if tc.mode == core.ModeLeader {
				child := post("/api/tasks/"+first.ID+"/delegate", map[string]any{"assigned_employee_id": "bot_tester", "title": "verify fixture", "read_only": true})
				stored, err := f.db.GetTask(ctx, child.ID)
				if child.ParentID != first.ID || !child.ReadOnly || err != nil || stored == nil || !stored.ReadOnly {
					t.Fatalf("HTTP delegation lost parent or read-only scope: %+v / %+v / %v", child, stored, err)
				}
				close(releaseFirst)
				wait(first.ID, "waiting_children")
			}
			third := submit("third root")
			queued(third)
			queued(second)
			rows, err := f.db.ListConversationTasks(ctx, project, conversation)
			if err != nil {
				t.Fatal(err)
			}
			var roots []string
			for _, row := range rows {
				if row.ParentID == "" {
					roots = append(roots, row.ID)
				}
			}
			if !slices.Equal(roots, []string{first.ID, second.ID, third.ID}) {
				t.Fatalf("persisted roots out of submission order: %v", roots)
			}
			if tc.mode == core.ModeLeader {
				wait(first.ID, "waiting_children")
				close(releaseChild)
			} else {
				close(releaseFirst)
			}

			var previous *core.Task
			for _, root := range []core.Task{first, second, third} {
				row := wait(root.ID, "")
				run, err := f.db.GetLatestRunByTask(ctx, row.ID)
				if err != nil || run == nil || run.FinishedAt == nil {
					t.Fatalf("missing settled run for %s: %+v %v", row.ID, run, err)
				}
				if previous != nil && run.StartedAt.Before(previous.UpdatedAt) {
					t.Fatalf("%s started %v before %s settled %v", row.ID, run.StartedAt, previous.ID, previous.UpdatedAt)
				}
				previous = row
			}
		})
	}
}
