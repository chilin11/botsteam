package store

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"botsteam/internal/core"
)

func TestTaskSnapshotMatchesIndividualMetadata(t *testing.T) {
	s, _ := attachmentStore(t)
	ctx := context.Background()
	const project = "proj_botsteam"
	scope := core.AttachmentScope{ProjectID: project, Channel: core.ChannelProject}
	var ids []string
	for _, name := range []string{"z.txt", "a.txt"} {
		a, err := s.CreateAttachment(ctx, scope, name, []byte(name))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.ID)
	}
	root := attachmentTask(ids...)
	root.Loop = &core.LoopConfig{MaxRounds: 3, Criteria: "done"}
	if err := s.CreateTask(ctx, root); err != nil {
		t.Fatal(err)
	}
	child := attachmentTask()
	child.ParentID = root.ID
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InterruptControl(ctx, child.ID, "", "stop"); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListConversationTasks(ctx, project, root.ConversationID)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		one, err := s.GetTask(ctx, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(row, *one) {
			t.Fatalf("batch differs from single: %+v vs %+v", row, one)
		}
	}
}

// A hot Store-only comparison: native SQLite, full event payload scan and real
// 200-row pages. Not an end-to-end browser latency benchmark.
func BenchmarkHistoryReplayScope(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "history.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	const project = "proj_botsteam"
	var selected string
	for i := 0; i < 8; i++ {
		c, err := s.CreateConversation(ctx, project, fmt.Sprintf("chat-%d", i))
		if err != nil {
			b.Fatal(err)
		}
		n := 11500
		if i == 0 {
			selected = c.ID
			n = 650
		}
		task := &core.Task{ID: fmt.Sprintf("t%d", i), ProjectID: project, ConversationID: c.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "history"}
		if err = s.CreateTask(ctx, task); err != nil {
			b.Fatal(err)
		}
		if _, err = s.db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?) INSERT INTO events(task_id,run_id,type,payload,created_at) SELECT ?,'run','text_delta',printf('%0160d',i),CURRENT_TIMESTAMP FROM n`, n, task.ID); err != nil {
			b.Fatal(err)
		}
	}
	for _, scope := range []struct {
		name, id string
		want     int
	}{{"project", "", 81150}, {"conversation", selected, 650}} {
		b.Run(scope.name, func(b *testing.B) {
			for b.Loop() {
				var cursor int64
				count := 0
				for {
					events, err := s.ListConversationEvents(ctx, project, scope.id, cursor, 200)
					if err != nil {
						b.Fatal(err)
					}
					count += len(events)
					if len(events) < 200 {
						break
					}
					cursor = events[len(events)-1].ID
				}
				if count != scope.want {
					b.Fatal(count)
				}
			}
			b.ReportMetric(float64(scope.want), "events/op")
		})
	}
}
