package store

import (
	"database/sql"
	"errors"
	"testing"

	"botsteam/internal/core"
)

func TestMobileSnapshotSkippedLargeEventDoesNotConsumeBudget(t *testing.T) {
	s, m, root := mobileFixture(t)
	ctx := t.Context()
	historySQL(t, s, `UPDATE tasks SET created_at='2020-01-01 00:00:00' WHERE id=?`, root.ID)
	second := attachmentTask()
	second.ConversationID = m.ConversationID
	if err := s.CreateTask(ctx, second); err != nil {
		t.Fatal(err)
	}
	historySQL(t, s, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,'run','text_delta',zeroblob(48<<20),CURRENT_TIMESTAMP)`, root.ID)
	terminal, err := s.RecordEvent(ctx, second.ID, "run2", "task_completed", "done")
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.ReadMobileSync(ctx, m, MobileSyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Required) != 2 || snap.Required[0].RootID != root.ID {
		t.Fatalf("expected oversized turn first: %+v", snap.Required)
	}
	if gaps := snap.Gaps[root.ID]; len(gaps) != 1 || gaps[0].Reason != "snapshot_limit" || gaps[0].FirstID != terminal.ID-1 || gaps[0].LastID != terminal.ID-1 {
		t.Fatal(gaps)
	}
	if len(snap.Gaps[second.ID]) != 0 || len(snap.Events[second.ID]) != 1 || snap.Events[second.ID][0].ID != terminal.ID {
		t.Fatal("later terminal event lost")
	}
}

func TestMobileDirectorylessRejectsMismatchedEmployee(t *testing.T) {
	s, p, _ := directStore(t)
	ctx := t.Context()
	m := MobileScope{ProjectID: p.ID, Channel: core.ChannelDirect, DirectEmployeeID: "bot_reviewer"}
	if _, err := s.ReadMobileSync(ctx, m, MobileSyncOptions{}); !errors.Is(err, ErrMobileScope) {
		t.Fatal(err)
	}
	if _, err := s.MobileBoundary(ctx, m, "", 0); !errors.Is(err, ErrMobileScope) {
		t.Fatal(err)
	}
	m.DirectEmployeeID = p.DefaultEmployeeID
	if _, err := s.ReadMobileSync(ctx, m, MobileSyncOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestMobileSiblingScopeIsolation(t *testing.T) {
	for _, kind := range []string{"fork", "loop"} {
		t.Run(kind, func(t *testing.T) {
			s, _ := attachmentStore(t)
			ctx := t.Context()
			create := func(name string) *core.Task {
				task := attachmentTask()
				c, err := s.CreateConversation(ctx, task.ProjectID, name)
				if err != nil {
					t.Fatal(err)
				}
				task.ConversationID = c.ID
				if err = s.CreateTask(ctx, task); err != nil {
					t.Fatal(err)
				}
				if kind == "fork" {
					historySQL(t, s, `INSERT INTO conversation_forks(conversation_id,employee_id,source_task_id,source_event_id,source_conversation_id,request_id,seed_directory,seed_session_id,seed_sha256) VALUES(?,?,'shared-source',1,'source-chat',?,'seed','session','digest')`, c.ID, task.AssignedEmployeeID, name)
				} else {
					historySQL(t, s, `INSERT INTO loop_jobs(id,project_id,conversation_id,config_json,status,attention_task_id,next_run_at,created_at,updated_at,revision) VALUES(?,?,?,'{}','paused',?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,1)`, name, c.ProjectID, c.ID, task.ID)
				}
				return task
			}
			a, b := create("a"), create("b")
			m := MobileScope{ProjectID: a.ProjectID, ConversationID: a.ConversationID, Channel: core.ChannelProject}
			inside, err := s.RecordEvent(ctx, a.ID, "run-a", "text_delta", "ok")
			if err != nil {
				t.Fatal(err)
			}
			outside, err := s.RecordEvent(ctx, b.ID, "run-b", "thinking_delta", "private")
			if err != nil {
				t.Fatal(err)
			}
			snap, err := s.ReadMobileSync(ctx, m, MobileSyncOptions{Pending: map[string][]string{b.ID: {"approval"}}})
			if err != nil {
				t.Fatal(err)
			}
			if len(snap.Tasks) != 1 || snap.Tasks[0].ID != a.ID || len(snap.Required) != 1 || snap.Required[0].RootID != a.ID || len(snap.Events[b.ID]) != 0 || snap.ThroughEventID != outside.ID {
				t.Fatal("sibling entered window or pinned roots")
			}
			if _, err = s.ReadMobileSync(ctx, m, MobileSyncOptions{TaskPageOptions: TaskPageOptions{AroundTaskID: b.ID}}); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal(err)
			}
			batch, err := s.MobileEvents(ctx, m, snap.HistoryEpoch, 0, outside.ID)
			if err != nil || len(batch.Events) != 1 || batch.Events[0].ID != inside.ID || batch.After != outside.ID {
				t.Fatal(batch, err)
			}
			if _, err = s.MobileThinking(ctx, m, MobileThinkingRange{TaskID: b.ID, RunID: outside.RunID, First: outside.ID, Last: outside.ID, HistoryEpoch: snap.HistoryEpoch}); !errors.Is(err, ErrThinkingUnavailable) {
				t.Fatal(err)
			}
		})
	}
}
