package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func storageFixture(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "maintenance.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func storageExec(t *testing.T, s *Store, q string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func storageTask(t *testing.T, s *Store, id, parent, status string, when time.Time) {
	t.Helper()
	storageExec(t, s, `INSERT INTO tasks(id,project_id,parent_id,title,assigned_employee_id,mode,status,created_at,updated_at) VALUES(?,'proj_botsteam',?,'fixture','bot_frontend','direct',?,?,?)`, id, parent, status, when, when)
	storageExec(t, s, `INSERT INTO runs(id,task_id,employee_id,model_id,thinking_level,status,input_prompt,started_at,finished_at) VALUES(?,?,'bot_frontend','','off','settled','',?,?)`, id, id, when, when)
}

func storageOutput() string {
	return `{"type":"tool_execution_end","toolName":"bash","toolCallId":"abc","isError":false,"exitCode":0,"summary":"` + strings.Repeat("中", 1900) + `done"}`
}

func TestStoragePolicy(t *testing.T) {
	s, path := storageFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	old := now.Add(-31 * 24 * time.Hour)
	week := now.Add(-8 * 24 * time.Hour)
	raw := storageOutput()
	for _, tc := range []struct {
		id, parent, status string
		at                 time.Time
	}{
		{"root", "", "completed", old}, {"child", "root", "completed", week}, {"new", "", "completed", week}, {"recent", "root", "completed", now}, {"active", "", "running", old}, {"pending", "", "pending", old}, {"failed", "", "failed", old}, {"open", "", "completed", old}, {"waiting", "pending", "completed", old}, {"bad", "", "completed", old},
	} {
		storageTask(t, s, tc.id, tc.parent, tc.status, tc.at)
		storageExec(t, s, insertEventSQL, tc.id, tc.id, "tool_execution_end", raw, tc.at)
	}
	storageExec(t, s, `UPDATE runs SET status='running',finished_at=NULL WHERE id='open'`)
	storageExec(t, s, `UPDATE runs SET status='failed' WHERE id='bad'`)
	for _, kind := range []string{"user_message", "assistant_message_end", "text_delta", "todo_update", "task_failed", "permission_pending", "compaction_summary", "turn_restored", "tool_execution_start"} {
		storageExec(t, s, insertEventSQL, "root", "root", kind, raw, old)
	}
	storageExec(t, s, insertEventSQL, "root", "root", "tool_execution_end", raw, now)
	for _, other := range []string{raw[:len(raw)-1], strings.Replace(raw, "false", "true", 1), strings.Replace(raw, "bash", "todo_write", 1), strings.Replace(raw, `"exitCode":0`, `"exitCode":1`, 1), strings.Replace(raw, `"exitCode":0`, `"outcomeUnconfirmed":true`, 1), strings.Replace(raw, strings.Repeat("中", 1900), "short", 1)} {
		storageExec(t, s, insertEventSQL, "root", "root", "tool_execution_end", other, old)
	}
	st, err := s.StorageStatus(ctx)
	if err != nil || st.AutoVacuum != "incremental" || st.AutoPrune || st.LastPrune != nil || st.DBBytes <= 0 || st.WALBytes <= 0 || st.PrunableCount != 2 {
		t.Fatalf("%+v %v", st, err)
	}
	result, err := s.PruneStorage(ctx)
	if err != nil || result.PrunedCount != 2 || result.SavedBytes != st.PrunableBytes || result.SavedBytes <= 0 {
		t.Fatalf("%+v %v", result, err)
	}
	events, err := s.ListEvents(ctx, "", 0, 100)
	if err != nil || len(events) != 26 {
		t.Fatal(len(events), err)
	}
	for i, e := range events {
		if i > 1 {
			if strings.Contains(e.Payload, "outputPruned") {
				t.Fatal(e.ID)
			}
			continue
		}
		var data struct {
			Summary, ToolCallID           string
			OutputPruned, OutputTruncated bool
		}
		if json.Unmarshal([]byte(e.Payload), &data) != nil || !data.OutputPruned || !data.OutputTruncated || data.ToolCallID != "abc" || data.Summary != strings.Repeat("中", 681)+"done" {
			t.Fatalf("trim mismatch %d %d", i, len(data.Summary))
		}
	}
	if err = s.SetAutoPrune(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	st, err = reopened.StorageStatus(ctx)
	if err != nil || !st.AutoPrune || st.PrunableCount != 0 || st.LastPrune == nil || *st.LastPrune != result {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestStorageBatchAndRollback(t *testing.T) {
	s, _ := storageFixture(t)
	ctx := context.Background()
	old := time.Now().UTC().Add(-32 * 24 * time.Hour)
	storageTask(t, s, "root", "", "completed", old)
	for range 33 {
		storageExec(t, s, insertEventSQL, "root", "root", "tool_execution_end", storageOutput(), old)
	}
	storageExec(t, s, `CREATE TRIGGER block_last BEFORE INSERT ON app_settings BEGIN SELECT raise(ABORT,'blocked'); END`)
	if _, err := s.PruneStorage(ctx); err == nil {
		t.Fatal("expected atomic failure")
	}
	storageExec(t, s, `DROP TRIGGER block_last`)
	st, err := s.StorageStatus(ctx)
	if err != nil || st.PrunableCount != 33 || st.LastPrune != nil {
		t.Fatal(st, err)
	}
	for _, n := range []int{32, 1, 0} {
		r, err := s.PruneStorage(ctx)
		if err != nil || r.PrunedCount != n || r.BatchFull != (n == 32) {
			t.Fatal(r, err)
		}
	}
	s.storage.prune.Lock()
	defer s.storage.prune.Unlock()
	if _, err = s.PruneStorage(ctx); !errors.Is(err, ErrStorageBusy) {
		t.Fatal(err)
	}
}

func TestStorageLegacyAndIncremental(t *testing.T) {
	for _, legacy := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "legacy.db")
		if legacy {
			db, err := sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec(`PRAGMA auto_vacuum=NONE; CREATE TABLE witness(x); INSERT INTO witness VALUES('intact')`); err != nil {
				t.Fatal(err)
			}
			db.Close()
		}
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		ctx := context.Background()
		storageExec(t, s, `CREATE TABLE transient(x); INSERT INTO transient VALUES(zeroblob(2097152)); DROP TABLE transient`)
		st, err := s.StorageStatus(ctx)
		if err != nil || st.ReclaimableBytes < 1<<20 {
			t.Fatal(st, err)
		}
		result, err := s.PruneStorage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if legacy {
			var v string
			if err = s.db.QueryRow(`SELECT x FROM witness`).Scan(&v); err != nil || v != "intact" || st.AutoVacuum != "none" || result.ReclaimedBytes != 0 {
				t.Fatal(st, result, err)
			}
		} else if result.ReclaimedBytes != 128*(st.ReclaimableBytes/st.FreePages) {
			t.Fatal(result)
		}
	}
}

func TestStorageAutoCursorAndLegacyOutput(t *testing.T) {
	s, path := storageFixture(t)
	ctx := context.Background()
	old := time.Now().UTC().Add(-32 * 24 * time.Hour)
	storageTask(t, s, "root", "", "completed", old)
	storageExec(t, s, `WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<8192) INSERT INTO events(task_id,run_id,type,payload,created_at) SELECT 'root','root','text_delta','preserve',? FROM seq`, old)
	raw := `{"type":"tool_execution_end","toolName":"read","isError":false,"result":{"content":[{"type":"text","text":"` + strings.Repeat("x", 5000) + `tail"}],"details":{"count":9007199254740993}}}`
	storageExec(t, s, insertEventSQL, "root", "root", "tool_execution_end", raw, old)
	first, err := s.pruneStorage(ctx, true)
	if err != nil || !first.Automatic || !first.BatchFull || first.PrunedCount != 0 {
		t.Fatal(first, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	second, err := reopened.pruneStorage(ctx, true)
	if err != nil || !second.Automatic || second.BatchFull || second.PrunedCount != 1 {
		t.Fatal(second, err)
	}
	var payload string
	if err = reopened.db.QueryRow(`SELECT payload FROM events WHERE type='tool_execution_end'`).Scan(&payload); err != nil || !strings.Contains(payload, `"count":9007199254740993`) || !strings.Contains(payload, `"text":"`+strings.Repeat("x", 2044)+`tail"`) {
		t.Fatal("legacy output or metadata changed unexpectedly", err)
	}
}
